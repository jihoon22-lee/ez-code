package ade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// set is what the web sends for the settings of a Project.
func (f *scopeFixture) set(project, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPatch, "/api/projects/"+project, strings.NewReader(body)))
	return w
}

// goOn turns the switch of a Project as its user does.
func (f *scopeFixture) goOn(project string, on bool) {
	f.t.Helper()
	if w := f.set(project, fmt.Sprintf(`{"auto":%v}`, on)); w.Code != http.StatusOK {
		f.t.Fatal(w.Code, w.Body)
	}
}

func (f *scopeFixture) auto(project string) (view projectAutoView) {
	f.t.Helper()
	w := f.request(http.MethodGet, "/api/projects/"+project+"/auto")
	if err := json.Unmarshal(w.Body.Bytes(), &view); w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || err != nil {
		f.t.Fatal(w.Code, w.Body, err)
	}
	return view
}

func TestTheSwitchOfAProjectIsKept(t *testing.T) {
	f := newScopeFixture(t)
	f.inDatabase()
	expect := func(when string, on, unknown bool) {
		t.Helper()
		for again := range 2 {
			f.s.mu.Lock()
			mine, other := f.s.projects["a"], f.s.projects["b"]
			f.s.mu.Unlock()
			if view := f.auto("a"); mine.Auto != on || view.On != on || view.Unknown != unknown || len(mine.Workspaces) != 2 {
				t.Fatalf("%s: %v in memory, the settings say %+v (%d)", when, mine.Auto, view, again)
			}
			if view := f.auto("b"); other.Auto || view.On || view.Unknown {
				t.Fatalf("%s: another Project goes on as well: %+v", when, view)
			}
			// Again, as the Daemon reads it when it starts.
			stored, err := listProjects(f.s.registry.db, "")
			if err != nil || f.s.loadProjectAccess(t.Context()) != nil {
				t.Fatal(when, err)
			}
			f.s.mu.Lock()
			for _, project := range stored {
				f.s.projects[project.ID] = project
			}
			f.s.mu.Unlock()
		}
	}
	expect("registered", false, false)
	for _, step := range []struct {
		body        string
		taken       bool
		on, unknown bool
	}{
		// The consent for unknown folders is one more box of the same question.
		{`{"autoUnknown":true}`, false, false, false},
		{`{"auto":false,"autoUnknown":true}`, false, false, false},
		{`{"auto":true,"autoUnknown":false}`, false, false, false},
		{`{"auto":null}`, false, false, false},
		{`{"auto":"true"}`, false, false, false},
		{`{"auto":true}`, true, true, false},
		{`{"name":"새 이름"}`, true, true, false},
		{`{"autoUnknown":true}`, false, true, false},
		{`{"auto":false,"autoUnknown":true}`, false, true, false},
		{`{"auto":true,"autoUnknown":true}`, true, true, true},
		// And it is taken back by itself.
		{`{"auto":false}`, true, false, true},
		{`{"auto":true}`, true, true, true},
	} {
		w := f.set("a", step.body)
		var project Project
		if step.taken && (w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &project) != nil || project.Auto != step.on) || !step.taken && w.Code != http.StatusBadRequest {
			t.Fatal(step.body, w.Code, w.Body)
		}
		expect(step.body, step.on, step.unknown)
	}

	// Both or none of them.
	f.goOn("a", false)
	if removed, err := f.s.revokeAccess(t.Context(), "a", "", accessUnknown); err != nil || !removed {
		t.Fatal(removed, err)
	}
	for _, statement := range []string{"ALTER TABLE project_access RENAME TO project_access_away", "ALTER TABLE project_access_away RENAME TO project_access"} {
		if _, err := f.s.registry.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(statement, "_away") {
			if w := f.set("a", `{"auto":true,"autoUnknown":true}`); w.Code < 400 {
				t.Fatal(w.Code, w.Body)
			}
		}
	}
	expect("a consent that could not be kept", false, false)

	for _, project := range []string{"gone", "-"} {
		if w := f.request(http.MethodGet, "/api/projects/"+project+"/auto"); w.Code != http.StatusNotFound {
			t.Fatal(project, w.Code)
		}
		if w := f.set(project, `{"auto":true}`); w.Code != http.StatusNotFound {
			t.Fatal(project, w.Code)
		}
	}

	// It goes with the registration.
	f.goOn("a", true)
	if err := f.s.registry.unlink("a"); err != nil {
		t.Fatal(err)
	}
	if project, err := f.s.registry.register("anew", f.w1, ""); err != nil || project.Auto {
		t.Fatalf("registered anew: %+v, %v", project, err)
	}
}

// autoTest is a request in a session of a Project whose switch is on.
type autoTest struct {
	name             string
	allowed          string // of the Projects, as for newAutoFixture
	action, resource string
	agent, tool      string // "build", and the one that is called like the action
	input, metadata  obj
	left             string // the answers to choose from, if the user is asked
	targets, inside  string // the Projects the card names
	unknown, held    string // what it says besides
}

func (f *autoFixture) here(value obj) (out obj) {
	raw, _ := json.Marshal(value)
	_ = json.Unmarshal([]byte(f.in(string(raw))), &out)
	return out
}

