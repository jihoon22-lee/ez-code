package ade

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/sys/unix"
)

func TestTerminalPrivateHelper(t *testing.T) {
	if os.Getenv("EZ_TERMINAL_PRIVATE_HELPER_TEST") == "1" {
		os.Exit(RunTerminalHelper())
	}
}

type terminalProcessFixture struct {
	terminalProcess
	mu      sync.Mutex
	output  bytes.Buffer
	readEnd chan struct{}
	waitEnd chan struct{}
	exit    int
	err     error
}

func terminalHelperCommand(home string) *exec.Cmd {
	// Integration runs can exercise the packaged entry point, including
	// its private descriptors and exit status. Ordinary tests re-exec Go.
	command := exec.Command(os.Args[0], "-test.run=^TestTerminalPrivateHelper$")
	if binary := os.Getenv("EZ_CODE_TEST_TERMINAL_BINARY"); binary != "" {
		command = exec.Command(binary, "terminal-helper")
		if directory := os.Getenv("GOCOVERDIR"); directory != "" {
			command.Env = []string{"GOCOVERDIR=" + directory}
		}
	} else {
		command.Env = []string{"EZ_TERMINAL_PRIVATE_HELPER_TEST=1"}
	}
	command.Env = append(command.Env, "HOME="+home,
		"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "GORACE=atexit_sleep_ms=0", "SHOULD_NOT_REACH_SHELL=fixture-secret",
	)
	command.Stderr = os.Stderr
	return command
}

func startTerminalFixture(t *testing.T, workspace string) *terminalProcessFixture {
	t.Helper()
	return startTerminalFixtureIn(t, workspace, "")
}

func startTerminalFixtureIn(t *testing.T, workspace, cwd string) *terminalProcessFixture {
	t.Helper()
	process, err := startWorkspacePTYCommand(Workspace{Directory: workspace}, cwd, 100, 30, terminalHelperCommand(workspace))
	if err != nil {
		t.Fatal(err)
	}
	return watchTerminalFixture(t, process)
}

