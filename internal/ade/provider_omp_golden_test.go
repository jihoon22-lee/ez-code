package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const ompGolden = "testdata/agent-cli/omp-transcript.txt"

// The transcript holds all that a scripted OMP is sent, all events its
// Provider emits and the answers of the Provider's routes. It is recorded from
// the outside only, so it stays the same however the adapter is built.
// EZ_CODE_UPDATE_GOLDEN=1 writes it anew.
func TestOMPTranscript(t *testing.T) {
	r := newOMPRecorder(t)
	r.start()
	r.catalog()
	r.create()
	r.list()
	r.history()
	r.prompt()
	r.permissions()
	r.forms()
	r.interrupt()
	r.selection()
	r.sideRequests()
	r.commands()
	r.fork()
	r.extensions()
	r.tree()
	r.failures()
	r.remove()
	r.restart()
	r.exit()
	r.refusedStart()

	got := r.out.String()
	if os.Getenv("EZ_CODE_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(ompGolden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(ompGolden)
	if err != nil {
		t.Fatal(err)
	}
	if got == string(want) {
		return
	}
	gotLines, wantLines := strings.Split(got, "\n"), strings.Split(string(want), "\n")
	step := ""
	for i := range max(len(gotLines), len(wantLines)) {
		var g, w string
		if i < len(gotLines) {
			g = gotLines[i]
		}
		if i < len(wantLines) {
			w = wantLines[i]
		}
		if g != w {
			t.Fatalf("line %d, in %q:\n got %s\nwant %s", i+1, step, g, w)
		}
		if strings.HasPrefix(g, "## ") {
			step = g
		}
	}
}

const barrierSession = "barrier"

type ompRecorder struct {
	t        *testing.T
	out      bytes.Buffer
	dir      string // holds everything below
	work     string
	agentDir string
	s        *State
	cfg      Config // of another CLI than OMP
	cli      *fakeACP
	p        *Provider
	stop     context.CancelFunc
	ended    chan struct{} // the event stream
	began    time.Time

	options map[string]string // the CLI's current mode, model and thinking level
	refuse  map[string]any    // answers that replace the scripted ones, by method
	nextID  string            // of the next session/new or session/fork
	created int

	mu     sync.Mutex
	events []obj
	ids    map[string]string
	routes []string
}

func newOMPRecorder(t *testing.T) *ompRecorder {
	r := &ompRecorder{t: t, dir: t.TempDir(), began: time.Now(), ids: map[string]string{}, refuse: map[string]any{}}
	r.work, r.agentDir = filepath.Join(r.dir, "work"), filepath.Join(r.dir, "agent")
	makeDirs(t, r.work, filepath.Join(r.dir, "other"), filepath.Join(r.agentDir, "sessions", "-work"))
	makeGitFile(t, r.agentDir, "models.yml", "providers:\n  mock:\n    baseUrl: http://127.0.0.1:9/v1\n    models:\n      - id: m1\n        contextWindow: 128000\n")
	r.s, _ = storeFixture(t)
	r.cli = newFakeACP(t, "omp/19.8.11", r.answer)
	return r
}

func (r *ompRecorder) configOptions() []obj {
	option := func(id string, values ...string) obj {
		var choices []obj
		for _, value := range values {
			choices = append(choices, obj{"value": value, "name": value})
		}
		return obj{"id": id, "type": "select", "currentValue": r.options[id], "options": choices}
	}
	return []obj{option("mode", "default", "plan"), option("model", "mock/m1", "mock/m2", "mock/m1", "bare"), option("thinking", "off", "low", "high")}
}

func (r *ompRecorder) answer(method string, params obj) (any, bool) {
	if result, ok := r.refuse[method]; ok {
		return result, true
	}
	switch method {
	case "initialize":
		r.options = map[string]string{"mode": "default", "model": "mock/m1", "thinking": "high"}
		return obj{"protocolVersion": 1, "agentInfo": obj{"name": "omp", "version": "19.8.11"}, "agentCapabilities": obj{"loadSession": true, "promptCapabilities": obj{"image": true}}}, true
	case "session/new", "session/fork":
		r.created++
		id := r.nextID
		if id == "" {
			id = fmt.Sprintf("native-%d", r.created)
		}
		r.nextID = ""
		return obj{"sessionId": id, "configOptions": r.configOptions()}, true
	case "session/load":
		// The conversation is repeated before the answer.
		sid := str(params["sessionId"])
		r.cli.update(sid, obj{"sessionUpdate": "user_message_chunk", "messageId": "old-user", "content": obj{"type": "text", "text": "earlier"}})
		r.cli.update(sid, obj{"sessionUpdate": "agent_message_chunk", "messageId": "old", "content": obj{"type": "text", "text": "before"}})
		r.cli.update(sid, obj{"sessionUpdate": "tool_call", "toolCallId": "call-old", "title": "read", "locations": []obj{{"path": "/src/a.go", "line": 3}}, "_meta": obj{"intent": "Look at a.go"}})
		return obj{"configOptions": r.configOptions()}, true
	case "session/set_config_option":
		r.options[str(params["configId"])] = str(params["value"])
		return obj{"configOptions": r.configOptions()}, true
	case "session/close":
		return obj{}, true
	case "_omp/extensions":
		return obj{"extensions": []obj{
			{"id": "mcp", "providerId": "mcp", "name": "MCP", "enabled": true, "source": "builtin", "description": "Servers"},
			{"name": "skills", "disabled": true},
			{"description": "has no name"},
		}}, true
	case "_omp/extensions/toggle":
		return obj{"changed": true}, true
	case "_omp/usage":
		return obj{"reports": []obj{{"provider": "mock", "used": 0.25}}}, true
	}
	return nil, false // session/prompt
}

// step runs one part of the scenario and writes down what it caused.
func (r *ompRecorder) step(name string, run func()) {
	r.t.Helper()
	run()
	if r.p != nil {
		r.settle()
	}
	r.write(name, false)
}

func (r *ompRecorder) write(name string, anyOrder bool) {
	fmt.Fprintf(&r.out, "## %s\n", name)
	r.mu.Lock()
	events := r.events
	r.events = nil
	r.mu.Unlock()
	var sent []string
	for _, msg := range r.cli.takeSent() {
		sent = append(sent, "sent  "+r.text(msg))
	}
	if anyOrder { // two goroutines wrote them
		slices.Sort(sent)
	}
	for _, line := range slices.Concat(r.routes, sent) {
		r.out.WriteString(line + "\n")
	}
	r.routes = nil
	for _, e := range events {
		data := object(e["data"])
		if data["sessionID"] == barrierSession {
			continue
		}
		if sid := e["sessionID"]; sid != data["sessionID"] {
			r.t.Errorf("event names two sessions: %v", e)
		}
		if at, _ := e["timestamp"].(float64); !r.recent(at) {
			r.t.Errorf("event has no time: %v", e)
		}
		r.out.WriteString("event " + str(e["type"]) + " " + r.text(data) + "\n")
	}
	r.out.WriteString("\n")
}

func (r *ompRecorder) recent(ms float64) bool {
	return ms >= float64(r.began.Add(-time.Minute).UnixMilli()) && ms <= float64(r.began.Add(time.Hour).UnixMilli())
}

var (
	randomID     = regexp.MustCompile(`\b(acp-perm|acp-form|omp-msg)-[0-9a-f]{12}\b`)
	randomFolder = regexp.MustCompile(`[^" ]*/ez-omp-catalog-[0-9]+`)
	bridgeURL    = regexp.MustCompile(`http://127\.0\.0\.1:[0-9]+/mcp`)
	bridgeSecret = regexp.MustCompile(`Bearer [0-9a-f]{64}`)
	ownVersion   = regexp.MustCompile(`("name":"ez-code","version":)"[^"]*"`)
)

// text is v without what differs between two runs.
func (r *ompRecorder) text(v any) string {
	r.t.Helper()
	var plain any
	raw, err := json.Marshal(v)
	if err == nil {
		err = json.Unmarshal(raw, &plain)
	}
	if err != nil {
		r.t.Fatal(err)
	}
	var clean func(any) any
	clean = func(v any) any {
		switch v := v.(type) {
		case map[string]any:
			for key, value := range v {
				v[key] = clean(value)
			}
		case []any:
			for i, value := range v {
				v[i] = clean(value)
			}
		case float64:
			if r.recent(v) {
				return "<now>"
			}
		}
		return v
	}
	var line bytes.Buffer
	enc := json.NewEncoder(&line)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(clean(plain)); err != nil {
		r.t.Fatal(err)
	}
	return r.plain(strings.TrimSpace(line.String()))
}

func (r *ompRecorder) plain(text string) string {
	text = randomFolder.ReplaceAllString(text, "<probe>")
	text = strings.ReplaceAll(text, r.dir, "<dir>")
	text = bridgeURL.ReplaceAllString(text, "<bridge>")
	text = bridgeSecret.ReplaceAllString(text, "Bearer <secret>")
	text = ownVersion.ReplaceAllString(text, `$1"<version>"`)
	return randomID.ReplaceAllStringFunc(text, func(id string) string {
		if r.ids[id] == "" {
			kind := id[:strings.LastIndexByte(id, '-')]
			n := 1
			for _, name := range r.ids {
				if strings.HasPrefix(name, kind) {
					n++
				}
			}
			r.ids[id] = fmt.Sprintf("%s-<%d>", kind, n)
		}
		return r.ids[id]
	})
}

func (r *ompRecorder) route(method, path string, body any) obj {
	r.t.Helper()
	var sent io.Reader
	shown := ""
	switch body := body.(type) {
	case nil:
	case string:
		sent, shown = strings.NewReader(body), " "+body
	default:
		raw, err := json.Marshal(body)
		if err != nil {
			r.t.Fatal(err)
		}
		sent, shown = bytes.NewReader(raw), " "+r.text(body)
	}
	req, err := http.NewRequest(method, r.p.address+"/api/"+path, sent)
	if err != nil {
		r.t.Fatal(err)
	}
	resp, err := r.p.client.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		r.t.Fatal(err)
	}
	answer := r.plain(strings.TrimSpace(string(raw)))
	var value obj
	if json.Unmarshal(raw, &value) == nil {
		if list := rows(value["data"]); strings.HasPrefix(path, "session?") || path == "session" { // in no order
			slices.SortFunc(list, func(a, b any) int { return strings.Compare(str(object(a)["id"]), str(object(b)["id"])) })
		}
		answer = r.text(value)
	}
	r.routes = append(r.routes, fmt.Sprintf("route %s %s%s\n   -> %d %s", method, r.plain(path), shown, resp.StatusCode, answer))
	return object(value["data"])
}

