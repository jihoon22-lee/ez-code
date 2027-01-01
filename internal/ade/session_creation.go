package ade

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
)

// openedSession is what came of a request for a session.
type openedSession struct {
	key, workspace string
	review         bool
	// queued says that the first prompt is in the session's queue, or went
	// out from there. Otherwise the page sends it.
	queued bool
}

// openOnce is openAsked for a request that may be asked again while the first
// try is at work: making a Worktree takes long enough for a connection to
// break. ctx is the Daemon's lifetime, asked that of the HTTP request.
func (s *State) openOnce(ctx, asked context.Context, owner *string, in sessionRequest) (openedSession, error) {
	if in.RequestID == "" { // an older page
		return s.openAsked(ctx, owner, in)
	}
	return s.openings.do(asked, workRequest{in.RequestID, handoffDigest([]any{"session", owner, in})}, func() (openedSession, error) {
		return s.openAsked(ctx, owner, in)
	})
}

// openAsked opens the session that a page asks for: in a Worktree that is made
// for it when it wants one, and with the first prompt in its queue while the
// Workspace is being prepared, when Native would not get it. The ID of the
// request is that of the Worktree and of the queued prompt as well: a page that
// got no answer asks again and finds all three.
func (s *State) openAsked(ctx context.Context, owner *string, in sessionRequest) (out openedSession, err error) {
	if in.Worktree != nil || in.Text != "" {
		switch {
		case !validPromptID(in.RequestID):
			return out, refuse(http.StatusBadRequest, "세션 생성 요청 번호를 확인하세요.")
		case in.ReviewSource != "":
			return out, refuse(http.StatusBadRequest, "읽기 전용 리뷰에는 새 Worktree나 첫 메시지를 함께 보낼 수 없습니다.")
		case len(in.Text) > queueTextLimit:
			return out, refuse(http.StatusBadRequest, "대기 메시지 길이를 확인하세요.")
		}
	}
	if in.Worktree == nil {
		out.key, out.review, err = s.createSessionInStore(ctx, owner, in)
	} else {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, assignTimeLimit)
		defer cancel()
		own := &ownWorktree{id: in.RequestID, branch: in.Worktree.Branch, usual: "session-" + time.Now().Format("20060102-1504")}
		out.key, _, err = s.openSessionIn(ctx, owner, in, own)
	}
	if err == nil {
		out.workspace, out.queued, err = s.firstPrompt(ctx, out.key, in)
	}
	if err != nil {
		if in.Worktree != nil {
			// Nobody has used it: the next try makes another, under this ID or a new one.
			s.managedTrees.drop(ctx, in.RequestID)
		}
		return openedSession{}, err
	}
	return out, nil
}

// firstPrompt queues the first prompt of a session that was just opened if its
// Workspace is not ready. A session that should get it and cannot goes again,
// and is forgotten: the same request opens another. One that cannot be taken
// back stays, for the same request to go on with.
func (s *State) firstPrompt(ctx context.Context, key string, in sessionRequest) (workspace string, queued bool, err error) {
	s.mu.Lock()
	row, ok := s.sessions[key]
	p := s.providers[row.Provider]
	s.mu.Unlock()
	if !ok || p == nil {
		return "", false, refuse(http.StatusConflict, "만든 세션을 찾을 수 없습니다. 세션 목록을 확인하세요.")
	}
	if strings.TrimSpace(in.Text) == "" {
		return row.Workspace, false, nil
	}
	if queued, err = s.queueFirst(ctx, row, p, in); err != nil {
		s.discardOpening(ctx, row)
		s.mu.Lock()
		_, kept := s.sessions[key]
		s.mu.Unlock()
		if !kept {
			s.releaseOpening(ctx, in.RequestID, row.storedKey())
		}
		var refusal *requestError
		if !errors.As(err, &refusal) {
			err = refuse(http.StatusServiceUnavailable, "첫 메시지를 대기열에 넣지 못했습니다.")
		}
		return "", false, err
	}
	return row.Workspace, queued, nil
}

