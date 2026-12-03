package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func testWorkflowState(t *testing.T) (*State, *workflows) {
	t.Helper()
	r, _, err := openProjects(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.db.Close() })
	tx, err := r.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := initWorkflowTables(tx); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	s := newState()
	s.registry = r
	for _, id := range []string{"source", "destination"} {
		s.projects[id] = Project{ID: id, Workspaces: []Workspace{{ID: id + "-workspace", Directory: t.TempDir()}}}
	}
	s.sessions["fixture~source"] = Session{Key: "fixture~source", Project: "source", Workspace: "source-workspace", Provider: "fixture", Title: "source"}
	return s, newWorkflows(s)
}
func testWorkflowRequest(t *testing.T, mux *http.ServeMux, method, path string, body any, status int) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	rw := httptest.NewRecorder()
	mux.ServeHTTP(rw, httptest.NewRequest(method, path, bytes.NewReader(data)))
	if rw.Code != status {
		t.Fatalf("%s %s: got %d want %d: %s", method, path, rw.Code, status, rw.Body)
	}
	return rw
}
func testWorkflowProvider(t *testing.T, s *State, url string) {
	t.Helper()
	p := &Provider{Config: Config{ID: "fixture", Protocol: "v2", Profile: t.TempDir()}, epoch: "fixture", address: url, client: http.DefaultClient, catalog: new(atomic.Pointer[nativeCatalog])}
	p.catalog.Store(&nativeCatalog{models: []string{"fixture/test"}, agents: []string{"build"}})
	s.providers[p.ID] = p
	s.health[p.ID] = Health{API: true}
}
func TestWorkflowGrantFreezesFileAndGatesReturn(t *testing.T) {
	s, w := testWorkflowState(t)
	testWorkflowProvider(t, s, "http://127.0.0.1:1")
	filename := filepath.Join(s.projects["source"].Workspaces[0].Directory, "sample.txt")
	if err := os.WriteFile(filename, []byte("approved contents"), 0600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	w.routes(mux)
	input := workflowInput{Source: "fixture~source", Goal: "Review the file", Files: []workflowFileRef{{Workspace: "source-workspace", Path: "sample.txt"}}, Steps: []workflowStepRef{{Workspace: "destination-workspace", Provider: "fixture"}}}
	out := testWorkflowRequest(t, mux, "POST", "/api/workflows/preview", input, 200)
	var preview struct {
		Preview      string
		CrossProject bool
		Scope        workflowScope
	}
	if err := json.Unmarshal(out.Body.Bytes(), &preview); err != nil || !preview.CrossProject || preview.Scope.Files[0].Text != "approved contents" {
		t.Fatalf("preview %s %v", out.Body, err)
	}
	if err := os.WriteFile(filename, []byte("changed after approval"), 0600); err != nil {
		t.Fatal(err)
	}
	testWorkflowRequest(t, mux, "POST", "/api/workflows", workflowGrant{Preview: preview.Preview}, 409)
	grant := workflowGrant{Preview: preview.Preview, AllowCrossProject: true}
	out = testWorkflowRequest(t, mux, "POST", "/api/workflows", grant, 201)
	testWorkflowRequest(t, mux, "POST", "/api/workflows", grant, 409)
	var response struct{ Workflow workflowRecord }
	if err := json.Unmarshal(out.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	id := response.Workflow.ID
	ctx := context.Background()
	wf, err := w.load(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	spec := buildWorkflowSpec(wf, 0)
	if !strings.Contains(spec.Text, "approved contents") || strings.Contains(spec.Text, "changed after approval") {
		t.Fatal(spec.Text)
	}
	if !w.active("source", "") || !w.active("destination", "destination-workspace") {
		t.Fatal("missing detach block")
	}
	task := &wf.Record.Tasks[0]
	task.Result = &Message{ID: "msg_result", Role: "assistant", Text: "private output"}
	task.Session = "fixture~ses_test"
	wf.Record.Status, task.Status = "succeeded", "succeeded"
	if err := w.update(ctx, &wf); err != nil {
		t.Fatal(err)
	}
	before := testWorkflowRequest(t, mux, "GET", "/api/workflows/"+id, nil, 200)
	if strings.Contains(before.Body.String(), "private output") {
		t.Fatal(before.Body)
	}
	url := "/api/workflows/" + id + "/tasks/" + task.ID + "/return"
	out = testWorkflowRequest(t, mux, "POST", url+"-preview", nil, 200)
	if err := json.Unmarshal(out.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	testWorkflowRequest(t, mux, "POST", url, workflowGrant{Preview: preview.Preview}, 409)
	grant.Preview = preview.Preview
	after := testWorkflowRequest(t, mux, "POST", url, grant, 200)
	if !strings.Contains(after.Body.String(), "private output") {
		t.Fatal(after.Body)
	}
	testWorkflowRequest(t, mux, "POST", url, grant, 409)
	if w.active("source", "") || w.active("destination", "") {
		t.Fatal("terminal workflow blocks detach")
	}
}
func TestWorkflowLostPromptNeverResends(t *testing.T) {
	s, w := testWorkflowState(t)
	var id string
	var creates, sends atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		wf, err := w.load(r.Context(), id)
		if err != nil {
			t.Error(err)
			rw.WriteHeader(500)
			return
		}
		state, task := wf.States[0], wf.Record.Tasks[0]
		scopedSession := obj{"id": state.Target.Session, "agent": "build", "model": obj{"providerID": "fixture", "id": "test"}, "location": obj{"directory": task.Destination.Directory}, "metadata": obj{nativeHandoffTag: handoffDigest(state.Spec)}}
		send := func(v any) { _ = json.NewEncoder(rw).Encode(obj{"data": v}) }
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/session/active":
			send(obj{})
		case r.Method == "GET" && (r.URL.Path == "/api/session" || r.URL.Path == "/api/permission/request" || r.URL.Path == "/api/form"):
			send([]obj{})
		case r.Method == "POST" && r.URL.Path == "/api/session":
			creates.Add(1)
			if task.Status != "dispatching" || task.Stage != "create" {
				t.Errorf("create stage %#v", task)
			}
			send(scopedSession)
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/prompt"):
			sends.Add(1)
			if task.Status != "dispatching" || task.Stage != "prompt" {
				t.Errorf("prompt stage %#v", task)
			}
			rw.WriteHeader(502)
		case strings.Contains(r.URL.Path, "/message/"):
			rw.WriteHeader(404)
		case strings.HasSuffix(r.URL.Path, "/inbox"), strings.HasSuffix(r.URL.Path, "/message"):
			send([]obj{})
		case r.Method == "GET":
			send(scopedSession)
		default:
			rw.WriteHeader(404)
		}
	}))
	defer srv.Close()
	testWorkflowProvider(t, s, srv.URL)
	mux := http.NewServeMux()
	w.routes(mux)
	input := workflowInput{Source: "fixture~source", Goal: "Review", Steps: []workflowStepRef{{Workspace: "source-workspace", Provider: "fixture"}}}
	var grant workflowGrant
	out := testWorkflowRequest(t, mux, "POST", "/api/workflows/preview", input, 200)
	if err := json.Unmarshal(out.Body.Bytes(), &grant); err != nil {
		t.Fatal(err)
	}
	out = testWorkflowRequest(t, mux, "POST", "/api/workflows", grant, 201)
	var response struct{ Workflow workflowRecord }
	if err := json.Unmarshal(out.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	id = response.Workflow.ID
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		wf, err := w.load(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		w.advance(ctx, wf)
	}
	// Emulate process death after the durable prompt intent and before its post-call receipt.
	lost, err := w.load(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	lost.Record.Status, lost.Record.Tasks[0].Status = "running", "dispatching"
	if err := w.update(ctx, &lost); err != nil {
		t.Fatal(err)
	}
	s.providers["fixture"].epoch = "next-generation"
	w = newWorkflows(s)
	for i := 0; i < 3; i++ {
		wf, err := w.load(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		w.advance(ctx, wf)
	}
	wf, err := w.load(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if wf.Record.Status != "uncertain" || creates.Load() != 1 || sends.Load() != 1 {
		t.Fatalf("status %s creates %d sends %d", wf.Record.Status, creates.Load(), sends.Load())
	}
}

func TestWorkflowDoesNotForwardResultAcrossProject(t *testing.T) {
	s, w := testWorkflowState(t)
	testWorkflowProvider(t, s, "http://127.0.0.1:1")
	draft, err := w.plan(context.Background(), workflowInput{Source: "fixture~source", Goal: "Review", Steps: []workflowStepRef{
		{Workspace: "source-workspace", Provider: "fixture"},
		{Workspace: "destination-workspace", Provider: "fixture"},
		{Workspace: "destination-workspace", Provider: "fixture"},
		{Workspace: "source-workspace", Provider: "fixture"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	wf := draft.workflowStored
	for i, d := range wf.Scope.Steps {
		wf.Record.Tasks = append(wf.Record.Tasks, workflowTask{ID: "task-fixture-12345678", Index: i, Destination: d, Result: &Message{Text: "private previous result"}})
	}
	for i := 1; i < len(wf.Record.Tasks); i++ {
		if strings.Contains(buildWorkflowSpec(wf, i).Text, "private previous result") {
			t.Fatalf("unauthorized forwarding into step %d", i)
		}
	}
}
