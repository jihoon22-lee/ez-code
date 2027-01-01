package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"ez-code/internal/progress"
	"ez-code/internal/tasks"
)

// These run the official CLIs found on PATH. CI runs them once for each
// supported version.

func makeDirs(t *testing.T, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func useScriptedOMPModel(t *testing.T, agentDir string, model *scriptedModel) {
	t.Helper()
	makeGitFile(t, agentDir, "models.yml", fmt.Sprintf("providers:\n  mock:\n    baseUrl: %s/v1\n    api: openai-completions\n    apiKey: test-key\n    models:\n      - id: mock-llm\n        name: Mock LLM\n        reasoning: true\n        contextWindow: 128000\n        maxTokens: 4096\n", model.url))
}

func useScriptedPiModel(t *testing.T, agentDir string, model *scriptedModel) {
	t.Helper()
	makeGitFile(t, agentDir, "settings.json", `{"defaultProvider":"mock","defaultModel":"mock-llm"}`)
	makeGitFile(t, agentDir, "models.json", fmt.Sprintf(`{"providers":{"mock":{"baseUrl":"%s/v1","api":"openai-completions","apiKey":"test-key","models":[{"id":"mock-llm","name":"Mock LLM","contextWindow":128000,"maxTokens":4096}]}}}`, model.url))
}

// A CLI can still be writing its profile when the model has replied.
// The test context is cancelled before cleanup. Wait for the Provider
// to reap its workers before TempDir starts removing the profile.
func realSignalClient(t *testing.T, p *Provider, work string) *scriptedClient {
	t.Helper()
	t.Cleanup(func() {
		select {
		case <-p.exited:
		case <-time.After(30 * time.Second):
			t.Errorf("%s did not exit after the test context ended", p.Name)
		}
	})
	return newScriptedClient(t, p, work)
}

func TestRealOMPReportsItsProgress(t *testing.T) {
	bin, err := exec.LookPath("omp")
	if err != nil {
		t.Skip("no omp on PATH")
	}
	todo := func(args obj) scriptedCall { return scriptedCall{"todo", args} }
	model := newScriptedModel(t, func(user string, results int) scriptedReply {
		switch {
		case strings.Contains(user, "Look at README"): // the subagent
			if results == 0 {
				return scriptedReply{calls: []scriptedCall{{"read", obj{"path": "README.md"}}}}
			}
			return scriptedReply{text: "README holds a line."}
		case !strings.Contains(user, "Do the steps"): // OMP's note about it
			return scriptedReply{text: "Reader finished."}
		}
		switch results {
		case 0:
			return scriptedReply{think: "Plan first.", text: "Starting.", calls: []scriptedCall{todo(obj{"op": "init", "list": []obj{{"phase": "Work", "items": []string{"Write notes", "Run checks"}}}})}}
		case 1: // messages that only call tools
			return scriptedReply{calls: []scriptedCall{{"bash", obj{"command": "echo hi"}}}}
		case 2:
			return scriptedReply{calls: []scriptedCall{todo(obj{"op": "done", "task": "Write notes"}), {"write", obj{"path": "notes.txt", "content": "hello\n"}}}}
		case 4:
			return scriptedReply{calls: []scriptedCall{{"task", obj{"context": "Scratch repository.", "tasks": []obj{{"task": "Look at README", "solutionSpace": "Read only.", "name": "Reader"}}}}}}
		}
		return scriptedReply{text: "All done."}
	})
	dir := t.TempDir()
	agentDir, work := filepath.Join(dir, "agent"), filepath.Join(dir, "work")
	makeDirs(t, agentDir, work)
	useScriptedOMPModel(t, agentDir, model)
	makeGitFile(t, work, "README.md", "a line\n")
	fixtureGit(t, work, "init", "-q")
	s, _ := storeFixture(t)
	p, err := startOMPACPProviderWithSurfaces(t.Context(), Config{ID: "omp-real", Name: "OMP", Protocol: protocolOMPACP, PluginPolicy: "disabled",
		Executable: bin, Profile: filepath.Join(dir, "profile"), Management: "managed", Env: map[string]string{agentHome: agentDir}}, work, s.surfaces, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("omp %s", p.Version)
	client := realSignalClient(t, p, work)
	sid := client.create("default", "")
	events := client.prompt(sid, "default", "msg_signals", "Do the steps")
	checkLiveMessages(t, p, work, sid, events)

	plans := eventsOf(events, "session.plan.updated")
	if len(plans) != 2 {
		t.Fatalf("plans = %v", plans)
	}
	var plan []string
	for _, entry := range rows(plans[1]["entries"]) {
		plan = append(plan, str(object(entry)["content"])+"="+str(object(entry)["status"]))
	}
	if got := strings.Join(plan, ","); got != "Write notes=completed,Run checks=in_progress" {
		t.Fatalf("plan = %s", got)
	}
	var last obj
	for _, update := range eventsOf(events, "session.subagent.updated") {
		last = object(rows(update["agents"])[0])
	}
	if last["name"] != "Reader" || last["status"] != "succeeded" || last["task"] != "Look at README" || last["toolCount"] != float64(1) {
		t.Fatalf("subagent = %v", last)
	}
	// 19.8.0 gives the model a note about the finished subagent but does not
	// show it to the client.
	if shown := hasNotice(events, "Reader"); shown != (p.Version != "19.8.0") {
		t.Fatalf("note about the finished subagent shown = %v: %v", shown, eventsOf(events, "session.notice"))
	}
}

func TestRealPiReportsItsProgress(t *testing.T) {
	bin, err := exec.LookPath("pi")
	if err != nil {
		t.Skip("no pi on PATH")
	}
	model := newScriptedModel(t, func(_ string, results int) scriptedReply {
		switch results {
		case 0:
			plan := []obj{{"content": "Write notes", "status": "completed"}, {"content": "Run checks", "status": "in_progress"}}
			return scriptedReply{text: "Starting.", calls: []scriptedCall{{"ez_plan", obj{"todos": plan}}, {"bash", obj{"command": "echo hi"}}}}
		case 2:
			return scriptedReply{calls: []scriptedCall{{"read", obj{"path": "README.md"}}, {"write", obj{"path": "notes.txt", "content": "hello\n"}}}}
		}
		return scriptedReply{text: "All done."}
	})
	dir := t.TempDir()
	agentDir, work := filepath.Join(dir, "agent"), filepath.Join(dir, "work")
	makeDirs(t, filepath.Join(agentDir, "extensions"), work, filepath.Join(dir, "home"))
	useScriptedPiModel(t, agentDir, model)
	makeGitFile(t, filepath.Join(agentDir, "extensions"), "progress.ts", `export default function (pi) {
  let turns = 0;
  pi.on("session_start", (_e, ctx) => { ctx.ui.setTitle("pi - work"); ctx.ui.setWidget("steps", ["one", "two"]); });
  pi.on("turn_start", (_e, ctx) => ctx.ui.setStatus("steps", "turn " + ++turns));
  pi.on("tool_call", (e, ctx) => { if (e.toolName === "write") ctx.ui.notify("writing a file", "warning"); });
}
`)
	makeGitFile(t, work, "README.md", "a line\n")
	// The user's own Pi. Its home is a scratch one here.
	t.Setenv("HOME", filepath.Join(dir, "home"))
	s, _ := storeFixture(t)
	s.surfaces.toolDir = filepath.Join(dir, "agent-tools")
	p, err := startPiRPCProviderWithSurfaces(t.Context(), Config{ID: "pi-real", Name: "Pi", Protocol: protocolPiRPC,
		Executable: bin, Profile: agentDir, Management: "external", Env: map[string]string{agentHome: agentDir, piSessions: filepath.Join(dir, "history")}}, work, s.surfaces, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("pi %s", p.Version)
	client := realSignalClient(t, p, work)
	sid := client.create("build", "")
	events := client.prompt(sid, "build", "msg_signals", "Do the steps")
	checkLiveMessages(t, p, work, sid, events)

	texts := map[string]string{}
	for _, update := range eventsOf(events, "session.extension.updated") {
		texts[str(update["key"])] = str(update["text"])
	}
	if texts["status:steps"] != "turn 3" {
		t.Fatalf("extension texts = %v", texts)
	}
	if !hasNotice(events, "writing a file") {
		t.Fatalf("notices = %v", eventsOf(events, "session.notice"))
	}
	if !model.offered("ez_surface") {
		t.Fatalf("the user's Pi has no ez-code tools: %v", model.tools)
	}
	// Pi has no to-do list of its own; ez-code reads this one from the call.
	tracker := progress.New(work)
	for i, e := range events {
		tracker.Apply(str(e["type"]), object(e["data"]), int64(i+1))
	}
	if plan := tracker.Summary(progress.Context{Now: int64(len(events) + 1), Status: "idle"}).Plan; plan == nil || plan.Done != 1 || plan.Total != 2 || plan.Current != "Run checks" {
		t.Fatalf("plan = %+v", plan)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if results := strings.Join(model.results, "\n"); !strings.Contains(results, "1 of 2 steps left.") || !strings.Contains(model.system, "Use ez_plan before you begin") {
		t.Fatalf("tool results = %s, system prompt = %s", results, model.system)
	}
}

// realCLI is one of the CLIs on PATH with folders of its own.
type realCLI struct {
	work            string // the Project's folder
	agent, reviewer string
	start           func(ctx context.Context, model *scriptedModel) (*Provider, error)
}

func realOMP(t *testing.T, s *State) realCLI {
	t.Helper()
	bin, err := exec.LookPath("omp")
	if err != nil {
		t.Skip("no omp on PATH")
	}
	dir := t.TempDir()
	agentDir, work := filepath.Join(dir, "agent"), filepath.Join(dir, "work")
	makeDirs(t, agentDir, work)
	return realCLI{work, "default", "plan", func(ctx context.Context, model *scriptedModel) (*Provider, error) {
		useScriptedOMPModel(t, agentDir, model)
		return startOMPACPProviderWithSurfaces(ctx, Config{ID: "omp-real", Name: "OMP", Protocol: protocolOMPACP,
			Executable: bin, Profile: filepath.Join(dir, "profile"), Management: "managed", Env: map[string]string{agentHome: agentDir}}, work, s.surfaces, nil)
	}}
}

func realPi(t *testing.T, s *State) realCLI {
	t.Helper()
	bin, err := exec.LookPath("pi")
	if err != nil {
		t.Skip("no pi on PATH")
	}
	dir := t.TempDir()
	agentDir, work := filepath.Join(dir, "agent"), filepath.Join(dir, "work")
	makeDirs(t, agentDir, work)
	return realCLI{work, "build", "review", func(ctx context.Context, model *scriptedModel) (*Provider, error) {
		useScriptedPiModel(t, agentDir, model)
		return startPiRPCProviderWithSurfaces(ctx, Config{ID: "pi-real", Name: "Pi", Protocol: protocolPiRPC,
			Executable: bin, Profile: filepath.Join(dir, "profile"), Management: "managed", Env: map[string]string{agentHome: agentDir, piSessions: filepath.Join(dir, "history")}}, work, s.surfaces, nil)
	}}
}

func TestRealOMPCallsTheSurfaceTools(t *testing.T) {
	s, _ := storeFixture(t)
	checkRealSurfaceCalls(t, s, realOMP(t, s))
}

func TestRealPiCallsTheSurfaceTools(t *testing.T) {
	s, _ := storeFixture(t)
	checkRealSurfaceCalls(t, s, realPi(t, s))
}

func TestRealOMPReviewOnlyReadsTheTasks(t *testing.T) {
	s, _ := storeFixture(t)
	checkRealReview(t, s, realOMP(t, s))
}

func TestRealPiReviewOnlyReadsTheTasks(t *testing.T) {
	s, _ := storeFixture(t)
	checkRealReview(t, s, realPi(t, s))
}

func TestRealOMPCopiesCallTheToolsAsThemselves(t *testing.T) {
	s, _ := storeFixture(t)
	checkRealCopies(t, s, realOMP(t, s))
}

func TestRealPiCopiesCallTheToolsAsThemselves(t *testing.T) {
	s, _ := storeFixture(t)
	checkRealCopies(t, s, realPi(t, s))
}

func TestRealOMPTakesANameDuringItsTurn(t *testing.T) {
	s, _ := storeFixture(t)
	checkRealRename(t, realOMP(t, s))
}

func TestRealPiTakesANameDuringItsTurn(t *testing.T) {
	s, _ := storeFixture(t)
	checkRealRename(t, realPi(t, s))
}

func TestRealOMPTellsWhatItChanged(t *testing.T) {
	s, _ := storeFixture(t)
	checkRealChanges(t, realOMP(t, s), obj{"input": "@@:open one.txt\n@@:find\nline 2\n@@:rep\nTWO\n@@:find\nline 30\n@@:rep\n30a\n30b\n"})
}

func TestRealPiTellsWhatItChanged(t *testing.T) {
	s, _ := storeFixture(t)
	checkRealChanges(t, realPi(t, s), obj{"path": "one.txt", "edits": []obj{{"oldText": "line 2\n", "newText": "TWO\n"}, {"oldText": "line 30\n", "newText": "30a\n30b\n"}}})
}

// checkRealChanges reads what the conversation tells of a turn in which a real
// CLI writes a file, edits another in two places and runs a command that fails.
func checkRealChanges(t *testing.T, cli realCLI, edit obj) {
	t.Helper()
	var text strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&text, "line %d\n", i)
	}
	makeGitFile(t, cli.work, "one.txt", text.String())
	calls := []scriptedCall{{"write", obj{"path": "new.txt", "content": "new\n"}}, {"edit", edit}, {"bash", obj{"command": "exit 3"}}}
	model := newScriptedModel(t, func(_ string, results int) scriptedReply {
		if results < len(calls) {
			return scriptedReply{calls: calls[results : results+1]}
		}
		return scriptedReply{text: "All done."}
	})
	p, err := cli.start(t.Context(), model)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s %s", p.Name, p.Version)
	client := realSignalClient(t, p, cli.work)
	sid := client.create(cli.agent, "")
	client.prompt(sid, cli.agent, "msg_work", "Change the files")
	scoped := p.inWorkspace("p1", Workspace{ID: "w1", Directory: cli.work})
	res, err := scoped.call(t.Context(), "GET", scoped.sessionPath(sid)+"/message", nil)
	if err != nil {
		t.Fatal(err)
	}
	var messages []obj
	for _, raw := range rows(scoped.unwrap(res)) {
		messages = append(messages, object(raw))
	}
	// Whether the written file was there before, neither of them says.
	if got, want := workOf(messages, cli.work), "write: \nedit: change one.txt +3 -2\nbash: exit 3"; got != want {
		t.Errorf("the calls did\n%s\nwant\n%s", got, want)
	}
	raw, _ := json.Marshal(messages)
	if diff := `@@ -28,`; !strings.Contains(string(raw), diff) && !strings.Contains(string(raw), `@@ -26,`) {
		t.Errorf("no second hunk in the diff: %s", raw)
	}
}

// checkRealRename names a session of a real CLI while the CLI runs a command.
// The turn goes on, and the name is still there once the CLI has started again.
func checkRealRename(t *testing.T, cli realCLI) {
	t.Helper()
	model := newScriptedModel(t, func(user string, results int) scriptedReply {
		if results == 0 && strings.Contains(user, "Work on it") {
			return scriptedReply{calls: []scriptedCall{{"bash", obj{"command": "sleep 2; echo rested"}}}}
		}
		return scriptedReply{text: "All done."}
	})
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	p, err := cli.start(ctx, model)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s %s", p.Name, p.Version)
	client := realSignalClient(t, p, cli.work)
	sid := client.create(cli.agent, "")
	const name = "일하는 중에 바꾼 이름"
	named := 0
	client.seen = func(e obj) {
		if e["type"] != "session.tool.called" {
			return
		}
		named++
		begun := time.Now()
		if _, err := client.p.call(t.Context(), "PATCH", client.p.sessionPath(sid), obj{"title": name}); err != nil {
			t.Fatalf("a name during the turn: %v", err)
		}
		if took := time.Since(begun); took > time.Second {
			t.Errorf("the name waited %s for the command", took)
		}
	}
	events := client.prompt(sid, cli.agent, "msg_work", "Work on it")
	model.mu.Lock()
	results := strings.Join(model.results, "\n")
	model.mu.Unlock()
	if named != 1 || !strings.Contains(results, "rested") || len(eventsOf(events, "session.execution.started")) != 1 {
		t.Errorf("the turn did not go on as it was: named %d times, results %q", named, results)
	}
	title := func(c *scriptedClient) any {
		res, err := c.p.call(t.Context(), "GET", c.p.sessionPath(sid), nil)
		if err != nil {
			t.Fatal(err)
		}
		return object(c.p.unwrap(res))["title"]
	}
	if got := title(client); got != name {
		t.Errorf("title = %v", got)
	}
	stop()
	<-p.exited
	if p, err = cli.start(t.Context(), model); err != nil {
		t.Fatal(err)
	}
	if got := title(realSignalClient(t, p, cli.work)); got != name {
		t.Errorf("title after a restart = %v", got)
	}
}

// callBridgeTool is how the model of a real CLI calls one of ez-code's tools.
func callBridgeTool(model *scriptedModel, tool string, args obj) scriptedReply {
	if model.offered(tool) || !model.offered("bash") {
		return scriptedReply{calls: []scriptedCall{{tool, args}}}
	}
	// OMP offers MCP tools as commands of its bash tool.
	raw, _ := json.Marshal(args)
	return scriptedReply{calls: []scriptedCall{{"bash", obj{"command": "mcp__ez_code_surface_" + tool + " - <<'JSON'\n" + string(raw) + "\nJSON"}}}}
}

// checkRealReview has a read-only review of a real CLI read the tasks and try
// to add one.
func checkRealReview(t *testing.T, s *State, cli realCLI) {
	t.Helper()
	var model *scriptedModel
	model = newScriptedModel(t, func(user string, results int) scriptedReply {
		switch {
		case !strings.Contains(user, "Review it"):
		case results == 0:
			return callBridgeTool(model, "ez_tasks", obj{"task": 1})
		case results == 1:
			return callBridgeTool(model, "ez_task_propose", obj{"title": "From a review"})
		}
		return scriptedReply{text: "All done."}
	})
	keepRealTasks(t, s, cli.work)
	if _, err := s.tasks.store.Create(t.Context(), cli.work, "P", byUser, tasks.Draft{Title: "Ship it", Criteria: []string{"The tag is pushed"}}); err != nil {
		t.Fatal(err)
	}
	p, err := cli.start(t.Context(), model)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s %s", p.Name, p.Version)
	client := realSignalClient(t, p, cli.work)
	sid := client.create(cli.reviewer, "ses_"+token()[:26])
	keepRealSession(s, p, cli.work, Session{Native: sid, ReadOnlyReview: true})
	client.prompt(sid, cli.reviewer, "msg_review", "Review it", agentTestFile("workspace-review.diff", "text/plain", reviewHeading+"+one line"))
	model.mu.Lock()
	results, offered := slices.Clone(model.results), slices.Clone(model.tools)
	model.mu.Unlock()
	if len(results) != 2 || !strings.Contains(results[0], "The tag is pushed") {
		t.Errorf("a review does not read the task: %q (tools %v)", results, offered)
	}
	// Pi does not even offer the tool; OMP passes the refusal on.
	if len(results) == 2 && !strings.Contains(results[1], "not found") && !strings.Contains(results[1], "This session only reviews") {
		t.Errorf("a review hears about its change: %q", results[1])
	}
	list, err := s.tasks.store.List(t.Context(), cli.work)
	if err != nil || len(list.Tasks) != 1 {
		t.Errorf("a review changed the tasks: %+v %v", list.Tasks, err)
	}
}

// checkRealCopies has a session, its copy and, once the Daemon has started
// again, the session as it was stored propose a task each.
func checkRealCopies(t *testing.T, s *State, cli realCLI) {
	t.Helper()
	names := []string{"original", "copy", "reopened"}
	var model *scriptedModel
	model = newScriptedModel(t, func(user string, results int) scriptedReply {
		for _, name := range names {
			if results == 0 && strings.Contains(user, "Propose "+name) {
				return callBridgeTool(model, "ez_task_propose", obj{"title": name})
			}
		}
		return scriptedReply{text: "All done."}
	})
	keepRealTasks(t, s, cli.work)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	p, err := cli.start(ctx, model)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s %s", p.Name, p.Version)
	client := realSignalClient(t, p, cli.work)
	first := client.create(cli.agent, "")
	keepRealSession(s, p, cli.work, Session{Native: first})
	client.prompt(first, cli.agent, "msg_original", "Propose original")
	raw, err := client.p.call(t.Context(), "POST", client.p.sessionPath(first)+"/fork", obj{})
	if err != nil {
		t.Fatal(err)
	}
	second := str(object(client.p.unwrap(raw))["id"])
	keepRealSession(s, p, cli.work, Session{Native: second})
	client.prompt(second, cli.agent, "msg_copy", "Propose copy")
	stop()
	<-p.exited
	if p, err = cli.start(t.Context(), model); err != nil {
		t.Fatal(err)
	}
	keepRealSession(s, p, cli.work, Session{Native: first})
	realSignalClient(t, p, cli.work).prompt(first, cli.agent, "msg_reopened", "Propose reopened")
	list, err := s.tasks.store.List(t.Context(), cli.work)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, task := range list.Tasks {
		for _, link := range task.Links {
			found[task.Title] = strings.TrimPrefix(link.Target, p.ID+"~")
		}
	}
	if want := map[string]string{"original": first, "copy": second, "reopened": first}; first == second || !maps.Equal(found, want) {
		t.Fatalf("tasks by session = %v, want %v", found, want)
	}
}

// keepRealSession adds a session of a real CLI to the state of the Daemon.
func keepRealSession(s *State, p *Provider, work string, row Session) string {
	key := p.ID + "~" + row.Native
	row.Key, row.Provider, row.Project, row.Workspace, row.Status = key, p.ID, "p1", "w1", "running"
	s.mu.Lock()
	defer s.mu.Unlock()
	s.providers[p.ID], s.health[p.ID] = p, Health{Process: true, API: true}
	s.projects["p1"] = Project{ID: "p1", Directory: work, Workspaces: []Workspace{{ID: "w1", Directory: work}}}
	s.sessions[key] = row
	return key
}

// keepRealTasks registers work as the Project of a real CLI, with its tasks.
func keepRealTasks(t *testing.T, s *State, work string) {
	t.Helper()
	if _, err := s.registry.db.Exec(`INSERT INTO projects(id,name,directory,repository) VALUES('p1','P',?,'');
		INSERT INTO workspaces(id,project,directory,git_common) VALUES('w1','p1',?,'')`, work, work); err != nil {
		t.Fatal(err)
	}
	admission, err := openReleaseAdmission(s.registry.db)
	if err != nil {
		t.Fatal(err)
	}
	s.tasks = newTaskService(s, s.registry.db, admission)
}

// checkRealSurfaceCalls has a real CLI write a table, wait for a form's
// answer, try another session and propose a task through its connection to the
// Daemon.
func checkRealSurfaceCalls(t *testing.T, s *State, cli realCLI) {
	t.Helper()
	var model *scriptedModel
	var native string
	model = newScriptedModel(t, func(user string, results int) scriptedReply {
		if !strings.Contains(user, "Show it") {
			return scriptedReply{text: "ok"}
		}
		show := func(session string, document obj) scriptedReply {
			return callBridgeTool(model, "ez_surface", obj{"session_id": session, "document": document})
		}
		table := obj{"kind": "table", "title": "Counts", "fallback": "One row.", "columns": []string{"A"}, "rows": [][]string{{"1"}}}
		switch results {
		case 0:
			return show(native, table)
		case 1:
			return show(native, obj{"kind": "form", "title": "Pick", "fallback": "Reply in text.", "fields": []obj{{"id": "choice", "label": "A choice"}}})
		case 2:
			return show("ses-of-someone-else", table)
		case 3:
			return callBridgeTool(model, "ez_task_propose", obj{"title": "Found by the CLI", "criteria": []string{"It is gone"}})
		case 4:
			return callBridgeTool(model, "ez_tasks", obj{"task": 1})
		}
		return scriptedReply{text: "All done."}
	})
	keepRealTasks(t, s, cli.work)
	p, err := cli.start(t.Context(), model)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s %s", p.Name, p.Version)
	client := realSignalClient(t, p, cli.work)
	native = client.create(cli.agent, "")
	owner := surfaceOwner{Provider: p.ID, Project: "p1", Workspace: "w1", Directory: cli.work, Native: native}
	owner.Session = keepRealSession(s, p, cli.work, Session{Native: native})
	go func() {
		for t.Context().Err() == nil {
			s.surfaces.mu.Lock()
			var form generatedSurface
			for _, pending := range s.surfaces.pending {
				form = pending.surface
			}
			s.surfaces.mu.Unlock()
			if form.ID != "" {
				s.surfaces.submit(owner, p, form.ID, surfaceAnswer{Action: "submit", Version: form.Version, Values: map[string]string{"choice": "the second"}})
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	if asked := eventsOf(client.prompt(native, cli.agent, "msg_signals", "Show it"), "permission.asked"); len(asked) > 0 {
		t.Errorf("ez-code's own tools are for the user to allow: %v", asked)
	}
	model.mu.Lock()
	system, results := model.system, strings.Join(model.results, "\n")
	count := len(model.results)
	model.mu.Unlock()
	if count != 5 || !strings.Contains(results, "One row.") || !strings.Contains(results, "the second") || !strings.Contains(results, "denied") && !strings.Contains(results, "could not be confirmed") {
		t.Fatalf("tool results = %s (tools %v)", results, model.tools)
	}
	if !strings.Contains(system, "ez-code renders interactive A2UI") {
		t.Fatalf("the model did not get the UI guide: %s", system)
	}
	stored, err := s.surfaces.listSurfaces(owner, p)
	if err != nil || len(stored) != 2 {
		t.Fatalf("surfaces = %+v %v", stored, err)
	}
	// The key of the session says whose call it is: the model named none.
	list, err := s.tasks.store.List(t.Context(), cli.work)
	if err != nil || len(list.Tasks) != 1 || list.Tasks[0].Title != "Found by the CLI" || len(list.Tasks[0].Links) != 1 || list.Tasks[0].Links[0].Target != owner.Session {
		t.Fatalf("tasks = %+v %v", list.Tasks, err)
	}
	if !strings.Contains(results, "It is gone") {
		t.Fatalf("the task was not read: %s", results)
	}
}
