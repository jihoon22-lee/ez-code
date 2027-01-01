package ade

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateDrainModeBlocksNewRunsAndAllowsStopsAndReads(t *testing.T) {
	db, err := sql.Open("sqlite3", sqliteDSN(filepath.Join(t.TempDir(), "projects.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	applyTestStoreSchema(t, db)
	admission, err := openReleaseAdmission(db)
	if err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("POST /api/sessions/{key}/prompt", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /api/sessions/{key}/queue", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
	})
	mux.HandleFunc("POST /api/sessions/{key}/interrupt", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/sessions/{key}/attention/{kind}/{id}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /ipc/update/drain", admission.drainChange)
	mux.HandleFunc("GET /ipc/update/admission", admission.status)
	mux.HandleFunc("POST /ipc/update/admission", admission.change)

	handler := admission.wrap(mux)
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}

	tok := strings.Repeat("a", 64)
	otherTok := strings.Repeat("b", 64)

	// Start drain mode.
	if w := call("POST", "/ipc/update/drain", obj{"action": "start", "token": tok}); w.Code != http.StatusNoContent {
		t.Fatalf("drain start: %d %s", w.Code, w.Body.String())
	}
	if !admission.isDraining() {
		t.Fatal("admission should report draining=true")
	}
	// Another token cannot hijack drain.
	if w := call("POST", "/ipc/update/drain", obj{"action": "stop", "token": otherTok}); w.Code != http.StatusConflict {
		t.Fatalf("foreign drain stop: %d", w.Code)
	}

	// New prompt & queue additions are refused with codeUpdateDraining (503).
	for _, path := range []string{"/api/sessions/oc~1/prompt", "/api/sessions/oc~1/queue"} {
		w := call("POST", path, obj{"text": "hi"})
		if w.Code != http.StatusServiceUnavailable || w.Header().Get(errorCodeHeader) != codeUpdateDraining {
			t.Fatalf("%s during drain: code=%d header=%q", path, w.Code, w.Header().Get(errorCodeHeader))
		}
	}
	// Background autonomous enter() (schedules / check retries) is also refused.
	if _, err := admission.enter(context.Background()); err != errUpdateHeld {
		t.Fatalf("enter() during drain: got %v, want errUpdateHeld", err)
	}

	// Reads, interrupts, and attention replies are still allowed!
	if w := call("GET", "/api/state", nil); w.Code != http.StatusOK {
		t.Fatalf("GET /api/state during drain: %d", w.Code)
	}
	if w := call("POST", "/api/sessions/oc~1/interrupt", nil); w.Code != http.StatusNoContent {
		t.Fatalf("interrupt during drain: %d", w.Code)
	}
	if w := call("POST", "/api/sessions/oc~1/attention/permission/p1", obj{}); w.Code != http.StatusNoContent {
		t.Fatalf("attention reply during drain: %d", w.Code)
	}

	// Stop drain restores normal admission.
	if w := call("POST", "/ipc/update/drain", obj{"action": "stop", "token": tok}); w.Code != http.StatusNoContent {
		t.Fatalf("drain stop: %d", w.Code)
	}
	if w := call("POST", "/api/sessions/oc~1/prompt", obj{"text": "ok"}); w.Code != http.StatusAccepted {
		t.Fatalf("prompt after drain stop: %d", w.Code)
	}

	// A manual pause belongs to the running Daemon, not to the database.
	if !admission.setDrainState(true) || admission.mode() != "paused" {
		t.Fatal("browser pause")
	}
	reopened, err := openReleaseAdmission(db)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.mode() != "open" || admission.mode() != "paused" {
		t.Fatalf("reopen: old=%q new=%q", admission.mode(), reopened.mode())
	}
}

func TestBrowserPauseCannotOverrideAnUpdate(t *testing.T) {
	t.Setenv("EZ_CODE_INSTANCE_ROOT", t.TempDir())
	s := newState()
	var modes []string
	a := &releaseAdmission{}
	s.admission = a
	a.changed = func() { modes = append(modes, a.mode()) }
	mux := http.NewServeMux()
	s.updaterRoutes(mux)
	mux.HandleFunc("POST /ipc/update/drain", a.drainChange)
	mux.HandleFunc("POST /ipc/update/admission", a.change)
	mux.HandleFunc("POST /api/sessions", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	handler := a.wrap(mux)
	token := strings.Repeat("c", 64)
	post := func(path string, data obj, status int) string {
		t.Helper()
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("POST", path, bytes.NewReader(raw)))
		if w.Code != status {
			t.Fatalf("%s = %d (want %d): %s", path, w.Code, status, w.Body.String())
		}
		return w.Body.String()
	}
	check := func(want string) {
		t.Helper()
		w := doJSONReq(t, mux, "GET", "/api/system/updates/state", nil)
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"mode":"`+want+`"}` {
			t.Fatalf("admission %q: %d %s", want, w.Code, w.Body.String())
		}
	}
	const pause = "/api/system/updates/drain"
	check("open")
	post(pause, obj{}, 400)
	post(pause, obj{"enabled": true}, 200)
	check("paused")
	if !strings.Contains(post("/api/sessions", obj{}, 503), "자동으로 업데이트되지 않습니다") {
		t.Fatal("manual pause must not promise a release")
	}
	post("/ipc/update/drain", obj{"action": "start", "token": token}, 204)
	check("draining")
	for _, enabled := range []bool{false, true} {
		post(pause, obj{"enabled": enabled}, 409)
	}
	post("/ipc/update/admission", obj{"action": "freeze", "token": strings.Repeat("b", 64)}, 409)
	if !strings.Contains(post("/api/sessions", obj{}, 503), "교체가 끝난 뒤") {
		t.Fatal("controller's drain")
	}
	post("/ipc/update/drain", obj{"action": "stop", "token": token}, 204)
	check("paused")
	post(pause, obj{"enabled": false}, 200)
	check("open")
	post("/ipc/update/admission", obj{"action": "freeze", "token": token}, 204)
	check("switching")
	post(pause, obj{"enabled": false}, 409)
	post("/ipc/update/admission", obj{"action": "thaw", "token": token}, 204)
	check("open")
	if got := strings.Join(modes, " "); got != "paused draining paused open switching open" {
		t.Fatalf("browser invalidations %q", got)
	}
}

func TestUpdaterRejectsUnusableTagsAndInvalidLatest(t *testing.T) {
	for _, tag := range []string{"v0.14.2-a b", "v0.14.2-../other", "v0.14.2-", "v1", "v0.14.2+test"} {
		if stagedLabel(tag) {
			t.Fatalf("not a local release label: %q", tag)
		}
	}
	for _, tag := range []string{"v0.14.2", "0.14.2-rc.1"} {
		if !stagedLabel(tag) {
			t.Fatalf("release label rejected: %q", tag)
		}
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, obj{"tag_name": "not a version"}) }))
	defer origin.Close()
	t.Setenv("EZ_CODE_UPDATE_CHECK_URL", origin.URL)
	if answer := checkRemoteLatestRelease(t.Context(), "v0.14.2"); answer.Error == "" || answer.Available {
		t.Fatalf("malformed remote response: %+v", answer)
	}
}
