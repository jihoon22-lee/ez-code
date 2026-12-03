package ade

import (
	"fmt"
	"net/http"
	"slices"
)

// Updates first check both the Native activity feeds and daemon-owned work.
// The result describes this instant; deployment checks again after closing ingress.
func (s *State) updateReadiness(w http.ResponseWriter, r *http.Request) {
	blockers := []string{}
	for _, p := range s.providerList() {
		control := s.controls[p.ID]
		if control == nil || !control.admission.TryRLock() {
			blockers = append(blockers, p.Name+" 상태 변경 중")
			continue
		}
		s.mu.Lock()
		lifecycle := control.lifecycle
		running := lifecycle == "running" && s.providers[p.ID].epoch == p.epoch && s.health[p.ID].API && s.health[p.ID].Stream
		s.mu.Unlock()
		if running {
			for _, impact := range s.impact(r.Context(), p) {
				blockers = append(blockers, p.Name+" · "+impact.Title+" · "+impact.Reason)
			}
		} else if lifecycle != "stopped" {
			blockers = append(blockers, p.Name+" 실행 상태 확인 필요")
		}
		control.admission.RUnlock()
	}
	s.mu.Lock()
	for key, record := range s.executions {
		row, ok := s.sessions[key]
		if !ok {
			continue
		}
		p := s.providers[row.Provider]
		if p == nil || s.controls[row.Provider] == nil || s.controls[row.Provider].lifecycle == "stopped" {
			continue
		}
		for _, e := range record.tracker.rows {
			if e.Kind == "job" && e.Epoch == p.epoch && executionActive(e.Status) {
				blockers = append(blockers, row.Title+" · 백그라운드 작업 실행 중")
				break
			}
		}
	}
	s.mu.Unlock()
	if n := len(s.terminals.active()); n > 0 {
		blockers = append(blockers, fmt.Sprintf("열린 터미널 %d개", n))
	}
	if s.surfaces.hasPending("", "") {
		blockers = append(blockers, "화면 입력 대기 중")
	}
	s.mu.Lock()
	projects := s.projectList()
	s.mu.Unlock()
	for _, project := range projects {
		if s.workflows.active(project.ID, "") {
			blockers = append(blockers, project.Name+" · 진행 중인 워크플로")
		}
	}
	slices.Sort(blockers)
	writeJSON(w, obj{"ready": len(blockers) == 0, "blockers": blockers})
}
