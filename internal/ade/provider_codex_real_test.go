package ade

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// These run the official Codex named by EZ_CODE_TEST_CODEX in a scratch
// profile, with a model on this machine. Every other address is behind a proxy
// that does not exist.

// codexFixture speaks the Responses API and answers as the script says. The
// script gets the last request that begins with RUN and how many tool results
// have followed it.
type codexFixture struct {
	url string
	mu  sync.Mutex
	// bodies are the requests as Codex sent them.
	bodies []obj
}

func newCodexFixture(t *testing.T, script func(user string, step int) []obj) *codexFixture {
	t.Helper()
	m := &codexFixture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body obj
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil {
			http.NotFound(w, r)
			return
		}
		user, step := "", 0
		for _, v := range rows(body["input"]) {
			item := object(v)
			switch typ := str(item["type"]); {
			case typ == "message" && item["role"] == "user":
				for _, c := range rows(item["content"]) {
					if text := str(object(c)["text"]); strings.HasPrefix(text, "RUN ") {
						user, step = text, 0
					}
				}
			case typ == "agent_message" && item["recipient"] != "/root":
				user, step = "RUN child", 0
			case strings.HasSuffix(typ, "_output"):
				step++
			}
		}
		m.mu.Lock()
		m.bodies = append(m.bodies, body)
		number := len(m.bodies)
		m.mu.Unlock()
		items := []obj{codexSays("stop")}
		if number <= 60 {
			items = script(user, step)
		}
		if status, ok := items[0]["status"].(int); ok {
			for name, value := range object(items[0]["headers"]) {
				w.Header().Set(name, str(value))
			}
			http.Error(w, cmp.Or(str(items[0]["body"]), `{"error":{"message":"the fixture refuses","type":"server_error"}}`), status)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(typ string, data obj) {
			data["type"] = typ
			raw, _ := json.Marshal(data)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", typ, raw)
			w.(http.Flusher).Flush()
		}
		id := fmt.Sprintf("resp_%d", number)
		send("response.created", obj{"response": obj{"id": id}})
		for i, item := range items {
			if wait, ok := item["wait"].(time.Duration); ok {
				select {
				case <-time.After(wait):
				case <-r.Context().Done():
					return
				}
				continue
			}
			item = maps.Clone(item)
			item["id"] = fmt.Sprintf("item_%d_%d", number, i)
			start := maps.Clone(item)
			switch item["type"] {
			case "message":
				start["content"] = []any{}
				send("response.output_item.added", obj{"output_index": i, "item": start})
				text := str(object(rows(item["content"])[0])["text"])
				for len(text) > 0 {
					n := min(9, len(text))
					send("response.output_text.delta", obj{"item_id": item["id"], "output_index": i, "content_index": 0, "delta": text[:n]})
					text = text[n:]
				}
			case "reasoning":
				start["summary"] = []any{}
				send("response.output_item.added", obj{"output_index": i, "item": start})
				text := object(rows(item["summary"])[0])["text"]
				send("response.reasoning_summary_part.added", obj{"item_id": item["id"], "output_index": i, "summary_index": 0, "part": obj{"type": "summary_text", "text": ""}})
				send("response.reasoning_summary_text.delta", obj{"item_id": item["id"], "output_index": i, "summary_index": 0, "delta": text})
			default:
				item["call_id"] = fmt.Sprintf("call_%d_%d", number, i)
			}
			send("response.output_item.done", obj{"output_index": i, "item": item})
		}
		send("response.completed", obj{"response": obj{"id": id, "usage": obj{"input_tokens": 1200, "input_tokens_details": obj{"cached_tokens": 1000},
			"output_tokens": 80, "output_tokens_details": obj{"reasoning_tokens": 30}, "total_tokens": 1280}}})
	}))
	t.Cleanup(srv.Close)
	m.url = srv.URL
	return m
}

func codexSays(text string) obj {
	return obj{"type": "message", "role": "assistant", "content": []any{obj{"type": "output_text", "text": text, "annotations": []any{}}}}
}

func codexThinks(text string) obj {
	return obj{"type": "reasoning", "summary": []any{obj{"type": "summary_text", "text": text}}, "encrypted_content": "gAAAA"}
}

func codexCalls(name string, args obj) obj {
	raw, _ := json.Marshal(args)
	return obj{"type": "function_call", "name": name, "arguments": string(raw)}
}

func codexIn(namespace string, call obj) obj {
	call["namespace"] = namespace
	return call
}

func codexPatches(patch string) obj {
	return obj{"type": "custom_tool_call", "name": "apply_patch", "input": patch}
}

func (m *codexFixture) requests() []obj {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.bodies)
}

// realCodex is one Codex with a scratch profile, which outlives restarts.
type realCodex struct {
	t          *testing.T
	state      *State
	home, work string
	config     Config
	p          *Provider // for the Workspace
	stop       func()
	stream     chan obj
	events     []obj
}

func startRealCodex(t *testing.T, model *codexFixture, settings string) *realCodex {
	t.Helper()
	bin := os.Getenv("EZ_CODE_TEST_CODEX")
	if bin == "" {
		t.Skip("EZ_CODE_TEST_CODEX does not name an official codex")
	}
	dir := t.TempDir()
	c := &realCodex{t: t, home: filepath.Join(dir, "codex"), work: filepath.Join(dir, "work")}
	makeDirs(t, c.home, c.work, filepath.Join(dir, "home"))
	if model != nil {
		settings += fmt.Sprintf("\nmodel_provider = \"fixture\"\n[model_providers.fixture]\nname = \"fixture\"\nbase_url = \"%s/v1\"\nwire_api = \"responses\"\nstream_max_retries = 2\nrequest_max_retries = 0\n", model.url)
	}
	makeGitFile(t, c.home, "config.toml", settings)
	makeGitFile(t, c.work, "README.md", "a line\n")
	fixtureGit(t, c.work, "init", "-q")
	t.Setenv("HOME", filepath.Join(dir, "home"))
	t.Setenv("CODEX_HOME", "")
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
		t.Setenv(name, "http://127.0.0.1:9")
	}
	t.Setenv("NO_PROXY", "")
	c.state, _ = storeFixture(t)
	c.state.projects["p1"] = Project{ID: "p1", Name: "Work", Directory: c.work, Workspaces: []Workspace{{ID: "w1", Directory: c.work}}}
	c.config = Config{ID: "codex-real", Name: "Codex", Protocol: protocolCodex, Executable: bin, Profile: c.home, Management: "external",
		Version: codexVerified, AllowEnv: []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY"}}
	c.start()
	t.Cleanup(func() { c.stop() })
	return c
}

