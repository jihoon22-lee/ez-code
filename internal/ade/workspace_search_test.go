package ade

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceNameSearchStaysInsideWorkspace(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"src", ".git"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, sub, "result.ts"), []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "result-link")); err != nil {
		t.Fatal(err)
	}
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	matches, partial, err := workspaceNameMatches(context.Background(), root, "RESULT")
	if err != nil || partial || len(matches) != 1 || matches[0].Path != "src/result.ts" {
		t.Fatalf("unexpected search: %v %v %v", matches, partial, err)
	}
}
