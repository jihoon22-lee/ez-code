package ade

import (
	"context"
	"encoding/json"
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
	block := scopeRules(registry, "a", []string{pattern})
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
	if got := f.s.projectScope.patterns(f.row.Key); len(got) != 0 {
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
	held := boundaryGrant{ID: "bg_held", Session: f.row.Key, Origin: f.row.Key, Project: "a", Workspace: "w1", Target: "b", Pattern: f.b1 + "/*", Created: 1}
	// Given for a Project that no longer owns the folder.
	moved := boundaryGrant{ID: "bg_moved", Session: f.row.Key, Origin: f.row.Key, Project: "a", Workspace: "w1", Target: "gone", Pattern: f.b1 + "/src/*", Created: 2}
	if err := f.s.storeBoundaryGrants(context.Background(), []boundaryGrant{held, moved}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.loadBoundaryGrants(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.s.projectScope.patterns(f.row.Key); !slices.Equal(got, []string{held.Pattern}) {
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
			if got := f.s.projectScope.patterns(f.row.Key); len(got) != 0 {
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
