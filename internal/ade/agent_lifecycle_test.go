package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ez-code/internal/acp"
)

// Feed replies through the normal JSON-line reader. A transport-level
// success with a different selected value is deliberately possible.
type agentWire struct {
	exited  chan struct{}
	once    sync.Once
	receive func(obj)
}

func (w *agentWire) Close() error {
	w.once.Do(func() { close(w.exited) })
	return nil
}

func (w *agentWire) Write(data []byte) (int, error) {
	var request obj
	if err := json.Unmarshal(data, &request); err != nil {
		return 0, err
	}
	w.receive(request)
	return len(data), nil
}

func agentPipe(t *testing.T, receive func(obj)) *gatedSubprocess {
	t.Helper()
	w := &agentWire{exited: make(chan struct{}), receive: receive}
	t.Cleanup(func() { _ = w.Close() })
	return &gatedSubprocess{stdin: w, exited: w.exited, cancel: func() {}}
}

func agentLine(v obj) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func agentRoute(t *testing.T, h http.Handler, method, path string, body any, status int) obj {
	t.Helper()
	var input string
	if raw, ok := body.(string); ok {
		input = raw
	} else if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		input = string(b)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, "/api/"+path, strings.NewReader(input)))
	if rec.Code != status {
		t.Fatalf("%s %s: got %d, expected %d: %s", method, path, rec.Code, status, rec.Body.String())
	}
	var result obj
	if status >= 200 && status < 300 && rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
	}
	return object(result["data"])
}

func TestAgentManagementAndIsolation(t *testing.T) {
	for _, protocol := range []string{protocolPiRPC, protocolOMPACP} {
		t.Run(protocol, func(t *testing.T) {
			st, _ := storeFixture(t)
			dir, root := t.TempDir(), t.TempDir()
			cfg := Config{ID: "demo", Protocol: protocol, Profile: t.TempDir(), SessionPath: root, storageScope: "one"}
			seed := &agentSessions{}
			if err := seed.open(cfg, st.surfaces); err != nil {
				t.Fatal(err)
			}
			sid, native, mode := "public", "public", "review"
			if protocol == protocolOMPACP {
				native = "acp"
				mode = "plan"
			}
			set := agentSettings{id: sid, native: native, dir: dir, model: "mock/selected", mode: mode, thinking: "high", review: true}
			if err := seed.saveSettings(t.Context(), set); err != nil {
				t.Fatal(err)
			}
			other := set
			other.dir = t.TempDir()
			if seed.saveSettings(t.Context(), other) == nil {
				t.Fatal("an unrelated workspace overwrote the review")
			}
			copyConfig := cfg
			copyConfig.storageScope = "two"
			separate := &agentSessions{}
			if err := separate.open(copyConfig, st.surfaces); err != nil {
				t.Fatal(err)
			}
			if _, ok := separate.settings.Load(native); ok {
				t.Fatal("shared settings across stores")
			}
			file := filepath.Join(root, native+".jsonl")
			writeAgentFixture(t, file, native, dir, 2, protocol == protocolOMPACP)
			hub := newProviderSSEHub()
			t.Cleanup(hub.close)
			attn := newPendingAttentionStore()
			var h http.Handler
			var store *agentSessions
			if protocol == protocolPiRPC {
				a := &piRPCAdapter{cfg: cfg, hub: hub, attn: attn, sessions: map[string]*piSessionState{}}
				store = &a.store
				a.buildRoutes()
				h = a.mux
			} else {
				a := newACPAdapter(ompCLI, cfg)
				a.hub, a.attn = hub, attn
				store = &a.store
				a.buildRoutes()
				h = a.mux
			}
			if err := store.open(cfg, st.surfaces); err != nil {
				t.Fatal(err)
			}
			get := func(path string) obj { return agentRoute(t, h, "GET", path, nil, 200) }
			path := "session/" + sid
			m := get(path)
			if m["id"] != sid || nativeModel(m) != set.model || m["agent"] != mode || !readOnlyPolicy(m) {
				t.Fatalf("review settings not restored: %+v", m)
			}
			for _, route := range []string{"session?directory=" + dir, "session/active", path + "/context", path + "/inbox", "command", "permission/request", "form"} {
				get(route)
			}
			for _, suffix := range []string{"", "/model", "/agent", "/prompt", "/message", "/compact", "/fork", "/command"} {
				method := "POST"
				if suffix == "" || suffix == "/message" {
					method = "GET"
				}
				agentRoute(t, h, method, "session/missing"+suffix, nil, 404)
			}
			for _, route := range []string{"session", path + "/model", path + "/agent", path + "/prompt"} {
				agentRoute(t, h, "POST", route, "{", 400)
			}
			agentRoute(t, h, "PATCH", path, "{", 400)
			agentRoute(t, h, "DELETE", "session/missing", nil, 404)
			agentRoute(t, h, "PATCH", "session/missing", nil, 404)
			agentRoute(t, h, "POST", path+"/prompt", obj{"text": "no diff"}, 400)
			agentRoute(t, h, "POST", path+"/prompt", obj{"text": "wrong agent", "selection": obj{"agent": "build"}}, 422)
			// Rules and metadata are written by the Daemon, and nobody used the
			// session for that.
			used := object(m["time"])["updated"]
			time.Sleep(2 * time.Millisecond)
			m = agentRoute(t, h, "PATCH", path, obj{"metadata": m["metadata"], "permissions": m["permissions"]}, 200)
			if used == nil || object(m["time"])["updated"] != used {
				t.Fatalf("the rules moved the session from %v to %v", used, object(m["time"])["updated"])
			}
			m = agentRoute(t, h, "PATCH", path, obj{"title": "기록", "metadata": m["metadata"], "permissions": m["permissions"]}, 200)
			if m["title"] != "기록" || !readOnlyPolicy(m) {
				t.Fatal("rename changed policy")
			}
			if object(m["time"])["updated"] == used {
				t.Fatal("a rename left the time")
			}
			agentRoute(t, h, "POST", path+"/permission/not-pending/reply", obj{"decision": "reject"}, 404)
			agentRoute(t, h, "POST", path+"/form/not-pending/reply", obj{}, 404)
			agentRoute(t, h, "DELETE", path+"/form/not-pending", nil, 404)
			agentRoute(t, h, "DELETE", path, nil, 204)
			if _, err := os.Stat(file); !os.IsNotExist(err) {
				t.Fatal("review file left behind")
			}
			if _, ok := store.settings.Load(native); ok {
				t.Fatal("review still accessible by alias")
			}
			agentRoute(t, h, "GET", path, nil, 404)
		})
	}
}

