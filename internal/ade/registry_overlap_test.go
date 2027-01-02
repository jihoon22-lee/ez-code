package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func overlapRegistry(t *testing.T) (*projectRegistry, string) {
	t.Helper()
	root := t.TempDir()
	reg, _, err := openProjects(root, lifecycleDirectory(t, filepath.Join(root, "demo")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.db.Close() })
	return reg, root
}

func overlapRepo(t *testing.T, dir string) string {
	t.Helper()
	lifecycleDirectory(t, dir)
	lifecycleGit(t, "-C", dir, "init", "-q")
	lifecycleGit(t, "-C", dir, "-c", "user.name=Test", "-c", "user.email=test@localhost", "commit", "--allow-empty", "-qm", "initial")
	return dir
}

func TestRegistryGroupsWorktreeOfFolderRegisteredBeforeGitInit(t *testing.T) {
	reg, root := overlapRegistry(t)
	main := lifecycleDirectory(t, filepath.Join(root, "late repo"))
	first, err := reg.register("late", main, "")
	if err != nil {
		t.Fatal(err)
	}
	overlapRepo(t, main)
	linked := filepath.Join(root, "late linked")
	lifecycleGit(t, "-C", main, "worktree", "add", "-q", "--detach", linked)
	nested := filepath.Join(main, ".worktrees", "nested")
	lifecycleGit(t, "-C", main, "worktree", "add", "-q", "--detach", nested)

	for _, dir := range []string{linked, nested} {
		got, err := reg.register(token()[:24], dir, "")
		if err != nil || got.ID != first.ID {
			t.Fatalf("worktree %s of a folder registered before git init = project %q (%v), want %q", dir, got.ID, err, first.ID)
		}
	}
	var stored string
	if err = reg.db.QueryRow("SELECT git_common FROM workspaces WHERE directory=?", main).Scan(&stored); err != nil || stored != commonGitDirectory(main) {
		t.Fatalf("stale git_common = %q, %v", stored, err)
	}
	var projects int
	if err = reg.db.QueryRow("SELECT count(*) FROM projects WHERE id<>'demo'").Scan(&projects); err != nil || projects != 1 {
		t.Fatalf("projects = %d, %v", projects, err)
	}
}

func TestRegistryGroupsWorktreeAfterDeviceNumberChanges(t *testing.T) {
	reg, root := overlapRegistry(t)
	main, linked := lifecycleWorktrees(t, root)
	first, err := reg.register("main", main, "")
	if err != nil {
		t.Fatal(err)
	}
	current := commonGitDirectory(main)
	path, _, inode, ok := splitGitCommon(current)
	if !ok {
		t.Fatalf("unexpected common key %q", current)
	}
	// The same directory seen through another device number, as after a remount.
	remounted := fmt.Sprintf("%s:%d:%s", path, 987654321, inode)
	if _, err = reg.db.Exec("UPDATE workspaces SET git_common=? WHERE directory=?", remounted, main); err != nil {
		t.Fatal(err)
	}
	got, err := reg.register("linked", linked, "")
	if err != nil || got.ID != first.ID || len(got.Workspaces) != 2 {
		t.Fatalf("worktree after a device number change = %+v, %v", got, err)
	}
	var stored string
	if err = reg.db.QueryRow("SELECT git_common FROM workspaces WHERE directory=?", main).Scan(&stored); err != nil || stored != current {
		t.Fatalf("stored key = %q, want %q: %v", stored, current, err)
	}
	// Another repository's key with the same inode but a different path stays separate.
	if sameGitCommon(current, fmt.Sprintf("%s-other:%d:%s", path, 1, inode)) || sameGitCommon(current, "") || sameGitCommon("", "") {
		t.Fatal("unrelated common directories compared equal")
	}
	if !sameGitCommon("/a:b/.git:1:2", "/a:b/.git:9:2") || sameGitCommon("/a:b/.git:1:2", "/a:b/.git:1:3") {
		t.Fatal("paths containing a colon are not compared from the right")
	}
}

