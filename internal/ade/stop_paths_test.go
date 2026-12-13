package ade

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// refuseWrites makes every write to this one disposable database fail, as a
// full disk or a store that turned read-only does: its single connection is
// told to accept queries only. Reads keep working. The returned function
// lets writes through again.
func refuseWrites(t *testing.T, db *sql.DB) func() {
	t.Helper()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA query_only=ON"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE refuse_writes_probe(x)"); err == nil {
		t.Fatal("the store still takes writes")
	}
	restore := func() {
		if _, err := db.Exec("PRAGMA query_only=OFF"); err != nil {
			t.Errorf("let writes through again: %v", err)
		}
	}
	t.Cleanup(restore)
	return restore
}

func storedWatermark(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	var n int64
	if err := db.QueryRow("SELECT watermark FROM release_activity WHERE id=1").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// What a user reaches for when a run has gone wrong must not depend on the
// store taking one more row. Everything else is still refused before its
// handler runs, and an update's freeze refuses the stop requests too.
func TestStopRequestsAreAdmittedWhenTheStoreCannotBeWritten(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "registry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	applyTestStoreSchema(t, db)
	admission, err := openReleaseAdmission(db)
	if err != nil {
		t.Fatal(err)
	}
	var unsaved atomic.Int32
	admission.unsaved = func(error) { unsaved.Add(1) }
	mux := http.NewServeMux()
	for _, pattern := range []string{
		"POST /api/sessions/{key}/interrupt",
		"POST /api/sessions/{key}/jobs/{job}/cancel",
		"POST /api/sessions/{key}/attention/{kind}/{id}",
		"POST /api/providers/{id}/{action}",
		"DELETE /api/workspaces/{workspace}/terminals/{terminal}",
		"POST /api/sessions/{key}/prompt",
		"POST /api/projects",
		"DELETE /api/projects/{project}",
		"POST /ipc/update/admission",
	} {
		if pattern == "POST /ipc/update/admission" {
			mux.HandleFunc(pattern, admission.change)
			continue
		}
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	}
	handler := admission.wrap(mux)
	send := func(method, path, body string) int {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec.Code
	}
	stops := [][2]string{
		{"POST", "/api/sessions/p~ses_a/interrupt"},
		{"POST", "/api/sessions/p~ses_a/jobs/job_1/cancel"},
		{"POST", "/api/sessions/p~ses_a/attention/permission/per_1"},
		{"POST", "/api/providers/p/stop"},
		{"DELETE", "/api/workspaces/w/terminals/t"},
	}
	others := [][2]string{
		{"POST", "/api/sessions/p~ses_a/prompt"},
		{"POST", "/api/providers/p/start"},
		{"POST", "/api/providers/p/restart"},
		{"POST", "/api/projects"},
		{"DELETE", "/api/projects/x"},
	}
	restore := refuseWrites(t, db)
	for _, req := range stops {
		if got := send(req[0], req[1], "{}"); got != http.StatusNoContent {
			t.Errorf("%s %s with an unwritable store: %d, want 204", req[0], req[1], got)
		}
	}
	for _, req := range others {
		if got := send(req[0], req[1], "{}"); got != http.StatusServiceUnavailable {
			t.Errorf("%s %s with an unwritable store: %d, want 503", req[0], req[1], got)
		}
	}
	if got := unsaved.Load(); got != int32(len(stops)) {
		t.Errorf("%d admitted requests were reported as unsaved, want %d", got, len(stops))
	}
	// Each request counted, whether or not it was saved, so a rollback that
	// compares this number does not take the registry back over them.
	if got, want := admission.watermark.Load(), int64(len(stops)+len(others)); got != want {
		t.Errorf("watermark in memory = %d, want %d", got, want)
	}
	if got := storedWatermark(t, db); got != 0 {
		t.Errorf("watermark on disk = %d with writes refused", got)
	}
	restore()
	if got := send("POST", "/api/projects", "{}"); got != http.StatusNoContent {
		t.Fatalf("a request after the store recovered: %d", got)
	}
	if got, want := storedWatermark(t, db), admission.watermark.Load(); got != want {
		t.Errorf("watermark on disk = %d after the store recovered, want %d", got, want)
	}
	token := strings.Repeat("a", 64)
	if got := send("POST", "/ipc/update/admission", `{"action":"freeze","token":"`+token+`"}`); got != http.StatusNoContent {
		t.Fatalf("freeze: %d", got)
	}
	for _, req := range stops {
		if got := send(req[0], req[1], "{}"); got != http.StatusServiceUnavailable {
			t.Errorf("%s %s during an update: %d, want 503", req[0], req[1], got)
		}
	}
}

// stopHarness is one session on a fake Native behind the Daemon's own
// admission and routes.
type stopHarness struct {
	s       *State
	handler http.Handler
	ws      Workspace
	project Project
	calls   chan string
}

func newStopHarness(t *testing.T, native http.HandlerFunc) *stopHarness {
	t.Helper()
	return newStopHarnessAt(t, t.TempDir(), native)
}

// newStopHarnessAt keeps the registry in root.
func newStopHarnessAt(t *testing.T, root string, native http.HandlerFunc) *stopHarness {
	t.Helper()
	s := newState()
	reg, projects, err := openProjects(root, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.db.Close() })
	s.registry = reg
	h := &stopHarness{s: s, project: projects[0], ws: projects[0].Workspaces[0], calls: make(chan string, 16)}
	s.projects[h.project.ID] = h.project
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			h.calls <- r.Method + " " + r.URL.Path
		}
		native(w, r)
	}))
	t.Cleanup(server.Close)
	p := &Provider{Config: Config{ID: "p", Protocol: "v2", Profile: t.TempDir()}, epoch: "gen", address: server.URL, client: server.Client(), exited: make(chan struct{})}
	s.providers["p"] = p
	s.controls = map[string]*providerControl{"p": {config: p.Config, lifecycle: "running"}}
	s.health["p"] = Health{Process: true, API: true, Stream: true}
	s.sessions["p~ses_a"] = Session{Key: "p~ses_a", Provider: "p", Native: "ses_a", Project: h.project.ID, Workspace: h.ws.ID}
	admission, err := openReleaseAdmission(reg.db)
	if err != nil {
		t.Fatal(err)
	}
	admission.refused = s.store.writeRefused
	mux := http.NewServeMux()
	s.stopRoutes(context.Background(), mux, s.sessionLookup)
	s.attentionRoutes(mux, context.Background())
	// A change that is not a stop, standing in for all the others.
	mux.HandleFunc("POST /api/projects", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	h.handler = admission.wrap(mux)
	return h
}