func (r *ompRecorder) wait(what string, ready func() bool) {
	r.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ready(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			r.t.Fatalf("waited in vain for %s", what)
		}
	}
}

func (r *ompRecorder) count(typ, sid string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, e := range r.events {
		if e["type"] == typ && object(e["data"])["sessionID"] == sid {
			n++
		}
	}
	return n
}

// settle waits until the lines the CLI has sent so far have had their effect.
func (r *ompRecorder) settle() {
	r.t.Helper()
	before := r.count("session.updated", barrierSession)
	r.cli.update(barrierSession, obj{"sessionUpdate": "session_info_update", "title": "Barrier"})
	r.wait("the barrier", func() bool { return r.count("session.updated", barrierSession) > before })
}

func (r *ompRecorder) event(typ, sid string) obj {
	r.t.Helper()
	r.wait(typ, func() bool { return r.count(typ, sid) > 0 })
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range slices.Backward(r.events) {
		if e["type"] == typ && object(e["data"])["sessionID"] == sid {
			return object(e["data"])
		}
	}
	return nil
}

func (r *ompRecorder) config() Config {
	if r.cfg.ID != "" {
		return r.cfg
	}
	return Config{ID: "omp", Name: "OMP", Protocol: protocolOMPACP, Management: "managed", Executable: r.cli.exe,
		Profile: filepath.Join(r.dir, "profile"), Env: map[string]string{agentHome: r.agentDir}}
}

