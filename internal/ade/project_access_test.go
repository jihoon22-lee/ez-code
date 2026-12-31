package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func (f *scopeFixture) request(method, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w
}

func (f *scopeFixture) access(project string) (list projectAccessView) {
	f.t.Helper()
	w := f.request(http.MethodGet, "/api/projects/"+project+"/access")
	if err := json.Unmarshal(w.Body.Bytes(), &list); w.Code != http.StatusOK || err != nil {
		f.t.Fatal(w.Code, w.Body.String(), err)
	}
	return list
}

func (f *scopeFixture) allow(project, kind string, targets ...string) {
	f.t.Helper()
	if err := f.s.allowAccess(f.t.Context(), project, kind, targets...); err != nil {
		f.t.Fatalf("%s for %s in %v: %v", kind, project, targets, err)
	}
}

// inDatabase registers the Projects of the fixture in the database too, where
// a consent looks for them.
func (f *scopeFixture) inDatabase() {
	f.t.Helper()
	for _, pr := range f.s.projects {
		if _, err := f.s.registry.db.Exec("INSERT INTO projects(id,name,directory,repository) VALUES(?,?,?,'')", pr.ID, pr.Name, pr.Directory); err != nil {
			f.t.Fatal(err)
		}
		for _, ws := range pr.Workspaces {
			if _, err := f.s.registry.db.Exec("INSERT INTO workspaces(id,project,directory,git_common) VALUES(?,?,?,'')", ws.ID, pr.ID, ws.Directory); err != nil {
				f.t.Fatal(err)
			}
		}
	}
}

