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
}
