package ade

import (
	"bufio"
	"bytes"
	"cmp"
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

// These tests run against recordings: what the official Claude Code wrote to
// its pipes and into its transcripts, in this order, when the same test ran with
// it. Every line the adapter writes must be the one of the recording. To record
// anew: EZ_CODE_RECORD_CLAUDE=1 EZ_CODE_TEST_CLAUDE=<program> go test -run TestRecordedClaude

type claudeRow struct {
	Process int    `json:"p"`
	Dir     string `json:"dir"`            // "out" is what the adapter wrote
	File    string `json:"file,omitempty"` // the chat whose transcript got the line
	M       obj    `json:"m"`
}

// claudeKept are the fields that are recorded: those the adapter reads, and
// what makes the messages readable for people.
var claudeKept = func() map[string]bool {
	kept := map[string]bool{}
	for _, key := range strings.Fields(`type subtype uuid parentUuid logicalParentUuid sessionId session_id requestSessionId isSidechain parent_tool_use_id agent_id
		isMeta isSynthetic isCompactSummary origin kind timestamp cwd message id model role content stop_reason usage input_tokens output_tokens cache_read_input_tokens
		cache_creation_input_tokens attachment commandMode source_uuid prompt toolUseResult tool_use_result isAbortedMidStream aborted error apiErrorStatus api_error_status
		customTitle aiTitle totalCostUSD text thinking name input tool_use_id is_error stdout stderr backgroundTaskId filePath structuredPatch isAsync agentId task success tasks
		subject status oldStart oldLines newStart newLines lines event index content_block delta partial_json state command_uuid permissionMode capabilities mcp_servers
		request_id request response tool_name description permission_suggestions rules toolName ruleContent behavior destination directories mode decision_reason
		decision_reason_type decision_reason_rule_source sources source blocked_path updatedInput updatedPermissions result terminal_reason total_cost_usd task_id task_type subagent_type is_backgrounded ambient
		parent_task_id summary patch tool_uses total_tokens attempt error_status retry_delay_ms compact_result compact_error cancel_queued settings permissions ask allow
		effortLevel models value resolvedModel displayName supportedEffortLevels commands claude_code_version current_permission_mode session_state client_composed args code
		hooks PreToolUse PostToolUse matcher hookCallbackIds callback_id hook_event_name tool_input`) {
		kept[key] = true
	}
	return kept
}()

func claudeRecorded(v any) any {
	switch v := v.(type) {
	case []any:
		out := []any{}
		for _, item := range v {
			out = append(out, claudeRecorded(item))
		}
		return out
	case obj:
		out := obj{}
		for key, item := range v {
			switch key {
			case "input", "updatedInput", "args", "tool_input": // whatever a tool takes
				if call := object(item); key == "input" && call["hook_event_name"] != nil {
					item = claudeRecorded(call)
				}
				out[key] = item
			case "commands", "models":
				out[key] = claudeRecorded(rows(item)[:min(len(rows(item)), 3)])
			case "capabilities":
				out[key] = slices.DeleteFunc(slices.Clone(rows(item)), func(v any) bool { return v != "msg_lifecycle_v1" })
			default:
				if claudeKept[key] {
					out[key] = claudeRecorded(item)
				}
			}
		}
		return out
	}
	return v
}

func claudeStamp(at time.Time) string { return at.UTC().Format("2006-01-02T15:04:05.000Z") }

// startRecordedClaude plays the recording, or makes it with this script for the
// model.
func startRecordedClaude(t *testing.T, name, settings string, script func(user string, step int) []obj, made ...func(*claudeFixture)) *claudeRig {
	t.Helper()
	file := filepath.Join("testdata/agent-cli", name)
	if os.Getenv("EZ_CODE_RECORD_CLAUDE") != "" {
		r := &claudeRecorder{read: map[string]int{}}
		t.Cleanup(func() { // after the Provider has stopped
			if !t.Failed() {
				r.save(t, file)
			}
		})
		model := newClaudeFixture(t, script)
		for _, tell := range made {
			tell(model)
		}
		c := installRealClaude(t, model, settings)
		r.folder, r.names = c.config.Profile, claudeNames(c)
		c.config.PluginPolicy = "disabled"
		c.launch = func(ctx context.Context) (*Provider, error) {
			a, err := installedClaude(ctx, c.config, nil)
			if err != nil {
				return nil, err
			}
			a.spawn = r.listen(a.spawn)
			return a.serve(c.state.surfaces)
		}
		c.start()
		return c
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	p := &claudePlayer{t: t, began: map[int][2]int64{}, last: map[string][]string{}}
	for line := range bytes.Lines(raw) {
		var row claudeRow
		if err := json.Unmarshal(line, &row); err != nil {
			t.Fatal(err)
		}
		for len(p.rows) < row.Process {
			p.rows = append(p.rows, nil)
		}
		p.rows[row.Process-1] = append(p.rows[row.Process-1], row)
	}
	t.Cleanup(func() {
		p.playing.Wait()
		if left := len(p.rows) - p.started; left > 0 && !t.Failed() {
			t.Errorf("%d recorded processes were not started", left)
		}
	})
	c := newClaudeRig(t, settings)
	c.config.PluginPolicy = "disabled"
	p.names, p.stage = claudeNames(c), &claudeStage{sessions: "[]"}
	c.launch = func(ctx context.Context) (*Provider, error) {
		p.a = newClaudeAdapter(ctx, c.config, t.TempDir(), newNativeLogBuffer())
		p.a.home, p.a.spawn, p.a.run = c.home, p.spawn, p.stage.run
		return p.a.serve(c.state.surfaces)
	}
	c.start()
	return c
}

// claudeNames are the names in a recording for what is another one on every
// machine and in every run.
func claudeNames(c *claudeRig) map[string]string {
	dir := filepath.Dir(c.home)
	folder, _ := claudeProjectName(c.work)
	return map[string]string{"/work/project": c.work, "/home/user": c.home, "/work/tmp": filepath.Join(dir, "tmp"), "-work-project": folder}
}

// claudeRecorder listens to the processes of an adapter.
type claudeRecorder struct {
	folder string // with the transcripts in it
	names  map[string]string

	mu        sync.Mutex
	processes int
	rows      []claudeRow
	read      map[string]int // how much of each transcript is on record
}

func (r *claudeRecorder) listen(spawn func([]string, string, io.Writer) (*gatedSubprocess, error)) func([]string, string, io.Writer) (*gatedSubprocess, error) {
	return func(args []string, dir string, stderr io.Writer) (*gatedSubprocess, error) {
		sub, err := spawn(args, dir, stderr)
		if err != nil || slices.Contains(args, "--no-session-persistence") {
			return sub, err
		}
		r.mu.Lock()
		r.processes++
		p := r.processes
		r.mu.Unlock()
		r.add(p, "out", obj{"type": "start", "args": args, "cwd": dir, "timestamp": claudeStamp(time.Now())})
		in, out := io.Pipe()
		go func() {
			lines := bufio.NewReader(sub.stdout)
			for {
				line, err := lines.ReadBytes('\n')
				if err != nil {
					break
				}
				var m obj
				if json.Unmarshal(line, &m) == nil {
					r.add(p, "in", m)
				}
				_, _ = out.Write(line)
			}
			<-sub.exited
			r.add(p, "in", obj{"type": "exit"})
			_ = out.Close()
		}()
		return &gatedSubprocess{cmd: sub.cmd, stdin: claudeTap{r, p, sub.stdin}, stdout: in, pid: sub.pid, exited: sub.exited, cancel: sub.cancel}, nil
	}
}

type claudeTap struct {
	r  *claudeRecorder
	p  int
	to io.WriteCloser
}

func (w claudeTap) Write(line []byte) (int, error) {
	var m obj
	if json.Unmarshal(line, &m) == nil {
		w.r.add(w.p, "out", m)
	}
	return w.to.Write(line)
}

func (w claudeTap) Close() error {
	w.r.add(w.p, "out", obj{"type": "end"})
	return w.to.Close()
}

// add puts a message on record, after what has got into the transcripts since
// the one before it.
func (r *claudeRecorder) add(p int, dir string, m obj) {
	r.mu.Lock()
	defer r.mu.Unlock()
	files, _ := filepath.Glob(filepath.Join(r.folder, "projects", "*", "*.jsonl"))
	for _, file := range files {
		raw, _ := os.ReadFile(file)
		fresh := raw[r.read[file]:]
		fresh = fresh[:bytes.LastIndexByte(fresh, '\n')+1]
		r.read[file] += len(fresh)
		for line := range bytes.Lines(fresh) {
			var m obj
			if json.Unmarshal(line, &m) == nil {
				r.rows = append(r.rows, claudeRow{p, "in", strings.TrimSuffix(filepath.Base(file), ".jsonl"), m})
			}
		}
	}
	r.rows = append(r.rows, claudeRow{p, dir, "", m})
}

func (r *claudeRecorder) save(t *testing.T, file string) {
	pairs := []string{}
	for name, here := range r.names {
		pairs = append(pairs, here, name)
	}
	var out bytes.Buffer
	for _, row := range r.rows {
		row.M = object(claudeRecorded(row.M))
		if row.File != "" && !slices.Contains([]string{"user", "assistant", "system"}, str(row.M["type"])) && object(row.M["attachment"])["type"] != "queued_command" {
			// The adapter passes over it. What it tells the model is about this machine.
			maps.DeleteFunc(row.M, func(key string, _ any) bool {
				return !slices.Contains([]string{"type", "uuid", "parentUuid", "sessionId", "isSidechain", "timestamp", "cwd", "customTitle", "aiTitle", "totalCostUSD"}, key)
			})
		}
		raw, _ := json.Marshal(row)
		out.WriteString(strings.NewReplacer(pairs...).Replace(string(raw)) + "\n")
	}
	if err := os.WriteFile(file, out.Bytes(), 0o644); err != nil {
		t.Error(err)
	}
}

// claudePlayer is a `claude` that says what was recorded.
type claudePlayer struct {
	t       *testing.T
	a       *claudeAdapter
	stage   *claudeStage // for what is not recorded
	rows    [][]claudeRow
	playing sync.WaitGroup

	mu      sync.Mutex
	started int
	names   map[string]string // of the recording, as they are here
	began   map[int][2]int64  // when a process started, in the recording and here

	look sync.Mutex
	last map[string][]string // the IDs of each chat's messages after the row before
}

// claudePlayed is the adapter's side of a played process.
type claudePlayed struct {
	heard  chan obj
	hooks  sync.Map // where each answer to a hook goes, by the request
	pong   chan bool
	closed chan struct{}
	over   sync.Once
}

// line is where a message of the adapter goes. It answers a hook at once,
// whatever it writes for the user meanwhile, so that may come before or after.
func (w *claudePlayed) line(m obj) chan obj {
	if own, ok := w.hooks.Load(object(m["response"])["request_id"]); ok {
		return own.(chan obj)
	}
	return w.heard
}

func (w *claudePlayed) Write(line []byte) (int, error) {
	var m obj
	if err := json.Unmarshal(line, &m); err != nil {
		return 0, err
	}
	if object(m["response"])["request_id"] == "ping" {
		w.pong <- true
	} else {
		w.line(m) <- m
	}
	return len(line), nil
}

func (w *claudePlayed) Close() error {
	w.over.Do(func() { close(w.closed) })
	return nil
}

func (p *claudePlayer) spawn(args []string, dir string, stderr io.Writer) (*gatedSubprocess, error) {
	if slices.Contains(args, "--no-session-persistence") {
		return p.stage.spawn(args, dir, stderr)
	}
	p.mu.Lock()
	n := p.started
	p.started++
	p.mu.Unlock()
	if n >= len(p.rows) {
		p.t.Errorf("a process that was not recorded: %q", args)
		return nil, errClaudeGone
	}
	start := p.rows[n][0]
	p.mu.Lock()
	p.began[start.Process] = [2]int64{claudeTime(str(start.M["timestamp"])), time.Now().UnixMilli()}
	p.mu.Unlock()
	delete(start.M, "timestamp")
	p.compare(start, obj{"type": "start", "args": args, "cwd": dir})
	in, out := io.Pipe()
	w := &claudePlayed{heard: make(chan obj, 256), pong: make(chan bool, 1), closed: make(chan struct{})}
	exited := make(chan struct{})
	p.playing.Add(1)
	go func() {
		defer p.playing.Done()
		defer close(exited)
		defer out.Close()
		p.play(n, w, out)
	}()
	return &gatedSubprocess{stdin: w, stdout: in, exited: exited, cancel: func() { _ = w.Close() }}, nil
}

func (p *claudePlayer) play(n int, w *claudePlayed, out io.Writer) {
	ended, held := false, ""
	played := p.rows[n][1:]
	for i, row := range played {
		where := fmt.Sprintf("process %d, row %d (%s %s)", n+1, i+2, row.M["type"], row.M["subtype"])
		switch {
		case row.Dir == "out" && row.M["type"] == "end":
			ended = true
			select {
			case <-w.closed:
			case <-time.After(20 * time.Second):
				p.t.Errorf("%s: the adapter did not end the process", where)
				return
			}
			continue
		case row.Dir == "out":
			select {
			case m := <-w.line(row.M):
				if !p.compare(row, m) {
					return
				}
			case <-time.After(20 * time.Second):
				p.t.Errorf("%s: the adapter did not write %s", where, clippedText(agentLine(row.M), 400))
				return
			}
			continue
		case row.M["type"] == "exit":
			return
		}
		line := p.here(row)
		if row.File != "" {
			held += line + "\n"
			if i+1 < len(played) && played[i+1].File == row.File && p.older(row) && p.older(played[i+1]) {
				continue // what a copy brings along is written in one go
			}
			folder := filepath.Join(p.a.folder, "projects", p.here(claudeRow{M: obj{"text": "-work-project"}}, "text"))
			err := os.MkdirAll(folder, 0o700)
			if err == nil {
				var f *os.File
				if f, err = os.OpenFile(filepath.Join(folder, p.here(claudeRow{M: obj{"text": row.File}}, "text")+".jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
					_, err = f.WriteString(held)
					f.Close()
				}
			}
			if held = ""; err != nil {
				p.t.Error(err)
			}
		} else {
			if object(row.M["request"])["subtype"] == "hook_callback" {
				w.hooks.Store(row.M["request_id"], make(chan obj, 1))
			}
			fmt.Fprintln(out, line)
			if !ended {
				// Its answer to this shows that the adapter has dealt with the line.
				fmt.Fprintln(out, `{"type":"control_request","request_id":"ping","request":{"subtype":"ping"}}`)
				select {
				case <-w.pong:
				case <-w.closed:
				case <-time.After(20 * time.Second):
					p.t.Errorf("%s: the adapter does not go on", where)
					return
				}
			}
		}
		if !p.inspect(where) {
			return
		}
	}
}

// since is how much later than the start of the process a line was written, as
// far as it says.
func (p *claudePlayer) since(row claudeRow, stamp string) (ms, start int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	began := p.began[row.Process]
	if at := claudeTime(stamp); at > 0 {
		ms = at - began[0]
	}
	return ms, began[1]
}

func (p *claudePlayer) older(row claudeRow) bool {
	ms, _ := p.since(row, str(row.M["timestamp"]))
	return ms < 0
}

// here is a line of the recording as it would be now, or one text of it. What
// is older than the process stays that much older.
func (p *claudePlayer) here(row claudeRow, key ...string) string {
	var now func(v any) any
	now = func(v any) any {
		switch v := v.(type) {
		case []any:
			out := []any{}
			for _, item := range v {
				out = append(out, now(item))
			}
			return out
		case obj:
			out := obj{}
			for key, item := range v {
				if out[key] = now(item); key == "timestamp" {
					at := time.Now()
					if since, start := p.since(row, str(item)); since < 0 {
						at = time.UnixMilli(start + since)
					}
					out[key] = claudeStamp(at)
				}
			}
			return out
		}
		return v
	}
	text := agentLine(object(now(row.M)))
	if len(key) > 0 {
		text = str(row.M[key[0]])
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	pairs := []string{}
	for _, name := range slices.Sorted(maps.Keys(p.names)) {
		pairs = append(pairs, name, p.names[name])
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

var claudeIDs = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// compare holds what the adapter wrote against the recording. IDs the adapter
// makes are others each time: the first that comes in the place of one stands
// for it from then on.
func (p *claudePlayer) compare(row claudeRow, m obj) bool {
	var plain obj
	_ = json.Unmarshal([]byte(agentLine(m)), &plain) // the types JSON has
	got := agentLine(object(claudeRecorded(plain)))
	then, now := claudeIDs.FindAllString(agentLine(row.M), -1), claudeIDs.FindAllString(got, -1)
	p.mu.Lock()
	for i := range min(len(then), len(now)) {
		if p.names[then[i]] == "" {
			p.names[then[i]] = now[i]
		}
	}
	p.mu.Unlock()
	if want := p.here(row); got != want {
		p.t.Errorf("the adapter wrote\n%s\nand not\n%s", clippedText(got, 1500), clippedText(want, 1500))
		return false
	}
	return true
}

// inspect checks after every line that no part of a conversation is there
// twice and that nothing goes away again or changes places.
func (p *claudePlayer) inspect(where string) bool {
	p.look.Lock()
	defer p.look.Unlock()
	p.a.mu.Lock()
	ids := slices.Sorted(maps.Keys(p.a.chats))
	p.a.mu.Unlock()
	for _, id := range ids {
		rec := httptest.NewRecorder()
		p.a.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/session/"+id+"/message", nil))
		var body struct{ Data []obj }
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
			p.t.Errorf("%s: messages: %d %s", where, rec.Code, rec.Body)
			return false
		}
		var shown []string
		parts := map[string]bool{}
		for _, m := range body.Data {
			shown = append(shown, str(m["id"]))
			for _, v := range rows(m["content"]) {
				part := object(v)
				key := cmp.Or(str(part["id"]), str(m["id"])+" "+str(part["type"])+" "+str(part["text"]))
				if parts[key] {
					p.t.Errorf("%s: twice in the conversation: %s", where, key)
					return false
				}
				parts[key] = true
			}
		}
		if len(slices.Compact(slices.Sorted(slices.Values(shown)))) != len(shown) {
			p.t.Errorf("%s: a message is there twice:\n%s", where, claudeOutline(body.Data))
			return false
		}
		rest := shown
		for _, before := range p.last[id] {
			at := slices.Index(rest, before)
			if at < 0 {
				p.t.Errorf("%s: message %s has gone or moved: %q before, %q now", where, before, p.last[id], shown)
				return false
			}
			rest = rest[at+1:]
		}
		p.last[id] = shown
	}
	return true
}

// One chat as people use it, over two processes: a plan and tools side by side,
// changes that are approved once and for the session, a command that is refused,
// a question, a message that joins, a stop, a command left behind, a
// summary, a model server that is busy and one that refuses.
func TestRecordedClaudeWork(t *testing.T) {
	var busy sync.Once
	c := startRecordedClaude(t, "claude-code-2.1.357-work.jsonl", `{"permissions":{"allow":["Bash(sleep *)"]}}`, func(user string, step int) []obj {
		word := strings.Fields(user)[1]
		if word == "busy" {
			refused := false
			if busy.Do(func() { refused = true }); refused {
				return []obj{{"status": 529, "error": "overloaded_error"}}
			}
		}
		steps := map[string][][]obj{
			"work": {
				{claudeThinks("I will look first."), claudeSays("Let me look."), claudeCalls("TaskCreate", obj{"subject": "Read the files", "description": "All"}),
					claudeCalls("TaskCreate", obj{"subject": "Change them", "description": "One"}), claudeCalls("Bash", obj{"command": "echo hi; cat README.md", "description": "Look around"})},
				{claudeCalls("TaskUpdate", obj{"taskId": "1", "status": "completed"}), claudeCalls("Read", obj{"file_path": "README.md"})},
				{claudeCalls("Edit", obj{"file_path": "README.md", "old_string": "a line", "new_string": "a better line"})},
				{claudeCalls("Write", obj{"file_path": "src/one.txt", "content": "one\n"})},
				{claudeCalls("Write", obj{"file_path": "src/two.txt", "content": "two\n"})},
			},
			"refuse": {{claudeCalls("Bash", obj{"command": "cd src && ls", "description": "Go there"}), claudeCalls("Bash", obj{"command": "make install", "description": "Install it"})}},
			"ask": {{claudeCalls("AskUserQuestion", obj{"questions": []obj{
				{"question": "Which color?", "header": "Color", "multiSelect": false, "options": []obj{{"label": "Red", "description": "Warm"}, {"label": "Blue", "description": "Cold"}}},
				{"question": "Which sizes?", "header": "Size", "multiSelect": true, "options": []obj{{"label": "S", "description": "Small"}, {"label": "L", "description": "Large"}}}}})}},
			"slow":   {{claudeSays("First part."), {"wait": 700 * time.Millisecond}, claudeSays("Second part.")}},
			"hold":   {{claudeCalls("Bash", obj{"command": "sleep 1", "description": "Wait"})}},
			"sleep":  {{claudeSays("Starting."), claudeCalls("Bash", obj{"command": "sleep 30", "description": "Wait"})}},
			"behind": {{claudeCalls("Bash", obj{"command": "sleep 1; echo finished", "description": "Wait behind", "run_in_background": true})}},
			"broken": {{{"status": 400, "error": "invalid_request_error"}}},
		}[word]
		if step < len(steps) {
			return steps[step]
		}
		return []obj{claudeSays("Answer to " + word + ".")}
	})
	sid := c.create(claudeManual, "anthropic/haiku")

	c.send(sid, "msg_0000000000000000000000000a", "RUN work")
	edit := c.asked("permission.asked")
	if edit.Title != "파일 변경" || !slices.Equal(edit.Resources, []string{filepath.Join(c.work, "README.md")}) || edit.Message != "msg_fixture3" || edit.Call != "toolu_3_0" ||
		!slices.Equal(edit.Decisions, []string{"once", "always", "reject"}) || len(edit.SaveResources) != 1 || !strings.Contains(edit.SaveResources[0], claudeModeEffects["acceptEdits"]) {
		t.Errorf("request = %+v", edit)
	}
	if waits := agentLine(c.messages(sid)[3]); !strings.Contains(waits, `-a line\n+a better line\n`) {
		t.Errorf("the change is not shown before it is made: %s", waits)
	}
	c.reply(edit, AttentionReply{Action: "once"})
	c.reply(c.asked("permission.asked"), AttentionReply{Action: "always"})
	if how := c.ends(sid); how != "succeeded" || c.view(sid)["agent"] != "acceptEdits" {
		t.Errorf("the run %s, mode %v", how, c.view(sid)["agent"])
	}
	checkLiveMessages(t, c.p, c.work, sid, c.events)
	plans := eventsOf(c.events, "session.plan.updated")
	if got := agentLine(plans[len(plans)-1]); !strings.Contains(got, `[{"content":"Read the files","status":"completed"},{"content":"Change them","status":"pending"}]`) {
		t.Errorf("plan = %s", got)
	}
	last := c.messages(sid)[len(c.messages(sid))-1]
	if tokens := object(last["tokens"]); tokens["output"] != float64(40) || object(tokens["cache"])["read"] != float64(1000) || last["cost"] == nil {
		t.Errorf("usage = %v, cost %v", tokens, last["cost"])
	}

	c.mode(sid, claudeManual)
	c.send(sid, "msg_0000000000000000000000000b", "RUN refuse")
	// The shell is still where the command before went.
	install := c.asked("permission.asked")
	if src := filepath.Join(c.work, "src"); install.scopePaths.uncertain || !slices.Contains(install.scopePaths.paths, src) || !strings.Contains(install.Prompt, "\n폴더: "+src+"\n") {
		t.Errorf("a command that starts in %s: %+v", src, install)
	}
	c.reply(install, AttentionReply{Action: "reject"})
	c.ends(sid)

	c.send(sid, "msg_0000000000000000000000000c", "RUN ask")
	question := c.asked("form.created")
	if len(question.Fields) != 2 || question.Fields[0]["title"] != "Color" || question.Fields[1]["type"] != "multiselect" {
		t.Fatalf("question = %+v", question)
	}
	c.reply(question, AttentionReply{Action: "answer", Answers: obj{"q0": "Green", "q1": []any{"S", "L"}}})
	c.ends(sid)

	c.send(sid, "msg_0000000000000000000000000d", "RUN slow")
	c.sees("session.text.delta")
	c.send(sid, "msg_0000000000000000000000000e", "RUN joined")
	c.ends(sid)

	// One that comes while a tool runs is read with its result, in the same turn.
	c.send(sid, "msg_0000000000000000000000000f", "RUN hold")
	c.sees("session.tool.called")
	c.send(sid, "msg_00000000000000000000000010", "RUN along")
	c.ends(sid)

	c.send(sid, "msg_00000000000000000000000011", "RUN sleep")
	c.sees("session.tool.called")
	if _, err := c.call("POST", c.p.sessionPath(sid)+"/interrupt", nil); err != nil {
		t.Fatal(err)
	}
	if how := c.ends(sid); how != "interrupted" {
		t.Errorf("a stopped run %s", how)
	}

	c.run(sid, "msg_00000000000000000000000012", "RUN behind")
	job := func(e obj) string { return str(object(e["info"])["status"]) }
	if jobs := eventsOf(c.events, "experimental.job.updated"); len(jobs) == 0 || job(jobs[len(jobs)-1]) != "running" {
		t.Errorf("the command left behind = %v", jobs)
	}
	c.sees("session.execution.started") // by itself, as the command has ended
	if how := c.ends(sid); how != "succeeded" {
		t.Errorf("the run after the command %s", how)
	}
	if jobs := eventsOf(c.events, "experimental.job.updated"); job(jobs[len(jobs)-1]) != "completed" {
		t.Errorf("the command left behind = %v", jobs)
	}

	if _, err := c.call("POST", c.p.sessionPath(sid)+"/compact", nil); err != nil {
		t.Fatal(err)
	}
	if e := c.sees("session.compaction.ended"); e["reason"] != "manual" {
		t.Errorf("compaction = %v", e)
	}
	c.ends(sid)

	// Its process is closed, and the next message starts another.
	if _, err := c.call("DELETE", "/api/debug/location?location[directory]="+c.work, nil); err != nil {
		t.Fatal(err)
	}
	c.run(sid, "msg_00000000000000000000000013", "RUN busy")
	retry := eventsOf(c.events, "session.retry.scheduled")
	if len(retry) != 1 || retry[0]["attempt"] != float64(2) || object(retry[0]["error"])["type"] != "overloaded" {
		t.Errorf("retries = %v", retry)
	}
	c.send(sid, "msg_00000000000000000000000014", "RUN broken")
	if how := c.ends(sid); how != "failed" {
		t.Errorf("a refused run %s", how)
	}
	failure := object(eventsOf(c.events, "session.execution.failed")[0]["error"])
	if failure["statusCode"] != float64(400) || !strings.Contains(str(failure["message"]), "the fixture refuses") {
		t.Errorf("failure = %v", failure)
	}

	before := claudeOutline(c.messages(sid))
	c.restart()
	if after := claudeOutline(c.messages(sid)); after != before {
		t.Errorf("after a restart:\n%s\nbefore:\n%s", after, before)
	}
	if got := claudeIDs.ReplaceAllString(before, "(its own)"); got != claudeWorkOutline {
		t.Errorf("the conversation:\n%s", got)
	}
}

// A sub-agent that asks, a plan that is approved, a copy of the chat that goes
// its own way, and a copy of that after it was stopped at a question.
func TestRecordedClaudeAgents(t *testing.T) {
	var model *claudeFixture
	c := startRecordedClaude(t, "claude-code-2.1.357-agents.jsonl", `{}`, func(user string, step int) []obj {
		word := strings.Fields(user)[1]
		steps := map[string][][]obj{
			"agent": {{claudeSays("I send somebody."), claudeCalls("Agent", obj{"description": "Look around", "subagent_type": "general-purpose", "prompt": "RUN child"})}},
			"child": {{claudeSays("I am looking."), claudeCalls("Bash", obj{"command": "touch by-child", "description": "Leave a mark"})}},
			"plan": {{claudeCalls("Write", obj{"file_path": model.planFile(), "content": "# Plan\n\n1. Write a file\n"})}, {claudeCalls("ExitPlanMode", obj{})},
				{claudeCalls("Write", obj{"file_path": "planned.txt", "content": "done\n"})}},
			"stop": {{claudeSays("I will."), claudeCalls("Bash", obj{"command": "touch never", "description": "Leave a mark"})}},
		}[word]
		if step < len(steps) {
			return steps[step]
		}
		return []obj{claudeSays("Answer to " + word + ".")}
	}, func(m *claudeFixture) { model = m })
	sid := c.create(claudeManual, "anthropic/haiku")

	c.send(sid, "msg_0000000000000000000000000a", "RUN agent")
	request := c.asked("permission.asked")
	if request.Title != "shell" || !slices.Equal(request.Resources, []string{"touch by-child"}) || !strings.Contains(request.Prompt, "보조 에이전트: Look around") {
		t.Errorf("request = %+v", request)
	}
	if ends := eventsOf(c.events, "session.execution.succeeded"); len(ends) > 0 {
		t.Errorf("the run ended while the sub-agent works: %v", ends)
	}
	c.reply(request, AttentionReply{Action: "once"})
	if how := c.ends(sid); how != "succeeded" {
		t.Errorf("the run %s", how)
	}
	states := []string{}
	for _, e := range eventsOf(c.events, "session.subagent.updated") {
		for _, v := range rows(e["agents"]) {
			states = append(states, str(e["assistantMessageID"])+" "+str(object(v)["name"])+" "+str(object(v)["status"]))
		}
	}
	if states = slices.Compact(states); !slices.Equal(states, []string{"msg_fixture1 Look around running", "msg_fixture1 Look around succeeded"}) {
		t.Errorf("the sub-agent was %q", states)
	}

	c.mode(sid, claudePlan)
	c.send(sid, "msg_0000000000000000000000000b", "RUN plan")
	plan := c.asked("form.created")
	if plan.Title != "계획 승인" || !strings.HasPrefix(plan.Prompt, "계획:\n    # Plan\n    \n    1. Write a file\nplanFilePath: ") {
		t.Fatalf("plan = %+v", plan)
	}
	c.reply(plan, AttentionReply{Action: "answer", Answers: obj{"next": claudeGoManual}})
	c.reply(c.asked("permission.asked"), AttentionReply{Action: "once"})
	if how := c.ends(sid); how != "succeeded" || c.view(sid)["agent"] != claudeManual {
		t.Errorf("the plan %s, mode %v", how, c.view(sid)["agent"])
	}

	before := claudeOutline(c.messages(sid))
	fork := c.fork(sid)
	if got := claudeOutline(c.messages(fork)); got != before {
		t.Errorf("a copy before its first message:\n%s\nof:\n%s", got, before)
	}
	c.run(fork, "msg_0000000000000000000000000c", "RUN forked")
	copied := claudeOutline(c.messages(fork))
	if rest, ok := strings.CutPrefix(copied, before); !ok || rest != "user msg_0000000000000000000000000c RUN forked\nassistant msg_fixture10 [text Answer to forked. <nil>]\n" {
		t.Errorf("a copy after its first message:\n%s", copied)
	}

	c.send(fork, "msg_0000000000000000000000000d", "RUN stop")
	c.asked("permission.asked")
	if _, err := c.call("POST", c.p.sessionPath(fork)+"/interrupt", obj{}); err != nil {
		t.Fatal(err)
	}
	if how := c.ends(fork); how != "interrupted" {
		t.Errorf("the stopped run %s", how)
	}
	if open, err := c.p.attentionRequests(t.Context()); err != nil || len(open) != 0 || c.exists("never") {
		t.Errorf("after the stop: %v, %v", open, err)
	}
	stopped := claudeOutline(c.messages(fork))
	if rest, ok := strings.CutPrefix(stopped, copied); !ok || rest != "user msg_0000000000000000000000000d RUN stop\nassistant msg_fixture11 [text I will. <nil>] [tool Bash error] error Step interrupted\n" {
		t.Errorf("the stopped chat:\n%s", stopped)
	}
	second := c.fork(fork)
	c.run(second, "msg_0000000000000000000000000e", "RUN again")
	again := claudeOutline(c.messages(second))
	if rest, ok := strings.CutPrefix(again, stopped); !ok || rest != "user msg_0000000000000000000000000e RUN again\nassistant msg_fixture12 [text Answer to again. <nil>]\n" {
		t.Errorf("a copy of the stopped chat:\n%s", again)
	}

	c.restart()
	for id, want := range map[string]string{sid: before, fork: stopped, second: again} {
		if got := claudeOutline(c.messages(id)); got != want {
			t.Errorf("after a restart:\n%s\nbefore:\n%s", got, want)
		}
	}
	if before != claudeAgentsOutline {
		t.Errorf("the conversation:\n%s", before)
	}
}

const claudeAgentsOutline = `user msg_0000000000000000000000000a RUN agent
assistant msg_fixture1 [text I send somebody. <nil>] [tool Agent completed]
assistant msg_fixture2 [text Answer to agent. <nil>]
assistant msg_fixture5 [text Answer to agent. <nil>]
user msg_0000000000000000000000000b RUN plan
assistant msg_fixture6 [tool Write completed]
assistant msg_fixture7 [tool ExitPlanMode completed]
assistant msg_fixture8 [tool Write completed]
assistant msg_fixture9 [text Answer to plan. <nil>]
`

const claudeWorkOutline = `user msg_0000000000000000000000000a RUN work
assistant msg_fixture1 [reasoning I will look first. <nil>] [text Let me look. <nil>] [tool TaskCreate completed] [tool TaskCreate completed] [tool Bash completed]
assistant msg_fixture2 [tool TaskUpdate completed] [tool Read completed]
assistant msg_fixture3 [tool Edit completed]
assistant msg_fixture4 [tool Write completed]
assistant msg_fixture5 [tool Write completed]
assistant msg_fixture6 [text Answer to work. <nil>]
user msg_0000000000000000000000000b RUN refuse
assistant msg_fixture7 [tool Bash completed] [tool Bash error]
assistant msg_fixture8 [text Answer to refuse. <nil>]
user msg_0000000000000000000000000c RUN ask
assistant msg_fixture9 [tool AskUserQuestion completed]
assistant msg_fixture10 [text Answer to ask. <nil>]
user msg_0000000000000000000000000d RUN slow
assistant msg_fixture11 [text First part. <nil>] [text Second part. <nil>]
user msg_0000000000000000000000000e RUN joined
assistant msg_fixture12 [text Answer to joined. <nil>]
user msg_0000000000000000000000000f RUN hold
assistant msg_fixture13 [tool Bash completed]
user msg_00000000000000000000000010 RUN along
assistant msg_fixture14 [text Answer to along. <nil>]
user msg_00000000000000000000000011 RUN sleep
assistant msg_fixture15 [text Starting. <nil>] [tool Bash error] error Step interrupted
user msg_00000000000000000000000012 RUN behind
assistant msg_fixture16 [tool Bash completed]
assistant msg_fixture17 [text Answer to behind. <nil>]
assistant msg_fixture18 [text Answer to behind. <nil>]
compaction (its own)
user msg_00000000000000000000000013 RUN busy
assistant msg_fixture21 [text Answer to busy. <nil>]
user msg_00000000000000000000000014 RUN broken
assistant (its own) error API Error: 400 the fixture refuses
`
