package ade

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagedWorktreeAppliesReviewedCommitAndPreservesUntrackedOnReclaim(t *testing.T) {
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
	defer reg.db.Close()
	s := newState()
	s.registry = reg
	s.projects[projects[0].ID] = projects[0]
	ws := projects[0].Workspaces[0]
	base := "/api/workspaces/" + ws.ID + "/managed-worktrees"
	mux := http.NewServeMux()
	s.managedTrees.routes(mux)
	call := func(method, path string, body any, expected int, out any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(string(raw))))
		if w.Code != expected {
			t.Fatalf("%s %s returned %d: %s", method, path, w.Code, w.Body.String())
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var item managedWorkspace
	req := obj{"requestId": strings.Repeat("a", 32), "branch": "feature/review"}
	call("POST", base, req, 200, &item)
	if item.Workspace == "" || item.Workspace == ws.ID || item.Base == "" {
		t.Fatal(item)
	}
	scoped := base + "/" + item.ID
	var same managedWorkspace
	call("POST", base, req, 200, &same)
	if same != item {
		t.Fatal("request replay duplicated worktree")
	}
	// Interrupted registration can replay without replacing the child or files.
	if _, err := reg.db.Exec("UPDATE managed_worktrees SET status='creating',child='' WHERE id=?", item.ID); err != nil {
		t.Fatal(err)
	}
	call("POST", base, req, 200, &same)
	if same != item {
		t.Fatalf("create replay moved the registered child: %#v", same)
	}

	// A different linked checkout's administrative pointer must not be adopted.
	impostor := strings.Repeat("b", 32)
	fakeDir := managedDir(impostor, false)
	if err := os.Mkdir(fakeDir, 0700); err != nil {
		t.Fatal(err)
	}
	link, err := os.ReadFile(filepath.Join(item.Directory, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeDir, ".git"), link, 0600); err != nil {
		t.Fatal(err)
	}
	if commonGitDirectory(fakeDir) != commonGitDirectory(repo) {
		t.Fatal("fixture does not imitate matching common directory")
	}
	if _, err := reg.db.Exec("INSERT INTO managed_worktrees(id,project,source,base,ref,common,status) VALUES(?,?,?,?,?,?,'creating')", impostor, item.Project, item.Source, item.Base, item.Branch, commonGitDirectory(repo)); err != nil {
		t.Fatal(err)
	}
	call("POST", base, obj{"requestId": impostor}, 409, nil)
	if len(s.projects[projects[0].ID].Workspaces) != 2 {
		t.Fatal("foreign checkout was registered")
	}
	if err := os.Remove(filepath.Join(fakeDir, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(fakeDir); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.db.Exec("DELETE FROM managed_worktrees WHERE id=?", impostor); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(item.Directory, "code.txt")
	if err = os.WriteFile(path, []byte("approved change\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var review managedReview
	call("GET", scoped+"/review", nil, 200, &review)
	if !review.Applicable || !strings.Contains(review.Patch, "+approved change") {
		t.Fatal(review)
	}
	// Only an unverified legacy row can be rebound. Multiple branches at
	// the same base must never be selected without the operator's input.
	lifecycleGit(t, "-C", repo, "branch", "alternate", item.Base)
	call("POST", scoped+"/repair-source", obj{"revision": review.Revision, "sourceRef": "refs/heads/main"}, 409, nil)
	if _, err := reg.db.Exec("UPDATE managed_worktrees SET ref=?, verified_source=0 WHERE id=?", "refs/heads/feature/review", item.ID); err != nil {
		t.Fatal(err)
	}
	call("GET", scoped+"/review", nil, 200, &review)
	if review.Applicable || review.SourceCandidate != "refs/heads/main" {
		t.Fatal(review)
	}
	call("POST", scoped+"/repair-source", obj{"revision": review.Revision, "sourceRef": "refs/heads/alternate"}, 409, nil)
	call("POST", scoped+"/repair-source", obj{"revision": review.Revision, "sourceRef": review.SourceCandidate}, 200, &same)
	call("POST", scoped+"/apply", obj{"revision": review.Revision}, 409, nil)
	review = managedReview{}
	call("GET", scoped+"/review", nil, 200, &review)
	if !review.Applicable || review.SourceCandidate != "" {
		t.Fatal(review)
	}
	if err = os.WriteFile(filepath.Join(repo, "unrelated"), []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	call("POST", scoped+"/apply", obj{"revision": review.Revision}, 409, nil)
	var conflict managedReview
	call("GET", scoped+"/review", nil, 200, &conflict)
	if conflict.Applicable || conflict.Reason == "" {
		t.Fatal(conflict)
	}
	if err = os.Remove(filepath.Join(repo, "unrelated")); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("new change\n"), 0600); err != nil {
		t.Fatal(err)
	}
	call("POST", scoped+"/apply", obj{"revision": review.Revision}, 409, nil)
	call("GET", scoped+"/review", nil, 200, &review)
	call("POST", scoped+"/apply", obj{"revision": review.Revision}, 200, &same)
	content, err := os.ReadFile(filepath.Join(repo, "code.txt"))
	if err != nil || string(content) != "new change\n" || same.Status != "applied" {
		t.Fatal(string(content), err, same)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git", "info", "exclude"), []byte("notes.tmp\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(item.Directory, "untracked.txt"), []byte("also keep this file"), 0600); err != nil {
		t.Fatal(err)
	}
	large := filepath.Join(item.Directory, "large.txt")
	if err := os.WriteFile(large, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(large, managedSnapshotBytes+1); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(item.Directory, "notes.tmp"), []byte("keep this file"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := managedGit(context.Background(), repo, "", 256, "count-objects")
	if err != nil {
		t.Fatal(err)
	}
	call("GET", scoped+"/review", nil, 200, &review)
	after, err := managedGit(context.Background(), repo, "", 256, "count-objects")
	if err != nil || string(before) != string(after) {
		t.Fatal("oversized review wrote Git objects")
	}
	if review.Applicable || review.Patch != "" || review.Revision == "" {
		t.Fatalf("expected archive-only review: %#v", review)
	}
	// Simulate Git moving the directory just before its backlink was updated.
	dest := managedDir(item.ID, true)
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(item.Directory, dest); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.db.Exec("UPDATE managed_worktrees SET status='reclaiming' WHERE id=?", item.ID); err != nil {
		t.Fatal(err)
	}
	// A managed Provider that reads project config holds the worktree's
	// folder: archiving it takes the folder away from Native.
	held := item.Directory
	native := &trustNative{own: filepath.Join(root, "home"), loaded: []string{filepath.Join(root, "home"), held}}
	server := httptest.NewServer(native)
	defer server.Close()
	reads := &Provider{Config: Config{ID: "reads", Protocol: "v2", Profile: t.TempDir()}, epoch: "gen",
		address: server.URL, client: server.Client(), exited: make(chan struct{}), trust: s.trust}
	s.mu.Lock()
	s.providers[reads.ID] = reads
	s.controls = map[string]*providerControl{reads.ID: {config: reads.Config, lifecycle: "running"}}
	s.health[reads.ID] = Health{Process: true, API: true, Stream: true}
	s.mu.Unlock()
	// What is left needs no review, and there is nothing to review.
	var left obj
	call("GET", scoped+"/review", nil, 200, &left)
	if left["moved"] != true {
		t.Fatalf("a review of what was moved: %v", left)
	}
	call("POST", scoped+"/reclaim", obj{}, 200, &same)
	if got := native.sent("DELETE /api/debug/location"); len(got) != 1 || !strings.Contains(got[0], "location[directory]="+held+" ") {
		t.Fatalf("the archived worktree's folder was not taken from the Provider: %q", native.seen)
	}
	if info, err := os.Stat(filepath.Join(dest, "large.txt")); err != nil || info.Size() != managedSnapshotBytes+1 {
		t.Fatalf("oversized file lost during repair: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "untracked.txt")); err != nil || string(data) != "also keep this file" {
		t.Fatalf("untracked file lost: %q %v", data, err)
	}
	backlink, err := managedWorktreeBacklink(context.Background(), dest)
	if err != nil || backlink != filepath.Join(dest, ".git") {
		t.Fatalf("archive backlink %s %v", backlink, err)
	}
	if same.Status != "archived" || same.Directory == item.Directory {
		t.Fatal(same)
	}
	kept, err := os.ReadFile(filepath.Join(same.Directory, "notes.tmp"))
	if err != nil || string(kept) != "keep this file" {
		t.Fatal(err)
	}
	if len(s.projects[projects[0].ID].Workspaces) != 1 || s.managedTrees.busy(ws.ID) {
		t.Fatal("retained managed workspace registration")
	}
	if err := checkManagedRepo(context.Background(), same.Directory, commonGitDirectory(repo)); err != nil {
		t.Fatal(err)
	}
}

func TestManagedMergeRefusesIgnoredCollisionAndWrongBranch(t *testing.T) {
	root := t.TempDir()
	parent := lifecycleDirectory(t, filepath.Join(root, "parent"))
	child := filepath.Join(root, "child")
	git := func(dir string, args ...string) { lifecycleGit(t, append([]string{"-C", dir}, args...)...) }
	git(parent, "init", "-b", "main")
	git(parent, "config", "user.name", "test")
	git(parent, "config", "user.email", "test@example.invalid")
	git(parent, "commit", "--allow-empty", "-qm", "base")
	ctx := context.Background()
	base, err := managedOID(ctx, parent, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	git(parent, "worktree", "add", "--detach", child, base)
	if err := os.WriteFile(filepath.Join(parent, ".git", "info", "exclude"), []byte("private.txt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(parent, "private.txt")
	if err := os.WriteFile(secret, []byte("original ignored bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child, "private.txt"), []byte("reviewed candidate"), 0600); err != nil {
		t.Fatal(err)
	}
	git(child, "add", "-f", "private.txt")
	git(child, "commit", "-qm", "candidate")
	oid, err := managedOID(ctx, child, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	work := managedWorkspace{Base: base, Commit: oid, Branch: "refs/heads/main", Common: commonGitDirectory(parent)}
	if err := mergeManaged(ctx, parent, work); err == nil {
		t.Fatal("ignored source collision was overwritten")
	}
	if data, err := os.ReadFile(secret); err != nil || string(data) != "original ignored bytes" {
		t.Fatalf("ignored file lost: %q %v", data, err)
	}
	if err := os.Remove(secret); err != nil {
		t.Fatal(err)
	}
	git(parent, "switch", "-c", "other")
	if err := mergeManaged(ctx, parent, work); err == nil {
		t.Fatal("commit was applied to a different branch at the same base")
	}
	raw, err := exec.Command("git", "-C", parent, "rev-parse", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(raw)) != base {
		t.Fatalf("other branch changed: %s %v", raw, err)
	}
}
