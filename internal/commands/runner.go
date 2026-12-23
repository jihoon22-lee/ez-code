package commands

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"ez-code/internal/logtext"
)

// Runner keeps the commands of the Projects and runs them. It is safe for
// concurrent use.
type Runner struct {
	db   *sql.DB
	host Host
	now  func() time.Time
	wake chan struct{}

	mu     sync.Mutex
	active map[string]*process // by run

	gating sync.Mutex // one reader of the gates at a time
	gates  atomic.Pointer[map[string]Gate]

	again  time.Duration // between two tries at a write
	minute time.Duration
	// What an earlier Daemon left running gets this long to end.
	leftover time.Duration
	left     bool
}

// New returns the runner of the commands in db, which the caller has given the
// tables of Schema.
func New(db *sql.DB, host Host) *Runner {
	r := &Runner{db: db, host: host, now: time.Now, wake: make(chan struct{}, 1), active: map[string]*process{},
		again: 200 * time.Millisecond, minute: time.Minute, leftover: 4 * time.Second}
	r.gates.Store(&map[string]Gate{})
	return r
}

// process is a run that has a process or is about to.
type process struct {
	run   Run
	stop  context.CancelCauseFunc
	ended chan struct{} // closed when nothing of it runs and its end is stored

	mu   sync.Mutex
	tail *logtext.Tail
}

func (p *process) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.tail.Write(b)
}

func (p *process) text() (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.tail.Text(keptOutput)
}

func (r *Runner) live(id string) *process {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active[id]
}

// Why a run is stopped.
var (
	errStopped = errors.New("the user stopped it")
	errTime    = errors.New("its time is up")
)

// Wake has Loop look for runs to start.
func (r *Runner) Wake() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Loop starts the runs that wait and returns when ctx is done and all of them
// have ended.
func (r *Runner) Loop(ctx context.Context) {
	var running sync.WaitGroup
	defer running.Wait()
	if r.left {
		pause(ctx, r.leftover)
	}
	for ctx.Err() == nil {
		var retry <-chan time.Time
		if err := r.start(ctx, &running); err != nil {
			retry = time.After(retryLongest)
		}
		select {
		case <-ctx.Done():
		case <-r.wake:
		case <-retry:
		}
	}
}

func (r *Runner) start(ctx context.Context, running *sync.WaitGroup) error {
	waiting, err := listRuns(ctx, r.db, "WHERE state='waiting' ORDER BY rowid")
	if err != nil {
		return err
	}
	for _, run := range waiting {
		own, stop := context.WithCancelCause(ctx)
		p := &process{run: run, stop: stop, ended: make(chan struct{}), tail: logtext.NewTail(4 * keptOutput)}
		if !r.take(p) {
			stop(nil)
			continue
		}
		running.Go(func() {
			defer func() {
				stop(nil)
				r.mu.Lock()
				delete(r.active, run.ID)
				r.mu.Unlock()
				close(p.ended)
				r.Wake()
			}()
			if ended, ok := r.perform(own, p); ok {
				r.end(ctx, ended, p)
			} else {
				// It waits on, and is not to be tried again and again at once.
				pause(own, r.again)
			}
		})
	}
	return nil
}

// take gives a run its place among those that run at one time. Two in one
// Workspace would work on the same files.
func (r *Runner) take(p *process) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.active) >= Parallel {
		return false
	}
	for _, other := range r.active {
		if other.run.Workspace == p.run.Workspace {
			return false
		}
	}
	r.active[p.run.ID] = p
	return true
}

// perform runs a command and returns the run as it ended. ok is false when it
// could not be recorded as running: it did not start then.
func (r *Runner) perform(ctx context.Context, p *process) (run Run, ok bool) {
	run = p.run
	fail := func(err error) (Run, bool) {
		run.State, run.Reason = Failed, "명령을 시작하지 못했습니다."
		refusal := new(Refusal)
		switch {
		case ctx.Err() != nil:
			run.State, run.Reason = stopped(ctx), ""
		case errors.As(err, &refusal):
			run.Reason = refusal.Text
		default:
			log.Printf("could not start the command %s in %s: %v", run.Command, run.Workspace, err)
		}
		return run, true
	}
	command, err := r.command(ctx, run.Project, run.Command)
	switch {
	case errors.Is(err, ErrNotFound):
		run.State, run.Reason = Cancelled, "그사이 명령이 삭제되어 실행하지 않았습니다."
		return run, true
	case ctx.Err() != nil:
		return fail(err) // The user has stopped it before it began.
	case err != nil:
		return run, false
	}
	if run.Head, run.Tree, err = r.host.Begin(ctx, run); err != nil {
		return fail(err)
	}
	started := run
	started.State, started.Started = Running, r.now().UnixMilli()
	if n, err := r.write(ctx, "UPDATE command_runs SET state=?,started=?,head=?,tree=? WHERE id=? AND state='waiting'",
		started.State, started.Started, started.Head, started.Tree, started.ID); err != nil || n == 0 {
		if ctx.Err() != nil {
			return fail(err)
		}
		return run, false // the store takes nothing now, or the user has cancelled it
	}
	run = started
	r.told(ctx, run)
	work, err := r.host.Start(ctx, run, command.Script)
	if err != nil {
		return fail(err)
	}
	limited, done := context.WithTimeoutCause(ctx, time.Duration(command.Minutes)*r.minute, errTime)
	defer done()
	halt := context.AfterFunc(limited, work.Stop)
	defer halt()
	_, _ = io.Copy(p, work)
	exit, err := work.Wait()
	switch {
	case limited.Err() != nil:
		run.State = stopped(limited)
	case exit == 0:
		run.State = Passed
	default:
		run.State, run.Exit = Failed, exit
	}
	if err != nil {
		run.Reason = "명령이 시작한 프로세스를 모두 끝냈는지 확인하지 못했습니다."
	}
	return run, true
}

