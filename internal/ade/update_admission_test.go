package ade

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseAdmissionDrainsAndPersistsWatermark(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "registry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	applyTestStoreSchema(t, db)
	admission, err := openReleaseAdmission(db)
	if err != nil {
		t.Fatal(err)
	}
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	token := strings.Repeat("a", 64)
	other := strings.Repeat("b", 64)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/work", func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /ipc/update/admission", admission.change)
	mux.HandleFunc("GET /ipc/update/admission", admission.status)
	handler := admission.wrap(mux)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		result := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(result, req)
		return result
	}
	change := func(action, token string, status int) {
		got := request("POST", "/ipc/update/admission", `{"action":"`+action+`","token":"`+token+`"}`)
		if got.Code != status {
			t.Errorf("%s: got %d want %d", action, got.Code, status)
		}
	}
	go func() {
		if got := request("POST", "/api/work", ""); got.Code != http.StatusAccepted {
			t.Errorf("work returned %d", got.Code)
		}
		close(done)
	}()
	<-entered
	change("freeze", token, http.StatusConflict)
	close(release)
	<-done
	change("freeze", token, http.StatusNoContent)
	change("thaw", other, http.StatusConflict)
	if got := request("POST", "/api/work", ""); got.Code != http.StatusServiceUnavailable {
		t.Fatalf("frozen work returned %d", got.Code)
	}
	var status struct {
		Frozen    bool
		Watermark int
	}
	got := request("GET", "/ipc/update/admission", "")
	if err := json.Unmarshal(got.Body.Bytes(), &status); err != nil || !status.Frozen || status.Watermark != 1 {
		t.Fatalf("state %s %v", got.Body, err)
	}
	change("thaw", token, http.StatusNoContent)
	t.Setenv(releaseHoldEnv, token)
	next, err := openReleaseAdmission(db)
	if err != nil {
		t.Fatal(err)
	}
	result := httptest.NewRecorder()
	next.status(result, httptest.NewRequest("GET", "/ipc/update/admission", nil))
	if err := json.Unmarshal(result.Body.Bytes(), &status); err != nil || !status.Frozen || status.Watermark != 1 {
		t.Fatalf("restart state %s %v", result.Body, err)
	}
}

func TestReleaseGitHubReadsDoNotConsumeRollbackWatermark(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "read.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	applyTestStoreSchema(t, db)
	adm, err := openReleaseAdmission(db)
	if err != nil {
		t.Fatal(err)
	}
	app := adm.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	for _, path := range []string{"/api/github/repositories", "/api/workspaces/work/github/issues", "/api/workspaces/work/github/pulls"} {
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader("{}")))
		if w.Code != 200 {
			t.Fatal(path, w.Code)
		}
	}
	var watermark int
	if err = db.QueryRow("SELECT watermark FROM release_activity WHERE id=1").Scan(&watermark); err != nil || watermark != 0 {
		t.Fatal(watermark, err)
	}
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest("POST", "/api/workspaces/work/terminals", strings.NewReader("{}")))
	if err = db.QueryRow("SELECT watermark FROM release_activity WHERE id=1").Scan(&watermark); err != nil || watermark != 1 {
		t.Fatal(watermark, err)
	}
}
