package ade

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type terminalProcess interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	Resize(cols, rows uint16) error
	Close() error
	Wait() (int, error)
	// Cleanup retries killing the processes a failed terminal left behind. It
	// returns nil only when every one of them is confirmed gone.
	Cleanup() error
}

type workspacePTY struct {
	master    *os.File
	control   *os.File
	status    *os.File
	decoder   *json.Decoder
	helper    *exec.Cmd
	closeOnce sync.Once
	readOnce  sync.Once
	waitOnce  sync.Once
	writeMu   sync.Mutex
	closeErr  error
	waitErr   error
	exit      int

	survivorMu sync.Mutex
	survivors  []terminalSurvivor
	unknown    bool // the helper left no report of what it could not clean up
}

type terminalHelperStatus struct {
	Ready   bool   `json:"ready,omitempty"`
	Exit    *int   `json:"exit,omitempty"`
	Failure string `json:"failure,omitempty"`
	// Survivors lists processes still alive when cleanup gave up. The start
	// time keeps a reused PID from matching an unrelated process.
	Survivors []terminalSurvivor `json:"survivors,omitempty"`
}

type terminalSurvivor struct {
	PID   int    `json:"pid"`
	Start string `json:"start"`
}

const (
	terminalSlaveFD = 3 + iota
	terminalControlFD
	terminalWorkspaceFD
	terminalStatusFD
)

func startWorkspacePTY(workspace Workspace, cols, rows uint16) (terminalProcess, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	command := exec.Command(executable, "terminal-helper")
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return startWorkspacePTYCommand(workspace, cols, rows, command)
}

func startWorkspacePTYCommand(workspace Workspace, cols, rows uint16, command *exec.Cmd) (terminalProcess, error) {
	if cols == 0 || rows == 0 {
		return nil, errors.New("invalid terminal size")
	}
	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	master, slave, err := openTerminalPTY(cols, rows)
	if err != nil {
		return nil, err
	}
	defer slave.Close()
	started := false
	defer func() {
		if !started {
			master.Close()
		}
	}()
	controlRead, controlWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer controlRead.Close()
	statusRead, statusWrite, err := os.Pipe()
	if err != nil {
		controlWrite.Close()
		return nil, err
	}
	defer statusWrite.Close()
	defer func() {
		if !started {
			controlWrite.Close()
			statusRead.Close()
		}
	}()
	if command.Env == nil {
		command.Env = terminalProcessEnv()
	}
	command.ExtraFiles = []*os.File{slave, controlRead, root, statusWrite}
	if err := command.Start(); err != nil {
		return nil, err
	}
	// Keep only the daemon ends of the private pipes after exec.
	slave.Close()
	controlRead.Close()
	statusWrite.Close()
	decoder := json.NewDecoder(io.LimitReader(statusRead, 4096))
	var receipt terminalHelperStatus
	if err := statusRead.SetReadDeadline(time.Now().Add(5 * time.Second)); err == nil {
		err = decoder.Decode(&receipt)
		if err == nil && receipt.Ready {
			err = statusRead.SetReadDeadline(time.Time{})
			if err == nil {
				started = true
				return &workspacePTY{
					master: master, control: controlWrite, status: statusRead,
					decoder: decoder, helper: command, exit: -1,
				}, nil
			}
		}
	}
	// A late helper sees EOF and still owns cleanup. Reap it even when the
	// caller cannot receive a functioning terminal.
	controlWrite.Close()
	go func() { _ = command.Wait() }()
	return nil, errors.New("terminal shell could not start")
}

func openTerminalPTY(cols, rows uint16) (*os.File, *os.File, error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0)
	if err == nil {
		err = unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Col: cols, Row: rows})
	}
	if err != nil {
		unix.Close(fd)
		return nil, nil, err
	}
	peer, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(unix.TIOCGPTPEER),
		uintptr(unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC))
	if errno != 0 {
		unix.Close(fd)
		return nil, nil, errno
	}
	return os.NewFile(uintptr(fd), "terminal master"), os.NewFile(peer, "terminal slave"), nil
}

func (p *workspacePTY) Read(data []byte) (int, error) {
	n, err := p.master.Read(data)
	if errors.Is(err, unix.EIO) {
		err = io.EOF // Linux PTY masters report the last slave close this way.
	}
	if err != nil {
		p.readOnce.Do(func() { _ = p.master.Close() })
	}
	return n, err
}

