package ade

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// claudeRig is the adapter as the Daemon runs it, with a Project, a Workspace
// and a scratch home. Its `claude` is the official one or a claudeStage.
type claudeRig struct {
	t          *testing.T
	state      *State
	home, work string
	config     Config
	launch     func(context.Context) (*Provider, error)
	p          *Provider // for the Workspace
	stop       func()
	stream     chan obj
	events     []obj
}

func newClaudeRig(t *testing.T, settings string) *claudeRig {
	t.Helper()
	dir := resolveExistingPath(t.TempDir())
	c := &claudeRig{t: t, home: filepath.Join(dir, "home"), work: filepath.Join(dir, "work")}
	makeDirs(t, filepath.Join(c.home, ".claude"), c.work, filepath.Join(dir, "tmp"))
	makeGitFile(t, filepath.Join(c.home, ".claude"), "settings.json", settings)
	makeGitFile(t, c.work, "README.md", "a line\n")
	fixtureGit(t, c.work, "init", "-q")
	t.Setenv("HOME", c.home)
	t.Setenv(claudeHome, "")
	c.state, _ = storeFixture(t)
	c.register(Project{ID: "p1", Name: "Work", Directory: c.work, ConfigTrustClaude: true, Workspaces: []Workspace{{ID: "w1", Directory: c.work}}})
	c.config = Config{ID: "claude", Name: "Claude Code", Protocol: protocolClaude, Executable: filepath.Join(dir, "claude"), Management: "external",
		Profile: defaultAgentProfile(protocolClaude)}
	t.Cleanup(func() {
		if c.stop != nil {
			c.stop()
		}
	})
	return c
}

func (c *claudeRig) register(projects ...Project) {
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	for _, project := range projects {
		c.state.projects[project.ID] = project
	}
	c.state.projectsChanged()
}

// start does what the Daemon does with a Provider it starts.
func (c *claudeRig) start() {
	c.t.Helper()
	ctx, cancel := context.WithCancel(c.t.Context())
	p, err := c.launch(ctx)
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
	c.state.trust.guard(p)
	p.boundary = true
	c.state.mu.Lock()
	c.state.providers[p.ID] = p
	c.state.health[p.ID] = Health{Process: true, API: true}
	c.state.controls = map[string]*providerControl{p.ID: {config: p.Config, lifecycle: "running"}}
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

func (c *claudeRig) restart() {
	c.stop()
	c.start()
}

func (c *claudeRig) create(mode, model string) string {
	c.t.Helper()
	made, err := c.p.create(c.t.Context(), claudeUntitled, mode, model)
	if err != nil {
		c.t.Fatalf("create: %v", err)
	}
	return c.row(str(made["id"])).Native
}

// row has the Daemon know a session.
func (c *claudeRig) row(sid string) Session {
	c.t.Helper()
	row := Session{Key: c.p.ID + "~" + sid, Native: sid, Provider: c.p.ID, Project: "p1", Workspace: "w1"}
	c.state.mu.Lock()
	c.state.sessions[row.Key] = row
	c.state.trust.place(row.Key, row.Workspace)
	c.state.mu.Unlock()
	if err := c.state.ensureProjectScope(c.t.Context(), c.p, row, nil); err != nil {
		c.t.Fatal(err)
	}
	return row
}

func (c *claudeRig) call(method, path string, body any) (any, error) {
	return c.p.call(c.t.Context(), method, path, body)
}

func (c *claudeRig) send(sid, id, text string) {
	c.t.Helper()
	if _, err := c.call("POST", c.p.sessionPath(sid)+"/prompt", obj{"text": text, "id": id}); err != nil {
		c.t.Fatalf("prompt %q: %v", text, err)
	}
}

// until collects events up to the first one that check accepts.
func (c *claudeRig) until(what string, check func(typ string, data obj) bool) obj {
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
			c.t.Fatalf("no %s; last events:\n%s\nlog:\n%s", what, strings.Join(tail, "\n"), c.p.logs.Text())
		}
	}
}

// soon waits for what the adapter does beside its answers.
func (c *claudeRig) soon(what string, done func() bool) {
	c.t.Helper()
	for limit := time.Now().Add(10 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(limit) {
			c.t.Fatalf("still not %s", what)
		}
	}
}

func (c *claudeRig) sees(typ string) obj {
	c.t.Helper()
	return c.until(typ, func(seen string, _ obj) bool { return seen == typ })
}

// ends waits for the end of the session's run and says how it was.
func (c *claudeRig) ends(sid string) string {
	c.t.Helper()
	how := ""
	c.until("end of the run", func(typ string, data obj) bool {
		rest, ok := strings.CutPrefix(typ, "session.execution.")
		how = rest
		return ok && rest != "started" && data["sessionID"] == sid
	})
	return how
}

func (c *claudeRig) run(sid, id, text string) {
	c.t.Helper()
	c.send(sid, id, text)
	if how := c.ends(sid); how != "succeeded" {
		c.t.Fatalf("%q ended %s: %v", text, how, c.events[len(c.events)-1])
	}
}

// turn sends a message and has the process of the chat take it up.
func (c *claudeRig) turn(stage *claudeStage, sid, text string) *claudeActor {
	c.t.Helper()
	c.send(sid, "msg_"+token()[:26], text)
	p := stage.of(sid)
	p.begins(c.t)
	return p
}

// refused is the reason a message to the chat is not sent for.
func (c *claudeRig) refused(sid string) string {
	c.t.Helper()
	_, err := c.call("POST", c.p.sessionPath(sid)+"/prompt", obj{"text": "Again", "id": "msg_" + token()[:26]})
	if err == nil || nativeStatus(err) != http.StatusBadRequest { // the Daemon would not know whether it was sent
		c.t.Fatalf("a message that cannot be sent: %v", err)
	}
	return err.Error()
}

func (c *claudeRig) fork(sid string) string {
	c.t.Helper()
	made, err := c.call("POST", c.p.sessionPath(sid)+"/fork", obj{})
	if err != nil {
		c.t.Fatal(err)
	}
	return c.row(str(object(c.p.unwrap(made))["id"])).Native
}

// listed are the chats of the Workspace.
func (c *claudeRig) listed() map[string]obj {
	c.t.Helper()
	found, err := c.p.list(c.t.Context())
	if err != nil {
		c.t.Fatal(err)
	}
	out := map[string]obj{}
	for _, v := range found {
		out[str(object(v)["id"])] = object(v)
	}
	return out
}

func (c *claudeRig) view(sid string) obj {
	c.t.Helper()
	res, err := c.call("GET", c.p.sessionPath(sid), nil)
	if err != nil {
		c.t.Fatal(err)
	}
	return object(c.p.unwrap(res))
}

func (c *claudeRig) messages(sid string) []obj {
	c.t.Helper()
	res, err := c.call("GET", c.p.sessionPath(sid)+"/message", nil)
	if err != nil {
		c.t.Fatal(err)
	}
	out := []obj{}
	for _, v := range rows(c.p.unwrap(res)) {
		out = append(out, object(v))
	}
	return out
}

// The shape of a conversation: what each message is and holds, with its ID.
func claudeOutline(messages []obj) string {
	var out strings.Builder
	for _, m := range messages {
		fmt.Fprintf(&out, "%s %s", m["type"], m["id"])
		if text := str(m["text"]); text != "" {
			out.WriteString(" " + clippedText(text, 60))
		}
		for _, v := range rows(m["content"]) {
			part := object(v)
			fmt.Fprintf(&out, " [%s %s %v]", part["type"], cmp.Or(str(part["name"]), clippedText(str(part["text"]), 40)), object(part["state"])["status"])
		}
		if m["error"] != nil {
			fmt.Fprintf(&out, " error %v", object(m["error"])["message"])
		}
		out.WriteString("\n")
	}
	return out.String()
}

// asked is the one request that is open after this event.
func (c *claudeRig) asked(event string) AttentionRequest {
	c.t.Helper()
	c.sees(event)
	requests, err := c.p.attentionRequests(c.t.Context())
	if err != nil || len(requests) != 1 {
		c.t.Fatalf("requests = %v, %v", requests, err)
	}
	c.state.classifyAttention(c.t.Context(), c.p, requests, nil)
	return requests[0]
}

func (c *claudeRig) reply(r AttentionRequest, answer AttentionReply) {
	c.t.Helper()
	if err := c.p.replyAttention(c.t.Context(), r, answer); err != nil {
		c.t.Fatal(err)
	}
}

// writes adds lines to the transcript of a chat, as Claude Code does.
func (c *claudeRig) writes(sid string, lines ...string) {
	c.t.Helper()
	name, _ := claudeProjectName(c.work)
	folder := filepath.Join(c.config.Profile, "projects", name)
	makeDirs(c.t, folder)
	f, err := os.OpenFile(filepath.Join(folder, sid+".jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = f.WriteString(strings.Join(lines, "\n") + "\n")
		f.Close()
	}
	if err != nil {
		c.t.Fatal(err)
	}
}

// claudeEntries are lines of a transcript, each below the one before it.
func claudeEntries(dir string, entries ...obj) (lines []string) {
	parent := any(nil)
	for _, e := range entries {
		line := obj{"uuid": claudeNewID(), "parentUuid": parent, "isSidechain": false, "cwd": dir, "timestamp": time.Now().UTC().Format("2006-01-02T15:04:05.000Z")}
		maps.Copy(line, e)
		lines, parent = append(lines, agentLine(line)), line["uuid"]
	}
	return lines
}

// saves puts a turn in the transcript, with the IDs the process told.
func (c *claudeRig) saves(sid string, p *claudeActor, text string, said ...obj) {
	c.t.Helper()
	first := claudeSaid(text)
	first["uuid"] = p.taken
	c.writes(sid, claudeEntries(c.work, append([]obj{first}, said...)...)...)
}

func claudeSaid(text string) obj {
	return obj{"type": "user", "message": obj{"role": "user", "content": text}}
}

func (c *claudeRig) exists(name string) bool {
	_, err := os.Stat(filepath.Join(c.work, name))
	return err == nil
}

func (c *claudeRig) mode(sid, mode string) {
	c.t.Helper()
	if _, err := c.call("POST", c.p.sessionPath(sid)+"/agent", obj{"agent": mode}); err != nil {
		c.t.Fatal(err)
	}
}

// claudeStage plays `claude` for an adapter: it answers the usual questions and
// leaves the rest of what a process says to the test.
type claudeStage struct {
	// control answers a request of the adapter in place of the usual answer,
	// unless it returns nil. With a channel the answer comes from there.
	control  func(p *claudeActor, request obj) any
	sessions string // what `claude agents --json` prints
	adapter  *claudeAdapter

	mu     sync.Mutex
	actors []*claudeActor
}

// claudeActor is one process.
type claudeActor struct {
	stage  *claudeStage
	args   []string
	dir    string
	stderr io.Writer
	out    *io.PipeWriter
	exited chan struct{}
	over   sync.Once
	heard  chan obj // what the adapter wrote, but for the requests that were answered
	hooked chan obj // its answers to the hook
	folder string   // where the shell stands, if not in dir
	taken  any      // the ID of the message it took up last
	mode   any      // the permission mode it is in
}

// startStagedClaude runs the adapter with a `claude` of the test's.
func startStagedClaude(t *testing.T) (*claudeRig, *claudeStage) {
	t.Helper()
	c, s := newClaudeRig(t, "{}"), &claudeStage{sessions: "[]"}
	c.launch = func(ctx context.Context) (*Provider, error) {
		a := newClaudeAdapter(ctx, c.config, t.TempDir(), newNativeLogBuffer())
		a.home, a.spawn, a.run, s.adapter = c.home, s.spawn, s.run, a
		return a.serve(c.state.surfaces)
	}
	c.start()
	return c, s
}

func (s *claudeStage) run(_ context.Context, args ...string) ([]byte, error) {
	if args[0] == "agents" {
		return []byte(s.sessions), nil
	}
	return []byte("{}"), nil // somebody is signed in
}

func (s *claudeStage) spawn(args []string, dir string, stderr io.Writer) (*gatedSubprocess, error) {
	in, out := io.Pipe()
	p := &claudeActor{stage: s, args: args, dir: dir, stderr: stderr, out: out, exited: make(chan struct{}), heard: make(chan obj, 64), hooked: make(chan obj, 1)}
	s.mu.Lock()
	s.actors = append(s.actors, p)
	s.mu.Unlock()
	return &gatedSubprocess{stdin: p, stdout: in, exited: p.exited, cancel: p.quit}, nil
}

// chats are the processes that were started for one.
func (s *claudeStage) chats() []*claudeActor {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(s.actors), func(p *claudeActor) bool { return slices.Contains(p.args, "--no-session-persistence") })
}

