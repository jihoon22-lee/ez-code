package ade

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type commandFixture struct {
	*commandProcess
	dir string
}

func startCommandFixture(t *testing.T, script string, env ...string) commandFixture {
	t.Helper()
	dir := t.TempDir()
	root, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	p, err := startCommand(root, "검사", script, commandEnv("", append([]string{"GORACE=atexit_sleep_ms=0"}, env...)...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		p.Stop()
		select {
		case <-p.done:
		case <-time.After(15 * time.Second):
			t.Error("the helper of a command did not end")
		}
	})
	return commandFixture{p, dir}
}

func (f commandFixture) end(t *testing.T) (string, int) {
	t.Helper()
	var output bytes.Buffer
	if _, err := io.Copy(&output, f); err != nil {
		t.Fatal(err)
	}
	exit, err := f.Wait()
	if err != nil {
		t.Fatal(err)
	}
	return output.String(), exit
}

func writtenPID(t *testing.T, path string) int {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if b, err := os.ReadFile(path); err == nil && strings.HasSuffix(string(b), "\n") {
			pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
			if err != nil {
				t.Fatal(err)
			}
			return pid
		}
	}
	t.Fatalf("%s was not written", path)
	return 0
}

func TestCommandRunsAsABashScript(t *testing.T) {
	t.Setenv("EZ_FIXTURE_SECRET", "not-for-commands")
	t.Setenv("EZ_TERMINAL_CLEAN_SHELL", "1")
	for _, tc := range []struct {
		name, script, want string
		exit               int
	}{
		{"several lines", "echo one\n# a comment\necho two >&2\n", "one\ntwo\n", 0},
		{"a heredoc and quotes", "cat <<'END'\n\"$HOME\" 'x'\nEND\n", "\"$HOME\" 'x'\n", 0},
		{"the first failure ends it", "echo one\nfalse\necho two\n", "one\n", 1},
		{"a failure in a pipe counts", "false | cat\necho two\n", "", 1},
		{"its own exit code", "exit 7", "", 7},
		{"a message names it and the line", "echo one\n/no/such/program\n", "one\n검사: line 2: /no/such/program: No such file or directory\n", 127},
		{"nothing to read and no terminal", "cat; ! test -t 0; ! test -t 1; ! (: </dev/tty) 2>/dev/null; echo end", "end\n", 0},
		{"no variable of ours", "echo \"[${s-none}]\"", "[none]\n", 0},
		{"no more descriptors", "ls /proc/$BASHPID/fd | sort -n | head -n3 | tr '\\n' ' '; test ! -e /proc/$BASHPID/fd/3", "0 1 2 ", 0},
		{"no secret of the Daemon", "env | grep -c EZ_FIXTURE_SECRET || echo none; echo $TERM $CI", "0\nnone\ndumb\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output, exit := startCommandFixture(t, tc.script, "LANG=C", "LC_ALL=C").end(t)
			if output != tc.want || exit != tc.exit {
				t.Fatalf("got %q, exit %d", output, exit)
			}
		})
	}
}

func TestCommandScriptIsInNoProcessList(t *testing.T) {
	f := startCommandFixture(t, "echo $$ > pid; sleep 30 # hidden-word")
	pid := writtenPID(t, filepath.Join(f.dir, "pid"))
	helper, err := terminalChild(pid)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int{pid, helper.parent} {
		line, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(id), "cmdline"))
		if err != nil || !bytes.Contains(line, []byte("검사")) || bytes.Contains(line, []byte("hidden-word")) {
			t.Fatalf("%d: %q %v", id, line, err)
		}
	}
	if cwd, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "cwd")); err != nil || cwd != f.dir {
		t.Fatalf("it runs in %q, %v", cwd, err)
	}
}

func TestCommandLeavesNoProcess(t *testing.T) {
	// One keeps the output open, one has a session of its own.
	f := startCommandFixture(t, "sleep 300 & echo $! > one\nsetsid sleep 300 >/dev/null 2>&1 & \nsetsid bash -c 'echo $$ > two; exec sleep 300' >/dev/null 2>&1 &\nwhile ! test -s two; do sleep 0.01; done\necho done")
	began := time.Now()
	output, exit := f.end(t)
	if output != "done\n" || exit != 0 {
		t.Fatalf("got %q, exit %d", output, exit)
	}
	for _, name := range []string{"one", "two"} {
		if pid := writtenPID(t, filepath.Join(f.dir, name)); !processGone(pid) {
			t.Errorf("process %s goes on", name)
		}
	}
	if took := time.Since(began); took > commandGrace {
		t.Errorf("it took %v", took)
	}
}

