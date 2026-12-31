package ade

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// asked has Native ask about one use of a tool and gives what the inbox shows.
// command is the whole one, of which resources can be parts.
func (f *scopeFixture) asked(request obj, command string) inboxEntry {
	f.t.Helper()
	f.waits(request, command)
	f.sync()
	return f.entry(str(request["id"]))
}

// waits has Native ask, which the Daemon does not know yet.
func (f *scopeFixture) waits(request obj, command string) {
	if command == "" {
		f.uses(request, "build", "read", obj{"path": "?"})
	} else {
		f.uses(request, "build", "shell", obj{"command": command})
	}
}

// uses has Native ask about a tool that an agent uses.
func (f *scopeFixture) uses(request obj, agent, tool string, input obj) {
	id := str(request["id"])
	save := any([]string{"*"})
	if request["action"] == "external_directory" {
		save = request["resources"]
	}
	for key, value := range map[string]any{"sessionID": f.row.Native, "save": save, "source": obj{"type": "tool", "messageID": "msg_" + id, "id": "call_" + id}} {
		if _, given := request[key]; !given {
			request[key] = value
		}
	}
	source := object(request["source"])
	f.native.mu.Lock()
	if f.native.messages == nil {
		f.native.messages = map[string][]obj{}
	}
	call := obj{"type": "tool", "id": source["id"], "name": tool, "state": obj{"status": "running", "input": input}}
	session := str(request["sessionID"])
	f.native.messages[session] = append(f.native.messages[session], obj{"id": source["messageID"], "type": "assistant", "agent": agent, "content": []any{call}})
	f.native.requests = append(f.native.requests, request)
	f.native.mu.Unlock()
}

