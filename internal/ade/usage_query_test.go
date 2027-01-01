package ade

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type usageTestSummary struct {
	Range struct {
		From, To, Tz, Bucket, WeekStart string
	}
	Totals     usageTotals
	Previous   usageTotals
	Buckets    []usageBucket
	Breakdowns map[string][]usageGroup
	Coverage   usageCoverage
}

type usageTestSessions struct {
	Rows []struct {
		usageMetrics
		Key, Title, Project, State, Parent, Fork string
		Depth, Descendants                       int
		Models                                   []string
		Rollup                                   *usageMetrics
		Context                                  *usageContext
	}
	Roots int
	Next  string
}

func ms(value string) int64 {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		panic(err)
	}
	return t.UnixMilli()
}

// usageQueryState has projects "one" and "other" with one live session each,
// a sub-agent of the "one" session, and a ledger seeded at fixed instants.
func usageQueryState(t *testing.T) (*State, *http.ServeMux) {
	t.Helper()
	s, _ := historyTestState(t, "v2", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	db, ledger := openUsageTestDB(t, filepath.Join(t.TempDir(), "projects.sqlite"))
	t.Cleanup(func() { db.Close() })
	s.usage = ledger
	s.projects["one"] = Project{ID: "one", Name: "First", Directory: "/tmp/one", Workspaces: []Workspace{{ID: "ws-one", Directory: "/tmp/one"}}}
	s.projects["other"] = Project{ID: "other", Name: "Second", Directory: "/tmp/other", Workspaces: []Workspace{{ID: "ws-other", Directory: "/tmp/other"}}}
	child := Session{Key: "provider~ses_child", Provider: "provider", Native: "ses_child", ParentNative: "ses_one", Project: "one", Workspace: "ws-one", Title: "Child"}
	s.sessions[child.Key] = child
	one := s.sessions["provider~ses_one"]
	one.Title = "Root"
	s.sessions[one.Key] = one
	other := s.sessions["provider~ses_other"]
	other.Title = "Other"
	s.sessions[other.Key] = other
	s.providers["provider"].Name = "OpenCode"
	catalog := &nativeCatalog{contexts: map[string]int64{"anthropic/sonnet": 2000}}
	s.providers["provider"].catalog = new(atomic.Pointer[nativeCatalog])
	s.providers["provider"].catalog.Store(catalog)

	ctx := context.Background()
	seed := func(row Session, id, at string, input int64, model string) {
		t.Helper()
		record, _ := nativeUsageRecord(usageItem(id, ms(at), input))
		record.Model = model
		if err := ledger.save(ctx, row, nil, []usageRecord{record}); err != nil {
			t.Fatal(err)
		}
	}
	// 23:30 UTC on 1 March is 2 March in Seoul and still 1 March in Los Angeles.
	seed(one, "m1", "2026-03-01T23:30:00Z", 10, "anthropic/sonnet")
	seed(one, "m2", "2026-03-02T12:00:00Z", 20, "anthropic/sonnet")
	seed(child, "c1", "2026-03-02T13:00:00Z", 1000, "openai/gpt")
	seed(other, "o1", "2026-03-03T01:00:00Z", 40, "anthropic/sonnet")
	// A session deleted after it spent tokens, and one in a project that is
	// no longer registered.
	seed(Session{Key: "provider~ses_gone", Provider: "provider", Native: "ses_gone", Project: "other", Workspace: "ws-other", Title: "Gone"},
		"g1", "2026-03-02T05:00:00Z", 50, "anthropic/sonnet")
	seed(Session{Key: "provider~ses_unreg", Provider: "provider", Native: "ses_unreg", Project: "dropped", Workspace: "ws-dropped", Title: "Dropped"},
		"u1", "2026-03-02T05:00:00Z", 60000, "anthropic/sonnet")
	// The previous period (28 Feb).
	seed(other, "o0", "2026-02-28T12:00:00Z", 30, "anthropic/sonnet")
	mux := http.NewServeMux()
	s.usageRoutes(mux)
	return s, mux
}

func usageGET(t *testing.T, mux *http.ServeMux, path string, status int, into any) {
	t.Helper()
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
	if response.Code != status {
		t.Fatalf("%s: %d %s", path, response.Code, response.Body)
	}
	if into == nil {
		return
	}
	reflect.ValueOf(into).Elem().SetZero()
	if json.Unmarshal(response.Body.Bytes(), into) != nil {
		t.Fatalf("%s: %s", path, response.Body)
	}
}

// each turn's total is input + 20 + 3 + 100 + 7
func turnTotal(input int64) int64 { return input + 130 }

func TestUsageSummaryBucketsDaysInTheBrowserZone(t *testing.T) {
	_, mux := usageQueryState(t)
	byDay := func(tz string) map[string]int64 {
		t.Helper()
		var out usageTestSummary
		usageGET(t, mux, "/api/usage/summary?from=2026-03-01&to=2026-03-03&tz="+tz, 200, &out)
		if len(out.Buckets) != 3 {
			t.Fatalf("%s: empty days must be present: %+v", tz, out.Buckets)
		}
		days := map[string]int64{}
		for _, b := range out.Buckets {
			days[b.Key] = b.Total
		}
		return days
	}
	g, m1, m2, c1, o1 := turnTotal(50), turnTotal(10), turnTotal(20), turnTotal(1000), turnTotal(40)
	for _, tc := range []struct {
		tz   string
		want map[string]int64
	}{
		{"UTC", map[string]int64{"2026-03-01": m1, "2026-03-02": g + m2 + c1, "2026-03-03": o1}},
		{"540", map[string]int64{"2026-03-01": 0, "2026-03-02": g + m1 + m2 + c1, "2026-03-03": o1}},
		{"Asia/Seoul", map[string]int64{"2026-03-01": 0, "2026-03-02": g + m1 + m2 + c1, "2026-03-03": o1}},
		{"-480", map[string]int64{"2026-03-01": g + m1, "2026-03-02": m2 + c1 + o1, "2026-03-03": 0}},
	} {
		if got := byDay(tc.tz); !mapsEqual(got, tc.want) {
			t.Fatalf("%s: %v want %v", tc.tz, got, tc.want)
		}
	}
}

func mapsEqual(a, b map[string]int64) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestUsageSummaryTotalsScopeAndBreakdowns(t *testing.T) {
	_, mux := usageQueryState(t)
	var out usageTestSummary
	usageGET(t, mux, "/api/usage/summary?from=2026-03-01&to=2026-03-03&tz=UTC&by=model", 200, &out)
	want := turnTotal(10) + turnTotal(20) + turnTotal(1000) + turnTotal(40) + turnTotal(50)
	if out.Totals.Total != want || out.Totals.Turns != 5 || out.Totals.Sessions != 4 || out.Totals.Cost != 2.5 {
		t.Fatalf("unregistered project counted or child double counted: %+v", out.Totals)
	}
	if out.Totals.Input != 1120 || out.Totals.CacheRead != 500 || out.Totals.CacheWrite != 35 || out.Totals.Reasoning != 15 || out.Totals.Output != 100 {
		t.Fatalf("%+v", out.Totals)
	}
	if out.Previous.Total != turnTotal(30) || out.Previous.Turns != 1 {
		t.Fatalf("previous period: %+v", out.Previous)
	}
	if out.Range.WeekStart != "monday" || out.Range.Bucket != "day" {
		t.Fatalf("%+v", out.Range)
	}
	projects := out.Breakdowns["project"]
	if len(projects) != 2 || projects[0].Key != "one" || projects[0].Label != "First" || projects[0].Total != turnTotal(10)+turnTotal(20)+turnTotal(1000) {
		t.Fatalf("%+v", projects)
	}
	models := out.Breakdowns["model"]
	if len(models) != 2 || models[0].Key != "openai/gpt" || models[1].Turns != 4 {
		t.Fatalf("%+v", models)
	}
	day := out.Buckets[1]
	if len(day.Groups) != 2 || day.Groups[0].Key != "openai/gpt" {
		t.Fatalf("bucket not grouped by model: %+v", day.Groups)
	}
	// Project filter.
	usageGET(t, mux, "/api/usage/summary?from=2026-03-01&to=2026-03-03&project=other", 200, &out)
	if out.Totals.Total != turnTotal(40)+turnTotal(50) || out.Coverage.SessionsTotal != 1 {
		t.Fatalf("%+v %+v", out.Totals, out.Coverage)
	}
}

func TestUsageSummaryWeekAndMonthBuckets(t *testing.T) {
	_, mux := usageQueryState(t)
	var out usageTestSummary
	// 2026-03-01 is a Sunday: its week starts Monday 23 February.
	usageGET(t, mux, "/api/usage/summary?from=2026-03-01&to=2026-03-03&bucket=week", 200, &out)
	if len(out.Buckets) != 2 || out.Buckets[0].Key != "2026-02-23" || out.Buckets[1].Key != "2026-03-02" ||
		out.Buckets[0].Total != turnTotal(10) {
		t.Fatalf("%+v", out.Buckets)
	}
	usageGET(t, mux, "/api/usage/summary?from=2026-02-27&to=2026-03-03&bucket=month", 200, &out)
	if len(out.Buckets) != 2 || out.Buckets[0].Key != "2026-02-01" || out.Buckets[0].Total != turnTotal(30) {
		t.Fatalf("%+v", out.Buckets)
	}
}

func TestUsageQueryValidation(t *testing.T) {
	_, mux := usageQueryState(t)
	for _, q := range []string{
		"from=2026-03-01", "from=2026-03-02&to=2026-03-01", "from=2026/03/01&to=2026-03-02",
		"from=2026-03-01&to=2026-03-02&tz=Local", "from=2026-03-01&to=2026-03-02&tz=../etc/passwd",
		"from=2026-03-01&to=2026-03-02&tz=900", "from=2026-03-01&to=2026-03-02&tz=Mars/Base",
		"from=2026-03-01&to=2026-03-02&bucket=hour", "from=2026-03-01&to=2026-03-02&by=agent",
		"from=2026-03-01&to=2026-03-02&extra=1", "from=2020-01-01&to=2026-03-02",
		"from=2026-03-01&to=2026-03-02&sort=total", "from=2026-03-01&to=2026-03-02&session=" + strings.Repeat("a", 257),
	} {
		usageGET(t, mux, "/api/usage/summary?"+q, 400, nil)
	}
	usageGET(t, mux, "/api/usage/summary?from=2026-03-01&to=2026-03-02&project=dropped", 404, nil)
	for _, q := range []string{"limit=0", "limit=501", "cursor=-1", "cursor=2", "cursor=e30", "sort=price", "order=up", "bucket=day"} {
		usageGET(t, mux, "/api/usage/sessions?from=2026-03-01&to=2026-03-02&"+q, 400, nil)
	}
}

func TestUsageSessionsRollUpChildrenUnderTheirRoot(t *testing.T) {
	s, mux := usageQueryState(t)
	var out usageTestSessions
	usageGET(t, mux, "/api/usage/sessions?from=2026-03-01&to=2026-03-03&tz=UTC", 200, &out)
	keys := []string{}
	for _, r := range out.Rows {
		keys = append(keys, r.Key)
	}
	// Roots by roll-up total: Root (with its child) > Gone > Other.
	want := []string{"provider~ses_one", "provider~ses_child", "provider~ses_gone", "provider~ses_other"}
	if !slices.Equal(keys, want) || out.Roots != 3 {
		t.Fatalf("%v roots=%d", keys, out.Roots)
	}
	root, child, gone := out.Rows[0], out.Rows[1], out.Rows[2]
	if root.Total != turnTotal(10)+turnTotal(20) || root.Turns != 2 || root.Rollup == nil ||
		root.Rollup.Total != root.Total+turnTotal(1000) || root.Rollup.Turns != 3 || root.Descendants != 1 {
		t.Fatalf("root %+v rollup %+v", root, root.Rollup)
	}
	if child.Parent != root.Key || child.Depth != 1 || child.Rollup != nil || !slices.Equal(child.Models, []string{"openai/gpt"}) {
		t.Fatalf("child %+v", child)
	}
	if gone.State != usageStateDeleted || gone.Title != "Gone" || out.Rows[0].State != usageStateLive {
		t.Fatalf("deleted session: %+v", gone)
	}
	// Context window of the latest turn, when the model's limit is known.
	if root.Context == nil || root.Context.Used != turnTotal(20) || root.Context.Limit != 2000 || root.Context.Ratio != float64(turnTotal(20))/2000 {
		t.Fatalf("%+v", root.Context)
	}
	if child.Context == nil || child.Context.Limit != 0 {
		t.Fatalf("unknown limit must not invent one: %+v", child.Context)
	}
	// Paging is by root; a child never lands apart from its root.
	usageGET(t, mux, "/api/usage/sessions?from=2026-03-01&to=2026-03-03&limit=1", 200, &out)
	if len(out.Rows) != 2 || out.Next == "" {
		t.Fatalf("%+v", out)
	}
	usageGET(t, mux, "/api/usage/sessions?from=2026-03-01&to=2026-03-03&limit=1&cursor="+out.Next, 200, &out)
	if len(out.Rows) != 1 || out.Rows[0].Key != "provider~ses_gone" || out.Next == "" {
		t.Fatalf("%+v", out)
	}
	usageGET(t, mux, "/api/usage/sessions?from=2026-03-01&to=2026-03-03&limit=1&cursor="+out.Next, 200, &out)
	if len(out.Rows) != 1 || out.Rows[0].Key != "provider~ses_other" || out.Next != "" {
		t.Fatalf("%+v", out)
	}
	usageGET(t, mux, "/api/usage/sessions?from=2026-03-01&to=2026-03-03&sort=title&order=asc", 200, &out)
	if out.Rows[0].Title != "Gone" || out.Rows[1].Title != "Other" {
		t.Fatalf("%+v", out.Rows)
	}
	// A child whose root has no usage in range still nests under it.
	usageGET(t, mux, "/api/usage/sessions?from=2026-03-02&to=2026-03-02&tz=-480", 200, &out)
	if out.Rows[0].Key != "provider~ses_one" || out.Rows[1].Key != "provider~ses_child" {
		t.Fatalf("%+v", out.Rows)
	}
	// An offline provider's vanished session is unavailable, not deleted.
	s.health["provider"] = Health{}
	usageGET(t, mux, "/api/usage/sessions?from=2026-03-01&to=2026-03-03", 200, &out)
	for _, r := range out.Rows {
		if r.Key == "provider~ses_gone" && r.State != usageStateUnavailable {
			t.Fatalf("%+v", r)
		}
	}
}

func TestUsageCoverageCountsCompleteOwnedWalks(t *testing.T) {
	s, mux := usageQueryState(t)
	var out usageTestSummary
	usageGET(t, mux, "/api/usage/summary?from=2026-03-01&to=2026-03-03", 200, &out)
	if out.Coverage.SessionsTotal != 3 || out.Coverage.SessionsIngested != 0 || !out.Coverage.InProgress ||
		out.Coverage.OldestIngested != ms("2026-02-28T12:00:00Z") || out.Coverage.UpdatedAt == 0 {
		t.Fatalf("%+v", out.Coverage)
	}
	s.mu.Lock()
	row := s.sessions["provider~ses_other"]
	owner := searchOwner(row, "/tmp/other", "")
	s.mu.Unlock()
	if err := s.usage.save(context.Background(), row, &usageProgress{Owner: owner, Complete: true}, nil); err != nil {
		t.Fatal(err)
	}
	usageGET(t, mux, "/api/usage/summary?from=2026-03-01&to=2026-03-03", 200, &out)
	if out.Coverage.SessionsIngested != 1 || !out.Coverage.InProgress || out.Coverage.SessionsOffline != 0 {
		t.Fatalf("%+v", out.Coverage)
	}
	// Sessions that only an offline provider could walk are excluded, not "in progress".
	s.health["provider"] = Health{}
	usageGET(t, mux, "/api/usage/summary?from=2026-03-01&to=2026-03-03", 200, &out)
	if out.Coverage.InProgress || out.Coverage.SessionsOffline != 2 || out.Coverage.SessionsIngested != 1 {
		t.Fatalf("%+v", out.Coverage)
	}
}

func TestUsageLedgerFeatureDeclared(t *testing.T) {
	if !slices.Contains(daemonFeatures, "usage-ledger") || slices.Contains(gatewayFeatures, "usage-ledger") {
		t.Fatal("usage-ledger must be provided by the Daemon and stay optional for the Gateway")
	}
}

func TestProjectUsageReportsUnavailableInsteadOfZero(t *testing.T) {
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/session/ses_one" {
			json.NewEncoder(w).Encode(obj{"data": obj{"id": "ses_one", "tokens": obj{"input": 5.0}, "cost": 0.0}})
			return
		}
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer native.Close()
	s := newState()
	p := &Provider{Config: Config{ID: "provider", Protocol: "v2"}, address: native.URL, client: native.Client()}
	s.providers[p.ID] = p
	s.health[p.ID] = Health{API: true}
	s.projects["one"] = Project{ID: "one", Workspaces: []Workspace{{ID: "ws", Directory: "/tmp/one"}}}
	s.sessions["provider~ses_one"] = Session{Key: "provider~ses_one", Provider: p.ID, Native: "ses_one", Project: "one", Workspace: "ws", Updated: 2}
	s.sessions["provider~ses_bad"] = Session{Key: "provider~ses_bad", Provider: p.ID, Native: "ses_bad", Project: "one", Workspace: "ws", Updated: 1}
	s.sessions["gone~ses_x"] = Session{Key: "gone~ses_x", Provider: "gone", Native: "ses_x", Project: "one", Workspace: "ws"}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/projects/one/usage", nil)
	request.SetPathValue("project", "one")
	s.projectUsage(response, request)
	var out struct{ Sessions []sessionUsageSummary }
	if err := json.Unmarshal(response.Body.Bytes(), &out); err != nil || len(out.Sessions) != 3 {
		t.Fatal(response.Body.String())
	}
	for _, row := range out.Sessions {
		if (row.Key == "provider~ses_one") == row.Unavailable || row.Key == "provider~ses_one" && row.InputTokens != 5 {
			t.Fatalf("%+v", row)
		}
	}
}

