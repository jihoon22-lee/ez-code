package ade

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"ez-code/internal/githubhost"
	"ez-code/internal/tasks"
)

// taskService brings the tasks and notes that are kept for the Projects
// (internal/tasks) to the browsers, and to agents (project_task_tools.go).
// They belong to a folder and not to its registration: unregistering a Project
// leaves them, and registering the folder again finds them.
type taskService struct {
	s         *State
	db        *sql.DB
	admission *releaseAdmission
	store     *tasks.Store
	now       func() time.Time

	mu       sync.Mutex
	assigned map[string]*assigning // by request ID (task_assign.go)
	again    chan struct{}         // has run look at the sessions (task_follow.go)
}

func newTaskService(s *State, db *sql.DB, admission *releaseAdmission) *taskService {
	t := &taskService{s: s, db: db, admission: admission, now: time.Now, again: make(chan struct{}, 1)}
	t.store = tasks.New(db, time.Now, t.changed)
	return t
}

// placedProject is a registered Project and whose tasks its tasks are.
type placedProject struct{ project, place string }

// taskPlace names whose tasks those of a Project are. For a Git repository it
// is the folder that holds its .git: all Worktrees have that in common, and a
// plain folder keeps its tasks when it becomes a repository. Else it is the
// folder itself. common is the stored key of the common Git directory.
func taskPlace(directory, common string) string {
	path, _, _, ok := splitGitCommon(common)
	if !ok {
		return directory
	}
	if filepath.Base(path) == ".git" {
		return filepath.Dir(path)
	}
	return path // of a submodule or a bare repository
}

// places lists the registered Projects, or the one that is named. It reads
// what is stored and asks no Git.
func (t *taskService) places(ctx context.Context, project string) ([]placedProject, error) {
	rows, err := t.db.QueryContext(ctx, `SELECT p.id, p.directory, coalesce(w.git_common,'')
		FROM projects p LEFT JOIN workspaces w ON w.project=p.id AND w.git_common<>''
		WHERE ?1='' OR p.id=?1 ORDER BY p.id, w.directory<>p.directory, w.id`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []placedProject
	for rows.Next() {
		var id, directory, common string
		if err = rows.Scan(&id, &directory, &common); err != nil {
			return nil, err
		}
		if len(list) == 0 || list[len(list)-1].project != id {
			list = append(list, placedProject{id, taskPlace(directory, common)})
		}
	}
	return list, rows.Err()
}

func (t *taskService) place(ctx context.Context, project string) (string, error) {
	list, err := t.places(ctx, project)
	switch {
	case err != nil:
		return "", err
	case len(list) == 0:
		return "", tasks.ErrNotFound
	}
	return list[0].place, nil
}

// changed tells the browsers which Projects to read again.
func (t *taskService) changed(place string) {
	t.look()
	list, err := t.places(context.Background(), "")
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	if err != nil {
		t.s.emit("", "work", obj{}) // all of them
		return
	}
	for _, p := range list {
		if p.place == place {
			t.s.emit("", "work", obj{"project": p.project})
		}
	}
}

// refresh does the same for what was changed outside the store: the links of a
// session that was deleted.
func (t *taskService) refresh(ctx context.Context, project string) {
	if place, err := t.place(ctx, project); err == nil {
		t.changed(place)
	}
}

func (t *taskService) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/work", t.lists)
	mux.HandleFunc("GET /api/work/search", t.search)
	mux.HandleFunc("GET /api/projects/{project}/work/export", t.at(t.export))
	mux.HandleFunc("GET /api/projects/{project}/tasks", t.at(t.closedTasks))
	mux.HandleFunc("POST /api/projects/{project}/tasks", t.at(t.createTask))
	mux.HandleFunc("GET /api/projects/{project}/tasks/{task}", t.at(t.readTask))
	mux.HandleFunc("PATCH /api/projects/{project}/tasks/{task}", t.at(t.updateTask))
	mux.HandleFunc("DELETE /api/projects/{project}/tasks/{task}", t.at(t.deleteTask))
	mux.HandleFunc("POST /api/projects/{project}/tasks/{task}/comments", t.at(t.comment))
	mux.HandleFunc("POST /api/projects/{project}/tasks/{task}/links", t.at(t.link))
	mux.HandleFunc("DELETE /api/projects/{project}/tasks/{task}/links", t.at(t.unlink))
	mux.HandleFunc("GET /api/projects/{project}/tasks/{task}/prompt", t.at(t.promptOf))
	mux.HandleFunc("POST /api/projects/{project}/tasks/{task}/assign", t.at(t.assign))
	mux.HandleFunc("POST /api/projects/{project}/notes", t.at(t.createNote))
	t.handoffRoutes(mux)
	mux.HandleFunc("POST /api/projects/{project}/tasks/{task}/review", t.at(t.review))
	mux.HandleFunc("GET /api/projects/{project}/notes/{note}", t.at(t.readNote))
	mux.HandleFunc("PATCH /api/projects/{project}/notes/{note}", t.at(t.updateNote))
	mux.HandleFunc("DELETE /api/projects/{project}/notes/{note}", t.at(t.deleteNote))
}

