package ade

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

type Attention struct {
	Permissions int  `json:"permissions"`
	Questions   int  `json:"questions"`
	Known       bool `json:"known"`
}

func (p *Provider) pending(ctx context.Context) (map[string]Attention, bool) {
	requests, err := p.attentionRequests(ctx)
	return attentionCounts(requests), err == nil
}
func attentionCounts(requests []AttentionRequest) map[string]Attention {
	counts := map[string]Attention{}
	for _, req := range requests {
		a := counts[req.Native]
		if req.Kind == "permission" {
			a.Permissions++
		} else {
			a.Questions++
		}
		counts[req.Native] = a
	}
	return counts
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
	target := r.PathValue("workspace")
	workspaces := project.Workspaces
	if target != "" {
		work, found := project.workspace(target)
		if !found {
			http.NotFound(w, r)
			return
		}
		if len(workspaces) == 1 {
			http.Error(w, "마지막 작업 경로는 프로젝트 등록 해제를 사용하세요.", 409)
			return
		}
		workspaces = []Workspace{work}
	}
	for _, workspace := range workspaces {
		if reserved, err := s.workflows.workspaceReserved(r.Context(), workspace); reserved || err != nil {
			http.Error(w, "작업 경로의 쓰기 작업이 끝난 뒤 다시 시도하세요.", 409)
			return
		}
		if s.managedTrees.busy(workspace.ID) {
			http.Error(w, "관리 Worktree를 회수한 뒤 등록을 해제하세요.", 409)
			return
		}
		var queued int
		if err := s.registry.db.QueryRowContext(r.Context(), "SELECT count(*) FROM prompt_queue WHERE project=? AND workspace=?", project.ID, workspace.ID).Scan(&queued); err != nil || queued != 0 {
			http.Error(w, "프롬프트 대기열을 확인한 뒤 등록을 해제하세요.", 409)
			return
		}
		if s.workflows.active(project.ID, workspace.ID) {
			http.Error(w, "이 작업 경로의 워크플로를 마친 후 등록을 해제하세요.", 409)
			return
		}
		if s.surfaces.hasPending(project.ID, workspace.ID) {
			http.Error(w, "화면 입력 요청에 응답하거나 작업을 종료한 후 등록을 해제하세요.", 409)
			return
		}
		if active := s.terminals.active(workspace.ID); len(active) > 0 {
			http.Error(w, fmt.Sprintf("이 작업 경로의 터미널 %d개를 종료한 후 등록을 해제하세요.", len(active)), http.StatusConflict)
			return
		}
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
		for _, work := range workspaces {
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
		if row.Project != id || target != "" && row.Workspace != target {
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
	if target == "" {
		if err := s.registry.unlink(id, project.Workspaces...); err != nil {
			http.Error(w, "등록 정보를 저장하지 못했습니다.", 500)
			return
		}
		delete(s.projects, id)
		delete(s.projectLife, id)
	} else {
		updated, err := s.registry.detachWorkspace(id, target)
		if err != nil {
			http.Error(w, "작업 경로를 해제할 수 없습니다.", 409)
			return
		}
		s.projects[id] = updated
	}
	s.forgetWorkspaceSessions(id, target, workspaces)
	s.emit("", "projects", s.projectList())
	w.WriteHeader(204)
}

func (s *State) forgetWorkspaceSessions(id, target string, workspaces []Workspace) {
	s.forgetImports(workspaces...)
	for _, ws := range workspaces {
		for provider := range s.providers {
			delete(s.scopeLocks, provider+"~"+ws.ID)
		}
	}
	for key, row := range s.sessions {
		if row.Project == id && (target == "" || row.Workspace == target) {
			s.removeSession(key)
		}
	}
}
