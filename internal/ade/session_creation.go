package ade

import (
	"context"
	"net/http"
)

// Native session creation cannot be part of a SQLite transaction. Reserve
// the request before contacting the CLI and keep only the resulting pointer.
// A lost HTTP response can be replayed after restart, even for a review.
// If the process stopped between the two writes, do not create a second
// session on the assumption that the first one never reached Native.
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

func (s *State) finishOpening(ctx context.Context, id workRequest, stored string) error {
	if id.id == "" {
		return nil
	}
	result, err := s.registry.db.ExecContext(ctx, `UPDATE work_requests SET session=? WHERE id=? AND binding=? AND session=''`, stored, id.id, id.binding)
	if err == nil {
		if n, err := result.RowsAffected(); err == nil && n == 1 {
			return nil
		}
	}
	return refuse(http.StatusServiceUnavailable, "세션은 만들었지만 요청 기록을 저장하지 못했습니다. 세션 목록에서 확인하세요.")
}