func (p *workspacePTY) Write(data []byte) (int, error) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	// The master was opened nonblocking before being handed to os.File,
	// making a poller deadline effective even when the shell stops reading.
	if err := p.master.SetWriteDeadline(time.Now().Add(500 * time.Millisecond)); err != nil {
		return 0, err
	}
	defer p.master.SetWriteDeadline(time.Time{})
	return p.master.Write(data)
}

func (p *workspacePTY) Resize(cols, rows uint16) error {
	if cols == 0 || rows == 0 {
		return errors.New("invalid terminal size")
	}
	socket, err := p.master.SyscallConn()
	if err != nil {
		return err
	}
	var resizeErr error
	err = socket.Control(func(fd uintptr) {
		resizeErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Col: cols, Row: rows})
	})
	return errors.Join(err, resizeErr)
}

func (p *workspacePTY) Close() error {
	p.closeOnce.Do(func() { p.closeErr = p.control.Close() })
	return p.closeErr
}

func (p *workspacePTY) Wait() (int, error) {
	p.waitOnce.Do(func() {
		defer func() {
			if p.waitErr != nil {
				// Unconfirmed cleanup may still leave a slave open. Unblock
				// the reader so the daemon can report that outcome.
				p.readOnce.Do(func() { _ = p.master.Close() })
			}
		}()
		err := p.helper.Wait()
		defer p.status.Close()
		_ = p.Close()
		var receipt terminalHelperStatus
		if decodeErr := p.decoder.Decode(&receipt); decodeErr != nil || receipt.Exit == nil {
			p.waitErr = errors.New("terminal helper did not report shell exit")
			p.unknown = true
			return
		}
		p.exit = *receipt.Exit
		if receipt.Failure != "" {
			p.waitErr = errors.New("terminal descendant cleanup is unconfirmed")
			p.survivors = receipt.Survivors
			p.unknown = len(receipt.Survivors) == 0
			return
		}
		if p.helper.ProcessState == nil || p.helper.ProcessState.ExitCode() != p.exit {
			p.waitErr = errors.Join(err, errors.New("terminal helper exit did not match shell report"))
		}
	})
	return p.exit, p.waitErr
}

// Cleanup signals each recorded survivor again. A PID is only signalled when
// its start time still matches the helper's report.
func (p *workspacePTY) Cleanup() error {
	p.survivorMu.Lock()
	defer p.survivorMu.Unlock()
	if p.unknown {
		return errors.New("남은 프로세스를 확인할 수 없습니다")
	}
	remaining := p.survivors[:0:0]
	for _, survivor := range p.survivors {
		if !killTerminalSurvivor(survivor) {
			remaining = append(remaining, survivor)
		}
	}
	p.survivors = remaining
	if len(remaining) > 0 {
		return fmt.Errorf("프로세스 %d개가 종료되지 않았습니다", len(remaining))
	}
	return nil
}

