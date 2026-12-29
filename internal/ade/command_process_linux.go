package ade

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// A command the user registered (internal/commands) runs under a helper
// process of its own, as the shell of a terminal does, but without a terminal:
// nothing can be typed, and what it prints is a pipe. The helper ends all that
// the command started, also when the Daemon is gone.

// commandHelperArg makes this executable the helper of one command.
const commandHelperArg = "command-helper"

const (
	commandOutputFD = 3 + iota
	commandControlFD
	commandDirectoryFD
	commandStatusFD
	commandScriptFD
)

const (
	// The shell takes the script from a descriptor. On the command line it
	// would be in the list of processes, which every user of the machine sees.
	commandLoader = `IFS= read -r -d "" s <&3 || :; exec 3<&-; eval "unset s; $s"`
	// commandGrace is how long the processes of a command that is stopped have
	// to end by themselves.
	commandGrace = 3 * time.Second
	// commandDrain is how long the last output is read after the helper ended.
	// Only a process nobody could end keeps the pipe open longer.
	commandDrain = 2 * time.Second
)

// commandProcess is a running command: a commands.Process.
type commandProcess struct {
	output, control *os.File
	stopOnce        sync.Once
	done            chan struct{} // the helper has ended; exit and err are set
	exit            int
	err             error
}

// startCommand runs a script with bash in a directory. name is what bash calls
// itself in its messages. The first command that fails ends the script.
func startCommand(directory *os.File, name, script string, env []string) (*commandProcess, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	var files []*os.File
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	// pipe returns the Daemon's end; the helper's one is closed here.
	pipe := func(helperReads bool) (ours, theirs *os.File, err error) {
		r, w, err := os.Pipe()
		if err != nil {
			return nil, nil, err
		}
		if ours, theirs = r, w; helperReads {
			ours, theirs = w, r
		}
		files = append(files, theirs)
		return ours, theirs, nil
	}
	started := false
	keep := func(f *os.File) {
		if !started {
			f.Close()
		}
	}
	output, outputEnd, err := pipe(false)
	if err != nil {
		return nil, err
	}
	defer keep(output)
	control, controlEnd, err := pipe(true)
	if err != nil {
		return nil, err
	}
	defer keep(control)
	status, statusEnd, err := pipe(false)
	if err != nil {
		return nil, err
	}
	defer keep(status)
	text, textEnd, err := pipe(true)
	if err != nil {
		return nil, err
	}
	// It fits into the pipe (commands.maxScript).
	_, err = io.WriteString(text, script)
	if err = errors.Join(err, text.Close()); err != nil {
		return nil, err
	}

	cmdBin, cmdArgs, limitEnv := wrapWithResourceLimits(currentResourcePolicy(), executable, []string{commandHelperArg, name})
	helper := exec.Command(cmdBin, cmdArgs...)
	// A signal for the Daemon's group is not for the command.
	helper.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if len(limitEnv) > 0 {
		helper.Env = append(slices.Clone(env), limitEnv...)
	} else {
		helper.Env = env
	}
	helper.ExtraFiles = []*os.File{outputEnd, controlEnd, directory, statusEnd, textEnd}
	if err := helper.Start(); err != nil {
		return nil, err
	}
	for _, f := range files {
		f.Close()
	}
	files = nil
	reports := json.NewDecoder(io.LimitReader(status, 64<<10))
	var first terminalHelperStatus
	if err = status.SetReadDeadline(time.Now().Add(5 * time.Second)); err == nil {
		if err = reports.Decode(&first); err == nil && !first.Ready {
			err = errors.New("the command could not be started")
		}
	}
	if err == nil {
		err = status.SetReadDeadline(time.Time{})
	}
	if err != nil {
		// The end of the control pipe has a late helper end what it started.
		go func() { _ = helper.Wait() }()
		return nil, err
	}
	started = true
	p := &commandProcess{output: output, control: control, done: make(chan struct{}), exit: -1}
	go p.reap(helper, status, reports)
	return p, nil
}

func (p *commandProcess) reap(helper *exec.Cmd, status *os.File, reports *json.Decoder) {
	_ = helper.Wait()
	p.Stop()
	var last terminalHelperStatus
	if err := reports.Decode(&last); err != nil || last.Exit == nil {
		p.err = errors.New("the helper of the command left no report")
	} else if p.exit = *last.Exit; last.Failure != "" {
		p.err = errors.New("processes of the command could not be ended")
	}
	status.Close()
	_ = p.output.SetReadDeadline(time.Now().Add(commandDrain))
	close(p.done)
}

func (p *commandProcess) Read(b []byte) (int, error) {
	n, err := p.output.Read(b)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		err = io.EOF
	}
	return n, err
}

// Stop ends the command and all it started. It does not wait for that.
func (p *commandProcess) Stop() {
	p.stopOnce.Do(func() { p.control.Close() })
}

// Wait returns the exit code. It is called when the output has ended.
func (p *commandProcess) Wait() (int, error) {
	<-p.done
	p.output.Close()
	return p.exit, p.err
}

