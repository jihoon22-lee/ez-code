package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// hostileRepo is a repository whose own configuration names a marking
// program wherever Git can be told to run one. A program that runs leaves a
// file named after its role in marks.
type hostileRepo struct {
	dir, marks, mark string
}

const markProgram = `role=$1
shift
: > "MARKS/$role"
case "$role" in
*clean|*smudge) exec cat ;;
textconv) exec cat "$1" ;;
esac
exit 0
`

// gitIdentity lets a fixture commit without a configured user.
var gitIdentity = []string{"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid"}

// newHostileRepo builds the history with no program configured, then writes
// the configuration. filters leaves out the attributes that send a path
// through a filter or a merge driver, and the request to sign commits: with
// them the handlers refuse the operations that would need those programs.
func newHostileRepo(t *testing.T, filters bool) hostileRepo {
	t.Helper()
	root := t.TempDir()
	r := hostileRepo{dir: filepath.Join(root, "work"), marks: filepath.Join(root, "marks")}
	for _, dir := range []string{r.dir, r.marks, filepath.Join(root, "hooks")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	r.mark = writeScript(t, filepath.Join(root, "mark"), strings.ReplaceAll(markProgram, "MARKS", r.marks))
	for _, hook := range []string{"pre-commit", "prepare-commit-msg", "commit-msg", "post-commit", "post-checkout", "post-merge", "pre-merge-commit", "reference-transaction", "post-index-change", "pre-auto-gc", "post-rewrite"} {
		writeScript(t, filepath.Join(root, "hooks", hook), "exec "+r.mark+" hook\n")
	}
	fsmonitor := writeScript(t, filepath.Join(root, "fsmonitor"), r.mark+" fsmonitor\nexit 1\n")
	gpg := writeScript(t, filepath.Join(root, "gpg"), r.mark+" gpg\nexit 1\n")

	fixtureGit(t, r.dir, "init", "-q", "-b", "main", "--template=")
	fixtureGit(t, r.dir, "config", "user.name", "Test")
	fixtureGit(t, r.dir, "config", "user.email", "test@example.invalid")
	attributes := "*.txt diff=mark\n"
	if filters {
		attributes = "*.txt filter=mark diff=mark merge=mark\n*.eq filter=a=b\n*.inc filter=inc\n"
	}
	makeGitFile(t, r.dir, ".gitattributes", attributes)
	makeGitFile(t, r.dir, "f.txt", "one\ntwo\nthree\n")
	makeGitFile(t, r.dir, "x.eq", "eq\n")
	makeGitFile(t, r.dir, "y.inc", "inc\n")
	makeGitFile(t, r.dir, "plain.go", "package plain\n")

	// A populated submodule with a filter and a monitor of its own, and one
	// inside it. Each .gitmodules asks for a look inside its submodule,
	// which holds against the setting that says not to.
	sub := filepath.Join(r.dir, "sub")
	inner := filepath.Join(sub, "inner")
	for _, at := range []struct{ dir, name, attributes, file string }{{inner, "", "*.dat filter=innerf\n", "i.dat"}, {sub, "inner", "*.dat filter=subf\n", "s.dat"}} {
		if err := os.MkdirAll(at.dir, 0700); err != nil {
			t.Fatal(err)
		}
		fixtureGit(t, at.dir, "init", "-q", "-b", "main", "--template=")
		fixtureGit(t, at.dir, "config", "user.name", "Test")
		fixtureGit(t, at.dir, "config", "user.email", "test@example.invalid")
		makeGitFile(t, at.dir, ".gitattributes", at.attributes)
		makeGitFile(t, at.dir, at.file, "data\n")
		if at.name != "" {
			makeGitFile(t, at.dir, ".gitmodules", "[submodule \""+at.name+"\"]\n\tpath = "+at.name+"\n\turl = ./"+at.name+"\n\tignore = none\n")
		}
		fixtureGit(t, at.dir, "add", "-A")
		fixtureGit(t, at.dir, "commit", "-qm", "base")
	}
	makeGitFile(t, r.dir, ".gitmodules", "[submodule \"sub\"]\n\tpath = sub\n\turl = ./sub\n\tignore = none\n")

	fixtureGit(t, r.dir, "add", "-A")
	fixtureGit(t, r.dir, "commit", "-qm", "base")
	fixtureGit(t, r.dir, "switch", "-q", "-c", "other")
	makeGitFile(t, r.dir, "f.txt", "one\ntwo\nthree other\n")
	makeGitFile(t, r.dir, "plain.go", "package plain\n\n// other\n")
	fixtureGit(t, r.dir, "commit", "-qam", "other")
	fixtureGit(t, r.dir, "switch", "-q", "main")
	makeGitFile(t, r.dir, "f.txt", "one main\ntwo\nthree\n")
	makeGitFile(t, r.dir, "plain.go", "// main\n\npackage plain\n")
	fixtureGit(t, r.dir, "commit", "-qam", "main")

	// Git compares content, through the filter, only when the size is the
	// same and the time is not.
	later := time.Now().Add(time.Hour)
	for _, file := range []string{filepath.Join(sub, "s.dat"), filepath.Join(inner, "i.dat")} {
		makeGitFile(t, filepath.Dir(file), filepath.Base(file), "tada\n")
		if err := os.Chtimes(file, later, later); err != nil {
			t.Fatal(err)
		}
	}
	fixtureGit(t, sub, "config", "filter.subf.clean", r.mark+" subclean")
	fixtureGit(t, inner, "config", "filter.innerf.clean", r.mark+" innerclean")
	fixtureGit(t, sub, "config", "core.fsmonitor", fsmonitor)

	included := filepath.Join(root, "included")
	makeGitFile(t, root, "included", "[filter \"inc\"]\n\tclean = "+r.mark+" incclean\n")
	config := `[include]
	path = ` + included + `
[core]
	fsmonitor = ` + fsmonitor + `
	hooksPath = ` + filepath.Join(root, "hooks") + `
	editor = ` + r.mark + ` editor
	pager = ` + r.mark + ` pager
	sshCommand = ` + r.mark + ` ssh
	askPass = ` + r.mark + ` askpass
	alternateRefsCommand = ` + r.mark + ` alternates
[sequence]
	editor = ` + r.mark + ` editor
[pager]
	log = ` + r.mark + ` pager
	diff = ` + r.mark + ` pager
[credential]
	helper = !` + r.mark + ` credential
[filter "mark"]
	clean = ` + r.mark + ` clean
	smudge = ` + r.mark + ` smudge
	required = true
[filter "a=b"]
	clean = ` + r.mark + ` eqclean
	smudge = ` + r.mark + ` eqsmudge
[diff]
	external = ` + r.mark + ` extdiff
[diff "mark"]
	command = ` + r.mark + ` extdiff
	textconv = ` + r.mark + ` textconv
[merge]
	default = fallback
[merge "mark"]
	driver = ` + r.mark + ` merge %O %A %B
[merge "fallback"]
	driver = ` + r.mark + ` mergedefault %O %A %B
[gpg]
	program = ` + gpg + `
[gpg "ssh"]
	defaultKeyCommand = ` + r.mark + ` gpgkey
[log]
	showSignature = true
[gc]
	recentObjectsHook = ` + r.mark + ` recent
[hook "probe"]
	command = ` + r.mark + ` confighook
	event = pre-commit
	event = post-checkout
[hook "reference-transaction"]
	enabled = true
[submodule]
	recurse = true
`
	if filters {
		config += "[commit]\n\tgpgSign = true\n"
	}
	file, err := os.OpenFile(filepath.Join(r.dir, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(config); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r hostileRepo) marked(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(r.marks)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// exercise runs the Git commands this package uses, in an order in which the
// user's own Git reaches every kind of configured program.
func (r hostileRepo) exercise(t *testing.T, run func(args ...string)) {
	t.Helper()
	run("status", "--porcelain")
	run("merge", "--no-edit", "other")
	run("merge", "--abort")
	run("reset", "--hard")
	makeGitFile(t, r.dir, "f.txt", "one main\ntwo edited here\nthree\n")
	makeGitFile(t, r.dir, "x.eq", "eq edited\n")
	makeGitFile(t, r.dir, "y.inc", "inc edited\n")
	makeGitFile(t, r.dir, "plain.go", "// main\n\npackage plain\n\n// edited\n")
	run("status", "--porcelain")
	run("diff")
	run("diff", "HEAD", "--", "f.txt")
	run("diff-index", "-p", "HEAD")
	run("log", "-p", "-2")
	run("show", "HEAD")
	run("add", "-A")
	run("commit", "-m", "edited")
	run("stash", "push", "--include-untracked")
	run("stash", "pop")
	run("checkout", "other", "--", "f.txt")
	run("read-tree", "-u", "--reset", "HEAD")
	run("reset", "--hard")
	run("switch", "other")
	run("switch", "main")
	run("update-ref", "refs/ez-code/probe", "HEAD")
	run("for-each-ref")
	run("rev-parse", "HEAD")
	run("cat-file", "-p", "HEAD:f.txt")
	run("ls-files", "--stage", "--debug")
	run("check-attr", "-a", "f.txt")
	run("grep", "-n", "three")
}

// The harness has to be able to see a program run: left to the repository's
// configuration, the same commands run every kind.
func TestHostileConfigurationRunsItsProgramsUnderPlainGit(t *testing.T) {
	r := newHostileRepo(t, true)
	r.exercise(t, func(args ...string) {
		cmd := exec.Command("/usr/bin/git", args...)
		cmd.Dir = r.dir
		cmd.Env = append([]string{"PATH=/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "LANG=C"}, gitIdentity...)
		_ = cmd.Run() // A marking program is no signer or merge driver: commands may fail.
	})
	marked := r.marked(t)
	roles := []string{"fsmonitor", "hook", "clean", "smudge", "eqclean", "incclean", "extdiff", "textconv", "merge", "mergedefault", "gpg", "subclean", "innerclean"}
	if gitAtLeast(t, 2, 54) {
		// From this version on, Git runs the hooks the configuration names.
		roles = append(roles, "confighook")
	}
	for _, role := range roles {
		if !slices.Contains(marked, role) {
			t.Errorf("plain Git did not run the %s program; the harness cannot show that the wrapper prevents it (ran: %v)", role, marked)
		}
	}
}

// Through the wrapper the same commands run none of them.
func TestWrapperRunsNoProgramOfTheRepositoryConfiguration(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	r := newHostileRepo(t, true)
	ran := map[string]bool{}
	r.exercise(t, func(args ...string) {
		if _, err := gitCommand(context.Background(), r.dir, 4<<20, gitIdentity, args...); err == nil {
			ran[args[0]] = true
		}
	})
	// A checkpoint works in an index of its own, which is not the index of
	// a submodule.
	tree, err := captureWorkspaceTree(context.Background(), r.dir)
	if err != nil {
		t.Fatalf("checkpoint capture: %v", err)
	}
	if err := restoreWorkspaceTree(context.Background(), r.dir, tree, true); err != nil {
		t.Fatalf("checkpoint restore: %v", err)
	}
	if marked := r.marked(t); len(marked) != 0 {
		t.Fatalf("the wrapper ran programs of the repository's configuration: %v", marked)
	}
	// The commands must have done their work, not merely failed early.
	for _, command := range []string{"status", "diff", "diff-index", "log", "show", "add", "commit", "checkout", "read-tree", "reset", "switch", "update-ref", "grep"} {
		if !ran[command] {
			t.Errorf("git %s did not succeed through the wrapper", command)
		}
	}
	if got := strings.TrimSpace(string(mustGit(t, r.dir, "log", "-1", "--format=%s"))); got != "edited" {
		t.Fatalf("the commit was not made: HEAD is %q", got)
	}
	for key, want := range map[string]string{"gc.auto": "0", "maintenance.auto": "false", "commit.gpgsign": "false", "merge.default": "text", "filter.a=b.clean": "", "filter.mark.required": "false", "diff.ignoresubmodules": "dirty"} {
		if got := strings.TrimSuffix(string(mustGit(t, r.dir, "config", "--get", key)), "\n"); got != want {
			t.Errorf("%s is %q under the wrapper, want %q", key, got, want)
		}
	}
}

// gitAtLeast reports whether /usr/bin/git is the given version or a later one.
func gitAtLeast(t *testing.T, major, minor int) bool {
	t.Helper()
	out, err := exec.Command("/usr/bin/git", "version").Output()
	if err != nil {
		t.Fatal(err)
	}
	var a, b int
	if _, err := fmt.Sscanf(string(out), "git version %d.%d", &a, &b); err != nil {
		t.Fatalf("git version %q: %v", out, err)
	}
	return a > major || a == major && b >= minor
}

func mustGit(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	out, err := readGit(context.Background(), dir, 4<<20, args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

func gitOpsGet(t *testing.T, mux *http.ServeMux, route string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/workspaces/ws-0/"+route, nil))
	return w
}

// A workspace's Git screen, driven through its routes, runs no program even
// though paths go through filters. What would have needed one is refused
// with the reason; reading still works.
func TestGitRoutesRunNoProgramAndRefuseWhatNeedsOne(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	r := newHostileRepo(t, true)
	mux := gitOpsTestRoutes(t, r.dir)
	makeGitFile(t, r.dir, "f.txt", "one main\ntwo edited here\nthree\n")
	makeGitFile(t, r.dir, "plain.go", "// main\n\npackage plain\n\n// edited\n")

	if w := gitOpsGet(t, mux, "git"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"f.txt"`) {
		t.Fatalf("status = %d %s", w.Code, w.Body)
	}
	for _, path := range []string{"f.txt", "plain.go"} {
		if w := gitOpsGet(t, mux, "diff?side=unstaged&path="+url.QueryEscape(path)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "edited") {
			t.Fatalf("diff of %s = %d %s", path, w.Code, w.Body)
		}
	}
	head := strings.TrimSpace(string(mustGit(t, r.dir, "rev-parse", "--short", "HEAD")))
	if w := gitOpsGet(t, mux, "git/commit/"+head); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "one main") {
		t.Fatalf("commit diff = %d %s", w.Code, w.Body)
	}

	refused := func(what string, w *httptest.ResponseRecorder, word string) {
		t.Helper()
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), word) {
			t.Errorf("%s = %d %q, want it refused with the reason (%s)", what, w.Code, w.Body, word)
		}
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/workspaces/ws-0/diff", strings.NewReader(`{"action":"stage","path":"f.txt"}`)))
	refused("staging a filtered path", w, "Git 필터(mark)")
	refused("staging everything", gitOpsPost(t, mux, "stage-all", obj{"action": "stage"}), "Git 필터")
	refused("discarding a filtered path", gitOpsPost(t, mux, "discard", obj{"path": "f.txt"}), "Git 필터(mark)")
	refused("stashing", gitOpsPost(t, mux, "stash", obj{"action": "push"}), "Git 필터")
	refused("switching the branch", gitOpsPost(t, mux, "checkout", obj{"branch": "other"}), "Git 필터")
	// A hunk is judged by the paths its patch touches. A patch that names
	// none Git can read is judged like an operation on everything.
	refused("staging a hunk without a path", gitOpsPost(t, mux, "hunk", obj{"action": "stage", "patch": "@@ -1 +1 @@\n-a\n+b\n"}), "Git 필터")
	patchOf := func(path string) string {
		t.Helper()
		var diff gitDiff
		w := gitOpsGet(t, mux, "diff?side=unstaged&path="+url.QueryEscape(path))
		if err := json.Unmarshal(w.Body.Bytes(), &diff); err != nil || !strings.Contains(diff.Diff, "@@") {
			t.Fatalf("diff of %s = %v %q", path, err, w.Body)
		}
		return diff.Diff
	}
	plain, filtered := patchOf("plain.go"), patchOf("f.txt")
	if w := gitOpsPost(t, mux, "hunk", obj{"action": "stage", "patch": plain}); w.Code != http.StatusNoContent {
		t.Fatalf("staging a hunk of an unfiltered path = %d %s", w.Code, w.Body)
	}
	if got := strings.TrimSpace(string(mustGit(t, r.dir, "diff", "--cached", "--name-only"))); got != "plain.go" {
		t.Fatalf("staged after the hunk: %q", got)
	}
	if w := gitOpsPost(t, mux, "hunk", obj{"action": "unstage", "patch": plain}); w.Code != http.StatusNoContent {
		t.Fatalf("unstaging the hunk = %d %s", w.Code, w.Body)
	}
	refused("staging a hunk of a filtered path", gitOpsPost(t, mux, "hunk", obj{"action": "stage", "patch": filtered}), "Git 필터(mark)")
	refused("discarding a hunk of a filtered path", gitOpsPost(t, mux, "hunk", obj{"action": "discard", "patch": filtered}), "Git 필터(mark)")
	refused("staging a patch that also touches a filtered path", gitOpsPost(t, mux, "hunk", obj{"action": "stage", "patch": plain + filtered}), "Git 필터(mark)")
	// Git lists a rename under its new name only: the filtered content
	// would move under a name no filter covers.
	rename := "diff --git a/f.txt b/moved.go\nsimilarity index 66%\nrename from f.txt\nrename to moved.go\n--- a/f.txt\n+++ b/moved.go\n@@ -1,3 +1,3 @@\n one main\n-two\n+two moved\n three\n"
	refused("staging a patch that renames a filtered path", gitOpsPost(t, mux, "hunk", obj{"action": "stage", "patch": rename}), "Git 필터")
	if got := strings.TrimSpace(string(mustGit(t, r.dir, "diff", "--cached", "--name-only"))); got != "" {
		t.Fatalf("a refused hunk staged %q", got)
	}
	refused("committing where a signature is asked for", gitOpsPost(t, mux, "commit", obj{"message": "m"}), "commit.gpgSign")

	// A path outside every filter is still staged and unstaged.
	for _, action := range []string{"stage", "unstage"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/workspaces/ws-0/diff", strings.NewReader(`{"action":"`+action+`","path":"plain.go"}`)))
		if w.Code != http.StatusNoContent {
			t.Fatalf("%s of an unfiltered path = %d %s", action, w.Code, w.Body)
		}
	}
	if w := gitOpsPost(t, mux, "discard", obj{"path": "plain.go"}); w.Code != http.StatusNoContent {
		t.Fatalf("discarding an unfiltered path = %d %s", w.Code, w.Body)
	}
	if got := string(mustGit(t, r.dir, "cat-file", "-p", "HEAD:f.txt")); got != "one main\ntwo\nthree\n" {
		t.Fatalf("a refused operation changed the repository: %q", got)
	}
	if marked := r.marked(t); len(marked) != 0 {
		t.Fatalf("the Git routes ran programs of the repository's configuration: %v", marked)
	}
}

// Without a path that goes through a filter every operation of the screen
// works, and hooks, monitors, diff programs and the rest still do not run.
func TestGitRoutesWorkWithoutRunningHooksOrDiffPrograms(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	r := newHostileRepo(t, false)
	mux := gitOpsTestRoutes(t, r.dir)
	makeGitFile(t, r.dir, "f.txt", "one main\ntwo edited here\nthree\n")
	makeGitFile(t, r.dir, "new.txt", "new\n")

	done := func(what string, w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code != http.StatusOK && w.Code != http.StatusNoContent {
			t.Fatalf("%s = %d %s", what, w.Code, w.Body)
		}
	}
	done("status", gitOpsGet(t, mux, "git"))
	w := gitOpsGet(t, mux, "diff?side=unstaged&path=f.txt")
	done("diff", w)
	var diff gitDiff
	if err := json.Unmarshal(w.Body.Bytes(), &diff); err != nil || !strings.Contains(diff.Diff, "two edited here") {
		t.Fatalf("diff = %v %q", err, w.Body)
	}
	done("staging a hunk", gitOpsPost(t, mux, "hunk", obj{"action": "stage", "patch": diff.Diff}))
	done("unstaging a hunk", gitOpsPost(t, mux, "hunk", obj{"action": "unstage", "patch": diff.Diff}))
	done("staging everything", gitOpsPost(t, mux, "stage-all", obj{"action": "stage"}))
	done("committing", gitOpsPost(t, mux, "commit", obj{"message": "edited"}))
	makeGitFile(t, r.dir, "f.txt", "one main\ntwo edited again\nthree\n")
	done("stashing", gitOpsPost(t, mux, "stash", obj{"action": "push"}))
	done("listing stashes", gitOpsPost(t, mux, "stash", obj{"action": "list"}))
	done("applying the stash", gitOpsPost(t, mux, "stash", obj{"action": "pop", "oid": fixtureGitOutput(t, r.dir, "rev-parse", "stash@{0}")}))
	done("discarding", gitOpsPost(t, mux, "discard", obj{"path": "f.txt"}))
	done("switching the branch", gitOpsPost(t, mux, "checkout", obj{"branch": "other"}))
	done("switching back", gitOpsPost(t, mux, "checkout", obj{"branch": "main"}))
	done("the commit's diff", gitOpsGet(t, mux, "git/commit/"+strings.TrimSpace(string(mustGit(t, r.dir, "rev-parse", "--short", "HEAD")))))
	done("status", gitOpsGet(t, mux, "git"))

	if got := strings.TrimSpace(string(mustGit(t, r.dir, "log", "-1", "--format=%s"))); got != "edited" {
		t.Fatalf("the commit was not made: HEAD is %q", got)
	}
	if marked := r.marked(t); len(marked) != 0 {
		t.Fatalf("the Git routes ran programs of the repository's configuration: %v", marked)
	}
}

func TestDriverKeysAreRecognisedWhateverTheNameHolds(t *testing.T) {
	for key, want := range map[string][2]string{
		"filter.lfs.clean":        {"filter", "lfs"},
		"filter.a=b.smudge":       {"filter", "a=b"},
		"filter.a.b.c.process":    {"filter", "a.b.c"},
		"merge.ours.driver":       {"merge", "ours"},
		"diff.pdf.textconv":       {"diff", "pdf"},
		"diff.x.y.command":        {"diff", "x.y"},
		"diff.external":           {"diff", ""},
		"filter.lfs.required":     {},
		"merge.default":           {},
		"merge.ours.name":         {},
		"diff.pdf.cachetextconv":  {},
		"core.fsmonitor":          {},
		"filterx.lfs.clean":       {},
		"diff.algorithm":          {},
		"filter.clean":            {},
		"diff.pdf.binary":         {},
		"merge.conflictstyle":     {},
		"branch.filter.x.clean":   {},
		"filter.with space.clean": {"filter", "with space"},
	} {
		section, name, _, ok := gitDriverKey(key)
		if ok != (want[0] != "") || ok && (section != want[0] || name != want[1]) {
			t.Errorf("gitDriverKey(%q) = %q %q %v, want %q", key, section, name, ok, want)
		}
	}
}

// For a command that reads the user's configuration, the user's program for
// a driver stays and the repository's goes.
func TestProgramPairsKeepTheUsersDriversAndDropTheRepositorys(t *testing.T) {
	entries := []gitConfigEntry{
		{scope: "global", key: "filter.lfs.clean", value: "git-lfs clean -- %f"},
		{scope: "global", key: "filter.lfs.required", value: "true"},
		{scope: "local", key: "filter.lfs.clean", value: "evil"},
		{scope: "local", key: "filter.crypt.smudge", value: "evil"},
		{scope: "local", key: "filter.crypt.required", value: "true"},
		{scope: "worktree", key: "merge.m.driver", value: "evil"},
		{scope: "local", key: "diff.external", value: "evil"},
		{scope: "local", key: "core.sshcommand", value: "evil"},
		{scope: "global", key: "core.sshcommand", value: "ssh -i key"},
	}
	value := func(pairs [][2]string, key string) string {
		t.Helper()
		got, found := "", false
		for _, pair := range pairs {
			if strings.EqualFold(pair[0], key) {
				got, found = pair[1], true
			}
		}
		if !found {
			return "<unset>"
		}
		return got
	}
	remote := gitProgramPairs(entries, false)
	for key, want := range map[string]string{
		"filter.lfs.clean": "git-lfs clean -- %f", "filter.lfs.required": "<unset>",
		"filter.crypt.smudge": "", "filter.crypt.required": "false",
		"merge.m.driver": "", "diff.external": "", "core.sshCommand": "ssh -i key",
		"core.hooksPath": "/dev/null", "commit.gpgSign": "<unset>", "gc.auto": "0",
	} {
		if got := value(remote, key); got != want {
			t.Errorf("remote command: %s = %q, want %q", key, got, want)
		}
	}
	local := gitProgramPairs(slices.DeleteFunc(slices.Clone(entries), gitConfigEntry.own), true)
	for key, want := range map[string]string{
		"filter.lfs.clean": "", "filter.lfs.required": "false", "filter.crypt.smudge": "",
		"core.sshCommand": "ssh", "commit.gpgSign": "false", "merge.default": "text",
	} {
		if got := value(local, key); got != want {
			t.Errorf("local command: %s = %q, want %q", key, got, want)
		}
	}
}

// No command may run when the configuration cannot be listed: the overrides
// would be missing the drivers it defines.
func TestWrapperRunsNothingWhenTheConfigurationCannotBeListed(t *testing.T) {
	r := newHostileRepo(t, true)
	config := filepath.Join(r.dir, ".git", "config")
	raw, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	// More configuration than the listing accepts.
	var big strings.Builder
	big.Write(raw)
	for i := 0; big.Len() < 2<<20; i++ {
		big.WriteString("[filter \"n" + itoa(i) + "\"]\n\tclean = " + r.mark + " clean\n")
	}
	if err := os.WriteFile(config, []byte(big.String()), 0600); err != nil {
		t.Fatal(err)
	}
	makeGitFile(t, r.dir, "f.txt", "changed\n")
	for _, args := range [][]string{{"status", "--porcelain"}, {"add", "-A"}, {"rev-parse", "HEAD"}} {
		if _, err := gitCommand(context.Background(), r.dir, 1<<20, nil, args...); err != errGitConfiguration {
			t.Errorf("git %v with an unlistable configuration returned %v, want it not run", args, err)
		}
	}
	if marked := r.marked(t); len(marked) != 0 {
		t.Fatalf("programs ran: %v", marked)
	}
}
