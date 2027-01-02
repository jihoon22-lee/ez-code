package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func answersOf(t *testing.T, mux *http.ServeMux, project string) (view savedAnswers) {
	t.Helper()
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/projects/"+project+"/saved-answers", nil))
	if err := json.Unmarshal(w.Body.Bytes(), &view); w.Code != http.StatusOK || err != nil {
		t.Fatal(w.Code, w.Body, err)
	}
	if view.Saved == nil || view.Removed == nil || view.Unread == nil {
		t.Fatalf("a list that is null: %s", w.Body)
	}
	return view
}

func named(list []savedAnswer) string {
	var out []string
	for _, a := range list {
		out = append(out, a.Provider+" "+a.ID+" "+a.Action+" "+a.Resource)
	}
	return strings.Join(out, ", ")
}

func TestEveryLastingAnswerOfAProjectIsListedOnce(t *testing.T) {
	f := newScopeFixture(t)
	f.s.savedAnswerRoutes(f.mux)
	f.saveGrants(
		obj{"id": "psv_test", "projectID": "p", "action": "bash", "resource": "go test *"},
		obj{"id": "psv_two", "projectID": "q", "action": "edit", "resource": "*", "at": f.w2},
		obj{"id": "psv_b", "projectID": "p", "action": "external_directory", "resource": f.b1 + "/*", "at": f.w1},
		obj{"id": "psv_other", "projectID": "r", "action": "bash", "resource": "rm *", "at": f.b1},
		obj{"projectID": "p", "action": "bash", "resource": "one without an ID"},
	)
	// Both folders of the Project are asked, and only they.
	view := answersOf(t, f.mux, "a")
	if got := named(view.Saved); got != "one psv_test bash go test *, one psv_b external_directory "+f.b1+"/*, one psv_two edit *" {
		t.Fatal(got)
	}
	// The one that reaches another Project says so; a command of any name does not.
	if b := view.Saved[1]; !slices.Equal(b.Opens, []string{"B"}) || len(view.Saved[0].Opens) != 0 || view.Saved[0].Opens == nil {
		t.Fatalf("opens: %+v", view.Saved)
	}
	if len(view.Unread) != 0 || len(view.Removed) != 0 {
		t.Fatalf("%+v", view)
	}
	if w := f.request(http.MethodGet, "/api/projects/nobody/saved-answers"); w.Code != http.StatusNotFound {
		t.Fatal(w.Code, w.Body)
	}
}

func TestALastingAnswerIsTakenBackWhereItWasFound(t *testing.T) {
	f := newScopeFixture(t)
	f.s.savedAnswerRoutes(f.mux)
	f.saveGrants(
		obj{"id": "psv_two", "projectID": "q", "action": "edit", "resource": "*", "at": f.w2},
		obj{"id": "psv_other", "projectID": "r", "action": "bash", "resource": "rm *", "at": f.b1},
	)
	path := "/api/projects/a/saved-answers/"
	// What another Project has is not this one's to take back.
	for id, status := range map[string]int{"one/psv_other": http.StatusNotFound, "one/psv_none": http.StatusNotFound, "none/psv_two": http.StatusBadRequest} {
		if w := f.request(http.MethodDelete, path+id); w.Code != status {
			t.Fatal(id, w.Code, w.Body)
		}
	}
	if got := f.deletedGrants(); len(got) != 0 {
		t.Fatalf("taken back: %v", got)
	}
	f.s.savedGrants.take()
	if w := f.request(http.MethodDelete, path+"one/psv_two"); w.Code != http.StatusNoContent {
		t.Fatal(w.Code, w.Body)
	}
	if got, at := f.deletedGrants(), f.native.deletedAt; !slices.Equal(got, []string{"psv_two"}) || !slices.Equal(at, []string{f.w2}) {
		t.Fatalf("taken back %v at %v", got, at)
	}
	// The other devices read again once the boundary's own list has been.
	if got := f.s.savedGrants.take(); !slices.Equal(got, []string{"one"}) {
		t.Fatalf("read again: %v", got)
	}
	if view := answersOf(t, f.mux, "a"); len(view.Saved) != 0 {
		t.Fatalf("still listed: %+v", view)
	}
}

