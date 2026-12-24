package ade

import (
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// answers sends a request and returns what the adapter said.
func (r *ompRecorder) answers(method, path string, body any) (int, string) {
	r.t.Helper()
	req, err := http.NewRequest(method, r.p.address+"/api/"+path, strings.NewReader(r.text(body)))
	if err != nil {
		r.t.Fatal(err)
	}
	resp, err := r.p.client.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// told lists the types of a session's events, those about its runs only.
func (r *ompRecorder) told(sid string) (types []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.events {
		if typ := str(e["type"]); object(e["data"])["sessionID"] == sid && (strings.HasPrefix(typ, "session.execution.") || strings.HasPrefix(typ, "session.compaction.")) {
			types = append(types, strings.TrimPrefix(typ, "session."))
		}
	}
	return types
}

// A second session/prompt makes agents drop the first, so there is only one.
func TestACPTakesNoPromptDuringARun(t *testing.T) {
	plain := newPlainAgent(t)
	for name, r := range map[string]*ompRecorder{"plain": plain.ompRecorder, "omp": newOMPRecorder(t)} {
		t.Run(name, func(t *testing.T) {
			r.launch()
			r.nextID = "s1"
			r.route("POST", "session", obj{"title": "S", "location": obj{"directory": r.work}})

			// Of prompts that come at once, one runs.
			codes, texts := make([]int, 6), make([]string, 6)
			var all sync.WaitGroup
			for i := range codes {
				all.Go(func() {
					codes[i], texts[i] = r.answers("POST", "session/s1/prompt", obj{"id": "msg_" + string(rune('a'+i)), "text": "go"})
				})
			}
			all.Wait()
			taken := 0
			for i, code := range codes {
				if code == 200 {
					taken++
				} else if code != http.StatusConflict || !strings.Contains(texts[i], "대기열") {
					t.Errorf("answered %d %q", code, texts[i])
				}
			}
			if taken != 1 {
				t.Fatalf("%d prompts were taken", taken)
			}
			first := r.cli.awaitRequest("session/prompt")
			routes := map[string]obj{"prompt": {"text": "rm old.go"}, "command": {"command": "x"}, "compact": {}}
			if name == "omp" {
				routes["speed"] = obj{"tier": "fast"}
			}
			for path, body := range routes {
				if code, text := r.answers("POST", "session/s1/"+path, body); code != http.StatusConflict || !strings.Contains(text, "대기열") {
					t.Errorf("%s answered %d %q", path, code, text)
				}
			}
			for _, msg := range r.cli.takeSent() {
				if msg["method"] == "session/prompt" && msg["id"] != first["id"] {
					t.Errorf("the CLI got another prompt: %v", msg)
				}
			}
			// Who hears of the end can send the next one.
			sent := make(chan int, 1)
			go func() {
				for r.count("session.execution.succeeded", "s1") == 0 {
					time.Sleep(50 * time.Microsecond)
				}
				code, _ := r.answers("POST", "session/s1/prompt", obj{"text": "next"})
				sent <- code
			}()
			r.cli.reply(first, obj{"stopReason": "end_turn"})
			if code := <-sent; code != 200 {
				t.Errorf("after the run answered %d", code)
			}
			r.finish("s1", r.cli.awaitRequest("session/prompt"), "end_turn")
		})
	}
}

// ACP wants everything open answered with "cancelled" once the user has
// stopped the run, also what the agent asks before it has noticed.
func TestACPStopCancelsWhatTheAgentStillAsks(t *testing.T) {
	a := newPlainAgent(t)
	prompt := a.open("s1")
	a.route("POST", "session/s1/interrupt", obj{})
	a.cli.awaitRequest("session/cancel")
	a.cli.ask("perm", "session/request_permission", obj{"sessionId": "s1", "toolCall": obj{"toolCallId": "c1", "title": "rm"}, "options": allowOrNot})
	if outcome := object(object(a.cli.awaitReply()["result"])["outcome"]); outcome["outcome"] != "cancelled" {
		t.Errorf("answered %v", outcome)
	}
	a.cli.ask("form", "elicitation/create", obj{"sessionId": "s1", "mode": "form", "message": "Which?", "requestedSchema": obj{"properties": obj{"name": obj{"type": "string"}}}})
	if result := object(a.cli.awaitReply()["result"]); result["action"] != "cancel" {
		t.Errorf("answered %v", result)
	}
	a.inbox(0)
	a.finish("s1", prompt, "cancelled")

	// The next run can ask again.
	a.route("POST", "session/s1/prompt", obj{"id": "msg_2", "text": "Again"})
	prompt = a.cli.awaitRequest("session/prompt")
	a.cli.ask("perm", "session/request_permission", obj{"sessionId": "s1", "toolCall": obj{"toolCallId": "c2", "title": "rm"}, "options": allowOrNot})
	if outcome := object(a.decide(a.inbox(1)[0], AttentionReply{Action: "once"})["outcome"]); outcome["optionId"] != "yes" {
		t.Errorf("answered %v", outcome)
	}
	a.finish("s1", prompt, "end_turn")
}

func TestACPRunSaysWhyItDidNotEndWell(t *testing.T) {
	a := newPlainAgent(t)
	a.launch()
	a.nextID = "s1"
	a.route("POST", "session", obj{"title": "S", "location": obj{"directory": a.work}})
	for _, c := range []struct {
		name         string
		speaks       bool
		result       any
		kind, finish string
		message      string
	}{
		{"an error", false, fakeACPError{-32603, "Rate limit exceeded, token=" + "sk-" + strings.Repeat("Zz09", 8)}, "agent_error", "error", "Rate limit exceeded"},
		{"an error in an answer", true, fakeACPError{-32603, "Rate limit exceeded"}, "agent_error", "error", "Rate limit exceeded"},
		{"a refusal", true, "refusal", "refusal", "content-filter", "거절"},
		{"too long", true, "max_tokens", "max_tokens", "length", "길이"},
		{"too many requests", true, "max_turn_requests", "max_turn_requests", "length", "횟수"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a.mu.Lock()
			a.events = nil
			a.mu.Unlock()
			run := func() {}
			if c.speaks {
				run = func() { a.say("s1", "agent_message_chunk", "", "Partly") }
			}
			a.turnOf("s1", c.result, run)
			told := a.event("session.execution.failed", "s1")
			failure := object(told["error"])
			if failure["type"] != c.kind || !strings.Contains(str(failure["message"]), c.message) || strings.Contains(str(failure["message"]), "sk-abc") {
				t.Errorf("told %v", told)
			}
			messages := a.messages("s1")
			last := messages[len(messages)-1]
			if last["type"] != "assistant" || last["finish"] != c.finish || object(last["error"])["message"] != failure["message"] {
				t.Errorf("the last message is %v", last)
			}
		})
	}
	if text := a.p.logs.Text(); !strings.Contains(text, "Rate limit exceeded") || strings.Contains(text, "sk-abc") {
		t.Errorf("logged %s", text)
	}
	a.turnOf("s1", "end_turn", func() { a.say("s1", "agent_message_chunk", "", "All") })
	messages := a.messages("s1")
	if last := messages[len(messages)-1]; last["finish"] != "stop" || last["error"] != nil {
		t.Errorf("the last message is %v", last)
	}
}

func (r *ompRecorder) turnOf(sid string, result any, run func()) {
	r.t.Helper()
	r.turn(sid, obj{"text": "go"}, result, run)
}

// A compaction is a run: it shows as one, and one that was stopped has not
// happened.
func TestACPCompactionIsARun(t *testing.T) {
	a := newPlainAgent(t)
	a.launch()
	a.nextID = "s1"
	a.route("POST", "session", obj{"title": "S", "location": obj{"directory": a.work}})
	for _, c := range []struct {
		stop   bool
		result any
		told   []string
	}{
		{false, "end_turn", []string{"execution.started", "compaction.started", "compaction.ended", "execution.succeeded"}},
		{true, "cancelled", []string{"execution.started", "compaction.started", "compaction.failed", "execution.interrupted"}},
		{false, fakeACPError{-32603, "no"}, []string{"execution.started", "compaction.started", "compaction.failed", "execution.failed"}},
	} {
		a.mu.Lock()
		a.events = nil
		a.mu.Unlock()
		a.route("POST", "session/s1/compact", obj{})
		request := a.cli.awaitRequest("session/prompt")
		if active := a.route("GET", "session/active", nil); active["s1"] == nil {
			t.Errorf("active are %v", active)
		}
		if c.stop {
			a.route("POST", "session/s1/interrupt", obj{})
			a.cli.awaitRequest("session/cancel")
		}
		a.finish("s1", request, c.result)
		if told := a.told("s1"); !slices.Equal(told, c.told) {
			t.Errorf("told %v, want %v", told, c.told)
		}
	}
	if active := a.route("GET", "session/active", nil); active["s1"] != nil {
		t.Errorf("active are %v", active)
	}
}

// A CLI that ignores the stop is ended, and its other runs say why they are over.
func TestACPStopEndsTheProcessAfterALimit(t *testing.T) {
	defer func(limit time.Duration) { acpStopLimit = limit }(acpStopLimit)
	acpStopLimit = 300 * time.Millisecond
	a := newPlainAgent(t)
	a.open("s1")
	a.nextID = "s2"
	a.route("POST", "session", obj{"title": "S", "location": obj{"directory": a.work}})
	a.route("POST", "session/s2/prompt", obj{"id": "msg_2", "text": "Other"})
	a.cli.awaitRequest("session/prompt")
	a.route("POST", "session/s1/interrupt", obj{})
	select {
	case <-a.p.exited:
	case <-time.After(10 * time.Second):
		t.Fatal("the process goes on")
	}
	<-a.ended
	if told := a.told("s1"); !slices.Equal(told, []string{"execution.started", "execution.interrupted"}) {
		t.Errorf("s1 told %v", told)
	}
	if failure := object(a.event("session.execution.failed", "s2")["error"]); !strings.Contains(str(failure["message"]), "중단") {
		t.Errorf("s2 failed with %v", failure)
	}
}

func TestACPProcessThatEndsFailsItsRuns(t *testing.T) {
	for range 5 { // the last event raced with the end of the stream
		a := newPlainAgent(t)
		a.open("s1")
		a.nextID = "s2"
		a.route("POST", "session", obj{"title": "S", "location": obj{"directory": a.work}})
		a.route("POST", "session/s2/prompt", obj{"id": "msg_2", "text": "Other"})
		a.cli.awaitRequest("session/prompt")
		a.cli.exit()
		<-a.ended
		for _, sid := range []string{"s1", "s2"} {
			if told := a.told(sid); !slices.Equal(told, []string{"execution.started", "execution.failed"}) {
				t.Fatalf("%s told %v", sid, told)
			}
			if failure := object(a.event("session.execution.failed", sid)["error"]); str(failure["message"]) == "" || failure["type"] != "agent_exited" {
				t.Errorf("%s failed with %v", sid, failure)
			}
		}
	}
}

// The Daemon sends nothing into a run of an ACP agent, and what the adapter
// refuses because a run came first has not been sent.
func TestDaemonSendsNoPromptIntoAnACPRun(t *testing.T) {
	setup := func(t *testing.T, status string) (*titleFixture, *atomic.Int32) {
		f := newTitleFixture(t)
		var sent atomic.Int32
		f.s.mu.Lock()
		defer f.s.mu.Unlock()
		p := f.s.providers[f.row.Provider]
		p.Protocol = protocolACP
		p.client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			if strings.HasSuffix(r.URL.Path, "/prompt") {
				sent.Add(1)
				http.Error(w, errNoSteering.Error(), http.StatusConflict)
			} else {
				writeWrappedJSON(w, []any{})
			}
			return w.Result(), nil
		})}
		row := f.s.sessions[f.row.Key]
		row.Status = status
		f.s.sessions[row.Key] = row
		return f, &sent
	}
	receipts := func(f *titleFixture) (n int) {
		if err := f.s.registry.db.QueryRow("SELECT count(*) FROM prompt_receipts").Scan(&n); err != nil {
			f.t.Fatal(err)
		}
		return n
	}
	steer := obj{"project": "project", "workspace": "workspace", "epoch": "first", "native": obj{"delivery": "steer"}}
	for name, more := range map[string]obj{"a plain prompt": {}, "a steer": steer} {
		t.Run(name, func(t *testing.T) {
			f, sent := setup(t, "running")
			body := maps.Clone(more)
			body["text"], body["requestId"], body["generation"] = "지시", token()[:32], f.s.generation
			refusedWith(t, f.prompt(body), http.StatusConflict, errNoSteering.Error(), codeSessionRunning)
			if sent.Load() != 0 || receipts(f) != 0 {
				t.Errorf("%d sent, %d receipts", sent.Load(), receipts(f))
			}
		})
	}
	t.Run("a run that came first", func(t *testing.T) {
		f, sent := setup(t, "idle")
		refusedWith(t, f.prompt(obj{"text": "지시", "requestId": token()[:32]}), http.StatusConflict, errNoSteering.Error(), codeSessionRunning)
		if sent.Load() != 1 || receipts(f) != 0 || f.s.submitting[f.row.Key] {
			t.Errorf("%d sent, %d receipts, submitting %v", sent.Load(), receipts(f), f.s.submitting)
		}
	})
	t.Run("a queued prompt goes on waiting", func(t *testing.T) {
		f, sent := setup(t, "idle")
		db, p := f.s.registry.db, f.s.providers[f.row.Provider]
		q := queueItem{ID: token()[:32], Session: f.row.Key, Project: f.row.Project, Workspace: f.row.Workspace, Epoch: p.epoch, Generation: f.s.generation, Text: "나중에", State: "waiting", Revision: 1}
		if _, err := db.Exec("INSERT INTO prompt_queue("+queueColumns+",position) VALUES(?,?,?,?,?,?,?,'waiting',1,1)", q.ID, f.row.storedKey(), q.Project, q.Workspace, q.Epoch, q.Generation, q.Text); err != nil {
			t.Fatal(err)
		}
		f.s.mu.Lock()
		scoped := p.inWorkspace(f.row.Project, f.s.projects[f.row.Project].Workspaces[0])
		f.s.mu.Unlock()
		f.s.sendQueueItem(t.Context(), db, p, scoped, f.row.Key, q)
		var state string
		if err := db.QueryRow("SELECT state FROM prompt_queue WHERE id=?", q.ID).Scan(&state); err != nil || state != "waiting" || sent.Load() != 1 || receipts(f) != 0 {
			t.Errorf("the row is %q (%v), %d sent, %d receipts", state, err, sent.Load(), receipts(f))
		}
	})
	for protocol, want := range map[string]bool{"v2": true, protocolPiRPC: true, protocolOMPACP: false, protocolACP: false, protocolAntigravity: false} {
		caps := (&Provider{Config: Config{Protocol: protocol}, catalog: new(atomic.Pointer[nativeCatalog])}).nativeCapabilities()
		if caps.Steering != want || (caps.Reasons["steering"] == "") != want {
			t.Errorf("%s: steering is %v", protocol, caps.Steering)
		}
	}
}