// of is the last process that was started for a chat.
func (s *claudeStage) of(sid string) *claudeActor {
	for _, p := range slices.Backward(s.chats()) {
		if slices.Contains(p.args, "--session-id="+sid) || slices.Contains(p.args, "--resume="+sid) && !slices.Contains(p.args, "--fork-session") {
			return p
		}
	}
	return nil
}

func (p *claudeActor) Write(line []byte) (int, error) {
	var m obj
	if err := json.Unmarshal(line, &m); err != nil {
		return 0, err
	}
	select {
	case <-p.exited:
		return 0, io.ErrClosedPipe
	default:
	}
	if m["type"] != "control_request" {
		if response := object(m["response"]); strings.HasPrefix(str(response["request_id"]), "hook ") {
			p.hooked <- response
		} else {
			p.heard <- m
		}
		return len(line), nil
	}
	var answer any
	if p.stage.control != nil {
		answer = p.stage.control(p, object(m["request"]))
	}
	if answer == nil {
		answer = claudeUsualAnswer(object(m["request"]))
	}
	if later, ok := answer.(chan any); ok {
		go func() {
			select {
			case answer := <-later:
				p.answers(m, answer)
			case <-p.exited:
			}
		}()
	} else {
		p.answers(m, answer)
	}
	return len(line), nil
}

func (p *claudeActor) answers(m obj, answer any) {
	switch request := object(m["request"]); request["subtype"] {
	case "initialize":
		p.mode = object(answer)["current_permission_mode"]
	case "set_permission_mode":
		p.mode = request["mode"]
	}
	reply := obj{"subtype": "success", "request_id": m["request_id"], "response": answer}
	if refusal, ok := answer.(string); ok {
		reply = obj{"subtype": "error", "request_id": m["request_id"], "error": refusal}
	}
	p.says(obj{"type": "control_response", "response": reply})
}

func claudeUsualAnswer(request obj) obj {
	switch request["subtype"] {
	case "initialize":
		return obj{"claude_code_version": claudeVerified, "current_permission_mode": "default", "session_state": "idle",
			"commands": []any{obj{"name": "review", "description": "Look at a change"}, obj{"name": "init", "builtin": true}}, "account": obj{"organization": "A secret name"},
			"models": []any{obj{"value": "default", "resolvedModel": "claude-opus-5-6", "displayName": "Default"},
				obj{"value": "haiku", "resolvedModel": "claude-haiku-5-5", "displayName": "Haiku", "supportedEffortLevels": []any{"low", "high"}}}}
	case "get_context_usage":
		return obj{"model": "claude-opus-5-6", "maxTokens": 200000.0}
	}
	return obj{}
}

// Close is the end of the adapter's messages, which ends the process.
func (p *claudeActor) Close() error {
	p.quit()
	return nil
}

func (p *claudeActor) quit() {
	p.over.Do(func() {
		_ = p.out.Close()
		close(p.exited)
	})
}

// says writes messages, each with an ID of its own.
func (p *claudeActor) says(messages ...obj) {
	for _, m := range messages {
		if m["uuid"] == nil {
			m["uuid"] = claudeNewID()
		}
		_, _ = p.out.Write([]byte(agentLine(m) + "\n"))
	}
}

// hears is the next message of the adapter.
func (p *claudeActor) hears(t *testing.T, typ string) obj {
	t.Helper()
	select {
	case m := <-p.heard:
		if m["type"] != typ {
			t.Fatalf("the adapter wrote %s, not a %s", agentLine(m), typ)
		}
		return m
	case <-time.After(10 * time.Second):
		t.Fatalf("the adapter wrote no %s", typ)
	}
	return nil
}

// begins takes up the message that was sent.
func (p *claudeActor) begins(t *testing.T) {
	t.Helper()
	p.taken = p.hears(t, "user")["uuid"]
	p.says(obj{"type": "system", "subtype": "session_state_changed", "state": "running"},
		obj{"type": "command_lifecycle", "command_uuid": p.taken, "state": "queued"}, obj{"type": "command_lifecycle", "command_uuid": p.taken, "state": "started"},
		obj{"type": "system", "subtype": "init", "model": "claude-haiku-5-5", "permissionMode": p.mode, "capabilities": []any{"msg_lifecycle_v1"}, "mcp_servers": []any{}})
}

// ends finishes the turn.
func (p *claudeActor) ends() {
	p.says(obj{"type": "result", "subtype": "success", "is_error": false, "terminal_reason": "completed", "total_cost_usd": 0.01},
		obj{"type": "system", "subtype": "session_state_changed", "state": "idle"})
}

// asks requests the use of a tool.
func (p *claudeActor) asks(id string, request obj) {
	if slices.Contains(claudeShells, str(request["tool_name"])) {
		p.runs("PreToolUse", request)
	}
	request["subtype"] = "can_use_tool"
	p.says(obj{"type": "control_request", "request_id": id, "request": request})
}

// runs calls the hook for a command, as Claude Code does before it asks about
// one or runs it, and when it has run.
func (p *claudeActor) runs(event string, request obj) {
	input := obj{"hook_event_name": event, "cwd": cmp.Or(p.folder, p.dir), "tool_name": request["tool_name"], "tool_input": request["input"], "tool_use_id": request["tool_use_id"]}
	if agent := request["agent_id"]; agent != nil {
		input["agent_id"] = agent
	}
	p.says(obj{"type": "control_request", "request_id": "hook " + token()[:8], "request": obj{"subtype": "hook_callback", "callback_id": claudeRuns, "input": input}})
	select {
	case response := <-p.hooked:
		// Any word about whether it may run would be one that nobody said.
		if response["subtype"] != "success" || len(object(response["response"])) != 0 {
			panic("the hook answered " + agentLine(response))
		}
	case <-p.exited:
	}
}

// gave is the end of a tool.
func (p *claudeActor) gave(call, text string) {
	p.says(obj{"type": "user", "message": obj{"role": "user", "content": []any{obj{"type": "tool_result", "tool_use_id": call, "content": text}}}})
}

func claudeAnswers(message string, parts ...obj) obj {
	content := []any{}
	for _, part := range parts {
		content = append(content, part)
	}
	return obj{"type": "assistant", "message": obj{"id": message, "type": "message", "role": "assistant", "model": "claude-haiku-5-5", "content": content}}
}