// killTerminalSurvivor reports whether the process is gone after a SIGKILL.
func killTerminalSurvivor(survivor terminalSurvivor) bool {
	if !terminalSurvivorAlive(survivor) {
		return true
	}
	fd, err := unix.PidfdOpen(survivor.PID, 0)
	if err != nil {
		return errors.Is(err, unix.ESRCH)
	}
	defer unix.Close(fd)
	if !terminalSurvivorAlive(survivor) {
		return true
	}
	if err := unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
		return false
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !terminalSurvivorAlive(survivor) {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return !terminalSurvivorAlive(survivor)
}

func terminalSurvivorAlive(survivor terminalSurvivor) bool {
	child, err := terminalChild(survivor.PID)
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	return child.start == survivor.Start && child.state != 'Z' && child.state != 'X'
}

func validUserShell(path string) bool {
	if path == "" || !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	return info.Mode()&0o111 != 0
}

func resolveTerminalShell() (string, []string) {
	if os.Getenv("EZ_TERMINAL_CLEAN_SHELL") != "1" {
		if userShell := os.Getenv("SHELL"); validUserShell(userShell) {
			return userShell, []string{"-i"}
		}
	}
	return "/bin/bash", []string{"--noprofile", "--norc", "-i"}
}

func terminalProcessEnv() []string {
	userShell := os.Getenv("SHELL")
	hasUserShell := os.Getenv("EZ_TERMINAL_CLEAN_SHELL") != "1" && validUserShell(userShell)
	env := []string{"TERM=xterm-256color", "COLORTERM=truecolor"}
	if hasUserShell {
		env = append(env, "SHELL="+userShell)
	} else {
		env = append(env, "HISTFILE=/dev/null")
	}
	for _, key := range []string{
		"HOME", "USER", "LOGNAME",
		"LANG", "LC_ALL", "LC_CTYPE", "LC_MESSAGES", "LC_NUMERIC", "LC_TIME", "LC_COLLATE", "LC_MONETARY", "LC_PAPER", "LC_NAME", "LC_ADDRESS", "LC_TELEPHONE", "LC_MEASUREMENT", "LC_IDENTIFICATION",
		"GOPATH", "GOBIN", "GOROOT", "CARGO_HOME", "RUSTUP_HOME", "NVM_DIR", "PYENV_ROOT", "VOLTA_HOME", "PNPM_HOME",
		"EZ_TERMINAL_CLEAN_SHELL",
	} {
		if value := os.Getenv(key); value != "" {
			env = append(env, key+"="+value)
		} else if key == "LANG" {
			env = append(env, "LANG=C.UTF-8")
		}
	}
	if hasUserShell {
		env = append(env, "PATH="+buildProviderPATH(Config{}))
	} else if p := os.Getenv("PATH"); p != "" {
		env = append(env, "PATH="+p)
	} else {
		env = append(env, "PATH=/usr/bin:/bin")
	}
	return env
}

// RunTerminalHelper is the private executable entry point used by one owned
// PTY. It never participates in daemon state or opens its own listener.
func RunTerminalHelper() int {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for fd := terminalSlaveFD; fd <= terminalStatusFD; fd++ {
		unix.CloseOnExec(fd)
	}
	slave := os.NewFile(terminalSlaveFD, "terminal helper slave")
	control := os.NewFile(terminalControlFD, "terminal helper control")
	workspace := os.NewFile(terminalWorkspaceFD, "terminal helper workspace")
	status := os.NewFile(terminalStatusFD, "terminal helper status")
	defer slave.Close()
	defer control.Close()
	defer workspace.Close()
	defer status.Close()

	report := json.NewEncoder(status)
	startFailed := func() int {
		_ = report.Encode(terminalHelperStatus{Failure: "startup"})
		return 125
	}
	if !terminalHelperHandles() {
		return startFailed()
	}
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		return startFailed()
	}
	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	defer signal.Stop(shutdown)
	shellBin, shellArgs := resolveTerminalShell()
	shell := exec.Command(shellBin, shellArgs...)
	shell.Env = terminalProcessEnv()
	shell.Dir = "/proc/self/fd/" + strconv.Itoa(terminalWorkspaceFD)
	shell.Stdin, shell.Stdout, shell.Stderr = slave, slave, slave
	pidfd := -1
	shell.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0, Pdeathsig: syscall.SIGKILL, PidFD: &pidfd}
	if err := shell.Start(); err != nil {
		return startFailed()
	}
	slave.Close()
	workspace.Close()

	shellDone := make(chan struct{})
	go func() {
		_ = shell.Wait()
		close(shellDone)
	}()
	if pidfd < 0 {
		_ = shell.Process.Kill()
		<-shellDone
		_ = terminateTerminalChildren(os.Getpid())
		return startFailed()
	}
	defer unix.Close(pidfd)
	_ = report.Encode(terminalHelperStatus{Ready: true})
	daemonGone := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, control)
		close(daemonGone)
	}()
	var shutdownErr error
	select {
	case <-shellDone:
	case <-daemonGone:
		shutdownErr = stopTerminalShell(shellDone, pidfd)
	case <-shutdown:
		shutdownErr = stopTerminalShell(shellDone, pidfd)
	}
	if shutdownErr != nil || shell.ProcessState == nil {
		unknown := -1
		survivors := terminalSurvivors(os.Getpid())
		if shell.ProcessState == nil {
			if identity, err := terminalChild(shell.Process.Pid); err == nil {
				survivors = append(survivors, terminalSurvivor{PID: shell.Process.Pid, Start: identity.start})
			}
		}
		_ = report.Encode(terminalHelperStatus{Exit: &unknown, Failure: "cleanup", Survivors: survivors})
		return 125
	}
	exit := terminalShellExit(shell.ProcessState)
	result := terminalHelperStatus{Exit: &exit}
	if err := terminateTerminalChildren(os.Getpid()); err != nil {
		result.Failure = "cleanup"
		result.Survivors = terminalSurvivors(os.Getpid())
	}
	_ = report.Encode(result)
	return exit
}

