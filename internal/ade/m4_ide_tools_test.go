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
	"time"

	"github.com/coder/websocket"
)

func TestM4WorkspaceFileWriteAndSearch(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "node_modules", "pkg"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "hello.ts"), []byte("export const greet = 'hello-world';\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "node_modules", "pkg", "ignored.ts"), []byte("hello-world-ignored\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "escape.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "src", "link.txt")); err != nil {
		t.Fatal(err)
	}

	s := newState()
	s.projects["p1"] = Project{
		ID:         "p1",
		Name:       "p1",
		Directory:  dir,
		Workspaces: []Workspace{{ID: "w1", Directory: dir}},
	}
	mux := http.NewServeMux()
	s.fileRoutes(mux)

	// 1. Read file and capture ETag
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/workspaces/w1/file?path=src/hello.ts", nil))
	if rec.Code != 200 {
		t.Fatalf("GET file: %d %s", rec.Code, rec.Body.String())
	}
	var loaded struct {
		Content string `json:"content"`
		ETag    string `json:"etag"`
		Binary  bool   `json:"binary"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &loaded); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(loaded.Content, "hello-world") || loaded.ETag == "" || loaded.Binary {
		t.Fatalf("unexpected loaded file: %+v", loaded)
	}

	// 2. Write with valid ETag succeeds
	body := `{"path":"src/hello.ts","content":"export const greet = 'updated-v040';\n","etag":"` + loaded.ETag + `"}`
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/workspaces/w1/file", strings.NewReader(body)))
	if rec.Code != 200 {
		t.Fatalf("PUT file: %d %s", rec.Code, rec.Body.String())
	}

	// 3. Write with stale ETag returns 409 Conflict
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/workspaces/w1/file", strings.NewReader(body)))
	if rec.Code != 409 {
		t.Fatalf("expected 409 for stale ETag, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Reject .git writes and symlinks
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/workspaces/w1/file", strings.NewReader(`{"path":".git/config","content":"bad"}`)))
	if rec.Code != 403 {
		t.Fatalf("expected 403 for .git write, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/workspaces/w1/file", strings.NewReader(`{"path":"src/link.txt","content":"bad"}`)))
	if rec.Code != 400 {
		t.Fatalf("expected 400 for symlink write, got %d", rec.Code)
	}

	// 5. Flat file list and search skip node_modules
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/workspaces/w1/files?limit=50", nil))
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "node_modules") || !strings.Contains(rec.Body.String(), "src/hello.ts") {
		t.Fatalf("unexpected /files response: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/workspaces/w1/search?mode=text&q=updated-v040", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "src/hello.ts") {
		t.Fatalf("unexpected /search text response: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/workspaces/w1/search?mode=text&q=hello-world-ignored", nil))
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "node_modules") {
		t.Fatalf("search should skip node_modules: %d %s", rec.Code, rec.Body.String())
	}
}

func TestM4GitOpsCommitCheckoutDiscard(t *testing.T) {
	dir := t.TempDir()
	fixtureGit(t, dir, "init", "-q", "-b", "main", "--template=")
	makeGitFile(t, dir, "app.txt", "line1\n")
	fixtureGit(t, dir, "add", ".")
	fixtureGit(t, dir, "-c", "user.name=Tester", "-c", "user.email=tester@local", "commit", "-qm", "initial commit")

	if got := workspaceGitBranch(dir); got != "main" {
		t.Fatalf("workspaceGitBranch = %q, want main", got)
	}

	s := newState()
	s.projects["p1"] = Project{
		ID:         "p1",
		Name:       "p1",
		Directory:  dir,
		Workspaces: []Workspace{{ID: "w1", Directory: dir}},
	}
	mux := http.NewServeMux()
	s.gitRoutes(mux)

	// Modify tracked file and create untracked file
	makeGitFile(t, dir, "app.txt", "line1\nline2\n")
	makeGitFile(t, dir, "temp.txt", "scratch\n")

	// 1-click stage app.txt
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/workspaces/w1/diff", strings.NewReader(`{"path":"app.txt","action":"stage"}`)))
	if rec.Code != 204 {
		t.Fatalf("1-click stage: %d %s", rec.Code, rec.Body.String())
	}

	// Verify GET /diff?staged=1 works
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/workspaces/w1/diff?path=app.txt&staged=1", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "+line2") || !strings.Contains(rec.Body.String(), `"staged":true`) {
		t.Fatalf("GET staged diff: %d %s", rec.Code, rec.Body.String())
	}

	// Commit staged changes
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/workspaces/w1/git/commit", strings.NewReader(`{"message":"add line2"}`)))
	if rec.Code != 200 {
		t.Fatalf("git commit: %d %s", rec.Code, rec.Body.String())
	}

	// Discard untracked file
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/workspaces/w1/git/discard", strings.NewReader(`{"path":"temp.txt"}`)))
	if rec.Code != 204 {
		t.Fatalf("git discard untracked: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "temp.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected temp.txt to be removed")
	}

	// Checkout new branch
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/workspaces/w1/git/checkout", strings.NewReader(`{"branch":"feat/v040","create":true}`)))
	if rec.Code != 200 {
		t.Fatalf("git checkout: %d %s", rec.Code, rec.Body.String())
	}

	// Verify GET /git reflects branch, branches list, and recent commits
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/workspaces/w1/git", nil))
	if rec.Code != 200 {
		t.Fatalf("GET /git: %d %s", rec.Code, rec.Body.String())
	}
	var st gitStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Branch != "feat/v040" || len(st.Branches) < 2 || len(st.Commits) < 2 || st.Commits[0].Subject != "add line2" {
		t.Fatalf("unexpected git status: %+v", st)
	}
}

func TestM4WebSocketTerminalStreamInputResize(t *testing.T) {
	_, mux, processes := setupTerminalRoutes(t)
	view := createFixtureTerminal(t, mux)
	process := <-processes

	server := httptest.NewServer(mux)
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/workspaces/a/terminals/" + view.ID + "/ws?epoch=daemon-epoch"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial failed: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")

	// Write output from PTY and verify WS binary frame receives it
	if _, err := process.output.Write([]byte("hello-ws-pty\r\n")); err != nil {
		t.Fatal(err)
	}
	msgType, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("ws read failed: %v", err)
	}
	if msgType != websocket.MessageBinary || string(data) != "hello-ws-pty\r\n" {
		t.Fatalf("unexpected ws frame: %v %q", msgType, data)
	}

	// Send resize control JSON and binary input over WS
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"resize","cols":128,"rows":40}`)); err != nil {
		t.Fatal(err)
	}
	if err := conn.Write(ctx, websocket.MessageBinary, []byte("ls -la\n")); err != nil {
		t.Fatal(err)
	}

	// Wait briefly for server reader loop to process frames
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		process.mu.Lock()
		gotInput := bytes.Equal(process.input, []byte("ls -la\n"))
		gotSize := process.size == (terminalSize{Cols: 128, Rows: 40})
		process.mu.Unlock()
		if gotInput && gotSize {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	process.mu.Lock()
	defer process.mu.Unlock()
	if !bytes.Equal(process.input, []byte("ls -la\n")) || process.size != (terminalSize{Cols: 128, Rows: 40}) {
		t.Fatalf("ws input/resize not delivered: input=%q size=%+v", process.input, process.size)
	}

	_ = process.Close()
	process.wait <- 0
}