func (c *realCodex) start() {
	c.t.Helper()
	ctx, cancel := context.WithCancel(c.t.Context())
	p, err := startCodexProvider(ctx, c.config, c.work, c.state.surfaces, nil)
	if err != nil {
		cancel()
		c.t.Fatal(err)
	}
	choices, err := p.discoverChoices(ctx)
	if err != nil {
		cancel()
		c.t.Fatal(err)
	}
	p.catalog.Store(choices)
	c.state.mu.Lock()
	c.state.providers[p.ID] = p
	c.state.health[p.ID] = Health{Process: true, API: true}
	c.state.mu.Unlock()
	c.p = p.inWorkspace("p1", Workspace{ID: "w1", Directory: c.work})
	c.stream = make(chan obj, 4096)
	stream, connected := c.stream, make(chan struct{})
	go func() {
		_ = p.subscribe(ctx, func() { close(connected) }, func(e obj) { stream <- e }, nil)
	}()
	<-connected
	c.stop = func() {
		cancel()
		<-p.exited
	}
}

func (c *realCodex) restart() {
	c.stop()
	c.start()
}

func (c *realCodex) create(mode, model string) string {
	c.t.Helper()
	made, err := c.p.create(c.t.Context(), codexUntitled, mode, "fixture/"+model)
	if err != nil {
		c.t.Fatalf("create: %v", err)
	}
	sid := str(made["id"])
	c.state.mu.Lock()
	c.state.sessions[c.p.ID+"~"+sid] = Session{Key: c.p.ID + "~" + sid, Native: sid, Provider: c.p.ID, Project: "p1", Workspace: "w1", Status: "running"}
	c.state.mu.Unlock()
	return sid
}

func (c *realCodex) mode(sid, mode string) {
	c.t.Helper()
	if _, err := c.p.call(c.t.Context(), "POST", c.p.sessionPath(sid)+"/agent", obj{"agent": mode}); err != nil {
		c.t.Fatal(err)
	}
}

func (c *realCodex) send(sid, id, text string) {
	c.t.Helper()
	if _, err := c.p.call(c.t.Context(), "POST", c.p.sessionPath(sid)+"/prompt", obj{"text": text, "id": id}); err != nil {
		c.t.Fatalf("prompt %q: %v", text, err)
	}
}

// until collects events up to the first one that check accepts.
func (c *realCodex) until(what string, check func(typ string, data obj) bool) obj {
	c.t.Helper()
	limit := time.After(40 * time.Second)
	for {
		select {
		case e := <-c.stream:
			c.events = append(c.events, e)
			if data := object(e["data"]); check(str(e["type"]), data) {
				return data
			}
		case <-limit:
			tail := []string{}
			for _, e := range c.events[max(0, len(c.events)-12):] {
				tail = append(tail, clippedText(agentLine(e), 300))
			}
			c.t.Fatalf("no %s; last events:\n%s", what, strings.Join(tail, "\n"))
		}
	}
}

// ends waits for the end of the session's run and says how it was.
func (c *realCodex) ends(sid string) string {
	c.t.Helper()
	how := ""
	c.until("end of the run", func(typ string, data obj) bool {
		rest, ok := strings.CutPrefix(typ, "session.execution.")
		how = rest
		return ok && rest != "started" && data["sessionID"] == sid
	})
	return how
}

func (c *realCodex) run(sid, id, text string) {
	c.t.Helper()
	c.send(sid, id, text)
	if how := c.ends(sid); how != "succeeded" {
		c.t.Fatalf("%q ended %s: %v", text, how, c.events[len(c.events)-1])
	}
}

func (c *realCodex) messages(sid string) []obj {
	c.t.Helper()
	res, err := c.p.call(c.t.Context(), "GET", c.p.sessionPath(sid)+"/message", nil)
	if err != nil {
		c.t.Fatal(err)
	}
	out := []obj{}
	for _, v := range rows(c.p.unwrap(res)) {
		out = append(out, object(v))
	}
	return out
}

func (c *realCodex) settings() string {
	c.t.Helper()
	raw, err := os.ReadFile(filepath.Join(c.home, "config.toml"))
	if err != nil {
		c.t.Fatal(err)
	}
	return string(raw)
}

// The shape of a conversation: what each message is and holds, with its ID.
func codexOutline(messages []obj) string {
	var out strings.Builder
	for _, m := range messages {
		fmt.Fprintf(&out, "%s %s", m["type"], m["id"])
		for _, v := range rows(m["content"]) {
			part := object(v)
			fmt.Fprintf(&out, " [%s %s %s]", part["type"], cmp.Or(str(part["name"]), clippedText(str(part["text"]), 40)), object(part["state"])["status"])
		}
		out.WriteString("\n")
	}
	return out.String()
}

const codexPatch = "*** Begin Patch\n*** Update File: README.md\n@@\n-a line\n+a better line\n*** Add File: src/new.txt\n+hello\n*** End Patch"

func TestRealCodexReportsItsWork(t *testing.T) {
	plan := func(first, second string) obj {
		return codexCalls("update_plan", obj{"plan": []obj{{"step": "Read the files", "status": first}, {"step": "Change them", "status": second}}})
	}
	model := newCodexFixture(t, func(_ string, step int) []obj {
		switch step {
		case 0:
			return []obj{codexThinks("I will list the files first."), codexSays("I will look at the files."), plan("in_progress", "pending"),
				codexCalls("exec_command", obj{"cmd": "echo hi; cat README.md"})}
		case 2:
			return []obj{codexThinks("Now the change."), codexPatches(codexPatch), plan("completed", "in_progress"), codexCalls("exec_command", obj{"cmd": "exit 3"})}
		}
		return []obj{codexSays("Done.")}
	})
	c := startRealCodex(t, model, "model = \"gpt-5.5\"\nsandbox_mode = \"workspace-write\"\n")
	before := c.settings()
	sid := c.create(codexWorkspace, "gpt-5.5")
	c.run(sid, "msg_first", "RUN work")
	c.p.workspace = c.work
	checkLiveMessages(t, c.p, c.work, sid, c.events)

	var plans []string
	for _, e := range eventsOf(c.events, "session.plan.updated") {
		for _, v := range rows(e["entries"]) {
			plans = append(plans, str(object(v)["status"]))
		}
	}
	if got := strings.Join(plans, ","); got != "in_progress,pending,completed,in_progress" {
		t.Errorf("plans = %s", got)
	}
	live := c.messages(sid)
	outline := codexOutline(live)
	for _, want := range []string{"user msg_first", "[reasoning I will list", "[tool shell completed]", "[tool apply_patch completed]", "[text Done."} {
		if !strings.Contains(outline, want) {
			t.Errorf("the conversation has no %q:\n%s", want, outline)
		}
	}
	if got, want := workOf(live, c.work), "shell: exit 0\napply_patch: change README.md +1 -1, add src/new.txt +1 -0\nshell: exit 3"; got != want {
		t.Errorf("the calls did\n%s\nwant\n%s", got, want)
	}
	if tokens := object(live[len(live)-1]["tokens"]); tokens["output"] == nil || object(tokens["cache"])["read"] != float64(1000) {
		t.Errorf("tokens = %v", tokens)
	}
	if raw, err := os.ReadFile(filepath.Join(c.work, "src/new.txt")); err != nil || string(raw) != "hello\n" {
		t.Errorf("the change was not made: %q, %v", raw, err)
	}

	c.restart()
	if again := codexOutline(c.messages(sid)); again != outline {
		t.Errorf("after a restart:\n%s\nbefore:\n%s", again, outline)
	}
	list, err := c.p.list(t.Context())
	if err != nil || len(list) != 1 || object(list[0])["title"] != "RUN work" || object(list[0])["agent"] != codexWorkspace {
		t.Errorf("list = %v, %v", list, err)
	}
	if after := c.settings(); after != before {
		t.Errorf("the user's config.toml changed:\n%s", after)
	}
}

