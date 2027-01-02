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

// Only the adapter that asks about commands is told who wrote one: OpenCode would
// get a field it does not know.
func TestWhoWroteACommandIsForClaudeCode(t *testing.T) {
	_, p, _, native := followSetup(t)
	p.manageSessions = true
	native.set(func() { native.workspace = p.workspace })
	command := []nativeReference{{Kind: "command", Value: "init", Workspace: p.workspaceID}}
	for _, protocol := range []string{"v2", protocolClaude} {
		for _, typed := range []bool{true, false} {
			p.Protocol = protocol
			body, name, err := p.nativeInput(t.Context(), nativePromptOptions{References: command, Typed: typed})
			if _, told := body["typed"]; err != nil || name != "init" || told != (typed && protocol == protocolClaude) {
				t.Errorf("%s, written by the user: %v: %q %v, %v", protocol, typed, name, body, err)
			}
		}
	}
}
