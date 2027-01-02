package ade

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	terminalReplayCapacity = 256 << 10
	terminalReadChunk      = 64 << 10
	terminalWorkspaceLimit = 4
	terminalActiveLimit    = 16
	terminalEndedLimit     = 16
)

// terminalInputPatience bounds how long one input message may wait for the
// shell to read it. A PTY write gives up after its own short deadline; a busy
// shell often reads again soon after, so the write is retried until this.
var terminalInputPatience = 10 * time.Second

var (
	errTerminalLimit  = errors.New("too many active terminals")
	errTerminalClosed = errors.New("terminal is not running")
	// The shell took none of the rest of an input within terminalInputPatience.
	errTerminalInputStalled = errors.New("terminal is not reading its input")
	errTerminalCleanup      = errors.New("terminal cleanup is unconfirmed")
	// The Daemon cannot learn what a failed terminal left behind, so it can never
	// be dismissed while this Daemon runs.
	errTerminalUnconfirmable = errors.New("terminal cleanup cannot be confirmed")
)

type terminalView struct {
	ID        string `json:"id"`
	Epoch     string `json:"epoch"`
	Project   string `json:"project"`
	Workspace string `json:"workspace"`
	Session   string `json:"session,omitempty"`
	// Cwd is the workspace-relative directory the shell started in; "" is the
	// workspace root. Always present so a client can tell an older Daemon.
	Cwd      string `json:"cwd"`
	Status   string `json:"status"`
	Started  int64  `json:"started"`
	Ended    int64  `json:"ended,omitempty"`
	ExitCode *int   `json:"exitCode,omitempty"`
	Detached bool   `json:"detached,omitempty"`
}

type terminalSession struct {
	mu        sync.Mutex
	operation sync.Mutex
	// inputs keeps each input message whole and in arrival order while its
	// write is retried, so a later message never lands inside an earlier one.
	inputs  sync.Mutex
	view    terminalView
	process terminalProcess
	history *terminalHistory
	wake    chan struct{}
	done    chan struct{}
	dismiss bool // remove the entry once the process is reaped
}

type terminalFactory func(workspace Workspace, cwd string, cols, rows uint16) (terminalProcess, error)

type terminalRegistry struct {
	mu           sync.Mutex
	epoch        string
	spawn        terminalFactory
	detachedRoot string
	entries      map[string]*terminalSession
	starting     int
	startingByWS map[string]int
	shutdown     bool
	// ring is the size of each terminal's replay ring, and segments keeps
	// what the rings let go within one budget for all of them.
	ring     int
	segments *terminalSegments
}

func newTerminalRegistry(epoch string, spawn terminalFactory) *terminalRegistry {
	return &terminalRegistry{epoch: epoch, spawn: spawn, entries: map[string]*terminalSession{}, startingByWS: map[string]int{},
		ring: terminalReplayCapacity, segments: newTerminalSegments(terminalSegmentSize, terminalSegmentsEach, terminalSegmentBudget)}
}

func (r *terminalRegistry) enableDetached(root string) {
	r.mu.Lock()
	r.detachedRoot = root
	r.mu.Unlock()
}

