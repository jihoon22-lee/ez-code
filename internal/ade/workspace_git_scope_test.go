package ade

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// subfolderWorkspace makes a repository whose registered Workspace is its
// sub-folder "sub", with changes inside and outside that folder.
func subfolderWorkspace(t *testing.T) (root, sub string) {
	t.Helper()
	root = t.TempDir()
	sub = filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, root, "init", "-q", "-b", "main", "--template=")
	fixtureGit(t, root, "config", "user.name", "Test")
	fixtureGit(t, root, "config", "user.email", "test@example.invalid")
	makeGitFile(t, sub, "in.txt", "inside\n")
	makeGitFile(t, root, "out.txt", "outside\n")
	fixtureGit(t, root, "add", "-A")
	fixtureGit(t, root, "commit", "-qm", "base")
	makeGitFile(t, sub, "in.txt", "inside edited\n")
	makeGitFile(t, sub, "new.txt", "inside new\n")
	makeGitFile(t, root, "out.txt", "outside edited\n")
	makeGitFile(t, root, "new-out.txt", "outside new\n")
	return root, sub
}

func stagedPaths(t *testing.T, root string) []string {
	t.Helper()
	return strings.Fields(fixtureGitOutput(t, root, "diff", "--cached", "--name-only"))
}

func readFixture(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "<missing>"
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSubfolderWorkspaceStageAllStaysInsideTheFolder(t *testing.T) {
	root, sub := subfolderWorkspace(t)
	mux := gitOpsTestRoutes(t, sub)
	if w := gitOpsPost(t, mux, "stage-all", obj{"action": "stage"}); w.Code != http.StatusNoContent {
		t.Fatalf("stage all = %d: %s", w.Code, w.Body)
	}
	if got := stagedPaths(t, root); !slices.Equal(got, []string{"sub/in.txt", "sub/new.txt"}) {
		t.Fatalf("stage all staged %v, want only the Workspace's files", got)
	}
}

func TestSubfolderWorkspaceUnstageAllStaysInsideTheFolder(t *testing.T) {
	root, sub := subfolderWorkspace(t)
	fixtureGit(t, root, "add", "-A")
	mux := gitOpsTestRoutes(t, sub)
	if w := gitOpsPost(t, mux, "stage-all", obj{"action": "unstage"}); w.Code != http.StatusNoContent {
		t.Fatalf("unstage all = %d: %s", w.Code, w.Body)
	}
	if got := stagedPaths(t, root); !slices.Equal(got, []string{"new-out.txt", "out.txt"}) {
		t.Fatalf("unstage all left %v staged, want the files outside the Workspace", got)
	}
}

func TestSubfolderWorkspaceUnbornUnstageAllStaysInsideTheFolder(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, root, "init", "-q", "--template=")
	makeGitFile(t, sub, "in.txt", "inside\n")
	makeGitFile(t, root, "out.txt", "outside\n")
	fixtureGit(t, root, "add", "-A")
	mux := gitOpsTestRoutes(t, sub)
	if w := gitOpsPost(t, mux, "stage-all", obj{"action": "unstage"}); w.Code != http.StatusNoContent {
		t.Fatalf("unstage all = %d: %s", w.Code, w.Body)
	}
	if got := stagedPaths(t, root); !slices.Equal(got, []string{"out.txt"}) {
		t.Fatalf("unstage all left %v staged, want the file outside the Workspace", got)
	}
}

func TestSubfolderWorkspaceStashKeepsFilesOutsideTheFolder(t *testing.T) {
	root, sub := subfolderWorkspace(t)
	mux := gitOpsTestRoutes(t, sub)
	if w := gitOpsPost(t, mux, "stash", obj{"action": "push"}); w.Code != http.StatusOK {
		t.Fatalf("stash push = %d: %s", w.Code, w.Body)
	}
	if got := readFixture(t, filepath.Join(root, "out.txt")); got != "outside edited\n" {
		t.Fatalf("stash took the edit outside the Workspace: out.txt = %q", got)
	}
	if got := readFixture(t, filepath.Join(root, "new-out.txt")); got != "outside new\n" {
		t.Fatalf("stash took the new file outside the Workspace: new-out.txt = %q", got)
	}
	if got := readFixture(t, filepath.Join(sub, "in.txt")); got != "inside\n" {
		t.Fatalf("stash left the Workspace's edit: in.txt = %q", got)
	}
	if got := readFixture(t, filepath.Join(sub, "new.txt")); got != "<missing>" {
		t.Fatalf("stash left the Workspace's new file: new.txt = %q", got)
	}
	// The Workspace's own stash comes back.
	if w := gitOpsPost(t, mux, "stash", obj{"action": "pop", "oid": fixtureGitOutput(t, root, "rev-parse", "stash@{0}")}); w.Code != http.StatusOK {
		t.Fatalf("stash pop = %d: %s", w.Code, w.Body)
	}
	if got := readFixture(t, filepath.Join(sub, "in.txt")); got != "inside edited\n" {
		t.Fatalf("stash pop did not restore in.txt: %q", got)
	}
}