func (h *stopHarness) post(path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	h.handler.ServeHTTP(rec, req)
	return rec
}

func (h *stopHarness) sent(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-h.calls:
		if got != want {
			t.Fatalf("Native received %s, want %s", got, want)
		}
	default:
		t.Fatalf("Native did not receive %s", want)
	}
}

func TestAnInterruptReachesTheProviderWhenTheStoreCannotBeWritten(t *testing.T) {
	h := newStopHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/session/ses_a/interrupt" {
			t.Errorf("unexpected Native call %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	refuseWrites(t, h.s.registry.db)
	if rec := h.post("/api/sessions/p~ses_a/interrupt", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("interrupt: %d %s", rec.Code, rec.Body)
	}
	h.sent(t, "POST /api/session/ses_a/interrupt")
}

// The delivery row exists so an answer whose fate is unknown is not sent
// twice by a later Daemon. When it cannot be written the answer still goes
// out once: this Daemon remembers it, and Native refuses a second answer to
// the same request.
func TestAnAnswerIsSentOnceWhenItsDeliveryCannotBeRecorded(t *testing.T) {
	var h *stopHarness
	h = newStopHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session/ses_a":
			writeJSON(w, obj{"data": obj{"id": "ses_a", "location": obj{"directory": h.ws.Directory}}})
		case "/api/permission/request":
			writeJSON(w, obj{"data": []obj{{"id": "per_1", "sessionID": "ses_a", "action": "bash", "resources": []string{"rm -rf build"}}}})
		case "/api/form":
			writeJSON(w, obj{"data": []obj{}})
		case "/api/session/ses_a/permission/per_1/reply":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected Native call %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	scope := h.s.providers["p"].inWorkspace(h.project.ID, h.ws)
	requests, err := scope.attentionRequests(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h.s.syncAttention(scope, requests, true, nil)
	key := attentionKey{"p~ses_a", "permission", "per_1"}
	body := `{"epoch":"gen","version":"` + h.s.inbox[key].Version + `","action":"reject"}`
	refuseWrites(t, h.s.registry.db)
	if rec := h.post("/api/sessions/p~ses_a/attention/permission/per_1", body); rec.Code != http.StatusNoContent {
		t.Fatalf("answer: %d %s", rec.Code, rec.Body)
	}
	h.sent(t, "POST /api/session/ses_a/permission/per_1/reply")
	if rec := h.post("/api/sessions/p~ses_a/attention/permission/per_1", body); rec.Code != http.StatusConflict {
		t.Fatalf("the same answer again: %d %s", rec.Code, rec.Body)
	}
	select {
	case got := <-h.calls:
		t.Fatalf("Native received a second %s", got)
	default:
	}
}

// Stopping must end the process even when neither the session summary nor
// the decision to stay stopped can be saved. The answer says what was lost.
func TestAProviderStopsWhenItsRecordCannotBeSaved(t *testing.T) {
	h := newRestartHarness(t, nil, nil)
	pid, epoch := h.running()
	restore := refuseWrites(t, h.s.registry.db)
	stop := func(confirmation string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/providers/native/stop", strings.NewReader(`{"epoch":"`+epoch+`","confirmation":"`+confirmation+`"}`))
		req.SetPathValue("id", "native")
		req.SetPathValue("action", "stop")
		w := httptest.NewRecorder()
		h.s.providerAction(h.ctx, h.dir, "")(w, req)
		return w
	}
	// The fixture's work cannot be read, so the stop asks to be confirmed.
	rec := stop("")
	if rec.Code == http.StatusConflict {
		var asked struct{ Confirmation string }
		if err := json.Unmarshal(rec.Body.Bytes(), &asked); err != nil || asked.Confirmation == "" {
			t.Fatalf("stop asked %s", rec.Body)
		}
		rec = stop(asked.Confirmation)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("stop with an unwritable store: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"lifecycle":"stopped"`) || !strings.Contains(rec.Body.String(), `"unsaved":true`) {
		t.Fatalf("stop answered %s", rec.Body)
	}
	deadline := time.Now().Add(10 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("Provider process %d is still running", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if v := h.view(); v["lifecycle"] != "stopped" {
		t.Fatalf("lifecycle = %v", v["lifecycle"])
	}
	// The decision holds in memory, and is saved once the store takes it.
	control := h.s.control("native")
	stored := func() (stopped bool, found bool) {
		err := h.s.registry.db.QueryRow("SELECT stopped FROM provider_intent WHERE id=? AND profile=?", h.cfg.ID, h.cfg.Profile).Scan(&stopped)
		return stopped, err == nil
	}
	if _, found := stored(); found {
		t.Fatal("the decision was written with writes refused")
	}
	if stopped, err := h.s.stoppedIntent(control); err != nil || !stopped {
		t.Fatalf("decision while unsaved = %v, %v", stopped, err)
	}
	h.s.flushProviderCache(false)
	if _, found := stored(); found {
		t.Fatal("the decision was written with writes refused")
	}
	restore()
	h.s.flushProviderCache(false)
	if stopped, found := stored(); !found || !stopped {
		t.Fatalf("decision after the store recovered: stopped=%v found=%v", stopped, found)
	}
	h.s.mu.Lock()
	held := control.unsavedIntent
	h.s.mu.Unlock()
	if held != nil {
		t.Fatal("the saved decision is still held as unsaved")
	}
}