// A browser acts for the user.
var byUser = tasks.Actor{Kind: tasks.User}

// taskRequestLimit holds the longest text a task may have, with the escapes
// of JSON, and its acceptance criteria.
const taskRequestLimit = 512 << 10

var errTaskRequest = &tasks.Refusal{Kind: tasks.Invalid, Text: "요청 형식을 확인하세요."}

// taskScope is the Project a request is about.
type taskScope struct {
	project Project
	place   string
}

// at serves a request about one Project with the answer of serve: a value for
// the browser, nil when there is nothing to say or serve wrote it itself.
func (t *taskService) at(serve func(http.ResponseWriter, *http.Request, taskScope) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		t.s.mu.Lock()
		project, ok := t.s.projects[r.PathValue("project")]
		t.s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		place, err := t.place(r.Context(), project.ID)
		var answer any
		if err == nil {
			answer, err = serve(w, r, taskScope{project, place})
		}
		switch {
		case err != nil:
			if !refusedAssign(w, err) {
				refuseTask(w, err)
			}
		case answer != nil:
			writeJSON(w, answer)
		}
	}
}

func refuseTask(w http.ResponseWriter, err error) {
	var refusal *tasks.Refusal
	switch {
	case errors.As(err, &refusal):
		status := map[string]int{tasks.Invalid: http.StatusBadRequest, tasks.Forbidden: http.StatusForbidden}[refusal.Kind]
		if status == 0 {
			status = http.StatusConflict
		}
		http.Error(w, refusal.Text, status)
	case errors.Is(err, tasks.ErrConflict):
		refuseWithCode(w, codeTaskChanged, "그사이 다른 곳에서 바뀌었습니다. 바뀐 내용을 확인한 뒤 다시 저장하세요.", http.StatusConflict)
	case errors.Is(err, tasks.ErrNotFound):
		http.Error(w, "찾을 수 없습니다. 다른 곳에서 삭제했을 수 있습니다.", http.StatusNotFound)
	default:
		refuseWithCode(w, codeStoreUnavailable, "작업과 메모를 읽거나 저장하지 못했습니다. 잠시 뒤 다시 시도하세요.", http.StatusServiceUnavailable)
	}
}

// projectWork is what is kept for one Project.
type projectWork struct {
	Project string `json:"project"`
	tasks.List
}

// lists answers with the tasks and notes of every registered Project, or of
// the one that ?project= names.
func (t *taskService) lists(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	placed, err := t.places(r.Context(), r.URL.Query().Get("project"))
	if err != nil {
		refuseTask(w, err)
		return
	}
	out := struct {
		Projects []projectWork `json:"projects"`
	}{make([]projectWork, 0, len(placed))}
	// An overview has no note text or closed tasks. Keep the menu and the
	// tasks of visible sessions exact even when the browser hides repeats.
	today := r.URL.Query().Get("overview")
	var sessions []string
	if today != "" {
		if _, err := time.Parse(time.DateOnly, today); err != nil {
			refuseTask(w, errTaskRequest)
			return
		}
		t.s.mu.Lock()
		sessions = make([]string, 0, len(t.s.sessions))
		for _, row := range t.s.sessions {
			sessions = append(sessions, row.storedKey())
		}
		t.s.mu.Unlock()
	}
	for _, p := range placed {
		var list tasks.List
		if today != "" {
			list, err = t.store.Overview(r.Context(), p.place, today, sessions)
		} else {
			list, err = t.store.List(r.Context(), p.place)
		}
		if err != nil {
			refuseTask(w, err)
			return
		}
		out.Projects = append(out.Projects, projectWork{p.project, list})
	}
	t.s.mu.Lock()
	for _, p := range out.Projects {
		t.showRows(p.Tasks)
		for _, note := range p.Notes {
			t.showLinks(note.Links)
		}
	}
	t.s.mu.Unlock()
	writeJSON(w, out)
}