// stopped is the state of a run whose context ended.
func stopped(ctx context.Context) string {
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errStopped):
		return Cancelled
	case errors.Is(cause, errTime):
		return TimedOut
	}
	return Interrupted
}

const retryLongest = 5 * time.Second

// end stores how a run ended. Until that is stored the run counts as running.
// life is over when the Daemon stops: what cannot be stored then, the next one
// finds unfinished (Recover).
func (r *Runner) end(life context.Context, run Run, p *process) {
	if run.State == Interrupted && run.Kind == Prepare {
		return // The next Daemon starts it again.
	}
	run.Ended = r.now().UnixMilli()
	output, cut := p.text()
	if run.State == Passed {
		short, shortened := logtext.Last(output, keptPassedOutput)
		output, cut = short, cut || shortened
	}
	ctx := context.WithoutCancel(life)
	for wait := r.again; ; wait = min(2*wait, retryLongest) {
		_, err := r.write(ctx, "UPDATE command_runs SET state=?,exit=?,reason=?,ended=?,cut=?,output=? WHERE id=?",
			run.State, run.Exit, run.Reason, run.Ended, cut, output, run.ID)
		if err == nil {
			break
		}
		if life.Err() != nil {
			return
		}
		pause(life, wait)
	}
	if err := r.trim(ctx, run.Project); err != nil {
		log.Printf("could not remove old command runs: %v", err)
	}
	r.told(ctx, run)
}

func pause(ctx context.Context, wait time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(wait):
	}
}

