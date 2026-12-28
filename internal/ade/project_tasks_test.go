package ade

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"ez-code/internal/tasks"
)

// taskFixture is the task service over two registered Projects, home and far,
// with the session ses_home in the one and ses_far in the other.
type taskFixture struct {
	*testing.T
	s         *State
	p         *Provider
	mux       *http.ServeMux
	home, far Project
}

func newTaskFixture(t *testing.T) taskFixture {
	t.Helper()
	reg, _, err := openProjects(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.db.Close() })
	admission, err := openReleaseAdmission(reg.db)
	if err != nil {
		t.Fatal(err)
	}
	f := taskFixture{T: t, s: newState(), mux: http.NewServeMux()}
	f.s.registry, f.s.tasks = reg, newTaskService(f.s, reg.db, admission)
	f.s.tasks.routes(f.mux)
	f.p = &Provider{Config: Config{ID: "oc", Protocol: "v2"}, epoch: "e"}
	f.s.providers[f.p.ID] = f.p
	f.home, f.far = f.register("home", t.TempDir()), f.register("far", t.TempDir())
	f.session("ses_home", f.home)
	f.session("ses_far", f.far)
	return f
}

func (f taskFixture) register(id, dir string) Project {
	f.Helper()
	project, err := f.s.registry.register(id, dir, "")
	if err != nil {
		f.Fatal(err)
	}
	f.s.projects[project.ID] = project
	return project
}

func (f taskFixture) session(native string, at Project) Session {
	row := Session{Key: f.p.ID + "~" + native, Native: native, Provider: f.p.ID, StorageScope: f.p.storageScope,
		Project: at.ID, Workspace: at.Workspaces[0].ID, Title: "Session " + native}
	f.s.sessions[row.Key] = row
	return row
}

func (f taskFixture) ask(method, path string, body any) *httptest.ResponseRecorder {
	f.Helper()
	raw := []byte{}
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewReader(raw)))
	return w
}

