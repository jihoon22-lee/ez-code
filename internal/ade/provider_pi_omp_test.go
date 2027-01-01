package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ez-code/internal/compat"
)

func TestPiJSONLParsingAndV2MessageConversion(t *testing.T) {
	dir := t.TempDir()
	agentDir := filepath.Join(dir, "agent")
	workDir := filepath.Join(dir, "work")
	if err := os.MkdirAll(workDir, 0700); err != nil {
		t.Fatal(err)
	}

	// 1. Write models.yml (OMP) and models.json (Pi) with pics/PICS LLM.
	if err := os.MkdirAll(agentDir, 0700); err != nil {
		t.Fatal(err)
	}
	modelsYML := `providers:
  pics:
    baseUrl: http://127.0.0.1:9999/v1
    api: openai-completions
    models:
      - id: "PICS LLM"
        name: "PICS LLM"
        reasoning: true
        contextWindow: 1000000
`
	if err := os.WriteFile(filepath.Join(agentDir, "models.yml"), []byte(modelsYML), 0600); err != nil {
		t.Fatal(err)
	}
	meta := readAgentModelMetadata(agentDir)
	pics, ok := meta["pics/PICS LLM"]
	if !ok || pics.ContextWindow != 1000000 || !pics.Reasoning {
		t.Fatalf("unexpected pics model metadata: %+v", pics)
	}

	// 2. Write an OMP v3 JSONL file (leading title line + tree branch + toolCall + toolResult).
	ompDir := filepath.Join(agentDir, "sessions", "-tmp-work")
	if err := os.MkdirAll(ompDir, 0700); err != nil {
		t.Fatal(err)
	}
	ompFile := filepath.Join(ompDir, "2026-12-17T15-00-00-000Z_omp-sess-1.jsonl")
	ompLines := []string{
		`{"type":"title","v":1,"title":"OMP Refactor","updatedAt":"2026-12-17T15:00:10.000Z"}`,
		fmt.Sprintf(`{"type":"session","version":3,"id":"omp-sess-1","timestamp":"2026-12-17T15:00:00.000Z","cwd":%q}`, workDir),
		`{"type":"model_change","id":"e1","parentId":null,"timestamp":"2026-12-17T15:00:01.000Z","model":"pics/PICS LLM"}`,
		`{"type":"thinking_level_change","id":"e2","parentId":"e1","timestamp":"2026-12-17T15:00:01.500Z","thinkingLevel":"high"}`,
		`{"type":"message","id":"e3","parentId":"e2","timestamp":"2026-12-17T15:00:02.000Z","message":{"role":"user","content":[{"type":"text","text":"Check tests"}],"timestamp":1797519602000}}`,
		// Abandoned branch leaf
		`{"type":"message","id":"e4-abandoned","parentId":"e3","timestamp":"2026-12-17T15:00:03.000Z","message":{"role":"assistant","content":[{"type":"text","text":"Old branch answer"}],"provider":"pics","model":"PICS LLM","stopReason":"stop","timestamp":1797519603000}}`,
		// Active branch off e3
		`{"type":"message","id":"e4","parentId":"e3","timestamp":"2026-12-17T15:00:05.000Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"Inspecting repo"},{"type":"toolCall","id":"call_1","name":"bash","arguments":{"command":"go test ./..."}},{"type":"text","text":"All green!"}],"provider":"pics","model":"PICS LLM","stopReason":"stop","usage":{"input":120,"output":45,"cacheRead":10,"cacheWrite":0,"totalTokens":175,"cost":{"total":0.012}},"timestamp":1797519604000}}`,
		`{"type":"message","id":"e5","parentId":"e4","timestamp":"2026-12-17T15:00:06.000Z","message":{"role":"toolResult","toolCallId":"call_1","toolName":"bash","content":[{"type":"text","text":"PASS"}],"isError":false,"timestamp":1797519606000}}`,
	}
	if err := os.WriteFile(ompFile, []byte(strings.Join(ompLines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	summaries, err := new(agentSessions).list(filepath.Join(agentDir, "sessions"), workDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 1 || summaries[0].ID != "omp-sess-1" || summaries[0].Title != "OMP Refactor" || summaries[0].Model != "pics/PICS LLM" || summaries[0].ThinkingLevel != "high" {
		t.Fatalf("unexpected summaries: %+v", summaries)
	}

	parsed, err := parseJSONLFile(ompFile)
	if err != nil {
		t.Fatal(err)
	}
	msgs := jsonlToV2Messages(parsed.ActiveBranch)
	if len(msgs) != 2 {
		t.Fatalf("expected 2 active branch messages (excluding abandoned branch & merged toolResult), got %d: %+v", len(msgs), msgs)
	}
	asst := msgs[1]
	if str(asst["id"]) != "e4" || nativeModel(asst) != "pics/PICS LLM" {
		t.Fatalf("unexpected assistant message: %+v", asst)
	}
	usage := extractMessageUsage(asst)
	if usage == nil || usage.Input != 120 || usage.Output != 45 || usage.CacheRead != 10 || usage.Total != 175 {
		t.Fatalf("unexpected message usage: %+v", usage)
	}
	var foundTool, foundReasoning, foundText bool
	for _, rawPart := range rows(asst["content"]) {
		part := object(rawPart)
		switch str(part["type"]) {
		case "reasoning":
			foundReasoning = str(part["text"]) == "Inspecting repo"
		case "text":
			foundText = str(part["text"]) == "All green!"
		case "tool":
			st := object(part["state"])
			foundTool = str(part["name"]) == "bash" && str(st["status"]) == "completed" && str(st["output"]) == "PASS"
		}
	}
	if !foundReasoning || !foundTool || !foundText {
		t.Fatalf("missing converted parts: reasoning=%v tool=%v text=%v", foundReasoning, foundTool, foundText)
	}
	if len(parsed.TreeNodes) != 3 {
		t.Fatalf("expected 3 tree nodes (user + abandoned + active assistant), got %d", len(parsed.TreeNodes))
	}
}

func TestOMPACPAdapterMockEndToEnd(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "omp-profile")
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}

	mockBin := filepath.Join(dir, "mock-omp")
	script := `#!/usr/bin/env python3
import json, os, sys

if len(sys.argv) > 1 and sys.argv[1] == "--version":
    print("omp/19.1.1")
    sys.exit(0)

agent_dir = os.environ.get("PI_CODING_AGENT_DIR", "")
sess_counter = 0
sessions = {}

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    msg = json.loads(raw)
    mid = msg.get("id")
    method = msg.get("method", "")
    params = msg.get("params") or {}
    if method == "initialize":
        send({"jsonrpc":"2.0","id":mid,"result":{"protocolVersion":1,"agentInfo":{"name":"omp","version":"19.1.1"}}})
    elif method == "session/new":
        sess_counter += 1
        sid = f"acp-sess-{sess_counter}"
        sessions[sid] = params.get("cwd", "")
        send({"jsonrpc":"2.0","id":mid,"result":{
            "sessionId": sid,
            "configOptions": [
                {"id":"mode","options":[{"value":"default"},{"value":"plan"}],"currentValue":"default"},
                {"id":"model","options":[{"value":"pics/PICS LLM","name":"PICS LLM"}],"currentValue":"pics/PICS LLM"},
                {"id":"thinking","options":[{"value":"off"},{"value":"high"}],"currentValue":"high"}
            ]
        }})
    elif method == "session/set_config_option":
        send({"jsonrpc":"2.0","id":mid,"result":{}})
    elif method == "session/close":
        send({"jsonrpc":"2.0","id":mid,"result":{}})
    elif method == "session/fork":
        sess_counter += 1
        send({"jsonrpc":"2.0","id":mid,"result":{"sessionId": f"acp-sess-{sess_counter}"}})
    elif method == "session/prompt":
        sid = params["sessionId"]
        # Emit permission request and wait for client response
        send({"jsonrpc":"2.0","id":"perm-1","method":"session/request_permission","params":{
            "sessionId": sid,
            "toolCall": {"title": "Run shell"},
            "options": [{"optionId": "allow-1", "kind": "allow_once"}, {"optionId": "deny-1", "kind": "reject_once"}]
        }})
        reply_line = sys.stdin.readline()
        reply = json.loads(reply_line)
        allowed = reply.get("result", {}).get("outcome", {}).get("optionId") == "allow-1"
        send({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":sid,"update":{"sessionUpdate":"agent_thought_chunk","messageId":"m1","content":{"type":"text","text":"Thinking..."}}}})
        send({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":sid,"update":{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"Approved!" if allowed else "Denied!"}}}})
        send({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":sid,"update":{"sessionUpdate":"usage_update","used":42,"size":1000000}}})
        # Write JSONL so GET /message reads it
        sdir = os.path.join(agent_dir, "sessions", "-work")
        os.makedirs(sdir, exist_ok=True)
        with open(os.path.join(sdir, f"2026-12-17T15-00-00-000Z_{sid}.jsonl"), "w") as jf:
            jf.write(json.dumps({"type":"session","version":3,"id":sid,"timestamp":"2026-12-17T15:00:00.000Z","cwd":sessions.get(sid,"")})+"\n")
            jf.write(json.dumps({"type":"message","id":"u1","parentId":None,"timestamp":"2026-12-17T15:00:01.000Z","message":{"role":"user","content":[{"type":"text","text":"hi"}],"timestamp":1797519601000}})+"\n")
            jf.write(json.dumps({"type":"message","id":"m1","parentId":"u1","timestamp":"2026-12-17T15:00:02.000Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"Thinking..."},{"type":"text","text":"Approved!" if allowed else "Denied!"}],"provider":"pics","model":"PICS LLM","stopReason":"stop","usage":{"input":10,"output":5,"totalTokens":15},"timestamp":1797519602000}})+"\n")
        send({"jsonrpc":"2.0","id":mid,"result":{"stopReason":"end_turn"}})
`
	if err := os.WriteFile(mockBin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	p, err := startOMPACPProvider(ctx, Config{
		ID:         "omp-mock",
		Name:       "OMP Mock",
		Version:    "19.1.1",
		Protocol:   protocolOMPACP,
		Executable: mockBin,
		Profile:    profile,
		Management: "managed",
	}, work, nil)
	if err != nil {
		t.Fatalf("startOMPACPProvider: %v", err)
	}
	defer func() {
		cancel()
		<-p.exited
	}()

	choices, err := p.discoverChoices(ctx)
	if err != nil {
		t.Fatalf("discoverChoices: %v", err)
	}
	p.catalog.Store(choices)
	if len(choices.models) != 1 || choices.models[0] != "pics/PICS LLM" {
		t.Fatalf("unexpected models: %+v", choices.models)
	}
	if len(choices.agents) != 2 {
		t.Fatalf("unexpected agents: %+v", choices.agents)
	}

	// Subscribe to SSE events before prompting.
	var evMu sync.Mutex
	var events []string
	var textBuf, reasonBuf strings.Builder
	doneCh := make(chan struct{}, 1)
	permCh := make(chan string, 1)
	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	connected := make(chan struct{})
	go func() {
		_ = p.subscribe(subCtx, func() { close(connected) }, func(e obj) {
			typ := str(e["type"])
			data := object(e["data"])
			evMu.Lock()
			events = append(events, typ)
			if typ == "session.text.delta" {
				textBuf.WriteString(str(data["delta"]))
			}
			if typ == "session.reasoning.delta" {
				reasonBuf.WriteString(str(data["delta"]))
			}
			evMu.Unlock()
			if typ == "permission.asked" {
				select {
				case permCh <- str(data["id"]):
				default:
				}
			}
			if typ == "session.execution.succeeded" {
				select {
				case doneCh <- struct{}{}:
				default:
				}
			}
		}, nil)
	}()
	<-connected

	scoped := p.inWorkspace("proj-1", Workspace{ID: "ws-1", Directory: work})
	created, err := scoped.create(ctx, "Test OMP", "default", "pics/PICS LLM")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	sid := str(created["id"])
	if err := scoped.prompt(ctx, sid, "hi", "default", "pics/PICS LLM"); err != nil {
		t.Fatalf("prompt: %v", err)
	}

	// Wait for permission request and approve it via Attention API!
	select {
	case permID := <-permCh:
		reqs, err := scoped.attentionRequests(ctx)
		if err != nil || len(reqs) != 1 || reqs[0].ID != permID {
			t.Fatalf("unexpected attentionRequests: reqs=%+v err=%v", reqs, err)
		}
		if err := scoped.replyAttention(ctx, reqs[0], AttentionReply{Action: "once"}); err != nil {
			t.Fatalf("replyAttention: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ACP permission request")
	}

	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ACP prompt completion")
	}

	evMu.Lock()
	gotText, gotReason := textBuf.String(), reasonBuf.String()
	evMu.Unlock()
	if gotText != "Approved!" || gotReason != "Thinking..." {
		t.Fatalf("unexpected streamed content: text=%q reason=%q events=%v", gotText, gotReason, events)
	}

	// Verify messages API reads back JSONL history.
	msgs, err := scoped.messages(ctx, sid)
	if err != nil || len(msgs) != 2 || msgs[1].Text != "Approved!" {
		t.Fatalf("unexpected messages: msgs=%+v err=%v", msgs, err)
	}
}

func TestPiThinkingLevels(t *testing.T) {
	for _, tc := range []struct {
		name     string
		model    obj
		selected []any
		want     []string
	}{
		{"no reasoning", obj{"reasoning": false}, []any{"off"}, nil},
		{"no metadata", obj{}, nil, nil},
		{"default levels", obj{"reasoning": true}, nil, []string{"off", "minimal", "low", "medium", "high"}},
		{"provider values are not menu IDs", obj{"reasoning": true, "thinkingLevelMap": obj{
			"off": nil, "minimal": nil, "medium": nil, "xhigh": "ultra", "unknown": "other",
		}}, nil, []string{"low", "high", "xhigh"}},
		{"malformed map", obj{"reasoning": true, "thinkingLevelMap": "invalid"}, nil, nil},
		{"explicit list", obj{"thinkingLevels": []any{"low", "", "low", "high"}}, nil, []string{"low", "high"}},
		{"selected model", obj{"reasoning": true}, []any{"low", "max"}, []string{"low", "max"}},
		{"empty selection", obj{"reasoning": true}, []any{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := piThinkingLevels(tc.model, tc.selected); !slices.Equal(got, tc.want) {
				t.Fatalf("thinking levels = %q, want %q", got, tc.want)
			}
		})
	}
}

// A Pi outside the instance may have been replaced since it was registered.
func TestPiExternalVersionIsReadAtEachStart(t *testing.T) {
	for management, want := range map[string]string{"external": "1.11.0", "managed": "1.10.0"} {
		t.Run(management, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "mock-pi")
			// It answers whatever is asked: the start waits 20 s for a Pi that does not.
			script := `#!/bin/sh
[ "$1" = --version ] && { echo 1.11.0; exit 0; }
while IFS= read -r line; do
	id=${line#*\"id\":\"}
	printf '{"id":"%s","type":"response","success":true,"data":{}}\n' "${id%%\"*}"
done
`
			if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			p, err := startPiRPCProvider(ctx, Config{
				ID: "pi-mock", Name: "Pi Mock", Version: "1.10.0", Protocol: protocolPiRPC,
				Executable: bin, Profile: filepath.Join(dir, "profile"), Management: management,
			}, dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { cancel(); <-p.exited }()
			if p.Version != want {
				t.Fatalf("version = %q, want %q", p.Version, want)
			}
		})
	}
}

func TestPiRPCAdapterMockEndToEnd(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "pi-profile")
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}

	mockBin := filepath.Join(dir, "mock-pi")
	script := `#!/usr/bin/env python3
import json, os, sys

if len(sys.argv) > 1 and sys.argv[1] == "--version":
    print("1.6.0")
    sys.exit(0)

sess_dir = ""
sess_id = "pi-test"
for i, arg in enumerate(sys.argv):
    if arg == "--session-dir" and i + 1 < len(sys.argv):
        sess_dir = sys.argv[i + 1]
    if arg == "--session-id" and i + 1 < len(sys.argv):
        sess_id = sys.argv[i + 1]

sess_file = os.path.join(sess_dir, f"2026-12-17T15-00-00-000Z_{sess_id}.jsonl") if sess_dir else ""

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    cmd = json.loads(raw)
    cid = cmd.get("id", "")
    typ = cmd.get("type", "")
    if typ == "get_state":
        send({"id":cid,"type":"response","command":"get_state","success":True,"data":{"model":{"provider":"pics","id":"PICS LLM"},"sessionId":sess_id,"sessionFile":sess_file}})
    elif typ == "get_available_models":
        send({"id":cid,"type":"response","command":"get_available_models","success":True,"data":{"models":[{"provider":"pics","id":"PICS LLM","contextWindow":1000000}]}})
    elif typ == "get_available_thinking_levels":
        send({"id":cid,"type":"response","command":"get_available_thinking_levels","success":True,"data":{"levels":["off","medium","high"]}})
    elif typ == "get_commands":
        send({"id":cid,"type":"response","command":"get_commands","success":True,"data":{"commands":[{"name":"review","description":"Code review"}]}})
    elif typ == "set_model" or typ == "set_thinking_level" or typ == "abort":
        send({"id":cid,"type":"response","command":typ,"success":True,"data":{}})
    elif typ == "prompt":
        send({"id":cid,"type":"response","command":"prompt","success":True,"data":{"disposition":"started"}})
        send({"type":"agent_start"})
        send({"type":"message_start","message":{"role":"assistant","content":[]}})
        # Extension UI select dialog
        send({"type":"extension_ui_request","id":"ui-1","method":"select","title":"Choose mode","options":["Fast","Deep"]})
        ui_resp = json.loads(sys.stdin.readline())
        picked = ui_resp.get("value", "none")
        send({"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","contentIndex":0,"delta":"Pi thinking"}})
        send({"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":1,"delta":f"Picked {picked}"}})
        send({"type":"tool_execution_start","toolCallId":"tc1","toolName":"read","args":{"path":"README.md"}})
        send({"type":"tool_execution_end","toolCallId":"tc1","toolName":"read","result":{"content":[{"type":"text","text":"ok"}]},"isError":False,"durationMs":12})
        if sess_file:
            os.makedirs(os.path.dirname(sess_file), exist_ok=True)
            with open(sess_file, "w") as jf:
                jf.write(json.dumps({"type":"session","version":3,"id":sess_id,"timestamp":"2026-12-17T15:00:00.000Z","cwd":os.getcwd()})+"\n")
                jf.write(json.dumps({"type":"message","id":"u1","parentId":None,"timestamp":"2026-12-17T15:00:01.000Z","message":{"role":"user","content":"hi","timestamp":1797519601000}})+"\n")
                jf.write(json.dumps({"type":"message","id":"a1","parentId":"u1","timestamp":"2026-12-17T15:00:02.000Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"Pi thinking"},{"type":"text","text":f"Picked {picked}"}],"provider":"pics","model":"PICS LLM","stopReason":"stop","usage":{"input":10,"output":4,"totalTokens":14},"timestamp":1797519602000}})+"\n")
        send({"type":"message_end","message":{"role":"assistant","stopReason":"stop"}})
        send({"type":"agent_settled","aborted":False})
`
	if err := os.WriteFile(mockBin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	p, err := startPiRPCProvider(ctx, Config{
		ID:         "pi-mock",
		Name:       "Pi Mock",
		Version:    "1.6.0",
		Protocol:   protocolPiRPC,
		Executable: mockBin,
		Profile:    profile,
		Management: "managed",
	}, work, nil)
	if err != nil {
		t.Fatalf("startPiRPCProvider: %v", err)
	}
	defer func() {
		cancel()
		<-p.exited
	}()

	choices, err := p.discoverChoices(ctx)
	if err != nil {
		t.Fatalf("discoverChoices: %v", err)
	}
	p.catalog.Store(choices)
	if len(choices.models) != 1 || choices.models[0] != "pics/PICS LLM" {
		t.Fatalf("unexpected pi models: %+v", choices.models)
	}

	var evMu sync.Mutex
	var textBuf, reasonBuf strings.Builder
	doneCh := make(chan struct{}, 1)
	formCh := make(chan string, 1)
	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	connected := make(chan struct{})
	go func() {
		_ = p.subscribe(subCtx, func() { close(connected) }, func(e obj) {
			typ := str(e["type"])
			data := object(e["data"])
			evMu.Lock()
			if typ == "session.text.delta" {
				textBuf.WriteString(str(data["delta"]))
			}
			if typ == "session.reasoning.delta" {
				reasonBuf.WriteString(str(data["delta"]))
			}
			evMu.Unlock()
			if typ == "form.created" {
				select {
				case formCh <- str(data["id"]):
				default:
				}
			}
			if typ == "session.execution.succeeded" {
				select {
				case doneCh <- struct{}{}:
				default:
				}
			}
		}, nil)
	}()
	<-connected

	scoped := p.inWorkspace("proj-1", Workspace{ID: "ws-1", Directory: work})
	created, err := scoped.create(ctx, "Test Pi", "build", "pics/PICS LLM")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	sid := str(created["id"])
	if err := scoped.prompt(ctx, sid, "hi", "build", "pics/PICS LLM"); err != nil {
		t.Fatalf("prompt: %v", err)
	}

	select {
	case formID := <-formCh:
		reqs, err := scoped.attentionRequests(ctx)
		if err != nil || len(reqs) != 1 || reqs[0].ID != formID || reqs[0].Kind != "form" {
			t.Fatalf("unexpected form attentionRequests: reqs=%+v err=%v", reqs, err)
		}
		if err := scoped.replyAttention(ctx, reqs[0], AttentionReply{Action: "answer", Answers: obj{"value": "Deep"}}); err != nil {
			t.Fatalf("replyAttention form: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Pi extension_ui_request form")
	}

	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Pi prompt completion")
	}

	evMu.Lock()
	gotText, gotReason := textBuf.String(), reasonBuf.String()
	evMu.Unlock()
	if gotText != "Picked Deep" || gotReason != "Pi thinking" {
		t.Fatalf("unexpected pi streamed content: text=%q reason=%q", gotText, gotReason)
	}

	msgs, err := scoped.messages(ctx, sid)
	if err != nil || len(msgs) != 2 || msgs[1].Text != "Picked Deep" {
		t.Fatalf("unexpected pi messages: msgs=%+v err=%v", msgs, err)
	}
}

func TestRealOMPACPAndPiRPCWithLocalMockLLM(t *testing.T) {
	ompPath, ompErr := exec.LookPath("omp")
	piPath, piErr := exec.LookPath("pi")
	if ompErr != nil && piErr != nil {
		t.Skip("neither omp nor pi binary found in PATH")
	}

	// Local in-process OpenAI-compatible SSE mock server (zero paid API calls).
	var received sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body obj
		if json.Unmarshal(raw, &body) == nil {
			if strings.Contains(string(raw), "probe-pi-effort") {
				received.Store("pi-effort", str(body["model"])+"/"+str(body["reasoning_effort"]))
			}
			for _, marker := range []string{"probe-text", "probe-md", "probe-json", "probe-diff"} {
				if strings.Contains(string(raw), marker) {
					want := "mock-llm"
					if marker == "probe-diff" {
						want = "second"
					}
					if body["model"] != want {
						received.Store("mismatch", true)
					}
					received.Store(marker, str(body["model"]))
				}
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			`{"id":"c1","object":"chat.completion.chunk","created":1797520000,"model":"mock-llm","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Mock thought."},"finish_reason":null}]}`,
			`{"id":"c1","object":"chat.completion.chunk","created":1797520000,"model":"mock-llm","choices":[{"index":0,"delta":{"content":"Hello from mock LLM!"},"finish_reason":"stop"}],"usage":{"prompt_tokens":25,"completion_tokens":7,"total_tokens":32}}`,
		}
		for _, c := range chunks {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", c)
			if flusher != nil {
				flusher.Flush()
			}
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	if ompErr == nil {
		t.Run("real-omp-acp", func(t *testing.T) {
			dir := t.TempDir()
			profile := filepath.Join(dir, "omp-profile")
			agentDir := filepath.Join(dir, "custom-agent")
			work := filepath.Join(dir, "work")
			if err := os.MkdirAll(agentDir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(work, 0700); err != nil {
				t.Fatal(err)
			}
			yml := fmt.Sprintf("providers:\n  mock:\n    baseUrl: %s/v1\n    api: openai-completions\n    apiKey: test-key\n    models:\n      - id: mock-llm\n        name: Mock LLM\n        reasoning: true\n        contextWindow: 128000\n        maxTokens: 4096\n", srv.URL)
			yml += "      - id: second\n        name: Secondary\n        reasoning: true\n        contextWindow: 128000\n        maxTokens: 4096\n"
			makeGitFile(t, agentDir, "models.json", `{"providers":{"mock":{"models":[{"id":"old","name":"Old config"}]}}}`)
			if err := os.WriteFile(filepath.Join(agentDir, "models.yml"), []byte(yml), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			s, _ := storeFixture(t)
			p, err := startOMPACPProviderWithSurfaces(ctx, Config{PluginPolicy: "disabled",
				ID: "omp-real", Name: "OMP Real", Protocol: protocolOMPACP,
				Executable: ompPath, Profile: profile, Management: "managed", Env: map[string]string{agentHome: agentDir},
			}, work, s.surfaces, nil)
			if err != nil {
				t.Fatalf("start real omp acp: %v", err)
			}
			defer func() { cancel(); <-p.exited }()
			if p.Version == "" {
				t.Fatalf("expected non-empty omp version")
			}
			choices, err := p.discoverChoices(ctx)
			if err != nil {
				t.Fatalf("omp discoverChoices: %v", err)
			}
			p.catalog.Store(choices)
			if choices.contexts["mock/mock-llm"] != 128000 {
				t.Fatalf("expected mock/mock-llm context 128000, got %+v", choices.contexts)
			}

			var textBuf strings.Builder
			var stream string
			doneCh := make(chan struct{}, 1)
			connected := make(chan struct{})
			subCtx, subCancel := context.WithCancel(ctx)
			defer subCancel()
			go func() {
				_ = p.subscribe(subCtx, func() { close(connected) }, func(e obj) {
					typ := str(e["type"])
					if typ == "session.text.delta" {
						stream = str(object(e["data"])["assistantMessageID"])
						textBuf.WriteString(str(object(e["data"])["delta"]))
					}
					if typ == "session.execution.succeeded" {
						select {
						case doneCh <- struct{}{}:
						default:
						}
					}
				}, nil)
			}()
			<-connected

			scoped := p.inWorkspace("p1", Workspace{ID: "w1", Directory: work})
			created, err := scoped.create(ctx, "Real OMP", "default", "mock/mock-llm")
			if err != nil {
				t.Fatalf("omp create: %v", err)
			}
			sid := str(created["id"])
			if _, err := scoped.sendPrompt(ctx, sid, "Say hi", "default", "mock/mock-llm", "msg_fixture"); err != nil {
				t.Fatalf("omp prompt: %v", err)
			}
			select {
			case <-doneCh:
			case <-time.After(15 * time.Second):
				t.Fatal("timed out waiting for real omp prompt completion")
			}
			if file := findAgentSessionFile(sessionStorage(p.Config), sid); file == "" {
				t.Fatalf("missing session in %s", sessionStorage(p.Config))
			}
			if !strings.Contains(textBuf.String(), "Hello from mock LLM!") {
				t.Fatalf("unexpected real omp streamed text: %q", textBuf.String())
			}
			checkLiveAgentHistory(t, s, p, work, sid, stream)
			subCancel()
			cancel()
			<-p.exited
			restartCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
			defer stop()
			next, err := startOMPACPProviderWithSurfaces(restartCtx, p.Config, work, s.surfaces, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { stop(); <-next.exited }()
			checkLiveAgentHistory(t, s, next, work, sid, stream)
			received.Clear()
			checkResumedAgentTurn(t, restartCtx, next, work, sid, stream)
			checkAgentInputs(t, restartCtx, next, work, sid, &received)
		})
	}

	if piErr == nil {
		t.Run("real-pi-rpc", func(t *testing.T) {
			dir := t.TempDir()
			profile := filepath.Join(dir, "pi-profile")
			agentDir := filepath.Join(dir, "custom-agent")
			work := filepath.Join(dir, "work")
			if err := os.MkdirAll(agentDir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(work, 0700); err != nil {
				t.Fatal(err)
			}
			mj := map[string]any{
				"providers": map[string]any{
					"mock": map[string]any{
						"baseUrl": srv.URL + "/v1",
						"api":     "openai-completions",
						"apiKey":  "test-key",
						"compat":  obj{"supportsReasoningEffort": true},
						"models": []any{map[string]any{
							"id": "mock-llm", "name": "Mock LLM", "reasoning": true,
							"input": []string{"text"}, "contextWindow": 128000, "maxTokens": 4096,
							"thinkingLevelMap": obj{"off": nil, "minimal": nil, "medium": nil, "max": "max"},
						}, obj{
							"id": "second", "name": "Secondary", "reasoning": true,
							"input": []string{"text"}, "contextWindow": 128000, "maxTokens": 4096,
							"thinkingLevelMap": obj{"off": nil, "minimal": nil, "low": "low", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": nil},
						}},
					},
				},
			}
			rawMJ, _ := json.Marshal(mj)
			makeGitFile(t, agentDir, "settings.json", `{"defaultProvider":"mock","defaultModel":"mock-llm"}`)
			if err := os.WriteFile(filepath.Join(agentDir, "models.json"), rawMJ, 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			s, _ := storeFixture(t)
			p, err := startPiRPCProviderWithSurfaces(ctx, Config{PluginPolicy: "disabled",
				ID: "pi-real", Name: "Pi Real", Protocol: protocolPiRPC,
				Executable: piPath, Profile: profile, Management: "managed", Env: map[string]string{agentHome: agentDir, piSessions: filepath.Join(dir, "history")},
			}, work, s.surfaces, nil)
			if err != nil {
				t.Fatalf("start real pi rpc: %v", err)
			}
			defer func() { cancel(); <-p.exited }()
			if p.Version == "" {
				t.Fatalf("expected non-empty pi version")
			}
			choices, err := p.discoverChoices(ctx)
			if err != nil {
				t.Fatalf("pi discoverChoices: %v", err)
			}
			if choices.defaultModel != "mock/mock-llm" ||
				!slices.Equal(choices.variants["mock/mock-llm"], []string{"low", "high", "max"}) ||
				!slices.Equal(choices.variants["mock/second"], []string{"low", "medium", "high", "xhigh"}) {
				t.Fatalf("Pi default=%q variants=%v", choices.defaultModel, choices.variants)
			}
			p.catalog.Store(choices)
			if choices.contexts["mock/mock-llm"] != 128000 {
				t.Fatalf("expected mock/mock-llm context 128000, got %+v", choices.contexts)
			}

			var textBuf strings.Builder
			var stream string
			doneCh := make(chan struct{}, 1)
			connected := make(chan struct{})
			subCtx, subCancel := context.WithCancel(ctx)
			defer subCancel()
			go func() {
				_ = p.subscribe(subCtx, func() { close(connected) }, func(e obj) {
					typ := str(e["type"])
					if typ == "session.text.delta" {
						stream = str(object(e["data"])["assistantMessageID"])
						textBuf.WriteString(str(object(e["data"])["delta"]))
					}
					if typ == "session.execution.succeeded" {
						select {
						case doneCh <- struct{}{}:
						default:
						}
					}
				}, nil)
			}()
			<-connected

			scoped := p.inWorkspace("p1", Workspace{ID: "w1", Directory: work})
			created, err := scoped.create(ctx, "Real Pi", "build", "mock/mock-llm")
			if err != nil {
				t.Fatalf("pi create: %v", err)
			}
			sid := str(created["id"])
			// Choosing a level spawns a worker. Pi already reports a file
			// name but does not write the transcript until the first prompt.
			if _, err := scoped.call(ctx, "POST", scoped.sessionPath(sid)+"/model", obj{
				"model": obj{"providerID": "mock", "id": "mock-llm", "variant": "high"},
			}); err != nil {
				t.Fatal(err)
			}
			if msgs, err := scoped.messages(ctx, sid); err != nil || len(msgs) != 0 {
				t.Fatalf("Pi history before first prompt: %d messages, %v", len(msgs), err)
			}
			if _, err := scoped.sendPrompt(ctx, sid, "Say hi", "build", "mock/mock-llm", "msg_fixture"); err != nil {
				t.Fatalf("pi prompt: %v", err)
			}
			select {
			case <-doneCh:
			case <-time.After(15 * time.Second):
				t.Fatal("timed out waiting for real pi prompt completion")
			}
			if file := findAgentSessionFile(sessionStorage(p.Config), sid); file == "" {
				t.Fatalf("missing session in %s", sessionStorage(p.Config))
			}
			if !strings.Contains(textBuf.String(), "Hello from mock LLM!") {
				t.Fatalf("unexpected real pi streamed text: %q", textBuf.String())
			}
			checkLiveAgentHistory(t, s, p, work, sid, stream)
			subCancel()
			cancel()
			<-p.exited
			restartCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
			defer stop()
			next, err := startPiRPCProviderWithSurfaces(restartCtx, p.Config, work, s.surfaces, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { stop(); <-next.exited }()
			checkLiveAgentHistory(t, s, next, work, sid, stream)
			received.Clear()
			checkResumedAgentTurn(t, restartCtx, next, work, sid, stream)
			checkAgentInputs(t, restartCtx, next, work, sid, &received)
			scoped = next.inWorkspace("p1", Workspace{ID: "w1", Directory: work})
			choose := func(level string) error {
				_, err := scoped.call(restartCtx, "POST", scoped.sessionPath(sid)+"/model", obj{
					"model": obj{"providerID": "mock", "id": "second", "variant": level},
				})
				return err
			}
			if err := choose("xhigh"); err != nil {
				t.Fatal(err)
			}
			if err := choose("max"); nativeStatus(err) != 422 {
				t.Fatalf("Pi accepted a level from the default model: %v", err)
			}
			if _, err := scoped.dispatchPrompt(restartCtx, sid, "probe-pi-effort", "build", "mock/second", "xhigh", "msg_effort"); err != nil {
				t.Fatal(err)
			}
			for {
				if got, ok := received.Load("pi-effort"); ok {
					if got != "second/xhigh" {
						t.Fatalf("Pi sent %v", got)
					}
					break
				}
				select {
				case <-restartCtx.Done():
					t.Fatal(restartCtx.Err())
				case <-time.After(20 * time.Millisecond):
				}
			}
		})
	}
}

func TestOMPACPElicitationAndLifecycleNotifications(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "profile")
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(filepath.Join(profile, "agent"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	mockScript := filepath.Join(dir, "mock-omp-elicit.py")
	scriptBody := `#!/usr/bin/env python3
import json, sys, os

if "--version" in sys.argv:
    print("omp/19.8.0")
    sys.exit(0)
if "models" in sys.argv:
    print(json.dumps([{"provider": "mock", "id": "m1", "name": "Mock 1"}]))
    sys.exit(0)

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

init_caps = {}
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    mid = msg.get("id")
    method = msg.get("method", "")
    params = msg.get("params") or {}
    if method == "initialize":
        init_caps = params.get("clientCapabilities") or {}
        send({"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": 1, "agentInfo": {"name": "omp", "version": "19.8.0"}}})
    elif method == "session/new":
        send({"jsonrpc": "2.0", "id": mid, "result": {
            "sessionId": "acp-elicit-1",
            "configOptions": [
                {"id": "model", "currentValue": "mock/m1", "options": [{"value": "mock/m1", "name": "Mock 1"}]},
                {"id": "mode", "currentValue": "default", "options": [{"value": "default", "name": "Default"}, {"value": "plan", "name": "Plan"}]},
            ],
        }})
    elif method == "session/prompt":
        sid = params["sessionId"]
        # Verify client declared elicitation.form capability
        assert isinstance((init_caps.get("elicitation") or {}).get("form"), dict), f"missing elicitation.form: {init_caps}"
        # Emit _omp retry & compaction lifecycle notifications
        send({"jsonrpc": "2.0", "method": "_omp/retry/start", "params": {"sessionId": sid, "attempt": 2, "maxAttempts": 3, "delayMs": 1500, "errorMessage": "503 rate limited"}})
        send({"jsonrpc": "2.0", "method": "_omp/retry/end", "params": {"sessionId": sid, "attempt": 2, "success": True}})
        send({"jsonrpc": "2.0", "method": "_omp/compaction/start", "params": {"sessionId": sid, "reason": "threshold", "action": "compact"}})
        send({"jsonrpc": "2.0", "method": "_omp/compaction/end", "params": {"sessionId": sid, "action": "compact", "tokensBefore": 42000}})
        # Ask client for a form elicitation (Plan approval)
        send({
            "jsonrpc": "2.0",
            "id": 99,
            "method": "elicitation/create",
            "params": {
                "mode": "form",
                "sessionId": sid,
                "message": "Approve the execution plan?",
                "requestedSchema": {
                    "type": "object",
                    "required": ["decision"],
                    "properties": {
                        "decision": {"type": "string", "title": "Decision", "enum": ["Approve", "Reject"]},
                        "confirm": {"type": "boolean", "title": "Proceed"},
                        "limit": {"type": "integer", "title": "Limit"}
                    }
                }
            }
        })
        # Read client response to id=99
        resp_line = sys.stdin.readline()
        resp = json.loads(resp_line)
        res = resp.get("result") or {}
        assert res.get("action") == "accept", res
        content = res.get("content") or {}
        assert content.get("decision") == "Approve" and content.get("confirm") is True and content.get("limit") == 5, content
        send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "Plan approved!"}}}})
        send({"jsonrpc": "2.0", "id": mid, "result": {"stopReason": "end_turn"}})
    elif method == "session/close":
        send({"jsonrpc": "2.0", "id": mid, "result": {}})
    else:
        send({"jsonrpc": "2.0", "id": mid, "result": {}})
`
	if err := os.WriteFile(mockScript, []byte(scriptBody), 0700); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	p, err := startOMPACPProvider(ctx, Config{
		ID: "omp-elicit", Name: "OMP Elicit", Protocol: protocolOMPACP,
		Executable: mockScript, Profile: profile, Management: "managed",
	}, work, nil)
	if err != nil {
		t.Fatalf("start omp elicit: %v", err)
	}
	defer func() { cancel(); <-p.exited }()
	choices, err := p.discoverChoices(ctx)
	if err != nil {
		t.Fatalf("discoverChoices: %v", err)
	}
	p.catalog.Store(choices)

	var mu sync.Mutex
	seenEvents := map[string]int{}
	formCh := make(chan obj, 1)
	doneCh := make(chan struct{}, 1)
	connected := make(chan struct{})
	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	go func() {
		_ = p.subscribe(subCtx, func() { close(connected) }, func(e obj) {
			typ := str(e["type"])
			mu.Lock()
			seenEvents[typ]++
			mu.Unlock()
			switch typ {
			case "form.created":
				select {
				case formCh <- object(e["data"]):
				default:
				}
			case "session.execution.succeeded":
				select {
				case doneCh <- struct{}{}:
				default:
				}
			}
		}, nil)
	}()
	<-connected

	scoped := p.inWorkspace("p1", Workspace{ID: "w1", Directory: work})
	created, err := scoped.create(ctx, "Plan session", "default", "mock/m1")
	if err != nil {
		t.Fatal(err)
	}
	sid := str(created["id"])
	if err := scoped.prompt(ctx, sid, "Make a plan", "default", "mock/m1"); err != nil {
		t.Fatal(err)
	}

	var formData obj
	select {
	case formData = <-formCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for form.created from elicitation/create")
	}
	formID := str(formData["id"])
	reqs, err := scoped.attentionRequests(ctx)
	if err != nil || len(reqs) != 1 || reqs[0].ID != formID || reqs[0].Kind != "form" {
		t.Fatalf("unexpected elicitation attentionRequests: reqs=%+v err=%v", reqs, err)
	}
	if err := scoped.replyAttention(ctx, reqs[0], AttentionReply{
		Action: "answer",
		Answers: obj{
			"decision": "Approve",
			"confirm":  true,
			"limit":    float64(5),
		},
	}); err != nil {
		t.Fatalf("reply form elicitation: %v", err)
	}

	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for prompt completion after elicitation")
	}

	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{"session.retry.scheduled", "session.compaction.started", "session.compaction.ended", "form.created", "form.replied"} {
		if seenEvents[want] == 0 {
			t.Errorf("expected SSE event %s, got %+v", want, seenEvents)
		}
	}
}

func TestPiUsageEntriesOfASessionFile(t *testing.T) {
	// UsageEntry (pi.appendUsage), compaction.usage and fullOutputError
	dir := t.TempDir()
	jsonlPath := filepath.Join(dir, "2026-12-18_ses-usage.jsonl")
	lines := []string{
		`{"type":"session","version":3,"id":"ses-usage","timestamp":"2026-12-18T01:00:00.000Z","cwd":"/tmp/work"}`,
		`{"type":"message","id":"u1","parentId":null,"timestamp":"2026-12-18T01:00:01.000Z","message":{"role":"user","content":"Check","timestamp":1766019601000}}`,
		`{"type":"message","id":"a1","parentId":"u1","timestamp":"2026-12-18T01:00:02.000Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"c1","name":"bash","arguments":{"command":"echo hi"}}],"provider":"pics","model":"PICS LLM","usage":{"input":100,"output":20,"totalTokens":120,"cost":{"total":0.001}},"stopReason":"toolUse","timestamp":1766019602000}}`,
		`{"type":"message","id":"tr1","parentId":"a1","timestamp":"2026-12-18T01:00:03.000Z","message":{"role":"toolResult","toolCallId":"c1","toolName":"bash","content":[{"type":"text","text":"hi"}],"details":{"fullOutputError":"ENOSPC: /tmp full"},"isError":false,"timestamp":1766019603000}}`,
		`{"type":"usage","id":"usg1","parentId":"tr1","timestamp":"2026-12-18T01:00:04.000Z","kind":"cache_warm","provider":"pics","model":"PICS LLM","usage":{"input":0,"output":0,"cacheRead":5000,"totalTokens":5000,"cost":{"total":0.015}}}`,
		`{"type":"compaction","id":"cmp1","parentId":"usg1","timestamp":"2026-12-18T01:00:05.000Z","summary":"Compacted","firstKeptEntryId":"u1","provider":"pics","model":"PICS LLM","usage":{"input":300,"output":50,"totalTokens":350,"cost":{"total":0.002}}}`,
	}
	if err := os.WriteFile(jsonlPath, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	parsed, err := parseJSONLFile(jsonlPath)
	if err != nil {
		t.Fatal(err)
	}
	msgs := jsonlToV2Messages(parsed.ActiveBranch)
	records := nativeUsageRecords(msgs)
	if len(records) != 3 {
		t.Fatalf("expected 3 usage records (assistant + usage + compaction), got %d: %+v", len(records), records)
	}
	var totalTokens int64
	for _, r := range records {
		totalTokens += r.Total
	}
	if totalTokens != 5470 {
		t.Fatalf("expected 5470 total tokens across assistant+usage+compaction, got %d", totalTokens)
	}
	// Verify type=usage is hidden from conversation_parts while fullOutputError is preserved in tool output.
	visible := 0
	foundFullErr := false
	testProv := &Provider{Config: Config{Protocol: protocolPiRPC}}
	for _, raw := range msgs {
		if hm, ok := testProv.conversationMessage(raw, true); ok {
			visible++
			for _, part := range hm.Parts {
				if strings.Contains(part.Output, "ENOSPC: /tmp full") {
					foundFullErr = true
				}
			}
		} else if str(raw["type"]) != "usage" {
			t.Errorf("unexpected hidden message type: %s", str(raw["type"]))
		}
	}
	if visible != 3 {
		t.Fatalf("expected 3 visible timeline items (user, assistant, compaction), got %d", visible)
	}
	if !foundFullErr {
		t.Fatalf("expected fullOutputError notice in tool output")
	}
}

// Which of its options lets an extension go on, and for how long, only the
// extension knows. The user picks one, whatever the words are.
func TestPiChoiceForAPermissionIsTheUsers(t *testing.T) {
	sent := make(chan obj, 1)
	a := &piRPCAdapter{hub: newProviderSSEHub(), attn: newPendingAttentionStore(), sessions: map[string]*piSessionState{}}
	w := &piRPCWorker{sessionID: "ses", adapter: a, directory: t.TempDir(), proc: agentPipe(t, func(line obj) { sent <- line })}
	options := []any{"Always allow", "Allow now", "Reject"}
	for name, answer := range map[string]pendingAttentionAnswer{"Allow now": {Action: "answer", Answers: obj{"value": "Allow now"}}, "": {Action: "reject"}} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			w.handleExtensionUIRequest(t.Context(), obj{"id": "ui-1", "method": "select", "blockedKind": "permission", "title": "Run rm -rf build?", "options": options})
		}()
		var open []obj
		eventually(t, "nothing was asked", func() bool { open = a.attn.list("form", ""); return len(open) == 1 })
		if shown := agentLine(open[0]); !strings.Contains(shown, `"options":[{"label":"Always allow","value":"Always allow"},{"label":"Allow now","value":"Allow now"},{"label":"Reject","value":"Reject"}]`) || len(a.attn.list("permission", "")) != 0 {
			t.Fatalf("shown %s", shown)
		}
		if !a.attn.reply("ses", "ui-1", "form", answer) {
			t.Fatal("nobody waited for the answer")
		}
		<-done
		if got := <-sent; str(got["value"]) != name || (got["cancelled"] == true) != (name == "") {
			t.Fatalf("%q: sent %v", name, got)
		}
	}
}

func pyBool(v bool) string {
	if v {
		return "True"
	}
	return "False"
}

func TestPiContinuousRangeAndStartupProbes(t *testing.T) {
	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	makeMockPi := func(name, version string, failState, failCommands bool) string {
		path := filepath.Join(dir, name)
		script := fmt.Sprintf(`#!/usr/bin/env python3
import json, sys
if "--version" in sys.argv:
    print("pi/%s")
    sys.exit(0)
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    mid = msg.get("id")
    typ = msg.get("type")
    if typ == "get_state":
        if %s:
            print(json.dumps({"id": mid, "type": "response", "success": False, "error": "unsupported"}), flush=True)
        else:
            print(json.dumps({"id": mid, "type": "response", "success": True, "data": {"model": {"provider": "mock", "id": "m1"}}}), flush=True)
    elif typ == "get_available_thinking_levels":
        print(json.dumps({"id": mid, "type": "response", "success": True, "data": {"levels": ["off", "high"]}}), flush=True)
    elif typ == "get_available_models":
        print(json.dumps({"id": mid, "type": "response", "success": True, "data": {"models": [{"provider": "mock", "id": "m1", "reasoning": True}]}}), flush=True)
    elif typ == "get_commands":
        if %s:
            print(json.dumps({"id": mid, "type": "response", "success": False, "error": "no commands"}), flush=True)
        else:
            print(json.dumps({"id": mid, "type": "response", "success": True, "data": {"commands": [{"name": "compact", "description": "compact"}]}}), flush=True)
`, version, pyBool(failState), pyBool(failCommands))
		if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}

	cases := []struct {
		version      string
		wantTier     string
		wantUpstream bool
		wantInRange  bool
		failCommands bool
	}{
		{"1.9.0", compat.TierOutsideRange, false, false, false},
		{"1.10.0", compat.TierVerifiedAnchor, true, true, false},
		{"1.11.0", compat.TierVerifiedRange, false, true, false},
		{"1.12.0", compat.TierVerifiedAnchor, true, true, false},
		{"1.13.0", compat.TierCompatibleNewer, false, true, true},
		{"2.0.0", compat.TierOutsideRange, false, false, false},
	}
	for _, tc := range cases {
		t.Run("pi-"+tc.version, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			profile := filepath.Join(dir, "pi-prof-"+tc.version)
			bin := makeMockPi("mock-pi-"+tc.version, tc.version, false, tc.failCommands)
			p, err := startPiRPCProviderWithSurfaces(ctx, Config{
				ID: "pi-" + tc.version, Name: "Pi " + tc.version, Version: tc.version,
				Protocol: protocolPiRPC, Executable: bin, Profile: profile, Management: "managed", PluginPolicy: "disabled",
			}, work, nil, nil)
			if err != nil {
				t.Fatalf("startPiRPCProvider(%s): %v", tc.version, err)
			}
			defer func() {
				cancel()
				<-p.exited
			}()
			if p.upstream != tc.wantUpstream {
				t.Fatalf("upstream=%v, want %v", p.upstream, tc.wantUpstream)
			}
			dist := p.distributionView("")
			if !slices.Equal(dist.Pins, []string{"1.10.0", "1.12.0"}) {
				t.Fatalf("Pi distribution pins leaked: %v", dist.Pins)
			}
			rep := p.compatibilityReport(false, 0, true)
			if rep.Tier != tc.wantTier || rep.InSupportedRange != tc.wantInRange || !rep.CoreOK {
				t.Fatalf("report = %+v", rep)
			}
			if cmd, _ := rep.Feature("commands"); cmd.Source != compat.SourceRPCProbe || (cmd.State == compat.StateEnabled) == tc.failCommands {
				t.Fatalf("commands feature = %+v", cmd)
			}
			if ez, _ := rep.Feature("ezTools"); ez.State != compat.StateDisabled {
				t.Fatalf("ezTools feature = %+v, want disabled", ez)
			}
			if p.securityBoundaryTrusted() != tc.wantInRange {
				t.Fatalf("securityBoundaryTrusted=%v, want %v", p.securityBoundaryTrusted(), tc.wantInRange)
			}
		})
	}

	// Outside range + broken core get_state refuses to start.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	badBin := makeMockPi("mock-pi-bad", "1.9.0", true, false)
	if _, err := startPiRPCProviderWithSurfaces(ctx, Config{
		ID: "pi-bad", Version: "1.9.0", Protocol: protocolPiRPC, Executable: badBin,
		Profile: filepath.Join(dir, "pi-bad"), Management: "managed",
	}, work, nil, nil); err == nil {
		t.Fatal("expected outside-range Pi with failed get_state to refuse startup")
	}
}

func TestOMPContinuousRangeAndStartupProbes(t *testing.T) {
	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	makeMockOMP := func(name, version string, hasPlan, hasExt, hasUsage bool) string {
		path := filepath.Join(dir, name)
		modes := `[{"value":"default"}]`
		if hasPlan {
			modes = `[{"value":"default"},{"value":"plan"}]`
		}
		script := fmt.Sprintf(`#!/usr/bin/env python3
import json, sys
if "--version" in sys.argv:
    print("omp/%s")
    sys.exit(0)
def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    mid = msg.get("id")
    method = msg.get("method", "")
    if method == "initialize":
        send({"jsonrpc":"2.0","id":mid,"result":{"protocolVersion":1,"agentInfo":{"name":"omp","version":"%s"}}})
    elif method == "session/new":
        send({"jsonrpc":"2.0","id":mid,"result":{"sessionId":"probe-1","configOptions":[
            {"id":"mode","options":%s,"currentValue":"default"},
            {"id":"model","options":[{"value":"mock/m1","name":"M1"}],"currentValue":"mock/m1"}
        ]}})
    elif method == "session/close":
        send({"jsonrpc":"2.0","id":mid,"result":{}})
    elif method == "_omp/extensions":
        if %s:
            send({"jsonrpc":"2.0","id":mid,"result":{"extensions":[]}})
        else:
            send({"jsonrpc":"2.0","id":mid,"error":{"code":-32601,"message":"method not found"}})
    elif method == "_omp/usage":
        if %s:
            send({"jsonrpc":"2.0","id":mid,"result":{"reports":[]}})
        else:
            send({"jsonrpc":"2.0","id":mid,"error":{"code":-32601,"message":"method not found"}})
`, version, version, modes, pyBool(hasExt), pyBool(hasUsage))
		if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}

	cases := []struct {
		version       string
		wantTier      string
		wantUpstream  bool
		wantInRange   bool
		wantSubNotice bool
		hasPlan       bool
		hasExt        bool
		hasUsage      bool
	}{
		{"19.7.0", compat.TierOutsideRange, false, false, false, true, true, true},
		{"19.8.0", compat.TierVerifiedAnchor, true, true, false, true, true, true},
		{"19.8.5", compat.TierVerifiedRange, false, true, false, true, true, false},
		{"19.8.11", compat.TierVerifiedAnchor, true, true, true, true, true, true},
		{"19.8.14", compat.TierVerifiedAnchor, true, true, true, true, true, true},
		{"19.9.0", compat.TierCompatibleNewer, false, true, true, false, false, true},
		{"20.0.0", compat.TierOutsideRange, false, false, false, true, true, true},
	}
	for _, tc := range cases {
		t.Run("omp-"+tc.version, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			bin := makeMockOMP("mock-omp-"+tc.version, tc.version, tc.hasPlan, tc.hasExt, tc.hasUsage)
			p, err := startOMPACPProvider(ctx, Config{
				ID: "omp-" + tc.version, Name: "OMP " + tc.version, Version: tc.version,
				Protocol: protocolOMPACP, Executable: bin, Profile: filepath.Join(dir, "omp-prof-"+tc.version),
				Management: "managed", PluginPolicy: "disabled",
			}, work, nil)
			if err != nil {
				t.Fatalf("startOMPACPProvider(%s): %v", tc.version, err)
			}
			defer func() {
				cancel()
				<-p.exited
			}()
			if p.upstream != tc.wantUpstream {
				t.Fatalf("upstream=%v, want %v", p.upstream, tc.wantUpstream)
			}
			dist := p.distributionView("")
			if !slices.Equal(dist.Pins, []string{"19.8.0", "19.8.11", "19.8.14"}) {
				t.Fatalf("OMP distribution pins leaked: %v", dist.Pins)
			}
			rep := p.compatibilityReport(false, 0, true)
			if rep.Tier != tc.wantTier || rep.InSupportedRange != tc.wantInRange || !rep.CoreOK {
				t.Fatalf("report = %+v", rep)
			}
			if notice, _ := rep.Feature("subagentCompletionNotice"); notice.Source != compat.SourceVersionMetadata || (notice.State == compat.StateEnabled) != tc.wantSubNotice {
				t.Fatalf("subagentCompletionNotice = %+v, want enabled=%v", notice, tc.wantSubNotice)
			}
			if ext, _ := rep.Feature("agentExtensions"); ext.Source != compat.SourceACPProbe || (ext.State == compat.StateEnabled) != tc.hasExt {
				t.Fatalf("agentExtensions = %+v, want enabled=%v", ext, tc.hasExt)
			}
			if quota, _ := rep.Feature("quota"); quota.Source != compat.SourceACPProbe || (quota.State == compat.StateEnabled) != tc.hasUsage {
				t.Fatalf("quota = %+v, want enabled=%v", quota, tc.hasUsage)
			}
			if ro, _ := rep.Feature("readOnlyGitReview"); ro.Source != compat.SourceACPProbe || (ro.State == compat.StateEnabled) != tc.hasPlan {
				t.Fatalf("readOnlyGitReview = %+v, want enabled=%v", ro, tc.hasPlan)
			}
			if p.securityBoundaryTrusted() != tc.wantInRange {
				t.Fatalf("securityBoundaryTrusted=%v, want %v", p.securityBoundaryTrusted(), tc.wantInRange)
			}
		})
	}
}
