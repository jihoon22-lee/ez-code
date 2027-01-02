package ade

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// refresh reads the first Workspace the way the Daemon does on its own.
func (f *scopeFixture) refresh() {
	f.t.Helper()
	if err := f.s.refreshScope(f.t.Context(), f.p.inWorkspace("a", Workspace{ID: "w1", Directory: f.w1})); err != nil {
		f.t.Fatal(err)
	}
}

// What a request asks for is judged as it is, and shown so that nothing in it
// hides or turns around the rest.
func TestARequestHidesNothing(t *testing.T) {
	f := newScopeFixture(t)
	entry := f.ask("per_1", f.row.Native, "read\u200b", []string{"a\u202etxt.sh", "b\u00a0c"}, []string{"ls \u2066*"})
	got := strings.Join(slices.Concat([]string{entry.Title}, entry.Resources, entry.SaveResources), " | ")
	if want := `read\u{200b} | a\u{202e}txt.sh | b\u{a0}c | ls \u{2066}*`; got != want {
		t.Errorf("shown as %s, want %s", got, want)
	}
}

// shown is how a request is shown to the user, nil when it is nowhere: not in
// the inbox, not counted and not announced.
func (f *scopeFixture) shown(id string) *inboxEntry {
	f.t.Helper()
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	var shown *inboxEntry
	for key, entry := range f.s.inbox {
		if key.ID == id {
			shown = entry
		}
	}
	pushed := 0
	for len(f.s.push.inbox) > 0 {
		<-f.s.push.inbox
		pushed++
	}
	if count := f.s.sessions[f.row.Key].Attention.Permissions; shown == nil && (count != 0 || pushed != 0) {
		f.t.Fatalf("%s is not listed, but %d are counted and %d announced", id, count, pushed)
	} else if shown != nil && count == 0 {
		f.t.Fatalf("%s is listed, but not counted", id)
	}
	return shown
}

// told are the events of one kind that the pages got since the last look.
func (f *scopeFixture) told(kind string) (data []string) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	f.s.history = slices.DeleteFunc(f.s.history, func(e Event) bool {
		if e.Kind == kind {
			data = append(data, string(e.Data))
		}
		return e.Kind == kind
	})
	return data
}

type autoFixture struct {
	*scopeFixture
	inside string // Project c in a folder of b
}

// newAutoFixture has a session with the check it names, and Project c in a
// folder of b. a may use the Projects in allowed, "?" being folders nobody can tell.
func newAutoFixture(t *testing.T, precise bool, allowed string) *autoFixture {
	t.Helper()
	f := &autoFixture{}
	if precise {
		f.scopeFixture = newHookFixture(t)
	} else {
		f.scopeFixture = newScopeFixture(t)
		f.inDatabase()
	}
	f.inside = f.nest()
	f.s.push = &pushService{inbox: make(chan pushMessage, 16)}
	for _, target := range strings.Fields(allowed) {
		if target == "?" {
			f.allow("a", accessUnknown, "")
		} else {
			f.allow("a", accessUse, target)
		}
	}
	if err := f.s.ensureProjectScope(t.Context(), f.p.inWorkspace("a", Workspace{ID: "w1", Directory: f.w1}), f.row, nil); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *autoFixture) in(text string) string {
	beside, _ := filepath.Rel(f.w1, f.b1)
	return strings.NewReplacer("BESIDE:", beside, "B:", f.b1, "C:", f.inside, "W1:", f.w1, "W2:", f.w2, "ROOT:", filepath.Dir(f.b1)).Replace(text)
}

// rules are what the user configured for the agent, on top of "allow".
func (f *autoFixture) rules(rules ...scopeRule) {
	permissions := []obj{{"action": "*", "resource": "*", "effect": "allow"}}
	for _, rule := range rules {
		permissions = append(permissions, obj{"action": rule.Action, "resource": f.in(rule.Resource), "effect": rule.Effect})
	}
	f.native.agents = []obj{{"id": "build", "mode": "primary", "permissions": permissions}}
}

var (
	asksFolders  = scopeRule{"external_directory", "*", "ask"}
	asksCommands = scopeRule{"shell", "*", "ask"}
)

