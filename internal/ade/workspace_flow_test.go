package ade

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ez-code/internal/commands"
)

// flowFixture is the Project "home", whose work is on a branch of its own.
type flowFixture struct {
	*commandsFixture
	at string // the addresses of its Workspace
}

func newFlowFixture(t *testing.T) *flowFixture {
	t.Helper()
	f := &flowFixture{commandsFixture: newCommandsFixture(t)}
	f.s.flowRoutes(f.mux)
	f.s.gitRoutes(f.mux)
	f.at = "/api/workspaces/" + f.home.Workspaces[0].ID
	return f
}

func (f *flowFixture) flow(t *testing.T) workspaceFlow {
	t.Helper()
	return decoded[workspaceFlow](t, f.call(t, "GET", f.at+"/flow", nil), 200)
}

// changed is the list behind the number, as "status path +added -deleted".
func (f *flowFixture) changed(t *testing.T, base string) (list []string) {
	t.Helper()
	for _, item := range decoded[flowChanges](t, f.call(t, "GET", f.at+"/changes?base="+base, nil), 200).Files {
		lines := fmt.Sprintf("+%d -%d", item.Added, item.Deleted)
		if item.Binary {
			lines = "no text"
		}
		list = append(list, item.Status+" "+item.Path+" "+lines)
	}
	return list
}

// status is what the list of the change tool has, which asks Git itself.
func (f *flowFixture) status(t *testing.T) (list []string) {
	t.Helper()
	for _, item := range decoded[gitStatus](t, f.call(t, "GET", f.at+"/git", nil), 200).Changes {
		list = append(list, item.Path)
	}
	return list
}

// check runs a check, which passes.
func (f *flowFixture) check(t *testing.T) {
	t.Helper()
	list := decoded[projectCommands](t, f.call(t, "GET", "/api/projects/home/commands", nil), 200).Commands
	if len(list) == 0 {
		list = f.register(t, checkCommand("시험", "true"))
	}
	run := decoded[commands.Run](t, f.call(t, "POST", f.at+"/commands/"+list[0].ID+"/run", nil), 200)
	if end := f.ends(t, run.ID); end.Run.State != commands.Passed {
		t.Fatalf("%+v", end)
	}
}

// valid is whether the check still says something about the files.
func (f *flowFixture) valid(t *testing.T) bool {
	t.Helper()
	return !f.flow(t).Checks[0].Stale
}

// A file the user's Git stores through a filter is something else in a commit
// than on disk. That alone is no change: the number beside it says none, too.
func TestFlowOfFilteredFiles(t *testing.T) {
	f := newFlowFixture(t)
	fixtureGit(t, f.repo, "config", "filter.up.clean", "tr a-z A-Z")
	fixtureGit(t, f.repo, "config", "filter.up.smudge", "tr A-Z a-z")
	baseFile(t, f.repo, ".gitattributes", "*.up filter=up\n")
	write := func(name, text string, minute int) {
		t.Helper()
		baseFile(t, f.repo, name, text)
		// Older than the index, as in a checkout: of a file as old as the index
		// Git does not trust the entry.
		when := filteredFixtureTime.Add(time.Duration(minute) * time.Minute)
		if err := os.Chtimes(filepath.Join(f.repo, name), when, when); err != nil {
			t.Fatal(err)
		}
	}
	write("secret.up", "hello\n", 0)
	write("other.up", "hello\n", 0)
	fixtureGit(t, f.repo, "add", "-A")
	fixtureGit(t, f.repo, "commit", "-qm", "filtered")
	if got := fixtureGitOutput(t, f.repo, "cat-file", "-p", "HEAD:secret.up"); got != "HELLO" {
		t.Fatalf("the filter did not run: %q", got)
	}
	fixtureGit(t, f.repo, "switch", "-qc", "work")
	commitFixture(t, f.repo, "code.txt", "baseline\nmore\n")

	now := f.flow(t)
	if now.Open != (flowNumbers{}) || now.Changed != (flowNumbers{Files: 1, Added: 1}) || f.status(t) != nil {
		t.Fatalf("%+v open, %+v changed, the list has %q", now.Open, now.Changed, f.status(t))
	}
	if got := f.changed(t, now.Base); !slices.Equal(got, []string{"modified code.txt +1 -0"}) {
		t.Fatalf("changed: %q", got)
	}
	f.check(t)
	if !f.valid(t) {
		t.Fatal("the files have changed without a change")
	}

	write("secret.up", "other\n", 1)
	now = f.flow(t)
	if now.Open.Files != 1 || now.Changed.Files != 2 || !slices.Equal(f.status(t), []string{"secret.up"}) {
		t.Errorf("%+v open, %+v changed, the list has %q", now.Open, now.Changed, f.status(t))
	}
	if f.valid(t) {
		t.Error("the check says nothing about the changed file")
	}
	// What is on disk decides, and not what the filter makes of it: the
	// commit changes nothing of what the check has seen.
	f.check(t)
	fixtureGit(t, f.repo, "commit", "-qam", "the filtered file")
	if now = f.flow(t); now.Open.Files != 0 || now.Changed.Files != 2 || now.Checks[0].Stale {
		t.Errorf("committed: %+v open, %+v changed, %+v", now.Open, now.Changed, now.Checks[0])
	}
}

