package ade

import (
	"path/filepath"
	"testing"
)

// A fresh instance root lists no Project, with or without the test model:
// the all-projects screen of a new root is empty until one is registered.
// The test model still starts Native in its own folder.
func TestAFreshRootStartsWithoutAProject(t *testing.T) {
	for _, testModel := range []bool{false, true} {
		root := t.TempDir()
		registry, projects, serveDir, err := openDaemonRegistry(root, testModel)
		if err != nil {
			t.Fatal(err)
		}
		registry.db.Close()
		if len(projects) != 0 {
			t.Errorf("test model %t: a fresh root lists %d Projects: %+v", testModel, len(projects), projects)
		}
		want := ""
		if testModel {
			want = filepath.Join(root, "test-workspaces/demo")
		}
		if serveDir != want {
			t.Errorf("test model %t: Native starts in %q, want %q", testModel, serveDir, want)
		}
	}
}
