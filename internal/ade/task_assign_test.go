package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ez-code/internal/tasks"
)

// assignFixture is the task service beside a Native that opens sessions, with a
// Git repository as the Project "home" and the session native~ses_home in it.
type assignFixture struct {
	*scheduleFixture
	home Project
	repo string
	chat Session
}

func newAssignFixture(t *testing.T) *assignFixture {
	t.Helper()
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	f := &assignFixture{scheduleFixture: newScheduleFixture(t), repo: lifecycleDirectory(t, filepath.Join(root, "repo"))}
	lifecycleGit(t, "-C", f.repo, "init", "-b", "main")
	lifecycleGit(t, "-C", f.repo, "config", "user.name", "test")
	lifecycleGit(t, "-C", f.repo, "config", "user.email", "test@example.invalid")
	if err := os.WriteFile(filepath.Join(f.repo, "code.txt"), []byte("baseline\n"), 0600); err != nil {
		t.Fatal(err)
	}
	lifecycleGit(t, "-C", f.repo, "add", "code.txt")
	lifecycleGit(t, "-C", f.repo, "commit", "-qm", "base")
	var err error
	if f.home, err = f.s.registry.register("home", f.repo, ""); err != nil {
		t.Fatal(err)
	}
	// The Provider reads the config of the repository, as an operating one
	// does, and the user has accepted that.
	if _, err = f.db.Exec("UPDATE projects SET config_trusted=1 WHERE id='home'"); err != nil {
		t.Fatal(err)
	}
	f.home.ConfigTrusted = true
	f.s.projects["home"] = f.home
	f.s.projectsChanged()
	f.p.trust = f.s.trust
	f.p.catalog.Store(&nativeCatalog{agents: []string{"build"}, listedAgents: []string{"build"}, models: []string{"demo/demo"}, variants: map[string][]string{"demo/demo": {"high"}}})
	f.p.ezTools = true
	f.native.sessions["ses_home"] = true
	f.chat = Session{Key: "native~ses_home", Native: "ses_home", Title: "대화", Provider: f.p.ID, Project: "home", Workspace: f.home.Workspaces[0].ID, Agent: "build", Model: "demo/demo", Status: "idle", Attention: Attention{Known: true}}
	f.s.sessions[f.chat.Key] = f.chat
	f.s.trust.place(f.chat.Key, f.chat.Workspace)
	f.s.tasks = newTaskService(f.s, f.db, f.gate)
	f.s.tasks.routes(f.mux)
	return f
}

func (f *assignFixture) task(t *testing.T, draft tasks.Draft) tasks.Task {
	t.Helper()
	return decoded[tasks.Task](t, f.call(t, "POST", "/api/projects/home/tasks", draft), http.StatusOK)
}

func (f *assignFixture) assign(t *testing.T, task tasks.Task, in obj) *httptest.ResponseRecorder {
	t.Helper()
	return f.call(t, "POST", "/api/projects/home/tasks/"+task.ID+"/assign", in)
}

func decoded[T any](t *testing.T, w *httptest.ResponseRecorder, code int) (value T) {
	t.Helper()
	if err := json.Unmarshal(w.Body.Bytes(), &value); w.Code != code || err != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return value
}

func refusedSaying(t *testing.T, w *httptest.ResponseRecorder, code int, sentence string) {
	t.Helper()
	if w.Code != code || !strings.Contains(w.Body.String(), sentence) {
		t.Fatalf("%d %s, want %d %s", w.Code, w.Body, code, sentence)
	}
}

// newSession asks for one, with extra fields.
func newSession(id string, extra obj) obj {
	in := obj{"requestId": id, "provider": "native", "agent": "build", "model": "demo/demo"}
	for k, v := range extra {
		in[k] = v
	}
	return in
}

func assignedKey(task tasks.Task) (key string) {
	for _, link := range task.Links {
		if link.Role == tasks.Assigned {
			key = link.Target
		}
	}
	return key
}

