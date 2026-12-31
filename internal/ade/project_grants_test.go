package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ez-code/internal/shellpaths"
)

func newHookFixture(t *testing.T) *scopeFixture {
	t.Helper()
	f := newScopeFixture(t)
	for _, pr := range f.s.projects {
		if _, err := f.s.registry.db.Exec("INSERT INTO projects(id,name,directory,repository) VALUES(?,?,?,'')", pr.ID, pr.Name, pr.Directory); err != nil {
			t.Fatal(err)
		}
		for _, ws := range pr.Workspaces {
			if _, err := f.s.registry.db.Exec("INSERT INTO workspaces(id,project,directory,git_common) VALUES(?,?,?,'')", ws.ID, pr.ID, ws.Directory); err != nil {
				t.Fatal(err)
			}
		}
	}
	f.p.scopeHook = &workspaceHooks{}
	f.native.scopePlugin = filepath.Join(f.p.Profile, boundaryPluginDir)
	p := f.p.inWorkspace("a", f.s.projects["a"].Workspaces[0])
	if err := f.s.ensureProjectScope(t.Context(), p, f.row, nil); err != nil || !p.hasScopeHook() {
		t.Fatalf("hook unavailable: %v", err)
	}
	return f
}

func (f *scopeFixture) askHook(id, action string, resources ...string) inboxEntry {
	f.t.Helper()
	f.raise(obj{"id": id, "sessionID": f.row.Native, "action": action, "resources": resources, "save": []string{"*"}, "message": scopeAsked})
	p := f.p.inWorkspace("a", f.s.projects["a"].Workspaces[0])
	requests, err := p.attentionRequests(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	f.s.syncAttention(p, requests, true, nil)
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	return *f.s.inbox[attentionKey{f.row.Key, "permission", id}]
}

func (f *scopeFixture) answerProject(item inboxEntry, files, shell bool) *httptest.ResponseRecorder {
	return f.post("/api/sessions/"+item.Session+"/attention/permission/"+item.ID, obj{
		"action": "project", "epoch": item.Epoch, "version": item.Version, "grantFiles": files, "grantShell": shell,
	})
}

func (f *scopeFixture) projectGrants() []projectGrant {
	f.t.Helper()
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/projects/a/boundary/grants", nil))
	var list struct{ Grants []projectGrant }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil {
		f.t.Fatal(w.Code, w.Body.String())
	}
	return list.Grants
}

func TestProjectConsentRequiresAConfirmedCardAndIsDirectional(t *testing.T) {
	f := newHookFixture(t)
	item := f.askHook("per_1", "shell", "cat "+f.b1+"/note")
	if !slices.Equal(item.Decisions, []string{"access", "once", "session", "project", "reject"}) || item.BoundaryTarget == nil || item.BoundaryTarget.Workspace != "b1" {
		t.Fatalf("wrong options %+v", item)
	}
	if w := f.answerProject(item, true, false); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := f.answer(item, "always"); w.Code != 400 {
		t.Fatal("Native always must not be offered")
	}
	if len(f.projectGrants()) != 0 || len(f.replies()) != 0 {
		t.Fatal("invalid request granted access")
	}
	if w := f.answerProject(item, false, true); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if got := f.replies(); !slices.Equal(got, []string{"per_1 once"}) {
		t.Fatalf("Native replies %v", got)
	}
	if len(f.ledger()) != 0 {
		t.Fatal("a project grant leaked into the session ledger")
	}
	if f.answerProject(item, true, true).Code != 409 {
		t.Fatal("reused an old card")
	}
	mustAsk := func(row Session, action, resource string) bool {
		return f.s.boundaryRequired(t.Context(), asker{row, row.Key}, action, resolveScopePaths(shellpaths.Place{Dir: f.w1}, action, []string{resource}), nil)
	}
	other := f.row
	other.Key = "one~other"
	if mustAsk(other, "shell", "cat "+f.b1+"/note") || !mustAsk(other, "external_directory", f.b1+"/*") {
		t.Fatal("scope of shell-only grant")
	}
	for _, change := range []func(*Session){
		func(row *Session) { row.Provider = "other" },
		func(row *Session) { row.StorageScope = "new-store" },
		func(row *Session) { row.Project = "third" },
		func(row *Session) { row.ReadOnlyReview = true },
	} {
		row := other
		change(&row)
		if !mustAsk(row, "shell", "cat "+f.b1+"/note") {
			t.Fatal("grant crossed owners")
		}
	}
	next := f.askHook("per_2", "external_directory", f.b1+"/*")
	if w := f.answerProject(next, true, false); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	grants := f.projectGrants()
	if len(grants) != 1 || !grants[0].Shell || !grants[0].Files || grants[0].Directory != f.b1 {
		t.Fatalf("expected one merged grant: %+v", grants)
	}
	if mustAsk(other, "external_directory", f.b1+"/*") {
		t.Fatal("files not remembered")
	}
	third := filepath.Join(f.b1, "vendor")
	newTree := scopeDirectory(t)
	pr := f.s.projects["b"]
	pr.Workspaces = append(pr.Workspaces, Workspace{ID: "b2", Directory: newTree})
	f.s.projects["b"] = pr
	f.s.projects["c"] = Project{ID: "c", Workspaces: []Workspace{{ID: "c1", Directory: third}}}
	f.s.projectsChanged()
	for _, target := range []string{third, newTree} {
		if !mustAsk(other, "shell", "cat "+f.b1+"/one "+target+"/two") || !mustAsk(other, "edit", target+"/go.mod") {
			t.Fatal("unapproved target was included", target)
		}
	}
	if !mustAsk(Session{Project: "b", Provider: "one"}, "shell", "cat "+f.w1+"/file") {
		t.Fatal("reverse grant")
	}
	for _, proj := range []string{"b", "a"} {
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/projects/"+proj+"/boundary/grants/"+grants[0].ID, nil))
		if proj == "b" && w.Code != 404 || proj == "a" && w.Code != 204 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if len(f.projectGrants()) != 0 || !mustAsk(other, "shell", "cat "+f.b1+"/note") {
		t.Fatal("revocation did not take effect")
	}
}

func TestHookSessionGrantKeepsItsFolderWhenAnotherProjectIsAdded(t *testing.T) {
	f := newHookFixture(t)
	dir := filepath.Join(f.b1, "module")
	item := f.askHook("per_1", "external_directory", dir+"/*")
	if w := f.answer(item, "session"); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	st := f.s.projectScope
	mustAsk := func(path string) bool {
		return f.s.boundaryRequired(t.Context(), asker{f.row, f.row.Key}, "read", scopePaths{paths: []string{path}}, nil)
	}
	third := filepath.Join(dir, "nested")
	f.s.projects["c"] = Project{ID: "c", Workspaces: []Workspace{{ID: "c1", Directory: third}}}
	f.s.projectsChanged()
	if mustAsk(dir+"/visible") || !mustAsk(f.b1+"/sibling") || !mustAsk(third+"/other") {
		t.Fatal("a nested registration changed the consent or opened a different folder")
	}
	if !slices.Equal(f.s.projectScopeRules(f.p, f.row), scopeRules(f.s.scopeRegistryLocked(), "a", scopeAccess{})) {
		t.Fatal("session consent broadened into a Native wildcard after falling back")
	}
	if err := f.s.loadBoundaryGrants(t.Context()); err != nil || len(st.applied(f.row.Key)) != 1 || mustAsk(dir+"/visible") {
		t.Fatalf("loading the session grant: %v", err)
	}
	if len(f.projectGrants()) != 0 {
		t.Fatal("session consent became persistent project consent")
	}
}

func TestProjectConsentChecksAnUnmarkedSessionBeforeReply(t *testing.T) {
	f := newHookFixture(t)
	item := f.askHook("per_1", "read", f.b1+"/notes")
	info := f.native.session(f.row.Native)
	delete(info, "metadata")
	f.native.put(f.row.Native, info)
	if w := f.answerProject(item, true, false); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if len(f.projectGrants()) != 1 || !readScopeSession(f.native.session(f.row.Native)).holds(markerOf(nil)) {
		t.Fatal("consent was not paired with verified rules")
	}
}

func TestProjectConsentIsNeverInferred(t *testing.T) {
	f := newHookFixture(t)
	third := scopeDirectory(t)
	f.s.projects["c"] = Project{ID: "c", Workspaces: []Workspace{{ID: "c1", Directory: third}}}
	f.s.projectsChanged()
	// A page from before v0.15.0 is offered no consent for these, and one for
	// all Workspaces of a Project it does not know.
	for _, tt := range []struct {
		item      inboxEntry
		decisions []string
	}{
		{f.askHook("per_1", "shell", "cat "+f.b1+"/note", "cat "+third+"/note"), []string{"access", "once", "reject"}},
		{f.askHook("per_2", "external_directory", "*"), []string{"once", "reject"}},
		{f.askHook("per_3", "shell", "cat "+f.b1+"/$unknown"), []string{"access", "once", "reject"}},
		{f.ask("per_native", f.row.Native, "shell", []string{"cat " + f.b1 + "/note"}, []string{"cat *"}), []string{"access", "once", "reject"}},
	} {
		if !slices.Equal(tt.item.Decisions, tt.decisions) || tt.item.BoundaryTarget != nil || f.answerProject(tt.item, true, true).Code != 400 {
			t.Fatalf("grantable %+v", tt.item)
		}
	}
	if len(f.projectGrants()) != 0 {
		t.Fatal("a grant was created")
	}
}

func TestProjectConsentDoesNotSurviveWorkspaceRemovalOrStaleRequests(t *testing.T) {
	for _, kind := range []string{"source", "destination", "workspace", "link changed", "plugin changed"} {
		t.Run(kind, func(t *testing.T) {
			f := newHookFixture(t)
			link := filepath.Join(f.w1, "alias")
			if err := os.Symlink(f.b1, link); err != nil {
				t.Fatal(err)
			}
			item := f.askHook("per_1", "shell", "cat "+link+"/note")
			switch kind {
			case "link changed":
				if err := os.Remove(link); err != nil {
					t.Fatal(err)
				}
				if w := f.answerProject(item, true, true); w.Code != 409 {
					t.Fatalf("stale target: %d", w.Code)
				}
			case "plugin changed":
				f.native.mu.Lock()
				f.native.scopePlugin = filepath.Join(f.b1, "foreign")
				f.native.mu.Unlock()
				if w := f.answerProject(item, true, true); w.Code != 409 {
					t.Fatalf("unknown plugin: %d", w.Code)
				}
			default:
				if w := f.answerProject(item, true, true); w.Code != 204 {
					t.Fatal(w.Code, w.Body.String())
				}
				if kind == "workspace" {
					if _, err := f.s.registry.db.Exec("INSERT INTO workspaces(id,project,directory,git_common) VALUES('b2','b',?,'')", scopeDirectory(t)); err != nil {
						t.Fatal(err)
					}
					if _, err := f.s.registry.detachWorkspace("b", "b1"); err != nil {
						t.Fatal(err)
					}
				} else {
					id := "b"
					if kind == "source" {
						id = "a"
					}
					if err := f.s.registry.unlink(id); err != nil {
						t.Fatal(err)
					}
				}
			}
			var n int
			if err := f.s.registry.db.QueryRow("SELECT COUNT(*) FROM project_boundary_grants").Scan(&n); err != nil || n != 0 {
				t.Fatalf("grants=%d err=%v", n, err)
			}
		})
	}
}

func TestScopeHookAvailabilityIsLocalAndKeepsNativeRules(t *testing.T) {
	f := newHookFixture(t)
	p := f.p.inWorkspace("a", f.s.projects["a"].Workspaces[0])
	other := f.p.inWorkspace("a", f.s.projects["a"].Workspaces[1])
	if !p.hasScopeHook() || other.hasScopeHook() {
		t.Fatal("reused the status of another workspace")
	}
	// A local plugin with a different path cannot replace the compatibility rules.
	f.native.mu.Lock()
	f.native.scopePlugin = "/other/location"
	f.native.mu.Unlock()
	if err := f.s.ensureProjectScope(t.Context(), p, f.row, nil); err != nil {
		t.Fatal(err)
	}
	fallback := readScopeSession(f.native.session(f.row.Native))
	if p.hasScopeHook() || !fallback.holds(markerOf(f.s.projectScopeRules(f.p, f.row))) {
		t.Fatal("lost fallback")
	}

	f.native.mu.Lock()
	f.native.scopePlugin = filepath.Join(f.p.Profile, boundaryPluginDir)
	// The initial list can stay empty for multiple polls on a cold start.
	f.native.emptyPluginLists = 6
	f.native.mu.Unlock()
	if err := f.s.ensureProjectScope(t.Context(), p, f.row, nil); err != nil {
		t.Fatal(err)
	}
	active := readScopeSession(f.native.session(f.row.Native))
	if !p.hasScopeHook() || !active.holds(markerOf(nil)) || !slices.Equal(active.view, []scopeRule{{"bash", "rm *", "deny"}}) {
		t.Fatalf("unexpected Native rules after hook activation: %v", active.view)
	}
	if !slices.Contains(daemonFeatures, "project-scope-v2") {
		t.Fatal("missing project grant feature")
	}
}

func TestBoundaryOnlyBundleDoesNotInstallTools(t *testing.T) {
	profile := t.TempDir()
	env, err := prepareNativeSurfaceTool(Config{Profile: profile, Protocol: "v2", PluginPolicy: "disabled", BoundaryPlugin: true}, "/tmp/private.sock", "abcdefghijklmnopqrstuvwxyz0123456789")
	if err != nil {
		t.Fatal(err)
	}
	var overlay struct {
		Plugins     []string
		Permissions []any
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(env[0], "OPENCODE_CONFIG_CONTENT=")), &overlay); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(overlay.Plugins, []string{filepath.Join(profile, boundaryPluginDir)}) || len(overlay.Permissions) > 0 {
		t.Fatal("exposed additional tools")
	}
	if _, err := os.Stat(filepath.Join(profile, "config/ez-code-surface-kit")); !os.IsNotExist(err) {
		t.Fatal("installed the tool bundle")
	}
}
