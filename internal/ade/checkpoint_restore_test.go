package ade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// handEdits leaves the kinds of user change a restore overwrites: an edit to
// a tracked file, an edit to a tracked file that .gitignore now covers, a new
// untracked file, a deleted tracked file and a staged file.
func (f *checkpointFixture) handEdits() map[string]string {
	f.t.Helper()
	f.write("app.go", "package main // edited by hand\n")
	f.write("keep.txt", "kept by hand\n")
	f.write("mine/notes.txt", "written by hand\n")
	if err := os.Remove(filepath.Join(f.dir, "gone.txt")); err != nil {
		f.t.Fatal(err)
	}
	f.write("staged.txt", "staged by hand\n")
	f.git("add", "staged.txt")
	return f.snapshot()
}

func (f *checkpointFixture) snapshot() map[string]string {
	f.t.Helper()
	state := map[string]string{}
	for _, name := range []string{"app.go", "keep.txt", "mine/notes.txt", "gone.txt", "staged.txt", ".gitignore", "agent.txt"} {
		state[name] = f.read(name)
	}
	state["<index>"] = f.git("ls-files", "--stage")
	return state
}

func (f *checkpointFixture) expect(what string, want map[string]string) {
	f.t.Helper()
	got := f.snapshot()
	for name, body := range want {
		if got[name] != body {
			f.t.Fatalf("%s: %s = %q, want %q", what, name, got[name], body)
		}
	}
}

// restorableFixture has a committed tracked-but-ignored file and one turn checkpoint.
func restorableFixture(t *testing.T) (*checkpointFixture, string, map[string]string) {
	t.Helper()
	f := newCheckpointFixture(t)
	f.write("gone.txt", "tracked\n")
	f.write(".gitignore", "keep.txt\n")
	f.git("add", "-A")
	f.git("-c", "user.name=Test", "-c", "user.email=test@local", "commit", "-qm", "ignore keep")
	f.write("agent.txt", "before the turn\n")
	id := f.checkpoint("msg_1", "first prompt")
	return f, id, f.snapshot()
}

func preRestoreRows(f *checkpointFixture) []SessionCheckpoint {
	f.t.Helper()
	rows, err := f.s.registry.db.Query("SELECT id,message_id,label,tree_oid FROM session_checkpoints WHERE session=? AND message_id LIKE 'prerestore:%' ORDER BY created,rowid", f.row.Key)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []SessionCheckpoint
	for rows.Next() {
		var cp SessionCheckpoint
		if err := rows.Scan(&cp.ID, &cp.MessageID, &cp.Label, &cp.TreeOID); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, cp)
	}
	return out
}

func TestCheckpointRestoreKeepsThePreRestoreStateAndUndoBringsItBack(t *testing.T) {
	f, checkpoint, atCheckpoint := restorableFixture(t)
	byHand := f.handEdits()

	out := f.restore(checkpoint, http.StatusOK)
	undo, _ := out["undo"].(string)
	if out["ok"] != true || out["id"] != checkpoint || undo == "" || undo == checkpoint {
		t.Fatalf("restore answer = %v", out)
	}
	// The working tree is the checkpoint; the user's index is never touched.
	want := map[string]string{}
	for name, body := range atCheckpoint {
		want[name] = body
	}
	want["<index>"], want["staged.txt"] = byHand["<index>"], "<missing>"
	f.expect("after restore", want)

	rows := preRestoreRows(f)
	if len(rows) != 1 || rows[0].ID != undo || rows[0].MessageID != "prerestore:"+checkpoint || rows[0].Label != "복원 전 상태" {
		t.Fatalf("pre-restore rows = %+v", rows)
	}
	if refs := f.refs(f.row.Project, f.row.Workspace); len(refs) != 2 || !strings.Contains(strings.Join(refs, " "), undo) {
		t.Fatalf("pre-restore snapshot has no protective ref: %v", refs)
	}
	// A v0.7.0 web client matches the list to turns by label; it never sees these rows.
	if list := f.list(http.StatusOK); len(list) != 1 || list[0].ID != checkpoint {
		t.Fatalf("list = %+v", list)
	}
	if refs := f.refs(f.row.Project, f.row.Workspace); len(refs) != 2 {
		t.Fatalf("listing dropped the pre-restore ref: %v", refs)
	}

	// Undo survives a collection and returns every hand change.
	f.git("gc", "--prune=now")
	again := f.restore(undo, http.StatusOK)
	f.expect("after undo", byHand)
	redo, _ := again["undo"].(string)
	if redo == "" || redo == undo || redo == checkpoint {
		t.Fatalf("undo answer = %v", again)
	}
	// Undo is itself undoable.
	f.restore(redo, http.StatusOK)
	f.expect("after undoing the undo", want)
	if rows := preRestoreRows(f); len(rows) != 3 || rows[2].MessageID != "prerestore:"+redo {
		t.Fatalf("pre-restore rows after undo = %+v", rows)
	}
}