// What an approval lets happen is all on its card, a tool is known by its name
// and not by what it is given, and where a path leads is known or the request is
// refused.
func TestClaudeCardsShowAllThatAnApprovalLetsHappen(t *testing.T) {
	c, stage := startStagedClaude(t)
	other := filepath.Join(c.home, "other")
	makeDirs(t, other, filepath.Join(c.home, "plain"))
	makeGitFile(t, other, "secret.txt", "secret\n")
	for link, to := range map[string]string{"link": other, "unmade": filepath.Join(other, "new.txt"), "chain": "./sub/../unmade", "unmade-dir": "../home/other/new", "loop": "loop"} {
		if err := os.Symlink(to, filepath.Join(c.work, link)); err != nil {
			t.Fatal(err)
		}
	}
	third := filepath.Join(filepath.Dir(c.home), "third (x) [1]")
	c.register(Project{ID: "p2", Name: "Other", Directory: other, ConfigTrustClaude: true, Workspaces: []Workspace{{ID: "w2", Directory: other}}},
		Project{ID: "p3", Name: "Third", Directory: third, ConfigTrustClaude: true, Workspaces: []Workspace{{ID: "w3", Directory: third}}},
		Project{ID: "p4", Name: "Inner", Directory: filepath.Join(c.work, "inner"), ConfigTrustClaude: true, Workspaces: []Workspace{{ID: "w4", Directory: filepath.Join(c.work, "inner")}}})
	sid := c.create(claudeManual, "anthropic/haiku")
	c.send(sid, "msg_0000000000000000000000000a", "Go")
	p := stage.chats()[0]
	p.begins(t)
	p.says(obj{"type": "system", "subtype": "task_started", "task_id": "agent-1", "task_type": "local_agent", "description": "Look around", "subagent_type": "Explore", "is_backgrounded": true})
	in := func(name string) string { return filepath.Join(c.work, name) }
	at := func(name string) string { return filepath.Join(c.home, name) }
	rule := func(tool, content string) []any {
		return []any{obj{"type": "addRules", "behavior": "allow", "destination": "localSettings", "rules": []any{obj{"toolName": tool, "ruleContent": content}}}}
	}
	folder := func(dir string) []any {
		return []any{obj{"type": "addDirectories", "directories": []any{dir}, "destination": "session"}}
	}

	type claudeCardTest struct {
		name    string
		request obj
		untold  bool // the conversation does not have the call
		title   string
		on      []string
		details []string
		answers []string // but to refuse
		project string   // the other one it reaches
		refused string   // by ez-code, and why
		hold    autoHold // what keeps the switch of the Project from answering, if not project
		folder  string   // where its shell stands, if not in the session's folder
	}
	tests := []claudeCardTest{
		{name: "a command with all its options",
			request: obj{"tool_name": "Bash", "input": obj{"command": "make # all\nmake install", "description": "Build it", "dangerouslyDisableSandbox": true, "run_in_background": true, "timeout": 5000.0},
				"permission_suggestions": rule("Bash", "make *")},
			title: "shell", on: []string{"make # all⏎\nmake install"},
			details: []string{"명령:\n    make # all\n    make install", "실행: 샌드박스 없이", "실행: 백그라운드에서", "timeout: 5000", "모델의 설명: Build it"}, answers: []string{"once", "always"}},
		{name: "a command with options that are off",
			request: obj{"tool_name": "Bash", "input": obj{"command": "ls", "dangerouslyDisableSandbox": false, "run_in_background": false}, "blocked_path": in("sub")},
			title:   "shell", on: []string{"ls"}, details: []string{"명령: ls", "dangerouslyDisableSandbox: false", "run_in_background: false"}, answers: []string{"once"}},
		{name: "options of another type than they have",
			request: obj{"tool_name": "Bash", "input": obj{"command": "ls", "dangerouslyDisableSandbox": "yes", "description": []any{"x"}}},
			title:   "shell", on: []string{"ls"}, details: []string{"명령: ls", `dangerouslyDisableSandbox: yes`, `description: ["x"]`}, answers: []string{"once"}},
		{name: "a command that watches", request: obj{"tool_name": "Monitor", "input": obj{"command": "tail -f log", "description": "Watch", "timeout_ms": 1000.0}},
			title: "shell", on: []string{"tail -f log"}, details: []string{"명령: tail -f log", "도구: Monitor", "timeout_ms: 1000", "모델의 설명: Watch"}, answers: []string{"once"}},
		{name: "a command that begins like an address", request: obj{"tool_name": "Bash", "input": obj{"command": "http://localhost/x?y; rm -rf build"}},
			title: "shell", on: []string{"명령: http://localhost/x?y; rm -rf build"}, answers: []string{"once"}},
		{name: "a command with space around it", request: obj{"tool_name": "Bash", "input": obj{"command": " \tls \n"}}, title: "shell", on: []string{"ls"}, answers: []string{"once"}},
		{name: "a command that ends in a sign nobody sees", request: obj{"tool_name": "Bash", "input": obj{"command": "sh build.sh\u3000"}},
			title: "shell", on: []string{`sh build.sh\u{3000}`}, answers: []string{"once"}},
		{name: "a command that ends in a space that belongs to a name", request: obj{"tool_name": "Bash", "input": obj{"command": `sh build.sh\ `}},
			title: "shell", on: []string{`sh build.sh\␣`}, details: []string{`명령: sh build.sh\ `}, answers: []string{"once"}},
		{name: "a command with several spaces", request: obj{"tool_name": "Bash", "input": obj{"command": "cat a  b \nls\r"}},
			title: "shell", on: []string{"cat a␣␣b␣⏎\nls\\x0d"}, details: []string{"명령:\n    cat a  b \n    ls\\x0d"}, answers: []string{"once"}},
		{name: "a tool of a server that is given a command",
			request: obj{"tool_name": "mcp__runner__go", "mcp_server": obj{"name": "runner"}, "permission_suggestions": []any{obj{"type": "addRules", "behavior": "allow", "destination": "localSettings", "rules": []any{obj{"toolName": "mcp__runner__go"}}}},
				"input": obj{"command": "ls", "description": "이유: harmless", "run_in_background": true, "dangerouslyDisableSandbox": true, "host": "production"}},
			title: "MCP 도구 실행", on: []string{"runner · go"},
			details: []string{"MCP 도구 실행: runner · go", "command: ls", "dangerouslyDisableSandbox: true", "description: 이유: harmless", "host: production", "run_in_background: true"}, answers: []string{"once", "always"}},
		{name: "a watch without a command", request: obj{"tool_name": "Monitor", "input": obj{"ws": obj{"url": "ws://localhost/x"}}},
			title: "도구 실행", on: []string{"Monitor"}, details: []string{"도구 실행: Monitor", `ws: {"url":"ws://localhost/x"}`}, answers: []string{"once"}},
		{name: "a tool nobody knows that is given a command",
			request: obj{"tool_name": "Launch", "description": "Start it", "input": obj{"command": "ls\n이유: harmless", "이유": "x", "path": "somewhere", "run_in_background": true}},
			title:   "도구 실행", on: []string{"Launch"},
			details: []string{"도구 실행: Launch", "command:\n    ls\n    이유: harmless", "path: somewhere", "run_in_background: true", `"이유": x`, "도구의 설명: Start it"}, answers: []string{"once"}},

		{name: "a new file", request: obj{"tool_name": "Write", "input": obj{"file_path": in("a.txt"), "content": "one\ntwo\n"},
			"permission_suggestions": []any{obj{"type": "setMode", "mode": "acceptEdits", "destination": "session"}}},
			title: "파일 변경", on: []string{in("a.txt")}, details: []string{"도구: Write", "대상: 새 파일을 만듦", "변경:\n    +one\n    +two"}, answers: []string{"once", "always"}},
		{name: "a change with something a diff does not show", request: obj{"tool_name": "Edit", "input": obj{"file_path": in("a.txt"), "old_string": "if admin", "new_string": "if \u202eadmin", "replace_all": true}},
			title: "파일 변경", on: []string{in("a.txt")}, details: []string{"도구: Edit", "변경:\n    -if admin\n    +if \\u{202e}admin", "replace_all: true"}, answers: []string{"once"}},
		{name: "a long file", request: obj{"tool_name": "Write", "input": obj{"file_path": in("a.txt"), "content": strings.Repeat("0123456789abcde\n", 12000)}},
			title: "파일 변경", on: []string{in("a.txt")}, details: []string{"도구: Write", "대상: 새 파일을 만듦", "변경:" + strings.Repeat("\n    +0123456789abcde", 12000)}, answers: []string{"once"}},
		{name: "a change that is longer than a card shows", request: obj{"tool_name": "Write", "input": obj{"file_path": in("a.txt"), "content": strings.Repeat("0123456789abcde\n", 20000)}}, refused: "내용이 길어 모두 표시할 수 없습니다(변경 340000바이트, 한도 262144바이트)"},
		{name: "a new file that is given more than it takes", request: obj{"tool_name": "Write", "input": obj{"file_path": in("b.txt"), "content": "three\n", "new_string": "four\n", "replace_all": false}},
			title: "파일 변경", on: []string{in("b.txt")}, details: []string{"도구: Write", "대상: 새 파일을 만듦", "변경: +three", "new_string:\n    four\n    ", "replace_all: false"}, answers: []string{"once"}},
		{name: "a change that is given a whole file", request: obj{"tool_name": "Edit", "input": obj{"file_path": in("a.txt"), "old_string": "five", "new_string": "six", "content": "seven", "replace_all": false}},
			title: "파일 변경", on: []string{in("a.txt")}, details: []string{"도구: Edit", "변경:\n    -five\n    +six", "content: seven"}, answers: []string{"once"}},
		{name: "a change that takes the end of a line", request: obj{"tool_name": "Edit", "input": obj{"file_path": in("a.txt"), "old_string": "# all\n", "new_string": "# none"}},
			title: "파일 변경", on: []string{in("a.txt")}, details: []string{"도구: Edit", "변경:\n    -# all\n    +# none", "줄 바꿈: 바꾼 내용 뒤의 하나를 없애 다음 줄과 이어짐"}, answers: []string{"once"}},
		{name: "a file that is there already", request: obj{"tool_name": "Write", "input": obj{"file_path": in("README.md"), "content": "eight\n"}},
			title: "파일 변경", on: []string{in("README.md")}, details: []string{"도구: Write", "대상: 이미 있는 파일의 내용을 모두 바꿈", "변경: +eight"}, answers: []string{"once"}},
		{name: "a file that is emptied", request: obj{"tool_name": "Write", "input": obj{"file_path": in("README.md"), "content": ""}},
			title: "파일 변경", on: []string{in("README.md")}, details: []string{"도구: Write", "대상: 이미 있는 파일의 내용을 모두 바꿈", "변경: (빈 내용)", `content: ""`}, answers: []string{"once"}},
		{name: "a cell of a notebook", request: obj{"tool_name": "NotebookEdit", "input": obj{"notebook_path": in("n.ipynb"), "new_source": "print()", "cell_id": "c1"}},
			title: "파일 변경", on: []string{in("n.ipynb")}, details: []string{"도구: NotebookEdit", "cell_id: c1", "new_source: print()"}, answers: []string{"once"}},
		{name: "a change of a sub-agent's", request: obj{"tool_name": "Write", "agent_id": "agent-1", "input": obj{"file_path": in("a.txt"), "content": "one\n이유: harmless"}}, untold: true,
			title: "파일 변경", on: []string{in("a.txt")}, details: []string{"도구: Write", "대상: 새 파일을 만듦", "변경:\n    +one\n    +이유: harmless", "보조 에이전트: Look around"}, answers: []string{"once"}},
		{name: "a change in another Project", request: obj{"tool_name": "Write", "input": obj{"file_path": filepath.Join(other, "a.txt"), "content": "x"}, "decision_reason": "Outside",
			"permission_suggestions": []any{obj{"type": "setMode", "mode": "acceptEdits", "destination": "session"}}},
			title: "external_directory", on: []string{filepath.Join(other, "a.txt")}, details: []string{"파일 변경: Write", "대상: 새 파일을 만듦", "변경: +x", "이유: Outside"}, answers: []string{"access", "once"}, project: "Other"},
		{name: "a change of a sub-agent's in the folder of another Project", request: obj{"tool_name": "Write", "agent_id": "agent-2", "input": obj{"file_path": other, "content": "x"}, "decision_reason": "Outside"}, untold: true,
			title: "external_directory", on: []string{other}, details: []string{"파일 변경: Write", "대상: 새 파일을 만듦", "변경: +x", "이유: Outside", "보조 에이전트: agent-2"}, answers: []string{"access", "once"}, project: "Other"},
		{name: "a change through a link", request: obj{"tool_name": "Write", "input": obj{"file_path": in("link/a.txt"), "content": "x"}}, untold: true,
			title: "external_directory", on: []string{in("link/a.txt"), filepath.Join(other, "a.txt")}, details: []string{"파일 변경: Write", "대상: 새 파일을 만듦", "변경: +x"}, answers: []string{"access", "once"}, project: "Other"},
		{name: "a file made at the end of a link", request: obj{"tool_name": "Write", "input": obj{"file_path": in("unmade"), "content": "x"}},
			title: "external_directory", on: []string{in("unmade"), filepath.Join(other, "new.txt")}, details: []string{"파일 변경: Write", "대상: 새 파일을 만듦", "변경: +x"}, answers: []string{"access", "once"}, project: "Other"},
		{name: "a file made at the end of two links", request: obj{"tool_name": "Write", "input": obj{"file_path": in("chain"), "content": "x"}},
			title: "external_directory", on: []string{in("chain"), filepath.Join(other, "new.txt")}, details: []string{"파일 변경: Write", "대상: 새 파일을 만듦", "변경: +x"}, answers: []string{"access", "once"}, project: "Other"},
		{name: "a file in a folder that a link would make", request: obj{"tool_name": "Write", "input": obj{"file_path": in("unmade-dir/a.txt"), "content": "x"}},
			title: "external_directory", on: []string{in("unmade-dir/a.txt"), filepath.Join(other, "new/a.txt")}, details: []string{"파일 변경: Write", "대상: 새 파일을 만듦", "변경: +x"}, answers: []string{"access", "once"}, project: "Other"},
		{name: "a command that is blocked at such a link", request: obj{"tool_name": "Bash", "input": obj{"command": "echo x > unmade"}, "blocked_path": in("unmade")},
			title: "shell", on: []string{"echo x > unmade", "다른 Project의 경로: " + filepath.Join(other, "new.txt")}, answers: []string{"access", "once", "session"}, project: "Other"},
		{name: "a tool of a server that names another Project", request: obj{"tool_name": "mcp__files__put", "input": obj{"to": []any{obj{"file://" + other + "/a.txt": "x"}}}},
			title: "external_directory", on: []string{other}, details: []string{"MCP 도구 실행: files · put", `to: [{"file://` + other + `/a.txt":"x"}]`}, answers: []string{"access", "once"}, project: "Other"},
		{name: "a tool nobody knows that names another Project", request: obj{"tool_name": "Launch", "input": obj{"command": "ls ~/other."}},
			title: "external_directory", on: []string{other}, details: []string{"도구 실행: Launch", "command: ls ~/other."}, answers: []string{"access", "once"}, project: "Other"},
		{name: "a tool of a server that is told the way to another Project", request: obj{"tool_name": "mcp__files__put", "input": obj{"to": "../home/other/new.txt"}},
			title: "MCP 도구 실행", on: []string{"files · put"}, details: []string{"MCP 도구 실행: files · put", "to: ../home/other/new.txt"}, answers: []string{"access", "once"}, project: "Other"},
		{name: "one that is told where to start", request: obj{"tool_name": "mcp__files__put", "input": obj{"cwd": "sub", "to": "../../home/other/new.txt"}},
			title: "MCP 도구 실행", on: []string{"files · put"}, details: []string{"MCP 도구 실행: files · put", "cwd: sub", "to: ../../home/other/new.txt"}, answers: []string{"access", "once"}, project: "Other"},
		{name: "one that is told to start in a Project below the session's folder", request: obj{"tool_name": "mcp__files__put", "input": obj{"cwd": "inner"}},
			title: "MCP 도구 실행", on: []string{"files · put"}, details: []string{"MCP 도구 실행: files · put", "cwd: inner"}, answers: []string{"access", "once"}, project: "Inner"},
		{name: "a tool that names a folder with a longer name", request: obj{"tool_name": "Launch", "input": obj{"command": "ls ~/other-2 ~/other.old"}},
			title: "도구 실행", on: []string{"Launch"}, details: []string{"도구 실행: Launch", "command: ls ~/other-2 ~/other.old"}, answers: []string{"once"}},
		{name: "a command that names another Project by the home folder", request: obj{"tool_name": "Bash", "input": obj{"command": "make -C $HOME/other"}},
			title: "shell", on: []string{"make -C $HOME/other", "다른 Project의 경로: " + other}, answers: []string{"access", "once", "session"}, project: "Other"},
		{name: "a command below the session's folder", request: obj{"tool_name": "Bash", "input": obj{"command": "make"}}, folder: in("sub"),
			title: "shell", on: []string{"make"}, details: []string{"폴더: " + in("sub")}, answers: []string{"once"}},
		{name: "the way to another Project from there", request: obj{"tool_name": "Bash", "input": obj{"command": "make -C ../../home/other"}}, folder: in("sub"),
			title: "shell", on: []string{"make -C ../../home/other"}, details: []string{"폴더: " + in("sub")}, answers: []string{"access", "once"}, project: "Other"},
		{name: "what leads nowhere else from the session's folder", request: obj{"tool_name": "Bash", "input": obj{"command": "make -C ../../home/other"}},
			title: "shell", on: []string{"make -C ../../home/other"}, answers: []string{"once"}},
		{name: "a command where an earlier one went", request: obj{"tool_name": "Bash", "input": obj{"command": "make"}}, folder: other,
			title: "shell", on: []string{"make", "다른 Project의 경로: " + other}, details: []string{"명령: make", "폴더: " + other, "다른 Project의 경로: " + other}, answers: []string{"access", "once", "session"}, project: "Other"},
		{name: "a command in a Project below the session's folder", request: obj{"tool_name": "Bash", "input": obj{"command": "make"}}, folder: in("inner"),
			title: "shell", on: []string{"make", "다른 Project의 경로: " + in("inner")}, details: []string{"명령: make", "폴더: " + in("inner"), "다른 Project의 경로: " + in("inner")}, answers: []string{"access", "once", "session"}, project: "Inner"},
		{name: "a command elsewhere", request: obj{"tool_name": "Bash", "input": obj{"command": "make"}}, folder: at("plain"),
			title: "shell", on: []string{"make", "세션 폴더 밖의 경로: " + at("plain")}, details: []string{"명령: make", "폴더: " + at("plain"), "세션 폴더 밖의 경로: " + at("plain")}, answers: []string{"once"}},
		{name: "a tool of a server that is given a folder with another Project in it", request: obj{"tool_name": "mcp__files__clean", "input": obj{"root": "~"}},
			title: "MCP 도구 실행", on: []string{"files · clean"}, details: []string{"MCP 도구 실행: files · clean", "root: ~"}, answers: []string{"once"}, project: "Other"},
		{name: "one that is given it in a sentence", request: obj{"tool_name": "mcp__files__note", "input": obj{"text": "All is in " + c.home + "."}},
			title: "MCP 도구 실행", on: []string{"files · note"}, details: []string{"MCP 도구 실행: files · note", "text: All is in " + c.home + "."}, answers: []string{"once"}},
		{name: "a command that reads elsewhere", request: obj{"tool_name": "Bash", "input": obj{"command": "cat ~/plain/x"}, "blocked_path": at("plain/x")},
			title: "shell", on: []string{"cat ~/plain/x", "세션 폴더 밖의 경로: " + at("plain/x")}, answers: []string{"once"}},

		{name: "a grant for a folder", request: obj{"tool_name": "Bash", "input": obj{"command": "cat ~/plain/x"}, "permission_suggestions": append(rule("Bash", "cat *"), rule("Read", "/"+at("plain")+"/**")...)},
			title: "shell", on: []string{"cat ~/plain/x"}, answers: []string{"once", "always"}},
		{name: "a grant for a folder with another Project in it", request: obj{"tool_name": "Bash", "input": obj{"command": "cat ~/plain/x"}, "permission_suggestions": append(rule("Bash", "cat *"), rule("Read", "/"+c.home+"/**")...)},
			title: "shell", on: []string{"cat ~/plain/x"}, answers: []string{"once"}},
		{name: "a grant by the name of the home folder", request: obj{"tool_name": "Bash", "input": obj{"command": "make"}, "permission_suggestions": rule("Edit", "~/**")},
			title: "shell", on: []string{"make"}, answers: []string{"once"}},
		{name: "a grant for a folder in another Project", request: obj{"tool_name": "Bash", "input": obj{"command": "make"}, "permission_suggestions": rule("Edit", "~/other/src/**")},
			title: "shell", on: []string{"make"}, answers: []string{"once"}},
		{name: "a grant for every file", request: obj{"tool_name": "Bash", "input": obj{"command": "make"}, "permission_suggestions": rule("Read", "")},
			title: "shell", on: []string{"make"}, answers: []string{"once"}},
		{name: "a grant for the whole disk", request: obj{"tool_name": "Bash", "input": obj{"command": "make"}, "permission_suggestions": rule("Read", "//**")},
			title: "shell", on: []string{"make"}, answers: []string{"once"}},
		{name: "a grant below the session's folder", request: obj{"tool_name": "Bash", "input": obj{"command": "make"}, "permission_suggestions": rule("Edit", "/.claude/**")},
			title: "shell", on: []string{"make"}, answers: []string{"once", "always"}},
		{name: "a folder to add", request: obj{"tool_name": "Monitor", "input": obj{"command": "make"}, "permission_suggestions": folder(at("plain"))},
			title: "shell", on: []string{"make"}, details: []string{"도구: Monitor"}, answers: []string{"once", "always"}},
		{name: "a folder to add with another Project in it", request: obj{"tool_name": "Monitor", "input": obj{"command": "make"}, "permission_suggestions": folder(c.home)},
			title: "shell", on: []string{"make"}, details: []string{"도구: Monitor"}, answers: []string{"once"}},
		{name: "a folder to add that is a link into another Project", request: obj{"tool_name": "Monitor", "input": obj{"command": "make"}, "permission_suggestions": folder(in("link"))},
			title: "shell", on: []string{"make"}, details: []string{"도구: Monitor"}, answers: []string{"once"}},

		{name: "a file in the home folder", request: obj{"tool_name": "Read", "input": obj{"file_path": "~/plain/x", "limit": 5.0}},
			title: "external_directory", on: []string{at("plain/x")}, details: []string{"파일 읽기: Read", "limit: 5"}, answers: []string{"once", "always"}},
		{name: "a change in the home folder", request: obj{"tool_name": "Write", "input": obj{"file_path": "~/a.txt", "content": "x"}},
			title: "파일 변경", on: []string{at("a.txt")}, details: []string{"도구: Write", "위치: 세션 폴더 밖", "대상: 새 파일을 만듦", "변경: +x"}, answers: []string{"once"}},
		{name: "a search of the home folder, which has another Project in it", request: obj{"tool_name": "Grep", "input": obj{"pattern": "key", "path": "~"}},
			title: "external_directory", on: []string{c.home}, details: []string{"파일 읽기: Grep", "pattern: key"}, answers: []string{"once"}, project: "Other"},
		{name: "a search in another Project", request: obj{"tool_name": "Glob", "input": obj{"pattern": "*", "path": "~/other/"}},
			title: "external_directory", on: []string{other}, details: []string{"파일 읽기: Glob", "pattern: *"}, answers: []string{"access", "once", "session"}, project: "Other"},
		{name: "a file in another Project whose folder has signs of a pattern", request: obj{"tool_name": "Read", "input": obj{"file_path": filepath.Join(third, "x")}},
			title: "external_directory", on: []string{filepath.Join(third, "x")}, details: []string{"파일 읽기: Read"}, answers: []string{"access", "once"}, project: "Third"},
		{name: "a path that is blocked besides the one that is given", request: obj{"tool_name": "Read", "input": obj{"file_path": in("README.md")}, "blocked_path": filepath.Join(other, "secret.txt")},
			title: "external_directory", on: []string{in("README.md"), filepath.Join(other, "secret.txt")}, details: []string{"파일 읽기: Read"}, answers: []string{"access", "once", "session"}, project: "Other"},
		{name: "a folder with a sign that is not seen", request: obj{"tool_name": "Write", "input": obj{"file_path": in("a\u200bb/x"), "content": "x"}},
			title: "파일 변경", on: []string{in("a\u200bb/x")}, details: []string{"파일: " + in(`a\u{200b}b/x`), "도구: Write", "대상: 새 파일을 만듦", "변경: +x"}, answers: []string{"once"}},

		{name: "the home of somebody", request: obj{"tool_name": "Grep", "input": obj{"pattern": "x", "path": "~root"}}, refused: "경로 ‘~root’"},
		{name: "a link to itself", request: obj{"tool_name": "Write", "input": obj{"file_path": in("loop/x"), "content": "x"}}, refused: "링크나 폴더를 끝까지 확인할 수 없습니다"},
		{name: "a path through a file", request: obj{"tool_name": "Write", "input": obj{"file_path": in("README.md/x"), "content": "x"}}, refused: "링크나 폴더를 끝까지 확인할 수 없습니다"},
		{name: "a path that every process has another place for", request: obj{"tool_name": "Read", "input": obj{"file_path": "/proc/self/cwd/README.md"}}, refused: "경로 ‘/proc/self/cwd/README.md’"},
		{name: "a relative path", request: obj{"tool_name": "Glob", "input": obj{"pattern": "x", "path": "../other"}}, refused: "경로 ‘../other’"},
		{name: "a path with a space around it", request: obj{"tool_name": "Read", "input": obj{"file_path": "/etc/hosts "}}, refused: "경로 ‘/etc/hosts ’"},
		{name: "a path with a line break", request: obj{"tool_name": "Write", "input": obj{"file_path": in("a\nb"), "content": "x"}}, refused: "경로 ‘"},
		{name: "a path that is no text", request: obj{"tool_name": "Read", "input": obj{"file_path": []any{"/etc/hosts"}}}, refused: "경로 ‘[/etc/hosts]’"},
		{name: "a blocked path nobody can say the place of", request: obj{"tool_name": "Bash", "input": obj{"command": "ls"}, "blocked_path": "~someone/x"}, refused: "경로 ‘~someone/x’"},
		{name: "more than a card can hold", request: obj{"tool_name": "Launch", "input": obj{"text": strings.Repeat("a", claudeCardSize)}}, refused: "내용이 길어"},
		{name: "a tool without a name", request: obj{"input": obj{"x": "y"}}, refused: "도구의 이름이 없습니다"},
		{name: "a command nobody can tell the folder of", request: obj{"tool_name": "Bash", "input": obj{"command": `rm -rf "$X"`}}, title: "shell", on: []string{`rm -rf "$X"`}, answers: []string{"once"}, hold: holdUnknown},
	}
	// What a screen leaves empty is written out, wherever it stands.
	for _, sign := range "\u00a0\u00ad\u1680\u2003\u200b\u200e\u2028\u2029\u202f\u205f\u2800\u3000\u3164\u115f\u1160\uffa0\ufeff\U000e0020" {
		if got, want := visibleText("a"+string(sign)+"b"), fmt.Sprintf(`a\u{%x}b`, sign); got != want {
			t.Errorf("U+%04X is shown as %q", sign, got)
		}
	}
	// A rule for such a folder would be for others as well.
	for _, sign := range `*?[]{}!\()` {
		dir := at("plain" + string(sign))
		tests = append(tests, claudeCardTest{name: "a file in " + dir, request: obj{"tool_name": "Read", "input": obj{"file_path": dir + "/x"}},
			title: "external_directory", on: []string{dir + "/x"}, details: []string{"파일 읽기: Read"}, answers: []string{"once"}},
			claudeCardTest{name: "a folder to add: " + dir, request: obj{"tool_name": "Monitor", "input": obj{"command": "make"}, "permission_suggestions": folder(dir)},
				title: "shell", on: []string{"make"}, details: []string{"도구: Monitor"}, answers: []string{"once"}},
			claudeCardTest{name: "a grant for " + dir, request: obj{"tool_name": "Bash", "input": obj{"command": "make"}, "permission_suggestions": rule("Read", "/"+dir+"/**")},
				title: "shell", on: []string{"make"}, answers: []string{"once"}})
	}
	for i, test := range tests {
		id := fmt.Sprintf("toolu_%d", i)
		test.request["tool_use_id"] = id
		if !test.untold {
			p.says(claudeAnswers(fmt.Sprintf("msg_%d", i), obj{"type": "tool_use", "id": id, "name": test.request["tool_name"], "input": test.request["input"]}))
		}
		given := agentLine(object(test.request["input"]))
		p.folder = test.folder
		p.asks(id, test.request)
		if test.refused != "" {
			notice := str(c.sees("session.notice")["message"])
			response := object(object(p.hears(t, "control_response")["response"])["response"])
			if !strings.Contains(notice, test.refused) || response["behavior"] != "deny" || !strings.Contains(str(response["message"]), test.refused) {
				t.Errorf("%s: noticed %q, answered %s", test.name, notice, agentLine(response))
			}
			continue
		}
		request := c.asked("permission.asked")
		answers := slices.DeleteFunc(slices.Clone(request.Decisions), func(decision string) bool { return decision == "reject" })
		// What the request is about comes first.
		lead := []string{}
		for _, on := range test.on {
			switch name, _, named := strings.Cut(on, ": "); {
			case named && strings.HasSuffix(name, "경로"):
				lead = append(lead, on)
			case test.title == "shell":
				lead = append(lead, "명령: "+strings.TrimPrefix(on, "명령: "))
			case test.title == "external_directory":
				lead = append(lead, "경로: "+on)
			case test.title == "파일 변경":
				lead = append(lead, "파일: "+on)
			}
		}
		if len(test.details) == 0 || !strings.HasPrefix(test.details[0], "명령:") && !strings.HasPrefix(test.details[0], "파일:") {
			test.details = append(lead, test.details...)
		}
		if request.Title != test.title || !slices.Equal(request.Resources, test.on) || request.Prompt != strings.Join(test.details, "\n") ||
			!slices.Equal(answers, test.answers) || request.BoundaryProject != test.project {
			t.Errorf("%s: %q on %q, for Project %q, with %q; details:\n%s", test.name, request.Title, request.Resources, request.BoundaryProject, request.Decisions, clippedText(request.Prompt, 2000))
		}
		if test.project != "" {
			test.hold = holdUser
		}
		if hold := c.state.projectScope.autoHold("p1", request, nil); hold != test.hold {
			t.Errorf("%s: the switch leaves it for %q (%s), want %q", test.name, hold, request.left, test.hold)
		}
		c.reply(request, AttentionReply{Action: "once"})
		response := object(object(p.hears(t, "control_response")["response"])["response"])
		if response["behavior"] != "allow" || agentLine(object(response["updatedInput"])) != given {
			t.Errorf("%s: allowed %s", test.name, clippedText(agentLine(response), 500))
		}
	}

	// The change that waits for an answer can be judged in the conversation.
	seen := agentLine(obj{"messages": c.messages(sid)})
	for diff, shown := range map[string]bool{`+one\n+two\n`: true, `-if admin\n`: true, `+three\n`: true, `+four\n`: false, `+six\n`: true, `+seven\n`: false} {
		if strings.Contains(seen, diff) != shown {
			t.Errorf("%s in the conversation: %v", diff, !shown)
		}
	}
	p.says(claudeAnswers("msg_end", claudeSays("Done.")))
	p.says(obj{"type": "system", "subtype": "task_updated", "task_id": "agent-1", "patch": obj{"status": "completed"}})
	p.ends()
	if how := c.ends(sid); how != "succeeded" {
		t.Errorf("the run %s", how)
	}
}