func (r *ompRecorder) launch() {
	r.t.Helper()
	ctx, stop := context.WithCancel(r.t.Context())
	p, err := startProviderWithLogs(ctx, r.config(), r.work, "", r.s.surfaces, nil)
	if err != nil {
		stop()
		r.t.Fatal(err)
	}
	r.p, r.stop = p, stop
	r.t.Cleanup(func() { stop(); <-p.exited })
	connected, ended := make(chan struct{}), make(chan struct{})
	r.ended = ended
	go func() {
		defer close(ended)
		_ = p.subscribe(ctx, func() { close(connected) }, func(e obj) {
			r.mu.Lock()
			r.events = append(r.events, e)
			r.mu.Unlock()
		}, func() { r.t.Error("an event is no object") })
	}()
	<-connected
	// The stream is joined a moment after it answers.
	r.nextID = barrierSession
	r.route("POST", "session", obj{"title": "Barrier", "location": obj{"directory": r.work}})
	r.wait("the stream", func() bool {
		r.cli.update(barrierSession, obj{"sessionUpdate": "session_info_update", "title": "Barrier"})
		time.Sleep(5 * time.Millisecond)
		return r.count("session.updated", barrierSession) > 0
	})
}

func (r *ompRecorder) start() {
	r.step("start", r.launch)
}

func (r *ompRecorder) catalog() {
	r.step("catalog", func() {
		for _, path := range []string{"info", "model", "agent", "config", "command", "skill", "mcp", "project", "shell", "permission/saved", "experimental/job", "session/active", "permission/request", "form"} {
			r.route("GET", path, nil)
		}
		fmt.Fprintf(&r.out, "version %s, workspace %s, files %s\n", r.p.Version, r.plain(r.p.workspace), r.text(r.p.agentFiles))
	})
}

func (r *ompRecorder) session(id string, more obj) {
	r.t.Helper()
	r.nextID = id
	body := obj{"title": "Session " + id, "agent": "default", "model": obj{"providerID": "mock", "id": "m1"}, "location": obj{"directory": r.work}}
	maps.Copy(body, more)
	r.route("POST", "session", body)
}

func (r *ompRecorder) create() {
	r.step("create", func() {
		r.session("s1", obj{"model": obj{"providerID": "mock", "id": "m2", "variant": "low"}, "agent": "plan", "permissions": []obj{{"action": "*", "resource": "*", "effect": "ask"}}, "metadata": obj{"note": "kept"}})
		r.route("GET", "session/s1", nil)
		r.route("GET", "session/missing", nil)
	})
	r.step("create with the CLI's own choices", func() {
		r.nextID = "s2"
		r.route("POST", "session", obj{"location": obj{"directory": r.work}})
	})
	r.step("create a read-only review", func() {
		r.nextID = "review-native"
		r.route("POST", "session", obj{"id": "review", "title": "Review", "model": obj{"providerID": "mock", "id": "m1"}, "location": obj{"directory": r.work},
			"metadata": obj{"ezCodeReadOnlyReview": true}, "permissions": []obj{{"action": "*", "resource": "*", "effect": "deny"}}})
		r.route("POST", "session/review/prompt", obj{"id": "msg_r1", "text": "Read this"})
	})
	r.step("create fails", func() {
		r.route("POST", "session", "{")
		r.session("bad-model", obj{"model": obj{"providerID": "mock", "id": "unknown"}})
		r.refuse["session/set_config_option"] = fakeACPError{-32603, "denied"}
		r.session("bad-mode", obj{"agent": "plan"})
		delete(r.refuse, "session/set_config_option")
		r.refuse["session/new"] = fakeACPError{-32000, "no session"}
		r.session("", nil)
		r.refuse["session/new"] = obj{"configOptions": []any{}}
		r.session("", nil)
		delete(r.refuse, "session/new")
	})
}

// store writes a session file the way OMP does.
func (r *ompRecorder) store(sid, cwd string, entries ...obj) string {
	r.t.Helper()
	file := filepath.Join(r.agentDir, "sessions", "-work", "2025-11-01T10-00-00-000Z_"+sid+".jsonl")
	var lines []string
	if _, err := os.Stat(file); err != nil {
		header, _ := json.Marshal(obj{"type": "session", "version": 3, "id": sid, "timestamp": "2025-11-01T10:00:00.000Z", "cwd": cwd})
		lines = append(lines, string(header))
	}
	for _, entry := range entries {
		raw, err := json.Marshal(entry)
		if err != nil {
			r.t.Fatal(err)
		}
		lines = append(lines, string(raw))
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		r.t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		r.t.Fatal(err)
	}
	return file
}

