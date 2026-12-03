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

func TestNativeWorkflowProfileRejectsAdditionalConfig(t *testing.T) {
	profile := t.TempDir()
	config := Config{Protocol: "v1", Version: "1.19.6", Profile: profile}
	env, ready, err := prepareNativeWorkflowTools(config, "/tmp/native-tool-test.sock", strings.Repeat("a", 32))
	if err != nil || !ready || len(env) != 4 {
		t.Fatalf("managed profile availability %v %v", ready, err)
	}
	if err := os.Mkdir(filepath.Join(profile, "config/opencode/plugins"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := verifyNativeWorkflowProfile(config); !errors.Is(err, errReviewProfile) {
		t.Fatalf("unknown plugin dir accepted: %v", err)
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
