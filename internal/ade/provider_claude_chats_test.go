package ade

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func (p *claudeActor) gone() bool {
	select {
	case <-p.exited:
		return true
	default:
		return false
	}
}

// claudeGives is the result of a call, with what the tool tells programs of it.
func claudeGives(call, text string, detail obj) obj {
	return obj{"type": "user", "tool_use_result": detail, "message": obj{"role": "user",
		"content": []any{obj{"type": "tool_result", "tool_use_id": call, "content": text}}}}
}

func claudeCallsAs(id, name string, input obj) obj {
	call := claudeCalls(name, input)
	call["id"] = id
	return call
}

// What a process writes that nobody understands does no harm, and a chat goes
// on in another process when its own has died.
func TestClaudeChatOutlivesItsProcess(t *testing.T) {
	c, stage := startStagedClaude(t)
	sid := c.create(claudeManual, "anthropic/haiku")
	p := c.turn(stage, sid, "Go")
	_, _ = io.WriteString(p.out, "not a message\n{\"type\":\n\n[1]\n{\"type\":7}\n")
	p.says(obj{"type": "weather_report", "content": "It rains"}, obj{"type": "weather_report", "content": "It still rains"}, obj{"type": "system", "subtype": "unheard_of"},
		obj{"type": "assistant", "message": "not one"}, obj{"type": "stream_event", "event": []any{}}, obj{"type": "result"})
	if notice := c.sees("session.notice"); notice["message"] != "It rains" {
		t.Errorf("a message nobody knows: %v", notice)
	}
	// A command that prints megabytes.
	p.says(claudeAnswers("msg_1", claudeCallsAs("toolu_1", "Bash", obj{"command": "cat big"})),
		claudeGives("toolu_1", "the start", obj{"stdout": "the start" + strings.Repeat("0123456789abcdef", 6<<16) + "the end", "stderr": ""}),
		claudeAnswers("msg_2", claudeSays("Done.")))
	p.ends()
	if how := c.ends(sid); how != "succeeded" {
		t.Errorf("the run %s", how)
	}
	messages := c.messages(sid)
	output := str(object(object(rows(messages[1]["content"])[0])["state"])["output"])
	if !strings.HasPrefix(output, "the start0123") || !strings.HasSuffix(output, "cdefthe end") || len(output) > 33<<10 || messages[2]["text"] == nil {
		t.Errorf("a long output has %d bytes in\n%s", len(output), claudeOutline(messages))
	}
	if n := len(eventsOf(c.events, "session.notice")); n != 1 || strings.Count(c.p.logs.Text(), "not a message") != 1 {
		t.Errorf("%d notices, and the log says\n%s", n, c.p.logs.Text())
	}
	c.writes(sid, claudeEntries(c.work, claudeSaid("Go"), claudeAnswers("msg_2", claudeSays("Done.")))...)

	// It dies with everything open.
	p = c.turn(stage, sid, "Go on")
	p.says(obj{"type": "system", "subtype": "task_started", "task_id": "job-1", "task_type": "local_bash", "description": "Wait", "is_backgrounded": true},
		obj{"type": "system", "subtype": "task_started", "task_id": "agent-1", "task_type": "local_agent", "description": "Look around", "subagent_type": "Explore", "is_backgrounded": true},
		claudeAnswers("msg_3", claudeCallsAs("toolu_2", "Bash", obj{"command": "make"})))
	p.asks("ask-1", obj{"tool_name": "Bash", "input": obj{"command": "make"}, "tool_use_id": "toolu_2"})
	c.asked("permission.asked")
	_, _ = io.WriteString(p.stderr, "a warning\nError: the disk is full\n")
	p.quit()
	how := c.ends(sid)
	why := str(object(object(c.events[len(c.events)-1]["data"])["error"])["message"])
	if how != "failed" || !strings.Contains(why, "종료되었습니다") || !strings.HasSuffix(why, "\nthe disk is full") {
		t.Errorf("the run %s because of %q", how, why)
	}
	if open, err := c.p.attentionRequests(t.Context()); err != nil || len(open) != 0 {
		t.Errorf("still open: %v, %v", open, err)
	}
	agents := eventsOf(c.events, "session.subagent.updated")
	jobs, err := c.call("GET", "/api/experimental/job?sessionID="+sid, nil)
	if last := agentLine(agents[len(agents)-1]); err != nil || !strings.Contains(last, `"status":"interrupted"`) || !strings.Contains(agentLine(object(jobs)), `"status":"cancelled"`) {
		t.Errorf("after its end: %s, %v, %v", last, jobs, err)
	}
	if got := claudeOutline(c.messages(sid)); !strings.Contains(got, "[tool Bash error]") {
		t.Errorf("the call that waited:\n%s", got)
	}
	next := c.turn(stage, sid, "Once more")
	if next == p || !slices.Contains(next.args, "--resume="+sid) {
		t.Errorf("the next message went to a process with %q", next.args)
	}
	next.ends()
	if how := c.ends(sid); how != "succeeded" {
		t.Errorf("the run after that %s", how)
	}
}