func TestTheDaemonAnswersOnlyWhatTheUserAllowed(t *testing.T) {
	const folder, shell = "external_directory", "shell"
	for _, tt := range []struct {
		name             string
		precise          bool
		allowed          string
		rules            []scopeRule
		action, resource string
		message          string // of ez-code's plugin
		answered         bool
	}{
		// The user has OpenCode ask before a tool leaves the folder of the session.
		{"a folder of an allowed Project", false, "b c", []scopeRule{asksFolders}, folder, "B:/*", "", true},
		{"the same with the precise check", true, "b c", []scopeRule{asksFolders}, folder, "B:/*", "", true},
		{"an allowed Project in one that is not", false, "c", []scopeRule{asksFolders}, folder, "C:/src/*", "", true},
		{"beside a Project that is not allowed", false, "b", []scopeRule{asksFolders}, folder, "B:/src/*", "", true},
		{"around a Project that is not allowed", false, "b", []scopeRule{asksFolders}, folder, "B:/*", "", false},
		{"another Workspace of its own", true, "", []scopeRule{asksFolders}, folder, "W2:/*", "", true},
		{"a Project that is not allowed", true, "c", []scopeRule{asksFolders}, folder, "B:/src/*", "", false},
		{"a folder nobody registered", true, "b c ?", []scopeRule{asksFolders}, folder, "/tmp/elsewhere/*", "", false},
		{"every folder", true, "b c ?", []scopeRule{asksFolders}, folder, "*", "", false},
		{"another machine", true, "b c ?", []scopeRule{asksFolders}, folder, "far:B:/*", "", false},
		{"a folder the user denies", true, "b c", []scopeRule{asksFolders, {folder, "B:/src/*", "deny"}}, folder, "B:/src/*", "", false},
		{"a question no rule leads to", true, "b c", nil, folder, "B:/*", "", false},
		// The basic check goes by the names in a command.
		{"a command in an allowed Project", false, "c", nil, shell, "cat C:/a.md", "", true},
		{"the user wants to see such commands", false, "c", []scopeRule{{shell, "cat *", "ask"}}, shell, "cat C:/a.md", "", false},
		{"or every command", false, "b c", []scopeRule{asksCommands}, shell, "cat B:/a.md", "", false},
		{"it uses another as well", false, "c", nil, shell, "cat C:/a.md B:/a.md", "", false},
		{"it uses a folder nobody can tell", false, "c", nil, shell, `cat C:/a.md "$X"`, "", false},
		{"which the user allowed", false, "c ?", nil, shell, `cat C:/a.md "$X"`, "", true},
		{"a command of its own", false, "b c ?", []scopeRule{asksCommands}, shell, "make", "", false},
		{"with the precise check a rule of the user's asks", true, "b c ?", []scopeRule{asksCommands}, shell, "cat B:/a.md", "", false},
		// ez-code's plugin asked before the user allowed it.
		{"nothing is left of its question", true, "b", nil, shell, "cat B:/a.md", scopeAsked, true},
		{"of one about a file", true, "b", nil, "read", "B:/a.md", scopeAsked, true},
		{"of one it could not have judged", true, "b", nil, shell, "cat B:/a.md", scopeUnavailable, true},
		{"a Project is left", true, "c", nil, shell, "cat B:/a.md", scopeAsked, false},
		{"a folder nobody can tell is left", true, "b", nil, shell, `cat B:/a.md "$X"`, scopeAsked, false},
		{"which the user allowed too", true, "b ?", nil, shell, `cat B:/a.md "$X"`, scopeAsked, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newAutoFixture(t, tt.precise, tt.allowed)
			f.rules(tt.rules...)
			request, command := obj{"id": "per_1", "action": tt.action, "resources": []string{f.in(tt.resource)}}, ""
			if tt.message != "" {
				request["message"] = tt.message
			}
			if tt.action == shell {
				command = f.in(tt.resource)
			}
			f.waits(request, command)
			f.refresh()
			if shown, replies := f.shown("per_1"), f.replies(); (shown == nil) != tt.answered || slices.Equal(replies, []string{"per_1 once"}) != tt.answered || !tt.answered && len(replies) > 0 {
				t.Fatalf("shown %+v, answers sent %q", shown, replies)
			}
			if told := f.told("attention"); len(told) == 0 != tt.answered {
				t.Fatalf("the pages were told %q", told)
			}
		})
	}
}