const storedAt = 1762000000000 // 2025-11-01

func storedEntry(id, parent, role string, at int64, blocks ...obj) obj {
	msg := obj{"role": role, "content": blocks, "timestamp": at}
	if role == "assistant" {
		msg["provider"], msg["model"], msg["stopReason"] = "mock", "m1", "stop"
		msg["usage"] = obj{"input": 20, "output": 5, "cacheRead": 7, "totalTokens": 32}
	}
	entry := obj{"type": "message", "id": id, "timestamp": time.UnixMilli(at).UTC().Format("2006-01-02T15:04:05.000Z"), "message": msg}
	if parent != "" {
		entry["parentId"] = parent
	}
	return entry
}

func textBlock(text string) obj { return obj{"type": "text", "text": text} }

func (r *ompRecorder) list() {
	r.store("old", r.work,
		obj{"type": "model_change", "id": "c0", "timestamp": "2025-11-01T10:00:00.500Z", "model": "mock/m2"},
		storedEntry("u1", "c0", "user", storedAt, textBlock("First question")),
		storedEntry("a1", "u1", "assistant", storedAt+1000, obj{"type": "thinking", "thinking": "Hm."}, textBlock("Reading."), obj{"type": "toolCall", "id": "call-old", "name": "read", "arguments": obj{"path": "a.go"}}),
		obj{"type": "message", "id": "r1", "parentId": "a1", "timestamp": "2025-11-01T10:00:03.000Z", "message": obj{"role": "toolResult", "toolCallId": "call-old", "toolName": "read", "content": []obj{textBlock("package a")}, "timestamp": storedAt + 2000}},
		storedEntry("a2", "r1", "assistant", storedAt+3000, textBlock("It is package a.")),
		storedEntry("u2", "a2", "user", storedAt+4000, textBlock("Thanks")),
		storedEntry("a3", "u2", "assistant", storedAt+5000, textBlock("Any time.")))
	r.store("elsewhere", filepath.Join(r.dir, "other"), storedEntry("u1", "", "user", storedAt, textBlock("Another folder")))
	r.step("list", func() {
		r.route("GET", "session?directory="+r.work+"&limit=100", nil)
		r.route("GET", "session?location[directory]="+filepath.Join(r.dir, "other"), nil)
		r.route("GET", "session", nil)
	})
}

func (r *ompRecorder) history() {
	r.step("history of a stored session", func() {
		r.route("GET", "session/old", nil)
		r.route("GET", "session/old/message?limit=2&order=desc", nil)
		r.route("GET", "session/old/message?limit=2&cursor=a3", nil)
		r.route("GET", "session/old/message?type=user", nil)
		r.route("GET", "session/old/message/a1", nil)
		r.route("GET", "session/old/message/none", nil)
		r.route("GET", "session/old/message?limit=0", nil)
		r.route("GET", "session/old/message?cursor=none", nil)
		r.route("GET", "session/s1/message", nil)
		r.route("GET", "session/missing/message", nil)
		r.route("GET", "session/old/context", nil)
		r.route("GET", "session/old/inbox", nil)
	})
	r.step("load a stored session for a prompt", func() {
		r.turn("old", obj{"id": "msg_old", "text": "Go on"}, "end_turn", func() {
			r.store("old", r.work, storedEntry("u3", "a3", "user", time.Now().UnixMilli(), textBlock("Go on")))
			r.say("old", "agent_message_chunk", "live-old", "Going on.")
			r.store("old", r.work, storedEntry("a4", "u3", "assistant", time.Now().UnixMilli(), textBlock("Going on.")))
		})
		// The first message kept the ID it was streamed under.
		r.route("GET", "session/old/message", nil)
	})
}

func (r *ompRecorder) say(sid, kind, message, text string) {
	update := obj{"sessionUpdate": kind, "content": textBlock(text)}
	if message != "" {
		update["messageId"] = message
	}
	r.cli.update(sid, update)
}

// turn sends a prompt, lets the CLI run and ends the run.
func (r *ompRecorder) turn(sid string, body obj, result any, run func()) {
	r.t.Helper()
	r.route("POST", "session/"+sid+"/prompt", body)
	request := r.cli.awaitRequest("session/prompt")
	if run != nil {
		run()
		r.settle()
	}
	r.finish(sid, request, result)
}

func (r *ompRecorder) finish(sid string, request obj, result any) {
	r.t.Helper()
	before := r.count("session.updated", sid)
	if reason, ok := result.(string); ok {
		result = obj{"stopReason": reason}
	}
	r.cli.reply(request, result)
	r.wait("the end of the run", func() bool { return r.count("session.updated", sid) > before })
}

