package ade

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

var filteredFixtureTime = time.Now().Add(-time.Hour).Truncate(time.Second)

// filteredCheckpointFixture has a file the user's own Git stores through a
// filter: "secret.up" is kept upper-cased in the repository.
func filteredCheckpointFixture(t *testing.T) *checkpointFixture {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	f := newCheckpointFixture(t)
	fixtureGit(t, f.dir, "config", "user.name", "Test")
	fixtureGit(t, f.dir, "config", "user.email", "test@example.invalid")
	fixtureGit(t, f.dir, "config", "filter.up.clean", "tr a-z A-Z")
	fixtureGit(t, f.dir, "config", "filter.up.smudge", "tr A-Z a-z")
	f.write(".gitattributes", "*.up filter=up\n")
	f.write("secret.up", "hello\n")
	f.write("other.up", "untouched\n")
	// Older than the index, so Git trusts the entries and does not hash the
	// files again when it adds them: the usual state of a checkout.
	for _, name := range []string{"secret.up", "other.up"} {
		if err := os.Chtimes(filepath.Join(f.dir, name), filteredFixtureTime, filteredFixtureTime); err != nil {
			t.Fatal(err)
		}
	}
	fixtureGit(t, f.dir, "add", "-A")
	fixtureGit(t, f.dir, "commit", "-qm", "filtered")
	if got := fixtureGitOutput(t, f.dir, "cat-file", "-p", "HEAD:secret.up"); got != "HELLO" {
		t.Fatalf("the fixture's filter did not run: %q", got)
	}
	return f
}

// The user's index holds what the filter made of an unchanged file. A
// checkpoint must hold the file itself: no filter runs to turn it back.
func TestCheckpointKeepsTheOwnContentOfAFilteredFile(t *testing.T) {
	f := filteredCheckpointFixture(t)
	index := f.git("ls-files", "-s")
	first := f.checkpoint("msg_1", "first")
	f.write("secret.up", "changed by the turn\n")
	f.write("keep.txt", "also changed\n")
	second := f.checkpoint("msg_2", "second")

	f.restore(first, http.StatusOK)
	if got := f.read("secret.up"); got != "hello\n" {
		t.Fatalf("the filtered file was restored as %q, want its own content", got)
	}
	if got := f.read("keep.txt"); got != "keep-v1\n" {
		t.Fatalf("keep.txt = %q", got)
	}
	f.restore(second, http.StatusOK)
	if got := f.read("secret.up"); got != "changed by the turn\n" {
		t.Fatalf("the changed filtered file was restored as %q", got)
	}
	if got := f.git("ls-files", "-s"); got != index {
		t.Fatalf("the user's index changed:\n%s\nwas\n%s", got, index)
	}
	// A filtered file that never changed is not written again.
	if info, err := os.Stat(filepath.Join(f.dir, "other.up")); err != nil || !info.ModTime().Equal(filteredFixtureTime) || f.read("other.up") != "untouched\n" {
		t.Fatalf("an unchanged filtered file was rewritten: %v %v", info.ModTime(), err)
	}
}

// A tree an earlier version captured holds the filtered content. Restoring
// it here would write that content over the files.
func TestCheckpointOfAnEarlierVersionIsNotRestoredOverFilteredFiles(t *testing.T) {
	old := "cp_" + strings.Repeat("ab", 12)
	insert := func(f *checkpointFixture) {
		t.Helper()
		// What v0.7.1 stored: the user's index, filtered, and no marker.
		tree := strings.TrimSpace(f.git("write-tree"))
		if _, err := f.s.registry.db.Exec("INSERT INTO session_checkpoints(id,session,project,workspace,message_id,label,tree_oid,created) VALUES(?,?,?,?,?,?,?,1)",
			old, f.row.Key, f.row.Project, f.row.Workspace, "msg_0", "earlier", tree); err != nil {
			t.Fatal(err)
		}
	}
	f := filteredCheckpointFixture(t)
	insert(f)
	current := f.checkpoint("msg_1", "now")
	f.write("secret.up", "edited\n")
	list := f.list(http.StatusOK)
	if len(list) != 2 || list[0].ID != current || list[0].Unavailable != "" || !strings.Contains(list[1].Unavailable, "이전 버전") {
		t.Fatalf("list = %+v", list)
	}
	if body := f.restore(old, http.StatusConflict)["body"].(string); !strings.Contains(body, "이전 버전") {
		t.Fatalf("refusal = %q", body)
	}
	if got := f.read("secret.up"); got != "edited\n" {
		t.Fatalf("a refused restore changed the file: %q", got)
	}

	// Without a filtered path the earlier version's tree is as good as ours.
	plain := newCheckpointFixture(t)
	insert(plain)
	plain.write("keep.txt", "edited\n")
	plain.restore(old, http.StatusOK)
	if got := plain.read("keep.txt"); got != "keep-v1\n" {
		t.Fatalf("keep.txt = %q", got)
	}
}

