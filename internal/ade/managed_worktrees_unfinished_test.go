package ade

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// addStop names a point at which `git worktree add` can stop. Up to each,
// Git has written what add_worktree writes in this order (builtin/worktree.c,
// the same in Git 2.53 and 2.56): with -b, the branch (a `git branch` child,
// before anything else); the admin entry <common>/worktrees/<name>; its lock,
// "initializing"; the directory; the entry's gitdir; the directory's .git
// file; commondir and the entry's refs/; HEAD; the checkout (index, files,
// ORIG_HEAD); and last it removes the lock.
type addStop int

const (
	stopAfterBranch addStop = iota
	stopAfterEntry
	stopAfterLock
	stopAfterDirectory
	stopAfterGitdir
	stopAfterDotGit
	stopBeforeHead
	stopAfterHead
	stopBeforeUnlock
)

func (f managedFixture) head(t *testing.T) string {
	t.Helper()
	head, err := managedOID(t.Context(), f.repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return head
}

// reserve writes the row of a create that has not finished. created is the
// branch the row records, "" as a row an earlier release wrote or a detached
// create has it.
func (f managedFixture) reserve(t *testing.T, id, created string) {
	t.Helper()
	if _, err := f.state.registry.db.Exec("INSERT INTO managed_worktrees(id,project,source,base,ref,common,status,verified_source,created_branch) VALUES(?,?,?,?,?,?,'creating',1,?)",
		id, f.projectID(), f.ws.ID, f.head(t), "refs/heads/main", commonGitDirectory(f.repo), created); err != nil {
		t.Fatal(err)
	}
}

// stoppedAdd stands for a create an earlier Daemon did not finish: its row
// records branch (none for a detached create), and on disk is what a real
// `git worktree add` has written when it stops at stop.
func (f managedFixture) stoppedAdd(t *testing.T, n int, branch string, stop addStop) (id, dir, entry string) {
	t.Helper()
	id = managedRequestID(n)
	dir = managedDir(id, false)
	entry = filepath.Join(f.repo, ".git", "worktrees", id)
	created := ""
	args := []string{"-C", f.repo, "worktree", "add", "-q"}
	if branch != "" {
		created = "refs/heads/" + branch
		args = append(args, "-b", branch)
	} else {
		args = append(args, "--detach")
	}
	f.reserve(t, id, created)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	lifecycleGit(t, append(args, dir, f.head(t))...)
	remove := func(path string) {
		t.Helper()
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
	if stop < stopBeforeUnlock {
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if file.Name() != ".git" {
				remove(filepath.Join(dir, file.Name()))
			}
		}
		remove(filepath.Join(entry, "index"))
		remove(filepath.Join(entry, "ORIG_HEAD"))
	}
	if stop < stopAfterHead {
		remove(filepath.Join(entry, "HEAD"))
		remove(filepath.Join(entry, "logs"))
	}
	if stop < stopBeforeHead {
		remove(filepath.Join(entry, "commondir"))
		remove(filepath.Join(entry, "refs"))
	}
	if stop < stopAfterDotGit {
		remove(filepath.Join(dir, ".git"))
	}
	if stop < stopAfterGitdir {
		remove(filepath.Join(entry, "gitdir"))
	}
	if stop < stopAfterDirectory {
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
	}
	if stop >= stopAfterLock {
		if err := os.WriteFile(filepath.Join(entry, "locked"), []byte("initializing\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	} else if stop < stopAfterEntry {
		if err := os.Remove(entry); err != nil {
			t.Fatal(err)
		}
	}
	return id, dir, entry
}

// branchAt returns the commit refs/heads/<name> points at, "" without it.
func (f managedFixture) branchAt(t *testing.T, name string) string {
	t.Helper()
	for _, line := range strings.Split(fixtureGitOutput(t, f.repo, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/"), "\n") {
		if ref, oid, ok := strings.Cut(line, " "); ok && ref == "refs/heads/"+name {
			return oid
		}
	}
	return ""
}

// At startup, a reservation whose create stopped takes back the branch
// `git worktree add -b` made for it, together with the rest of what the
// create left. A branch that moved, is checked out, carries someone's work
// or is not the one the row records stays.
func TestStartupTakesBackTheBranchOfAnUnfinishedManagedWorktree(t *testing.T) {
	f := newManagedFixture(t)
	head := f.head(t)
	// Git made the branch and stopped, or removed the rest itself when the
	// Daemon's stop reached it as a signal.
	onlyBranch, _, _ := f.stoppedAdd(t, 1, "feature/only-branch", stopAfterBranch)
	// HEAD names the branch, nothing is checked out.
	atHead, atHeadDir, _ := f.stoppedAdd(t, 2, "feature/at-head", stopAfterHead)
	// Checked out completely, never registered.
	whole, wholeDir, _ := f.stoppedAdd(t, 3, "feature/whole", stopBeforeUnlock)
	// Someone worked in the directory: it stays, and its branch with it.
	worked, workedDir, _ := f.stoppedAdd(t, 4, "feature/worked", stopBeforeUnlock)
	if err := os.WriteFile(filepath.Join(workedDir, "mine.txt"), []byte("user work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The branch moved after the create stopped.
	moved, _, _ := f.stoppedAdd(t, 5, "feature/moved", stopAfterBranch)
	tree := fixtureGitOutput(t, f.repo, "rev-parse", "HEAD^{tree}")
	later := fixtureGitOutput(t, f.repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit-tree", tree, "-p", head, "-m", "work on the branch")
	lifecycleGit(t, "-C", f.repo, "branch", "-f", "feature/moved", later)
	// The branch is checked out in a worktree of the user's.
	checked, _, _ := f.stoppedAdd(t, 6, "feature/checked", stopAfterBranch)
	lifecycleGit(t, "-C", f.repo, "worktree", "add", "-q", filepath.Join(t.TempDir(), "mine"), "feature/checked")
	// A row an earlier release wrote does not say which branch it made.
	unrecorded := managedRequestID(7)
	f.reserve(t, unrecorded, "")
	lifecycleGit(t, "-C", f.repo, "branch", "feature/unrecorded", head)

	f.state.managedTrees.recoverReservations(t.Context())

	rows := f.rows(t)
	for _, id := range []string{onlyBranch, atHead, whole, moved, checked, unrecorded} {
		if _, kept := rows[id]; kept {
			t.Fatalf("reservation %s of an earlier Daemon was not reclaimed: %v", id, rows)
		}
	}
	if rows[worked] != "creating" {
		t.Fatalf("a reservation whose directory holds other files was dropped: %v", rows)
	}
	for _, dir := range []string{atHeadDir, wholeDir} {
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Fatalf("the reclaimed reservation left its directory %s: %v", dir, err)
		}
	}
	for _, name := range []string{"feature/only-branch", "feature/at-head", "feature/whole"} {
		if at := f.branchAt(t, name); at != "" {
			t.Fatalf("the branch %s the unfinished create made is still at %s", name, at)
		}
	}
	for name, at := range map[string]string{"feature/worked": head, "feature/moved": later, "feature/checked": head, "feature/unrecorded": head, "main": head} {
		if got := f.branchAt(t, name); got != at {
			t.Fatalf("branch %s is at %q, want %q", name, got, at)
		}
	}
	if data, err := os.ReadFile(filepath.Join(workedDir, "mine.txt")); err != nil || string(data) != "user work\n" {
		t.Fatalf("user work in a kept reservation: %q %v", data, err)
	}
}

// A create whose `git worktree add -b` fails after Git made the branch
// leaves neither the branch nor the reservation, so the same name can be
// used once the cause is gone.
func TestAFailedManagedWorktreeCreateTakesBackItsBranch(t *testing.T) {
	f := newManagedFixture(t)
	// A committed path longer than a file name can be: Git makes the branch,
	// then the checkout fails and Git removes the directory and its entry.
	long := strings.Repeat("x", 300)
	blob := filepath.Join(t.TempDir(), "blob")
	if err := os.WriteFile(blob, []byte("unreadable\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oid := fixtureGitOutput(t, f.repo, "hash-object", "-w", blob)
	lifecycleGit(t, "-C", f.repo, "update-index", "--add", "--cacheinfo", "100644,"+oid+","+long)
	lifecycleGit(t, "-C", f.repo, "commit", "-qm", "a path that cannot be checked out")
	id := managedRequestID(1)
	f.call(t, "POST", f.base, obj{"requestId": id, "branch": "feature/long"}, 409, nil)
	if at := f.branchAt(t, "feature/long"); at != "" {
		t.Fatalf("the failed create left its branch at %s", at)
	}
	if rows := f.rows(t); len(rows) != 0 {
		t.Fatalf("the failed create left its reservation: %v", rows)
	}
	if _, err := os.Lstat(managedDir(id, false)); !os.IsNotExist(err) {
		t.Fatalf("the failed create left its directory: %v", err)
	}
	lifecycleGit(t, "-C", f.repo, "rm", "-q", "--cached", long)
	lifecycleGit(t, "-C", f.repo, "commit", "-qm", "without it")
	var item managedWorkspace
	f.call(t, "POST", f.base, obj{"requestId": managedRequestID(2), "branch": "feature/long"}, 200, &item)
	if item.Status != "ready" || f.branchAt(t, "feature/long") != f.head(t) {
		t.Fatalf("create with the name the failed one used: %+v", item)
	}
}

// A branch that exists before the create is not the create's. The create
// is refused, and the branch stays, also when it is at the reserved commit
// and checked out nowhere, and when the name is given as @{-1}.
func TestAManagedWorktreeCreateLeavesABranchThatExists(t *testing.T) {
	f := newManagedFixture(t)
	head := f.head(t)
	lifecycleGit(t, "-C", f.repo, "branch", "feature/existing")
	f.call(t, "POST", f.base, obj{"requestId": managedRequestID(1), "branch": "feature/existing"}, 409, nil)
	if at := f.branchAt(t, "feature/existing"); at != head {
		t.Fatalf("the branch that existed is at %q, want %q", at, head)
	}
	lifecycleGit(t, "-C", f.repo, "switch", "-q", "feature/existing")
	lifecycleGit(t, "-C", f.repo, "switch", "-q", "main")
	f.call(t, "POST", f.base, obj{"requestId": managedRequestID(2), "branch": "@{-1}"}, 409, nil)
	if at := f.branchAt(t, "feature/existing"); at != head {
		t.Fatalf("the branch that existed is at %q, want %q", at, head)
	}
	if rows := f.rows(t); len(rows) != 0 {
		t.Fatalf("refused creates left reservations: %v", rows)
	}
}

// The same request finishes a create its first try left after `git branch`:
// the branch that try made does not make Git refuse the retry.
func TestAManagedWorktreeCreateRetriesOverItsOwnBranch(t *testing.T) {
	f := newManagedFixture(t)
	id, dir, _ := f.stoppedAdd(t, 1, "feature/retried", stopAfterBranch)
	var item managedWorkspace
	f.call(t, "POST", f.base, obj{"requestId": id, "branch": "feature/retried"}, 200, &item)
	if item.Status != "ready" || item.Directory != dir {
		t.Fatalf("retried create: %+v", item)
	}
	if ref := fixtureGitOutput(t, dir, "symbolic-ref", "HEAD"); ref != "refs/heads/feature/retried" {
		t.Fatalf("the retried worktree is on %q", ref)
	}
}

// A create that stopped before Git wrote the directory's .git file leaves
// the admin entry Git locked as "initializing": `git worktree prune` skips
// it, and without gitdir `git worktree list` does not show it. Startup takes
// it back with the reservation when it is provably the reservation's: named
// after the directory, locked "initializing", without HEAD, and naming the
// directory's .git if it names one. Any other entry stays.
func TestStartupTakesBackTheLockedEntryOfAnUnfinishedManagedWorktree(t *testing.T) {
	f := newManagedFixture(t)
	type left struct{ id, dir, entry, branch string }
	var taken []left
	for n, stop := range []addStop{stopAfterEntry, stopAfterLock, stopAfterDirectory, stopAfterGitdir} {
		branch := ""
		if n%2 == 1 {
			branch = fmt.Sprintf("feature/stop-%d", n)
		}
		id, dir, entry := f.stoppedAdd(t, n+1, branch, stop)
		taken = append(taken, left{id, dir, entry, branch})
	}
	// The entry names another directory.
	_, _, elsewhere := f.stoppedAdd(t, 10, "", stopAfterGitdir)
	other := filepath.Join(t.TempDir(), "other", ".git")
	if err := os.WriteFile(filepath.Join(elsewhere, "gitdir"), []byte(other+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The entry is locked for another reason.
	_, _, mine := f.stoppedAdd(t, 11, "", stopAfterLock)
	if err := os.WriteFile(filepath.Join(mine, "locked"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Git went on to write HEAD in the entry.
	_, _, headed := f.stoppedAdd(t, 12, "", stopAfterGitdir)
	if err := os.WriteFile(filepath.Join(headed, "HEAD"), []byte(f.head(t)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	f.state.managedTrees.recoverReservations(t.Context())

	if rows := f.rows(t); len(rows) != 0 {
		t.Fatalf("reservations of an earlier Daemon without a checkout remain: %v", rows)
	}
	list := fixtureGitOutput(t, f.repo, "worktree", "list", "--porcelain")
	for _, l := range taken {
		if _, err := os.Lstat(l.entry); !os.IsNotExist(err) {
			t.Fatalf("the unfinished create %s left its admin entry: %v", l.id, err)
		}
		if _, err := os.Lstat(l.dir); !os.IsNotExist(err) {
			t.Fatalf("the unfinished create %s left its directory: %v", l.id, err)
		}
		if strings.Contains(list, l.dir) {
			t.Fatalf("Git still lists %s:\n%s", l.dir, list)
		}
		if l.branch != "" && f.branchAt(t, l.branch) != "" {
			t.Fatalf("the unfinished create %s left its branch %s", l.id, l.branch)
		}
	}
	for _, entry := range []string{elsewhere, mine, headed} {
		if _, err := os.Lstat(filepath.Join(entry, "locked")); err != nil {
			t.Fatalf("an entry that is not provably the reservation's was touched: %v", err)
		}
	}
}

// A create that stopped after Git wrote the directory's .git file and
// before HEAD leaves a directory Git cannot open ("not a git repository"),
// which the check for a half-made checkout could only keep. Startup takes it
// back when the directory holds nothing but that .git file, naming an entry
// of the repository that is locked "initializing", has no HEAD and names the
// directory back. A directory or an entry with anything else stays.
func TestStartupTakesBackACheckoutStoppedBeforeHead(t *testing.T) {
	f := newManagedFixture(t)
	afterDotGit, afterDotGitDir, afterDotGitEntry := f.stoppedAdd(t, 1, "", stopAfterDotGit)
	beforeHead, beforeHeadDir, beforeHeadEntry := f.stoppedAdd(t, 2, "feature/before-head", stopBeforeHead)
	// Someone's file next to the .git file.
	worked, workedDir, workedEntry := f.stoppedAdd(t, 3, "feature/worked-before-head", stopBeforeHead)
	if err := os.WriteFile(filepath.Join(workedDir, "mine.txt"), []byte("user work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The entry names another directory.
	elsewhere, elsewhereDir, elsewhereEntry := f.stoppedAdd(t, 4, "", stopBeforeHead)
	if err := os.WriteFile(filepath.Join(elsewhereEntry, "gitdir"), []byte(filepath.Join(t.TempDir(), ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The entry is not locked.
	unlocked, unlockedDir, unlockedEntry := f.stoppedAdd(t, 5, "", stopBeforeHead)
	if err := os.Remove(filepath.Join(unlockedEntry, "locked")); err != nil {
		t.Fatal(err)
	}
	// The .git file names a copy of the entry outside the repository's
	// worktrees directory.
	stray, strayDir, strayEntry := f.stoppedAdd(t, 6, "", stopBeforeHead)
	copied := t.TempDir()
	for _, name := range []string{"locked", "gitdir", "commondir"} {
		data, err := os.ReadFile(filepath.Join(strayEntry, name))
		if err == nil {
			err = os.WriteFile(filepath.Join(copied, name), data, 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(strayDir, ".git"), []byte("gitdir: "+copied+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Git wrote both links relative to where they are.
	lifecycleGit(t, "-C", f.repo, "config", "worktree.useRelativePaths", "true")
	relative, relativeDir, relativeEntry := f.stoppedAdd(t, 7, "feature/relative", stopBeforeHead)
	lifecycleGit(t, "-C", f.repo, "config", "--unset", "worktree.useRelativePaths")
	if data, err := os.ReadFile(filepath.Join(relativeDir, ".git")); err != nil || !strings.HasPrefix(string(data), "gitdir: ../") {
		t.Fatalf("the .git file of a relative worktree: %q %v", data, err)
	}

	f.state.managedTrees.recoverReservations(t.Context())

	rows := f.rows(t)
	for _, id := range []string{afterDotGit, beforeHead, relative} {
		if _, kept := rows[id]; kept {
			t.Fatalf("reservation %s stopped before HEAD was not reclaimed: %v", id, rows)
		}
	}
	for _, id := range []string{worked, elsewhere, unlocked, stray} {
		if rows[id] != "creating" {
			t.Fatalf("reservation %s with something else in it was dropped: %v", id, rows)
		}
	}
	for _, path := range []string{afterDotGitDir, afterDotGitEntry, beforeHeadDir, beforeHeadEntry, relativeDir, relativeEntry} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("the reservation stopped before HEAD left %s: %v", path, err)
		}
	}
	for _, path := range []string{filepath.Join(workedDir, ".git"), workedEntry, filepath.Join(elsewhereDir, ".git"), elsewhereEntry,
		filepath.Join(unlockedDir, ".git"), unlockedEntry, filepath.Join(strayDir, ".git"), strayEntry, filepath.Join(copied, "locked")} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("a kept reservation lost %s: %v", path, err)
		}
	}
	for _, name := range []string{"feature/before-head", "feature/relative"} {
		if at := f.branchAt(t, name); at != "" {
			t.Fatalf("the reservation stopped before HEAD left its branch %s at %s", name, at)
		}
	}
	if at := f.branchAt(t, "feature/worked-before-head"); at != f.head(t) {
		t.Fatalf("the branch of a kept reservation is at %q", at)
	}
	if data, err := os.ReadFile(filepath.Join(workedDir, "mine.txt")); err != nil || string(data) != "user work\n" {
		t.Fatalf("user work in a kept reservation: %q %v", data, err)
	}
	list := fixtureGitOutput(t, f.repo, "worktree", "list", "--porcelain")
	if strings.Contains(list, afterDotGitDir) || strings.Contains(list, beforeHeadDir) || !strings.Contains(list, workedDir) {
		t.Fatalf("worktrees after recovery:\n%s", list)
	}
}

// The same request finishes a create its first try left with a locked
// entry: Git does not make the worktree's entry under another name and
// leave the old one locked.
func TestAManagedWorktreeCreateRetriesOverItsOwnEntry(t *testing.T) {
	f := newManagedFixture(t)
	id, dir, entry := f.stoppedAdd(t, 1, "", stopAfterLock)
	var item managedWorkspace
	f.call(t, "POST", f.base, obj{"requestId": id}, 200, &item)
	if item.Status != "ready" || item.Directory != dir {
		t.Fatalf("retried create: %+v", item)
	}
	entries, err := os.ReadDir(filepath.Dir(entry))
	if err != nil || len(entries) != 1 || entries[0].Name() != id {
		t.Fatalf("admin entries after the retry: %v %v", entries, err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, ".git")); err != nil || string(data) != "gitdir: "+entry+"\n" {
		t.Fatalf("the retried worktree's .git: %q %v", data, err)
	}
	if _, err := os.Lstat(filepath.Join(entry, "locked")); !os.IsNotExist(err) {
		t.Fatalf("the retried worktree is still locked: %v", err)
	}
}

// Reclaim, the unregister check and the list drop a reservation whose create
// made no directory, and take back the locked entry that create left.
func TestDroppedManagedWorktreeReservationsTakeBackTheirEntry(t *testing.T) {
	f := newManagedFixture(t)
	reclaimed, _, reclaimedEntry := f.stoppedAdd(t, 1, "", stopAfterLock)
	var item managedWorkspace
	f.call(t, "POST", f.base+"/"+reclaimed+"/reclaim", obj{}, 200, &item)
	_, _, unregisteredEntry := f.stoppedAdd(t, 2, "", stopAfterLock)
	if f.state.managedTrees.busy(f.ws.ID) {
		t.Fatal("a reservation without a directory keeps the workspace from being unregistered")
	}
	_, _, listedEntry := f.stoppedAdd(t, 3, "", stopAfterLock)
	var list struct{ Items []managedWorkspace }
	f.call(t, "GET", f.base, nil, 200, &list)
	if rows := f.rows(t); len(rows) != 0 || len(list.Items) != 0 {
		t.Fatalf("dropped reservations remain: %v %+v", rows, list.Items)
	}
	for _, entry := range []string{reclaimedEntry, unregisteredEntry, listedEntry} {
		if _, err := os.Lstat(entry); !os.IsNotExist(err) {
			t.Fatalf("the dropped reservation left its admin entry %s: %v", entry, err)
		}
	}
}

// Reclaim, the unregister check and the list drop a reservation whose create
// made no directory, and take back the branch that create made.
func TestDroppedManagedWorktreeReservationsTakeBackTheirBranch(t *testing.T) {
	f := newManagedFixture(t)
	reclaimed, _, _ := f.stoppedAdd(t, 1, "feature/reclaimed", stopAfterBranch)
	var item managedWorkspace
	f.call(t, "POST", f.base+"/"+reclaimed+"/reclaim", obj{}, 200, &item)
	f.stoppedAdd(t, 2, "feature/unregistered", stopAfterBranch)
	if f.state.managedTrees.busy(f.ws.ID) {
		t.Fatal("a reservation without a directory keeps the workspace from being unregistered")
	}
	f.stoppedAdd(t, 3, "feature/listed", stopAfterBranch)
	var list struct{ Items []managedWorkspace }
	f.call(t, "GET", f.base, nil, 200, &list)
	if rows := f.rows(t); len(rows) != 0 || len(list.Items) != 0 {
		t.Fatalf("dropped reservations remain: %v %+v", rows, list.Items)
	}
	for _, name := range []string{"feature/reclaimed", "feature/unregistered", "feature/listed"} {
		if at := f.branchAt(t, name); at != "" {
			t.Fatalf("the dropped reservation left its branch %s at %s", name, at)
		}
	}
}
