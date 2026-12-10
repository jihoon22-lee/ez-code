package ade

import (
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
	"sync"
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
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			// net/http's deliberate abort (ReverseProxy raises it when a
			// client goes away) is not a fault.
			if v == http.ErrAbortHandler {
				panic(v)
			}
			// Only the method and path: the query string, headers and body
			// may hold tokens.
			recordFatal(fmt.Sprintf("handler panic: %v\nrequest: %s %s\n\npanicking goroutine:\n%s", v, r.Method, r.URL.Path, debug.Stack()))
			failFastExit(exitHandlerPanic)
		}()
		next.ServeHTTP(w, r)
	})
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
	s.mu.Unlock() // taking it was the check
	writeJSON(w, obj{"ok": true, "pid": os.Getpid()})
}
