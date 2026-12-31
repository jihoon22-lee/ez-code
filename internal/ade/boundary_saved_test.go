package ade

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func (f *scopeFixture) projectScope() (string, string) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	caps := f.s.providerCapabilities(f.p)
	return caps.ProjectScope, caps.Reasons["projectScope"]
}

func (f *scopeFixture) saveGrants(grants ...obj) {
	f.native.mu.Lock()
	f.native.saved = append(f.native.saved, grants...)
	f.native.mu.Unlock()
}

func (f *scopeFixture) deletedGrants() []string {
	f.native.mu.Lock()
	defer f.native.mu.Unlock()
	return slices.Clone(f.native.deleted)
}

func (f *scopeFixture) listedSaved() (open, removed []savedGrant) {
	f.t.Helper()
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/boundary/saved", nil))
	var listed struct{ Open, Removed []savedGrant }
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		f.t.Fatalf("saved: %d %s", w.Code, w.Body)
	}
	return listed.Open, listed.Removed
}

func newSavedFixture(t *testing.T, management string) *scopeFixture {
	f := newScopeFixture(t)
	f.p.Management = management
	f.s.savedGrantRoutes(f.mux)
	f.saveGrants(
		obj{"id": "psv_b", "projectID": "p", "action": "external_directory", "resource": f.b1 + "/*"},
		obj{"id": "psv_all", "projectID": "p", "action": "external_directory", "resource": "*"},
		// Neither opens another Project.
		obj{"id": "psv_tmp", "projectID": "p", "action": "external_directory", "resource": "/var/empty-unregistered/*"},
		obj{"id": "psv_shell", "projectID": "p", "action": "bash", "resource": "*"},
	)
	return f
}

func TestASavedGrantThatOpensAnotherProjectIsRemovedFromAManagedProvider(t *testing.T) {
	f := newSavedFixture(t, "managed")
	if err := f.s.readSavedGrants(context.Background(), f.p); err != nil {
		t.Fatal(err)
	}
	if got := f.deletedGrants(); !slices.Equal(got, []string{"psv_b", "psv_all"}) {
		t.Fatalf("removed %v", got)
	}
	open, removed := f.listedSaved()
	if len(open) != 0 || len(removed) != 2 || removed[0].Resource != f.b1+"/*" || !slices.Contains(removed[0].Opens, "B") || removed[0].Project != "a" {
		t.Fatalf("open %+v, removed %+v", open, removed)
	}
	if got, _ := f.projectScope(); got != "applied" {
		t.Fatalf("after the removal: %s", got)
	}
	// Found again by a read beside this one, it is listed once.
	f.saveGrants(obj{"id": "psv_b", "projectID": "p", "action": "external_directory", "resource": f.b1 + "/*"})
	if err := f.s.readSavedGrants(context.Background(), f.p); err != nil {
		t.Fatal(err)
	}
	if _, removed := f.listedSaved(); len(removed) != 2 {
		t.Fatalf("removed %+v", removed)
	}
	diag := f.s.diag.recent(diagEventLimit)
	noted := 0
	for _, e := range diag {
		if e.Code == "boundary.saved.removed" {
			noted++
			// Paths stay out of diagnostics events (diagnostics_events.go).
			if strings.Contains(e.Message, f.b1) || !strings.Contains(e.Message, "psv_") {
				t.Fatalf("event %+v", e)
			}
		}
	}
	if noted != 2 {
		t.Fatalf("the removals were not noted: %+v", diag)
	}
}

func TestTheGatewayNamesTheSavedGrantRoutesInItsLog(t *testing.T) {
	if !gatewayAreas["boundary"] {
		t.Fatal("/api/boundary is logged as an unnamed area")
	}
}

func TestASavedGrantOnAnExternalProviderIsShownAndRevokedOnlyByTheUser(t *testing.T) {
	f := newSavedFixture(t, "external")
	if err := f.s.readSavedGrants(context.Background(), f.p); err != nil {
		t.Fatal(err)
	}
	if got := f.deletedGrants(); len(got) != 0 {
		t.Fatalf("the Daemon removed an operator's grants: %v", got)
	}
	if got, reason := f.projectScope(); got != "open" || reason == "" {
		t.Fatalf("with an open grant: %s %q", got, reason)
	}
	open, _ := f.listedSaved()
	if len(open) != 2 || open[0].ID != "psv_b" || open[1].ID != "psv_all" {
		t.Fatalf("listed %+v", open)
	}
	// Prompts are not refused for it.
	if w := f.prompt(obj{"text": "계속", "requestId": token()[:32]}); w.Code != http.StatusAccepted {
		t.Fatalf("prompt: %d %s", w.Code, w.Body)
	}
	for _, id := range []string{"psv_b", "psv_all"} {
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/boundary/saved/one/"+id, nil))
		if w.Code != http.StatusNoContent {
			t.Fatalf("revoke %s: %d %s", id, w.Code, w.Body)
		}
	}
	if got := f.deletedGrants(); !slices.Equal(got, []string{"psv_b", "psv_all"}) {
		t.Fatalf("revoked %v", got)
	}
	if got, _ := f.projectScope(); got != "applied" {
		t.Fatalf("after the revoke: %s", got)
	}
}