// Assistant messages that used no tokens and reported no cost are not turns.
func TestUsageZeroRowsAreNotTurns(t *testing.T) {
	s, mux := usageQueryState(t)
	row := s.sessions["provider~ses_one"]
	zero, _ := nativeUsageRecord(obj{"id": "msg_zero", "type": "assistant", "time": obj{"created": float64(ms("2026-03-02T20:00:00Z"))}})
	if err := s.usage.save(context.Background(), row, nil, []usageRecord{zero}); err != nil {
		t.Fatal(err)
	}
	var out usageTestSummary
	usageGET(t, mux, "/api/usage/summary?from=2026-03-01&to=2026-03-03&tz=UTC", 200, &out)
	if out.Totals.Turns != 5 || out.Buckets[1].Turns != 3 {
		t.Fatalf("zero-usage message counted as a turn: %+v %+v", out.Totals, out.Buckets[1])
	}
	var sessions usageTestSessions
	usageGET(t, mux, "/api/usage/sessions?from=2026-03-01&to=2026-03-03", 200, &sessions)
	if sessions.Rows[0].Turns != 2 || sessions.Rows[0].Context.Used != turnTotal(20) {
		t.Fatalf("zero row changed the session: %+v %+v", sessions.Rows[0].usageMetrics, sessions.Rows[0].Context)
	}
}