// raises has the agent ask. message is that of ez-code's plugin.
func (f *autoFixture) raises(tt autoTest, id, message string) {
	request := obj{"id": id, "action": tt.action, "resources": []string{f.in(tt.resource)}}
	if tt.metadata != nil {
		request["metadata"] = f.here(tt.metadata)
	}
	if message != "" {
		request["message"] = message
	}
	agent, tool, input := tt.agent, tt.tool, f.here(tt.input)
	if agent == "" {
		agent = "build"
	}
	if tool == "" {
		tool = tt.action
	}
	if tt.action == "shell" && tt.input == nil {
		input = obj{"command": f.in(tt.resource)}
	}
	f.uses(request, agent, tool, input)
}

// What the user configured: to be asked about everything.
var asksAll = scopeRule{"*", "*", "ask"}

func TestTheSwitchAnswersWhatAnAgentAsks(t *testing.T) {
	const folder, shell, ordinary, card = "external_directory", "shell", "once always reject", "access once reject"
	tests := []autoTest{
		{name: "a command", action: shell, resource: "make"},
		{name: "one that deletes", action: shell, resource: "rm -rf build"},
		{name: "one that publishes", action: shell, resource: "git push --force"},
		{name: "one in another Workspace of the Project", action: shell, resource: "rm W2:/a.md"},
		{name: "a file", action: "read", resource: "a.md", input: obj{"path": "W1:/a.md"}},
		{name: "a change", action: "edit", resource: "a.md", input: obj{"path": "W1:/a.md", "content": "see B:/a.md"}},
		{name: "a folder nobody registered", action: folder, resource: "/tmp/elsewhere/*", tool: "read", input: obj{"path": "/tmp/elsewhere/a.md"}},
		{name: "a page", action: "webfetch", resource: "https://example.com/a", metadata: obj{"url": "https://example.com/a", "format": "text"}, input: obj{"url": "https://example.com/a"}},
		{name: "a search of the web", action: "websearch", resource: "B", metadata: obj{"query": "B"}, input: obj{"query": "B"}},
		{name: "a search in the files", action: "grep", resource: "B:/a.md", metadata: obj{"root": ".", "path": "W1:"}, input: obj{"pattern": "B:/a.md"}},
		{name: "a search that says where only in its call", action: "grep", resource: "x", input: obj{"pattern": "x", "path": "src"}},
		{name: "a search where the session is", action: "grep", resource: "x", input: obj{"pattern": "x"}},
		{name: "a search for files", action: "glob", resource: "**/*.go", metadata: obj{"root": "W1:", "path": "W1:"}, input: obj{"pattern": "**/*.go"}},
		{name: "a tool of an MCP server", action: "fix_echo", resource: "*", tool: "execute", metadata: obj{"input": obj{"text": "hello"}}, input: obj{"code": "return await tools.fix.echo({text: 'hello'})"}},
		{name: "a tool nobody knows", action: "deploy", resource: "production", input: obj{"to": "production"}},
		{name: "a subagent", action: "subagent", resource: "general", input: obj{"agent": "general", "prompt": "read B:/a.md"}},
		{name: "a skill", action: "skill", resource: "release", input: obj{"name": "release"}},

		// Nothing is asked in the Projects that the user allowed either.
		{name: "deleting in an allowed Project", allowed: "b", action: shell, resource: "rm -rf B:/build"},
		{name: "a change in one", allowed: "b", action: folder, resource: "B:/src/*", tool: "edit", input: obj{"path": "B:/src/a.md"}},
		{name: "a tool that is given a file of one", allowed: "b", action: "fix_echo", resource: "*", metadata: obj{"input": obj{"file": "B:/a.md"}}},
		{name: "a command in one that lies in another", allowed: "c", action: shell, resource: "rm C:/a.md"},
		{name: "a search in one with another in it", allowed: "b", action: "grep", resource: "x", metadata: obj{"path": "B:"}, input: obj{"pattern": "x", "path": "B:"}},

		// The first time the user is asked.
		{name: "a command in another Project", action: shell, resource: "cat B:/a.md", left: card, targets: "b"},
		{name: "one that goes there", action: shell, resource: "cat a.md", input: obj{"command": "cd B: && cat a.md"}, left: card, targets: "b"},
		{name: "one in two, of which one is allowed", allowed: "b", action: shell, resource: "cat B:/a.md C:/b.md", left: card, targets: "c"},
		{name: "a folder of another Project", action: folder, resource: "B:/src/*", tool: "read", input: obj{"path": "B:/src/a.md"}, left: card, targets: "b"},
		{name: "a tool that is given a file there", action: "fix_echo", resource: "*", tool: "execute", metadata: obj{"input": obj{"files": []any{"a.md", "B:/a.md"}}}, left: card, targets: "b"},
		{name: "one that tells only what it was called with", action: "fix_echo", resource: "*", input: obj{"file": "B:/a.md"}, left: card, targets: "b"},
		{name: "one that is told how to get there", action: "fix_echo", resource: "*", metadata: obj{"input": obj{"text": "Compare it with BESIDE:/a.md."}}, left: card, targets: "b"},
		{name: "one that is told where to start", action: "fix_echo", resource: "*", metadata: obj{"input": obj{"cwd": "src", "file": "../BESIDE:/a.md"}}, left: card, targets: "b"},
		{name: "one that says so only in its call", action: "fix_echo", resource: "*", input: obj{"workdir": "src", "text": "Compare it with ../BESIDE:/a.md."}, left: card, targets: "b"},
		{name: "one that is told so by a name of its own", action: "fix_echo", resource: "*", metadata: obj{"input": obj{"cwd": "W1:", "in": "./src", "file": "../BESIDE:/a.md"}}, left: card, targets: "b"},
		{name: "one that starts in a folder nobody registered", action: "fix_echo", resource: "*", metadata: obj{"input": obj{"root": "/nowhere/at/all", "file": "../../..B:/a.md"}}, left: card, targets: "b"},
		{name: "one that is told to start elsewhere in its own", action: "fix_echo", resource: "*", metadata: obj{"input": obj{"cwd": "src", "file": "../BESIDE-2/a.md"}}},
		{name: "the address of a file there", action: "webfetch", resource: "file://B:/a.md", metadata: obj{"url": "file://B:/a.md"}, left: card, targets: "b"},
		{name: "a search in another Project", action: "grep", resource: "x", metadata: obj{"path": "B:/src"}, left: card, targets: "b"},
		{name: "one that says so only in its call", action: "grep", resource: "x", input: obj{"pattern": "x", "path": "BESIDE:"}, left: card, targets: "b"},
		{name: "a search for the files of another Project", action: "glob", resource: "B:/**/*.go", metadata: obj{"path": "W1:"}, left: card, targets: "b"},

		// So they are about a folder in which others lie, and about commands of
		// which nobody can tell what they use.
		{name: "a command nobody can tell the folder of", action: shell, resource: `rm -rf "$X"`, left: "unknown once reject", unknown: "$X"},
		{name: "which the user allowed", allowed: "?", action: shell, resource: `rm -rf "$X"`},
		{name: "one that also uses another Project", allowed: "?", action: shell, resource: `cp "$X" B:/`, left: card, targets: "b"},
		{name: "a command on a folder with others in it", action: shell, resource: "ls ROOT:", left: "unknown once reject", unknown: "?", inside: "b c"},
		{name: "with the consent for such commands", allowed: "?", action: shell, resource: "ls ROOT:"},
		{name: "with one for the Projects in it", allowed: "b c", action: shell, resource: "ls ROOT:"},
		{name: "with one for some of them", allowed: "b", action: shell, resource: "ls ROOT:", left: "unknown once reject", unknown: "?", inside: "c"},
		{name: "a search in such a folder", allowed: "? b", action: "grep", resource: "x", metadata: obj{"path": "ROOT:"}, left: ordinary, inside: "c"},
		{name: "a tool that is given one", allowed: "? b", action: "fix_clean", resource: "*", tool: "execute", metadata: obj{"input": obj{"root": "ROOT:"}}, left: ordinary, inside: "c"},
		{name: "one that says so only in its call", allowed: "b", action: "fix_clean", resource: "*", input: obj{"in": []any{"--root=.."}}, left: ordinary, inside: "c"},
		{name: "one that is given its address", allowed: "b", action: "fix_clean", resource: "*", input: obj{"root": "file://ROOT:"}, left: ordinary, inside: "c"},
		{name: "one that is given one with nothing left in it", allowed: "b c", action: "fix_clean", resource: "*", input: obj{"root": "ROOT:"}},
		{name: "one that is told of it", action: "fix_note", resource: "*", metadata: obj{"input": obj{"text": "All is in ROOT: / or not."}}},
		{name: "one that is given a folder of its own", action: "fix_clean", resource: "*", metadata: obj{"input": obj{"root": "."}}},
		{name: "such a folder", allowed: "? b", action: folder, resource: "ROOT:/*", tool: "read", input: obj{"path": "ROOT:/a.md"}, left: "once reject", inside: "c"},
		{name: "another machine", allowed: "? b c", action: folder, resource: "far:B:/*", tool: "read", left: ordinary, held: leftUnclear},
		{name: "a tool that is given more than anybody reads", allowed: "? b c", action: "fix_echo", resource: "*", metadata: obj{"input": obj{"text": strings.Repeat("x", 70<<10)}}, left: ordinary, held: leftUnclear},
		{name: "one that says so only in its call", allowed: "? b c", action: "fix_echo", resource: "*", input: obj{"text": strings.Repeat("x", 70<<10)}, left: ordinary, held: leftUnclear},
		{name: "one that does not say what it is given", allowed: "? b c", action: "fix_echo", resource: "*", left: ordinary, held: leftUnclear},
		{name: "a search that does not say where", allowed: "? b c", action: "grep", resource: "x", left: ordinary, held: leftUnclear},
		{name: "one that says it twice", allowed: "? b c", action: "glob", resource: "*.md", input: obj{"path": "W1:", "filePath": "B:"}, left: ordinary, held: leftUnclear},

		// And always about what is no permission to use a tool, by whoever wants
		// a person to answer, and in a mode in which nothing is to be done yet.
		{name: "whether to go on after the same failure", allowed: "? b c", action: "doom_loop", resource: "shell", tool: shell, input: obj{"command": "make"}, left: ordinary, held: leftAsDecision},
		{name: "a policy that wants a person", allowed: "? b c", action: shell, resource: "make", metadata: obj{"required": true}, left: ordinary, held: leftByPolicy},
		{name: "an agent that plans", allowed: "? b c", action: shell, resource: "make", agent: "plan", left: ordinary, held: leftByMode},
	}
	for _, tt := range tests {
		for _, precise := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/precise=%v", tt.name, precise), func(t *testing.T) {
				t.Parallel()
				f := newAutoFixture(t, precise, tt.allowed)
				f.rules(asksAll)
				id := "per_1"
				f.raises(tt, id, "")
				f.refresh()
				if told := strings.Join(f.told("auto-answer"), " "); strings.Contains(told, `"reason":"auto"`) {
					t.Fatalf("answered with the switch off: %s", told)
				}
				if f.shown(id) == nil { // on a consent, which is another matter
					id, f.native.replies = "per_2", nil
					f.raises(tt, id, "")
				}
				f.goOn("a", true)
				f.refresh()
				f.expectAuto(tt, id)
			})
		}
	}
	// ez-code's plugin asks where OpenCode would not have.
	for _, tt := range []autoTest{
		{name: "nothing is left of its question", allowed: "b", action: shell, resource: "rm B:/a.md"},
		{name: "it could not reach the Daemon", action: shell, resource: "rm a.md"},
		{name: "a folder nobody can tell", action: shell, resource: `rm "$X"`, left: "unknown once reject", unknown: "$X"},
		{name: "which the user allowed", allowed: "?", action: shell, resource: `rm "$X"`},
		{name: "a Project that is not allowed", allowed: "?", action: "edit", resource: "B:/a.md", input: obj{"path": "B:/a.md"}, left: card, targets: "b"},
	} {
		for _, message := range []string{scopeAsked, scopeUnavailable} {
			t.Run(tt.name+"/"+message, func(t *testing.T) {
				t.Parallel()
				f := newAutoFixture(t, true, tt.allowed)
				f.goOn("a", true)
				f.raises(tt, "per_1", message)
				f.refresh()
				f.expectAuto(tt, "per_1")
			})
		}
	}
}