func TestAConsentGoesOneWayAndIsKept(t *testing.T) {
	f := newHookFixture(t)
	st := f.s.projectScope
	f.allow("a", accessSend, "b")
	if !st.allowed("a", "b", accessSend) || st.allowed("a", "b", accessUse) || len(st.usable("a")) != 0 {
		t.Fatal("attaching contents opened the folders")
	}
	f.allow("a", accessUse, "b")
	f.allow("a", accessUnknown, "")
	for again := range 2 {
		if !st.allowed("a", "b", accessUse) || !st.allowed("a", "b", accessSend) || !st.allowed("a", "", accessUnknown) || !st.usable("a")["b"] {
			t.Fatal("the consent is not in effect", again)
		}
		if st.allowed("b", "a", accessUse) || st.allowed("b", "a", accessSend) || st.allowed("b", "", accessUnknown) {
			t.Fatal("the consent holds in the other direction", again)
		}
		// One line for both kinds of use, and one to take back.
		list := f.access("a")
		if len(list.Access) != 1 || list.Access[0].Target != "b" || list.Access[0].Name != "B" || list.Access[0].Kind != accessUse || list.Access[0].Created == 0 || list.Unknown == 0 {
			t.Fatalf("listed %+v", list)
		}
		if other := f.access("b"); len(other.Access) != 0 || other.Unknown != 0 {
			t.Fatalf("the other Project lists %+v", other)
		}
		// Again, as the Daemon reads it when it starts.
		if err := f.s.loadProjectAccess(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	created := f.access("a").Access[0].Created
	f.allow("a", accessUse, "b")
	if f.access("a").Access[0].Created != created {
		t.Fatal("a consent given twice became a new one")
	}
	for _, wrong := range []struct {
		project, kind string
		targets       []string
	}{
		{"a", accessUse, nil}, {"a", accessUse, []string{"a"}}, {"a", accessUse, []string{""}}, {"a", accessUse, []string{"gone"}},
		{"a", accessUse, []string{"b", "gone"}}, {"gone", accessUse, []string{"b"}}, {"a", accessUnknown, []string{"b"}},
		{"a", accessUnknown, []string{"", ""}}, {"a", "always", []string{"b"}},
	} {
		if err := f.s.allowAccess(t.Context(), wrong.project, wrong.kind, wrong.targets...); err == nil {
			t.Fatalf("%+v was kept", wrong)
		}
	}
	if list := f.access("a"); len(list.Access) != 1 || st.allowed("a", "gone", accessUse) {
		t.Fatalf("a refused consent left something: %+v", list)
	}
}

func TestAConsentIsTakenBackFromTheNextAccessOn(t *testing.T) {
	f := newHookFixture(t)
	f.allow("a", accessUse, "b")
	f.allow("a", accessUnknown, "")
	for _, path := range []string{"/api/projects/b/access/use/a", "/api/projects/a/access/send/b", "/api/projects/a/access/unknown/b", "/api/projects/gone/access/use/b"} {
		if w := f.request(http.MethodDelete, path); w.Code != http.StatusNotFound {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	if list := f.access("a"); len(list.Access) != 1 || list.Unknown == 0 {
		t.Fatalf("another consent was taken back: %+v", list)
	}
	generation := f.s.projectScope.generation.Load()
	for _, path := range []string{"/api/projects/a/access/use/b", "/api/projects/a/access/unknown/-"} {
		if w := f.request(http.MethodDelete, path); w.Code != http.StatusNoContent {
			t.Fatal(path, w.Code, w.Body.String())
		}
		if w := f.request(http.MethodDelete, path); w.Code != http.StatusNotFound {
			t.Fatal("taken back twice", path, w.Code)
		}
	}
	st := f.s.projectScope
	if st.allowed("a", "b", accessUse) || st.allowed("a", "", accessUnknown) || st.generation.Load() == generation {
		t.Fatal("the consent still holds")
	}
	if err := f.s.loadProjectAccess(t.Context()); err != nil || st.allowed("a", "b", accessUse) {
		t.Fatal("the consent came back", err)
	}
}

func TestAChangedConsentReachesTheSessionsAndTheBrowser(t *testing.T) {
	f := newScopeFixture(t) // the basic check, whose rules are in the session
	f.inDatabase()
	f.p.refreshRequests = make(chan *Provider, 8)
	f.ask("per_1", f.row.Native, "external_directory", []string{f.b1 + "/*"}, nil)
	queued := func() bool {
		_, ok := f.s.projectScope.take(16)[f.row.Key]
		return ok
	}
	queued()
	f.s.mu.Lock()
	seen := f.s.revision
	f.s.mu.Unlock()
	for name, change := range map[string]func(){
		"given":      func() { f.allow("a", accessUse, "b") },
		"taken back": func() { f.request(http.MethodDelete, "/api/projects/a/access/use/b") },
	} {
		change()
		if !queued() {
			t.Fatal("the rules of the session are not checked again:", name)
		}
		select {
		case scope := <-f.p.refreshRequests:
			if scope.projectID != "a" || scope.workspaceID != "w1" {
				t.Fatalf("%s: looked again in %s %s", name, scope.projectID, scope.workspaceID)
			}
		default:
			t.Fatal("the waiting question is not looked at again:", name)
		}
		f.s.mu.Lock()
		now := f.s.revision
		f.s.mu.Unlock()
		if now == seen {
			t.Fatal("the browsers are not told:", name)
		}
		seen = now
	}
}

func TestAConsentEndsWithEitherProject(t *testing.T) {
	for _, gone := range []string{"a", "b"} {
		t.Run(gone, func(t *testing.T) {
			f := newHookFixture(t)
			f.allow("a", accessUse, "b")
			f.allow("a", accessUnknown, "")
			f.allow("b", accessSend, "a")
			var impact struct{ Grants int }
			w := httptest.NewRecorder()
			f.s.boundaryRemovalImpact(w, httptest.NewRequest(http.MethodGet, "/api/boundary/removal-impact?project="+gone, nil))
			if want := map[string]int{"a": 3, "b": 2}[gone]; json.Unmarshal(w.Body.Bytes(), &impact) != nil || impact.Grants != want {
				t.Fatalf("%d consents go with it, said %s", want, w.Body.String())
			}
			if err := f.s.registry.unlink(gone); err != nil {
				t.Fatal(err)
			}
			f.s.mu.Lock()
			delete(f.s.projects, gone)
			f.s.mu.Unlock()
			f.s.projectsChanged()
			st := f.s.projectScope
			check := func() {
				t.Helper()
				if st.allowed("a", "b", accessUse) || st.allowed("b", "a", accessSend) || st.allowed("a", "", accessUnknown) != (gone == "b") {
					t.Fatal("a consent outlived its Project")
				}
			}
			check()
			if err := f.s.loadProjectAccess(t.Context()); err != nil {
				t.Fatal(err)
			}
			check()
		})
	}
}

// A Daemon before v0.15.0 leaves the rows of the Projects it unregisters.
func TestConsentsOfProjectsAnEarlierReleaseRemovedAreForgotten(t *testing.T) {
	root := t.TempDir()
	registry, _, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if _, err := registry.db.Exec("INSERT INTO projects(id,name,directory,repository) VALUES(?,?,?,'')", id, id, filepath.Join(root, id)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := registry.db.Exec(`INSERT INTO project_access(project,target,kind,created) VALUES
		('a','b','use',1),('a','','unknown',1),('a','gone','use',1),('gone','b','send',1),('gone','','unknown',1)`); err != nil {
		t.Fatal(err)
	}
	if err := registry.db.Close(); err != nil {
		t.Fatal(err)
	}
	registry, _, err = openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	defer registry.db.Close()
	rows, err := registry.db.Query("SELECT project||' '||kind||' '||target FROM project_access ORDER BY 1")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var left []string
	for rows.Next() {
		var row string
		if err := rows.Scan(&row); err != nil {
			t.Fatal(err)
		}
		left = append(left, row)
	}
	if want := []string{"a unknown ", "a use b"}; !slices.Equal(left, want) {
		t.Fatalf("left %q, want %q", left, want)
	}
}

// The settings list what was allowed before v0.15.0 with the rest, and it is
// taken back where it always was.
func TestEarlierConsentsAreListedWithTheNewOnes(t *testing.T) {
	f := newHookFixture(t)
	if w := f.answer(f.askHook("per_1", "read", f.b1+"/one"), "session"); w.Code != http.StatusNoContent {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err := f.s.registry.db.Exec(`INSERT INTO project_boundary_grants(id,project,provider,storage,target,workspace,directory,files,shell,created)
		VALUES('pg_1','a','one','','b','b1',?,1,0,5)`, f.b1); err != nil {
		t.Fatal(err)
	}
	list := f.access("a")
	if len(list.Earlier.Sessions) != 1 || list.Earlier.Sessions[0].Session != f.row.Key || list.Earlier.Sessions[0].TargetName != "B" || list.Earlier.Sessions[0].OriginTitle != f.row.Title {
		t.Fatalf("sessions %+v", list.Earlier.Sessions)
	}
	if len(list.Earlier.Projects) != 1 || list.Earlier.Projects[0].ID != "pg_1" || len(list.Access) != 0 || len(list.Checks) != 1 {
		t.Fatalf("listed %+v", list)
	}
	if other := f.access("b"); len(other.Earlier.Sessions)+len(other.Earlier.Projects) != 0 {
		t.Fatalf("the other Project lists %+v", other.Earlier)
	}
	for _, path := range []string{"/api/sessions/" + f.row.Key + "/boundary/grants/" + list.Earlier.Sessions[0].ID, "/api/projects/a/boundary/grants/pg_1"} {
		if w := f.request(http.MethodDelete, path); w.Code != http.StatusNoContent {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	if list := f.access("a"); len(list.Earlier.Sessions)+len(list.Earlier.Projects) != 0 {
		t.Fatalf("still listed %+v", list.Earlier)
	}
	if w := f.request(http.MethodGet, "/api/projects/gone/access"); w.Code != http.StatusNotFound {
		t.Fatal(w.Code)
	}
}

// Only a browser of the user gives or takes back a consent, or turns the switch
// of a Project (project_auto.go). An agent reaches the Daemon through the tools
// of its Provider and through A2A, and neither has a way there.
func TestAnAgentCannotReachTheConsents(t *testing.T) {
	f := newHookFixture(t)
	broker := &surfaceBroker{state: f.s, native: make(chan struct{}, 4)}
	native := broker.nativeHandler(f.p, "secret")
	agents := http.NewServeMux()
	f.s.a2aRoutes(agents)
	for name, handler := range map[string]http.Handler{"tools": native, "a2a": agents} {
		for _, path := range []string{"/api/projects/a", "/api/projects/a/access", "/api/projects/a/auto", "/native/access", "/native/auto", "/a2a/projects/a", "/a2a/projects/a/access", "/a2a/a/access", "/a2a/a/auto"} {
			for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete} {
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(`{"auto":true}`)))
				if w.Code < 400 {
					t.Fatalf("%s: %s %s answered %d", name, method, path, w.Code)
				}
			}
		}
	}
}
