package ade

import (
	"context"
	"fmt"
	"net/http"
	"slices"
)

// collectUpdateBlockers inspects active work across Providers, queues, commands,
// surfaces and terminals. When allowDetachedTerminals is true, running detached
// pty-host terminals do not block Daemon replacement (they re-adopt on startup).
func (s *State) collectUpdateBlockers(ctx context.Context, allowDetachedTerminals bool) (blockers []string, activeSessions []string, detachedTerminals int) {
	blockers = []string{}
	activeSessions = []string{}
	seenSessions := map[string]bool{}
	addActiveSession := func(label string) {
		if label != "" && !seenSessions[label] {
			seenSessions[label] = true
			activeSessions = append(activeSessions, label)
		}
	}

	if s.registry != nil {
		// Each queued session is named, so one stopped row somewhere does
		// not block every update without saying where it is.
		queued, err := s.queueBlockers(ctx, "", "")
		if err != nil {
			blockers = append(blockers, "프롬프트 대기열 확인 필요")
		}
		for _, name := range queued {
			blockers = append(blockers, "프롬프트 대기열 · "+name)
			addActiveSession(name)
		}
	}
	for _, p := range s.providerList() {
		control := s.control(p.ID)
		s.mu.Lock()
		restarting := control != nil && control.autoRestart
		s.mu.Unlock()
		// Between automatic attempts, and during one, the Provider is
		// neither settled nor stopped by the user.
		if restarting {
			blockers = append(blockers, p.Name+" 자동 재시작 중")
			continue
		}
		if control == nil || !control.admission.TryRLock() {
			blockers = append(blockers, p.Name+" 상태 변경 중")
			continue
		}
		s.mu.Lock()
		lifecycle := control.lifecycle
		cur := s.providers[p.ID]
		running := lifecycle == "running" && cur != nil && cur.epoch == p.epoch && s.health[p.ID].API && s.health[p.ID].Stream
		s.mu.Unlock()
		if running {
			impacts := s.impact(ctx, p)
			for _, impact := range impacts {
				blockers = append(blockers, p.Name+" · "+impact.Title+" · "+impact.Reason)
				addActiveSession(p.Name + " · " + impact.Title)
			}
		} else if lifecycle != "stopped" {
			blockers = append(blockers, p.Name+" 실행 상태 확인 필요")
		}
		control.admission.RUnlock()
	}
	s.mu.Lock()
	for _, item := range s.transfers.pending("") {
		title := s.sessions[item.Session].Title
		blockers = append(blockers, "내용 전달 승인 대기 · "+title)
		addActiveSession(title)
	}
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
				addActiveSession(row.Title)
				break
			}
		}
	}
	s.mu.Unlock()
	blockingTerms := 0
	for _, view := range s.terminals.active() {
		if view.Detached && view.Status == "running" {
			detachedTerminals++
			if allowDetachedTerminals {
				continue
			}
		}
		blockingTerms++
	}
	if blockingTerms > 0 {
		blockers = append(blockers, fmt.Sprintf("열린 터미널 %d개", blockingTerms))
	}
	if s.surfaces.hasPending("", "") {
		blockers = append(blockers, "화면 입력 대기 중")
	}
	runs, err := s.commands.active(ctx, "", "")
	if err != nil {
		blockers = append(blockers, "실행 중인 명령 확인 필요")
	}
	for _, run := range runs {
		blockers = append(blockers, "명령 실행 중 · "+run.Name)
	}
	slices.Sort(blockers)
	slices.Sort(activeSessions)
	return blockers, activeSessions, detachedTerminals
}

// Updates first check both the Native activity feeds and daemon-owned work.
// The result describes this instant; deployment checks again after closing ingress.
func (s *State) updateReadiness(w http.ResponseWriter, r *http.Request) {
	allowDetached := r.URL.Query().Get("allowDetachedTerminals") == "1"
	blockers, activeSessions, detachedTerminals := s.collectUpdateBlockers(r.Context(), allowDetached)
	draining := s.admission != nil && s.admission.isDraining()
	writeJSON(w, obj{
		"ready":             len(blockers) == 0,
		"blockers":          blockers,
		"activeSessions":    activeSessions,
		"detachedTerminals": detachedTerminals,
		"draining":          draining,
	})
}
