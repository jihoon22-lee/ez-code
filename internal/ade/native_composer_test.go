package ade

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeFileReferenceScope(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	p := Provider{Config: Config{Protocol: "v2"}, manageSessions: true, workspace: root, workspaceID: "fixture"}
	for _, ref := range []nativeReference{{"file", "link", "fixture"}, {"file", "../outside", "fixture"}, {"file", "data", "other"}} {
		if _, _, err := p.nativeInput(context.Background(), nativePromptOptions{References: []nativeReference{ref}}); !errors.Is(err, errNativeInput) {
			t.Fatalf("unexpected scope result %v", err)
		}
	}
}
