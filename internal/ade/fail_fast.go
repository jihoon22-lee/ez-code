package ade

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Exit codes of a process that ends itself on purpose. They differ from Go's
// own 2 for an unrecovered panic and from log.Fatal's 1, so a supervisor and
// a person reading the exit status can tell the three apart.
const (
	exitHandlerPanic   = 3
	exitStateLockStall = 4
)

var (
	// failFastExit ends the process; tests replace it to observe the call.
	failFastExit = os.Exit
	// crashStderr receives a copy of every crash record, as daemon.log and
	// gateway.log are the role's stderr.
	crashStderr io.Writer = os.Stderr
	// stateLockStallLimit is how long State.mu may stay unobtainable before
	// the Daemon is presumed stuck. Nothing holds it across Native, Git or
	// SQLite calls, so legitimate holds are far shorter.
	stateLockStallLimit = 30 * time.Second
	stateLockProbeEvery = time.Second
	// The few SQLite statements that run under State.mu give up after this,
	// connection wait included, so the lock is never held for the registry's
	// sake for longer.
	stateLockSQLTimeout = 2 * time.Second
)

// boundedReader reads the registry under a deadline.
type boundedReader struct {
	db  *sql.DB
	ctx context.Context
}

func (r boundedReader) Query(query string, args ...any) (*sql.Rows, error) {
	return r.db.QueryContext(r.ctx, query, args...)
}

// crashRole is set by main for a real Daemon or Gateway process. Tests leave
// it empty, so they never redirect this process's fatal output.
var crashRole string

// crashRecord is this process's open <role>-crash.log, or nil when there is
// none; fatal records then go to stderr only.
var crashRecord struct {
	sync.Mutex
	file *os.File
}

// RecordCrashes makes the named role keep a crash record in the instance
// root once it has claimed its place (lock or listener). Call it before
// Daemon or Gateway.
func RecordCrashes(role string) { crashRole = role }

// startCrashRecord opens the crash record and asks the runtime to copy fatal
// errors into it. It runs only after the role owns the instance (the Daemon
// after daemon.lock, the Gateway after its listener), so a refused second
// start never rotates the running process's record.
//
// It reports whether the last run left a record, now <role>-crash.log.1.
func startCrashRecord() (crashed bool) {
	if crashRole == "" {
		return false
	}
	file, crashed, err := openCrashRecord(Root(), crashRole)
	if err != nil {
		log.Printf("crash record unavailable, fatal errors go to this log only: %v", err)
		return false
	}
	// daemon.log is rotated at the next start, so a crash loop can lose the
	// stack; this file keeps it outside that rotation.
	if err := debug.SetCrashOutput(file, debug.CrashOptions{}); err != nil {
		log.Printf("crash record unavailable for runtime errors: %v", err)
	}
	crashRecord.Lock()
	crashRecord.file = file
	crashRecord.Unlock()
	return crashed
}

// openCrashRecord starts a fresh <role>-crash.log in root. A non-empty record
// from the last run becomes <role>-crash.log.1, replacing an older one, so
// one earlier crash survives a restart loop that crashes again at once.
func openCrashRecord(root, role string) (file *os.File, rotated bool, err error) {
	name := filepath.Join(root, role+"-crash.log")
	info, err := os.Lstat(name)
	switch {
	case err == nil && info.Mode().IsRegular():
		if info.Size() > 0 {
			if err := os.Rename(name, name+".1"); err != nil {
				return nil, false, err
			}
			rotated = true
		}
	case err == nil:
		// Anything but a plain file (a planted link) is removed rather than
		// followed, so the record never lands outside the instance root.
		if err := os.Remove(name); err != nil {
			return nil, false, err
		}
	case !errors.Is(err, fs.ErrNotExist):
		return nil, false, err
	}
	file, err = os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_APPEND|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		return nil, false, err
	}
	return file, rotated, nil
}

// recordFatal writes a crash record, with every goroutine's stack, to the
// crash file and stderr.
func recordFatal(reason string) {
	text := fmt.Sprintf("%s pid %d: %s\n\n%s\n", time.Now().Format(time.RFC3339Nano), os.Getpid(), reason, allGoroutines())
	crashRecord.Lock()
	defer crashRecord.Unlock()
	if crashRecord.file != nil {
		_, _ = crashRecord.file.WriteString(text)
		_ = crashRecord.file.Sync()
	}
	_, _ = io.WriteString(crashStderr, text)
}

func allGoroutines() []byte {
	buffer := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buffer, true)
		if n < len(buffer) || len(buffer) >= 64<<20 {
			return buffer[:n]
		}
		buffer = make([]byte, 2*len(buffer))
	}
}