// The mode the agent goes on in is the session's, not the one once chosen.
func TestACPSessionFollowsTheAgentsMode(t *testing.T) {
	modes := func(current string) obj {
		return obj{"currentModeId": current, "availableModes": []obj{{"id": "plan", "name": "Plan"}, {"id": "code", "name": "Code"}}}
	}
	option := func(current string) []any {
		return []any{obj{"id": "mode", "category": "mode", "type": "select", "currentValue": current, "options": []obj{{"value": "plan", "name": "Plan"}, {"value": "code", "name": "Code"}}}}
	}
	for name, c := range map[string]struct {
		offered obj
		update  func(mode string) obj
	}{
		"a mode": {obj{"modes": modes("code")}, func(mode string) obj { return obj{"sessionUpdate": "current_mode_update", "currentModeId": mode} }},
		"an option": {obj{"configOptions": option("code")}, func(mode string) obj {
			return obj{"sessionUpdate": "config_option_update", "configOptions": option(mode)}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			a := newPlainAgent(t)
			a.session, a.options = c.offered, rows(c.offered["configOptions"])
			a.launch()
			a.nextID = "s1"
			a.route("POST", "session", obj{"title": "S", "agent": "plan", "location": obj{"directory": a.work}})
			a.nextID = "r1"
			a.route("POST", "session", obj{"id": "review", "title": "R", "location": obj{"directory": a.work}, "metadata": obj{"ezCodeReadOnlyReview": true}})
			agent := func(sid string) any { return a.route("GET", "session/"+sid, nil)["agent"] }
			a.ompRecorder.turn("s1", obj{"id": "msg_1", "text": "Plan it", "selection": obj{"agent": "plan"}}, "end_turn", func() {
				a.cli.update("s1", c.update("unknown"))
				a.cli.update("s1", c.update("code"))
				a.cli.update("s1", c.update("code"))
			})
			if selected := a.data("session.agent.selected", "s1"); len(selected) != 1 || selected[0]["agent"] != "code" || agent("s1") != "code" {
				t.Errorf("told %v, the session has %v", selected, agent("s1"))
			}
			a.cli.takeSent()
			a.ompRecorder.turn("s1", obj{"id": "msg_2", "text": "Go on", "selection": obj{"agent": "code"}}, "end_turn", nil)
			for _, msg := range a.cli.takeSent() {
				if method := str(msg["method"]); strings.HasPrefix(method, "session/set_") {
					t.Errorf("the agent was sent %v", msg)
				}
			}

			// A read-only review stays one: it is stopped, and the next prompt
			// goes back to its mode.
			a.cli.update("r1", c.update("code"))
			a.event("session.notice", "review")
			if got := agent("review"); got != "plan" || len(a.data("session.agent.selected", "review")) != 0 {
				t.Errorf("the review is in %v", got)
			}
			a.relaunch()
			if got := agent("s1"); got != "code" {
				t.Errorf("after a restart the session is in %v", got)
			}
		})
	}
}