// Each of these would be answered without what change does.
func TestTheDaemonLeavesARequestToTheUserWhenInDoubt(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(f *autoFixture, request obj)
		held   bool // and the card says why
	}{
		{"nothing is in the way", nil, false},
		{"a policy of OpenCode's wants a person", func(f *autoFixture, request obj) { request["metadata"] = obj{"required": true} }, false},
		{"a plugin of the user's", func(f *autoFixture, _ obj) {
			f.native.plugins = []obj{{"id": "guard", "source": obj{"type": "local", "path": "/home/someone/guard.mjs"}, "state": obj{"status": "active"}}}
		}, true},
		{"a plugin from a package", func(f *autoFixture, _ obj) {
			f.native.plugins = []obj{{"id": "guard", "source": obj{"type": "package", "target": "guard@1.0.0"}, "state": obj{"status": "active"}}}
		}, true},
		{"the plugins are not loaded yet", func(f *autoFixture, _ obj) { f.native.emptyPluginLists = 9 }, false},
		{"the agents are not loaded yet", func(f *autoFixture, _ obj) { f.native.agents = nil }, false},
		{"another agent asked", func(f *autoFixture, request obj) {
			f.native.messages[f.row.Native][0]["agent"] = "review"
		}, false},
		{"the message is gone", func(f *autoFixture, _ obj) { f.native.messages = nil }, false},
		{"a read-only review", func(f *autoFixture, _ obj) {
			row := f.s.sessions[f.row.Key]
			row.ReadOnlyReview = true
			f.s.sessions[f.row.Key] = row
		}, false},
		{"another question of the same tool", func(f *autoFixture, request obj) {
			request["resources"] = []string{f.b1 + "/src/*", "/tmp/elsewhere/*"}
		}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newAutoFixture(t, false, "b c")
			f.rules(asksFolders)
			request := obj{"id": "per_1", "action": "external_directory", "resources": []string{f.b1 + "/src/*"}}
			f.waits(request, "")
			if tt.change != nil {
				tt.change(f, request)
			}
			for range 2 { // and the second time it is the same
				f.refresh()
				shown, replies := f.shown("per_1"), f.replies()
				if answered := tt.change == nil; (shown == nil) != answered || (len(replies) == 1) != answered {
					t.Fatalf("shown %+v, answers sent %q", shown, replies)
				} else if shown != nil && (shown.BoundaryHeld != "") != tt.held {
					t.Fatalf("the card says %q", shown.BoundaryHeld)
				}
			}
		})
	}
}

// A subagent asks before the Daemon has seen its session.
func TestTheDaemonAnswersASubagentItDoesNotKnowYet(t *testing.T) {
	f := newAutoFixture(t, true, "b c")
	f.rules(asksFolders)
	f.native.agents = append(f.native.agents, obj{"id": "explore", "permissions": []obj{{"action": "*", "resource": "*", "effect": "deny"}, {"action": "external_directory", "resource": "*", "effect": "ask"}}})
	f.native.put("ses_child", obj{"id": "ses_child", "parentID": "ses_1", "title": "찾기", "agent": "explore", "location": obj{"directory": f.w1}, "permissions": []any{}})
	f.waits(obj{"id": "per_1", "sessionID": "ses_child", "action": "external_directory", "resources": []string{f.b1 + "/*"}}, "")
	f.native.messages["ses_child"][0]["agent"] = "explore"
	f.refresh()
	if shown := f.shown("per_1"); shown != nil || !slices.Equal(f.replies(), []string{"per_1 once"}) {
		t.Fatalf("shown %+v, answers sent %q", shown, f.replies())
	}
}

