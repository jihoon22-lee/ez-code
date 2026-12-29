package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"ez-code/internal/tasks"
)

func TestSurfaceMCPBridgeInitializeListAndCall(t *testing.T) {
	dir := t.TempDir()
	workDir := t.TempDir()
	reg, projects, err := openProjects(dir, workDir)
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()

	p := &Provider{
		Config: Config{ID: "omp-1", Name: "OMP", Version: "19.1.1", Protocol: protocolOMPACP, Profile: filepath.Join(dir, "omp")},
		epoch:  "epoch-mcp-1",
		exited: make(chan struct{}),
	}
	s := newState()
	s.registry = reg
	proj := projects[0]
	ws := proj.Workspaces[0]
	s.projects[proj.ID] = proj
	s.providers["omp-1"] = p
	s.health["omp-1"] = Health{Process: true, API: true}
	s.sessions["omp-1~ses-1"] = Session{Key: "omp-1~ses-1", Native: "ses-1", Provider: "omp-1", Project: proj.ID, Workspace: ws.ID, Title: "Demo", Status: "running"}
	s.surfaces = newSurfaceBroker(s)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bridge, err := s.surfaces.startMCPBridge(ctx, p)
	if err != nil {
		t.Fatalf("startMCPBridge: %v", err)
	}
	secret := bridge.key("ses-1", ws.Directory)

	callMCP := func(auth string, body any) *http.Response {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, bridge.url, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. Unauthorized request rejected with 401.
	unauth := callMCP("Bearer wrong", obj{"jsonrpc": "2.0", "id": 1, "method": "initialize"})
	unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad bearer, got %d", unauth.StatusCode)
	}

	// 2. Initialize & tools/list succeed.
	initResp := callMCP("Bearer "+secret, obj{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": obj{}})
	var initBody obj
	_ = json.NewDecoder(initResp.Body).Decode(&initBody)
	initResp.Body.Close()
	if str(object(object(initBody["result"])["serverInfo"])["name"]) != "ez-code-surface" {
		t.Fatalf("unexpected initialize result: %+v", initBody)
	}

	listResp := callMCP("Bearer "+secret, obj{"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": obj{}})
	var listBody obj
	_ = json.NewDecoder(listResp.Body).Decode(&listBody)
	listResp.Body.Close()
	if got, want := len(rows(object(listBody["result"])["tools"])), len(mcpSurfaceToolDefs())+len(tasks.Tools()); got != want {
		t.Fatalf("%d MCP tools instead of %d: %+v", got, want, listBody)
	}

	// 3. tools/call ez_surface registers a review surface in surfaceBroker.
	doc := obj{
		"kind":     "review",
		"title":    "OMP Summary",
		"fallback": "All checks green",
		"sections": []obj{
			{"title": "Status", "text": "Build succeeded"},
		},
	}
	callResp := callMCP("Bearer "+secret, obj{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": obj{
			"name": "ez_surface",
			"arguments": obj{
				"session_id": "ses-1",
				"document":   doc,
			},
		},
	})
	var callBody obj
	_ = json.NewDecoder(callResp.Body).Decode(&callBody)
	callResp.Body.Close()
	if object(callBody["result"])["isError"] == true {
		t.Fatalf("ez_surface tool returned error: %+v", callBody)
	}
	owner := surfaceOwner{Session: "omp-1~ses-1", Native: "ses-1", Provider: "omp-1", Project: proj.ID, Workspace: ws.ID, Directory: ws.Directory}
	stored, err := s.surfaces.listSurfaces(owner, p)
	if err != nil || len(stored) != 1 || stored[0].Title != "OMP Summary" {
		t.Fatalf("expected stored A2UI surface, got %+v (err=%v)", stored, err)
	}

	// 4. Scoped workspace slot write + removal.
	wsResp := callMCP("Bearer "+secret, obj{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": obj{
			"name": "ez_surface",
			"arguments": obj{
				"session_id": "ses-1",
				"scope":      "workspace",
				"slot":       "status-card",
				"document":   doc,
			},
		},
	})
	var wsBody obj
	_ = json.NewDecoder(wsResp.Body).Decode(&wsBody)
	wsResp.Body.Close()
	if object(wsBody["result"])["isError"] == true {
		t.Fatalf("workspace scoped ez_surface failed: %+v", wsBody)
	}

	remResp := callMCP("Bearer "+secret, obj{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params": obj{
			"name": "ez_surface_remove",
			"arguments": obj{
				"session_id": "ses-1",
				"scope":      "workspace",
				"slot":       "status-card",
			},
		},
	})
	var remBody obj
	_ = json.NewDecoder(remResp.Body).Decode(&remBody)
	remResp.Body.Close()
	if object(remBody["result"])["isError"] == true {
		t.Fatalf("ez_surface_remove failed: %+v", remBody)
	}
}

