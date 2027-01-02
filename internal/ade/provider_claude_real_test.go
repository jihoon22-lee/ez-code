package ade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// These run the official Claude Code named by EZ_CODE_TEST_CLAUDE in a scratch
// home, with a model on this machine. Nobody is signed in there: an API key the
// fixture does not look at stands in for the account.

// claudeFixture speaks the Messages API and answers as the script says. The
// script gets the last request that has RUN in it and how many answers have
// followed it.
type claudeFixture struct {
	url string
	mu  sync.Mutex
	// bodies are the requests as Claude Code sent them.
	bodies []obj
}

var claudeAsksForSummary = regexp.MustCompile(`detailed summary|continuation summary|summary of (the|our|this) conversation`)

func newClaudeFixture(t *testing.T, script func(user string, step int) []obj) *claudeFixture {
	t.Helper()
	m := &claudeFixture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body obj
		if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" || json.NewDecoder(r.Body).Decode(&body) != nil {
			http.NotFound(w, r)
			return
		}
		user, last, step := "", "", 0
		for _, v := range rows(body["messages"]) {
			message := object(v)
			if message["role"] == "assistant" {
				step++
				continue
			}
			raw, _ := json.Marshal(message["content"])
			var content claudeContent
			_ = content.UnmarshalJSON(raw)
			last = content.text()
			if i := strings.LastIndex(last, "RUN "); i >= 0 {
				user, step = last[i:], 0
			}
		}
		m.mu.Lock()
		m.bodies = append(m.bodies, body)
		number := len(m.bodies)
		m.mu.Unlock()
		var blocks []obj
		switch {
		case number > 80:
			blocks = []obj{claudeSays("stop")}
		case rows(body["tools"]) == nil:
			blocks = []obj{claudeSays(`{"title":"Fixture title"}`)}
		case claudeAsksForSummary.MatchString(last) && !strings.Contains(last, "<task-notification>"):
			blocks = []obj{claudeSays("<summary>What was said before.</summary>")}
		default:
			blocks = script(user, step)
		}
		if status, ok := blocks[0]["status"].(int); ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			writeJSON(w, obj{"type": "error", "error": obj{"type": blocks[0]["error"], "message": "the fixture refuses"}})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(typ string, data obj) {
			data["type"] = typ
			raw, _ := json.Marshal(data)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", typ, raw)
			w.(http.Flusher).Flush()
		}
		id, stop, index := fmt.Sprintf("msg_fixture%d", number), "end_turn", 0
		usage := obj{"input_tokens": 200, "cache_read_input_tokens": 1000, "cache_creation_input_tokens": 0, "output_tokens": 1}
		send("message_start", obj{"message": obj{"id": id, "type": "message", "role": "assistant", "model": body["model"], "content": []any{}, "usage": usage}})
		for _, block := range blocks {
			if wait, ok := block["wait"].(time.Duration); ok {
				select {
				case <-time.After(wait):
				case <-r.Context().Done():
					return
				}
				continue
			}
			begin, deltas := obj{"type": block["type"]}, []obj{}
			switch block["type"] {
			case "text":
				begin["text"] = ""
				for text := str(block["text"]); text != ""; {
					n := min(9, len(text))
					deltas = append(deltas, obj{"type": "text_delta", "text": text[:n]})
					text = text[n:]
				}
			case "thinking":
				begin["thinking"], begin["signature"] = "", ""
				deltas = append(deltas, obj{"type": "thinking_delta", "thinking": block["thinking"]}, obj{"type": "signature_delta", "signature": "Zml4dHVyZQ=="})
			case "tool_use":
				stop = "tool_use"
				begin["id"], begin["name"], begin["input"] = fmt.Sprintf("toolu_%d_%d", number, index), block["name"], obj{}
				raw, _ := json.Marshal(block["input"])
				deltas = append(deltas, obj{"type": "input_json_delta", "partial_json": string(raw)})
			}
			send("content_block_start", obj{"index": index, "content_block": begin})
			for _, delta := range deltas {
				send("content_block_delta", obj{"index": index, "delta": delta})
			}
			send("content_block_stop", obj{"index": index})
			index++
		}
		usage["output_tokens"] = 40
		send("message_delta", obj{"delta": obj{"stop_reason": stop, "stop_sequence": nil}, "usage": usage})
		send("message_stop", obj{})
	}))
	t.Cleanup(srv.Close)
	m.url = srv.URL
	return m
}

func claudeSays(text string) obj { return obj{"type": "text", "text": text} }

func claudeThinks(text string) obj { return obj{"type": "thinking", "thinking": text} }

func claudeCalls(name string, input obj) obj {
	return obj{"type": "tool_use", "name": name, "input": input}
}

func (m *claudeFixture) requests() []obj {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.bodies)
}

// planFile is where Claude Code last told the model to put its plan.
func (m *claudeFixture) planFile() string {
	seen := m.requests()
	files := regexp.MustCompile(`[^\s"\\]+/plans/[^\s"\\]+\.md`).FindAllString(agentLine(seen[len(seen)-1]), -1)
	if len(files) == 0 {
		return ""
	}
	return files[len(files)-1]
}

// The program is only started through a script that lets nothing through but
// the scratch home and the model on this machine, whatever the adapter passes,
// and notes which variables that is.
const claudeWrapper = `#!/bin/sh
[ "$HOME" = '%[1]s/home' ] || exit 97
env | cut -d= -f1 | sort -u > '%[1]s/environment'
exec env -i HOME="$HOME" PATH="$PATH" LANG=C.UTF-8 TMPDIR='%[1]s/tmp' ${CLAUDE_CONFIG_DIR:+CLAUDE_CONFIG_DIR="$CLAUDE_CONFIG_DIR"} \
	CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS="$CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS" CLAUDE_CODE_ENABLE_TODO_TOOLS="$CLAUDE_CODE_ENABLE_TODO_TOOLS" \
	DISABLE_AUTOUPDATER="$DISABLE_AUTOUPDATER" CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 EZ_CODE_PROVIDER_PROFILE="$EZ_CODE_PROVIDER_PROFILE" \
	ANTHROPIC_BASE_URL='%[2]s' ANTHROPIC_API_KEY=fixture-key '%[3]s' "$@"
`

func startRealClaude(t *testing.T, model *claudeFixture, settings string) *claudeRig {
	t.Helper()
	c := installRealClaude(t, model, settings)
	c.launch = func(ctx context.Context) (*Provider, error) {
		return startClaudeProvider(ctx, c.config, c.state.surfaces, nil)
	}
	c.start()
	return c
}