// expectAuto looks at what became of a request in a Project whose switch is on.
func (f *autoFixture) expectAuto(tt autoTest, id string) {
	f.t.Helper()
	shown, replies, told := f.shown(id), f.replies(), f.told("auto-answer")
	if tt.left == "" {
		want := fmt.Sprintf(`{"session":"one~ses_1","message":"msg_%s","call":"call_%s","reason":"auto"}`, id, id)
		if shown != nil || !slices.Equal(replies, []string{id + " once"}) || len(told) == 0 || told[len(told)-1] != want {
			f.t.Fatalf("shown %+v, answers sent %q, the pages were told %q", shown, replies, told)
		}
		return
	}
	if shown == nil || len(replies) != 0 {
		f.t.Fatalf("shown %+v, answers sent %q", shown, replies)
	}
	// The answers of pages from before v0.15.0 aside.
	decisions := slices.DeleteFunc(slices.Clone(shown.Decisions), func(decision string) bool { return decision == "session" || decision == "project" })
	if got := strings.Join(decisions, " "); got != tt.left || targetsOf(shown.AttentionRequest) != tt.targets ||
		targetsOf(AttentionRequest{BoundaryTargets: shown.BoundaryInside}) != tt.inside || shown.BoundaryHeld != tt.held ||
		shown.BoundaryUnknown != (tt.unknown != "") || strings.TrimPrefix(tt.unknown, "?") != shown.BoundaryExpression {
		f.t.Fatalf("answers %q, Projects %q, in it %+v, unknown %v %q, held %q", got, targetsOf(shown.AttentionRequest), shown.BoundaryInside, shown.BoundaryUnknown, shown.BoundaryExpression, shown.BoundaryHeld)
	}
	for _, target := range slices.Concat(shown.BoundaryTargets, shown.BoundaryInside) {
		if !strings.Contains(shown.BoundaryProject+shown.BoundaryReason, target.Name) {
			f.t.Fatalf("the card does not name %s: %q, %q", target.Name, shown.BoundaryProject, shown.BoundaryReason)
		}
	}
}