// Cost distinguishes "no price reported" from a priced total.
func TestUsagePricedTurnsTellUnpricedFromZero(t *testing.T) {
	s, mux := usageQueryState(t)
	row := s.sessions["provider~ses_other"]
	unpriced := usageItem("msg_free", ms("2026-03-03T02:00:00Z"), 5)
	unpriced["cost"] = 0.0
	record, _ := nativeUsageRecord(unpriced)
	if err := s.usage.save(context.Background(), row, nil, []usageRecord{record}); err != nil {
		t.Fatal(err)
	}
	var out usageTestSummary
	usageGET(t, mux, "/api/usage/summary?from=2026-03-01&to=2026-03-03", 200, &out)
	if out.Totals.Turns != 6 || out.Totals.PricedTurns != 5 || out.Totals.Cost != 2.5 {
		t.Fatalf("%+v", out.Totals)
	}
	usageGET(t, mux, "/api/usage/summary?from=2026-03-03&to=2026-03-03&project=other", 200, &out)
	if out.Totals.PricedTurns != 1 || out.Totals.Turns != 2 {
		t.Fatalf("%+v", out.Totals)
	}
}

// Context use is the session's newest turn even when the range ends earlier.
func TestUsageContextIsTheSessionsNewestTurn(t *testing.T) {
	_, mux := usageQueryState(t)
	var out usageTestSessions
	usageGET(t, mux, "/api/usage/sessions?from=2026-03-01&to=2026-03-01&tz=UTC", 200, &out)
	if len(out.Rows) != 1 || out.Rows[0].Key != "provider~ses_one" || out.Rows[0].Context == nil || out.Rows[0].Context.Used != turnTotal(20) {
		t.Fatalf("%+v", out.Rows)
	}
}

