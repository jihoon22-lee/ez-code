package ade

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // IANA zones from the browser must resolve on any host
)

// usageMetrics are summed token counts. Total = input + output + reasoning +
// cache read + cache write; Native reports no total of its own.
type usageMetrics struct {
	Input      int64   `json:"input"`
	Output     int64   `json:"output"`
	Reasoning  int64   `json:"reasoning"`
	CacheRead  int64   `json:"cacheRead"`
	CacheWrite int64   `json:"cacheWrite"`
	Total      int64   `json:"total"`
	Cost       float64 `json:"cost"`
	Turns      int     `json:"turns"`
}

func (m *usageMetrics) add(r ledgerRow) {
	m.Input += r.Input
	m.Output += r.Output
	m.Reasoning += r.Reasoning
	m.CacheRead += r.CacheRead
	m.CacheWrite += r.CacheWrite
	m.Total += r.Input + r.Output + r.Reasoning + r.CacheRead + r.CacheWrite
	m.Cost += r.Cost
	m.Turns++
}

func (m *usageMetrics) merge(o usageMetrics) {
	m.Input += o.Input
	m.Output += o.Output
	m.Reasoning += o.Reasoning
	m.CacheRead += o.CacheRead
	m.CacheWrite += o.CacheWrite
	m.Total += o.Total
	m.Cost += o.Cost
	m.Turns += o.Turns
}

type usageTotals struct {
	usageMetrics
	Sessions int `json:"sessions"`
}

type usageAggregate struct {
	usageMetrics
	sessions map[string]bool
}

func (a *usageAggregate) add(r ledgerRow) {
	a.usageMetrics.add(r)
	if a.sessions == nil {
		a.sessions = map[string]bool{}
	}
	a.sessions[r.Session] = true
}

func (a *usageAggregate) totals() usageTotals {
	return usageTotals{a.usageMetrics, len(a.sessions)}
}

type ledgerRow struct {
	Session, Project, Workspace, Provider, Model string
	Created                                      int64
	Input, Output, Reasoning, CacheRead          int64
	CacheWrite                                   int64
	Cost                                         float64
}

// usageSessionMeta is what the ledger remembers about a session, so rows of a
// session deleted later stay reportable.
type usageSessionMeta struct {
	Key, Project, Workspace, Provider, Native, Parent, Title, Owner string
	Complete                                                        bool
	Ingested                                                        int64
}

// usageView is one consistent read of the registry: which ledger sessions a
// browser may see, under which names, and what state they are in now.
type usageView struct {
	projects   map[string]Project
	selected   map[string]bool
	providers  map[string]string
	contexts   map[string]map[string]int64
	sessions   map[string]usageSessionView
	liveTotal  int
	liveDone   int
	offline    int // live sessions whose provider is offline and not yet walked
	unreadable int // live sessions not yet walked whose reads keep failing
	pending    int // live sessions on an online provider still to be walked
	updatedAt  int64
	selectedID []string
}

type usageSessionView struct {
	meta     usageSessionMeta
	state    string // live | deleted | unavailable
	title    string
	archived bool
	parent   string
}

const (
	usageStateLive        = "live"
	usageStateDeleted     = "deleted"
	usageStateUnavailable = "unavailable"
)