// failFast ends the process when a handler panics. net/http would recover
// the panic and keep serving, but a recovered panic may have left a lock
// held (an inline Lock/Unlock pair) or state half-written, while GET /ipc,
// which takes no lock, still tells the launcher all is well. Ending is the
// state the supervisor and the next start can deal with.
//
// It does not wrap the ResponseWriter, so Flusher, Hijacker and
// NewResponseController reach the server's own writer.
func failFast(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only the method and path: the query string, headers and body
		// may hold tokens.
		defer endOnPanic("request: " + r.Method + " " + r.URL.Path)
		next.ServeHTTP(w, r)
	})
}

// endOnPanic is deferred by the function that answers a request, which what
// names for the crash record.
func endOnPanic(what string) {
	v := recover()
	if v == nil {
		return
	}
	// net/http's deliberate abort (ReverseProxy raises it when a
	// client goes away) is not a fault.
	if v == http.ErrAbortHandler {
		panic(v)
	}
	recordFatal(fmt.Sprintf("handler panic: %v\n%s\n\npanicking goroutine:\n%s", v, what, debug.Stack()))
	failFastExit(exitHandlerPanic)
}

// daemonHandler is the Daemon's request chain. failFast sits outside release
// admission so a panic anywhere is caught, and admission keeps seeing the
// mux itself, which it inspects to let terminal keystrokes skip the
// watermark write.
func daemonHandler(admission *releaseAdmission, mux *http.ServeMux) http.Handler {
	return failFast(admission.wrap(mux))
}

// watchLock ends the process when mu cannot be taken for longer than
// stateLockStallLimit: the Daemon then answers nothing that needs its state,
// and only a restart frees it.
//
// The probe waits for the lock as a request would, and holds it for an
// instant. TryLock would not do: it also fails while the lock is merely being
// handed from one waiting request to the next, so a busy Daemon would look
// stuck. One probe waits at a time, and the stall is timed from when it began
// to wait.
//
// It returns when ctx ends, so shutdown, which may hold the lock while it
// tears down, never trips it.
// watchNow is the watchdog's clock, a variable so a test can let time pass
// the way a paused process sees it: all at once.
var watchNow = time.Now

func watchLock(ctx context.Context, mu *sync.Mutex, name string) {
	limit, every := stateLockStallLimit, stateLockProbeEvery
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	var waiting chan struct{}
	var since, looked time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		now := watchNow()
		// A long gap between looks means this process was paused (SIGSTOP, a
		// suspended machine). The time spent paused is no proof of a stall,
		// so the probe's wait is timed again from here.
		if !looked.IsZero() && now.Sub(looked) > 3*every && waiting != nil {
			since = now
		}
		looked = now
		if waiting != nil {
			select {
			case <-waiting:
				waiting = nil
			default:
			}
		}
		if waiting == nil {
			waiting, since = make(chan struct{}), now
			go func(got chan<- struct{}) {
				mu.Lock()
				//lint:ignore SA2001 taking the lock is the liveness check; nothing runs under it
				mu.Unlock() // taking it was the check
				close(got)
			}(waiting)
			continue
		}
		waited := now.Sub(since)
		if waited <= limit || ctx.Err() != nil {
			continue
		}
		recordFatal(fmt.Sprintf("%s held for %d s", name, int(waited.Seconds())))
		failFastExit(exitStateLockStall)
		return
	}
}

// ipcHealth answers only once it has taken and released the state lock, so
// a supervisor can tell a live Daemon from one whose state is locked, which
// GET /ipc cannot.
func (s *State) ipcHealth(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	//lint:ignore SA2001 taking the lock is the health check; nothing runs under it
	s.mu.Unlock() // taking it was the check
	writeJSON(w, obj{"ok": true, "pid": os.Getpid()})
}

// How long one step of the Daemon's own work may take before its loop
// counts as stopped (see workWatch). Each is far above what the step takes
// when it is merely slow: every Native call in it gives up after 20 s, a
// registry statement after 5 s, and a Provider that stops answering is
// ended within minutes. A refresh's limit holds for each workspace it reads
// (see workStep.moved), not for all of them together. They are variables so
// tests can shorten them.
var (
	providerEventLimit   = 5 * time.Minute
	providerRefreshLimit = 10 * time.Minute
	queueStepLimit       = 10 * time.Minute
	workWatchEvery       = time.Second
	// workWatchLate is how long the watch may go without looking before the
	// answer counts it as stopped too.
	workWatchLate = 30 * time.Second
)

// A workWatch follows the steps of the Daemon's own work in progress: a
// refresh of a Provider's state, the handling of one of its events, a pass
// over the prompt queue or the dispatch of one of its rows. A loop waiting
// for work has no step in progress, however long it waits. A step in
// progress past its limit is one its loop will not finish: the Daemon still
// answers, but that work has stopped, and only a restart frees it, as with
// the state lock (watchLock). The Daemon does not end itself for it; GET
// /ipc/liveness says so, and the supervisor decides.
type workWatch struct {
	mu   sync.Mutex
	open map[*workStep]struct{}
	// paused is the time, in all, the process was seen paused (SIGSTOP, a
	// debugger): it does not count toward the age of a step.
	paused atomic.Int64
	// What the watch saw when it last looked, and when that was.
	stalled atomic.Pointer[[]stalledWork]
	looked  atomic.Pointer[time.Time]
}