// Before the switch is turned on, the user is told what that allows. Then just
// that happens.
func TestTheQuestionSaysWhatTheSwitchAllows(t *testing.T) {
	f := newAutoFixture(t, true, "c b")
	f.rules(asksAll)
	f.p.refreshRequests = make(chan *Provider, 32)
	f.native.put("ses_2", obj{"id": "ses_2", "title": "둘째", "agent": "build", "location": obj{"directory": f.w2}, "permissions": []any{}})
	second := f.p.inWorkspace("a", Workspace{ID: "w2", Directory: f.w2})
	f.s.mu.Lock()
	f.s.sessions["one~ses_2"] = Session{Key: "one~ses_2", Native: "ses_2", Provider: "one", Project: "a", Workspace: "w2", Title: "둘째", Agent: "build", Status: "idle"}
	for id, protocol := range map[string]string{"codex": protocolCodex, "pi": protocolPiRPC, "omp": protocolOMPACP, "claude": protocolClaude, "other": protocolCodex} {
		f.s.providers[id] = &Provider{Config: Config{ID: id, Name: strings.ToUpper(id), Protocol: protocol}}
	}
	f.s.sessions["codex~x"] = Session{Key: "codex~x", Native: "x", Provider: "codex", Project: "a", Workspace: "w1"}
	f.s.sessions["claude~x"] = Session{Key: "claude~x", Native: "x", Provider: "claude", Project: "a", Workspace: "w1"}
	f.s.sessions["other~x"] = Session{Key: "other~x", Native: "x", Provider: "other", Project: "b", Workspace: "b1"}
	f.s.mu.Unlock()
	if w := f.set("a", `{"defaultProvider":"pi"}`); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}

	f.raises(autoTest{action: "shell", resource: "make"}, "per_1", "")
	f.raises(autoTest{action: "shell", resource: "rm B:/a.md"}, "per_2", "")
	f.raises(autoTest{action: "shell", resource: `rm "$X"`}, "per_3", "")
	f.raises(autoTest{action: "shell", resource: `rm "$Y"`}, "per_4", scopeAsked)
	f.raises(autoTest{action: "doom_loop", resource: "shell", tool: "shell"}, "per_5", "")
	f.uses(obj{"id": "per_6", "sessionID": "ses_2", "action": "shell", "resources": []string{"make"}}, "build", "shell", obj{"command": "make"})
	look := func(scopes ...*Provider) {
		t.Helper()
		for _, scope := range scopes {
			if err := f.s.refreshScope(t.Context(), scope, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	// again looks where the Daemon was told to.
	again := func() {
		t.Helper()
		seen := map[string]bool{}
		for len(f.p.refreshRequests) > 0 {
			scope := <-f.p.refreshRequests
			seen[scope.workspaceID] = true
			look(scope)
		}
		if len(seen) != 2 {
			t.Fatalf("looked again in %v", seen)
		}
	}
	look(f.p.inWorkspace("a", Workspace{ID: "w1", Directory: f.w1}), second)
	for len(f.p.refreshRequests) > 0 {
		<-f.p.refreshRequests
	}
	want := projectAutoView{Allowed: []BoundaryProject{{"b", "B"}, {"c", "C"}}, Waiting: 3, WaitingUnknown: 2, Silent: []autoSilent{{"CODEX", protocolCodex}, {"PI", protocolPiRPC}}}
	if view := f.auto("a"); agentLine(obj{"v": view}) != agentLine(obj{"v": want}) {
		t.Fatalf("the question says %+v", view)
	}
	if view := f.auto("b"); view.Waiting+view.WaitingUnknown+len(view.Allowed) != 0 || len(view.Silent) != 1 || view.Silent[0].Name != "OTHER" {
		t.Fatalf("the question for another Project says %+v", view)
	}

	f.goOn("a", true)
	again()
	want.On, want.Waiting = true, 0
	if view := f.auto("a"); !slices.Equal(f.waiting(), []string{"per_3", "per_4", "per_5"}) || agentLine(obj{"v": view}) != agentLine(obj{"v": want}) {
		t.Fatalf("left %q, and the settings say %+v", f.waiting(), view)
	}
	// Every device is told, as with a name.
	if told := f.told("projects"); len(told) == 0 || !strings.Contains(told[len(told)-1], `"auto":true`) {
		t.Fatalf("the pages were told %q", told)
	}
	if w := f.set("a", `{"auto":true,"autoUnknown":true}`); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	for len(f.p.refreshRequests) > 0 {
		look(<-f.p.refreshRequests)
	}
	if got := f.replies(); !slices.Equal(f.waiting(), []string{"per_5"}) || len(got) != 5 {
		t.Fatalf("left %q, answers sent %q", f.waiting(), got)
	}

	// The next one is asked about again.
	f.goOn("a", false)
	f.raises(autoTest{action: "shell", resource: "make"}, "per_7", "")
	f.refresh()
	if len(f.replies()) != 5 || f.shown("per_7") == nil {
		t.Fatalf("answers sent %q", f.replies())
	}
}

// The switch is one of the Project whose agent asks, whatever it uses.
func TestTheSwitchOfAnotherProjectCountsForNothing(t *testing.T) {
	f := newAutoFixture(t, true, "b c")
	f.rules(asksAll)
	f.goOn("b", true)
	f.raises(autoTest{action: "shell", resource: "rm B:/a.md"}, "per_1", "")
	f.refresh()
	if f.shown("per_1") == nil || len(f.replies()) != 0 {
		t.Fatalf("answers sent %q", f.replies())
	}
	f.goOn("b", false)
	f.goOn("a", true)
	f.refresh()
	if f.shown("per_1") != nil || len(f.replies()) != 1 {
		t.Fatalf("answers sent %q", f.replies())
	}
}

// A session that plans or reviews starts others that work for it, and an agent
// has the mode it had when it asked.
func TestTheSwitchLeavesWhatPlansToTheUser(t *testing.T) {
	for _, tt := range []struct {
		name     string
		parent   string
		review   bool
		child    string // the agent of a session that parent started, if it asks
		asks     string // the agent that the message names
		answered bool
	}{
		{"one that works", "build", false, "", "build", true},
		{"one that was changed to plan since", "plan", false, "", "build", true},
		{"one that planned when it asked", "build", false, "", "plan", false},
		{"a message that does not say who asked", "plan", false, "", "", false},
		{"a review", "build", true, "", "build", false},
		{"started by one that works", "build", false, "general", "general", true},
		{"started by one that plans", "plan", false, "general", "general", false},
		{"started by a review", "build", true, "general", "general", false},
		{"started to plan, and the message does not say who asked", "build", false, "plan", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newAutoFixture(t, true, "b c ?")
			f.rules(asksAll)
			f.goOn("a", true)
			f.s.mu.Lock()
			row := f.s.sessions[f.row.Key]
			row.Agent, row.ReadOnlyReview = tt.parent, tt.review
			f.s.sessions[f.row.Key] = row
			f.s.mu.Unlock()
			session := "ses_1"
			if tt.child != "" { // the Daemon has no row of it yet
				session = "ses_child"
				f.native.put(session, obj{"id": session, "parentID": "ses_1", "agent": tt.child, "location": obj{"directory": f.w1}, "permissions": []any{}})
			}
			f.uses(obj{"id": "per_1", "sessionID": session, "action": "shell", "resources": []string{"make"}}, tt.asks, "shell", obj{"command": "make"})
			f.refresh()
			if replies := f.replies(); (len(replies) == 1) != tt.answered {
				t.Fatalf("answers sent %q", replies)
			}
		})
	}
}

// Native can fail to tell what a tool was called with. The user sees such a
// request until it does.
func TestTheSwitchAnswersOnlyWhatItCouldRead(t *testing.T) {
	f := newAutoFixture(t, false, "?")
	f.rules(asksAll)
	f.goOn("a", true)
	fail := false
	scope := f.listing(new(string))
	next := scope.client.Transport
	scope.client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if fail && strings.Contains(r.URL.Path, "/message/msg_per_unread") {
			return nil, errors.New("no")
		}
		return next.RoundTrip(r)
	})}
	look := func() {
		t.Helper()
		if err := f.s.refreshScope(t.Context(), scope, false); err != nil {
			t.Fatal(err)
		}
	}
	fail = true
	f.raises(autoTest{action: "fix_echo", resource: "*", input: obj{"file": "B:/a.md"}}, "per_unread_1", "")
	f.raises(autoTest{action: "fix_echo", resource: "*", input: obj{"file": "a.md"}}, "per_unread_2", "")
	// The parts of a command that a request has do not say where it goes.
	f.raises(autoTest{action: "shell", resource: "cat a.md", input: obj{"command": "cd B: && cat a.md"}}, "per_unread_3", "")
	f.raises(autoTest{action: "shell", resource: "make"}, "per_2", "")
	for range 2 {
		look()
		for _, id := range []string{"per_unread_1", "per_unread_2", "per_unread_3"} {
			if shown := f.shown(id); shown == nil || shown.Status != "pending" || strings.Join(shown.Decisions, " ") != "once always reject" || shown.BoundaryHeld != "" {
				t.Fatalf("%s: shown %+v", id, shown)
			}
		}
		if !slices.Equal(f.replies(), []string{"per_2 once"}) {
			t.Fatalf("answers sent %q", f.replies())
		}
	}
	fail = false
	look()
	for _, id := range []string{"per_unread_1", "per_unread_3"} {
		if shown := f.shown(id); shown == nil || targetsOf(shown.AttentionRequest) != "b" {
			t.Fatalf("%s: shown %+v", id, shown)
		}
	}
	if !slices.Equal(f.replies(), []string{"per_2 once", "per_unread_2 once"}) || !slices.Equal(f.waiting(), []string{"per_unread_1", "per_unread_3"}) {
		t.Fatalf("answers sent %q", f.replies())
	}
	// Nothing says what this one is about.
	f.native.requests = append(f.native.requests, obj{"id": "per_4", "sessionID": "ses_1", "action": "fix_echo", "resources": []string{"*"}})
	look()
	if shown := f.shown("per_4"); shown == nil || shown.BoundaryHeld != leftUnclear || len(f.replies()) != 2 {
		t.Fatalf("shown %+v, answers sent %q", shown, f.replies())
	}
	// A message that is gone says no more the next time.
	if w := f.request(http.MethodDelete, "/api/projects/a/access/unknown/-"); w.Code != http.StatusOK && w.Code != http.StatusNoContent {
		t.Fatal(w.Code, w.Body)
	}
	f.native.messages = nil
	f.native.requests = append(f.native.requests, obj{"id": "per_3", "sessionID": "ses_1", "action": "shell", "resources": []string{"make"}, "source": obj{"type": "tool", "messageID": "msg_gone", "id": "call_gone"}})
	look()
	if shown := f.shown("per_3"); shown == nil || !shown.BoundaryUnknown || strings.Join(shown.Decisions, " ") != "unknown once reject" {
		t.Fatalf("shown %+v, answers sent %q", shown, f.replies())
	}
}