// A mode holds for its turns only: the user's own settings come back, also
// when ez-code was restarted in between.
func TestRealCodexModesLeaveTheUsersSettings(t *testing.T) {
	model := newCodexFixture(t, func(user string, step int) []obj {
		if step == 0 && strings.HasPrefix(user, "RUN touch") {
			return []obj{codexCalls("exec_command", obj{"cmd": "touch " + strings.Fields(user)[2]})}
		}
		return []obj{codexSays("Over.")}
	})
	c := startRealCodex(t, model, "model = \"gpt-5.5\"\nsandbox_mode = \"workspace-write\"\napproval_policy = \"never\"\n")
	sid := c.create(codexDefault, "gpt-5.5")
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(c.work, name))
		return err == nil
	}
	for i, step := range []struct {
		mode    string
		restart bool
		writes  bool
	}{
		{codexDefault, false, true}, {codexReadOnly, false, false}, {codexDefault, false, true},
		{codexReadOnly, false, false}, {codexDefault, true, true}, {codexPlan, false, true}, {codexDefault, false, true},
	} {
		if step.restart {
			c.restart()
		}
		c.mode(sid, step.mode)
		name := fmt.Sprintf("file%d", i)
		c.run(sid, "msg_"+name, "RUN touch "+name)
		if exists(name) != step.writes {
			t.Fatalf("step %d in mode %s: file made = %v\n%s", i, step.mode, !step.writes, agentLine(c.messages(sid)[len(c.messages(sid))-1]))
		}
		seen := model.requests()
		if plan := strings.Contains(agentLine(seen[len(seen)-1]), "# Plan Mode"); step.mode == codexPlan && !plan {
			t.Errorf("step %d: the model was not told about the plan mode", i)
		}
	}
	if notices := eventsOf(c.events, "session.notice"); len(notices) > 0 {
		t.Errorf("notices = %v", notices)
	}
	if got := c.settings(); strings.Contains(got, "trust_level") {
		t.Errorf("config.toml = %s", got)
	}
}

// elsewhere does what the user would in another program: one turn of the thread
// with other settings.
func (c *realCodex) elsewhere(sid string, settings obj) {
	c.t.Helper()
	cmd := exec.Command(c.config.Executable, "app-server")
	cmd.Dir, cmd.Env = c.work, append(os.Environ(), "CODEX_HOME="+c.home, "NO_PROXY=127.0.0.1")
	in, err := cmd.StdinPipe()
	if err != nil {
		c.t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		c.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		c.t.Fatal(err)
	}
	defer func() { in.Close(); _ = cmd.Wait() }()
	late := time.AfterFunc(30*time.Second, func() { _ = cmd.Process.Kill() })
	defer late.Stop()
	turn := obj{"threadId": sid, "input": []obj{{"type": "text", "text": "RUN elsewhere"}}}
	maps.Copy(turn, settings)
	for i, m := range []obj{{"method": "initialize", "params": obj{"clientInfo": obj{"name": "other", "title": "Other", "version": "1"}, "capabilities": obj{"experimentalApi": true}}},
		{"method": "thread/resume", "params": obj{"threadId": sid}}, {"method": "turn/start", "params": turn}} {
		m["id"] = i
		fmt.Fprint(in, agentLine(m)+"\n")
	}
	for lines := json.NewDecoder(out); ; {
		var m obj
		if err := lines.Decode(&m); err != nil || m["error"] != nil {
			c.t.Fatalf("the other Codex: %v, %v", m, err)
		}
		if m["method"] == "turn/completed" {
			return
		}
	}
}

// Rights the user takes away in another program stay away, whatever ez-code had
// sent before.
func TestRealCodexKeepsWhatWasChangedElsewhere(t *testing.T) {
	model := newCodexFixture(t, func(user string, step int) []obj {
		if step == 0 && strings.HasPrefix(user, "RUN touch") {
			return []obj{codexCalls("exec_command", obj{"cmd": "touch " + strings.Fields(user)[2]})}
		}
		return []obj{codexSays("Over.")}
	})
	c := startRealCodex(t, model, "model = \"gpt-5.5\"\nsandbox_mode = \"danger-full-access\"\napproval_policy = \"on-request\"\n")
	tight := obj{"sandboxPolicy": obj{"type": "readOnly"}, "approvalPolicy": "never"}
	for i, test := range []struct {
		mode, variant string
		elsewhere     obj
	}{{codexDefault, "high", tight}, {codexWorkspace, "", tight}, {codexReadOnly, "", obj{"approvalPolicy": "never"}}} {
		sid := c.create(test.mode, "gpt-5.5")
		choose := func(variant string) {
			t.Helper()
			if _, err := c.p.call(t.Context(), "POST", c.p.sessionPath(sid)+"/model", obj{"model": obj{"providerID": "fixture", "id": "gpt-5.5", "variant": variant}}); err != nil {
				t.Fatal(err)
			}
		}
		choose(test.variant)
		name := fmt.Sprint("own", i)
		c.run(sid, "msg_"+name, "RUN touch "+name)
		if _, err := os.Stat(filepath.Join(c.work, name)); (err == nil) == (test.mode == codexReadOnly) {
			t.Errorf("%v: %v", test, err)
		}
		c.stop()
		c.elsewhere(sid, test.elsewhere)
		c.start()
		c.mode(sid, codexDefault)
		choose("")
		name = fmt.Sprint("not", i)
		c.run(sid, "msg_"+name, "RUN touch "+name)
		if _, err := os.Stat(filepath.Join(c.work, name)); err == nil {
			t.Errorf("%v: ez-code gave back a right the user had taken away", test)
		}
	}
}