func (r *ompRecorder) prompt() {
	now := func() int64 { return time.Now().UnixMilli() }
	call := func(id, name string) obj { return obj{"type": "toolCall", "id": id, "name": name, "arguments": obj{}} }
	r.step("a run with text, thinking, tools, a plan and subagents", func() {
		r.turn("s1", obj{"id": "msg_1", "text": "Do the steps", "selection": obj{"agent": "plan", "model": "mock/m2", "variant": "low"}}, "end_turn", func() {
			r.route("GET", "session/active", nil)
			r.route("DELETE", "session/s1", nil)
			r.route("POST", "session/s1/agent", obj{"agent": "default"})
			r.store("s1", r.work, storedEntry("e1", "", "user", now(), textBlock("Do the steps")))
			r.say("s1", "agent_thought_chunk", "live-1", "Plan ")
			r.say("s1", "agent_thought_chunk", "live-1", "first.")
			r.say("s1", "agent_message_chunk", "live-1", "Starting.")
			r.say("s1", "agent_message_chunk", "live-1", "")
			plan := func(status ...string) {
				var entries []obj
				for i, s := range status {
					if s != "" {
						entries = append(entries, obj{"content": []string{"Write notes", "Run checks", "Report"}[i], "priority": "medium", "status": s})
					}
				}
				r.cli.update("s1", obj{"sessionUpdate": "plan", "entries": entries})
			}
			plan("in_progress", "pending", "pending")
			r.store("s1", r.work, storedEntry("e2", "e1", "assistant", now(), obj{"type": "thinking", "thinking": "Plan first."}, textBlock("Starting."), call("c1", "write")))
			r.cli.update("s1", obj{"sessionUpdate": "tool_call", "toolCallId": "c1", "name": "write", "title": "Write notes.txt", "kind": "edit", "status": "pending",
				"rawInput": obj{"path": "notes.txt", "content": "hello\n"}, "locations": []obj{{"path": "notes.txt", "line": 1}, {"path": " "}}, "_meta": obj{"intent": "Keep a note"}})
			r.cli.update("s1", obj{"sessionUpdate": "tool_call_update", "toolCallId": "c1", "status": "completed",
				"content": []obj{{"type": "diff", "path": "notes.txt", "oldText": "", "newText": "hello\n"}, {"type": "content", "content": textBlock("wrote 6 bytes")}}})
			plan("completed", "in_progress", "pending")
			// A message that only calls tools is not announced.
			r.store("s1", r.work, storedEntry("e3", "e2", "assistant", now(), call("c2", "bash"), call("c3", "task")))
			r.cli.update("s1", obj{"sessionUpdate": "tool_call", "toolCallId": "c2", "name": "bash", "title": "go test ./...", "kind": "execute", "rawInput": obj{"command": "go test ./..."}})
			r.cli.update("s1", obj{"sessionUpdate": "tool_call_update", "toolCallId": "c2", "status": "in_progress", "content": []obj{{"type": "content", "content": textBlock("ok a")}, {"type": "terminal", "terminalId": "t1"}}})
			r.cli.update("s1", obj{"sessionUpdate": "tool_call_update", "toolCallId": "c2", "status": "failed", "content": []obj{textBlock("ok a"), textBlock("FAIL b")}})
			r.cli.update("s1", obj{"sessionUpdate": "tool_call", "toolCallId": "c3", "kind": "other", "title": "Delegate"})
			agents := func(status string, more obj) {
				agent := obj{"id": "Reader", "agent": "explore", "status": status, "task": "Long: look at README", "assignment": "Look at README", "toolCount": 1, "tokens": 32, "cost": 0.5, "durationMs": 12, "resolvedModelIdentity": "mock/m1"}
				maps.Copy(agent, more)
				r.cli.update("s1", obj{"sessionUpdate": "tool_call_update", "toolCallId": "c3", "status": "in_progress", "rawOutput": obj{"details": obj{"progress": []obj{agent, {"agent": "nameless"}}}}})
			}
			agents("pending", obj{"stage": "queued"})
			agents("running", obj{"currentTool": "read", "currentToolArgs": "README.md", "currentToolStartMs": storedAt})
			agents("running", obj{"retryState": obj{"attempt": 1}})
			agents("completed", nil)
			agents("aborted", nil)
			r.cli.update("s1", obj{"sessionUpdate": "tool_call_update", "toolCallId": "unknown", "status": "completed"})
			r.say("s1", "user_message_chunk", "note", "Background job Reader finished")
			r.cli.update("s1", obj{"sessionUpdate": "available_commands_update", "availableCommands": []obj{{"name": "compact"}}})
			r.cli.update("s1", obj{"sessionUpdate": "current_mode_update", "currentModeId": "plan"})
			r.options["mode"] = "plan" // the fake has one set for all sessions; this is s1's
			r.cli.update("s1", obj{"sessionUpdate": "config_option_update", "configOptions": r.configOptions()})
			r.cli.update("s1", obj{"sessionUpdate": "usage_update", "used": 4200, "size": 128000})
			r.cli.update("s1", obj{"sessionUpdate": "session_info_update", "title": "Named by OMP", "updatedAt": "2025-11-02T10:00:00.000Z"})
			r.store("s1", r.work, storedEntry("e4", "e3", "assistant", now(), textBlock("Done.")))
			r.say("s1", "agent_message_chunk", "live-4", "Done.")
			plan("completed", "completed", "pending")
			plan("", "", "pending") // OMP repeats what is open at the end
		})
		r.route("GET", "session/s1/context", nil)
		r.route("GET", "session/s1", nil)
	})
	r.step("history of that run", func() {
		r.route("GET", "session/s1/message", nil)
		r.route("GET", "session/s1/message/e3", nil)
	})
	r.step("a run with files", func() {
		file := func(name, mime, data string) obj {
			return obj{"name": name, "uri": "data:" + mime + ";base64," + data}
		}
		r.turn("s1", obj{"id": "msg_2", "text": "See these", "files": []obj{file("notes.md", "text/markdown", "IyBOb3Rlcw=="), file("dot.png", "image/png", "iVBORw0KGgo=")}}, "end_turn", nil)
		r.route("POST", "session/s1/prompt", obj{"id": "msg_3", "text": "Listen", "files": []obj{file("a.wav", "audio/wav", "AAAA")}})
	})
	r.step("prompts that are refused", func() {
		r.route("POST", "session/s1/prompt", "{")
		r.route("POST", "session/s1/prompt", obj{"id": "msg_4", "text": " "})
		r.route("POST", "session/s1/prompt", obj{"id": "msg_4", "text": "Hi", "selection": obj{"model": "mock/m1"}})
		r.route("POST", "session/s1/prompt", obj{"id": "bad/id", "text": "Hi"})
		r.route("POST", "session/missing/prompt", obj{"text": "Hi"})
	})
}

