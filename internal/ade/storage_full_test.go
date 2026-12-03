package ade

import (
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

// SQLite limits its logical page count on this one disposable database. No
// filesystem capacity or mounts are changed. Registry DBs use one connection.
func capSQLite(t *testing.T, db *sql.DB) func() {
	t.Helper()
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
	_, err := registry.createProjectDirectory(directory)
	assertSQLFull(t, err)
	testWorkflowRequest(t, mux, "POST", "/api/projects/new", obj{"directory": directory}, 400)
	if _, err := os.Stat(directory); !os.IsNotExist(err) {
		t.Fatalf("failed registration left its created directory: %v", err)
	}
	stored, err := listProjects(registry.db, "")
	if err != nil || len(stored) != len(projects) || len(state.projects) != len(projects) || state.revision != revision {
		t.Fatal("failed project registration changed the registry or published state")
	}
	restore()
	testWorkflowRequest(t, mux, "POST", "/api/projects/new", obj{"directory": directory}, 200)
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
	testWorkflowRequest(t, mux, "PUT", path+"/plan", sessionPlan{Items: []sessionPlanItem{{Text: "original"}}}, 200)
	plan := sessionPlan{Revision: 1}
	for range 48 {
		plan.Items = append(plan.Items, sessionPlanItem{Text: strings.Repeat("a", 400)})
	}
	restore := capSQLite(t, registry.db)
	revision := state.revision
	testWorkflowRequest(t, mux, "PUT", path+"/plan", plan, 500)
	current := testWorkflowRequest(t, mux, "GET", path+"/insights/plan", nil, 200)
	var result struct{ Plan sessionPlan }
	if json.Unmarshal(current.Body.Bytes(), &result) != nil || result.Plan.Revision != 1 ||
		len(result.Plan.Items) != 1 || result.Plan.Items[0].Text != "original" || state.revision != revision {
		t.Fatal("failed plan changed its previous revision or emitted an event")
	}
	restore()
	testWorkflowRequest(t, mux, "PUT", path+"/plan", plan, 200)
	testWorkflowRequest(t, mux, "PUT", path+"/plan", plan, 409)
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

func TestWorkflowFullReleasesUndeliveredAndRetainsAcceptedReservations(t *testing.T) {
	s, w := testWorkflowState(t)
	var workflowID string
	workspace := s.projects["source"].Workspaces[0]
	fixture := &handoffFixture{protocol: "v2", workspace: workspace.Directory}
	largeResult := strings.Repeat("b", 14000)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session":
			if r.Method == http.MethodGet {
				writeJSON(rw, obj{"data": []obj{}})
				return
			}
		case "/api/permission/request", "/api/form":
			writeJSON(rw, obj{"data": []obj{}})
			return
		}
		if workflowID != "" {
			current, err := w.load(r.Context(), workflowID)
			if err != nil {
				t.Error(err)
				http.Error(rw, "fixture state unavailable", 500)
				return
			}
			fixture.mu.Lock()
			fixture.spec, fixture.target = current.States[0].Spec, current.States[0].Target
			fixture.mu.Unlock()
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/message") {
			response := httptest.NewRecorder()
			fixture.ServeHTTP(response, r)
			var envelope obj
			if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &envelope) != nil {
				http.Error(rw, "fixture history unavailable", 500)
				return
			}
			for _, row := range rows(envelope["data"]) {
				if message := object(row); message["type"] == "assistant" {
					message["content"] = []obj{{"type": "text", "text": largeResult}}
				}
			}
			writeJSON(rw, envelope)
			return
		}
		fixture.ServeHTTP(rw, r)
	}))
	defer srv.Close()
	testWorkflowProvider(t, s, srv.URL)
	filename := filepath.Join(workspace.Directory, "storage.txt")
	if err := os.WriteFile(filename, []byte(strings.Repeat("a", 8100)), 0600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	w.routes(mux)
	input := workflowInput{Source: "fixture~source", Goal: "Review a bounded file", Files: []workflowFileRef{{Workspace: workspace.ID, Path: "storage.txt"}},
		DAG: []workflowNode{{Key: "write", Mode: "write", workflowStepRef: workflowStepRef{Workspace: workspace.ID, Provider: "fixture"}}}}
	var grant workflowGrant
	preview := testWorkflowRequest(t, mux, "POST", "/api/workflows/preview", input, 200)
	if err := json.Unmarshal(preview.Body.Bytes(), &grant); err != nil {
		t.Fatal(err)
	}
	restore := capSQLite(t, s.registry.db)
	before := s.revision
	testWorkflowRequest(t, mux, "POST", "/api/workflows", grant, 500)
	if items, err := w.list(context.Background(), false); err != nil || len(items) != 0 || w.active("source", workspace.ID) || s.revision != before {
		t.Fatal("failed approval created a phantom workflow or detach block")
	}
	restore()
	testWorkflowRequest(t, mux, "POST", "/api/workflows", grant, 409)
	preview = testWorkflowRequest(t, mux, "POST", "/api/workflows/preview", input, 200)
	if err := json.Unmarshal(preview.Body.Bytes(), &grant); err != nil {
		t.Fatal(err)
	}
	created := testWorkflowRequest(t, mux, "POST", "/api/workflows", grant, 201)
	var row struct{ Workflow workflowRecord }
	if err := json.Unmarshal(created.Body.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	workflowID = row.Workflow.ID
	ctx := context.Background()
	load := func() workflowStored {
		t.Helper()
		workflow, err := w.load(ctx, workflowID)
		if err != nil {
			t.Fatal(err)
		}
		return workflow
	}
	releaseCapacity := capSQLite(t, s.registry.db)
	s.health["fixture"] = Health{}
	w.advanceBatch(ctx, []workflowStored{load()})
	s.health["fixture"] = Health{API: true}
	w.advanceBatch(ctx, []workflowStored{load()})
	baseline := load()
	if baseline.Record.Tasks[0].Stage != "create" || baseline.Record.Tasks[0].Status != "pending" ||
		fixture.creates != 0 || fixture.sends != 0 {
		t.Fatal("provider outage or failed write-ahead state dispatched a child")
	}
	reserved, reserveErr := w.workspaceReserved(ctx, workspace)
	var slots int
	if err := s.registry.db.QueryRow("SELECT count(*) FROM workflow_task_slots").Scan(&slots); err != nil {
		t.Fatal(err)
	}
	if reserveErr != nil || reserved || slots != 0 {
		t.Errorf("undelivered attempt leaked reservations: write=%v slots=%d error=%v", reserved, slots, reserveErr)
	}
	releaseCapacity()
	for range 2 {
		w.advanceBatch(ctx, []workflowStored{load()})
	}
	accepted := load()
	if accepted.Record.Status != "running" || !accepted.States[0].Accepted || fixture.creates != 1 || fixture.sends != 1 {
		t.Fatal("expected a durable accepted Native request before testing result persistence")
	}
	restoreResultCapacity := capSQLite(t, s.registry.db)
	beforeResultEvents := s.revision
	for range 2 {
		w.advanceBatch(ctx, []workflowStored{load()})
	}
	blocked := load()
	reserved, reserveErr = w.workspaceReserved(ctx, workspace)
	if blocked.Record.Status != "running" || blocked.Record.Tasks[0].Result != nil || !reserved ||
		reserveErr != nil || fixture.creates != 1 || fixture.sends != 1 ||
		blocked.Version != accepted.Version || s.revision != beforeResultEvents {
		t.Fatal("full result storage changed the durable receipt, lost its reservation, or dispatched twice")
	}
	restoreResultCapacity()
	w.advanceBatch(ctx, []workflowStored{load()})
	result := load()
	if result.Record.Status != "succeeded" || result.Record.Tasks[0].Result == nil ||
		result.Record.Tasks[0].Result.Text != largeResult || fixture.creates != 1 || fixture.sends != 1 {
		t.Fatalf("recovery did not execute exactly once: state=%s creates=%d sends=%d", result.Record.Status, fixture.creates, fixture.sends)
	}
	w.releaseCompletedWrites(ctx)
	w.releaseCompletedSlots(ctx)
	reserved, reserveErr = w.workspaceReserved(ctx, workspace)
	if err := s.registry.db.QueryRow("SELECT count(*) FROM workflow_task_slots").Scan(&slots); err != nil {
		t.Fatal(err)
	}
	if reserveErr != nil || reserved || slots != 0 {
		t.Fatal("completed workflow retained a write lease or task slot")
	}
}
