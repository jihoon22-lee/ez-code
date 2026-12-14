package ade

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"
)

// a2aStatus reads one task's state and status time through GetTask.
func (f *a2aFixture) a2aStatus(token, key string) (string, time.Time) {
	f.t.Helper()
	_, out := f.rpc("alpha", token, call("GetTask", map[string]any{"id": key}))
	task, _ := out["result"].(map[string]any)
	status, _ := task["status"].(map[string]any)
	at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(status["timestamp"]))
	if err != nil {
		f.t.Fatalf("status time of %v: %v", out, err)
	}
	return fmt.Sprint(status["state"]), at
}

// a2aChange edits a session the way a Native event does: the row changes and
// the change is announced.
func (f *a2aFixture) a2aChange(key string, edit func(*Session)) {
	f.t.Helper()
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	next := f.s.sessions[key]
	edit(&next)
	f.s.sessions[key] = next
	f.s.emit("", "session", next)
}

// a2aListedAfter lists the task keys whose status time is at or after at.
func (f *a2aFixture) a2aListedAfter(token string, at time.Time) []string {
	f.t.Helper()
	_, out := f.rpc("alpha", token, call("ListTasks", map[string]any{"statusTimestampAfter": at.UTC().Format(time.RFC3339Nano)}))
	result, _ := out["result"].(map[string]any)
	tasks, _ := result["tasks"].([]any)
	keys := []string{}
	for _, task := range tasks {
		keys = append(keys, task.(map[string]any)["id"].(string))
	}
	return keys
}

// The status time is when the task entered its state, not when Native last
// changed anything of the session: a new title leaves it, a run or a prompt
// being sent moves it, and statusTimestampAfter compares it.
func TestA2AStatusTimestampIsWhenTheStateChanged(t *testing.T) {
	f := newA2AFixture(t)
	token := f.enable("alpha")
	met := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	row := f.session(f.alpha, 0, "ses_s", met.UnixMilli(), nil)
	other := f.session(f.alpha, 1, "ses_o", met.UnixMilli(), nil)
	// Met with no record: the last change time stands in, as before.
	if state, at := f.a2aStatus(token, row.Key); state != "TASK_STATE_COMPLETED" || !at.Equal(met) {
		t.Fatalf("first reading: %s at %v", state, at)
	}
	f.a2aChange(row.Key, func(r *Session) { r.Title = "renamed"; r.Updated = time.Now().UnixMilli() })
	if state, at := f.a2aStatus(token, row.Key); state != "TASK_STATE_COMPLETED" || !at.Equal(met) {
		t.Fatalf("a new title moved the status time: %s at %v", state, at)
	}
	// A run is stamped when its change is announced, not when it is read.
	before := time.Now().Truncate(time.Millisecond)
	f.a2aChange(row.Key, func(r *Session) { r.Status = "busy"; r.Updated = time.Now().UnixMilli() })
	after := time.Now()
	time.Sleep(20 * time.Millisecond)
	state, working := f.a2aStatus(token, row.Key)
	if state != "TASK_STATE_WORKING" || working.Before(before) || working.After(after) {
		t.Fatalf("a run: %s at %v, announced between %v and %v", state, working, before, after)
	}
	f.a2aChange(row.Key, func(r *Session) { r.Title = "renamed again"; r.Updated = time.Now().UnixMilli() })
	if state, at := f.a2aStatus(token, row.Key); state != "TASK_STATE_WORKING" || !at.Equal(working) {
		t.Fatalf("a title during the run moved the status time: %s at %v, was %v", state, at, working)
	}
	if got := f.a2aListedAfter(token, working); !slices.Equal(got, []string{row.Key}) {
		t.Fatalf("statusTimestampAfter at the run's start: %v", got)
	}
	if got := f.a2aListedAfter(token, working.Add(time.Millisecond)); len(got) != 0 {
		t.Fatalf("statusTimestampAfter past the run's start: %v", got)
	}
	if got := f.a2aListedAfter(token, met); !slices.Equal(got, []string{row.Key, other.Key}) {
		t.Fatalf("statusTimestampAfter at the first reading: %v", got)
	}
	time.Sleep(5 * time.Millisecond)
	f.a2aChange(row.Key, func(r *Session) { r.Status = "idle"; r.Updated = time.Now().UnixMilli() })
	state, ended := f.a2aStatus(token, row.Key)
	if state != "TASK_STATE_COMPLETED" || !ended.After(working) {
		t.Fatalf("the run ended: %s at %v, run from %v", state, ended, working)
	}
	// A prompt being sent is work from the moment it is sent, and the task
	// is done again once the sending ends without a run.
	time.Sleep(5 * time.Millisecond)
	f.s.mu.Lock()
	turn := f.s.markSubmittingLocked(row.Key)
	f.s.mu.Unlock()
	state, sending := f.a2aStatus(token, row.Key)
	if state != "TASK_STATE_WORKING" || !sending.After(ended) {
		t.Fatalf("being sent: %s at %v, done at %v", state, sending, ended)
	}
	time.Sleep(5 * time.Millisecond)
	f.s.endSubmitting(row.Key, turn)
	if state, at := f.a2aStatus(token, row.Key); state != "TASK_STATE_COMPLETED" || !at.After(sending) {
		t.Fatalf("sent: %s at %v, sending from %v", state, at, sending)
	}
	if _, at := f.a2aStatus(token, other.Key); !at.Equal(met) {
		t.Fatalf("the other session's time moved: %v", at)
	}
}