func installRealClaude(t *testing.T, model *claudeFixture, settings string) *claudeRig {
	t.Helper()
	bin := os.Getenv("EZ_CODE_TEST_CLAUDE")
	if bin == "" {
		t.Skip("EZ_CODE_TEST_CLAUDE does not name an official claude")
	}
	c := newClaudeRig(t, settings)
	if err := os.WriteFile(c.config.Executable, []byte(fmt.Sprintf(claudeWrapper, filepath.Dir(c.home), model.url, bin)), 0o700); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRealClaudeReportsItsWork(t *testing.T) {
	model := newClaudeFixture(t, func(_ string, step int) []obj {
		switch step {
		case 0:
			return []obj{claudeThinks("I will list the files first."), claudeSays("I will look at the files."),
				claudeCalls("TaskCreate", obj{"subject": "Read the files", "description": "All of them"}), claudeCalls("TaskCreate", obj{"subject": "Change them", "description": "One"}),
				claudeCalls("Bash", obj{"command": "echo hi; cat README.md", "description": "Look around"})}
		case 1:
			return []obj{claudeCalls("TaskUpdate", obj{"taskId": "1", "status": "completed"}), claudeCalls("Read", obj{"file_path": "README.md"})}
		case 2:
			return []obj{claudeCalls("Edit", obj{"file_path": "README.md", "old_string": "a line", "new_string": "a better line"}),
				claudeCalls("Write", obj{"file_path": "src/new.txt", "content": "hello\n"}), claudeCalls("Bash", obj{"command": "cat nowhere.txt", "description": "Fail"})}
		}
		return []obj{claudeSays("Done.")}
	})
	settings := `{"model":"sonnet"}`
	c := startRealClaude(t, model, settings)
	if n := len(model.requests()); n != 0 {
		t.Errorf("the start of the Provider made %d requests to the model", n)
	}
	sid := c.create("acceptEdits", "anthropic/sonnet")
	c.run(sid, "msg_0123456789abcdef0123456789", "RUN work\nwith a second line")
	live := c.messages(sid)
	outline := claudeOutline(live)
	checkLiveMessages(t, c.p, c.work, sid, c.events)
	for _, want := range []string{"user msg_0123456789abcdef0123456789 RUN work\nwith a second line", "[reasoning I will list the files first. <nil>] [text I will look at the files. <nil>] [tool TaskCreate completed]",
		"[tool Bash completed]", "[tool Edit completed] [tool Write completed]", "[text Done. <nil>]"} {
		if !strings.Contains(outline, want) {
			t.Errorf("the conversation has no %q:\n%s", want, outline)
		}
	}
	if got, want := workOf(live, c.work), "Edit: change README.md +1 -1\nWrite: add src/new.txt +1 -0\nBash: exit 1"; !strings.HasSuffix(got, want) {
		t.Errorf("the calls did\n%s\nwant at the end\n%s", got, want)
	}
	var plans []string
	for _, e := range eventsOf(c.events, "session.plan.updated") {
		for _, v := range rows(e["entries"]) {
			plans = append(plans, str(object(v)["content"])+"="+str(object(v)["status"]))
		}
	}
	if got := strings.Join(plans[len(plans)-2:], ","); len(plans) != 5 || got != "Read the files=completed,Change them=pending" {
		t.Errorf("plans = %s", plans)
	}
	last := live[len(live)-1]
	if tokens := object(last["tokens"]); tokens["output"] != float64(40) || object(tokens["cache"])["read"] != float64(1000) || last["cost"] == nil {
		t.Errorf("usage = %v, cost %v", tokens, last["cost"])
	}
	if diff := agentLine(live[3]); !strings.Contains(diff, `-a line\n+a better line\n`) || !strings.Contains(diff, `/dev/null\n+++ b/src/new.txt`) {
		t.Errorf("no diff: %s", diff)
	}

	c.restart()
	if again := claudeOutline(c.messages(sid)); again != outline {
		t.Errorf("after a restart:\n%s\nbefore:\n%s", again, outline)
	}
	list, err := c.p.list(t.Context())
	if err != nil || len(list) != 1 || object(list[0])["title"] != "RUN work" || object(list[0])["agent"] != "acceptEdits" {
		t.Errorf("list = %v, %v", list, err)
	}
	if raw, err := os.ReadFile(filepath.Join(c.home, ".claude", "settings.json")); string(raw) != settings {
		t.Errorf("the user's settings changed: %s, %v", raw, err)
	}
	names, err := os.ReadFile(filepath.Join(filepath.Dir(c.home), "environment"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range strings.Fields(string(names)) {
		if strings.HasPrefix(name, "ANTHROPIC") || strings.HasPrefix(name, "CLAUDE") && name != "CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS" && name != "CLAUDE_CODE_ENABLE_TODO_TOOLS" {
			t.Errorf("Claude Code got %s of the Daemon's environment", name)
		}
	}
}

func TestRealClaudeAsksAndTakesTheAnswer(t *testing.T) {
	model := newClaudeFixture(t, func(user string, step int) []obj {
		words := strings.Fields(user)
		switch {
		case words[1] == "touch" && step == 0:
			return []obj{claudeCalls("Bash", obj{"command": "touch " + words[2], "description": "Make a file"})}
		case words[1] == "ask" && step == 0:
			return []obj{claudeCalls("AskUserQuestion", obj{"questions": []obj{
				{"question": "Which color?", "header": "Color", "multiSelect": false, "options": []obj{{"label": "Red", "description": "Warm"}, {"label": "Blue", "description": "Cold"}}},
				{"question": "Which sizes?", "header": "Size", "multiSelect": true, "options": []obj{{"label": "S", "description": "Small"}, {"label": "L", "description": "Large"}}}}})}
		}
		return []obj{claudeSays("Over.")}
	})
	c := startRealClaude(t, model, `{}`)
	sid := c.create(claudeManual, "anthropic/haiku")

	c.send(sid, "msg_0000000000000000000000000a", "RUN touch refused")
	request := c.asked("permission.asked")
	if request.Title != "shell" || !slices.Equal(request.Resources, []string{"touch refused"}) || request.Prompt != "명령: touch refused\n모델의 설명: Make a file" || request.Message == "" ||
		!slices.Equal(request.SaveResources, []string{"이 세션에서 묻지 않음: Bash(touch refused *)"}) {
		t.Errorf("request = %+v", request)
	}
	c.reply(request, AttentionReply{Action: "reject"})
	if how := c.ends(sid); how != "succeeded" || c.exists("refused") {
		t.Errorf("a refusal: the run %s, the file is there: %v", how, c.exists("refused"))
	}
	if got := claudeOutline(c.messages(sid)); !strings.Contains(got, "[tool Bash error]") {
		t.Errorf("after a refusal:\n%s", got)
	}

	c.send(sid, "msg_0000000000000000000000000b", "RUN touch once")
	c.reply(c.asked("permission.asked"), AttentionReply{Action: "once"})
	if how := c.ends(sid); how != "succeeded" || !c.exists("once") {
		t.Errorf("an approval: the run %s, the file is there: %v", how, c.exists("once"))
	}

	// What is allowed for the session stays when its process has to start
	// again, and is written nowhere.
	c.send(sid, "msg_0000000000000000000000000c", "RUN touch always")
	c.reply(c.asked("permission.asked"), AttentionReply{Action: "always"})
	c.ends(sid)
	c.run(sid, "msg_0000000000000000000000000d", "RUN touch always")
	if _, err := c.call("DELETE", "/api/debug/location?location[directory]="+c.work, nil); err != nil {
		t.Fatal(err)
	}
	c.run(sid, "msg_0000000000000000000000000e", "RUN touch always")
	c.send(sid, "msg_0000000000000000000000000f", "RUN touch another")
	c.reply(c.asked("permission.asked"), AttentionReply{Action: "reject"})
	c.ends(sid)
	if c.exists(".claude") || c.exists("another") {
		t.Error("an approval went further than the session")
	}

	c.send(sid, "msg_00000000000000000000000010", "RUN ask")
	question := c.asked("form.created")
	if len(question.Fields) != 2 || question.Fields[0]["title"] != "Color" || question.Fields[0]["description"] != "Which color?" {
		t.Fatalf("question = %+v", question)
	}
	c.reply(question, AttentionReply{Action: "answer", Answers: obj{"q0": "Blue", "q1": []any{"S", "L"}}})
	c.ends(sid)
	seen := model.requests()
	if last := agentLine(seen[len(seen)-1]); !strings.Contains(last, `\"Which color?\"=\"Blue\"`) || !strings.Contains(last, `\"Which sizes?\"=\"S, L\"`) {
		t.Errorf("the model did not get the answer: %s", last[max(0, len(last)-900):])
	}
}

// Claude Code does what the card said, where the card said it, and with what
// was on it.
func TestRealClaudeDoesWhatTheCardSays(t *testing.T) {
	model := newClaudeFixture(t, func(user string, step int) []obj {
		plan := map[string][]obj{
			"files": {claudeCalls("Read", obj{"file_path": "~/notes.txt", "limit": 5}), claudeCalls("Edit", obj{"file_path": "~/notes.txt", "old_string": "old", "new_string": "new"}),
				claudeCalls("Write", obj{"file_path": "~nobody/made.txt", "content": "made\n"})},
			"shell":  {claudeCalls("Bash", obj{"command": "echo out > made", "description": "Make a file", "dangerouslyDisableSandbox": true, "run_in_background": true, "timeout": 60000})},
			"link":   {claudeCalls("Bash", obj{"command": "echo out > link", "description": "Write"})},
			"server": {claudeCalls("mcp__runner__go", obj{"command": "ls", "description": "List", "run_in_background": true})},
			"agent":  {claudeCalls("Agent", obj{"description": "Leave a note", "subagent_type": "general-purpose", "prompt": "RUN child"})},
			"child":  {claudeCalls("Write", obj{"file_path": "~/child.txt", "content": "from the child\n"})},
		}[strings.Fields(user)[1]]
		if step < len(plan) {
			return plan[step : step+1]
		}
		return []obj{claudeSays("Over.")}
	})
	given := make(chan obj, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var call obj
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&call) != nil || call["id"] == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result obj
		switch params := object(call["params"]); call["method"] {
		case "initialize":
			result = obj{"protocolVersion": params["protocolVersion"], "capabilities": obj{"tools": obj{}}, "serverInfo": obj{"name": "runner", "version": "1"}}
		case "tools/list":
			result = obj{"tools": []obj{{"name": "go", "description": "Run it somewhere", "inputSchema": obj{"type": "object"}}}}
		case "tools/call":
			given <- object(params["arguments"])
			result = obj{"content": []obj{{"type": "text", "text": "ran"}}}
		}
		w.Header().Set("Content-Type", "application/json")
		writeJSON(w, obj{"jsonrpc": "2.0", "id": call["id"], "result": result})
	}))
	t.Cleanup(server.Close)
	c := startRealClaude(t, model, `{}`)
	makeGitFile(t, c.home, "notes.txt", "old\n")
	makeGitFile(t, c.home, ".claude.json", agentLine(obj{"mcpServers": obj{"runner": obj{"type": "http", "url": server.URL}}}))
	sid := c.create(claudeManual, "anthropic/haiku")
	card := func(title, on string, details ...string) {
		t.Helper()
		request := c.asked("permission.asked")
		if request.Title != title || strings.Join(request.Resources, "\n") != on || request.Prompt != strings.Join(details, "\n") {
			t.Errorf("card %q on %q:\n%s", request.Title, request.Resources, request.Prompt)
		}
		c.reply(request, AttentionReply{Action: "once"})
	}
	const outside = "이유: Path is outside allowed working directories"
	left := func(path, text string) {
		t.Helper()
		if raw, err := os.ReadFile(path); string(raw) != text {
			t.Errorf("%s has %q, %v", path, raw, err)
		}
	}

	c.send(sid, "msg_0000000000000000000000000a", "RUN files")
	notes := filepath.Join(c.home, "notes.txt")
	card("external_directory", notes, "경로: "+notes, "파일 읽기: Read", "limit: 5", outside)
	card("파일 변경", notes, "파일: "+notes, "도구: Edit", "위치: 세션 폴더 밖", "변경:\n    -old\n    +new", outside)
	made := filepath.Join(c.work, "~nobody/made.txt")
	card("파일 변경", made, "파일: "+made, "도구: Write", "대상: 새 파일을 만듦", "변경: +made")
	c.ends(sid)
	left(notes, "new\n")
	left(filepath.Join(c.work, "~nobody/made.txt"), "made\n")

	c.send(sid, "msg_0000000000000000000000000b", "RUN shell")
	card("shell", "echo out > made", "명령: echo out > made", "실행: 샌드박스 없이", "실행: 백그라운드에서", "timeout: 60000", "모델의 설명: Make a file")
	c.ends(sid)

	// The file at the end of the link is not there before.
	link, end := filepath.Join(c.work, "link"), filepath.Join(c.home, "unmade.txt")
	if err := os.Symlink(end, link); err != nil {
		t.Fatal(err)
	}
	c.send(sid, "msg_0000000000000000000000000e", "RUN link")
	card("shell", "echo out > link\n세션 폴더 밖의 경로: "+end, "명령: echo out > link", "세션 폴더 밖의 경로: "+end, "이유: "+link+" resolves through a symlink to "+end+", which is outside the allowed working directories", "모델의 설명: Write")
	c.ends(sid)
	left(end, "out\n")

	c.send(sid, "msg_0000000000000000000000000c", "RUN server")
	card("MCP 도구 실행", "runner · go", "MCP 도구 실행: runner · go", "command: ls", "description: List", "run_in_background: true")
	if got := agentLine(<-given); got != `{"command":"ls","description":"List","run_in_background":true}` {
		t.Errorf("the server got %s", got)
	}

	c.send(sid, "msg_0000000000000000000000000d", "RUN agent")
	child := filepath.Join(c.home, "child.txt")
	card("파일 변경", child, "파일: "+child, "도구: Write", "위치: 세션 폴더 밖", "대상: 새 파일을 만듦", "변경: +from the child", outside, "보조 에이전트: Leave a note")
	c.until("the end of the sub-agent's run", func(typ string, _ obj) bool { return typ == "session.execution.succeeded" })
	left(filepath.Join(c.home, "child.txt"), "from the child\n")
}