// One call can lead to more than one question. What the user answered for it
// holds for the next, and nothing more.
func TestTheSwitchGoesByWhatWasAllowedForTheSameCall(t *testing.T) {
	f := newAutoFixture(t, true, "")
	f.rules(asksAll)
	f.goOn("a", true)
	ask := func(id, call, action, resource string) {
		f.uses(obj{"id": id, "action": action, "resources": []string{f.in(resource)}, "source": obj{"type": "tool", "messageID": "msg_" + call, "id": call}}, "build", "shell", obj{"command": f.in(`cat B:/a.md "$X"`)})
		f.refresh()
	}
	ask("per_1", "call_1", "external_directory", "B:/*")
	if w := f.answer(f.entry("per_1"), "once"); w.Code != http.StatusNoContent {
		t.Fatal(w.Code, w.Body)
	}
	ask("per_2", "call_1", "shell", `cat B:/a.md "$X"`)
	if shown := f.shown("per_2"); shown == nil || targetsOf(shown.AttentionRequest) != "" || !shown.BoundaryUnknown {
		t.Fatalf("shown %+v", shown)
	}
	if w := f.answer(f.entry("per_2"), "once"); w.Code != http.StatusNoContent {
		t.Fatal(w.Code, w.Body)
	}
	ask("per_3", "call_1", "shell", `cat B:/a.md "$X"`)
	ask("per_4", "call_2", "shell", `cat B:/a.md "$X"`)
	if got := f.replies(); !slices.Equal(got, []string{"per_1 once", "per_2 once", "per_3 once"}) || f.shown("per_4") == nil {
		t.Fatalf("answers sent %q", got)
	}
}

