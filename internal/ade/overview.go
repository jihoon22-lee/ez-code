package ade

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

type Attention struct {
	Permissions int  `json:"permissions"`
	Questions   int  `json:"questions"`
	Known       bool `json:"known"`
}

func (p *Provider) pending(ctx context.Context) (map[string]Attention, bool) {
	result := map[string]Attention{}
	location := "?location%5Bdirectory%5D=" + url.QueryEscape(p.workspace)
	paths := []string{p.path("/permission", "/api/permission/request"+location), p.path("/question", "/api/form"+location)}
	for i, path := range paths {
		value, err := p.call(ctx, "GET", path, nil)
		if err != nil {
			return nil, false
		}
		items, ok := p.unwrap(value).([]any)
		if !ok {
			return nil, false
		}
		for _, item := range items {
			fields := object(item)
			if !nativeID(fields["id"]) || !nativeID(fields["sessionID"]) {
				return nil, false
			}
			id := str(fields["sessionID"])
			a := result[id]
			if i == 0 {
				a.Permissions++
			} else {
				a.Questions++
			}
			result[id] = a
		}
	}
	return result, true
}
func executing(status string) bool {
	return status == "running" || status == "busy" || status == "retry"
}
func (s *State) summary(project string) string {
	var run, idle, done, failed, interrupted, offline, perm, question, unknown int
	for _, row := range s.sessions {
		if project != "" && row.Project != project {
			continue
		}
		if !s.health[row.Provider].API {
			offline++
			continue
		}
		switch {
		case executing(row.Status):
			run++
		case row.Status == "idle":
			idle++
		case row.Status == "succeeded":
			done++
		case row.Status == "failed":
			failed++
		case row.Status == "interrupted":
			interrupted++
		}
		if row.Attention.Known {
			perm += row.Attention.Permissions
			question += row.Attention.Questions
		} else {
			unknown++
		}
	}
	label := fmt.Sprintf("실행 %d · 대기 %d · 완료 %d · 오류 %d · 승인 %d · 질문 %d", run, idle, done, failed, perm, question)
	if interrupted > 0 {
		label += fmt.Sprintf(" · 중단 %d", interrupted)
	}
	if offline > 0 {
		label += fmt.Sprintf(" · 오프라인 %d", offline)
	}
	if unknown > 0 {
		label += fmt.Sprintf(" · 요청 확인 중 %d", unknown)
	}
	return label
}
func (s *State) dashboardRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/overview/surface", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		label := s.summary("")
		s.mu.Unlock()
		writeJSON(w, statusSurface("overview", label, r.URL.Query().Get("delta") != "1"))
	})
	mux.HandleFunc("GET /api/projects/{project}/surface", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("project")
		s.mu.Lock()
		_, ok := s.projects[id]
		label := s.summary(id)
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, statusSurface("project-"+id, label, r.URL.Query().Get("delta") != "1"))
	})
}
func (s *State) unregister(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("project")
	lock := s.projectLock(id)
	if lock == nil {
		http.NotFound(w, r)
		return
	}
	lock.Lock()
	defer lock.Unlock()
	s.mu.Lock()
	project, ok := s.projects[id]
	s.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	for _, p := range s.providerList() {
		if c := s.controls[p.ID]; c != nil {
			if !c.admission.TryRLock() {
				http.Error(w, p.Name+" 상태 변경 후 다시 시도하세요.", 409)
				return
			}
			defer c.admission.RUnlock()
			s.mu.Lock()
			ready := c.lifecycle == "running" && s.providers[p.ID].epoch == p.epoch && s.health[p.ID].API
			s.mu.Unlock()
			if !ready {
				http.Error(w, p.Name+"의 작업 상태를 확인한 후 다시 시도하세요.", 409)
				return
			}
		}
		for _, work := range project.Workspaces {
			if err := s.refreshScope(r.Context(), p.inWorkspace(project.ID, work), true); err != nil {
				http.Error(w, p.Name+"의 작업 상태를 확인한 후 다시 시도하세요.", 409)
				return
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var blockers []string
	for key, row := range s.sessions {
		if row.Project != id {
			continue
		}
		switch {
		case s.submitting[key] || executing(row.Status):
			blockers = append(blockers, row.Title+" (실행 중)")
		case !row.Attention.Known:
			blockers = append(blockers, row.Title+" (대기 요청 확인 중)")
		case row.Attention.Permissions+row.Attention.Questions > 0:
			blockers = append(blockers, fmt.Sprintf("%s (승인 %d, 질문 %d)", row.Title, row.Attention.Permissions, row.Attention.Questions))
		}
	}
	if len(blockers) > 0 {
		slices.Sort(blockers)
		http.Error(w, "작업 종료 또는 응답 후 등록을 해제하세요. "+strings.Join(blockers, ", "), 409)
		return
	}
	if err := s.registry.unlink(id, project.Workspaces...); err != nil {
		http.Error(w, "등록 정보를 저장하지 못했습니다.", 500)
		return
	}
	delete(s.projects, id)
	delete(s.projectLife, id)
	for _, ws := range project.Workspaces {
		for provider := range s.providers {
			delete(s.scopeLocks, provider+"~"+ws.ID)
		}
	}
	for key, row := range s.sessions {
		if row.Project == id {
			delete(s.sessions, key)
			delete(s.live, key)
			delete(s.textParts, key)
			delete(s.submitting, key)
			s.emit("", "remove", key)
		}
	}
	s.emit("", "projects", s.projectList())
	w.WriteHeader(204)
}
