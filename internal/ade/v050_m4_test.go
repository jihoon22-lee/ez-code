package ade

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestM4WorkspaceFileCreateRenameDelete(t *testing.T) {
	dir := t.TempDir()
	s := newState()
	ws := Workspace{ID: "ws-1", Directory: dir}
	s.projects["p-1"] = Project{ID: "p-1", Name: "P1", Directory: dir, Workspaces: []Workspace{ws}}
	mux := http.NewServeMux()
	s.fileRoutes(mux)

	// Create file in nested directory
	body, _ := json.Marshal(obj{"path": "sub/hello.txt", "kind": "file", "content": "hello v050"})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/workspaces/ws-1/file", bytes.NewReader(body)))
	if rec.Code != 201 {
		t.Fatalf("create file: %d %s", rec.Code, rec.Body.String())
	}
	raw, err := os.ReadFile(filepath.Join(dir, "sub", "hello.txt"))
	if err != nil || string(raw) != "hello v050" {
		t.Fatalf("created file mismatch: %q %v", string(raw), err)
	}

	// Duplicate create -> 409
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/workspaces/ws-1/file", bytes.NewReader(body)))
	if rec.Code != 409 {
		t.Fatalf("expected 409 on duplicate file, got %d", rec.Code)
	}

	// Reject .git path -> 400
	gitBody, _ := json.Marshal(obj{"path": ".git/evil", "kind": "file", "content": "x"})
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/workspaces/ws-1/file", bytes.NewReader(gitBody)))
	if rec.Code != 400 {
		t.Fatalf("expected 400 on .git create, got %d", rec.Code)
	}

	// Rename file
	renBody, _ := json.Marshal(obj{"from": "sub/hello.txt", "to": "sub/renamed.txt"})
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/workspaces/ws-1/rename", bytes.NewReader(renBody)))
	if rec.Code != 200 {
		t.Fatalf("rename file: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "sub", "renamed.txt")); err != nil {
		t.Fatalf("renamed file missing: %v", err)
	}

	// Delete file
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/workspaces/ws-1/file?path=sub/renamed.txt", nil))
	if rec.Code != 204 {
		t.Fatalf("delete file: %d %s", rec.Code, rec.Body.String())
	}
	// Delete now-empty folder
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/workspaces/ws-1/file?path=sub", nil))
	if rec.Code != 204 {
		t.Fatalf("delete empty dir: %d %s", rec.Code, rec.Body.String())
	}
}

func TestM4GitCommitDiffRoute(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("line1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	run("commit", "-m", "initial")
	hash := run("rev-parse", "HEAD")

	s := newState()
	ws := Workspace{ID: "ws-git", Directory: dir}
	s.projects["p-git"] = Project{ID: "p-git", Name: "Git", Directory: dir, Workspaces: []Workspace{ws}}
	mux := http.NewServeMux()
	s.gitRoutes(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/workspaces/ws-git/git/commit/"+hash, nil))
	if rec.Code != 200 {
		t.Fatalf("GET git commit diff: %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Hash string `json:"hash"`
		Diff string `json:"diff"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Hash != hash || !strings.Contains(resp.Diff, "+line1") {
		t.Fatalf("unexpected commit diff response: %+v", resp)
	}

	// Abbreviated 7-char commit hash must also succeed
	shortHash := hash[:7]
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/workspaces/ws-git/git/commit/"+shortHash, nil))
	if rec.Code != 200 {
		t.Fatalf("GET git short commit diff (%s): %d %s", shortHash, rec.Code, rec.Body.String())
	}

	// Invalid hash rejected
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/workspaces/ws-git/git/commit/--exec", nil))
	if rec.Code != 400 {
		t.Fatalf("expected 400 for invalid hash, got %d", rec.Code)
	}
}
