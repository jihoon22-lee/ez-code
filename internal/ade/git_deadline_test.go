package ade

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// hangGitConfig replaces the repository's config file with a named pipe.
// Every Git command in the repository then blocks reading it, as on a
// filesystem that stops answering. The pipe is opened for writing at the end
// of the test so a command started without a deadline can finish.
func hangGitConfig(t *testing.T, dir string) {
	t.Helper()
	config := filepath.Join(dir, ".git", "config")
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(config, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for range 50 {
			// Non-blocking: succeeds only while a reader waits on the pipe.
			f, err := os.OpenFile(config, os.O_WRONLY|unix.O_NONBLOCK, 0)
			if err != nil {
				return
			}
			f.Close()
			time.Sleep(20 * time.Millisecond)
		}
	})
}

// within runs fn and fails the test when it has not returned after limit.
// fn must not use t: it may still run after the test has failed.
func within(t *testing.T, limit time.Duration, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("%s did not return within %v: a Git command runs without a deadline", what, limit)
	}
}

func TestCommonGitDirectoryHasADeadline(t *testing.T) {
	dir := initTestGitRepo(t)
	hangGitConfig(t, dir)
	var got string
	within(t, gitReadTimeout+5*time.Second, "commonGitDirectory", func() { got = commonGitDirectory(dir) })
	if got != "" {
		t.Fatalf("commonGitDirectory of a hung repository = %q", got)
	}
}

// The checkpoint list holds the project lock and checkpointMu while it
// brings the refs up to date; a hung Git must not keep them.
func TestCheckpointListHasADeadlineAndReleasesTheLock(t *testing.T) {
	f := newCheckpointFixture(t)
	f.write("notes.txt", "first")
	f.checkpoint("msg_1", "first prompt")
	hangGitConfig(t, f.dir)
	rec := httptest.NewRecorder()
	within(t, checkpointGitTimeout+5*time.Second, "checkpoint list", func() {
		f.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/sessions/"+f.row.Key+"/checkpoints", nil))
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("checkpoint list = %d: %s", rec.Code, rec.Body)
	}
	lock := f.s.projectLock(f.row.Project)
	if !lock.TryLock() {
		t.Fatal("the checkpoint list kept the project lock")
	}
	lock.Unlock()
	if !f.s.checkpointMu.TryLock() {
		t.Fatal("the checkpoint list kept checkpointMu")
	}
	f.s.checkpointMu.Unlock()
}

// commonGitDirectory runs the fixed Git of the shared wrapper, not whatever
// "git" comes first on the Daemon's PATH.
func TestCommonGitDirectoryRunsTheFixedGit(t *testing.T) {
	dir := initTestGitRepo(t)
	bin := t.TempDir()
	marker := filepath.Join(bin, "ran")
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\ntouch '"+marker+"'\nexec /usr/bin/git \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	if commonGitDirectory(dir) == "" {
		t.Fatal("no common Git directory")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("commonGitDirectory ran the git found on PATH instead of /usr/bin/git")
	}
}

// A deadline that kills Git must also end the wait for its output when a
// program Git started still holds the pipe; otherwise the caller, and the
// lock it holds, wait for that program instead.
func TestGitDeadlineIsNotHeldByAChildOfGit(t *testing.T) {
	dir := initTestGitRepo(t)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	within(t, gitReadTimeout, "a Git command whose child outlives it", func() {
		_, _ = readGit(ctx, dir, 1024, "-c", "alias.hang=!sleep 20", "hang")
	})
}

// A wrapper whose child inherited stdout must not keep the version probe, and
// the provider locks held around it, past the probe's deadline.
func TestVersionProbeIsNotHeldByAChildOfTheExecutable(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "sleep.pid")
	executable := filepath.Join(dir, "opencode")
	script := "#!/bin/sh\nsleep 60 &\necho $! > '" + pidFile + "'\nwait\n"
	if err := os.WriteFile(executable, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Only the sleep this test started, by the PID it recorded.
		if raw, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && pid > 0 {
				_ = unix.Kill(pid, unix.SIGKILL)
			}
		}
	})
	previous := versionProbeTimeout
	versionProbeTimeout = 300 * time.Millisecond
	t.Cleanup(func() { versionProbeTimeout = previous })
	done := make(chan string, 1)
	go func() { done <- detectOpenCodeVersion(context.Background(), executable) }()
	select {
	case got := <-done:
		if got != "" {
			t.Fatalf("a probe that ran out of time reported version %q", got)
		}
	case <-time.After(versionProbeTimeout + 2*time.Second):
		t.Fatal("the version probe waited for a child that kept its output open")
	}
}