// Filtered files are hashed again for every checkpoint. Beyond the limit the
// turn has no checkpoint, and the list says why.
func TestCheckpointSaysWhyLargeFilteredFilesAreNotStored(t *testing.T) {
	f := filteredCheckpointFixture(t)
	file, err := os.Create(filepath.Join(f.dir, "large.up"))
	if err != nil {
		t.Fatal(err)
	}
	// Sparse: the size is all the check reads.
	if err := file.Truncate(checkpointUnfilteredLimit + 1); err != nil {
		t.Fatal(err)
	}
	file.Close()
	// Tracked, as a large file under Git LFS is: any blob will do for the entry.
	fixtureGit(t, f.dir, "update-index", "--add", "--cacheinfo", "100644,"+fixtureGitOutput(t, f.dir, "rev-parse", "HEAD:secret.up")+",large.up")
	f.s.recordTurnCheckpoint(context.Background(), f.row, "msg_big", "big")
	list := f.list(http.StatusOK)
	if len(list) != 1 || !strings.Contains(list[0].Unavailable, "Git 필터를 거치는 파일이 커서") {
		t.Fatalf("list = %+v", list)
	}
}

func (f *checkpointFixture) keepRefs() []string {
	f.t.Helper()
	return strings.Fields(f.git("for-each-ref", "--format=%(refname)", checkpointKeepPrefix(f.row.Project, f.row.Workspace, f.row.Key)))
}

func gitHasObject(dir, oid string) bool {
	_, err := readGit(context.Background(), dir, 64, "cat-file", "-e", oid)
	return err == nil
}

// A per-worktree ref is invisible to Git run in another checkout of the same
// repository, and collection there deletes what only it holds.
func TestCheckpointSurvivesCollectionFromAnotherWorktree(t *testing.T) {
	f := newCheckpointFixture(t)
	other := filepath.Join(t.TempDir(), "linked")
	fixtureGit(t, f.dir, "worktree", "add", "-q", "-b", "linked", other)
	f.write("keep.txt", "only the checkpoint has this\n")
	id := f.checkpoint("msg_1", "first")
	var tree string
	if err := f.s.registry.db.QueryRow("SELECT tree_oid FROM session_checkpoints WHERE id=?", id).Scan(&tree); err != nil {
		t.Fatal(err)
	}
	if len(f.refs("project-1", "ws-1")) != 1 || len(f.keepRefs()) != 1 {
		t.Fatalf("refs = %v, shared = %v", f.refs("project-1", "ws-1"), f.keepRefs())
	}
	fixtureGit(t, other, "gc", "-q", "--prune=now")
	if !gitHasObject(f.dir, tree) {
		t.Fatal("collection in another worktree deleted the checkpoint's tree")
	}
	f.write("keep.txt", "later\n")
	f.restore(id, http.StatusOK)
	if got := f.read("keep.txt"); got != "only the checkpoint has this\n" {
		t.Fatalf("keep.txt = %q", got)
	}

	// The shared ref is what kept it: without one the same collection
	// deletes the tree, so the check above can fail.
	f.write("keep.txt", "a second state\n")
	f.s.recordTurnCheckpoint(context.Background(), f.row, "msg_2", "second")
	if err := f.s.registry.db.QueryRow("SELECT tree_oid FROM session_checkpoints WHERE message_id='msg_2'").Scan(&tree); err != nil {
		t.Fatal(err)
	}
	for _, ref := range f.keepRefs() {
		fixtureGit(t, f.dir, "update-ref", "-d", ref)
	}
	fixtureGit(t, other, "gc", "-q", "--prune=now")
	if gitHasObject(f.dir, tree) {
		t.Fatal("the tree survived without its shared ref: this test cannot show what the ref is for")
	}
}

// A Workspace that is a linked worktree writes both refs in one transaction,
// and collection in the main checkout leaves its checkpoints alone.
func TestCheckpointOfALinkedWorktreeIsKeptFromTheMainCheckout(t *testing.T) {
	f := newCheckpointFixture(t)
	main := f.dir
	linked := filepath.Join(t.TempDir(), "linked")
	fixtureGit(t, main, "worktree", "add", "-q", "-b", "linked", linked)
	f.dir = linked
	f.register("project-1", "ws-2")
	f.write("keep.txt", "in the linked worktree\n")
	id := f.checkpoint("msg_1", "first")
	if len(f.refs("project-1", "ws-2")) != 1 || len(f.keepRefs()) != 1 {
		t.Fatalf("refs = %v, shared = %v", f.refs("project-1", "ws-2"), f.keepRefs())
	}
	seen := fixtureGitOutput(t, main, "for-each-ref", "--format=%(refname)")
	if strings.Contains(seen, "refs/worktree/") || !strings.Contains(seen, checkpointKeepRoot()) {
		t.Fatalf("the main checkout sees %q", seen)
	}
	fixtureGit(t, main, "gc", "-q", "--prune=now")
	f.write("keep.txt", "later\n")
	f.restore(id, http.StatusOK)
	if got := f.read("keep.txt"); got != "in the linked worktree\n" {
		t.Fatalf("keep.txt = %q", got)
	}
}

// An earlier version that ran after this one removed rows and per-worktree
// refs and left the shared ones. Startup removes those, and only those.
func TestStartupRemovesSharedCheckpointRefsWithoutARow(t *testing.T) {
	f := newCheckpointFixture(t)
	f.write("keep.txt", "state\n")
	id := f.checkpoint("msg_1", "first")
	tree := strings.TrimSpace(f.git("rev-parse", "HEAD^{tree}"))
	orphan := checkpointKeepPrefix("project-1", "ws-1", f.row.Key) + "cp_" + strings.Repeat("ef", 12)
	gone := checkpointKeepRoot() + strings.Repeat("0", 64) + "/cp_" + strings.Repeat("12", 12)
	foreign := "refs/ez-code/checkpoints/" + strings.Repeat("f", 16) + "/" + strings.Repeat("0", 64) + "/cp_" + strings.Repeat("34", 12)
	for _, ref := range []string{orphan, gone, foreign} {
		f.git("update-ref", ref, tree)
	}
	if err := f.s.recoverCheckpointRefs(context.Background()); err != nil {
		t.Fatal(err)
	}
	left := strings.Fields(f.git("for-each-ref", "--format=%(refname)", "refs/ez-code/"))
	want := []string{checkpointKeepPrefix("project-1", "ws-1", f.row.Key) + id, foreign}
	slices.Sort(left)
	slices.Sort(want)
	if !slices.Equal(left, want) {
		t.Fatalf("shared refs after startup = %v, want %v", left, want)
	}
}