// More content behind a filter than is read: there is an answer all the same.
func TestFlowOfMuchBehindAFilter(t *testing.T) {
	f := newFlowFixture(t)
	fixtureGit(t, f.repo, "config", "filter.size.clean", "wc -c")
	baseFile(t, f.repo, ".gitattributes", "*.model filter=size\n")
	largeFile(t, f.repo, "one.model", checkpointUnfilteredLimit+1)
	if err := os.Chtimes(filepath.Join(f.repo, "one.model"), filteredFixtureTime, filteredFixtureTime); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.repo, "add", "-A")
	fixtureGit(t, f.repo, "commit", "-qm", "a model")
	f.check(t)
	if now := f.flow(t); now.Open.Files != 0 || f.status(t) != nil || now.Checks[0].Stale {
		t.Fatalf("%+v open, the list has %q, %+v", now.Open, f.status(t), now.Checks[0])
	}
	largeFile(t, f.repo, "one.model", checkpointUnfilteredLimit+2)
	if now := f.flow(t); now.Open != (flowNumbers{Files: 1}) || !now.Checks[0].Stale {
		t.Errorf("%+v open, %+v", now.Open, now.Checks[0])
	}
}

func largeFile(t *testing.T, dir, name string, size int64) {
	t.Helper()
	baseFile(t, dir, name, "")
	// Sparse: it takes no room, and as long to read as any other.
	if err := os.Truncate(filepath.Join(dir, name), size); err != nil {
		t.Fatal(err)
	}
}

// Files nobody told Git to ignore are not read whenever somebody looks, if
// they are large. They are on the list, and a check knows when they change.
func TestFlowLeavesLargeFilesUnread(t *testing.T) {
	f := newFlowFixture(t)
	baseFile(t, f.repo, "app/main.txt", "one\n")
	largeFile(t, f.repo, "app/tracked.bin", 1000)
	fixtureGit(t, f.repo, "add", "-A")
	fixtureGit(t, f.repo, "commit", "-qm", "app")
	baseFile(t, f.repo, "app/main.txt", "one\ntwo\n")
	large := []string{"data \"set\".bin", "app/tracked.bin"}
	for _, name := range large {
		largeFile(t, f.repo, name, sideReadLimit)
		// Git would fail to read it.
		if err := os.Chmod(filepath.Join(f.repo, name), 0); err != nil {
			t.Fatal(err)
		}
	}
	largeFile(t, f.repo, "app/small.bin", 3000)
	now := f.flow(t)
	if now.Open != (flowNumbers{Files: 4, Added: 1}) {
		t.Errorf("%+v", now.Open)
	}
	want := []string{"modified app/main.txt +1 -0", "added app/small.bin no text", "modified app/tracked.bin no text", "added data \"set\".bin no text"}
	if got := f.changed(t, now.Head); !slices.Equal(got, want) {
		t.Errorf("changed: %q", got)
	}

	f.check(t)
	if !f.valid(t) {
		t.Error("nothing has changed since the check")
	}
	later := time.Now().Add(time.Second)
	if err := os.Chtimes(filepath.Join(f.repo, large[0]), later, later); err != nil {
		t.Fatal(err)
	}
	if f.valid(t) {
		t.Error("the check has not seen what was written")
	}

	// A Workspace that is a folder of the repository has its own list, and
	// what lies beside it is not read either.
	side, err := openSideGit(t.Context(), gitFixtureWorkspace(t, filepath.Join(f.repo, "app")))
	if err != nil {
		t.Fatal(err)
	}
	defer side.close()
	_, tree, err := side.trees(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	list, _, err := side.changes(t.Context(), now.Head, tree)
	if err != nil || len(list) != 3 || list[0] != (baseChange{Path: "main.txt", Status: "modified", Added: 1}) {
		t.Errorf("%+v %v", list, err)
	}
}

// The title line of every open session asks for this. A larger repository may
// take Git longer, and is not to take more of Git.
func TestFlowRunsNoMoreGitInALargeRepository(t *testing.T) {
	f := newFlowFixture(t)
	fixtureGit(t, f.repo, "switch", "-qc", "work")
	commitFixture(t, f.repo, "code.txt", "first\n")
	baseFile(t, f.repo, "code.txt", "second\n")
	count := func(path string) (list []string) {
		t.Helper()
		var mu sync.Mutex // some of them run at a time, in no order
		watch := func(args []string) {
			mu.Lock()
			defer mu.Unlock()
			list = append(list, args[gitSubcommand(args)])
		}
		gitWatched.Store(&watch)
		defer gitWatched.Store(nil)
		if w := f.call(t, "GET", f.at+path, nil); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		slices.Sort(list)
		return list
	}
	flow, status := count("/flow"), count("/git")
	if len(flow) == 0 || len(status) == 0 {
		t.Fatal("no Git was counted")
	}
	for i := range 300 {
		baseFile(t, f.repo, fmt.Sprintf("src/%03d/file.txt", i), strings.Repeat("line\n", i))
	}
	for i := range 12 {
		commitFixture(t, f.repo, "code.txt", fmt.Sprintf("commit %d\n", i))
	}
	for i := range 200 {
		baseFile(t, f.repo, fmt.Sprintf("src/%03d/file.txt", i), "changed\n")
		baseFile(t, f.repo, fmt.Sprintf("new/%03d.txt", i), "new\n")
	}
	if again := count("/flow"); !slices.Equal(again, flow) {
		t.Errorf("Git ran for\n%q and before\n%q", again, flow)
	}
	if again := count("/git"); !slices.Equal(again, status) {
		t.Errorf("Git ran for\n%q and before\n%q", again, status)
	}
	if now := f.flow(t); now.Ahead != 13 || now.Open.Files != 400 {
		t.Errorf("%+v", now)
	}
}
