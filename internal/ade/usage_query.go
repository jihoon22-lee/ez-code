package ade

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"maps"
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
//
// A turn is one assistant message that reported token use or a cost: one
// model response step. Assistant messages with neither (aborted before the
// model answered, or still empty) stay in the ledger but are not turns and
// are left out of every query.
//
// Cost is the sum of what Native reported. PricedTurns counts the turns that
// carried a non-zero cost, so "no price reported" (0 priced turns) is told
// apart from a real total, and a range that mixes priced and unpriced turns
// is visible (PricedTurns < Turns).
type usageMetrics struct {
	Input       int64               `json:"input"`
	Output      int64               `json:"output"`
	Reasoning   int64               `json:"reasoning"`
	CacheRead   int64               `json:"cacheRead"`
	CacheWrite  int64               `json:"cacheWrite"`
	Total       int64               `json:"total"`
	Cost        float64             `json:"cost"`
	Turns       int                 `json:"turns"`
	PricedTurns int                 `json:"pricedTurns"`
	Performance *performanceMetrics `json:"performance,omitempty"`
	perf        performanceAggregate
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
	if r.Cost > 0 {
		m.PricedTurns++
	}
	m.perf.addRow(r)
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
	m.PricedTurns += o.PricedTurns
	m.perf.merge(o.perf)
}

func (m usageMetrics) clone() usageMetrics {
	cp := m
	cp.perf = m.perf.clone()
	return cp
}

func (m *usageMetrics) finalize() {
	m.Performance = m.perf.metrics()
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
	m := a.usageMetrics.clone()
	m.finalize()
	return usageTotals{m, len(a.sessions)}
}

type ledgerRow struct {
	Session, Project, Workspace, Provider, Model string
	Created, Completed                           int64
	FirstTokenAt, FirstTextAt, ToolMs            int64
	TimingSource                                 string
	Input, Output, Reasoning, CacheRead          int64
	CacheWrite                                   int64
	Cost                                         float64
}