// write is a change that no request asks for.
func (r *Runner) write(ctx context.Context, query string, args ...any) (int64, error) {
	release, err := r.host.Enter(ctx)
	if err != nil {
		return 0, err
	}
	defer release()
	result, err := r.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// told passes on that a run has changed.
func (r *Runner) told(ctx context.Context, run Run) {
	if run.Kind == Prepare {
		// Also when it is being stopped, or its request has gone.
		if err := r.gateAgain(context.WithoutCancel(ctx)); err != nil {
			log.Printf("could not read which Worktrees are ready: %v", err)
		}
	}
	r.host.Changed(run)
}

// Recover looks at what an earlier Daemon left unfinished. A preparation is
// begun again: a session waits for it. A check is not: its result was wanted
// then, and for the files of then.
func (r *Runner) Recover(ctx context.Context) error {
	result, err := r.db.ExecContext(ctx, "UPDATE command_runs SET state='waiting',started=0,head='',tree='' WHERE state='running' AND kind='prepare'")
	if err != nil {
		return err
	}
	// Its processes end when their Daemon does, which takes a moment. Two of
	// them would work on the same files.
	n, _ := result.RowsAffected()
	r.left = n > 0
	if _, err := r.db.ExecContext(ctx, "UPDATE command_runs SET state='interrupted',ended=? WHERE state IN ('waiting','running') AND kind='check'", r.now().UnixMilli()); err != nil {
		return err
	}
	return r.gateAgain(ctx)
}

// Start has a check run in a Workspace. One that waits or runs there already
// is that run.
func (r *Runner) Start(ctx context.Context, project, workspace, command string) (Run, error) {
	return r.begin(ctx, project, workspace, func(c Command) bool { return c.Kind == Check && c.ID == command })
}

// Again prepares a Workspace once more, with the command the Project has for
// that now.
func (r *Runner) Again(ctx context.Context, project, workspace string) (Run, error) {
	return r.begin(ctx, project, workspace, func(c Command) bool { return c.Kind == Prepare })
}

func (r *Runner) begin(ctx context.Context, project, workspace string, wanted func(Command) bool) (Run, error) {
	var run Run
	added := false
	err := r.transact(ctx, func(tx *sql.Tx) error {
		list, err := listCommands(ctx, tx, project)
		if err != nil {
			return err
		}
		for _, c := range list {
			if wanted(c) {
				under, err := listRuns(ctx, tx, "WHERE workspace=? AND command=? AND state IN ('waiting','running')", workspace, c.ID)
				if err != nil {
					return err
				}
				if len(under) > 0 {
					run = under[0]
					return nil
				}
				run, added = r.newRun(project, workspace, c), true
				return insertRun(ctx, tx, run)
			}
		}
		return ErrNotFound
	})
	if err != nil {
		return Run{}, err
	}
	if added {
		r.Added(ctx, run)
	}
	return run, nil
}

func (r *Runner) newRun(project, workspace string, c Command) Run {
	return Run{ID: newID("run"), Project: project, Workspace: workspace, Command: c.ID, Kind: c.Kind, Name: c.Name,
		State: Waiting, Created: r.now().UnixMilli()}
}

// PrepareTx adds the run that prepares a new Worktree, if its Project has a
// command for that, to the transaction that records the Worktree. So no moment
// is left in which it counts as ready. The caller hands the run to Added after
// the commit.
func (r *Runner) PrepareTx(ctx context.Context, tx *sql.Tx, project, workspace string) (run Run, added bool, err error) {
	list, err := listCommands(ctx, tx, project)
	if err != nil {
		return Run{}, false, err
	}
	for _, c := range list {
		if c.Kind == Prepare {
			run = r.newRun(project, workspace, c)
			return run, true, insertRun(ctx, tx, run)
		}
	}
	return Run{}, false, nil
}

// Added takes up a run that is in the store.
func (r *Runner) Added(ctx context.Context, run Run) {
	r.told(ctx, run)
	r.Wake()
}

// Stop ends a run that waits or runs. One that has ended stays as it is.
func (r *Runner) Stop(ctx context.Context, id string) error {
	run, _, _, err := r.Output(ctx, id)
	if err != nil || !run.Active() {
		return err
	}
	if p := r.live(id); p != nil {
		p.stop(errStopped)
		return nil
	}
	run.State, run.Ended = Cancelled, r.now().UnixMilli()
	result, err := r.db.ExecContext(ctx, "UPDATE command_runs SET state=?,ended=? WHERE id=? AND state='waiting'", run.State, run.Ended, id)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 1 {
		r.told(ctx, run)
	} else if p := r.live(id); p != nil {
		p.stop(errStopped) // It has begun in between.
	}
	return nil
}

// Quit ends what waits or runs in a Workspace and returns when nothing does.
func (r *Runner) Quit(ctx context.Context, workspace string) error {
	for {
		under, err := r.Active(ctx, "", workspace)
		if err != nil || len(under) == 0 {
			return err
		}
		for _, run := range under {
			p := r.live(run.ID)
			if err := r.Stop(ctx, run.ID); err != nil {
				return err
			}
			if p != nil {
				select {
				case <-p.ended:
				case <-ctx.Done():
				}
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		pause(ctx, time.Millisecond) // One may have begun in between.
	}
}

// Skip lets the sessions of a Worktree work without its preparation. What the
// last try did stays in the list.
func (r *Runner) Skip(ctx context.Context, workspace string) (Run, error) {
	var last, run Run
	err := r.transact(ctx, func(tx *sql.Tx) error {
		runs, err := listRuns(ctx, tx, "WHERE workspace=? AND kind='prepare' ORDER BY rowid DESC LIMIT 1", workspace)
		if err != nil {
			return err
		}
		if len(runs) == 0 {
			return ErrNotFound
		}
		if last = runs[0]; last.State == Passed || last.State == Skipped {
			run = last
			return nil
		}
		at := r.now().UnixMilli()
		run = Run{ID: newID("run"), Project: last.Project, Workspace: workspace, Command: last.Command, Kind: Prepare, Name: last.Name,
			State: Skipped, Created: at, Ended: at}
		return insertRun(ctx, tx, run)
	})
	if err != nil || run.ID == last.ID {
		return run, err
	}
	r.told(ctx, run)
	if last.Active() {
		err = r.Stop(ctx, last.ID)
	}
	return run, err
}

// Gate says why the prompts for a Workspace wait, if they do. It takes no lock.
func (r *Runner) Gate(workspace string) (Gate, bool) {
	if r == nil {
		return Gate{}, false
	}
	gate, closed := (*r.gates.Load())[workspace]
	return gate, closed
}

// gateAgain reads which Workspaces wait for their preparation: those whose
// last one has neither passed nor been skipped. One made without a preparation
// has none and is never held.
func (r *Runner) gateAgain(ctx context.Context) error {
	r.gating.Lock()
	defer r.gating.Unlock()
	last, err := listRuns(ctx, r.db, `WHERE rowid IN (SELECT max(rowid) FROM command_runs WHERE kind='prepare' GROUP BY workspace)
		AND state NOT IN ('passed','skipped') AND project IN (SELECT project FROM project_commands WHERE kind='prepare')`)
	if err != nil {
		return err
	}
	gates := make(map[string]Gate, len(last))
	for _, run := range last {
		gate := Gate{Run: run, Failed: !run.Active(), Since: run.Created}
		if gate.Failed {
			gate.Since = run.Ended
		}
		gates[run.Workspace] = gate
	}
	r.gates.Store(&gates)
	return nil
}