// A task whose state did not change keeps its status time across a Daemon
// restart: the time is stored with the Provider cache and read back with it,
// and a state that changed meanwhile is stamped when the Daemon sees it.
func TestA2AStatusTimestampSurvivesADaemonRestart(t *testing.T) {
	f := newA2AFixture(t)
	token := f.enable("alpha")
	p := inactiveProvider(Config{ID: "v2", Protocol: "v2", Profile: t.TempDir()})
	f.s.controls = map[string]*providerControl{"v2": {config: p.Config}}
	f.s.providers["v2"] = p
	met := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC).UnixMilli()
	kept := f.session(f.alpha, 0, "ses_kept", met, nil)
	moved := f.session(f.alpha, 1, "ses_moved", met, nil)
	f.a2aChange(kept.Key, func(r *Session) { r.Status = "busy" })
	time.Sleep(5 * time.Millisecond)
	f.a2aChange(kept.Key, func(r *Session) { r.Status = "idle" })
	_, before := f.a2aStatus(token, kept.Key)
	if _, at := f.a2aStatus(token, moved.Key); before.Equal(time.UnixMilli(met)) || !at.Equal(time.UnixMilli(met)) {
		t.Fatalf("before the restart: %v and %v", before, at)
	}
	if err := f.s.persistProvider("v2", true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)

	restarted := newState()
	restarted.registry = f.reg
	for id, project := range f.s.projects {
		restarted.projects[id] = project
	}
	restarted.controls = map[string]*providerControl{"v2": {config: p.Config}}
	restarted.providers["v2"] = p
	if _, err := restarted.restoreProvider(p, restarted.controls["v2"]); err != nil {
		t.Fatal(err)
	}
	f.s, f.mux = restarted, http.NewServeMux()
	restarted.a2aRoutes(f.mux)
	// The new process lists both again, one with a later update time only,
	// the other running since the old one stopped.
	restarting := time.Now().Truncate(time.Millisecond)
	f.a2aChange(kept.Key, func(r *Session) { r.Title = "listed again"; r.Updated = time.Now().UnixMilli() })
	f.a2aChange(moved.Key, func(r *Session) { r.Status = "busy"; r.Updated = time.Now().UnixMilli() })
	if state, at := f.a2aStatus(token, kept.Key); state != "TASK_STATE_COMPLETED" || !at.Equal(before) {
		t.Fatalf("after the restart: %s at %v, was %v", state, at, before)
	}
	if state, at := f.a2aStatus(token, moved.Key); state != "TASK_STATE_WORKING" || at.Before(restarting) {
		t.Fatalf("changed while the Daemon was away: %s at %v (restarted %v)", state, at, restarting)
	}
}

