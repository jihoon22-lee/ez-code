package ade

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestWatcherKeepsRecentDeepAndSharedRegistrations(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 60; i++ {
		if err := os.MkdirAll(filepath.Join(root, fmt.Sprintf("dir-%02d/deep", i)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	s := newState()
	w, err := newWorkspaceWatcher(s)
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()
	a := Workspace{ID: "outer", Directory: root}
	b := Workspace{ID: "nested", Directory: filepath.Join(root, "dir-59")}
	w.sync([]Project{{Workspaces: []Workspace{a, b}}})
	for i := 0; i < 60; i++ {
		w.observe(a, fmt.Sprintf("dir-%02d/deep", i))
	}
	target := filepath.Join(b.Directory, "deep")
	owns := func(id, dir string) bool { w.mu.Lock(); defer w.mu.Unlock(); _, ok := w.byPath[dir][id]; return ok }
	if !owns(a.ID, target) || !owns(b.ID, target) || owns(a.ID, filepath.Join(root, "dir-00/deep")) {
		t.Fatal("watched directory selection")
	}
	w.sync([]Project{{Workspaces: []Workspace{b}}})
	if owns(a.ID, target) || !owns(b.ID, target) {
		t.Fatal("shared watch lost on detach")
	}
	w.sync(nil)
	if len(w.watcher.WatchList()) != 0 {
		t.Fatal("watches retained after detach")
	}
}
