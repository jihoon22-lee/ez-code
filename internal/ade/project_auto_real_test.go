package ade

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// These have the official CLIs work in a Project that goes on without asking. The
// Daemon looks at what waits for an answer whenever they ask, as it always does.

// autoRun is a session of a real CLI in the Project "p1".
type autoRun struct {
	t     *testing.T
	s     *State
	p     *Provider // for the Workspace
	row   Session
	until func(what string, check func(typ string, data obj) bool) obj
	n     int
}

// projects registers the others, with the folders they are in.
func (r *autoRun) projects(folders map[string]string) {
	r.t.Helper()
	r.s.mu.Lock()
	for id, folder := range folders {
		r.s.projects[id] = Project{ID: id, Name: id, Directory: folder, Workspaces: []Workspace{{ID: "w-" + id, Directory: folder}}}
	}
	r.s.projectsChanged()
	ids := []string{}
	for id := range r.s.projects {
		ids = append(ids, id)
	}
	r.s.mu.Unlock()
	for _, id := range ids {
		if _, err := r.s.registry.db.Exec("INSERT INTO projects(id,name,directory,repository) VALUES(?,?,?,'')", id, id, r.s.projects[id].Directory); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *autoRun) goOn(on bool) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	project := r.s.projects["p1"]
	project.Auto = on
	r.s.projects["p1"] = project
}

func (r *autoRun) allow(kind string, targets ...string) {
	r.t.Helper()
	if err := r.s.allowAccess(r.t.Context(), "p1", kind, targets...); err != nil {
		r.t.Fatal(err)
	}
}

// left is what the user gets to see until the run is over. They refuse it.
func (r *autoRun) left() (cards []AttentionRequest) {
	r.t.Helper()
	for {
		over := false
		r.until("a question or the end of the run", func(typ string, data obj) bool {
			how, run := strings.CutPrefix(typ, "session.execution.")
			over = run && how != "started" && data["sessionID"] == r.row.Native
			return over || typ == "permission.asked" || typ == "form.created"
		})
		if over {
			return cards
		}
		if err := r.s.refreshScope(r.t.Context(), r.p, false); err != nil {
			r.t.Fatal(err)
		}
		r.s.mu.Lock()
		var open []AttentionRequest
		for _, item := range r.s.inbox {
			if item.Status == "pending" {
				open = append(open, item.AttentionRequest)
			}
		}
		r.s.mu.Unlock()
		for _, request := range open {
			cards = append(cards, request)
			if err := r.p.replyAttention(r.t.Context(), request, AttentionReply{Action: "reject"}); err != nil {
				r.t.Fatal(err)
			}
		}
	}
}

// marked are the uses of tools in the last answer that the user was not asked
// about, with the reasons.
func (r *autoRun) marked() (reasons []autoReason) {
	r.t.Helper()
	messages, _, err := r.p.historyPage(r.t.Context(), r.row.Native, historyCursor{}, 50, true)
	if err != nil {
		r.t.Fatal(err)
	}
	r.s.showAnswered(r.t.Context(), storedKey(r.row.StorageScope, r.row.Key), messages)
	for _, message := range messages {
		if message.Role == "user" {
			reasons = nil
		}
		for _, part := range message.Parts {
			if part.Auto != "" {
				reasons = append(reasons, part.Auto)
			}
		}
	}
	return reasons
}

// autoStep is one message to the agent and what the user gets to see for it.
type autoStep struct {
	line string
	// left is what the user is asked about, if anything: "project" and the IDs
	// of other Projects, "unknown", or the reason on the card.
	left   string
	marks  int  // the uses of tools that the Daemon allowed
	happen bool // whether what the line names in the end is there afterwards
}

// expect sends a line and compares.
func (r *autoRun) expect(send func(id, text string), file string, step autoStep) {
	r.t.Helper()
	r.n++
	send(fmt.Sprintf("msg_0000000000000000000000%04d", r.n), "RUN "+step.line)
	var left []string
	for _, card := range r.left() {
		switch {
		case card.Boundary == "project" && card.BoundaryUnknown:
			left = append(left, "unknown")
		case card.Boundary == "project":
			left = append(left, strings.TrimSpace("project "+targetsOf(card)))
		default:
			left = append(left, card.Kind+": "+card.BoundaryHeld)
		}
	}
	marks := r.marked()
	if got := strings.Join(left, ", "); got != step.left || len(marks) != step.marks || slices.ContainsFunc(marks, func(reason autoReason) bool { return reason != autoSwitch }) {
		r.t.Errorf("%s: the user saw %q, want %q; marked %q, want %d", step.line, got, step.left, marks, step.marks)
	}
	if _, err := os.Stat(file); file != "" && (err == nil) != step.happen {
		r.t.Errorf("%s: %s is there: %v", step.line, file, err == nil)
	}
}