// Keyset paging: a root ingested between page requests does not shift the
// roots that kept their values; context sort puts unknown limits last.
func TestUsageSessionsCursorIsStableUnderIngestion(t *testing.T) {
	s, mux := usageQueryState(t)
	var first, second usageTestSessions
	usageGET(t, mux, "/api/usage/sessions?from=2026-03-01&to=2026-03-03&limit=1", 200, &first)
	// A new session outranks everything before the next page is read.
	big := Session{Key: "provider~ses_big", Provider: "provider", Native: "ses_big", Project: "other", Workspace: "ws-other", Title: "Big"}
	s.sessions[big.Key] = big
	record, _ := nativeUsageRecord(usageItem("b1", ms("2026-03-02T09:00:00Z"), 99999))
	if err := s.usage.save(context.Background(), big, nil, []usageRecord{record}); err != nil {
		t.Fatal(err)
	}
	usageGET(t, mux, "/api/usage/sessions?from=2026-03-01&to=2026-03-03&limit=1&cursor="+first.Next, 200, &second)
	if second.Rows[0].Key != "provider~ses_gone" {
		t.Fatalf("offset-style shift: %+v", second.Rows[0].Key)
	}
	gpt := Session{Key: "provider~ses_gpt", Provider: "provider", Native: "ses_gpt", Project: "other", Workspace: "ws-other", Title: "GPT"}
	s.sessions[gpt.Key] = gpt
	record, _ = nativeUsageRecord(usageItem("g9", ms("2026-03-02T09:00:00Z"), 1))
	record.Model = "openai/gpt"
	if err := s.usage.save(context.Background(), gpt, nil, []usageRecord{record}); err != nil {
		t.Fatal(err)
	}
	for _, order := range []string{"asc", "desc"} {
		var out usageTestSessions
		usageGET(t, mux, "/api/usage/sessions?from=2026-03-01&to=2026-03-03&sort=context&order="+order, 200, &out)
		unknown := false
		for _, r := range out.Rows {
			if r.Depth > 0 {
				continue
			}
			if r.Context == nil || r.Context.Limit == 0 {
				unknown = true
			} else if unknown {
				t.Fatalf("%s: a known limit sorted after an unknown one: %s", order, r.Key)
			}
		}
	}
}