// workHit is a task or a note a search found.
type workHit struct {
	Project string `json:"project"`
	tasks.Hit
}

const workSearchLimit = 50

func (t *taskService) search(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	placed, err := t.places(r.Context(), r.URL.Query().Get("project"))
	if err != nil {
		refuseTask(w, err)
		return
	}
	// Two Projects may have one place: a hit is shown with the first.
	owner, names := map[string]string{}, []string{}
	for _, p := range placed {
		if _, taken := owner[p.place]; !taken {
			owner[p.place] = p.project
			names = append(names, p.place)
		}
	}
	hits, err := t.store.Search(r.Context(), names, r.URL.Query().Get("q"), workSearchLimit)
	if err != nil {
		refuseTask(w, err)
		return
	}
	out := struct {
		Hits []workHit `json:"hits"`
	}{make([]workHit, 0, len(hits))}
	for _, hit := range hits {
		out.Hits = append(out.Hits, workHit{owner[hit.Place], hit})
	}
	writeJSON(w, out)
}

func (t *taskService) export(w http.ResponseWriter, r *http.Request, at taskScope) (any, error) {
	format := r.URL.Query().Get("format")
	if format != "markdown" && format != "json" {
		return nil, &tasks.Refusal{Kind: tasks.Invalid, Text: "내보낼 형식을 확인하세요."}
	}
	archive, err := t.store.Export(r.Context(), at.place)
	if err != nil {
		return nil, err
	}
	now, ext, contentType := time.Now(), "md", "text/markdown; charset=utf-8"
	if format == "json" {
		ext, contentType = "json", "application/json; charset=utf-8"
	}
	header := w.Header()
	header.Set("Content-Type", contentType)
	header.Set("Content-Disposition", exportDisposition("tasks", exportFilename(at.project.Name+" 작업과 메모", now, ext), now, ext))
	header.Set("X-Content-Type-Options", "nosniff")
	if format == "json" {
		return archive, nil
	}
	_, _ = w.Write(archive.Markdown())
	return nil, nil
}

// closedTasks lists the done tasks before a time: the list of a Project has
// only the last ones.
func (t *taskService) closedTasks(_ http.ResponseWriter, r *http.Request, at taskScope) (any, error) {
	before, err := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	if err != nil || before <= 0 {
		return nil, errTaskRequest
	}
	rows, err := t.store.Closed(r.Context(), at.place, before, 50)
	if err != nil {
		return nil, err
	}
	t.s.mu.Lock()
	t.showRows(rows)
	t.s.mu.Unlock()
	return struct {
		Tasks []tasks.Row `json:"tasks"`
	}{rows}, nil
}

func (t *taskService) readTask(_ http.ResponseWriter, r *http.Request, at taskScope) (any, error) {
	return t.shownTask(t.store.Task(r.Context(), at.place, r.PathValue("task")))
}

func (t *taskService) createTask(w http.ResponseWriter, r *http.Request, at taskScope) (any, error) {
	var in struct {
		tasks.Draft
		RequestID string `json:"requestId"`
	}
	if !decodeInput(w, r, &in, taskRequestLimit) || in.RequestID != "" && !validPromptID(in.RequestID) {
		return nil, errTaskRequest
	}
	ctx := r.Context()
	req := requestForWork(in.RequestID, at, "task", in.Draft)
	got, found, err := req.lookup(ctx, t.db)
	if err != nil {
		return nil, err
	}
	if !found {
		if err := t.keepLinks(ctx, at, in.Links); err != nil {
			return nil, err
		}
		got, err = t.writeWork(ctx, at, req, func(a *tasks.Writer, _ *sql.Tx) (workResult, error) {
			item, err := a.Create(at.project.Name, in.Draft)
			return workResult{task: item.ID}, err
		})
		if err != nil {
			return nil, err
		}
	}
	return t.shownTask(t.store.Task(ctx, at.place, got.task))
}