func TestCommandStop(t *testing.T) {
	t.Run("politely", func(t *testing.T) {
		f := startCommandFixture(t, "trap 'echo bye; exit 3' TERM\necho $$ > pid\necho begun\nwhile :; do sleep 0.05; done")
		pid := writtenPID(t, filepath.Join(f.dir, "pid"))
		began := time.Now()
		f.Stop()
		// Between the two bash may say that its sleep was ended as well.
		output, exit := f.end(t)
		if !strings.HasPrefix(output, "begun\n") || !strings.HasSuffix(output, "bye\n") || exit != 3 || !processGone(pid) || time.Since(began) > 2*time.Second {
			t.Fatalf("got %q, exit %d after %v", output, exit, time.Since(began))
		}
	})
	t.Run("by force", func(t *testing.T) {
		f := startCommandFixture(t, "trap '' TERM\necho $$ > pid\nsleep 300")
		pid := writtenPID(t, filepath.Join(f.dir, "pid"))
		began := time.Now()
		f.Stop()
		_, exit := f.end(t)
		if took := time.Since(began); !processGone(pid) || took < commandGrace || took > commandGrace+3*time.Second || exit != 128+int(syscall.SIGKILL) {
			t.Fatalf("exit %d after %v", exit, took)
		}
	})
	t.Run("without the helper", func(t *testing.T) {
		f := startCommandFixture(t, "sleep 300 &\necho $! > left\necho $$ > pid\nwait")
		pid := writtenPID(t, filepath.Join(f.dir, "pid"))
		// Nobody is there to end this one, and it has the output open.
		left := writtenPID(t, filepath.Join(f.dir, "left"))
		defer syscall.Kill(left, syscall.SIGKILL)
		shell, err := terminalChild(pid)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Kill(shell.parent, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		began := time.Now()
		_, _ = io.Copy(io.Discard, f)
		if _, err := f.Wait(); err == nil {
			t.Error("a helper that was killed counts as an end in order")
		}
		if !processGone(pid) || time.Since(began) > commandDrain+2*time.Second {
			t.Errorf("the shell goes on, or it took too long: %v", time.Since(began))
		}
	})
}

func TestCommandWithMuchOutput(t *testing.T) {
	output, exit := startCommandFixture(t, "head -c 5000000 /dev/zero | tr '\\0' x; echo; echo end").end(t)
	if exit != 0 || len(output) != 5000005 || !strings.HasSuffix(output, "x\nend\n") {
		t.Fatalf("%d bytes, exit %d", len(output), exit)
	}
}

func TestShellPath(t *testing.T) {
	dir := t.TempDir()
	shell := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/bash\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	t.Setenv("EZ_TERMINAL_CLEAN_SHELL", "")
	t.Setenv("PATH", "/usr/bin:/bin")

	t.Setenv("SHELL", shell("chatty", "echo welcome\nexport PATH=/opt/tools/bin:relative:/usr/bin:/opt/tools/bin:/bin\n"+`test "$1" = -i && test "$2" = -c && eval "$3"`+"\necho bye\nsleep 300 &\n"))
	var c shellPath
	if got := c.get(context.Background()); got != "/opt/tools/bin:/usr/bin:/bin" {
		t.Errorf("got %q", got)
	}
	// It is not asked again for a while.
	t.Setenv("SHELL", shell("other", `export PATH=/other; eval "$3"`))
	if got := c.get(context.Background()); got != "/opt/tools/bin:/usr/bin:/bin" {
		t.Errorf("then got %q", got)
	}
	c.until = time.Time{}
	if got := c.get(context.Background()); got != "/other" {
		t.Errorf("later got %q", got)
	}

	t.Setenv("SHELL", shell("mute", "exit 1"))
	if got := askShellPath(context.Background()); got != "" {
		t.Errorf("a shell that fails gives %q", got)
	}
	t.Setenv("SHELL", shell("stuck", "sleep 300"))
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if began := time.Now(); askShellPath(ctx) != "" || time.Since(began) > commandGrace {
		t.Errorf("a shell that hangs was waited for %v", time.Since(began))
	}
	t.Setenv("EZ_TERMINAL_CLEAN_SHELL", "1")
	if got := askShellPath(context.Background()); got != "" {
		t.Errorf("a clean shell was asked: %q", got)
	}
}

func TestCancelledShellPathDoesNotHoldTheNextLookup(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("EZ_TERMINAL_CLEAN_SHELL", "")
	t.Setenv("PATH", "/usr/bin:/bin")
	shell := filepath.Join(dir, "stubborn")
	if err := os.WriteFile(shell, []byte("#!/bin/bash\ntrap '' TERM\necho $$ > pid\nexec sleep 300\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	var cache shellPath
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	answer := make(chan string, 1)
	go func() { answer <- cache.get(ctx) }()
	pid := writtenPID(t, filepath.Join(dir, "pid"))
	cancel()
	select {
	case path := <-answer:
		if path != "" {
			t.Errorf("cancelled lookup returned %q", path)
		}
	case <-time.After(commandGrace):
		t.Error("cancellation waited for a shell that ignored SIGTERM")
		<-answer
	}
	next := filepath.Join(dir, "ready")
	if err := os.WriteFile(next, []byte("#!/bin/bash\nexport PATH=/next\neval \"$3\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", next)
	if got := cache.get(t.Context()); got != "/next" {
		t.Errorf("cancelled lookup polluted the cache: %q", got)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(15 * time.Millisecond) {
		if processGone(pid) {
			return
		}
	}
	t.Error("cancelled shell was not reaped")
}