func (r *ompRecorder) permissions() {
	allow := obj{"optionId": "yes", "kind": "allow_once"}
	always := obj{"optionId": "always", "kind": "allow_always"}
	reject := obj{"optionId": "no", "kind": "reject_once"}
	for _, tc := range []struct {
		name, decision string
		call           obj
		options        []obj
	}{
		{"allowed once", "once", obj{"title": "Run shell", "rawInput": obj{"command": "ls"}}, []obj{always, allow, reject}},
		{"always allowed", "always", obj{"name": "bash"}, []obj{always, allow, reject}},
		{"always, which the CLI does not offer", "always", obj{}, []obj{allow, reject}},
		{"refused", "reject", obj{"title": "Run shell"}, []obj{allow, reject}},
		{"refused without such an option", "reject", obj{"title": "Run shell"}, []obj{{"optionId": "other", "kind": "custom"}}},
	} {
		r.step("permission: "+tc.name, func() {
			r.turn("s1", obj{"id": "msg_p", "text": "Ask me"}, "end_turn", func() {
				r.cli.ask("perm", "session/request_permission", obj{"sessionId": "s1", "toolCall": tc.call, "options": tc.options})
				id := str(r.event("permission.asked", "s1")["id"])
				r.route("GET", "permission/request?location[directory]="+r.work, nil)
				r.route("GET", "permission/request?location[directory]="+filepath.Join(r.dir, "other"), nil)
				r.route("POST", "session/s2/permission/"+id+"/reply", obj{"decision": tc.decision})
				r.route("POST", "session/s1/permission/"+id+"/reply", obj{"decision": tc.decision})
				r.cli.awaitReply()
				r.route("POST", "session/s1/permission/"+id+"/reply", obj{"decision": tc.decision})
			})
		})
	}
}

func (r *ompRecorder) forms() {
	schema := obj{"type": "object", "required": []string{"decision"}, "properties": obj{
		"decision": obj{"type": "string", "title": "Decision", "enum": []string{"Approve", "Reject"}, "default": "Approve"},
		"confirm":  obj{"type": "boolean", "description": "Go ahead"},
		"limit":    obj{"type": "integer", "title": "Limit"},
		"ratio":    obj{"type": "number"},
		"level":    obj{"oneOf": []obj{{"const": "a", "title": "Level A"}, {"const": "b"}, {"title": "no value"}}},
		"broken":   "no object",
	}}
	for _, tc := range []struct {
		name    string
		params  obj
		answers any
	}{
		{"answered", obj{"message": "Approve the plan?", "requestedSchema": schema}, obj{"decision": "Approve", "confirm": "yes", "limit": "5", "ratio": 0.5, "level": "b"}},
		{"answered with values of another type", obj{"message": "Approve the plan?", "requestedSchema": schema}, obj{"confirm": 1, "limit": "many", "ratio": true}},
		{"declined", obj{"requestedSchema": schema}, nil},
		{"without fields", obj{"message": "Say something"}, obj{"value": "hello"}},
	} {
		r.step("form: "+tc.name, func() {
			r.turn("s1", obj{"id": "msg_f", "text": "Ask me"}, "end_turn", func() {
				params := obj{"mode": "form", "sessionId": "s1"}
				maps.Copy(params, tc.params)
				r.cli.ask(7, "elicitation/create", params)
				id := str(r.event("form.created", "s1")["id"])
				r.route("GET", "form?location[directory]="+r.work, nil)
				if tc.answers == nil {
					r.route("DELETE", "session/s1/form/"+id, nil)
				} else {
					r.route("POST", "session/s1/form/"+id+"/reply", obj{"answer": tc.answers})
				}
				r.cli.awaitReply()
			})
		})
	}
}

func (r *ompRecorder) interrupt() {
	r.route("POST", "session/s1/prompt", obj{"id": "msg_i", "text": "Take long"})
	request := r.cli.awaitRequest("session/prompt")
	r.cli.ask("perm", "session/request_permission", obj{"sessionId": "s1", "toolCall": obj{"title": "Run shell"}, "options": []obj{{"optionId": "yes", "kind": "allow_once"}, {"optionId": "no", "kind": "reject_once"}}})
	r.event("permission.asked", "s1")
	r.route("POST", "session/s1/interrupt", nil)
	r.cli.awaitReply()
	r.cli.awaitRequest("session/cancel")
	r.finish("s1", request, "cancelled")
	r.route("GET", "permission/request", nil)
	r.route("POST", "session/missing/interrupt", nil)
	r.settle()
	r.write("interrupt while a permission waits", true)
}