// sync reads the requests of the first Workspace.
func (f *scopeFixture) sync() {
	f.t.Helper()
	p := f.p.inWorkspace("a", Workspace{ID: "w1", Directory: f.w1})
	requests, err := p.attentionRequests(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	f.s.syncAttention(p, requests, true, nil)
}

func (f *scopeFixture) entry(id string) inboxEntry {
	f.t.Helper()
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	for key, entry := range f.s.inbox {
		if key.ID == id {
			return *entry
		}
	}
	f.t.Fatalf("request %s is not listed", id)
	return inboxEntry{}
}

// classified is a request of another agent in the session, as its card shows it.
func (f *scopeFixture) classified(protocol string, request AttentionRequest) AttentionRequest {
	p := f.p.inWorkspace("a", Workspace{ID: "w1", Directory: f.w1})
	p.Protocol, request.Native = protocol, f.row.Native
	requests := []AttentionRequest{request}
	f.s.classifyAttention(f.t.Context(), p, requests, nil)
	return requests[0]
}

func (f *scopeFixture) read(protocol string, payload obj) AttentionRequest {
	p := f.p.inWorkspace("a", Workspace{ID: "w1", Directory: f.w1})
	p.Protocol = protocol
	request := AttentionRequest{ID: "ask", Kind: "permission"}
	p.normalizeAttentionPermission(&request, payload)
	p.readScope(f.t.Context(), &request, payload)
	return f.classified(protocol, request)
}

func targetsOf(request AttentionRequest) string {
	var ids []string
	for _, target := range request.BoundaryTargets {
		ids = append(ids, target.ID)
	}
	return strings.Join(ids, " ")
}

type cardTest struct {
	name, action, resource, message string
	command                         string // the whole one, if it is not the resource
	targets, unknown, reason        string
	inside                          string // more Projects in the folder
	decisions                       string
}

func (f *scopeFixture) cards(tests []cardTest, in func(string) string) {
	f.t.Helper()
	for i, tt := range tests {
		id := "per_" + string(rune('a'+i))
		request := obj{"id": id, "action": tt.action, "resources": []string{in(tt.resource)}}
		if tt.message != "" {
			request["message"] = tt.message
		}
		command := ""
		if tt.action == "shell" {
			if command = tt.command; command == "" {
				command = tt.resource
			}
		}
		card := f.asked(request, in(command))
		wants := tt.targets != "" || tt.unknown != "" || tt.reason != ""
		if got := targetsOf(card.AttentionRequest); got != tt.targets || card.BoundaryUnknown != (tt.unknown != "") || strings.Join(card.Decisions, " ") != tt.decisions ||
			!strings.Contains(card.BoundaryExpression, strings.TrimPrefix(tt.unknown, "?")) || !strings.Contains(card.BoundaryReason, in(tt.reason)) || (card.Boundary == "project") != wants {
			f.t.Errorf("%s:\n  Projects %q, unknown %v %q, reason %q, answers %q", tt.name, got, card.BoundaryUnknown, card.BoundaryExpression, card.BoundaryReason, card.Decisions)
		}
		if got := targetsOf(AttentionRequest{BoundaryTargets: card.BoundaryInside}); got != tt.inside {
			f.t.Errorf("%s: with %q in it", tt.name, got)
		}
	}
}

// OpenCode asks about the parts of a command, and for a file about its folder.
// The card says what is about to happen.
func TestACardShowsTheCallBehindARequest(t *testing.T) {
	f := newHookFixture(t)
	ask := func(id, action, resource string, name any, input obj) *attentionCall {
		request := obj{"id": id, "action": action, "resources": []string{resource}}
		f.waits(request, "")
		f.native.mu.Lock()
		part := object(f.native.messages[f.row.Native][len(f.native.messages[f.row.Native])-1]["content"].([]any)[0])
		part["name"], part["state"] = name, obj{"status": "running", "input": input}
		f.native.mu.Unlock()
		f.sync()
		return f.entry(id).Called
	}
	there := f.b1 + "/*"
	for i, tt := range []struct {
		action, resource, tool string
		input                  obj
		shows, dir             string
	}{
		{"external_directory", there, "read", obj{"path": f.b1 + "/a.md"}, f.b1 + "/a.md", ""},
		{"external_directory", there, "edit", obj{"filePath": "../b/a.md"}, "../b/a.md", ""},
		{"external_directory", there, "shell", obj{"command": "make", "workdir": f.b1}, "make", f.b1},
		{"shell", "cat a.md", "shell", obj{"command": "cd " + f.b1 + " && cat a.md"}, "cd " + f.b1 + " && cat a.md", ""},
		// What cannot be shown as it is does not take the place of what Native says.
		{"external_directory", there, "read", obj{"path": f.b1 + "/a\x1b[2K.md"}, "", ""},
		{"external_directory", there, "shell", obj{"command": "make", "workdir": f.b1 + "\x1b[2K"}, "", ""},
		{"external_directory", there, "patch", obj{"patchText": "*** Begin"}, "", ""},
		{"read", f.b1 + "/a.md", "read", obj{"path": f.b1 + "/a.md"}, "", ""},
		// Nor does what a tool may not mean by it.
		{"external_directory", there, "read", obj{"path": f.b1 + "/a.md", "filePath": "README.md"}, "", ""},
		{"external_directory", there, "deploy", obj{"command": "ls", "path": "README.md"}, "", ""},
	} {
		got := ask("per_"+string(rune('a'+i)), tt.action, tt.resource, tt.tool, tt.input)
		if tt.shows == "" && got != nil || tt.shows != "" && (got == nil || *got != attentionCall{tt.tool, tt.shows, tt.dir}) {
			t.Errorf("%s %v: %+v", tt.action, tt.input, got)
		}
	}
	entry := f.entry("per_b")
	if line := entry.question(); line != "edit ../b/a.md" {
		t.Errorf("the list says %q", line)
	}
	entry = f.entry("per_d")
	if line := entry.question(); line != "cd "+f.b1+" && cat a.md" {
		t.Errorf("the list says %q", line)
	}
}

func TestACardNamesTheProjectsThatARequestUses(t *testing.T) {
	f := newHookFixture(t)
	inside := f.nest()
	in := func(text string) string {
		return strings.NewReplacer("OWN", f.w1, "TREE", f.w2, "OTHER", f.b1, "INSIDE", inside).Replace(text)
	}
	f.cards([]cardTest{
		{name: "a file", action: "read", resource: "OTHER/a.md", message: scopeAsked, targets: "b", decisions: "access once session project reject"},
		{name: "a command", action: "shell", resource: "cat OTHER/a.md", message: scopeAsked, targets: "b", decisions: "access once session project reject"},
		// OpenCode leaves the "cd" out of the parts.
		{name: "a command that goes there first", action: "shell", resource: "cat a.md", command: "cd OTHER && cat a.md", message: scopeAsked, targets: "b", decisions: "access once session project reject"},
		{name: "two Projects", action: "shell", resource: "cat OTHER/a.md INSIDE/b.md", message: scopeAsked, targets: "b c", decisions: "access once reject"},
		{name: "a Project and a folder nobody can tell", action: "shell", resource: `cat OTHER/a.md "$X"`, message: scopeAsked, targets: "b", unknown: "$X", decisions: "access once reject"},
		{name: "a folder nobody can tell", action: "shell", resource: `rm -rf "$X"`, message: scopeAsked, unknown: "$X", reason: "‘$X’의 실제 경로를", decisions: "unknown once reject"},
		{name: "every folder", action: "external_directory", resource: "*", message: scopeAsked, unknown: "?", reason: "이 폴더 안에 ‘B, C’", inside: "b c", decisions: "once reject"},
		// It was allowed since, or a link leads elsewhere by now.
		{name: "nothing left to ask about", action: "shell", resource: "cat TREE/a.md", message: scopeAsked, decisions: "once reject"},
		{name: "no answer from the Daemon", action: "shell", resource: "cat a.md", message: scopeUnavailable, reason: "연결하지 못해", decisions: "once reject"},
		// Native asks by itself: only once, and never for every session.
		{name: "Native, for a command of its own", action: "shell", resource: "cat a.md", decisions: "once always reject"},
		{name: "Native, for a command there", action: "shell", resource: "cat OTHER/a.md", targets: "b", decisions: "access once reject"},
		{name: "Native, for a folder there", action: "external_directory", resource: "OTHER/src/*", targets: "b", decisions: "access once reject"},
		{name: "Native, for a folder with another in it", action: "external_directory", resource: "OTHER/*", targets: "b", reason: "이 폴더 안에 ‘C’", inside: "c", decisions: "access once reject"},
		{name: "a folder that Native does not know the kind of", action: "external_directory", resource: "OTHER/src", targets: "b", decisions: "access once reject"},
		{name: "a folder on this server by its name", action: "external_directory", resource: "local:OTHER/src/*", targets: "b", decisions: "access once reject"},
		{name: "a folder on another machine", action: "external_directory", resource: "gpu:OTHER/src/*", decisions: "once always reject"},
		{name: "a file on another machine", action: "read", resource: "gpu:OTHER/src/a.md", decisions: "once always reject"},
		// What it does nobody here can read. It names the Project.
		{name: "a tool of an MCP server", action: "deploy", resource: "OTHER/a.md", targets: "b", decisions: "access once reject"},
		{name: "a tool that names none", action: "deploy", resource: "OWN/a.md", decisions: "once always reject"},
	}, in)

	// What the user allowed is not named, and not opened to every session.
	f.allow("a", accessUse, "b")
	f.native.requests = nil
	f.cards([]cardTest{
		{name: "allowed: a command", action: "shell", resource: "cat OTHER/a.md", decisions: "once always reject"},
		{name: "allowed: a folder", action: "external_directory", resource: "OTHER/src/*", decisions: "once reject"},
		{name: "allowed: a tool of an MCP server", action: "deploy", resource: "OTHER/a.md", decisions: "once always reject"},
		{name: "allowed: a folder with another in it", action: "external_directory", resource: "OTHER/*", reason: "이 폴더 안에 ‘C’", inside: "c", decisions: "once reject"},
		{name: "allowed: one of two Projects", action: "shell", resource: "cat OTHER/a.md INSIDE/b.md", message: scopeAsked, targets: "c", decisions: "access once session project reject"},
	}, in)

	// A review that may only read has no consents and gets none. Neither has
	// what it starts.
	f.s.mu.Lock()
	row := f.s.sessions[f.row.Key]
	row.ReadOnlyReview = true
	f.s.sessions[f.row.Key] = row
	f.s.sessions["one~ses_child"] = Session{Key: "one~ses_child", Native: "ses_child", Provider: "one", Project: "a", Workspace: "w1", ParentNative: "ses_1"}
	f.s.mu.Unlock()
	for id, session := range map[string]string{"per_review": "ses_1", "per_child": "ses_child"} {
		card := f.asked(obj{"id": id, "sessionID": session, "action": "shell", "resources": []string{"cat " + f.b1 + "/a.md"}, "message": scopeAsked}, "cat "+f.b1+"/a.md")
		if targetsOf(card.AttentionRequest) != "b" || !slices.Equal(card.Decisions, []string{"once", "reject"}) {
			t.Errorf("%s: %q, %q", id, targetsOf(card.AttentionRequest), card.Decisions)
		}
	}
}

// Without the plugin a rule asks for each command with the name of a folder in
// its text. The card tells that from a command that uses the folder.
func TestACardOfTheBasicCheckTellsANameFromAUse(t *testing.T) {
	f := newScopeFixture(t)
	f.inDatabase()
	in := func(text string) string { return strings.NewReplacer("OTHER", f.b1).Replace(text) }
	f.cards([]cardTest{
		{name: "a command there", action: "shell", resource: "cat OTHER/a.md", targets: "b", decisions: "access once session reject"},
		{name: "a folder with a longer name", action: "shell", resource: "cat OTHER-old/a.md", reason: "명령에 적힌 글자만 봅니다. ‘B’", decisions: "once session reject"},
		{name: "a command there and nobody knows where", action: "shell", resource: `cp "$X" OTHER/`, targets: "b", decisions: "access once session reject"},
		{name: "nobody knows where", action: "shell", resource: `rm -rf "$X"`, decisions: "once always reject"},
	}, in)
	if reason := f.entry("per_b").BoundaryReason; strings.Contains(reason, "프로젝트 경계 검사만 켜기") {
		t.Errorf("it points to a setting that is on: %s", reason)
	}
	f.p.PluginPolicy = "disabled"
	if card := f.ask("per_off", "ses_1", "shell", []string{"cat " + f.b1 + "-old/a.md"}, nil); !strings.Contains(card.BoundaryReason, "프로젝트 경계 검사만 켜기") {
		t.Errorf("it does not say how to be asked less: %s", card.BoundaryReason)
	}
	f.allow("a", accessUse, "b")
	if card := f.ask("per_allowed", "ses_1", "shell", []string{"cat " + f.b1 + "-old/a.md"}, []string{"cat *"}); card.Boundary != "" || !slices.Contains(card.Decisions, "always") {
		t.Errorf("allowed: %+v", card)
	}
}

func TestAConsentIsKeptOnceNativeHasTheAnswer(t *testing.T) {
	f := newHookFixture(t)
	inside := f.nest()
	use := func(id, resource string) inboxEntry {
		return f.asked(obj{"id": id, "action": "shell", "resources": []string{resource}, "message": scopeAsked}, resource)
	}
	kept := func() string {
		list, out := f.access("a"), []string{}
		for _, item := range list.Access {
			out = append(out, item.Target)
		}
		if list.Unknown != 0 {
			out = append(out, "unknown")
		}
		return strings.Join(out, " ")
	}

	// Native did not take the answer, or nobody knows whether it did.
	for id, status := range map[string]int{"per_gone": http.StatusNotFound, "per_bad": http.StatusBadRequest, "per_lost": http.StatusInternalServerError} {
		f.native.answers = status
		if w := f.answer(use(id, "cat "+f.b1+"/a.md"), decideAccess); w.Code == http.StatusNoContent || kept() != "" {
			t.Errorf("%s: %d %s, kept %q", id, w.Code, w.Body, kept())
		}
	}
	f.native.answers = 0
	f.native.requests = nil
	// Another device refused it first.
	card := use("per_refused", "cat "+f.b1+"/a.md")
	if w := f.answer(card, "reject"); w.Code != http.StatusNoContent {
		t.Fatal(w.Code, w.Body)
	}
	if w := f.answer(card, decideAccess); w.Code != http.StatusConflict || kept() != "" {
		t.Errorf("after a refusal: %d %s, kept %q", w.Code, w.Body, kept())
	}
	// An answer that is not offered.
	if w := f.answer(use("per_own", `rm "$X"`), decideAccess); w.Code != http.StatusBadRequest || kept() != "" {
		t.Errorf("a consent for no Project: %d %s, kept %q", w.Code, w.Body, kept())
	}
	f.native.replies = nil

	if w := f.answer(use("per_1", "cat "+f.b1+"/a.md "+inside+"/b.md"), decideAccess); w.Code != http.StatusNoContent || kept() != "b c" {
		t.Errorf("access: %d %s, kept %q", w.Code, w.Body, kept())
	}
	if w := f.answer(use("per_2", `rm "$X"`), decideUnknown); w.Code != http.StatusNoContent || kept() != "b c unknown" {
		t.Errorf("unknown: %d %s, kept %q", w.Code, w.Body, kept())
	}
	if got := f.replies(); !slices.Equal(got, []string{"per_1 once", "per_2 once"}) {
		t.Errorf("Native got %q", got)
	}
	if got := len(f.projectGrants()) + len(f.ledger()); got != 0 {
		t.Errorf("%d grants of the earlier kinds", got)
	}

	// It is allowed this once, and the user learns that it was not kept.
	for _, target := range []string{"b", "c", ""} {
		kind := accessUse
		if target == "" {
			kind = accessUnknown
		}
		if _, err := f.s.revokeAccess(t.Context(), "a", target, kind); err != nil {
			t.Fatal(err)
		}
	}
	card = use("per_3", "cat "+f.b1+"/a.md")
	if _, err := f.s.registry.db.Exec("ALTER TABLE project_access RENAME TO project_access_away"); err != nil {
		t.Fatal(err)
	}
	refusedWith(t, f.answer(card, decideAccess), http.StatusConflict, errAccessUnsaved.Error(), codeAccessUnsaved)
	if f.s.projectScope.allowed("a", "b", accessUse) {
		t.Error("a consent that was not kept is used")
	}
	if got := f.replies(); got[len(got)-1] != "per_3 once" {
		t.Errorf("Native got %q", got)
	}
}

// Links and registrations change while a card is on the screen.
func TestAnAnswerIsOneToTheProjectsOnTheCard(t *testing.T) {
	f := newHookFixture(t)
	inside := f.nest()
	link := filepath.Join(f.w1, "alias")
	leads := func(to string) {
		t.Helper()
		_ = os.Remove(link)
		if err := os.Symlink(to, link); err != nil {
			t.Fatal(err)
		}
	}
	use := func(id string) inboxEntry {
		command := "cat alias/a.md " + inside + "/b.md"
		return f.asked(obj{"id": id, "action": "shell", "resources": []string{command}, "message": scopeAsked}, command)
	}
	leads(inside)
	card := use("per_1")
	leads(f.b1)
	for _, answer := range []string{decideAccess, "once"} {
		if w := f.answer(card, answer); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "변경되었습니다") || len(f.replies()) != 0 || len(f.access("a").Access) != 0 {
			t.Fatalf("%s, for a Project the card did not name: %d %s, %q", answer, w.Code, w.Body, f.replies())
		}
		f.s.mu.Lock()
		f.s.inbox[attentionKey{f.row.Key, "permission", "per_1"}].Status = "pending"
		f.s.mu.Unlock()
	}
	// What the card showed has another version than what it shows then.
	f.sync()
	if now := f.entry("per_1"); now.Version == card.Version || targetsOf(now.AttentionRequest) != "b c" {
		t.Fatalf("the card stayed the same: %+v", now)
	}
	// To refuse it the user need not look again.
	leads(inside)
	f.sync()
	card = f.entry("per_1")
	leads(f.b1)
	if w := f.answer(card, "reject"); w.Code != http.StatusNoContent {
		t.Fatalf("reject: %d %s", w.Code, w.Body)
	}
	// Another card can have led to a consent for one of the Projects.
	card = use("per_2")
	f.allow("a", accessUse, "b")
	if w := f.answer(card, decideAccess); w.Code != http.StatusNoContent || !f.s.projectScope.allowed("a", "c", accessUse) {
		t.Fatalf("one of them is allowed by now: %d %s", w.Code, w.Body)
	}
}