func TestPreRestoreSnapshotsHaveTheirOwnRetention(t *testing.T) {
	f, checkpoint, _ := restorableFixture(t)
	tree := strings.TrimSpace(f.git("rev-parse", "HEAD^{tree}"))
	for i := 1; i < maxCheckpointsPerSession; i++ {
		if _, err := f.s.registry.db.Exec("INSERT INTO session_checkpoints(id,session,project,workspace,message_id,label,tree_oid,created) VALUES(?,?,?,?,?,?,?,?)",
			fmt.Sprintf("cp_%024x", i), f.row.Key, f.row.Project, f.row.Workspace, fmt.Sprintf("msg_old%d", i), "old", tree, i); err != nil {
			t.Fatal(err)
		}
	}
	var undo []string
	for i := range maxPreRestorePerSession + 2 {
		f.write("agent.txt", fmt.Sprintf("edit %d\n", i))
		undo = append(undo, f.restore(checkpoint, http.StatusOK)["undo"].(string))
	}
	count := func() (regular, pre int) {
		t.Helper()
		if err := f.s.registry.db.QueryRow(`SELECT count(*) FILTER (WHERE message_id NOT LIKE 'prerestore:%'), count(*) FILTER (WHERE message_id LIKE 'prerestore:%')
			FROM session_checkpoints WHERE session=?`, f.row.Key).Scan(&regular, &pre); err != nil {
			t.Fatal(err)
		}
		return regular, pre
	}
	if regular, pre := count(); regular != maxCheckpointsPerSession || pre != maxPreRestorePerSession {
		t.Fatalf("rows = %d regular, %d pre-restore", regular, pre)
	}
	if list := f.list(http.StatusOK); len(list) != maxCheckpointsPerSession {
		t.Fatalf("list has %d checkpoints", len(list))
	}
	refs := strings.Join(f.refs(f.row.Project, f.row.Workspace), " ")
	if n := len(strings.Fields(refs)); n != maxCheckpointsPerSession+maxPreRestorePerSession || strings.Contains(refs, undo[0]) || strings.Contains(refs, undo[1]) || !strings.Contains(refs, undo[len(undo)-1]) {
		t.Fatalf("%d refs, oldest pre-restore kept or newest missing", n)
	}
	f.restore(undo[0], http.StatusNotFound)

	// A new turn evicts the oldest turn checkpoint, never a pre-restore snapshot.
	f.write("agent.txt", "next turn\n")
	f.checkpoint("msg_next", "next prompt")
	if regular, pre := count(); regular != maxCheckpointsPerSession || pre != maxPreRestorePerSession {
		t.Fatalf("rows after a new turn = %d regular, %d pre-restore", regular, pre)
	}
	// Restoring the oldest kept snapshot does not prune it from under itself.
	oldest := undo[2]
	f.restore(oldest, http.StatusOK)
	if got := f.read("agent.txt"); got != "edit 2\n" {
		t.Fatalf("oldest pre-restore snapshot restored %q", got)
	}
	if _, err := f.s.findCheckpoint(f.row.Key, oldest); err != nil {
		t.Fatalf("the snapshot being restored was pruned: %v", err)
	}
	if regular, pre := count(); regular != maxCheckpointsPerSession || pre != maxPreRestorePerSession {
		t.Fatalf("rows after restoring the oldest snapshot = %d regular, %d pre-restore", regular, pre)
	}
	if n := len(f.refs(f.row.Project, f.row.Workspace)); n != maxCheckpointsPerSession+maxPreRestorePerSession {
		t.Fatalf("%d refs after restoring the oldest snapshot", n)
	}
}

