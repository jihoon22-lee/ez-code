package commands

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

// fakeProcess prints what its script says and ends when it is told to.
type fakeProcess struct {
	out  *io.PipeReader
	in   *io.PipeWriter
	once sync.Once
	exit chan int
	left func() // before anyone learns that it ended
	err  error
}

func (p *fakeProcess) Read(b []byte) (int, error) { return p.out.Read(b) }
func (p *fakeProcess) Stop()                      { p.finish(143) }
func (p *fakeProcess) Wait() (int, error)         { return <-p.exit, p.err }
func (p *fakeProcess) finish(exit int) {
	p.once.Do(func() { p.left(); p.exit <- exit; p.in.Close() })
}

// fakeHost runs scripts of its own: "exit N" ends at once, anything else runs
// until the test ends it.
type fakeHost struct {
	mu      sync.Mutex
	started map[string]*fakeProcess // by run
	order   []string                // names, as they were started
	seen    []string                // "name state" of every change
	begin   func(Run) error
	enter   func() error
	most    int
	now     int
}

func (h *fakeHost) Begin(_ context.Context, run Run) (string, string, error) {
	if h.begin != nil {
		if err := h.begin(run); err != nil {
			return "", "", err
		}
	}
	return "head", "tree", nil
}

func (h *fakeHost) Start(_ context.Context, run Run, script string) (Process, error) {
	out, in := io.Pipe()
	p := &fakeProcess{out: out, in: in, exit: make(chan int, 1), left: func() { h.mu.Lock(); h.now--; h.mu.Unlock() }}
	h.mu.Lock()
	h.started[run.ID] = p
	h.order = append(h.order, run.Name)
	h.now++
	h.most = max(h.most, h.now)
	h.mu.Unlock()
	go func() {
		var code int
		fmt.Fprintf(in, "running %s\n", script)
		if _, err := fmt.Sscanf(script, "exit %d", &code); err == nil {
			p.finish(code)
		}
	}()
	return p, nil
}

func (h *fakeHost) Changed(run Run) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seen = append(h.seen, run.Name+" "+run.State)
}

func (h *fakeHost) Enter(context.Context) (func(), error) {
	if h.enter != nil {
		if err := h.enter(); err != nil {
			return nil, err
		}
	}
	return func() {}, nil
}

func (h *fakeHost) process(id string) *fakeProcess {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.started[id]
}

func (h *fakeHost) changes(name string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, line := range h.seen {
		if state, ok := strings.CutPrefix(line, name+" "); ok {
			out = append(out, state)
		}
	}
	return out
}

type fixture struct {
	*testing.T
	*Runner
	host *fakeHost
	db   *sql.DB
	ctx  context.Context
}

func openFixture(t *testing.T) fixture {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "commands.sqlite")+"?_txlock=immediate&_busy_timeout=5000&_journal_mode=WAL")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(Schema + `; CREATE TABLE projects(id TEXT PRIMARY KEY); CREATE TABLE workspaces(id TEXT PRIMARY KEY);
		INSERT INTO projects VALUES('p'); INSERT INTO workspaces VALUES('w1'),('w2'),('w3'),('w4'),('w5')`); err != nil {
		t.Fatal(err)
	}
	host := &fakeHost{started: map[string]*fakeProcess{}}
	r := New(db, host)
	r.again, r.leftover = 5*time.Millisecond, 5*time.Millisecond
	return fixture{t, r, host, db, context.Background()}
}

// loop runs the loop until the test ends or stop is called.
func (f fixture) loop() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.Loop(ctx) }()
	stop = func() { cancel(); <-done }
	f.Cleanup(stop)
	return stop
}

func (f fixture) save(list ...Command) []Command {
	f.Helper()
	now, err := f.Commands(f.ctx, "p")
	if err != nil {
		f.Fatal(err)
	}
	saved, err := f.Save(f.ctx, "p", Version(now), list)
	if err != nil {
		f.Fatal(err)
	}
	return saved
}

