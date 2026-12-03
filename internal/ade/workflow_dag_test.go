package ade

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkflowDAGRejectsCyclesDepthAndUnknownEdges(t *testing.T) {
	node := func(key string, after ...string) workflowNode {
		return workflowNode{Key: key, Mode: "write", After: after}
	}
	valid := []workflowNode{node("end", "left", "right"), {Key: "left", Mode: "review"}, {Key: "right", Mode: "review"}}
	if err := validateWorkflowDAG(valid); err != nil {
		t.Fatal(err)
	}
	cases := [][]workflowNode{
		{node("a", "b"), node("b", "a")},
		{node("a", "missing")},
		{node("a", "b", "b"), node("b")},
		{node("a"), node("b", "a"), node("c", "b"), node("d", "c"), node("e", "d")},
	}
	for _, nodes := range cases {
		if err := validateWorkflowDAG(nodes); err == nil {
			t.Fatalf("accepted %#v", nodes)
		}
	}
}

func TestWorkflowDAGPreservesIndependentBranchResults(t *testing.T) {
	wf := workflowStored{Record: workflowRecord{Parallel: true, Tasks: []workflowTask{
		{Destination: workflowStep{Key: "left"}, Status: "failed"},
		{Destination: workflowStep{Key: "right"}, Index: 1, Status: "succeeded", Result: &Message{ID: "right", Text: "kept"}},
		{Destination: workflowStep{Key: "review", After: []string{"left", "right"}}, Index: 2, Status: "pending"},
	}}}
	workflowDAGReduce(&wf)
	view := wf.view("")
	if view.Status != "failed" || view.Tasks[2].Status != "blocked" || view.Composed[1].Result.Text != "kept" {
		t.Fatalf("reduction %#v", view)
	}
}