// OpenCode asks for the folder a command starts in, and the plugin for the
// command: it is one use of a tool, and allowed once it is not asked about again.
func TestWhatIsAllowedOnceHoldsForThatUseOfTheTool(t *testing.T) {
	f := newHookFixture(t)
	hook := func(call string) string {
		return f.hook(obj{"command": "cat a.md", "workdir": f.b1, "message": "msg_x", "call": call})
	}
	folder := func(id string) inboxEntry {
		return f.asked(obj{"id": id, "action": "external_directory", "resources": []string{f.b1 + "/*"}, "source": obj{"type": "tool", "messageID": "msg_x", "id": "call_" + id}}, "")
	}
	f.native.answers = http.StatusBadRequest
	if w := f.answer(folder("per_no"), "once"); w.Code != http.StatusBadRequest || hook("call_per_no") != "ask" {
		t.Fatalf("Native did not take it: %d %s", w.Code, w.Body)
	}
	f.native.answers, f.native.requests = 0, nil
	if w := f.answer(folder("per_1"), "once"); w.Code != http.StatusNoContent {
		t.Fatal(w.Code, w.Body)
	}
	if got := hook("call_per_1") + " " + hook("call_other"); got != "pass ask" {
		t.Fatalf("the same use of the tool and another: %s", got)
	}
	// The card was about the folder. What else the command uses it did not say.
	if got := f.hook(obj{"command": `cat "$other"`, "workdir": f.b1, "message": "msg_x", "call": "call_per_1"}); got != "ask" {
		t.Fatalf("a command nobody can read: %s", got)
	}
	if len(f.access("a").Access) != 0 {
		t.Fatal("it was kept")
	}
}