func TestCheckpointRestoreIsRefusedWithoutThePreRestoreSnapshot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission bits do not stop root")
	}
	f, checkpoint, _ := restorableFixture(t)
	// Five snapshots from earlier restores; a refused restore removes none.
	for i := range maxPreRestorePerSession {
		f.write("agent.txt", fmt.Sprintf("edit %d\n", i))
		f.restore(checkpoint, http.StatusOK)
	}
	earlier := preRestoreRows(f)
	unchanged := func(when string) {
		t.Helper()
		now := preRestoreRows(f)
		if len(now) != len(earlier) || now[0].ID != earlier[0].ID || now[len(now)-1].ID != earlier[len(earlier)-1].ID {
			t.Fatalf("%s: pre-restore rows changed from %d to %d", when, len(earlier), len(now))
		}
	}
	byHand := f.handEdits()
	// The snapshot cannot get its protective ref.
	refs := filepath.Join(f.dir, ".git", strings.TrimSuffix(checkpointRefPrefix(f.row.Project, f.row.Workspace, f.row.Key), "/"))
	if err := os.Chmod(refs, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(refs, 0700) })
	out := f.restore(checkpoint, http.StatusConflict)
	if !strings.Contains(out["body"].(string), "복원하지 않았습니다") {
		t.Fatalf("refusal = %v", out)
	}
	f.expect("after a refused restore", byHand)
	unchanged("after a refused restore")

	// Nor can the working tree be captured at all.
	if err := os.Chmod(refs, 0700); err != nil {
		t.Fatal(err)
	}
	f.write("unreadable.txt", "secret")
	if err := os.Chmod(filepath.Join(f.dir, "unreadable.txt"), 0); err != nil {
		t.Fatal(err)
	}
	out = f.restore(checkpoint, http.StatusConflict)
	if !strings.Contains(out["body"].(string), "복원하지 않았습니다") {
		t.Fatalf("refusal = %v", out)
	}
	f.expect("after a second refused restore", byHand)
	unchanged("after a second refused restore")
}

func TestCheckpointRestoreKeepsIgnoredFileThatTheCheckpointOverwrites(t *testing.T) {
	f := newCheckpointFixture(t)
	f.write("local.env", "from the checkpoint\n")
	checkpoint := f.checkpoint("msg_1", "first prompt")
	// The user starts ignoring the file and keeps editing it.
	f.write(".gitignore", "local.env\n")
	f.write("local.env", "edited by hand\n")
	undo := f.restore(checkpoint, http.StatusOK)["undo"].(string)
	if got := f.read("local.env"); got != "from the checkpoint\n" {
		t.Fatalf("restored local.env = %q", got)
	}
	f.restore(undo, http.StatusOK)
	if got, ignore := f.read("local.env"), f.read(".gitignore"); got != "edited by hand\n" || ignore != "local.env\n" {
		t.Fatalf("after undo local.env = %q, .gitignore = %q", got, ignore)
	}
}

