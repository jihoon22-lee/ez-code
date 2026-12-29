package ade

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceEditorReopensAllAcceptedTextAtFullSize(t *testing.T) {
	dir := t.TempDir()
	mux := workspaceFileTestState(t, dir)
	file := filepath.Join(dir, "full.txt")
	read := func(query string) workspaceFilePreview {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/workspaces/ws-0/file?path=full.txt"+query, nil))
		var data workspaceFilePreview
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil {
			t.Fatalf("read: %d", w.Code)
		}
		return data
	}
	etag := ""
	for _, data := range []string{strings.Repeat("a", workspaceTextPreview-1) + "한", strings.Repeat("한\n", maxWorkspaceWriteBytes/4), strings.Repeat("&", maxWorkspaceWriteBytes)} {
		w := putWorkspaceFile(t, mux, obj{"path": "full.txt", "etag": etag, "content": data})
		if w.Code != 200 {
			t.Fatalf("write %d: %d %s", len(data), w.Code, w.Body)
		}
		if preview := read(""); !preview.Truncated || preview.ETag != "" || preview.Text == nil {
			t.Fatal("preview must stay read-only")
		}
		opened := read("&view=edit")
		if opened.Truncated || opened.Content == nil || *opened.Content != data || opened.ETag != fileContentETag([]byte(data)) || opened.Text != nil {
			t.Fatal("edit response did not match saved bytes")
		}
		if actual, err := os.ReadFile(file); err != nil || string(actual) != data {
			t.Fatal("stored bytes changed")
		}
		etag = opened.ETag
	}
	big := strings.Repeat("x", maxWorkspaceWriteBytes+1)
	if w := putWorkspaceFile(t, mux, obj{"path": "full.txt", "etag": etag, "content": big}); w.Code != 400 || !strings.Contains(w.Body.String(), "1 MiB") {
		t.Fatal(w.Code, w.Body)
	}
	if got := read("&view=edit"); got.ETag != etag {
		t.Fatal("oversize save changed prior version")
	}
	if err := os.WriteFile(file, []byte(big), 0600); err != nil {
		t.Fatal(err)
	}
	if got := read("&view=edit"); !got.Truncated || got.ETag != "" || got.Content != nil {
		t.Fatal("oversize edit was writable")
	}
}

func TestStashListDistinguishesFailureFromAnEmptyRepository(t *testing.T) {
	line := "stash@{0}\x1f" + strings.Repeat("a", 40) + "\x1fyesterday\x1ffix\n"
	for _, tc := range []struct {
		data          string
		err           error
		status, count int
		truncated     bool
	}{
		{"", nil, 200, 0, false},
		{"", errors.New("git failed"), 503, 0, false},
		{"invalid", nil, 502, 0, false},
		{"partial", errGitOutputLimit, 503, 0, false},
		{line + "partial", errGitOutputLimit, 200, 1, true},
	} {
		w := httptest.NewRecorder()
		writeStashList(w, []byte(tc.data), tc.err)
		if w.Code != tc.status {
			t.Fatalf("got %d want %d %s", w.Code, tc.status, w.Body)
		}
		if tc.status == http.StatusOK {
			var list struct {
				Items     []obj
				Truncated bool
			}
			if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || list.Items == nil || len(list.Items) != tc.count || list.Truncated != tc.truncated {
				t.Fatal(w.Body, err)
			}
		}
	}
}
