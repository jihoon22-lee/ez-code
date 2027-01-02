package ade

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"
)

func testJSONRequest(t *testing.T, mux *http.ServeMux, method, path string, body any, want int) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("%s %s: got %d (%s), want %d", method, path, rec.Code, rec.Body.String(), want)
	}
	return rec
}

// SQLite limits its logical page count on this one disposable database. No
// filesystem capacity or mounts are changed. Registry DBs use one connection.
func capSQLite(t *testing.T, db *sql.DB) func() {
	t.Helper()
	db.SetMaxOpenConns(1)
	var max, pages, capped int
	if err := db.QueryRow("PRAGMA max_page_count").Scan(&max); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(fmt.Sprintf("PRAGMA max_page_count=%d", pages)).Scan(&capped); err != nil || capped != pages {
		t.Fatalf("could not cap SQLite to %d pages: %d %v", pages, capped, err)
	}
	restore := func() {
		if _, err := db.Exec(fmt.Sprintf("PRAGMA max_page_count=%d", max)); err != nil {
			t.Errorf("restore SQLite test capacity: %v", err)
		}
	}
	t.Cleanup(restore)
	return restore
}

func assertSQLFull(t *testing.T, err error) {
	t.Helper()
	var sqlite sqlite3.Error
	if !errors.As(err, &sqlite) || sqlite.Code != sqlite3.ErrFull {
		t.Fatalf("expected SQLITE_FULL, got %v", err)
	}
}

func storageRegistry(t *testing.T) (*projectRegistry, []Project) {
	t.Helper()
	root := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(root, "projects.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA page_size=512; VACUUM"); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()
	reg, projects, err := openProjects(root, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.db.Close() })
	return reg, projects
}

func TestRegistryFullDoesNotPublishProjectAndCreationRollsBackDirectory(t *testing.T) {
	registry, projects := storageRegistry(t)
	state := newState()
	state.registry = registry
	for _, project := range projects {
		state.projects[project.ID] = project
	}
	mux := http.NewServeMux()
	state.projectRoutes(mux, context.Background())
	parent := t.TempDir()
	for range 7 {
		parent = filepath.Join(parent, strings.Repeat("a", 120))
	}
	if err := os.MkdirAll(parent, 0700); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(parent, "new-project")
	restore := capSQLite(t, registry.db)
	revision := state.revision
	_, err := registry.createProjectDirectory(directory, trusts{})
	assertSQLFull(t, err)
	testJSONRequest(t, mux, "POST", "/api/projects/new", obj{"directory": directory}, 400)
	if _, err := os.Stat(directory); !os.IsNotExist(err) {
		t.Fatalf("failed registration left its created directory: %v", err)
	}
	stored, err := listProjects(registry.db, "")
	if err != nil || len(stored) != len(projects) || len(state.projects) != len(projects) || state.revision != revision {
		t.Fatal("failed project registration changed the registry or published state")
	}
	restore()
	testJSONRequest(t, mux, "POST", "/api/projects/new", obj{"directory": directory}, 200)
	stored, err = listProjects(registry.db, "")
	if err != nil || len(stored) != len(projects)+1 || len(state.projects) != len(stored) || state.revision != revision+1 {
		t.Fatal("capacity restoration did not reconcile registry and project state")
	}
}

func TestPlanFullPreservesRevisionAndAllowsExplicitRetry(t *testing.T) {
	state, mux := historyTestState(t, "v1", func(w http.ResponseWriter, r *http.Request) {
		t.Error("plan persistence called Native")
		http.Error(w, "unexpected Native request", 500)
	})
	registry, _ := storageRegistry(t)
	state.registry = registry
	state.insightRoutes(mux)
	const path = "/api/sessions/provider~ses_one"
	testJSONRequest(t, mux, "PUT", path+"/plan", sessionPlan{Items: []sessionPlanItem{{Text: "original"}}}, 200)
	plan := sessionPlan{Revision: 1}
	for range 48 {
		plan.Items = append(plan.Items, sessionPlanItem{Text: strings.Repeat("a", 400)})
	}
	restore := capSQLite(t, registry.db)
	revision := state.revision
	testJSONRequest(t, mux, "PUT", path+"/plan", plan, 500)
	current := testJSONRequest(t, mux, "GET", path+"/insights/plan", nil, 200)
	var result struct{ Plan sessionPlan }
	if json.Unmarshal(current.Body.Bytes(), &result) != nil || result.Plan.Revision != 1 ||
		len(result.Plan.Items) != 1 || result.Plan.Items[0].Text != "original" || state.revision != revision {
		t.Fatal("failed plan changed its previous revision or emitted an event")
	}
	restore()
	testJSONRequest(t, mux, "PUT", path+"/plan", plan, 200)
	testJSONRequest(t, mux, "PUT", path+"/plan", plan, 409)
	if state.revision != revision+1 {
		t.Fatal("successful explicit retry should emit one change")
	}
}

func TestSurfaceFullDoesNotCreatePendingFormOrConsumeNativeCall(t *testing.T) {
	fixture := createSurfaceFixture(t, "v2")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	form := surfaceFormRequest("storage_capacity")
	form.Document.Fallback = strings.Repeat("a\n", 2000)
	restore := capSQLite(t, fixture.s.registry.db)
	revision := fixture.s.revision
	out := fixture.native(ctx, surfaceJSON(form), fixture.secret)
	if out.err != nil || out.code != http.StatusServiceUnavailable {
		t.Fatalf("failed form response: %d %v", out.code, out.err)
	}
	if len(surfaceList(t, fixture.browser("ses_owner", "", "GET", nil))) != 0 ||
		fixture.b.hasPending("", "") || fixture.s.revision != revision {
		t.Fatal("failed persistence left a visible form or emitted a surface event")
	}
	restore()
	waiting := make(chan surfaceHTTPResult, 1)
	go func() { waiting <- fixture.native(ctx, surfaceJSON(form), fixture.secret) }()
	for !fixture.b.hasPending("", "") {
		select {
		case outcome := <-waiting:
			t.Fatalf("uncommitted call was not retryable: %d %v", outcome.code, outcome.err)
		case <-ctx.Done():
			t.Fatal("form did not become pending after restoring capacity")
		case <-time.After(10 * time.Millisecond):
		}
	}
	surfaces := surfaceList(t, fixture.browser("ses_owner", "", "GET", nil))
	if len(surfaces) != 1 || surfaces[0].State != "pending" {
		t.Fatal("recovered form missing")
	}
	answer := surfaceAnswer{Action: "submit", Version: surfaces[0].Version, Values: map[string]string{"choice": "one"}}
	response := fixture.browser("ses_owner", "/"+surfaces[0].ID+"/answer", "POST", answer)
	if response.Code != 204 {
		t.Fatalf("recovered form cannot be answered: %d", response.Code)
	}
	if outcome := <-waiting; outcome.code != 200 || outcome.err != nil || !strings.Contains(string(outcome.body), "one") {
		t.Fatalf("Native did not receive the restored form answer: %d %v", outcome.code, outcome.err)
	}
	if fixture.b.hasPending("", "") {
		t.Fatal("successfully answered form still holds pending capacity")
	}
}