func TestRealClaudeGoesOnWithoutAsking(t *testing.T) {
	var model *claudeFixture
	base := ""
	model = newClaudeFixture(t, func(user string, step int) []obj {
		words := strings.SplitN(user, " ", 3)
		text := strings.ReplaceAll(words[2], "BASE", base)
		switch bash := func(command string) obj { return claudeCalls("Bash", obj{"command": command, "description": "Do it"}) }; {
		case words[1] == "Two" && step == 0: // in one message
			first, second, _ := strings.Cut(text, " THEN ")
			return []obj{bash(first), bash(second)}
		case words[1] == "Agent" && step == 0:
			return []obj{claudeCalls("Agent", obj{"description": "Do it", "subagent_type": "general-purpose", "run_in_background": false, "prompt": "RUN Bash " + text})}
		case words[1] == "Plan" && step == 0:
			return []obj{claudeCalls("Write", obj{"file_path": model.planFile(), "content": "# Plan\n"})}
		case words[1] == "Plan" && step == 1:
			return []obj{claudeCalls("ExitPlanMode", obj{})}
		case step > 0:
			return []obj{claudeSays("Over.")}
		case words[1] == "Bash":
			return []obj{bash(text)}
		case words[1] == "Write":
			return []obj{claudeCalls("Write", obj{"file_path": text, "content": "x\n"})}
		case words[1] == "Read":
			return []obj{claudeCalls("Read", obj{"file_path": text})}
		case words[1] == "Ask":
			return []obj{claudeCalls("AskUserQuestion", obj{"questions": []obj{{"question": "Which?", "header": "Kind", "multiSelect": false,
				"options": []obj{{"label": "A", "description": "a"}, {"label": "B", "description": "b"}}}}})}
		}
		return []obj{claudeSays("What?")}
	})
	c := startRealClaude(t, model, "")
	base = filepath.Dir(c.work)
	for _, dir := range []string{"beside", "used"} {
		makeDirs(t, filepath.Join(base, dir))
		makeGitFile(t, filepath.Join(base, dir), "a.txt", "text\n")
	}
	makeDirs(t, filepath.Join(c.work, "sub"))
	makeGitFile(t, filepath.Join(c.work, "sub"), "name", "nine")
	sid := c.create(claudeDefault, "anthropic/haiku")
	r := &autoRun{t: t, s: c.state, p: c.p, row: c.row(sid), until: c.until}
	r.projects(map[string]string{"beside": filepath.Join(base, "beside"), "used": filepath.Join(base, "used")})
	r.allow(accessUse, "used")
	if err := c.state.ensureProjectScope(t.Context(), c.p, r.row, nil); err != nil {
		t.Fatal(err)
	}
	send := func(id, text string) { c.send(sid, id, text) }
	at := func(name string) string { return filepath.Join(base, name) }

	r.expect(send, at("work/off.txt"), autoStep{line: "Bash touch off.txt", left: "permission: "})
	r.goOn(true)
	for _, step := range []struct {
		file string
		autoStep
	}{
		{at("work/one.txt"), autoStep{line: "Bash touch one.txt", marks: 1, happen: true}},
		{at("work/one.txt"), autoStep{line: "Bash rm -rf one.txt", marks: 1}},
		{at("work/two.txt"), autoStep{line: "Write two.txt", marks: 1, happen: true}},
		// Claude Code itself guards this one, whatever the rules say.
		{at("work/.git/hooks/three"), autoStep{line: "Write .git/hooks/three", marks: 1, happen: true}},
		{at("work/four.txt"), autoStep{line: "Agent touch four.txt", marks: 1, happen: true}},
		{at("used/five.txt"), autoStep{line: "Bash touch BASE/used/five.txt", marks: 1, happen: true}},
		{at("beside/six.txt"), autoStep{line: "Bash touch BASE/beside/six.txt", left: "project beside"}},
		{"", autoStep{line: "Read BASE/beside/a.txt", left: "project beside"}},
		{"", autoStep{line: "Ask x", left: "form: "}},
		// The shell stays in the folder that a command goes to.
		{at("beside/seven.txt"), autoStep{line: "Two cd sub THEN touch ../../beside/seven.txt", left: "project beside"}},
		{at("beside/seven.txt"), autoStep{line: "Bash touch ../../beside/seven.txt", left: "project beside"}},
		{at("work/eight.txt"), autoStep{line: "Bash touch ../eight.txt", marks: 1, happen: true}},
		{at("work/sub/nine.txt"), autoStep{line: "Bash touch \"$(cat name).txt\"", left: "unknown"}},
	} {
		r.expect(send, step.file, step.autoStep)
	}
	r.allow(accessUnknown, "")
	r.expect(send, at("work/sub/nine.txt"), autoStep{line: "Bash touch \"$(cat name).txt\"", marks: 1, happen: true})

	c.mode(sid, claudePlan)
	r.expect(send, at("work/ten.txt"), autoStep{line: "Write ten.txt", left: "permission: " + leftByMode})
	r.expect(send, "", autoStep{line: "Plan x", left: "form: "})
	c.mode(sid, claudeDefault)
	r.goOn(false)
	r.expect(send, at("work/sub/eleven.txt"), autoStep{line: "Bash touch eleven.txt", left: "permission: "})
}