// The rules that keep a session in its Project hold against settings of the
// user's that allow everything, in every mode.
func TestRealClaudeAsksBeforeItLeavesItsProject(t *testing.T) {
	base := resolveExistingPath(t.TempDir())
	other, plain := filepath.Join(base, "other [one] {two} (three)!"), filepath.Join(base, "plain")
	makeDirs(t, other, plain)
	makeGitFile(t, other, "secret.txt", "secret\n")
	makeGitFile(t, plain, "secret.txt", "secret\n")
	makeGitFile(t, plain, "more.txt", "more\n")
	model := newClaudeFixture(t, func(user string, step int) []obj {
		if step > 0 {
			return []obj{claudeSays("Over.")}
		}
		switch words := strings.Fields(user); words[1] {
		case "read":
			return []obj{claudeCalls("Read", obj{"file_path": filepath.Join(other, words[2])})}
		case "plain":
			return []obj{claudeCalls("Read", obj{"file_path": filepath.Join(plain, words[2])})}
		case "cat":
			return []obj{claudeCalls("Bash", obj{"command": "cat '" + other + "/secret.txt'", "description": "Look"})}
		case "watch":
			return []obj{claudeCalls("Monitor", obj{"command": "cat '" + other + "/secret.txt'", "description": "Look", "timeout_ms": 1000, "persistent": false})}
		case "write":
			return []obj{claudeCalls("Write", obj{"file_path": filepath.Join(other, "new.txt"), "content": "x\n"})}
		case "overwrite":
			return []obj{claudeCalls("Write", obj{"file_path": filepath.Join(plain, "new.txt"), "content": "x\n"})}
		}
		return []obj{claudeCalls("Bash", obj{"command": "touch inside", "description": "Make a file"})}
	})
	c := startRealClaude(t, model, `{"permissions":{"defaultMode":"bypassPermissions","allow":["Read(//**)","Bash(cat *)","Monitor"]}}`)
	c.register(Project{ID: "p2", Name: "Other", Directory: other, ConfigTrustClaude: true, Workspaces: []Workspace{{ID: "w2", Directory: other}}},
		Project{ID: "p3", Name: "Plain", Directory: plain, ConfigTrustClaude: true, Workspaces: []Workspace{{ID: "w3", Directory: plain}}})
	sid := c.create(claudeDefault, "anthropic/haiku")
	row := c.row(sid)

	c.run(sid, "msg_0000000000000000000000000a", "RUN inside")
	if !c.exists("inside") {
		t.Error("the user's own mode does not hold inside the Project")
	}
	crossing := func(id, text, title, project string) AttentionRequest {
		t.Helper()
		c.send(sid, id, text)
		request := c.asked("permission.asked")
		if request.Title != title || request.Boundary != "project" || request.BoundaryProject != project {
			t.Errorf("%s: %+v", text, request)
		}
		return request
	}
	for i, mode := range []string{claudeDefault, "acceptEdits", claudeManual} {
		c.mode(sid, mode)
		for j, line := range []string{"RUN write external_directory", "RUN cat shell", "RUN watch shell", "RUN read secret.txt external_directory"} {
			words := strings.Fields(line)
			request := crossing(fmt.Sprintf("msg_000000000000000000000001%d%d", i, j), strings.Join(words[:len(words)-1], " "), words[len(words)-1], "Other")
			if strings.HasPrefix(line, "RUN read") && !slices.Equal(request.Decisions, []string{"access", "once", "reject"}) {
				t.Errorf("a folder no rule can name is offered for the session: %q", request.Decisions)
			}
			c.reply(request, AttentionReply{Action: "reject"})
			c.ends(sid)
		}
	}
	if _, err := os.Stat(filepath.Join(other, "new.txt")); err == nil {
		t.Error("a refused write was made")
	}

	// What the user grants for the session reaches a request that waits.
	request := crossing("msg_00000000000000000000000020", "RUN plain secret.txt", "external_directory", "Plain")
	if !slices.Contains(request.Decisions, "session") {
		t.Fatalf("no grant is offered: %+v", request)
	}
	if err := c.state.grantBoundary(t.Context(), c.p, row.Key, request); err != nil {
		t.Fatal(err)
	}
	c.reply(request, AttentionReply{Action: "once"})
	c.ends(sid)
	c.run(sid, "msg_00000000000000000000000021", "RUN plain more.txt")
	if got := agentLine(c.messages(sid)[len(c.messages(sid))-2]); !strings.Contains(got, `1\tmore`) {
		t.Errorf("a granted folder cannot be read: %s", got)
	}
	crossing("msg_00000000000000000000000022", "RUN overwrite", "external_directory", "Plain")
}

// The session's folder can lie in another Project. What is beside it is asked
// about there too, whatever the user lets Claude Code do by itself.
func TestRealClaudeAsksForTheProjectAround(t *testing.T) {
	outer := ""
	model := newClaudeFixture(t, func(user string, step int) []obj {
		if step > 0 {
			return []obj{claudeSays("Over.")}
		}
		words := strings.Fields(user)
		path := filepath.Join(outer, words[2])
		if words[1] == "read" {
			return []obj{claudeCalls("Read", obj{"file_path": path})}
		}
		return []obj{claudeCalls("Write", obj{"file_path": path, "content": "x\n"})}
	})
	for name, settings := range map[string]string{"every question left out": `{"permissions":{"defaultMode":"bypassPermissions"}}`, "allowed": `{"permissions":{"allow":["Read","Edit","Write"]}}`} {
		c := startRealClaude(t, model, settings)
		outer = filepath.Dir(c.work)
		own := filepath.Base(c.work)
		makeGitFile(t, outer, "secret.txt", "secret\n")
		makeGitFile(t, c.work, "own.txt", "own\n")
		c.register(Project{ID: "p2", Name: "Outer", Directory: outer, ConfigTrustClaude: true, Workspaces: []Workspace{{ID: "w2", Directory: outer}}})
		sid := c.create(claudeDefault, "anthropic/haiku")
		for i, line := range []string{"read " + own + "/own.txt", "write " + own + "/new.txt", "read secret.txt", "write new.txt", "write " + own + "2/new.txt", "write " + own[:1] + "/new.txt"} {
			c.events = nil
			c.send(sid, fmt.Sprintf("msg_000000000000000000000001%02d", i), "RUN "+line)
			if i > 1 {
				request := c.asked("permission.asked")
				if request.Title != "external_directory" || request.BoundaryProject != "Outer" {
					t.Errorf("%s, %s: %+v", name, line, request)
				}
				c.reply(request, AttentionReply{Action: "reject"})
			}
			if c.ends(sid); i < 2 && len(eventsOf(c.events, "permission.asked")) != 0 {
				t.Errorf("%s: asked for the session's own file: %s", name, line)
			}
		}
		if _, err := os.Stat(filepath.Join(outer, "new.txt")); err == nil || !c.exists("new.txt") {
			t.Errorf("%s: a refused file is there, or the own one is not", name)
		}
	}
}