// guarded has the Provider read the settings of the Projects, as an operating one
// does, and the user has accepted that. It then learns nothing about a session
// without a row for which OpenCode would load its folder (configTrust).
func (f *scopeFixture) guarded() {
	f.t.Helper()
	if _, err := f.s.registry.db.Exec("UPDATE projects SET config_trusted=1"); err != nil {
		f.t.Fatal(err)
	}
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	for id, project := range f.s.projects {
		project.ConfigTrusted = true
		f.s.projects[id] = project
	}
	f.s.projectsChanged()
	f.s.trust.place(f.row.Key, f.row.Workspace)
	f.p.trust = f.s.trust
}

// A subagent asks as soon as it begins, when the Daemon has no row of it. It can
// even have begun after Native gave the list of the sessions.
func TestTheDaemonKnowsWhoAsksFirst(t *testing.T) {
	for _, tt := range []struct {
		name   string
		late   bool     // they begin after the list was read
		agents []string // each was started by the one before, and the last one asks
		left   string
	}{
		{"one in the list", false, []string{"general"}, ""},
		{"one that is not", true, []string{"general"}, ""},
		{"one that a new one started", true, []string{"general", "explore"}, ""},
		{"one that plans", true, []string{"plan"}, leftByMode},
		{"one that a new one started to plan", true, []string{"plan", "general"}, leftByMode},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newAutoFixture(t, true, "")
			f.guarded()
			f.goOn("a", true)
			f.refresh()
			f.shown("per_1")
			f.told("attention")
			begin := func() {
				parent := "ses_1"
				for i, agent := range tt.agents {
					id := fmt.Sprintf("ses_below%d", i)
					f.native.put(id, obj{"id": id, "parentID": parent, "title": "맡긴 일", "agent": agent, "location": obj{"directory": f.w1}, "permissions": []any{}})
					parent = id
				}
				f.uses(obj{"id": "per_1", "sessionID": parent, "action": "shell", "resources": []string{"make"}}, tt.agents[len(tt.agents)-1], "shell", obj{"command": "make"})
			}
			if !tt.late {
				begin()
			}
			f.native.before = func(line string) {
				if tt.late && line == "GET /api/permission/request" { // comes after the list
					tt.late = false
					begin()
				}
			}
			for range 2 { // with the second look all of them have rows
				f.refresh()
				if want := tt.left == ""; slices.Equal(f.replies(), []string{"per_1 once"}) != want || !want && len(f.replies()) > 0 {
					t.Fatalf("answers sent %q", f.replies())
				}
			}
			if tt.left == "" {
				if shown, told := f.shown("per_1"), f.told("attention"); shown != nil || len(told) > 0 {
					t.Fatalf("shown %+v, the pages were told %q", shown, told)
				}
				// The mark is found with the row, which came after it.
				marked, row := "", f.s.sessions[fmt.Sprintf("one~ses_below%d", len(tt.agents)-1)]
				if err := f.s.registry.db.QueryRow("SELECT session FROM auto_answers WHERE request='per_1'").Scan(&marked); err != nil || marked != row.storedKey() || row.Key == "" {
					t.Fatalf("marked in %q, %v; the row is %q", marked, err, row.storedKey())
				}
			} else if entry := f.entry("per_1"); entry.BoundaryHeld != tt.left {
				t.Fatalf("shown %+v", entry)
			}
		})
	}
}

// So it does while Native cannot list its sessions. One that works in another
// folder is not of this workspace.
func TestTheDaemonKnowsWhoAsksWithoutAList(t *testing.T) {
	for _, tt := range []struct {
		name, fail string
		here       bool
	}{
		{"listed", "", true},
		{"not listed", "/api/session", true},
		{"which run is not told", "/api/session/active", true},
		{"elsewhere", "", false},
		{"elsewhere, and not listed", "/api/session", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAutoFixture(t, true, "")
			f.guarded()
			f.goOn("a", true)
			f.refresh()
			dir := f.w1
			if !tt.here {
				dir = f.b1
			}
			below := obj{"id": "ses_below", "parentID": "ses_1", "title": "맡긴 일", "agent": "general", "location": obj{"directory": dir}, "permissions": []any{}}
			f.native.put("ses_below", below)
			f.uses(obj{"id": "per_1", "sessionID": "ses_below", "action": "shell", "resources": []string{"make"}}, "general", "shell", obj{"command": "make"})
			if err := f.s.refreshScope(t.Context(), f.listing(&tt.fail)); (err != nil) != (tt.fail != "") {
				t.Fatal(err)
			}
			if got := f.replies(); slices.Equal(got, []string{"per_1 once"}) != tt.here || !tt.here && len(got) > 0 {
				t.Fatalf("answers sent %q", got)
			}
			f.s.mu.Lock()
			delete(f.s.sessions, "one~ses_below") // the Daemon has no row for it, as at first
			f.s.mu.Unlock()
			if _, ours := f.s.askers(f.listing(&tt.fail), []AttentionRequest{{Native: "ses_below", Kind: "permission"}}, []any{below})["ses_below"]; ours != tt.here {
				t.Fatalf("taken for a session of this workspace: %v", ours)
			}
		})
	}
}

