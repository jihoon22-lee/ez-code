package ade

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func baseFile(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
		t.Fatal(err)
	}
	makeGitFile(t, dir, name, text)
}

// baseFixture is a repository with a commit on main, and an origin that has it.
func baseFixture(t *testing.T) (dir string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "shop: \"web\"")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	initBaseFixture(t, dir)
	baseFile(t, dir, "src/cart.js", "one\ntwo\nthree\n")
	baseFile(t, dir, "old.txt", "old\n")
	baseFile(t, dir, ".gitignore", "ignored/\n")
	fixtureGit(t, dir, "add", "-A")
	fixtureGit(t, dir, "commit", "-qm", "start")
	origin := filepath.Join(filepath.Dir(dir), "origin.git")
	fixtureGit(t, dir, "init", "-q", "--bare", "-b", "main", origin)
	fixtureGit(t, dir, "remote", "add", "origin", origin)
	fixtureGit(t, dir, "push", "-q", "-u", "origin", "main")
	return dir
}

func initBaseFixture(t *testing.T, dir string) {
	t.Helper()
	fixtureGit(t, dir, "init", "-q", "-b", "main", "--template=")
	fixtureGit(t, dir, "config", "user.name", "Test")
	fixtureGit(t, dir, "config", "user.email", "test@example.invalid")
}

func commitFixture(t *testing.T, dir, name, text string) string {
	t.Helper()
	baseFile(t, dir, name, text)
	fixtureGit(t, dir, "add", "-A")
	fixtureGit(t, dir, "commit", "-qm", name)
	return strings.TrimSpace(fixtureGitOutput(t, dir, "rev-parse", "HEAD"))
}

