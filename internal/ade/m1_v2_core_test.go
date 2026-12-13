package ade

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSQLitePragmasEnabled(t *testing.T) {
	root := t.TempDir()
	demo := filepath.Join(root, "demo")
	reg, _, err := openProjects(root, demo)
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()

	var journal string
	if err := reg.db.QueryRow("PRAGMA journal_mode").Scan(&journal); err != nil {
		t.Fatal(err)
	}
	if strings.ToLower(journal) != "wal" {
		t.Fatalf("expected WAL journal_mode, got %q", journal)
	}
	var fk int
	if err := reg.db.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil {
		t.Fatal(err)
	}
	if fk != 1 {
		t.Fatalf("expected foreign_keys=1, got %d", fk)
	}
}

func TestPrioritizeModelsPlacesDefaultFirst(t *testing.T) {
	models := []string{
		"opencode/beam-free",
		"opencode/big-pickle",
		"opencode/deepseek-v4.1-flash-free",
		"pics/PICS LLM",
		"anthropic/claude-sonnet",
	}
	got := prioritizeModels(models, "pics/PICS LLM")
	want := []string{
		"pics/PICS LLM",
		"anthropic/claude-sonnet",
		"opencode/big-pickle",
		"opencode/beam-free",
		"opencode/deepseek-v4.1-flash-free",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestReasoningAndToolStreamingEvents(t *testing.T) {
	s := newState()
	p := &Provider{Config: Config{ID: "v2", Protocol: "v2", Version: "2.4.3"}, epoch: "ep1"}
	s.providers[p.ID] = p
	s.save(p, obj{"id": "ses_1", "title": "test"}, "running", nil)

	s.nativeEvent(context.Background(), p, obj{
		"type": "session.reasoning.delta",
		"data": obj{"sessionID": "ses_1", "assistantMessageID": "msg_1", "delta": "thinking step 1"},
	})
	s.nativeEvent(context.Background(), p, obj{
		"type": "session.tool.failed",
		"data": obj{
			"sessionID":          "ses_1",
			"assistantMessageID": "msg_1",
			"callID":             "call_1",
			"name":               "shell",
			"input":              obj{"command": "go test ./..."},
		},
	})

	var sawReasoning, sawTool bool
	for _, ev := range s.history {
		if ev.Key != "v2~ses_1" {
			continue
		}
		if ev.Kind == "reasoning-delta" && strings.Contains(string(ev.Data), "thinking step 1") {
			sawReasoning = true
		}
		if ev.Kind == "tool-update" && strings.Contains(string(ev.Data), "go test ./...") && strings.Contains(string(ev.Data), `"status":"error"`) {
			sawTool = true
		}
	}
	if !sawReasoning {
		t.Fatal("missing reasoning-delta event")
	}
	if !sawTool {
		t.Fatal("missing tool-update event")
	}
}

func TestConversationPartsSuppressesIdleAndPreservesRichToolData(t *testing.T) {
	p := &Provider{Config: Config{ID: "v2", Protocol: "v2", Version: "2.4.3"}}
	// 1. Idle row must NOT emit a phantom event message
	if _, ok := p.conversationMessage(obj{"id": "ev_idle", "type": "idle", "outcome": "succeeded"}, true); ok {
		t.Fatal("idle row should be suppressed from chat transcript")
	}
	// 2. Assistant message with reasoning, tool input/output/diff, usage, and finish
	msg, ok := p.conversationMessage(obj{
		"id":     "msg_a",
		"type":   "assistant",
		"model":  obj{"providerID": "pics", "id": "PICS LLM"},
		"finish": "stop",
		"cost":   0.0,
		"tokens": obj{"input": float64(1200), "output": float64(340), "reasoning": float64(80)},
		"text":   "Done",
		"content": []any{
			obj{"id": "r1", "type": "reasoning", "text": "checking main.py"},
			obj{
				"id":   "t1",
				"type": "tool",
				"name": "edit",
				"state": obj{
					"status":   "completed",
					"title":    "Edit main.py",
					"input":    obj{"filePath": "main.py", "oldString": "a", "newString": "b"},
					"output":   "updated",
					"metadata": obj{"diff": "-a\n+b"},
					"time":     obj{"start": float64(1000), "end": float64(1250)},
				},
			},
		},
	}, true)
	if !ok {
		t.Fatal("expected assistant message")
	}
	if msg.Model != "pics/PICS LLM" || msg.Finish != "stop" {
		t.Fatalf("unexpected metadata: model=%q finish=%q", msg.Model, msg.Finish)
	}
	if msg.Usage == nil || msg.Usage.Input != 1200 || msg.Usage.Output != 340 || msg.Usage.Reasoning != 80 {
		t.Fatalf("unexpected usage: %+v", msg.Usage)
	}
	var foundEdit bool
	for _, part := range msg.Parts {
		if part.Kind == "tool" && part.Name == "edit" {
			foundEdit = true
			if part.Diff != "-a\n+b" || part.Output != "updated" || part.DurationMs != 250 || part.Input["oldString"] != "a" {
				t.Fatalf("lost structured tool fields: %+v", part)
			}
		}
	}
	if !foundEdit {
		t.Fatal("missing edit tool part")
	}
}

func TestSanitizedStructuredNativeErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(obj{"error": obj{"message": "rate limit exceeded for sk-1234567890abcdef1234"}})
	}))
	defer srv.Close()
	p := &Provider{address: srv.URL, client: srv.Client(), password: "secret"}
	_, err := p.call(context.Background(), "POST", "/api/session/s/prompt", obj{})
	rec := httptest.NewRecorder()
	nativeError(rec, err)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "rate limit exceeded") || strings.Contains(body, "sk-1234567890abcdef1234") {
		t.Fatalf("unexpected sanitized error body: %q", body)
	}
}