// These ask when they see fit. Then the card names the Projects as well.
func TestRequestsOfOtherAgentsNameTheProjects(t *testing.T) {
	f := newScopeFixture(t)
	f.inDatabase()
	expect := func(name string, card AttentionRequest, targets string, decisions ...string) {
		t.Helper()
		if targetsOf(card) != targets || (targets != "") != (card.Boundary == "project") || !slices.Equal(card.Decisions, decisions) {
			t.Errorf("%s: %q, %q, %q", name, targetsOf(card), card.Decisions, card.BoundaryReason)
		}
	}
	// What keeps the switch of the Project from answering: another Project, if
	// the test does not name anything else.
	holds := func(name string, card AttentionRequest, want autoHold) {
		t.Helper()
		if len(card.BoundaryTargets) > 0 {
			want = holdUser
		}
		if got := f.s.projectScope.autoHold("a", card, nil); got != want {
			t.Errorf("%s: the switch leaves it for %q (%s), want %q", name, got, card.left, want)
		}
	}

	beside, err := filepath.Rel(f.w1, f.b1+"/a.md")
	if err != nil {
		t.Fatal(err)
	}
	many := []any{}
	for i := range 8 {
		many = append(many, fmt.Sprintf("sub/%d", i))
		if err := os.MkdirAll(filepath.Join(f.w1, many[i].(string)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	codex := newCodexSessionIn(t, f.w1)
	codex.says("turn/started", obj{"threadId": "s1", "turn": obj{"id": "turn-0"}})
	codex.says("item/started", obj{"threadId": "s1", "turnId": "turn-0", "item": obj{"id": "change", "type": "fileChange", "status": "inProgress",
		"changes": []obj{{"path": f.b1 + "/a.txt", "kind": obj{"type": "add"}, "diff": "hello\n"}}}})
	const command, change, more, elicit = "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/permissions/requestApproval", "mcpServer/elicitation/request"
	place := func(value obj, access string) obj {
		return obj{"permissions": obj{"fileSystem": obj{"entries": []obj{{"path": value, "access": access}}}}}
	}
	tool := func(params any) obj {
		return obj{"serverName": "files", "mode": "form", "_meta": obj{"codex_approval_kind": "mcp_tool_call", "persist": "session", "tool_name": "put", "tool_params": params}}
	}
	for _, tt := range []struct {
		name, method string
		params       obj
		targets      string
		hold         autoHold
	}{
		{"codex: a command", command, obj{"command": "/bin/bash -lc 'cat " + f.b1 + "/a.md'"}, "b", ""},
		{"codex: a command from there", command, obj{"command": "make", "cwd": f.b1}, "b", ""},
		{"codex: a command of its own", command, obj{"command": "make", "cwd": f.w2}, "", ""},
		{"codex: a command from further down", command, obj{"command": "cat ../" + beside, "cwd": f.w1 + "/sub"}, "b", ""},
		{"codex: a command that stays in it from there", command, obj{"command": "cat " + beside, "cwd": f.w1 + "/sub"}, "", ""},
		{"codex: a command nobody can tell the folder of", command, obj{"command": `rm "$X"`}, "", holdUnknown},
		{"codex: one for a person to decide", command, obj{"kind": "humanCommand", "command": "make"}, "", holdUser},
		{"codex: the network", command, obj{"networkApprovalContext": obj{"host": "example.test", "protocol": "https"}}, "", ""},
		{"codex: words for a running program", command, obj{"kind": "writeStdin", "command": "open " + f.b1 + "/a.md"}, "b", ""},
		{"codex: words nobody can tell the meaning of", command, obj{"kind": "writeStdin", "command": "yes"}, "", holdUnknown},
		{"codex: a command with more rights", command, obj{"command": "make", "additionalPermissions": obj{"fileSystem": obj{"write": []any{f.b1}}}}, "b", ""},
		{"codex: a change", change, obj{"itemId": "change"}, "b", ""},
		{"codex: a folder", more, place(obj{"type": "path", "path": f.b1}, "write"), "b", ""},
		{"codex: a folder nobody registered", more, place(obj{"type": "path", "path": "/tmp/elsewhere"}, "write"), "", ""},
		{"codex: a folder to keep away from", more, place(obj{"type": "path", "path": f.b1}, "deny"), "", ""},
		{"codex: a tool", elicit, tool(obj{"file": f.b1 + "/a.md"}), "b", ""},
		{"codex: a tool that is told how to get there", elicit, tool(obj{"file": beside}), "b", ""},
		{"codex: a tool that is told where to start", elicit, tool(obj{"cwd": "sub", "file": "../" + beside}), "b", ""},
		{"codex: a tool that is given more than anybody reads", elicit, tool(obj{"text": strings.Repeat("x", 70<<10)}), "", holdUnknown},
		{"codex: a tool for something else", elicit, tool(obj{"file": f.b1 + "-old/a.md"}), "", ""},
		{"codex: a question of a server", elicit, obj{"serverName": "files", "mode": "form", "message": "Delete all?", "requestedSchema": obj{"type": "object", "properties": obj{}}}, "", holdUser},
	} {
		params := obj{"threadId": "s1", "turnId": "turn-0", "itemId": "call"}
		for key, value := range tt.params {
			params[key] = value
		}
		codex.asks(tt.name, tt.method, params)
		open := codex.list("permission/request")
		if len(open) != 1 {
			t.Fatalf("%s: %d requests", tt.name, len(open))
		}
		decisions := []string{"access", "once", "reject"}
		card := f.read(protocolCodex, open[0])
		holds(tt.name, card, tt.hold)
		if tt.targets == "" {
			expect(tt.name, card, "", card.Decisions...)
			if !slices.Contains(card.Decisions, "once") || slices.Contains(card.Decisions, decideAccess) {
				t.Errorf("%s: %q", tt.name, card.Decisions)
			}
		} else {
			expect(tt.name, card, tt.targets, decisions...)
		}
		codex.answers(`"`+tt.name+`"`, obj{"decision": "reject"})
	}
	codex.a.mu.Lock()
	codex.a.threads["s1"].mode = codexPlan
	codex.a.mu.Unlock()
	codex.asks("planning", command, obj{"threadId": "s1", "turnId": "turn-0", "itemId": "call", "command": "make"})
	planning := f.read(protocolCodex, codex.list("permission/request")[0])
	if holds("codex: one that plans", planning, holdUser); planning.left != leftByMode {
		t.Errorf("codex: one that plans: the card says %q", planning.left)
	}
	codex.answers(`"planning"`, obj{"decision": "reject"})
	codex.asks("all", more, func() obj {
		params := place(obj{"type": "special", "value": obj{"kind": "root"}}, "read")
		params["threadId"], params["turnId"], params["itemId"] = "s1", "turn-0", "call"
		return params
	}())
	if card := f.read(protocolCodex, codex.list("permission/request")[0]); card.BoundaryProject != "B" || !strings.Contains(card.BoundaryReason, "이 폴더 안에 ‘B’") || !slices.Contains(card.Decisions, "always") {
		t.Errorf("codex: everything: %+v", card)
	} else {
		holds("codex: everything", card, holdUser)
	}

	acp := newPlainAgent(t)
	acp.work = f.w1
	acp.open("s1")
	options := []obj{{"optionId": "yes", "name": "Allow", "kind": "allow_once"}, {"optionId": "all", "name": "Always", "kind": "allow_always"}, {"optionId": "no", "name": "Reject", "kind": "reject_once"}}
	for name, call := range map[string]obj{"acp: another mode": {"title": "Ready to code?", "kind": "switch_mode"}, "acp: only for ever": {"title": "Write", "rawInput": obj{"file_path": "a.md"}}} {
		call["toolCallId"] = name
		offered := options
		if call["kind"] == nil {
			offered = options[1:]
		}
		acp.cli.ask(name, "session/request_permission", obj{"sessionId": "s1", "toolCall": call, "options": offered})
		request := acp.inbox(1)[0]
		card := f.classified(protocolACP, request)
		holds(name, card, holdUser)
		if want := map[bool]string{true: leftForChoice, false: leftAsDecision}[call["kind"] == nil]; card.left != want {
			t.Errorf("%s: the card says %q", name, card.left)
		}
		acp.decide(request, AttentionReply{Action: "reject"})
	}
	for _, tt := range []struct {
		name    string
		call    obj
		targets string
		hold    autoHold
	}{
		{"acp: a file", obj{"title": "Write", "kind": "edit", "rawInput": obj{"file_path": f.b1 + "/a.md", "content": "x"}}, "b", ""},
		{"acp: a place", obj{"title": "Read", "kind": "read", "locations": []obj{{"path": f.b1 + "/a.md"}}}, "b", ""},
		{"acp: a command", obj{"title": "Shell", "rawInput": obj{"command": "cat " + f.b1 + "/a.md"}}, "b", ""},
		{"acp: a command in words", obj{"title": "Shell", "rawInput": obj{"command": []string{"bash", "-lc", "cd .. && cat '" + f.b1 + "/it''s.md'"}}}, "b", ""},
		{"acp: a command from there", obj{"title": "Shell", "rawInput": obj{"command": "make", "directory": f.b1}}, "b", ""},
		{"acp: a command from the folder it says", obj{"title": "Shell", "rawInput": obj{"command": "cat " + beside, "cwd": "sub", "output_dir": "."}}, "", ""},
		{"acp: a command from one that is not there", obj{"title": "Shell", "rawInput": obj{"command": "cat " + beside, "cwd": "gone"}}, "b", ""},
		{"acp: a command and what its options say", obj{"title": "Shell", "rawInput": obj{"command": "cat " + beside, "options": obj{"cwd": "sub"}}}, "b", ""},
		{"acp: a command further down in what it says", obj{"title": "Shell", "rawInput": obj{"command": "cat ../" + beside, "options": []any{obj{"working_directory": "sub"}}}}, "b", ""},
		{"acp: a command that says two", obj{"title": "Shell", "rawInput": obj{"command": "cat ../" + beside, "cwd": ".", "workingDir": "sub"}}, "b", ""},
		{"acp: a command and a folder that can be for something else", obj{"title": "Shell", "rawInput": obj{"command": "cat " + beside, "output_dir": "sub"}}, "b", ""},
		{"acp: a command from a folder by another name", obj{"title": "Shell", "rawInput": obj{"command": "cat ../" + beside, "in": "sub"}}, "b", ""},
		{"acp: a command from one of some folders", obj{"title": "Shell", "rawInput": obj{"command": "cat ../../" + beside, "roots": many[:7]}}, "b", ""},
		{"acp: a command from one of too many", obj{"title": "Shell", "rawInput": obj{"command": "make", "roots": many}}, "", holdUnknown},
		{"acp: a command and its words", obj{"title": "Shell", "rawInput": obj{"command": "cat", "args": []any{"-n", beside}}}, "b", ""},
		{"acp: a command and the rest of it", obj{"title": "Shell", "rawInput": obj{"command": "cat", "arguments": "-n " + beside}}, "b", ""},
		{"acp: the second of some commands", obj{"title": "Shell", "rawInput": obj{"commands": []string{"ls", "cat " + beside}}}, "b", ""},
		{"acp: a command from its own folder", obj{"title": "Shell", "kind": "execute", "rawInput": obj{"command": "make", "directory": f.w1, "description": "As in " + f.b1}}, "", ""},
		{"acp: the text of a file", obj{"title": "Write", "kind": "edit", "rawInput": obj{"file_path": "a.md", "content": "See " + f.b1 + "/a.md"}}, "", ""},
		{"acp: the text of a file with paths in it", obj{"title": "Edit", "kind": "edit", "rawInput": obj{"file_path": "a.md", "edits": []any{obj{"old_string": beside, "new_string": "x"}}, "CodeContent": beside}}, "", ""},
		{"acp: the lines of a file with paths in them", obj{"title": "Edit", "kind": "edit", "rawInput": obj{"file_path": "a.md", "new_lines": []any{"x", beside}}}, "", ""},
		{"acp: words beside the text of a file", obj{"title": "Edit", "kind": "edit", "rawInput": obj{"file_path": "a.md", "new": obj{"text": beside, "note": "As in " + f.b1 + "/a.md."}}}, "b", ""},
		{"acp: a command that is to edit", obj{"title": "Edit", "kind": "edit", "rawInput": obj{"file_path": "a.md", "new_command": "cat " + beside}}, "b", ""},
		{"acp: a program that is new", obj{"title": "Edit", "kind": "edit", "rawInput": obj{"file_path": "a.md", "newScript": "rm('build')"}}, "", holdUnknown},
		{"acp: a page", obj{"title": "Fetch", "kind": "fetch"}, "", ""},
		{"acp: a search", obj{"title": "Search", "kind": "search", "rawInput": obj{"pattern": "x"}}, "", ""},
		// What it calls the file and the kind of the tool is up to the agent.
		{"acp: a file by another name", obj{"title": "Edit", "kind": "edit", "rawInput": obj{"target": beside, "content": "x"}}, "b", ""},
		{"acp: its own file by another name", obj{"title": "Read", "kind": "read", "rawInput": obj{"target": "./docs/../a.md"}}, "", ""},
		{"acp: a file further down", obj{"title": "Move", "kind": "move", "rawInput": obj{"what": []any{obj{"from": "a.md", "to": beside}}}}, "b", ""},
		{"acp: a file in a sentence", obj{"title": "Read", "kind": "read", "rawInput": obj{"path": "a.md", "note": "Then " + f.b1 + "/a.md."}}, "b", ""},
		{"acp: the address of a file", obj{"title": "Fetch", "kind": "fetch", "rawInput": obj{"from": "file://" + f.b1 + "/a.md"}}, "b", ""},
		{"acp: a change in a file it does not name", obj{"title": "Edit", "kind": "edit", "rawInput": obj{"id": "f-1", "content": "x"}}, "", holdUnknown},
		{"acp: a program that is to read", obj{"title": "Read", "kind": "read", "rawInput": obj{"path": "a.md", "script": "rm -rf build"}}, "", holdUnknown},
		{"acp: a program that is to fetch", obj{"title": "Fetch", "kind": "fetch", "rawInput": obj{"code": "rm('build')"}}, "", holdUnknown},
		{"acp: a program that is to edit", obj{"title": "Edit", "kind": "edit", "rawInput": obj{"path": "a.md", "code": "rm('build')"}}, "", holdUnknown},
		// Those of a server it has are like tools that nobody here knows.
		{"acp: a tool", obj{"title": "create_issue", "kind": "other", "rawInput": obj{"title": "x", "labels": []string{"and/or"}}}, "", ""},
		{"acp: a tool that is given a folder", obj{"title": "create_issue", "rawInput": obj{"body": "See " + f.b1 + "/a.md"}}, "b", ""},
		{"acp: a tool that is told how to get there", obj{"title": "copy", "rawInput": obj{"what": []any{obj{"from": beside}}}}, "b", ""},
		{"acp: a tool that is told where to start", obj{"title": "copy", "rawInput": obj{"cwd": "sub", "what": "../" + beside}}, "b", ""},
		{"acp: a tool that is told so by another name", obj{"title": "copy", "rawInput": obj{"in": "./sub", "what": "../" + beside}}, "b", ""},
		{"acp: a file from where the tool starts", obj{"title": "Read", "kind": "read", "rawInput": obj{"cwd": "sub", "path": "../" + beside}}, "b", ""},
		{"acp: a file from where the command starts", obj{"title": "Format", "kind": "execute", "rawInput": obj{"command": "make", "cwd": "sub", "file": "../" + beside}}, "b", ""},
		{"acp: a file from where it can start", obj{"title": "Format", "kind": "execute", "rawInput": obj{"command": "make", "in": "sub", "file": "../" + beside}}, "b", ""},
		// And here nobody can tell what is run, or which file it is.
		{"acp: only a title", obj{"title": "cat " + f.b1 + "/a.md"}, "b", ""},
		{"acp: only words", obj{"title": "Run", "content": []obj{{"type": "content", "content": obj{"type": "text", "text": "Will read " + f.b1 + "/a.md."}}}}, "b", ""},
		{"acp: nothing", obj{"title": "Run"}, "", holdUnknown},
		{"acp: a command in the title", obj{"title": "rm -rf build", "kind": "execute", "rawInput": obj{"description": "Clean up"}}, "", holdUnknown},
		{"acp: a program", obj{"title": "Run", "kind": "other", "rawInput": obj{"script": "rm -rf build"}}, "", holdUnknown},
		{"acp: a command and a program", obj{"title": "Run", "kind": "execute", "rawInput": obj{"command": "node", "code": "rm('build')"}}, "", holdUnknown},
		{"acp: a file it does not name", obj{"title": "Delete a.md", "kind": "delete"}, "", holdUnknown},
	} {
		tt.call["toolCallId"] = tt.name
		acp.cli.ask(tt.name, "session/request_permission", obj{"sessionId": "s1", "toolCall": tt.call, "options": options})
		request := acp.inbox(1)[0]
		decisions := []string{"access", "once", "reject"}
		if tt.targets == "" {
			decisions = []string{"once", "always", "reject"}
		}
		card := f.classified(protocolACP, request)
		expect(tt.name, card, tt.targets, decisions...)
		holds(tt.name, card, tt.hold)
		acp.decide(request, AttentionReply{Action: "reject"})
	}

	// With the switch on, the card says what would let it answer.
	f.goOn("a", true)
	acp.cli.ask("unclear", "session/request_permission", obj{"sessionId": "s1", "toolCall": obj{"toolCallId": "unclear", "title": "Run"}, "options": options})
	if card := f.classified(protocolACP, acp.inbox(1)[0]); strings.Join(card.Decisions, " ") != "unknown once reject" || !card.BoundaryUnknown || card.BoundaryExpression != "" {
		t.Errorf("acp: nothing, with the switch on: %q, unknown %v %q", card.Decisions, card.BoundaryUnknown, card.BoundaryExpression)
	}
	f.goOn("a", false)

	a := &piRPCAdapter{hub: newProviderSSEHub(), attn: newPendingAttentionStore(), sessions: map[string]*piSessionState{}}
	w := &piRPCWorker{sessionID: "ses", adapter: a, directory: f.w1, proc: agentPipe(t, func(obj) {})}
	// An extension asks to have anything confirmed, so none of these is for the
	// switch.
	for name, tt := range map[string]struct {
		request obj
		targets string
	}{
		"pi: a question":              {obj{"method": "confirm", "title": "Dangerous", "message": "Run rm -rf " + f.b1 + "/src?"}, "b"},
		"pi: a question of something": {obj{"method": "confirm", "title": "Sure?", "message": "Run rm -rf build?"}, ""},
		"pi: one for a permission":    {obj{"method": "confirm", "blockedKind": "permission", "title": "Allow?", "message": "Run rm -rf build?"}, ""},
	} {
		events := hubEvents(t, a.hub)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		tt.request["id"] = name
		go func() {
			defer close(done)
			w.handleExtensionUIRequest(ctx, tt.request)
		}()
		var payload obj
		eventually(t, name+" asked for nothing", func() bool {
			for _, e := range events() {
				if e["type"] == "permission.asked" {
					payload = object(e["data"])
				}
			}
			return payload != nil
		})
		decisions := []string{"once", "reject"}
		if tt.targets != "" {
			decisions = []string{"access", "once", "reject"}
		}
		card := f.read(protocolPiRPC, payload)
		expect(name, card, tt.targets, decisions...)
		holds(name, card, holdUser)
		cancel()
		<-done
	}
}