func repositoryFiles(t *testing.T, dir string) (list []string) {
	t.Helper()
	root := filepath.Join(dir, ".git")
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		name, when := path[len(root):], info.ModTime().String()
		if strings.HasPrefix(name, "/objects/") {
			when = "" // Git marks an object it would write again as in use.
		}
		list = append(list, name+" "+when)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestWorkspaceVersionWritesNothingToTheRepository(t *testing.T) {
	dir, ctx := baseFixture(t), context.Background()
	head, clean, err := workspaceVersion(ctx, dir)
	if err != nil || head != strings.TrimSpace(fixtureGitOutput(t, dir, "rev-parse", "HEAD")) || clean != strings.TrimSpace(fixtureGitOutput(t, dir, "rev-parse", "HEAD^{tree}")) {
		t.Fatalf("a clean Workspace is at %s %s, %v", head, clean, err)
	}
	baseFile(t, dir, "src/new.js", "new\n")
	baseFile(t, dir, "ignored/big.bin", "x")
	if err := os.Remove(filepath.Join(dir, "old.txt")); err != nil {
		t.Fatal(err)
	}
	before := repositoryFiles(t, dir)
	_, changed, err := workspaceVersion(ctx, dir)
	if err != nil || changed == clean {
		t.Fatalf("it is still at %s, %v", changed, err)
	}
	if after := repositoryFiles(t, dir); !slices.Equal(before, after) {
		t.Fatalf("the repository changed:\n%v\n%v", before, after)
	}
	if _, again, _ := workspaceVersion(ctx, dir); again != changed {
		t.Fatalf("the same files are %s and then %s", changed, again)
	}
	// Committing them changes the commit and not the files.
	fixtureGit(t, dir, "add", "-A")
	fixtureGit(t, dir, "commit", "-qm", "all of it")
	if next, tree, _ := workspaceVersion(ctx, dir); next == head || tree != changed {
		t.Fatalf("committed, they are at %s %s", next, tree)
	}

	plain := t.TempDir()
	if head, tree, err := workspaceVersion(ctx, plain); head != "" || tree != "" || err != nil {
		t.Fatalf("a plain folder is at %q %q, %v", head, tree, err)
	}
	unborn := t.TempDir()
	fixtureGit(t, unborn, "init", "-q")
	baseFile(t, unborn, "a", "a")
	if head, tree, err := workspaceVersion(ctx, unborn); head != "" || tree == "" || err != nil {
		t.Fatalf("before the first commit it is at %q %q, %v", head, tree, err)
	}
}

func TestWorkspaceBase(t *testing.T) {
	ctx := context.Background()
	at := func(dir string) gitWorkspace {
		g := gitFixtureWorkspace(t, dir)
		return g
	}
	want := func(dir, source, start, branch, commit string, ahead int) {
		t.Helper()
		g := at(dir)
		main, err := g.defaultBranch(ctx)
		if err != nil || main != "main" {
			t.Fatalf("the default branch is %q, %v", main, err)
		}
		current := strings.TrimSpace(fixtureGitOutput(t, dir, "branch", "--show-current"))
		base, err := g.base(ctx, current, main, source, start)
		if err != nil || base != (gitBase{branch, commit, ahead}) {
			t.Fatalf("the base is %+v, %v; want %s %s %d", base, err, branch, commit, ahead)
		}
	}
	dir := baseFixture(t)
	first := strings.TrimSpace(fixtureGitOutput(t, dir, "rev-parse", "HEAD"))

	// On the default branch: what origin does not have.
	want(dir, "", "", "main", first, 0)
	second := commitFixture(t, dir, "a", "a")
	want(dir, "", "", "main", first, 1)

	// A branch from the local main, which is ahead of origin's.
	fixtureGit(t, dir, "switch", "-qc", "work")
	want(dir, "", "", "main", second, 0)
	commitFixture(t, dir, "b", "b")
	want(dir, "", "", "main", second, 1)

	// A branch from that branch.
	fixtureGit(t, dir, "switch", "-qc", "stacked")
	work := strings.TrimSpace(fixtureGitOutput(t, dir, "rev-parse", "HEAD"))
	commitFixture(t, dir, "c", "c")
	want(dir, "refs/heads/work", work, "work", work, 1)
	// Its source was rewritten: what is left is the commit it was made at.
	fixtureGit(t, dir, "branch", "-f", "work", first)
	want(dir, "refs/heads/work", work, "work", work, 1)
	// The recorded commit is no more.
	want(dir, "refs/heads/work", strings.Repeat("1", 40), "main", second, 2)

	// main went on and was merged.
	fixtureGit(t, dir, "switch", "-q", "main")
	third := commitFixture(t, dir, "d", "d")
	fixtureGit(t, dir, "switch", "-q", "stacked")
	fixtureGit(t, dir, "merge", "-q", "--no-edit", "main")
	want(dir, "refs/heads/main", second, "main", third, 3)

	// A history of its own.
	fixtureGit(t, dir, "switch", "-q", "--orphan", "alone")
	alone := commitFixture(t, dir, "e", "e")
	want(dir, "", "", "main", alone, 0)

	// Nothing to compare with.
	lone := t.TempDir()
	initBaseFixture(t, lone)
	only := commitFixture(t, lone, "a", "a")
	want(lone, "", "", "", only, 0)
}

func TestDefaultBranchIsWhatOriginSays(t *testing.T) {
	dir := baseFixture(t)
	fixtureGit(t, dir, "push", "-q", "origin", "main:develop")
	fixtureGit(t, dir, "fetch", "-q")
	fixtureGit(t, dir, "remote", "set-head", "origin", "develop")
	if name, err := gitFixtureWorkspace(t, dir).defaultBranch(context.Background()); err != nil || name != "develop" {
		t.Fatalf("got %q, %v", name, err)
	}
	fixtureGit(t, dir, "remote", "set-head", "origin", "-d")
	if name, err := gitFixtureWorkspace(t, dir).defaultBranch(context.Background()); err != nil || name != "main" {
		t.Fatalf("got %q, %v", name, err)
	}
}

func TestChangesSinceTheBase(t *testing.T) {
	dir, ctx := baseFixture(t), context.Background()
	first := strings.TrimSpace(fixtureGitOutput(t, dir, "rev-parse", "HEAD"))
	fixtureGit(t, dir, "switch", "-qc", "work")
	commitFixture(t, dir, "docs/한글 이름.md", "하나\n둘\n")
	baseFile(t, dir, "src/cart.js", "one\n2\nthree\nfour\n")
	baseFile(t, dir, "logo.png", "\x89PNG\x00")
	if err := os.Remove(filepath.Join(dir, "old.txt")); err != nil {
		t.Fatal(err)
	}
	all := []baseChange{
		{Path: "docs/한글 이름.md", Status: "added", Added: 2},
		{Path: "logo.png", Status: "added", Binary: true},
		{Path: "old.txt", Status: "deleted", Deleted: 1},
		{Path: "src/cart.js", Status: "modified", Added: 2, Deleted: 1},
	}
	list := func(directory string) []baseChange {
		t.Helper()
		side, err := openSideGit(ctx, gitFixtureWorkspace(t, directory))
		if err != nil {
			t.Fatal(err)
		}
		defer side.close()
		_, tree, err := side.trees(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got, more, err := side.changes(ctx, first, tree)
		if err != nil || more {
			t.Fatal(more, err)
		}
		return got
	}
	if got := list(dir); !slices.Equal(got, all) {
		t.Fatalf("got %+v", got)
	}
	// A Workspace that is a folder of the repository lists what is in it.
	if got := list(filepath.Join(dir, "src")); !slices.Equal(got, []baseChange{{Path: "cart.js", Status: "modified", Added: 2, Deleted: 1}}) {
		t.Fatalf("got %+v", got)
	}

	g := gitFixtureWorkspace(t, dir)
	for path, wanted := range map[string]string{
		"src/cart.js":   "@@ -1,3 +1,4 @@\n one\n-two\n+2\n three\n+four\n",
		"old.txt":       "@@ -1 +0,0 @@\n-old\n",
		"docs/한글 이름.md": "@@ -0,0 +1,2 @@\n+하나\n+둘\n",
		".gitignore":    "",
	} {
		diff, err := g.diffSince(ctx, first, path)
		if err != nil || diff.Side != "base" || !strings.HasSuffix(diff.Diff, wanted) || (wanted == "") != (diff.Diff == "") {
			t.Errorf("%s: %+v, %v", path, diff, err)
		}
	}
	if diff, err := g.diffSince(ctx, first, "logo.png"); err != nil || !diff.Binary {
		t.Errorf("%+v, %v", diff, err)
	}
}