func (r *terminalRegistry) start(project string, workspace Workspace, session, cwd string, cols, rows uint16) (terminalView, error) {
	r.mu.Lock()
	if r.shutdown {
		r.mu.Unlock()
		return terminalView{}, errTerminalClosed
	}

	active, scoped := r.starting, r.startingByWS[workspace.ID]
	for _, terminal := range r.entries {
		view := terminal.snapshot()
		if isTerminalActive(view) {
			active++
			if view.Workspace == workspace.ID {
				scoped++
			}
		}
	}
	if active >= terminalActiveLimit || scoped >= terminalWorkspaceLimit {
		r.mu.Unlock()
		return terminalView{}, errTerminalLimit
	}
	r.starting++
	r.startingByWS[workspace.ID]++
	detachedRoot := r.detachedRoot
	r.mu.Unlock()

	id := token()[:16]
	var process terminalProcess
	var err error
	detached := false
	if detachedRoot != "" && os.Getenv("EZ_CODE_DETACHED_PTY") != "0" {
		process, err = startDetachedWorkspacePTY(detachedRoot, id, project, workspace, session, cwd, cols, rows)
		if err == nil {
			detached = true
		} else if !errors.Is(err, errTerminalCwd) && !errors.Is(err, errTerminalCwdMissing) && strings.Contains(err.Error(), "too long") {
			// Fall back to inline terminal-helper only when the Unix socket path
			// exceeds Linux's 108-byte sun_path limit.
			process, err = r.spawn(workspace, cwd, cols, rows)
		}
	} else {
		process, err = r.spawn(workspace, cwd, cols, rows)
	}

	r.mu.Lock()
	r.starting--
	r.startingByWS[workspace.ID]--
	if r.startingByWS[workspace.ID] <= 0 {
		delete(r.startingByWS, workspace.ID)
	}
	if err != nil {
		r.mu.Unlock()
		return terminalView{}, err
	}
	if r.shutdown {
		r.mu.Unlock()
		_ = process.Close()
		return terminalView{}, errTerminalClosed
	}
	view := terminalView{ID: id, Epoch: r.epoch, Project: project, Workspace: workspace.ID,
		Session: session, Cwd: cwd, Status: "running", Started: time.Now().UnixMilli(), Detached: detached}
	terminal := &terminalSession{view: view, process: process, history: r.segments.history(r.ring),
		wake: make(chan struct{}), done: make(chan struct{})}
	r.entries[id] = terminal
	go terminal.run(r.finish)
	r.mu.Unlock()
	return view, nil
}

func (r *terminalRegistry) lookup(workspace, id string) *terminalSession {
	r.mu.Lock()
	defer r.mu.Unlock()
	terminal := r.entries[id]
	if terminal == nil || terminal.view.Workspace != workspace {
		return nil
	}
	return terminal
}

func isTerminalActive(view terminalView) bool {
	// A failed cleanup has no confirmed exit time. Keep it in the active set.
	return view.Ended == 0
}