func (t *taskService) updateTask(w http.ResponseWriter, r *http.Request, at taskScope) (any, error) {
	var in struct {
		Revision int64 `json:"revision"`
		tasks.Change
	}
	if !decodeInput(w, r, &in, taskRequestLimit) {
		return nil, errTaskRequest
	}
	return t.shownTask(t.store.Update(r.Context(), at.place, r.PathValue("task"), byUser, in.Revision, in.Change))
}

func (t *taskService) deleteTask(w http.ResponseWriter, r *http.Request, at taskScope) (any, error) {
	if err := t.store.Delete(r.Context(), at.place, r.PathValue("task"), byUser); err != nil {
		return nil, err
	}
	t.s.schedules.lookAgain() // one that works on it has nothing to do now
	w.WriteHeader(http.StatusNoContent)
	return nil, nil
}

func (t *taskService) comment(w http.ResponseWriter, r *http.Request, at taskScope) (any, error) {
	var in struct {
		Text string `json:"text"`
	}
	if !decodeInput(w, r, &in, taskRequestLimit) {
		return nil, errTaskRequest
	}
	return t.shownTask(t.store.Comment(r.Context(), at.place, r.PathValue("task"), byUser, in.Text))
}

func (t *taskService) link(w http.ResponseWriter, r *http.Request, at taskScope) (any, error) {
	var in tasks.Link
	if !decodeInput(w, r, &in, taskRequestLimit) {
		return nil, errTaskRequest
	}
	links := []tasks.Link{in}
	if err := t.keepLinks(r.Context(), at, links); err != nil {
		return nil, err
	}
	return t.shownTask(t.store.Link(r.Context(), at.place, r.PathValue("task"), byUser, links[0]))
}

func (t *taskService) unlink(_ http.ResponseWriter, r *http.Request, at taskScope) (any, error) {
	kind, target := r.URL.Query().Get("kind"), r.URL.Query().Get("target")
	if kind == tasks.LinkSession {
		t.s.mu.Lock()
		target = t.s.keptSessionKey(target)
		t.s.mu.Unlock()
	}
	return t.shownTask(t.store.Unlink(r.Context(), at.place, r.PathValue("task"), byUser, kind, target))
}

func (t *taskService) readNote(_ http.ResponseWriter, r *http.Request, at taskScope) (any, error) {
	return t.shownNote(t.store.Note(r.Context(), at.place, r.PathValue("note")))
}

func (t *taskService) createNote(w http.ResponseWriter, r *http.Request, at taskScope) (any, error) {
	var in struct {
		tasks.NoteDraft
		RequestID string `json:"requestId"`
	}
	if !decodeInput(w, r, &in, taskRequestLimit) || in.RequestID != "" && !validPromptID(in.RequestID) {
		return nil, errTaskRequest
	}
	ctx := r.Context()
	req := requestForWork(in.RequestID, at, "note", in.NoteDraft)
	got, found, err := req.lookup(ctx, t.db)
	if err != nil {
		return nil, err
	}
	if !found {
		if err := t.keepLinks(ctx, at, in.Links); err != nil {
			return nil, err
		}
		got, err = t.writeWork(ctx, at, req, func(a *tasks.Writer, _ *sql.Tx) (workResult, error) {
			item, err := a.CreateNote(at.project.Name, in.NoteDraft)
			return workResult{note: item.ID}, err
		})
		if err != nil {
			return nil, err
		}
	}
	return t.shownNote(t.store.Note(ctx, at.place, got.note))
}

func (t *taskService) updateNote(w http.ResponseWriter, r *http.Request, at taskScope) (any, error) {
	var in struct {
		Revision int64 `json:"revision"`
		tasks.NoteChange
	}
	if !decodeInput(w, r, &in, taskRequestLimit) {
		return nil, errTaskRequest
	}
	return t.shownNote(t.store.UpdateNote(r.Context(), at.place, r.PathValue("note"), byUser, in.Revision, in.NoteChange))
}