// Codex can let a model decide on approvals. In the modes of ez-code the user
// does, for helpers too, and in no other.
func TestRealCodexAsksTheUserInItsModes(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "asked")
	escalated := codexCalls("exec_command", obj{"cmd": "touch " + outside, "sandbox_permissions": "require_escalated", "justification": "Write outside?"})
	model := newCodexFixture(t, func(user string, step int) []obj {
		switch {
		case user == "RUN outside" && step == 0, user == "RUN child" && step == 0:
			return []obj{escalated}
		case user == "RUN spawn" && step == 0:
			return []obj{codexIn("collaboration", codexCalls("spawn_agent", obj{"message": "RUN child", "agent_type": "default", "task_name": "one"}))}
		case user == "RUN spawn" && step == 1:
			return []obj{codexIn("collaboration", codexCalls("wait_agent", obj{"timeout_ms": 20000}))}
		}
		return []obj{codexSays("Over.")}
	})
	c := startRealCodex(t, model, "model = \"gpt-6.2-sol\"\nsandbox_mode = \"workspace-write\"\napprovals_reviewer = \"auto_review\"\n")
	sid := c.create(codexDefault, "gpt-6.2-sol")
	for i, test := range []struct{ mode, text string }{{codexReadOnly, "RUN outside"}, {codexWorkspace, "RUN outside"}, {codexPlan, "RUN outside"}, {codexReadOnly, "RUN spawn"}, {codexDefault, "RUN outside"}} {
		c.mode(sid, test.mode)
		from := len(c.events)
		c.send(sid, fmt.Sprint("msg_", i), test.text)
		if test.mode != codexDefault {
			c.until("question in "+test.mode, func(typ string, _ obj) bool { return typ == "permission.asked" })
			open, err := c.p.attentionRequests(t.Context())
			if err != nil || len(open) != 1 {
				t.Fatalf("%v: %v, %v", test, open, err)
			}
			if err := c.p.replyAttention(t.Context(), open[0], AttentionReply{Action: "reject"}); err != nil {
				t.Fatal(err)
			}
		}
		if how := c.ends(sid); how != "succeeded" {
			t.Errorf("%v ended %s", test, how)
		}
		if asked := len(eventsOf(c.events[from:], "permission.asked")); asked != map[bool]int{true: 0, false: 1}[test.mode == codexDefault] {
			t.Errorf("%v: %d questions", test, asked)
		}
		if _, err := os.Stat(outside); err == nil {
			t.Fatalf("%v: the command ran", test)
		}
	}
}