// A grant for a Project the user lets this one use opens nothing they did not
// allow. It is one again as soon as the consent is taken back.
func TestASavedGrantForAnAllowedProjectIsKeptAsLongAsTheConsent(t *testing.T) {
	f := newSavedFixture(t, "managed")
	f.inDatabase()
	f.allow("a", accessUse, "b")
	read := func() {
		t.Helper()
		if err := f.s.readSavedGrants(t.Context(), f.p); err != nil {
			t.Fatal(err)
		}
	}
	read()
	// The one for every folder opens A to B's sessions, which nobody allowed.
	if open, removed := f.listedSaved(); len(open) != 0 || len(removed) != 1 || removed[0].ID != "psv_all" || !slices.Equal(removed[0].Opens, []string{"A"}) {
		t.Fatalf("open %+v, removed %+v", open, removed)
	}
	if got, reason := f.projectScope(); got != "applied" {
		t.Fatalf("with the consent: %s %q", got, reason)
	}
	f.s.savedGrants.take()
	if w := f.request(http.MethodDelete, "/api/projects/a/access/use/b"); w.Code != http.StatusNoContent {
		t.Fatal(w.Code, w.Body)
	}
	if got := f.s.savedGrants.take(); !slices.Equal(got, []string{"one"}) {
		t.Fatalf("read again after the consent was taken back: %v", got)
	}
	read()
	if got := f.deletedGrants(); !slices.Equal(got, []string{"psv_all", "psv_b"}) {
		t.Fatalf("removed %v", got)
	}
}

func TestSavedGrantsAreReadAgainWhenTheBoundaryCanHaveChanged(t *testing.T) {
	f := newSavedFixture(t, "external")
	// A Project registered after the Provider started can be opened by an
	// old grant; another client's "always" can open one.
	f.s.mu.Lock()
	f.s.projectsChanged()
	f.s.mu.Unlock()
	if got := f.s.savedGrants.take(); !slices.Equal(got, []string{"one"}) {
		t.Fatalf("after a registry change: %v", got)
	}
	f.s.nativeEvent(context.Background(), f.p, obj{"type": "permission.replied", "data": obj{"sessionID": "ses_1", "requestID": "per_1", "reply": "always"}})
	if got := f.s.savedGrants.take(); !slices.Equal(got, []string{"one"}) {
		t.Fatalf("after an answered request: %v", got)
	}
	// Before a turn, a managed Provider with one still open is read again.
	g := newSavedFixture(t, "managed")
	g.native.mu.Lock()
	g.native.fails = false
	g.native.mu.Unlock()
	g.s.savedGrants.mu.Lock()
	g.s.savedGrants.live["one"] = []savedGrant{{ID: "psv_b"}}
	g.s.savedGrants.read["one"] = true
	g.s.savedGrants.mu.Unlock()
	if w := g.prompt(obj{"text": "계속", "requestId": token()[:32]}); w.Code != http.StatusAccepted {
		t.Fatalf("prompt: %d %s", w.Code, w.Body)
	}
	if got := g.s.savedGrants.take(); !slices.Equal(got, []string{"one"}) {
		t.Fatalf("before a turn: %v", got)
	}
}

func TestASavedGrantReadThatFailsLeavesTheBoundaryUnverified(t *testing.T) {
	f := newScopeFixture(t)
	f.p.Management = "external"
	if err := f.s.readSavedGrants(context.Background(), f.p); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.projectScope(); got != "applied" {
		t.Fatalf("with no saved grant: %s", got)
	}
	f.p.address = "http://127.0.0.1:1" // nothing listens
	if err := f.s.readSavedGrants(context.Background(), f.p); err == nil {
		t.Fatal("the read did not fail")
	}
	if got, reason := f.projectScope(); got != "unverified" || reason == "" {
		t.Fatalf("after a failed read: %s %q", got, reason)
	}
}