func (s *State) queueFirst(ctx context.Context, row Session, p *Provider, in sessionRequest) (queued bool, err error) {
	// Serialised with an unregister of the Project, like any queue change.
	lock := s.projectLock(row.Project)
	if lock == nil {
		return false, refuse(http.StatusConflict, "등록된 프로젝트를 선택하세요.")
	}
	lock.RLock()
	defer lock.RUnlock()
	release, err := s.holdWorkSession(row, p)
	if err != nil {
		return false, err
	}
	defer release()
	tx, err := s.registry.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	queued, err = promptQueued(ctx, tx, in.RequestID)
	if err != nil || queued || s.commands.hold(row.Workspace) == nil {
		return queued, err
	}
	err = queuePrompt(ctx, tx, queueItem{ID: in.RequestID, Session: row.storedKey(), Project: row.Project, Workspace: row.Workspace, Epoch: p.epoch, Generation: s.generation, Text: in.Text})
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		return false, err
	}
	s.notifyQueue()
	return true, nil
}

// Native session creation cannot be part of a SQLite transaction. Reserve
// the request before contacting the CLI and keep only the resulting pointer.
// A lost HTTP response can be replayed after restart, even for a review.
// If the process stopped between the two writes, do not create a second
// session on the assumption that the first one never reached Native. Only an
// answer of Native that there is none releases the request (releaseOpening).
func (s *State) claimOpening(ctx context.Context, p *Provider, in sessionRequest) (workRequest, string, error) {
	if in.RequestID == "" {
		return workRequest{}, "", nil
	}
	if !validPromptID(in.RequestID) {
		return workRequest{}, "", refuse(http.StatusBadRequest, "세션 생성 요청 번호를 확인하세요.")
	}
	id := workRequest{
		id:      in.RequestID,
		binding: handoffDigest([]any{"session-opening", p.storageScope, in}),
	}
	unavailable := refuse(http.StatusServiceUnavailable, "세션 생성 기록을 확인할 수 없습니다. 같은 요청으로 다시 확인하세요.")
	if s.registry == nil {
		return workRequest{}, "", unavailable
	}
	db := s.registry.db
	result, err := db.ExecContext(ctx, `INSERT INTO work_requests(id,binding,task,note,session,workspace,asked)
        VALUES(?,?,'','','',?,0) ON CONFLICT(id) DO NOTHING`, id.id, id.binding, in.Workspace)
	if err != nil {
		return workRequest{}, "", unavailable
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return workRequest{}, "", unavailable
	}
	if changed == 1 {
		return id, "", nil
	}
	saved, found, err := id.lookup(ctx, db)
	if err == errWorkRequestConflict {
		return workRequest{}, "", err
	}
	if err != nil || !found {
		return workRequest{}, "", unavailable
	}
	if saved.session == "" {
		return workRequest{}, "", refuse(http.StatusConflict, "아직 세션 생성 결과를 확인할 수 없습니다. 잠시 후 다시 확인하거나 세션 목록을 확인하세요.")
	}
	s.mu.Lock()
	key, active := s.activeKey(saved.session)
	row, present := s.sessions[key]
	s.mu.Unlock()
	if !active || !present || row.Archived || row.Provider != p.ID || row.storedKey() != saved.session ||
		row.Project != in.Project || row.Workspace != in.Workspace || row.Workspace != saved.workspace ||
		row.ReadOnlyReview != (in.ReviewSource != "") {
		return workRequest{}, "", errSessionStoreChanged
	}
	return id, key, nil
}

// releaseOpening forgets a request whose session Native refused to open, or
// that was taken back at once: the same request may be made again. stored is
// the session it was finished with, "" before that.
func (s *State) releaseOpening(ctx context.Context, request, stored string) {
	if request == "" {
		return
	}
	if _, err := s.registry.db.ExecContext(context.WithoutCancel(ctx), "DELETE FROM work_requests WHERE id=? AND session=?", request, stored); err != nil {
		log.Printf("could not release the request for a session: %v", err)
	}
}

func (s *State) finishOpening(ctx context.Context, id workRequest, stored string) error {
	if id.id == "" {
		return nil
	}
	// The session is there, even if the time for the request has just run out.
	result, err := s.registry.db.ExecContext(context.WithoutCancel(ctx), `UPDATE work_requests SET session=? WHERE id=? AND binding=? AND session=''`, stored, id.id, id.binding)
	if err == nil {
		if n, err := result.RowsAffected(); err == nil && n == 1 {
			return nil
		}
	}
	return refuse(http.StatusServiceUnavailable, "세션은 만들었지만 요청 기록을 저장하지 못했습니다. 세션 목록에서 확인하세요.")
}