func TestRealCodexGoesOnWithoutAsking(t *testing.T) {
	base := ""
	model := newCodexFixture(t, func(user string, step int) []obj {
		words := strings.SplitN(user, " ", 3)
		if step > 0 {
			return []obj{codexSays("Over.")}
		}
		return []obj{codexCalls("exec_command", obj{"cmd": strings.ReplaceAll(words[2], "BASE", base), "sandbox_permissions": "require_escalated", "justification": "Do it?"})}
	})
	c := startRealCodex(t, model, "model = \"gpt-5.5\"\n")
	base = filepath.Dir(c.work)
	for _, dir := range []string{"beside", "used"} {
		makeDirs(t, filepath.Join(base, dir))
	}
	makeGitFile(t, c.work, "name", "four")
	sid := c.create(codexWorkspace, "gpt-5.5")
	c.state.controls = map[string]*providerControl{c.p.ID: {config: c.p.Config, lifecycle: "running"}}
	r := &autoRun{t: t, s: c.state, p: c.p, row: c.state.sessions[c.p.ID+"~"+sid], until: c.until}
	r.projects(map[string]string{"beside": filepath.Join(base, "beside"), "used": filepath.Join(base, "used")})
	r.allow(accessUse, "used")
	send := func(id, text string) { c.send(sid, id, text) }
	at := func(name string) string { return filepath.Join(base, name) }

	r.expect(send, at("work/off.txt"), autoStep{line: "Bash touch off.txt", left: "permission: "})
	r.goOn(true)
	r.expect(send, at("one.txt"), autoStep{line: "Bash touch BASE/one.txt", marks: 1, happen: true}) // nobody registered that folder
	r.expect(send, at("one.txt"), autoStep{line: "Bash rm -rf BASE/one.txt", marks: 1})
	r.expect(send, at("used/two.txt"), autoStep{line: "Bash touch BASE/used/two.txt", marks: 1, happen: true})
	r.expect(send, at("beside/three.txt"), autoStep{line: "Bash touch ../beside/three.txt", left: "project beside"})
	r.expect(send, at("work/four.txt"), autoStep{line: "Bash touch \"$(cat name).txt\"", left: "unknown"})
	r.allow(accessUnknown, "")
	r.expect(send, at("work/four.txt"), autoStep{line: "Bash touch \"$(cat name).txt\"", marks: 1, happen: true})
	c.mode(sid, codexReadOnly)
	r.expect(send, at("work/five.txt"), autoStep{line: "Bash touch five.txt", left: "permission: " + leftByMode})
	c.mode(sid, codexWorkspace)
	r.goOn(false)
	r.expect(send, at("work/six.txt"), autoStep{line: "Bash touch six.txt", left: "permission: "})
}

