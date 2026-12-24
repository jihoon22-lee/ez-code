package ade

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"ez-code/internal/tasks"
)

// A task is given to a session: one that is there, or a new one, in a
// Workspace of its Project or in a Worktree that is made for it. What the
// session gets is a prompt in its queue, which goes the way of any other.
//
// The request has an ID, and a browser that got no answer asks again with it.
// The Worktree and the queued prompt carry that ID, so that neither is made
// twice.

// taskAssignment is what a browser asks for.
type taskAssignment struct {
	RequestID string `json:"requestId"`         // 32 hex digits
	Session   string `json:"session,omitempty"` // "" opens a new one with what follows
	Provider  string `json:"provider,omitempty"`
	Agent     string `json:"agent,omitempty"`
	Model     string `json:"model,omitempty"`
	Variant   string `json:"variant,omitempty"`
	Preset    string `json:"preset,omitempty"` // whose instructions the session gets
	Workspace string `json:"workspace,omitempty"`
	// Makes a Worktree of the Workspace for the new session.
	Worktree *taskWorktree `json:"worktree,omitempty"`
	Text     string        `json:"text,omitempty"` // what the user adds to the task
}

type taskWorktree struct {
	Branch string `json:"branch,omitempty"` // named after the task when left out
}

// assignedTask says who has a task now.
type assignedTask struct {
	Session   string     `json:"session"`
	Workspace string     `json:"workspace"`
	Task      tasks.Task `json:"task"`
}

// assigning is a request that is being worked on, or what came of it.
type assigning struct {
	binding string
	done    chan struct{}
	out     assignedTask
	err     error
}

const assignTimeLimit = 2 * time.Minute // a Worktree of a large repository, and a session

func (t *taskService) assign(w http.ResponseWriter, r *http.Request, at taskScope) (any, error) {
	var in taskAssignment
	if !decodeInput(w, r, &in, taskRequestLimit) || !validPromptID(in.RequestID) {
		return nil, errTaskRequest
	}
	store, valid := requestedSessionStore(r)
	if !valid {
		return nil, errSessionStoreChanged
	}
	req := requestForWork(in.RequestID, at, "assign", []any{r.PathValue("task"), store, in})
	return t.once(r, at, req, func(ctx context.Context) (assignedTask, error) {
		return t.give(ctx, at, r.PathValue("task"), store, in, req)
	})
}