func TestAssignOpensASessionOnce(t *testing.T) {
	f := newAssignFixture(t)
	task := f.task(t, tasks.Draft{Title: "로그인 고치기", Body: "빈 암호로 들어가진다.", Criteria: []string{"시험이 통과한다"}})
	in := newSession(managedRequestID(1), obj{"variant": "high", "text": "서버부터 봐 주세요."})
	got := decoded[assignedTask](t, f.assign(t, task, in), http.StatusOK)
	if got.Session != "native~ses_new1" || got.Workspace != f.home.Workspaces[0].ID || got.Task.Status != tasks.Doing || assignedKey(got.Task) != got.Session {
		t.Fatalf("assigned: %+v", got)
	}
	opened := f.opened()
	if len(opened) != 1 || opened[0]["title"] != "#1 로그인 고치기" || str(object(opened[0]["location"])["directory"]) != f.repo {
		t.Fatalf("opened: %+v", opened)
	}
	if len(f.selected) != 1 || f.selected[0]["session"] != "ses_new1" || object(f.selected[0]["model"])["variant"] != "high" || f.s.sessions[got.Session].Variant != "high" {
		t.Fatalf("variant: %+v, session %+v", f.selected, f.s.sessions[got.Session])
	}
	queued := f.queueRows(t)
	if len(queued) != 1 || queued[0].ID != in["requestId"] || queued[0].Session != got.Session || queued[0].Epoch != f.p.epoch || queued[0].Generation != "gen" {
		t.Fatalf("queued: %+v", queued)
	}
	for _, part := range []string{"# 작업 #1: 로그인 고치기\n", "빈 암호로 들어가진다.", "- [ ] c1: 시험이 통과한다", "서버부터 봐 주세요.", "`ez_task_update`"} {
		if !strings.Contains(queued[0].Text, part) {
			t.Errorf("the prompt has no %q:\n%s", part, queued[0].Text)
		}
	}

	// The browser asks again: it got no answer, the Daemon forgot what it
	// answered, or the prompt went out since.
	for _, before := range []func(){func() {}, func() { f.s.tasks.assigned = nil }, func() {
		f.s.tasks.assigned = nil
		for _, query := range []string{"INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status) SELECT id,'b','h','m','accepted' FROM prompt_queue", "DELETE FROM prompt_queue"} {
			if _, err := f.db.Exec(query); err != nil {
				t.Fatal(err)
			}
		}
	}} {
		before()
		again := decoded[assignedTask](t, f.assign(t, task, in), http.StatusOK)
		if again.Session != got.Session || again.Workspace != got.Workspace || len(again.Task.History) != len(got.Task.History) || len(f.opened()) != 1 {
			t.Errorf("asked again: %+v, %d sessions", again, len(f.opened()))
		}
	}
}

func TestAssignTwoAtOnceIsOne(t *testing.T) {
	f := newAssignFixture(t)
	task := f.task(t, tasks.Draft{Title: "작업"})
	arrived, release := f.holdOpening()
	answers := make(chan *httptest.ResponseRecorder, 2)
	ask := func() { answers <- f.assign(t, task, newSession(managedRequestID(1), nil)) }
	go ask()
	<-arrived
	go ask()
	release()
	for range 2 {
		if got := decoded[assignedTask](t, <-answers, http.StatusOK); got.Session != "native~ses_new1" {
			t.Errorf("%+v", got)
		}
	}
	if opened, queued := f.opened(), f.queueRows(t); len(opened) != 1 || len(queued) != 1 {
		t.Errorf("%d sessions, %d prompts", len(opened), len(queued))
	}
}