func (r *ompRecorder) selection() {
	r.step("model, thinking level and mode", func() {
		r.route("POST", "session/s2/model", obj{"model": obj{"providerID": "mock", "id": "m2", "variant": "high"}})
		r.route("POST", "session/s2/agent", obj{"agent": "plan"})
		r.route("POST", "session/s2/agent", obj{"agent": "ghost"})
		r.route("POST", "session/s2/model", "{")
		r.route("POST", "session/s2/agent", "{")
		r.route("POST", "session/missing/model", obj{})
		r.route("POST", "session/missing/agent", obj{})
		r.route("GET", "session/s2", nil)
	})
	r.step("a selection the CLI refuses", func() {
		r.refuse["session/set_config_option"] = fakeACPError{-32603, "denied"}
		r.route("POST", "session/s2/model", obj{"model": obj{"providerID": "mock", "id": "m1"}})
		r.route("POST", "session/s2/prompt", obj{"id": "msg_s", "text": "Not sent"})
		delete(r.refuse, "session/set_config_option")
		r.route("GET", "session/s2", nil)
	})
	r.step("the next prompt confirms the selection first", func() {
		r.options["mode"] = "default"
		r.turn("s2", obj{"id": "msg_s2", "text": "Sent"}, "end_turn", nil)
	})
	r.step("rename", func() {
		r.route("PATCH", "session/s2", obj{"title": " My name ", "metadata": obj{"a": 1}, "permissions": []any{}})
		r.route("PATCH", "session/s2", "{")
		r.route("PATCH", "session/missing", obj{"title": "x"})
		r.cli.update("s2", obj{"sessionUpdate": "session_info_update", "title": "OMP's name"})
		r.settle()
		r.route("GET", "session/s2", nil)
	})
}

func (r *ompRecorder) sideRequests() {
	r.step("requests and lines the adapter does not know", func() {
		r.cli.ask(41, "fs/read_text_file", obj{"path": "/etc/passwd"})
		r.cli.awaitReply()
		r.cli.line("")
		r.cli.line("no json")
		r.cli.line(`{"jsonrpc":"2.0","id":9999,"result":{}}`)
		r.cli.line(`{"jsonrpc":"2.0","id":"text","result":{}}`)
		r.cli.line(`{"jsonrpc":"2.0","method":"session/update"}`)
		r.cli.send(obj{"jsonrpc": "2.0", "method": "session/update", "params": obj{"sessionId": "nobody", "update": obj{"sessionUpdate": "plan", "entries": []any{}}}})
		r.cli.send(obj{"jsonrpc": "2.0", "method": "_omp/unknown", "params": obj{"sessionId": "s1"}})
	})
	r.step("retry and compaction reported by OMP", func() {
		note := func(method string, params obj) {
			params["sessionId"] = "s1"
			r.cli.send(obj{"jsonrpc": "2.0", "method": method, "params": params})
		}
		note("_omp/retry/start", obj{"attempt": 2, "delayMs": 1500, "errorMessage": "503 rate limited"})
		note("_omp/retry/end", obj{"attempt": 2, "success": true})
		note("_omp/retry/end", obj{"attempt": 3, "success": false, "finalError": " gave up "})
		note("_omp/retry/end", obj{"attempt": 3})
		note("_omp/compaction/start", obj{"reason": "threshold", "action": "compact"})
		note("_omp/compaction/start", obj{"action": "compact"})
		note("_omp/compaction/end", obj{"action": "compact"})
		note("_omp/compaction/end", obj{"action": "compact", "aborted": true})
		note("_omp/compaction/end", obj{"action": "compact", "errorMessage": "too large"})
	})
}

func (r *ompRecorder) commands() {
	r.step("command", func() {
		r.route("POST", "session/s1/command", obj{"name": "review", "text": "the diff"})
		r.finish("s1", r.cli.awaitRequest("session/prompt"), "end_turn")
	})
	for _, result := range []any{obj{"stopReason": "end_turn"}, fakeACPError{-32000, "nothing to compact"}} {
		r.step("compact", func() {
			r.route("POST", "session/s1/compact", nil)
			r.cli.reply(r.cli.awaitRequest("session/prompt"), result)
			r.wait("the end of the compaction", func() bool {
				return r.count("session.compaction.ended", "s1")+r.count("session.compaction.failed", "s1") > 0
			})
		})
	}
	r.step("speed", func() {
		r.refuse["session/prompt"] = obj{"stopReason": "end_turn"}
		for _, tier := range []string{"fast", "ultrafast", "normal", "other"} {
			r.route("POST", "session/s1/speed", obj{"tier": tier})
		}
		r.refuse["session/prompt"] = fakeACPError{-32000, "not available"}
		r.route("POST", "session/s1/speed", obj{"tier": "fast"})
		delete(r.refuse, "session/prompt")
		r.route("POST", "session/s1/speed", "{")
		r.route("POST", "session/missing/speed", obj{})
		r.route("POST", "session/missing/compact", nil)
	})
}

func (r *ompRecorder) fork() {
	r.step("fork", func() {
		r.nextID = "forked"
		r.route("POST", "session/s2/fork", obj{})
		r.nextID = "s2"
		r.route("POST", "session/s2/fork", obj{})
		r.refuse["session/fork"] = fakeACPError{-32000, "cannot fork"}
		r.route("POST", "session/s2/fork", obj{})
		delete(r.refuse, "session/fork")
		r.route("POST", "session/missing/fork", obj{})
	})
}

func (r *ompRecorder) extensions() {
	r.step("OMP's extension methods", func() {
		r.route("GET", "plugin?location[directory]="+r.work, nil)
		r.route("GET", "plugin?cwd="+r.work, nil)
		r.route("POST", "plugin/toggle", obj{"providerId": "mcp", "enabled": false})
		r.route("POST", "plugin/toggle", obj{})
		r.route("POST", "plugin/toggle", "{")
		r.route("GET", "usage/quota", nil)
		for _, method := range []string{"_omp/extensions", "_omp/extensions/toggle", "_omp/usage"} {
			r.refuse[method] = fakeACPError{-32601, "unknown method"}
		}
		r.route("GET", "plugin", nil)
		r.route("POST", "plugin/toggle", obj{"providerId": "mcp", "enabled": true})
		r.route("GET", "usage/quota", nil)
		clear(r.refuse)
	})
}