// A stash made elsewhere in the repository changes files outside the
// Workspace; applying or dropping it from here is refused.
func TestSubfolderWorkspaceRefusesStashesThatReachOutside(t *testing.T) {
	root, sub := subfolderWorkspace(t)
	fixtureGit(t, root, "stash", "push", "--include-untracked")
	mux := gitOpsTestRoutes(t, sub)
	for _, action := range []string{"apply", "pop", "drop"} {
		if w := gitOpsPost(t, mux, "stash", obj{"action": action, "oid": fixtureGitOutput(t, root, "rev-parse", "stash@{0}")}); w.Code != http.StatusConflict {
			t.Fatalf("stash %s of a repository-wide stash = %d, want 409: %s", action, w.Code, w.Body)
		}
	}
	if got := readFixture(t, filepath.Join(root, "out.txt")); got != "outside\n" {
		t.Fatalf("a refused stash changed out.txt: %q", got)
	}
	if list := fixtureGitOutput(t, root, "stash", "list"); list == "" {
		t.Fatal("a refused drop removed the stash")
	}
}

func TestSubfolderWorkspaceCommitRefusesChangesStagedOutside(t *testing.T) {
	root, sub := subfolderWorkspace(t)
	fixtureGit(t, root, "add", "out.txt", "sub/in.txt")
	head := fixtureGitOutput(t, root, "rev-parse", "HEAD")
	mux := gitOpsTestRoutes(t, sub)
	if w := gitOpsPost(t, mux, "commit", obj{"message": "inside only"}); w.Code != http.StatusConflict {
		t.Fatalf("commit with a change staged outside the Workspace = %d, want 409: %s", w.Code, w.Body)
	}
	if got := fixtureGitOutput(t, root, "rev-parse", "HEAD"); got != head {
		t.Fatal("commit included a change staged outside the Workspace")
	}
	fixtureGit(t, root, "reset", "-q", "HEAD", "--", "out.txt")
	if w := gitOpsPost(t, mux, "commit", obj{"message": "inside only"}); w.Code != http.StatusOK {
		t.Fatalf("commit of the Workspace's change = %d: %s", w.Code, w.Body)
	}
	if got := fixtureGitOutput(t, root, "show", "--name-only", "--format=", "HEAD"); got != "sub/in.txt" {
		t.Fatalf("commit holds %q", got)
	}
}

// Discard names a path relative to the Workspace; the same name at the
// repository's top is a different file and stays.
func TestSubfolderWorkspaceDiscardStaysInsideTheFolder(t *testing.T) {
	root, sub := subfolderWorkspace(t)
	mux := gitOpsTestRoutes(t, sub)
	for _, name := range []string{"out.txt", "new-out.txt"} {
		gitOpsPost(t, mux, "discard", obj{"path": name})
	}
	if got := readFixture(t, filepath.Join(root, "out.txt")); got != "outside edited\n" {
		t.Fatalf("discard reverted out.txt outside the Workspace: %q", got)
	}
	if got := readFixture(t, filepath.Join(root, "new-out.txt")); got != "outside new\n" {
		t.Fatalf("discard removed new-out.txt outside the Workspace: %q", got)
	}
	for _, name := range []string{"in.txt", "new.txt"} {
		if w := gitOpsPost(t, mux, "discard", obj{"path": name}); w.Code != http.StatusNoContent {
			t.Fatalf("discard %s = %d: %s", name, w.Code, w.Body)
		}
	}
	if in, added := readFixture(t, filepath.Join(sub, "in.txt")), readFixture(t, filepath.Join(sub, "new.txt")); in != "inside\n" || added != "<missing>" {
		t.Fatalf("discard inside the Workspace: in.txt = %q, new.txt = %q", in, added)
	}
}

