package ade

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func lifecycleDirectory(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func lifecycleGit(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func lifecycleWorktrees(t *testing.T, root string) (string, string) {
	t.Helper()
	main := lifecycleDirectory(t, filepath.Join(root, "main repo"))
	linked := filepath.Join(root, "linked worktree")
	lifecycleGit(t, "-C", main, "init", "-q", "--separate-git-dir", filepath.Join(root, "git metadata"))
	lifecycleGit(t, "-C", main, "-c", "user.name=Test", "-c", "user.email=test@localhost", "commit", "--allow-empty", "-qm", "initial")
	lifecycleGit(t, "-C", main, "worktree", "add", "-q", "--detach", linked)
	return main, linked
}

func TestRegistryGroupsOnlyWorktreeRootsWithSharedGitMetadata(t *testing.T) {
	root := t.TempDir()
	main, linked := lifecycleWorktrees(t, root)
	alias := filepath.Join(root, "worktree alias")
	if err := os.Symlink(linked, alias); err != nil {
		t.Fatal(err)
	}
	clone := filepath.Join(root, "clone")
	lifecycleGit(t, "clone", "-q", "--local", main, clone)
	plain := lifecycleDirectory(t, filepath.Join(root, "plain"))
	inside := lifecycleDirectory(t, filepath.Join(main, "subdirectory"))
	reg, _, err := openProjects(root, lifecycleDirectory(t, filepath.Join(root, "demo")))
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()
	workspace := func(id, directory string) Workspace {
		return Workspace{ID: id, Directory: directory, Host: reg.host}
	}
	primary := Project{ID: "main", Order: 1, Name: filepath.Base(main), Directory: main, Repository: "owner/repo", Workspaces: []Workspace{workspace("ws-main", main)}}
	group := primary
	group.Workspaces = append([]Workspace{workspace("ws-main", main)}, workspace("ws-linked", linked))

	for _, item := range []struct {
		id, dir, repo string
		want          Project
	}{
		{"main", main, "owner/repo", primary},
		{"linked", alias, "", group},
		{"duplicate", linked, "", group},
		{"clone", clone, "owner/repo", Project{ID: "clone", Order: 2, Name: "clone", Directory: clone, Repository: "owner/repo", Workspaces: []Workspace{workspace("ws-clone", clone)}}},
		{"plain", plain, "", Project{ID: "plain", Order: 3, Name: "plain", Directory: plain, Workspaces: []Workspace{workspace("ws-plain", plain)}}},
	} {
		t.Run(item.id, func(t *testing.T) {
			got, err := reg.register(item.id, item.dir, item.repo)
			if err != nil || !reflect.DeepEqual(got, item.want) {
				t.Fatalf("registered %+v, want %+v: %v", got, item.want, err)
			}
		})
	}
	// A folder inside a registered worktree is neither grouped nor a Project of its own.
	var overlap *workspaceOverlapError
	if got, err := reg.register("subdirectory", inside, ""); !errors.As(err, &overlap) || overlap.Directory != main || got.ID != "" {
		t.Fatalf("subdirectory of a registered worktree = %+v, %v", got, err)
	}
}

func TestRegistryMigratesLegacyProjectsAndWorkspaceIDs(t *testing.T) {
	root := t.TempDir()
	main, linked := lifecycleWorktrees(t, root)
	demo := lifecycleDirectory(t, filepath.Join(root, "demo"))
	missing := filepath.Join(root, "temporarily unavailable")
	db, err := sql.Open("sqlite3", filepath.Join(root, "projects.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(`CREATE TABLE projects (id TEXT PRIMARY KEY, name TEXT NOT NULL, directory TEXT NOT NULL UNIQUE, repository TEXT NOT NULL);
INSERT INTO projects VALUES ('legacy','Saved display name',?,'owner/repo'),('linked','Legacy linked',?,''),('missing','Offline project',?,''),('demo','demo',?,'')`, main, linked, missing, demo)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	host, err := localHostID()
	if err != nil {
		t.Fatal(err)
	}
	// Projects from before the question about the repository's config are
	// trusted without it (applyProjectConfigTrust), as a trust that came
	// over (applyProjectConfigCarry).
	want := []Project{
		{ID: "missing", Name: "Offline project", Directory: missing, ConfigTrusted: true, ConfigTrustCarried: true, Workspaces: []Workspace{{ID: "ws-missing", Directory: missing, Host: host}}},
		{ID: "legacy", Order: 1, Name: "Saved display name", Directory: main, Repository: "owner/repo", ConfigTrusted: true, ConfigTrustCarried: true, Workspaces: []Workspace{
			{ID: "ws-legacy", Directory: main, Host: host},
			{ID: "ws-linked", Directory: linked, Host: host, PreviousProject: "linked"},
		}},
		{ID: "demo", Order: 2, Name: "demo", Directory: demo, ConfigTrusted: true, ConfigTrustCarried: true, Workspaces: []Workspace{{ID: "ws-demo", Directory: demo, Host: host}}},
	}
	for _, phase := range []string{"migration", "restart"} {
		t.Run(phase, func(t *testing.T) {
			reg, got, err := openProjects(root, demo)
			if err != nil {
				t.Fatal(err)
			}
			defer reg.db.Close()
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("projects after %s = %+v, want %+v", phase, got, want)
			}
		})
	}
}

func TestRegistryUpgradesVersionOneWorkspacesWithoutInventingAliases(t *testing.T) {
	root := t.TempDir()
	main, linked := lifecycleWorktrees(t, root)
	demo := lifecycleDirectory(t, filepath.Join(root, "demo"))
	db, err := sql.Open("sqlite3", filepath.Join(root, "projects.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(`CREATE TABLE projects (id TEXT PRIMARY KEY, name TEXT NOT NULL, directory TEXT NOT NULL UNIQUE, repository TEXT NOT NULL);
CREATE TABLE workspaces (id TEXT PRIMARY KEY, project TEXT NOT NULL, directory TEXT NOT NULL UNIQUE, git_common TEXT NOT NULL);
CREATE INDEX workspace_common ON workspaces(git_common);
INSERT INTO projects VALUES ('main','Saved name',?,'owner/repo');
INSERT INTO workspaces VALUES ('ws-main','main',?,?),('ws-linked','main',?,?);
PRAGMA user_version=1;`, main, main, commonGitDirectory(main), linked, commonGitDirectory(linked))
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	reg, got, err := openProjects(root, demo)
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()
	want := []Project{{ID: "main", Name: "Saved name", Directory: main, Repository: "owner/repo", ConfigTrusted: true, ConfigTrustCarried: true, Workspaces: []Workspace{
		{ID: "ws-main", Directory: main, Host: reg.host},
		{ID: "ws-linked", Directory: linked, Host: reg.host},
	}}}
	if reg.host == "" || !reflect.DeepEqual(got, want) {
		t.Fatalf("projects after v1 migration = %+v, want %+v", got, want)
	}
	var version int
	if err = reg.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 6 {
		t.Fatalf("schema version after migration = %d, want 3: %v", version, err)
	}
}

func TestRegistryRejectsDifferentHostBinding(t *testing.T) {
	root := t.TempDir()
	demo := lifecycleDirectory(t, filepath.Join(root, "demo"))
	reg, _, err := openProjects(root, demo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = reg.db.Exec("UPDATE registry_host SET id = ?", "host-foreign"); err != nil {
		reg.db.Close()
		t.Fatal(err)
	}
	if err = reg.db.Close(); err != nil {
		t.Fatal(err)
	}
	if foreign, _, err := openProjects(root, demo); err == nil {
		foreign.db.Close()
		t.Fatal("opened registry bound to a different host")
	}
}

func TestRegistryStaysEmptyAfterUnregisteringDemoAndRestarting(t *testing.T) {
	root := t.TempDir()
	demo := lifecycleDirectory(t, filepath.Join(root, "demo"))
	reg, initial, err := openProjects(root, demo)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.db.Close() })
	if len(initial) != 1 || initial[0].ID != "demo" {
		t.Fatalf("fresh registry = %+v, want demo", initial)
	}
	state := newState()
	state.registry = reg
	state.projects["demo"] = initial[0]
	mux := http.NewServeMux()
	mux.HandleFunc("DELETE /api/projects/{project}", state.unregister)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest("DELETE", "/api/projects/demo", nil))
	if response.Code != http.StatusNoContent {
		t.Fatalf("unregister demo = %d: %s", response.Code, response.Body)
	}
	if err = reg.db.Close(); err != nil {
		t.Fatal(err)
	}
	open, projects, err := openProjects(root, demo)
	if err != nil {
		t.Fatal(err)
	}
	defer open.db.Close()
	if len(projects) != 0 {
		t.Fatalf("registry after restart = %+v, want empty", projects)
	}
	var workspaces int
	if err = open.db.QueryRow("SELECT COUNT(*) FROM workspaces").Scan(&workspaces); err != nil || workspaces != 0 {
		t.Fatalf("workspaces after restart = %d, want 0: %v", workspaces, err)
	}
	if _, err = os.Stat(demo); err != nil {
		t.Fatal(err)
	}
}

func TestUnregisterRollsBackWhenAStoredRowCannotBeRemoved(t *testing.T) {
	root := t.TempDir()
	directory := lifecycleDirectory(t, filepath.Join(root, "project"))
	reg, _, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()
	project, err := reg.register("kept", directory, "")
	if err != nil {
		t.Fatal(err)
	}
	ws := project.Workspaces[0]
	_, err = reg.db.Exec(`INSERT INTO import_workspaces VALUES(?);
INSERT INTO session_plans(project,workspace,session,revision,items) VALUES(?,?,'v2~ses_1',1,'[]');
CREATE TRIGGER refuse_plan_delete BEFORE DELETE ON session_plans BEGIN SELECT RAISE(ABORT,'refused'); END`, ws.ID, project.ID, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	rows := func() (count int) {
		t.Helper()
		if err := reg.db.QueryRow(`SELECT (SELECT count(*) FROM projects)+(SELECT count(*) FROM workspaces)+
(SELECT count(*) FROM import_workspaces)+(SELECT count(*) FROM session_plans)`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	if err = reg.unlink(project.ID, ws); err == nil || rows() != 4 {
		t.Fatalf("unregistering with a row that cannot be removed = %v, %d rows left of 4", err, rows())
	}
	if _, err = reg.db.Exec("DROP TRIGGER refuse_plan_delete"); err != nil {
		t.Fatal(err)
	}
	if err = reg.unlink(project.ID, ws); err != nil || rows() != 0 {
		t.Fatalf("unregistering = %v, %d rows left", err, rows())
	}
}

func TestUnregisterRequiresCurrentNativeWorkAndAttentionObservations(t *testing.T) {
	for _, protocol := range []string{"v1", "v2"} {
		for _, tc := range []struct {
			name                              string
			listed, run, permission, question bool
			unavailable                       string
		}{
			{name: "running", listed: true, run: true},
			{name: "permission", listed: true, permission: true},
			{name: "question", listed: true, question: true},
			{name: "running missing from listing", run: true},
			{name: "permission missing from listing", permission: true},
			{name: "question missing from listing", question: true},
			{name: "permission unavailable with empty session list", unavailable: "permission"},
			{name: "question unavailable with empty session list", unavailable: "question"},
			{name: "session listing unavailable", unavailable: "list"},
			{name: "active status unavailable", unavailable: "active"},
		} {
			t.Run(protocol+"/"+tc.name, func(t *testing.T) {
				root := t.TempDir()
				directory := lifecycleDirectory(t, filepath.Join(root, "project"))
				reg, _, err := openProjects(root, lifecycleDirectory(t, filepath.Join(root, "demo")))
				if err != nil {
					t.Fatal(err)
				}
				defer reg.db.Close()
				project, err := reg.register("test-project", directory, "")
				if err != nil {
					t.Fatal(err)
				}

				nativeSession := obj{"id": "native-id", "title": "Existing conversation", "directory": directory, "location": obj{"directory": directory}}
				native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodGet {
						t.Errorf("unregister attempted native mutation %s %s", r.Method, r.URL.Path)
						w.WriteHeader(http.StatusMethodNotAllowed)
						return
					}
					var kind string
					var data any = []obj{}
					switch r.URL.Path {
					case "/session", "/api/session":
						kind = "list"
						if tc.listed {
							data = []obj{nativeSession}
						}
					case "/session/native-id", "/api/session/native-id":
						kind = "details"
						data = nativeSession
					case "/session/status", "/api/session/active":
						kind = "active"
						data = obj{}
						if tc.run {
							data = obj{"native-id": obj{"type": "busy"}}
						}
					case "/permission", "/api/permission/request":
						kind = "permission"
						if tc.permission {
							data = []obj{{"id": "permission-id", "sessionID": "native-id"}}
						}
					case "/question", "/api/form":
						kind = "question"
						if tc.question {
							data = []obj{{"id": "question-id", "sessionID": "native-id"}}
						}
					default:
						t.Errorf("unexpected native endpoint %s", r.URL.Path)
						http.NotFound(w, r)
						return
					}
					if kind == tc.unavailable {
						http.Error(w, "provider unavailable", http.StatusServiceUnavailable)
						return
					}
					if protocol == "v2" {
						data = obj{"data": data}
					}
					writeJSON(w, data)
				}))
				defer native.Close()

				state := newState()
				state.registry = reg
				state.projects[project.ID] = project
				state.providers[protocol] = &Provider{Config: Config{ID: protocol, Name: "Isolated provider", Protocol: protocol}, address: native.URL, client: native.Client()}
				state.health[protocol] = Health{Process: true, API: true, Stream: true}
				mux := http.NewServeMux()
				state.projectRoutes(mux, context.Background())
				mux.HandleFunc("DELETE /api/projects/{project}", state.unregister)
				response := httptest.NewRecorder()
				mux.ServeHTTP(response, httptest.NewRequest("DELETE", "/api/projects/"+project.ID, nil))
				if response.Code != http.StatusConflict || strings.TrimSpace(response.Body.String()) == "" {
					t.Fatalf("unregister = %d: %s; want conflict with explanation", response.Code, response.Body)
				}
				got, err := listProjects(reg.db, project.ID)
				if err != nil || !reflect.DeepEqual(got, []Project{project}) {
					t.Fatalf("blocked unregister left %+v: %v", got, err)
				}
			})
		}
	}
}