// A wrapper that printed its version and ended has answered, whatever a child
// it left behind still holds open.
func TestVersionProbeTakesTheAnswerOfAnExecutableThatLeftAChild(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "sleep.pid")
	executable := filepath.Join(dir, "opencode")
	script := "#!/bin/sh\necho 2.4.3\nsleep 60 &\necho $! > '" + pidFile + "'\n"
	if err := os.WriteFile(executable, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Only the sleep this test started, by the PID it recorded.
		if raw, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && pid > 0 {
				_ = unix.Kill(pid, unix.SIGKILL)
			}
		}
	})
	done := make(chan string, 1)
	go func() { done <- detectOpenCodeVersion(context.Background(), executable) }()
	select {
	case got := <-done:
		if got != "2.4.3" {
			t.Fatalf("the probe reported %q for an executable that printed 2.4.3", got)
		}
	case <-time.After(versionProbeWaitDelay + 2*time.Second):
		t.Fatal("the version probe waited for a child that kept its output open")
	}
}

// OpenCode makes folders and writes a log under its home even for --version.
// The probe gives it a private home of its own, removed afterwards, and
// leaves nothing in the temporary directory that other users share.
func TestVersionProbeUsesAPrivateHomeAndLeavesNothingBehind(t *testing.T) {
	shared := t.TempDir()
	t.Setenv("TMPDIR", shared)
	dir := t.TempDir()
	seen := filepath.Join(dir, "seen")
	executable := filepath.Join(dir, "opencode")
	script := "#!/bin/sh\n" +
		"mkdir -p \"$HOME/.local/share/opencode/log\" && : > \"$HOME/.local/share/opencode/log/opencode.log\"\n" +
		"printf '%s\\n%s\\n' \"$HOME\" \"$TMPDIR\" > '" + seen + "'\n" +
		"stat -c %a \"$HOME\" >> '" + seen + "'\n" +
		"echo 2.4.3\n"
	if err := os.WriteFile(executable, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := detectOpenCodeVersion(context.Background(), executable); got != "2.4.3" {
		t.Fatalf("the probe reported %q for an executable that printed 2.4.3", got)
	}
	raw, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 {
		t.Fatalf("the executable recorded %q", raw)
	}
	home, tmp, mode := lines[0], lines[1], lines[2]
	if filepath.Clean(home) == filepath.Clean(shared) {
		t.Errorf("the probe ran with the shared temporary directory %s as its home", shared)
	}
	if tmp != home {
		t.Errorf("the probe's temporary directory is %s, not its own home %s", tmp, home)
	}
	if mode != "700" {
		t.Errorf("the probe's home has mode %s, want 700", mode)
	}
	entries, err := os.ReadDir(shared)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		t.Errorf("the probe left %s in the temporary directory", entry.Name())
	}
}

// A capture that runs out of time is recorded as such, not taken for a
// Workspace that is no Git repository.
func TestTimedOutCheckpointCaptureIsRecorded(t *testing.T) {
	f := newCheckpointFixture(t)
	hangGitConfig(t, f.dir)
	within(t, checkpointGitTimeout+5*time.Second, "checkpoint capture", func() {
		f.s.recordTurnCheckpoint(t.Context(), f.row, "msg_1", "first prompt")
	})
	failures, err := f.s.checkpointFailures(f.row.Key)
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 1 || failures[0].MessageID != "msg_1" || failures[0].Unavailable != "체크포인트를 저장하지 못했습니다: Git이 4초 안에 끝나지 않았습니다" {
		t.Fatalf("failures = %+v", failures)
	}
}