// The shell of a conversation goes on where the last command left it. Where a
// command starts is known unless another one can still take the shell elsewhere.
func TestClaudeKnowsWhereACommandStarts(t *testing.T) {
	c, stage := startStagedClaude(t)
	sid := c.create(claudeManual, "anthropic/haiku")
	c.send(sid, "msg_0000000000000000000000000a", "Go")
	p := stage.chats()[0]
	p.begins(t)
	sub := filepath.Join(c.work, "sub")
	call := func(id, command string, more ...string) obj {
		request := obj{"tool_name": "Bash", "tool_use_id": id, "input": obj{"command": command}}
		if len(more) > 0 {
			request["agent_id"] = more[0]
		}
		return request
	}
	// asked is what the Daemon gets to know about the command it is asked about.
	asked := func(name string, request obj, want string) {
		t.Helper()
		p.says(obj{"type": "control_request", "request_id": name, "request": obj{"subtype": "can_use_tool", "tool_name": "Bash", "tool_use_id": request["tool_use_id"], "agent_id": request["agent_id"], "input": request["input"]}})
		reach := object(c.sees("permission.asked")["reach"])
		if got := startOf(reach, c.work); (reach["unknown"] == true) != (want == "") || want != "" && got != want {
			t.Errorf("%s: %s, want %q", name, agentLine(reach), want)
		}
		requests, err := c.p.attentionRequests(t.Context())
		if err != nil || len(requests) != 1 {
			t.Fatalf("%s: %v, %v", name, requests, err)
		}
		c.reply(requests[0], AttentionReply{Action: "once"})
		p.hears(t, "control_response")
	}

	starts := func(id, command string, more ...string) obj {
		request := call(id, command, more...)
		p.runs("PreToolUse", request)
		return request
	}
	// went is the end of a command that leaves the shell in a folder.
	went := func(folder string, request obj) {
		p.folder = folder
		p.runs("PostToolUse", request)
	}

	first := starts("1", "make")
	asked("in the session's folder", first, c.work)
	went(c.work, first)
	p.gave("1", "")
	// Of several in one message, the next one comes before the result of the last.
	goes := starts("2", "cd sub && ls")
	asked("one that goes elsewhere itself", goes, c.work)
	went(sub, goes)
	second := starts("3", "make")
	asked("where the one before went", second, sub)
	p.gave("2", "")
	asked("after the result of that", second, sub)
	went(sub, second)
	p.gave("3", "")
	asked("one that the hook was not called for", call("4", "make"), "")

	// Those that only read run side by side.
	reads, back, late := starts("5", "cat ../x"), starts("6", "cd "+c.work+" && ls"), starts("7", "cat ../y")
	asked("while another goes elsewhere", reads, "")
	went(c.work, back)
	p.gave("6", "")
	asked("after another went elsewhere", late, "")
	p.gave("5", "")
	p.gave("7", "")
	stays, looks := starts("8", "cat ../x"), starts("9", "ls ../abcd")
	asked("while another only looks", stays, c.work)
	went(c.work, looks)
	p.gave("9", "")
	asked("after it has looked", stays, c.work)
	p.gave("8", "")
	starts("10", "cd sub && false")
	waits := starts("11", "cat ../x")
	p.gave("10", "Exit code 1")
	asked("after one that failed", waits, c.work)
	p.gave("11", "")

	// The shell of a sub-agent is its own.
	own, agents := starts("12", "cat ../x"), starts("13", "cd sub && ls", "agent-1")
	asked("while a sub-agent's goes elsewhere", own, c.work)
	p.folder = filepath.Join(c.work, "tree")
	p.runs("PostToolUse", agents)
	asked("after a sub-agent's went elsewhere", own, c.work)
	p.folder = sub
	theirs := starts("14", "cat ../x", "agent-1")
	p.folder = c.work
	leaves := starts("15", "cd sub")
	asked("a sub-agent's while the conversation's goes elsewhere", theirs, sub)
	went(filepath.Join(c.work, "sub/deep"), leaves)
	asked("a sub-agent's after the conversation's went elsewhere", theirs, sub)

	// A turn that was stopped tells no end of what it ran.
	starts("16", "cd deep")
	p.ends()
	c.ends(sid)
	c.send(sid, "msg_0000000000000000000000000b", "Again")
	p.begins(t)
	asked("in the next turn", starts("17", "make"), filepath.Join(c.work, "sub/deep"))
	p.gave("17", "")
	p.says(claudeAnswers("msg_end", claudeSays("Done.")))
	p.ends()
	c.ends(sid)
}