func TestSessionTreeReadAndBranch(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "pi-profile")
	agentDir := filepath.Join(profile, "agent")
	workDir := filepath.Join(dir, "work")
	sessDir := filepath.Join(agentDir, "sessions", encodePiSessionDir(workDir))
	if err := os.MkdirAll(sessDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}

	srcFile := filepath.Join(sessDir, "2026-12-17T16-00-00-000Z_pi-root-1.jsonl")
	lines := []string{
		fmt.Sprintf(`{"type":"session","version":3,"id":"pi-root-1","timestamp":"2026-12-17T16:00:00.000Z","cwd":%q}`, workDir),
		`{"type":"model_change","id":"m0","parentId":null,"timestamp":"2026-12-17T16:00:01.000Z","provider":"pics","modelId":"PICS LLM"}`,
		`{"type":"message","id":"u1","parentId":"m0","timestamp":"2026-12-17T16:00:02.000Z","message":{"role":"user","content":"Step 1","timestamp":1797523202000}}`,
		`{"type":"message","id":"a1","parentId":"u1","timestamp":"2026-12-17T16:00:03.000Z","message":{"role":"assistant","content":[{"type":"text","text":"Answer 1"}],"provider":"pics","model":"PICS LLM","timestamp":1797523203000}}`,
		`{"type":"message","id":"u2","parentId":"a1","timestamp":"2026-12-17T16:00:04.000Z","message":{"role":"user","content":"Step 2","timestamp":1797523204000}}`,
		`{"type":"message","id":"a2","parentId":"u2","timestamp":"2026-12-17T16:00:05.000Z","message":{"role":"assistant","content":[{"type":"text","text":"Answer 2"}],"provider":"pics","model":"PICS LLM","timestamp":1797523205000}}`,
	}
	if err := os.WriteFile(srcFile, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	pPi := &Provider{Config: Config{ID: "pi-1", Protocol: protocolPiRPC, Profile: profile, Management: "managed"}}
	pOC := &Provider{Config: Config{ID: "oc-1", Protocol: protocolOpenCodeV2, Profile: filepath.Join(dir, "oc")}}
	if !pPi.supportsReadOnlyReview() {
		t.Fatal("expected pi-rpc to support read-only review")
	}
	pOMP := &Provider{Config: Config{Protocol: protocolOMPACP}, catalog: new(atomic.Pointer[nativeCatalog])}
	if pOMP.supportsReadOnlyReview() {
		t.Fatal("OMP review offered before discovering ACP modes")
	}
	pOMP.catalog.Store(&nativeCatalog{agents: []string{"default"}})
	if pOMP.supportsReadOnlyReview() {
		t.Fatal("OMP review offered without ACP plan mode")
	}
	pOMP.catalog.Store(&nativeCatalog{agents: []string{"default", "plan"}})
	if !pOMP.supportsReadOnlyReview() {
		t.Fatal("expected OMP review with confirmed ACP plan mode")
	}

	s := newState()
	s.projects["p1"] = Project{ID: "p1", Name: "Demo", Directory: workDir, Workspaces: []Workspace{{ID: "w1", Directory: workDir}}}
	s.providers["pi-1"] = pPi
	s.providers["oc-1"] = pOC
	s.sessions["pi-1~pi-root-1"] = Session{Key: "pi-1~pi-root-1", Native: "pi-root-1", Provider: "pi-1", Project: "p1", Workspace: "w1", Title: "Root", Model: "pics/PICS LLM", Agent: "build"}
	s.sessions["oc-1~oc-sess-1"] = Session{Key: "oc-1~oc-sess-1", Native: "oc-sess-1", Provider: "oc-1", Project: "p1", Workspace: "w1", Title: "OC"}

	mux := http.NewServeMux()
	s.sessionTreeRoutes(mux)

	// 1. OpenCode V2 returns supported: false cleanly.
	ocRec := httptest.NewRecorder()
	mux.ServeHTTP(ocRec, httptest.NewRequest("GET", "/api/sessions/oc-1~oc-sess-1/tree", nil))
	if ocRec.Code != 200 {
		t.Fatalf("oc tree status = %d", ocRec.Code)
	}
	var ocRes obj
	_ = json.Unmarshal(ocRec.Body.Bytes(), &ocRes)
	if ocRes["supported"] != false {
		t.Fatalf("expected supported=false for v2, got %+v", ocRes)
	}

	// 2. Pi session returns 4 message nodes with activeLeafId == "a2".
	treeRec := httptest.NewRecorder()
	mux.ServeHTTP(treeRec, httptest.NewRequest("GET", "/api/sessions/pi-1~pi-root-1/tree", nil))
	if treeRec.Code != 200 {
		t.Fatalf("pi tree status = %d: %s", treeRec.Code, treeRec.Body.String())
	}
	var treeRes struct {
		Supported    bool            `json:"supported"`
		ActiveLeafID string          `json:"activeLeafId"`
		Nodes        []jsonlTreeNode `json:"nodes"`
	}
	if err := json.Unmarshal(treeRec.Body.Bytes(), &treeRes); err != nil {
		t.Fatal(err)
	}
	if !treeRes.Supported || treeRes.ActiveLeafID != "a2" || len(treeRes.Nodes) != 4 {
		t.Fatalf("unexpected tree response: %+v", treeRes)
	}

	// 3. Branch from intermediate node "a1" (excluding u2/a2).
	brRec := httptest.NewRecorder()
	mux.ServeHTTP(brRec, httptest.NewRequest("POST", "/api/sessions/pi-1~pi-root-1/branch", strings.NewReader(`{"entryId":"a1","title":"Alternate path"}`)))
	if brRec.Code != 200 {
		t.Fatalf("branch status = %d: %s", brRec.Code, brRec.Body.String())
	}
	var brRes struct {
		Key    string `json:"key"`
		Native string `json:"native"`
		Title  string `json:"title"`
	}
	if err := json.Unmarshal(brRec.Body.Bytes(), &brRes); err != nil {
		t.Fatal(err)
	}
	if brRes.Title != "Alternate path" || brRes.Native == "" {
		t.Fatalf("unexpected branch response: %+v", brRes)
	}
	brFile := findAgentSessionFile(filepath.Join(agentDir, "sessions"), brRes.Native)
	if brFile == "" {
		t.Fatalf("branched JSONL file not found for %s", brRes.Native)
	}
	parsed, err := parseJSONLFile(brFile)
	if err != nil {
		t.Fatal(err)
	}
	msgs := jsonlToV2Messages(parsed.ActiveBranch)
	if len(msgs) != 2 || parsed.Summary.Title != "Alternate path" || parsed.Summary.ParentSession != srcFile {
		t.Fatalf("unexpected branched session: msgs=%d summary=%+v", len(msgs), parsed.Summary)
	}
}

