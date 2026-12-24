package ade

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"ez-code/internal/tasks"
)

// A receipt stores pointers, not a copy of what the user typed. A retry
// reads the same objects as they are now. Deleting an item never makes its
// request available again. Old browsers can still omit the creation ID.
type workRequest struct{ id, binding string }
type workResult struct {
	task, note, session, workspace string
	asked                          bool
}

func requestForWork(id string, at taskScope, action string, input any) workRequest {
	if id == "" {
		return workRequest{}
	}
	return workRequest{id, handoffDigest([]any{at.place, at.project.ID, action, input})}
}

var errWorkRequestConflict = refuse(http.StatusConflict, "이 요청 번호는 다른 요청에 이미 사용했습니다.")

func (r workRequest) lookup(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (workResult, bool, error) {
	var result workResult
	if r.id == "" {
		return result, false, nil
	}
	var binding string
	err := db.QueryRowContext(ctx, "SELECT binding,task,note,session,workspace,asked FROM work_requests WHERE id=?", r.id).
		Scan(&binding, &result.task, &result.note, &result.session, &result.workspace, &result.asked)
	if errors.Is(err, sql.ErrNoRows) {
		return workResult{}, false, nil
	}
	if err != nil {
		return workResult{}, false, err
	}
	if binding != r.binding {
		return workResult{}, false, errWorkRequestConflict
	}
	return result, true, nil
}

func (r workRequest) save(ctx context.Context, tx *sql.Tx, out workResult) error {
	if r.id == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO work_requests(id,binding,task,note,session,workspace,asked) VALUES(?,?,?,?,?,?,?)",
		r.id, r.binding, out.task, out.note, out.session, out.workspace, out.asked)
	if err == nil && out.session != "" {
		_, err = tx.ExecContext(ctx, "DELETE FROM work_openings WHERE session=? AND request=?", out.session, r.id)
	}
	return err
}

// writeWork serializes the receipt check with all changes the request makes.
// An error (including a queue refusal) rolls all of them back and publishes nothing.
func (t *taskService) writeWork(ctx context.Context, at taskScope, r workRequest, change func(*tasks.Writer, *sql.Tx) (workResult, error)) (out workResult, err error) {
	err = t.store.WriteWith(ctx, at.place, byUser, func(w *tasks.Writer, tx *sql.Tx) (bool, error) {
		existing, found, err := r.lookup(ctx, tx)
		if err != nil || found {
			out = existing
			return false, err
		}
		out, err = change(w, tx)
		if err != nil {
			return false, err
		}
		return true, r.save(ctx, tx, out)
	})
	return out, err
}

// Resolve the original session, even if the task was subsequently reassigned.
// A store switch must never redirect a retry to another session of the same name.
func (t *taskService) assignedResult(ctx context.Context, at taskScope, got workResult) (assignedTask, error) {
	task, err := t.store.Task(ctx, at.place, got.task)
	if err != nil {
		return assignedTask{}, err
	}
	t.s.mu.Lock()
	key, active := t.s.activeKey(got.session)
	row, ok := t.s.sessions[key]
	t.s.mu.Unlock()
	if !active || !ok || row.Project != at.project.ID || row.Workspace != got.workspace || row.storedKey() != got.session {
		return assignedTask{}, errSessionStoreChanged
	}
	_, _ = t.shownTask(task, nil)
	return assignedTask{Session: key, Workspace: got.workspace, Task: task}, nil
}

// holdWorkSession prevents a Provider restart between checking the target
// and committing its prompt. The caller holds the Project's read lock.
func (s *State) holdWorkSession(row Session, expected *Provider) (func(), error) {
	control := s.control(row.Provider)
	if control == nil || !control.admission.TryRLock() {
		return nil, refuse(http.StatusConflict, "Provider 상태가 변경 중입니다.")
	}
	s.mu.Lock()
	current, ok := s.sessions[row.Key]
	p := s.providers[row.Provider]
	s.mu.Unlock()
	if !ok || p == nil || p.epoch != expected.epoch || p.storageScope != expected.storageScope || p.storageScope != row.StorageScope || current.storedKey() != row.storedKey() || current.Workspace != row.Workspace || current.Project != row.Project || current.Archived {
		control.admission.RUnlock()
		return nil, errSessionStoreChanged
	}
	return control.admission.RUnlocker(), nil
}