func terminalHelperHandles() bool {
	required := []struct {
		fd   int
		mode uint32
	}{
		{terminalSlaveFD, unix.S_IFCHR},
		{terminalControlFD, unix.S_IFIFO},
		{terminalWorkspaceFD, unix.S_IFDIR},
		{terminalStatusFD, unix.S_IFIFO},
	}
	for _, handle := range required {
		var info unix.Stat_t
		if err := unix.Fstat(handle.fd, &info); err != nil || info.Mode&unix.S_IFMT != handle.mode {
			return false
		}
	}
	_, err := unix.IoctlGetTermios(terminalSlaveFD, unix.TCGETS)
	return err == nil
}

func stopTerminalShell(done <-chan struct{}, pidfd int) error {
	_ = unix.PidfdSendSignal(pidfd, unix.SIGTERM, nil, 0)
	timer := time.NewTimer(200 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
	}
	if err := unix.PidfdSendSignal(pidfd, unix.SIGKILL, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
		return err
	}
	timer.Reset(5 * time.Second)
	select {
	case <-done:
		return nil
	case <-timer.C:
		return errors.New("terminal shell did not exit")
	}
}

func terminalShellExit(state *os.ProcessState) int {
	if state != nil {
		if status, ok := state.Sys().(syscall.WaitStatus); ok {
			if status.Signaled() {
				return 128 + int(status.Signal())
			}
			return status.ExitStatus()
		}
	}
	return 125
}

type terminalChildIdentity struct {
	parent int
	start  string
	state  byte
}

func terminalChild(pid int) (terminalChildIdentity, error) {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return terminalChildIdentity{}, err
	}
	end := strings.LastIndexByte(string(data), ')')
	if end < 0 {
		return terminalChildIdentity{}, errors.New("process identity is malformed")
	}
	parts := strings.Fields(string(data[end+1:]))
	if len(parts) < 20 {
		return terminalChildIdentity{}, errors.New("process identity is missing")
	}
	parent, err := strconv.Atoi(parts[1])
	return terminalChildIdentity{parent: parent, start: parts[19], state: parts[0][0]}, err
}

func terminateTerminalChildren(parent int) error {
	deadline := time.Now().Add(5 * time.Second)
	var signalErr error
	for {
		// os/exec has already waited for the shell. Orphans, including
		// setsid/double-fork jobs, are now adopted by this private helper.
		pid, err := unix.Wait4(-1, nil, unix.WNOHANG|unix.WALL, nil)
		if errors.Is(err, unix.ECHILD) {
			return nil
		}
		if errors.Is(err, unix.EINTR) || pid > 0 {
			continue
		}
		if err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return errors.Join(errors.New("terminal descendants did not exit"), signalErr)
		}
		entries, err := os.ReadDir("/proc")
		if err != nil {
			return err
		}
		for _, entry := range entries {
			id, err := strconv.Atoi(entry.Name())
			if err != nil {
				continue
			}
			if err := signalTerminalChild(parent, id); err != nil {
				signalErr = err
			}
		}
		// Reaping a direct child may expose its children as new adoptees.
		time.Sleep(10 * time.Millisecond)
	}
}

// terminalSurvivors lists the live processes this helper has adopted.
func terminalSurvivors(parent int) []terminalSurvivor {
	entries, _ := os.ReadDir("/proc")
	var survivors []terminalSurvivor
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		if child, err := terminalChild(pid); err == nil && child.parent == parent && child.state != 'Z' && child.state != 'X' {
			survivors = append(survivors, terminalSurvivor{PID: pid, Start: child.start})
		}
	}
	return survivors
}

func signalTerminalChild(parent, pid int) error {
	before, err := terminalChild(pid)
	if err != nil || before.parent != parent {
		return nil
	}
	fd, err := unix.PidfdOpen(pid, 0)
	if errors.Is(err, unix.ESRCH) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	after, err := terminalChild(pid)
	if err != nil || before != after {
		return nil
	}
	if err := unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
		return fmt.Errorf("signal adopted terminal child: %w", err)
	}
	return nil
}
