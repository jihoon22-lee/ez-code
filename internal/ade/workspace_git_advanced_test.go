package ade

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runGitFixture(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("/usr/bin/git", args...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=/usr/bin:/bin",
		"LANG=C",
		"LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=Tester",
		"GIT_AUTHOR_EMAIL=tester@local",
		"GIT_COMMITTER_NAME=Tester",
		"GIT_COMMITTER_EMAIL=tester@local",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return string(out)
}

func newAdvancedGitFixture(t *testing.T) (*State, *http.ServeMux, string, string) {
	t.Helper()
	dir := t.TempDir()
	runGitFixture(t, dir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("line1\nline2\nline3\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGitFixture(t, dir, "add", "app.txt")
	runGitFixture(t, dir, "commit", "-m", "initial commit")

	s := newState()
	ws := Workspace{ID: "ws-adv", Directory: dir}
	s.projects["proj-adv"] = Project{ID: "proj-adv", Name: "Adv", Directory: dir, Workspaces: []Workspace{ws}}
	mux := http.NewServeMux()
	s.gitRoutes(mux)
	return s, mux, ws.ID, dir
}

func doJSONReq(t *testing.T, mux *http.ServeMux, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, target, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func conflictedRepo(t *testing.T) (*http.ServeMux, string, string) {
	t.Helper()
	_, mux, wsID, dir := newAdvancedGitFixture(t)

	// Create a real merge conflict between main and feature branch.
	runGitFixture(t, dir, "checkout", "-b", "feature/conflict")
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("line1\ntheirs-change\nline3\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGitFixture(t, dir, "commit", "-am", "feature edit")

	runGitFixture(t, dir, "checkout", "main")
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("line1\nours-change\nline3\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGitFixture(t, dir, "commit", "-am", "main edit")

	// Expect merge conflict (exit 1).
	mergeCmd := exec.Command("/usr/bin/git", "merge", "feature/conflict")
	mergeCmd.Dir = dir
	mergeCmd.Env = []string{
		"PATH=/usr/bin:/bin", "LANG=C", "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=tester@local",
		"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=tester@local",
	}
	if err := mergeCmd.Run(); err == nil {
		t.Fatal("expected merge conflict")
	}

	return mux, wsID, dir
}

func TestGitConflictSnapshotRequired(t *testing.T) {
	mux, id, dir := conflictedRepo(t)
	file := filepath.Join(dir, "app.txt")
	base := "/api/workspaces/" + id + "/git/conflicts/"
	get := func() obj {
		w := doJSONReq(t, mux, "GET", base+"file?path=app.txt", nil)
		var v obj
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatalf("GET: %d %s", w.Code, w.Body)
		}
		return v
	}
	post := func(tag string, want int) {
		t.Helper()
		before := fixtureGitOutput(t, dir, "ls-files", "--stage")
		if w := doJSONReq(t, mux, "POST", base+"resolve", obj{"path": "app.txt", "content": "", "etag": tag}); w.Code != want {
			t.Fatalf("resolve: %d %s", w.Code, w.Body)
		}
		if want != 200 && before != fixtureGitOutput(t, dir, "ls-files", "--stage") {
			t.Fatal("index changed")
		}
	}
	original := get()["etag"].(string)
	post("", 409)
	big := strings.Repeat("x", maxWorkspaceWriteBytes+1)
	makeGitFile(t, dir, "app.txt", big)
	if v := get(); v["truncated"] != true || v["etag"] != "" {
		t.Fatal("incomplete snapshot marked editable")
	}
	post(original, 409)
	post("", 409)
	if data, err := os.ReadFile(file); err != nil || string(data) != big {
		t.Fatal("large file replaced")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if v := get(); v["missing"] != true || v["etag"] != "" {
		t.Fatal("missing file treated as empty")
	}
	post(original, 409)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("removed file recreated")
	}
	makeGitFile(t, dir, "app.txt", "")
	empty := get()["etag"].(string)
	if empty == "" {
		t.Fatal("real empty file must be editable")
	}
	post(original, 409)
	post(empty, 200)
	post(empty, 409)
}

func TestGitStashKeepsIdentityWhenPositionsChange(t *testing.T) {
	_, mux, id, dir := newAdvancedGitFixture(t)
	post := func(in obj) *httptest.ResponseRecorder {
		return doJSONReq(t, mux, "POST", "/api/workspaces/"+id+"/git/stash", in)
	}
	push := func(text string) string {
		makeGitFile(t, dir, "app.txt", text)
		runGitFixture(t, dir, "stash", "push", "-m", "same")
		return fixtureGitOutput(t, dir, "rev-parse", "stash@{0}")
	}
	first := push("one")
	var list struct{ Items []struct{ Ref, OID string } }
	if err := json.Unmarshal(post(obj{"action": "list"}).Body.Bytes(), &list); err != nil || len(list.Items) != 1 || list.Items[0].OID != first {
		t.Fatalf("list: %+v %v", list, err)
	}
	second := push("two")
	for _, action := range []string{"drop", "apply", "pop"} {
		for _, oid := range []string{first, ""} {
			if w := post(obj{"action": action, "ref": list.Items[0].Ref, "oid": oid}); w.Code != 409 {
				t.Fatalf("stale %s: %d %s", action, w.Code, w.Body)
			}
		}
	}
	if fixtureGitOutput(t, dir, "rev-parse", "stash@{0}") != second || fixtureGitOutput(t, dir, "rev-parse", "stash@{1}") != first || fixtureGitOutput(t, dir, "status", "--porcelain") != "" {
		t.Fatal("wrong stash changed")
	}
	if w := post(obj{"action": "drop", "ref": "stash@{1}", "oid": first}); w.Code != 200 || fixtureGitOutput(t, dir, "rev-parse", "stash@{0}") != second {
		t.Fatal("wrong object dropped")
	}
}

func TestGitThreeWayConflictReadAndResolve(t *testing.T) {
	mux, wsID, dir := conflictedRepo(t)
	// 1. GET /git includes conflicts array.
	w := doJSONReq(t, mux, "GET", "/api/workspaces/"+wsID+"/git", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("git status = %d %s", w.Code, w.Body.String())
	}
	var st gitStatus
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Conflicts) != 1 || st.Conflicts[0] != "app.txt" {
		t.Fatalf("expected conflict [app.txt], got %+v", st.Conflicts)
	}

	// 2. GET /git/conflicts lists conflicted files.
	w = doJSONReq(t, mux, "GET", "/api/workspaces/"+wsID+"/git/conflicts", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"app.txt"`) {
		t.Fatalf("git conflicts = %d %s", w.Code, w.Body.String())
	}

	// 3. GET /git/conflicts/file returns base, ours, theirs, working, and etag.
	w = doJSONReq(t, mux, "GET", "/api/workspaces/"+wsID+"/git/conflicts/file?path=app.txt", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("conflict file = %d %s", w.Code, w.Body.String())
	}
	var cf struct {
		Path      string `json:"path"`
		Base      string `json:"base"`
		Ours      string `json:"ours"`
		Theirs    string `json:"theirs"`
		Working   string `json:"working"`
		HasBase   bool   `json:"hasBase"`
		HasOurs   bool   `json:"hasOurs"`
		HasTheirs bool   `json:"hasTheirs"`
		ETag      string `json:"etag"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cf); err != nil {
		t.Fatal(err)
	}
	if !cf.HasBase || !cf.HasOurs || !cf.HasTheirs || cf.ETag == "" {
		t.Fatalf("unexpected conflict stages: %+v", cf)
	}
	if !strings.Contains(cf.Base, "line2") || !strings.Contains(cf.Ours, "ours-change") || !strings.Contains(cf.Theirs, "theirs-change") || !strings.Contains(cf.Working, "<<<<<<<") {
		t.Fatalf("unexpected stage contents: base=%q ours=%q theirs=%q working=%q", cf.Base, cf.Ours, cf.Theirs, cf.Working)
	}

	// 4. Stale ETag is rejected with 409; .git path is rejected with 400.
	wBad := doJSONReq(t, mux, "POST", "/api/workspaces/"+wsID+"/git/conflicts/resolve", obj{
		"path": "app.txt", "content": "resolved\n", "etag": "stale-etag",
	})
	if wBad.Code != http.StatusConflict {
		t.Fatalf("expected 409 on stale etag, got %d", wBad.Code)
	}
	wGitMeta := doJSONReq(t, mux, "POST", "/api/workspaces/"+wsID+"/git/conflicts/resolve", obj{
		"path": ".git/config", "content": "bad",
	})
	if wGitMeta.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on .git path, got %d", wGitMeta.Code)
	}

	// 5. Resolve with valid ETag writes atomically, stages, and clears conflicts.
	resolvedText := "line1\nours-change\ntheirs-change\nline3\n"
	w = doJSONReq(t, mux, "POST", "/api/workspaces/"+wsID+"/git/conflicts/resolve", obj{
		"path": "app.txt", "content": resolvedText, "etag": cf.ETag,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("resolve = %d %s", w.Code, w.Body.String())
	}
	var res struct {
		OK                 bool `json:"ok"`
		RemainingConflicts int  `json:"remainingConflicts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.RemainingConflicts != 0 {
		t.Fatalf("unexpected resolve response: %+v", res)
	}
	gotDisk, err := os.ReadFile(filepath.Join(dir, "app.txt"))
	if err != nil || string(gotDisk) != resolvedText {
		t.Fatalf("disk content mismatch: %q %v", string(gotDisk), err)
	}
}

func TestGitBranchesCreateDeleteAndLogPagination(t *testing.T) {
	_, mux, wsID, dir := newAdvancedGitFixture(t)

	// Add 5 commits on main so log pagination is exercised.
	for i := 1; i <= 5; i++ {
		if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte(strings.Repeat("x", i)+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
		runGitFixture(t, dir, "commit", "-am", "commit "+string(rune('0'+i)))
	}

	// Create branch with slash and checkout=true.
	w := doJSONReq(t, mux, "POST", "/api/workspaces/"+wsID+"/git/branches", obj{
		"name": "feature/ui-tabs",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create branch = %d %s", w.Code, w.Body.String())
	}

	// List branches: feature/ui-tabs is current.
	w = doJSONReq(t, mux, "GET", "/api/workspaces/"+wsID+"/git/branches", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list branches = %d %s", w.Code, w.Body.String())
	}
	var bl struct {
		Current  string          `json:"current"`
		Branches []gitBranchInfo `json:"branches"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &bl); err != nil {
		t.Fatal(err)
	}
	if bl.Current != "feature/ui-tabs" || len(bl.Branches) != 2 {
		t.Fatalf("unexpected branch list: %+v", bl)
	}

	// Deleting the currently checked-out branch is refused (409).
	w = doJSONReq(t, mux, "DELETE", "/api/workspaces/"+wsID+"/git/branches?name="+url.QueryEscape("feature/ui-tabs"), nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 deleting current branch, got %d", w.Code)
	}

	// Commit on feature/ui-tabs so it becomes unmerged relative to main.
	if err := os.WriteFile(filepath.Join(dir, "unmerged.txt"), []byte("wip\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGitFixture(t, dir, "add", "unmerged.txt")
	runGitFixture(t, dir, "commit", "-m", "unmerged commit")

	// Switch back to main.
	w = doJSONReq(t, mux, "POST", "/api/workspaces/"+wsID+"/git/checkout", obj{"branch": "main"})
	if w.Code != http.StatusOK {
		t.Fatalf("checkout main = %d %s", w.Code, w.Body.String())
	}

	// Safe delete refuses unmerged branch (409); force=1 succeeds (204).
	w = doJSONReq(t, mux, "DELETE", "/api/workspaces/"+wsID+"/git/branches?name="+url.QueryEscape("feature/ui-tabs"), nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 deleting unmerged branch without force, got %d", w.Code)
	}
	w = doJSONReq(t, mux, "DELETE", "/api/workspaces/"+wsID+"/git/branches?name="+url.QueryEscape("feature/ui-tabs")+"&force=1", nil)
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204 force deleting branch, got %d %s", w.Code, w.Body.String())
	}

	// Extended commit log pagination: 6 commits total on main.
	w1 := doJSONReq(t, mux, "GET", "/api/workspaces/"+wsID+"/git/log?limit=4&skip=0", nil)
	if w1.Code != http.StatusOK {
		t.Fatalf("log page 1 = %d %s", w1.Code, w1.Body.String())
	}
	var page1 struct {
		Commits []gitLogCommit `json:"commits"`
		HasMore bool           `json:"hasMore"`
	}
	if err := json.Unmarshal(w1.Body.Bytes(), &page1); err != nil {
		t.Fatal(err)
	}
	if len(page1.Commits) != 4 || !page1.HasMore {
		t.Fatalf("page 1 mismatch: len=%d hasMore=%v", len(page1.Commits), page1.HasMore)
	}

	w2 := doJSONReq(t, mux, "GET", "/api/workspaces/"+wsID+"/git/log?limit=4&skip=4", nil)
	var page2 struct {
		Commits []gitLogCommit `json:"commits"`
		HasMore bool           `json:"hasMore"`
	}
	if err := json.Unmarshal(w2.Body.Bytes(), &page2); err != nil {
		t.Fatal(err)
	}
	if len(page2.Commits) != 2 || page2.HasMore {
		t.Fatalf("page 2 mismatch: len=%d hasMore=%v", len(page2.Commits), page2.HasMore)
	}
}