// realAutoRun is a session of a CLI on PATH in a Project of its own. as sets the
// mode of the session and gives what sends a message in it.
func realAutoRun(t *testing.T, cli func(*testing.T, *State) realCLI, script func(user string, results int) scriptedReply) (r *autoRun, base string, as func(agent string) func(id, text string)) {
	t.Helper()
	s, _ := storeFixture(t)
	real := cli(t, s)
	p, err := real.start(t.Context(), newScriptedModel(t, script))
	if err != nil {
		t.Fatal(err)
	}
	client := realSignalClient(t, p, real.work)
	sid := client.create(real.agent, "")
	key := keepRealSession(s, p, real.work, Session{Native: sid})
	s.controls = map[string]*providerControl{p.ID: {config: p.Config, lifecycle: "running"}}
	base = filepath.Dir(real.work)
	makeDirs(t, filepath.Join(base, "beside"))
	r = &autoRun{t: t, s: s, p: client.p, row: s.sessions[key], until: func(what string, check func(typ string, data obj) bool) obj {
		t.Helper()
		limit := time.After(45 * time.Second)
		var seen []string
		for {
			select {
			case e := <-client.stream:
				seen = append(seen, clippedText(agentLine(e), 300))
				if data := object(e["data"]); check(str(e["type"]), data) {
					return data
				}
			case <-limit:
				t.Fatalf("no %s; last events:\n%s", what, strings.Join(seen[max(0, len(seen)-12):], "\n"))
			}
		}
	}}
	r.projects(map[string]string{"beside": filepath.Join(base, "beside")})
	return r, base, func(agent string) func(id, text string) {
		t.Helper()
		if _, err := client.p.call(t.Context(), "POST", client.p.sessionPath(sid)+"/agent", obj{"agent": agent}); err != nil {
			t.Fatal(err)
		}
		return func(id, text string) {
			t.Helper()
			if _, err := client.p.sendPrompt(context.WithoutCancel(t.Context()), sid, text, agent, "mock/mock-llm", id); err != nil {
				t.Fatalf("prompt: %v", err)
			}
		}
	}
}

// runsInBash is a model that runs each command once. A CLI can put words of its
// own after those of the user.
func runsInBash() func(user string, results int) scriptedReply {
	var ran sync.Map
	return func(user string, _ int) scriptedReply {
		_, command, _ := strings.Cut(user, "RUN Bash ")
		command, _, found := strings.Cut(command, " END")
		if _, again := ran.LoadOrStore(command, true); again || !found {
			return scriptedReply{text: "Over."}
		}
		return scriptedReply{calls: []scriptedCall{{"bash", obj{"command": command}}}}
	}
}

func TestRealOMPGoesOnWithoutAsking(t *testing.T) {
	r, base, as := realAutoRun(t, realOMP, runsInBash())
	at := func(name string) string { return filepath.Join(base, name) }
	r.expect(as("default"), at("work/off.txt"), autoStep{line: "Bash touch off.txt END", left: "permission: "})
	r.goOn(true)
	r.expect(as("default"), at("work/one.txt"), autoStep{line: "Bash touch one.txt END", marks: 1, happen: true})
	r.expect(as("default"), at("work/one.txt"), autoStep{line: "Bash rm -rf one.txt END", marks: 1})
	r.expect(as("default"), at("beside/two.txt"), autoStep{line: "Bash touch ../beside/two.txt END", left: "project beside"})
	r.expect(as("plan"), at("work/three.txt"), autoStep{line: "Bash touch three.txt END", left: "permission: " + leftByMode})
	r.goOn(false)
	r.expect(as("default"), at("work/four.txt"), autoStep{line: "Bash touch four.txt END", left: "permission: "})
}

// Pi asks nothing by itself. What an extension of the user wants to have confirmed
// is for them to answer.
func TestRealPiLeavesConfirmationsToTheUser(t *testing.T) {
	r, base, as := realAutoRun(t, func(t *testing.T, s *State) realCLI {
		cli := realPi(t, s)
		extensions := filepath.Join(filepath.Dir(cli.work), "agent", "extensions")
		makeDirs(t, extensions)
		makeGitFile(t, extensions, "guard.ts", `export default function (pi) {
  pi.on("tool_call", async (e, ctx) => {
    if (e.toolName === "bash" && e.input.command.includes("guarded") && !(await ctx.ui.confirm("Run it?", e.input.command))) return { block: true, reason: "The user said no." };
  });
}
`)
		return cli
	}, runsInBash())
	at := func(name string) string { return filepath.Join(base, name) }
	r.goOn(true)
	r.expect(as("build"), at("work/one.txt"), autoStep{line: "Bash touch one.txt END", happen: true})
	r.expect(as("build"), at("work/guarded.txt"), autoStep{line: "Bash touch guarded.txt END", left: "permission: " + leftAsDecision})
}
