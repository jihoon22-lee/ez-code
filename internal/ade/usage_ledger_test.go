package ade

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// usageItem is a V2 assistant row with deterministic non-zero usage.
func usageItem(id string, created int64, input int64) obj {
	return obj{
		"id": id, "type": "assistant", "agent": "build",
		"time":   obj{"created": float64(created), "completed": float64(created + 900)},
		"model":  obj{"id": "sonnet", "providerID": "anthropic", "variant": "high"},
		"tokens": obj{"input": float64(input), "output": 20.0, "reasoning": 3.0, "cache": obj{"read": 100.0, "write": 7.0}},
		"cost":   0.5,
	}
}

// fakeUsageNative serves two pages (newest first) for ses_one: 100 assistant
// rows on the head page and one older row behind the "old-page" cursor.
type fakeUsageNative struct {
	mu        sync.Mutex
	head      []obj
	old       []obj
	requested []string
}

func (f *fakeUsageNative) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cursor := r.URL.Query().Get("cursor")
	f.requested = append(f.requested, r.URL.Path+"?"+cursor)
	if !strings.HasSuffix(r.URL.Path, "/ses_one/message") {
		json.NewEncoder(w).Encode(obj{"data": []obj{}, "cursor": obj{}})
		return
	}
	if cursor == "old-page" {
		json.NewEncoder(w).Encode(obj{"data": f.old, "cursor": obj{}})
		return
	}
	next := obj{}
	if len(f.old) > 0 {
		next["next"] = "old-page"
	}
	// Native returns the newest first with order=desc.
	page := make([]obj, len(f.head))
	for i, item := range f.head {
		page[len(f.head)-1-i] = item
	}
	json.NewEncoder(w).Encode(obj{"data": page, "cursor": next})
}

func newFakeUsageNative() *fakeUsageNative {
	f := &fakeUsageNative{}
	for i := range maxHistoryLimit {
		f.head = append(f.head, usageItem(fmt.Sprintf("msg_%03d", i+1), 1_700_000_000_000+int64(i)*1000, 10))
	}
	f.old = []obj{usageItem("msg_000", 1_699_000_000_000, 10), {"id": "msg_user", "type": "user", "time": obj{"created": 1.0}}}
	return f
}

