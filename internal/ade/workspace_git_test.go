package ade

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func fixtureGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("/usr/bin/git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "LANG=C"}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Git fixture failed: %v %q", err, output)
	}
}

func makeGitFile(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func gitFixtureWorkspace(t *testing.T, dir string) gitWorkspace {
	t.Helper()
	fd, err := openWorkspaceRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fd.Close() })
	workspace, available, err := discoverGit(context.Background(), fd)
	if !available || err != nil {
		t.Fatalf("Git detected=%v err=%v", available, err)
	}
	return workspace
}

func changeFor(t *testing.T, status gitStatus, path string) gitChange {
	t.Helper()
	index := slices.IndexFunc(status.Changes, func(change gitChange) bool { return change.Path == path })
	if index < 0 {
		t.Fatalf("expected %q among %+v", path, status.Changes)
	}
	return status.Changes[index]
}

func TestWorkspaceGitLinkedWorktreesNeverInvokeFilters(t *testing.T) {
	root := t.TempDir()
	main, linked := filepath.Join(root, "main"), filepath.Join(root, "linked")
	if err := os.Mkdir(main, 0o700); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, main, "init", "-q", "--template=")
	makeGitFile(t, main, ".gitattributes", "shared.txt filter=probe diff=probe\n")
	makeGitFile(t, main, "shared.txt", "original document\n")
	makeGitFile(t, main, "deleted.txt", "tracked for deletion\n")
	fixtureGit(t, main, "add", ".")
	fixtureGit(t, main, "-c", "user.name=Fixture", "-c", "user.email=fixture@localhost", "commit", "-qm", "base")
	fixtureGit(t, main, "worktree", "add", "-qb", "linked-test", linked)
	makeGitFile(t, main, "shared.txt", "main staged version\n")
	fixtureGit(t, main, "add", "shared.txt")
	makeGitFile(t, main, "shared.txt", "main working version\n")
	makeGitFile(t, linked, "shared.txt", "linked working version\n")
	makeGitFile(t, linked, "untracked.txt", "new only in linked\n")
	if err := os.Remove(filepath.Join(linked, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, "hook-or-filter-ran")
	command := "touch " + marker + "; cat"
	fixtureGit(t, main, "config", "filter.probe.clean", command)
	fixtureGit(t, main, "config", "diff.probe.textconv", command)
	fixtureGit(t, main, "config", "diff.external", command)
	fixtureGit(t, main, "config", "core.fsmonitor", command)

	ctx := context.Background()
	first, second := gitFixtureWorkspace(t, main), gitFixtureWorkspace(t, linked)
	status, err := first.status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := changeFor(t, status, "shared.txt"); got.Staged != "modified" || got.Unstaged != "modified" {
		t.Fatalf("main status %+v", got)
	}
	status, err = second.status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := changeFor(t, status, "shared.txt"); got.Staged != "" || got.Unstaged != "modified" {
		t.Fatalf("linked status %+v", got)
	}
	if got := changeFor(t, status, "untracked.txt"); got.Unstaged != "untracked" {
		t.Fatalf("new status %+v", got)
	}
	if got := changeFor(t, status, "deleted.txt"); got.Unstaged != "deleted" {
		t.Fatalf("deleted status %+v", got)
	}
	for _, tc := range []struct {
		git                                gitWorkspace
		path, side, removed, added, absent string
	}{
		{first, "shared.txt", "staged", "-original document", "+main staged version", "main working"},
		{first, "shared.txt", "unstaged", "-main staged version", "+main working version", "linked working"},
		{second, "shared.txt", "unstaged", "-original document", "+linked working version", "main working"},
		{second, "untracked.txt", "unstaged", "--- /dev/null", "+new only in linked", "main"},
		{second, "deleted.txt", "unstaged", "-tracked for deletion", "+++ /dev/null", "main"},
	} {
		diff, err := tc.git.diff(ctx, tc.path, tc.side)
		if err != nil || !strings.Contains(diff.Diff, tc.removed) || !strings.Contains(diff.Diff, tc.added) ||
			strings.Contains(diff.Diff, tc.absent) || !strings.Contains(diff.Diff, "diff --git a/"+tc.path+" b/"+tc.path) {
			t.Errorf("%s/%s patch %+v error %v", tc.path, tc.side, diff, err)
		}
	}
	for _, side := range []string{"unstaged", "staged"} {
		diff, err := second.diff(ctx, "shared.txt", side)
		if err != nil {
			t.Fatal(err)
		}
		if err := second.applyReviewed(ctx, "linked-workspace", diff, second.reviewToken("linked-workspace", diff)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a repository-configured command ran (%v)", err)
	}
}

func TestWorkspaceGitUnbornSubdirectoryAndUnsafeFiles(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, root, "init", "-q", "--template=")
	makeGitFile(t, sub, "text", "staged inside\n")
	makeGitFile(t, root, "outside", "staged outside\n")
	fixtureGit(t, root, "add", ".")
	makeGitFile(t, sub, "large", strings.Repeat("X", gitBlobLimit+1))
	makeGitFile(t, sub, "binary", "A\x00B")
	makeGitFile(t, outside, "outside", "outside selected worktree")
	if err := os.Symlink(filepath.Join(outside, "outside"), filepath.Join(sub, "link")); err != nil {
		t.Fatal(err)
	}
	git := gitFixtureWorkspace(t, sub)
	ctx := context.Background()
	status, err := git.status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if changeFor(t, status, "text").Staged != "added" {
		t.Fatal("missing staged unborn file")
	}
	if slices.ContainsFunc(status.Changes, func(ch gitChange) bool { return ch.Path == "outside" }) {
		t.Fatal("status includes paths outside selected registered folder")
	}
	diff, err := git.diff(ctx, "text", "staged")
	if err != nil || !strings.Contains(diff.Diff, "+staged inside") {
		t.Fatalf("diff %+v %v", diff, err)
	}
	if diff, err := git.diff(ctx, "binary", "unstaged"); err != nil || !diff.Binary || diff.Diff != "" {
		t.Fatalf("binary diff %+v %v", diff, err)
	}
	if diff, err := git.diff(ctx, "large", "unstaged"); err != nil || !diff.Truncated || diff.Diff != "" {
		t.Fatalf("large diff %+v %v", diff, err)
	}
	if diff, err := git.diff(ctx, "link", "unstaged"); !errors.Is(err, os.ErrPermission) || diff.Diff != "" {
		t.Fatalf("symlink diff %+v %v", diff, err)
	}
}

