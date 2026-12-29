package ade

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProjectSettingsMigrationFromVersionTwo(t *testing.T) {
	root := t.TempDir()
	first, second := filepath.Join(root, "a"), filepath.Join(root, "b")
	db, err := sql.Open("sqlite3", filepath.Join(root, "projects.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
CREATE TABLE projects (id TEXT PRIMARY KEY, name TEXT NOT NULL, directory TEXT UNIQUE NOT NULL, repository TEXT NOT NULL);
CREATE TABLE workspaces (id TEXT PRIMARY KEY, project TEXT NOT NULL, directory TEXT UNIQUE NOT NULL, git_common TEXT NOT NULL, previous_project TEXT NOT NULL DEFAULT '');
CREATE INDEX workspace_common ON workspaces(git_common);
INSERT INTO projects VALUES ('z-project','Same name',?,'owner/repo'),('a-project','Same name',?,'');
INSERT INTO workspaces VALUES ('existing-main','z-project',?,'common',''),('existing-linked','z-project',?,'common','old-alias'),('other-workspace','a-project',?,'','');
PRAGMA user_version=2;`, first, second, first, first+"-linked", second)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"migration", "restart"} {
		t.Run(phase, func(t *testing.T) {
			reg, projects, err := openProjects(root, root)
			if err != nil {
				t.Fatal(err)
			}
			defer reg.db.Close()
			if len(projects) != 2 || projects[0].ID != "z-project" || projects[0].Order != 0 || projects[1].ID != "a-project" || projects[1].Order != 1 {
				t.Fatalf("existing project order or IDs changed: %+v", projects)
			}
			main := projects[0]
			if main.Name != "Same name" || main.Repository != "owner/repo" || main.Favorite || main.DefaultProvider != "" || main.DefaultModel != "" || main.DefaultAgent != "" {
				t.Fatalf("unexpected default settings: %+v", main)
			}
			wantScope := []Workspace{
				{ID: "existing-main", Directory: first, Host: reg.host},
				{ID: "existing-linked", Directory: first + "-linked", Host: reg.host, PreviousProject: "old-alias"},
			}
			if !slices.Equal(main.Workspaces, wantScope) || projects[1].Workspaces[0].ID != "other-workspace" {
				t.Fatalf("existing workspace identities changed: %+v", projects)
			}
		})
	}
}

func TestProjectManagementPatchAndNewDirectory(t *testing.T) {
	root := t.TempDir()
	demo := lifecycleDirectory(t, filepath.Join(root, "demo"))
	reg, items, err := openProjects(root, demo)
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()
	state := newState()
	state.registry = reg
	state.projects["demo"] = items[0]
	running := &Provider{Config: Config{ID: "ready"}, catalog: new(atomic.Pointer[nativeCatalog])}
	running.catalog.Store(&nativeCatalog{models: []string{"test/available"}, agents: []string{"build"}})
	state.providers[running.ID] = running
	state.providers["stopped"] = &Provider{Config: Config{ID: "stopped"}}
	mux := http.NewServeMux()
	state.projectRoutes(mux, context.Background())
	call := func(method, path, body string, status int) Project {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		if rec.Code != status {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, rec.Code, status, rec.Body)
		}
		var project Project
		if status == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &project); err != nil {
				t.Fatal(err)
			}
		}
		return project
	}
	path := "/api/projects/demo"
	saved := call("PATCH", path, `{"name":"  Saved label ","favorite":true,"order":7,"defaultProvider":"ready","defaultModel":"test/available","defaultAgent":"build"}`, 200)
	if saved.Name != "Saved label" || !saved.Favorite || saved.Order != 7 ||
		saved.DefaultProvider != "ready" || saved.DefaultModel != "test/available" || saved.DefaultAgent != "build" ||
		!slices.Equal(saved.Workspaces, items[0].Workspaces) {
		t.Fatalf("patch result = %+v", saved)
	}
	for _, invalid := range []string{
		`{"name":"Should not apply","defaultModel":"test/unknown"}`,
		`{"name":"Should not apply","defaultAgent":"missing"}`,
		`{"favorite":false,"defaultProvider":"unconfigured"}`,
		`{"favorite":false,"defaultProvider":"stopped","defaultModel":"test/available"}`,
		`{"defaultProvider":"","defaultAgent":"build"}`,
		`{"name":" \t "}`, `{"name":"bad\u001btitle"}`, `{"order":-1}`, `{"order":2.5}`,
		`{"favorite":false,"defaultModel":null}`, `{"directory":"/tmp"}`, `null`,
	} {
		call("PATCH", path, invalid, 400)
	}
	unchanged, err := getProject(reg.db, "demo")
	if err != nil || unchanged.Name != saved.Name || unchanged.Favorite != saved.Favorite || unchanged.DefaultProvider != saved.DefaultProvider ||
		unchanged.DefaultModel != saved.DefaultModel || unchanged.DefaultAgent != saved.DefaultAgent {
		t.Fatalf("invalid partial patch applied: %+v %v", unchanged, err)
	}
	// Independent edits merge. A conflict rolls back the entire second edit.
	call("PATCH", path, `{"name":"First browser","expected":{"name":"Saved label"}}`, 200)
	both := call("PATCH", path, `{"favorite":false,"expected":{"favorite":true}}`, 200)
	if both.Name != "First browser" || both.Favorite {
		t.Fatal("independent changes lost")
	}
	call("PATCH", path, `{"name":"Second","favorite":true,"expected":{"name":"Saved label","favorite":false}}`, 409)
	call("PATCH", path, `{"defaultModel":"","expected":{"defaultProvider":"stopped","defaultModel":"test/available"}}`, 409)
	call("PATCH", path, `{"defaultProvider":"","expected":{"defaultProvider":"ready","defaultAgent":"other"}}`, 409)
	call("PATCH", path, `{"name":"Other","expected":{"name":null}}`, 400)
	restored := call("PATCH", path, `{"favorite":true,"expected":{"name":"First browser","favorite":false,"defaultAgent":"build","defaultModel":"test/available"}}`, 200)
	if restored.Name != both.Name {
		t.Fatal("conflict wrote a partial update")
	}
	running.catalog.Store(nil)
	offline := call("PATCH", path, `{"name":"Still editable"}`, 200)
	if offline.DefaultProvider != "ready" || offline.DefaultModel != "test/available" || offline.DefaultAgent != "build" {
		t.Fatalf("metadata patch lost unavailable defaults: %+v", offline)
	}
	stopped := call("PATCH", path, `{"defaultProvider":"stopped"}`, 200)
	if stopped.DefaultProvider != "stopped" || stopped.DefaultModel != "" || stopped.DefaultAgent != "" {
		t.Fatalf("provider change retained old choices: %+v", stopped)
	}
	call("PATCH", path, `{"defaultProvider":""}`, 200)

	newPath := filepath.Join(root, "새 작업")
	newBody := fmt.Sprintf(`{"directory":%q}`, newPath)
	created := call("POST", "/api/projects/new", newBody, 200)
	if created.ID == "" || created.Order != 8 || created.Directory != newPath || len(created.Workspaces) != 1 || created.Workspaces[0].Directory != newPath {
		t.Fatalf("new folder = %+v", created)
	}
	// The folder is the user's own, so it gets what their umask leaves.
	info, err := os.Stat(newPath)
	if err != nil || !info.IsDir() || info.Mode().Perm() != os.FileMode(0777&^currentUmask()) {
		t.Fatalf("new folder permissions = %v, error = %v", info, err)
	}
	call("POST", "/api/projects/new", newBody, 400)
	call("POST", "/api/projects/new", `{"directory":"relative"}`, 400)
	call("POST", "/api/projects/new", fmt.Sprintf(`{"directory":%q}`, filepath.Join(root, "missing-parent", "child")), 400)
	call("PATCH", "/api/projects/"+created.ID, `{"order":0}`, 200)
	if ordered := state.projectList(); len(ordered) != 2 || ordered[0].ID != "demo" || !ordered[0].Favorite {
		t.Fatalf("favorites were not pinned before numeric order: %+v", ordered)
	}
	call("PATCH", path, `{"favorite":false}`, 200)
	if ordered := state.projectList(); ordered[0].ID != created.ID {
		t.Fatalf("numeric order was not applied: %+v", ordered)
	}
}

func TestProjectWorkspaceAttachDetachPreservesFilesAndIdentity(t *testing.T) {
	root := t.TempDir()
	main := lifecycleDirectory(t, filepath.Join(root, "main"))
	reg, _, err := openProjects(root, lifecycleDirectory(t, filepath.Join(root, "demo")))
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()
	initial, err := reg.register("main", main, "owner/repo")
	if err != nil {
		t.Fatal(err)
	}
	// Registering a worktree should find the actual Git common directory even
	// when the primary folder was registered before Git initialization.
	lifecycleGit(t, "-C", main, "init", "-q")
	lifecycleGit(t, "-C", main, "-c", "user.name=Test", "-c", "user.email=test@localhost", "commit", "--allow-empty", "-qm", "initial")
	linked := filepath.Join(root, "linked")
	lifecycleGit(t, "-C", main, "worktree", "add", "-q", "--detach", linked)
	clone := filepath.Join(root, "clone")
	lifecycleGit(t, "clone", "-q", "--local", main, clone)
	plain := lifecycleDirectory(t, filepath.Join(root, "plain"))
	for _, dir := range []string{clone, plain} {
		if _, err := reg.attachWorkspace(initial.ID, dir, false); err == nil {
			t.Fatalf("independent directory attached: %s", dir)
		}
	}
	added, err := reg.attachWorkspace(initial.ID, linked, false)
	if err != nil || len(added.Workspaces) != 2 || added.Workspaces[0] != initial.Workspaces[0] {
		t.Fatalf("linked worktree = %+v, %v", added, err)
	}
	if workspaceGitBranchCached(linked) == "" {
		t.Error("the first list with the Workspace does not say what is checked out in it")
	}
	duplicate, err := reg.attachWorkspace(initial.ID, linked, false)
	if err != nil || !slices.Equal(added.Workspaces, duplicate.Workspaces) {
		t.Fatalf("repeating workspace attach = %+v, %v", duplicate, err)
	}
	oldID := initial.Workspaces[0].ID
	_, err = reg.db.Exec("INSERT INTO import_workspaces VALUES(?); INSERT INTO import_sessions VALUES(?,?,?)", oldID, oldID, "provider", "ses_example")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(main, "keep.txt")
	if err = os.WriteFile(file, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	after, err := reg.detachWorkspace(initial.ID, oldID)
	if err != nil || after.ID != initial.ID || after.Name != initial.Name || after.Repository != initial.Repository ||
		after.Directory != linked || !slices.Equal(after.Workspaces, added.Workspaces[1:]) {
		t.Fatalf("detached primary workspace = %+v, %v", after, err)
	}
	data, err := os.ReadFile(file)
	if err != nil || string(data) != "unchanged" || commonGitDirectory(main) == "" {
		t.Fatalf("detaching changed workspace files: %q, %v", data, err)
	}
	var remaining int
	if err = reg.db.QueryRow("SELECT (SELECT count(*) FROM import_workspaces)+(SELECT count(*) FROM import_sessions)").Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("detaching left import links: %d %v", remaining, err)
	}
	if _, err := reg.detachWorkspace(initial.ID, after.Workspaces[0].ID); err == nil {
		t.Fatal("detached the last workspace")
	}
}

// A detached Workspace takes its sessions' generated surfaces with it, as an
// unregistered Project does. No route reaches rows under a Workspace ID that
// is no longer registered: the same folder attached again gets a new ID.
func TestDetachingAWorkspaceRemovesItsGeneratedSurfaces(t *testing.T) {
	root := t.TempDir()
	main, linked := lifecycleWorktrees(t, root)
	reg, _, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()
	project, err := reg.register("main", main, "")
	if err != nil {
		t.Fatal(err)
	}
	if project, err = reg.attachWorkspace(project.ID, linked, false); err != nil || len(project.Workspaces) != 2 {
		t.Fatalf("attach = %+v, %v", project, err)
	}
	kept, detached := project.Workspaces[0], project.Workspaces[1]
	for i, owner := range [][2]string{{project.ID, kept.ID}, {project.ID, detached.ID}, {"other-project", detached.ID}} {
		if _, err := reg.db.Exec(`INSERT INTO generated_surfaces(id,project,workspace,provider,native,epoch,message,call_id,created,document)
VALUES(?,?,?,'provider','ses_owner','epoch','msg',?,0,'{}')`, fmt.Sprintf("surface-%d", i), owner[0], owner[1], fmt.Sprintf("call-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := reg.detachWorkspace(project.ID, detached.ID); err != nil {
		t.Fatal(err)
	}
	var left []string
	rows, err := reg.db.Query("SELECT id FROM generated_surfaces ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		left = append(left, id)
	}
	if want := []string{"surface-0", "surface-2"}; !slices.Equal(left, want) {
		t.Fatalf("generated surfaces after the detach = %q, want %q", left, want)
	}
}

// As unregistering a Project does: the plans of a detached Workspace's
// sessions are reached by no route once it is gone, since the folder
// attached again gets a new ID, so they go with it.
func TestDetachingAWorkspaceRemovesItsSessionPlans(t *testing.T) {
	root := t.TempDir()
	main, linked := lifecycleWorktrees(t, root)
	reg, _, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()
	project, err := reg.register("main", main, "")
	if err != nil {
		t.Fatal(err)
	}
	if project, err = reg.attachWorkspace(project.ID, linked, false); err != nil || len(project.Workspaces) != 2 {
		t.Fatalf("attach = %+v, %v", project, err)
	}
	kept, detached := project.Workspaces[0], project.Workspaces[1]
	for i, owner := range [][2]string{{project.ID, kept.ID}, {project.ID, detached.ID}, {"other-project", detached.ID}} {
		if _, err := reg.db.Exec("INSERT INTO session_plans(project,workspace,session,revision,items) VALUES(?,?,?,1,'[]')", owner[0], owner[1], fmt.Sprintf("ses-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := reg.detachWorkspace(project.ID, detached.ID); err != nil {
		t.Fatal(err)
	}
	var left []string
	rows, err := reg.db.Query("SELECT session FROM session_plans ORDER BY session")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var session string
		if err := rows.Scan(&session); err != nil {
			t.Fatal(err)
		}
		left = append(left, session)
	}
	if want := []string{"ses-0", "ses-2"}; !slices.Equal(left, want) {
		t.Fatalf("session plans after the detach = %q, want %q", left, want)
	}
}