func (f fixture) begin(workspace, command string) Run {
	f.Helper()
	run, err := f.Runner.Start(f.ctx, "p", workspace, command)
	if err != nil {
		f.Fatal(err)
	}
	return run
}

// prepared has a Workspace prepared once more.
func (f fixture) prepared(workspace string) Run {
	f.Helper()
	run, err := f.Again(f.ctx, "p", workspace)
	if err != nil {
		f.Fatal(err)
	}
	return run
}

func (f fixture) until(what string, ok func() bool) {
	f.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			f.Fatalf("%s never came; changes: %v", what, f.host.seen)
		}
	}
}

func (f fixture) reaches(id, state string) Run {
	f.Helper()
	var run Run
	f.until(id+" "+state, func() bool {
		var err error
		if run, _, _, err = f.Output(f.ctx, id); err != nil {
			f.Fatal(err)
		}
		return run.State == state
	})
	return run
}

func check(name, script string) Command {
	return Command{Kind: Check, Name: name, Script: script, Minutes: 10}
}

func prepare(script string) Command { return Command{Kind: Prepare, Script: script, Minutes: 10} }

func TestCommandsAreChecked(t *testing.T) {
	f := openFixture(t)
	saved := f.save(prepare(" pnpm install \r\n\n"), check("  단위\n시험 ", "go test ./...\n"))
	if saved[0].Name != "준비" || saved[0].Script != " pnpm install" || saved[1].Name != "단위 시험" || saved[0].ID == saved[1].ID || saved[0].ID == "" {
		t.Fatalf("%+v", saved)
	}
	many := []Command{}
	for i := range maxChecks + 1 {
		many = append(many, check(fmt.Sprint(i), "x"))
	}
	for _, c := range []struct {
		list []Command
		want string
	}{
		{[]Command{{Kind: "other", Name: "x", Script: "x", Minutes: 1}}, "종류"},
		{[]Command{check("", "x")}, "이름을 적으세요"},
		{[]Command{check(strings.Repeat("가", 61), "x")}, "60자까지"},
		{[]Command{check("시험", " \n\t")}, "시험의 명령"},
		{[]Command{check("x", strings.Repeat("x", 4001))}, "4000바이트"},
		{[]Command{check("x", "a\x00b")}, "쓸 수 없는 문자"},
		{[]Command{{Kind: Check, Name: "x", Script: "x"}}, "1분부터 60분"},
		{[]Command{{Kind: Check, Name: "x", Script: "x", Minutes: 61}}, "1분부터 60분"},
		{[]Command{check("x", "a"), check("x", "b")}, "이름이 같은"},
		{[]Command{prepare("a"), {Kind: Prepare, Name: "둘째", Script: "b", Minutes: 1}}, "하나만"},
		{many, "8개까지"},
	} {
		refusal := new(Refusal)
		if _, err := f.Save(f.ctx, "p", Version(saved), c.list); !errors.As(err, &refusal) || !strings.Contains(refusal.Text, c.want) {
			t.Errorf("%q: %v", c.want, err)
		}
	}
	if list, _ := f.Commands(f.ctx, "p"); !slices.Equal(list, saved) {
		t.Fatalf("a refused change was kept: %+v", list)
	}
}

func TestSavingKeepsIDsAndSeesOtherChanges(t *testing.T) {
	f := openFixture(t)
	first := f.save(check("a", "1"), check("b", "2"))
	moved := f.save(Command{ID: first[1].ID, Kind: Check, Name: "b", Script: "3", Minutes: 5}, check("c", "4"), first[0])
	if moved[0].ID != first[1].ID || moved[2].ID != first[0].ID || moved[1].ID == "" {
		t.Fatalf("%+v", moved)
	}
	if _, err := f.Save(f.ctx, "p", Version(first), nil); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	// An ID of another Project, or one twice, names nothing.
	again, err := f.Save(f.ctx, "p", Version(moved), []Command{{ID: "cmd_other", Kind: Check, Name: "a", Script: "1", Minutes: 1}, moved[0], {ID: moved[0].ID, Kind: Check, Name: "z", Script: "1", Minutes: 1}})
	if err != nil || again[0].ID == "cmd_other" || again[2].ID == again[1].ID {
		t.Fatal(again, err)
	}
	if list, err := f.Commands(f.ctx, "other"); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}