// Chats work side by side, up to a limit, and one nobody uses gives its process
// up without the user seeing it.
func TestClaudeChatsShareTheProcesses(t *testing.T) {
	c, stage := startStagedClaude(t)
	var chats []string
	var procs []*claudeActor
	for range claudeLimit + 1 {
		chats = append(chats, c.create(claudeDefault, "anthropic/haiku"))
	}
	for i, sid := range chats[:claudeLimit] {
		procs = append(procs, c.turn(stage, sid, fmt.Sprintf("Question %d", i)))
	}
	last := chats[claudeLimit]
	if why := c.refused(last); !strings.Contains(why, "동시에 8개까지") {
		t.Errorf("one more than may be: %s", why)
	}
	if active, err := c.call("GET", "/api/session/active", nil); err != nil || len(object(c.p.unwrap(active))) != claudeLimit {
		t.Errorf("at work: %v, %v", active, err)
	}
	var answers []obj
	for i, p := range procs {
		answers = append(answers, claudeAnswers(fmt.Sprintf("msg_%d", i), claudeSays(fmt.Sprintf("Answer %d", i))))
		p.says(answers[i])
	}
	// The second has left a command behind.
	procs[1].says(obj{"type": "system", "subtype": "task_started", "task_id": "job-1", "task_type": "local_bash", "description": "Wait", "is_backgrounded": true})
	for _, i := range []int{1, 0, 2} {
		sid := chats[i]
		procs[i].ends()
		if how := c.ends(sid); how != "succeeded" {
			t.Errorf("chat %d %s", i, how)
		}
		seen := c.messages(sid)
		if len(seen) != 2 || seen[0]["text"] != fmt.Sprintf("Question %d", i) || object(rows(seen[1]["content"])[0])["text"] != fmt.Sprintf("Answer %d", i) {
			t.Errorf("chat %d:\n%s", i, claudeOutline(seen))
		}
		c.saves(sid, procs[i], fmt.Sprintf("Question %d", i), answers[i])
	}
	running := func() (out []int) {
		for i, p := range procs {
			if !p.gone() {
				out = append(out, i)
			}
		}
		return out
	}

	// The one that was idle for the longest time makes room, not the one with the command.
	procs = append(procs, c.turn(stage, last, "Question 8"))
	if got := running(); !slices.Equal(got, []int{1, 2, 3, 4, 5, 6, 7, 8}) {
		t.Errorf("running after one more: %v", got)
	}
	stage.adapter.release(time.Now().Add(-claudeIdle), "")
	if got := running(); len(got) != claudeLimit {
		t.Errorf("running after a moment: %v", got)
	}
	stage.adapter.release(time.Now().Add(time.Second), "")
	if got := running(); !slices.Equal(got, []int{1, 3, 4, 5, 6, 7, 8}) {
		t.Errorf("running after a while: %v", got)
	}
	if seen := c.messages(chats[2]); len(seen) != 2 || object(rows(seen[1]["content"])[0])["text"] != "Answer 2" {
		t.Errorf("a chat without its process:\n%s", claudeOutline(seen))
	}
	if p := c.turn(stage, chats[2], "More"); p == procs[2] || !slices.Contains(p.args, "--resume="+chats[2]) {
		t.Errorf("it went on in a process with %q", p.args)
	}

	// All of them go with the Provider.
	c.stop()
	c.stop = nil
	if got := running(); len(got) != 0 || !stage.of(chats[2]).gone() {
		t.Errorf("running after the Provider: %v", got)
	}
}

// The Daemon looks at the chats all the time, whatever goes on in them. This
// one is for the race detector.
func TestClaudeIsReadWhileItWorks(t *testing.T) {
	c, stage := startStagedClaude(t)
	first := c.create(claudeManual, "anthropic/haiku")
	c.writes(first, claudeEntries(c.work, claudeSaid("Hello"), claudeAnswers("msg_0", claudeSays("Hello.")))...)
	var chats sync.Map
	chats.Store(first, true)
	done, reading := make(chan struct{}), sync.WaitGroup{}
	for _, paths := range [][]string{{"", "/message", "/inbox"}, {"/context", "/message"}} {
		reading.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
				}
				if _, err := c.p.list(t.Context()); err != nil {
					t.Error(err)
				}
				for _, path := range []string{"/api/session/active", "/api/shell", "/api/debug/location", "/api/model", "/api/agent", "/api/form", "/api/permission/request"} {
					if _, err := c.call("GET", path, nil); err != nil {
						t.Errorf("%s: %v", path, err)
					}
				}
				chats.Range(func(sid, _ any) bool {
					for _, path := range paths {
						if _, err := c.call("GET", c.p.sessionPath(sid.(string))+path, nil); err != nil {
							t.Errorf("%s: %v", path, err)
						}
					}
					_, _ = c.call("GET", "/api/experimental/job?sessionID="+sid.(string), nil)
					return true
				})
			}
		})
	}
	sid := first
	for i := range 6 {
		p := c.turn(stage, sid, "Go")
		answer := claudeAnswers(fmt.Sprintf("msg_%d%s", i, sid[:4]), claudeSays("I will."), claudeCallsAs("toolu_1"+sid, "Bash", obj{"command": "make"}))
		p.says(obj{"type": "system", "subtype": "status", "permissionMode": "acceptEdits"}, answer,
			obj{"type": "system", "subtype": "task_started", "task_id": "job-1" + sid, "tool_use_id": "toolu_1" + sid, "task_type": "local_bash", "description": "Make", "is_backgrounded": true})
		p.asks("ask-1", obj{"tool_name": "Bash", "input": obj{"command": "make"}, "tool_use_id": "toolu_1" + sid})
		c.reply(c.asked("permission.asked"), AttentionReply{Action: "once"})
		p.hears(t, "control_response")
		given := claudeGives("toolu_1"+sid, "made", nil)
		p.says(given, obj{"type": "system", "subtype": "task_notification", "task_id": "job-1" + sid, "status": "completed", "summary": "Made"})
		p.ends()
		c.ends(sid)
		c.saves(sid, p, "Go", answer, given)
		stage.adapter.release(time.Now().Add(time.Second), "")
		if i%2 == 0 {
			sid = c.fork(sid)
			chats.Store(sid, true)
		}
	}
	close(done)
	reading.Wait()
}

