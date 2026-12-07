package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	ctx := context.Background()
	run := func(args ...string) {
		t.Helper()
		extraEnv := []string{
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@local",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@local",
		}
		if _, err := gitCommand(ctx, dir, 64<<10, extraEnv, args...); err != nil {
			t.Fatalf("git %v failed: %v", args, err)
		}
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\n\nfunc a() int { return 1 }\n\nfunc b() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("keep-v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-m", "initial")
	return dir
}

func TestV060M4CheckpointCaptureAndRestorePreservesRealIndex(t *testing.T) {
	dir := initTestGitRepo(t)
	ctx := context.Background()

	// Stage an unrelated file in the user's real index before checkpoint capture
	if err := os.WriteFile(filepath.Join(dir, "staged.txt"), []byte("staged-content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readGit(ctx, dir, 16<<10, "add", "staged.txt"); err != nil {
		t.Fatal(err)
	}
	// Ignore an already tracked file. It still belongs in the checkpoint.
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("keep.txt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// Modify keep.txt (unstaged) before checkpoint
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("keep-before-turn\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	notes := filepath.Join(dir, "untracked-notes.txt")
	if err := os.WriteFile(notes, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	oid, err := captureWorkspaceTree(ctx, dir)
	if err != nil || !validGitOID(oid) {
		t.Fatalf("captureWorkspaceTree failed: oid=%q err=%v", oid, err)
	}

	// Verify real index was NOT polluted by keep.txt (only staged.txt should be cached)
	cached, err := readGit(ctx, dir, 16<<10, "diff", "--cached", "--name-only")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(cached)) != "staged.txt" {
		t.Fatalf("real index mutated by captureWorkspaceTree: got %q", string(cached))
	}

	// Simulate an agent turn: edit app.go, delete keep.txt, add newfile.txt
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\n// broken\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "keep.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "newfile.txt"), []byte("agent created\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(notes, []byte("after"), 0600); err != nil {
		t.Fatal(err)
	}
	// Restore checkpoint
	if err := restoreWorkspaceTree(ctx, dir, oid, true); err != nil {
		t.Fatalf("restoreWorkspaceTree failed: %v", err)
	}

	if b, err := os.ReadFile(notes); err != nil || string(b) != "before" {
		t.Fatalf("pre-existing untracked notes lost: %q, %v", b, err)
	}
	gotKeep, err := os.ReadFile(filepath.Join(dir, "keep.txt"))
	if err != nil || string(gotKeep) != "keep-before-turn\n" {
		t.Fatalf("keep.txt not restored: content=%q err=%v", string(gotKeep), err)
	}
	gotApp, err := os.ReadFile(filepath.Join(dir, "app.go"))
	if err != nil || !strings.Contains(string(gotApp), "func a() int { return 1 }") {
		t.Fatalf("app.go not restored: content=%q err=%v", string(gotApp), err)
	}
	if _, err := os.Stat(filepath.Join(dir, "newfile.txt")); !os.IsNotExist(err) {
		t.Fatalf("newfile.txt should have been removed by checkpoint restore, err=%v", err)
	}
	// Real index should still only contain staged.txt
	cachedAfter, err := readGit(ctx, dir, 16<<10, "diff", "--cached", "--name-only")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(cachedAfter)) != "staged.txt" {
		t.Fatalf("real index mutated by restoreWorkspaceTree: got %q", string(cachedAfter))
	}
}

func TestLegacyCheckpointLeavesOmittedTrackedIgnoredFileIntact(t *testing.T) {
	dir := initTestGitRepo(t)
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("keep.txt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// Recreate the tree format written by v0.6.1 using its empty index.
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(t.TempDir(), "index")}
	if _, err := gitCommand(ctx, dir, 1024, env, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	tree, err := gitCommand(ctx, dir, 128, env, "write-tree")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("outside old snapshot"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := restoreWorkspaceTree(ctx, dir, strings.TrimSpace(string(tree)), false); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "keep.txt")); err != nil || string(got) != "outside old snapshot" {
		t.Fatalf("old checkpoint changed omitted file: %q, %v", got, err)
	}
}

func TestCheckpointLeavesParentRepositoryOutsideWorkspaceAlone(t *testing.T) {
	dir := initTestGitRepo(t)
	sub := filepath.Join(dir, "registered")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if oid, err := captureWorkspaceTree(ctx, sub); err != nil || oid != "" {
		t.Fatalf("unexpected subdirectory checkpoint %q, %v", oid, err)
	}
	tree, err := readGit(ctx, dir, 128, "rev-parse", "HEAD^{tree}")
	if err != nil {
		t.Fatal(err)
	}
	if err := restoreWorkspaceTree(ctx, sub, strings.TrimSpace(string(tree)), true); err == nil {
		t.Fatal("accepted a repository-wide restore from a registered subdirectory")
	}
}

func TestV060M4GitHunkStageUnstageAndCommitMessage(t *testing.T) {
	dir := initTestGitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\n\nfunc a() int { return 10 }\n\nfunc b() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	s := newState()
	ws := Workspace{ID: "ws-1", Directory: dir}
	s.projects["proj-1"] = Project{ID: "proj-1", Name: "test", Directory: dir, Workspaces: []Workspace{ws}}
	mux := http.NewServeMux()
	s.gitRoutes(mux)

	// Fetch unstaged diff
	req := httptest.NewRequest("GET", "/api/workspaces/ws-1/diff?path=app.go&side=unstaged", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET diff failed: %d %s", rec.Code, rec.Body.String())
	}
	var diffResp gitDiff
	if err := json.Unmarshal(rec.Body.Bytes(), &diffResp); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diffResp.Diff, "+func a() int { return 10 }") {
		t.Fatalf("unexpected diff: %s", diffResp.Diff)
	}

	// Stage hunk
	body, _ := json.Marshal(obj{"action": "stage", "patch": diffResp.Diff})
	req = httptest.NewRequest("POST", "/api/workspaces/ws-1/git/hunk", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("POST hunk stage failed: %d %s", rec.Code, rec.Body.String())
	}

	// Generate commit message
	req = httptest.NewRequest("POST", "/api/workspaces/ws-1/git/commit-message", bytes.NewReader([]byte("{}")))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("POST commit-message failed: %d %s", rec.Code, rec.Body.String())
	}
	var msgResp struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &msgResp); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msgResp.Message, "app.go") {
		t.Fatalf("expected app.go in generated commit message, got %q", msgResp.Message)
	}

	// Unstage hunk
	body, _ = json.Marshal(obj{"action": "unstage", "patch": diffResp.Diff})
	req = httptest.NewRequest("POST", "/api/workspaces/ws-1/git/hunk", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("POST hunk unstage failed: %d %s", rec.Code, rec.Body.String())
	}
}