func TestDeletingASessionRemovesBothCheckpointRefs(t *testing.T) {
	f := newCheckpointFixture(t)
	f.write("keep.txt", "state\n")
	f.checkpoint("msg_1", "first")
	if err := removeCheckpointRefs(context.Background(), f.dir, f.row.Key, [][2]string{{"project-1", "ws-1"}}); err != nil {
		t.Fatal(err)
	}
	if left := strings.Fields(f.git("for-each-ref", "--format=%(refname)", "refs/ez-code/", "refs/worktree/")); len(left) != 0 {
		t.Fatalf("refs left behind: %v", left)
	}
}

// The limit of a command's output holds, and reaching it stops a command
// that only reads but never one that changes the repository.
func TestGitOutputLimitHoldsWithoutCuttingOffAChange(t *testing.T) {
	dir := initTestGitRepo(t)
	ctx := context.Background()
	out, err := readGit(ctx, dir, 16, "log", "--format=%H%n%H%n%H")
	if err != errGitOutputLimit || len(out) != 16 {
		t.Fatalf("a read past its limit returned %d bytes and %v", len(out), err)
	}
	for i := range 40 {
		makeGitFile(t, dir, "new-file-with-a-long-name-"+strconv.Itoa(i)+".txt", "x\n")
	}
	if _, err := gitCommand(ctx, dir, 16, gitIdentity, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	// The summary lists every new file: far more than the limit.
	if out, err := gitCommand(ctx, dir, 16, gitIdentity, "commit", "-m", "many"); err != nil || len(out) != 16 {
		t.Fatalf("a commit with a long report returned %d bytes and %v", len(out), err)
	}
	if got := strings.TrimSpace(string(mustGit(t, dir, "log", "-1", "--format=%s"))); got != "many" {
		t.Fatalf("HEAD is %q", got)
	}
	if status := mustGit(t, dir, "status", "--porcelain"); len(status) != 0 {
		t.Fatalf("the commit was cut off: %q", status)
	}
}

// Every Git this package starts must have the repository's programs taken
// away. The wrapper does that for its callers; the few places that start Git
// themselves are listed here with what makes each safe, so a new one is a
// decision and not an oversight.
func TestGitIsStartedOnlyWhereItsProgramsAreTakenAway(t *testing.T) {
	allowed := map[string]string{
		"newGitCommand":             "the wrapper",
		"readGitConfigScopes":       "lists configuration, which runs nothing",
		"gitOverridesApply":         "reads one setting outside any repository",
		"populatedSubmodules":       "lists the index under the overrides",
		"repositoryConfigOverrides": "reads back one setting under the overrides",
		"gitHooks":                  "lists configuration and resolves paths, which runs nothing",
		"remoteGit":                 "runs under remoteGitEnv's overrides",
		"gitAuthorIdentity":         "reads the user's name and e-mail",
		"pushesTo":                  "lists configuration, which runs nothing",
		"userExcludes":              "reads one setting outside any repository",
		"clone":                     "clones into a new directory, which has no configuration yet, and reads neither the user's files nor those of the directory it is started in",
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		set := gotoken.NewFileSet()
		file, err := parser.ParseFile(set, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		// Names bound to a Git program in this file: `git := "/usr/bin/git"`.
		for _, decl := range file.Decls {
			owner := "package level"
			if fn, ok := decl.(*ast.FuncDecl); ok {
				owner = fn.Name.Name
			} else if gen, ok := decl.(*ast.GenDecl); ok && len(gen.Specs) == 1 {
				if value, ok := gen.Specs[0].(*ast.ValueSpec); ok && len(value.Names) == 1 {
					owner = value.Names[0].Name
				}
			}
			ast.Inspect(decl, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "exec" || !strings.HasPrefix(sel.Sel.Name, "Command") {
					return true
				}
				program := call.Args[0]
				if sel.Sel.Name == "CommandContext" {
					program = call.Args[1]
				}
				git := false
				switch program := program.(type) {
				case *ast.BasicLit:
					text, _ := strconv.Unquote(program.Value)
					git = filepath.Base(text) == "git"
				case *ast.Ident:
					git = program.Name == "git"
				}
				if git {
					found[owner] = true
					if allowed[owner] == "" {
						t.Errorf("%s: %s starts Git itself. Use gitCommand, or add it to this list with the reason it runs no program of the repository.", set.Position(call.Pos()), owner)
					}
				}
				return true
			})
		}
	}
	for owner := range allowed {
		if !found[owner] {
			t.Errorf("%s no longer starts Git: remove it from the list", owner)
		}
	}
}

// remoteWithFilters adds an upstream commit that brings a path under each
// filter, and returns the fixture and where a filter program leaves a mark.
func remoteWithFilters(t *testing.T) (remoteFixture, string) {
	t.Helper()
	f := newRemoteFixture(t)
	mark := writeScript(t, filepath.Join(f.home, "bin", "mark"), `: > "`+f.marks+`/$1"
exec tr a-z A-Z
`)
	other := t.TempDir()
	fixtureGit(t, other, "init", "-q", "-b", "main", "--template=")
	fixtureGit(t, other, "config", "user.name", "Other")
	fixtureGit(t, other, "config", "user.email", "other@example.invalid")
	fixtureGit(t, other, "pull", "-q", f.bare, "main")
	makeGitFile(t, other, ".gitattributes", "*.mine filter=mine\n*.theirs filter=theirs\n")
	makeGitFile(t, other, "a.mine", "mine\n")
	makeGitFile(t, other, "b.theirs", "theirs\n")
	fixtureGit(t, other, "add", "-A")
	fixtureGit(t, other, "commit", "-qm", "filtered paths")
	fixtureGit(t, other, "push", "-q", f.bare, "main")
	return f, mark
}

// A pull checks files out. The user's own filter runs for them as in their
// terminal; a filter only the repository's configuration defines does not.
// A pull that would write a path under such a filter is refused, and once the
// repository no longer defines it the pull goes through without it.
func TestPullRunsTheUsersFilterAndNotTheRepositorys(t *testing.T) {
	f, mark := remoteWithFilters(t)
	f.global(t, "[filter \"mine\"]\n\tsmudge = "+mark+" mine\n")
	fixtureGit(t, f.work, "config", "filter.theirs.smudge", mark+" theirs")
	fixtureGit(t, f.work, "config", "filter.theirs.required", "true")
	if w := f.remote(t, "pull"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "b.theirs 경로는 Git 필터(theirs)") {
		t.Fatalf("pull = %d %s", w.Code, w.Body)
	}
	if got := f.marked(t); len(got) != 0 {
		t.Fatalf("filters run by a refused pull: %v", got)
	}
	fixtureGit(t, f.work, "config", "--remove-section", "filter.theirs")
	if w := f.remote(t, "pull"); w.Code != http.StatusOK {
		t.Fatalf("pull = %d %s", w.Code, w.Body)
	}
	if got := f.marked(t); !slices.Equal(got, []string{"mine"}) {
		t.Fatalf("filters run by the pull: %v, want only the user's", got)
	}
	for name, want := range map[string]string{"a.mine": "MINE\n", "b.theirs": "theirs\n"} {
		if raw, err := os.ReadFile(filepath.Join(f.work, name)); err != nil || string(raw) != want {
			t.Fatalf("%s = %q %v, want %q", name, raw, err, want)
		}
	}
}

// Once a path uses the repository's filter, a pull would write its files
// unfiltered. It is refused with the reason; a fetch is not.
func TestPullIsRefusedWhereOnlyTheRepositoryDefinesAUsedFilter(t *testing.T) {
	f, mark := remoteWithFilters(t)
	fixtureGit(t, f.work, "config", "filter.theirs.smudge", mark+" theirs")
	makeGitFile(t, f.work, ".gitattributes", "*.txt filter=theirs\n")
	if w := f.remote(t, "pull"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Git 필터(theirs)") {
		t.Fatalf("pull = %d %s", w.Code, w.Body)
	}
	if w := f.remote(t, "fetch"); w.Code != http.StatusOK {
		t.Fatalf("fetch = %d %s", w.Code, w.Body)
	}
	if got := f.marked(t); len(got) != 0 {
		t.Fatalf("filters ran: %v", got)
	}
}

// For the commands that read none of the user's configuration, a filter of
// the user's (Git LFS installed for the account) counts like the
// repository's: staging would store the file whole.
func TestStagingIsRefusedForAPathUnderTheUsersOwnFilter(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	makeGitFile(t, home, ".gitconfig", "[filter \"lfs\"]\n\tclean = git-lfs clean -- %f\n\tsmudge = git-lfs smudge -- %f\n\trequired = true\n")
	dir := checkoutFixture(t)
	mux := gitOpsTestRoutes(t, dir)
	makeGitFile(t, dir, "calc.py", "print(2)\n")
	// Installed, and no path uses it: nothing is refused.
	if w := gitOpsPost(t, mux, "stage-all", obj{"action": "stage"}); w.Code != http.StatusNoContent {
		t.Fatalf("stage all = %d %s", w.Code, w.Body)
	}
	makeGitFile(t, dir, ".gitattributes", "*.bin filter=lfs\n")
	makeGitFile(t, dir, "asset.bin", "binary\n")
	if w := gitOpsPost(t, mux, "stage-all", obj{"action": "stage"}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "asset.bin 경로는 Git 필터(lfs)") {
		t.Fatalf("stage all = %d %s", w.Code, w.Body)
	}
	if staged := fixtureGitOutput(t, dir, "diff", "--cached", "--name-only"); staged != "calc.py" {
		t.Fatalf("staged = %q", staged)
	}
}

// Applying a stash merges file contents. A path with a merge driver is left
// to the user's Git; a stash can still be listed and dropped.
func TestStashIsNotAppliedWhereAMergeDriverIsUsed(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	r := newHostileRepo(t, false)
	mux := gitOpsTestRoutes(t, r.dir)
	makeGitFile(t, r.dir, "plain.go", "// main\n\npackage plain\n\n// stashed\n")
	if w := gitOpsPost(t, mux, "stash", obj{"action": "push"}); w.Code != http.StatusOK {
		t.Fatalf("stash = %d %s", w.Code, w.Body)
	}
	makeGitFile(t, r.dir, ".gitattributes", "*.txt diff=mark\n*.go merge=mark\n")
	for _, action := range []string{"pop", "apply"} {
		if w := gitOpsPost(t, mux, "stash", obj{"action": action, "oid": fixtureGitOutput(t, r.dir, "rev-parse", "stash@{0}")}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "병합 드라이버(mark)") {
			t.Fatalf("stash %s = %d %s", action, w.Code, w.Body)
		}
	}
	if w := gitOpsPost(t, mux, "stash", obj{"action": "list"}); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "stash@{0}") {
		t.Fatalf("stash list = %d %s", w.Code, w.Body)
	}
	if w := gitOpsPost(t, mux, "stash", obj{"action": "drop", "oid": fixtureGitOutput(t, r.dir, "rev-parse", "stash@{0}")}); w.Code != http.StatusOK {
		t.Fatalf("stash drop = %d %s", w.Code, w.Body)
	}
	if marked := r.marked(t); len(marked) != 0 {
		t.Fatalf("programs ran: %v", marked)
	}
}