// usageSessionMeta is what the ledger remembers about a session, so rows of a
// session deleted later stay reportable.
type usageSessionMeta struct {
	Key, Project, Workspace, Provider, Native, Parent, Title, Owner string
	ForkOf                                                          string // source native ID when the session is a fork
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
	rows, err := l.db.QueryContext(ctx, "SELECT session,project,workspace,provider,native,parent_native,title,owner,complete,ingested,fork_of FROM usage_sessions")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []usageSessionMeta
	for rows.Next() {
		var m usageSessionMeta
		if err := rows.Scan(&m.Key, &m.Project, &m.Workspace, &m.Provider, &m.Native, &m.Parent, &m.Title, &m.Owner, &m.Complete, &m.Ingested, &m.ForkOf); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// usageView applies the message-search ownership rules: only registered
// projects and workspaces, only sessions the workspace import scope allows,
// and a live session only under its current project and workspace. With a
// session it holds that one and its sub-agents, and counts no others.
func (s *State) usageView(meta []usageSessionMeta, selected []string, session string) (*usageView, bool) {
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
		owners[key] = searchOwner(row, ws.Directory, p.storageKey())
	}
	walked := map[string]bool{}
	for _, m := range meta {
		key, current := s.activeKey(m.Key)
		if !current {
			continue
		}
		ws, ok := inScope(m.Project, m.Workspace)
		if !ok || !s.importAllows(ws.ID, m.Provider, m.Native) {
			continue
		}
		view := usageSessionView{meta: m, title: m.Title}
		if row, live := s.sessions[key]; live {
			if row.Project != m.Project || row.Workspace != m.Workspace {
				continue
			}
			view.state, view.title, view.archived = usageStateLive, row.Title, row.Archived
			walked[key] = m.Complete && owners[key] == m.Owner
		} else if s.providers[m.Provider] != nil && s.health[m.Provider].API {
			view.state = usageStateDeleted
		} else {
			view.state = usageStateUnavailable
		}
		v.sessions[key] = view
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
	if session != "" {
		family := v.family(session, owners, s.sessions)
		maps.DeleteFunc(v.sessions, func(key string, _ usageSessionView) bool { return !family[key] })
		maps.DeleteFunc(owners, func(key, _ string) bool { return !family[key] })
	}
	for _, view := range v.sessions {
		v.updatedAt = max(v.updatedAt, view.meta.Ingested)
	}
	for key := range owners {
		row := s.sessions[key]
		v.liveTotal++
		switch {
		case walked[key]:
			v.liveDone++
		case !s.health[row.Provider].API:
			v.offline++
		case unreadable[row.storedKey()]:
			v.unreadable++
		default:
			v.pending++
		}
	}
	return v, true
}

// family is a session with everything nested below it. A live session that the
// ledger has not read yet has no place in the view: it is found by its own parent.
func (v *usageView) family(session string, counted map[string]string, live map[string]Session) map[string]bool {
	children := map[string][]string{}
	for key, view := range v.sessions {
		children[view.parent] = append(children[view.parent], key)
	}
	for key := range counted {
		if _, known := v.sessions[key]; known {
			continue
		}
		row := live[key]
		parentKey := row.Provider + "~" + row.ParentNative
		if parent, ok := live[parentKey]; ok && parent.Project == row.Project && parent.Workspace == row.Workspace && parent.Archived == row.Archived {
			children[parentKey] = append(children[parentKey], key)
		}
	}
	found := map[string]bool{session: true}
	for next := []string{session}; len(next) > 0; next = next[1:] {
		for _, child := range children[next[0]] {
			if !found[child] {
				found[child] = true
				next = append(next, child)
			}
		}
	}
	return found
}

func (v *usageView) projectIDs() []string {
	if len(v.selectedID) > 0 {
		return v.selectedID
	}
	return nil
}

// usageTurnSQL selects ledger rows that count as turns (see usageMetrics).
const usageTurnSQL = "(input+output+reasoning+cache_read+cache_write>0 OR cost>0)"

func (l *usageLedger) rows(ctx context.Context, start, end int64, projects []string, each func(ledgerRow)) error {
	query := "SELECT session,project,workspace,provider,model,created,completed,first_token_at,first_text_at,tool_ms,timing_source,input,output,reasoning,cache_read,cache_write,cost FROM usage_ledger WHERE created>=? AND created<? AND " + usageTurnSQL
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
		if err := rows.Scan(&r.Session, &r.Project, &r.Workspace, &r.Provider, &r.Model, &r.Created, &r.Completed,
			&r.FirstTokenAt, &r.FirstTextAt, &r.ToolMs, &r.TimingSource,
			&r.Input, &r.Output, &r.Reasoning, &r.CacheRead, &r.CacheWrite, &r.Cost); err != nil {
			return err
		}
		each(r)
	}
	return rows.Err()
}

func (l *usageLedger) oldest(ctx context.Context) (map[string]int64, error) {
	rows, err := l.db.QueryContext(ctx, "SELECT session,min(created) FROM usage_ledger WHERE "+usageTurnSQL+" GROUP BY session")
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

// latestTurns returns each session's newest turn. SQLite takes the bare
// columns from the row that holds max(created).
func (l *usageLedger) latestTurns(ctx context.Context) (map[string]ledgerRow, error) {
	rows, err := l.db.QueryContext(ctx, "SELECT session,model,input,output,reasoning,cache_read,cache_write,max(created) FROM usage_ledger WHERE "+
		usageTurnSQL+" GROUP BY session")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ledgerRow{}
	for rows.Next() {
		var r ledgerRow
		if err := rows.Scan(&r.Session, &r.Model, &r.Input, &r.Output, &r.Reasoning, &r.CacheRead, &r.CacheWrite, &r.Created); err != nil {
			return nil, err
		}
		out[r.Session] = r
	}
	return out, rows.Err()
}

// visible reports whether a ledger row belongs to a session the view shows,
// under the project and workspace the view knows it by.
func (v *usageView) visible(r ledgerRow) (usageSessionView, bool) {
	_, key := splitStoredKey(r.Session)
	view, ok := v.sessions[key]
	return view, ok && view.meta.Key == r.Session && view.meta.Project == r.Project && view.meta.Workspace == r.Workspace
}

var usageZonePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+\-]*(/[A-Za-z0-9_+\-]+){0,2}$`)

// parseUsageZone accepts an IANA zone name (what the web sends, from
// Intl.DateTimeFormat) or, as a fallback, a UTC offset in minutes east of UTC
// (540 = +09:00, -480 = -08:00; the opposite sign to JavaScript's
// getTimezoneOffset, which the web negates), so "day" means the browser's
// local day.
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
	pair       *usagePair
	sort       string
	descending bool
	limit      int
	after      *usageSortKey // keyset cursor: the last root of the previous page
	session    string        // only this session (and its sub-agents), whatever its depth
}

const maxUsageDays = 731

func parseUsageQuery(raw string, sessions bool) (usageRange, string) {
	query, err := url.ParseQuery(raw)
	if err != nil {
		return usageRange{}, "조회 조건을 확인하세요."
	}
	allowed := map[string]bool{"from": true, "to": true, "tz": true, "project": true, "session": true, "providerId": true, "modelId": true}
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
	if query.Has("providerId") || query.Has("modelId") {
		if query.Get("providerId") == "" || !query.Has("modelId") {
			return usageRange{}, "Provider와 모델을 함께 지정하세요."
		}
		r.pair = &usagePair{query.Get("providerId"), query.Get("modelId")}
	}
	if b := query.Get("bucket"); b != "" {
		if b != "day" && b != "week" && b != "month" {
			return usageRange{}, "집계 단위는 day, week, month 중 하나입니다."
		}
		r.bucket = b
	}
	if by := query.Get("by"); by != "" {
		if by != "project" && by != "model" && by != "provider" && by != "workspace" && by != "provider_model" {
			return usageRange{}, "분류 기준은 project, model, provider, workspace, provider_model 중 하나입니다."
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
	if key := query.Get("session"); key != "" {
		if len(key) > 256 {
			return usageRange{}, "세션을 확인하세요."
		}
		r.session = key
	}
	if c := query.Get("cursor"); c != "" {
		after, ok := decodeUsageCursor(c)
		if !ok {
			return usageRange{}, "cursor를 확인하세요."
		}
		r.after = &after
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

type usagePair struct {
	provider, model string
}

func (q *usageRange) matches(r ledgerRow) bool {
	return q.pair == nil || *q.pair == (usagePair{r.Provider, r.Model})
}

type usageGroupInfo struct {
	Key        string  `json:"key"`
	Label      string  `json:"label"`
	ProviderID string  `json:"providerId,omitempty"`
	ModelID    *string `json:"modelId,omitempty"` // An unknown model still has an explicit empty ID.
}

type usageGroup struct {
	usageGroupInfo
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
		_, public := splitStoredKey(key)
		if entry, ok := v.sessions[public]; ok && entry.meta.Key == key && (c.OldestIngested == 0 || created < c.OldestIngested) {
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

// Encode once per distinct pair. The wire key is opaque to every consumer.
func (v *usageView) pairInfo(row ledgerRow, cache map[usagePair]usageGroupInfo) usageGroupInfo {
	pair := usagePair{row.Provider, row.Model}
	if info, ok := cache[pair]; ok {
		return info
	}
	key, _ := json.Marshal([2]string{pair.provider, pair.model})
	_, provider := v.groupOf(row, "provider")
	_, model := v.groupOf(row, "model")
	info := usageGroupInfo{Key: string(key), Label: provider + " · " + model, ProviderID: pair.provider, ModelID: new(pair.model)}
	cache[pair] = info
	return info
}

func sortedGroups(groups map[string]*usageAggregate, labels map[string]usageGroupInfo) []usageGroup {
	out := make([]usageGroup, 0, len(groups))
	for key, agg := range groups {
		out = append(out, usageGroup{usageGroupInfo: labels[key], usageTotals: agg.totals()})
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
	// The list finds the session itself, among the ones it is nested with.
	only := q.session
	if sessions {
		only = ""
	}
	view, ok := s.usageView(meta, q.projects, only)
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
	var pairs map[usagePair]usageGroupInfo
	if q.dimension == "provider_model" {
		dims = append(dims, q.dimension)
		pairs = make(map[usagePair]usageGroupInfo)
	}
	breakdowns := map[string]map[string]*usageAggregate{}
	labels := map[string]map[string]usageGroupInfo{}
	for _, d := range dims {
		breakdowns[d], labels[d] = map[string]*usageAggregate{}, map[string]usageGroupInfo{}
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
		var pair usageGroupInfo
		if pairs != nil {
			pair = view.pairInfo(row, pairs)
		}
		if !q.matches(row) {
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
			var info usageGroupInfo
			if d == "provider_model" {
				info = pair
			} else {
				info.Key, info.Label = view.groupOf(row, d)
			}
			key := info.Key
			if breakdowns[d][key] == nil {
				breakdowns[d][key] = &usageAggregate{}
				labels[d][key] = info
			}
			breakdowns[d][key].add(row)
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
		if _, ok := view.visible(row); ok && q.matches(row) {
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
	// Keep the picker usable without a second unfiltered ledger scan.
	if pairs != nil && q.pair != nil {
		options := make([]usageGroupInfo, 0, len(pairs))
		for _, info := range pairs {
			options = append(options, info)
		}
		slices.SortFunc(options, func(a, b usageGroupInfo) int { return strings.Compare(a.Key, b.Key) })
		out["providerModelOptions"] = options
	}
	writeJSON(w, out)
}

var usageSortKeys = []string{"total", "input", "output", "reasoning", "cacheRead", "cacheWrite", "cost", "turns", "last", "first", "title", "context", "ttft", "tokPerSec"}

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
	// Fork is the source session's key when this session is a fork; its
	// copied history counts only in the source.
	Fork string `json:"fork,omitempty"`
	usageMetrics
	models map[string]bool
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
		if sv.meta.ForkOf != "" {
			row.Fork = sv.meta.Provider + "~" + sv.meta.ForkOf
		}
		if row.ProviderName == "" {
			row.ProviderName = sv.meta.Provider
		}
		rows[key] = row
		return row
	}
	err := s.usage.rows(r.Context(), q.from.UnixMilli(), q.to.UnixMilli(), view.projectIDs(), func(lr ledgerRow) {
		if _, ok := view.visible(lr); !ok || !q.matches(lr) {
			return
		}
		_, public := splitStoredKey(lr.Session)
		row := ensure(public)
		row.usageMetrics.add(lr)
		if row.First == 0 {
			row.First = lr.Created
		}
		row.Last = lr.Created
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
	// Context use is the session's newest turn, whatever the range: it
	// describes the conversation as it stands now.
	latest, err := s.usage.latestTurns(r.Context())
	if err != nil {
		http.Error(w, "사용량 기록을 읽을 수 없습니다.", http.StatusInternalServerError)
		return
	}
	children := map[string][]*usageSessionRow{}
	var roots []*usageSessionRow
	for _, row := range rows {
		if last, ok := latest[view.sessions[row.Key].meta.Key]; ok {
			used := last.Input + last.Output + last.Reasoning + last.CacheRead + last.CacheWrite
			row.Context = &usageContext{Used: used, Model: last.Model}
			if limit := view.contexts[row.Provider][last.Model]; limit > 0 {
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
		row.usageMetrics.finalize()
		sum, count := row.usageMetrics.clone(), 0
		for _, child := range children[row.Key] {
			m, n := rollup(child)
			sum.merge(m)
			count += n + 1
		}
		if count > 0 {
			sum.finalize()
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
	// Keyset paging: the next page starts after the last root sent, by its
	// sort value and key, so ingestion between requests cannot shift rows
	// that kept their values onto another page.
	start := 0
	if q.after != nil {
		start = len(roots)
		for i, root := range roots {
			if compareUsageSortKeys(usageSortValue(q.sort, root), *q.after, q.descending) > 0 {
				start = i
				break
			}
		}
	}
	page := roots[start:min(start+q.limit, len(roots))]
	if q.session != "" {
		page, start = nil, 0
		if row := rows[q.session]; row != nil {
			rollup(row)
			page = []*usageSessionRow{row}
		}
		roots = page
	}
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
	if start+q.limit < len(roots) {
		result["next"] = encodeUsageCursor(usageSortValue(q.sort, page[len(page)-1]))
	}
	writeJSON(w, result)
}

// usageSortKey is a row's position in a sort: its value (number or text) and
// its key as the tie-break. Rows without a value (context use with an unknown
// limit) sort after all others in both directions.
type usageSortKey struct {
	Has  bool    `json:"h"`
	Num  float64 `json:"n,omitempty"`
	Text string  `json:"t,omitempty"`
	Key  string  `json:"k"`
}

// usageSortValue reads a column; roots compare by their roll-up so a parent
// ranks with its sub-agents' usage.
func usageSortValue(sort string, row *usageSessionRow) usageSortKey {
	v := row.usageMetrics
	if row.Rollup != nil {
		v = *row.Rollup
	}
	k := usageSortKey{Has: true, Key: row.Key}
	switch sort {
	case "input":
		k.Num = float64(v.Input)
	case "output":
		k.Num = float64(v.Output)
	case "reasoning":
		k.Num = float64(v.Reasoning)
	case "cacheRead":
		k.Num = float64(v.CacheRead)
	case "cacheWrite":
		k.Num = float64(v.CacheWrite)
	case "cost":
		k.Num = v.Cost
	case "turns":
		k.Num = float64(v.Turns)
	case "last":
		k.Num = float64(row.Last)
	case "first":
		k.Num = float64(row.First)
	case "title":
		k.Text = row.Title
	case "context":
		if row.Context == nil || row.Context.Limit == 0 {
			k.Has = false
		} else {
			k.Num = row.Context.Ratio
		}
	case "ttft":
		if v.Performance == nil || v.Performance.AvgTtftMs == nil {
			k.Has = false
		} else {
			k.Num = *v.Performance.AvgTtftMs
		}
	case "tokPerSec":
		switch {
		case v.Performance != nil && v.Performance.GenTokPerSec != nil:
			k.Num = *v.Performance.GenTokPerSec
		case v.Performance != nil && v.Performance.EstTokPerSec != nil:
			k.Num = *v.Performance.EstTokPerSec
		default:
			k.Has = false
		}
	default:
		k.Num = float64(v.Total)
	}
	return k
}

func compareUsageSortKeys(a, b usageSortKey, descending bool) int {
	if a.Has != b.Has {
		if a.Has {
			return -1
		}
		return 1
	}
	n := cmp.Compare(a.Num, b.Num)
	if n == 0 {
		n = strings.Compare(a.Text, b.Text)
	}
	if descending {
		n = -n
	}
	if n != 0 {
		return n
	}
	return strings.Compare(a.Key, b.Key)
}

func usageRowCompare(sort string, descending bool) func(a, b *usageSessionRow) int {
	return func(a, b *usageSessionRow) int {
		return compareUsageSortKeys(usageSortValue(sort, a), usageSortValue(sort, b), descending)
	}
}

func encodeUsageCursor(k usageSortKey) string {
	raw, _ := json.Marshal(k)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeUsageCursor(value string) (usageSortKey, bool) {
	var k usageSortKey
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(raw) > 2048 || json.Unmarshal(raw, &k) != nil || k.Key == "" {
		return usageSortKey{}, false
	}
	return k, true
}