// A summary of one session counts its sub-agents, and is the roll-up that its
// row in the list shows.
func TestUsageSummaryOfOneSession(t *testing.T) {
	_, mux := usageQueryState(t)
	const days = "?from=2026-03-01&to=2026-03-03&session=provider~"
	var out usageTestSummary
	var list usageTestSessions
	usageGET(t, mux, "/api/usage/summary"+days+"ses_one", 200, &out)
	usageGET(t, mux, "/api/usage/sessions"+days+"ses_one", 200, &list)
	if out.Totals.Total != turnTotal(10)+turnTotal(20)+turnTotal(1000) || out.Totals.Sessions != 2 || out.Totals.Total != list.Rows[0].Rollup.Total {
		t.Fatalf("%+v, and the row says %+v", out.Totals, list.Rows[0].Rollup)
	}
	if projects := out.Breakdowns["project"]; len(projects) != 1 || projects[0].Key != "one" || out.Previous.Turns != 0 {
		t.Fatalf("%+v before %+v", projects, out.Previous)
	}
	for session, want := range map[string]struct{ now, before int64 }{
		"ses_child": {now: turnTotal(1000)},
		"ses_other": {turnTotal(40), turnTotal(30)},
		"ses_gone":  {now: turnTotal(50)},
		// Of a Project that is not registered, and one there never was.
		"ses_unreg": {},
		"ses_none":  {},
	} {
		usageGET(t, mux, "/api/usage/summary"+days+session, 200, &out)
		if out.Totals.Total != want.now || out.Previous.Total != want.before {
			t.Errorf("%s: %d and %d before, want %+v", session, out.Totals.Total, out.Previous.Total, want)
		}
	}
	// Both filters hold.
	usageGET(t, mux, "/api/usage/summary"+days+"ses_one&project=other", 200, &out)
	if out.Totals.Turns != 0 {
		t.Fatalf("a session of another Project: %+v", out.Totals)
	}
}