// Nobody can tell whether the one that started it plans, as long as Native does
// not say which one that is.
func TestTheDaemonWaitsUntilItKnowsWhoStartedASubagent(t *testing.T) {
	for _, agent := range []string{"build", "plan"} {
		f := newAutoFixture(t, true, "")
		f.guarded()
		f.goOn("a", true)
		session := func(id, parent, agent string) obj {
			return obj{"id": id, "parentID": parent, "title": "맡긴 일", "agent": agent, "location": obj{"directory": f.b1}, "permissions": []any{}}
		}
		below := session("ses_below", "ses_elsewhere", "general")
		below["location"] = obj{"directory": f.w1}
		f.native.put("ses_below", below)
		f.uses(obj{"id": "per_1", "sessionID": "ses_below", "action": "shell", "resources": []string{"make"}}, "general", "shell", obj{"command": "make"})
		for range 2 {
			f.refresh()
			if entry := f.entry("per_1"); entry.BoundaryHeld != "" || len(f.replies()) != 0 || f.auto("a").Waiting != 0 {
				t.Fatalf("shown %+v, answers sent %q, the question says %+v", entry, f.replies(), f.auto("a"))
			}
		}
		// It works in another folder, so the list of this one does not have it.
		f.native.put("ses_elsewhere", session("ses_elsewhere", "", agent))
		f.refresh()
		if agent == "plan" {
			if entry := f.entry("per_1"); entry.BoundaryHeld != leftByMode || len(f.replies()) != 0 {
				t.Fatalf("shown %+v, answers sent %q", entry, f.replies())
			}
		} else if !slices.Equal(f.replies(), []string{"per_1 once"}) {
			t.Fatalf("answers sent %q", f.replies())
		}
	}
}

// What was in the way only for now is tried again with the next look at the
// workspace. The user can answer until then.
func TestARequestIsLookedAtAgainWhenSomethingWasInTheWay(t *testing.T) {
	for _, tt := range []struct {
		name  string
		block func(f *autoFixture) (free func())
	}{
		{"the agents are not loaded yet", func(f *autoFixture) func() {
			agents := f.native.agents
			f.native.agents = nil
			return func() { f.native.agents = agents }
		}},
		{"the plugins are not loaded yet", func(f *autoFixture) func() {
			f.native.emptyPluginLists = 99
			return func() { f.native.emptyPluginLists = 0 }
		}},
		{"the message cannot be read", func(f *autoFixture) func() {
			messages := f.native.messages
			f.native.messages = nil
			return func() { f.native.messages = messages }
		}},
		{"somebody has the Project", func(f *autoFixture) func() {
			lock := f.s.projectLock("a")
			lock.Lock()
			return lock.Unlock
		}},
		{"a release holds the Daemon", func(f *autoFixture) func() {
			f.s.admission = &releaseAdmission{db: f.s.registry.db, holder: "release"}
			return func() { f.s.admission.holder = "" }
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newAutoFixture(t, false, "b c")
			f.rules(asksFolders)
			for _, id := range []string{"per_1", "per_2"} {
				f.waits(obj{"id": id, "action": "external_directory", "resources": []string{f.b1 + "/*"}}, "")
			}
			free := tt.block(f)
			for range 2 {
				if f.refresh(); f.shown("per_1") == nil || f.shown("per_2") == nil || len(f.replies()) != 0 {
					t.Fatalf("the user cannot answer: %q", f.replies())
				}
			}
			free()
			if f.refresh(); f.shown("per_1") != nil || f.shown("per_2") != nil || len(f.replies()) != 2 {
				t.Fatalf("it is not tried again: %q", f.replies())
			}
		})
	}
}