// RunCommandHelper is what the process between the Daemon and one command does.
func RunCommandHelper(name string) int {
	// The shell gets a signal when the thread that started it ends.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for fd := commandOutputFD; fd <= commandScriptFD; fd++ {
		unix.CloseOnExec(fd)
	}
	output := os.NewFile(commandOutputFD, "command output")
	control := os.NewFile(commandControlFD, "command control")
	status := os.NewFile(commandStatusFD, "command status")
	script := os.NewFile(commandScriptFD, "command script")
	report := json.NewEncoder(status)
	failed := func() int {
		_ = report.Encode(terminalHelperStatus{Failure: "startup"})
		return 125
	}
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		return failed()
	}
	applyChildRLimits()
	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	shell := exec.Command("/bin/bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", commandLoader, name)
	shell.Dir = "/proc/self/fd/" + strconv.Itoa(commandDirectoryFD)
	shell.Stdout, shell.Stderr = output, output
	shell.ExtraFiles = []*os.File{script}
	pidfd := -1
	shell.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Pdeathsig: syscall.SIGKILL, PidFD: &pidfd}
	if err := shell.Start(); err != nil {
		return failed()
	}
	// The output ends with the last process that has it.
	output.Close()
	script.Close()
	done := make(chan struct{})
	go func() {
		_ = shell.Wait()
		close(done)
	}()
	if pidfd < 0 {
		_ = shell.Process.Kill()
		<-done
		_ = terminateTerminalChildren(os.Getpid())
		return failed()
	}
	_ = report.Encode(terminalHelperStatus{Ready: true})
	stopped := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, control)
		close(stopped)
	}()
	select {
	case <-done:
	case <-stopped:
	case <-shutdown:
	}
	// What a command leaves running ends with it: nothing would show or stop
	// it later.
	endCommandProcesses(done)
	err := stopTerminalShell(done, pidfd)
	if err == nil {
		err = terminateTerminalChildren(os.Getpid())
	}
	last := terminalHelperStatus{}
	if err != nil {
		last.Failure = "cleanup"
	}
	exit := -1
	select {
	case <-done:
		exit = terminalShellExit(shell.ProcessState)
	default:
	}
	last.Exit = &exit
	_ = report.Encode(last)
	return 0
}

// endCommandProcesses asks everything below this process to end and waits a
// moment for that.
func endCommandProcesses(done <-chan struct{}) {
	left, _ := terminalDescendants(os.Getpid())
	for _, process := range left {
		signalTerminalSurvivor(process, unix.SIGTERM)
	}
	for deadline := time.Now().Add(commandGrace); len(left) > 0 && time.Now().Before(deadline); left, _ = terminalDescendants(os.Getpid()) {
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case <-done:
	case <-time.After(100 * time.Millisecond): // the shell itself has ended and is about to be reaped
	}
}

// shellPath is the PATH of the user's own shell. What a repository needs is
// often set up there and nowhere else (nvm, mise, rustup).
type shellPath struct {
	mu    sync.Mutex
	path  string
	until time.Time
}

const (
	shellPathKept = 5 * time.Minute
	shellPathWait = 5 * time.Second
	shellPathMark = "=ez-code-path="
)

// get returns "" when the shell does not say.
func (c *shellPath) get(ctx context.Context) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Now().Before(c.until) {
		return c.path
	}
	path := askShellPath(ctx)
	// A caller giving up did not establish the next command's PATH.
	if ctx.Err() == nil {
		c.path, c.until = path, time.Now().Add(shellPathKept)
	}
	return path
}

func askShellPath(ctx context.Context) string {
	if ctx.Err() != nil {
		return ""
	}
	if shell, _ := resolveTerminalShell(); shell != os.Getenv("SHELL") {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	directory, err := os.Open(home)
	if err != nil {
		return ""
	}
	defer directory.Close()
	p, err := startCommand(directory, "path", `exec "$SHELL" -i -c 'printf "%s" "`+shellPathMark+`$PATH`+shellPathMark+`"'`, commandEnv(""))
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, shellPathWait)
	defer cancel()
	// A shell can ignore termination until the helper's grace period
	// expires. Stop on cancellation and let the reader finish reaping
	// the helper without holding up the cancelled caller or its cache.
	result := make(chan string, 1)
	go func() {
		var printed strings.Builder
		_, _ = io.Copy(&printed, io.LimitReader(p, 256<<10))
		p.Stop()
		_, _ = p.Wait()
		result <- printed.String()
	}()
	var output string
	select {
	case <-ctx.Done():
		p.Stop()
		return ""
	case output = <-result:
	}
	// A shell can print more than was asked for, before and after.
	_, rest, _ := strings.Cut(output, shellPathMark)
	path, _, ended := strings.Cut(rest, shellPathMark)
	if !ended {
		return ""
	}
	var parts []string
	for _, part := range filepath.SplitList(path) {
		if filepath.IsAbs(part) && !strings.ContainsFunc(part, func(r rune) bool { return r < ' ' }) && !slices.Contains(parts, part) {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, string(os.PathListSeparator))
}

// commandEnv is the environment of a command: that of a terminal, without what
// makes programs draw on a screen. path replaces its PATH.
func commandEnv(path string, more ...string) []string {
	env := slices.DeleteFunc(terminalProcessEnv(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return name == "COLORTERM" || name == "TERM" || name == "HISTFILE" || path != "" && name == "PATH"
	})
	if path != "" {
		env = append(env, "PATH="+path)
	}
	return append(append(env, "TERM=dumb"), more...)
}