func openUsageTestDB(t *testing.T, path string) (*sql.DB, *usageLedger) {
	t.Helper()
	db, err := sql.Open("sqlite3", sqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	applyTestStoreSchema(t, db)
	ledger, err := initUsageLedger(db)
	if err != nil {
		t.Fatal(err)
	}
	return db, ledger
}

type ledgerSum struct {
	rows                                         int
	input, output, reasoning, cacheRead, cacheWr int64
	cost                                         float64
}

func sumLedger(t *testing.T, db *sql.DB, session string) ledgerSum {
	t.Helper()
	var s ledgerSum
	err := db.QueryRow(`SELECT count(*),coalesce(sum(input),0),coalesce(sum(output),0),coalesce(sum(reasoning),0),
		coalesce(sum(cache_read),0),coalesce(sum(cache_write),0),coalesce(sum(cost),0) FROM usage_ledger WHERE session=?`, session).
		Scan(&s.rows, &s.input, &s.output, &s.reasoning, &s.cacheRead, &s.cacheWr, &s.cost)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestUsageRecordMapsNativeFieldsKeepingZeros(t *testing.T) {
	record, ok := nativeUsageRecord(usageItem("msg_a", 5000, 11))
	if !ok || record.Model != "anthropic/sonnet" || record.Variant != "high" || record.Agent != "build" ||
		record.Created != 5000 || record.Completed != 5900 || record.Input != 11 || record.Output != 20 ||
		record.Reasoning != 3 || record.CacheRead != 100 || record.CacheWrite != 7 || record.Total != 141 || record.Cost != 0.5 {
		t.Fatalf("%+v", record)
	}
	zero, ok := nativeUsageRecord(obj{"id": "msg_z", "type": "assistant", "time": obj{"created": 7.0}, "tokens": obj{}, "cost": 0.0})
	if !ok || zero.Total != 0 {
		t.Fatalf("zero-usage turn dropped: %+v %v", zero, ok)
	}
	for _, item := range []obj{
		{"id": "msg_u", "type": "user", "time": obj{"created": 7.0}},
		{"id": "msg_i", "type": "idle", "outcome": "succeeded"},
		{"id": "../x", "type": "assistant", "time": obj{"created": 7.0}},
		{"id": "msg_t", "type": "assistant"},
	} {
		if _, ok := nativeUsageRecord(item); ok {
			t.Fatalf("recorded %v", item)
		}
	}
	// A message updated within a page keeps the last copy only.
	records := nativeUsageRecords([]obj{usageItem("msg_a", 1, 1), usageItem("msg_a", 1, 9)})
	if len(records) != 1 || records[0].Input != 9 {
		t.Fatal(records)
	}
}

func TestUsageLedgerResumesAcrossRestartWithoutDoubleCounting(t *testing.T) {
	fake := newFakeUsageNative()
	s, _ := historyTestState(t, "v2", fake.handler)
	path := filepath.Join(t.TempDir(), "projects.sqlite")
	db, ledger := openUsageTestDB(t, path)
	s.usage = ledger
	ctx := context.Background()
	key := "provider~ses_one"

	if ok, err := s.ingestUsagePage(ctx, key, usageProgress{}); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if got := sumLedger(t, db, key); got.rows != 100 || got.input != 1000 {
		t.Fatalf("first page: %+v", got)
	}
	// Restart: a new connection resumes from the saved cursor.
	db.Close()
	db, ledger = openUsageTestDB(t, path)
	defer db.Close()
	s.usage = ledger
	progress, err := ledger.loadProgress(ctx)
	if err != nil {
		t.Fatal(err)
	}
	prev := progress[key]
	if prev.Cursor.Native != "old-page" || prev.Complete || prev.Owner == "" {
		t.Fatalf("%+v", prev)
	}
	if ok, err := s.ingestUsagePage(ctx, key, prev); !ok || err != nil {
		t.Fatal(ok, err)
	}
	progress, _ = ledger.loadProgress(ctx)
	if !progress[key].Complete || progress[key].Newest != "msg_100" {
		t.Fatalf("%+v", progress[key])
	}
	want := ledgerSum{rows: 101, input: 1010, output: 2020, reasoning: 303, cacheRead: 10100, cacheWr: 707, cost: 50.5}
	if got := sumLedger(t, db, key); got != want {
		t.Fatalf("after walk %+v", got)
	}
	// Nothing changed: no Native read.
	before := len(fake.requested)
	if ok, err := s.ingestUsagePage(ctx, key, progress[key]); ok || err != nil || len(fake.requested) != before {
		t.Fatal("complete, unchanged session was read again")
	}
	// A browser history read and a head re-read of the same rows upsert.
	s.recordUsagePage(key, fake.head, historyCursor{Native: "old-page"})
	waitFor(t, func() bool { return len(s.usage.reads) == 0 })
	if ok, err := s.ingestUsageHead(ctx, key); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if got := sumLedger(t, db, key); got != want {
		t.Fatalf("re-read double counted: %+v", got)
	}
	// A new turn changes the session; the re-walk stops at the old newest.
	fake.mu.Lock()
	fake.head = append(fake.head[1:], usageItem("msg_101", 1_700_000_500_000, 1000))
	fake.mu.Unlock()
	s.mu.Lock()
	row := s.sessions[key]
	row.Updated = 99
	s.sessions[key] = row
	s.mu.Unlock()
	if ok, err := s.ingestUsagePage(ctx, key, progress[key]); !ok || err != nil {
		t.Fatal(ok, err)
	}
	progress, _ = ledger.loadProgress(ctx)
	if !progress[key].Complete || progress[key].Newest != "msg_101" {
		t.Fatalf("re-walk did not stop at the previous head: %+v", progress[key])
	}
	if got := sumLedger(t, db, key); got.rows != 102 || got.input != 2010 {
		t.Fatalf("new turn: %+v", got)
	}
}

func waitFor(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestUsageIngestsAtRunCompletion(t *testing.T) {
	fake := newFakeUsageNative()
	fake.old = nil
	s, _ := historyTestState(t, "v2", fake.handler)
	db, ledger := openUsageTestDB(t, filepath.Join(t.TempDir(), "projects.sqlite"))
	defer db.Close()
	s.usage = ledger
	key := "provider~ses_one"
	s.mu.Lock()
	row := s.sessions[key]
	row.Status = "running"
	row.Title = "Run"
	s.sessions[key] = row
	s.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.backfillUsage(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	time.Sleep(50 * time.Millisecond)
	if got := sumLedger(t, db, key); got.rows != 0 {
		t.Fatalf("running session was ingested: %+v", got)
	}
	p := s.providers["provider"].inWorkspace("one", Workspace{ID: "ws-one", Directory: "/tmp/one"})
	s.mu.Lock()
	s.saveSession(p, key, obj{"id": "ses_one", "title": "Run", "time": obj{"updated": 5.0}}, "idle", nil)
	s.mu.Unlock()
	waitFor(t, func() bool { return sumLedger(t, db, key).rows == 100 })
	var title string
	if err := db.QueryRow("SELECT title FROM usage_sessions WHERE session=?", key).Scan(&title); err != nil || title != "Run" {
		t.Fatal(title, err)
	}
}

func TestUsageSkipsUnregisteredAndOfflineSessions(t *testing.T) {
	fake := newFakeUsageNative()
	s, _ := historyTestState(t, "v2", fake.handler)
	db, ledger := openUsageTestDB(t, filepath.Join(t.TempDir(), "projects.sqlite"))
	defer db.Close()
	s.usage = ledger
	ctx := context.Background()
	s.health["provider"] = Health{}
	if ok, err := s.ingestUsagePage(ctx, "provider~ses_one", usageProgress{}); ok || err != nil || len(fake.requested) != 0 {
		t.Fatal("offline provider was read")
	}
	s.health["provider"] = Health{API: true}
	delete(s.projects, "one")
	if ok, err := s.ingestUsagePage(ctx, "provider~ses_one", usageProgress{}); ok || err != nil || len(fake.requested) != 0 {
		t.Fatal("unregistered workspace was read")
	}
}

// A v0.6.2 database gains only new tables: existing schema, data and
// user_version are untouched, and the old initialisers still open it.
func TestUsageLedgerMigrationKeepsV062DatabaseOpenable(t *testing.T) {
	root := t.TempDir()
	registry, _, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	db := registry.db
	// A v0.6.2 database has no usage tables yet.
	for _, table := range []string{"usage_ledger", "usage_sessions"} {
		if _, err = db.Exec("DROP TABLE " + table); err != nil {
			t.Fatal(err)
		}
	}
	oldInit := func() {
		t.Helper()
		if _, err := initMessageSearchIndex(db); err != nil {
			t.Fatal(err)
		}
	}
	oldInit()
	if _, err = db.Exec("INSERT INTO session_messages_index(session,message_id,project,body,updated) VALUES('k','m','p','kept',1)"); err != nil {
		t.Fatal(err)
	}
	schema := func() (string, int) {
		t.Helper()
		var version int
		if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
			t.Fatal(err)
		}
		rows, err := db.Query("SELECT type||' '||name||' '||coalesce(sql,'') FROM sqlite_master WHERE name NOT LIKE '%usage%' ORDER BY name")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var line string
			rows.Scan(&line)
			out = append(out, line)
		}
		return strings.Join(out, "\n"), version
	}
	beforeSchema, beforeVersion := schema()
	if err = applyStoreSchema(db, ""); err != nil {
		t.Fatal(err)
	}
	ledger, err := initUsageLedger(db)
	if err != nil {
		t.Fatal(err)
	}
	row := Session{Key: "provider~ses_x", Project: "p", Workspace: "w", Provider: "provider", Native: "ses_x"}
	record, _ := nativeUsageRecord(usageItem("msg_x", 10, 5))
	if err = ledger.save(context.Background(), row, nil, []usageRecord{record}); err != nil {
		t.Fatal(err)
	}
	afterSchema, afterVersion := schema()
	if afterSchema != beforeSchema || afterVersion != beforeVersion {
		t.Fatalf("existing schema changed:\n%s\n---\n%s", beforeSchema, afterSchema)
	}
	// Reopen as the old release would, then as this one again.
	oldInit()
	var body string
	if err = db.QueryRow("SELECT body FROM session_messages_index WHERE session='k'").Scan(&body); err != nil || body != "kept" {
		t.Fatal(body, err)
	}
	if _, err = initUsageLedger(db); err != nil {
		t.Fatal(err)
	}
	if got := sumLedger(t, db, row.Key); got.rows != 1 || got.input != 5 {
		t.Fatalf("%+v", got)
	}
	db.Close()
	if registry, _, err = openProjects(root, ""); err != nil {
		t.Fatal(err)
	}
	registry.db.Close()
}

// A row read while its message was still running must never replace the
// completed row, whatever order the writes commit in.
func TestUsageIncompleteRowNeverReplacesCompletedRow(t *testing.T) {
	db, ledger := openUsageTestDB(t, filepath.Join(t.TempDir(), "projects.sqlite"))
	defer db.Close()
	ctx := context.Background()
	row := Session{Key: "provider~ses_one", Provider: "provider", Native: "ses_one", Project: "one", Workspace: "ws"}
	partial := usageItem("msg_100", 5000, 990)
	partial["time"] = obj{"created": 5000.0}
	partial["tokens"] = obj{"input": 990.0, "output": 1.0}
	final := usageItem("msg_100", 5000, 1000)
	save := func(item obj) {
		t.Helper()
		record, _ := nativeUsageRecord(item)
		if err := ledger.save(ctx, row, nil, []usageRecord{record}); err != nil {
			t.Fatal(err)
		}
	}
	save(partial)
	if got := sumLedger(t, db, row.Key); got.input != 990 || got.output != 1 {
		t.Fatalf("partial row not stored: %+v", got)
	}
	save(final)
	save(partial) // a browser read that started before the run ended commits late
	if got := sumLedger(t, db, row.Key); got.rows != 1 || got.input != 1000 || got.output != 20 || got.cacheRead != 100 {
		t.Fatalf("completed row regressed: %+v", got)
	}
	// A later completed observation (e.g. Native corrected it) still applies.
	save(usageItem("msg_100", 5000, 1001))
	if got := sumLedger(t, db, row.Key); got.input != 1001 {
		t.Fatalf("completed row not updated: %+v", got)
	}
	// The browser-read path goes through the same guard.
	s := newState()
	s.usage = ledger
	s.sessions[row.Key] = row
	s.recordUsagePage(row.Key, []obj{partial}, historyCursor{})
	deadline := time.Now().Add(5 * time.Second)
	for len(ledger.reads) > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	s.background.Wait()
	if got := sumLedger(t, db, row.Key); got.input != 1001 {
		t.Fatalf("browser read regressed the completed row: %+v", got)
	}
}

// One session Native cannot serve must not stop the walk of the sessions
// after it, and coverage must report it instead of "in progress" forever.
func TestUsageUnreadableSessionDoesNotBlockOthers(t *testing.T) {
	defer func(base time.Duration) { usageRetryBase = base }(usageRetryBase)
	usageRetryBase = 5 * time.Millisecond
	fake := newFakeUsageNative()
	var bad atomic.Int32
	s, _ := historyTestState(t, "v2", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "ses_aaa") {
			bad.Add(1)
			http.Error(w, "corrupt", http.StatusInternalServerError)
			return
		}
		fake.handler(w, r)
	})
	db, ledger := openUsageTestDB(t, filepath.Join(t.TempDir(), "projects.sqlite"))
	defer db.Close()
	s.usage = ledger
	s.sessions["provider~ses_aaa"] = Session{Key: "provider~ses_aaa", Provider: "provider", Native: "ses_aaa", Project: "one", Workspace: "ws-one"}
	mux := http.NewServeMux()
	s.usageRoutes(mux)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.backfillUsage(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	waitFor(t, func() bool { return sumLedger(t, db, "provider~ses_one").rows == 101 })
	var out usageTestSummary
	waitFor(t, func() bool {
		usageGET(t, mux, "/api/usage/summary?from=2023-11-01&to=2023-11-30", 200, &out)
		return !out.Coverage.InProgress
	})
	if out.Coverage.SessionsUnreadable != 1 || out.Coverage.SessionsIngested != 2 || out.Coverage.SessionsTotal != 3 {
		t.Fatalf("%+v", out.Coverage)
	}
	// It is still retried later, with a growing delay, and recovers.
	tries := bad.Load()
	time.Sleep(30 * time.Millisecond)
	if bad.Load()-tries > 3 {
		t.Fatalf("no back-off: %d reads in 30ms", bad.Load()-tries)
	}
	s.mu.Lock()
	delete(s.sessions, "provider~ses_aaa")
	s.sessions["provider~ses_aaa"] = Session{Key: "provider~ses_aaa", Provider: "provider", Native: "ses_one", Project: "one", Workspace: "ws-one"}
	s.mu.Unlock()
	waitFor(t, func() bool {
		usageGET(t, mux, "/api/usage/summary?from=2023-11-01&to=2023-11-30", 200, &out)
		return out.Coverage.SessionsUnreadable == 0 && out.Coverage.SessionsIngested == 3
	})
}

// The SSE status path (not only the REST reconcile) marks a finished run.
func TestUsageMarksDirtyWhenSSEStatusLeavesRunning(t *testing.T) {
	s, _ := historyTestState(t, "v2", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	db, ledger := openUsageTestDB(t, filepath.Join(t.TempDir(), "projects.sqlite"))
	defer db.Close()
	s.usage = ledger
	key := "provider~ses_one"
	p := s.providers["provider"]
	s.nativeEvent(context.Background(), p, obj{"type": "session.execution.started", "data": obj{"sessionID": "ses_one"}})
	if len(ledger.takeDirty()) != 0 {
		t.Fatal("a starting run marked the session dirty")
	}
	s.nativeEvent(context.Background(), p, obj{"type": "session.execution.succeeded", "data": obj{"sessionID": "ses_one"}})
	if dirty := ledger.takeDirty(); !dirty[key] {
		t.Fatalf("finished run not marked: %v", dirty)
	}
}

// forkNative mirrors what both pinned binaries returned for a fork (recorded
// live, see the Phase 7 report): the fork's info carries
// fork{sessionID, boundary{type:"through", messageID}} and its own later
// time.created; its history repeats the source's messages under new IDs with
// the source's tokens, cost and time.created unchanged.
func forkNative(created int64, copied []obj, own []obj) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/ses_fork/message"):
			page := append(append([]obj{}, own...), copied...)
			json.NewEncoder(w).Encode(obj{"data": page, "cursor": obj{}})
		case strings.HasSuffix(r.URL.Path, "/ses_fork"):
			json.NewEncoder(w).Encode(obj{"data": obj{"id": "ses_fork", "time": obj{"created": float64(created)},
				"fork": obj{"sessionID": "ses_one", "boundary": obj{"type": "through", "messageID": "msg_src_idle"}}}})
		case strings.HasSuffix(r.URL.Path, "/ses_one/message"):
			json.NewEncoder(w).Encode(obj{"data": []obj{usageItem("msg_src_2", 2000, 20), usageItem("msg_src_1", 1000, 10)}, "cursor": obj{}})
		case strings.HasSuffix(r.URL.Path, "/ses_one") || strings.HasSuffix(r.URL.Path, "/ses_other"):
			json.NewEncoder(w).Encode(obj{"data": obj{"id": "x", "time": obj{"created": 1.0}}})
		default:
			json.NewEncoder(w).Encode(obj{"data": []obj{}, "cursor": obj{}})
		}
	}
}