func TestWorkflowPhysicalReservationsPersistAndDoNotSteal(t *testing.T) {
	s, w := testWorkflowState(t)
	ws := s.projects["source"].Workspaces[0]
	other := s.projects["destination"].Workspaces[0]
	ctx := context.Background()
	first, err := w.admitWorkspaceWrite(ctx, ws)
	if err != nil {
		t.Fatal(err)
	}
	alias := Workspace{ID: "alias", Directory: ws.Directory}
	if _, err := w.admitWorkspaceWrite(ctx, alias); !errors.Is(err, errWorkspaceWriteReserved) {
		t.Fatalf("aliased start: %v", err)
	}
	second, err := w.admitWorkspaceWrite(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	second()
	first()
	key, err := workspacePhysical(ws)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.registry.db.Exec(`INSERT INTO workflow_write_leases VALUES(?,?,?,?,?)`, key, "lost-workflow", "lost-task", "source", ws.ID); err != nil {
		t.Fatal(err)
	}
	restarted := newWorkflows(s)
	restarted.releaseCompletedWrites(ctx)
	if _, err := restarted.admitWorkspaceWrite(ctx, alias); !errors.Is(err, errWorkspaceWriteReserved) {
		t.Fatalf("stole unknown lease: %v", err)
	}
	if !restarted.active("source", ws.ID) {
		t.Fatal("detach did not see saved lease")
	}
	for i := range workflowParallel {
		if _, err := w.reserveTaskSlot(ctx, "workflow", string(rune('a'+i))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := restarted.reserveTaskSlot(ctx, "workflow", "later"); !errors.Is(err, errWorkflowLimit) {
		t.Fatalf("slot stolen: %v", err)
	}
}

func TestWorkflowDAGCreatesTwoScopedChildrenInParallel(t *testing.T) {
	s, w := testWorkflowState(t)
	source := s.projects["source"]
	source.Workspaces = append(source.Workspaces, Workspace{ID: "branch-b", Directory: t.TempDir()})
	s.projects[source.ID] = source
	var id string
	var arrived atomic.Int32
	barrier := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		send := func(v any) { _ = json.NewEncoder(rw).Encode(obj{"data": v}) }
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/session/active":
			send(obj{})
		case r.Method == "GET":
			send([]obj{})
		case r.Method == "POST" && r.URL.Path == "/api/session":
			var body obj
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				return
			}
			wf, err := w.load(r.Context(), id)
			if err != nil {
				t.Error(err)
				return
			}
			var result obj
			for i, state := range wf.States {
				if body["id"] == state.Target.Session && wf.Record.Tasks[i].Status == "dispatching" {
					result = obj{"id": state.Target.Session, "agent": "build", "model": obj{"providerID": "fixture", "id": "test"}, "location": obj{"directory": wf.Record.Tasks[i].Destination.Directory}, "metadata": obj{nativeHandoffTag: handoffDigest(state.Spec)}}
				}
			}
			if result == nil {
				t.Errorf("no durable create intent")
				return
			}
			if arrived.Add(1) == 2 {
				close(barrier)
			}
			select {
			case <-barrier:
			case <-time.After(time.Second):
				t.Errorf("second independent Native creation did not run in parallel")
				return
			}
			send(result)
		default:
			rw.WriteHeader(404)
		}
	}))
	defer srv.Close()
	testWorkflowProvider(t, s, srv.URL)
	mux := http.NewServeMux()
	w.routes(mux)
	in := workflowInput{Source: "fixture~source", Goal: "parallel", DAG: []workflowNode{
		{Key: "a", Mode: "write", workflowStepRef: workflowStepRef{Workspace: "source-workspace", Provider: "fixture"}},
		{Key: "b", Mode: "write", workflowStepRef: workflowStepRef{Workspace: "branch-b", Provider: "fixture"}},
	}}
	out := testWorkflowRequest(t, mux, "POST", "/api/workflows/preview", in, 200)
	var grant workflowGrant
	if err := json.Unmarshal(out.Body.Bytes(), &grant); err != nil {
		t.Fatal(err)
	}
	out = testWorkflowRequest(t, mux, "POST", "/api/workflows", grant, 201)
	var created struct{ Workflow workflowRecord }
	if err := json.Unmarshal(out.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	id = created.Workflow.ID
	ctx := context.Background()
	wf, err := w.load(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	w.advanceBatch(ctx, []workflowStored{wf})
	wf, err = w.load(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if arrived.Load() != 2 || wf.Record.Tasks[0].Stage != "prompt" || wf.Record.Tasks[1].Stage != "prompt" {
		t.Fatalf("native starts %d workflow %#v", arrived.Load(), wf.Record)
	}
}

func TestWorkflowNativeDelegationRequiresExactNewApproval(t *testing.T) {
	s, w := testWorkflowState(t)
	testWorkflowProvider(t, s, "http://127.0.0.1:1")
	provider := s.providers["fixture"]
	provider.workflowTools = true
	provider.Config.Version = "2.4.3"
	if _, available, err := prepareNativeWorkflowTools(provider.Config, filepath.Join(t.TempDir(), "native.sock"), token()); err != nil || !available {
		t.Fatalf("prepare workflow tools: %v, %t", err, available)
	}
	source := s.projects["source"].Workspaces[0]
	path := filepath.Join(source.Directory, "review.txt")
	if err := os.WriteFile(path, []byte("pinned context"), 0600); err != nil {
		t.Fatal(err)
	}
	ref := workflowStepRef{Workspace: source.ID, Provider: provider.ID}
	draft := workflowInput{Source: "fixture~source", Goal: "original task", DAG: []workflowNode{
		{Key: "write", Mode: "write", workflowStepRef: ref},
		{Key: "review", Mode: "review", After: []string{"write"}, workflowStepRef: ref, Delegates: []workflowDelegationTarget{{workflowStepRef: ref, Alias: "follow"}}},
	}}
	mux := http.NewServeMux()
	w.routes(mux)
	response := testWorkflowRequest(t, mux, "POST", "/api/workflows/preview", draft, 200)
	var grant workflowGrant
	if err := json.Unmarshal(response.Body.Bytes(), &grant); err != nil {
		t.Fatal(err)
	}
	response = testWorkflowRequest(t, mux, "POST", "/api/workflows", grant, 201)
	var created struct{ Workflow workflowRecord }
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	wf, err := w.load(ctx, created.Workflow.ID)
	if err != nil {
		t.Fatal(err)
	}
	tailored := provider.inWorkspace("source", source)
	wf.Record.Tasks[0].Status = "succeeded"
	wf.Record.Tasks[1].Status = "running"
	wf.Record.Status = "running"
	spec := buildWorkflowSpec(wf, 1)
	target, err := tailored.prepareHandoff(spec)
	if err != nil {
		t.Fatal(err)
	}
	wf.States[1].Spec, wf.States[1].Target = spec, target
	if err := w.update(ctx, &wf); err != nil {
		t.Fatal(err)
	}
	issuer, err := w.lookupNativeWorkflow(ctx, tailored, target.Session)
	if err != nil {
		t.Fatal(err)
	}
	call := nativeWorkflowCall{Epoch: provider.epoch, Message: "msg_tool", ID: "tool_call"}
	args := nativeDelegationRequest{Target: "other", Goal: "second task", Files: []string{"review.txt"}}
	if _, err := w.proposeNativeWorkflow(ctx, tailored, issuer, call, args); !errors.Is(err, errWorkflowScope) {
		t.Fatalf("unknown alias: %v", err)
	}
	args.Target = "follow"
	first, err := w.proposeNativeWorkflow(ctx, tailored, issuer, call, args)
	if err != nil {
		t.Fatal(err)
	}
	args.Goal = "modified replay"
	second, err := newWorkflows(s).proposeNativeWorkflow(ctx, tailored, issuer, call, args)
	if err != nil || first != second {
		t.Fatalf("receipt %q %q %v", first, second, err)
	}
	wf, err = w.load(ctx, wf.Record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(wf.Record.Tasks) != 2 || len(wf.Delegations) != 1 {
		t.Fatal("Native proposal dispatched or duplicated")
	}
	if err := os.WriteFile(path, []byte("replacement context"), 0600); err != nil {
		t.Fatal(err)
	}
	route := "/api/workflows/" + wf.Record.ID + "/proposals/" + wf.Delegations[0].ID
	response = testWorkflowRequest(t, mux, "POST", route+"/preview", nil, 200)
	if !strings.Contains(response.Body.String(), "pinned context") || strings.Contains(response.Body.String(), "replacement context") || strings.Contains(response.Body.String(), "modified replay") {
		t.Fatalf("incorrect preview %s", response.Body)
	}
	if err := json.Unmarshal(response.Body.Bytes(), &grant); err != nil {
		t.Fatal(err)
	}
	testWorkflowRequest(t, mux, "POST", route+"/approve", grant, 200)
	testWorkflowRequest(t, mux, "POST", route+"/approve", grant, 409)
	wf, err = w.load(ctx, wf.Record.ID)
	if err != nil || len(wf.Record.Tasks) != 3 || workflowDAGReady(wf, 2) {
		t.Fatalf("unresolved issuer readiness %#v %v", wf.Record, err)
	}
	wf.Record.Tasks[1].Result = &Message{ID: "m_hidden", Text: "not part of reviewed proposal"}
	text := buildWorkflowSpec(wf, 2).Text
	if !strings.Contains(text, "pinned context") || strings.Contains(text, "not part of reviewed proposal") || strings.Contains(text, "original task") {
		t.Fatal(text)
	}
}

func TestWorkspaceWritesWithIntentionallyStoppedOtherProvider(t *testing.T) {
	state, workflows := testWorkflowState(t)
	work := state.projects["source"].Workspaces[0]
	config := Config{ID: "other", Protocol: "v2", Version: "2.4.3"}
	state.providers[config.ID] = inactiveProvider(config)
	state.controls = map[string]*providerControl{config.ID: {config: config, lifecycle: "stopped"}}
	if err := workflows.workspaceWriteReady(context.Background(), work, ""); err != nil {
		t.Fatalf("intentionally stopped Provider blocked independent work: %v", err)
	}
	state.controls[config.ID].lifecycle = "failed"
	if err := workflows.workspaceWriteReady(context.Background(), work, ""); err == nil {
		t.Fatal("unconfirmed Provider state allowed a writer")
	}
}

func TestWorkflowWriterReleasesAfterSiblingWorkspaceReclaimed(t *testing.T) {
	s, w := testWorkflowState(t)
	project := s.projects["source"]
	source := project.Workspaces[0]
	first := Workspace{ID: "first-child", Directory: t.TempDir()}
	second := Workspace{ID: "second-child", Directory: t.TempDir()}
	project.Workspaces = append(project.Workspaces, first, second)
	s.projects[project.ID] = project
	destination := func(workspace Workspace) workflowStep {
		return workflowStep{workflowStepRef: workflowStepRef{Workspace: workspace.ID}, Project: project.ID, Directory: workspace.Directory}
	}
	firstDest, secondDest := destination(first), destination(second)
	ctx := context.Background()
	wf := workflowStored{
		Scope: workflowScope{Source: workflowSession{Project: project.ID, Workspace: source.ID}, Steps: []workflowStep{firstDest, secondDest}},
		Record: workflowRecord{ID: "cancelled-parallel", Parallel: true, Status: "cancelled", Tasks: []workflowTask{
			{ID: "first-task", Status: "cancelled", Destination: firstDest},
			{ID: "second-task", Status: "cancelled", Destination: secondDest},
		}},
	}
	if err := w.insert(ctx, wf); err != nil {
		t.Fatal(err)
	}
	physical, err := workspacePhysical(second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.registry.db.Exec("INSERT INTO workflow_write_leases(physical,workflow,task,project,workspace) VALUES(?,?,?,?,?)", physical, wf.Record.ID, "second-task", project.ID, second.ID); err != nil {
		t.Fatal(err)
	}
	// The first lease is already gone and reclaim detached only the first child.
	project.Workspaces = []Workspace{source, second}
	s.projects[project.ID] = project
	// An unverifiable physical identity must still retain its own lease.
	if _, err := s.registry.db.Exec("UPDATE workflow_write_leases SET physical='different'"); err != nil {
		t.Fatal(err)
	}
	w.releaseCompletedWrites(ctx)
	if reserved, err := w.workspaceReserved(ctx, second); err != nil || !reserved {
		t.Fatalf("unverified lease was removed: %v, %v", reserved, err)
	}
	if _, err := s.registry.db.Exec("UPDATE workflow_write_leases SET physical=?", physical); err != nil {
		t.Fatal(err)
	}
	w.releaseCompletedWrites(ctx)
	if reserved, err := w.workspaceReserved(ctx, second); err != nil || reserved {
		t.Fatalf("settled sibling lease was not removed: %v, %v", reserved, err)
	}
}