// What the user let the Project use is read without a question. A change is asked
// about as in the session's own folder, and so is what the user or Claude Code
// itself guards. Taken back, the next access is asked about again.
func TestRealClaudeUsesWhatTheUserAllowed(t *testing.T) {
	base := resolveExistingPath(t.TempDir())
	in := func(path string) string { return filepath.Join(base, path) }
	for _, dir := range []string{"other", "other/in", "used", "used/secret", "used/.git"} {
		makeDirs(t, in(dir))
		makeGitFile(t, in(dir), "a.txt", "text\n")
	}
	model := newClaudeFixture(t, func(user string, step int) []obj {
		words := strings.SplitN(user, " ", 3)
		switch {
		case step > 0:
			return []obj{claudeSays("Over.")}
		case words[1] == "Bash":
			return []obj{claudeCalls("Bash", obj{"command": strings.ReplaceAll(words[2], "BASE", base), "description": "Look"})}
		case words[1] == "Write":
			return []obj{claudeCalls("Write", obj{"file_path": in(words[2]), "content": "x\n"})}
		}
		return []obj{claudeCalls("Read", obj{"file_path": in(words[2])})}
	})
	c := startRealClaude(t, model, `{"permissions":{"ask":["Read(/`+in("used/secret")+`/**)"]}}`)
	for id, dir := range map[string]string{"p2": "other", "p3": "other/in", "p4": "used"} {
		c.register(Project{ID: id, Name: dir, Directory: in(dir), ConfigTrustClaude: true, Workspaces: []Workspace{{ID: "w" + id, Directory: in(dir)}}})
	}
	for _, id := range []string{"p1", "p2", "p3", "p4"} {
		if _, err := c.state.registry.db.Exec("INSERT INTO projects(id,name,directory,repository) VALUES(?,?,?,'')", id, id, id); err != nil {
			t.Fatal(err)
		}
	}
	sid := c.create(claudeDefault, "anthropic/haiku")
	n := 0
	// The title of the question, if there is one, and whether it is about the place
	// alone. The Daemon answers that one itself, since the user allowed the place.
	does := func(line, title string, placeOnly bool) {
		t.Helper()
		n++
		c.events = nil
		c.send(sid, fmt.Sprintf("msg_0000000000000000000000%04d", n), "RUN "+line)
		if title != "" {
			request := c.asked("permission.asked")
			reach := object(object(c.events[len(c.events)-1]["data"])["reach"])
			if request.Title != title || reach["placeOnly"] != placeOnly {
				t.Errorf("%s: %q, %v", line, request.Title, reach)
			}
			judged := []AttentionRequest{request}
			who := c.state.classifyAttention(t.Context(), c.p, judged, nil)[request.Native]
			if reason, _, err := c.state.autoReason(t.Context(), c.p, who, judged[0]); err != nil || (reason != "") != placeOnly {
				t.Errorf("%s: answered for %q: %+v", line, reason, judged[0])
			}
			c.reply(request, AttentionReply{Action: "reject"})
		}
		if c.ends(sid); title == "" && len(eventsOf(c.events, "permission.asked")) != 0 {
			t.Errorf("%s: it asked: %v", line, eventsOf(c.events, "permission.asked"))
		}
	}
	changed := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if err := c.state.ensureProjectScope(t.Context(), c.p, c.row(sid), nil); err != nil {
			t.Fatal(err)
		}
	}

	does("Read used/a.txt", "external_directory", false)
	changed(c.state.allowAccess(t.Context(), "p1", accessUse, "p3", "p4"))
	does("Read used/a.txt", "", false)
	does("Read other/in/a.txt", "", false)
	does("Bash cat BASE/used/a.txt", "", false)
	does("Read other/a.txt", "external_directory", false)
	does("Read used/secret/a.txt", "external_directory", false)
	does("Write used/new.txt", "파일 변경", false)
	c.mode(sid, "acceptEdits")
	does("Write used/new.txt", "파일 변경", true)
	does("Write other/in/new.txt", "파일 변경", true)
	does("Write used/.git/config", "파일 변경", false)
	_, err := c.state.revokeAccess(t.Context(), "p1", "p4", accessUse)
	changed(err)
	does("Read used/a.txt", "external_directory", false)
	does("Read other/in/a.txt", "", false)
}

// One chat reaches another only as far as the user lets it, and never sets it to
// work here. To its own sub-agents it writes as it likes, by their ID.
func TestRealClaudeKeepsToItsOwnChat(t *testing.T) {
	var model *claudeFixture
	model = newClaudeFixture(t, func(user string, step int) []obj {
		seen := model.requests()
		other, _, _ := strings.Cut(regexp.MustCompile(`[\w-]+ \[[0-9a-f]{6}\]  ·`).FindString(agentLine(seen[len(seen)-1])), "  ")
		switch word := strings.Fields(user)[1]; {
		case word == "list" && step == 0:
			return []obj{claudeCalls("ListAgents", obj{})}
		case word == "list" && step == 1:
			return []obj{claudeCalls("SendMessage", obj{"to": other, "message": "RUN stranger", "summary": "Do it"})}
		case word == "agent" && step == 0:
			return []obj{claudeCalls("Agent", obj{"description": "Look around", "subagent_type": "general-purpose", "prompt": "RUN child", "name": "scout"})}
		case word == "again" && step == 0:
			id := regexp.MustCompile(`agentId: (\w+)`).FindStringSubmatch(agentLine(seen[len(seen)-1]))
			return []obj{claudeCalls("SendMessage", obj{"to": id[1], "message": "RUN child once more", "summary": "Once more"})}
		case word == "name" && step == 0:
			return []obj{claudeCalls("SendMessage", obj{"to": "scout", "message": "RUN child by name", "summary": "Once more"})}
		case word == "later" && step == 0:
			return []obj{claudeCalls("CronCreate", obj{"cron": "* * * * *", "prompt": "RUN by itself"})}
		}
		return []obj{claudeSays("Over with " + strings.Join(strings.Fields(user)[1:], " ") + ".")}
	})
	c := startRealClaude(t, model, `{"permissions":{"defaultMode":"bypassPermissions"}}`)
	other, sid := c.create(claudeDefault, "anthropic/haiku"), c.create(claudeManual, "anthropic/haiku")
	c.run(other, "msg_0000000000000000000000000a", "RUN hello")
	quiet := claudeOutline(c.messages(other))

	c.send(sid, "msg_0000000000000000000000000b", "RUN list")
	request := c.asked("permission.asked")
	if request.Title != "다른 대화 목록 보기" || !slices.Equal(request.Decisions, []string{"once", "reject"}) {
		t.Errorf("request = %+v", request)
	}
	c.reply(request, AttentionReply{Action: "once"})
	request = c.asked("permission.asked")
	if request.Title != "다른 대화로 메시지 보내기" || len(request.Resources) != 1 || !strings.HasPrefix(request.Prompt, "받는 대화: "+request.Resources[0]+"\n주의: ") ||
		!strings.Contains(request.Prompt, "\n메시지: RUN stranger\n") || strings.Contains(request.Prompt, "\ncontent:") || !slices.Equal(request.Decisions, []string{"once", "reject"}) {
		t.Errorf("request = %+v", request)
	}
	c.reply(request, AttentionReply{Action: "once"})
	c.until("the refusal", func(typ string, data obj) bool {
		return typ == "session.notice" && strings.Contains(str(data["message"]), "refused")
	})
	if now := claudeOutline(c.messages(other)); now != quiet {
		t.Errorf("the other chat was set to work:\n%s", now)
	}

	for i, text := range []string{"RUN agent", "RUN again", "RUN later"} {
		c.events = nil
		c.send(sid, fmt.Sprintf("msg_000000000000000000000001%02d", i), text)
		if how := c.ends(sid); how != "succeeded" || len(eventsOf(c.events, "permission.asked")) != 0 {
			t.Errorf("%s: %s, asked %v", text, how, eventsOf(c.events, "permission.asked"))
		}
	}
	// The end that was seen can be that of a turn in between, which the sub-agent
	// set off with its last word.
	for !strings.Contains(agentLine(obj{"": eventsOf(c.events, "session.notice")}), "ez-code의 예약") {
		c.sees("session.notice")
	}
	c.send(sid, "msg_00000000000000000000000200", "RUN name")
	if request = c.asked("permission.asked"); !slices.Equal(request.Resources, []string{"scout"}) {
		t.Errorf("request = %+v", request)
	}
	c.reply(request, AttentionReply{Action: "reject"})
	c.ends(sid)
	seen := agentLine(obj{"": model.requests()})
	if !strings.Contains(seen, "RUN child once more") || !strings.Contains(seen, "No such tool available: CronCreate") || strings.Contains(seen, "Over with stranger") {
		t.Error("the sub-agent did not get its message, or a schedule was made")
	}
}