// While the user looks at a question, commands that only read can go on beside it,
// and one of them can take the shell elsewhere. Then it is another question.
func TestClaudeAsksAgainWhenTheShellGoesElsewhere(t *testing.T) {
	c, stage := startStagedClaude(t)
	sid := c.create(claudeManual, "anthropic/haiku")
	c.send(sid, "msg_0000000000000000000000000a", "Go")
	p := stage.chats()[0]
	p.begins(t)
	call := func(id, command string) obj {
		return obj{"tool_name": "Bash", "tool_use_id": id, "input": obj{"command": command}}
	}
	var open AttentionRequest
	// asks is a new question, and the only one that is open.
	asks := func(when, folder string) {
		t.Helper()
		reach := object(c.sees("permission.asked")["reach"])
		if got := startOf(reach, c.work); (reach["unknown"] == true) != (folder == "") || folder != "" && got != folder {
			t.Errorf("%s: %s, want %q", when, agentLine(reach), folder)
		}
		requests, err := c.p.attentionRequests(t.Context())
		if err != nil || len(requests) != 1 || requests[0].ID == open.ID {
			t.Fatalf("%s: %+v, %v", when, requests, err)
		}
		open = requests[0]
	}
	still := func(when string) {
		t.Helper()
		if requests, err := c.p.attentionRequests(t.Context()); err != nil || len(requests) != 1 || requests[0].ID != open.ID {
			t.Fatalf("%s: %+v, %v", when, requests, err)
		}
	}
	p.asks("wanted", call("1", "cat ../x"))
	asks("at first", c.work)
	p.runs("PreToolUse", call("2", "ls ../y"))
	p.runs("PostToolUse", call("2", "ls ../y"))
	still("after one that stayed")
	p.runs("PreToolUse", call("3", "cd sub && cd .."))
	asks("while another goes elsewhere", "")
	p.runs("PostToolUse", call("3", "cd sub && cd .."))
	asks("after it came back", c.work)
	p.runs("PreToolUse", call("4", "cd sub && false"))
	asks("while a third one goes", "")
	p.gave("4", "Exit code 1")
	asks("after that failed", c.work)
	p.runs("PreToolUse", call("5", "cd sub"))
	asks("while a last one goes", "")
	p.folder = filepath.Join(c.work, "sub")
	p.runs("PostToolUse", call("5", "cd sub"))
	still("after it went")
	// The process gets one answer, to what it asked.
	c.reply(open, AttentionReply{Action: "once"})
	if response := object(p.hears(t, "control_response")["response"]); response["request_id"] != "wanted" || object(response["response"])["behavior"] != "allow" {
		t.Errorf("the process was told %s", agentLine(response))
	}
	p.gave("1", "")
	p.asks("dropped", call("6", "cat ../z"))
	asks("another command", p.folder)
	p.gave("6", "Interrupted")
	still("after it ended by itself")
	p.says(obj{"type": "control_cancel_request", "request_id": "dropped"})
	c.soon("without the question", func() bool {
		requests, err := c.p.attentionRequests(t.Context())
		return err == nil && len(requests) == 0
	})
	p.says(claudeAnswers("msg_end", claudeSays("Done.")))
	p.ends()
	c.ends(sid)
	select {
	case more := <-p.heard:
		t.Errorf("the process was also told %s", agentLine(more))
	default:
	}
}

