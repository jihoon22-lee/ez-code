package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPBridgeRejectsCrossSessionAndEnforcesMessageLimit(t *testing.T) {
	dir := t.TempDir()
	workA := t.TempDir()
	workB := t.TempDir()
	reg, projects, err := openProjects(dir, workA)
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()

	p := &Provider{
		Config: Config{ID: "omp-1", Name: "OMP", Version: "19.8.0", Protocol: protocolOMPACP, Profile: filepath.Join(dir, "omp")},
		epoch:  "epoch-sec-1",
		exited: make(chan struct{}),
	}
	s := newState()
	s.registry = reg
	projA := projects[0]
	wsA := projA.Workspaces[0]
	projB := Project{ID: "proj-b", Name: "ProjB", Directory: workB, Workspaces: []Workspace{{ID: "ws-b", Directory: workB}}}
	s.projects[projA.ID] = projA
	s.projects[projB.ID] = projB
	s.providers["omp-1"] = p
	s.health["omp-1"] = Health{Process: true, API: true}
	s.sessions["omp-1~ses-a"] = Session{Key: "omp-1~ses-a", Native: "ses-a", Provider: "omp-1", Project: projA.ID, Workspace: wsA.ID, Title: "A", Status: "running"}
	s.sessions["omp-1~ses-b"] = Session{Key: "omp-1~ses-b", Native: "ses-b", Provider: "omp-1", Project: projB.ID, Workspace: "ws-b", Title: "B", Status: "idle"}
	s.surfaces = newSurfaceBroker(s)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bridgeURL, secret, err := s.surfaces.startMCPBridge(ctx, p)
	if err != nil {
		t.Fatal(err)
	}

	call := func(headers map[string]string, args obj) obj {
		t.Helper()
		raw, _ := json.Marshal(obj{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params":  obj{"name": "ez_surface", "arguments": args},
		})
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, bridgeURL, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body obj
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return body
	}

	doc := obj{"kind": "review", "title": "Summary", "fallback": "ok", "sections": []obj{{"title": "S", "text": "body"}}}

	// 1. Cross-session spoofing via X-Ez-Session header is denied.
	crossSess := call(map[string]string{"X-Ez-Session": "ses-a"}, obj{"session_id": "ses-b", "document": doc})
	if object(crossSess["result"])["isError"] != true {
		t.Fatalf("expected cross-session call to be rejected, got %+v", crossSess)
	}

	// 2. Cross-workspace spoofing via X-Ez-Directory header is denied.
	crossDir := call(map[string]string{"X-Ez-Directory": workA}, obj{"session_id": "ses-b", "document": doc})
	if object(crossDir["result"])["isError"] != true {
		t.Fatalf("expected cross-workspace call to be rejected, got %+v", crossDir)
	}

	// 3. Idle session without binding header is rejected.
	idleRes := call(nil, obj{"session_id": "ses-b", "document": doc})
	if object(idleRes["result"])["isError"] != true {
		t.Fatalf("expected idle session without binding header to be rejected, got %+v", idleRes)
	}

	// 4. Unknown fields in arguments are rejected.
	unknownRes := call(map[string]string{"X-Ez-Session": "ses-a"}, obj{"session_id": "ses-a", "document": doc, "unexpected": true})
	if object(unknownRes["result"])["isError"] != true {
		t.Fatalf("expected unknown field to be rejected, got %+v", unknownRes)
	}

	// 5. Omitting message_id cannot bypass surfaceMessageLimit (4 per message).
	for i := range surfaceMessageLimit {
		okRes := call(map[string]string{"X-Ez-Session": "ses-a"}, obj{"session_id": "ses-a", "document": doc})
		if object(okRes["result"])["isError"] == true {
			t.Fatalf("call %d unexpectedly failed: %+v", i+1, okRes)
		}
	}
	overLimit := call(map[string]string{"X-Ez-Session": "ses-a"}, obj{"session_id": "ses-a", "document": doc})
	if object(overLimit["result"])["isError"] != true {
		t.Fatalf("expected 5th surface call without message_id to hit limit, got %+v", overLimit)
	}
}