// The tree is the Daemon's: it reads the file of the session the adapter named.
func (r *ompRecorder) tree() {
	mux := agentState(r.t, r.s, r.p, "old", r.work)
	r.s.sessionTreeRoutes(mux)
	r.step("tree", func() {
		req, _ := http.NewRequest("GET", "/api/sessions/omp~old/tree", nil)
		resp := httptest.NewRecorder()
		mux.ServeHTTP(resp, req)
		var tree obj
		if err := json.Unmarshal(resp.Body.Bytes(), &tree); err != nil {
			r.t.Fatalf("tree: %s", resp.Body.String())
		}
		r.routes = append(r.routes, "tree  "+r.text(tree))
	})
}

func (r *ompRecorder) failures() {
	r.step("a run that fails", func() {
		r.turn("s1", obj{"id": "msg_x", "text": "Fail"}, fakeACPError{-32603, "model refused"}, nil)
		r.turn("s1", obj{"id": "msg_y", "text": "Refuse"}, "refusal", nil)
	})
	r.step("a session that cannot be loaded", func() {
		r.store("broken", r.work, storedEntry("u1", "", "user", storedAt, textBlock("Hello")))
		r.refuse["session/load"] = fakeACPError{-32002, "not found"}
		r.route("POST", "session/broken/prompt", obj{"id": "msg_b", "text": "Hi"})
		r.route("POST", "session/broken/fork", nil)
		r.route("POST", "session/broken/compact", nil)
		r.route("POST", "session/broken/speed", obj{"tier": "fast"})
		delete(r.refuse, "session/load")
	})
}

func (r *ompRecorder) remove() {
	r.step("delete", func() {
		r.refuse["session/close"] = fakeACPError{-32000, "busy"}
		r.route("DELETE", "session/s2", nil)
		delete(r.refuse, "session/close")
		file := r.store("s2", r.work)
		r.route("DELETE", "session/s2", nil)
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			r.t.Errorf("the session file is still there: %v", err)
		}
		r.route("GET", "session/s2", nil)
		r.route("DELETE", "session/broken", nil)
		r.route("DELETE", "session/missing", nil)
	})
}

func (r *ompRecorder) restart() {
	r.stop()
	<-r.p.exited
	r.cli.takeSent()
	r.mu.Lock()
	r.events = nil
	r.mu.Unlock()
	r.step("restart on the same store", func() {
		r.launch()
		r.route("PATCH", "session/old", obj{"title": "Renamed"})
		r.route("GET", "session?directory="+r.work, nil)
		r.route("GET", "session/s1/message?type=user", nil)
		r.route("GET", "session/old/message?limit=2&order=desc", nil)
	})
}

func (r *ompRecorder) exit() {
	r.route("POST", "session/s1/prompt", obj{"id": "msg_e", "text": "Crash"})
	r.cli.awaitRequest("session/prompt")
	r.cli.ask("perm", "session/request_permission", obj{"sessionId": "s1", "toolCall": obj{"title": "Run shell"}, "options": []obj{}})
	r.event("permission.asked", "s1")
	r.cli.exit()
	<-r.p.exited
	<-r.ended
	r.wait("the end of the run", func() bool { return len(r.active()) == 0 })
	r.route("GET", "session/active", nil)
	r.route("GET", "permission/request", nil)
	r.route("GET", "session/s1", nil)
	r.route("POST", "session/broken/fork", nil)
	r.route("GET", "usage/quota", nil)
	// Whether the stream still carries the end of the run depends on which
	// goroutine sees the exit first.
	r.mu.Lock()
	r.events = slices.DeleteFunc(r.events, func(e obj) bool {
		return slices.Contains([]string{"session.execution.failed", "session.updated", "permission.replied"}, str(e["type"]))
	})
	r.mu.Unlock()
	r.write("the CLI exits during a run", false)
	r.p = nil
}

func (r *ompRecorder) active() obj {
	resp, err := r.p.client.Get(r.p.address + "/api/session/active")
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	var value obj
	if err := json.NewDecoder(resp.Body).Decode(&value); err != nil {
		r.t.Fatal(err)
	}
	return object(value["data"])
}

func (r *ompRecorder) refusedStart() {
	r.step("the CLI refuses to start", func() {
		r.refuse["initialize"] = fakeACPError{-32600, "wrong version"}
		_, err := startOMPACPProviderWithSurfaces(r.t.Context(), r.config(), r.work, r.s.surfaces, nil)
		r.routes = append(r.routes, fmt.Sprintf("error %v", err))
		delete(r.refuse, "initialize")
	})
	r.step("the CLI has no catalog", func() {
		r.refuse["session/new"] = fakeACPError{-32000, "sign in first"}
		logs := newNativeLogBuffer()
		ctx, stop := context.WithCancel(r.t.Context())
		p, err := startOMPACPProviderWithSurfaces(ctx, r.config(), r.work, nil, logs)
		if err != nil {
			r.t.Fatal(err)
		}
		r.p = p
		r.route("GET", "model", nil)
		r.route("GET", "agent", nil)
		r.route("GET", "config", nil)
		r.routes = append(r.routes, "logs  "+strings.TrimSpace(logs.Text()))
		r.p = nil
		stop()
		<-p.exited
	})
}
