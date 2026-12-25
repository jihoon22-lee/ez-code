package ade

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A disappearing Workspace and a registered plain directory are not clean
// Git worktrees. Every write must fail in both cases.
func TestGitRoutesKeepUnavailableDistinctFromClean(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprintf("missing=%t", missing), func(t *testing.T) {
			dir := t.TempDir()
			if missing {
				dir = filepath.Join(dir, "gone")
			}
			mux := gitOpsTestRoutes(t, dir)
			if missing {
				if w := gitOpsGet(t, mux, "git"); w.Code != 502 {
					t.Fatalf("status %d", w.Code)
				}
			} else if got := decoded[gitStatus](t, gitOpsGet(t, mux, "git"), 200); got.Available {
				t.Fatal("plain folder shown as a repository")
			}
			for action, in := range map[string]obj{
				"stage-all": {"action": "stage"}, "commit": {"message": "first"}, "commit-message": {}, "discard": {"path": "file"},
				"hunk": {"action": "stage", "patch": "@@ -1 +1 @@"}, "stash": {"action": "push"}, "checkout": {"branch": "work"},
			} {
				if w := gitOpsPost(t, mux, action, in); w.Code != 502 {
					t.Errorf("%s: %d %s", action, w.Code, w.Body)
				}
			}
			if w := gitOpsGet(t, mux, "git/commit/123abcde"); w.Code != 502 {
				t.Errorf("show: %d", w.Code)
			}
			editRequest(t, mux, "POST", "diff", obj{"action": "stage", "path": "file"}, 502)
			status := http.StatusNotFound
			if missing {
				status = http.StatusBadGateway
			}
			editRequest(t, mux, "GET", "diff?path=file&side=unstaged", nil, status)
		})
	}
}

func TestGitRoutesRejectStaleReviewsAndPreserveUnstagedChanges(t *testing.T) {
	dir := t.TempDir()
	fixtureGit(t, dir, "init", "-qb", "main", "--template=")
	makeGitFile(t, dir, "file", "first\n")
	fixtureGit(t, dir, "add", "file")
	fixtureGit(t, dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@localhost", "commit", "-qm", "base")
	base := strings.TrimSpace(fixtureGitOutput(t, dir, "rev-parse", "HEAD"))
	mux := gitOpsTestRoutes(t, dir)
	read := func(side string) gitDiff {
		return decoded[gitDiff](t, gitOpsGet(t, mux, "diff?path=file&side="+side), 200)
	}
	accept := func(side, reviewed string, code int) {
		t.Helper()
		editRequest(t, mux, "POST", "diff?path=file&side="+side, obj{"reviewed": reviewed}, code)
	}
	makeGitFile(t, dir, "file", "second\n")
	old := read("unstaged")
	makeGitFile(t, dir, "file", "third\n")
	accept("unstaged", "", 400)
	accept("unstaged", old.Reviewed, 409)
	if len(stagedPaths(t, dir)) != 0 {
		t.Fatal("stale selection staged a change")
	}
	current := read("unstaged")
	accept("unstaged", current.Reviewed, 204)
	staged := read("staged")
	if !staged.Staged || !strings.Contains(staged.Diff, "+third") {
		t.Fatal("wrong staged content")
	}
	makeGitFile(t, dir, "file", "fourth\n")
	since := read("base&base=" + base)
	if !strings.Contains(since.Diff, "+fourth") || since.Reviewed != "" {
		t.Fatalf("base diff %+v", since)
	}
	accept("staged", staged.Reviewed, 204)
	if len(stagedPaths(t, dir)) != 0 || readFixture(t, filepath.Join(dir, "file")) != "fourth\n" {
		t.Fatal("unreviewed change was lost")
	}
	if w := gitOpsGet(t, mux, "git/commit/000000000000"); w.Code != 404 {
		t.Errorf("missing commit: %d", w.Code)
	}
	if w := gitOpsPost(t, mux, "checkout", obj{"branch": "invalid branch"}); w.Code != 400 {
		t.Errorf("invalid branch: %d", w.Code)
	}
	if w := gitOpsPost(t, mux, "hunk", obj{"action": "stage", "patch": "no hunk"}); w.Code != 400 {
		t.Errorf("incomplete hunk: %d", w.Code)
	}
}

func TestGitRoutesUnbornAndStagedSummary(t *testing.T) {
	dir := t.TempDir()
	fixtureGit(t, dir, "init", "-qb", "main", "--template=")
	mux := gitOpsTestRoutes(t, dir)
	message := func() string {
		t.Helper()
		return str(decoded[obj](t, gitOpsPost(t, mux, "commit-message", obj{}), 200)["message"])
	}
	if m := message(); m != "" {
		t.Fatalf("empty summary %q", m)
	}
	if err := os.Mkdir(filepath.Join(dir, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"docs/guide.md", "docs/a.md", "docs/b.md", "docs/c.md"} {
		makeGitFile(t, dir, file, "text\n")
	}
	if m := message(); !strings.HasPrefix(m, "docs(docs)") || !strings.Contains(m, "외 1개") {
		t.Errorf("four files: %s", m)
	}
	makeGitFile(t, dir, "one_test.go", "package test\n")
	for _, action := range []string{"stage", "unstage"} {
		editRequest(t, mux, "POST", "diff", obj{"action": action, "path": "one_test.go"}, 204)
		if action == "stage" {
			if m := message(); !strings.HasPrefix(m, "test:") || strings.Contains(m, ".md") {
				t.Errorf("staged only: %s", m)
			}
		}
	}
	if len(stagedPaths(t, dir)) != 0 {
		t.Error("unstage on an unborn branch left staged paths")
	}
}

func TestGitRoutesListTruncatedStatus(t *testing.T) {
	dir := t.TempDir()
	fixtureGit(t, dir, "init", "-qb", "main", "--template=")
	for i := range gitChangeLimit + 1 {
		makeGitFile(t, dir, fmt.Sprintf("note-%04d", i), "n")
	}
	got := decoded[gitStatus](t, gitOpsGet(t, gitOpsTestRoutes(t, dir), "git"), 200)
	if !got.Truncated || len(got.Changes) != gitChangeLimit || len(got.Unstaged) != gitChangeLimit {
		t.Errorf("truncation=%t changes=%d unstaged=%d", got.Truncated, len(got.Changes), len(got.Unstaged))
	}
}