func TestAssignInAWorktree(t *testing.T) {
	f := newAssignFixture(t)
	task := f.task(t, tasks.Draft{Title: "작업"})
	trees := func() (list []managedWorkspace) {
		t.Helper()
		list, err := f.s.managedTrees.records(t.Context(), f.home.Workspaces[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	worktree := obj{"worktree": obj{}}

	// What the session cannot have shows before a Worktree is made for it.
	refusedSaying(t, f.assign(t, task, newSession(managedRequestID(1), obj{"worktree": obj{}, "model": "demo/none"})), 400, "모델과 Agent 모드")
	refusedSaying(t, f.assign(t, task, newSession(managedRequestID(1), obj{"worktree": obj{}, "variant": "none"})), 400, "Variant")
	refusedSaying(t, f.assign(t, task, newSession(managedRequestID(1), obj{"worktree": obj{"branch": "main"}})), 409, "이미 있는 브랜치")
	if list := trees(); len(list) != 0 {
		t.Fatalf("Worktrees: %+v", list)
	}

	// Native fails to open the session: the next try goes on in the Worktree.
	lifecycleGit(t, "-C", f.repo, "branch", "task-1")
	f.createStatus = http.StatusInternalServerError
	if w := f.assign(t, task, newSession(managedRequestID(1), worktree)); w.Code != http.StatusBadGateway {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	f.createStatus = 0
	got := decoded[assignedTask](t, f.assign(t, task, newSession(managedRequestID(1), worktree)), http.StatusOK)
	list := trees()
	if len(list) != 1 || list[0].ID != managedRequestID(1) || list[0].Workspace != got.Workspace || list[0].CreatedBranch != "refs/heads/task-1-2" {
		t.Fatalf("Worktrees: %+v, assigned %+v", list, got)
	}
	if dir := str(object(f.opened()[0]["location"])["directory"]); dir != list[0].Directory {
		t.Errorf("the session works in %s", dir)
	}
	if head, err := managedGit(t.Context(), list[0].Directory, "", 1024, "symbolic-ref", "HEAD"); err != nil || string(head) != "refs/heads/task-1-2\n" {
		t.Errorf("the Worktree is on %s, %v", head, err)
	}
	var place tasks.Link
	for _, link := range got.Task.Links {
		if link.Kind == tasks.LinkWorkspace {
			place = link
		}
	}
	if place.Target != list[0].Directory || place.Label != "task-1-2" {
		t.Errorf("links: %+v", got.Task.Links)
	}
	// With a name for the branch.
	decoded[assignedTask](t, f.assign(t, task, newSession(managedRequestID(2), obj{"worktree": obj{"branch": "fix/login"}})), http.StatusOK)
	if list = trees(); len(list) != 2 || list[0].CreatedBranch != "refs/heads/fix/login" {
		t.Errorf("Worktrees: %+v", list)
	}
}

func TestAssignToASession(t *testing.T) {
	f := newAssignFixture(t)
	task := f.task(t, tasks.Draft{Title: "작업"})
	ask := func(key string) obj { return obj{"requestId": managedRequestID(1), "session": key} }
	for name, test := range map[string]struct {
		change   func(*Session)
		code     int
		sentence string
	}{
		"review":   {func(row *Session) { row.ReadOnlyReview = true }, 400, "읽기 전용 리뷰"},
		"agent":    {func(row *Session) { row.ParentNative = "ses_home" }, 400, "하위 에이전트"},
		"archived": {func(row *Session) { row.Archived = true }, 409, "보관된 세션"},
		"far":      {func(row *Session) { row.Project = "proj" }, 400, "이 프로젝트의 세션"},
	} {
		row := f.chat
		row.Key, row.Native = "native~ses_"+name, "ses_"+name
		test.change(&row)
		f.s.sessions[row.Key] = row
		refusedSaying(t, f.assign(t, task, ask(row.Key)), test.code, test.sentence)
	}
	refusedSaying(t, f.assign(t, task, ask("native~none")), 400, "이 프로젝트의 세션")
	refusedSaying(t, f.assign(t, task, obj{"requestId": "1", "session": f.chat.Key}), 400, "요청 형식")
	if queued := f.queueRows(t); len(queued) != 0 {
		t.Fatalf("queued: %+v", queued)
	}

	got := decoded[assignedTask](t, f.assign(t, task, ask(f.chat.Key)), http.StatusOK)
	if queued := f.queueRows(t); got.Session != f.chat.Key || len(queued) != 1 || queued[0].Session != f.chat.Key || len(f.opened()) != 0 {
		t.Errorf("assigned %+v, queued %+v", got, queued)
	}
	status := tasks.Done
	decoded[tasks.Task](t, f.call(t, "PATCH", "/api/projects/home/tasks/"+task.ID, obj{"status": status}), http.StatusOK)
	refusedSaying(t, f.assign(t, task, obj{"requestId": managedRequestID(2), "session": f.chat.Key}), 409, "완료한 작업은")
}

// The task goes away while its session opens: the session goes as well.
func TestAssignLeavesNoEmptySession(t *testing.T) {
	f := newAssignFixture(t)
	task := f.task(t, tasks.Draft{Title: "작업"})
	arrived, release := f.holdOpening()
	answers := make(chan *httptest.ResponseRecorder, 1)
	go func() { answers <- f.assign(t, task, newSession(managedRequestID(1), nil)) }()
	<-arrived
	if w := f.call(t, "DELETE", "/api/projects/home/tasks/"+task.ID, nil); w.Code != http.StatusNoContent {
		t.Fatal(w.Code, w.Body)
	}
	release()
	refusedSaying(t, <-answers, http.StatusNotFound, "찾을 수 없습니다")
	if gone := f.deletedSessions(); len(gone) != 1 || gone[0] != "ses_new1" || f.listed("native~ses_new1") || len(f.queueRows(t)) != 0 {
		t.Errorf("deleted %v", gone)
	}
}

func TestTaskPromptPreview(t *testing.T) {
	f := newAssignFixture(t)
	task := f.task(t, tasks.Draft{Title: "작업"})
	for query, tools := range map[string]bool{"?provider=native": true, "?session=" + f.chat.Key: true, "?provider=none": false, "": false} {
		got := decoded[struct{ Text string }](t, f.call(t, "GET", "/api/projects/home/tasks/"+task.ID+"/prompt"+query, nil), http.StatusOK)
		if !strings.HasPrefix(got.Text, "# 작업 #1: 작업\n") || strings.Contains(got.Text, "ez_task_update") != tools {
			t.Errorf("%q: %s", query, got.Text)
		}
	}
}
