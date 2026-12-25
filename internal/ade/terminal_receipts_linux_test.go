package ade

import (
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestTerminalWaitChecksTheFinalReceiptAndUnblocksIO(t *testing.T) {
	dir := t.TempDir()
	for _, test := range []struct {
		name, reply string
		exit        int
		unknown     bool
	}{
		{"closed before exit", "", -1, true},
		{"bad receipt", "invalid", -1, true},
		{"exit missing", `{"scanned":true}`, -1, true},
		{"exit disagrees", `{"exit":17}`, 17, false},
		{"unconfirmed scan", `{"exit":125,"failure":"cleanup"}`, 125, true},
		{"confirmed empty", `{"exit":125,"failure":"cleanup","scanned":true}`, 125, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			// One helper owns its pipes, sends an initial ready receipt,
			// then exits with status 0 regardless of its final report.
			command := exec.Command("/bin/sh", "-c", `printf '%s\n' '{"ready":true}' "$1" >&6`, "fixture", test.reply)
			command.Env = []string{"HOME=" + dir, "PATH=/usr/bin:/bin"}
			process, err := startWorkspacePTYCommand(Workspace{Directory: dir}, "", 80, 24, command)
			if err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			for range 3 {
				wg.Go(func() {
					code, err := process.Wait()
					if err == nil || code != test.exit {
						t.Errorf("wait = %d %v", code, err)
					}
				})
			}
			wg.Wait()
			if err := process.Cleanup(); errors.Is(err, errTerminalUnconfirmable) != test.unknown || !test.unknown && err != nil {
				t.Errorf("cleanup = %v", err)
			}
			if _, err := process.Read(make([]byte, 1)); err == nil {
				t.Error("reader still attached")
			}
			if _, err := process.Write([]byte("x")); err == nil {
				t.Error("writer still attached")
			}
			if err := process.Resize(80, 25); err == nil {
				t.Error("resized a closed terminal")
			}
			if err := process.Close(); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestTerminalStartupRefusals(t *testing.T) {
	root := t.TempDir()
	ws := Workspace{Directory: root}
	// Invalid geometry and directories must fail before trying to run
	// the test binary as a helper.
	if _, err := startWorkspacePTY(ws, "", 0, 80); err == nil {
		t.Error("accepted zero columns")
	}
	if _, err := startWorkspacePTY(ws, "../elsewhere", 80, 24); !errors.Is(err, errTerminalCwd) {
		t.Errorf("cwd = %v", err)
	}
	if _, err := startWorkspacePTY(Workspace{Directory: filepath.Join(root, "missing")}, "", 80, 24); err == nil {
		t.Error("accepted missing root")
	}
	for _, c := range []*exec.Cmd{exec.Command(filepath.Join(root, "missing")), exec.Command("/bin/true")} {
		c.Env = []string{"HOME=" + root, "PATH=/usr/bin:/bin"}
		if _, err := startWorkspacePTYCommand(ws, "", 80, 24, c); err == nil {
			t.Error("published a helper without a ready reply")
		}
	}
	if got := terminalShellExit(nil); got != 125 {
		t.Errorf("unknown exit = %d", got)
	}
}

func TestTerminalStopWaitsForItsOwnShell(t *testing.T) {
	for _, ignore := range []bool{false, true} {
		t.Run(map[bool]string{false: "normal", true: "unresponsive"}[ignore], func(t *testing.T) {
			script := "trap 'exit 23' TERM; echo ready; while :; do read x || :; done"
			if ignore {
				script = "trap '' TERM; echo ready; exec /bin/sleep 30"
			}
			shell := exec.Command("/bin/sh", "-c", script)
			shell.Env = []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin"}
			pipe, err := shell.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			input, err := shell.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer input.Close()
			if err := shell.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if shell.ProcessState == nil {
					_ = shell.Process.Kill()
					_ = shell.Wait()
				}
			})
			if _, err := io.ReadFull(pipe, make([]byte, len("ready\n"))); err != nil {
				t.Fatal(err)
			}
			// The pidfd identifies precisely this unreaped child. No PID
			// lookup is used for signalling, even if the shell exits early.
			fd, err := unix.PidfdOpen(shell.Process.Pid, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer unix.Close(fd)
			done := make(chan struct{})
			go func() { _ = shell.Wait(); close(done) }()
			err = stopTerminalShell(done, fd)
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				_ = shell.Process.Kill()
				<-done
				t.Fatal("did not reap shell")
			}
			want := 23
			if ignore {
				want = 128 + int(unix.SIGKILL)
			}
			if got := terminalShellExit(shell.ProcessState); err != nil || got != want {
				t.Fatalf("exit %d, want %d: %v", got, want, err)
			}
		})
	}
}