// userGit runs Git as the user's terminal does, with the configuration and
// the attributes file of home.
func userGit(t *testing.T, home, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("/usr/bin/git", args...)
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", "HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "LANG=C"}, gitIdentity...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

// userFilterHome is an account whose own attributes file sends "*.up" paths
// through a filter in every repository, as `nbstripout --install --global`
// does for notebooks. configured names the file in core.attributesFile, or
// is empty for the file Git reads without being told.
func userFilterHome(t *testing.T, configured string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	config := "[filter \"up\"]\n\tclean = tr a-z A-Z\n\tsmudge = tr A-Z a-z\n"
	file := filepath.Join(home, ".config", "git", "attributes")
	if configured != "" {
		config += "[core]\n\tattributesFile = " + configured + "\n"
		file = filepath.Join(home, strings.TrimPrefix(configured, "~/"))
	}
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	makeGitFile(t, home, ".gitconfig", config)
	makeGitFile(t, filepath.Dir(file), filepath.Base(file), "*.up filter=up\n")
	return home
}

// The commands of this package do not read the user's attributes file, and
// the user's Git does: a path it sends through a filter is refused like one
// a .gitattributes file names.
func TestStagingIsRefusedForAPathTheUsersAttributesFileFilters(t *testing.T) {
	for _, configured := range []string{"", "~/attrs/mine"} {
		userFilterHome(t, configured)
		dir := checkoutFixture(t)
		mux := gitOpsTestRoutes(t, dir)
		makeGitFile(t, dir, "note.up", "hello\n")
		if w := gitOpsPost(t, mux, "stage-all", obj{"action": "stage"}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "note.up 경로는 Git 필터(up)") {
			t.Fatalf("attributes file %q: stage all = %d %s", configured, w.Code, w.Body)
		}
		if staged := fixtureGitOutput(t, dir, "diff", "--cached", "--name-only"); staged != "" {
			t.Fatalf("attributes file %q: staged = %q", configured, staged)
		}
	}
}