func (t *taskService) deleteNote(w http.ResponseWriter, r *http.Request, at taskScope) (any, error) {
	if err := t.store.DeleteNote(r.Context(), at.place, r.PathValue("note"), byUser); err != nil {
		return nil, err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil, nil
}

// keepLinks makes the links a browser asks for ones to keep. A session, a
// Workspace and a note must be the Project's own, and are named by what they
// are called here and not by what the browser says.
func (t *taskService) keepLinks(ctx context.Context, at taskScope, links []tasks.Link) error {
	for i := range links {
		link := &links[i]
		link.Created = 0
		if link.Kind != tasks.LinkSession {
			link.Role = ""
		}
		switch link.Kind {
		case tasks.LinkIssue, tasks.LinkPR:
			host, _ := githubhost.Split(link.Target)
			if !t.s.registry.githubRegistered(ctx, host) {
				return &tasks.Refusal{Kind: tasks.Invalid, Text: errGitHubUnregistered.Error()}
			}
		case tasks.LinkSession:
			if link.Role != "" {
				// The work it does already is that of the task.
				if err := t.takesTasks(at, link.Target); err != nil {
					return err
				}
			}
			t.s.mu.Lock()
			row, ok := t.s.sessions[link.Target]
			t.s.mu.Unlock()
			if !ok || row.Project != at.project.ID {
				return &tasks.Refusal{Kind: tasks.Invalid, Text: "이 프로젝트의 세션만 연결할 수 있습니다."}
			}
			link.Target, link.Label = row.storedKey(), row.Title
		case tasks.LinkWorkspace:
			if !slices.ContainsFunc(at.project.Workspaces, func(w Workspace) bool { return w.Directory == link.Target }) {
				return &tasks.Refusal{Kind: tasks.Invalid, Text: "이 프로젝트에 등록된 작업 경로만 연결할 수 있습니다."}
			}
			link.Label = filepath.Base(link.Target)
		case tasks.LinkNote:
			note, err := t.store.Note(ctx, at.place, link.Target)
			if errors.Is(err, tasks.ErrNotFound) {
				return &tasks.Refusal{Kind: tasks.Invalid, Text: "이 프로젝트의 메모만 연결할 수 있습니다."}
			} else if err != nil {
				return err
			}
			link.Label = note.Title
		}
	}
	return nil
}

// A session is stored under its key with its store (session_store.go), and a
// browser knows it by the key in its list of sessions. The show functions
// rename the ones in an answer; State.mu is held.

func (t *taskService) showRows(rows []tasks.Row) {
	for _, row := range rows {
		t.showLinks(row.Links)
	}
}

func (t *taskService) showLinks(links []tasks.Link) {
	for i := range links {
		if links[i].Kind == tasks.LinkSession {
			links[i].Target = t.s.shownSessionKey(links[i].Target)
		}
	}
}

func (t *taskService) showHistory(history []tasks.Entry) {
	for i := range history {
		if history[i].Session != "" {
			history[i].Session = t.s.shownSessionKey(history[i].Session)
		}
	}
}

func (t *taskService) shownTask(task tasks.Task, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	t.showLinks(task.Links)
	t.showHistory(task.History)
	return task, nil
}

func (t *taskService) shownNote(note tasks.Note, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	t.showLinks(note.Links)
	t.showHistory(note.History)
	return note, nil
}

// shownSessionKey is what a browser calls a stored session. One of a store
// that no registered Provider has open keeps the name of its store, "" for the
// first one: no session in a browser's list has a key with a slash.
func (s *State) shownSessionKey(stored string) string {
	key, active := s.activeKey(stored)
	if active {
		return key
	}
	scope, _ := splitStoredKey(stored)
	return scope + "/" + key
}

// keptSessionKey is the stored key of what shownSessionKey named.
func (s *State) keptSessionKey(shown string) string {
	if strings.Contains(shown, "/") {
		return storedKey(splitStoredKey(shown))
	}
	id, _, _ := splitSessionKey(shown)
	if p := s.providers[id]; p != nil {
		return p.storedKey(shown)
	}
	return shown
}
