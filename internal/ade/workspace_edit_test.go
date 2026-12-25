package ade

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func editRequest(t *testing.T, mux *http.ServeMux, method, path string, body obj, status int) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, "/api/workspaces/ws-0/"+path, bytes.NewReader(data)))
	if w.Code != status {
		t.Fatalf("%s %s: expected %d got %d %.125s", method, path, status, w.Code, w.Body.String())
	}
	return w
}

func TestWorkspaceEditsPreserveExactNames(t *testing.T) {
	dir := t.TempDir()
	mux := workspaceFileTestState(t, dir)
	for _, name := range []string{"name", " name", "name ", "name\u3000"} {
		workspaceFixtureFile(t, dir, name, name)
	}
	for _, name := range []string{" name", "name ", "name\u3000"} {
		editRequest(t, mux, "DELETE", "file?path="+url.QueryEscape(name), nil, 204)
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("selected file %q remains", name)
		}
		if got, err := os.ReadFile(filepath.Join(dir, "name")); err != nil || string(got) != "name" {
			t.Fatalf("deleting %q touched another name", name)
		}
	}
}

func TestWorkspaceEditsDirectoryAndConflict(t *testing.T) {
	dir := t.TempDir()
	mux := workspaceFileTestState(t, dir)
	post := func(path string, body obj, status int) *httptest.ResponseRecorder {
		return editRequest(t, mux, "POST", path, body, status)
	}
	entry := obj{"path": "one/two/empty", "kind": "directory"}
	file := obj{"path": "one/two/text", "content": "abc"}
	for _, r := range []obj{entry, file} {
		w := post("file", r, 201)
		if mime := w.Result().Header.Get("Content-Type"); mime != "application/json" {
			t.Errorf("created %s returned %q", r["path"], mime)
		}
		post("file", r, 409)
	}
	post("file", obj{"path": "one/two/text/sub", "kind": "directory"}, 404)
	post("file", obj{"path": "one/two/text/sub/deep"}, 404)
	editRequest(t, mux, "DELETE", "file?path=one%2Ftwo", nil, 409)
	post("rename", obj{"from": "one/two/text", "to": "one/two/empty"}, 409)
	post("rename", obj{"from": "one/two/text", "to": "absent/text"}, 404)
	post("rename", obj{"from": "absent", "to": "another"}, 404)
	post("rename", obj{"from": "one/two/text", "to": "one/two/text"}, 200)
	post("rename", obj{"from": "one/two/text", "to": "one/text"}, 200)
	if data, err := os.ReadFile(filepath.Join(dir, "one/text")); err != nil || string(data) != "abc" {
		t.Fatal("lost the renamed file")
	}
	editRequest(t, mux, "PUT", "file", obj{"path": "one/two/text", "content": "stale", "etag": fileContentETag([]byte("abc"))}, 409)
	editRequest(t, mux, "PUT", "file", obj{"path": "one/text", "content": "stale", "etag": fileContentETag([]byte("old"))}, 409)
	post("file", obj{"path": "huge", "content": strings.Repeat("z", maxWorkspaceWriteBytes+1)}, 400)
	editRequest(t, mux, "DELETE", "file?path=one%2Ftwo%2Fempty", nil, 204)
	editRequest(t, mux, "DELETE", "file?path=one%2Ftwo%2Fempty", nil, 404)
}

func TestWorkspaceEditsMissingRoot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "offline")
	mux := workspaceFileTestState(t, dir)
	editRequest(t, mux, "PUT", "file", obj{"path": "save"}, 404)
	editRequest(t, mux, "POST", "file", obj{"path": "new"}, 404)
	editRequest(t, mux, "POST", "rename", obj{"from": "a", "to": "b"}, 404)
	editRequest(t, mux, "DELETE", "file?path=a", nil, 404)
	workspaceFileTestRequest(t, mux, "ws-0", "files", nil, 404, nil)
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lost workspace recreated: %v", err)
	}
}

// Impose a write ceiling only inside this test's own helper process. This
// makes a real short write on the destination filesystem without filling it.
func TestWorkspaceEditsShortWrite(t *testing.T) {
	const child = "EZ_TEST_FILE_SIZE_CHILD"
	if os.Getenv(child) != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestWorkspaceEditsShortWrite$")
		cmd.Env = append(os.Environ(), child+"=1")
		if text, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("short write: %v\n%.600s", err, text)
		}
		return
	}
	dir := t.TempDir()
	mux := workspaceFileTestState(t, dir)
	workspaceFixtureFile(t, dir, "existing", "original")
	var before unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_FSIZE, &before); err != nil {
		t.Fatal(err)
	}
	limit := before
	limit.Cur = 4
	signal.Ignore(unix.SIGXFSZ)
	defer signal.Reset(unix.SIGXFSZ)
	if err := unix.Setrlimit(unix.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := unix.Setrlimit(unix.RLIMIT_FSIZE, &before); err != nil {
			t.Error(err)
		}
	}()
	editRequest(t, mux, "POST", "file", obj{"path": "new", "content": "unfinished"}, 500)
	editRequest(t, mux, "PUT", "file", obj{"path": "existing", "content": "unfinished", "etag": fileContentETag([]byte("original"))}, 500)
	if names, err := os.ReadDir(dir); err != nil || len(names) != 1 {
		t.Fatalf("partial files: %v %v", names, err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "existing")); err != nil || string(data) != "original" {
		t.Fatalf("changed original: %q, %v", data, err)
	}
}

func TestWorkspacePublishRejectsOutsideChangesDuringTheWrite(t *testing.T) {
	for _, change := range []string{"created", "removed", "replaced", "edited"} {
		t.Run(change, func(t *testing.T) {
			dir := t.TempDir()
			parent, err := os.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer parent.Close()
			fd := int(parent.Fd())
			name := filepath.Join(dir, "selected")
			var previous *unix.Stat_t
			if change != "created" {
				workspaceFixtureFile(t, dir, "selected", "initial version")
				st, err := workspaceLstat(parent, "selected")
				if err != nil {
					t.Fatal(err)
				}
				previous = &st
			}
			workspaceFixtureFile(t, dir, "pending", "inside")
			switch change {
			case "removed":
				if err := os.Remove(name); err != nil {
					t.Fatal(err)
				}
			case "replaced":
				workspaceFixtureFile(t, dir, "new", "outside")
				if err := os.Rename(filepath.Join(dir, "new"), name); err != nil {
					t.Fatal(err)
				}
			case "created", "edited":
				workspaceFixtureFile(t, dir, "selected", "outside")

			}
			err = installWorkspaceFile(fd, "pending", "selected", previous)
			expected := errWorkspaceChanged
			if change == "created" {
				expected = unix.EEXIST
			}
			if !errors.Is(err, expected) {
				t.Fatalf("change %s: %v", change, err)
			}
			data, err := os.ReadFile(name)
			if change == "removed" {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("file recreated: %v", err)
				}
			} else if err != nil || string(data) != "outside" {
				t.Fatalf("outside edit overwritten: %q, %v", data, err)
			}
		})
	}
}