// The index then holds what the user's filter made of the file, and a
// checkpoint must hold the file itself all the same.
func TestCheckpointKeepsTheOwnContentOfAFileTheUsersAttributesFileFilters(t *testing.T) {
	home := userFilterHome(t, "")
	f := newCheckpointFixture(t)
	f.write("secret.up", "hello\n")
	if err := os.Chtimes(filepath.Join(f.dir, "secret.up"), filteredFixtureTime, filteredFixtureTime); err != nil {
		t.Fatal(err)
	}
	userGit(t, home, f.dir, "add", "-A")
	userGit(t, home, f.dir, "commit", "-qm", "filtered")
	if got := fixtureGitOutput(t, f.dir, "cat-file", "-p", "HEAD:secret.up"); got != "HELLO" {
		t.Fatalf("the user's filter did not run: %q", got)
	}
	first := f.checkpoint("msg_1", "first")
	f.write("secret.up", "edited\n")
	f.restore(first, http.StatusOK)
	if got := f.read("secret.up"); got != "hello\n" {
		t.Fatalf("the filtered file was restored as %q, want its own content", got)
	}
}

// A switch writes the files of the branch. Where only that branch has a path
// under a filter, the files that are checked out say nothing about it.
func TestSwitchIsRefusedWhereOnlyTheTargetBranchUsesAFilter(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	makeGitFile(t, home, ".gitconfig", "[filter \"lfs\"]\n\tclean = git-lfs clean -- %f\n\tsmudge = git-lfs smudge -- %f\n\trequired = true\n")
	dir := checkoutFixture(t)
	fixtureGit(t, dir, "switch", "-q", "-c", "assets")
	if err := os.Mkdir(filepath.Join(dir, "media"), 0700); err != nil {
		t.Fatal(err)
	}
	// The pattern holds from the top only, wherever the question comes from.
	makeGitFile(t, dir, ".gitattributes", "/media/*.bin filter=lfs\n")
	makeGitFile(t, filepath.Join(dir, "media"), "big.bin", "version https://git-lfs.github.com/spec/v1\n")
	fixtureGit(t, dir, "add", "-A")
	fixtureGit(t, dir, "commit", "-qm", "assets")
	fixtureGit(t, dir, "switch", "-q", "main")

	// From a folder of the repository as from its top.
	if err := os.Mkdir(filepath.Join(dir, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, workspace := range []string{dir, filepath.Join(dir, "docs")} {
		mux := gitOpsTestRoutes(t, workspace)
		if w := gitOpsPost(t, mux, "checkout", obj{"branch": "assets"}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "media/big.bin 경로는 Git 필터(lfs)") {
			t.Fatalf("switch from %s = %d %s", workspace, w.Code, w.Body)
		}
		if w := gitOpsPost(t, mux, "checkout", obj{"branch": "feature/next"}); w.Code != http.StatusOK {
			t.Fatalf("switch to a branch without filtered paths from %s = %d %s", workspace, w.Code, w.Body)
		}
		if w := gitOpsPost(t, mux, "checkout", obj{"branch": "main"}); w.Code != http.StatusOK {
			t.Fatalf("switch back from %s = %d %s", workspace, w.Code, w.Body)
		}
	}
	if branch := fixtureGitOutput(t, dir, "branch", "--show-current"); branch != "main" {
		t.Fatalf("branch = %q", branch)
	}
}

// A tree of an earlier version may hold a filtered path that no longer
// exists in the working tree. The files that are checked out do not show it.
func TestCheckpointOfAnEarlierVersionIsNotRestoredWhereOnlyItsTreeHasAFilteredPath(t *testing.T) {
	old := "cp_" + strings.Repeat("cd", 12)
	f := filteredCheckpointFixture(t)
	tree := strings.TrimSpace(f.git("write-tree"))
	if _, err := f.s.registry.db.Exec("INSERT INTO session_checkpoints(id,session,project,workspace,message_id,label,tree_oid,created) VALUES(?,?,?,?,?,?,?,1)",
		old, f.row.Key, f.row.Project, f.row.Workspace, "msg_0", "earlier", tree); err != nil {
		t.Fatal(err)
	}
	// Since then the filtered files and their attributes have gone.
	f.git("rm", "-q", "--cached", "secret.up", "other.up", ".gitattributes")
	for _, name := range []string{"secret.up", "other.up", ".gitattributes"} {
		if err := os.Remove(filepath.Join(f.dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if list := f.list(http.StatusOK); len(list) != 1 || list[0].Unavailable != "" {
		t.Fatalf("list = %+v", list)
	}
	if body := f.restore(old, http.StatusConflict)["body"].(string); !strings.Contains(body, "이전 버전") {
		t.Fatalf("refusal = %q", body)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "secret.up")); !os.IsNotExist(err) {
		t.Fatalf("a refused restore wrote the filtered file: %v", err)
	}
}

// A pull or a checkout of a pull request reports the changes of a submodule
// that is checked out, which starts a Git there with its own filters.
func TestRemoteCommandsRunNoFilterOfACheckedOutSubmodule(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	makeGitFile(t, home, ".gitconfig", "[credential]\n\thelper = store\n")
	r := newHostileRepo(t, false)
	run := func(env []string, args ...string) {
		t.Helper()
		cmd := exec.Command("/usr/bin/git", args...)
		cmd.Dir = r.dir
		cmd.Env = append(slices.Clone(env), gitIdentity...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	// What Git does when left to the configuration: the harness sees it.
	// A checkout lists the local changes it kept, a quiet one does not.
	plain := []string{"PATH=/usr/bin:/bin", "LANG=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	run(plain, "checkout", "other")
	run(plain, "checkout", "main")
	if marked := r.marked(t); !slices.Contains(marked, "subclean") || !slices.Contains(marked, "innerclean") {
		t.Fatalf("plain Git did not run the submodules' filters (ran: %v)", marked)
	}
	for _, name := range r.marked(t) {
		if err := os.Remove(filepath.Join(r.marks, name)); err != nil {
			t.Fatal(err)
		}
	}
	env, err := remoteGitEnv(context.Background(), r.dir)
	if err != nil {
		t.Fatal(err)
	}
	// The user's files are read once, not once more for every submodule:
	// the helper list is the reset and the user's one helper.
	helpers := 0
	for _, entry := range env {
		if strings.HasPrefix(entry, "GIT_CONFIG_KEY_") && strings.HasSuffix(entry, "=credential.helper") {
			helpers++
		}
	}
	if helpers != 2 {
		t.Fatalf("credential.helper is set %d times in a remote command's environment, want the reset and the user's helper", helpers)
	}
	run(env, "checkout", "other")
	run(env, "merge", "--ff-only", "other")
	run(env, "checkout", "main")
	run(env, "status", "--porcelain")
	if marked := r.marked(t); len(marked) != 0 {
		t.Fatalf("a remote command's environment ran programs of the repository: %v", marked)
	}
}

// The index of a large repository lists more than any output limit here. The
// submodules are found in it all the same, and commands run.
func TestCommandsRunInARepositoryWithAVeryLargeIndex(t *testing.T) {
	dir := checkoutFixture(t)
	blob := fixtureGitOutput(t, dir, "rev-parse", ":calc.py")
	var entries strings.Builder
	for i := range 130000 {
		fmt.Fprintf(&entries, "100644 %s\tsrc/some/deeper/module/path/component-%d/a-file-with-a-longer-name.ts\n", blob, i)
	}
	cmd := exec.Command("/usr/bin/git", "update-index", "--index-info")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(entries.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if size := len(fixtureGitOutput(t, dir, "ls-files", "-s")); size < gitIndexLimit {
		t.Fatalf("the index listing is %d bytes, not beyond the limit", size)
	}
	makeGitFile(t, dir, "calc.py", "print(2)\n")
	if _, err := gitCommand(context.Background(), dir, 16<<10, gitIdentity, "add", "--", "calc.py"); err != nil {
		t.Fatalf("add in a large repository: %v", err)
	}
	if staged := fixtureGitOutput(t, dir, "diff", "--cached", "--name-only", "--diff-filter=M"); staged != "calc.py" {
		t.Fatalf("staged = %q", staged)
	}
}

// addAbsentIndexEntries adds entries for files that are not on disk until the
// list of tracked paths is longer than any output limit here, as the list of
// a repository with a couple of hundred thousand files is. The limits are in
// bytes, so long paths reach them with a few thousand entries.
func addAbsentIndexEntries(t *testing.T, dir string) {
	t.Helper()
	blob := fixtureGitOutput(t, dir, "rev-parse", "HEAD:.gitattributes")
	folder := strings.Repeat("a-rather-long-generated-folder-name-", 6)
	var entries strings.Builder
	for i := range 16000 {
		fmt.Fprintf(&entries, "100644 %s\tgenerated/%s/%s/%s/%s/file-%05d.ts\n", blob, folder, folder, folder, folder, i)
	}
	cmd := exec.Command("/usr/bin/git", "update-index", "--index-info")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(entries.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if size := len(fixtureGitOutput(t, dir, "ls-files", "-z")); size < gitIndexLimit+(1<<20) {
		t.Fatalf("the list of paths is %d bytes, not beyond the limit", size)
	}
}

// With a filter defined, the paths of a repository are examined however many
// there are: staging everything and a checkpoint work where the list of paths
// is larger than any output limit here, and the one path under the filter,
// at the end of the list, is found.
func TestFilterChecksExamineEveryPathOfAVeryLargeRepository(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	f := newCheckpointFixture(t)
	fixtureGit(t, f.dir, "config", "user.name", "Test")
	fixtureGit(t, f.dir, "config", "user.email", "test@example.invalid")
	fixtureGit(t, f.dir, "config", "filter.up.clean", "tr a-z A-Z")
	fixtureGit(t, f.dir, "config", "filter.up.smudge", "tr A-Z a-z")
	f.write(".gitattributes", "*.up filter=up\n")
	f.write("zz/last.up", "deep\n")
	// Older than the index, so Git keeps the filtered entry: see
	// filteredCheckpointFixture.
	if err := os.Chtimes(filepath.Join(f.dir, "zz", "last.up"), filteredFixtureTime, filteredFixtureTime); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.dir, "add", "-A")
	fixtureGit(t, f.dir, "commit", "-qm", "filtered")
	if got := fixtureGitOutput(t, f.dir, "cat-file", "-p", "HEAD:zz/last.up"); got != "DEEP" {
		t.Fatalf("the fixture's filter did not run: %q", got)
	}
	addAbsentIndexEntries(t, f.dir)
	tree := fixtureGitOutput(t, f.dir, "write-tree")
	ctx := context.Background()

	// A tree is examined whole, as for a switch to the branch that has it.
	if reason, err := gitBlocked(ctx, f.dir, gitGuard{source: tree}); err != nil || !strings.Contains(reason, "zz/last.up 경로는 Git 필터(up)") {
		t.Errorf("the large tree: %q %v", reason, err)
	}
	// The checkpoint holds the file's own content, not what the filter made.
	f.s.recordTurnCheckpoint(ctx, f.row, "msg_1", "large")
	if list := f.list(http.StatusOK); len(list) != 1 || list[0].Unavailable != "" {
		t.Errorf("list = %+v", list)
	} else if got := fixtureGitOutput(t, f.dir, "cat-file", "-p", list[0].TreeOID+":zz/last.up"); got != "deep" {
		t.Errorf("the checkpoint holds %q for the filtered file", got)
	}
	mux := gitOpsTestRoutes(t, f.dir)
	if w := gitOpsPost(t, mux, "stage-all", obj{"action": "stage"}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "zz/last.up 경로는 Git 필터(up)") {
		t.Errorf("stage all = %d %s", w.Code, w.Body)
	}
	// Without a path under the filter, everything is staged.
	fixtureGit(t, f.dir, "rm", "-q", "zz/last.up")
	if w := gitOpsPost(t, mux, "stage-all", obj{"action": "stage"}); w.Code != http.StatusNoContent {
		t.Errorf("stage all without the filtered path = %d %s", w.Code, w.Body)
	}
}

// A path that was never asked about has not been judged. A listing that
// fails, or answers that stop in the middle of one, are errors and not an
// answer that no path uses a filter.
func TestFilterCheckThatCannotReadEveryPathIsAnError(t *testing.T) {
	dir := checkoutFixture(t)
	nothing := func(string, string, string) error { return nil }
	listing := [][]string{{"ls-tree", "-r", "-z", "--name-only", "refs/heads/missing"}}
	if err := gitAttributeScan(context.Background(), dir, nil, gitDrivers{}, "", []string{"filter"}, nil, listing, nothing); err == nil {
		t.Error("a listing that failed was taken for one without paths")
	}
	for _, answers := range []string{"a.up\x00filter\x00", "a.up\x00filter\x00up"} {
		if err := gitScanAnswers(strings.NewReader(answers), nothing); err == nil {
			t.Errorf("answers that stop early, %q, were read as complete", answers)
		}
	}
}

// What makes a checkpoint unfit to restore is found by the check of its
// refs. A check that fails part-way has found nothing, and nothing is
// restored on its word.
func TestCheckpointIsNotRestoredWhenItsRefsCannotBeChecked(t *testing.T) {
	old := "cp_" + strings.Repeat("ef", 12)
	f := filteredCheckpointFixture(t)
	tree := strings.TrimSpace(f.git("write-tree"))
	if _, err := f.s.registry.db.Exec("INSERT INTO session_checkpoints(id,session,project,workspace,message_id,label,tree_oid,created) VALUES(?,?,?,?,?,?,?,1)",
		old, f.row.Key, f.row.Project, f.row.Workspace, "msg_0", "earlier", tree); err != nil {
		t.Fatal(err)
	}
	// No ref can be made below a file.
	makeGitFile(t, filepath.Join(f.dir, ".git", "refs"), "ez-code", "in the way\n")
	f.write("secret.up", "edited\n")
	if body := f.restore(old, http.StatusConflict)["body"].(string); !strings.Contains(body, "확인하지 못해") {
		t.Fatalf("refusal = %q", body)
	}
	if got := f.read("secret.up"); got != "edited\n" {
		t.Fatalf("a refused restore changed the file: %q", got)
	}
}

// A checkout of a pull request writes files as a pull does, and is refused
// for the same reason.
func TestPullRequestCheckoutIsRefusedWhereOnlyTheRepositoryDefinesAUsedFilter(t *testing.T) {
	f, mark := remoteWithFilters(t)
	called := filepath.Join(f.home, "gh.called")
	bin := filepath.Join(f.home, "fakebin")
	writeScript(t, filepath.Join(bin, "gh"), ": > "+called+"\n")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	fixtureGit(t, f.work, "config", "filter.theirs.smudge", mark+" theirs")
	makeGitFile(t, f.work, ".gitattributes", "*.txt filter=theirs\n")
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/workspaces/ws-0/github/pulls/checkout", strings.NewReader(`{"number":7}`)))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Git 필터(theirs)") {
		t.Fatalf("checkout = %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(called); !os.IsNotExist(err) {
		t.Fatalf("gh was started for a refused checkout: %v", err)
	}
}

// A checkout request that is not well formed gets one answer: the reason
// its body was refused, with nothing written after it.
func TestAMalformedPullRequestCheckoutIsAnsweredOnce(t *testing.T) {
	f, _ := remoteWithFilters(t)
	for _, c := range []struct{ body, want string }{
		{`{"number":`, "요청 형식을 확인하세요.\n"},
		{`{"number":7,"head":"x"}`, "요청 형식을 확인하세요.\n"},
		{`{"number":0}`, "유효한 PR 번호를 지정하세요.\n"},
	} {
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/workspaces/ws-0/github/pulls/checkout", strings.NewReader(c.body)))
		if w.Code != http.StatusBadRequest || w.Body.String() != c.want {
			t.Fatalf("checkout with %s = %d %q, want 400 %q", c.body, w.Code, w.Body, c.want)
		}
	}
}

// Git 2.54 and later run a pre-push hook the configuration names. A push
// from here runs none, so it is refused as with a hook in the hooks
// directory; a name that is switched off or has lost its events is no hook.
func TestPushIsRefusedWhereTheConfigurationNamesAPrePushHook(t *testing.T) {
	entry := func(key, value string) gitConfigEntry { return gitConfigEntry{scope: "local", key: key, value: value} }
	for name, c := range map[string]struct {
		entries []gitConfigEntry
		want    bool
	}{
		"named":              {[]gitConfigEntry{entry("hook.scan.command", "scan"), entry("hook.scan.event", "pre-push")}, true},
		"another event":      {[]gitConfigEntry{entry("hook.scan.command", "scan"), entry("hook.scan.event", "pre-commit")}, false},
		"switched off":       {[]gitConfigEntry{entry("hook.scan.event", "pre-push"), entry("hook.scan.enabled", "false")}, false},
		"switched on again":  {[]gitConfigEntry{entry("hook.scan.event", "pre-push"), entry("hook.scan.enabled", "false"), entry("hook.scan.enabled", "true")}, true},
		"events cleared":     {[]gitConfigEntry{entry("hook.scan.event", "pre-push"), entry("hook.scan.event", "")}, false},
		"event switched off": {[]gitConfigEntry{entry("hook.a.b.event", "pre-push"), entry("hook.pre-push.enabled", "false")}, false},
		"name with dots":     {[]gitConfigEntry{entry("hook.a.b.event", "pre-push")}, true},
		"jobs only":          {[]gitConfigEntry{entry("hook.jobs", "4")}, false},
	} {
		if got := gitConfiguredHook(c.entries, "pre-push"); got != c.want {
			t.Errorf("%s: configured pre-push hook = %v, want %v", name, got, c.want)
		}
	}

	f := newRemoteFixture(t)
	fixtureGit(t, f.work, "config", "hook.scan.command", "touch "+f.mark("confighook"))
	fixtureGit(t, f.work, "config", "hook.scan.event", "pre-push")
	if w := f.remote(t, "push"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "pre-push") {
		t.Fatalf("push with a configured pre-push hook returned %d: %s", w.Code, w.Body)
	}
	if w := f.remote(t, "fetch"); w.Code != http.StatusOK {
		t.Fatalf("fetch = %d %s", w.Code, w.Body)
	}
	fixtureGit(t, f.work, "config", "hook.scan.enabled", "false")
	if w := f.remote(t, "push"); w.Code != http.StatusOK {
		t.Fatalf("push with the hook switched off returned %d: %s", w.Code, w.Body)
	}
	if got := f.marked(t); len(got) != 0 {
		t.Fatalf("programs ran: %v", got)
	}
}