func TestWhatTheDaemonTookAwayIsListedWithItsProject(t *testing.T) {
	f := newSavedFixture(t, "managed")
	f.s.savedAnswerRoutes(f.mux)
	if err := f.s.readSavedGrants(t.Context(), f.p); err != nil {
		t.Fatal(err)
	}
	view := answersOf(t, f.mux, "a")
	if len(view.Removed) != 2 || view.Removed[0].ID != "psv_b" || named(view.Saved) != "one psv_tmp external_directory /var/empty-unregistered/*, one psv_shell bash *" {
		t.Fatalf("%+v", view)
	}
	if view := answersOf(t, f.mux, "b"); len(view.Removed) != 0 {
		t.Fatalf("another Project's: %+v", view.Removed)
	}
}

// Nothing is said of a Provider that could not be asked, and the others are
// listed all the same.
func TestAProviderThatCannotBeAskedIsNamed(t *testing.T) {
	f := newScopeFixture(t)
	f.s.savedAnswerRoutes(f.mux)
	f.saveGrants(obj{"id": "psv_test", "projectID": "p", "action": "bash", "resource": "go test *"})
	// "off" is registered and does not run, whoever has its address now, "broken"
	// does not answer, and "acp" keeps no such answers.
	for id, lifecycle := range map[string]string{"off": "stopped", "broken": "running", "acp": "running"} {
		p := &Provider{Config: Config{ID: id, Protocol: "v2", Profile: f.p.Profile}, address: f.p.address, client: f.p.client}
		switch id {
		case "broken":
			p.address = "http://127.0.0.1:1"
		case "acp":
			p.Protocol = "acp"
		}
		f.s.providers[id] = p
		f.s.controls[id] = &providerControl{config: p.Config, lifecycle: lifecycle}
		f.s.health[id] = Health{Process: lifecycle == "running", API: lifecycle == "running", Stream: lifecycle == "running"}
	}
	view := answersOf(t, f.mux, "a")
	if named(view.Saved) != "one psv_test bash go test *" || !slices.Equal(view.Unread, []string{"broken", "off"}) {
		t.Fatalf("%+v", view)
	}
	if w := f.request(http.MethodDelete, "/api/projects/a/saved-answers/broken/psv_test"); w.Code != http.StatusBadGateway {
		t.Fatal(w.Code, w.Body)
	}
	if got := f.deletedGrants(); len(got) != 0 {
		t.Fatalf("taken back: %v", got)
	}
}

// Asking has OpenCode read what the repository brings along, so nobody is
// asked before the user has accepted that.
func TestLastingAnswersAreNotAskedForBeforeTheRepositoryIsTrusted(t *testing.T) {
	f := newTrustFixture(t)
	f.s.savedAnswerRoutes(f.mux)
	project := f.register(t, `{"directory":"`+t.TempDir()+`"}`)
	asked := func() (at []string) {
		f.native.mu.Lock()
		defer f.native.mu.Unlock()
		for _, seen := range f.native.seen {
			if strings.Contains(seen, "/api/permission/saved") {
				at = append(at, seen)
			}
		}
		f.native.seen = nil
		return at
	}
	asked()
	if view := answersOf(t, f.mux, project.ID); !slices.Equal(view.Unread, []string{"reads"}) {
		t.Fatalf("%+v", view)
	}
	// Only the one that reads no such files.
	if got := asked(); len(got) != 1 {
		t.Fatalf("asked %v", got)
	}
	if rec := f.do("PATCH", "/api/projects/"+project.ID, `{"configTrusted":true}`); rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body)
	}
	asked()
	if view := answersOf(t, f.mux, project.ID); len(view.Unread) != 0 {
		t.Fatalf("%+v", view)
	}
	if got := asked(); len(got) != 2 {
		t.Fatalf("asked %v", got)
	}
}