// A hunk in a sub-folder Workspace is judged by the path it changes: a
// filter on paths elsewhere in the repository does not refuse it, a filter
// on its own path does.
func TestSubfolderWorkspaceHunkIsJudgedByItsOwnPath(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	root, sub := subfolderWorkspace(t)
	fixtureGit(t, root, "config", "filter.mark.clean", "cat")
	fixtureGit(t, root, "config", "filter.mark.smudge", "cat")
	makeGitFile(t, root, ".gitattributes", "/out.txt filter=mark\n*.dat filter=mark\n")
	makeGitFile(t, sub, "s.dat", "data\n")
	fixtureGit(t, root, "add", ".gitattributes", "sub/s.dat")
	fixtureGit(t, root, "commit", "-qm", "filters")
	makeGitFile(t, sub, "s.dat", "data edited\n")
	mux := gitOpsTestRoutes(t, sub)
	patchOf := func(path string) string {
		t.Helper()
		w := gitOpsGet(t, mux, "diff?side=unstaged&path="+path)
		var diff gitDiff
		if err := json.Unmarshal(w.Body.Bytes(), &diff); err != nil || !strings.Contains(diff.Diff, "@@") {
			t.Fatalf("diff of %s = %d %v %q", path, w.Code, err, w.Body)
		}
		return diff.Diff
	}
	inside, filtered := patchOf("in.txt"), patchOf("s.dat")
	for _, action := range []string{"stage", "discard"} {
		w := gitOpsPost(t, mux, "hunk", obj{"action": action, "patch": filtered})
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Git 필터(mark)") {
			t.Fatalf("%s of a hunk of a filtered path = %d %s", action, w.Code, w.Body)
		}
	}
	// A path that climbs out of the Workspace is not taken at its word.
	attributes := "/out.txt filter=mark\n*.dat filter=mark\n"
	climbing := "diff --git a/../.gitattributes b/../.gitattributes\n--- a/../.gitattributes\n+++ b/../.gitattributes\n@@ -1,2 +1 @@\n /out.txt filter=mark\n-*.dat filter=mark\n"
	for _, action := range []string{"stage", "discard"} {
		w := gitOpsPost(t, mux, "hunk", obj{"action": action, "patch": climbing})
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Git 필터(mark)") {
			t.Fatalf("%s of a hunk that climbs out of the Workspace = %d %s", action, w.Code, w.Body)
		}
	}
	if got := readFixture(t, filepath.Join(root, ".gitattributes")); got != attributes {
		t.Fatalf("a refused hunk changed .gitattributes: %q", got)
	}
	if got := stagedPaths(t, root); len(got) != 0 {
		t.Fatalf("refused hunks staged %v", got)
	}
	if w := gitOpsPost(t, mux, "hunk", obj{"action": "stage", "patch": inside}); w.Code != http.StatusNoContent {
		t.Fatalf("staging a hunk beside filtered paths = %d %s", w.Code, w.Body)
	}
	if got := stagedPaths(t, root); !slices.Equal(got, []string{"sub/in.txt"}) {
		t.Fatalf("staged %v, want the hunk's file only", got)
	}
	// Unstaged with the patch the staged side shows, as the review does.
	staged := func(path string) string {
		t.Helper()
		w := gitOpsGet(t, mux, "diff?side=staged&path="+path)
		var diff gitDiff
		if err := json.Unmarshal(w.Body.Bytes(), &diff); err != nil || !strings.Contains(diff.Diff, "@@") {
			t.Fatalf("staged diff of %s = %d %v %q", path, w.Code, err, w.Body)
		}
		return diff.Diff
	}
	if w := gitOpsPost(t, mux, "hunk", obj{"action": "unstage", "patch": staged("in.txt")}); w.Code != http.StatusNoContent {
		t.Fatalf("unstaging the hunk = %d %s", w.Code, w.Body)
	}
	if got := stagedPaths(t, root); len(got) != 0 {
		t.Fatalf("after unstaging the hunk: staged %v", got)
	}
	// A file Git does not track yet: its patch adds the whole file.
	if w := gitOpsPost(t, mux, "hunk", obj{"action": "stage", "patch": patchOf("new.txt")}); w.Code != http.StatusNoContent {
		t.Fatalf("staging a new file's hunk = %d %s", w.Code, w.Body)
	}
	if got := stagedPaths(t, root); !slices.Equal(got, []string{"sub/new.txt"}) {
		t.Fatalf("staged %v, want the new file only", got)
	}
	if w := gitOpsPost(t, mux, "hunk", obj{"action": "unstage", "patch": staged("new.txt")}); w.Code != http.StatusNoContent {
		t.Fatalf("unstaging the new file's hunk = %d %s", w.Code, w.Body)
	}
	if got := stagedPaths(t, root); len(got) != 0 {
		t.Fatalf("after unstaging the new file: staged %v", got)
	}
	if w := gitOpsPost(t, mux, "hunk", obj{"action": "discard", "patch": inside}); w.Code != http.StatusNoContent {
		t.Fatalf("discarding a hunk beside filtered paths = %d %s", w.Code, w.Body)
	}
	if got := readFixture(t, filepath.Join(sub, "in.txt")); got != "inside\n" {
		t.Fatalf("in.txt after the discard: %q", got)
	}
	if got := readFixture(t, filepath.Join(sub, "s.dat")); got != "data edited\n" {
		t.Fatalf("a refused hunk changed s.dat: %q", got)
	}
}