// The ledger may have read a sub-agent before the session that sent it.
func TestUsageOfASessionReadAfterItsSubAgent(t *testing.T) {
	s, mux := usageQueryState(t)
	read := Session{Native: "ses_read", ParentNative: "ses_late", Workspace: "ws-one"}
	s.mu.Lock()
	for _, row := range []*Session{{Native: "ses_late", Workspace: "ws-one"}, &read} {
		row.Key, row.Provider, row.Project = "provider~"+row.Native, "provider", "one"
		s.sessions[row.Key] = *row
	}
	s.mu.Unlock()
	record, _ := nativeUsageRecord(usageItem("r1", ms("2026-03-02T12:00:00Z"), 70))
	if err := s.usage.save(context.Background(), read, nil, []usageRecord{record}); err != nil {
		t.Fatal(err)
	}
	var out usageTestSummary
	usageGET(t, mux, "/api/usage/summary?from=2026-03-01&to=2026-03-03&session=provider~ses_late", 200, &out)
	if out.Totals.Total != turnTotal(70) || out.Coverage.SessionsTotal != 2 {
		t.Fatalf("%+v, read %+v", out.Totals, out.Coverage)
	}
}

// How much of the history has been read is told of the same sessions, also of a
// sub-agent the ledger has nothing of yet.
func TestUsageCoverageOfOneSession(t *testing.T) {
	s, mux := usageQueryState(t)
	var out usageTestSummary
	coverage := func(session string) usageCoverage {
		t.Helper()
		usageGET(t, mux, "/api/usage/summary?from=2026-03-01&to=2026-03-03&session=provider~"+session, 200, &out)
		return out.Coverage
	}
	if c := coverage("ses_one"); c.SessionsTotal != 2 || c.SessionsIngested != 0 || !c.InProgress || c.OldestIngested != ms("2026-03-01T23:30:00Z") || c.UpdatedAt == 0 {
		t.Fatalf("%+v", c)
	}
	s.mu.Lock()
	for _, row := range []Session{
		{Native: "ses_new", ParentNative: "ses_child", Workspace: "ws-one"},
		// Not nested there: put away, and in another folder.
		{Native: "ses_put", ParentNative: "ses_child", Workspace: "ws-one", Archived: true},
		{Native: "ses_far", ParentNative: "ses_child", Workspace: "ws-two"},
		// Its folder went to another Project, which the row of the first does not say yet.
		{Native: "ses_left", Project: "other", Workspace: "ws-one"},
		{Native: "ses_moved", ParentNative: "ses_left", Workspace: "ws-one"},
		// Each says that the other sent it.
		{Native: "ses_a", ParentNative: "ses_b", Workspace: "ws-one"},
		{Native: "ses_b", ParentNative: "ses_a", Workspace: "ws-one"},
	} {
		row.Key, row.Provider, row.Project = "provider~"+row.Native, "provider", cmp.Or(row.Project, "one")
		s.sessions[row.Key] = row
	}
	one := s.projects["one"]
	one.Workspaces = append(one.Workspaces, Workspace{ID: "ws-two", Directory: "/tmp/two"})
	s.projects["one"] = one
	rows := []Session{s.sessions["provider~ses_one"], s.sessions["provider~ses_child"], s.sessions["provider~ses_other"]}
	s.mu.Unlock()
	for session, want := range map[string]int{"ses_one": 3, "ses_child": 2, "ses_new": 1, "ses_a": 2, "ses_left": 0, "ses_moved": 1, "ses_none": 0} {
		if c := coverage(session); c.SessionsTotal != want {
			t.Errorf("%s with its sub-agents: %+v, want %d", session, c, want)
		}
	}
	for _, row := range rows {
		if err := s.usage.save(context.Background(), row, &usageProgress{Owner: searchOwner(row, s.projects[row.Project].Workspaces[0].Directory, ""), Complete: true}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if c := coverage("ses_one"); c.SessionsIngested != 2 || !c.InProgress {
		t.Fatalf("the sub-agent is still to be read: %+v", c)
	}
	if c := coverage("ses_other"); c.SessionsTotal != 1 || c.SessionsIngested != 1 || c.InProgress {
		t.Fatalf("what is still to be read elsewhere does not matter: %+v", c)
	}
}

// One session's row (with its sub-agents' roll-up) without the whole list.
func TestUsageSessionsFilterToOneSession(t *testing.T) {
	_, mux := usageQueryState(t)
	var out usageTestSessions
	usageGET(t, mux, "/api/usage/sessions?from=2026-03-01&to=2026-03-03&session=provider~ses_one", 200, &out)
	if len(out.Rows) != 2 || out.Rows[0].Key != "provider~ses_one" || out.Rows[0].Rollup == nil || out.Rows[1].Depth != 1 || out.Next != "" {
		t.Fatalf("%+v", out)
	}
	usageGET(t, mux, "/api/usage/sessions?from=2026-03-01&to=2026-03-03&session=provider~ses_child", 200, &out)
	if len(out.Rows) != 1 || out.Rows[0].Key != "provider~ses_child" || out.Rows[0].Depth != 0 {
		t.Fatalf("%+v", out)
	}
	usageGET(t, mux, "/api/usage/sessions?from=2026-03-01&to=2026-03-03&session=provider~ses_unreg", 200, &out)
	if len(out.Rows) != 0 {
		t.Fatalf("unregistered session leaked: %+v", out)
	}
}