func TestRegistryKeepsNestedDirectoriesIndependent(t *testing.T) {
	for _, tc := range []struct {
		name                string
		parentGit, childGit bool
	}{
		{"plain folders", false, false},
		{"repository inside a plain folder", false, true},
		{"plain folder inside a repository", true, false},
	} {
		for _, parentFirst := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/parentFirst=%t", tc.name, parentFirst), func(t *testing.T) {
				reg, root := overlapRegistry(t)
				parent := lifecycleDirectory(t, filepath.Join(root, "projects"))
				if tc.parentGit {
					overlapRepo(t, parent)
				}
				child := lifecycleDirectory(t, filepath.Join(parent, "app"))
				if tc.childGit {
					overlapRepo(t, child)
				}
				first, second := parent, child
				if !parentFirst {
					first, second = child, parent
				}
				one, err := reg.register("one", first, "", registration{trust: trusts{config: true}})
				if err != nil {
					t.Fatal(err)
				}
				two, err := reg.register("two", second, "")
				if err != nil || two.ID != "two" || two.ConfigTrusted || len(two.Workspaces) != 1 || two.Directory != second {
					t.Fatalf("second registration = %+v, %v", two, err)
				}
				again, err := reg.register("again", first, "")
				if err != nil || again.ID != one.ID || !again.ConfigTrusted || len(again.Workspaces) != 1 || again.Workspaces[0].ID != one.Workspaces[0].ID {
					t.Fatalf("original registration = %+v, %v", again, err)
				}
				if err := reg.unlink(two.ID); err != nil {
					t.Fatal(err)
				}
				if got, err := getProject(reg.db, one.ID); err != nil || got.Directory != first || got.Workspaces[0].ID != one.Workspaces[0].ID {
					t.Fatalf("remaining project = %+v, %v", got, err)
				}
			})
		}
	}
	t.Run("nested worktree roots stay allowed", func(t *testing.T) {
		reg, root := overlapRegistry(t)
		repo := overlapRepo(t, filepath.Join(root, "repo"))
		linked := filepath.Join(repo, ".worktrees", "x")
		lifecycleGit(t, "-C", repo, "worktree", "add", "-q", "--detach", linked)
		clone := filepath.Join(repo, "vendor", "clone")
		lifecycleGit(t, "clone", "-q", "--local", repo, clone)
		first, err := reg.register("repo", repo, "")
		if err != nil {
			t.Fatal(err)
		}
		if got, err := reg.register("linked", linked, ""); err != nil || got.ID != first.ID {
			t.Fatalf("nested worktree = %+v, %v", got, err)
		}
		if got, err := reg.register("clone", clone, ""); err != nil || got.ID != "clone" {
			t.Fatalf("nested independent clone = %+v, %v", got, err)
		}
	})
	t.Run("unregistered enclosing repository does not matter", func(t *testing.T) {
		reg, root := overlapRegistry(t)
		home := overlapRepo(t, filepath.Join(root, "home"))
		work := lifecycleDirectory(t, filepath.Join(home, "work"))
		other := lifecycleDirectory(t, filepath.Join(home, "other"))
		for id, dir := range map[string]string{"work": work, "other": other} {
			if got, err := reg.register(id, dir, ""); err != nil || got.ID != id {
				t.Fatalf("folder inside an unregistered repository = %+v, %v", got, err)
			}
		}
	})
	t.Run("existing overlapping rows are left alone", func(t *testing.T) {
		reg, root := overlapRegistry(t)
		repo := overlapRepo(t, filepath.Join(root, "repo"))
		docs := lifecycleDirectory(t, filepath.Join(repo, "docs"))
		if _, err := reg.register("repo", repo, ""); err != nil {
			t.Fatal(err)
		}
		// A registration made by v0.7.0.
		if _, err := reg.db.Exec(`INSERT INTO projects(id,name,directory,repository,sort_order) VALUES('docs','docs',?,'',9);
INSERT INTO workspaces(id,project,directory,git_common) VALUES('ws-docs','docs',?,'')`, docs, docs); err != nil {
			t.Fatal(err)
		}
		if got, err := reg.register("again", docs, ""); err != nil || got.ID != "docs" {
			t.Fatalf("existing overlapping registration = %+v, %v", got, err)
		}
		reg.db.Close()
		reopened, projects, err := openProjects(root, "")
		if err != nil || len(projects) != 3 {
			t.Fatalf("reopened registry = %+v, %v", projects, err)
		}
		reopened.db.Close()
	})
}

