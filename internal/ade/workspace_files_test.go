package ade

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

func workspaceFileTestState(t *testing.T, directories ...string) *http.ServeMux {
	t.Helper()
	state := newState()
	for index, directory := range directories {
		project := fmt.Sprintf("project-%d", index)
		workspace := Workspace{ID: fmt.Sprintf("ws-%d", index), Directory: directory, Host: "local"}
		state.projects[project] = Project{ID: project, Directory: directory, Workspaces: []Workspace{workspace}}
	}
	block, err := aes.NewCipher(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	state.imports.cursor, err = cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	state.fileRoutes(mux)
	return mux
}

func workspaceFileTestRequest(t *testing.T, mux *http.ServeMux, workspace, route string, query url.Values, status int, out any) {
	t.Helper()
	path := "/api/workspaces/" + workspace + "/" + route
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
	if recorder.Code != status {
		t.Fatalf("%s returned %d, want %d: %s", path, recorder.Code, status, recorder.Body)
	}
	if out != nil {
		if err := json.Unmarshal(recorder.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
}

func workspaceFixtureFile(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceFilesScopeAndFileKinds(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	mux := workspaceFileTestState(t, first, second)
	name := "코드 100% %2f.txt"
	workspaceFixtureFile(t, first, name, "first text")
	workspaceFixtureFile(t, second, name, "second text")
	workspaceFixtureFile(t, first, "empty", "")
	workspaceFixtureFile(t, first, "binary", "data\x00rest")
	workspaceFixtureFile(t, first, "control", "\x01\x02\x03")
	workspaceFixtureFile(t, first, "invalid-utf8", "data\xff")
	workspaceFixtureFile(t, first, "preview", strings.Repeat("a", workspaceTextPreview-1)+"한"+"tail")
	large := filepath.Join(first, "large")
	file, err := os.Create(large)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(workspaceFileLimit + 1); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	for i, expected := range []string{"first text", "second text"} {
		var out workspaceFilePreview
		workspaceFileTestRequest(t, mux, fmt.Sprintf("ws-%d", i), "file", url.Values{"path": {name}}, 200, &out)
		if out.Path != name || out.Kind != "text" || out.Text == nil || *out.Text != expected || out.Size != int64(len(expected)) {
			t.Fatalf("wrong workspace preview: %+v", out)
		}
	}
	for _, tc := range []struct {
		name, kind string
		size       int64
		truncated  bool
	}{
		{"empty", "text", 0, false},
		{"binary", "binary", 9, false},
		{"control", "binary", 3, false},
		{"invalid-utf8", "binary", 5, false},
		{"large", "large", workspaceFileLimit + 1, true},
		{"preview", "text", workspaceTextPreview + 6, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out workspaceFilePreview
			workspaceFileTestRequest(t, mux, "ws-0", "file", url.Values{"path": {tc.name}}, 200, &out)
			if out.Kind != tc.kind || out.Size != tc.size || out.Truncated != tc.truncated || (out.Text != nil) != (tc.kind == "text") {
				t.Fatalf("wrong file preview %+v", out)
			}
			if out.Text != nil && (!utf8.ValidString(*out.Text) || len(*out.Text) != min(int(tc.size), workspaceTextPreview-1)) {
				t.Fatalf("preview length %d is incorrect", len(*out.Text))
			}
		})
	}
	workspaceFileTestRequest(t, mux, "missing", "file", url.Values{"path": {name}}, 404, nil)
	workspaceFileTestRequest(t, mux, "ws-0", "file", url.Values{"path": {name}, "directory": {second}}, 400, nil)
}

func TestWorkspaceFileSymlinksSpecialAndVirtualFiles(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	workspaceFixtureFile(t, outside, "payload", "outside")
	workspaceFixtureFile(t, root, "regular", "inside")
	for name, target := range map[string]string{
		"outside": outside, "inner": "empty", "link-file": "regular", "proc-link": "/proc/self/status",
	} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := unix.Mkfifo(filepath.Join(root, "fifo"), 0600); err != nil {
		t.Fatal(err)
	}
	// The socket pathname must fit Linux sun_path even when a test's root name is long.
	socketRoot, err := os.MkdirTemp("/tmp", "ez-workspace-socket-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(socketRoot)
	listener, err := net.Listen("unix", filepath.Join(socketRoot, "socket"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	mux := workspaceFileTestState(t, root, "/proc", socketRoot)
	for _, path := range []string{
		"outside/payload", "link-file", "proc-link", "../payload", "./regular", "empty/../regular", "/etc/passwd", "empty//regular",
	} {
		workspaceFileTestRequest(t, mux, "ws-0", "file", url.Values{"path": {path}}, 400, nil)
	}
	for _, path := range []string{"outside", "inner"} {
		workspaceFileTestRequest(t, mux, "ws-0", "tree", url.Values{"path": {path}}, 400, nil)
	}
	for _, path := range []string{"fifo", "empty"} {
		workspaceFileTestRequest(t, mux, "ws-0", "file", url.Values{"path": {path}}, 422, nil)
	}
	workspaceFileTestRequest(t, mux, "ws-1", "file", url.Values{"path": {fmt.Sprintf("%d/status", os.Getpid())}}, 422, nil)
	workspaceFileTestRequest(t, mux, "ws-2", "file", url.Values{"path": {"socket"}}, 422, nil)
	if root, err := openWorkspaceRoot("/dev"); err == nil {
		defer root.Close()
		file, err := openWorkspaceFile(root, "null")
		if file != nil || !errors.Is(err, errWorkspaceSpecial) {
			t.Fatalf("device file was not rejected: %v", err)
		}
	}
	var out struct{ Entries []workspaceEntry }
	workspaceFileTestRequest(t, mux, "ws-0", "tree", url.Values{"path": {"empty"}}, 200, &out)
	if out.Entries == nil || len(out.Entries) != 0 {
		t.Fatalf("empty directory = %+v", out)
	}
	workspaceFileTestRequest(t, mux, "ws-0", "tree", nil, 200, &out)
	for _, entry := range out.Entries {
		switch entry.Name {
		case "outside", "inner", "link-file", "proc-link":
			if entry.Kind != "symlink" || entry.Size != nil {
				t.Fatalf("wrong symlink metadata: %+v", entry)
			}
		case "fifo":
			if entry.Kind != "other" || entry.Size != nil {
				t.Fatalf("wrong special file metadata: %+v", entry)
			}
		}
	}
	if len(out.Entries) != 7 {
		t.Fatalf("missing tree entries: %+v", out.Entries)
	}
	workspaceFileTestRequest(t, mux, "ws-2", "tree", nil, 200, &out)
	if len(out.Entries) != 1 || out.Entries[0].Kind != "other" {
		t.Fatalf("wrong socket metadata: %+v", out.Entries)
	}
}

func TestWorkspaceTreePagingAndChanges(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	mux := workspaceFileTestState(t, first, second)
	dir := filepath.Join(first, "page directory")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2*workspaceTreePageSize+7; i++ {
		workspaceFixtureFile(t, dir, fmt.Sprintf("file %04d", i), "data")
	}
	type treeResponse struct {
		Entries    []workspaceEntry
		NextCursor string
	}
	take := func(query url.Values) treeResponse {
		t.Helper()
		var out treeResponse
		workspaceFileTestRequest(t, mux, "ws-0", "tree", query, 200, &out)
		return out
	}
	query := url.Values{"path": {"page directory"}}
	page1 := take(query)
	if len(page1.Entries) != workspaceTreePageSize || page1.NextCursor == "" {
		t.Fatalf("first page count = %d cursor=%q", len(page1.Entries), page1.NextCursor)
	}
	query.Set("cursor", page1.NextCursor)
	workspaceFileTestRequest(t, mux, "ws-1", "tree", query, 409, nil)
	workspaceFileTestRequest(t, mux, "ws-0", "tree", url.Values{"cursor": {page1.NextCursor}}, 409, nil)
	page2 := take(query)
	if len(page2.Entries) != workspaceTreePageSize || page2.NextCursor == "" {
		t.Fatalf("second page count = %d cursor=%q", len(page2.Entries), page2.NextCursor)
	}
	query.Set("cursor", page2.NextCursor)
	page3 := take(query)
	if len(page3.Entries) != 7 || page3.NextCursor != "" {
		t.Fatalf("last page count = %d cursor=%q", len(page3.Entries), page3.NextCursor)
	}
	seen := map[string]bool{}
	for _, page := range []treeResponse{page1, page2, page3} {
		for _, entry := range page.Entries {
			if seen[entry.Path] || entry.Kind != "file" || entry.Size == nil || *entry.Size != 4 {
				t.Fatalf("duplicate or incorrect page entry %+v", entry)
			}
			seen[entry.Path] = true
		}
	}
	workspaceFixtureFile(t, dir, "changed", "")
	workspaceFileTestRequest(t, mux, "ws-0", "tree", query, 409, nil)
}

func TestWorkspaceFileReadsRemainConfinedDuringRename(t *testing.T) {
	base := t.TempDir()
	workspace, outside := filepath.Join(base, "workspace"), filepath.Join(base, "outside")
	for _, dir := range []string{workspace, outside, filepath.Join(workspace, "pivot")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	pivot, swap := filepath.Join(workspace, "pivot"), filepath.Join(base, "swap")
	workspaceFixtureFile(t, pivot, "sample", "inside")
	workspaceFixtureFile(t, outside, "sample", "outside")
	if err := os.Symlink(outside, swap); err != nil {
		t.Fatal(err)
	}
	root, err := openWorkspaceRoot(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	exchange := func() error {
		return unix.Renameat2(unix.AT_FDCWD, pivot, unix.AT_FDCWD, swap, unix.RENAME_EXCHANGE)
	}
	if err := exchange(); err != nil {
		t.Fatalf("fixture rename exchange unavailable: %v", err)
	}
	if _, _, err := readWorkspaceBytes(root, "pivot/sample", 4096); !errors.Is(err, unix.ELOOP) {
		t.Fatalf("outside symlink did not fail: %v", err)
	}
	if err := exchange(); err != nil {
		t.Fatal(err)
	}
	if data, _, err := readWorkspaceBytes(root, "pivot/sample", 4096); err != nil || string(data) != "inside" {
		t.Fatalf("initial confined read = %q, %v", data, err)
	}
	done, result := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			select {
			case <-done:
				result <- nil
				return
			default:
				if err := exchange(); err != nil {
					result <- err
					return
				}
			}
		}
	}()
	defer func() {
		close(done)
		if err := <-result; err != nil {
			t.Error(err)
		}
	}()
	for i := 0; i < 1000; i++ {
		if data, _, err := readWorkspaceBytes(root, "pivot/sample", 4096); err == nil && string(data) != "inside" {
			t.Fatalf("outside content escaped workspace: %q", data)
		}
	}
	alias := filepath.Join(base, "root-link")
	if err := os.Symlink(workspace, alias); err != nil {
		t.Fatal(err)
	}
	if root, err := openWorkspaceRoot(alias); err == nil {
		root.Close()
		t.Fatal("symlinked root was accepted")
	}
}

func TestConcurrentEditorSavesRequireFreshETag(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes"), []byte("initial"), 0600); err != nil {
		t.Fatal(err)
	}
	mux := workspaceFileTestState(t, dir)
	start := make(chan struct{})
	codes := make(chan int, 16)
	for i := range cap(codes) {
		go func() {
			body := fmt.Sprintf(`{"path":"notes","content":"edit %d","etag":%q}`, i, fileContentETag([]byte("initial")))
			req := httptest.NewRequest("PUT", "/api/workspaces/ws-0/file", strings.NewReader(body))
			w := httptest.NewRecorder()
			<-start
			mux.ServeHTTP(w, req)
			codes <- w.Code
		}()
	}
	close(start)
	var saved int
	for range cap(codes) {
		switch code := <-codes; code {
		case http.StatusOK:
			saved++
		case http.StatusConflict:
		default:
			t.Errorf("unexpected save status %d", code)
		}
	}
	if saved != 1 {
		t.Errorf("%d edits committed using the same ETag", saved)
	}
}
