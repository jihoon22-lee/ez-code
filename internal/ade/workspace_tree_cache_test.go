package ade

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkspaceTreeCacheInvalidatesSurgicallyAndCapsEntries(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"alpha", "beta"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0755); err != nil {
			t.Fatal(err)
		}
		for i := range 5 {
			if err := os.WriteFile(filepath.Join(dir, sub, fmt.Sprintf("f%d.txt", i)), []byte("hi"), 0644); err != nil {
				t.Fatal(err)
			}
		}
	}

	ws := Workspace{ID: "ws1", Directory: dir}
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	cache := newWorkspaceTreeCache(workspaceTreeCacheMaxEntries)
	aEntries, next, err := workspaceTreeCached(cache, ws, root, "alpha", nil)
	if err != nil || next != nil || len(aEntries) != 5 {
		t.Fatalf("alpha read: len=%d next=%v err=%v", len(aEntries), next, err)
	}
	bEntries, next, err := workspaceTreeCached(cache, ws, root, "beta", nil)
	if err != nil || next != nil || len(bEntries) != 5 {
		t.Fatalf("beta read: len=%d next=%v err=%v", len(bEntries), next, err)
	}
	if dirs, total := cache.stats(); dirs != 2 || total != 10 {
		t.Fatalf("unexpected cache stats: dirs=%d total=%d", dirs, total)
	}

	// Surgical invalidation of alpha/f0.txt removes only alpha, keeping beta cached.
	cache.invalidatePaths("ws1", []string{"alpha/f0.txt"})
	if dirs, total := cache.stats(); dirs != 1 || total != 5 {
		t.Fatalf("surgical invalidation failed: dirs=%d total=%d", dirs, total)
	}

	// Creating a file on disk invalidates automatically via directory stamp check
	// even if fsnotify hasn't fired yet.
	if err := os.WriteFile(filepath.Join(dir, "beta", "new.txt"), []byte("new"), 0644); err != nil {
		t.Fatal(err)
	}
	bUpdated, _, err := workspaceTreeCached(cache, ws, root, "beta", nil)
	if err != nil || len(bUpdated) != 6 {
		t.Fatalf("stamp-based fresh read failed: len=%d err=%v", len(bUpdated), err)
	}

	// Verify entry budget eviction on tight cache cap.
	tiny := newWorkspaceTreeCache(8)
	_, _, _ = workspaceTreeCached(tiny, ws, root, "alpha", nil)
	_, _, _ = workspaceTreeCached(tiny, ws, root, "beta", nil)
	if _, total := tiny.stats(); total > 8 {
		t.Fatalf("cache exceeded maxEntries=8: total=%d", total)
	}
}

func TestWorkspaceTreeCache10000FilesLatency(t *testing.T) {
	dir := t.TempDir()
	// 100 directories x 100 files = 10,000 files.
	for d := range 100 {
		sub := filepath.Join(dir, fmt.Sprintf("pkg_%03d", d))
		if err := os.MkdirAll(sub, 0755); err != nil {
			t.Fatal(err)
		}
		for f := range 100 {
			p := filepath.Join(sub, fmt.Sprintf("file_%03d.go", f))
			if err := os.WriteFile(p, nil, 0644); err != nil {
				t.Fatal(err)
			}
		}
	}

	ws := Workspace{ID: "ws10k", Directory: dir}
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	cache := newWorkspaceTreeCache(workspaceTreeCacheMaxEntries)
	coldStart := time.Now()
	files, partial, err := workspaceFlatFilesCached(context.Background(), cache, ws, root)
	coldDur := time.Since(coldStart)
	if err != nil || partial || len(files) != 10000 {
		t.Fatalf("cold 10k scan: len=%d partial=%v err=%v", len(files), partial, err)
	}

	warmStart := time.Now()
	files2, partial2, err := workspaceFlatFilesCached(context.Background(), cache, ws, root)
	warmDur := time.Since(warmStart)
	if err != nil || partial2 || len(files2) != 10000 {
		t.Fatalf("warm 10k scan: len=%d partial=%v err=%v", len(files2), partial2, err)
	}
	t.Logf("10,000-file workspace tree cache: cold=%v warm=%v", coldDur, warmDur)
	if warmDur > 100*time.Millisecond {
		t.Fatalf("warm 10k tree read %v exceeds 100ms target", warmDur)
	}
}