func TestV2ExecutionToolAcceptsPiOMPTimestamps(t *testing.T) {
	piTool := obj{
		"type": "tool",
		"id":   "call-1",
		"name": "read_file",
		"state": obj{
			"status": "completed",
			"time":   obj{"start": float64(1000), "end": float64(1500)},
		},
	}
	events, err := v2ExecutionTool("ses-1", "msg-1", piTool)
	if err != nil {
		t.Fatalf("v2ExecutionTool failed on Pi/OMP shape: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("expected 2 events (input.started + tool.success), got %d: %+v", len(events), events)
	}
	if events[1]["type"] != "session.tool.success" {
		t.Fatalf("unexpected second event type: %+v", events[1])
	}
}

func TestBoundaryTransferMultiRefAndCapacityAfterUse(t *testing.T) {
	var ts transferStore
	ref1 := transferApproval{Session: "s1", Kind: "file", Value: "a.go", SourceWorkspace: "ws-b", Target: "p-b"}
	ref2 := transferApproval{Session: "s1", Kind: "file", Value: "b.go", SourceWorkspace: "ws-b", Target: "p-b"}

	id1, err := ts.ask(ref1)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ts.answer("s1", id1, "once"); !ok {
		t.Fatal("failed to approve id1")
	}
	// Asking with [ref1, ref2] when only ref1 is approved must NOT consume id1.
	if missing, ok := ts.useAll([]string{id1}, []transferApproval{ref1, ref2}); ok || missing != 1 {
		t.Fatalf("expected missing index 1, got missing=%d ok=%v", missing, ok)
	}
	// Approve ref2 and retry with [id1, id2] -> both succeed atomically.
	id2, err := ts.ask(ref2)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ts.answer("s1", id2, "once"); !ok {
		t.Fatal("failed to approve id2")
	}
	if missing, ok := ts.useAll([]string{id1, id2}, []transferApproval{ref1, ref2}); !ok || missing != -1 {
		t.Fatalf("expected both grants to succeed atomically, got missing=%d ok=%v", missing, ok)
	}

	// Settling > transferLimit (64) approvals must NOT block new pending requests.
	for i := range transferLimit + 10 {
		r := transferApproval{Session: "s1", Kind: "file", Value: fmt.Sprintf("f%d.go", i), SourceWorkspace: "ws-b", Target: "p-b"}
		id, err := ts.ask(r)
		if err != nil {
			t.Fatalf("ask %d unexpectedly blocked by settled history: %v", i, err)
		}
		ts.answer("s1", id, "reject")
	}
}

func TestSQLiteDSNSpecialPathCharacters(t *testing.T) {
	base := t.TempDir()
	specialDir := filepath.Join(base, "dir?with#chars%20here")
	if err := os.MkdirAll(specialDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(specialDir, "reg#1?.db")
	dsn := sqliteDSN(dbPath)
	if !strings.Contains(dsn, "%3F") || !strings.Contains(dsn, "%23") || !strings.Contains(dsn, "%25") {
		t.Fatalf("expected escaped URI characters in DSN: %s", dsn)
	}
	reg, _, err := openProjects(specialDir, "")
	if err != nil {
		t.Fatalf("openProjects failed on special-char dir: %v", err)
	}
	defer reg.db.Close()
	if err := verifyStoreCopy(context.Background(), filepath.Join(specialDir, "projects.sqlite")); err != nil {
		t.Fatalf("verifyStoreCopy failed on special-char dir: %v", err)
	}
	_ = url.Values{}
}

func TestSharedStateTransientGonePreservesPin(t *testing.T) {
	dir := t.TempDir()
	reg, projects, err := openProjects(dir, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()
	s := newState()
	s.registry = reg
	proj := projects[0]
	ws := proj.Workspaces[0]
	s.projects[proj.ID] = proj
	p := &Provider{Config: Config{ID: "v2", Protocol: protocolOpenCodeV2}, epoch: "ep"}
	s.providers["v2"] = p
	s.sessions["v2~s1"] = Session{Key: "v2~s1", Native: "s1", Provider: "v2", Project: proj.ID, Workspace: ws.ID}

	// Pin the session first.
	if _, _, err := reg.writeShared(context.Background(), sharedPins, "v2~s1", "1", false); err != nil {
		t.Fatal(err)
	}
	// Simulate session transiently disappearing during a draft PUT.
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/sessions/{key}/draft", func(w http.ResponseWriter, r *http.Request) {
		s.putSharedAfter(w, r, sharedDrafts, "transient draft", false, func() {
			s.mu.Lock()
			s.removeSession("v2~s1")
			s.mu.Unlock()
		})
	})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/sessions/v2~s1/draft", strings.NewReader("{}")))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}
	pins, err := reg.listShared(context.Background(), sharedPins, "v2~s1")
	if err != nil || len(pins) != 1 || pins[0].Value != "1" {
		t.Fatalf("pin was wiped by transient draft failure: %+v (err=%v)", pins, err)
	}
}

func TestExternalAgentProfileMark(t *testing.T) {
	profile := "/tmp/ez-profile-test"
	cfg := Config{ID: "omp-ext", Protocol: protocolOMPACP, Management: "external", Profile: profile}
	paths := providerPaths(cfg)
	if paths["EZ_CODE_PROVIDER_PROFILE"] != profile {
		t.Fatalf("expected EZ_CODE_PROVIDER_PROFILE=%q, got %q", profile, paths["EZ_CODE_PROVIDER_PROFILE"])
	}
}

func TestProviderSSEHubClosesSlowSubscriberOnOverflow(t *testing.T) {
	hub := newProviderSSEHub()
	ch, unsub := hub.subscribe()
	defer unsub()
	for i := range 300 {
		hub.emit("text.delta", "s1", obj{"i": i})
	}
	// Drain buffered events and verify the channel was closed rather than silently dropping forever.
	drained := 0
	for range ch {
		drained++
		if drained > 300 {
			t.Fatal("channel did not close on overflow")
		}
	}
}

func TestA2ATasksRespectsStorageScopeAndImportFilter(t *testing.T) {
	s := newState()
	ws := Workspace{ID: "ws-1", Directory: t.TempDir()}
	s.projects["p1"] = Project{ID: "p1", Name: "P1", Workspaces: []Workspace{ws}}
	p := &Provider{Config: Config{ID: "oc", Protocol: protocolOpenCodeV2}}
	p.storageScope = "scope-new"
	s.providers["oc"] = p
	s.sessions["oc~visible"] = Session{Key: "oc~visible", Native: "visible", Provider: "oc", Project: "p1", Workspace: "ws-1", StorageScope: "scope-new", Updated: 100}
	s.sessions["oc~oldstore"] = Session{Key: "oc~oldstore", Native: "oldstore", Provider: "oc", Project: "p1", Workspace: "ws-1", StorageScope: "", Updated: 200}
	s.sessions["oc~filtered"] = Session{Key: "oc~filtered", Native: "filtered", Provider: "oc", Project: "p1", Workspace: "ws-1", StorageScope: "scope-new", Updated: 300}
	s.imports.filters = map[string]importFilter{"ws-1": {p.storedKey(p.ID): {"visible": true}}}

	tasks := s.a2aTasks("p1")
	if len(tasks) != 1 || tasks[0].ID != "oc~visible" {
		t.Fatalf("expected only oc~visible in A2A tasks, got %+v", tasks)
	}
}