// The conversation is what Claude Code itself would show: the way back from the
// last entry, without its notes to the model and without sub-agents.
func TestClaudeTranscriptIsReadAsClaudeCodeShowsIt(t *testing.T) {
	c, _ := startStagedClaude(t)
	sid := claudeNewID()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	entry := func(id, parent string, e obj) string {
		at = at.Add(time.Second)
		line := obj{"uuid": id, "parentUuid": parent, "isSidechain": false, "cwd": c.work, "sessionId": sid, "timestamp": at.Format("2006-01-02T15:04:05.000Z")}
		for key, v := range e {
			line[key] = v
		}
		return agentLine(line)
	}
	hidden := func(text string) obj {
		e := claudeSaid(text)
		e["isMeta"] = true
		return e
	}
	lines := []string{
		agentLine(obj{"type": "mode", "mode": "default", "sessionId": sid}),
		entry("u1", "", claudeSaid("First question\nand more of it")),
		entry("n1", "u1", obj{"type": "attachment", "attachment": obj{"type": "todo_reminder", "content": "A note"}}),
		entry("n2", "n1", hidden("<system-reminder>A hidden note</system-reminder>")),
		entry("a1", "n2", claudeAnswers("msg_1", claudeThinks("Hmm"))),
		entry("a2", "a1", claudeAnswers("msg_1", claudeSays("I will look."))),
		entry("a3", "a2", claudeAnswers("msg_1", claudeCallsAs("toolu_1", "Read", obj{"file_path": "/x"}))),
		// Side by side with the other call: it and its result hang beside the line.
		entry("a4", "a3", claudeAnswers("msg_1", claudeCallsAs("toolu_2", "Read", obj{"file_path": "/y"}))),
		entry("r2", "a4", claudeGives("toolu_2", "y", nil)),
		entry("r1", "a3", claudeGives("toolu_1", "x", nil)),
		entry("a5", "r1", claudeAnswers("msg_2", claudeSays("Found."))),
		// The user went back and asked something else.
		entry("u2", "a5", claudeSaid("Dropped question")),
		entry("a6", "u2", claudeAnswers("msg_3", claudeSays("Dropped answer"))),
		entry("u3", "a5", claudeSaid("Better question")),
		entry("a7", "u3", claudeAnswers("msg_4", claudeSays("Better answer"))),
		entry("m1", "a7", claudeSaid("<command-name>/model</command-name>\n<command-message>model</command-message>\n<command-args></command-args>")),
		entry("m2", "m1", claudeSaid("<local-command-stdout>Set model to haiku</local-command-stdout>")),
		entry("b1", "m2", claudeSaid("<bash-input>ls</bash-input>")),
		entry("b2", "b1", claudeSaid("<bash-stdout>README.md</bash-stdout><bash-stderr></bash-stderr>")),
		entry("x1", "b2", obj{"type": "unheard-of", "message": 7}),
		entry("c1", "", obj{"type": "system", "subtype": "compact_boundary", "logicalParentUuid": "x1", "content": "Conversation compacted"}),
		entry("c2", "c1", obj{"type": "user", "isCompactSummary": true, "message": obj{"role": "user", "content": "What was said before"}}),
		entry("c3", "c2", claudeSaid("<command-name>/compact</command-name>\n<command-message>compact</command-message>\n<command-args>briefly</command-args>")),
		entry("c4", "c3", claudeSaid("<local-command-stdout>Compacted </local-command-stdout>")),
		`{"type":"user","uuid":"u4","parentUuid":"c4","message":{"content":"broken`,
		entry("u5", "u4", claudeSaid("Last question")),
		entry("a8", "u5", claudeAnswers("msg_5", claudeSays("Last answer"))),
		entry("s1", "", obj{"type": "assistant", "isSidechain": true, "message": obj{"id": "msg_agent", "content": []any{claudeSays("Of a sub-agent")}}}),
		agentLine(obj{"type": "ai-title", "aiTitle": "A title by the model", "sessionId": sid}),
	}
	want := `user u1 First question
and more of it
assistant msg_1 [reasoning Hmm <nil>] [text I will look. <nil>] [tool Read completed] [tool Read completed]
assistant msg_2 [text Found. <nil>]
user u3 Better question
assistant msg_4 [text Better answer <nil>]
shell b1
user c3 /compact briefly
compaction c1
user u5 Last question
assistant msg_5 [text Last answer <nil>]
`
	c.writes(sid, lines...)
	// The end is still being written.
	name, _ := claudeProjectName(c.work)
	folder := filepath.Join(c.config.Profile, "projects", name)
	more := entry("u6", "a8", claudeSaid("Not whole yet"))
	add := func(text string) {
		t.Helper()
		f, err := os.OpenFile(filepath.Join(folder, sid+".jsonl"), os.O_APPEND|os.O_WRONLY, 0)
		if err == nil {
			_, err = f.WriteString(text)
			f.Close()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	add(more[:60])
	c.row(sid)
	if got := claudeOutline(c.messages(sid)); got != want {
		t.Errorf("the conversation is\n%s\nand not\n%s", got, want)
	}
	for _, m := range c.messages(sid) {
		if m["type"] == "compaction" && m["summary"] != "What was said before" || m["type"] == "shell" && (m["command"] != "ls" || m["output"] != "README.md") {
			t.Errorf("%v", m)
		}
	}
	add(more[60:] + "\n")
	if got := claudeOutline(c.messages(sid)); got != want+"user u6 Not whole yet\n" {
		t.Errorf("with the rest it is\n%s", got)
	}

	// What else lies around there is no chat of this folder.
	stray := map[string]string{
		// The names of both folders become the same one.
		claudeNewID() + ".jsonl":            strings.Join(claudeEntries(strings.TrimSuffix(c.work, "/work")+"-work", claudeSaid("Elsewhere")), "\n") + "\n",
		claudeNewID() + ".jsonl.bak":        lines[1] + "\n",
		"agent-a0b1c2.jsonl":                lines[1] + "\n",
		sid + "/subagents/agent-a0b1.jsonl": lines[1] + "\n",
	}
	for _, text := range []string{"", "\n", "garbage\n", lines[0] + "\n", lines[2] + "\n", lines[len(lines)-2] + "\n"} { // no conversation in any of them
		stray[claudeNewID()+".jsonl"] = text
	}
	for name, text := range stray {
		makeDirs(t, filepath.Dir(filepath.Join(folder, name)))
		makeGitFile(t, folder, name, text)
	}
	makeDirs(t, filepath.Join(folder, claudeNewID()+".jsonl"))
	titles := map[string]string{sid: "A title by the model"}
	file := func(title string, lines ...string) {
		id := claudeNewID()
		titles[id] = title
		c.writes(id, lines...)
	}
	file("First line", claudeEntries(c.work, claudeSaid("  First line\nSecond line"), claudeAnswers("msg_1", claudeSays("Yes.")))...)
	file("By the user", append(claudeEntries(c.work, claudeSaid("Hello")), agentLine(obj{"type": "custom-title", "customTitle": "By the user"}), agentLine(obj{"type": "ai-title", "aiTitle": "By the model"}))...)
	big := claudeEntries(c.work, claudeSaid("A long one"))
	for range 40 {
		big = append(big, claudeEntries(c.work, claudeGives("toolu_1", strings.Repeat("x", 100<<10), nil))...)
	}
	file("Of a long one", append(append(big, claudeEntries(c.work, claudeAnswers("msg_9", claudeSays("Yes.")))...), agentLine(obj{"type": "ai-title", "aiTitle": "Of a long one"}))...)
	seen := c.listed()
	for id, chat := range seen {
		if titles[id] == "" || chat["title"] != titles[id] || object(chat["model"])["id"] != "haiku" && titles[id] != "By the user" {
			t.Errorf("%s is listed as %v", id, chat)
		}
	}
	if len(seen) != len(titles) {
		t.Errorf("%d of %d chats are listed", len(seen), len(titles))
	}
	if updated := object(seen[sid]["time"])["updated"]; updated != float64(at.UnixMilli()) {
		t.Errorf("last used at %v, not %v", updated, at.UnixMilli())
	}
}

// Claude Code runs hooks and servers of a repository as soon as it is started
// there. It is not, before the user has said that it may.
func TestClaudeIsNotStartedInAFolderThatIsNotTrusted(t *testing.T) {
	c, stage := startStagedClaude(t)
	sid := c.create(claudeDefault, "anthropic/haiku")
	c.writes(sid, claudeEntries(c.work, claudeSaid("Go"), claudeAnswers("msg_1", claudeSays("Done.")))...)
	// The answer about the files of OpenCode is there all the time.
	trusted := func(yes bool) {
		project := c.state.projects["p1"]
		project.ConfigTrusted, project.ConfigTrustClaude = true, yes
		c.register(project)
	}
	// there are the processes in the folder, each with whether it takes the repository's settings.
	there := func() (out []bool) {
		stage.mu.Lock()
		defer stage.mu.Unlock()
		for _, p := range stage.actors {
			if p.dir == c.work {
				out = append(out, !slices.Contains(p.args, "--setting-sources=user"))
			}
		}
		return out
	}
	commands := "/api/command?" + url.Values{"location[directory]": {c.work}}.Encode()
	trusted(false)
	path := c.p.sessionPath(sid)
	for what, ask := range map[string]func() error{
		"a session": func() error {
			_, err := c.p.create(t.Context(), claudeUntitled, claudeDefault, "anthropic/haiku")
			return err
		},
		"the list": func() error { _, err := c.p.list(t.Context()); return err },
		"commands": func() error { _, err := c.call("GET", commands, nil); return err },
		"a message": func() error {
			_, err := c.call("POST", path+"/prompt", obj{"text": "Go", "id": "msg_" + token()[:26]})
			return err
		},
		"a command": func() error {
			_, err := c.call("POST", path+"/command", obj{"name": "review", "text": "/review", "id": "msg_" + token()[:26]})
			return err
		},
		"a summary":   func() error { _, err := c.call("POST", path+"/compact", obj{}); return err },
		"a copy":      func() error { _, err := c.call("POST", path+"/fork", obj{}); return err },
		"its history": func() error { _, err := c.call("GET", path+"/message", nil); return err },
	} {
		if err := ask(); !errors.Is(err, errConfigUntrusted) || !strings.Contains(err.Error(), "Claude Code Hook, MCP 서버") || strings.Contains(err.Error(), "OpenCode") {
			t.Errorf("%s: %v", what, err)
		}
	}
	if got := there(); len(got) != 0 {
		t.Fatalf("%d processes were started before the answer", len(got))
	}
	trusted(true)
	_, err := c.call("GET", commands, nil)
	c.turn(stage, sid, "Go on").ends()
	c.ends(sid)
	if err != nil || !slices.Equal(there(), []bool{true, true}) {
		t.Errorf("after the answer: %v, %v", there(), err)
	}

	// When the folder leaves, so does its process.
	c.state.mu.Lock()
	delete(c.state.projects, "p1")
	c.state.projectsChanged()
	c.state.mu.Unlock()
	c.state.forgetLeft(t.Context())
	if !stage.of(sid).gone() {
		t.Error("the process works on in a folder that has left")
	}
	if _, err := c.call("POST", path+"/prompt", obj{"text": "Go", "id": "msg_" + token()[:26]}); !errors.Is(err, errConfigUntrusted) {
		t.Errorf("a message after that: %v", err)
	}

	// Without the repository's settings there is nothing to ask.
	c.register(Project{ID: "p1", Name: "Work", Directory: c.work, Workspaces: []Workspace{{ID: "w1", Directory: c.work}}})
	off := false
	c.config.EnableProjectConfig = &off
	c.restart()
	c.row(sid)
	_, err = c.call("GET", commands, nil)
	c.turn(stage, sid, "Go on").ends()
	c.ends(sid)
	if err != nil || !slices.Equal(there(), []bool{true, true, false, false}) {
		t.Errorf("without the repository's settings: %v, %v", there(), err)
	}
}

// What the user accepted of a repository for OpenCode says nothing about the
// hooks and servers Claude Code would run from it, nor the other way round.
func TestClaudeIsTrustedByAnAnswerOfItsOwn(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	f := newTrustFixtureOn(t, root)
	claude := onFixtureNative(t, f, "claude")
	claude.Protocol = protocolClaude
	f.s.trust.guard(claude)
	register := func(name string, trust bool) Project {
		t.Helper()
		dir := lifecycleDirectory(t, filepath.Join(root, "workspaces", name))
		fixtureGit(t, dir, "init", "-q") // one repository can be in another
		return f.register(t, jsonText(obj{"directory": dir, "trust": trust}))
	}
	answer := func(project Project, body string) (Project, int) {
		t.Helper()
		rec := f.do("PATCH", "/api/projects/"+project.ID, body)
		var now Project
		_ = json.Unmarshal(rec.Body.Bytes(), &now)
		return now, rec.Code
	}
	refused := func(what string, project Project, words string) {
		t.Helper()
		if err := askedThrough(t, f, claude, project); !errors.Is(err, errConfigUntrusted) || !strings.Contains(err.Error(), words) || strings.Contains(err.Error(), "OpenCode") {
			t.Errorf("%s: %v", what, err)
		}
	}

	first := register("first", true)
	refused("a repository that was accepted for OpenCode", first, "("+claudeRepository+")을 아직 신뢰하지 않았습니다")
	if err := askedThrough(t, f, f.reads, first); err != nil || first.ConfigTrustClaude {
		t.Errorf("OpenCode there: %v, %+v", err, first)
	}
	answer(first, `{"configTrusted":true}`)
	refused("after the usual answer once more", first, "아직 신뢰하지 않았습니다")
	if now, code := answer(first, `{"configTrustClaude":true}`); code != 200 || !now.ConfigTrustClaude || askedThrough(t, f, claude, first) != nil {
		t.Errorf("after the answer: %d, %+v", code, now)
	}
	if _, code := answer(first, `{"configTrustClaude":false}`); code == 200 || askedThrough(t, f, claude, first) != nil {
		t.Errorf("the answer was taken back: %d", code)
	}

	second := register("second", false)
	if now, _ := answer(second, `{"configTrustClaude":true}`); now.ConfigTrusted || askedThrough(t, f, claude, second) != nil {
		t.Errorf("accepted for Claude Code alone: %+v", now)
	}
	if err := askedThrough(t, f, f.reads, second); !errors.Is(err, errConfigUntrusted) || !strings.Contains(err.Error(), "OpenCode") {
		t.Errorf("OpenCode there: %v", err)
	}

	// It takes the servers of the folders above as well.
	above := register("above", true)
	below := register("above/below", true)
	answer(below, `{"configTrustClaude":true}`)
	refused("below a repository without the answer", below, "Project("+above.Name+")")

	// The answers are there after a restart. A folder that is registered anew
	// is asked about anew.
	kept := func() string {
		t.Helper()
		reg, projects, err := openProjects(root, "")
		if err != nil {
			t.Fatal(err)
		}
		defer reg.db.Close()
		names := []string{}
		for _, project := range projects {
			if project.ConfigTrustClaude {
				names = append(names, project.Name)
			}
		}
		slices.Sort(names)
		return strings.Join(names, " ")
	}
	if got := kept(); got != "below first second" {
		t.Errorf("kept the answers for: %s", got)
	}
	if rec := f.do("DELETE", "/api/projects/"+first.ID, ""); rec.Code >= 300 {
		t.Fatalf("leaving: %d %s", rec.Code, rec.Body)
	}
	refused("the same folder as a new Project", register("first", true), "아직 신뢰하지 않았습니다")
	if got := kept(); got != "below second" {
		t.Errorf("kept the answers for: %s", got)
	}
}

// ez-code's tools come over the process's own pipe, and can only be for its
// chat.
func TestClaudeGetsEzCodesToolsOverItsPipe(t *testing.T) {
	c, stage := startStagedClaude(t)
	sid := c.create(claudeDefault, "anthropic/haiku")
	c.create(claudeDefault, "anthropic/haiku")
	p := c.turn(stage, sid, "Draw")
	if i := slices.Index(p.args, "--mcp-config"); i < 0 || p.args[i+1] != claudeToolsConfig {
		t.Fatalf("started with %q", p.args)
	}
	n := 0
	send := func(server, method string, params obj) string {
		n++
		id := fmt.Sprintf("mcp-%d", n)
		message := obj{"jsonrpc": "2.0", "id": n, "method": method, "params": params}
		p.says(obj{"type": "control_request", "request_id": id, "request": obj{"subtype": "mcp_message", "server_name": server, "message": message}})
		return id
	}
	ask := func(method string, params obj) obj {
		t.Helper()
		id := send(claudeTools, method, params)
		answer := object(p.hears(t, "control_response")["response"])
		if answer["subtype"] != "success" || answer["request_id"] != id {
			t.Fatalf("%s: %v", method, answer)
		}
		var reply obj
		_ = json.Unmarshal([]byte(agentLine(object(object(answer["response"])["mcp_response"]))), &reply)
		return reply
	}
	if hello := object(ask("initialize", obj{})["result"]); object(hello["serverInfo"])["name"] != claudeTools {
		t.Errorf("the server says %v", hello)
	}
	tools := rows(object(ask("tools/list", nil)["result"])["tools"])
	for _, v := range tools {
		tool := object(v)
		schema := object(tool["inputSchema"])
		if properties := object(schema["properties"]); object(tool["_meta"])["anthropic/alwaysLoad"] != true || properties["session_id"] != nil || properties["message_id"] != nil ||
			strings.HasPrefix(str(tool["name"]), "ez_surface") && properties["slot"] == nil || strings.Contains(agentLine(obj{"": schema["required"]}), "session_id") {
			t.Errorf("%s is offered with %v", tool["name"], schema)
		}
	}
	if len(tools) == 0 {
		t.Error("no tools are offered")
	}
	card := func(call, title, kind string) obj {
		document := obj{"kind": kind, "title": title, "fallback": "All is well"}
		if kind == "form" {
			document["fields"] = []any{obj{"id": "name", "label": "Name", "type": "text"}}
		} else {
			document["sections"] = []any{obj{"title": "Status", "text": "Good"}}
		}
		p.says(claudeAnswers("msg_"+call, claudeCallsAs(call, "mcp__"+claudeTools+"__ez_surface", obj{"document": document})))
		return obj{"name": "ez_surface", "arguments": obj{"document": document}, "_meta": obj{"claudecode/toolUseId": call}}
	}
	if reply := ask("tools/call", card("toolu_1", "A card", "review")); reply["error"] != nil || object(reply["result"])["isError"] == true {
		t.Errorf("drawing: %v", reply)
	}
	owner := surfaceOwner{Session: c.p.ID + "~" + sid, Native: sid, Provider: c.p.ID, Project: "p1", Workspace: "w1", Directory: c.work}
	if cards, err := c.state.surfaces.listSurfaces(owner, c.p); err != nil || len(cards) != 1 || cards[0].Title != "A card" || cards[0].Message != "msg_toolu_1" || cards[0].Call != "toolu_1" {
		t.Errorf("cards = %+v, %v", cards, err)
	}

	send("somebody-elses", "tools/list", nil)
	if answer := object(p.hears(t, "control_response")["response"]); answer["subtype"] != "error" {
		t.Errorf("a server ez-code does not have: %v", answer)
	}
	// A form waits for the user. When the run is stopped, nobody waits for the form.
	id := send(claudeTools, "tools/call", card("toolu_2", "A form", "form"))
	open := func() int {
		cards, _ := c.state.surfaces.listSurfaces(owner, c.state.providers[c.p.ID])
		return len(slices.DeleteFunc(cards, func(s generatedSurface) bool { return s.State != "pending" }))
	}
	c.soon("asked with a form", func() bool { return open() == 1 })
	p.says(obj{"type": "control_cancel_request", "request_id": id})
	c.soon("without the form", func() bool { return open() == 0 })
	p.ends()
	c.ends(sid)
	select {
	case m := <-p.heard:
		t.Errorf("the adapter wrote %s", agentLine(m))
	default:
	}

	// Where they are switched off, a server of the repository's can have the
	// name, and is not to work unasked.
	c.config.PluginPolicy = "disabled"
	c.restart()
	given := make(chan string, 16)
	stage.control = func(_ *claudeActor, request obj) any {
		if request["subtype"] == "apply_flag_settings" {
			given <- agentLine(request)
		}
		return nil
	}
	p = c.turn(stage, c.create(claudeDefault, "anthropic/haiku"), "Draw")
	select {
	case rules := <-given:
		if slices.Contains(p.args, "--mcp-config") || strings.Contains(rules, claudeTools) {
			t.Errorf("without the tools it is started with %q and %s", p.args, rules)
		}
	default:
		t.Error("the process has taken a message without its rules")
	}
}

// The first recording was made by hand and with an account. It says less than
// the others, and has the account's limit.
func TestClaudeFollowsTheFirstRecording(t *testing.T) {
	c, stage := startStagedClaude(t)
	raw, err := os.ReadFile("testdata/agent-cli/claude-code-2.1.357.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	sid := c.create(claudeManual, "anthropic/haiku")
	var p *claudeActor
	var sent any
	for line := range strings.Lines(strings.ReplaceAll(string(raw), "/work/project", c.work)) {
		var row struct {
			Dir string
			M   obj
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal(err)
		}
		m := row.M
		switch kind := str(m["type"]); {
		case row.Dir == "out" && kind == "user":
			c.send(sid, "msg_"+token()[:26], "Go")
			p = stage.of(sid)
			sent = p.hears(t, "user")["uuid"]
		case row.Dir == "out" && object(m["request"])["subtype"] == "interrupt":
			if _, err := c.call("POST", c.p.sessionPath(sid)+"/interrupt", obj{}); err != nil {
				t.Fatal(err)
			}
		case row.Dir == "out", kind == "control_response":
		case kind == "control_request":
			p.says(m)
			reply, event := AttentionReply{Action: "once"}, "permission.asked"
			if object(m["request"])["tool_name"] == "AskUserQuestion" {
				reply, event = AttentionReply{Action: "answer", Answers: obj{"q0": "Blue"}}, "form.created"
			}
			c.reply(c.asked(event), reply)
			p.hears(t, "control_response")
		default:
			p.says(m)
			if m["subtype"] == "init" {
				p.says(obj{"type": "command_lifecycle", "command_uuid": sent, "state": "started"})
			}
			if kind == "result" {
				p.says(obj{"type": "system", "subtype": "session_state_changed", "state": "idle"})
			}
		}
	}
	c.ends(sid)
	var ends []string
	for _, e := range c.events {
		if how, ok := strings.CutPrefix(str(e["type"]), "session.execution."); ok {
			ends = append(ends, how)
		}
	}
	if !slices.Equal(ends, []string{"started", "interrupted", "started", "succeeded"}) {
		t.Errorf("the runs: %q", ends)
	}
	plans := eventsOf(c.events, "session.plan.updated")
	if got := agentLine(plans[len(plans)-1]); len(plans) != 8 || strings.Count(got, `"status":"completed"`) != 2 || strings.Count(got, `"status":"in_progress"`) != 1 ||
		!strings.Contains(got, `{"content":"Create notes.txt containing hello","status":"completed"}`) {
		t.Errorf("the plan after %d changes: %s", len(plans), got)
	}
	if n := len(eventsOf(c.events, "session.notice")); n != 0 || strings.Contains(c.p.logs.Text(), "does not know") {
		t.Errorf("%d notices, and the log says\n%s", n, c.p.logs.Text())
	}
	mux, limits := http.NewServeMux(), httptest.NewRecorder()
	c.state.providerUXRoutes(mux)
	mux.ServeHTTP(limits, httptest.NewRequest("GET", "/api/providers/claude/quota", nil))
	if got := limits.Body.String(); !strings.Contains(got, `"supported":true`) || !strings.Contains(got, `"label":"5시간"`) || !strings.Contains(got, `"resetsAt":"2027-01-15T08:00:00Z"`) {
		t.Errorf("the limits: %s", got)
	}
}

// The Daemon knows that a message was not sent, and says why.
func TestClaudeRefusalReachesTheUser(t *testing.T) {
	c, stage := startStagedClaude(t)
	sid := c.create(claudeDefault, "anthropic/haiku")
	c.writes(sid, claudeEntries(c.work, claudeSaid("Go"), claudeAnswers("msg_1", claudeSays("Done.")))...)
	stage.sessions = `[{"sessionId":"` + sid + `"}]`
	row := c.row(sid)
	if receipt, err := c.state.submitNativePrompt(t.Context(), c.p, row, "msg_"+token()[:26], "Go on", nativePromptOptions{}); err != nil || receipt.Status != "rejected" {
		t.Errorf("the message is %q, %v", receipt.Status, err)
	}
	if notice := c.sees("session.notice"); notice["level"] != "error" || notice["message"] != errClaudeElsewhere.Error() {
		t.Errorf("the reason: %v", notice)
	}
}

// A session is listed again after a restart until Claude Code has a file of it,
// and from then on for as long as that is there, wherever it is.
func TestClaudeSessionsAreFoundAgain(t *testing.T) {
	c, stage := startStagedClaude(t)
	projects := filepath.Join(c.config.Profile, "projects")
	name, _ := claudeProjectName(c.work)
	sid, waits, terminal := c.create(claudeManual, "anthropic/haiku"), c.create(claudeManual, "anthropic/haiku"), claudeNewID()
	c.writes(terminal, claudeEntries(c.work, claudeSaid("Begin"), claudeAnswers("msg_1", claudeSays("Begun.")))...)
	c.listed()
	c.row(terminal)
	for _, id := range []string{sid, terminal} {
		p := c.turn(stage, id, "Go")
		c.saves(id, p, "Go")
		p.ends()
		c.ends(id)
	}
	move := func(id, to string) {
		t.Helper()
		makeDirs(t, filepath.Join(projects, to))
		if err := os.Rename(filepath.Join(projects, name, id+".jsonl"), filepath.Join(projects, to, id+".jsonl")); err != nil {
			t.Fatal(err)
		}
	}
	move(terminal, "elsewhere")
	if got := claudeOutline(c.messages(terminal)); !strings.Contains(got, "Go") {
		t.Errorf("a session that was moved:\n%s", got)
	}
	expect := func(when string, want ...string) {
		t.Helper()
		seen := c.listed()
		for id, what := range map[string]string{sid: "sent", waits: "unsent", terminal: "moved"} {
			if _, there := seen[id]; there != slices.Contains(want, what) {
				t.Errorf("%s the %s session is listed: %v", when, what, there)
			}
		}
	}
	expect("at first", "sent", "unsent", "moved")
	c.restart()
	if _, err := c.call("GET", c.p.sessionPath(waits), nil); err != nil {
		t.Errorf("an unsent session: %v", err)
	}
	expect("after a restart", "sent", "unsent", "moved")
	for _, path := range []string{filepath.Join(projects, name, sid+".jsonl"), filepath.Join(projects, "elsewhere", terminal+".jsonl")} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	expect("after Claude Code removed them", "unsent")
	c.restart()
	expect("after another restart", "unsent")
}

// The end of a transcript says the same of the last answers as all of it does,
// however little is read at first.
func TestClaudeLatestAnswersComeFromTheEnd(t *testing.T) {
	c, stage := startStagedClaude(t)
	sid := c.create(claudeManual, "anthropic/haiku")
	var entries []obj
	turn := func(i int, more ...obj) {
		id := strconv.Itoa(i)
		entries = append(append(entries, claudeSaid("Go "+id),
			claudeAnswers("msg_a"+id, claudeSays("Two at once."), claudeCallsAs("toolu_"+id+"a", "Bash", obj{"command": "ls"})),
			claudeAnswers("msg_a"+id, claudeCallsAs("toolu_"+id+"b", "Bash", obj{"command": "pwd"})),
			claudeGives("toolu_"+id+"a", "a", obj{"stdout": "a"}), claudeGives("toolu_"+id+"b", strings.Repeat("b", 300*i), obj{"stdout": "b"})), more...)
		entries = append(entries, claudeAnswers("msg_b"+id, claudeSays("Done "+id)))
	}
	for i := range 12 {
		turn(i)
	}
	entries = append(entries, obj{"type": "system", "subtype": "compact_boundary", "content": "Compacted"},
		obj{"type": "user", "isCompactSummary": true, "message": obj{"role": "user", "content": strings.Repeat("What was. ", 7<<10)}})
	for i := range 40 {
		turn(100 + i%7*10 + i)
	}
	lines := claudeEntries(c.work, entries...)
	// The user went back to an earlier message and said something else.
	var before obj
	if err := json.Unmarshal([]byte(lines[len(lines)-40]), &before); err != nil {
		t.Fatal(err)
	}
	again := claudeSaid("Something else")
	again["parentUuid"] = before["parentUuid"]
	back := claudeEntries(c.work, again, claudeAnswers("msg_c", claudeSays("Else.")), claudeSaid("On"), claudeAnswers("msg_d", claudeSays("On.")))
	c.writes(sid, append(lines, back...)...)

	a := stage.adapter
	path := a.transcript(sid)
	var reader claudeReader
	read, _, err := reader.next(path)
	if err != nil {
		t.Fatal(err)
	}
	log := newClaudeLog()
	for _, line := range read {
		log.add(line, false)
	}
	answers := func(items []obj) []obj {
		return slices.DeleteFunc(items, func(m obj) bool { return m["type"] != "assistant" })
	}
	all := answers(log.messages(0))
	if len(all) < 60 {
		t.Fatalf("%d answers", len(all))
	}
	for _, step := range []int64{100, 3000, 20000, claudePeek, 1 << 30} {
		for _, n := range []int{1, 2, 33, len(all), len(all) + 5} {
			items, err := claudeLatestBy(step, path, n, nil)
			got := answers(items)
			n = min(n, len(all))
			if err != nil || len(got) < n || agentLine(obj{"": got[len(got)-n:]}) != agentLine(obj{"": all[len(all)-n:]}) {
				t.Errorf("the last %d answers from steps of %d: %d, %v", n, step, len(got), err)
			}
		}
	}

	// The Daemon asks for them for every session when it starts.
	c.restart()
	c.listed()
	copied := c.fork(sid)
	c.restart()
	a = stage.adapter
	c.listed()
	events, err := c.p.v2ExecutionMessages(t.Context(), sid)
	if err != nil || len(events) == 0 || object(events[len(events)-1]["data"])["assistantMessageID"] != "msg_d" {
		t.Errorf("what runs: %d events, %v", len(events), err)
	}
	for _, id := range []string{sid, copied} {
		if _, err := c.call("GET", c.p.sessionPath(id), nil); err != nil {
			t.Error(err)
		}
		a.mu.Lock()
		if chat := a.chats[id]; chat.read || len(chat.log.entries) != 0 {
			t.Errorf("%d entries were kept", len(chat.log.entries))
		}
		a.mu.Unlock()
	}
}

// A chat is as old as its last message, however much Claude Code wrote behind
// it. When that is too much, the time that was known stays.
func TestClaudeListKnowsTheLastMessage(t *testing.T) {
	c, stage := startStagedClaude(t)
	sid := claudeNewID()
	at := func(minute int, e obj) obj {
		e["timestamp"] = fmt.Sprintf("2026-01-02T03:%02d:00.000Z", minute)
		return e
	}
	updated := func() string {
		t.Helper()
		n, _ := object(c.listed()[sid]["time"])["updated"].(float64)
		return time.UnixMilli(int64(n)).UTC().Format("15:04")
	}
	c.writes(sid, claudeEntries(c.work, at(1, claudeSaid("Begin")), at(2, claudeAnswers("msg_1", claudeSays(strings.Repeat("Long. ", 20<<10)))),
		at(3, claudeSaid("Go on")), at(4, claudeAnswers("msg_2", claudeSays("Done."))))...)
	c.writes(sid, agentLine(obj{"type": "api-request-blob", "sessionId": sid, "blob": strings.Repeat("x", 90<<10)}))
	if got := updated(); got != "03:04" {
		t.Errorf("with a long line at the end: %s", got)
	}
	c.writes(sid, agentLine(obj{"type": "api-request-blob", "sessionId": sid, "blob": strings.Repeat("x", claudePeekMost+1)}))
	if got := updated(); got != "03:04" {
		t.Errorf("with more than is read: %s", got)
	}
	stage.adapter.mu.Lock()
	model := stage.adapter.files[stage.adapter.chats[sid].path].model
	stage.adapter.mu.Unlock()
	if model == "" {
		t.Error("its model is not known any more")
	}

	// A copy is as old as itself, with a longer conversation before it than the
	// start of the file has.
	copied := claudeNewID()
	long := claudeAnswers("msg_1", claudeSays(strings.Repeat("Long. ", 20<<10)))
	long["requestSessionId"], long["sessionId"] = sid, copied
	last := claudeAnswers("msg_2", claudeSays("Done."))
	last["requestSessionId"], last["sessionId"] = sid, copied
	c.writes(copied, claudeEntries(c.work, at(1, claudeSaid("Begin")), at(2, long), at(3, claudeSaid("Go on")), at(4, last), at(9, claudeSaid("Else")), at(10, claudeAnswers("msg_3", claudeSays("Else."))))...)
	n, _ := object(c.listed()[copied]["time"])["created"].(float64)
	if got := time.UnixMilli(int64(n)).UTC().Format("15:04:05.000"); got != "03:04:00.001" {
		t.Errorf("the copy was made at %s", got)
	}
}