func TestOMPNeverDispatchesUnconfirmedConfig(t *testing.T) {
	a := newACPAdapter(ompCLI, Config{ID: "p", Protocol: protocolOMPACP, SessionPath: t.TempDir()})
	t.Cleanup(a.hub.close)
	a.buildRoutes()
	mode, model, level := "default", "mock/m1", "high"
	omit, wrong, refuse := "", "", ""
	var calls int
	var mu sync.Mutex
	option := func(key, current string, values ...string) obj {
		var opts []obj
		for _, v := range values {
			opts = append(opts, obj{"value": v})
		}
		return obj{"id": key, "currentValue": current, "options": opts}
	}
	stdout, answers := io.Pipe()
	t.Cleanup(func() { _ = answers.Close() })
	a.proc = agentPipe(t, func(req obj) {
		mu.Lock()
		defer mu.Unlock()
		method := str(req["method"])
		params := object(req["params"])
		if req["id"] == nil {
			return
		}
		result := obj{}
		reply := obj{"jsonrpc": "2.0", "id": req["id"], "result": result}
		switch method {
		case "session/new":
			result["sessionId"] = "one"
		case "session/fork":
			result["sessionId"] = "fork"
		case "session/prompt":
			calls++
			result["stopReason"] = "end_turn"
		case "session/set_config_option":
			k, v := str(params["configId"]), str(params["value"])
			if k == refuse {
				delete(reply, "result")
				reply["error"] = obj{"code": -32603, "message": "denied"}
			} else if k != wrong {
				switch k {
				case "mode":
					mode = v
				case "model":
					model = v
				case "thinking":
					level = v
				}
			}
		}
		if omit != method {
			result["configOptions"] = []obj{option("mode", mode, "default", "plan"), option("model", model, "mock/m1", "mock/m2"), option("thinking", level, "low", "high")}
		}
		_, _ = io.WriteString(answers, agentLine(reply)+"\n")
	})
	a.conn = acp.Connect(t.Context(), stdout, a.proc.stdin, a, func(string) {})
	set := func(field string, value string) obj {
		if field == "model" {
			return obj{"model": obj{"providerID": "mock", "id": value}}
		}
		return obj{"agent": value}
	}
	post := func(route string, body obj, status int) obj {
		return agentRoute(t, a.mux, "POST", "session"+route, body, status)
	}
	create := set("model", "m2")
	create["agent"] = "plan"
	for _, failure := range []string{"refuse", "wrong", "missing", "catalog"} {
		switch failure {
		case "refuse":
			refuse = "mode"
		case "wrong":
			wrong = "mode"
		case "missing":
			omit = "session/set_config_option"
		case "catalog":
			omit = "session/new"
		}
		post("", create, 422)
		if len(a.sessions) > 0 || calls != 0 {
			t.Fatalf("bad session exposed after %s", failure)
		}
		omit, wrong, refuse = "", "", ""
		mode = "default"
	}
	s := post("", create, 200)
	if s["agent"] != "plan" || nativeModel(s) != "mock/m2" {
		t.Fatalf("unconfirmed selection: %v", s)
	}
	wrong = "model"
	post("/one/model", set("model", "m1"), 422)
	if got := agentRoute(t, a.mux, "GET", "session/one", nil, 200); nativeModel(got) != "mock/m2" {
		t.Fatal("mutated model on failed update")
	}
	wrong = ""
	refuse = "thinking"
	change := set("model", "m1")
	object(change["model"])["variant"] = "low"
	post("/one/model", change, 422)
	refuse = "model"
	post("/one/prompt", obj{"text": "must not dispatch"}, 422)
	if calls != 0 {
		t.Fatal("prompt sent after rejected change")
	}
	refuse = ""
	post("/one/model", change, 204)
	post("/one/agent", set("agent", "default"), 204)
	if level != "low" || model != "mock/m1" || mode != "default" {
		t.Fatal("wrong active values")
	}
	// After reload, ignore replayed content, then enforce the saved selection.
	a.sessions["one"].Loaded = false
	model = "mock/m2"
	refuse = "model"
	post("/one/prompt", obj{"text": "unavailable"}, 422)
	if calls != 0 {
		t.Fatal("restored with the wrong model")
	}
	refuse = ""
	post("/one/agent", set("agent", "plan"), 204)
	if model != "mock/m1" {
		t.Fatal("failed to restore selection")
	}
	if fork := post("/one/fork", obj{}, 200); fork["id"] != "fork" || fork["agent"] != "plan" {
		t.Fatal("fork not configured")
	}
	post("/one/interrupt", obj{}, 204)
	post("/one/speed", obj{"tier": "unknown"}, 400)
	post("/one/speed", obj{"tier": "standard"}, 200)
	post("/one/compact", obj{}, 200)
	agentRoute(t, a.mux, "DELETE", "session/fork", nil, 204)
}