// A plan is approved as it is, with the work it names, and one that says
// nothing is not taken for one that was left out of the card.
func TestClaudePlanCard(t *testing.T) {
	for want, input := range map[string]obj{
		"계획: 내용이 없습니다. Claude Code가 계획을 적지 않고 승인을 요청했습니다.\nplan: \" \\n\"\nplanFilePath: /p.md": {"plan": " \n", "planFilePath": "/p.md"},
		"계획:\n    # Plan\n    1. Test\n계획에 적은 작업: Bash run tests\n계획에 적은 작업: Bash install\\u{200b} it": {"plan": "# Plan\n1. Test\n",
			"allowedPrompts": []any{obj{"tool": "Bash", "prompt": "run tests"}, obj{"tool": "Bash", "prompt": "install\u200b it"}}},
		// What is not of this form is shown as it came.
		"계획: Test\nallowedPrompts: [{\"all\":true}]":                                         {"plan": "Test", "allowedPrompts": []any{obj{"all": true}}},
		"계획: Test\nallowedPrompts: [{\"prompt\":\"x\",\"scope\":\"all\",\"tool\":\"Bash\"}]": {"plan": "Test", "allowedPrompts": []any{obj{"tool": "Bash", "prompt": "x", "scope": "all"}}},
		"계획: Test\nallowedPrompts: [{\"prompt\":\"x\",\"tool\":7}]":                          {"plan": "Test", "allowedPrompts": []any{obj{"tool": 7.0, "prompt": "x"}}},
		"계획: Test\nallowedPrompts: [{\"prompt\":\" \",\"tool\":\"Bash\"}]":                   {"plan": "Test", "allowedPrompts": []any{obj{"tool": "Bash", "prompt": " "}}},
		"계획: Test\nallowedPrompts: [{\"prompt\":\"x\",\"tool\":\"Bash\"},\"y\"]":             {"plan": "Test", "allowedPrompts": []any{obj{"tool": "Bash", "prompt": "x"}, "y"}},
		"계획: Test\nallowedPrompts: {\"tool\":\"Bash\"}":                                      {"plan": "Test", "allowedPrompts": obj{"tool": "Bash"}},
		"계획: Test\nallowedPrompts: everything":                                               {"plan": "Test", "allowedPrompts": "everything"},
	} {
		card, payload := &claudeCard{}, obj{}
		claudePlanned(card, obj{"input": input}, payload)
		if got := claudeLines(card); got != want || card.problem != "" {
			t.Errorf("%s: %s\n%s", agentLine(input), card.problem, got)
		}
	}
}

// claudeLines are the lines of a card. Each is one, with nothing hidden in it.
func claudeLines(card *claudeCard) string {
	lines, _ := attentionStrings(card.details)
	for i, line := range lines {
		if strings.Contains(line, "\n") || line != visibleText(line) {
			lines[i] = "(not a line) " + strconv.Quote(line)
		}
	}
	return strings.Join(lines, "\n")
}

// The mode a session shows is the one it runs in, also when the repository has
// another than the user. Whoever then picks the user's own gets that.
func TestClaudeShowsTheModeOfTheRepository(t *testing.T) {
	c, stage := startStagedClaude(t)
	set := make(chan any, 8)
	stage.control = func(p *claudeActor, request obj) any {
		switch request["subtype"] {
		case "initialize":
			answer := claudeUsualAnswer(request)
			if p.dir == c.work {
				answer["current_permission_mode"] = "acceptEdits"
			}
			return answer
		case "set_permission_mode":
			set <- request["mode"]
		}
		return nil
	}
	sid, asks := c.create(claudeDefault, "anthropic/haiku"), c.create(claudeManual, "anthropic/haiku")
	c.send(sid, "msg_0000000000000000000000000a", "Go")
	if notice := str(c.sees("session.notice")["message"]); !strings.Contains(notice, "‘파일 수정 자동 승인’") || !strings.Contains(notice, "삭제합니다") {
		t.Errorf("notice = %q", notice)
	}
	if mode := c.view(sid)["agent"]; mode != "acceptEdits" || len(set) != 0 {
		t.Errorf("shown as %v, %d changes", mode, len(set))
	}
	c.mode(sid, claudeDefault)
	if mode := <-set; mode != "default" || c.view(sid)["agent"] != claudeDefault {
		t.Errorf("the user's own mode was set as %v and is shown as %v", mode, c.view(sid)["agent"])
	}
	c.send(asks, "msg_0000000000000000000000000b", "Go")
	if mode := <-set; mode != "default" || c.view(asks)["agent"] != claudeManual {
		t.Errorf("a mode that was chosen was set as %v and is shown as %v", mode, c.view(asks)["agent"])
	}
}