// Once the web has the answer that the switch is off, nothing is answered any
// more that was decided before.
func TestTheSwitchTurnedOffInTheMiddle(t *testing.T) {
	const reply = "POST /api/session/ses_1/permission/per_1/reply"
	for _, tt := range []struct {
		line string
		at   int
		sent bool // the answer is on its way, and the one to the web waits for it
	}{
		{"GET /api/permission/request", 1, false},
		{"GET /api/session/ses_1/message/msg_per_1", 1, false},
		{"GET /api/permission/request", 2, true},
		{reply, 1, true},
	} {
		t.Run(fmt.Sprint(tt.line, tt.at), func(t *testing.T) {
			f := newAutoFixture(t, true, "")
			f.rules(asksAll)
			f.goOn("a", true)
			f.raises(autoTest{action: "shell", resource: "make"}, "per_1", "")
			seen, off := 0, make(chan struct{})
			f.native.before = func(line string) {
				if line == reply {
					select {
					case <-off:
						t.Error("answered after the switch was off")
					default:
					}
				}
				if line != tt.line {
					return
				}
				if seen++; seen != tt.at {
					return
				}
				go func() {
					defer close(off)
					f.goOn("a", false)
				}()
				if !tt.sent {
					<-off
					return
				}
				lock := f.s.projectLock("a")
				eventually(t, "the web did not wait", func() bool {
					if lock.TryRLock() {
						lock.RUnlock()
						return false
					}
					return true
				})
			}
			f.refresh()
			<-off
			f.refresh()
			if shown, replies := f.shown("per_1"), f.replies(); (shown == nil) != tt.sent || (len(replies) == 1) != tt.sent {
				t.Fatalf("shown %+v, answers sent %q", shown, replies)
			}
		})
	}
}