func TestRealCodexAsksAndTakesTheAnswer(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "asked")
	model := newCodexFixture(t, func(user string, step int) []obj {
		if step > 0 {
			return []obj{codexSays("Over.")}
		}
		if user == "RUN question" {
			return []obj{codexCalls("request_user_input", obj{"questions": []obj{{"id": "color", "header": "Color", "question": "Which color?",
				"options": []obj{{"label": "Red", "description": "Warm"}, {"label": "Blue", "description": "Cold"}}}}})}
		}
		if user == "RUN change" {
			return []obj{codexPatches("*** Begin Patch\n*** Update File: old.txt\n*** Move to: new.txt\n@@\n-one\n+two\n*** Add File: more.txt\n+more\n*** End Patch")}
		}
		return []obj{codexCalls("exec_command", obj{"cmd": "touch " + outside, "sandbox_permissions": "require_escalated", "justification": "Write outside?"})}
	})
	c := startRealCodex(t, model, "model = \"gpt-5.5\"\n")
	sid := c.create(codexWorkspace, "gpt-5.5")
	asked := func(event string) AttentionRequest {
		t.Helper()
		c.until(event, func(typ string, _ obj) bool { return typ == event })
		requests, err := c.p.attentionRequests(t.Context())
		if err != nil || len(requests) != 1 {
			t.Fatalf("requests = %v, %v", requests, err)
		}
		return requests[0]
	}
	reply := func(r AttentionRequest, answer AttentionReply) {
		t.Helper()
		if err := c.p.replyAttention(t.Context(), r, answer); err != nil {
			t.Fatal(err)
		}
	}
	c.send(sid, "msg_refuse", "RUN outside")
	request := asked("permission.asked")
	if request.Title == "" || !strings.Contains(strings.Join(request.Resources, "\n"), "touch ") || request.Message == "" {
		t.Errorf("request = %+v", request)
	}
	reply(request, AttentionReply{Action: "reject"})
	if how := c.ends(sid); how != "succeeded" {
		t.Errorf("a refusal ended the run: %s", how)
	}
	if _, err := os.Stat(outside); err == nil {
		t.Fatal("a refused command ran")
	}

	// Stopping the run takes the request back.
	c.send(sid, "msg_stop", "RUN outside")
	asked("permission.asked")
	if _, err := c.p.call(t.Context(), "POST", c.p.sessionPath(sid)+"/interrupt", nil); err != nil {
		t.Fatal(err)
	}
	if how := c.ends(sid); how != "interrupted" {
		t.Errorf("stopped run: %s", how)
	}
	eventually(t, "the request is still open", func() bool {
		requests, err := c.p.attentionRequests(t.Context())
		return err == nil && len(requests) == 0
	})

	c.send(sid, "msg_allow", "RUN outside")
	reply(asked("permission.asked"), AttentionReply{Action: "once"})
	if how := c.ends(sid); how != "succeeded" {
		t.Errorf("allowed run: %s", how)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Error("an allowed command did not run")
	}

	// The request for a change names no file. The card does.
	if err := os.WriteFile(filepath.Join(c.work, "old.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.mode(sid, codexReadOnly)
	c.send(sid, "msg_change", "RUN change")
	change := asked("permission.asked")
	files := slices.Sorted(slices.Values(change.Resources))
	if want := []string{"수정: " + filepath.Join(c.work, "old.txt"), "이동 대상: " + filepath.Join(c.work, "new.txt"), "추가: " + filepath.Join(c.work, "more.txt")}; len(files) < 3 || !slices.Equal(files[len(files)-3:], want) {
		t.Errorf("files = %q", change.Resources)
	}
	reply(change, AttentionReply{Action: "once"})
	c.ends(sid)
	if raw, err := os.ReadFile(filepath.Join(c.work, "new.txt")); string(raw) != "two\n" {
		t.Errorf("the allowed change: %q, %v", raw, err)
	}

	// Codex calls it the same when the files are there already.
	for _, name := range []string{"old.txt", "new.txt", "more.txt"} {
		if err := os.WriteFile(filepath.Join(c.work, name), []byte("one\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c.send(sid, "msg_overwrite", "RUN change")
	change = asked("permission.asked")
	for _, want := range []string{"이동 대상, 덮어쓰기 (이미 있는 파일): " + filepath.Join(c.work, "new.txt"), "덮어쓰기 (이미 있는 파일): " + filepath.Join(c.work, "more.txt")} {
		if !slices.Contains(change.Resources, want) {
			t.Errorf("no %q in %q", want, change.Resources)
		}
	}
	reply(change, AttentionReply{Action: "reject"})
	c.ends(sid)

	c.mode(sid, codexPlan)
	c.send(sid, "msg_question", "RUN question")
	question := asked("form.created")
	if len(question.Fields) != 1 || question.Fields[0]["title"] != "Color" {
		t.Fatalf("question = %+v", question)
	}
	reply(question, AttentionReply{Action: "answer", Answers: obj{"color": "Blue"}})
	c.ends(sid)
	seen := model.requests()
	if last := agentLine(seen[len(seen)-1]); !strings.Contains(last, `Blue`) || strings.Contains(last, "aborted") && !strings.Contains(last, "color") {
		t.Errorf("the model did not get the answer: %s", last[max(0, len(last)-600):])
	}
	if strings.Contains(c.settings(), "prefix_rule") {
		t.Error("an approval was written to the profile")
	}
}

// Every session has its own key for ez-code's tools.
func TestRealCodexBindsToolsToTheirSession(t *testing.T) {
	document := obj{"kind": "review", "title": "Summary", "fallback": "ok", "sections": []obj{{"title": "S", "text": "body"}}}
	model := newCodexFixture(t, func(user string, step int) []obj {
		if step == 0 {
			args := obj{"document": document}
			if named := strings.Fields(user)[2:]; len(named) > 0 {
				args["session_id"] = named[0]
			}
			return []obj{codexIn("mcp__ez_code_surface", codexCalls("ez_surface", args))}
		}
		return []obj{codexSays("Over.")}
	})
	c := startRealCodex(t, model, "model = \"gpt-5.5\"\n")
	one, other := c.create(codexDefault, "gpt-5.5"), c.create(codexDefault, "gpt-5.5")
	last := func(sid string) string {
		for _, m := range slices.Backward(c.messages(sid)) {
			for _, v := range rows(m["content"]) {
				if part := object(v); part["type"] == "tool" {
					return agentLine(part)
				}
			}
		}
		return ""
	}
	c.run(one, "msg_own", "RUN surface")
	if got := last(one); !strings.Contains(got, `"completed"`) {
		t.Errorf("own session: %s", got)
	}
	c.run(other, "msg_foreign", "RUN surface "+one)
	if got := last(other); !strings.Contains(got, "cross-session") {
		t.Errorf("other session: %s", got)
	}
}

func TestRealCodexSteersStopsAndCompacts(t *testing.T) {
	model := newCodexFixture(t, func(user string, step int) []obj {
		switch {
		case user == "RUN sleep" && step == 0:
			return []obj{codexSays("Starting."), codexCalls("exec_command", obj{"cmd": "echo begin; sleep 4; echo end", "yield_time_ms": 30000})}
		case user == "RUN slow" && step == 0:
			return []obj{codexSays("First part."), {"wait": 1500 * time.Millisecond}, codexSays("Second part.")}
		}
		return []obj{codexSays("Answer to " + user)}
	})
	c := startRealCodex(t, model, "model = \"gpt-5.5\"\nsandbox_mode = \"workspace-write\"\n")
	sid := c.create(codexDefault, "gpt-5.5")

	c.send(sid, "msg_slow", "RUN slow")
	c.until("first text", func(typ string, _ obj) bool { return typ == "session.text.delta" })
	c.send(sid, "msg_more", "RUN more")
	if how := c.ends(sid); how != "succeeded" {
		t.Fatalf("steered run: %s", how)
	}
	if n := len(eventsOf(c.events, "session.execution.started")); n != 1 {
		t.Errorf("a message to the running turn started %d runs", n)
	}
	if got := codexOutline(c.messages(sid)); !strings.Contains(got, "user msg_more") || !strings.Contains(got, "Answer to RUN more") {
		t.Errorf("after steering:\n%s", got)
	}

	c.send(sid, "msg_sleep", "RUN sleep")
	c.until("the command", func(typ string, data obj) bool { return typ == "session.tool.called" })
	if _, err := c.p.call(t.Context(), "POST", c.p.sessionPath(sid)+"/interrupt", nil); err != nil {
		t.Fatal(err)
	}
	if how := c.ends(sid); how != "interrupted" {
		t.Fatalf("stopped run: %s", how)
	}
	c.run(sid, "msg_next", "RUN next")
	got := codexOutline(c.messages(sid))
	at := func(text string) int { return strings.Index(got, text) }
	if at("[tool shell error]") < at("user msg_sleep") || at("[tool shell error]") > at("user msg_next") {
		t.Errorf("the stopped command is not in its own turn:\n%s", got)
	}

	if _, err := c.p.call(t.Context(), "POST", c.p.sessionPath(sid)+"/compact", nil); err != nil {
		// The stopped command can still be running.
		eventually(t, "compaction: "+err.Error(), func() bool {
			_, err := c.p.call(t.Context(), "POST", c.p.sessionPath(sid)+"/compact", nil)
			return err == nil
		})
	}
	c.until("compaction", func(typ string, _ obj) bool { return typ == "session.compaction.ended" })
	c.ends(sid)
	before := codexOutline(c.messages(sid))
	c.restart()
	if after := codexOutline(c.messages(sid)); after != before {
		t.Errorf("after a restart:\n%s\nbefore:\n%s", after, before)
	}
}

func (c *realCodex) interrupt(sid string) {
	c.t.Helper()
	if _, err := c.p.call(c.t.Context(), "POST", c.p.sessionPath(sid)+"/interrupt", nil); err != nil {
		c.t.Fatal(err)
	}
}

// A stop ends the helpers with the run they work for, and none of them goes on
// with its next step.
func TestRealCodexStopsItsHelpers(t *testing.T) {
	spawn := func(name string) obj {
		return codexIn("collaboration", codexCalls("spawn_agent", obj{"message": "RUN child", "agent_type": "default", "task_name": name}))
	}
	model := newCodexFixture(t, func(user string, step int) []obj {
		switch {
		case user == "RUN child" && step < 2:
			return []obj{codexCalls("exec_command", obj{"cmd": []string{"sleep 2", "touch second"}[step], "yield_time_ms": 30000})}
		case user == "RUN spawn" && step == 0:
			return []obj{spawn("one"), spawn("two")}
		case user == "RUN spawn":
			return []obj{codexIn("collaboration", codexCalls("wait_agent", obj{"timeout_ms": 20000}))}
		}
		return []obj{codexSays("Over.")}
	})
	c := startRealCodex(t, model, "model = \"gpt-6.2-sol\"\n")
	sid := c.create(codexWorkspace, "gpt-6.2-sol")
	c.send(sid, "msg_spawn", "RUN spawn")
	working := map[any]bool{}
	c.until("work of both helpers", func(typ string, data obj) bool {
		if typ == "session.tool.called" && data["name"] == "shell" {
			working[data["sessionID"]] = true
		}
		return len(working) == 2
	})
	c.interrupt(sid)
	ended := map[any]bool{}
	c.until("the end of all three", func(typ string, data obj) bool {
		if typ == "session.execution.interrupted" {
			ended[data["sessionID"]] = true
		}
		return len(ended) == 3
	})
	asked := len(model.requests())
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(c.work, "second")); err == nil || len(model.requests()) != asked {
		t.Errorf("a helper went on: %v, %d more requests", err, len(model.requests())-asked)
	}
	c.run(sid, "msg_after", "RUN after")
	// Nothing is left that would keep the session from being changed.
	if _, err := c.p.call(t.Context(), "DELETE", c.p.sessionPath(sid), nil); err != nil {
		t.Error(err)
	}
}

// Codex does not say that a change has ended whose approval a stop took back.
func TestRealCodexIsFreeAfterAStop(t *testing.T) {
	model := newCodexFixture(t, func(user string, step int) []obj {
		if step == 0 && user == "RUN change" {
			return []obj{codexPatches(codexPatch)}
		}
		return []obj{codexSays("Over.")}
	})
	c := startRealCodex(t, model, "model = \"gpt-5.5\"\n")
	sid := c.create(codexReadOnly, "gpt-5.5")
	c.send(sid, "msg_change", "RUN change")
	c.until("question", func(typ string, _ obj) bool { return typ == "permission.asked" })
	c.interrupt(sid)
	if how := c.ends(sid); how != "interrupted" {
		t.Errorf("stopped run: %s", how)
	}
	if got := codexOutline(c.messages(sid)); !strings.Contains(got, "[tool apply_patch error]") {
		t.Errorf("the change is shown as\n%s", got)
	}
	if _, err := c.p.call(t.Context(), "DELETE", c.p.sessionPath(sid), nil); err != nil {
		t.Error(err)
	}
}

// Reading the conversation of a helper at work shows what it does now.
func TestRealCodexShowsAHelperAtWork(t *testing.T) {
	model := newCodexFixture(t, func(user string, step int) []obj {
		switch {
		case user == "RUN child" && step == 0:
			return []obj{codexSays("I will wait."), codexCalls("exec_command", obj{"cmd": "echo here; sleep 3", "yield_time_ms": 30000})}
		case user == "RUN spawn" && step == 0:
			return []obj{codexIn("collaboration", codexCalls("spawn_agent", obj{"message": "RUN child", "agent_type": "default", "task_name": "one"}))}
		case user == "RUN spawn" && step == 1:
			return []obj{codexIn("collaboration", codexCalls("wait_agent", obj{"timeout_ms": 20000}))}
		}
		return []obj{codexSays("Over.")}
	})
	c := startRealCodex(t, model, "model = \"gpt-6.2-sol\"\n")
	sid := c.create(codexWorkspace, "gpt-6.2-sol")
	c.send(sid, "msg_spawn", "RUN spawn")
	child := str(c.until("the helper's command", func(typ string, data obj) bool { return typ == "session.tool.called" && data["name"] == "shell" })["sessionID"])
	for _, id := range []string{child, sid, child} {
		c.messages(id)
	}
	if got := codexOutline(c.messages(child)); !strings.Contains(got, "[text I will wait. ") || !strings.Contains(got, "[tool shell running]") {
		t.Errorf("the helper at work:\n%s", got)
	}
	c.ends(sid)
	calls := 0
	for _, e := range eventsOf(c.events, "session.tool.called") {
		if e["sessionID"] == child {
			calls++
		}
	}
	if got := codexOutline(c.messages(child)); calls != 1 || strings.Count(got, "[tool shell completed]") != 1 || !strings.Contains(got, "[text Over. ") {
		t.Errorf("%d calls, afterwards:\n%s", calls, got)
	}
}

// Lists come from Codex's index. One that lacks conversations is completed.
func TestRealCodexFindsWhatItsIndexMisses(t *testing.T) {
	model := newCodexFixture(t, func(user string, _ int) []obj { return []obj{codexSays("Answer to " + user)} })
	c := startRealCodex(t, model, "model = \"gpt-5.5\"\n")
	index := func() []string {
		found, _ := filepath.Glob(filepath.Join(c.home, "*.sqlite*"))
		return found
	}
	c.stop()
	empty := map[string][]byte{}
	for _, path := range index() {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		empty[path] = raw
	}
	c.start()
	sid := c.create(codexDefault, "gpt-5.5")
	c.run(sid, "msg_one", "RUN one")
	c.stop()
	listed := func(want int) {
		t.Helper()
		if list, err := c.p.list(t.Context()); err != nil || len(list) != want {
			t.Errorf("%d sessions, %v; want %d", len(list), err, want)
		}
	}

	// A file another program put there: only reading all of them shows it.
	files, _ := filepath.Glob(filepath.Join(c.home, "sessions/*/*/*/*"+sid+".jsonl"))
	if len(files) != 1 {
		t.Fatalf("files = %v", files)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	other := sid[:len(sid)-4] + "0000"
	if err := os.WriteFile(strings.Replace(files[0], sid, other, 1), []byte(strings.ReplaceAll(string(raw), sid, other)), 0o600); err != nil {
		t.Fatal(err)
	}
	c.start()
	eventually(t, "the other conversation is not found", func() bool {
		list, err := c.p.list(t.Context())
		return err == nil && len(list) == 2
	})
	c.stop()

	// An index without anything: the first list does not take it at its word.
	for _, path := range index() {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	for path, raw := range empty {
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c.start()
	listed(2)
}

// sandboxLeft lists what the sandbox of a command puts into a folder and only
// removes when the command has ended in time.
func (c *realCodex) sandboxLeft() (left []string) {
	for _, name := range []string{".agents", ".aws", ".codex"} {
		if _, err := os.Stat(filepath.Join(c.work, name)); err == nil {
			left = append(left, name)
		}
	}
	return left
}

// The model can leave a command running, as a server for its next steps.
func TestRealCodexKeepsACommandInTheBackground(t *testing.T) {
	// Codex does not report what a command prints at once.
	const server = "while sleep 0.2; do echo up | tee -a alive; done"
	model := newCodexFixture(t, func(user string, step int) []obj {
		if user == "RUN server" && step == 0 {
			return []obj{codexCalls("exec_command", obj{"cmd": server, "yield_time_ms": 500})}
		}
		return []obj{codexSays("Over.")}
	})
	c := startRealCodex(t, model, "model = \"gpt-5.5\"\n")
	sid := c.create(codexWorkspace, "gpt-5.5")
	c.run(sid, "msg_server", "RUN server")
	c.run(sid, "msg_next", "RUN next")
	command := func() obj {
		t.Helper()
		for _, m := range c.messages(sid) {
			for _, v := range rows(m["content"]) {
				if part := object(v); part["name"] == "shell" {
					return object(part["state"])
				}
			}
		}
		t.Fatal("no command")
		return nil
	}
	if state := command(); state["status"] != "running" || !strings.Contains(str(object(state["metadata"])["intent"]), "백그라운드") {
		t.Errorf("the command left running: %v", state)
	}
	eventually(t, "what it prints is not shown", func() bool { return strings.Contains(str(command()["output"]), "up") })
	shells, err := c.p.runningShells(t.Context())
	if err != nil || len(shells) != 1 || shellSession(shells[0]) != sid || shells[0]["command"] != server {
		t.Errorf("running commands = %v, %v", shells, err)
	}
	for _, change := range [][2]string{{"POST", "/compact"}, {"POST", "/fork"}, {"POST", "/archive"}, {"DELETE", ""}} {
		var err error
		if path := c.p.sessionPath(sid) + change[1]; change[1] == "/archive" {
			_, err = c.p.requestAgentAdapter(t.Context(), change[0], path, nil)
		} else {
			_, err = c.p.call(t.Context(), change[0], path, nil)
		}
		if err == nil || !strings.Contains(err.Error(), "백그라운드") || !strings.Contains(err.Error(), "sleep 0.2") {
			t.Errorf("%v: %v", change, err)
		}
	}
	c.interrupt(sid)
	if state := command(); state["status"] != "error" {
		t.Errorf("after the stop: %v", state)
	}
	if shells, err := c.p.runningShells(t.Context()); err != nil || len(shells) > 0 {
		t.Errorf("left: %v, %v", shells, err)
	}
	eventually(t, "the command goes on", func() bool {
		before, _ := os.ReadFile(filepath.Join(c.work, "alive"))
		time.Sleep(500 * time.Millisecond)
		after, _ := os.ReadFile(filepath.Join(c.work, "alive"))
		return len(before) > 0 && len(before) == len(after)
	})
	if _, err := c.p.call(t.Context(), "DELETE", c.p.sessionPath(sid), nil); err != nil {
		t.Error(err)
	}
}

// Ending the process in the middle of commands leaves nothing in the project.
func TestRealCodexLeavesTheProjectClean(t *testing.T) {
	model := newCodexFixture(t, func(user string, step int) []obj {
		switch {
		case user == "RUN server" && step == 0:
			return []obj{codexCalls("exec_command", obj{"cmd": "sleep 60", "yield_time_ms": 500})}
		case user == "RUN long" && step == 0:
			return []obj{codexCalls("exec_command", obj{"cmd": "while sleep 0.2; do echo here; done", "yield_time_ms": 30000})}
		}
		return []obj{codexSays("Over.")}
	})
	c := startRealCodex(t, model, "model = \"gpt-5.5\"\n")
	left := []string{}
	// Now and then Codex itself fails to remove the folders of a sandbox.
	for try := range 3 {
		c.run(c.create(codexWorkspace, "gpt-5.5"), fmt.Sprintf("msg_server_%d", try), "RUN server")
		long := c.create(codexWorkspace, "gpt-5.5")
		c.send(long, fmt.Sprintf("msg_long_%d", try), "RUN long")
		c.until("output", func(typ string, data obj) bool { return typ == "session.tool.progress" && data["sessionID"] == long })
		if len(c.sandboxLeft()) == 0 {
			t.Log("this Codex puts nothing into the project")
		}
		c.restart()
		if left = c.sandboxLeft(); len(left) == 0 {
			return
		}
		for _, name := range left {
			if err := os.Remove(filepath.Join(c.work, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Errorf("left in the project: %v", left)
}

func TestRealCodexManagesSessions(t *testing.T) {
	model := newCodexFixture(t, func(user string, step int) []obj {
		if step == 0 && user == "RUN fail" {
			return []obj{{"status": 500}}
		}
		return []obj{codexSays("Answer to " + user)}
	})
	c := startRealCodex(t, model, "model = \"gpt-5.5\"\n")
	call := func(method, path string, body any) obj {
		t.Helper()
		res, err := c.p.call(t.Context(), method, path, body)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return object(c.p.unwrap(res))
	}
	empty := c.create(codexDefault, "gpt-5.5")
	list := func() map[string]obj {
		t.Helper()
		found, err := c.p.list(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]obj{}
		for _, v := range found {
			out[str(object(v)["id"])] = object(v)
		}
		return out
	}
	if _, ok := list()[empty]; !ok {
		t.Error("a new session is not listed")
	}
	call("DELETE", c.p.sessionPath(empty), nil)
	if _, ok := list()[empty]; ok {
		t.Error("a deleted empty session is still listed")
	}

	// Two sessions at once.
	one, two := c.create(codexDefault, "gpt-5.5"), c.create(codexDefault, "gpt-5.5")
	c.send(one, "msg_one", "RUN one")
	c.send(two, "msg_two", "RUN two")
	ended := map[any]bool{}
	c.until("both runs", func(typ string, data obj) bool {
		if typ == "session.execution.succeeded" {
			ended[data["sessionID"]] = true
		}
		return len(ended) == 2
	})
	if got := codexOutline(c.messages(two)); strings.Contains(got, "one") || !strings.Contains(got, "Answer to RUN two") {
		t.Errorf("second session:\n%s", got)
	}

	call("PATCH", c.p.sessionPath(one), obj{"title": "이름을 바꾼 대화"})
	fork := str(call("POST", c.p.sessionPath(one)+"/fork", obj{})["id"])
	archive := func(path string) {
		t.Helper()
		res, err := c.p.requestAgentAdapter(t.Context(), "POST", c.p.sessionPath(two)+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
	}
	archive("/archive")
	c.restart()
	found := list()
	if found[one]["title"] != "이름을 바꾼 대화" || found[fork]["title"] != "이름을 바꾼 대화 (분기)" || object(call("GET", c.p.sessionPath(fork), nil)["fork"])["sessionID"] != one {
		t.Errorf("sessions = %v", found)
	}
	if object(found[two]["time"])["archived"] == nil || object(found[one]["time"])["archived"] != nil {
		t.Errorf("archived = %v", found)
	}
	if got := codexOutline(c.messages(two)); !strings.Contains(got, "Answer to RUN two") {
		t.Errorf("archived conversation:\n%s", got)
	}
	archive("/restore")
	if object(list()[two]["time"])["archived"] != nil {
		t.Error("the session is still archived")
	}
	c.run(fork, "msg_fork", "RUN fork")
	if got := codexOutline(c.messages(one)); strings.Contains(got, "RUN fork") {
		t.Errorf("the copy wrote into its source:\n%s", got)
	}
	c.send(fork, "msg_fail", "RUN fail")
	if how := c.ends(fork); how != "failed" {
		t.Errorf("a refused request ended %s", how)
	}
	call("DELETE", c.p.sessionPath(fork), nil)
	if _, ok := list()[fork]; ok {
		t.Error("a deleted session is still listed")
	}
}

// A name can be given while the session works. The turn goes on, and the name is
// still there after a restart.
func TestRealCodexTakesANameDuringItsTurn(t *testing.T) {
	model := newCodexFixture(t, func(user string, step int) []obj {
		if step == 0 {
			return []obj{codexCalls("exec_command", obj{"cmd": "sleep 2; echo rested", "yield_time_ms": 30000})}
		}
		return []obj{codexSays("Answer to " + user)}
	})
	c := startRealCodex(t, model, "model = \"gpt-5.5\"\nsandbox_mode = \"workspace-write\"\n")
	sid := c.create(codexDefault, "gpt-5.5")
	c.send(sid, "msg_work", "RUN work")
	c.until("the command", func(typ string, _ obj) bool { return typ == "session.tool.called" })
	const name = "일하는 중에 바꾼 이름"
	if _, err := c.p.call(t.Context(), "PATCH", c.p.sessionPath(sid), obj{"title": name}); err != nil {
		t.Fatal(err)
	}
	if how := c.ends(sid); how != "succeeded" {
		t.Fatalf("the renamed run: %s", how)
	}
	if got := codexOutline(c.messages(sid)); !strings.Contains(got, "[tool shell completed]") || !strings.Contains(got, "Answer to RUN work") {
		t.Errorf("the turn did not go on as it was:\n%s", got)
	}
	title := func() any {
		res, err := c.p.call(t.Context(), "GET", c.p.sessionPath(sid), nil)
		if err != nil {
			t.Fatal(err)
		}
		return object(c.p.unwrap(res))["title"]
	}
	if got := title(); got != name {
		t.Errorf("title = %v", got)
	}
	c.restart()
	if got := title(); got != name {
		t.Errorf("title after a restart = %v", got)
	}
}

func TestRealCodexShowsItsSubagents(t *testing.T) {
	model := newCodexFixture(t, func(user string, step int) []obj {
		switch {
		case user == "RUN child" && step == 0:
			return []obj{codexCalls("exec_command", obj{"cmd": "cat README.md"})}
		case user == "RUN child":
			return []obj{codexSays("The file has one line.")}
		case step == 0:
			return []obj{codexIn("collaboration", codexCalls("spawn_agent", obj{"message": "RUN child", "agent_type": "default", "task_name": "reader"}))}
		case step == 1:
			return []obj{codexIn("collaboration", codexCalls("wait_agent", obj{"timeout_ms": 20000}))}
		}
		return []obj{codexSays("The helper is done.")}
	})
	c := startRealCodex(t, model, "model = \"gpt-6.2-sol\"\n")
	sid := c.create(codexDefault, "gpt-6.2-sol")
	c.run(sid, "msg_spawn", "RUN spawn")
	var last obj
	for _, e := range eventsOf(c.events, "session.subagent.updated") {
		if e["sessionID"] == sid {
			last = object(rows(e["agents"])[0])
		}
	}
	if last["name"] != "reader" || last["status"] != "succeeded" || last["toolCount"] != float64(1) || last["note"] != "The file has one line." {
		t.Errorf("subagent = %v", last)
	}
	c.restart()
	list, err := c.p.list(t.Context())
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %v, %v", list, err)
	}
	for _, v := range list {
		if row := object(v); row["id"] != sid && (row["parentID"] != sid || row["id"] != last["id"]) {
			t.Errorf("the helper is listed as %v", row)
		}
	}
	if got := codexOutline(c.messages(str(last["id"]))); !strings.Contains(got, "[tool shell completed]") {
		t.Errorf("the helper's conversation:\n%s", got)
	}
}

// Codex reports how the account stands before it says that a run has failed at
// the limit, so the failure can say when that is over.
func TestRealCodexSaysWhenALimitIsOver(t *testing.T) {
	until := time.Now().Add(2 * time.Hour).Unix()
	model := newCodexFixture(t, func(string, int) []obj {
		return []obj{{"status": http.StatusTooManyRequests, "body": fmt.Sprintf(`{"error":{"type":"usage_limit_reached","message":"used up","plan_type":"pro","resets_at":%d}}`, until),
			"headers": obj{"x-codex-primary-used-percent": "100", "x-codex-primary-window-minutes": "300", "x-codex-primary-reset-at": strconv.FormatInt(until, 10)}}}
	})
	c := startRealCodex(t, model, "")
	sid := c.create(codexWorkspace, "gpt-5.5")
	c.send(sid, "msg_1", "RUN limited")
	if how := c.ends(sid); how != "failed" {
		t.Fatalf("the run %s", how)
	}
	failure := object(eventsOf(c.events, "session.execution.failed")[0]["error"])
	if at, _ := failure["resumeAt"].(float64); failure["type"] != "usageLimitExceeded" || int64(at) != until*1000 {
		t.Errorf("failure = %v, want the end of the limit %d", failure, until*1000)
	}
}

func TestRealCodexSaysWhenItIsSignedOut(t *testing.T) {
	c := startRealCodex(t, nil, "")
	if text := c.p.signIn.Load(); text == nil || *text != codexSignIn {
		t.Errorf("sign-in = %v", text)
	}
	if len(c.p.choices().models) == 0 {
		t.Error("no models to choose from while signed out")
	}
	if got := c.settings(); got != "" {
		t.Errorf("config.toml = %s", got)
	}
}
