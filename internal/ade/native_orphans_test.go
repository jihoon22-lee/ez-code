//go:build linux

package ade

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// leftGroup is a process group as a killed Daemon would leave it: a leader
// and a worker that ignores SIGTERM, both carrying the profile's environment
// unless marked is false.
type leftGroup struct {
	leader  *exec.Cmd
	worker  int
	profile string
}

func startLeftGroup(t *testing.T, marked bool) leftGroup {
	t.Helper()
	dir := t.TempDir()
	profile := filepath.Join(dir, "profile")
	cmd := exec.Command("/bin/sh", "-c", `/bin/sh -c 'trap "" TERM; echo $$ > worker.tmp; mv worker.tmp worker.pid; exec sleep 60' & exec sleep 60`)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	if marked {
		cmd.Env = append(cmd.Env, string(profileMark(profile)))
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	group := leftGroup{leader: cmd, profile: profile}
	t.Cleanup(func() {
		// Only this test's own group, by the PID it was given at start.
		_ = unix.Kill(-cmd.Process.Pid, unix.SIGKILL)
		_ = cmd.Wait()
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		raw, err := os.ReadFile(filepath.Join(dir, "worker.pid"))
		if err == nil {
			if group.worker, err = strconv.Atoi(strings.TrimSpace(string(raw))); err != nil {
				t.Fatal(err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the worker did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if group.worker == cmd.Process.Pid {
		t.Fatal("the worker must be a process of its own")
	}
	if pgrp, _, ok := procStat(group.worker); !ok || pgrp != cmd.Process.Pid {
		t.Fatalf("worker group = %d (%v), want %d", pgrp, ok, cmd.Process.Pid)
	}
	return group
}

func (g leftGroup) record(t *testing.T) nativeProcess {
	t.Helper()
	_, start, ok := procStat(g.leader.Process.Pid)
	if !ok {
		t.Fatal("the leader is gone")
	}
	return nativeProcess{Provider: "fixture", Profile: g.profile, PID: g.leader.Process.Pid, Start: start}
}

func writeNativeRecord(t *testing.T, root, boot string, processes ...nativeProcess) {
	t.Helper()
	data, err := json.Marshal(nativeRecordFile{Boot: boot, Processes: processes})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, nativeRecordName), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readNativeRecord(t *testing.T, root string) nativeRecordFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, nativeRecordName))
	if err != nil {
		t.Fatal(err)
	}
	var file nativeRecordFile
	if err = json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	return file
}

func alive(pid int) bool {
	_, _, ok := procStat(pid)
	return ok
}

func shortOrphanWaits(t *testing.T) {
	t.Helper()
	term, kill := orphanTermWait, orphanKillWait
	orphanTermWait, orphanKillWait = 300*time.Millisecond, 2*time.Second
	t.Cleanup(func() { orphanTermWait, orphanKillWait = term, kill })
}

func TestProcessesOfAnEarlierDaemonAreEnded(t *testing.T) {
	shortOrphanWaits(t)
	for _, leaderDied := range []bool{false, true} {
		name := "leader running"
		if leaderDied {
			name = "leader gone, worker left"
		}
		t.Run(name, func(t *testing.T) {
			group := startLeftGroup(t, true)
			entry := group.record(t)
			if leaderDied {
				// What Pdeathsig does to a leader that obeys it: the worker stays.
				if err := group.leader.Process.Kill(); err != nil {
					t.Fatal(err)
				}
				_ = group.leader.Wait()
				if !alive(group.worker) {
					t.Fatal("the worker should outlive its leader")
				}
			}
			root := t.TempDir()
			writeNativeRecord(t, root, bootID(), entry)

			records := openNativeRecords(root)

			if alive(group.worker) {
				t.Error("the worker that ignores SIGTERM was left running")
			}
			if !leaderDied {
				// Ended, and only waiting for this test (its parent) to reap it.
				done := make(chan struct{})
				go func() { _ = group.leader.Wait(); close(done) }()
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Error("the leader was left running")
				}
			}
			if left := readNativeRecord(t, root); len(left.Processes) != 0 || left.Boot != bootID() {
				t.Errorf("record after the cleanup = %+v, want an empty one of this boot", left)
			}
			if records == nil || records.path != filepath.Join(root, nativeRecordName) {
				t.Errorf("records = %+v", records)
			}
		})
	}
}

func TestOnlyProvenProcessesAreEnded(t *testing.T) {
	shortOrphanWaits(t)
	t.Run("a group that does not carry the profile", func(t *testing.T) {
		// The recorded PID now names somebody else's process group.
		group := startLeftGroup(t, false)
		root := t.TempDir()
		writeNativeRecord(t, root, bootID(), group.record(t))
		openNativeRecords(root)
		if !alive(group.leader.Process.Pid) || !alive(group.worker) {
			t.Fatal("a process group that is not the Provider's was ended")
		}
	})
	t.Run("a group of another profile", func(t *testing.T) {
		group := startLeftGroup(t, true)
		entry := group.record(t)
		entry.Profile = filepath.Join(t.TempDir(), "another")
		root := t.TempDir()
		writeNativeRecord(t, root, bootID(), entry)
		openNativeRecords(root)
		if !alive(group.leader.Process.Pid) || !alive(group.worker) {
			t.Fatal("a process group of another profile was ended")
		}
	})
	t.Run("a record of another boot", func(t *testing.T) {
		group := startLeftGroup(t, true)
		root := t.TempDir()
		writeNativeRecord(t, root, "another-boot", group.record(t))
		openNativeRecords(root)
		if !alive(group.leader.Process.Pid) || !alive(group.worker) {
			t.Fatal("a record of another boot ended running processes")
		}
		if left := readNativeRecord(t, root); len(left.Processes) != 0 || left.Boot != bootID() {
			t.Errorf("the stale record was kept: %+v", left)
		}
	})
	t.Run("a leader PID that was given to another process", func(t *testing.T) {
		group := startLeftGroup(t, true)
		entry := group.record(t)
		entry.Start += "0"
		root := t.TempDir()
		writeNativeRecord(t, root, bootID(), entry)
		openNativeRecords(root)
		// The whole group: with the leader's PID reused, the group number
		// names other processes, whatever their environment says.
		if !alive(group.leader.Process.Pid) || !alive(group.worker) {
			t.Fatal("the group of a process with the recorded PID but another start time was ended")
		}
	})
	t.Run("an unreadable record", func(t *testing.T) {
		group := startLeftGroup(t, true)
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, nativeRecordName), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		records := openNativeRecords(root)
		if !alive(group.leader.Process.Pid) {
			t.Fatal("an unreadable record ended a process")
		}
		// Replaced by a readable one: the Providers started from now on are
		// recorded, and a later crash can still be cleaned up after.
		records.started("p", "profile", group.leader.Process.Pid)
		raw, err := os.ReadFile(filepath.Join(root, nativeRecordName))
		if err != nil {
			t.Fatal(err)
		}
		var file nativeRecordFile
		if err = json.Unmarshal(raw, &file); err != nil || file.Boot != bootID() || len(file.Processes) != 1 || file.Processes[0].PID != group.leader.Process.Pid {
			t.Fatalf("the record after an unreadable one: %s (%v)", raw, err)
		}
	})
}

func TestNativeProcessIsRecordedUntilItIsReaped(t *testing.T) {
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
	root := t.TempDir()
	records := openNativeRecords(root)
	ctx, cancel := context.WithTimeout(withNativeRecords(t.Context(), records), 10*time.Second)
	defer cancel()

	p, err := startProvider(ctx, Config{ID: "fixture", Protocol: "v2", Executable: launcher, Profile: workspace}, workspace, "http://127.0.0.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	listed := readNativeRecord(t, root).Processes
	if len(listed) != 1 || listed[0].PID != p.pid || listed[0].Provider != "fixture" || listed[0].Profile != workspace || listed[0].Start == "" {
		t.Fatalf("record while running = %+v, want the process %d", listed, p.pid)
	}
	// What the next Daemon would check: the process carries its profile.
	if !carriesProfile(p.pid, workspace) {
		t.Fatal("the started process does not carry the profile it is recorded with")
	}

	cancel()
	select {
	case <-p.exited:
	case <-time.After(8 * time.Second):
		t.Fatal("provider did not exit")
	}
	if listed = readNativeRecord(t, root).Processes; len(listed) != 0 {
		t.Fatalf("record after the process was reaped = %+v, want none", listed)
	}
}

// A Daemon can be killed at any step of starting a Native process. Whatever
// the step, nothing is left running that the next Daemon does not end: a
// process not yet written down never becomes the Native server, and one
// written down is ended by the next Daemon. The stand-in server ignores
// SIGTERM, as a busy server may in effect, so Pdeathsig ends nothing.
func TestADaemonKilledWhileStartingANativeLeavesNothingRunning(t *testing.T) {
	shortOrphanWaits(t)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"started", "recorded", "released"} {
		t.Run(step, func(t *testing.T) {
			dir := t.TempDir()
			root, workspace := filepath.Join(dir, "root"), filepath.Join(dir, "workspace")
			for _, path := range []string{root, filepath.Join(workspace, "config")} {
				if err := os.MkdirAll(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			serve := filepath.Join(dir, "serve")
			script := "#!/bin/sh\ntrap '' TERM\nprintf '%s\\n' \"$$\" > served.tmp && mv served.tmp served\nexec sleep 60\n"
			if err := os.WriteFile(serve, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			daemon := exec.Command(binary, "-test.run", "^TestNativeStartKillFixture$", "--", "killed-daemon", root, workspace, serve, step)
			output, err := daemon.CombinedOutput()
			if status, ok := daemon.ProcessState.Sys().(syscall.WaitStatus); !ok || !status.Signaled() || status.Signal() != syscall.SIGKILL {
				t.Fatalf("the fixture Daemon was not killed once it had %s the process: %v\n%s", step, err, output)
			}
			raw, err := os.ReadFile(filepath.Join(root, "killed.pid"))
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(string(raw))
			if err != nil {
				t.Fatal(err)
			}
			process, err := unix.PidfdOpen(pid, 0)
			// Only a process that carries the profile is the one started.
			left := err == nil && carriesProfile(pid, workspace)
			if err == nil {
				t.Cleanup(func() {
					if left {
						_ = unix.PidfdSendSignal(process, unix.SIGKILL, nil, 0)
					}
					_ = unix.Close(process)
				})
			}
			openNativeRecords(root)
			if left && !pidfdGone(process, 5*time.Second) {
				_, served := os.Stat(filepath.Join(workspace, "served"))
				t.Fatalf("the Native process %d of a Daemon killed once it had %s it is still running after the next Daemon started (it served: %v)", pid, step, served == nil)
			}
			if _, err := os.Stat(filepath.Join(workspace, "served")); step != "released" && err == nil {
				t.Fatalf("the Native server ran although its Daemon was killed once it had %s it, before letting it through", step)
			}
		})
	}
}

// A process that cannot be written down is not let through its gate: the
// start fails with the reason and the server never runs.
func TestANativeProcessThatCannotBeRecordedDoesNotStart(t *testing.T) {
	dir := t.TempDir()
	workspace := filepath.Join(dir, "workspace")
	if err := os.MkdirAll(filepath.Join(workspace, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	serve := filepath.Join(dir, "serve")
	if err := os.WriteFile(serve, []byte("#!/bin/sh\n: > served\nexec sleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Its directory is gone: no record can be written.
	records := &nativeRecords{path: filepath.Join(dir, "gone", nativeRecordName), boot: bootID()}
	_, err := startProvider(withNativeRecords(t.Context(), records), Config{ID: "fixture", Protocol: "v2", Executable: serve, Profile: workspace}, workspace, "http://127.0.0.1", nil)
	if err == nil || !strings.Contains(err.Error(), "could not record the Native process") {
		t.Fatalf("start without a record: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "served")); err == nil {
		t.Fatal("the Native server ran although it could not be written down")
	}
	if len(records.list) != 0 {
		t.Fatalf("the record kept %+v for a process that was not started", records.list)
	}
}

// Through the gate, a server that cannot be executed fails the start as it
// did when it was executed directly: the error names the file and says why,
// so a missing file is still told from other failures.
func TestANativeServerThatCannotBeExecutedFailsTheStartWithTheReason(t *testing.T) {
	dir := t.TempDir()
	workspace := filepath.Join(dir, "workspace")
	if err := os.MkdirAll(filepath.Join(workspace, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, []byte("not a program\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		executable string
		want       error
	}{
		"missing":        {filepath.Join(dir, "missing"), os.ErrNotExist},
		"not executable": {plain, os.ErrPermission},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			records := openNativeRecords(root)
			_, err := startProvider(withNativeRecords(t.Context(), records), Config{ID: "fixture", Protocol: "v2", Executable: c.executable, Profile: workspace}, workspace, "http://127.0.0.1", nil)
			var path *os.PathError
			if !errors.Is(err, c.want) || !errors.As(err, &path) || path.Path != c.executable {
				t.Fatalf("start = %v, want %v for %s", err, c.want, c.executable)
			}
			if listed := readNativeRecord(t, root).Processes; len(listed) != 0 {
				t.Fatalf("record after the failed start = %+v, want none", listed)
			}
		})
	}
}

// TestNativeStartKillFixture is a Daemon killed at one step of a Native
// start: it starts the stand-in server given on its command line, and at the
// step writes the process's PID down and kills itself.
func TestNativeStartKillFixture(t *testing.T) {
	args := flag.Args()
	if len(args) != 5 || args[0] != "killed-daemon" {
		t.Skip("killed Daemon fixture")
	}
	root, workspace, serve, at := args[1], args[2], args[3], args[4]
	// Children inherit an ignored SIGTERM: Pdeathsig changes nothing.
	signal.Ignore(syscall.SIGTERM)
	records := openNativeRecords(root)
	nativeStartStep = func(step string, pid int) {
		if step != at {
			return
		}
		if step == "released" {
			// The server ignores SIGTERM by the time it says it serves.
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
				if _, err := os.Stat(filepath.Join(workspace, "served")); err == nil {
					break
				}
			}
		}
		if err := os.WriteFile(filepath.Join(root, "killed.pid"), []byte(strconv.Itoa(pid)), 0o600); err != nil {
			panic(err)
		}
		_ = unix.Kill(os.Getpid(), unix.SIGKILL)
		select {}
	}
	_, err := startProvider(withNativeRecords(context.Background(), records), Config{ID: "fixture", Protocol: "v2", Executable: serve, Profile: workspace}, workspace, "http://127.0.0.1", nil)
	t.Fatalf("the Daemon was not killed at %q: %v", at, err)
}

// A reaped leader's PID is free again. If a Provider started in that moment
// was given it, crossing out by PID alone would lose the new entry.
func TestReapingCrossesOutOnlyTheReapedProcess(t *testing.T) {
	root := t.TempDir()
	records := openNativeRecords(root)
	records.list = []nativeProcess{
		{Provider: "ended", Profile: "/p/ended", PID: 4242, Start: "100"},
		{Provider: "fresh", Profile: "/p/fresh", PID: 4242, Start: "900"},
	}
	records.reaped(4242, "100")
	listed := readNativeRecord(t, root).Processes
	if len(listed) != 1 || listed[0].Provider != "fresh" {
		t.Fatalf("record after reaping the first holder of the PID = %+v, want only the later one", listed)
	}
	// A process that could not be written down has nothing to cross out.
	records.reaped(4242, "")
	if listed = readNativeRecord(t, root).Processes; len(listed) != 1 {
		t.Fatalf("record after reaping an unrecorded process = %+v, want it unchanged", listed)
	}
}

func TestLeftoverRecordTemporariesAreRemoved(t *testing.T) {
	root := t.TempDir()
	left := filepath.Join(root, nativeRecordName+".123456")
	if err := os.WriteFile(left, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	openNativeRecords(root)
	if _, err := os.Stat(left); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("temporary record file after a Daemon start: %v, want it removed", err)
	}
}

func TestRoleRecordsThatItEndedOnRequest(t *testing.T) {
	t.Setenv("EZ_CODE_INSTANCE_ROOT", t.TempDir())
	NoteEndedOnRequest("gateway")
	raw, err := os.ReadFile(filepath.Join(Root(), "gateway.ended.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got endedRecord
	if err = json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	_, start, _ := procStat(os.Getpid())
	if got.PID != os.Getpid() || got.Start != start || got.Start == "" || got.Boot != bootID() || got.Boot == "" {
		t.Fatalf("ended record = %+v, want this process (%d, start %s) in this boot", got, os.Getpid(), start)
	}
}