func TestPiWorkerChecksConfigAndLifecycle(t *testing.T) {
	a := &piRPCAdapter{cfg: Config{ID: "pi", Protocol: protocolPiRPC, SessionPath: t.TempDir()}, hub: newProviderSSEHub(), attn: newPendingAttentionStore(), sessions: map[string]*piSessionState{}, workers: map[string]*piRPCWorker{}, models: []obj{{"providerID": "mock", "id": "one", "variants": []any{obj{"id": "low"}}}, {"providerID": "mock", "id": "two"}}, defaultModel: "mock/one"}
	t.Cleanup(a.hub.close)
	a.buildRoutes()
	post := func(route string, body obj, status int) obj {
		return agentRoute(t, a.mux, "POST", "session"+route, body, status)
	}
	post("", obj{"agent": "ghost"}, 422)
	newSession := post("", obj{"id": "one", "agent": "build", "title": "sample", "location": obj{"directory": t.TempDir()}}, 200)
	if newSession["id"] != "one" {
		t.Fatal(newSession)
	}
	bind := func(failure string) *piRPCWorker {
		w := &piRPCWorker{adapter: a, sessionID: "one", pending: map[string]chan piRPCResponse{}, lastUsed: time.Now()}
		mid, thinking, id := "one", "off", "one"
		w.proc = agentPipe(t, func(cmd obj) {
			typ := str(cmd["type"])
			data := obj{}
			switch typ {
			case "get_state":
				data = obj{"model": obj{"provider": "mock", "id": mid}, "thinkingLevel": thinking, "sessionId": id}
			case "clone":
				id = "fork"
			case "set_model":
				if failure != "mismatch" {
					mid = str(cmd["modelId"])
				}
			case "set_thinking_level":
				thinking = str(cmd["level"])
			}
			w.handleRecord(context.Background(), agentLine(obj{"id": cmd["id"], "type": "response", "success": failure != typ, "data": data}))
		})
		a.workers["one"] = w
		return w
	}
	selectModel := func(id, level string) obj { return obj{"model": obj{"providerID": "mock", "id": id, "variant": level}} }
	for _, reason := range []string{"set_model", "mismatch", "set_thinking_level"} {
		bind(reason)
		body := selectModel("two", "")
		if reason == "set_thinking_level" {
			body = selectModel("one", "low")
		}
		post("/one/model", body, 422)
		if a.sessions["one"].Model != "mock/one" || a.workers["one"] != nil {
			t.Fatalf("retained failed worker: %s", reason)
		}
	}
	bind("")
	post("/one/model", selectModel("unknown", ""), 422)
	post("/one/model", selectModel("one", "low"), 204)
	if a.sessions["one"].Thinking != "low" {
		t.Fatal("variant was lost")
	}
	post("/one/agent", obj{"agent": "review"}, 204)
	if a.workers["one"] != nil {
		t.Fatal("worker retained the old tool set")
	}
	post("/one/agent", obj{"agent": "build"}, 204)
	w := bind("")
	post("/one/model", selectModel("one", "low"), 204)
	agentRoute(t, a.mux, "PATCH", "session/one", obj{"title": "Renamed"}, 200)
	for _, ev := range []obj{
		{"type": "agent_start"}, {"type": "message_start", "message": obj{"role": "assistant"}},
		{"type": "tool_execution_start", "toolCallId": "tool", "toolName": "read"},
		{"type": "tool_execution_update", "toolCallId": "tool", "partialResult": obj{"content": []obj{{"text": "partial"}}}},
		{"type": "tool_execution_end", "toolCallId": "tool", "isError": true, "result": obj{"details": obj{"fullOutputError": "stopped"}}},
		{"type": "message_end", "message": obj{"role": "assistant", "stopReason": "error"}}, {"type": "auto_retry_start", "attempt": 2},
		{"type": "agent_settled"}, {"type": "compaction_start"}, {"type": "compaction_end", "result": obj{}}, {"type": "compaction_end", "errorMessage": "busy"},
		{"type": "session_info_changed", "name": "Native name"},
	} {
		w.handleRecord(t.Context(), agentLine(ev))
	}
	if a.sessions["one"].Active || a.sessions["one"].Title != "Native name" {
		t.Fatal("wrong worker lifecycle")
	}
	post("/one/command", obj{"name": "test", "text": "sample"}, 200)
	post("/one/interrupt", obj{}, 204)
	post("/one/compact", obj{}, 200)
	if fork := post("/one/fork", obj{}, 200); fork["id"] != "fork" {
		t.Fatal("fork lost")
	}
	w = bind("")
	w.lastUsed = time.Now().Add(-time.Hour)
	a.reapIdleWorkers(time.Minute)
	if a.workers["one"] != nil {
		t.Fatal("idle worker not reaped")
	}
}

