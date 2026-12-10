package ade

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type checkpointFixture struct {
	t   *testing.T
	s   *State
	mux *http.ServeMux
	dir string
	row Session
}

// newCheckpointFixture registers a Git repository as one Workspace with one session.
func newCheckpointFixture(t *testing.T) *checkpointFixture {
	t.Helper()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", t.TempDir())
	s := promptTestState(t, filepath.Join(t.TempDir(), "checkpoints.db"))
	if err := initCheckpoints(s.registry.db); err != nil {
		t.Fatal(err)
	}
	f := &checkpointFixture{t: t, s: s, mux: http.NewServeMux(), dir: initTestGitRepo(t)}
	s.checkpointRoutes(f.mux)
	f.register("project-1", "ws-1")
	return f
}

// register stands for unregistering the path and registering it again: the
// registry mints new IDs and the Native session returns under the same key.
func (f *checkpointFixture) register(project, workspace string) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	delete(f.s.projects, f.row.Project)
	f.s.projects[project] = Project{ID: project, Workspaces: []Workspace{{ID: workspace, Directory: f.dir}}}
	f.row = Session{Key: "provider~ses_1", Native: "ses_1", Provider: "provider", Project: project, Workspace: workspace}
	f.s.sessions[f.row.Key] = f.row
}

func (f *checkpointFixture) write(name, body string) {
	f.t.Helper()
	path := filepath.Join(f.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *checkpointFixture) read(name string) string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.dir, name))
	if os.IsNotExist(err) {
		return "<missing>"
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func (f *checkpointFixture) git(args ...string) string {
	f.t.Helper()
	out, err := readGit(context.Background(), f.dir, 64<<10, args...)
	if err != nil {
		f.t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

// checkpoint records a turn checkpoint and returns its ID.
func (f *checkpointFixture) checkpoint(message, prompt string) string {
	f.t.Helper()
	f.s.recordTurnCheckpoint(context.Background(), f.row, message, prompt)
	var id string
	if err := f.s.registry.db.QueryRow("SELECT id FROM session_checkpoints WHERE session=? AND message_id=?", f.row.Key, message).Scan(&id); err != nil {
		f.t.Fatalf("checkpoint for %s was not recorded: %v", message, err)
	}
	return id
}

func (f *checkpointFixture) list(status int) []SessionCheckpoint {
	f.t.Helper()
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/sessions/"+f.row.Key+"/checkpoints", nil))
	if rec.Code != status {
		f.t.Fatalf("checkpoint list = %d, want %d: %s", rec.Code, status, rec.Body)
	}
	var out struct{ Checkpoints []SessionCheckpoint }
	if status == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			f.t.Fatal(err)
		}
	}
	return out.Checkpoints
}

func (f *checkpointFixture) restore(id string, status int) map[string]any {
	f.t.Helper()
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/sessions/"+f.row.Key+"/checkpoints/"+id+"/restore", nil))
	if rec.Code != status {
		f.t.Fatalf("restore %s = %d, want %d: %s", id, rec.Code, status, rec.Body)
	}
	out := map[string]any{"body": rec.Body.String()}
	if status == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			f.t.Fatal(err)
		}
	}
	return out
}

func (f *checkpointFixture) refs(project, workspace string) []string {
	f.t.Helper()
	return strings.Fields(f.git("for-each-ref", "--format=%(refname)", checkpointRefPrefix(project, workspace, f.row.Key)))
}

