package ade

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

func TestCrossProjectReferenceDoesNotReadBeforeApproval(t *testing.T) {
	f := newScopeFixture(t)
	writeFile(t, f.b1, "notes.md", "private notes")
	path := filepath.Join(f.b1, "notes.md")
	events, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(events)
	if _, err = unix.InotifyAddWatch(events, path, unix.IN_ACCESS); err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		var buf [4096]byte
		n, err := unix.Read(events, buf[:])
		if err != nil && !errors.Is(err, unix.EAGAIN) {
			t.Fatal(err)
		}
		if (n > 0) != want {
			t.Fatalf("file contents accessed = %v, want %v", n > 0, want)
		}
	}
	refs := []obj{{"kind": "file", "workspace": "b1", "value": "notes.md"}}
	id := token()[:32]
	ask := f.transferPrompt(id, "참조", refs)
	approval := ask.Header().Get("Ez-Approval")
	if ask.Code != 409 || approval == "" {
		t.Fatalf("ask %d %s", ask.Code, ask.Body)
	}
	check(false)
	if w := f.post("/api/sessions/"+f.row.Key+"/boundary/"+approval, obj{"action": "once"}); w.Code != 200 {
		t.Fatal(w.Body)
	}
	check(false)
	if w := f.transferPrompt(id, "참조", refs, approval); w.Code != http.StatusAccepted {
		t.Fatalf("submit %d %s", w.Code, w.Body)
	}
	check(true)
	if f.attached()["notes.md"] != "private notes" {
		t.Fatal("approved bytes missing")
	}
}

func TestCrossProjectReferenceRejectsUnsupportedFilesAndNeverReusesChangedApproval(t *testing.T) {
	f := newScopeFixture(t)
	ref := func(name string) []obj { return []obj{{"kind": "file", "workspace": "b1", "value": name}} }
	writeFile(t, f.b1, "large", strings.Repeat("a", referenceFileLimit+1))
	if w := f.transferPrompt(token()[:32], "ref", ref("large")); w.Code != 413 || !strings.Contains(w.Body.String(), "256 KiB") || !strings.Contains(w.Body.String(), "large") {
		t.Fatal(w.Code, w.Body)
	}
	if w := f.transferPrompt(token()[:32], "ref", ref("missing")); w.Code != 404 || !strings.Contains(w.Body.String(), "이동") {
		t.Fatal(w.Code, w.Body)
	}
	if err := os.Symlink("large", filepath.Join(f.b1, "link")); err != nil {
		t.Fatal(err)
	}
	if w := f.transferPrompt(token()[:32], "ref", ref("link")); w.Code != 422 || !strings.Contains(w.Body.String(), "링크") {
		t.Fatal(w.Code, w.Body)
	}
	if len(f.s.transfers.pending(f.row.Key)) != 0 {
		t.Fatal("unusable files asked for consent")
	}

	grant := func(id, name string) string {
		t.Helper()
		w := f.transferPrompt(id, "ref", ref(name))
		approval := w.Header().Get("Ez-Approval")
		if approval == "" || w.Code != 409 {
			t.Fatalf("ask %d %s", w.Code, w.Body)
		}
		if got := f.post("/api/sessions/"+f.row.Key+"/boundary/"+approval, obj{"action": "once"}); got.Code != 200 {
			t.Fatal(got.Body)
		}
		return approval
	}
	writeFile(t, f.b1, "broken.bin", "no\x00text")
	id := token()[:32]
	bad := grant(id, "broken.bin")
	if w := f.transferPrompt(id, "ref", ref("broken.bin"), bad); w.Code != 422 || !strings.Contains(w.Body.String(), "broken.bin") || !strings.Contains(w.Body.String(), "UTF-8") {
		t.Fatal(w.Code, w.Body)
	}
	writeFile(t, f.b1, "before", "text")
	id = token()[:32]
	approved := grant(id, "before")
	old, next := filepath.Join(f.b1, "before"), filepath.Join(f.b1, "elsewhere")
	if err := os.Rename(old, next); err != nil {
		t.Fatal(err)
	}
	if w := f.transferPrompt(id, "ref", ref("before"), approved); w.Code != 404 {
		t.Fatal(w.Code, w.Body)
	}
	if item, _ := f.s.transfers.get(f.row.Key, approved); item.Status != "changed" {
		t.Fatalf("status %q", item.Status)
	}
	if err := os.Rename(next, old); err != nil {
		t.Fatal(err)
	}
	if w := f.transferPrompt(id, "ref", ref("before"), approved); w.Code != 409 || w.Header().Get("Ez-Approval") == approved {
		t.Fatal(w.Code, w.Body)
	}
	if n, _ := f.native.sent(); n != 0 || f.receipts() != 0 {
		t.Fatal("invalid content reached Native")
	}
}