// A capture that fails leaves no checkpoint for the turn. The list says so
// for that turn instead of leaving the user to find nothing there.
func TestFailedCheckpointCaptureIsListedWithItsReason(t *testing.T) {
	f := newCheckpointFixture(t)
	f.write("ok.txt", "fine\n")
	first := f.checkpoint("msg_1", "first prompt")
	// Git cannot read this new file, so `git add -A` into the snapshot fails.
	f.write("secret.txt", "unreadable\n")
	if err := os.Chmod(filepath.Join(f.dir, "secret.txt"), 0); err != nil {
		t.Fatal(err)
	}
	f.s.recordTurnCheckpoint(t.Context(), f.row, "msg_2", "second prompt")
	var stored int
	if err := f.s.registry.db.QueryRow("SELECT count(*) FROM session_checkpoints WHERE message_id='msg_2'").Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("checkpoint rows for the failed capture = %d, %v", stored, err)
	}
	list := f.list(http.StatusOK)
	if len(list) != 2 || list[1].ID != first || list[1].Unavailable != "" {
		t.Fatalf("list = %+v, want the failure and then the first checkpoint", list)
	}
	failed := list[0]
	if failed.MessageID != "msg_2" || failed.Label != "second prompt" || failed.TreeOID != "" ||
		!strings.HasPrefix(failed.Unavailable, "체크포인트를 저장하지 못했습니다: ") || failed.ID == "" || failed.ID == first {
		t.Fatalf("failed capture is listed as %+v", failed)
	}
	// The entry is a report, not something to restore.
	f.restore(failed.ID, http.StatusNotFound)
}

// A restore that fails part-way and cannot be put back leaves a working tree
// that is neither state. The answer says so and names the pre-restore
// snapshot, which still brings the user's state back.
func TestCheckpointRestoreThatCannotBePutBackNamesTheSafetySnapshot(t *testing.T) {
	f, checkpoint, _ := restorableFixture(t)
	byHand := f.handEdits()
	real := restoreCheckpointTree
	t.Cleanup(func() { restoreCheckpointTree = real })
	calls := 0
	restoreCheckpointTree = func(ctx context.Context, dir, tree string, includeTracked bool) error {
		calls++
		if calls == 1 {
			// The target is written, then Git fails: the tree is changed.
			if err := real(ctx, dir, tree, includeTracked); err != nil {
				return err
			}
			return errors.New("injected restore failure")
		}
		return errors.New("injected revert failure")
	}
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/sessions/"+f.row.Key+"/checkpoints/"+checkpoint+"/restore", nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("restore = %d: %s", rec.Code, rec.Body)
	}
	var answer struct {
		Message string `json:"message"`
		Undo    string `json:"undo"`
		Mixed   bool   `json:"mixed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("the double failure is not reported with the snapshot to recover from: %v: %s", err, rec.Body)
	}
	rows := preRestoreRows(f)
	if len(rows) != 1 || answer.Undo != rows[0].ID || !answer.Mixed ||
		!strings.Contains(answer.Message, "섞여") || !strings.Contains(answer.Message, rows[0].ID) {
		t.Fatalf("answer = %+v, pre-restore rows = %+v", answer, rows)
	}
	// The list keeps saying so after the answer is gone, until a restore succeeds.
	if got := restoreFailureOf(f); got == nil || got["undo"] != answer.Undo || got["checkpoint"] != checkpoint ||
		!strings.Contains(got["message"].(string), "섞여") {
		t.Fatalf("listed restore failure = %v", got)
	}
	restoreCheckpointTree = real
	f.restore(answer.Undo, http.StatusOK)
	f.expect("after recovering from the safety snapshot", byHand)
	if got := restoreFailureOf(f); got != nil {
		t.Fatalf("a successful restore left the failure listed: %v", got)
	}
}

func restoreFailureOf(f *checkpointFixture) map[string]any {
	f.t.Helper()
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/sessions/"+f.row.Key+"/checkpoints", nil))
	var out struct {
		RestoreFailure map[string]any `json:"restoreFailure"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		f.t.Fatalf("checkpoint list = %d: %s", rec.Code, rec.Body)
	}
	return out.RestoreFailure
}
