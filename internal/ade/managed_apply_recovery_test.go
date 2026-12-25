package ade

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (f managedFixture) forReview(t *testing.T) (managedWorkspace, string, obj) {
	t.Helper()
	var item managedWorkspace
	f.call(t, "POST", f.base, obj{"requestId": managedRequestID(12), "branch": "trial"}, 200, &item)
	path := f.base + "/" + item.ID
	makeGitFile(t, item.Directory, "code.txt", "proposed\n")
	var review managedReview
	f.call(t, "GET", path+"/review", nil, 200, &review)
	if !review.Applicable || review.Revision == "" {
		t.Fatalf("unavailable review: %s", review.Reason)
	}
	return item, path, obj{"revision": review.Revision}
}

// Git can update the branch before the Daemon records the final receipt.
// Retry that exact operation and verify both the commit and its parent.
func TestManagedApplyAfterInterruptedStatusWrite(t *testing.T) {
	f := newManagedFixture(t)
	item, path, review := f.forReview(t)
	db := f.state.registry.db
	if _, err := db.Exec("CREATE TRIGGER interrupt BEFORE UPDATE OF status ON managed_worktrees WHEN NEW.status='applied' BEGIN SELECT RAISE(ABORT,'disk full'); END"); err != nil {
		t.Fatal(err)
	}
	f.call(t, "POST", path+"/apply", review, 409, nil)
	current := strings.TrimSpace(fixtureGitOutput(t, f.repo, "rev-parse", "HEAD"))
	if current == item.Base || f.rows(t)[item.ID] != "applying" {
		t.Fatal("not at the commit/receipt boundary")
	}
	if _, err := db.Exec("DROP TRIGGER interrupt"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		var got managedWorkspace
		f.call(t, "POST", path+"/apply", review, 200, &got)
		if got.Status != "applied" || got.Commit != current || f.rows(t)[item.ID] != "applied" {
			t.Fatalf("recovered state %s %s", got.Status, got.Commit)
		}
		if head := strings.TrimSpace(fixtureGitOutput(t, f.repo, "rev-parse", "HEAD")); head != current {
			t.Fatal("retry made a second commit")
		}
		if parent := strings.TrimSpace(fixtureGitOutput(t, f.repo, "rev-parse", "HEAD^")); parent != item.Base {
			t.Fatal("unexpected parent")
		}
	}
}

func TestManagedReclaimKeepsUntrackedFilesAfterReceiptFailure(t *testing.T) {
	f := newManagedFixture(t)
	item, path, _ := f.forReview(t)
	makeGitFile(t, item.Directory, "notes.txt", "keep me")
	var review managedReview
	f.call(t, "GET", path+"/review", nil, 200, &review)
	db := f.state.registry.db
	if _, err := db.Exec("CREATE TRIGGER interrupted BEFORE UPDATE OF status ON managed_worktrees WHEN NEW.status='archived' BEGIN SELECT RAISE(ABORT,'disk full'); END"); err != nil {
		t.Fatal(err)
	}
	f.call(t, "POST", path+"/reclaim", obj{"revision": review.Revision}, 409, nil)
	if f.rows(t)[item.ID] != "reclaiming" {
		t.Fatal("not at the archive/receipt boundary")
	}
	f.call(t, "POST", path+"/reclaim", obj{}, 409, nil)
	if _, err := db.Exec("DROP TRIGGER interrupted"); err != nil {
		t.Fatal(err)
	}
	var got managedWorkspace
	f.call(t, "POST", path+"/reclaim", obj{}, 200, &got)
	if got.Status != "archived" || got.Directory != managedDir(item.ID, true) {
		t.Fatalf("archive state: %s", got.Status)
	}
	if data, err := os.ReadFile(filepath.Join(got.Directory, "notes.txt")); err != nil || string(data) != "keep me" {
		t.Fatal("untracked file lost", err)
	}
	if _, ok := f.state.projects[item.Project].workspace(item.Workspace); ok {
		t.Fatal("the moved folder is still active")
	}
	f.call(t, "GET", path+"/review", nil, 409, nil)
}

func TestManagedWritesWaitForWorkAndAnExplicitReview(t *testing.T) {
	f := newManagedFixture(t)
	item, path, review := f.forReview(t)
	f.call(t, "GET", f.base+"/missing/review", nil, 404, nil)
	f.call(t, "POST", path+"/unknown", review, 404, nil)
	f.call(t, "POST", path+"/apply", obj{}, 400, nil)
	f.call(t, "POST", path+"/reclaim", obj{}, 400, nil)
	for _, workspace := range []string{f.ws.ID, item.Workspace} {
		for _, row := range []Session{
			{Status: "running", Attention: Attention{Known: true}},
			{Status: "idle", Attention: Attention{Known: false}},
			{Status: "idle", Attention: Attention{Known: true, Questions: 1}},
		} {
			row.Workspace = workspace
			f.state.sessions["fixture~pending"] = row
			f.call(t, "POST", path+"/apply", review, 409, nil)
			f.call(t, "POST", path+"/reclaim", review, 409, nil)
		}
	}
	delete(f.state.sessions, "fixture~pending")
	if f.rows(t)[item.ID] != "ready" || readFixture(t, filepath.Join(f.repo, "code.txt")) != "baseline\n" {
		t.Fatal("a refused action altered the source")
	}
	if _, err := f.state.registry.db.Exec("UPDATE managed_worktrees SET child='missing' WHERE id=?", item.ID); err != nil {
		t.Fatal(err)
	}
	f.call(t, "POST", path+"/apply", review, 409, nil)
	f.call(t, "POST", path+"/reclaim", review, 409, nil)
	if _, err := os.Stat(item.Directory); err != nil {
		t.Fatal("unregistered child removed", err)
	}
}
