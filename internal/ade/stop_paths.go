package ade

import (
	"context"
	"net/http"
	"net/url"
	"slices"
)

// stopRoutes are the requests that end work at a Provider: a session's
// interrupt and the cancellation of one of its Jobs. Neither writes to the
// store; with the answer to a waiting request and a Provider's stop they are
// what stopRequest lets through when the store cannot be written.
func (s *State) stopRoutes(ctx context.Context, mux *http.ServeMux, lookup func(http.ResponseWriter, *http.Request) (Session, *Provider)) {
	mux.HandleFunc("POST /api/sessions/{key}/jobs/{job}/cancel", func(w http.ResponseWriter, r *http.Request) {
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		var owner struct{ Project, Workspace, Epoch, Generation string }
		if !input(w, r, &owner) {
			return
		}
		if row.Project != owner.Project || row.Workspace != owner.Workspace || owner.Generation != s.generation || !nativeID(r.PathValue("job")) {
			http.Error(w, "작업 소유 범위가 변경됐습니다.", http.StatusConflict)
			return
		}
		lock := s.projectLock(row.Project)
		if lock == nil {
			http.NotFound(w, r)
			return
		}
		lock.RLock()
		defer lock.RUnlock()
		current, release := s.admit(w, p.ID)
		if current == nil {
			return
		}
		defer release()
		s.mu.Lock()
		latest, found := s.sessions[row.Key]
		s.mu.Unlock()
		if !found || latest.Workspace != owner.Workspace || latest.Project != owner.Project {
			http.Error(w, "작업 경로가 변경됐습니다.", http.StatusConflict)
			return
		}
		if current.epoch != p.epoch || current.epoch != owner.Epoch || current.nativeCapabilities()["jobCancellation"] != true {
			http.Error(w, "Job 취소를 사용할 수 없습니다.", http.StatusConflict)
			return
		}
		value, err := p.call(r.Context(), "GET", "/api/experimental/job?sessionID="+url.QueryEscape(row.Native), nil)
		if err != nil {
			nativeError(w, err)
			return
		}
		jobID := r.PathValue("job")
		if !slices.ContainsFunc(rows(p.unwrap(value)), func(raw any) bool {
			job := object(raw)
			return job["id"] == jobID && job["sessionID"] == row.Native && job["status"] == "running"
		}) {
			http.Error(w, "실행 중인 세션 Job을 찾을 수 없습니다.", http.StatusConflict)
			return
		}
		if _, err = p.call(r.Context(), "POST", "/api/experimental/job/"+url.PathEscape(jobID)+"/cancel", nil); err != nil {
			nativeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/sessions/{key}/interrupt", func(w http.ResponseWriter, r *http.Request) {
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		var in struct{ Epoch, Generation string }
		if r.ContentLength != 0 && !input(w, r, &in) {
			return
		}
		current, release := s.admit(w, p.ID)
		if current == nil {
			return
		}
		defer release()
		if current.epoch != p.epoch || in.Epoch != "" && in.Epoch != current.epoch || in.Generation != "" && in.Generation != s.generation {
			http.Error(w, "Provider 상태가 변경되었습니다.", http.StatusConflict)
			return
		}
		_, err := p.call(ctx, "POST", p.sessionPath(row.Native)+"/interrupt", obj{})
		if err != nil {
			nativeError(w, err)
			return
		}
		w.WriteHeader(204)
	})
}