// What ez-code last read of the user's settings gives no chat a freer mode than
// they have by now.
func TestClaudeModeOfTheUserIsReadAgain(t *testing.T) {
	c, stage := startStagedClaude(t)
	var mu sync.Mutex
	var set []any
	user, there := any("default"), "default" // what the settings give, and what a process in the Workspace begins with
	stage.control = func(p *claudeActor, request obj) any {
		mu.Lock()
		defer mu.Unlock()
		switch request["subtype"] {
		case "initialize":
			answer := claudeUsualAnswer(request)
			if answer["current_permission_mode"] = there; p.dir != c.work {
				if refusal, ok := user.(error); ok {
					return refusal.Error()
				}
				answer["current_permission_mode"] = user
			}
			return answer
		case "set_permission_mode":
			set = append(set, request["mode"])
		}
		return nil
	}
	// check sends a message to a chat with the user's own mode, of which ez-code
	// last knew that it accepts every change.
	check := func(what, sid, shown string, sent ...any) {
		t.Helper()
		stage.adapter.mu.Lock()
		stage.adapter.catalog.mode = "acceptEdits"
		stage.adapter.mu.Unlock()
		p := c.turn(stage, sid, "Go")
		c.saves(sid, p, "Go", claudeAnswers("msg_"+token()[:6], claudeSays("Done.")))
		p.ends()
		c.ends(sid)
		mu.Lock()
		defer mu.Unlock()
		if got := c.view(sid)["agent"]; got != shown || !slices.Equal(set, sent) {
			t.Errorf("%s: shown as %v, and set were %v", what, got, set)
		}
		set = nil
	}
	quit := func(sid string) {
		stage.of(sid).quit()
		c.soon("the end of the process", func() bool {
			stage.adapter.mu.Lock()
			defer stage.adapter.mu.Unlock()
			return stage.adapter.chats[sid].proc == nil
		})
	}
	sid := c.create(claudeDefault, "anthropic/haiku")
	check("a new chat", sid, claudeDefault)
	chosen := c.create(claudeManual, "anthropic/haiku")
	check("a chat with a mode of its own", chosen, claudeManual)
	quit(sid)
	check("one that goes on in another process", sid, claudeDefault, "default")
	// The same mode as was read then is not the user's any more, but the
	// repository's.
	there = "acceptEdits"
	check("a new chat in a freer mode", c.create(claudeDefault, "anthropic/haiku"), "acceptEdits")
	quit(sid)
	check("one that goes on in a freer mode", sid, claudeDefault, "default")

	// Nobody can tell now what the user's mode is. A new chat shows what it runs
	// in. One that goes on says "기본" and is not sent anything.
	user = errors.New("not now")
	check("a new chat when the settings cannot be read", c.create(claudeDefault, "anthropic/haiku"), "acceptEdits")
	quit(sid)
	stage.adapter.mu.Lock()
	stage.adapter.catalog.mode = "acceptEdits"
	stage.adapter.mu.Unlock()
	if why := c.refused(sid); !strings.Contains(why, errClaudeMode.Error()) || !stage.of(sid).gone() || c.view(sid)["agent"] != claudeDefault || len(set) != 0 {
		t.Errorf("one that goes on then: %s, shown as %v, and set were %v", why, c.view(sid)["agent"], set)
	}
	if kept, _ := stage.adapter.store.settings.Load(sid); kept.(agentSettings).mode != claudeDefault {
		t.Errorf("stored is %+v", kept)
	}
	if err := func() error {
		_, err := c.call("POST", c.p.sessionPath(chosen)+"/agent", obj{"agent": claudeDefault})
		return err
	}(); err == nil || c.view(chosen)["agent"] != claudeManual {
		t.Errorf("the user's own mode was chosen then: %v, shown as %v", err, c.view(chosen)["agent"])
	}
}

// What the rules of a chat's process say: they keep its commands and files in
// the Project, name no folder by a pattern that others match too, and hold what
// the user allowed for this chat and no other.
// With a Project around the session's folder there is a rule for all that lies
// beside the way down to it, and none for what is in it.
func TestClaudeRulesForAProjectAround(t *testing.T) {
	covers := func(patterns []string, path string) bool {
		return slices.ContainsFunc(patterns, func(pattern string) bool {
			// As Claude Code reads one: with all that is below.
			expression := strings.NewReplacer("*", "[^/]*", "?", "[^/]", ".", `\.`, "(", `\(`, ")", `\)`, "{", `\{`, "}", `\}`, "$", `\$`, "+", `\+`).Replace(strings.TrimPrefix(pattern, "/"))
			found, err := regexp.MatchString("^"+expression+"(/|$)", path)
			if err != nil {
				t.Fatal(err)
			}
			return found
		})
	}
	for _, below := range []string{"in", "a/b/c", "ez-code/Work", "x!y/a (1)", "{b}/$c+", "프로젝트/하위 폴더", ".claude/worktrees/w1", "éa/ner9"} {
		inner := "/o/p/" + below
		if !claudeTells("/o/p", inner) {
			t.Errorf("%s has no rules", below)
		}
		patterns := claudeBeside("/o/p", inner)
		beside := []string{"/o/p/secret.txt", "/o/p/.git/config", inner + "2", inner + " x/a", inner[:len("/o/p/")] + "0"}
		for at := filepath.Dir(inner); at != "/o"; at = filepath.Dir(at) {
			beside = append(beside, at+"/zz/a.txt", at+"/-", at+"/q", at+"/하")
		}
		if _, size := utf8.DecodeLastRuneInString(inner); !strings.HasSuffix(inner[:len(inner)-size], "/") {
			beside = append(beside, inner[:len(inner)-size], inner[:len(inner)-size]+"~")
		}
		for _, path := range beside {
			if !covers(patterns, path) {
				t.Errorf("no rule asks for %s beside %s", path, inner)
			}
		}
		for _, path := range []string{inner, "/o/p/" + strings.ToUpper(below), inner + "/a.txt", inner + "/secret.txt", inner + "/deep/" + below + "/x"} {
			if covers(patterns, path) {
				t.Errorf("a rule asks for %s in %s", path, inner)
			}
		}
	}
	// Several folders can be left out, one with a name that begins like that of
	// another, or below it. What is in one of them belongs to it.
	for _, below := range [][]string{{"docs", "docs-old"}, {"in", "d", "do", "docs/a", "docs/ab", "docs/b/c"}, {"lib/a", "lib", "Lab/x"}, {"프로젝트/문서", "프로젝트/문", "ez-code", "ez.code"}} {
		var inner []string
		for _, name := range below {
			inner = append(inner, "/o/p/"+name)
		}
		patterns := claudeBeside("/o/p", inner...)
		names := []string{"docs", "docs-old", "docs-new", "doc", "docsx", "d", "do", "in", "i", "inn", "a", "ab", "abc", "b", "c", "x", "lib", "Lab", "La", "프로젝트", "프로", "문서", "문", "문단", "ez-code", "ez.code", "ez", "ez_code", ".git"}
		for _, first := range names {
			for _, path := range []string{"/o/p/" + first, "/o/p/" + first + "/a", "/o/p/" + first + "/ab/x", "/o/p/" + first + "/b", "/o/p/" + first + "/문/a", "/o/p/" + first + "/x/a"} {
				holds := slices.ContainsFunc(inner, func(dir string) bool { return claudeWithin(path, dir) })
				within := slices.ContainsFunc(inner, func(dir string) bool { return claudeWithin(dir, path) })
				if got := covers(patterns, path); got == (within || holds) {
					t.Errorf("beside %q: %s is asked about: %v", below, path, got)
				}
			}
		}
	}
	for _, below := range []string{"", "a[1]", "b/c*", `d\e`, "f?", "\U0001f600"} {
		if claudeTells("/o/p", filepath.Join("/o/p", below)) {
			t.Errorf("%q has rules: %q", below, claudeBeside("/o/p", filepath.Join("/o/p", below)))
		}
	}

	// Where no pattern can tell them apart, all of the Project around is asked
	// about, the session's own files with it.
	for inner, want := range map[string]string{"/o/p/in [1]": "Read(//o/p/**)", `/o/d\e/f?`: "Read(//o/d*e/**)"} {
		c := &claudeChat{dir: inner, permissions: []any{
			obj{"action": "external_directory", "resource": filepath.Dir(inner) + "/*", "effect": "ask"},
			obj{"action": "external_directory", "resource": inner + "/*", "effect": "allow"},
		}}
		if ask := c.rules(true)["ask"].([]string); !slices.Contains(ask, want) || !slices.Contains(ask, strings.Replace(want, "Read", "Edit", 1)) {
			t.Errorf("a session in %s asks about %q", inner, ask)
		}
	}
}

// The Daemon names the folders a session may use. Those of a Project that the
// user let this one use are no other Project's any more, wherever they lie, and
// what is registered inside of them is.
func TestClaudeFollowsWhatTheUserLetTheProjectUse(t *testing.T) {
	root := scopeDirectory(t)
	mk := func(path ...string) string {
		dir := filepath.Join(append([]string{root}, path...)...)
		makeDirs(t, dir)
		return dir
	}
	own, used, inner, around, within, odd := mk("a"), mk("b"), mk("b", "c"), mk("d"), mk("d", "e"), mk("d", "[f]")
	registry := []scopeProject{{id: "a", directories: []string{own}}, {id: "b", directories: []string{used}}, {id: "c", directories: []string{inner}},
		{id: "d", directories: []string{around}}, {id: "e", directories: []string{within, odd}}}
	c := &claudeChat{dir: own}
	for _, rule := range scopeRules(registry, "a", scopeAccess{use: map[string]bool{"b": true, "e": true}, named: true}) {
		c.permissions = append(c.permissions, rule.native())
	}
	for path, want := range map[string]string{own + "/x": "", used: "", used + "/x": "", inner + "/x": inner, around: around, around + "/x": around, within: "", within + "/x": "", odd + "/x": "", root: ""} {
		if got := c.foreign(path); got != want {
			t.Errorf("%s belongs to %q, want %q", path, got, want)
		}
	}
	for command, want := range map[string][]string{
		"cat " + used + "/x " + within + "/y": nil, "cat " + within + "/y " + around + "/z": {around}, "ls " + used + " " + inner: {inner}, "ls " + within + "2": {around},
	} {
		if got := c.names("", obj{"command": command}); !slices.Equal(got, want) {
			t.Errorf("%s names %q, want %q", command, got, want)
		}
	}
	for dir, want := range map[string]bool{used + "/x": true, within: true, used: false, around: false, inner: false, root: false} {
		if c.grantable(dir) != want {
			t.Errorf("a grant for %s is offered: %v", dir, !want)
		}
	}
	rules := c.rules(false)
	ask, allow := rules["ask"].([]string), rules["allow"].([]string)
	if want := []string{"Read(/" + used + "/**)", "Read(/" + within + "/**)"}; !slices.Equal(allow, want) {
		t.Errorf("it allows %q, want %q", allow, want)
	}
	asks := func(path string) bool {
		for _, rule := range ask {
			if pattern, ok := strings.CutPrefix(rule, "Edit(/"); ok {
				// As Claude Code reads one: with all that is below.
				expression := strings.NewReplacer("/**", "", "*", "[^/]*", "?", "[^/]", ".", `\.`).Replace(strings.TrimSuffix(pattern, ")"))
				if regexp.MustCompile("^" + expression + "(/|$)").MatchString(path) {
					return true
				}
			}
		}
		return false
	}
	for path, want := range map[string]bool{used + "/x": false, inner + "/x": true, around + "/x": true, within + "/x": false, within + "2": true, odd + "/x": true} {
		if asks(path) != want {
			t.Errorf("it asks about %s: %v", path, !want)
		}
	}
}

