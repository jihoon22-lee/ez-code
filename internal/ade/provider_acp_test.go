package ade

import (
	"maps"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"
)

// ez-code's tools know who calls only by the key their server was given with,
// so a session loaded after a restart needs one of its own like a new one. The
// key of a session that is deleted opens nothing any more.
func TestACPLoadedSessionGetsTheServersOfANewOne(t *testing.T) {
	r := newOMPRecorder(t)
	r.store("s1", r.work, storedEntry("e1", "", "user", r.began.UnixMilli(), textBlock("Hello")))
	r.launch()
	r.cli.takeSent()
	r.session("s2", nil)
	r.route("POST", "session/s1/prompt", obj{"id": "msg_1", "text": "Continue"})
	r.cli.reply(r.cli.awaitRequest("session/prompt"), obj{"stopReason": "end_turn"})
	servers := map[string]any{}
	for _, line := range r.cli.takeSent() {
		servers[str(line["method"])] = object(line["params"])["mcpServers"]
	}
	holder := func(id string) (toolBinding, bool) {
		q := httptest.NewRequest("POST", "/mcp", nil)
		for _, server := range rows(servers[id]) {
			for _, h := range rows(object(server)["headers"]) {
				q.Header.Add(str(object(h)["name"]), str(object(h)["value"]))
			}
		}
		return r.p.acp.tools.holder(q)
	}
	for method, session := range map[string]string{"session/new": "s2", "session/load": "s1"} {
		if held, ok := holder(method); !ok || held != (toolBinding{session, r.work}) {
			t.Errorf("%s: the key is of %+v (%v)", method, held, ok)
		}
	}
	r.route("DELETE", "session/s2", nil)
	if held, ok := holder("session/new"); ok {
		t.Errorf("the key of a deleted session still opens %+v", held)
	}
}

// The kinds alone decide what an answer grants: an agent may list its options
// in any order, and one that offers no one-time permission must not have
// something else picked for it.
func TestACPPermissionFollowsTheKindsOfTheOptions(t *testing.T) {
	r := newOMPRecorder(t)
	r.launch()
	r.session("s1", nil)
	option := func(id, kind string) obj { return obj{"optionId": id, "kind": kind, "name": id} }
	for _, tc := range []struct {
		name    string
		options []obj
		offered []string
		// The option that answers each decision, "" for the outcome
		// "cancelled". The user cannot give an answer that is not offered,
		// but one that arrives all the same grants nothing.
		answers map[string]string
	}{
		{"no one-time permission", []obj{option("forever", "allow_always"), option("no", "reject_once")},
			[]string{"always", "reject"}, map[string]string{"once": "", "always": "forever", "reject": "no"}},
		{"unknown kinds", []obj{option("yes", "custom"), option("sure", "")},
			[]string{"reject"}, map[string]string{"once": "", "always": "", "reject": ""}},
		{"no options", nil,
			[]string{"reject"}, map[string]string{"once": "", "always": "", "reject": ""}},
		{"unusual order", []obj{option("never", "reject_always"), option("no", "reject_once"), option("odd", "custom"), option("forever", "allow_always"), option("yes", "allow_once")},
			[]string{"once", "always", "reject"}, map[string]string{"once": "yes", "always": "forever", "reject": "no"}},
		{"no lasting choices", []obj{option("no", "reject_once"), option("yes", "allow_once")},
			[]string{"once", "reject"}, map[string]string{"once": "yes", "always": "yes", "reject": "no"}},
	} {
		for _, decision := range slices.Sorted(maps.Keys(tc.answers)) {
			r.cli.ask("perm", "session/request_permission", obj{"sessionId": "s1", "toolCall": obj{"title": "Run shell"}, "options": tc.options})
			var asked []AttentionRequest
			r.wait("the question", func() bool {
				asked, _ = r.p.attentionRequests(t.Context())
				return len(asked) == 1
			})
			if !slices.Equal(asked[0].Decisions, tc.offered) {
				t.Errorf("%s: offered %v, expected %v", tc.name, asked[0].Decisions, tc.offered)
			}
			r.route("POST", "session/s1/permission/"+asked[0].ID+"/reply", obj{"decision": decision})
			outcome := object(object(r.cli.awaitReply()["result"])["outcome"])
			expected := obj{"outcome": "cancelled"}
			if id := tc.answers[decision]; id != "" {
				expected = obj{"outcome": "selected", "optionId": id}
			}
			if !reflect.DeepEqual(outcome, expected) {
				t.Errorf("%s, %s: answered %v, expected %v", tc.name, decision, outcome, expected)
			}
		}
	}
}

// Stopping a run is no answer to what the agent was asking. ACP wants to hear
// that the question is gone, not that the user refused.
func TestACPInterruptCancelsOpenQuestions(t *testing.T) {
	r := newOMPRecorder(t)
	r.launch()
	r.session("s1", nil)
	for _, tc := range []struct {
		method, event string
		params        obj
		expected      obj
	}{
		{"session/request_permission", "permission.asked", obj{"toolCall": obj{"title": "Run shell"}, "options": []obj{{"optionId": "yes", "kind": "allow_once"}, {"optionId": "no", "kind": "reject_once"}}}, obj{"outcome": obj{"outcome": "cancelled"}}},
		{"elicitation/create", "form.created", obj{"mode": "form", "message": "Which?", "requestedSchema": obj{"properties": obj{"name": obj{"type": "string"}}}}, obj{"action": "cancel"}},
	} {
		tc.params["sessionId"] = "s1"
		r.cli.ask("question", tc.method, tc.params)
		r.event(tc.event, "s1")
		r.route("POST", "session/s1/interrupt", nil)
		if got := object(r.cli.awaitReply()["result"]); !reflect.DeepEqual(got, tc.expected) {
			t.Errorf("%s: %v", tc.method, got)
		}
	}
}

// What an agent says can be typed behind a slash is offered in the folder it
// said it for. In another it is what it said before anybody opened a session.
func TestACPCommandsAreOfferedInTheirFolder(t *testing.T) {
	r := newOMPRecorder(t)
	r.launch()
	r.session("s1", nil)
	for session, name := range map[string]string{"nobody's": "compact", "s1": "deploy"} {
		r.cli.update(session, obj{"sessionUpdate": "available_commands_update", "availableCommands": []obj{{"name": name, "description": "Do it"}}})
	}
	offered := func(dir string) []nativeChoice {
		choices, err := r.p.inWorkspace("home", Workspace{ID: "w", Directory: dir}).workspaceChoices(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return choices["command"]
	}
	r.wait("the commands", func() bool { return len(offered(r.work)) == 1 && len(offered(r.dir)) == 1 })
	if mine, other := offered(r.work)[0].ID, offered(r.dir)[0].ID; mine != "deploy" && mine != "compact" || other != "compact" {
		t.Errorf("offered %q and %q", mine, other)
	}
	r.wait("those of the folder", func() bool { return offered(r.work)[0].ID == "deploy" })
}