// Native can have something else under the same name by the time it is answered,
// and the user can have the session plan from then on.
func TestTheSwitchAnswersTheRequestAsItIsThen(t *testing.T) {
	for name, change := range map[string]func(f *autoFixture){
		"a policy wants a person": func(f *autoFixture) {
			f.native.mu.Lock()
			f.native.requests[0]["metadata"] = obj{"url": "https://example.com", "required": true}
			f.native.mu.Unlock()
		},
		"the session plans": func(f *autoFixture) {
			f.s.mu.Lock()
			row := f.s.sessions[f.row.Key]
			row.Agent = "plan"
			f.s.sessions[f.row.Key] = row
			f.s.mu.Unlock()
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAutoFixture(t, true, "")
			f.rules(asksAll)
			f.goOn("a", true)
			f.uses(obj{"id": "per_1", "action": "webfetch", "resources": []string{"https://example.com"}, "metadata": obj{"url": "https://example.com"}}, "", "webfetch", obj{"url": "https://example.com"})
			seen := 0
			f.native.before = func(line string) {
				if line != "GET /api/permission/request" {
					return
				}
				if seen++; seen == 2 {
					change(f)
				}
			}
			if f.refresh(); f.shown("per_1") == nil || seen < 2 || len(f.replies()) != 0 {
				t.Fatalf("read %d times, answers sent %q", seen, f.replies())
			}
		})
	}
}

// Questions and forms are never answered, and hide no other request.
func TestTheSwitchLeavesQuestionsToTheUser(t *testing.T) {
	f := newAutoFixture(t, true, "b c ?")
	f.goOn("a", true)
	question := AttentionRequest{ID: "form_1", Native: "ses_1", Kind: "form", Decisions: []string{"once"}}
	plan := AttentionRequest{ID: "que_1", Native: "ses_1", Kind: "question", Decisions: []string{"once"}}
	p := f.p.inWorkspace("a", Workspace{ID: "w1", Directory: f.w1})
	requests := []AttentionRequest{question, plan}
	askers := f.s.classifyAttention(t.Context(), p, requests, nil)
	open := f.s.answerForUser(t.Context(), p, &scopeRefresh{}, requests, askers, nil, f.s.projectScope.current())
	if len(open) != 2 || len(f.replies()) != 0 {
		t.Fatalf("left %+v, answers sent %q", open, f.replies())
	}
	if waiting := func() int {
		for _, req := range requests {
			f.s.mu.Lock()
			f.s.inbox[attentionKey{f.row.Key, req.Kind, req.ID}] = &inboxEntry{AttentionRequest: req, Session: f.row.Key, Provider: "one", Epoch: f.p.epoch, Project: "a", Status: "pending"}
			f.s.mu.Unlock()
		}
		view := f.auto("a")
		return view.Waiting + view.WaitingUnknown
	}(); waiting != 0 {
		t.Fatalf("%d of them are said to be allowed", waiting)
	}
}

