package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	parallelSeed     = "fixture seed result"
	parallelRead     = "verified reading branch result"
	parallelDelegate = "verified delegation branch result"
	parallelCross    = "verified cross review result"
	parallelFollow   = "approved follow-up result"
	parallelGoal     = "Inspect the nominated fixture after approval"
	parallelFile     = "A real read-only workflow fixture"
)

type parallelModel struct {
	t       *testing.T
	mu      sync.Mutex
	calls   map[string]int
	seen    map[string]string
	overlap chan struct{}
}

func (m *parallelModel) serve(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Model    string
		Messages []obj
		Tools    []obj
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		m.t.Error(err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var user, toolOutput string
	for _, msg := range body.Messages {
		switch msg["role"] {
		case "user":
			user = fmt.Sprint(msg["content"])
		case "tool":
			toolOutput = fmt.Sprint(msg["content"])
		}
	}
	names := []string{}
	for _, tool := range body.Tools {
		names = append(names, str(object(tool["function"])["name"]))
	}
	slices.Sort(names)
	scene, final := "seed", parallelSeed
	var allow []string
	var tool string
	var input obj
	switch {
	case strings.Contains(user, parallelGoal):
		scene, final = "follow", parallelFollow
		if !strings.Contains(user, parallelFile) {
			m.t.Error("approved follow-up did not receive its frozen file snapshot")
		}
	case strings.Contains(user, "Result from read:") || strings.Contains(user, "Result from delegate:"):
		scene, final = "cross", parallelCross
		allow = []string{"ez_review"}
		if !strings.Contains(user, parallelRead) || !strings.Contains(user, parallelDelegate) ||
			strings.Contains(user, "Result from seed:") {
			m.t.Error("cross-review did not receive exactly both direct dependency results")
		}
	case strings.Contains(user, "\"fixture-target\""):
		scene, final = "delegate", parallelDelegate
		allow = []string{"ez_delegate", "ez_review"}
		tool = "ez_delegate"
		input = obj{"target": "fixture-target", "goal": parallelGoal, "summary": "Use only the approved snapshot.", "files": []string{"review.txt"}}
	case strings.Contains(user, "Result from seed:"):
		scene, final = "read", parallelRead
		allow = []string{"ez_review"}
		tool = "ez_review"
		input = obj{"operation": "read", "path": "review.txt"}
	}
	if allow != nil && !slices.Equal(allow, names) {
		m.t.Errorf("%s exposed tools %v, want %v", scene, names, allow)
	}
	m.mu.Lock()
	m.calls[scene]++
	if toolOutput != "" {
		m.seen[scene] = toolOutput
	}
	if (scene == "read" || scene == "delegate") && m.calls["read"] == 1 && m.calls["delegate"] == 1 {
		select {
		case <-m.overlap:
		default:
			close(m.overlap)
		}
	}
	m.mu.Unlock()
	if toolOutput == "" && tool != "" {
		select {
		case <-m.overlap:
		case <-time.After(15 * time.Second):
			m.t.Error("the two Native review requests did not overlap")
			http.Error(w, "parallel fixture timed out", http.StatusBadGateway)
			return
		case <-r.Context().Done():
			return
		}
	}
	change, finish := obj{"content": final}, "stop"
	if toolOutput == "" && tool != "" {
		args, _ := json.Marshal(input)
		finish = "tool_calls"
		change = obj{"tool_calls": []obj{{"index": 0, "id": "call_parallel_" + scene, "type": "function",
			"function": obj{"name": tool, "arguments": string(args)}}}}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for i, delta := range []obj{{"role": "assistant"}, change, {}} {
		var outcome any
		if i == 2 {
			outcome = finish
		}
		raw, _ := json.Marshal(obj{"id": "chatcmpl-parallel-" + scene, "object": "chat.completion.chunk",
			"model": body.Model, "created": 1, "choices": []obj{{"index": 0, "delta": delta, "finish_reason": outcome}}})
		fmt.Fprintf(w, "data: %s\n\n", raw)
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func TestActualParallelWorkflow(t *testing.T) {
	root := os.Getenv("EZ_PARALLEL_REAL_ROOT")
	if root == "" {
		t.Skip("requires disposable V1 and V2 Native profiles")
	}
	canonical, err := filepath.EvalSymlinks(root)
	home, homeErr := os.UserHomeDir()
	if err != nil || homeErr != nil || !filepath.IsAbs(canonical) || canonical == filepath.Join(home, ".local/share/ez-code-dev") || canonical != Root() {
		t.Fatal("set both EZ_PARALLEL_REAL_ROOT and EZ_CODE_INSTANCE_ROOT to the same real temporary fixture directory")
	}
	if _, err := os.Stat(filepath.Join(root, "projects.sqlite")); !os.IsNotExist(err) {
		t.Fatal("parallel fixture requires a fresh registry")
	}
	raw, err := os.ReadFile(filepath.Join(root, "providers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var configs []Config
	if err := json.Unmarshal(raw, &configs); err != nil {
		t.Fatal(err)
	}
	pinned := map[string]string{"v1": "1.19.6", "v2": "2.4.3"}
	providers := map[string]string{}
	for _, config := range configs {
		profile, err := filepath.EvalSymlinks(config.Profile)
		if err != nil || !strings.HasPrefix(profile, canonical+"/profiles/") ||
			config.NativeConfig != "" || pinned[config.Protocol] != config.Version ||
			providers[config.Protocol] != "" {
			t.Fatal("fixture must use two distinct configured pinned managed profiles")
		}
		providers[config.Protocol] = config.ID
	}
	if len(configs) != 2 || providers["v1"] == "" || providers["v2"] == "" {
		t.Fatal("both pinned Native profiles are required")
	}
	dir := filepath.Join(root, "test-workspaces", "demo")
	if err := os.WriteFile(filepath.Join(dir, "review.txt"), []byte(parallelFile), 0600); err != nil {
		t.Fatal(err)
	}
	model := &parallelModel{t: t, calls: map[string]int{}, seen: map[string]string{}, overlap: make(chan struct{})}
	local := httptest.NewServer(http.HandlerFunc(model.serve))
	defer local.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 115*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- daemonWithModel(ctx, func(context.Context, *atomic.Uint64, *modelBarrier) (string, error) {
			return local.URL + "/v1", nil
		})
	}()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("daemon stopped with error: %v", err)
			}
		case <-time.After(15 * time.Second):
			t.Error("daemon cleanup did not complete")
		}
	}()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket())
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 8 * time.Second}
	call := func(method, path string, input any, output any) (int, string, error) {
		var raw []byte
		if input != nil {
			raw, _ = json.Marshal(input)
		}
		request, err := http.NewRequestWithContext(ctx, method, "http://daemon"+path, bytes.NewReader(raw))
		if err != nil {
			return 0, "", err
		}
		if input != nil {
			request.Header.Set("Content-Type", "application/json")
		}
		response, err := client.Do(request)
		if err != nil {
			return 0, "", err
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err == nil && output != nil && response.StatusCode < 300 {
			err = json.Unmarshal(data, output)
		}
		return response.StatusCode, string(data), err
	}
	request := func(method, path string, input any, output any, want int) {
		t.Helper()
		status, body, err := call(method, path, input, output)
		if err != nil || status != want {
			t.Fatalf("%s %s: status=%d want=%d error=%v response=%s", method, path, status, want, err, body)
		}
	}
	wait := func(label string, check func() bool) {
		t.Helper()
		for !check() {
			select {
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s", label)
			case <-time.After(75 * time.Millisecond):
			}
		}
	}
	var state struct {
		Projects  []Project
		Providers []struct {
			ID, Lifecycle string
			Health        Health
			Models        []string
			Agents        []string
		}
	}
	wait("both Native provider catalogs", func() bool {
		status, _, err := call(http.MethodGet, "/api/state", nil, &state)
		if err != nil || status != 200 {
			return false
		}
		ready := 0
		for _, row := range state.Providers {
			if row.Lifecycle == "failed" {
				t.Fatalf("fixture provider failed to start: %s", row.ID)
			}
			if row.Lifecycle == "running" && row.Health.API && slices.Contains(row.Models, "demo/demo") && slices.Contains(row.Agents, "build") {
				ready++
			}
		}
		return ready == 2
	})
	var projectID, workspaceID string
	for _, project := range state.Projects {
		for _, workspace := range project.Workspaces {
			if workspace.Directory == dir {
				projectID, workspaceID = project.ID, workspace.ID
			}
		}
	}
	if workspaceID == "" {
		t.Fatal("demo workflow workspace missing")
	}
	var original struct{ Key string }
	request("POST", "/api/sessions", obj{"provider": providers["v1"], "project": projectID, "workspace": workspaceID,
		"title": "Original parallel workflow fixture", "agent": "build", "model": "demo/demo"}, &original, 200)
	destination := func(provider string) workflowStepRef {
		return workflowStepRef{Workspace: workspaceID, Provider: providers[provider], Model: "demo/demo", Agent: "build"}
	}
	input := workflowInput{Source: original.Key, Goal: "Check the private parallel fixture", Summary: "Read only the provided source.",
		Files: []workflowFileRef{{Workspace: workspaceID, Path: "review.txt"}}, DAG: []workflowNode{
			{workflowStepRef: destination("v2"), Key: "seed", Mode: "write"},
			{workflowStepRef: destination("v1"), Key: "read", Mode: "review", After: []string{"seed"}},
			{workflowStepRef: destination("v2"), Key: "delegate", Mode: "review", After: []string{"seed"},
				Delegates: []workflowDelegationTarget{{workflowStepRef: destination("v2"), Alias: "fixture-target"}}},
			{workflowStepRef: destination("v2"), Key: "cross", Mode: "review", After: []string{"read", "delegate"}},
		}}
	type previewResult struct {
		Preview      string
		CrossProject bool
		Scope        workflowScope
	}
	var preview previewResult
	request("POST", "/api/workflows/preview", input, &preview, 200)
	if preview.Preview == "" || preview.CrossProject || len(preview.Scope.Steps) != 4 ||
		len(preview.Scope.Files) != 1 || preview.Scope.Files[0].Text != parallelFile {
		t.Fatal("unexpected initial preview")
	}
	var result struct{ Workflow workflowRecord }
	request("POST", "/api/workflows", obj{"preview": preview.Preview}, &result, 201)
	id := result.Workflow.ID
	path := "/api/workflows/" + url.PathEscape(id)
	read := func() workflowRecord {
		var current struct{ Workflow workflowRecord }
		request("GET", path, nil, &current, 200)
		return current.Workflow
	}
	wait("overlapping review, genuine proposal, and V1 receipt review", func() bool {
		wf := read()
		if wf.Status == "failed" || wf.Status == "uncertain" {
			t.Fatalf("parallel workflow failed: %+v", wf.Tasks)
		}
		return len(wf.Proposals) == 1 && wf.Tasks[1].Status == "result-ready" && wf.Tasks[2].Status == "succeeded"
	})
	t.Log("both Native reviews ran concurrently and produced a pending delegation proposal")
	wf := read()
	if wf.Tasks[3].Status != "pending" || len(wf.Tasks) != 4 || wf.Proposals[0].Approved || wf.Proposals[0].Task != wf.Tasks[2].ID {
		t.Fatal("dependent task ran or Native proposal was approved before explicit action")
	}
	request("POST", path+"/continue", obj{"task": wf.Tasks[1].ID}, nil, 200)
	wait("dependent cross-review finalization", func() bool {
		wf := read()
		if wf.Status == "failed" || wf.Status == "uncertain" {
			t.Fatalf("cross-review workflow failed: %+v", wf.Tasks)
		}
		return wf.Tasks[3].Status == "succeeded"
	})
	wf = read()
	if len(wf.Tasks) != 4 || len(wf.Composed) != 4 {
		t.Fatalf("expected four composed results plus an undispatched proposal, got %d tasks and %d results", len(wf.Tasks), len(wf.Composed))
	}
	t.Log("cross-review completed after V1 acknowledgment with the two predecessor results")
	proposal := wf.Proposals[0]
	proposalPath := path + "/proposals/" + url.PathEscape(proposal.ID)
	request("POST", proposalPath+"/approve", obj{"preview": "not-approved"}, nil, 409)
	var offer previewResult
	request("POST", proposalPath+"/preview", obj{}, &offer, 200)
	if offer.Preview == "" || offer.CrossProject || offer.Scope.Source.Session != wf.Tasks[2].Session ||
		len(offer.Scope.Steps) != 1 || offer.Scope.Steps[0].Workspace != workspaceID ||
		offer.Scope.Goal != parallelGoal || len(offer.Scope.Files) != 1 || offer.Scope.Files[0].Text != parallelFile {
		t.Fatalf("unexpected proposal preview")
	}
	model.mu.Lock()
	preApprovalCalls := model.calls["follow"]
	model.mu.Unlock()
	if preApprovalCalls != 0 || len(read().Tasks) != 4 {
		t.Fatal("proposal dispatched before preview approval")
	}
	request("POST", proposalPath+"/approve", obj{"preview": offer.Preview}, nil, 200)
	request("POST", proposalPath+"/approve", obj{"preview": offer.Preview}, nil, 409)
	wait("approved follow-up finalization", func() bool {
		wf := read()
		if wf.Status == "failed" || wf.Status == "uncertain" {
			t.Fatalf("follow-up workflow failed: %+v", wf.Tasks)
		}
		return len(wf.Tasks) == 5 && wf.Tasks[4].Status == "succeeded"
	})
	t.Log("approved delegation completed once in a separate Native session")
	wf = read()
	seenSessions := map[string]bool{original.Key: true}
	for i, want := range []string{parallelSeed, parallelRead, parallelDelegate, parallelCross, parallelFollow} {
		task := wf.Tasks[i]
		if task.Result == nil || task.Result.Text != want || task.Session == "" ||
			!strings.HasPrefix(task.Session, task.Destination.Provider+"~") || seenSessions[task.Session] {
			t.Fatalf("task %d did not retain its own scoped Native result: %+v", i, task)
		}
		seenSessions[task.Session] = true
	}
	if wf.Tasks[1].Status != "reviewed" || !wf.Proposals[0].Approved || wf.Source.Session != original.Key {
		t.Fatal("wrong terminal outcome or original scope")
	}
	var transcript struct{ Messages []Message }
	request("GET", "/api/sessions/"+url.PathEscape(original.Key), nil, &transcript, 200)
	if len(transcript.Messages) != 0 {
		t.Fatal("workflow modified the source transcript")
	}
	originalFile, err := os.ReadFile(filepath.Join(dir, "review.txt"))
	if err != nil || string(originalFile) != parallelFile {
		t.Fatal("workflow modified the source file")
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	for scene, want := range map[string]int{"seed": 1, "read": 2, "delegate": 2, "cross": 1, "follow": 1} {
		if model.calls[scene] != want {
			t.Errorf("model deliveries for %s = %d, want %d", scene, model.calls[scene], want)
		}
	}
	if !strings.Contains(model.seen["read"], parallelFile) ||
		!strings.Contains(model.seen["delegate"], wf.Proposals[0].ID) {
		t.Fatal("real Native tool results did not establish broker ownership")
	}
}