func TestAgentEditableConfigRoutes(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("EZ_CODE_HOME", dir)
	ompProfile := filepath.Join(dir, "omp")
	piProfile := filepath.Join(dir, "pi")
	if err := os.MkdirAll(filepath.Join(ompProfile, "agent"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(piProfile, "agent"), 0o700); err != nil {
		t.Fatal(err)
	}
	s := newState()
	s.controls = map[string]*providerControl{
		"omp-1": {config: Config{ID: "omp-1", Protocol: protocolOMPACP, Profile: ompProfile, Management: "managed"}},
		"pi-1":  {config: Config{ID: "pi-1", Protocol: protocolPiRPC, Profile: piProfile, Management: "managed"}},
	}

	mux := http.NewServeMux()
	s.providerConfigRoutes(mux)

	// OMP models.yml write & read (YAML format)
	putOMP := httptest.NewRecorder()
	mux.ServeHTTP(putOMP, httptest.NewRequest("PUT", "/api/providers/omp-1/config", configWriteBody(t, mux, "/api/providers/omp-1/config", "models.yml", "providers:\n  pics:\n    models:\n      - id: PICS LLM\n")))
	if putOMP.Code != 200 {
		t.Fatalf("PUT omp models.yml status = %d: %s", putOMP.Code, putOMP.Body.String())
	}
	getOMP := httptest.NewRecorder()
	mux.ServeHTTP(getOMP, httptest.NewRequest("GET", "/api/providers/omp-1/config?file=models.yml", nil))
	if getOMP.Code != 200 || !strings.Contains(getOMP.Body.String(), `"format":"yaml"`) || !strings.Contains(getOMP.Body.String(), "PICS LLM") {
		t.Fatalf("GET omp models.yml unexpected: %d %s", getOMP.Code, getOMP.Body.String())
	}

	// Reject disallowed filename
	badFile := httptest.NewRecorder()
	mux.ServeHTTP(badFile, httptest.NewRequest("GET", "/api/providers/omp-1/config?file=../../etc/passwd", nil))
	if badFile.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad file name, got %d", badFile.Code)
	}

	// Pi settings.json write & read (JSON validation)
	badJSON := httptest.NewRecorder()
	mux.ServeHTTP(badJSON, httptest.NewRequest("PUT", "/api/providers/pi-1/config", strings.NewReader(`{"file":"settings.json","content":"not-json"}`)))
	if badJSON.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid pi settings.json, got %d", badJSON.Code)
	}
	putPi := httptest.NewRecorder()
	mux.ServeHTTP(putPi, httptest.NewRequest("PUT", "/api/providers/pi-1/config", configWriteBody(t, mux, "/api/providers/pi-1/config", "settings.json", "{\"defaultThinkingLevel\":\"high\"}")))
	if putPi.Code != 200 {
		t.Fatalf("PUT pi settings.json status = %d: %s", putPi.Code, putPi.Body.String())
	}
	getPi := httptest.NewRecorder()
	mux.ServeHTTP(getPi, httptest.NewRequest("GET", "/api/providers/pi-1/config?file=settings.json", nil))
	if getPi.Code != 200 || !strings.Contains(getPi.Body.String(), "defaultThinkingLevel") {
		t.Fatalf("GET pi settings.json unexpected: %d %s", getPi.Code, getPi.Body.String())
	}
}
