package ade

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// nativeEffect is what OpenCode 2.x decides for action on resource: the last
// rule that matches, where * matches any run of characters (/ included) and
// ? one character; no match asks. (Read from the pinned binaries.)
func nativeEffect(rules []scopeRule, action, resource string) string {
	match := func(pattern, value string) bool {
		var expr strings.Builder
		for _, c := range pattern {
			switch c {
			case '*':
				expr.WriteString(".*")
			case '?':
				expr.WriteString(".")
			default:
				expr.WriteString(regexp.QuoteMeta(string(c)))
			}
		}
		return regexp.MustCompile("(?s)^" + expr.String() + "$").MatchString(strings.ReplaceAll(value, `\`, "/"))
	}
	effect := "ask"
	for _, rule := range rules {
		if match(rule.Action, action) && match(rule.Resource, resource) {
			effect = rule.Effect
		}
	}
	return effect
}

// allowAll is an operator config that allows every tool.
var allowAll = []scopeRule{{"*", "*", "allow"}}

// effectIn is what the session decides for a read under directory, under an
// operator config that allows everything.
func (f *scopeFixture) effectIn(session, directory string) string {
	rules := scopeViewOf(rows(f.native.session(session)["permissions"]))
	return nativeEffect(slices.Concat(allowAll, rules), "external_directory", directory+"/*")
}

func (f *scopeFixture) recheckAll() {
	for key, hint := range f.s.projectScope.take(1000) {
		f.s.recheckProjectScope(context.Background(), key, hint)
	}
}

// listedGrants is the ledger as the header chip reads it, field by field.
func (f *scopeFixture) listedGrants(key string) []map[string]any {
	f.t.Helper()
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sessions/"+key+"/boundary/grants", nil))
	var listed struct{ Grants []map[string]any }
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		f.t.Fatalf("grants: %d %s", w.Code, w.Body)
	}
	return listed.Grants
}

func (f *scopeFixture) grantB() string {
	f.t.Helper()
	pattern := f.b1 + "/*"
	entry := f.ask("per_grant", "ses_1", "external_directory", []string{pattern}, []string{pattern})
	if w := f.answer(entry, "session"); w.Code != http.StatusNoContent {
		f.t.Fatalf("session: %d %s", w.Code, w.Body)
	}
	if f.effectIn("ses_1", f.b1) != "allow" {
		f.t.Fatal("the grant does not open B")
	}
	return pattern
}

// A request whose pattern reaches a registered folder of another Project
// from above (a search rooted at a common parent), or names no folder at all
// (a command OpenCode could not read), is a boundary request too: "always"
// would save a grant that opens that Project in every session.
func TestARequestWhosePatternCoversAnotherProjectIsMarked(t *testing.T) {
	f := newScopeFixture(t)
	parent := filepath.Dir(f.b1) // holds A's and B's folders
	outside := filepath.Join(scopeDirectory(t), "unregistered")
	for _, tc := range []struct {
		name            string
		resources, save []string
		boundary, named string
		decisions       []string
	}{
		{"a parent of B", []string{parent + "/*"}, []string{parent + "/*"}, "project", "B", []string{"once", "reject"}},
		{"a pattern to save above B", []string{outside + "/*"}, []string{parent + "/*"}, "project", "B", []string{"once", "reject"}},
		{"every folder", []string{"*"}, []string{"*"}, "project", "B", []string{"once", "reject"}},
		{"the root", []string{"/*"}, []string{"/*"}, "project", "B", []string{"once", "reject"}},
		// Control: below nothing registered, as before.
		{"an unregistered folder", []string{outside + "/*"}, []string{outside + "/*"}, "", "", []string{"once", "always", "reject"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := f.ask("per_"+strings.ReplaceAll(tc.name, " ", "_"), "ses_1", "external_directory", tc.resources, tc.save)
			if entry.Boundary != tc.boundary || entry.BoundaryProject != tc.named || !slices.Equal(entry.Decisions, tc.decisions) {
				t.Fatalf("got %q %q %v", entry.Boundary, entry.BoundaryProject, entry.Decisions)
			}
		})
	}
	// "always" on one of them is refused, and Native is not answered.
	entry := f.ask("per_always", "ses_1", "external_directory", []string{parent + "/*"}, []string{parent + "/*"})
	if w := f.answer(entry, "always"); w.Code != http.StatusBadRequest || len(f.replies()) != 0 {
		t.Fatalf("always: %d, replies %v", w.Code, f.replies())
	}
	// "session" reaches Native as "once", so both need the agent to offer it.
	scoped := f.p.inWorkspace("a", Workspace{ID: "w1", Directory: f.w1})
	requests := []AttentionRequest{{Kind: "permission", Native: "ses_1", Title: "external_directory", Resources: []string{f.b1 + "/*"}, SaveResources: []string{f.b1 + "/*"}, Decisions: []string{"always", "reject"}}}
	scoped.readScope(t.Context(), &requests[0], obj{})
	f.s.classifyAttention(t.Context(), scoped, requests, nil)
	if requests[0].Boundary != "project" || !slices.Equal(requests[0].Decisions, []string{"reject"}) {
		t.Fatalf("without a one-time permission: %q %v", requests[0].Boundary, requests[0].Decisions)
	}
}

// A grant sorts at its own folder's depth, after the rules of that depth, so
// an ask for a Project registered inside the granted folder later comes after
// it and decides. The ledger then shows the grant as void.
func TestAGrantDoesNotOpenAProjectRegisteredInsideItLater(t *testing.T) {
	f := newScopeFixture(t)
	pattern := f.grantB()
	inner := filepath.Join(f.b1, "vendor", "c")
	if err := os.MkdirAll(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	f.s.mu.Lock()
	f.s.projects["c"] = Project{ID: "c", Name: "C", Directory: inner, Workspaces: []Workspace{{ID: "c1", Directory: inner}}}
	f.s.projectsChanged()
	registry := f.s.scopeRegistryLocked()
	f.s.mu.Unlock()
	f.recheckAll()
	if got := f.effectIn("ses_1", inner); got != "ask" {
		t.Fatalf("a read in C, registered inside B's granted folder: %s", got)
	}
	// Even were the grant still applied, C's ask comes after it.
	block := scopeRules(registry, "a", scopeAccess{grants: []scopeGrant{{"external_directory", pattern}}})
	if got := nativeEffect(slices.Concat(allowAll, block), "external_directory", inner+"/*"); got != "ask" {
		t.Fatalf("with the grant in the block, C: %s\n%v", got, block)
	}
	if got := nativeEffect(slices.Concat(allowAll, block), "external_directory", f.b1+"/src/*"); got != "allow" {
		t.Fatalf("with the grant in the block, B: %s", got)
	}
	grants := f.listedGrants(f.row.Key)
	if len(grants) != 1 || str(grants[0]["invalid"]) == "" {
		t.Fatalf("the ledger after C was registered: %v", grants)
	}
}

func TestAGrantStopsApplyingWhenItsProjectIsUnregistered(t *testing.T) {
	f := newScopeFixture(t)
	pattern := f.grantB()
	f.s.mu.Lock()
	delete(f.s.projects, "b")
	f.s.projectsChanged()
	f.s.mu.Unlock()
	f.recheckAll()
	if got := f.s.projectScope.applied(f.row.Key); len(got) != 0 {
		t.Fatalf("applied grants after B left: %v", got)
	}
	for _, rule := range scopeViewOf(rows(f.native.session("ses_1")["permissions"])) {
		if rule.Resource == pattern && rule.Effect == "allow" {
			t.Fatalf("the session still holds the grant: %v", rule)
		}
	}
	if grants := f.listedGrants(f.row.Key); len(grants) != 1 || str(grants[0]["invalid"]) == "" {
		t.Fatalf("the ledger after B left: %v", grants)
	}
}

func TestAGrantThatNoLongerHoldsIsVoidWhenTheLedgerIsRead(t *testing.T) {
	f := newScopeFixture(t)
	held := boundaryGrant{ID: "bg_held", Session: f.row.Key, Origin: f.row.Key, Project: "a", Workspace: "w1", Target: "b", Action: "external_directory", Pattern: f.b1 + "/*", Created: 1}
	// Given for a Project that no longer owns the folder.
	moved := boundaryGrant{ID: "bg_moved", Session: f.row.Key, Origin: f.row.Key, Project: "a", Workspace: "w1", Target: "gone", Action: "external_directory", Pattern: f.b1 + "/src/*", Created: 2}
	if err := f.s.storeBoundaryGrants(context.Background(), []boundaryGrant{held, moved}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.loadBoundaryGrants(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.s.projectScope.applied(f.row.Key); !slices.Equal(got, []scopeGrant{held.grant()}) {
		t.Fatalf("applied after the ledger was read: %v", got)
	}
	grants := f.listedGrants(f.row.Key)
	if len(grants) != 2 || str(grants[0]["invalid"]) != "" || str(grants[1]["invalid"]) == "" {
		t.Fatalf("the ledger: %v", grants)
	}
}

// The registry can change between the check of a new grant and the moment
// it is applied: a Project registered inside the granted folder, or the
// granted Project unregistered. The grant is decided again under the lock
// that applies it, and refused.
func TestARegistryChangeWhileAGrantIsMadeIsNotMissed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(f *scopeFixture)
	}{
		{"a Project registered inside the granted folder", func(f *scopeFixture) {
			inner := filepath.Join(f.b1, "vendor", "c")
			if err := os.MkdirAll(inner, 0o700); err != nil {
				t.Fatal(err)
			}
			f.s.mu.Lock()
			f.s.projects["c"] = Project{ID: "c", Name: "C", Directory: inner, Workspaces: []Workspace{{ID: "c1", Directory: inner}}}
			f.s.projectsChanged()
			f.s.mu.Unlock()
		}},
		{"the granted Project unregistered", func(f *scopeFixture) {
			f.s.mu.Lock()
			delete(f.s.projects, "b")
			f.s.projectsChanged()
			f.s.mu.Unlock()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newScopeFixture(t)
			pattern := f.b1 + "/*"
			entry := f.ask("per_1", "ses_1", "external_directory", []string{pattern}, []string{pattern})
			boundaryGrantStored = func() { tc.change(f) }
			t.Cleanup(func() { boundaryGrantStored = nil })
			w := f.answer(entry, "session")
			boundaryGrantStored = nil
			if got := f.s.projectScope.applied(f.row.Key); len(got) != 0 {
				t.Fatalf("applied after the change: %v (answer %d %s)", got, w.Code, w.Body)
			}
			if w.Code == http.StatusNoContent || len(f.replies()) != 0 {
				t.Fatalf("the request was answered: %d, replies %v", w.Code, f.replies())
			}
			for _, rule := range scopeViewOf(rows(f.native.session("ses_1")["permissions"])) {
				if rule.Resource == pattern && rule.Effect == "allow" {
					t.Fatalf("the session holds the grant: %v", rule)
				}
			}
			if ledger := f.ledger(); len(ledger) != 0 {
				t.Fatalf("the ledger keeps it: %v", ledger)
			}
		})
	}
}

// A request for a folder (external_directory) is granted as a folder, never
// as shell commands, whatever its pattern to save looks like. A pattern that
// does not start with an absolute folder ("*<folder>*", the resource of the
// shell rule for B, or "*") or that runs past the folder ("<folder>*", which
// would also reach a sibling) names no folder a grant could be checked
// against: "이 세션에서 허용" is not offered, is refused when asked anyway,
// and B stays closed to tools and to commands.
func TestARequestForAFolderNeverBecomesAGrantOfShellCommands(t *testing.T) {
	for _, tc := range []struct {
		name string
		save func(b string) string
	}{
		{"the shell rule's resource", func(b string) string { return "*" + b + "*" }},
		{"a folder after a wildcard", func(b string) string { return "*" + b + "/*" }},
		{"every folder", func(string) string { return "*" }},
		{"a folder under the home", func(b string) string { return "~/" + filepath.Base(b) + "/*" }},
		{"a pattern past the folder", func(b string) string { return b + "*" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newScopeFixture(t)
			secret := f.b1 + "/secret.txt"
			entry := f.ask("per_save", "ses_1", "external_directory", []string{secret}, []string{tc.save(f.b1)})
			if entry.Boundary != "project" || entry.BoundaryProject != "B" || !slices.Equal(entry.Decisions, []string{"access", "once", "reject"}) {
				t.Fatalf("classified %q %q %v", entry.Boundary, entry.BoundaryProject, entry.Decisions)
			}
			if w := f.answer(entry, "session"); w.Code != http.StatusBadRequest {
				t.Fatalf("session: %d %s", w.Code, w.Body)
			}
			// Past the answers the request offers, the grant itself is refused.
			scoped := f.p.inWorkspace("a", Workspace{ID: "w1", Directory: f.w1})
			if err := f.s.grantBoundary(context.Background(), scoped, f.row.Key, entry.AttentionRequest); !errors.Is(err, errBoundaryGrant) {
				t.Fatalf("grant: %v", err)
			}
			if got := f.replies(); len(got) != 0 || len(f.ledger()) != 0 || len(f.s.projectScope.grantsOf(f.row.Key)) != 0 {
				t.Fatalf("answered %v, ledger %v, grants %v", got, f.ledger(), f.s.projectScope.grantsOf(f.row.Key))
			}
			rules := slices.Concat(allowAll, f.s.projectScopeRules(f.p, f.row))
			if got := nativeEffect(rules, "shell", "cat "+secret); got != "ask" {
				t.Fatalf("a command naming B: %s", got)
			}
			if got := nativeEffect(rules, "external_directory", secret); got != "ask" {
				t.Fatalf("a read in B: %s", got)
			}
		})
	}
	// Control: the folder's own pattern is offered and granted as a folder.
	f := newScopeFixture(t)
	entry := f.ask("per_folder", "ses_1", "external_directory", []string{f.b1 + "/secret.txt"}, []string{f.b1 + "/*"})
	if !slices.Equal(entry.Decisions, []string{"access", "once", "session", "reject"}) {
		t.Fatalf("the folder's own pattern: %v", entry.Decisions)
	}
}

// effects is what f's session decides now, under an operator config that
// allows everything, for a command naming a file in B and for a read of it.
func (f *scopeFixture) effects() (command, read string) {
	secret := f.b1 + "/secret.txt"
	rules := slices.Concat(allowAll, f.s.projectScopeRules(f.p, f.row))
	return nativeEffect(rules, "shell", "cat "+secret), nativeEffect(rules, "external_directory", secret)
}

// A grant of shell commands lets through the commands that name its folder
// and never opens the folder to a tool (external_directory), in the session
// and after the ledger is read again; a grant of a folder never lets those
// commands through. What a grant opens is the action stored with it: a row
// whose pattern has the other action's shape applies as neither.
func TestAGrantOfShellCommandsNeverOpensAFolder(t *testing.T) {
	f := newScopeFixture(t)
	entry := f.ask("per_shell", "ses_1", "shell", []string{"cat " + f.b1 + "/secret.txt"}, []string{"cat *"})
	if w := f.answer(entry, "session"); w.Code != http.StatusNoContent {
		t.Fatalf("session: %d %s", w.Code, w.Body)
	}
	// The block is the one without grants less the shell rule for B: no
	// rule is added, an allow for a folder least of all.
	f.s.mu.Lock()
	registry := f.s.scopeRegistryLocked()
	f.s.mu.Unlock()
	want := slices.DeleteFunc(scopeRules(registry, "a", scopeAccess{}), func(r scopeRule) bool { return r == scopeRule{"shell", shellGrantPattern(f.b1), "ask"} })
	granted := func(when string) {
		t.Helper()
		if got := f.s.projectScopeRules(f.p, f.row); !slices.Equal(got, want) {
			t.Fatalf("%s: the block\n got %v\nwant %v", when, got, want)
		}
		if command, read := f.effects(); command != "allow" || read != "ask" {
			t.Fatalf("%s: a command naming B %s, a read in B %s", when, command, read)
		}
	}
	granted("granted")
	if err := f.s.loadBoundaryGrants(context.Background()); err != nil {
		t.Fatal(err)
	}
	granted("after the ledger was read")

	g := newScopeFixture(t)
	g.grantB()
	if command, read := g.effects(); command != "ask" || read != "allow" {
		t.Fatalf("B's folder granted: a command naming B %s, a read in B %s", command, read)
	}

	h := newScopeFixture(t)
	row := boundaryGrant{Session: h.row.Key, Origin: h.row.Key, Project: "a", Workspace: "w1", Target: "b"}
	odd := []boundaryGrant{row, row, row}
	odd[0].ID, odd[0].Action, odd[0].Pattern, odd[0].Created = "bg_1", "shell", h.b1+"/*", 1
	odd[1].ID, odd[1].Action, odd[1].Pattern, odd[1].Created = "bg_2", "external_directory", "*"+h.b1+"*", 2
	odd[2].ID, odd[2].Action, odd[2].Pattern, odd[2].Created = "bg_3", "", h.b1+"/*", 3
	if err := h.s.storeBoundaryGrants(context.Background(), odd); err != nil {
		t.Fatal(err)
	}
	if err := h.s.loadBoundaryGrants(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := h.s.projectScope.applied(h.row.Key); len(got) != 0 {
		t.Fatalf("applied: %v", got)
	}
	if command, read := h.effects(); command != "ask" || read != "ask" {
		t.Fatalf("rows of the other shape: a command naming B %s, a read in B %s", command, read)
	}
	listed := h.listedGrants(h.row.Key)
	if len(listed) != 3 || slices.ContainsFunc(listed, func(g map[string]any) bool { return str(g["invalid"]) == "" }) {
		t.Fatalf("the ledger: %v", listed)
	}
}

// A grant names a folder only in the shape of its action: an
// external_directory pattern that starts with an absolute folder, a shell
// pattern of one absolute folder between stars. (A pattern of neither shape
// would also find no Project owning the root literalDirectory falls back
// to; this holds without that.)
func TestAGrantNamesAFolderOnlyInTheShapeOfItsAction(t *testing.T) {
	for _, tc := range []struct {
		grant  scopeGrant
		folder string
		named  bool
	}{
		{scopeGrant{"external_directory", "/srv/b/*"}, "/srv/b", true},
		{scopeGrant{"external_directory", "*"}, "", false},
		{scopeGrant{"external_directory", "*/srv/b*"}, "", false},
		{scopeGrant{"external_directory", "~/b/*"}, "", false},
		{scopeGrant{"external_directory", "b/*"}, "", false},
		{scopeGrant{"external_directory", ""}, "", false},
		{scopeGrant{"shell", "*/srv/b*"}, "/srv/b", true},
		{scopeGrant{"shell", "/srv/b/*"}, "", false},
		{scopeGrant{"shell", "*/srv/*/b*"}, "", false},
		{scopeGrant{"shell", "*/srv/b/../c*"}, "", false},
		{scopeGrant{"shell", "*b*"}, "", false},
		{scopeGrant{"", "/srv/b/*"}, "", false},
		{scopeGrant{"read", "/srv/b/*"}, "", false},
	} {
		if folder, named := tc.grant.folder(); folder != tc.folder || named != tc.named {
			t.Errorf("%+v: %q %v, want %q %v", tc.grant, folder, named, tc.folder, tc.named)
		}
	}
}
