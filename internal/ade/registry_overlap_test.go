package ade

import (
	"context"
	"errors"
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

func TestRegistryRejectsOverlapWithFolderThatIsNotWorktreeRoot(t *testing.T) {
	overlaps := func(t *testing.T, err error, conflict string) {
		t.Helper()
		var overlap *workspaceOverlapError
		if !errors.As(err, &overlap) || overlap.Directory != conflict || !strings.Contains(err.Error(), conflict) {
			t.Fatalf("error = %v, want an overlap naming %s", err, conflict)
		}
	}
	t.Run("subfolder of a registered repository", func(t *testing.T) {
		reg, root := overlapRegistry(t)
		repo := overlapRepo(t, filepath.Join(root, "repo"))
		docs := lifecycleDirectory(t, filepath.Join(repo, "docs", "guide"))
		if _, err := reg.register("repo", repo, ""); err != nil {
			t.Fatal(err)
		}
		_, err := reg.register("docs", docs, "")
		overlaps(t, err, repo)
		var count int
		if err = reg.db.QueryRow("SELECT (SELECT count(*) FROM projects WHERE id='docs')+(SELECT count(*) FROM workspaces WHERE directory=?)", docs).Scan(&count); err != nil || count != 0 {
			t.Fatalf("rejected registration left %d rows: %v", count, err)
		}
	})
	t.Run("repository above a registered subfolder", func(t *testing.T) {
		reg, root := overlapRegistry(t)
		repo := overlapRepo(t, filepath.Join(root, "repo"))
		docs := lifecycleDirectory(t, filepath.Join(repo, "docs"))
		if _, err := reg.register("docs", docs, ""); err != nil {
			t.Fatal(err)
		}
		_, err := reg.register("repo", repo, "")
		overlaps(t, err, docs)
	})
	t.Run("plain folders", func(t *testing.T) {
		reg, root := overlapRegistry(t)
		parent := lifecycleDirectory(t, filepath.Join(root, "notes"))
		child := lifecycleDirectory(t, filepath.Join(parent, "2026"))
		sibling := lifecycleDirectory(t, filepath.Join(root, "notes-2026"))
		if _, err := reg.register("parent", parent, ""); err != nil {
			t.Fatal(err)
		}
		_, err := reg.register("child", child, "")
		overlaps(t, err, parent)
		if _, err = reg.register("sibling", sibling, ""); err != nil {
			t.Fatalf("a sibling sharing a name prefix was rejected: %v", err)
		}
		// Registering the same path again still returns the existing project.
		if again, err := reg.register("again", parent, ""); err != nil || again.ID != "parent" {
			t.Fatalf("repeat registration = %+v, %v", again, err)
		}
	})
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
		// A new folder inside a registered path is refused before it is created.
		inside := filepath.Join(repo, "new-folder")
		_, err = reg.createProjectDirectory(inside, false)
		overlaps(t, err, repo)
		if _, statErr := os.Lstat(inside); !os.IsNotExist(statErr) {
			t.Fatalf("refused new folder exists: %v", statErr)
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

func TestOverlappingRegistrationAnswersConflict(t *testing.T) {
	reg, root := overlapRegistry(t)
	repo := overlapRepo(t, filepath.Join(root, "repo"))
	docs := lifecycleDirectory(t, filepath.Join(repo, "docs"))
	project, err := reg.register("repo", repo, "")
	if err != nil {
		t.Fatal(err)
	}
	state := newState()
	state.registry = reg
	state.projects[project.ID] = project
	if err = state.initImports(); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	state.projectRoutes(mux, context.Background())
	for path, body := range map[string]string{
		"/api/projects":     `{"directory":"` + docs + `"}`,
		"/api/projects/new": `{"directory":"` + filepath.Join(repo, "created") + `"}`,
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("POST", path, strings.NewReader(body)))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), repo) {
			t.Fatalf("POST %s = %d %s, want 409 naming %s", path, rec.Code, rec.Body, repo)
		}
	}
	selection := importSelections{dirs: []string{docs}, paths: map[string]importLocalPath{docs: {info: importPathInfo(docs)}}}
	_, err = state.applyImport(&Provider{Config: Config{ID: "v2", Protocol: "v2"}}, selection, false)
	var overlap *workspaceOverlapError
	if !errors.As(err, &overlap) || overlap.Directory != repo {
		t.Fatalf("import of an overlapping folder = %v", err)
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