// A fork's copied history was spent once, in the source session: it must not
// count again in the fork, whichever path reads the fork first.
func TestUsageForkCountsOnlyItsOwnTurns(t *testing.T) {
	copied := []obj{usageItem("msg_copy_5", 2000, 20), usageItem("msg_copy_4", 1000, 10)}
	own := []obj{usageItem("msg_new", 9000, 500)}
	s, _ := historyTestState(t, "v2", forkNative(5000, copied, nil))
	db, ledger := openUsageTestDB(t, filepath.Join(t.TempDir(), "projects.sqlite"))
	defer db.Close()
	s.usage = ledger
	fork := Session{Key: "provider~ses_fork", Provider: "provider", Native: "ses_fork", Project: "one", Workspace: "ws-one", Title: "Fork"}
	s.sessions[fork.Key] = fork
	ctx := context.Background()

	// A browser reads the fork before the sweep knows it is a fork.
	s.recordUsagePage(fork.Key, copied, historyCursor{})
	waitFor(t, func() bool { return len(s.usage.reads) == 0 })
	if got := sumLedger(t, db, fork.Key); got.rows != 0 {
		t.Fatalf("copied history stored before the fork was known: %+v", got)
	}
	for _, key := range []string{"provider~ses_one", fork.Key} {
		if ok, err := s.ingestUsagePage(ctx, key, usageProgress{}); !ok || err != nil {
			t.Fatal(key, ok, err)
		}
	}
	if got := sumLedger(t, db, fork.Key); got.rows != 0 {
		t.Fatalf("fork counted copied history: %+v", got)
	}
	if got := sumLedger(t, db, "provider~ses_one"); got.rows != 2 || got.input != 30 {
		t.Fatalf("source: %+v", got)
	}
	// The fork's own turn counts; a head re-read and a browser read of the
	// whole page add nothing copied.
	s2, _ := historyTestState(t, "v2", forkNative(5000, copied, own))
	s.providers["provider"].address = s2.providers["provider"].address
	s.providers["provider"].client = s2.providers["provider"].client
	if ok, err := s.ingestUsageHead(ctx, fork.Key); !ok || err != nil {
		t.Fatal(ok, err)
	}
	s.recordUsagePage(fork.Key, append(append([]obj{}, own...), copied...), historyCursor{})
	waitFor(t, func() bool { return len(s.usage.reads) == 0 })
	if got := sumLedger(t, db, fork.Key); got.rows != 1 || got.input != 500 {
		t.Fatalf("fork's own turn: %+v", got)
	}
	// The session row says it is a fork of the source.
	mux := http.NewServeMux()
	s.usageRoutes(mux)
	var out usageTestSessions
	usageGET(t, mux, "/api/usage/sessions?from=1970-01-01&to=1970-01-02", 200, &out)
	found := false
	for _, r := range out.Rows {
		if r.Key == fork.Key {
			found = r.Fork == "provider~ses_one"
		}
	}
	if !found {
		t.Fatalf("fork not marked: %+v", out.Rows)
	}
}
