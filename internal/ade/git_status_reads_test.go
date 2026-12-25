package ade

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

func TestGitStatusSharesOnlyAnOverlappingRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var reads gitStatusReads
		key := gitStatusKey{project: "p", workspace: "w", directory: "/work", device: 1, inode: 2}
		wait := make(chan struct{})
		var calls atomic.Int32
		read := func() (gitStatus, error) {
			calls.Add(1)
			<-wait
			return gitStatus{Branch: "first"}, nil
		}
		const n = 100
		seen := make(chan string, n)
		for range n {
			go func() {
				status, err := reads.get(t.Context(), key, read)
				if err != nil {
					t.Error(err)
				}
				seen <- status.Branch
			}()
		}
		synctest.Wait()
		if calls.Load() != 1 {
			t.Errorf("read Git %d times", calls.Load())
		}
		// Do not share across registration boundaries, even at the same inode.
		own := func() (gitStatus, error) { return gitStatus{Branch: "own"}, nil }
		for _, other := range []gitStatusKey{{"q", "w", "/work", 1, 2}, {"p", "other", "/work", 1, 2}, {"p", "w", "/work", 1, 3}} {
			got, err := reads.get(t.Context(), other, own)
			if err != nil || got.Branch != "own" {
				t.Error(got, err)
			}
		}
		// A waiter may go away while the leading read continues.
		ctx, cancel := context.WithCancel(t.Context())
		gone := make(chan error, 1)
		go func() { _, err := reads.get(ctx, key, own); gone <- err }()
		synctest.Wait()
		cancel()
		if err := <-gone; !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
		close(wait)
		for range n {
			if got := <-seen; got != "first" {
				t.Error(got)
			}
		}
		if got, err := reads.get(t.Context(), key, own); err != nil || got.Branch != "own" || len(reads.pending) != 0 {
			t.Error(got, err)
		}
	})
}

func TestGitStatusRetriesAfterFirstCallerLeaves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var reads gitStatusReads
		var key gitStatusKey
		first, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			_, err := reads.get(first, key, func() (gitStatus, error) {
				<-first.Done()
				return gitStatus{}, first.Err()
			})
			if !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		}()
		synctest.Wait()
		done := make(chan gitStatus, 1)
		go func() {
			got, err := reads.get(t.Context(), key, func() (gitStatus, error) { return gitStatus{Available: true}, nil })
			if err != nil {
				t.Error(err)
			}
			done <- got
		}()
		synctest.Wait()
		cancel()
		if got := <-done; !got.Available {
			t.Error("other caller inherited cancellation")
		}
		if _, err := reads.get(first, key, func() (gitStatus, error) { panic("ran a cancelled request") }); !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})
}

func TestGitStatusKeepsTheOpenedDirectory(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "repository")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, dir, "init", "-q")
	fixtureGit(t, dir, "symbolic-ref", "HEAD", "refs/heads/first")
	makeGitFile(t, dir, "local.txt", "original")
	ws := Workspace{ID: "workspace", Directory: dir}
	open := func() (*os.File, gitStatusKey) {
		f, err := openWorkspaceRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		k, err := statusKey("p", ws, f)
		if err != nil {
			t.Fatal(err)
		}
		return f, k
	}
	old, a := open()
	_, same := open()
	if a != same {
		t.Fatal("the same repository was not recognized")
	}
	if err := os.Rename(dir, filepath.Join(base, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	current, b := open()
	if a == b {
		t.Fatal("a directory replacement reused the read")
	}
	result, err := readWorkspaceStatus(t.Context(), old)
	if err != nil || !result.Available || result.Branch != "first" || len(result.Changes) != 1 || result.Changes[0].Path != "local.txt" {
		t.Fatal(result, err)
	}
	other, err := readWorkspaceStatus(t.Context(), current)
	if err != nil || other.Available || other.Changes == nil || other.Staged == nil || other.Unstaged == nil {
		t.Fatal(other, err)
	}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if _, err := readWorkspaceStatus(stopped, old); err == nil {
		t.Fatal("ignored cancellation")
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := statusKey("p", ws, old); err == nil {
		t.Fatal("accepted closed directory")
	}
}