// What Native refused leaves an ordinary request, which is not tried again until
// something is allowed or registered.
func TestAnAnswerTheDaemonCouldNotGiveIsLeftToTheUser(t *testing.T) {
	folder := func(f *autoFixture, id string) {
		f.waits(obj{"id": id, "action": "external_directory", "resources": []string{f.b1 + "/*"}}, "")
	}
	replies := func(f *autoFixture) int { return f.native.count("POST /api/session/ses_1/permission/per_1/reply") }

	t.Run("refused", func(t *testing.T) {
		f := newAutoFixture(t, true, "b c")
		f.rules(asksFolders)
		folder(f, "per_1")
		folder(f, "per_2")
		f.native.answers = http.StatusBadRequest
		f.refresh()
		f.refresh()
		if shown := f.shown("per_1"); shown == nil || shown.Status != "pending" || replies(f) != 1 || f.native.count("POST /api/session/ses_1/permission/per_2/reply") > 1 {
			t.Fatalf("shown %+v, sent %d times", shown, replies(f))
		}
		f.native.answers = 0
		if w := f.answer(f.entry("per_1"), "once"); w.Code != http.StatusNoContent {
			t.Fatal("the user cannot answer it", w.Code, w.Body)
		}
		f.allow("a", accessUnknown, "")
		f.refresh()
		if shown := f.shown("per_2"); shown != nil {
			t.Fatalf("it was not tried again: %+v", shown)
		}
	})
	t.Run("nobody knows", func(t *testing.T) {
		f := newAutoFixture(t, true, "b c")
		f.rules(asksFolders)
		folder(f, "per_1")
		f.native.answers = http.StatusInternalServerError
		f.refresh()
		f.allow("a", accessUnknown, "")
		f.native.answers = 0
		f.refresh()
		if shown := f.shown("per_1"); shown == nil || shown.Status != "uncertain" || replies(f) != 1 {
			t.Fatalf("shown %+v, sent %d times", shown, replies(f))
		}
	})
	t.Run("given, but still listed", func(t *testing.T) {
		f := newAutoFixture(t, true, "b c")
		f.rules(asksFolders)
		folder(f, "per_1")
		listed := slices.Clone(f.native.requests)
		f.refresh()
		f.native.requests = listed
		f.refresh()
		if shown := f.shown("per_1"); shown != nil || replies(f) != 1 {
			t.Fatalf("shown %+v, sent %d times", shown, replies(f))
		}
	})
}

// The user can take a consent back while the Daemon is at it.
func TestAConsentTakenBackInTheMiddleIsNotUsed(t *testing.T) {
	for _, tt := range []struct {
		line string
		at   int
	}{
		{"GET /api/agent", 1},
		{"GET /api/plugin", 1},
		{"GET /api/permission/request", 2}, // it is read again to be answered
		{"GET /api/session/ses_1", 2},      // the last look before that
	} {
		t.Run(tt.line, func(t *testing.T) {
			f := newAutoFixture(t, true, "b c")
			f.rules(asksFolders)
			f.waits(obj{"id": "per_1", "action": "external_directory", "resources": []string{f.b1 + "/src/*"}}, "")
			seen := 0
			f.native.before = func(line string) {
				if line != tt.line {
					return
				}
				if seen++; seen == tt.at {
					if removed, err := f.s.revokeAccess(t.Context(), "a", "b", accessUse); err != nil || !removed {
						t.Error(removed, err)
					}
				}
			}
			f.refresh()
			if seen < tt.at {
				t.Fatal("it was not read")
			}
			f.refresh()
			if shown := f.shown("per_1"); shown == nil || targetsOf(shown.AttentionRequest) != "b" || len(f.replies()) != 0 {
				t.Fatalf("shown %+v, answers sent %q", shown, f.replies())
			}
		})
	}
}