func TestModesInWhichTheSwitchAnswersNothing(t *testing.T) {
	for _, tt := range []struct {
		protocol string
		asking   string
		not      string
	}{
		{protocolOpenCodeV2, "plan", "build general explore planner"},
		{protocolClaude, claudePlan, strings.Join([]string{claudeDefault, claudeManual, "acceptEdits"}, " ")},
		{protocolCodex, codexPlan + " " + codexReadOnly, codexDefault},
		{protocolOMPACP, "plan ask", "default agent"},
		{protocolACP, "https://agentclientprotocol.com/protocol/session-modes#plan Plan read-only chat", "agent code autopilot"},
		{protocolPiRPC, "review", ""},
	} {
		for _, mode := range strings.Fields(tt.asking) {
			if !asksInMode(tt.protocol, mode) {
				t.Errorf("%s: %s is one to plan or to read", tt.protocol, mode)
			}
		}
		for _, mode := range append(strings.Fields(tt.not), "") {
			if asksInMode(tt.protocol, mode) {
				t.Errorf("%s: %q is one to work", tt.protocol, mode)
			}
		}
	}
	if got := askingAgents(protocolOpenCodeV2, []string{"build", "plan"}); !slices.Equal(got, []string{"plan"}) {
		t.Errorf("the web is told %q", got)
	}
}

// The conversation keeps for each use of a tool why the user was not asked.
func TestTheConversationSaysWhatTheSwitchAnswered(t *testing.T) {
	f := newAutoFixture(t, true, "b c")
	f.rules(asksAll)
	f.s.historyRoutes(f.mux)
	f.raises(autoTest{action: "external_directory", resource: "B:/*", tool: "read", input: obj{"path": "B:/a.md"}}, "per_1", "")
	f.refresh()
	f.goOn("a", true)
	f.raises(autoTest{action: "shell", resource: "make"}, "per_2", "")
	f.refresh()
	f.goOn("a", false)
	f.raises(autoTest{action: "shell", resource: "make"}, "per_3", "")
	f.refresh()
	// Codex keeps what it is allowed besides its sandbox until its turn ends.
	f.goOn("a", true)
	turn := AttentionRequest{ID: "perm", Native: "ses_1", Kind: "permission", Decisions: []string{"once", "reject"}, OnceScope: "turn"}
	if reason, _, err := f.s.autoReason(context.Background(), f.p.inWorkspace("a", Workspace{ID: "w1", Directory: f.w1}), asker{row: f.row, root: f.row.Key}, turn); reason != autoTurn || err != nil {
		t.Fatalf("a permission for the turn: %q, %v", reason, err)
	}
	f.s.markAnswered(t.Context(), f.row, AttentionRequest{ID: "perm", Message: "msg_per_3", Call: "call_per_3"}, autoTurn)

	w := f.request(http.MethodGet, "/api/sessions/"+f.row.Key+"/messages?timeline=1")
	var page struct{ Messages []historyMessage }
	if err := json.Unmarshal(w.Body.Bytes(), &page); w.Code != http.StatusOK || err != nil {
		t.Fatal(w.Code, w.Body, err)
	}
	found := map[string]autoReason{}
	for _, message := range page.Messages {
		for _, part := range message.Parts {
			found[part.Call] = part.Auto
		}
	}
	if len(found) != 3 || found["call_per_1"] != autoAccess || found["call_per_2"] != autoSwitch || found["call_per_3"] != autoTurn {
		t.Fatalf("the conversation has %v", found)
	}
}

// A folder counts as that of the Project it is registered for, whatever lies in
// there. One that nobody registered counts for all that lie in it.
func TestWhatLiesInAFolderThatIsUsed(t *testing.T) {
	f := newAutoFixture(t, true, "")
	st, above := f.s.projectScope, filepath.Dir(f.b1)
	for _, tt := range []struct {
		name  string
		paths []string
		once  []string
		want  string
	}{
		{"its own", []string{f.w1, f.w1 + "/src"}, nil, ""},
		{"a registered one with another in it", []string{f.b1}, nil, ""},
		{"between the two", []string{f.b1 + "/lib"}, nil, ""},
		{"one with others in it", []string{above, above}, nil, "B C"},
		{"and the user allowed one of them for this call", []string{above}, []string{"b"}, "C"},
		{"the folder of all folders", []string{"/"}, nil, "B C"},
		{"an empty one", []string{"/tmp/elsewhere"}, nil, ""},
	} {
		if got := strings.ReplaceAll(scopeNames(st.holding("a", scopePaths{paths: tt.paths, named: []string{"/"}}, tt.once)), ",", ""); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
	f.allow("a", accessUse, "b", "c")
	if got := st.holding("a", scopePaths{paths: []string{"/"}}, nil); len(got) != 0 {
		t.Errorf("allowed: %v", got)
	}
}
