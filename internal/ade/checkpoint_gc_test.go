package ade

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckpointGCRetentionAndLegacyRecovery(t *testing.T) {
	dir := initTestGitRepo(t)
	t.Setenv("EZ_CODE_INSTANCE_ROOT", t.TempDir())
	s := promptTestState(t, filepath.Join(t.TempDir(), "checkpoints.db"))
	if err := initCheckpoints(s.registry.db); err != nil {
		t.Fatal(err)
	}
	s.projects["p"] = Project{ID: "p", Workspaces: []Workspace{{ID: "w", Directory: dir}}}
	row := Session{Project: "p", Workspace: "w", Key: "provider~session"}
	ctx := context.Background()
	path := filepath.Join(dir, "notes")
	if err := os.WriteFile(path, []byte("private draft"), 0600); err != nil {
		t.Fatal(err)
	}
	tree, err := captureWorkspaceTree(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := range maxCheckpointsPerSession {
		id := fmt.Sprintf("cp_%024x", i)
		_, err = s.registry.db.Exec("INSERT INTO session_checkpoints(id,session,project,workspace,tree_oid,created) VALUES(?,?,?,?,?,?)", id, row.Key, row.Project, row.Workspace, tree, i)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err = s.recoverCheckpointRefs(ctx); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("next draft"), 0600); err != nil {
		t.Fatal(err)
	}
	s.recordTurnCheckpoint(ctx, row, "msg_test", "second")
	refs, err := readGit(ctx, dir, 16<<10, "for-each-ref", "--format=%(refname)", "refs/worktree/ez-code/checkpoints/")
	if err != nil || len(strings.Fields(string(refs))) != 50 || strings.Contains(string(refs), fmt.Sprintf("/cp_%024x\n", 0)) {
		t.Fatal("unexpected retained references", string(refs), err)
	}
	if _, err = readGit(ctx, dir, 1024, "gc", "--prune=now"); err != nil {
		t.Fatal(err)
	}
	if err = restoreWorkspaceTree(ctx, dir, tree, true); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "private draft" {
		t.Fatal(string(b), err)
	}
	_, err = s.registry.db.Exec("UPDATE session_checkpoints SET tree_oid=? WHERE rowid=(SELECT max(rowid) FROM session_checkpoints)", strings.Repeat("1", 40))
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.syncCheckpointRefs(ctx, "p", "w", row.Key, dir, true)
	if err != nil || len(list) != 50 || list[0].Unavailable == "" {
		t.Fatal("missing object must be visible as unavailable", err)
	}
}