func watchTerminalFixture(t *testing.T, process terminalProcess) *terminalProcessFixture {
	t.Helper()
	f := &terminalProcessFixture{terminalProcess: process, readEnd: make(chan struct{}), waitEnd: make(chan struct{})}
	go func() {
		defer close(f.readEnd)
		buffer := make([]byte, 1024)
		for {
			n, err := f.Read(buffer)
			if n > 0 {
				f.mu.Lock()
				f.output.Write(buffer[:n])
				f.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		f.exit, f.err = f.Wait()
		close(f.waitEnd)
	}()
	t.Cleanup(func() {
		_ = f.Close()
		select {
		case <-f.waitEnd:
		case <-time.After(8 * time.Second):
			t.Error("terminal helper remained alive after fixture cleanup")
		}
	})
	return f
}

func (f *terminalProcessFixture) send(t *testing.T, command string) {
	t.Helper()
	if _, err := io.WriteString(f, command); err != nil {
		t.Fatal(err)
	}
}

func terminalFixtureWait(t *testing.T, observation func() bool, reason string) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for !observation() {
		if time.Now().After(deadline) {
			t.Fatal(reason)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (f *terminalProcessFixture) expect(t *testing.T, text string) {
	t.Helper()
	terminalFixtureWait(t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return strings.Contains(f.output.String(), text)
	}, "missing terminal output: "+text)
}

func (f *terminalProcessFixture) finish(t *testing.T) int {
	t.Helper()
	select {
	case <-f.waitEnd:
	case <-time.After(8 * time.Second):
		t.Fatal("terminal helper did not settle")
	}
	select {
	case <-f.readEnd:
	case <-time.After(2 * time.Second):
		t.Fatal("terminal output reader did not drain")
	}
	if f.err != nil {
		t.Fatal(f.err)
	}
	return f.exit
}

func detachedTerminalFixture(t *testing.T, f *terminalProcessFixture, program, marker string) (int, terminalChildIdentity) {
	t.Helper()
	f.send(t, fmt.Sprintf("python3 %s %s </dev/null >/dev/null 2>&1\n", program, marker))
	var pid int
	var identity terminalChildIdentity
	helper := f.terminalProcess.(*workspacePTY).helper.Process.Pid
	terminalFixtureWait(t, func() bool {
		data, err := os.ReadFile(marker)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil {
			return false
		}
		identity, err = terminalChild(pid)
		return err == nil && identity.parent == helper
	}, "detached fixture process was not adopted by its terminal helper")
	return pid, identity
}

func assertTerminalFixtureGone(t *testing.T, pid int, identity terminalChildIdentity) {
	t.Helper()
	if now, err := terminalChild(pid); err == nil && now.start == identity.start {
		t.Fatalf("terminal descendant %d survived cleanup", pid)
	}
}

// Adoption of a detached process can precede Bash reclaiming the foreground
// and starting Readline. An EOF typed in canonical mode in that interval can
// be consumed by the mode change, before the shell starts reading the line.
func waitForShellInput(t *testing.T, f *terminalProcessFixture) {
	t.Helper()
	master, err := f.terminalProcess.(*workspacePTY).master.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	terminalFixtureWait(t, func() bool {
		var ready bool
		if err := master.Control(func(fd uintptr) {
			sid, sidErr := unix.IoctlGetInt(int(fd), unix.TIOCGSID)
			group, groupErr := unix.IoctlGetInt(int(fd), unix.TIOCGPGRP)
			mode, modeErr := unix.IoctlGetTermios(int(fd), unix.TCGETS)
			ready = sidErr == nil && groupErr == nil && sid == group && modeErr == nil && mode.Lflag&unix.ICANON == 0
		}); err != nil {
			t.Fatal(err)
		}
		return ready
	}, "shell did not resume reading input")
}

func TestWorkspacePTYControlsAndOwnedDescendants(t *testing.T) {
	base := t.TempDir()
	aDir, bDir := filepath.Join(base, "a"), filepath.Join(base, "b")
	for _, folder := range []string{aDir, bDir} {
		if err := os.Mkdir(folder, 0700); err != nil {
			t.Fatal(err)
		}
	}
	fixture := filepath.Join(base, "detach.py")
	if err := os.WriteFile(fixture, []byte(`
import os, signal, sys, time
if os.fork():
    os._exit(0)
os.setsid()
if os.fork():
    os._exit(0)
signal.signal(signal.SIGHUP, signal.SIG_IGN)
signal.signal(signal.SIGTERM, signal.SIG_IGN)
with open(sys.argv[1], "w") as out:
    out.write(str(os.getpid()))
time.sleep(60)
`), 0600); err != nil {
		t.Fatal(err)
	}
	a, b := startTerminalFixture(t, aDir), startTerminalFixture(t, bDir)
	a.send(t, "pwd; stty size; printf '\\nfiltered-%s\\n' \"${SHOULD_NOT_REACH_SHELL:-yes}\"\n")
	a.expect(t, aDir)
	a.expect(t, "30 100")
	a.expect(t, "filtered-yes")
	b.send(t, "pwd\n")
	b.expect(t, bDir)
	if err := a.Resize(139, 42); err != nil {
		t.Fatal(err)
	}
	a.send(t, "stty size\n")
	a.expect(t, "42 139")

	detachedPID, detached := detachedTerminalFixture(t, a, fixture, filepath.Join(base, "pid-a"))
	a.send(t, "bash -c 'trap \"\" HUP TERM; printf \"\\nfg-%s\\n\" ready; exec sleep 60'\n")
	a.expect(t, "fg-ready")
	master, err := a.terminalProcess.(*workspacePTY).master.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var shellSID, foregroundPID int
	var sidErr, foregroundErr error
	err = master.Control(func(fd uintptr) {
		shellSID, sidErr = unix.IoctlGetInt(int(fd), unix.TIOCGSID)
		foregroundPID, foregroundErr = unix.IoctlGetInt(int(fd), unix.TIOCGPGRP)
	})
	if err != nil || sidErr != nil || foregroundErr != nil || foregroundPID == shellSID {
		t.Fatalf("foreground job did not get a distinct group: %d %v %v %v", foregroundPID, err, sidErr, foregroundErr)
	}
	foreground, err := terminalChild(foregroundPID)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if rc := a.finish(t); rc != 137 && rc != 143 {
		t.Fatalf("signalled shell exit = %d", rc)
	}
	assertTerminalFixtureGone(t, detachedPID, detached)
	assertTerminalFixtureGone(t, foregroundPID, foreground)
	if err := a.Close(); err != nil {
		t.Fatalf("terminal close is not idempotent: %v", err)
	}
	if _, err := a.Write([]byte("unexpected")); err == nil {
		t.Fatalf("closed master accepted input: %v", err)
	}
	b.send(t, "printf '\\nother-%s\\n' alive; exit 23\n")
	b.expect(t, "other-alive")
	if rc := b.finish(t); rc != 23 {
		t.Fatalf("ordinary terminal exit status = %d", rc)
	}

	c := startTerminalFixture(t, aDir)
	pid, identity := detachedTerminalFixture(t, c, fixture, filepath.Join(base, "pid-c"))
	waitForShellInput(t, c)
	c.send(t, "\x04")
	if rc := c.finish(t); rc != 0 {
		t.Fatalf("terminal EOF exit status = %d", rc)
	}
	assertTerminalFixtureGone(t, pid, identity)
}

func TestWorkspacePTYBoundsBlockedInput(t *testing.T) {
	f := startTerminalFixture(t, t.TempDir())
	f.send(t, "stty raw -echo; printf '\\ninput-%s\\n' blocked; exec sleep 60\n")
	f.expect(t, "input-blocked")
	begin := time.Now()
	n, err := f.Write(bytes.Repeat([]byte{'x'}, 1<<20))
	if err == nil || !errors.Is(err, os.ErrDeadlineExceeded) || n == 1<<20 || time.Since(begin) > 2*time.Second {
		t.Fatalf("blocked PTY write returned %d, %v after %s", n, err, time.Since(begin))
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	f.finish(t)
}

func startSleepTree(t *testing.T) (shell *exec.Cmd, shellStart string, grandchild int) {
	t.Helper()
	pidFile := filepath.Join(t.TempDir(), "grandchild")
	shell = exec.Command("sh", "-c", "sleep 60 & echo $! > "+pidFile+"; wait")
	if err := shell.Start(); err != nil {
		t.Fatal(err)
	}
	reaped := make(chan struct{})
	go func() { _ = shell.Wait(); close(reaped) }()
	t.Cleanup(func() { _ = shell.Process.Kill(); <-reaped })
	deadline := time.Now().Add(3 * time.Second)
	for {
		if data, err := os.ReadFile(pidFile); err == nil && strings.TrimSpace(string(data)) != "" {
			grandchild, _ = strconv.Atoi(strings.TrimSpace(string(data)))
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("grandchild did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	identity, err := terminalChild(shell.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	return shell, identity.start, grandchild
}

func TestTerminalDescendantsReportsWholeTreeAndScanFlag(t *testing.T) {
	shell, _, grandchild := startSleepTree(t)
	found, scanned := terminalDescendants(shell.Process.Pid)
	if !scanned || len(found) != 1 || found[0].PID != grandchild || found[0].Name != "sleep" || found[0].Start == "" {
		t.Fatalf("descendants of the shell = %+v (scanned %v), want its sleep grandchild", found, scanned)
	}
	// This process owns both: the report must reach the grandchild, not only direct children.
	found, scanned = terminalDescendants(os.Getpid())
	pids := []int{}
	for _, survivor := range found {
		pids = append(pids, survivor.PID)
	}
	if !scanned || !slices.Contains(pids, shell.Process.Pid) || !slices.Contains(pids, grandchild) {
		t.Fatalf("descendants of the test process %v miss the shell %d or grandchild %d", pids, shell.Process.Pid, grandchild)
	}
	// A leaf has no descendants; that is a successful scan, not an unknown.
	if found, scanned := terminalDescendants(grandchild); !scanned || len(found) != 0 {
		t.Fatalf("leaf descendants = %+v scanned %v", found, scanned)
	}
}

func TestTerminalCleanupKillsRecordedSurvivorAndItsChildren(t *testing.T) {
	shell, start, grandchild := startSleepTree(t)
	grandStart, err := terminalChild(grandchild)
	if err != nil {
		t.Fatal(err)
	}
	// The report names only the shell; its child must be found and killed too.
	pty := &workspacePTY{survivors: dedupeTerminalSurvivors([]terminalSurvivor{
		{PID: shell.Process.Pid, Start: start, Name: "sh"}, {PID: shell.Process.Pid, Start: start}})}
	if len(pty.survivors) != 1 {
		t.Fatalf("shell listed twice: %+v", pty.survivors)
	}
	if err := pty.Cleanup(); err != nil {
		t.Fatal(err)
	}
	if terminalSurvivorAlive(terminalSurvivor{PID: grandchild, Start: grandStart.start}) {
		t.Fatal("child of a survivor stayed alive")
	}
	if terminalSurvivorAlive(terminalSurvivor{PID: shell.Process.Pid, Start: start}) {
		t.Fatal("survivor stayed alive")
	}
}

func TestTerminalCleanupNeverSignalsMismatchedStartTime(t *testing.T) {
	shell, start, grandchild := startSleepTree(t)
	pty := &workspacePTY{survivors: []terminalSurvivor{{PID: shell.Process.Pid, Start: start + "0"}}}
	if err := pty.Cleanup(); err != nil {
		t.Fatalf("a reused PID is not a survivor: %v", err)
	}
	if !terminalSurvivorAlive(terminalSurvivor{PID: shell.Process.Pid, Start: start}) || syscall.Kill(grandchild, 0) != nil {
		t.Fatal("a process with a different start time was signalled")
	}
}

func TestTerminalCleanupWithoutScanIsUnconfirmable(t *testing.T) {
	if err := (&workspacePTY{unknown: true}).Cleanup(); !errors.Is(err, errTerminalUnconfirmable) {
		t.Fatalf("unknown liveness must be reported as unconfirmable, got %v", err)
	}
	// Scan succeeded and found nothing: gone.
	if err := (&workspacePTY{}).Cleanup(); err != nil {
		t.Fatal(err)
	}
}

// A paste much larger than the PTY holds reaches a real shell whole and in
// order, even when the shell only starts reading after the first writes
// have blocked past their deadline.
func TestTerminalWebSocketPasteReachesShellByteForByte(t *testing.T) {
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := newState()
	s.projects["project-a"] = Project{ID: "project-a", Workspaces: []Workspace{{ID: "a", Directory: workspace}}}
	s.terminals = newTerminalRegistry("daemon-epoch", func(ws Workspace, cwd string, cols, rows uint16) (terminalProcess, error) {
		return startWorkspacePTYCommand(ws, cwd, cols, rows, terminalHelperCommand(ws.Directory))
	})
	t.Cleanup(s.terminals.closeAll)
	mux := http.NewServeMux()
	s.terminalRoutes(mux)
	var view terminalView
	if err := json.Unmarshal(terminalRequest(t, mux, "POST", "/api/workspaces/a/terminals", `{"cols":80,"rows":24}`, 201).Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	conn, ctx := dialTerminal(t, mux, view)
	var outputMu sync.Mutex
	var output bytes.Buffer
	go func() {
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			outputMu.Lock()
			output.Write(data)
			outputMu.Unlock()
		}
	}()
	expect := func(text string) {
		t.Helper()
		terminalFixtureWait(t, func() bool {
			outputMu.Lock()
			defer outputMu.Unlock()
			return strings.Contains(output.String(), text)
		}, "missing terminal output: "+text)
	}

	paste := terminalPaste(1 << 20)
	// Raw mode without echo: a canonical PTY cuts lines at 4096 bytes and an
	// echo would fill the output. The sleep outlasts one write deadline.
	command := fmt.Sprintf("stty raw -echo; printf 'pas%%s\\n' te-ready; sleep 1; head -c %d > paste.bin; printf 'pas%%s\\n' te-done\n", len(paste))
	if err := conn.Write(ctx, websocket.MessageBinary, []byte(command)); err != nil {
		t.Fatal(err)
	}
	expect("paste-ready")
	for rest := paste; len(rest) > 0; {
		frame := rest[:min(len(rest), terminalInputLimit)]
		if err := conn.Write(ctx, websocket.MessageBinary, frame); err != nil {
			t.Fatalf("socket refused input after %d bytes: %v", len(paste)-len(rest), err)
		}
		rest = rest[len(frame):]
	}
	expect("paste-done")
	got, err := os.ReadFile(filepath.Join(workspace, "paste.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(got) != sha256.Sum256(paste) {
		t.Fatalf("the shell received %d of %d bytes, or out of order", len(got), len(paste))
	}
}