func answer[T any](f taskFixture, method, path string, body any) (value T) {
	f.Helper()
	w := f.ask(method, path, body)
	if err := json.Unmarshal(w.Body.Bytes(), &value); w.Code != http.StatusOK || err != nil {
		f.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	return value
}

func (f taskFixture) refused(method, path string, body any, code int, sentence string) http.Header {
	f.Helper()
	w := f.ask(method, path, body)
	if w.Code != code || !strings.Contains(w.Body.String(), sentence) {
		f.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	return w.Header()
}

// lists is what a browser has of every Project.
func (f taskFixture) lists() map[string]tasks.List {
	f.Helper()
	out := map[string]tasks.List{}
	for _, p := range answer[struct{ Projects []projectWork }](f, "GET", "/api/work", nil).Projects {
		out[p.Project] = p.List
	}
	return out
}

// told lists the Projects the browsers were told to read again since the last
// time, in the order of their names.
func (f taskFixture) told() (projects []string) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	for _, e := range f.s.history {
		if e.Kind == "work" && e.Key == "" {
			var data struct{ Project string }
			_ = json.Unmarshal(e.Data, &data)
			projects = append(projects, data.Project)
		}
	}
	f.s.history = nil
	slices.Sort(projects)
	return projects
}

func TestTaskPlace(t *testing.T) {
	for _, tc := range []struct{ name, directory, common, want string }{
		{"plain folder", "/work/notes", "", "/work/notes"},
		{"repository", "/work/app", "/work/app/.git:2096:77", "/work/app"},
		{"Worktree", "/work/app-fix", "/work/app/.git:2096:77", "/work/app"},
		{"colon in the path", "/work/a:b", "/work/a:b/.git:2096:77", "/work/a:b"},
		{"submodule", "/work/app/lib", "/work/app/.git/modules/lib:2096:78", "/work/app/.git/modules/lib"},
		{"bare repository", "/work/app-fix", "/srv/app.git:2096:79", "/srv/app.git"},
		{"unreadable key", "/work/app", "/work/app/.git", "/work/app"},
	} {
		if got := taskPlace(tc.directory, tc.common); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestTheTasksOfAProjectAreItsOwn(t *testing.T) {
	f := newTaskFixture(t)
	const own, other = "/api/projects/home/tasks", "/api/projects/far/tasks"
	task := answer[tasks.Task](f, "POST", own, obj{"title": "배포 문서 정리", "criteria": []string{"설치 순서가 맞다"}})
	if task.Number != 1 || task.Status != tasks.Todo || task.Author != tasks.User || len(task.Criteria) != 1 {
		t.Fatalf("task = %+v", task)
	}
	note := answer[tasks.Note](f, "POST", "/api/projects/home/notes", obj{"title": "포트", "body": "개발 서버는 5173"})
	if told := f.told(); !slices.Equal(told, []string{"home", "home"}) {
		t.Fatalf("told = %q", told)
	}
	for _, at := range []struct {
		method, path string
		body         any
	}{
		{"GET", other + "/" + task.ID, nil}, {"GET", other + "/1", nil},
		{"PATCH", other + "/" + task.ID, obj{"title": "x"}}, {"DELETE", other + "/" + task.ID, nil},
		{"POST", other + "/" + task.ID + "/comments", obj{"text": "x"}},
		{"POST", other + "/" + task.ID + "/links", obj{"kind": "issue", "target": "a/b#1"}},
		{"DELETE", other + "/" + task.ID + "/links?kind=issue&target=a/b%231", nil},
		{"GET", "/api/projects/far/notes/" + note.ID, nil},
		{"PATCH", "/api/projects/far/notes/" + note.ID, obj{"title": "x"}},
		{"DELETE", "/api/projects/far/notes/" + note.ID, nil},
		{"GET", "/api/projects/none/tasks/1", nil}, {"POST", "/api/projects/none/tasks", obj{"title": "x"}},
	} {
		f.refused(at.method, at.path, at.body, http.StatusNotFound, "")
	}
	if told := f.told(); told != nil {
		t.Fatalf("a refused request was announced: %q", told)
	}
	lists := f.lists()
	if home := lists["home"]; len(lists) != 2 || len(home.Tasks) != 1 || home.Tasks[0].Title != "배포 문서 정리" || len(home.Notes) != 1 {
		t.Fatalf("lists = %+v", lists)
	}
	raw := f.ask("GET", "/api/work?project=far", nil).Body.String()
	if want := `{"projects":[{"project":"far","tasks":[],"notes":[],"closed":0}]}`; strings.TrimSpace(raw) != want {
		t.Fatalf("an empty Project = %s", raw)
	}
	if raw = f.ask("GET", "/api/work?project=none", nil).Body.String(); strings.TrimSpace(raw) != `{"projects":[]}` {
		t.Fatalf("an unknown Project = %s", raw)
	}
	for _, path := range []string{own + "/1", "/api/projects/home/notes/" + note.ID} {
		if w := f.ask("DELETE", path, nil); w.Code != http.StatusNoContent || w.Body.Len() != 0 {
			t.Fatalf("DELETE %s: %d %s", path, w.Code, w.Body)
		}
		f.refused("GET", path, nil, http.StatusNotFound, "찾을 수 없습니다")
	}
}

func TestEditsOfATask(t *testing.T) {
	f := newTaskFixture(t)
	const list = "/api/projects/home/tasks"
	task := answer[tasks.Task](f, "POST", list, obj{"title": "하나"})
	path := list + "/" + task.ID
	edited := answer[tasks.Task](f, "PATCH", path, obj{"revision": task.Revision, "title": "둘", "status": "doing"})
	if edited.Title != "둘" || edited.Status != tasks.Doing || edited.Revision == task.Revision {
		t.Fatalf("edited = %+v", edited)
	}
	head := f.refused("PATCH", path, obj{"revision": task.Revision, "title": "셋"}, http.StatusConflict, "다른 곳에서 바뀌었습니다")
	if head.Get(errorCodeHeader) != codeTaskChanged {
		t.Fatalf("headers = %v", head)
	}
	f.refused("PATCH", path, obj{"revision": edited.Revision, "title": " "}, http.StatusBadRequest, "제목")
	f.refused("PATCH", path, obj{"titel": "x"}, http.StatusBadRequest, "요청 형식")
	f.refused("POST", list, []string{"x"}, http.StatusBadRequest, "요청 형식")
	f.refused("POST", list, obj{"title": "x", "body": strings.Repeat("가", 30_000)}, http.StatusBadRequest, "")
	if long := answer[tasks.Task](f, "POST", list, obj{"title": "x", "body": strings.Repeat("\"\n", 30_000)}); len(long.Body) != 60_000 {
		t.Fatalf("a long text arrived with %d bytes", len(long.Body))
	}
	if said := answer[tasks.Task](f, "POST", path+"/comments", obj{"text": "확인했습니다"}); said.History[len(said.History)-1].Text != "확인했습니다" {
		t.Fatalf("history = %+v", said.History)
	}
	done := answer[tasks.Task](f, "PATCH", path, obj{"status": "done"})
	closed := list + "?before=" + strconv.FormatInt(done.Closed+1, 10)
	if older := answer[struct{ Tasks []tasks.Row }](f, "GET", closed, nil).Tasks; len(older) != 1 || older[0].ID != task.ID {
		t.Fatalf("done tasks = %+v", older)
	}
	f.refused("GET", list, nil, http.StatusBadRequest, "요청 형식")
}

func TestTasksOutliveTheRegistrationOfTheirFolder(t *testing.T) {
	f := newTaskFixture(t)
	answer[tasks.Task](f, "POST", "/api/projects/home/tasks", obj{"title": "남는 작업"})
	if err := f.s.registry.unlink("home"); err != nil {
		t.Fatal(err)
	}
	delete(f.s.projects, "home")
	if lists := f.lists(); len(lists) != 1 || len(lists["far"].Tasks) != 0 {
		t.Fatalf("lists without the Project = %+v", lists)
	}
	again := f.register("again", f.home.Directory)
	if list := f.lists()[again.ID]; len(list.Tasks) != 1 || list.Tasks[0].Title != "남는 작업" {
		t.Fatalf("the folder registered again has %+v", list)
	}
	// The folder becomes a repository, and another Project works in one of
	// its Worktrees: both see the tasks and are told of a change.
	common := filepath.Join(f.home.Directory, ".git") + ":1:2"
	if _, err := f.s.registry.db.Exec("UPDATE workspaces SET git_common=?", common); err != nil {
		t.Fatal(err)
	}
	f.told()
	answer[tasks.Task](f, "PATCH", "/api/projects/far/tasks/1", obj{"status": "doing"})
	if told := f.told(); !slices.Equal(told, []string{"again", "far"}) {
		t.Fatalf("told = %q", told)
	}
	for id, list := range f.lists() {
		if len(list.Tasks) != 1 || list.Tasks[0].Status != tasks.Doing {
			t.Fatalf("%s has %+v", id, list)
		}
	}
	if hits := answer[struct{ Hits []workHit }](f, "GET", "/api/work/search?q=남는", nil).Hits; len(hits) != 1 {
		t.Fatalf("a shared task was found %d times", len(hits))
	}
}

func TestLinksNameWhatBelongsToTheProject(t *testing.T) {
	f := newTaskFixture(t)
	f.p.storageScope = "store-b"
	row := f.session("ses_scoped", f.home)
	const list = "/api/projects/home/tasks"
	task := answer[tasks.Task](f, "POST", list, obj{"title": "하나", "links": []obj{{"kind": "session", "target": row.Key, "role": "assigned", "label": "x"}}})
	links := list + "/" + task.ID + "/links"
	if len(task.Links) != 1 || task.Links[0].Target != row.Key || task.Links[0].Label != row.Title || task.Links[0].Role != tasks.Assigned {
		t.Fatalf("links = %+v", task.Links)
	}
	var stored string
	if err := f.s.registry.db.QueryRow("SELECT target FROM task_links").Scan(&stored); err != nil || stored != row.storedKey() || stored == row.Key {
		t.Fatalf("stored as %q (%v)", stored, err)
	}
	for _, refused := range []struct{ kind, target, sentence string }{
		{"session", "oc~ses_far", "이 프로젝트의 세션"}, {"session", "oc~none", "이 프로젝트의 세션"},
		{"workspace", f.far.Directory, "이 프로젝트에 등록된"}, {"note", "nte_none", "이 프로젝트의 메모"},
		{"elsewhere", "x", "연결"},
		{"pr", "unregistered.example/owner/repo#1", "GitHub 서버"},
	} {
		f.refused("POST", links, obj{"kind": refused.kind, "target": refused.target}, http.StatusBadRequest, refused.sentence)
	}
	note := answer[tasks.Note](f, "POST", "/api/projects/home/notes", obj{"title": "포트"})
	answer[tasks.Task](f, "POST", links, obj{"kind": "note", "target": note.ID})
	task = answer[tasks.Task](f, "POST", links, obj{"kind": "workspace", "target": f.home.Directory})
	labels := map[string]string{}
	for _, link := range task.Links {
		labels[link.Kind] = link.Label
	}
	if labels["note"] != "포트" || labels["workspace"] != filepath.Base(f.home.Directory) {
		t.Fatalf("labels = %v", labels)
	}
	// The Provider is registered with another store: its sessions are others,
	// and the link still says which one was meant and can be taken away.
	f.p.storageScope = "store-c"
	shown := f.lists()["home"].Tasks[0].Links
	i := slices.IndexFunc(shown, func(l tasks.Link) bool { return l.Kind == "session" })
	if i < 0 || shown[i].Target != "store-b/"+row.Key {
		t.Fatalf("links = %+v", shown)
	}
	task = answer[tasks.Task](f, "DELETE", links+"?kind=session&target="+shown[i].Target, nil)
	if slices.ContainsFunc(task.Links, func(l tasks.Link) bool { return l.Kind == "session" }) {
		t.Fatalf("links = %+v", task.Links)
	}
}

// Of the first store a session is stored under the key a browser has, too.
func TestASessionKeyComesBackAsItWasStored(t *testing.T) {
	f := newTaskFixture(t)
	for _, scope := range []string{"", "store-b"} {
		for _, now := range []string{"", "store-b", "store-c"} {
			f.p.storageScope = now
			stored := storedKey(scope, "oc~ses_1")
			shown := f.s.shownSessionKey(stored)
			if (shown == "oc~ses_1") != (scope == now) || f.s.keptSessionKey(shown) != stored {
				t.Errorf("%q with store %q: shown as %q, kept as %q", stored, now, shown, f.s.keptSessionKey(shown))
			}
		}
	}
}

func TestADeletedSessionStaysInTheHistoryOnly(t *testing.T) {
	f := newTaskFixture(t)
	row := f.s.sessions["oc~ses_home"]
	at, err := f.s.tasks.place(t.Context(), "home")
	if err != nil {
		t.Fatal(err)
	}
	by := tasks.Actor{Kind: tasks.Agent, Session: row.storedKey(), Label: row.Title}
	if _, err = f.s.tasks.store.Call(t.Context(), at, "home", by, "ez_task_propose", json.RawMessage(`{"title":"찾은 일"}`)); err != nil {
		t.Fatal(err)
	}
	before := answer[tasks.Task](f, "GET", "/api/projects/home/tasks/1", nil)
	if len(before.Links) != 1 || before.Links[0].Target != row.Key || before.History[0].Session != row.Key {
		t.Fatalf("proposed task = %+v", before)
	}
	f.told()
	if err = f.s.purgeSession(t.Context(), row, ""); err != nil {
		t.Fatal(err)
	}
	if told := f.told(); !slices.Equal(told, []string{"home"}) {
		t.Fatalf("told = %q", told)
	}
	after := answer[tasks.Task](f, "GET", "/api/projects/home/tasks/1", nil)
	if len(after.Links) != 0 || after.History[0].Label != row.Title {
		t.Fatalf("task without its session = %+v", after)
	}
	if err = f.s.purgeSession(t.Context(), f.s.sessions["oc~ses_far"], ""); err != nil {
		t.Fatal(err)
	}
	if told := f.told(); told != nil {
		t.Fatalf("a session without a task was announced: %q", told)
	}
}

func TestSearchAndExportOfTheTasks(t *testing.T) {
	f := newTaskFixture(t)
	answer[tasks.Task](f, "POST", "/api/projects/home/tasks", obj{"title": "로그인 오류", "body": "세션이 끊긴다"})
	answer[tasks.Note](f, "POST", "/api/projects/far/notes", obj{"title": "로그인 메모"})
	raw := f.ask("GET", "/api/work/search?q=로그인", nil).Body.String()
	var found struct{ Hits []workHit }
	_ = json.Unmarshal([]byte(raw), &found)
	slices.SortFunc(found.Hits, func(a, b workHit) int { return strings.Compare(a.Project, b.Project) })
	if len(found.Hits) != 2 || found.Hits[0].Project != "far" || found.Hits[1].Project != "home" || found.Hits[1].Number != 1 {
		t.Fatalf("hits = %s", raw)
	}
	if strings.Contains(raw, f.home.Directory) {
		t.Fatalf("a hit names the folder: %s", raw)
	}
	if only := answer[struct{ Hits []workHit }](f, "GET", "/api/work/search?project=far&q=로그인", nil).Hits; len(only) != 1 {
		t.Fatalf("hits of one Project = %+v", only)
	}
	for format, contentType := range map[string]string{"markdown": "text/markdown", "json": "application/json"} {
		w := f.ask("GET", "/api/projects/home/work/export?format="+format, nil)
		name := w.Header().Get("Content-Disposition")
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), contentType) || !strings.HasPrefix(name, `attachment; filename="tasks-`) {
			t.Fatalf("%s: %d %v", format, w.Code, w.Header())
		}
		if body := w.Body.String(); !strings.Contains(body, "로그인 오류") || strings.Contains(body, "로그인 메모") {
			t.Fatalf("%s = %s", format, body)
		}
	}
	f.refused("GET", "/api/projects/home/work/export?format=pdf", nil, http.StatusBadRequest, "형식")
}

func TestTheTaskStoreIsUnavailable(t *testing.T) {
	f := newTaskFixture(t)
	f.s.registry.db.Close()
	for _, path := range []string{"/api/work", "/api/work/search?q=x", "/api/projects/home/tasks/1", "/api/projects/home/work/export?format=json"} {
		if head := f.refused("GET", path, nil, http.StatusServiceUnavailable, "읽거나 저장하지 못했습니다"); head.Get(errorCodeHeader) != codeStoreUnavailable {
			t.Errorf("%s: %v", path, head)
		}
	}
}

func TestWorkOverviewIncludesMenuRowsAndOmitsNoteBodies(t *testing.T) {
	f := newTaskFixture(t)
	const list = "/api/work?project=home&overview=2026-12-25"
	one := answer[tasks.Task](f, "POST", "/api/projects/home/tasks", obj{"title": "세션에 연결", "links": []obj{{"kind": "session", "target": "oc~ses_home"}}})
	answer[tasks.Note](f, "POST", "/api/projects/home/notes", obj{"title": "메모", "body": "unneeded-text"})
	for i := range 25 {
		answer[tasks.Task](f, "POST", "/api/projects/home/tasks", obj{"title": "기한 작업 " + strconv.Itoa(i), "due": "2026-12-25"})
	}
	w := f.ask("GET", list, nil)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "unneeded-text") {
		t.Fatal(w.Code, w.Body.Len())
	}
	var reply struct {
		Projects []projectWork `json:"projects"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || len(reply.Projects) != 1 {
		t.Fatal(err)
	}
	p := reply.Projects[0]
	if p.Project != "home" || p.Tasks[0].ID != one.ID || p.Notes == nil || len(p.Notes) != 0 || len(p.Tasks) > 14 || p.OmittedDue+len(p.Tasks) != 26 {
		t.Fatalf("links %d omitted due %d", len(p.Tasks), p.OmittedDue)
	}
	full := f.lists()["home"]
	if len(full.Tasks) != 26 || len(full.Notes) != 1 || full.OmittedDue != 0 {
		t.Fatal("brief response replaced full list")
	}
	if w := f.ask("GET", "/api/work?overview=2026-02-29", nil); w.Code != 400 {
		t.Fatal(w.Code)
	}
}
