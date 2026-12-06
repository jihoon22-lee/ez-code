//go:build linux

package ade

import (
	"context"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestProviderProcessGroupCleanup(t *testing.T) {
	for _, scenario := range []struct {
		name       string
		unexpected bool
	}{
		{name: "cancellation"},
		{name: "unexpected exit", unexpected: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			workspace := t.TempDir()
			if err := os.Mkdir(filepath.Join(workspace, "config"), 0700); err != nil {
				t.Fatal(err)
			}
			binary, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			if err = os.Symlink(binary, filepath.Join(workspace, "fixture")); err != nil {
				t.Fatal(err)
			}
			launcher := filepath.Join(workspace, "serve")
			if err = os.WriteFile(launcher, []byte("#!/bin/sh\nexec ./fixture -test.run '^TestProviderProcessFixture$' -- \"$@\"\n"), 0700); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			p, err := startProvider(ctx, Config{ID: "fixture", Protocol: "v2", Executable: launcher, Profile: workspace}, workspace, "http://127.0.0.1", nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				select {
				case <-p.exited:
				case <-time.After(5 * time.Second):
					t.Error("provider leader was not reaped")
				}
			})

			data, err := os.ReadFile(filepath.Join(workspace, "worker.pid"))
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil || pid <= 0 {
				t.Fatalf("invalid fixture worker PID %q", data)
			}
			group, err := unix.Getpgid(pid)
			if err != nil || group != p.pid {
				t.Fatalf("fixture worker process group = %d, want %d: %v", group, p.pid, err)
			}
			worker := testPIDFD(t, pid)
			t.Cleanup(func() { _ = unix.PidfdSendSignal(worker, unix.SIGKILL, nil, 0) })
			fds := []unix.PollFd{{Fd: int32(worker), Events: unix.POLLIN}}
			if n, err := unix.Poll(fds, 0); err != nil || n != 0 {
				t.Fatalf("fixture worker should be alive before termination: %d, %v", n, err)
			}

			if scenario.unexpected {
				leader := testPIDFD(t, p.pid)
				if err = unix.PidfdSendSignal(leader, unix.SIGKILL, nil, 0); err != nil {
					t.Fatal(err)
				}
			} else {
				cancel()
			}
			select {
			case <-p.exited:
			case <-time.After(5 * time.Second):
				t.Fatal("provider did not exit")
			}
			n, err := unix.Poll(fds, 2000)
			for errors.Is(err, unix.EINTR) {
				n, err = unix.Poll(fds, 2000)
			}
			if err != nil || n != 1 || fds[0].Revents&unix.POLLIN == 0 {
				t.Fatalf("provider worker survived: poll returned %d, %v", n, err)
			}
		})
	}
}

func testPIDFD(t *testing.T, pid int) int {
	t.Helper()
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	return fd
}

func TestProviderProcessFixture(t *testing.T) {
	args := flag.Args()
	if len(args) != 5 || args[0] != "serve" {
		t.Skip("provider process fixture")
	}
	// The worker ignores a graceful stop and outlives the leader unless the
	// provider cleans up its process group. It registers only after setting TERM.
	worker := exec.Command("/bin/sh", "-c", `trap '' TERM; printf '%s\n' "$$" > worker.pid.tmp; mv worker.pid.tmp worker.pid; exec sleep 30`)
	if err := worker.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = worker.Wait() }()
	for {
		if _, err := os.Stat("worker.pid"); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/info", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":{"version":"2.4.3"}}`)
	})
	t.Fatal(http.ListenAndServe(net.JoinHostPort("127.0.0.1", args[4]), mux))
}