func TestACPSpeaksOneProtocolVersion(t *testing.T) {
	for _, c := range []struct {
		version any
		starts  bool
	}{{1, true}, {nil, true}, {2, false}} {
		a := newPlainAgent(t)
		a.initialize["protocolVersion"] = c.version
		ctx, stop := context.WithCancel(t.Context())
		p, err := startProviderWithLogs(ctx, a.config(), a.work, "", a.s.surfaces, nil)
		stop()
		if (err == nil) != c.starts || err != nil && !strings.Contains(err.Error(), "버전 2") {
			t.Errorf("version %v: %v", c.version, err)
		}
		if p != nil {
			<-p.exited
		}
	}
}

// A CLI that can no longer be heard is as good as gone.
func TestACPProcessThatClosesItsOutputIsEnded(t *testing.T) {
	a := newPlainAgent(t)
	a.cfg.Executable = filepath.Join(a.dir, "mute")
	script := `#!/usr/bin/env python3
import json, os, sys, time
if "--version" in sys.argv:
    print("1.0.0"); sys.exit(0)
for line in sys.stdin:
    m = json.loads(line)
    if m.get("method") == "session/prompt":
        os.close(1)
        time.sleep(600)
    if "id" in m and "method" in m:
        result = {"sessionId": "s1"} if m["method"] == "session/new" else {"protocolVersion": 1}
        os.write(1, (json.dumps({"jsonrpc": "2.0", "id": m["id"], "result": result}) + "\n").encode())
`
	if err := os.WriteFile(a.cfg.Executable, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	logs := newNativeLogBuffer()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	var err error
	if a.p, err = startProviderWithLogs(ctx, a.config(), a.work, "", a.s.surfaces, logs); err != nil {
		t.Fatal(err)
	}
	a.route("POST", "session", obj{"title": "S", "location": obj{"directory": a.work}})
	a.route("POST", "session/s1/prompt", obj{"id": "msg_1", "text": "Do it"})
	select {
	case <-a.p.exited:
	case <-time.After(15 * time.Second):
		t.Fatal("the process is still there")
	}
}

// A call may be over when the agent first tells of it.
func TestACPCallThatIsReportedDone(t *testing.T) {
	a := newPlainAgent(t)
	a.open("s1")
	text := []obj{{"type": "content", "content": obj{"type": "text", "text": "notes.txt"}}}
	a.cli.update("s1", obj{"sessionUpdate": "tool_call", "toolCallId": "c1", "title": "ls", "kind": "execute", "status": "completed", "rawInput": obj{"command": "ls"}, "content": text})
	a.cli.update("s1", obj{"sessionUpdate": "tool_call", "toolCallId": "c2", "title": "cat", "kind": "read", "status": "failed", "content": text})
	a.settle()
	var told []string
	a.mu.Lock()
	for _, e := range a.events {
		if typ, data := str(e["type"]), object(e["data"]); strings.HasPrefix(typ, "session.tool.") {
			told = append(told, strings.TrimPrefix(typ, "session.tool.")+" "+str(data["id"])+" "+str(data["output"])+str(data["error"]))
		}
	}
	a.mu.Unlock()
	if want := []string{"called c1 ", "success c1 notes.txt", "called c2 ", "failed c2 notes.txt"}; !slices.Equal(told, want) {
		t.Errorf("told %q", told)
	}
}

// A choice the agent does not answer is not waited for as long as a user does.
func TestACPChoiceHasATimeLimit(t *testing.T) {
	defer func(was time.Duration) { acpChoiceLimit = was }(acpChoiceLimit)
	acpChoiceLimit = 200 * time.Millisecond
	a := newPlainAgent(t)
	a.session = obj{"modes": obj{"currentModeId": "code", "availableModes": []obj{{"id": "plan", "name": "Plan"}, {"id": "code", "name": "Code"}}}}
	answer := a.cli.answer
	var silent atomic.Bool
	a.cli.answer = func(method string, params obj) (any, bool) {
		if method == "session/set_mode" && silent.Load() {
			return nil, false
		}
		return answer(method, params)
	}
	a.launch()
	a.nextID = "s1"
	a.route("POST", "session", obj{"title": "S", "location": obj{"directory": a.work}})
	silent.Store(true)
	began := time.Now()
	if code, text := a.answers("POST", "session/s1/agent", obj{"agent": "plan"}); code != http.StatusUnprocessableEntity || time.Since(began) > 5*time.Second {
		t.Errorf("%d %s after %s", code, text, time.Since(began))
	}
	if got := a.route("GET", "session/s1", nil)["agent"]; got != "code" {
		t.Errorf("the session is in %v", got)
	}
	silent.Store(false)
	if code, text := a.answers("POST", "session/s1/agent", obj{"agent": "plan"}); code != http.StatusNoContent {
		t.Errorf("the next choice: %d %s", code, text)
	}
}

// OMP names its messages, and what comes without a name is not lost either:
// it has the same ID live and in the history.
func TestOMPTextWithoutAMessageName(t *testing.T) {
	r := newOMPRecorder(t)
	r.launch()
	r.session("s1", nil)
	at := time.Now().UnixMilli()
	say := func(text string) {
		r.cli.update("s1", obj{"sessionUpdate": "agent_message_chunk", "content": obj{"type": "text", "text": text}})
	}
	r.turn("s1", obj{"id": "msg_1", "text": "go"}, "end_turn", func() {
		r.store("s1", r.work, storedEntry("e1", "", "user", at, textBlock("go")))
		say("Hel")
		r.say("s1", "agent_message_chunk", "live-1", "l") // the name of the same message
		say("o")
		r.store("s1", r.work, storedEntry("e2", "e1", "assistant", at, textBlock("Hello"), obj{"type": "toolCall", "id": "c1", "name": "bash", "arguments": obj{}}))
		r.cli.update("s1", obj{"sessionUpdate": "tool_call", "toolCallId": "c1", "name": "bash", "title": "ls"})
		r.cli.update("s1", obj{"sessionUpdate": "tool_call_update", "toolCallId": "c1", "status": "completed"})
		say("By")
		r.say("s1", "agent_message_chunk", "live-2", "e")
		r.store("s1", r.work, storedEntry("e3", "e2", "assistant", at, textBlock("Bye")))
	})
	texts, names := map[string]string{}, []string{}
	r.mu.Lock()
	for _, e := range r.events {
		if data := object(e["data"]); e["type"] == "session.text.delta" {
			id := str(data["assistantMessageID"])
			if texts[id] == "" {
				names = append(names, id)
			}
			texts[id] += str(data["delta"])
		}
	}
	r.mu.Unlock()
	if len(names) != 2 || names[0] == "" || texts[names[0]] != "Hello" || texts[names[1]] != "Bye" {
		t.Fatalf("texts %q", texts)
	}
	for _, name := range names {
		if code, got := r.answers("GET", "session/s1/message/"+name, nil); code != http.StatusOK || !strings.Contains(got, `"text":"`+texts[name]+`"`) {
			t.Errorf("the history has %d %s for %q", code, got, texts[name])
		}
	}
}

// A model without a provider can be chosen like the others.
func TestOMPModelWithoutAProvider(t *testing.T) {
	r := newOMPRecorder(t)
	r.launch()
	r.session("s1", nil)
	r.route("POST", "session/s1/model", obj{"model": obj{"providerID": "omp", "id": "bare"}})
	if got := r.options["model"]; got != "bare" {
		t.Errorf("OMP was asked for %q", got)
	}
	if got := object(r.route("GET", "session/s1", nil)["model"]); got["providerID"] != "omp" || got["id"] != "bare" {
		t.Errorf("the session has %v", got)
	}
	if _, offered := r.answers("GET", "model", nil); !strings.Contains(offered, `"id":"bare"`) || !strings.Contains(offered, `"providerID":"omp"`) {
		t.Errorf("offered %s", offered)
	}
}