func TestAgentEmptyCatalogRefusesPlaceholderChoices(t *testing.T) {
	a := &acpAdapter{}
	for _, config := range []obj{nil, {"configOptions": []any{obj{"id": "model", "currentValue": "p/m"}}}} {
		var opened acp.Session
		if err := json.Unmarshal([]byte(agentLine(config)), &opened); err != nil {
			t.Fatal(err)
		}
		if _, err := a.selectConfig(t.Context(), "sid", a.choices(opened), agentSettings{mode: "default", model: "p/m"}); err == nil {
			t.Fatalf("accepted invalid catalog: %s", fmt.Sprint(config))
		}
	}
}

// A process that ends at once is gone before anybody has read what it said.
func TestAgentProcessKeepsLastLine(t *testing.T) {
	c := Config{ID: "quick", Executable: filepath.Join(t.TempDir(), "quick"), Profile: t.TempDir()}
	run := func(script string) *gatedSubprocess {
		t.Helper()
		if err := os.WriteFile(c.Executable, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
			t.Fatal(err)
		}
		p, err := startGatedSubprocess(t.Context(), c, nil, c.Profile, os.Environ(), io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.stop)
		return p
	}
	p := run("echo last words\n")
	time.Sleep(300 * time.Millisecond)
	if said, err := io.ReadAll(p.stdout); err != nil || string(said) != "last words\n" {
		t.Fatalf("read %q, %v", said, err)
	}
	select {
	case <-p.exited:
	case <-time.After(time.Second):
		t.Fatal("the process has not ended with its output")
	}
	// Keep both writers open, just as a descendant outside the process
	// group would. Wait for our signal before exiting so the fixture can't
	// race the group cleanup and accidentally leave neither writer open.
	p = run("read line || exit 1\necho unread\n")
	for _, fd := range []int{1, 2} {
		writer, err := os.OpenFile(fmt.Sprintf("/proc/%d/fd/%d", p.pid, fd), os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = writer.Close() })
	}
	if _, err := io.WriteString(p.stdin, "exit\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.exited:
	case <-time.After(4500 * time.Millisecond):
		t.Fatal("an unread output holds the end of the process")
	}
}