// A generated form waiting for an answer is input the session waits for:
// the task reads TASK_STATE_INPUT_REQUIRED until the form is answered. Only
// forms the session itself put up count, wherever they are shown.
func TestA2AGeneratedFormWaitingIsInputRequired(t *testing.T) {
	f := newA2AFixture(t)
	token := f.enable("alpha")
	writer := f.session(f.alpha, 0, "ses_writer", 100, func(r *Session) { r.Status = "busy" })
	other := f.session(f.alpha, 1, "ses_other", 200, func(r *Session) { r.Status = "busy" })
	ws := f.alpha.Workspaces[0]
	put := func(id string, owner surfaceOwner, ctx context.Context) {
		t.Helper()
		f.s.mu.Lock()
		defer f.s.mu.Unlock()
		f.s.surfaces.mu.Lock()
		defer f.s.surfaces.mu.Unlock()
		f.s.surfaces.pending[id] = &pendingSurface{surface: generatedSurface{ID: id, Session: owner.Session, Kind: "form", State: "pending"},
			owner: owner, ctx: ctx, answer: make(chan map[string]string, 1)}
		f.s.surfaces.notify(owner.Session, id)
	}
	drop := func(id string) {
		t.Helper()
		f.s.mu.Lock()
		defer f.s.mu.Unlock()
		f.s.surfaces.mu.Lock()
		defer f.s.surfaces.mu.Unlock()
		entry := f.s.surfaces.pending[id]
		delete(f.s.surfaces.pending, id)
		f.s.surfaces.notify(entry.owner.Session, id)
	}
	if state, _ := f.a2aStatus(token, writer.Key); state != "TASK_STATE_WORKING" {
		t.Fatalf("before the form: %s", state)
	}
	// Another session's form, and a form whose request already ended, do
	// not make the writer wait.
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	put("surface-ended", surfaceOwner{Session: writer.Key, Native: writer.Native, Provider: "v2", Project: f.alpha.ID, Workspace: ws.ID}, ended)
	put("surface-theirs", surfaceOwner{Session: other.Key, Native: other.Native, Provider: "v2", Project: f.alpha.ID, Workspace: f.alpha.Workspaces[1].ID}, context.Background())
	if state, _ := f.a2aStatus(token, writer.Key); state != "TASK_STATE_WORKING" {
		t.Fatalf("another session's form or an ended one: %s", state)
	}
	if state, _ := f.a2aStatus(token, other.Key); state != "TASK_STATE_INPUT_REQUIRED" {
		t.Fatalf("the other session waits on its own form: %s", state)
	}
	drop("surface-theirs")
	drop("surface-ended")
	_, working := f.a2aStatus(token, writer.Key)
	time.Sleep(5 * time.Millisecond)
	// The writer's form, shown in its own Workspace or with no Workspace.
	put("surface-mine", surfaceOwner{Session: writer.Key, Native: writer.Native, Provider: "v2", Project: f.alpha.ID, Workspace: ws.ID}, context.Background())
	state, waiting := f.a2aStatus(token, writer.Key)
	if state != "TASK_STATE_INPUT_REQUIRED" || !waiting.After(working) {
		t.Fatalf("the writer's form: %s at %v (working from %v)", state, waiting, working)
	}
	_, out := f.rpc("alpha", token, call("ListTasks", map[string]any{"status": "TASK_STATE_INPUT_REQUIRED"}))
	tasks := out["result"].(map[string]any)["tasks"].([]any)
	if len(tasks) != 1 || tasks[0].(map[string]any)["id"] != writer.Key {
		t.Fatalf("waiting tasks %v", tasks)
	}
	put("surface-elsewhere", surfaceOwner{Session: writer.Key, Native: writer.Native, Provider: "v2", Project: f.alpha.ID}, context.Background())
	drop("surface-mine")
	if state, at := f.a2aStatus(token, writer.Key); state != "TASK_STATE_INPUT_REQUIRED" || !at.Equal(waiting) {
		t.Fatalf("the writer's form shown elsewhere: %s at %v", state, at)
	}
	time.Sleep(5 * time.Millisecond)
	drop("surface-elsewhere")
	if state, at := f.a2aStatus(token, writer.Key); state != "TASK_STATE_WORKING" || !at.After(waiting) {
		t.Fatalf("answered: %s at %v (waited from %v)", state, at, waiting)
	}
}

// A form in a Workspace's or a Project's panel waits under the session that
// wrote it: that task requires input until the form is answered, or until
// the slot is written again or emptied, which ends the form unanswered.
func TestA2APanelFormKeepsItsWriterInputRequiredUntilTheSlotChanges(t *testing.T) {
	f := newA2AFixture(t)
	token := f.enable("alpha")
	writer := f.session(f.alpha, 0, "ses_writer", 100, func(r *Session) { r.Status = "busy" })
	ws := f.alpha.Workspaces[0]
	owner := surfaceOwner{Session: writer.Key, Native: writer.Native, Provider: "v2", Project: f.alpha.ID, Workspace: ws.ID}
	for _, scope := range []string{"workspace", "project"} {
		t.Run(scope, func(t *testing.T) {
			id := "surface-" + scope
			ended := make(chan string, 1)
			func() {
				f.s.mu.Lock()
				defer f.s.mu.Unlock()
				f.s.surfaces.mu.Lock()
				defer f.s.surfaces.mu.Unlock()
				f.s.surfaces.pending[id] = &pendingSurface{surface: generatedSurface{ID: id, Session: writer.Key, Kind: "form", State: "pending"},
					owner: owner, ctx: context.Background(), answer: make(chan map[string]string, 1), target: targetOf(owner, scope, "approve"), ended: ended}
				f.s.surfaces.notify(writer.Key, id)
			}()
			state, waiting := f.a2aStatus(token, writer.Key)
			if state != "TASK_STATE_INPUT_REQUIRED" {
				t.Fatalf("a pending form in the %s panel: %s", scope, state)
			}
			time.Sleep(5 * time.Millisecond)
			// The slot is written again: the form ends without an answer.
			func() {
				f.s.mu.Lock()
				defer f.s.mu.Unlock()
				f.s.surfaces.mu.Lock()
				defer f.s.surfaces.mu.Unlock()
				f.s.surfaces.retireLocked(id, "replaced")
			}()
			if why := <-ended; why != "replaced" {
				t.Fatalf("the waiting call heard %q", why)
			}
			if state, at := f.a2aStatus(token, writer.Key); state != "TASK_STATE_WORKING" || !at.After(waiting) {
				t.Fatalf("after the slot changed: %s at %v (waited from %v)", state, at, waiting)
			}
		})
	}
}
