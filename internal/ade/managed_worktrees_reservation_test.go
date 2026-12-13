package ade

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type managedFixture struct {
	state *State
	repo  string
	ws    Workspace
	base  string
	mux   *http.ServeMux
}

func newManagedFixture(t *testing.T) managedFixture {
	t.Helper()
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	repo := lifecycleDirectory(t, filepath.Join(root, "demo"))
	lifecycleGit(t, "-C", repo, "init", "-b", "main")
	lifecycleGit(t, "-C", repo, "config", "user.name", "test")
	lifecycleGit(t, "-C", repo, "config", "user.email", "test@example.invalid")
	if err := os.WriteFile(filepath.Join(repo, "code.txt"), []byte("baseline\n"), 0600); err != nil {
		t.Fatal(err)
	}
	lifecycleGit(t, "-C", repo, "add", "code.txt")
	lifecycleGit(t, "-C", repo, "commit", "-qm", "base")
	reg, projects, err := openProjects(root, repo)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.db.Close() })
	s := newState()
	s.registry = reg
	s.projects[projects[0].ID] = projects[0]
	ws := projects[0].Workspaces[0]
	mux := http.NewServeMux()
	s.managedTrees.routes(mux)
	return managedFixture{state: s, repo: repo, ws: ws, base: "/api/workspaces/" + ws.ID + "/managed-worktrees", mux: mux}
}

func (f managedFixture) call(t *testing.T, method, path string, body any, expected int, out any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(string(raw))))
	if w.Code != expected {
		t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, expected, w.Body.String())
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
}

func (f managedFixture) rows(t *testing.T) map[string]string {
	t.Helper()
	rows, err := f.state.registry.db.Query("SELECT id,status FROM managed_worktrees")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, status string
		if err := rows.Scan(&id, &status); err != nil {
			t.Fatal(err)
		}
		out[id] = status
	}
	return out
}

func managedRequestID(n int) string { return fmt.Sprintf("%032x", n+1) }

// A create that fails before any directory exists must not leave its
// reservation behind: the row could not be reclaimed, kept the source
// workspace from being unregistered and counted toward the limit of eight.
func TestFailedManagedWorktreeCreateLeavesNoReservation(t *testing.T) {
	f := newManagedFixture(t)
	// The branch already exists, so `git worktree add -b main` fails.
	for n := range 9 {
		f.call(t, "POST", f.base, obj{"requestId": managedRequestID(n), "branch": "main"}, 409, nil)
		if _, err := os.Lstat(managedDir(managedRequestID(n), false)); !os.IsNotExist(err) {
			t.Fatalf("the failed create left a directory: %v", err)
		}
	}
	if rows := f.rows(t); len(rows) != 0 {
		t.Fatalf("failed creates left reservations: %v", rows)
	}
	if f.state.managedTrees.busy(f.ws.ID) {
		t.Fatal("failed creates keep the source workspace from being unregistered")
	}
	var list struct{ Items []managedWorkspace }
	f.call(t, "GET", f.base, nil, 200, &list)
	if len(list.Items) != 0 {
		t.Fatalf("failed creates are listed: %+v", list.Items)
	}
	// Nine failures did not use up the eight open worktrees.
	var item managedWorkspace
	f.call(t, "POST", f.base, obj{"requestId": managedRequestID(20), "branch": "feature/ok"}, 200, &item)
	if item.Status != "ready" || item.Workspace == "" {
		t.Fatalf("create after failures: %+v", item)
	}
	// The failed request ID is free again once its branch name is.
	f.call(t, "POST", f.base, obj{"requestId": managedRequestID(0), "branch": "feature/second"}, 200, &item)
	if item.Status != "ready" {
		t.Fatalf("retry with a usable branch: %+v", item)
	}
}