// Whoever unregisters a Project holds its lock and waits for a refresh. An update
// lets the runs end, and then nothing changes any more.
func TestTheDaemonAnswersOnlyWhenItMay(t *testing.T) {
	f := newAutoFixture(t, true, "b c")
	f.rules(asksFolders)
	f.s.admission = &releaseAdmission{db: f.s.registry.db}
	ask := func(id string) {
		f.waits(obj{"id": id, "action": "external_directory", "resources": []string{f.b1 + "/*"}}, "")
	}
	lock := f.s.projectLock("a")
	lock.Lock()
	ask("per_1")
	f.refresh()
	if shown := f.shown("per_1"); shown == nil || len(f.replies()) != 0 {
		t.Fatalf("the Project is being unregistered: %+v, %q", shown, f.replies())
	}
	if work, err := f.s.sessionsAtWork(t.Context(), f.p.inWorkspace("a", Workspace{ID: "w1", Directory: f.w1})); err != nil || work["ses_1"].waits.Permissions != 1 || len(f.replies()) != 0 {
		t.Fatalf("the last look before that: %+v, %v, %q", work, err, f.replies())
	}
	lock.Unlock()
	f.told("attention")
	f.refresh()
	if shown, told := f.shown("per_1"), f.told("attention"); shown != nil || len(told) != 1 || !slices.Equal(f.replies(), []string{"per_1 once"}) {
		t.Fatalf("the Project stays, and the pages take the card away: %+v, told %q, %q", shown, told, f.replies())
	}

	f.s.admission.holder = "release"
	ask("per_2")
	f.refresh()
	if shown := f.shown("per_2"); shown == nil || len(f.replies()) != 1 {
		t.Fatalf("a release holds the Daemon: %+v, %q", shown, f.replies())
	}
	f.s.admission.holder, f.s.admission.draining = "", true
	f.refresh()
	if shown := f.shown("per_2"); shown != nil || len(f.replies()) != 2 {
		t.Fatalf("the update waits for this run: %+v, %q", shown, f.replies())
	}
}

// The conversation says that the user was not asked, and forgets it with the
// session.
func TestTheConversationSaysWhatTheDaemonAnswered(t *testing.T) {
	f := newAutoFixture(t, true, "b c")
	f.rules(asksFolders)
	f.s.historyRoutes(f.mux)
	f.p.refreshRequests = make(chan *Provider, 8)
	f.waits(obj{"id": "per_1", "action": "external_directory", "resources": []string{f.b1 + "/*"}}, "")
	f.waits(obj{"id": "per_2", "action": "external_directory", "resources": []string{"/tmp/elsewhere/*"}}, "")
	f.refresh()
	if len(f.p.refreshRequests) != 1 {
		t.Fatal("what the run asks next is not looked for")
	}
	if told := f.told("auto-answer"); !slices.Equal(told, []string{`{"session":"one~ses_1","message":"msg_per_1","call":"call_per_1","reason":"access"}`}) {
		t.Fatalf("the pages were told %q", told)
	}
	marks := func() map[string]autoReason {
		t.Helper()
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
		return found
	}
	if got := marks(); len(got) != 2 || got["call_per_1"] != autoAccess || got["call_per_2"] != "" {
		t.Fatalf("the conversation has %v", got)
	}
	f.s.mu.Lock()
	row := f.s.sessions[f.row.Key]
	f.s.mu.Unlock()
	if err := f.s.purgeSession(t.Context(), row, ""); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := f.s.registry.db.QueryRow("SELECT count(*) FROM auto_answers").Scan(&left); err != nil || left != 0 {
		t.Fatal("the marks outlive their session", left, err)
	}
}