func TestReferenceStampDetectsReplacementAfterApproval(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "first", "abc")
	_, stamp, err := inspectReference(dir, "first")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "other", "xyz")
	if err := os.Rename(filepath.Join(dir, "other"), filepath.Join(dir, "first")); err != nil {
		t.Fatal(err)
	}
	if _, err = nativeFileReference(dir, "first", stamp); err == nil || !strings.Contains(err.Error(), "바뀌") {
		t.Fatalf("replacement accepted: %v", err)
	}
}

func TestSessionResultLimitMatchesTheApprovalAndDeliveredBytes(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		short        bool
	}{
		{"exact", strings.Repeat("a", sessionResultLimit), false},
		{"one over", strings.Repeat("a", sessionResultLimit+1), true},
		{"split UTF-8", strings.Repeat("a", sessionResultLimit-len(partialResultNote)-1) + "한" + strings.Repeat("가", 100), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newScopeFixture(t)
			f.s.mu.Lock()
			f.s.sessions["one~ses_b"] = Session{Key: "one~ses_b", Native: "ses_b", Provider: "one", Project: "b", Workspace: "b1", Title: "출처"}
			f.s.mu.Unlock()
			f.native.put("ses_b", obj{"id": "ses_b", "location": obj{"directory": f.b1}})
			f.native.mu.Lock()
			f.native.messages = map[string][]obj{"ses_b": {{"id": "msg_1", "type": "assistant", "text": tc.source}}}
			f.native.mu.Unlock()
			refs := []obj{{"kind": "session", "value": "one~ses_b", "workspace": "b1"}}
			id := token()[:32]
			w := f.transferPrompt(id, "result", refs)
			approval := w.Header().Get("Ez-Approval")
			item, ok := f.s.transfers.get(f.row.Key, approval)
			if !ok || len(item.Items) != 1 {
				t.Fatal(w.Code, w.Body)
			}
			part := item.Items[0]
			if part.Bytes != int64(len(tc.source)) || part.Partial != tc.short {
				t.Fatalf("preview: %+v", part)
			}
			if got := f.post("/api/sessions/"+f.row.Key+"/boundary/"+approval, obj{"action": "once"}); got.Code != 200 {
				t.Fatal(got.Body)
			}
			sent := f.transferPrompt(id, "result", refs, approval)
			var reason promptReceipt
			if sent.Code != 202 || json.Unmarshal(sent.Body.Bytes(), &reason) != nil || (reason.PartialResults == 1) != tc.short {
				t.Fatal(sent.Code, sent.Body)
			}
			for name, body := range f.attached() {
				if strings.Contains(name, "일부") != tc.short || strings.HasPrefix(body, partialResultNote) != tc.short || !utf8.ValidString(body) || len(body) > sessionResultLimit {
					t.Fatalf("unexpected result %q, %d bytes", name, len(body))
				}
				content := strings.TrimPrefix(body, partialResultNote)
				if !strings.HasPrefix(tc.source, content) || len(content) != int(part.Included) || !tc.short && content != tc.source || tc.short && len(body) < sessionResultLimit-3 {
					t.Fatalf("received %d of %d bytes (preview %d)", len(content), len(tc.source), part.Included)
				}
			}
			if len(f.attached()) != 1 {
				t.Fatal("missing result")
			}
		})
	}
}

func TestNestedFileReferenceAsksTheClosestProject(t *testing.T) {
	for _, parent := range []string{"w1", "w2", "b1"} {
		t.Run(parent, func(t *testing.T) {
			f := newScopeFixture(t)
			root := map[string]string{"w1": f.w1, "w2": f.w2, "b1": f.b1}[parent]
			dir := filepath.Join(root, "api")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			writeFile(t, dir, "note.md", "from the nested project")
			f.s.mu.Lock()
			f.s.projects["nested"] = Project{ID: "nested", Name: "API", Directory: dir, Workspaces: []Workspace{{ID: "inside", Directory: dir}}}
			f.s.projectScope.index(f.s.scopeRegistryLocked())
			f.s.mu.Unlock()
			refs := []obj{{"kind": "file", "workspace": parent, "value": "api/note.md"}}
			id := token()[:32]
			w := f.transferPrompt(id, "참조", refs)
			approval := w.Header().Get("Ez-Approval")
			item, found := f.s.transfers.get(f.row.Key, approval)
			if w.Code != http.StatusConflict || !found || item.Target != "nested" || item.SourceWorkspace != "inside" || item.Value != "note.md" {
				t.Fatalf("approval for the inner project: status %d, project %q, workspace %q, path %q", w.Code, item.Target, item.SourceWorkspace, item.Value)
			}
			if w := f.post("/api/sessions/"+f.row.Key+"/boundary/"+approval, obj{"action": "once"}); w.Code != http.StatusOK {
				t.Fatal(w.Code, w.Body)
			}
			if w := f.transferPrompt(id, "참조", refs, approval); w.Code != http.StatusAccepted || f.attached()["note.md"] != "from the nested project" {
				t.Fatal(w.Code, w.Body)
			}
		})
	}
}