func TestNestedRegistrationRoutesAndImport(t *testing.T) {
	reg, root := overlapRegistry(t)
	parent := lifecycleDirectory(t, filepath.Join(root, "projects"))
	repo := overlapRepo(t, filepath.Join(parent, "app"))
	state := newState()
	state.registry = reg
	if err := state.initImports(); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	state.projectRoutes(mux, context.Background())
	register := func(route, dir string) Project {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("POST", route, strings.NewReader(jsonText(obj{"directory": dir}))))
		var project Project
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &project) != nil || project.ID == "" || project.Directory != dir || len(project.Workspaces) != 1 {
			t.Fatalf("POST %s = %d %s", route, rec.Code, rec.Body)
		}
		return project
	}
	app := register("/api/projects", repo)
	outer := register("/api/projects", parent)
	made := register("/api/projects/new", filepath.Join(repo, "created"))
	if info, err := os.Stat(made.Directory); err != nil || !info.IsDir() {
		t.Fatalf("new project folder: %v", err)
	}
	if app.ID == outer.ID || app.ID == made.ID || outer.ID == made.ID {
		t.Fatal("nested folders were grouped")
	}
	docs := lifecycleDirectory(t, filepath.Join(repo, "docs"))
	selection := importSelections{dirs: []string{docs}, paths: map[string]importLocalPath{docs: {info: importPathInfo(docs)}}}
	result, err := state.applyImport(&Provider{Config: Config{ID: "v2", Protocol: "v2"}}, selection, trusts{})
	if err != nil {
		t.Fatal(err)
	}
	imported := result["projects"].([]Project)
	if len(imported) != 1 || imported[0].Directory != docs || imported[0].ID == app.ID {
		t.Fatalf("imported = %+v", imported)
	}
	if again := register("/api/projects", repo); again.ID != app.ID || again.Workspaces[0].ID != app.Workspaces[0].ID {
		t.Fatalf("existing project changed: %+v", again)
	}
}

// v0.7.0 could leave one repository in two Projects: the main folder,
// registered before `git init`, without a key, and a worktree registered
// later with one. The Project holding the key keeps receiving worktrees.
func TestRegistryKeepsRepositorySplitByAnEarlierVersionUsable(t *testing.T) {
	reg, root := overlapRegistry(t)
	main := lifecycleDirectory(t, filepath.Join(root, "main"))
	if _, err := reg.register("a-main", main, ""); err != nil {
		t.Fatal(err)
	}
	overlapRepo(t, main)
	worktree := func(name string) string {
		dir := filepath.Join(root, name)
		lifecycleGit(t, "-C", main, "worktree", "add", "-q", "--detach", dir)
		return dir
	}
	first := worktree("first")
	if _, err := reg.db.Exec(`INSERT INTO projects(id,name,directory,repository,sort_order) VALUES('b-linked','first',?,'',9);
INSERT INTO workspaces(id,project,directory,git_common) VALUES('ws-b-linked','b-linked',?,?)`, first, first, commonGitDirectory(first)); err != nil {
		t.Fatal(err)
	}
	// The managed worktree path attaches to the Project it was created from.
	for _, name := range []string{"second", "third"} {
		got, err := reg.attachWorkspace("b-linked", worktree(name), false)
		if err != nil || got.ID != "b-linked" {
			t.Fatalf("attaching %s to the Project that holds the key = %+v, %v", name, got, err)
		}
	}
	if got, err := reg.register("fourth", worktree("fourth"), ""); err != nil || got.ID != "b-linked" || len(got.Workspaces) != 4 {
		t.Fatalf("registering another worktree = %+v, %v", got, err)
	}
	if got, err := reg.attachWorkspace("b-linked", worktree("fifth"), false); err != nil || len(got.Workspaces) != 5 {
		t.Fatalf("attaching after a registration = %+v, %v", got, err)
	}
	// The other Project's row is not rewritten into a second owner of the key.
	var stored string
	if err := reg.db.QueryRow("SELECT git_common FROM workspaces WHERE directory=?", main).Scan(&stored); err != nil || stored != "" {
		t.Fatalf("key of the Project without one = %q, %v", stored, err)
	}
	// A nested worktree is still not an overlap with that keyless main folder.
	nested := filepath.Join(main, ".worktrees", "nested")
	lifecycleGit(t, "-C", main, "worktree", "add", "-q", "--detach", nested)
	if got, err := reg.register("nested", nested, ""); err != nil || got.ID != "b-linked" {
		t.Fatalf("nested worktree of the keyless main folder = %+v, %v", got, err)
	}
}