// hunkPatches cuts a file's diff into one patch per hunk the way the review
// screen does: the lines before the first hunk, then that hunk alone.
func hunkPatches(t *testing.T, diff string) []string {
	t.Helper()
	header, rest, found := strings.Cut(diff, "\n@@ ")
	if !found {
		t.Fatalf("no hunk in %q", diff)
	}
	var patches []string
	for hunk := range strings.SplitSeq(strings.TrimSuffix(rest, "\n"), "\n@@ ") {
		patches = append(patches, header+"\n@@ "+hunk+"\n")
	}
	return patches
}

// The review screen sends one hunk of a file with the file's Git headers. In
// a sub-folder Workspace that patch must reach the file, and so must a plain
// unified diff, whose paths Git reads from the folder by itself.
func TestSubfolderWorkspaceAppliesOneHunkOfSeveral(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	root, sub := subfolderWorkspace(t)
	var lines []string
	for n := 1; n <= 20; n++ {
		lines = append(lines, fmt.Sprintf("line %d", n))
	}
	makeGitFile(t, sub, "many.txt", strings.Join(lines, "\n")+"\n")
	fixtureGit(t, root, "add", "sub/many.txt")
	fixtureGit(t, root, "commit", "-qm", "many")
	lines[1], lines[18] = "line 2 edited", "line 19 edited"
	makeGitFile(t, sub, "many.txt", strings.Join(lines, "\n")+"\n")
	mux := gitOpsTestRoutes(t, sub)
	diffOf := func(side string) string {
		t.Helper()
		w := gitOpsGet(t, mux, "diff?side="+side+"&path=many.txt")
		var diff gitDiff
		if err := json.Unmarshal(w.Body.Bytes(), &diff); err != nil {
			t.Fatalf("%s diff = %d %v %q", side, w.Code, err, w.Body)
		}
		return diff.Diff
	}
	staged := func() string { return fixtureGitOutput(t, root, "diff", "--cached", "--", "sub/many.txt") }
	hunks := hunkPatches(t, diffOf("unstaged"))
	if len(hunks) != 2 || !strings.HasPrefix(hunks[1], "diff --git a/many.txt b/many.txt\n") || strings.Contains(hunks[1], "line 2 edited") {
		t.Fatalf("hunk patches = %q", hunks)
	}
	if w := gitOpsPost(t, mux, "hunk", obj{"action": "stage", "patch": hunks[1]}); w.Code != http.StatusNoContent {
		t.Fatalf("staging the second hunk = %d %s", w.Code, w.Body)
	}
	if got := staged(); !strings.Contains(got, "+line 19 edited") || strings.Contains(got, "line 2 edited") {
		t.Fatalf("after staging the second hunk, staged:\n%s", got)
	}
	// The first hunk as a plain unified diff: no "diff --git", no "index".
	_, plain, _ := strings.Cut(hunks[0], "\n--- ")
	plain = "--- " + plain
	if strings.Contains(plain, "diff --git") || !strings.HasPrefix(plain, "--- a/many.txt\n+++ b/many.txt\n@@ ") {
		t.Fatalf("plain patch = %q", plain)
	}
	if w := gitOpsPost(t, mux, "hunk", obj{"action": "stage", "patch": plain}); w.Code != http.StatusNoContent {
		t.Fatalf("staging a plain unified diff = %d %s", w.Code, w.Body)
	}
	if got := staged(); !strings.Contains(got, "+line 19 edited") || !strings.Contains(got, "+line 2 edited") {
		t.Fatalf("after staging both hunks, staged:\n%s", got)
	}
	if got := stagedPaths(t, root); !slices.Equal(got, []string{"sub/many.txt"}) {
		t.Fatalf("staged %v", got)
	}
	// One hunk of the staged side goes back, and the other is discarded
	// from the working tree once nothing of the file is staged.
	back := hunkPatches(t, diffOf("staged"))
	if len(back) != 2 {
		t.Fatalf("staged hunks = %q", back)
	}
	if w := gitOpsPost(t, mux, "hunk", obj{"action": "unstage", "patch": back[0]}); w.Code != http.StatusNoContent {
		t.Fatalf("unstaging the first hunk = %d %s", w.Code, w.Body)
	}
	if got := staged(); !strings.Contains(got, "+line 19 edited") || strings.Contains(got, "line 2 edited") {
		t.Fatalf("after unstaging the first hunk, staged:\n%s", got)
	}
	if w := gitOpsPost(t, mux, "hunk", obj{"action": "discard", "patch": hunkPatches(t, diffOf("unstaged"))[0]}); w.Code != http.StatusNoContent {
		t.Fatalf("discarding the first hunk = %d %s", w.Code, w.Body)
	}
	lines[1] = "line 2"
	if got := readFixture(t, filepath.Join(sub, "many.txt")); got != strings.Join(lines, "\n")+"\n" {
		t.Fatalf("many.txt after discarding the first hunk:\n%s", got)
	}
}