// once joins simultaneous calls during Native session creation. Only the
// requests in flight live here. The database answers even after a restart.
func (t *taskService) once(r *http.Request, at taskScope, req workRequest, do func(context.Context) (assignedTask, error)) (any, error) {
	t.mu.Lock()
	if job := t.assigned[req.id]; job != nil {
		t.mu.Unlock()
		if job.binding != req.binding {
			return nil, errWorkRequestConflict
		}
		select {
		case <-job.done:
			return job.out, job.err
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	if t.assigned == nil {
		t.assigned = make(map[string]*assigning)
	}
	job := &assigning{done: make(chan struct{}), binding: req.binding}
	t.assigned[req.id] = job
	t.mu.Unlock()
	// Native work outlives a browser that gave up waiting.
	ctx, cancel := context.WithTimeout(t.s.lifetime, assignTimeLimit)
	defer cancel()
	if got, found, err := req.lookup(ctx, t.db); err != nil {
		job.err = err
	} else if found {
		job.out, job.err = t.assignedResult(ctx, at, got)
	} else {
		job.out, job.err = do(ctx)
	}
	t.mu.Lock()
	delete(t.assigned, req.id)
	close(job.done)
	t.mu.Unlock()
	return job.out, job.err
}

// give does what an assignment asks for, from where an earlier try stopped.
func (t *taskService) give(ctx context.Context, at taskScope, ref string, store *string, in taskAssignment, req workRequest) (assignedTask, error) {
	task, err := t.store.Task(ctx, at.place, ref)
	if err != nil {
		return assignedTask{}, err
	}
	sent, err := promptQueued(ctx, t.db, in.RequestID)
	if err != nil {
		return assignedTask{}, err
	}
	if sent {
		// Pre-receipt queues contain no proof of the original task or input.
		return assignedTask{}, errWorkRequestConflict
	}
	if err = task.Assignable(); err != nil {
		return assignedTask{}, err
	}
	if in.Session != "" {
		if err = t.takesTasks(at, in.Session); err == nil {
			err = t.hand(ctx, at, task.ID, in.Session, store, in, req)
		}
	} else {
		err = t.handNew(ctx, at, task, store, in, req)
	}
	if err != nil {
		return assignedTask{}, err
	}
	got, found, err := req.lookup(ctx, t.db)
	if err != nil {
		return assignedTask{}, err
	}
	if !found {
		return assignedTask{}, errWorkRequestConflict
	}
	return t.assignedResult(ctx, at, got)
}

// takesTasks refuses a session that cannot be given a task.
func (t *taskService) takesTasks(at taskScope, key string) error {
	t.s.mu.Lock()
	row, ok := t.s.sessions[key]
	t.s.mu.Unlock()
	switch {
	case !ok || row.Project != at.project.ID:
		return refuse(http.StatusBadRequest, "이 프로젝트의 세션에만 작업을 맡길 수 있습니다.")
	case row.ReadOnlyReview:
		return refuse(http.StatusBadRequest, "읽기 전용 리뷰 세션에는 작업을 맡길 수 없습니다.")
	case row.ParentNative != "":
		return refuse(http.StatusBadRequest, "하위 에이전트 세션에는 작업을 맡길 수 없습니다.")
	case row.Archived:
		return refuse(http.StatusConflict, "보관된 세션에는 작업을 맡길 수 없습니다. 먼저 복원하세요.")
	}
	return nil
}

// handNew gives a task to a session it opens. A Worktree it made for that
// stays when the session does not come about, for the next try with the same
// ID; the session goes when it does not get the task.
func (t *taskService) handNew(ctx context.Context, at taskScope, task tasks.Task, store *string, in taskAssignment, request workRequest) error {
	req := sessionRequest{Provider: in.Provider, Agent: in.Agent, Model: in.Model, Variant: in.Variant,
		Project: at.project.ID, Workspace: in.Workspace, Title: taskSessionTitle(task), Preset: in.Preset}
	var own *ownWorktree
	needed := 1
	if in.Worktree != nil {
		needed++
		own = &ownWorktree{id: in.RequestID, branch: in.Worktree.Branch, usual: taskBranch(task)}
	}
	if err := task.Row.CheckNewLinks(needed); err != nil {
		return err
	}
	key, tree, err := t.s.openSessionIn(ctx, store, req, own)
	if err != nil {
		return err
	}
	var links []tasks.Link
	if own != nil {
		links = append(links, tree.link())
	}
	t.s.mu.Lock()
	opened := t.s.sessions[key]
	t.s.mu.Unlock()
	if err = t.markOpening(ctx, opened, request); err == nil {
		err = t.hand(ctx, at, task.ID, key, &opened.StorageScope, in, request, links...)
	}
	if err != nil {
		t.s.discardOpening(ctx, opened)
	}
	return err
}

// ownWorktree is a Worktree to make for a session: under the ID of the request
// for it, on the branch it names, or else on one with the usual name.
type ownWorktree struct{ id, branch, usual string }

// openSessionIn opens a session that is to get a prompt, in a Worktree of its
// own when there is one to make. Without the session the Worktree stays, for
// the next try with the same ID or for whoever drops it.
func (s *State) openSessionIn(ctx context.Context, store *string, req sessionRequest, own *ownWorktree) (key string, tree managedWorkspace, err error) {
	if own != nil {
		// What would keep the session from opening shows before there is a
		// Worktree for it.
		_, _, ws, release, err := s.prepareSession(store, &req)
		if err != nil {
			return "", tree, err
		}
		release()
		if tree, err = s.managedTrees.makeFor(ctx, ws.ID, own.id, own.branch, own.usual); err != nil {
			return "", tree, err
		}
		req.Workspace = tree.Workspace
	}
	key, _, err = s.createSessionInStore(ctx, store, req)
	return key, tree, err
}

// taskBranch names the branch that work on a task goes to.
func taskBranch(task tasks.Task) string { return fmt.Sprintf("task-%d", task.Number) }

// link ties a task to the Worktree that was made for it.
func (w managedWorkspace) link() tasks.Link {
	label := strings.TrimPrefix(w.CreatedBranch, "refs/heads/")
	if label == "" {
		label = filepath.Base(w.Directory)
	}
	return tasks.Link{Kind: tasks.LinkWorkspace, Target: w.Directory, Label: label}
}

// taskSessionTitle names the session that is opened for a task.
func taskSessionTitle(task tasks.Task) string {
	return cutTitle(fmt.Sprintf("#%d %s", task.Number, task.Title))
}

// cutTitle cuts a name to what the name of a session may be.
func cutTitle(title string) string {
	for len(title) > sessionTitleBytes {
		_, size := utf8.DecodeLastRuneInString(title)
		title = title[:len(title)-size]
	}
	return strings.TrimSpace(title)
}

// hand gives a task to a session.
func (t *taskService) hand(ctx context.Context, at taskScope, id, key string, store *string, in taskAssignment, req workRequest, links ...tasks.Link) error {
	s := t.s
	// Serialised with an unregister of the Project, like any queue change.
	lock := s.projectLock(at.project.ID)
	if lock == nil {
		return refuse(http.StatusConflict, "등록된 프로젝트를 선택하세요.")
	}
	lock.RLock()
	defer lock.RUnlock()
	s.mu.Lock()
	row, ok := s.sessions[key]
	p := s.providers[row.Provider]
	s.mu.Unlock()
	if !ok || p == nil || row.Project != at.project.ID {
		return refuse(http.StatusConflict, "맡길 세션을 찾을 수 없습니다. 다시 시도하세요.")
	}
	if store != nil && row.StorageScope != *store {
		return errSessionStoreChanged
	}
	release, err := s.holdWorkSession(row, p)
	if err != nil {
		return err
	}
	defer release()
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = t.handOver(ctx, tx, at.place, id, byUser, in.RequestID, row, p, in.Text, links...); err != nil {
		return err
	}
	if err = req.save(ctx, tx, workResult{task: id, session: row.storedKey(), workspace: row.Workspace}); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.notifyQueue()
	t.changed(at.place)
	return nil
}

// handOver gives a task to a session and queues what it is told, in the
// caller's transaction: there is never one without the other. note is what the
// user adds.
func (t *taskService) handOver(ctx context.Context, tx *sql.Tx, place, id string, by tasks.Actor, request string, row Session, p *Provider, note string, links ...tasks.Link) error {
	task, err := t.store.Assign(ctx, tx, place, id, by, tasks.Link{Target: row.storedKey(), Label: row.Title}, links...)
	if err != nil {
		return err
	}
	text, err := t.promptFor(ctx, place, task, note, p.ezTools)
	if err != nil {
		return err
	}
	return queuePrompt(ctx, tx, queueItem{ID: request, Session: row.storedKey(), Project: row.Project, Workspace: row.Workspace, Epoch: p.epoch, Generation: t.s.generation, Text: text})
}

// promptOf shows what a session would be told of a task, without what the user
// adds: one that is named, or a new one of a Provider.
func (t *taskService) promptOf(_ http.ResponseWriter, r *http.Request, at taskScope) (any, error) {
	task, err := t.store.Task(r.Context(), at.place, r.PathValue("task"))
	if err != nil {
		return nil, err
	}
	provider := r.URL.Query().Get("provider")
	if session := r.URL.Query().Get("session"); session != "" {
		provider, _, _ = splitSessionKey(session)
	}
	t.s.mu.Lock()
	p := t.s.providers[provider]
	t.s.mu.Unlock()
	text, err := t.promptFor(r.Context(), at.place, task, "", p != nil && p.ezTools)
	if err != nil {
		return nil, err
	}
	return struct {
		Text string `json:"text"`
	}{text}, nil
}

// refusedAssign answers for the errors of what an assignment does outside
// internal/tasks. It reports whether it did.
func refusedAssign(w http.ResponseWriter, err error) bool {
	var refusal *requestError
	switch {
	case errors.Is(err, errSessionStoreChanged):
		refuseStoreChange(w)
	case errors.As(err, &refusal):
		http.Error(w, refusal.message, refusal.status)
	case errors.Is(err, errConfigUntrusted) || nativeStatus(err) != 0:
		nativeError(w, err)
	default:
		return false
	}
	return true
}
