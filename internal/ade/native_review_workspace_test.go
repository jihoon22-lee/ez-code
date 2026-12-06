package ade

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScopedNativeReviewReadListAndSearch(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	for path, text := range map[string]string{
		filepath.Join(root, "sample.txt"): "line one\nReviewable Sentinel",
		filepath.Join(root, ".git"):       "Outside Sentinel",
		outside:                           "Outside Sentinel",
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	w := Workspace{Directory: root}
	for _, in := range []nativeReviewRequest{
		{Operation: "read", Path: "sample.txt"},
		{Operation: "list"},
		{Operation: "search", Query: "rEvIeWaBlE sEnTiNeL"},
	} {
		result, err := runNativeWorkspaceReview(context.Background(), w, in)
		if err != nil || !strings.Contains(result, "sample.txt") || strings.Contains(result, "escape") || strings.Contains(result, ".git") {
			t.Fatalf("%s: %q %v", in.Operation, result, err)
		}
		if in.Operation != "list" && !strings.Contains(result, "Reviewable Sentinel") {
			t.Fatalf("%s: missed literal text in %q", in.Operation, result)
		}
	}
	for _, path := range []string{".git", "escape", "../secret.txt", outside} {
		if _, err := runNativeWorkspaceReview(context.Background(), w, nativeReviewRequest{Operation: "read", Path: path}); !errors.Is(err, errReviewInput) && !errors.Is(err, errReviewScope) {
			t.Fatalf("read %q: %v", path, err)
		}
	}
}

func TestNativeWorkflowProfileSupportsV2CustomConfigAndRespectsDisabledPolicy(t *testing.T) {
	profile := t.TempDir()
	config := Config{Protocol: "v2", Version: "2.4.3", Profile: profile, NativeConfig: "/custom/opencode.json", Management: "external"}
	env, ready, err := prepareNativeWorkflowTools(config, "/tmp/native-tool-test.sock", strings.Repeat("a", 32))
	if err != nil || !ready || len(env) != 4 {
		t.Fatalf("v2 custom profile availability %v %v (env=%d)", ready, err, len(env))
	}
	disabled := config
	disabled.PluginPolicy = "disabled"
	if err := verifyNativeWorkflowProfile(disabled); !errors.Is(err, errReviewProfile) {
		t.Fatalf("disabled plugin policy accepted: %v", err)
	}
}

func TestWorkflowReviewPinsOriginalWorkspaceIdentity(t *testing.T) {
	parent := t.TempDir()
	workspace := filepath.Join(parent, "workspace")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	provider := &Provider{
		Config:    Config{ID: "provider-v2", Protocol: "v2", Profile: t.TempDir()},
		workspace: workspace, workspaceID: "workspace", projectID: "project", epoch: "epoch",
	}
	binding, err := provider.handoffBinding()
	if err != nil {
		t.Fatal(err)
	}
	target := nativeHandoffTarget{Binding: binding}
	root, err := provider.pinWorkflowReviewRoot(target)
	if err != nil {
		t.Fatal(err)
	}
	root.Close()
	if err := os.Rename(workspace, workspace+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	if reopened, err := provider.pinWorkflowReviewRoot(target); !errors.Is(err, errHandoffScope) {
		if reopened != nil {
			reopened.Close()
		}
		t.Fatalf("replaced workspace accepted: %v", err)
	}
}