func TestCheckpointsOfReRegisteredPathAreListedReboundAndRestorable(t *testing.T) {
	f := newCheckpointFixture(t)
	f.write("notes.txt", "first")
	first := f.checkpoint("msg_1", "first prompt")
	f.write("notes.txt", "second")
	second := f.checkpoint("msg_2", "second prompt")
	// A row whose tree was never in this repository.
	lost := "cp_" + strings.Repeat("ab", 12)
	if _, err := f.s.registry.db.Exec("INSERT INTO session_checkpoints(id,session,project,workspace,message_id,label,tree_oid,created) VALUES(?,?,?,?,?,?,?,1)",
		lost, f.row.Key, f.row.Project, f.row.Workspace, "msg_0", "lost", strings.Repeat("1", 40)); err != nil {
		t.Fatal(err)
	}
	if got := f.refs("project-1", "ws-1"); len(got) != 2 {
		t.Fatalf("refs before re-registration = %v", got)
	}

	f.register("project-2", "ws-2")
	list := f.list(http.StatusOK)
	if len(list) != 3 {
		t.Fatalf("list after re-registration = %+v", list)
	}
	for _, cp := range list {
		switch cp.ID {
		case first, second:
			if cp.Unavailable != "" || cp.Project != "project-2" || cp.Workspace != "ws-2" {
				t.Fatalf("checkpoint with a live tree was not re-bound: %+v", cp)
			}
		case lost:
			if cp.Unavailable == "" {
				t.Fatalf("checkpoint without its tree is offered for restore: %+v", cp)
			}
		default:
			t.Fatalf("unexpected checkpoint %+v", cp)
		}
	}
	if old, current := f.refs("project-1", "ws-1"), f.refs("project-2", "ws-2"); len(old) != 0 || len(current) != 2 {
		t.Fatalf("refs after re-binding: old prefix %v, current prefix %v", old, current)
	}
	var rebound int
	if err := f.s.registry.db.QueryRow("SELECT count(*) FROM session_checkpoints WHERE project='project-2' AND workspace='ws-2'").Scan(&rebound); err != nil || rebound != 2 {
		t.Fatalf("re-bound rows = %d, %v", rebound, err)
	}

	// The re-bound refs keep the trees through a collection, and a new
	// checkpoint in the same session is protected too.
	f.write("notes.txt", "third")
	third := f.checkpoint("msg_3", "third prompt")
	if got := f.refs("project-2", "ws-2"); len(got) != 3 || !strings.Contains(strings.Join(got, " "), third) {
		t.Fatalf("new checkpoint after re-registration has no ref: %v", got)
	}
	f.git("gc", "--prune=now")
	f.restore(first, http.StatusOK)
	if got := f.read("notes.txt"); got != "first" {
		t.Fatalf("restored notes = %q", got)
	}
	if out := f.restore(lost, http.StatusConflict); !strings.Contains(out["body"].(string), "복원") {
		t.Fatalf("lost checkpoint answer = %v", out)
	}
}

func TestCheckpointRestoreRebindsWithoutAPriorList(t *testing.T) {
	f := newCheckpointFixture(t)
	f.write("notes.txt", "first")
	first := f.checkpoint("msg_1", "first prompt")
	f.write("notes.txt", "later")
	f.register("project-2", "ws-2")
	f.restore(first, http.StatusOK)
	if got := f.read("notes.txt"); got != "first" {
		t.Fatalf("restored notes = %q", got)
	}
}

func TestCheckpointRecoveryLeavesRowsOfAnotherOwnerAlone(t *testing.T) {
	f := newCheckpointFixture(t)
	f.write("notes.txt", "first")
	own := f.checkpoint("msg_1", "first prompt")
	tree := strings.TrimSpace(f.git("rev-parse", "HEAD^{tree}"))
	foreign := "cp_" + strings.Repeat("cd", 12)
	if _, err := f.s.registry.db.Exec("INSERT INTO session_checkpoints(id,session,project,workspace,message_id,label,tree_oid,created) VALUES(?,?,?,?,?,?,?,1)",
		foreign, f.row.Key, "other-project", "other-ws", "msg_0", "foreign", tree); err != nil {
		t.Fatal(err)
	}
	// A re-binding that moved this row's ref and then failed to move the row.
	f.git("update-ref", checkpointRefPrefix("project-1", "ws-1", f.row.Key)+foreign, tree)
	// Startup has only the stored owner, not the live session row.
	if err := f.s.recoverCheckpointRefs(context.Background()); err != nil {
		t.Fatal(err)
	}
	var project string
	if err := f.s.registry.db.QueryRow("SELECT project FROM session_checkpoints WHERE id=?", foreign).Scan(&project); err != nil || project != "other-project" {
		t.Fatalf("recovery re-bound a row without a live session: %q, %v", project, err)
	}
	if got := strings.Join(f.refs("project-1", "ws-1"), " "); len(strings.Fields(got)) != 2 || !strings.Contains(got, own) || !strings.Contains(got, foreign) {
		t.Fatalf("refs after recovery = %v", got)
	}
	// The next request with the live session finishes the re-binding.
	if list := f.list(http.StatusOK); len(list) != 2 || list[0].Unavailable+list[1].Unavailable != "" || list[1].Project != "project-1" {
		t.Fatalf("list after recovery = %+v", list)
	}
	// A ref of no row is still removed.
	stray := checkpointRefPrefix("project-1", "ws-1", f.row.Key) + "cp_" + strings.Repeat("ef", 12)
	f.git("update-ref", stray, tree)
	if err := f.s.recoverCheckpointRefs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.refs("project-1", "ws-1"); len(got) != 2 {
		t.Fatalf("refs after removing a stray one = %v", got)
	}
}