// Claude Code says by itself what it asks about.
func TestTheDaemonAnswersOtherAgentsAboutPlacesAlone(t *testing.T) {
	f := newAutoFixture(t, false, "b")
	for _, tt := range []struct {
		name     string
		reach    obj
		answered bool
	}{
		{"a file of an allowed Project", obj{"paths": []any{"B:/a.md"}, "placeOnly": true}, true},
		{"and something else", obj{"paths": []any{"B:/a.md"}}, false},
		{"a file of one that is not allowed", obj{"paths": []any{"C:/a.md"}, "placeOnly": true}, false},
		{"a file nobody registered", obj{"paths": []any{"/tmp/elsewhere/a.md"}, "placeOnly": true}, false},
		{"a command", obj{"commands": []any{"cat B:/a.md /tmp/elsewhere/a.md"}, "placeOnly": true}, true},
		{"a command that goes there", obj{"commands": []any{"cd B:/src && cat a.md > b.md"}, "placeOnly": true}, true},
		{"a command that also works where its shell stands", obj{"commands": []any{"cat B:/a.md > b.md"}, "placeOnly": true}, true},
		{"one whose shell stands there", obj{"commands": []any{"cat a.md > b.md"}, "starts": []any{"B:/src"}, "placeOnly": true}, true},
		{"one whose shell stands in one that is not allowed", obj{"commands": []any{"cat B:/a.md > b.md"}, "starts": []any{"C:"}, "placeOnly": true}, false},
		{"one whose shell can stand in either", obj{"commands": []any{"cat a.md > b.md"}, "starts": []any{"B:/src", "C:"}, "placeOnly": true}, false},
		{"one whose shell can stand anywhere", obj{"commands": []any{"cat B:/a.md > b.md"}, "unknown": true, "placeOnly": true}, false},
		{"a command nobody can read", obj{"commands": []any{`cat B:/a.md "$X"`}, "placeOnly": true}, false},
	} {
		raw, _ := json.Marshal(tt.reach)
		var reach obj
		if err := json.Unmarshal([]byte(f.in(string(raw))), &reach); err != nil {
			t.Fatal(err)
		}
		reach["directory"] = f.w1
		request := f.read(protocolClaude, obj{"action": "external_directory", "resources": []any{"x"}, "reach": reach})
		p := f.p.inWorkspace("a", Workspace{ID: "w1", Directory: f.w1})
		p.Protocol = protocolClaude
		if reason, _, err := f.s.autoReason(t.Context(), p, asker{row: f.row, root: f.row.Key}, request); err != nil || (reason != "") != tt.answered {
			t.Errorf("%s: %q for %+v", tt.name, reason, request)
		}
	}
}

func TestRulesMatchTheWayOpenCodeMatches(t *testing.T) {
	for _, tt := range []struct {
		pattern, text string
		want          bool
	}{
		{"*", "", true},
		{"*", "a\nb/c", true},
		{"git *", "git", true},
		{"git *", "git status", true},
		{"git *", "gitk", false},
		{"git*", "gitk", true},
		{"cat ?.md", "cat a.md", true},
		{"cat ?.md", "cat ab.md", false},
		{"*.env.*", "config/.env.local", true},
		{"*.env", "x.env.example", false},
		{"a*b*c", "a-b-b-c", true},
		{"a*b*c", "a-b-b", false},
		{`C:\work\*`, "C:/work/a.md", true},
		{"[a].md", "a.md", false},
		{"파일 ?", "파일 가", true},
		{"", "", true},
		{"", "a", false},
	} {
		if got := nativeMatch(tt.pattern, tt.text); got != tt.want {
			t.Errorf("%q on %q: %v", tt.pattern, tt.text, got)
		}
	}
	rules := []scopeRule{{"*", "*", "allow"}, {"shell", "rm *", "deny"}, {"shell", "rm -i *", "ask"}, {"external_*", "/a/*", "ask"}}
	for _, tt := range [][3]string{{"shell", "ls", "allow"}, {"shell", "rm x", "deny"}, {"shell", "rm -i x", "ask"}, {"external_directory", filepath.Join("/a", "b", "*"), "ask"}, {"read", "rm x", "allow"}} {
		if got := nativeRuling(rules, tt[0], tt[1]); got != tt[2] {
			t.Errorf("%v: %s", tt, got)
		}
	}
	if got := nativeRuling(nil, "read", "a.md"); got != "ask" {
		t.Error("without a rule OpenCode asks, not", got)
	}
}