type workStep struct {
	watch  *workWatch
	name   string
	limit  time.Duration
	began  time.Time
	paused int64 // watch.paused when the step began
	told   bool  // the stall was noted; under watch.mu
}

// stalledWork is one kind of work whose oldest step in progress is past its
// limit, and for how long that step has been in progress.
type stalledWork struct {
	Work    string `json:"work"`
	Seconds int64  `json:"seconds"`
}

func newWorkWatch() *workWatch {
	return &workWatch{open: map[*workStep]struct{}{}}
}

// begin notes a step of the named work in progress until done.
func (w *workWatch) begin(name string, limit time.Duration) *workStep {
	if w == nil {
		return nil
	}
	step := &workStep{watch: w, name: name, limit: limit, began: watchNow(), paused: w.paused.Load()}
	w.mu.Lock()
	w.open[step] = struct{}{}
	w.mu.Unlock()
	return step
}

// moved starts the step's time over: the work moved on, and what is left of
// it has the whole limit again. A step made of parts that each end on their
// own (a reconcile reads one workspace after another) moves on after each,
// so that however many parts there are, only one that does not end is a
// stall.
func (step *workStep) moved() {
	if step == nil {
		return
	}
	w := step.watch
	w.mu.Lock()
	step.began, step.paused, step.told = watchNow(), w.paused.Load(), false
	w.mu.Unlock()
}

// done ends the step; ending it again does nothing.
func (step *workStep) done() {
	if step == nil {
		return
	}
	step.watch.mu.Lock()
	delete(step.watch.open, step)
	step.watch.mu.Unlock()
}

// look finds the kinds of work with a step past its limit, and the steps
// seen past it for the first time.
func (w *workWatch) look(now time.Time) (stalled []stalledWork, fresh []*workStep) {
	paused := w.paused.Load()
	oldest := map[string]time.Duration{}
	w.mu.Lock()
	for step := range w.open {
		age := now.Sub(step.began) - time.Duration(paused-step.paused)
		if age <= step.limit {
			continue
		}
		oldest[step.name] = max(oldest[step.name], age)
		if !step.told {
			step.told = true
			fresh = append(fresh, step)
		}
	}
	w.mu.Unlock()
	stalled = []stalledWork{}
	for name, age := range oldest {
		stalled = append(stalled, stalledWork{Work: name, Seconds: int64(age / time.Second)})
	}
	slices.SortFunc(stalled, func(a, b stalledWork) int { return cmp.Compare(a.Work, b.Work) })
	return stalled, fresh
}

// watchWork looks at the steps in progress every workWatchEvery and keeps
// what it finds for GET /ipc/liveness. A step seen past its limit for the
// first time is noted, and every goroutine's stack goes to the role's log,
// which shows where the step stopped. It returns when ctx ends.
func (s *State) watchWork(ctx context.Context) {
	w := s.work
	every := workWatchEvery
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	looked := watchNow()
	began := looked
	w.looked.Store(&began)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		now := watchNow()
		// A long gap between looks means this process was paused. That time
		// says nothing about the work, as for the state lock.
		if gap := now.Sub(looked); gap > 3*every {
			w.paused.Add(int64(gap - every))
		}
		looked = now
		stalled, fresh := w.look(now)
		w.stalled.Store(&stalled)
		w.looked.Store(&now)
		for _, step := range fresh {
			s.note("error", "daemon.stalled", diagEvent{Message: "Daemon의 작업 하나가 멈췄습니다: " + step.name + ". Daemon을 다시 시작해야 풀립니다."})
			_, _ = fmt.Fprintf(crashStderr, "%s pid %d: work stalled: %s in one step for more than %s\n\n%s\n", now.Format(time.RFC3339Nano), os.Getpid(), step.name, step.limit, allGoroutines())
		}
	}
}

// ipcLiveness tells whether the Daemon's own work goes on: the kinds of work
// with a step in progress past its limit when the watch last looked, and
// how long that step has run. It takes no lock that stopped work could
// hold, so the Daemon whose work stopped answers it too; and a watch that
// has stopped looking is stopped work itself. An empty list is the answer
// of a Daemon whose loops finish their steps or wait for work.
func (s *State) ipcLiveness(w http.ResponseWriter, r *http.Request) {
	stalled := []stalledWork{}
	if seen := s.work.stalled.Load(); seen != nil {
		stalled = *seen
	}
	if looked := s.work.looked.Load(); looked != nil {
		if late := watchNow().Sub(*looked); late > workWatchLate {
			stalled = append(slices.Clone(stalled), stalledWork{Work: "work watch", Seconds: int64(late / time.Second)})
		}
	}
	writeJSON(w, obj{"pid": os.Getpid(), "stalled": stalled})
}
