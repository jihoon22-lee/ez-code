package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func putWorkspaceFile(t *testing.T, mux *http.ServeMux, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/workspaces/ws-0/file", strings.NewReader(string(raw))))
	return w
}

// A save that names no ETag has not read the file it is about to replace. It
// may only create a file; an existing one is a conflict.
func TestFileSaveWithoutETagNeverReplacesAnExistingFile(t *testing.T) {
	dir := t.TempDir()
	readme := filepath.Join(dir, "README.md")
	if err := os.WriteFile(readme, []byte("the whole document\n"), 0600); err != nil {
		t.Fatal(err)
	}
	mux := workspaceFileTestState(t, dir)

	w := putWorkspaceFile(t, mux, obj{"path": "README.md", "content": "truncated", "etag": ""})
	if w.Code != http.StatusConflict {
		t.Fatalf("save without an ETag over an existing file returned %d: %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), "이미 있는 파일") {
		t.Fatalf("the conflict must say the file already exists: %s", w.Body)
	}
	if got, _ := os.ReadFile(readme); string(got) != "the whole document\n" {
		t.Fatalf("the existing file was replaced: %q", got)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("a refused save left files behind: %v", entries)
	}

	// The same request creates a file that is not there yet.
	w = putWorkspaceFile(t, mux, obj{"path": "notes.txt", "content": "new", "etag": ""})
	if w.Code != http.StatusOK {
		t.Fatalf("creating a file without an ETag returned %d: %s", w.Code, w.Body)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "notes.txt")); string(got) != "new" {
		t.Fatalf("created file holds %q", got)
	}

	// With the ETag of what is on disk the existing file is still saved.
	w = putWorkspaceFile(t, mux, obj{"path": "README.md", "content": "edited\n", "etag": fileContentETag([]byte("the whole document\n"))})
	if w.Code != http.StatusOK {
		t.Fatalf("save with the current ETag returned %d: %s", w.Code, w.Body)
	}
	if got, _ := os.ReadFile(readme); string(got) != "edited\n" {
		t.Fatalf("saved file holds %q", got)
	}
}

// Create, rename and delete refuse every path with a .git segment. Saving
// must refuse the same paths, not only a leading .git.
func TestFileSaveRefusesNestedGitMetadata(t *testing.T) {
	dir := t.TempDir()
	nested := filepath.Join(dir, "vendor", "lib", ".git")
	if err := os.MkdirAll(nested, 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(nested, "config")
	if err := os.WriteFile(config, []byte("[core]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	mux := workspaceFileTestState(t, dir)
	for _, path := range []string{"vendor/lib/.git/config", "vendor/lib/.git/hooks-new", ".git/config"} {
		for _, etag := range []string{"", fileContentETag([]byte("[core]\n"))} {
			w := putWorkspaceFile(t, mux, obj{"path": path, "content": "[core]\n\tsshCommand = evil\n", "etag": etag})
			if w.Code != http.StatusForbidden {
				t.Fatalf("save to %s (etag %q) returned %d: %s", path, etag, w.Code, w.Body)
			}
		}
	}
	if got, _ := os.ReadFile(config); string(got) != "[core]\n" {
		t.Fatalf("Git metadata was rewritten: %q", got)
	}
	if _, err := os.Lstat(filepath.Join(nested, "hooks-new")); !os.IsNotExist(err) {
		t.Fatal("a file was created inside nested Git metadata")
	}
}

// The Daemon runs with the user's umask. What the file API creates follows
// it, and a save keeps the exact mode of the file it replaces.
func TestFileAPIFollowsTheUsersUmaskAndKeepsExistingModes(t *testing.T) {
	processUmask(t, 0o022)
	dir := t.TempDir()
	shared := filepath.Join(dir, "shared.txt")
	script := filepath.Join(dir, "run.sh")
	for path, mode := range map[string]os.FileMode{shared: 0o664, script: 0o755} {
		if err := os.WriteFile(path, []byte("before\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	mux := workspaceFileTestState(t, dir)
	mode := func(path string) os.FileMode {
		t.Helper()
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info.Mode().Perm()
	}
	for path, want := range map[string]os.FileMode{shared: 0o664, script: 0o755} {
		w := putWorkspaceFile(t, mux, obj{"path": filepath.Base(path), "content": "after\n", "etag": fileContentETag([]byte("before\n"))})
		if w.Code != http.StatusOK {
			t.Fatalf("save of %s returned %d: %s", filepath.Base(path), w.Code, w.Body)
		}
		if got := mode(path); got != want {
			t.Errorf("%s is %v after a save, want %v", filepath.Base(path), got, want)
		}
	}
	if w := putWorkspaceFile(t, mux, obj{"path": "new.txt", "content": "new", "etag": ""}); w.Code != http.StatusOK {
		t.Fatalf("creating a file returned %d: %s", w.Code, w.Body)
	}
	if got := mode(filepath.Join(dir, "new.txt")); got != 0o644 {
		t.Errorf("a file created by a save is %v under umask 022, want 0644", got)
	}
	create := func(body obj) {
		t.Helper()
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/workspaces/ws-0/file", strings.NewReader(string(raw))))
		if w.Code != http.StatusCreated {
			t.Fatalf("create %v returned %d: %s", body, w.Code, w.Body)
		}
	}
	create(obj{"path": "docs/guide.md", "kind": "file"})
	create(obj{"path": "assets", "kind": "directory"})
	for name, want := range map[string]os.FileMode{"docs": 0o755, "docs/guide.md": 0o644, "assets": 0o755} {
		if got := mode(filepath.Join(dir, name)); got != want {
			t.Errorf("%s is %v under umask 022, want %v", name, got, want)
		}
	}
}