func TestReviewedIndexChangesKeepWorktreeAndScope(t *testing.T) {
	dir := t.TempDir()
	fixtureGit(t, dir, "init", "-q", "--template=")
	makeGitFile(t, dir, "notes.txt", "first\n")
	fixtureGit(t, dir, "add", "notes.txt")
	fixtureGit(t, dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@localhost", "commit", "-qm", "base")
	makeGitFile(t, dir, "notes.txt", "second\n")
	g := gitFixtureWorkspace(t, dir)
	ctx := context.Background()
	before, err := g.diff(ctx, "notes.txt", "unstaged")
	if err != nil {
		t.Fatal(err)
	}
	token := g.reviewToken("workspace", before)
	makeGitFile(t, dir, "notes.txt", "third\n")
	changed, err := g.diff(ctx, "notes.txt", "unstaged")
	if err != nil {
		t.Fatal(err)
	}
	if g.applyReviewed(ctx, "workspace", changed, token) == nil || g.applyReviewed(ctx, "other", before, token) == nil {
		t.Fatal("stale or wrong workspace accepted")
	}
	if err := g.applyReviewed(ctx, "workspace", changed, g.reviewToken("workspace", changed)); err != nil {
		t.Fatal(err)
	}
	staged, err := g.diff(ctx, "notes.txt", "staged")
	if err != nil || !strings.Contains(staged.Diff, "+third") {
		t.Fatalf("staged diff %v %v", staged, err)
	}
	if err := g.applyReviewed(ctx, "workspace", staged, g.reviewToken("workspace", staged)); err != nil {
		t.Fatal(err)
	}
	staged, err = g.diff(ctx, "notes.txt", "staged")
	if err != nil || staged.Diff != "" {
		t.Fatal("index did not return to original")
	}
	content, err := os.ReadFile(filepath.Join(dir, "notes.txt"))
	if err != nil || string(content) != "third\n" {
		t.Fatal("workspace content changed")
	}
}
