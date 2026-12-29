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
	"testing"
	"time"
)

func TestProviderUXOMPExtensionsQuotaAndToolLocations(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "omp-profile")
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(filepath.Join(profile, "agent"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	mockScript := filepath.Join(dir, "mock-omp-ux.py")
	scriptBody := `#!/usr/bin/env python3
import json, sys, os

if "--version" in sys.argv:
    print("omp/19.8.0")
    sys.exit(0)

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

exts = [{"id": "ext-git", "providerId": "git-helper", "name": "Git Helper", "enabled": True, "source": "bundled", "description": "Git utilities"}]

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    mid = msg.get("id")
    method = msg.get("method", "")
    params = msg.get("params") or {}
    if method == "initialize":
        send({"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": 1, "agentInfo": {"name": "omp", "version": "19.8.0"}}})
    elif method == "session/new":
        send({"jsonrpc": "2.0", "id": mid, "result": {
            "sessionId": "acp-ux-1",
            "configOptions": [
                {"id": "model", "currentValue": "mock/m1", "options": [{"value": "mock/m1", "name": "Mock 1"}]},
                {"id": "mode", "currentValue": "default", "options": [{"value": "default", "name": "Default"}]},
            ],
        }})
    elif method == "_omp/extensions":
        send({"jsonrpc": "2.0", "id": mid, "result": {"extensions": exts}})
    elif method == "_omp/extensions/toggle":
        pid = params.get("providerId")
        enabled = bool(params.get("enabled"))
        for e in exts:
            if e["providerId"] == pid:
                e["enabled"] = enabled
        send({"jsonrpc": "2.0", "id": mid, "result": {"enabled": enabled}})
    elif method == "_omp/usage":
        send({"jsonrpc": "2.0", "id": mid, "result": {"reports": [{"provider": "stencil", "window": "5h", "usedPercent": 42, "resetsAt": "2026-12-18T12:00:00Z"}]}})
    elif method == "session/prompt":
        sid = params["sessionId"]
        send({"jsonrpc": "2.0", "method": "session/update", "params": {
            "sessionId": sid,
            "update": {
                "sessionUpdate": "tool_call",
                "messageId": "m-ux-1",
                "toolCallId": "tc-edit-1",
                "title": "edit",
                "kind": "edit",
                "_meta": {"intent": "Fix login retry backoff"},
                "locations": [{"path": "src/auth.ts", "line": 42}],
                "rawInput": {"path": "src/auth.ts"}
            }
        }})
        send({"jsonrpc": "2.0", "method": "session/update", "params": {
            "sessionId": sid,
            "update": {
                "sessionUpdate": "tool_call_update",
                "messageId": "m-ux-1",
                "toolCallId": "tc-edit-1",
                "title": "edit",
                "status": "completed",
                "locations": [{"path": "src/auth.ts", "line": 42}],
                "content": [{"type": "text", "text": "applied"}]
            }
        }})
        send({"jsonrpc": "2.0", "id": mid, "result": {"stopReason": "end_turn"}})
    else:
        send({"jsonrpc": "2.0", "id": mid, "result": {}})
`
	if err := os.WriteFile(mockScript, []byte(scriptBody), 0700); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	p, err := startOMPACPProvider(ctx, Config{
		ID: "omp-ux", Name: "OMP UX", Protocol: protocolOMPACP,
		Executable: mockScript, Profile: profile, Management: "managed",
	}, work, nil)
	if err != nil {
		t.Fatalf("start omp ux: %v", err)
	}
	defer func() { cancel(); <-p.exited }()
	choices, err := p.discoverChoices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p.catalog.Store(choices)

	s := newState()
	s.controls = map[string]*providerControl{"omp-ux": {config: p.Config, lifecycle: "running"}}
	s.providers["omp-ux"] = p
	s.health["omp-ux"] = Health{Process: true, API: true, Stream: true}
	mux := http.NewServeMux()
	s.providerUXRoutes(mux)

	// 1. GET /api/providers/omp-ux/agent-extensions
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/providers/omp-ux/agent-extensions", nil))
	if rr.Code != 200 {
		t.Fatalf("agent-extensions status %d: %s", rr.Code, rr.Body.String())
	}
	var extResp struct {
		Supported  bool  `json:"supported"`
		Extensions []obj `json:"extensions"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &extResp); err != nil || !extResp.Supported || len(extResp.Extensions) != 1 || extResp.Extensions[0]["enabled"] != true {
		t.Fatalf("unexpected extResp: %+v err=%v", extResp, err)
	}

	// 2. PATCH /api/providers/omp-ux/agent-extensions/git-helper (toggle off)
	rr = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPatch, "/api/providers/omp-ux/agent-extensions/git-helper", bytes.NewBufferString(`{"enabled":false}`))
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("toggle status %d: %s", rr.Code, rr.Body.String())
	}

	// Verify toggled off
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/providers/omp-ux/agent-extensions", nil))
	if err := json.Unmarshal(rr.Body.Bytes(), &extResp); err != nil || extResp.Extensions[0]["enabled"] != false {
		t.Fatalf("expected toggled false, got %+v", extResp)
	}

	// 3. GET /api/providers/omp-ux/quota
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/providers/omp-ux/quota", nil))
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"usedPercent":42`) {
		t.Fatalf("unexpected quota response (%d): %s", rr.Code, rr.Body.String())
	}

	// 4. Tool _meta.intent & locations[].line in SSE + conversationMessage
	toolMetaCh := make(chan obj, 2)
	connected := make(chan struct{})
	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	go func() {
		_ = p.subscribe(subCtx, func() { close(connected) }, func(e obj) {
			if str(e["type"]) == "session.tool.success" {
				toolMetaCh <- object(object(e["data"])["metadata"])
			}
		}, nil)
	}()
	<-connected

	scoped := p.inWorkspace("p1", Workspace{ID: "w1", Directory: work})
	created, err := scoped.create(ctx, "UX session", "default", "mock/m1")
	if err != nil {
		t.Fatal(err)
	}
	if err := scoped.prompt(ctx, str(created["id"]), "Edit auth", "default", "mock/m1"); err != nil {
		t.Fatal(err)
	}
	select {
	case meta := <-toolMetaCh:
		if str(meta["intent"]) != "Fix login retry backoff" {
			t.Fatalf("expected intent metadata, got %+v", meta)
		}
		locs := rows(meta["locations"])
		if len(locs) != 1 || str(object(locs[0])["path"]) != "src/auth.ts" || object(locs[0])["line"] != float64(42) {
			t.Fatalf("expected src/auth.ts:42 location, got %+v", locs)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for tool metadata SSE")
	}

	// Verify conversationMessage extracts intent & locations cleanly
	hm, ok := p.conversationMessage(obj{
		"id":   "m-ux-1",
		"type": "assistant",
		"time": obj{"created": float64(1000), "completed": float64(1500)},
		"content": []any{obj{
			"id":   "tc-edit-1",
			"type": "tool",
			"name": "edit",
			"state": obj{
				"status":   "completed",
				"output":   "applied",
				"metadata": obj{"intent": "Fix login retry backoff", "locations": []any{obj{"path": "src/auth.ts", "line": float64(42)}}},
			},
		}},
	}, true)
	if !ok || len(hm.Parts) != 1 || hm.Parts[0].Intent != "Fix login retry backoff" || len(hm.Parts[0].Locations) != 1 || hm.Parts[0].Locations[0].Line != 42 {
		t.Fatalf("unexpected conversationMessage tool part: %+v", hm.Parts)
	}
}

func TestProviderUXPiMCPConfigAndSessionAssets(t *testing.T) {
	// 1. Pi mcp.json config editor route
	dir := t.TempDir()
	profile := filepath.Join(dir, "pi-profile")
	if err := os.MkdirAll(filepath.Join(profile, "agent"), 0700); err != nil {
		t.Fatal(err)
	}
	s := newState()
	cfg := Config{ID: "pi-cfg", Protocol: protocolPiRPC, Profile: profile, Management: "managed"}
	s.controls = map[string]*providerControl{"pi-cfg": {config: cfg}}
	mux := http.NewServeMux()
	s.providerConfigRoutes(mux)

	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/providers/pi-cfg/config?file=mcp.json", nil))
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "mcp.schema.json") {
		t.Fatalf("unexpected pi mcp.json default (%d): %s", rr.Code, rr.Body.String())
	}
	putReq := httptest.NewRequest(http.MethodPut, "/api/providers/pi-cfg/config", configWriteBody(t, mux, "/api/providers/pi-cfg/config", "mcp.json", "{\"mcpServers\":{\"docs\":{\"url\":\"http://127.0.0.1:9000\"}}}"))
	putReq.Header.Set("Content-Type", "application/json")
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, putReq)
	if rr.Code != 200 {
		t.Fatalf("put pi mcp.json failed (%d): %s", rr.Code, rr.Body.String())
	}

	// 2. OpenCode 2.6.3 session assets & safe media proxy (and 2.5.1 unsupported fallback)
	pngBytes := []byte("\x89PNG\r\n\x1a\nfake-png-body")
	fakeNative := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/experimental/session/ses_263/asset":
			writeJSON(w, obj{
				"data": []obj{{
					"id":        "msg1:generated:0",
					"sessionID": "ses_263",
					"messageID": "msg1",
					"type":      "image",
					"source":    "generated",
					"mime":      "image/png",
					"name":      "diagram.png",
					"key":       "sha256:0123456789abcdef",
					"blobID":    "blob_abcd1234ef56ABCDEFGHIJKLMN",
					"size":      obj{"width": 1024, "height": 768},
					"bytes":     float64(len(pngBytes)),
					"time":      obj{"created": float64(1766000000000), "updated": float64(1766000001000)},
				}},
				"counts": obj{"image": 1},
			})
		case "/api/experimental/blob/blob_abcd1234ef56ABCDEFGHIJKLMN/content":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fakeNative.Close()

	wsDir := filepath.Join(dir, "ws")
	if err := os.MkdirAll(wsDir, 0700); err != nil {
		t.Fatal(err)
	}
	proj := Project{ID: "proj-1", Name: "Test", ConfigTrusted: true, Workspaces: []Workspace{{ID: "ws-1", Directory: wsDir}}}
	p263 := &Provider{Config: Config{ID: "oc263", Protocol: "v2", Version: "2.6.3"}, upstream: true, address: fakeNative.URL, client: fakeNative.Client()}
	p251 := &Provider{Config: Config{ID: "oc251", Protocol: "v2", Version: "2.5.1"}, upstream: true, address: fakeNative.URL, client: fakeNative.Client()}
	s.projects[proj.ID] = proj
	s.providers["oc263"] = p263
	s.providers["oc251"] = p251
	s.sessions["oc263~ses_263"] = Session{Key: "oc263~ses_263", Native: "ses_263", Provider: "oc263", Project: proj.ID, Workspace: "ws-1"}
	s.sessions["oc251~ses_251"] = Session{Key: "oc251~ses_251", Native: "ses_251", Provider: "oc251", Project: proj.ID, Workspace: "ws-1"}

	assetMux := http.NewServeMux()
	s.sessionAssetRoutes(assetMux, s.sessionLookup)

	// 2.6.3 returns asset list with contentUrl
	rr = httptest.NewRecorder()
	assetMux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/sessions/oc263~ses_263/assets", nil))
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"supported":true`) || !strings.Contains(rr.Body.String(), "blob_abcd1234ef56ABCDEFGHIJKLMN/content") {
		t.Fatalf("unexpected 2.6.3 assets (%d): %s", rr.Code, rr.Body.String())
	}

	// 2.6.3 content proxy streams PNG with nosniff
	rr = httptest.NewRecorder()
	assetMux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/sessions/oc263~ses_263/assets/blob_abcd1234ef56ABCDEFGHIJKLMN/content", nil))
	if rr.Code != 200 || rr.Header().Get("Content-Type") != "image/png" || rr.Header().Get("X-Content-Type-Options") != "nosniff" || !bytes.Equal(rr.Body.Bytes(), pngBytes) {
		t.Fatalf("unexpected asset content (%d): ct=%s body=%q", rr.Code, rr.Header().Get("Content-Type"), rr.Body.String())
	}

	// Reject a malformed Blob.ID before calling Native.
	rr = httptest.NewRecorder()
	assetMux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/sessions/oc263~ses_263/assets/..bad/content", nil))
	if rr.Code != 400 {
		t.Fatalf("expected 400 for invalid hash, got %d", rr.Code)
	}

	// 2.5.1 gracefully reports supported: false
	rr = httptest.NewRecorder()
	assetMux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/sessions/oc251~ses_251/assets", nil))
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"supported":false`) {
		t.Fatalf("expected 2.5.1 unsupported, got (%d): %s", rr.Code, rr.Body.String())
	}

	// SSE session.asset.added relays as session-asset event
	s.nativeEvent(context.Background(), p263, obj{"type": "session.asset.added", "data": obj{"sessionID": "ses_263", "id": "msg1:generated:0"}})
	foundAssetEv := false
	for _, ev := range s.history {
		if ev.Key == "oc263~ses_263" && ev.Kind == "session-asset" {
			foundAssetEv = true
		}
	}
	if !foundAssetEv {
		t.Fatalf("expected session-asset SSE event in history")
	}
}