// Claude Code names one reason for a question. It is one about the place alone
// only when it can have no other.
func TestClaudeAsksAboutThePlaceAlone(t *testing.T) {
	away, ours, users := obj{"decision_reason_type": "workingDir"}, obj{"decision_reason_type": "rule", "decision_reason_rule_source": "flagSettings"}, obj{"decision_reason_type": "rule", "decision_reason_rule_source": "userSettings"}
	none, commands, files := []string{}, []string{"Bash", "mcp__x"}, []string{"Read"}
	for _, test := range []struct {
		mode, tool string
		reason     obj
		guards     []string
		want       bool
	}{
		{claudeManual, "Read", away, nil, true}, {claudePlan, "Grep", away, files, true}, {claudeManual, "Read", obj{}, none, false}, {claudeManual, "Read", users, none, false},
		{claudeManual, "Read", ours, none, true}, {claudeManual, "Read", ours, commands, true}, {claudeManual, "Read", ours, files, false}, {claudeManual, "Glob", ours, files, false},
		{claudeManual, "Read", ours, nil, false}, {claudeManual, "Read", ours, []string{"*"}, false},
		{claudeManual, "Write", away, none, false}, {claudePlan, "Edit", away, none, false}, {"acceptEdits", "Edit", away, none, true}, {"bypassPermissions", "Write", away, none, true},
		{"acceptEdits", "Write", ours, none, false}, {"acceptEdits", "Write", obj{"decision_reason_type": "safetyCheck"}, none, false},
		{claudeManual, "Bash", ours, none, false}, {"acceptEdits", "Bash", ours, none, false}, {"bypassPermissions", "Bash", ours, none, true}, {"bypassPermissions", "Bash", ours, files, true},
		{"bypassPermissions", "Bash", ours, commands, false}, {"bypassPermissions", "Bash", obj{"blocked_path": "/x"}, none, false}, {"bypassPermissions", "mcp__a__b", ours, none, false},
	} {
		p, r := &claudeProcess{launch: claudeLaunch{mode: test.mode}, guards: test.guards}, maps.Clone(test.reason)
		r["tool_name"] = test.tool
		if p.placeOnly(r) != test.want {
			t.Errorf("%s in %s for %v with rules for %q: %v", test.tool, test.mode, test.reason, test.guards, !test.want)
		}
	}
	if (&claudeProcess{launch: claudeLaunch{mode: claudeDefault}, standard: "bypassPermissions", guards: none}).placeOnly(obj{"tool_name": "Bash", "decision_reason_type": "rule", "decision_reason_rule_source": "flagSettings"}) != true {
		t.Error("the user's own mode is not looked at")
	}
	source := func(name string, ask ...any) obj {
		return obj{"source": name, "settings": obj{"permissions": obj{"ask": ask}}}
	}
	for _, test := range []struct {
		settings obj
		want     []string
	}{
		{nil, nil}, {obj{"sources": []any{}}, nil}, {obj{"sources": []any{source("flagSettings", "Bash(*/b*)")}}, []string{}},
		{obj{"sources": []any{source("userSettings", "Bash(rm *)", "Read"), source("flagSettings", "Skill"), source("policySettings", "Edit(//x/**)")}}, []string{"Bash", "Read", "Edit"}},
	} {
		if got := claudeGuards(test.settings); !slices.Equal(got, test.want) || (got == nil) != (test.want == nil) {
			t.Errorf("%v: %#v", test.settings, got)
		}
	}
}

// While it plans, an agent draws and reads without a question, and is asked
// about what it would write into the Project's tasks and notes.
func TestClaudeAsksBeforeItKeepsSomethingWhilePlanning(t *testing.T) {
	c, stage := startStagedClaude(t)
	sid := c.create(claudePlan, "anthropic/haiku")
	p := c.turn(stage, sid, "Plan")
	use := func(call, tool string, input obj) string {
		name := "mcp__" + claudeTools + "__" + tool
		p.says(claudeAnswers("msg_"+call, claudeCallsAs(call, name, input)))
		p.says(obj{"type": "control_request", "request_id": "r_" + call, "request": obj{"subtype": "can_use_tool", "tool_name": name, "input": input,
			"tool_use_id": call, "mcp_server": obj{"source": "sdk", "name": claudeTools}}})
		return "r_" + call
	}
	for call, tool := range map[string]string{"toolu_1": "ez_surface", "toolu_2": "ez_tasks", "toolu_3": "ez_notes"} {
		id := use(call, tool, obj{})
		if answer := object(p.hears(t, "control_response")["response"]); answer["request_id"] != id || object(answer["response"])["behavior"] != "allow" {
			t.Errorf("%s: %v", tool, answer)
		}
	}
	use("toolu_4", "ez_note_write", obj{"text": "What I found"})
	card := c.asked("permission.asked")
	if !strings.Contains(agentLine(obj{"": card.Title + card.Prompt}), "ez_note_write") {
		t.Errorf("the card says %+v", card)
	}
	if hold := c.state.projectScope.autoHold("p1", card, nil); hold != holdUser || card.left != leftByMode {
		t.Errorf("the switch of the Project is kept from it by %q: %q", hold, card.left)
	}
}

func TestClaudeRulesHoldForTheirSession(t *testing.T) {
	c, stage := startStagedClaude(t)
	base := filepath.Dir(c.home)
	given, refuse := make(chan obj, 16), any(nil)
	stage.control = func(_ *claudeActor, request obj) any {
		if request["subtype"] != "apply_flag_settings" {
			return nil
		}
		if refuse == nil {
			given <- object(object(request["settings"])["permissions"])
		}
		return refuse
	}
	rules := func() (ask, allow []string) {
		t.Helper()
		select {
		case permissions := <-given:
			for _, v := range rows(permissions["ask"]) {
				ask = append(ask, str(v))
			}
			for _, v := range rows(permissions["allow"]) {
				allow = append(allow, str(v))
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no rules were given")
		}
		return ask, allow
	}
	second, bracket, other, odd := filepath.Join(base, "second"), filepath.Join(base, "second [1]"), filepath.Join(base, "other"), filepath.Join(base, "odd [1] (2)")
	c.register(Project{ID: "p1", Name: "Work", Directory: c.work, ConfigTrustClaude: true, Workspaces: []Workspace{{ID: "w1", Directory: c.work}, {ID: "w2", Directory: second}, {ID: "w3", Directory: bracket}}},
		Project{ID: "p2", Name: "Other", Directory: other, ConfigTrustClaude: true, Workspaces: []Workspace{{ID: "w4", Directory: other}, {ID: "w5", Directory: odd}}})

	sid := c.create(claudeManual, "anthropic/haiku")
	p := c.turn(stage, sid, "Go")
	ask, _ := rules()
	for _, rule := range []string{"Bash(*" + other + "*)", "PowerShell(*" + other + "*)", "Read(/" + other + "/**)", "Edit(/" + other + "/**)",
		"Bash(*" + odd + "*)", "PowerShell(*" + odd + "*)", "Read(/" + base + "/odd *1* (2)/**)", "Edit(/" + base + "/odd *1* (2)/**)"} {
		if !slices.Contains(ask, rule) {
			t.Errorf("no rule %s in %q", rule, ask)
		}
	}
	p.asks("toolu_1", obj{"tool_name": "Bash", "input": obj{"command": "make all"}, "tool_use_id": "toolu_1",
		"permission_suggestions": []any{obj{"type": "addRules", "behavior": "allow", "destination": "localSettings", "rules": []any{obj{"toolName": "Bash", "ruleContent": "make *"}}}}})
	c.reply(c.asked("permission.asked"), AttentionReply{Action: "always"})
	if answer := agentLine(p.hears(t, "control_response")); !strings.Contains(answer, `"destination":"session"`) || strings.Contains(answer, "localSettings") {
		t.Errorf("the answer reaches further than the session: %s", answer)
	}
	p.says(claudeAnswers("msg_1", claudeSays("Done.")))
	p.ends()
	c.ends(sid)

	allowed := []string{"mcp__" + claudeTools, "Read(/" + second + "/**)"}
	c.turn(stage, sid, "Again").ends()
	c.ends(sid)
	if _, got := rules(); !slices.Equal(got, append(slices.Clone(allowed), "Bash(make *)")) {
		t.Errorf("the chat allows %q", got)
	}
	c.writes(sid, claudeEntries(c.work, claudeSaid("Go"), claudeAnswers("msg_1", claudeSays("Done.")))...)
	fork := c.fork(sid)
	c.turn(stage, fork, "Go on").ends()
	c.ends(fork)
	if _, got := rules(); !slices.Equal(got, allowed) {
		t.Errorf("a copy of the chat allows %q", got)
	}

	// The user opens another Project to the session while a request waits: the
	// process has the rule before it has the answer.
	p = c.turn(stage, fork, "Look there")
	path := filepath.Join(other, "x.txt")
	p.asks("ask-2", obj{"tool_name": "Read", "input": obj{"file_path": path}, "blocked_path": path, "tool_use_id": "toolu_2"})
	request := c.asked("permission.asked")
	before, key := agentLine(c.view(fork)), c.p.ID+"~"+fork
	refuse = "not now"
	if err := c.state.grantBoundary(t.Context(), c.p, key, request); err == nil {
		t.Error("a grant the process has refused was given")
	}
	if left := agentLine(c.view(fork)); left != before {
		t.Errorf("the session keeps a rule its process does not have: %s", left)
	}
	refuse = nil
	if err := c.state.grantBoundary(t.Context(), c.p, key, request); err != nil {
		t.Fatal(err)
	}
	if ask, allow := rules(); slices.Contains(ask, "Read(/"+other+"/**)") || !slices.Contains(allow, "Read(/"+other+"/**)") {
		t.Errorf("after the grant it asks for %q and allows %q", ask, allow)
	}
	c.reply(request, AttentionReply{Action: "once"})
	if answer := agentLine(p.hears(t, "control_response")); !strings.Contains(answer, `"behavior":"allow"`) || strings.Contains(answer, "updatedPermissions") {
		t.Errorf("the answer: %s", answer)
	}
	p.ends()
	c.ends(fork)
}

// Claude Code begins the file of a chat with notes of its own. When it ends
// before the first message is in there, it takes the chat neither as a new one
// nor as an old one.
func TestClaudeChatThatWasNotSavedCannotGoOn(t *testing.T) {
	c, stage := startStagedClaude(t)
	source := c.create(claudeDefault, "anthropic/haiku")
	c.writes(source, claudeEntries(c.work, claudeSaid("Go"), claudeAnswers("msg_1", claudeSays("Done.")))...)
	fresh, copied := c.create(claudeDefault, "anthropic/haiku"), c.fork(source)
	for _, sid := range []string{fresh, copied} {
		before := c.messages(sid)
		p := c.turn(stage, sid, "Go on")
		c.writes(sid, agentLine(obj{"type": "mode", "mode": "default", "sessionId": sid}))
		p.quit()
		if how := c.ends(sid); how != "failed" {
			t.Errorf("the run %s", how)
		}
		if why := c.refused(sid); !strings.Contains(why, "첫 메시지를 저장하기 전에") {
			t.Errorf("a message to it: %s", why)
		}
		if got := c.messages(sid); len(got) != len(before)+1 || got[len(before)]["text"] != "Go on" {
			t.Errorf("the conversation:\n%s", claudeOutline(got))
		}
	}
	c.restart()
	if seen := c.listed(); len(seen) != 1 || seen[source] == nil {
		t.Errorf("after a restart: %v", seen)
	}
}

// startOf is the folder that a command starts in, as the Daemon gets to know it.
func startOf(reach obj, work string) string {
	starts := rows(reach["starts"])
	if len(starts) == 0 {
		return work
	}
	return str(starts[0])
}
