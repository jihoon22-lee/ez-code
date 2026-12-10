package ade

import (
	"context"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"net/http"
	"os"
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
		"gitCommandInput":           "the wrapper",
		"readGitConfigScopes":       "lists configuration, which runs nothing",
		"gitOverridesApply":         "reads one setting outside any repository",
		"submoduleConfig":           "lists the index under the overrides",
		"repositoryConfigOverrides": "reads back one setting under the overrides",
		"hasPrePushHook":            "resolves a path",
		"gitRemote":                 "runs under remoteGitEnv's overrides",
		"gitAuthorIdentity":         "reads the user's name and e-mail",
		"clone":                     "clones into a new directory, which has no configuration yet",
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
func TestPullRunsTheUsersFilterAndNotTheRepositorys(t *testing.T) {
	f, mark := remoteWithFilters(t)
	f.global(t, "[filter \"mine\"]\n\tsmudge = "+mark+" mine\n")
	fixtureGit(t, f.work, "config", "filter.theirs.smudge", mark+" theirs")
	fixtureGit(t, f.work, "config", "filter.theirs.required", "true")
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
		if w := gitOpsPost(t, mux, "stash", obj{"action": action}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "병합 드라이버(mark)") {
			t.Fatalf("stash %s = %d %s", action, w.Code, w.Body)
		}
	}
	if w := gitOpsPost(t, mux, "stash", obj{"action": "list"}); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "stash@{0}") {
		t.Fatalf("stash list = %d %s", w.Code, w.Body)
	}
	if w := gitOpsPost(t, mux, "stash", obj{"action": "drop"}); w.Code != http.StatusOK {
		t.Fatalf("stash drop = %d %s", w.Code, w.Body)
	}
	if marked := r.marked(t); len(marked) != 0 {
		t.Fatalf("programs ran: %v", marked)
	}
}
