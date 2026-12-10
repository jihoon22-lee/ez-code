package ade

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