func TestNestedFileReferenceMustKeepItsOwner(t *testing.T) {
	f := newScopeFixture(t)
	dir := filepath.Join(f.w1, "api")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "notes", "nested")
	f.s.mu.Lock()
	f.s.projects["nested"] = Project{ID: "nested", Name: "API", Directory: dir, Workspaces: []Workspace{{ID: "inside", Directory: dir}}}
	f.s.projectScope.index(f.s.scopeRegistryLocked())
	f.s.mu.Unlock()

	id := token()[:32]
	refs := []obj{{"kind": "file", "workspace": "w1", "value": "api/notes"}}
	w := f.transferPrompt(id, "참조", refs)
	approval := w.Header().Get("Ez-Approval")
	if approval == "" {
		t.Fatal(w.Code, w.Body)
	}
	if w := f.post("/api/sessions/"+f.row.Key+"/boundary/"+approval, obj{"action": "once"}); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	f.s.mu.Lock()
	delete(f.s.projects, "nested")
	f.s.projectScope.index(f.s.scopeRegistryLocked())
	f.s.transfers.forget("", "nested", "")
	f.s.mu.Unlock()
	if w := f.transferPrompt(id, "참조", refs, approval); w.Code != http.StatusConflict || f.receipts() != 0 {
		t.Fatalf("delivered after registration change: %d %s", w.Code, w.Body)
	}
}

func TestParentPickerCanSelectItsOwnChildSessionFile(t *testing.T) {
	f := newScopeFixture(t)
	writeFile(t, f.w1, "note", "own project")
	// The session and file both belong to the child. Picking it via the
	// parent must not create a transfer from the parent.
	parent := filepath.Dir(f.w1)
	f.s.mu.Lock()
	f.s.projects["outer"] = Project{ID: "outer", Name: "Parent", Directory: parent, Workspaces: []Workspace{{ID: "outer-ws", Directory: parent}}}
	f.s.projectScope.index(f.s.scopeRegistryLocked())
	f.s.mu.Unlock()
	if w := f.referencePrompt(obj{"kind": "file", "workspace": "outer-ws", "value": filepath.Base(f.w1) + "/note"}); w.Code != http.StatusAccepted || f.attached()["note"] != "own project" {
		t.Fatal(w.Code, w.Body)
	}
}

// The file and its contents stay put while a child becomes a Project.
// The parent's approval card can no longer describe the transfer.
func TestRegisteringAChildWhileAFileTransferIsPending(t *testing.T) {
	f := newScopeFixture(t)
	dir := filepath.Join(f.b1, "api")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "notes", "unchanged")
	id := token()[:32]
	refs := []obj{{"kind": "file", "workspace": "b1", "value": "api/notes"}}
	ask := func(project, workspace, path string) string {
		t.Helper()
		w := f.transferPrompt(id, "참조", refs)
		approval := w.Header().Get("Ez-Approval")
		card, ok := f.s.transfers.get(f.row.Key, approval)
		if w.Code != http.StatusConflict || !ok || card.Target != project || card.SourceWorkspace != workspace || card.Value != path {
			t.Fatalf("expected %s/%s/%s, got %s/%s/%s (%d)", project, workspace, path, card.Target, card.SourceWorkspace, card.Value, w.Code)
		}
		return approval
	}
	before := ask("b", "b1", "api/notes")
	f.s.mu.Lock()
	f.s.projects["nested"] = Project{ID: "nested", Name: "API", Directory: dir, Workspaces: []Workspace{{ID: "inside", Directory: dir}}}
	f.s.projectScope.index(f.s.scopeRegistryLocked())
	f.s.mu.Unlock()
	if w := f.post("/api/sessions/"+f.row.Key+"/boundary/"+before, obj{"action": "once"}); w.Code != http.StatusConflict {
		t.Fatal("the earlier card was still usable", w.Code)
	}
	if after := ask("nested", "inside", "notes"); after == before || f.receipts() != 0 {
		t.Fatal("a change of owner did not require new consent")
	}
}

func TestReferencePickerReportsWhenListingIsPartial(t *testing.T) {
	for _, test := range []struct {
		name    string
		files   []string
		want    int
		partial bool
	}{
		{"empty", nil, 0, false},
		{"at limit", []string{"one"}, 1, false},
		{"more available", []string{"one", "two"}, 1, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range test.files {
				writeFile(t, dir, name, "한")
			}
			var page struct {
				Entries   []workspaceEntry
				Truncated *bool
			}
			workspaceFileTestRequest(t, workspaceFileTestState(t, dir), "ws-0", "files", url.Values{"limit": {"1"}}, http.StatusOK, &page)
			if page.Entries == nil || len(page.Entries) != test.want || page.Truncated == nil || *page.Truncated != test.partial {
				t.Fatalf("listing %v, truncated %v", page.Entries, page.Truncated)
			}
			for _, file := range page.Entries {
				if file.Size == nil || *file.Size != 3 {
					t.Errorf("expected the size in UTF-8 bytes, got %+v", file)
				}
			}
		})
	}
}