func TestBuildProviderPATHIncludesDevToolchains(t *testing.T) {
	p := buildProviderPATH(Config{ID: "v2", Protocol: "v2"})
	if !strings.Contains(p, "/usr/bin") || !strings.Contains(p, "/usr/local/bin") {
		t.Fatalf("PATH missing standard dev directories: %q", p)
	}
	f := false
	restricted := buildProviderPATH(Config{ID: "demo", Protocol: "v2", InheritPath: &f})
	if restricted != "/usr/bin:/bin" {
		t.Fatalf("explicit InheritPath=false not respected: %q", restricted)
	}
}

func TestQueryProviderExtensions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/mcp":
			_ = json.NewEncoder(w).Encode(obj{"data": []obj{{"name": "github", "status": obj{"status": "failed", "error": "token rejected"}}}})
		case "/api/skill":
			_ = json.NewEncoder(w).Encode(obj{"data": []obj{{"id": "review-pr", "name": "review-pr", "description": "Review pull requests", "path": "/builtin/review-pr.md"}}})
		case "/api/agent":
			_ = json.NewEncoder(w).Encode(obj{"data": []obj{{"id": "build", "mode": "primary"}}})
		case "/api/command":
			_ = json.NewEncoder(w).Encode(obj{"data": []obj{{"name": "compact", "description": "Compact context"}}})
		case "/api/config":
			_ = json.NewEncoder(w).Encode([]obj{{"type": "document", "info": obj{"plugins": []string{"/p/ez-code-surface-kit"}}}})
		case "/api/plugin":
			_ = json.NewEncoder(w).Encode(obj{"data": []obj{{"id": "ez-code-native-surface-kit", "source": obj{"type": "local", "path": "/p"}, "features": obj{"server": true}, "state": obj{"status": "active"}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p := &Provider{Config: Config{ID: "v2", Name: "OpenCode 2.4.3", Version: "2.4.3", Protocol: "v2"}, address: srv.URL, client: srv.Client()}
	res := queryProviderExtensions(context.Background(), p, "/tmp/repo")
	if res["online"] != true {
		t.Fatalf("expected online=true: %+v", res)
	}
	mcp, skills, plugins := res["mcp"].([]extensionItem), res["skills"].([]extensionItem), res["plugins"].([]extensionItem)
	if len(mcp) != 1 || mcp[0].Status != "failed" || mcp[0].Error != "token rejected" ||
		len(skills) != 1 || skills[0].Source != "/builtin/review-pr.md" || skills[0].Origin != "builtin" ||
		len(plugins) != 1 || plugins[0].Name != "ez-code-native-surface-kit" || plugins[0].Status != "active" {
		t.Fatalf("unexpected extensions payload: %+v", res)
	}
}