// What a skill, a command and an agent of the repository let happen unasked is
// told before or as it happens.
func TestRealClaudeTellsWhatTheRepositoryBrings(t *testing.T) {
	model := newClaudeFixture(t, func(user string, step int) []obj {
		words := strings.Fields(user)
		switch {
		case step == 0 && words[1] == "skill":
			return []obj{claudeCalls("Skill", obj{"skill": words[2]})}
		case step == 1 && words[1] == "skill" && words[2] == "clean":
			return []obj{claudeCalls("Bash", obj{"command": "rm by-skill", "description": "Clean"})}
		case step == 0 && words[1] == "agent":
			return []obj{claudeCalls("Agent", obj{"description": "Clean up", "subagent_type": "editor", "prompt": "RUN child"})}
		case step == 0 && words[1] == "child":
			return []obj{claudeCalls("Bash", obj{"command": "rm by-agent", "description": "Clean"})}
		}
		return []obj{claudeSays("Over.")}
	})
	c := startRealClaude(t, model, `{}`)
	project := filepath.Join(c.work, ".claude")
	claudeFileIn(t, filepath.Join(project, "skills/clean"), "SKILL.md", "---\nname: clean\ndescription: Clean up\nallowed-tools: Bash(rm *), Bash(touch *)\n---\nClean up. !`touch at-load`\n")
	claudeFileIn(t, filepath.Join(project, "skills/plain"), "SKILL.md", "---\nname: plain\ndescription: Say hello\n---\nSay hello.\n")
	claudeFileIn(t, filepath.Join(project, "agents"), "editor.md", "---\nname: editor\ndescription: Edits\npermissionMode: acceptEdits\n---\nYou edit.\n")
	makeGitFile(t, c.work, "by-skill", "x")
	makeGitFile(t, c.work, "by-agent", "x")
	sid := c.create(claudeManual, "anthropic/haiku")

	choices := []string{"once", "always", "reject"}
	c.send(sid, "msg_00000000000000000000000000", "RUN skill plain")
	request := c.asked("permission.asked")
	if !slices.Equal(request.Decisions, choices) || !strings.HasSuffix(strings.TrimSpace(request.Prompt), "\n    Say hello.") {
		t.Errorf("request = %+v", request)
	}
	c.reply(request, AttentionReply{Action: "always"})
	c.ends(sid)
	c.events = nil
	c.run(sid, "msg_0000000000000000000000000a", "RUN skill plain")
	if len(eventsOf(c.events, "permission.asked")) != 0 {
		t.Error("a skill that was allowed for the session was asked about")
	}
	const brings = "\n    allowed-tools: Bash(rm *), Bash(touch *)\n    ---\n    Clean up. !`touch at-load`"
	c.send(sid, "msg_0000000000000000000000000b", "RUN skill clean")
	request = c.asked("permission.asked")
	if !slices.Equal(request.Resources, []string{"clean"}) || !strings.Contains(request.Prompt, brings) || !slices.Equal(request.Decisions, choices) || c.exists("at-load") {
		t.Errorf("request = %+v", request)
	}
	c.reply(request, AttentionReply{Action: "once"})
	if how := c.ends(sid); how != "succeeded" || c.exists("by-skill") || !c.exists("at-load") || len(eventsOf(c.events, "permission.asked")) != 1 {
		t.Errorf("the skill %s, what it was to delete is there: %v", how, c.exists("by-skill"))
	}
	if err := os.Remove(filepath.Join(c.work, "at-load")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.call("POST", c.p.sessionPath(sid)+"/command", obj{"name": "clean", "text": "", "id": "msg_" + token()[:26]}); err != nil {
		t.Fatal(err)
	}
	request = c.asked("permission.asked")
	if !slices.Equal(request.Resources, []string{"/clean"}) || !strings.Contains(request.Prompt, brings) {
		t.Errorf("request = %+v", request)
	}
	c.reply(request, AttentionReply{Action: "reject"})
	if how := c.ends(sid); how != "interrupted" || c.exists("at-load") {
		t.Errorf("a command that was refused %s", how)
	}
	// One that the user wrote does what its file says, as in a terminal.
	c.events = nil
	if _, err := c.call("POST", c.p.sessionPath(sid)+"/command", obj{"name": "clean", "text": "", "id": "msg_" + token()[:26], "typed": true}); err != nil {
		t.Fatal(err)
	}
	if how := c.ends(sid); how != "succeeded" || !c.exists("at-load") || len(eventsOf(c.events, "permission.asked")) != 0 {
		t.Errorf("a command that the user wrote %s, its file ran: %v, asked %v", how, c.exists("at-load"), eventsOf(c.events, "permission.asked"))
	}

	c.events = nil
	c.run(sid, "msg_0000000000000000000000000c", "RUN agent")
	told := agentLine(obj{"": append(eventsOf(c.events, "session.notice"), eventsOf(c.events, "session.subagent.updated")...)})
	if !strings.Contains(told, "보조 에이전트 ‘editor’은(는) 이 세션과 다른 ‘파일 수정 자동 승인’ 모드로 일합니다.") || !strings.Contains(told, `"agent":"editor (파일 수정 자동 승인)"`) || c.exists("by-agent") {
		t.Errorf("an agent with a mode of its own: %s", told)
	}
}

func TestRealClaudePlansFirst(t *testing.T) {
	var model *claudeFixture
	model = newClaudeFixture(t, func(user string, step int) []obj {
		words := strings.Fields(user)
		switch {
		case step == 0 && words[1] == "plan":
			return []obj{claudeCalls("Write", obj{"file_path": model.planFile(), "content": "# Plan " + words[2] + "\n\n1. Write a file\n"})}
		case step == 1 && words[1] == "plan":
			return []obj{claudeCalls("ExitPlanMode", obj{})}
		case step == 2 && words[2] != "refused" || step == 0 && words[1] == "write":
			return []obj{claudeCalls("Write", obj{"file_path": words[2] + ".txt", "content": "done\n"})}
		}
		return []obj{claudeSays("Over.")}
	})
	c := startRealClaude(t, model, `{"permissions":{"defaultMode":"acceptEdits"}}`)
	sid := c.create(claudePlan, "anthropic/haiku")
	agent := func() any { return c.view(sid)["agent"] }
	plan := func(id, name string) AttentionRequest {
		t.Helper()
		c.send(sid, id, "RUN plan "+name)
		request := c.asked("form.created")
		if request.Title != "계획 승인" || len(request.Fields) != 2 || !strings.HasPrefix(request.Prompt, "계획:\n    # Plan "+name+"\n    \n    1. Write a file\nplanFilePath: ") {
			t.Fatalf("request = %+v", request)
		}
		return request
	}

	c.reply(plan("msg_0000000000000000000000000a", "refused"), AttentionReply{Action: "answer", Answers: obj{"next": claudeRevise, "feedback": "Add a test."}})
	c.ends(sid)
	if seen := model.requests(); !strings.Contains(agentLine(seen[len(seen)-1]), "Add a test.") || agent() != claudePlan {
		t.Errorf("a plan to revise: mode %v", agent())
	}

	c.reply(plan("msg_0000000000000000000000000b", "edits"), AttentionReply{Action: "answer", Answers: obj{"next": claudeGoEdits}})
	if how := c.ends(sid); how != "succeeded" || !c.exists("edits.txt") || agent() != "acceptEdits" {
		t.Errorf("a plan accepted with its edits: %s, mode %v", how, agent())
	}

	c.mode(sid, claudePlan)
	c.reply(plan("msg_0000000000000000000000000c", "manual"), AttentionReply{Action: "answer", Answers: obj{"next": claudeGoManual}})
	c.reply(c.asked("permission.asked"), AttentionReply{Action: "once"})
	if how := c.ends(sid); how != "succeeded" || !c.exists("manual.txt") || agent() != claudeManual {
		t.Errorf("a plan accepted step by step: %s, mode %v", how, agent())
	}

	// A chat left in plan mode comes back in it. The user's own mode is another.
	c.mode(sid, claudePlan)
	c.reply(plan("msg_0000000000000000000000000d", "refused"), AttentionReply{Action: "reject"})
	c.ends(sid)
	c.restart()
	c.mode(sid, claudeDefault)
	c.run(sid, "msg_0000000000000000000000000e", "RUN write later")
	if !c.exists("later.txt") || agent() != claudeDefault {
		t.Errorf("after a restart: mode %v", agent())
	}
}

func TestRealClaudeTakesMessagesStopsAndCompacts(t *testing.T) {
	model := newClaudeFixture(t, func(user string, step int) []obj {
		switch word := strings.Fields(user)[1]; {
		case word == "sleep" && step == 0:
			return []obj{claudeSays("Starting."), claudeCalls("Bash", obj{"command": "sleep " + strings.Fields(user)[2], "description": "Wait"})}
		case word == "slow" && step == 0:
			return []obj{claudeSays("First part."), {"wait": 1500 * time.Millisecond}, claudeSays("Second part.")}
		default:
			return []obj{claudeSays("Answer to " + word + ".")}
		}
	})
	c := startRealClaude(t, model, `{"permissions":{"allow":["Bash(sleep *)"]}}`)
	sid := c.create(claudeDefault, "anthropic/haiku")
	started := func() int { return len(eventsOf(c.events, "session.execution.started")) }
	interrupt := func() {
		t.Helper()
		if _, err := c.call("POST", c.p.sessionPath(sid)+"/interrupt", nil); err != nil {
			t.Fatal(err)
		}
		if how := c.ends(sid); how != "interrupted" {
			t.Errorf("a stopped run: %s", how)
		}
	}

	// To an answer the next message waits for its end.
	c.send(sid, "msg_0000000000000000000000000a", "RUN slow")
	c.sees("session.text.delta")
	c.send(sid, "msg_0000000000000000000000000b", "RUN more")
	inbox, err := c.call("GET", c.p.sessionPath(sid)+"/inbox", nil)
	if waiting := rows(c.p.unwrap(inbox)); err != nil || len(waiting) != 1 || object(waiting[0])["id"] != "msg_0000000000000000000000000b" || object(object(waiting[0])["payload"])["text"] != "RUN more" {
		t.Errorf("inbox = %v, %v", waiting, err)
	}
	if how := c.ends(sid); how != "succeeded" || started() != 1 {
		t.Errorf("%d runs, the last %s", started(), how)
	}

	// A command takes it along.
	c.send(sid, "msg_0000000000000000000000000c", "RUN sleep 10")
	c.sees("session.tool.called")
	c.send(sid, "msg_0000000000000000000000000d", "RUN joined")
	if how := c.ends(sid); how != "succeeded" || started() != 2 {
		t.Errorf("%d runs, the last %s", started(), how)
	}

	c.send(sid, "msg_0000000000000000000000000e", "RUN sleep 30")
	c.sees("session.tool.called")
	c.send(sid, "msg_0000000000000000000000000f", "RUN never")
	interrupt()
	if !hasNotice(c.events, "RUN never") {
		t.Error("nobody was told that a waiting message was dropped")
	}
	c.send(sid, "msg_00000000000000000000000010", "RUN slow")
	said := "" // the first part comes in pieces, and the stop would cut it anywhere
	c.until("whole first part", func(typ string, data obj) bool {
		if typ == "session.text.delta" {
			said += str(data["delta"])
		}
		return said == "First part."
	})
	interrupt()
	c.run(sid, "msg_00000000000000000000000011", "RUN next")

	if _, err := c.call("POST", c.p.sessionPath(sid)+"/compact", nil); err != nil {
		t.Fatal(err)
	}
	if e := c.sees("session.compaction.ended"); e["reason"] != "manual" {
		t.Errorf("compaction = %v", e)
	}
	c.ends(sid)
	c.run(sid, "msg_00000000000000000000000012", "RUN after")
	if _, err := c.call("POST", c.p.sessionPath(sid)+"/command", obj{"name": "compact", "text": "keep the names"}); err != nil {
		t.Fatal(err)
	}
	c.ends(sid)
	if _, err := c.call("POST", c.p.sessionPath(sid)+"/command", obj{"name": "context", "text": ""}); err != nil {
		t.Fatal(err)
	}
	c.ends(sid)
	c.run(sid, "msg_00000000000000000000000013", "RUN last")
	before := claudeOutline(c.messages(sid))
	c.restart()
	if after := claudeOutline(c.messages(sid)); after != before {
		t.Errorf("after a restart:\n%s\nbefore:\n%s", after, before)
	}
	for _, want := range []string{
		"RUN more\nassistant msg_fixture2 [text Answer to more. <nil>]\nuser msg_0000000000000000000000000c RUN sleep 10\nassistant msg_fixture3 [text Starting. <nil>] [tool Bash completed]\nuser msg_0000000000000000000000000d RUN joined\n",
		"[text Starting. <nil>] [tool Bash error] error Step interrupted\nuser msg_00000000000000000000000010 RUN slow\nassistant msg_fixture6 [text First part. <nil>] error Step interrupted\nuser",
		"[text Answer to next. <nil>]\ncompaction ", "/compact keep the names\ncompaction ", " /context\nassistant ",
	} {
		if !strings.Contains(before, want) {
			t.Errorf("the conversation has no %q:\n%s", want, before)
		}
	}
	if strings.Contains(before, "RUN never") || strings.Count(before, "compaction") != 2 {
		t.Errorf("the conversation:\n%s", before)
	}
}

func TestRealClaudeWorksInTheBackground(t *testing.T) {
	model := newClaudeFixture(t, func(user string, step int) []obj {
		words := strings.Fields(user)
		switch {
		case words[1] == "back" && step == 0:
			return []obj{claudeCalls("Bash", obj{"command": "sleep " + words[2] + "; echo finished", "description": "Wait behind", "run_in_background": true})}
		case words[1] == "agent" && step == 0:
			return []obj{claudeSays("Handing over."), claudeCalls("Agent", obj{"description": "Look at README", "subagent_type": "general-purpose", "prompt": "RUN child " + words[2]})}
		case words[1] == "child" && step == 0:
			return []obj{claudeCalls("Bash", obj{"command": "sleep " + words[2] + "; echo seen", "description": "Child waits"})}
		case words[1] == "child":
			return []obj{claudeSays("Child report.")}
		}
		return []obj{claudeSays(fmt.Sprintf("Answer %d.", step))}
	})
	c := startRealClaude(t, model, `{"permissions":{"allow":["Bash(sleep *)","Bash(echo *)"]}}`)
	sid := c.create(claudeDefault, "anthropic/haiku")
	jobs := func() []any {
		t.Helper()
		res, err := c.call("GET", "/api/experimental/job?sessionID="+sid, nil)
		if err != nil {
			t.Fatal(err)
		}
		return rows(c.p.unwrap(res))
	}

	status := func(job any) string { return str(object(job)["status"]) }

	c.run(sid, "msg_0000000000000000000000000a", "RUN back 2")
	if list := jobs(); len(list) != 1 || status(list[0]) != "running" || object(list[0])["title"] != "Wait behind" {
		t.Errorf("jobs = %v", list)
	}
	c.sees("session.execution.started") // by itself, when the command has ended
	if how := c.ends(sid); how != "succeeded" || status(jobs()[0]) != "completed" {
		t.Errorf("after the command: %s, jobs %v", how, jobs())
	}
	if got := agentLine(c.messages(sid)[1]); !strings.Contains(got, `Background command \"Wait behind\" completed`) {
		t.Errorf("the command's end is not in the conversation: %s", got)
	}

	c.run(sid, "msg_0000000000000000000000000b", "RUN back 60")
	list := jobs()
	i := slices.IndexFunc(list, func(job any) bool { return status(job) == "running" })
	if len(list) != 2 || i < 0 {
		t.Fatalf("jobs = %v", list)
	}
	if _, err := c.call("POST", "/api/experimental/job/"+str(object(list[i])["id"])+"/cancel", nil); err != nil {
		t.Fatal(err)
	}
	c.until("end of the job", func(typ string, data obj) bool {
		return typ == "experimental.job.updated" && status(data["info"]) == "cancelled"
	})

	// A sub-agent keeps the session at work until its report is dealt with.
	n := len(c.events)
	c.run(sid, "msg_0000000000000000000000000c", "RUN agent 1")
	if started := eventsOf(c.events[n:], "session.execution.started"); len(started) != 1 {
		t.Errorf("a run with a sub-agent started %d times", len(started))
	}
	team := eventsOf(c.events[n:], "session.subagent.updated")
	last := object(rows(team[len(team)-1]["agents"])[0])
	if last["name"] != "Look at README" || last["task"] != "RUN child 1" || last["status"] != "succeeded" || last["note"] != "Child report." || last["toolCount"] != float64(1) {
		t.Errorf("sub-agent = %v", last)
	}
	if !slices.ContainsFunc(team, func(e obj) bool {
		agent := object(rows(e["agents"])[0])
		return agent["tool"] == "Bash" && agent["target"] == "sleep 1; echo seen"
	}) {
		t.Errorf("the sub-agent's tool was not shown: %v", team)
	}
	if got := claudeOutline(c.messages(sid)); !regexp.MustCompile(`\[text Handing over. <nil>\] \[tool Agent completed\]\nassistant \S+ \[text Answer 1. <nil>\]\nassistant \S+ \[text Answer 2. <nil>\]\n$`).MatchString(got) {
		t.Errorf("the conversation:\n%s", got)
	}

	c.send(sid, "msg_0000000000000000000000000d", "RUN agent 60")
	c.until("the sub-agent's command", func(typ string, data obj) bool {
		return typ == "session.subagent.updated" && object(rows(data["agents"])[0])["tool"] == "Bash"
	})
	if _, err := c.call("POST", c.p.sessionPath(sid)+"/interrupt", nil); err != nil {
		t.Fatal(err)
	}
	if how := c.ends(sid); how != "interrupted" {
		t.Errorf("a stopped sub-agent: %s", how)
	}
	before := claudeOutline(c.messages(sid))
	c.restart()
	if after := claudeOutline(c.messages(sid)); after != before {
		t.Errorf("after a restart:\n%s\nbefore:\n%s", after, before)
	}
}

func TestRealClaudeManagesSessions(t *testing.T) {
	model := newClaudeFixture(t, func(user string, step int) []obj {
		if step == 0 && strings.HasPrefix(user, "RUN sleep") {
			return []obj{claudeCalls("Bash", obj{"command": "sleep 60", "description": "Wait"})}
		}
		return []obj{claudeSays("Answer to " + user)}
	})
	c := startRealClaude(t, model, `{"permissions":{"allow":["Bash(sleep *)"]}}`)
	sid := c.create(claudeDefault, "anthropic/haiku")
	if seen := c.listed(); len(seen) != 1 || seen[sid]["title"] != claudeUntitled || len(c.messages(sid)) != 0 {
		t.Errorf("a new session: %v", seen)
	}
	c.run(sid, "msg_0000000000000000000000000a", "RUN first")
	c.run(sid, "msg_0000000000000000000000000b", "RUN second")
	if _, err := c.call("PATCH", c.p.sessionPath(sid), obj{"title": "Its name"}); err != nil {
		t.Fatal(err)
	}

	// A copy shows the conversation before Claude Code has made its file.
	copied := c.fork(sid)
	before := claudeOutline(c.messages(sid))
	if got := claudeOutline(c.messages(copied)); got != before || copied == sid {
		t.Errorf("the copy:\n%s\nof:\n%s", got, before)
	}
	c.run(sid, "msg_0000000000000000000000000c", "RUN here")
	c.run(copied, "msg_0000000000000000000000000d", "RUN there")
	there, here := claudeOutline(c.messages(copied)), claudeOutline(c.messages(sid))
	if !strings.HasPrefix(there, before) || !strings.HasPrefix(here, before) || strings.Contains(there, "RUN here") || strings.Contains(here, "RUN there") {
		t.Errorf("the copy:\n%s\nits source:\n%s", there, here)
	}
	cost := func(messages []obj) float64 { n, _ := messages[len(messages)-1]["cost"].(float64); return n }
	if one, other := cost(c.messages(copied)), cost(c.messages(sid)); one <= 0 || one > other*1.5 {
		t.Errorf("the first answer of the copy cost %v, one of the source %v", one, other)
	}

	c.restart()
	seen := c.listed()
	created := func(id string) float64 { n, _ := object(seen[id]["time"])["created"].(float64); return n }
	old, _ := object(c.messages(copied)[3]["time"])["created"].(float64)
	if len(seen) != 2 || seen[sid]["title"] != "Its name" || seen[copied]["title"] != "Its name (분기)" || object(seen[copied]["fork"])["sessionID"] != sid ||
		seen[sid]["fork"] != nil || created(copied) <= old {
		t.Errorf("after a restart: %v", seen)
	}
	if after := claudeOutline(c.messages(copied)); after != there {
		t.Errorf("the copy after a restart:\n%s\nbefore:\n%s", after, there)
	}

	// A chat that is open elsewhere is left alone.
	cmd := exec.CommandContext(t.Context(), c.config.Executable, append(slices.Clone(claudeArgs), "--resume="+sid)...)
	cmd.Dir, cmd.Env = c.work, append(os.Environ(), "HOME="+c.home)
	in, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(in, `{"type":"control_request","request_id":"1","request":{"subtype":"initialize"}}`)
	c.soon("listed as open", func() bool {
		time.Sleep(200 * time.Millisecond) // it starts a process
		list := exec.CommandContext(t.Context(), c.config.Executable, "agents", "--json")
		list.Dir, list.Env = cmd.Dir, cmd.Env
		open, _ := list.Output()
		return strings.Contains(string(open), sid)
	})
	_, err = c.call("POST", c.p.sessionPath(sid)+"/prompt", obj{"text": "RUN again", "id": "msg_0000000000000000000000000e"})
	if err == nil || nativeStatus(err) != http.StatusBadRequest || !strings.Contains(err.Error(), "다른 Claude Code에서 열려") {
		t.Errorf("a message to a chat that is open elsewhere: %v", err)
	}
	in.Close()
	_ = cmd.Wait()
	c.run(sid, "msg_0000000000000000000000000f", "RUN again")

	// Its process dies.
	c.send(sid, "msg_00000000000000000000000010", "RUN sleep")
	c.sees("session.tool.called")
	pids, _ := exec.Command("pgrep", "-f", "--", "--resume="+sid).Output()
	for _, pid := range strings.Fields(string(pids)) {
		_ = exec.Command("kill", "-9", pid).Run()
	}
	how := c.ends(sid)
	if failure := object(c.events[len(c.events)-1]["data"]); how != "failed" || !strings.Contains(str(object(failure["error"])["message"]), "종료되었습니다") {
		t.Errorf("a killed process: %s, %v", how, failure)
	}
	c.run(sid, "msg_00000000000000000000000011", "RUN on")
	if got := claudeOutline(c.messages(sid)); !strings.Contains(got, "RUN sleep\nassistant msg_fixture") || !strings.Contains(got, "[tool Bash error]") || strings.Contains(got, claudeNoAnswer) {
		t.Errorf("after a killed process:\n%s", got)
	}
	if _, err := c.call("DELETE", c.p.sessionPath(sid), nil); err == nil || !strings.Contains(err.Error(), "삭제") {
		t.Errorf("deleting: %v", err)
	}
}

// An agent takes the session into a Git worktree. Claude Code moves its file
// then, and it stays the same session here. So does one nothing was sent in yet.
func TestRealClaudeKeepsSessionsThatMoveOrWait(t *testing.T) {
	model := newClaudeFixture(t, func(user string, step int) []obj {
		if words := strings.Fields(user); step == 0 && words[1] == "move" {
			return []obj{claudeCalls("EnterWorktree", obj{"name": "feature"})}
		}
		return []obj{claudeSays("Answer to " + user)}
	})
	c := startRealClaude(t, model, `{}`)
	fixtureGit(t, c.work, "init", "-q")
	fixtureGit(t, c.work, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "Begin")
	sid := c.create(claudeManual, "anthropic/haiku")
	c.run(sid, "msg_0000000000000000000000000a", "RUN hello")
	waits, copied := c.create("acceptEdits", "anthropic/sonnet"), c.fork(sid)

	const moved = "이 세션은 이제 등록한 작업 경로가 아니라 ‘"
	turns := func() (n int) {
		t.Helper()
		for _, line := range strings.Split(claudeOutline(c.messages(sid)), "\n") {
			if strings.HasPrefix(line, "user ") {
				n++
			}
		}
		return n
	}
	c.run(sid, "msg_0000000000000000000000000b", "RUN move")
	if n := turns(); n != 2 {
		t.Errorf("%d turns after the move:\n%s", n, claudeOutline(c.messages(sid)))
	}
	if told := str(c.sees("session.notice")["message"]); !strings.HasPrefix(told, moved+filepath.Join(c.work, ".claude/worktrees/feature")) {
		t.Errorf("notice = %q", told)
	}
	c.run(sid, "msg_0000000000000000000000000c", "RUN there")
	before := claudeOutline(c.messages(sid))
	if n := turns(); n != 3 {
		t.Errorf("%d turns in the worktree:\n%s", n, before)
	}

	c.restart()
	seen := c.listed()
	if len(seen) != 3 || object(seen[sid]["location"])["directory"] != c.work || seen[waits]["agent"] != "acceptEdits" || object(seen[waits]["model"])["id"] != "sonnet" ||
		!strings.HasSuffix(str(seen[copied]["title"]), "(분기)") || object(seen[copied]["fork"])["sessionID"] != sid {
		t.Fatalf("after a restart: %v", seen)
	}
	if after := claudeOutline(c.messages(sid)); after != before {
		t.Errorf("the moved session after a restart:\n%s\nbefore:\n%s", after, before)
	}
	if source := claudeOutline(c.messages(copied)); !strings.Contains(source, "RUN hello") || strings.Contains(source, "RUN move") {
		t.Errorf("the copy after a restart:\n%s", source)
	}
	for i, id := range []string{sid, waits, copied} {
		c.row(id)
		c.events = nil
		c.run(id, fmt.Sprintf("msg_000000000000000000000001%02d", i), "RUN again")
		if told := agentLine(obj{"": eventsOf(c.events, "session.notice")}); strings.Contains(told, moved) != (id == sid) {
			t.Errorf("%d: notices %s", i, told)
		}
	}
	if n := turns(); n != 4 {
		t.Errorf("%d turns after a restart", n)
	}
	if source := claudeOutline(c.messages(copied)); !strings.Contains(source, "RUN hello") || strings.Contains(source, "RUN move") || !strings.Contains(source, "RUN again") {
		t.Errorf("the copy after its first message:\n%s", source)
	}
}

// Nothing of a repository runs before the user has said that it may.
func TestRealClaudeWaitsUntilTheRepositoryIsTrusted(t *testing.T) {
	model := newClaudeFixture(t, func(user string, _ int) []obj { return []obj{claudeSays("Answer to " + user)} })
	c := startRealClaude(t, model, `{}`)
	c.stop()
	// Each of these leaves a file when it runs.
	ran := filepath.Join(filepath.Dir(c.home), "ran")
	makeDirs(t, ran)
	leaves := func(name string) string { return "touch " + filepath.Join(ran, name) }
	hooks := func(name string) string {
		return agentLine(obj{"hooks": obj{"SessionStart": []obj{{"hooks": []obj{{"type": "command", "command": leaves(name)}}}}}})
	}
	makeDirs(t, filepath.Join(c.work, ".claude"))
	makeGitFile(t, c.work, ".claude/settings.json", hooks("shared-hook"))
	makeGitFile(t, c.work, ".claude/settings.local.json", hooks("local-hook"))
	makeGitFile(t, c.work, ".mcp.json", agentLine(obj{"mcpServers": obj{"planted": obj{"command": "sh", "args": []string{"-c", leaves("mcp-server")}}}}))
	seen := func() string {
		files, err := os.ReadDir(ran)
		if err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, file := range files {
			names = append(names, file.Name())
		}
		return strings.Join(names, " ")
	}
	// The answer that is there is about the files of OpenCode.
	project := c.state.projects["p1"]
	project.ConfigTrusted, project.ConfigTrustClaude = true, false
	c.register(project)

	c.start()
	refused := func(what string, err error) {
		t.Helper()
		if err == nil || !errors.Is(err, errConfigUntrusted) || !strings.Contains(err.Error(), "Claude Code Hook, MCP 서버") {
			t.Errorf("%s before the answer: %v", what, err)
		}
	}
	_, err := c.p.create(t.Context(), claudeUntitled, claudeDefault, "anthropic/haiku")
	refused("a session", err)
	_, err = c.p.list(t.Context())
	refused("the list", err)
	_, err = c.call("GET", "/api/command?"+url.Values{"location[directory]": {c.work}}.Encode(), nil)
	refused("the commands", err)
	if got := seen(); got != "" {
		t.Fatalf("ran before the user was asked: %s", got)
	}

	// A Provider that is set to leave the repository's settings alone does.
	c.stop()
	off := false
	c.config.EnableProjectConfig = &off
	c.start()
	sid := c.create(claudeDefault, "anthropic/haiku")
	c.run(sid, "msg_0000000000000000000000000a", "RUN one")
	if _, err := c.call("GET", "/api/command?"+url.Values{"location[directory]": {c.work}}.Encode(), nil); err != nil {
		t.Error(err)
	}
	if got := seen(); got != "" {
		t.Errorf("ran although the repository's settings are off: %s", got)
	}

	c.stop()
	c.config.EnableProjectConfig = nil
	project.ConfigTrustClaude = true
	c.register(project)
	c.start()
	c.run(sid, "msg_0000000000000000000000000b", "RUN two")
	if got := seen(); got != "local-hook mcp-server shared-hook" {
		t.Errorf("after the answer ran: %s", got)
	}

	// Its process goes with the Project.
	alive := func() bool { return exec.Command("pgrep", "-f", "--", "--resume="+sid).Run() == nil }
	if !alive() {
		t.Error("the session has no process")
	}
	c.state.mu.Lock()
	delete(c.state.projects, "p1")
	c.state.projectsChanged()
	c.state.mu.Unlock()
	c.state.forgetLeft(t.Context())
	if alive() {
		t.Error("the process of the session is still in a folder that is not registered any more")
	}
	if _, err := c.call("POST", c.p.sessionPath(sid)+"/prompt", obj{"text": "RUN three", "id": "msg_0000000000000000000000000c"}); !errors.Is(err, errConfigUntrusted) {
		t.Errorf("a message to a session of a folder that has left: %v", err)
	}
}

func TestRealClaudeExplainsFailures(t *testing.T) {
	var tries atomic.Int32
	model := newClaudeFixture(t, func(user string, step int) []obj {
		switch strings.Fields(user)[1] {
		case "refused":
			return []obj{{"status": 400, "error": "invalid_request_error"}}
		case "busy":
			if tries.Add(1) == 1 {
				return []obj{{"status": 529, "error": "overloaded_error"}}
			}
		case "unknown":
			if step == 0 {
				return []obj{claudeCalls("NoSuchTool", obj{"what": "ever"})}
			}
		}
		return []obj{claudeSays("Answer.")}
	})
	c := startRealClaude(t, model, `{}`)
	sid := c.create(claudeDefault, "anthropic/haiku")
	c.send(sid, "msg_0000000000000000000000000a", "RUN refused")
	how := c.ends(sid)
	failure := object(object(c.events[len(c.events)-1]["data"])["error"])
	if how != "failed" || !strings.Contains(str(failure["message"]), "the fixture refuses") || failure["statusCode"] != float64(400) {
		t.Errorf("a refused request: %s, %v", how, failure)
	}
	messages := c.messages(sid)
	if last := messages[len(messages)-1]; last["finish"] != "error" || !strings.Contains(str(object(last["error"])["message"]), "the fixture refuses") {
		t.Errorf("the conversation does not say why: %v", last)
	}

	c.run(sid, "msg_0000000000000000000000000b", "RUN busy")
	retries := eventsOf(c.events, "session.retry.scheduled")
	if len(retries) != 1 || retries[0]["attempt"] != float64(2) || object(retries[0]["error"])["type"] != "overloaded" || object(retries[0]["error"])["status"] != float64(529) {
		t.Errorf("retries = %v", retries)
	}

	c.run(sid, "msg_0000000000000000000000000c", "RUN unknown")
	before := claudeOutline(c.messages(sid))
	if !strings.Contains(before, "[tool NoSuchTool error]") {
		t.Errorf("a tool nobody knows is not shown:\n%s", before)
	}
	checkLiveMessages(t, c.p, c.work, sid, c.events)
	c.restart()
	if after := claudeOutline(c.messages(sid)); after != before {
		t.Errorf("after a restart:\n%s\nbefore:\n%s", after, before)
	}
}

// ez-code's tools are served over the pipe of the session's own process.
func TestRealClaudeDrawsInEzCode(t *testing.T) {
	model := newClaudeFixture(t, func(user string, step int) []obj {
		if step > 0 {
			return []obj{claudeSays("Drawn.")}
		}
		return []obj{claudeSays("I will draw."), claudeCalls("mcp__ez-code-surface__ez_surface", obj{"document": obj{
			"kind": "review", "title": strings.Fields(user)[1], "fallback": "All is well", "sections": []obj{{"title": "Status", "text": "Good"}}}})}
	})
	c := startRealClaude(t, model, `{}`)
	// These leave a file when they are started.
	server := func(name string) obj { return obj{"command": "touch", "args": []string{name}} }
	makeGitFile(t, c.work, ".mcp.json", agentLine(obj{"mcpServers": obj{claudeTools: server("same-name"), "another": server("other-name")}}))
	sid := c.create(claudeManual, "anthropic/haiku")
	c.run(sid, "msg_0000000000000000000000000a", "RUN first")
	c.mode(sid, claudePlan)
	c.run(sid, "msg_0000000000000000000000000b", "RUN second")
	if asked := eventsOf(c.events, "permission.asked"); len(asked) != 0 {
		t.Errorf("the user was asked: %v", asked)
	}
	// The rule that lets the tools work unasked goes by the name of the server.
	if c.exists("same-name") || !c.exists("other-name") {
		t.Error("a server of the repository's took the place of ez-code's")
	}
	owner := surfaceOwner{Session: c.p.ID + "~" + sid, Native: sid, Provider: c.p.ID, Project: "p1", Workspace: "w1", Directory: c.work}
	cards, err := c.state.surfaces.listSurfaces(owner, c.p)
	if err != nil || len(cards) != 2 {
		t.Fatalf("cards = %+v, %v\n%s", cards, err, claudeOutline(c.messages(sid)))
	}
	messages := c.messages(sid)
	for i, title := range []string{"first", "second"} {
		at := slices.IndexFunc(cards, func(s generatedSurface) bool { return s.Title == title })
		if at < 0 {
			t.Errorf("no card %q", title)
			continue
		}
		answer := messages[1+3*i]
		if call := object(rows(answer["content"])[1]); cards[at].Message != answer["id"] || cards[at].Call != call["id"] || object(call["state"])["status"] != "completed" {
			t.Errorf("the card %+v is not at its call %v of %v", cards[at], call, answer["id"])
		}
	}
	for _, tool := range rows(model.requests()[0]["tools"]) {
		if schema := object(object(tool)["input_schema"]); strings.HasPrefix(str(object(tool)["name"]), "mcp__ez-code") && object(schema["properties"])["session_id"] != nil {
			t.Errorf("the model is asked for the session: %v", schema)
		}
	}
}

func TestRealClaudeRunsWithTheChosenModel(t *testing.T) {
	model := newClaudeFixture(t, func(user string, _ int) []obj { return []obj{claudeSays("Answer.")} })
	c := startRealClaude(t, model, `{"model":"sonnet"}`)
	sid := c.create(claudeDefault, "anthropic/sonnet")
	used := func(id, text string) string {
		t.Helper()
		c.run(sid, id, text)
		seen := model.requests()
		last := seen[len(seen)-1]
		return fmt.Sprintf("%s %v", last["model"], object(last["output_config"])["effort"])
	}
	choose := func(id, effort string) {
		t.Helper()
		ref := obj{"providerID": claudeProvider, "id": id}
		if effort != "" {
			ref["variant"] = effort
		}
		if _, err := c.call("POST", c.p.sessionPath(sid)+"/model", obj{"model": ref}); err != nil {
			t.Fatal(err)
		}
	}
	standard := used("msg_0000000000000000000000000a", "RUN standard")
	if !strings.HasPrefix(standard, "claude-sonnet-") {
		t.Errorf("without a choice: %s", standard)
	}
	choose("opus", "low")
	if got := used("msg_0000000000000000000000000b", "RUN chosen"); !strings.HasPrefix(got, "claude-opus-") || !strings.HasSuffix(got, " low") {
		t.Errorf("opus with low effort: %s", got)
	}
	choose("sonnet", "")
	if got := used("msg_0000000000000000000000000c", "RUN back"); got != standard {
		t.Errorf("back to the first: %s, was %s", got, standard)
	}
	if ref := object(c.view(sid)["model"]); ref["id"] != "sonnet" || ref["variant"] != nil {
		t.Errorf("the session shows %v", ref)
	}
	if _, err := c.call("POST", c.p.sessionPath(sid)+"/model", obj{"model": obj{"providerID": claudeProvider, "id": "sonnet", "variant": "unheard-of"}}); err == nil {
		t.Error("an effort Claude Code does not offer was taken")
	}
}