func (r *terminalRegistry) list(workspace string) []terminalView {
	r.mu.Lock()
	defer r.mu.Unlock()
	items := []terminalView{}
	for _, terminal := range r.entries {
		view := terminal.snapshot()
		if workspace == "" || view.Workspace == workspace {
			items = append(items, view)
		}
	}
	slices.SortFunc(items, func(a, b terminalView) int {
		if match := cmp.Compare(b.Started, a.Started); match != 0 {
			return match
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return items
}

func (r *terminalRegistry) active(workspaces ...string) []terminalView {
	items := r.list("")
	return slices.DeleteFunc(items, func(view terminalView) bool {
		return !isTerminalActive(view) || len(workspaces) > 0 && !slices.Contains(workspaces, view.Workspace)
	})
}

func (r *terminalRegistry) trim() {
	r.mu.Lock()
	defer r.mu.Unlock()
	ended := []terminalView{}
	for _, terminal := range r.entries {
		view := terminal.snapshot()
		if !isTerminalActive(view) {
			ended = append(ended, view)
		}
	}
	if len(ended) <= terminalEndedLimit {
		return
	}
	slices.SortFunc(ended, func(a, b terminalView) int {
		if match := cmp.Compare(b.Ended, a.Ended); match != 0 {
			return match
		}
		return cmp.Compare(a.ID, b.ID)
	})
	for _, view := range ended[terminalEndedLimit:] {
		r.entries[view.ID].history.release()
		delete(r.entries, view.ID)
	}
}

// finish runs after a terminal process settled. A terminal the user asked to
// close leaves the registry; one that ended on its own stays for replay.
func (r *terminalRegistry) finish(terminal *terminalSession, dismiss bool) {
	if dismiss {
		r.forget(terminal)
	}
	r.trim()
}

func (r *terminalRegistry) forget(terminal *terminalSession) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, entry := range r.entries {
		if entry == terminal {
			entry.history.release()
			delete(r.entries, id)
		}
	}
}

// forgetWorkspace removes the ended terminals of workspaces that left the
// registry. Their output was kept for replay, which only a route of the
// workspace serves, so nothing could read it any more. An active terminal is
// kept: removing a workspace waits until it has none, and the Daemon must not
// lose track of a process it may still have to stop.
func (r *terminalRegistry) forgetWorkspace(workspaces ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, terminal := range r.entries {
		view := terminal.snapshot()
		if !isTerminalActive(view) && slices.Contains(workspaces, view.Workspace) {
			terminal.history.release()
			delete(r.entries, id)
		}
	}
}

// dismiss closes a terminal and removes it from the registry. A running
// terminal is stopped first and removed once its process is reaped. An ended
// terminal is removed immediately. A failed terminal is removed only once the
// processes it left behind are confirmed gone; otherwise it stays listed and
// counted as active so project removal and updates keep waiting for it.
func (r *terminalRegistry) dismiss(terminal *terminalSession) error {
	err := terminal.stop(true)
	if errors.Is(err, errTerminalCleanup) {
		_ = terminal.process.Close()
		if cleanup := terminal.process.Cleanup(); cleanup != nil {
			if errors.Is(cleanup, errTerminalUnconfirmable) {
				return cleanup
			}
			return fmt.Errorf("%w: %s", errTerminalCleanup, strings.TrimPrefix(cleanup.Error(), errTerminalCleanup.Error()+": "))
		}
		err = nil
	} else if err == nil && terminal.snapshot().Status != "exited" {
		return nil
	}
	if err == nil {
		r.forget(terminal)
	}
	return err
}

// end closes the terminals of a Workspace that is about to go and returns once
// their processes are gone, or can not be said to be. Callers see to it that no
// other is opened there.
func (r *terminalRegistry) end(ctx context.Context, workspace string) error {
	r.mu.Lock()
	var open []*terminalSession
	for _, terminal := range r.entries {
		if view := terminal.snapshot(); isTerminalActive(view) && view.Workspace == workspace {
			open = append(open, terminal)
		}
	}
	r.mu.Unlock()
	for _, terminal := range open {
		if err := r.dismiss(terminal); err != nil {
			return err
		}
	}
	for _, terminal := range open {
		select {
		case <-terminal.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if len(r.active(workspace)) > 0 {
		return errTerminalCleanup
	}
	return nil
}

// shutdownForExit detaches running detached PTY hosts so their shells survive
// Daemon restarts and upgrades, while cleanly closing non-detached terminals.
func (r *terminalRegistry) shutdownForExit() {
	r.mu.Lock()
	r.shutdown = true
	var nonDetached []*terminalSession
	var detached []*detachedPTY
	for _, terminal := range r.entries {
		view := terminal.snapshot()
		if !isTerminalActive(view) {
			continue
		}
		if d, ok := terminal.process.(*detachedPTY); ok && view.Detached {
			detached = append(detached, d)
		} else {
			nonDetached = append(nonDetached, terminal)
		}
	}
	r.mu.Unlock()

	for _, d := range detached {
		_ = d.Detach()
	}
	if len(nonDetached) == 0 {
		return
	}
	var pending sync.WaitGroup
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	done := make(chan struct{})
	for _, terminal := range nonDetached {
		pending.Go(func() {
			if terminal.stop(false) == nil {
				select {
				case <-terminal.done:
				case <-done:
				}
			}
		})
	}
	settled := make(chan struct{})
	go func() {
		pending.Wait()
		close(settled)
	}()
	select {
	case <-settled:
	case <-timer.C:
	}
	close(done)
}

func (r *terminalRegistry) closeAll() {
	r.mu.Lock()
	r.shutdown = true
	active := []*terminalSession{}
	for _, terminal := range r.entries {
		if isTerminalActive(terminal.snapshot()) {
			active = append(active, terminal)
		}
	}
	r.mu.Unlock()
	var pending sync.WaitGroup
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	done := make(chan struct{})
	for _, terminal := range active {
		pending.Go(func() {
			if terminal.stop(false) == nil {
				select {
				case <-terminal.done:
				case <-done:
				}
			}
		})
	}
	settled := make(chan struct{})
	go func() {
		pending.Wait()
		close(settled)
	}()
	select {
	case <-settled:
	case <-timer.C:
	}
	close(done)
}

func (t *terminalSession) snapshot() terminalView {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.view
}

func (t *terminalSession) notify() {
	close(t.wake)
	t.wake = make(chan struct{})
}

func (t *terminalSession) run(finish func(*terminalSession, bool)) {
	type outcome struct {
		code int
		err  error
	}
	wait := make(chan outcome, 1)
	go func() {
		code, err := t.process.Wait()
		wait <- outcome{code, err}
	}()
	buffer := make([]byte, terminalReadChunk)
	for {
		n, err := t.process.Read(buffer)
		if n > 0 {
			t.mu.Lock()
			t.history.append(buffer[:n])
			t.notify()
			t.mu.Unlock()
		}
		if err != nil {
			if errors.Is(err, errTerminalDetached) {
				break
			}
			if !errors.Is(err, io.EOF) {
				_ = t.process.Close()
			}
			break
		}
	}

	exit := <-wait
	if errors.Is(exit.err, errTerminalDetached) {
		t.mu.Lock()
		close(t.done)
		t.mu.Unlock()
		return
	}
	t.mu.Lock()
	if exit.err == nil {
		t.view.Status, t.view.Ended, t.view.ExitCode = "exited", time.Now().UnixMilli(), &exit.code
	} else {
		t.view.Status = "failed"
	}
	dismiss := t.dismiss && t.view.Status == "exited"
	t.notify()
	close(t.done)
	t.mu.Unlock()
	finish(t, dismiss)
}

func (t *terminalSession) stop(dismiss bool) error {
	t.mu.Lock()
	before := t.view
	if before.Status == "failed" {
		t.mu.Unlock()
		return errTerminalCleanup
	}
	if before.Status == "closing" || before.Ended != 0 {
		t.dismiss = t.dismiss || dismiss && before.Ended == 0
		t.mu.Unlock()
		return nil
	}
	t.view.Status = "closing"
	t.dismiss = t.dismiss || dismiss
	t.notify()
	t.mu.Unlock()
	if err := t.process.Close(); err != nil {
		t.mu.Lock()
		if t.view.Status == "closing" {
			t.view.Status = before.Status
			t.dismiss = false
			t.notify()
		}
		t.mu.Unlock()
		return err
	}
	return nil
}

// input writes all of data to the shell. A short write or a missed write
// deadline is retried while the terminal runs, up to terminalInputPatience;
// whatever happens, the caller learns whether everything was written.
func (t *terminalSession) input(data []byte) error {
	t.inputs.Lock()
	defer t.inputs.Unlock()
	giveUp := time.Now().Add(terminalInputPatience)
	for {
		n, err := t.writeInput(data)
		data = data[n:]
		if len(data) == 0 {
			return nil
		}
		if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			return err
		}
		if time.Now().After(giveUp) {
			return errTerminalInputStalled
		}
	}
}

// writeInput is one write attempt. The operation lock is held only for it,
// so a resize does not wait for a whole paste.
func (t *terminalSession) writeInput(data []byte) (int, error) {
	t.operation.Lock()
	defer t.operation.Unlock()
	if t.snapshot().Status != "running" {
		return 0, errTerminalClosed
	}
	return t.process.Write(data)
}

func (t *terminalSession) resize(cols, rows uint16) error {
	t.operation.Lock()
	defer t.operation.Unlock()
	if t.snapshot().Status != "running" {
		return errTerminalClosed
	}
	return t.process.Resize(cols, rows)
}