func TestRuns(t *testing.T) {
	f := openFixture(t)
	saved := f.save(check("good", "exit 0"), check("bad", "exit 3"), check("long", "wait"))
	f.loop()
	good := f.begin("w1", saved[0].ID)
	if good.State != Waiting || good.Created == 0 {
		t.Fatalf("%+v", good)
	}
	good = f.reaches(good.ID, Passed)
	if good.Head != "head" || good.Tree != "tree" || good.Started < good.Created || good.Ended < good.Started || good.Exit != 0 {
		t.Fatalf("%+v", good)
	}
	f.until("word of every change", func() bool { return slices.Equal(f.host.changes("good"), []string{Waiting, Running, Passed}) })
	if _, output, cut, err := f.Output(f.ctx, good.ID); output != "running exit 0\n" || cut || err != nil {
		t.Fatal(output, cut, err)
	}
	if bad := f.reaches(f.begin("w1", saved[1].ID).ID, Failed); bad.Exit != 3 || bad.Reason != "" {
		t.Fatalf("%+v", bad)
	}
	long := f.begin("w1", saved[2].ID)
	f.reaches(long.ID, Running)
	f.until("live output", func() bool { _, output, _, _ := f.Output(f.ctx, long.ID); return output == "running wait\n" })
	if again := f.begin("w1", saved[2].ID); again.ID != long.ID {
		t.Fatalf("a second run of a running command: %+v", again)
	}
	if active, err := f.Runner.Active(f.ctx, "p", ""); err != nil || len(active) != 1 {
		t.Fatal(active, err)
	}
	if err := f.Stop(f.ctx, long.ID); err != nil {
		t.Fatal(err)
	}
	if long = f.reaches(long.ID, Cancelled); long.Exit != 0 {
		t.Fatalf("%+v", long)
	}
	if err := f.Stop(f.ctx, long.ID); err != nil {
		t.Fatal("stopping what has ended:", err)
	}
	if err := f.Stop(f.ctx, "run_none"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	latest, err := f.Latest(f.ctx, "w1")
	if err != nil || len(latest) != 3 || latest[0].ID != long.ID {
		t.Fatal(latest, err)
	}
	if _, err := f.Runner.Start(f.ctx, "p", "w1", "cmd_none"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := f.Again(f.ctx, "p", "w1"); !errors.Is(err, ErrNotFound) {
		t.Fatal("prepared without a command for that:", err)
	}
	// The last run of every command is listed, whatever came after it.
	for range 3 {
		f.reaches(f.begin("w1", saved[0].ID).ID, Passed)
	}
	recent, err := f.Recent(f.ctx, "w1", 2)
	names := []string{}
	for _, run := range recent {
		names = append(names, run.Name)
	}
	if err != nil || !slices.Equal(names, []string{"good", "good", "long", "bad"}) {
		t.Fatal(names, err)
	}
}

func TestQuitEndsEverythingInAWorkspace(t *testing.T) {
	f := openFixture(t)
	saved := f.save(check("a", "wait"), check("b", "wait"))
	f.loop()
	a, other := f.begin("w1", saved[0].ID), f.begin("w2", saved[0].ID)
	f.reaches(a.ID, Running)
	f.reaches(other.ID, Running)
	b := f.begin("w1", saved[1].ID)
	if err := f.Quit(f.ctx, "w1"); err != nil {
		t.Fatal(err)
	}
	for _, run := range []Run{a, b} {
		if run, _, _, err := f.Output(f.ctx, run.ID); err != nil || run.State != Cancelled {
			t.Fatal(run, err)
		}
	}
	if run := f.reaches(other.ID, Running); run.Ended != 0 {
		t.Fatalf("%+v", run)
	}
	// What cannot be stored as ended keeps the caller only as long as it wants to wait.
	f.host.enter = func() error { return errors.New("held") }
	short, cancel := context.WithTimeout(f.ctx, 30*time.Millisecond)
	defer cancel()
	if err := f.Quit(short, "w2"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

// Whatever a run is at when the user stops it, it is stopped.
func TestAStopAtAnyMoment(t *testing.T) {
	f := openFixture(t)
	saved := f.save(check("a", "wait"))
	f.loop()
	for i := range 40 {
		run := f.begin("w1", saved[0].ID)
		time.Sleep(time.Duration(i) * 25 * time.Microsecond)
		if err := f.Stop(f.ctx, run.ID); err != nil {
			t.Fatal(err)
		}
		f.reaches(run.ID, Cancelled)
	}
}

func TestTimeIsLimited(t *testing.T) {
	f := openFixture(t)
	f.minute = time.Millisecond
	saved := f.save(Command{Kind: Check, Name: "slow", Script: "wait", Minutes: 1})
	f.loop()
	f.reaches(f.begin("w1", saved[0].ID).ID, TimedOut)
}

func TestThreeAtOnceAndOnePerWorkspace(t *testing.T) {
	f := openFixture(t)
	saved := f.save(check("a", "wait"), check("b", "wait"))
	var runs []Run
	for _, workspace := range []string{"w1", "w2", "w3", "w4", "w5"} {
		runs = append(runs, f.begin(workspace, saved[0].ID), f.begin(workspace, saved[1].ID))
	}
	f.loop()
	for range runs {
		var id string
		f.until("a running one", func() bool {
			under, err := f.Runner.Active(f.ctx, "", "")
			if err != nil {
				t.Fatal(err)
			}
			busy := map[string]int{}
			running := 0
			for _, run := range under {
				if run.State == Running {
					busy[run.Workspace]++
					running++
					id = run.ID
				}
			}
			for workspace, n := range busy {
				if n > 1 {
					t.Fatalf("%d at once in %s", n, workspace)
				}
			}
			return running == min(Parallel, len(busy)) && running > 0 && f.host.process(id) != nil
		})
		f.host.process(id).finish(0)
		f.reaches(id, Passed)
	}
	if f.host.most > Parallel || len(f.host.order) != len(runs) {
		t.Fatalf("%d at once, %d started", f.host.most, len(f.host.order))
	}
}

func TestAWaitingRunIsStoppedOrLosesItsCommand(t *testing.T) {
	f := openFixture(t)
	saved := f.save(check("a", "exit 0"), check("b", "exit 0"))
	a, b := f.begin("w1", saved[0].ID), f.begin("w1", saved[1].ID)
	if err := f.Stop(f.ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	f.reaches(a.ID, Cancelled)
	f.save(saved[0])
	f.loop()
	if b = f.reaches(b.ID, Cancelled); !strings.Contains(b.Reason, "삭제") {
		t.Fatalf("%+v", b)
	}
	if len(f.host.order) != 0 {
		t.Fatal(f.host.order)
	}
}

func TestAWorkspaceThatIsGone(t *testing.T) {
	f := openFixture(t)
	f.host.begin = func(Run) error { return refuse("작업 경로를 열 수 없습니다.") }
	saved := f.save(check("a", "exit 0"))
	f.loop()
	if run := f.reaches(f.begin("w1", saved[0].ID).ID, Failed); run.Reason != "작업 경로를 열 수 없습니다." || run.Started != 0 {
		t.Fatalf("%+v", run)
	}
}

func TestTheGateOfANewWorktree(t *testing.T) {
	f := openFixture(t)
	add := func(workspace string) (Run, bool) {
		var run Run
		var added bool
		if err := f.transact(f.ctx, func(tx *sql.Tx) (err error) {
			run, added, err = f.PrepareTx(f.ctx, tx, "p", workspace)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if added {
			f.Added(f.ctx, run)
		}
		return run, added
	}
	if _, added := add("w1"); added {
		t.Fatal("prepared without a command")
	}
	saved := f.save(prepare("wait"), check("c", "exit 0"))
	if _, closed := f.Gate("w1"); closed {
		t.Fatal("a Worktree from before the command is held")
	}
	run, added := add("w2")
	gate, closed := f.Gate("w2")
	if !added || !closed || gate.Failed || gate.Run.ID != run.ID || gate.Run.Name != "준비" {
		t.Fatalf("%v %v %+v", added, closed, gate)
	}
	f.loop()
	f.until("the process", func() bool { return f.host.process(run.ID) != nil })
	f.host.process(run.ID).finish(1)
	run = f.reaches(run.ID, Failed)
	f.until("the failed gate", func() bool { gate, closed = f.Gate("w2"); return closed && gate.Failed && gate.Since == run.Ended })

	// Again, stopped, and then without it.
	if _, err := f.Runner.Start(f.ctx, "p", "w2", saved[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("a preparation was started as a check:", err)
	}
	again := f.prepared("w2")
	if gate, closed = f.Gate("w2"); !closed || gate.Failed || gate.Run.ID != again.ID {
		t.Fatalf("%v %+v", closed, gate)
	}
	f.until("the process", func() bool { return f.host.process(again.ID) != nil })
	skipped, err := f.Skip(f.ctx, "w2")
	if err != nil || skipped.State != Skipped {
		t.Fatal(skipped, err)
	}
	if _, closed = f.Gate("w2"); closed {
		t.Fatal("held although it was skipped")
	}
	f.reaches(again.ID, Cancelled)
	if _, closed = f.Gate("w2"); closed {
		t.Fatal("held by the end of what was skipped")
	}
	if once, err := f.Skip(f.ctx, "w2"); err != nil || once.ID != skipped.ID {
		t.Fatal(once, err)
	}
	if _, err := f.Skip(f.ctx, "w1"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}

	passes, _ := add("w3")
	f.until("the process", func() bool { return f.host.process(passes.ID) != nil })
	f.host.process(passes.ID).finish(0)
	f.reaches(passes.ID, Passed)
	f.until("the open gate", func() bool { _, closed := f.Gate("w3"); return !closed })

	// Without the command there is nothing to wait for.
	fails, _ := add("w4")
	f.until("the process", func() bool { return f.host.process(fails.ID) != nil })
	f.host.process(fails.ID).finish(1)
	f.reaches(fails.ID, Failed)
	f.save(saved[1])
	if _, closed := f.Gate("w4"); closed {
		t.Fatal("held for a command that is gone")
	}
	var none *Runner
	if _, closed := none.Gate("w4"); closed {
		t.Fatal("held without a runner")
	}
}

func TestTheDaemonEndsAndStartsAgain(t *testing.T) {
	f := openFixture(t)
	saved := f.save(prepare("wait"), check("running", "wait"), check("waiting", "wait"))
	stop := f.loop()
	ready, running := f.prepared("w1"), f.begin("w2", saved[1].ID)
	waiting := f.begin("w2", saved[2].ID)
	f.reaches(ready.ID, Running)
	f.reaches(running.ID, Running)
	f.until("the processes", func() bool { return f.host.process(ready.ID) != nil && f.host.process(running.ID) != nil })
	stop()
	f.reaches(running.ID, Interrupted)

	// The next one, over the same file. Of its predecessor nothing is left in memory.
	next := New(f.db, f.host)
	next.leftover = 50 * time.Millisecond
	if _, err := f.db.Exec("UPDATE command_runs SET state='running' WHERE id=?", running.ID); err != nil {
		t.Fatal(err) // as after a crash
	}
	if err := next.Recover(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.Runner = next
	f.reaches(running.ID, Interrupted)
	f.reaches(waiting.ID, Interrupted)
	if run := f.reaches(ready.ID, Waiting); run.Started != 0 || run.Head != "" {
		t.Fatalf("%+v", run)
	}
	if gate, closed := f.Gate("w1"); !closed || gate.Failed {
		t.Fatalf("%v %+v", closed, gate)
	}
	f.host.mu.Lock()
	delete(f.host.started, ready.ID)
	f.host.mu.Unlock()
	began := time.Now()
	f.loop()
	f.until("the preparation, again", func() bool { return f.host.process(ready.ID) != nil })
	if time.Since(began) < next.leftover {
		t.Fatal("begun again beside what its predecessor left")
	}
	f.host.process(ready.ID).finish(0)
	f.reaches(ready.ID, Passed)
}

// While an update holds the Daemon nothing starts, and an end is stored when
// it lets go.
func TestAnUpdateHoldsTheStore(t *testing.T) {
	f := openFixture(t)
	var mu sync.Mutex
	held, asked := true, 0
	f.host.enter = func() error {
		mu.Lock()
		defer mu.Unlock()
		if asked++; held {
			return errors.New("held")
		}
		return nil
	}
	hold := func(on bool) { mu.Lock(); held, asked = on, 0; mu.Unlock() }
	tries := func(n int) { f.until("tries", func() bool { mu.Lock(); defer mu.Unlock(); return asked >= n }) }
	saved := f.save(check("a", "wait"))
	run := f.begin("w1", saved[0].ID)
	f.loop()
	tries(2)
	if len(f.host.order) != 0 {
		t.Fatal("started although it could not be recorded")
	}
	hold(false)
	f.reaches(run.ID, Running)
	f.until("the process", func() bool { return f.host.process(run.ID) != nil })
	hold(true)
	f.host.process(run.ID).finish(0)
	tries(2)
	f.reaches(run.ID, Running)
	hold(false)
	f.reaches(run.ID, Passed)
}

func TestOldRunsGo(t *testing.T) {
	f := openFixture(t)
	saved := f.save(check("a", "x"), check("b", "x"))
	insert := func(workspace, command, state string) {
		run := f.newRun("p", workspace, Command{ID: command, Kind: Check, Name: "x"})
		run.State = state
		if err := insertRun(f.ctx, f.db, run); err != nil {
			t.Fatal(err)
		}
	}
	insert("w1", saved[0].ID, Failed) // the last one of its command there
	insert("w2", saved[0].ID, Waiting)
	for range keptRuns + 20 {
		insert("w2", saved[1].ID, Passed)
	}
	if err := f.trim(f.ctx, "p"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.db.QueryRow("SELECT count(*) FROM command_runs").Scan(&n); err != nil || n != keptRuns+2 {
		t.Fatal(n, err)
	}
	// Those of a Worktree that was put away go when newer ones come.
	count := func() (n int) {
		if err := f.db.QueryRow("SELECT count(*) FROM command_runs").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if _, err := f.db.Exec("UPDATE command_runs SET state='passed'; DELETE FROM workspaces WHERE id='w1'"); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Prune(f.ctx), f.trim(f.ctx, "p")); err != nil || count() != keptRuns+1 {
		t.Fatal(count(), err)
	}
	if left, err := f.Recent(f.ctx, "w1", 10); err != nil || len(left) != 0 {
		t.Fatal(left, err)
	}
	if _, err := f.db.Exec("DELETE FROM projects"); err != nil {
		t.Fatal(err)
	}
	if err := f.Prune(f.ctx); err != nil || count() != 0 {
		t.Fatal(count(), err)
	}
	if list, err := f.Commands(f.ctx, "p"); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}