// A reservation an earlier Daemon left without a directory (v0.7.0 kept the
// row of a failed create) is cleaned up instead of blocking the workspace.
func TestAbandonedManagedWorktreeReservationIsCleaned(t *testing.T) {
	f := newManagedFixture(t)
	db := f.state.registry.db
	common := commonGitDirectory(f.repo)
	head, err := managedOID(t.Context(), f.repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	leak := func(id string) {
		t.Helper()
		if _, err := db.Exec("INSERT INTO managed_worktrees(id,project,source,base,ref,common,status,verified_source) VALUES(?,?,?,?,?,?,'creating',1)",
			id, f.projectID(), f.ws.ID, head, "refs/heads/main", common); err != nil {
			t.Fatal(err)
		}
	}

	// Reclaim clears it, without a reviewed revision: there is nothing to review.
	leak(managedRequestID(1))
	var item managedWorkspace
	f.call(t, "POST", f.base+"/"+managedRequestID(1)+"/reclaim", obj{}, 200, &item)
	if item.Status != "removed" {
		t.Fatalf("reclaimed reservation: %+v", item)
	}
	if rows := f.rows(t); len(rows) != 0 {
		t.Fatalf("reclaim kept the reservation: %v", rows)
	}

	// The unregister check and the list clear it too.
	leak(managedRequestID(2))
	if f.state.managedTrees.busy(f.ws.ID) {
		t.Fatal("a reservation without a directory keeps the workspace from being unregistered")
	}
	leak(managedRequestID(3))
	var list struct{ Items []managedWorkspace }
	f.call(t, "GET", f.base, nil, 200, &list)
	if len(list.Items) != 0 || len(f.rows(t)) != 0 {
		t.Fatalf("abandoned reservations remain: %+v %v", list.Items, f.rows(t))
	}

	// Eight of them do not use up the limit.
	for n := range 8 {
		leak(managedRequestID(30 + n))
	}
	f.call(t, "POST", f.base, obj{"requestId": managedRequestID(50), "branch": "feature/ok"}, 200, &item)
	if item.Status != "ready" {
		t.Fatalf("create next to abandoned reservations: %+v", item)
	}
	if rows := f.rows(t); len(rows) != 1 || rows[managedRequestID(50)] != "ready" {
		t.Fatalf("rows after cleanup: %v", rows)
	}
}

// Crash recovery is unchanged: a reservation that lost its Daemon before the
// worktree was added completes under the same request ID, and one whose
// directory exists is kept for that retry.
func TestManagedWorktreeReservationStillRecoversWithTheSameRequest(t *testing.T) {
	f := newManagedFixture(t)
	db := f.state.registry.db
	head, err := managedOID(t.Context(), f.repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	id := managedRequestID(7)
	if _, err := db.Exec("INSERT INTO managed_worktrees(id,project,source,base,ref,common,status,verified_source) VALUES(?,?,?,?,?,?,'creating',1)",
		id, f.projectID(), f.ws.ID, head, "refs/heads/main", commonGitDirectory(f.repo)); err != nil {
		t.Fatal(err)
	}
	var item managedWorkspace
	f.call(t, "POST", f.base, obj{"requestId": id, "branch": "feature/recovered"}, 200, &item)
	if item.Status != "ready" || item.Base != head || item.Workspace == "" {
		t.Fatalf("recovered create: %+v", item)
	}

	// Directory present, registration interrupted: kept, busy, and completed
	// by the same request.
	if _, err := db.Exec("UPDATE managed_worktrees SET status='creating',child='' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if !f.state.managedTrees.busy(f.ws.ID) {
		t.Fatal("a reservation with a directory must keep the workspace registered")
	}
	var list struct{ Items []managedWorkspace }
	f.call(t, "GET", f.base, nil, 200, &list)
	if len(list.Items) != 1 || list.Items[0].Status != "creating" {
		t.Fatalf("a reservation with a directory must stay listed: %+v", list.Items)
	}
	f.call(t, "POST", f.base+"/"+id+"/reclaim", obj{}, 400, nil)
	var again managedWorkspace
	f.call(t, "POST", f.base, obj{"requestId": id, "branch": "feature/recovered"}, 200, &again)
	if again != item {
		t.Fatalf("replay changed the worktree: %+v != %+v", again, item)
	}
}

func (f managedFixture) projectID() string {
	for id, project := range f.state.projects {
		if _, ok := project.workspace(f.ws.ID); ok {
			return id
		}
	}
	return ""
}

// leftReservation stands for a create an earlier Daemon did not finish: the
// row is still `creating` and `git worktree add` made the directory.
func (f managedFixture) leftReservation(t *testing.T, n int) (string, string) {
	t.Helper()
	head, err := managedOID(t.Context(), f.repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	id := managedRequestID(n)
	if _, err := f.state.registry.db.Exec("INSERT INTO managed_worktrees(id,project,source,base,ref,common,status,verified_source) VALUES(?,?,?,?,?,?,'creating',1)",
		id, f.projectID(), f.ws.ID, head, "refs/heads/main", commonGitDirectory(f.repo)); err != nil {
		t.Fatal(err)
	}
	dir := managedDir(id, false)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	lifecycleGit(t, "-C", f.repo, "worktree", "add", "-q", "--detach", dir, head)
	return id, dir
}

// At startup, a reservation of an earlier Daemon whose directory is only
// the start of its own checkout is reclaimed; one whose directory holds
// anything else is kept with its files.
func TestStartupReclaimsHalfMadeManagedWorktrees(t *testing.T) {
	f := newManagedFixture(t)
	// Stopped part-way through the checkout: a file is not written yet.
	half, halfDir := f.leftReservation(t, 1)
	if err := os.Remove(filepath.Join(halfDir, "code.txt")); err != nil {
		t.Fatal(err)
	}
	// Complete checkout, never registered.
	whole, wholeDir := f.leftReservation(t, 2)
	// Someone worked in this one: it must stay.
	worked, workedDir := f.leftReservation(t, 3)
	if err := os.WriteFile(filepath.Join(workedDir, "mine.txt"), []byte("user work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	edited, editedDir := f.leftReservation(t, 4)
	if err := os.WriteFile(filepath.Join(editedDir, "code.txt"), []byte("edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Only the directory was made.
	empty := managedRequestID(5)
	if _, err := f.state.registry.db.Exec("INSERT INTO managed_worktrees(id,project,source,base,ref,common,status,verified_source) SELECT ?,project,source,base,ref,common,status,1 FROM managed_worktrees WHERE id=?", empty, half); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(managedDir(empty, false), 0o700); err != nil {
		t.Fatal(err)
	}

	f.state.managedTrees.recoverReservations(t.Context())

	rows := f.rows(t)
	for _, id := range []string{half, whole, empty} {
		if _, kept := rows[id]; kept {
			t.Fatalf("reservation %s of an earlier Daemon was not reclaimed: %v", id, rows)
		}
		if _, err := os.Lstat(managedDir(id, false)); !os.IsNotExist(err) {
			t.Fatalf("the reclaimed reservation %s left its directory: %v", id, err)
		}
	}
	for _, id := range []string{worked, edited} {
		if rows[id] != "creating" {
			t.Fatalf("a reservation whose directory holds other files was dropped: %v", rows)
		}
	}
	if data, err := os.ReadFile(filepath.Join(workedDir, "mine.txt")); err != nil || string(data) != "user work\n" {
		t.Fatalf("user work in a kept reservation: %q %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(editedDir, "code.txt")); err != nil || string(data) != "edited\n" {
		t.Fatalf("user edit in a kept reservation: %q %v", data, err)
	}
	list := fixtureGitOutput(t, f.repo, "worktree", "list", "--porcelain")
	if strings.Contains(list, halfDir) || strings.Contains(list, wholeDir) || !strings.Contains(list, workedDir) {
		t.Fatalf("worktrees after recovery:\n%s", list)
	}
}

// A create that registered its Workspace and stopped before recording it is
// finished at startup instead of being removed.
func TestStartupFinishesARegisteredManagedWorktree(t *testing.T) {
	f := newManagedFixture(t)
	id, dir := f.leftReservation(t, 1)
	updated, err := f.state.registry.attachWorkspace(f.projectID(), dir, false)
	if err != nil {
		t.Fatal(err)
	}
	f.state.projects[updated.ID] = updated
	f.state.managedTrees.recoverReservations(t.Context())
	var child, status string
	if err := f.state.registry.db.QueryRow("SELECT child,status FROM managed_worktrees WHERE id=?", id).Scan(&child, &status); err != nil {
		t.Fatal(err)
	}
	ws, _ := updated.workspace(child)
	if status != "ready" || ws.Directory != dir {
		t.Fatalf("registered reservation after startup: status %q child %q", status, child)
	}
	if _, err := os.Stat(filepath.Join(dir, "code.txt")); err != nil {
		t.Fatalf("the registered worktree lost its checkout: %v", err)
	}
}