func (l *usageLedger) sessionsMeta(ctx context.Context) ([]usageSessionMeta, error) {
	rows, err := l.db.QueryContext(ctx, "SELECT session,project,workspace,provider,native,parent_native,title,owner,complete,ingested FROM usage_sessions")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []usageSessionMeta
	for rows.Next() {
		var m usageSessionMeta
		if err := rows.Scan(&m.Key, &m.Project, &m.Workspace, &m.Provider, &m.Native, &m.Parent, &m.Title, &m.Owner, &m.Complete, &m.Ingested); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// usageView applies the message-search ownership rules: only registered
// projects and workspaces, only sessions the workspace import scope allows,
// and a live session only under its current project and workspace.
func (s *State) usageView(meta []usageSessionMeta, selected []string) (*usageView, bool) {
	unreadable := s.usage.unreadable()
	s.mu.Lock()
	defer s.mu.Unlock()
	v := &usageView{projects: map[string]Project{}, providers: map[string]string{}, contexts: map[string]map[string]int64{}, sessions: map[string]usageSessionView{}}
	for id, project := range s.projects {
		v.projects[id] = project
	}
	if len(selected) > 0 {
		v.selected = map[string]bool{}
		for _, id := range selected {
			if _, ok := s.projects[id]; !ok {
				return nil, false
			}
			v.selected[id] = true
		}
	}
	v.selectedID = selected
	for id, p := range s.providers {
		v.providers[id] = p.Name
		if v.providers[id] == "" {
			v.providers[id] = id
		}
		v.contexts[id] = p.choices().contexts
	}
	inScope := func(project, workspace string) (Workspace, bool) {
		if v.selected != nil && !v.selected[project] {
			return Workspace{}, false
		}
		return s.projects[project].workspace(workspace)
	}
	owners := map[string]string{}
	for key, row := range s.sessions {
		ws, ok := inScope(row.Project, row.Workspace)
		p := s.providers[row.Provider]
		if !ok || p == nil || !s.importAllows(ws.ID, p.ID, row.Native) {
			continue
		}
		v.liveTotal++
		owners[key] = searchOwner(row, ws.Directory, p.Profile)
	}
	walked := map[string]bool{}
	for _, m := range meta {
		ws, ok := inScope(m.Project, m.Workspace)
		if !ok || !s.importAllows(ws.ID, m.Provider, m.Native) {
			continue
		}
		view := usageSessionView{meta: m, title: m.Title}
		if row, live := s.sessions[m.Key]; live {
			if row.Project != m.Project || row.Workspace != m.Workspace {
				continue
			}
			view.state, view.title, view.archived = usageStateLive, row.Title, row.Archived
			if m.Complete && owners[m.Key] == m.Owner {
				v.liveDone++
				walked[m.Key] = true
			}
		} else if s.providers[m.Provider] != nil && s.health[m.Provider].API {
			view.state = usageStateDeleted
		} else {
			view.state = usageStateUnavailable
		}
		v.updatedAt = max(v.updatedAt, m.Ingested)
		v.sessions[m.Key] = view
	}
	for key, row := range s.sessions {
		if _, counted := owners[key]; !counted || walked[key] {
			continue
		}
		switch {
		case !s.health[row.Provider].API:
			v.offline++
		case unreadable[key]:
			v.unreadable++
		default:
			v.pending++
		}
	}
	// Nest a sub-agent under its parent only where the sidebar does: same
	// project, workspace and archive state (web/src/lib/session-forest.ts).
	for key, view := range v.sessions {
		if view.meta.Parent == "" {
			continue
		}
		parentKey := view.meta.Provider + "~" + view.meta.Parent
		if parent, ok := v.sessions[parentKey]; ok && parentKey != key && parent.meta.Project == view.meta.Project &&
			parent.meta.Workspace == view.meta.Workspace && parent.archived == view.archived {
			view.parent = parentKey
			v.sessions[key] = view
		}
	}
	// Break parent cycles like the web forest: the smallest key becomes a root.
	for start := range v.sessions {
		path := []string{}
		seen := map[string]bool{}
		cur := start
		for cur != "" && !seen[cur] {
			path = append(path, cur)
			seen[cur] = true
			cur = v.sessions[cur].parent
		}
		if cur != "" {
			i := slices.Index(path, cur)
			cycle := path[i:]
			smallest := slices.Min(cycle)
			view := v.sessions[smallest]
			view.parent = ""
			v.sessions[smallest] = view
		}
	}
	return v, true
}

func (v *usageView) projectIDs() []string {
	if len(v.selectedID) > 0 {
		return v.selectedID
	}
	return nil
}

func (l *usageLedger) rows(ctx context.Context, start, end int64, projects []string, each func(ledgerRow)) error {
	query := "SELECT session,project,workspace,provider,model,created,input,output,reasoning,cache_read,cache_write,cost FROM usage_ledger WHERE created>=? AND created<?"
	args := []any{start, end}
	if len(projects) > 0 {
		query += " AND project IN (?" + strings.Repeat(",?", len(projects)-1) + ")"
		for _, p := range projects {
			args = append(args, p)
		}
	}
	rows, err := l.db.QueryContext(ctx, query+" ORDER BY created", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r ledgerRow
		if err := rows.Scan(&r.Session, &r.Project, &r.Workspace, &r.Provider, &r.Model, &r.Created, &r.Input, &r.Output, &r.Reasoning, &r.CacheRead, &r.CacheWrite, &r.Cost); err != nil {
			return err
		}
		each(r)
	}
	return rows.Err()
}

func (l *usageLedger) oldest(ctx context.Context) (map[string]int64, error) {
	rows, err := l.db.QueryContext(ctx, "SELECT session,min(created) FROM usage_ledger GROUP BY session")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var key string
		var created int64
		if err := rows.Scan(&key, &created); err != nil {
			return nil, err
		}
		out[key] = created
	}
	return out, rows.Err()
}

// visible reports whether a ledger row belongs to a session the view shows,
// under the project and workspace the view knows it by.
func (v *usageView) visible(r ledgerRow) (usageSessionView, bool) {
	view, ok := v.sessions[r.Session]
	return view, ok && view.meta.Project == r.Project && view.meta.Workspace == r.Workspace
}

var usageZonePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+\-]*(/[A-Za-z0-9_+\-]+){0,2}$`)

// parseUsageZone accepts a UTC offset in minutes (e.g. 540, -480) or an IANA
// zone name, so "day" means the browser's local day.
func parseUsageZone(value string) (*time.Location, bool) {
	if value == "" || value == "UTC" {
		return time.UTC, true
	}
	if minutes, err := strconv.Atoi(value); err == nil {
		if minutes < -14*60 || minutes > 14*60 {
			return nil, false
		}
		return time.FixedZone("", minutes*60), true
	}
	if len(value) > 64 || value == "Local" || !usageZonePattern.MatchString(value) {
		return nil, false
	}
	loc, err := time.LoadLocation(value)
	return loc, err == nil
}

type usageRange struct {
	from, to   time.Time // first instants of the first day and of the day after the last
	firstDay   time.Time // civil dates (noon UTC) of the first and last day, inclusive
	lastDay    time.Time
	loc        *time.Location
	bucket     string
	fromText   string
	toText     string
	zone       string
	projects   []string
	dimension  string
	sort       string
	descending bool
	limit      int
	offset     int
}

const maxUsageDays = 731

func parseUsageQuery(raw string, sessions bool) (usageRange, string) {
	query, err := url.ParseQuery(raw)
	if err != nil {
		return usageRange{}, "조회 조건을 확인하세요."
	}
	allowed := map[string]bool{"from": true, "to": true, "tz": true, "project": true}
	if sessions {
		for _, k := range []string{"sort", "order", "limit", "cursor"} {
			allowed[k] = true
		}
	} else {
		allowed["bucket"], allowed["by"] = true, true
	}
	for key, values := range query {
		if !allowed[key] || key != "project" && len(values) != 1 {
			return usageRange{}, "지원하지 않는 조회 조건입니다: " + key
		}
	}
	r := usageRange{bucket: "day", dimension: "project", sort: "total", descending: true, limit: 200}
	var ok bool
	if r.loc, ok = parseUsageZone(query.Get("tz")); !ok {
		return usageRange{}, "시간대를 확인하세요."
	}
	r.zone = query.Get("tz")
	if r.zone == "" {
		r.zone = "UTC"
	}
	from, errFrom := parseCivilDate(query.Get("from"))
	to, errTo := parseCivilDate(query.Get("to"))
	if errFrom != nil || errTo != nil || to.Before(from) {
		return usageRange{}, "조회 기간을 YYYY-MM-DD 형식으로 지정하세요."
	}
	if civilDays(from, to)+1 > maxUsageDays {
		return usageRange{}, "조회 기간은 2년 이내로 지정하세요."
	}
	r.firstDay, r.lastDay = from, to
	r.from, r.to = localDayStart(from, r.loc), localDayStart(to.AddDate(0, 0, 1), r.loc)
	r.fromText, r.toText = from.Format(time.DateOnly), to.Format(time.DateOnly)
	for _, value := range query["project"] {
		for _, id := range strings.Split(value, ",") {
			if id = strings.TrimSpace(id); id != "" && !slices.Contains(r.projects, id) {
				r.projects = append(r.projects, id)
			}
		}
	}
	if b := query.Get("bucket"); b != "" {
		if b != "day" && b != "week" && b != "month" {
			return usageRange{}, "집계 단위는 day, week, month 중 하나입니다."
		}
		r.bucket = b
	}
	if by := query.Get("by"); by != "" {
		if by != "project" && by != "model" && by != "provider" && by != "workspace" {
			return usageRange{}, "분류 기준은 project, model, provider, workspace 중 하나입니다."
		}
		r.dimension = by
	}
	if s := query.Get("sort"); s != "" {
		if !slices.Contains(usageSortKeys, s) {
			return usageRange{}, "정렬 기준을 확인하세요."
		}
		r.sort = s
	}
	switch query.Get("order") {
	case "", "desc":
	case "asc":
		r.descending = false
	default:
		return usageRange{}, "정렬 방향은 asc 또는 desc입니다."
	}
	if l := query.Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 1 || n > 500 {
			return usageRange{}, "limit은 1–500입니다."
		}
		r.limit = n
	}
	if c := query.Get("cursor"); c != "" {
		n, err := strconv.Atoi(c)
		if err != nil || n < 0 {
			return usageRange{}, "cursor를 확인하세요."
		}
		r.offset = n
	}
	return r, ""
}

// Calendar arithmetic. Buckets are calendar dates in the browser's zone; a
// date is held as noon UTC so stepping it never meets a clock change. Only
// localDayStart turns a date into an instant, and it handles zones that skip
// local midnight (America/Santiago, Asia/Beirut, ...), where adding 24 h to an
// instant or building 00:00 directly would land on the wrong day.

func parseCivilDate(value string) (time.Time, error) {
	t, err := time.Parse(time.DateOnly, value)
	return t.Add(12 * time.Hour), err
}

func civilDate(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 12, 0, 0, 0, time.UTC)
}

func civilDays(from, to time.Time) int {
	return int(to.Sub(from).Round(time.Hour).Hours() / 24)
}

// localDayStart returns the first instant whose local date in loc is the
// civil date.
func localDayStart(date time.Time, loc *time.Location) time.Time {
	date = civilDate(date)
	y, m, d := date.Date()
	t := time.Date(y, m, d, 0, 0, 0, 0, loc)
	for range 4 {
		switch {
		case civilDate(t).Before(date):
			// Midnight does not exist; the day begins at the clock change.
			if _, end := t.ZoneBounds(); !end.IsZero() && end.After(t) {
				t = end
				continue
			}
		case civilDate(t.Add(-time.Millisecond)).Equal(date):
			// The day began before t (a skipped hour normalised forward).
			if start, _ := t.ZoneBounds(); !start.IsZero() && start.Before(t) {
				t = start
				continue
			}
		}
		break
	}
	return t
}

// bucketDate returns the civil date that names the bucket containing the
// local date: the date itself, its ISO week's Monday, or the 1st of its month.
func bucketDate(date time.Time, bucket string) time.Time {
	switch bucket {
	case "week":
		return date.AddDate(0, 0, -((int(date.Weekday()) + 6) % 7))
	case "month":
		y, m, _ := date.Date()
		return time.Date(y, m, 1, 12, 0, 0, 0, time.UTC)
	}
	return date
}

func nextBucketDate(date time.Time, bucket string) time.Time {
	switch bucket {
	case "week":
		return date.AddDate(0, 0, 7)
	case "month":
		return date.AddDate(0, 1, 0)
	}
	return date.AddDate(0, 0, 1)
}

type usageGroup struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	usageTotals
}

type usageBucket struct {
	Key    string       `json:"key"`
	Start  int64        `json:"start"`
	Groups []usageGroup `json:"groups"`
	usageTotals
}

type usageCoverage struct {
	SessionsTotal    int `json:"sessionsTotal"`
	SessionsIngested int `json:"sessionsIngested"`
	// SessionsOffline are not walked because their provider is offline.
	SessionsOffline int `json:"sessionsOffline"`
	// SessionsUnreadable are not walked because Native keeps failing to
	// serve their history; they are retried with a growing delay.
	SessionsUnreadable int   `json:"sessionsUnreadable"`
	OldestIngested     int64 `json:"oldestIngested,omitempty"`
	UpdatedAt          int64 `json:"updatedAt,omitempty"`
	InProgress         bool  `json:"inProgress"`
}

func (s *State) usageCoverage(ctx context.Context, v *usageView) (usageCoverage, error) {
	c := usageCoverage{SessionsTotal: v.liveTotal, SessionsIngested: v.liveDone, SessionsOffline: v.offline, SessionsUnreadable: v.unreadable, UpdatedAt: v.updatedAt}
	c.InProgress = v.pending > 0
	oldest, err := s.usage.oldest(ctx)
	if err != nil {
		return c, err
	}
	for key, created := range oldest {
		if _, ok := v.sessions[key]; ok && (c.OldestIngested == 0 || created < c.OldestIngested) {
			c.OldestIngested = created
		}
	}
	return c, nil
}

func (v *usageView) groupOf(r ledgerRow, dimension string) (string, string) {
	switch dimension {
	case "model":
		if r.Model == "" {
			return "", "알 수 없는 모델"
		}
		return r.Model, r.Model
	case "provider":
		name := v.providers[r.Provider]
		if name == "" {
			name = r.Provider
		}
		return r.Provider, name
	case "workspace":
		ws, _ := v.projects[r.Project].workspace(r.Workspace)
		label := filepath.Base(ws.Directory)
		if ws.Directory == "" {
			label = r.Workspace
		}
		return r.Workspace, label
	}
	name := v.projects[r.Project].Name
	if name == "" {
		name = r.Project
	}
	return r.Project, name
}

func sortedGroups(groups map[string]*usageAggregate, labels map[string]string) []usageGroup {
	out := make([]usageGroup, 0, len(groups))
	for key, agg := range groups {
		out = append(out, usageGroup{Key: key, Label: labels[key], usageTotals: agg.totals()})
	}
	slices.SortFunc(out, func(a, b usageGroup) int {
		if n := cmp.Compare(b.Total, a.Total); n != 0 {
			return n
		}
		return strings.Compare(a.Key, b.Key)
	})
	return out
}

func (s *State) usageRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/usage/summary", s.usageSummary)
	mux.HandleFunc("GET /api/usage/sessions", s.usageSessions)
}

func (s *State) prepareUsage(w http.ResponseWriter, r *http.Request, sessions bool) (usageRange, *usageView, bool) {
	if s.usage == nil {
		http.Error(w, "사용량 기록을 사용할 수 없습니다.", http.StatusServiceUnavailable)
		return usageRange{}, nil, false
	}
	q, problem := parseUsageQuery(r.URL.RawQuery, sessions)
	if problem != "" {
		http.Error(w, problem, http.StatusBadRequest)
		return usageRange{}, nil, false
	}
	meta, err := s.usage.sessionsMeta(r.Context())
	if err != nil {
		http.Error(w, "사용량 기록을 읽을 수 없습니다.", http.StatusInternalServerError)
		return usageRange{}, nil, false
	}
	view, ok := s.usageView(meta, q.projects)
	if !ok {
		http.Error(w, "등록된 프로젝트가 아닙니다.", http.StatusNotFound)
		return usageRange{}, nil, false
	}
	return q, view, true
}

func (s *State) usageSummary(w http.ResponseWriter, r *http.Request) {
	q, view, ok := s.prepareUsage(w, r, false)
	if !ok {
		return
	}
	var buckets []usageBucket
	index := map[string]int{}
	for date := bucketDate(q.firstDay, q.bucket); !date.After(q.lastDay); date = nextBucketDate(date, q.bucket) {
		key := date.Format(time.DateOnly)
		index[key] = len(buckets)
		buckets = append(buckets, usageBucket{Key: key, Start: localDayStart(date, q.loc).UnixMilli()})
	}
	bucketGroups := make([]map[string]*usageAggregate, len(buckets))
	bucketTotals := make([]usageAggregate, len(buckets))
	var total usageAggregate
	dims := []string{"project", "model", "provider", "workspace"}
	breakdowns := map[string]map[string]*usageAggregate{}
	labels := map[string]map[string]string{}
	for _, d := range dims {
		breakdowns[d], labels[d] = map[string]*usageAggregate{}, map[string]string{}
	}
	// Every visible row in [from, to) counts in the totals and in every
	// breakdown. Its bucket is named by its local calendar date, which always
	// lies in [firstDay, lastDay]; a miss would make the buckets disagree with
	// the totals, so it fails the request rather than showing wrong numbers.
	misses := 0
	err := s.usage.rows(r.Context(), q.from.UnixMilli(), q.to.UnixMilli(), view.projectIDs(), func(row ledgerRow) {
		if _, ok := view.visible(row); !ok {
			return
		}
		total.add(row)
		i, ok := index[bucketDate(civilDate(time.UnixMilli(row.Created).In(q.loc)), q.bucket).Format(time.DateOnly)]
		if !ok {
			misses++
		} else {
			bucketTotals[i].add(row)
		}
		for _, d := range dims {
			key, label := view.groupOf(row, d)
			if breakdowns[d][key] == nil {
				breakdowns[d][key] = &usageAggregate{}
			}
			breakdowns[d][key].add(row)
			labels[d][key] = label
			if d == q.dimension && ok {
				if bucketGroups[i] == nil {
					bucketGroups[i] = map[string]*usageAggregate{}
				}
				if bucketGroups[i][key] == nil {
					bucketGroups[i][key] = &usageAggregate{}
				}
				bucketGroups[i][key].add(row)
			}
		}
	})
	if err != nil {
		http.Error(w, "사용량 기록을 읽을 수 없습니다.", http.StatusInternalServerError)
		return
	}
	if misses > 0 {
		http.Error(w, "사용량을 날짜별로 나누지 못했습니다.", http.StatusInternalServerError)
		return
	}
	for i := range buckets {
		buckets[i].usageTotals = bucketTotals[i].totals()
		buckets[i].Groups = sortedGroups(bucketGroups[i], labels[q.dimension])
	}
	// The previous period of equal length, for change figures.
	span := civilDays(q.firstDay, q.lastDay) + 1
	prevDay := q.firstDay.AddDate(0, 0, -span)
	prevFrom := localDayStart(prevDay, q.loc)
	var previous usageAggregate
	err = s.usage.rows(r.Context(), prevFrom.UnixMilli(), q.from.UnixMilli(), view.projectIDs(), func(row ledgerRow) {
		if _, ok := view.visible(row); ok {
			previous.add(row)
		}
	})
	if err != nil {
		http.Error(w, "사용량 기록을 읽을 수 없습니다.", http.StatusInternalServerError)
		return
	}
	coverage, err := s.usageCoverage(r.Context(), view)
	if err != nil {
		http.Error(w, "사용량 기록을 읽을 수 없습니다.", http.StatusInternalServerError)
		return
	}
	out := obj{
		"range": obj{"from": q.fromText, "to": q.toText, "tz": q.zone, "bucket": q.bucket, "by": q.dimension,
			"weekStart": "monday", "start": q.from.UnixMilli(), "end": q.to.UnixMilli(),
			"previousFrom": prevDay.Format(time.DateOnly), "previousStart": prevFrom.UnixMilli()},
		"totals":   total.totals(),
		"previous": previous.totals(),
		"buckets":  buckets,
		"coverage": coverage,
	}
	groups := obj{}
	for _, d := range dims {
		groups[d] = sortedGroups(breakdowns[d], labels[d])
	}
	out["breakdowns"] = groups
	writeJSON(w, out)
}

var usageSortKeys = []string{"total", "input", "output", "reasoning", "cacheRead", "cacheWrite", "cost", "turns", "last", "first", "title", "context"}

type usageContext struct {
	Used  int64   `json:"used"`
	Limit int64   `json:"limit,omitempty"`
	Ratio float64 `json:"ratio,omitempty"`
	Model string  `json:"model,omitempty"`
}

type usageSessionRow struct {
	Key          string        `json:"key"`
	Title        string        `json:"title"`
	Project      string        `json:"project"`
	ProjectName  string        `json:"projectName"`
	Workspace    string        `json:"workspace"`
	Provider     string        `json:"provider"`
	ProviderName string        `json:"providerName"`
	State        string        `json:"state"`
	Archived     bool          `json:"archived,omitempty"`
	Parent       string        `json:"parent,omitempty"`
	Depth        int           `json:"depth"`
	Models       []string      `json:"models"`
	First        int64         `json:"first,omitempty"`
	Last         int64         `json:"last,omitempty"`
	Context      *usageContext `json:"context,omitempty"`
	Rollup       *usageMetrics `json:"rollup,omitempty"`
	Descendants  int           `json:"descendants,omitempty"`
	usageMetrics
	models map[string]bool
	latest ledgerRow
}

func (s *State) usageSessions(w http.ResponseWriter, r *http.Request) {
	q, view, ok := s.prepareUsage(w, r, true)
	if !ok {
		return
	}
	rows := map[string]*usageSessionRow{}
	ensure := func(key string) *usageSessionRow {
		if row := rows[key]; row != nil {
			return row
		}
		sv := view.sessions[key]
		project := view.projects[sv.meta.Project]
		name := project.Name
		if name == "" {
			name = sv.meta.Project
		}
		row := &usageSessionRow{Key: key, Title: sv.title, Project: sv.meta.Project, ProjectName: name, Workspace: sv.meta.Workspace,
			Provider: sv.meta.Provider, ProviderName: view.providers[sv.meta.Provider], State: sv.state, Archived: sv.archived,
			Parent: sv.parent, Models: []string{}, models: map[string]bool{}}
		if row.ProviderName == "" {
			row.ProviderName = sv.meta.Provider
		}
		rows[key] = row
		return row
	}
	err := s.usage.rows(r.Context(), q.from.UnixMilli(), q.to.UnixMilli(), view.projectIDs(), func(lr ledgerRow) {
		if _, ok := view.visible(lr); !ok {
			return
		}
		row := ensure(lr.Session)
		row.usageMetrics.add(lr)
		if row.First == 0 {
			row.First = lr.Created
		}
		row.Last = lr.Created
		row.latest = lr
		if lr.Model != "" && !row.models[lr.Model] {
			row.models[lr.Model] = true
			row.Models = append(row.Models, lr.Model)
		}
	})
	if err != nil {
		http.Error(w, "사용량 기록을 읽을 수 없습니다.", http.StatusInternalServerError)
		return
	}
	// Ancestors without usage in range still carry their sub-agents' roll-up.
	for key := range rows {
		for parent := rows[key].Parent; parent != "" && rows[parent] == nil; parent = view.sessions[parent].parent {
			ensure(parent)
		}
	}
	children := map[string][]*usageSessionRow{}
	var roots []*usageSessionRow
	for _, row := range rows {
		if row.Turns > 0 {
			used := row.latest.Input + row.latest.Output + row.latest.Reasoning + row.latest.CacheRead + row.latest.CacheWrite
			row.Context = &usageContext{Used: used, Model: row.latest.Model}
			if limit := view.contexts[row.Provider][row.latest.Model]; limit > 0 {
				row.Context.Limit = limit
				row.Context.Ratio = float64(used) / float64(limit)
			}
		}
		if row.Parent == "" {
			roots = append(roots, row)
		} else {
			children[row.Parent] = append(children[row.Parent], row)
		}
	}
	var rollup func(*usageSessionRow) (usageMetrics, int)
	rollup = func(row *usageSessionRow) (usageMetrics, int) {
		sum, count := row.usageMetrics, 0
		for _, child := range children[row.Key] {
			m, n := rollup(child)
			sum.merge(m)
			count += n + 1
		}
		if count > 0 {
			row.Rollup = &sum
			row.Descendants = count
		}
		return sum, count
	}
	for _, root := range roots {
		rollup(root)
	}
	less := usageRowCompare(q.sort, q.descending)
	slices.SortFunc(roots, less)
	page := roots[min(q.offset, len(roots)):min(q.offset+q.limit, len(roots))]
	out := []*usageSessionRow{}
	var walk func(*usageSessionRow, int)
	walk = func(row *usageSessionRow, depth int) {
		row.Depth = depth
		out = append(out, row)
		list := children[row.Key]
		slices.SortFunc(list, less)
		for _, child := range list {
			walk(child, depth+1)
		}
	}
	for _, root := range page {
		walk(root, 0)
	}
	result := obj{"rows": out, "roots": len(roots), "range": obj{"from": q.fromText, "to": q.toText, "tz": q.zone}}
	if q.offset+q.limit < len(roots) {
		result["next"] = strconv.Itoa(q.offset + q.limit)
	}
	writeJSON(w, result)
}

// usageRowCompare sorts sessions by a column; roots compare by their roll-up
// so a parent ranks with its sub-agents' usage. Ties break on the key.
func usageRowCompare(sort string, descending bool) func(a, b *usageSessionRow) int {
	value := func(row *usageSessionRow) usageMetrics {
		if row.Rollup != nil {
			return *row.Rollup
		}
		return row.usageMetrics
	}
	return func(a, b *usageSessionRow) int {
		var n int
		va, vb := value(a), value(b)
		switch sort {
		case "input":
			n = cmp.Compare(va.Input, vb.Input)
		case "output":
			n = cmp.Compare(va.Output, vb.Output)
		case "reasoning":
			n = cmp.Compare(va.Reasoning, vb.Reasoning)
		case "cacheRead":
			n = cmp.Compare(va.CacheRead, vb.CacheRead)
		case "cacheWrite":
			n = cmp.Compare(va.CacheWrite, vb.CacheWrite)
		case "cost":
			n = cmp.Compare(va.Cost, vb.Cost)
		case "turns":
			n = cmp.Compare(va.Turns, vb.Turns)
		case "last":
			n = cmp.Compare(a.Last, b.Last)
		case "first":
			n = cmp.Compare(a.First, b.First)
		case "title":
			n = strings.Compare(a.Title, b.Title)
		case "context":
			ra, rb := 0.0, 0.0
			if a.Context != nil {
				ra = a.Context.Ratio
			}
			if b.Context != nil {
				rb = b.Context.Ratio
			}
			n = cmp.Compare(ra, rb)
		default:
			n = cmp.Compare(va.Total, vb.Total)
		}
		if descending {
			n = -n
		}
		if n != 0 {
			return n
		}
		return strings.Compare(a.Key, b.Key)
	}
}
