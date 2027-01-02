package ade

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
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

// runningShell is a Native shell command still running in a workspace.
type runningShell struct{ provider, id, session, command, cwd string }

// insideWorkspaces reports whether a directory is one of the workspaces or
// inside one.
func insideWorkspaces(dir string, workspaces []Workspace) bool {
	if dir == "" {
		return false
	}
	dir = filepath.Clean(dir)
	for _, w := range workspaces {
		root := filepath.Clean(w.Directory)
		if dir == root || strings.HasPrefix(dir, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func executing(status string) bool {
	return status == "running" || status == "busy" || status == "retry"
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
			http.Error(w, "마지막 작업 경로는 프로젝트 등록 해제를 사용하세요.", http.StatusConflict)
			return
		}
		workspaces = []Workspace{work}
	}
	for _, workspace := range workspaces {
		if s.managedTrees.busy(workspace.ID) {
			http.Error(w, "관리 Worktree를 회수한 뒤 등록을 해제하세요.", http.StatusConflict)
			return
		}
		if queued, err := s.queueBlockers(r.Context(), project.ID, workspace.ID); err != nil || len(queued) != 0 {
			http.Error(w, strings.TrimSpace("프롬프트 대기열을 확인한 뒤 등록을 해제하세요. "+strings.Join(queued, ", ")), http.StatusConflict)
			return
		}
		if s.surfaces.hasPending(project.ID, workspace.ID) {
			http.Error(w, "화면 입력 요청에 응답하거나 실행을 중단한 후 등록을 해제하세요.", http.StatusConflict)
			return
		}
		if active := s.terminals.active(workspace.ID); len(active) > 0 {
			http.Error(w, fmt.Sprintf("이 작업 경로의 터미널 %d개를 종료한 후 등록을 해제하세요.", len(active)), http.StatusConflict)
			return
		}
		if runs, err := s.commands.active(r.Context(), project.ID, workspace.ID); err != nil {
			http.Error(w, "실행 중인 명령을 확인한 뒤 등록을 해제하세요.", http.StatusConflict)
			return
		} else if len(runs) > 0 {
			http.Error(w, fmt.Sprintf("이 작업 경로에서 실행 중인 명령 %d개를 종료한 후 등록을 해제하세요.", len(runs)), http.StatusConflict)
			return
		}
	}
	// A schedule would be left pointing at a workspace that is no longer
	// registered; the user deletes it first, on or off.
	if n, err := scheduleCount(r.Context(), s.registry.db, project.ID, target); err != nil {
		http.Error(w, "예약을 확인한 뒤 등록을 해제하세요.", http.StatusConflict)
		return
	} else if n > 0 {
		http.Error(w, fmt.Sprintf("예약 %d개를 지운 뒤 등록을 해제하세요.", n), http.StatusConflict)
		return
	}
	var shells []runningShell
	for _, p := range s.providerList() {
		if c := s.control(p.ID); c != nil {
			if !c.admission.TryRLock() {
				http.Error(w, p.Name+" 상태 변경 후 다시 시도하세요.", http.StatusConflict)
				return
			}
			defer c.admission.RUnlock()
			s.mu.Lock()
			cur := s.providers[p.ID]
			ready := c.lifecycle == "running" && cur != nil && cur.epoch == p.epoch && s.health[p.ID].API
			s.mu.Unlock()
			if !ready {
				http.Error(w, p.Name+"의 실행 상태를 확인한 후 다시 시도하세요.", http.StatusConflict)
				return
			}
		}
		for _, work := range workspaces {
			scope := p.inWorkspace(project.ID, work)
			if err := scope.untrusted(); heldAbove(err) {
				// The Project had the answer, so the Provider may run
				// something there, and it cannot be asked now.
				http.Error(w, p.Name+"의 실행 상태를 확인할 수 없습니다. "+trustSentence(err), http.StatusConflict)
				return
			} else if err != nil {
				// Nothing of this Provider runs there (see configTrust).
				continue
			}
			if err := s.refreshScope(r.Context(), scope, true); err != nil {
				http.Error(w, p.Name+"의 실행 상태를 확인한 후 다시 시도하세요.", http.StatusConflict)
				return
			}
			// A tool moved to the background runs on after its session's run.
			if !p.supportsSessionControls() {
				continue
			}
			running, err := scope.runningShells(r.Context())
			if err != nil {
				http.Error(w, p.Name+"의 실행 상태를 확인한 후 다시 시도하세요.", http.StatusConflict)
				return
			}
			for _, info := range running {
				shells = append(shells, runningShell{p.ID, str(info["id"]), shellSession(info), str(info["command"]), str(info["cwd"])})
			}
		}
	}
	s.mu.Lock()
	var blockers []string
	for _, item := range s.transfers.pending("") {
		row := s.sessions[item.Session]
		if row.Project == id && (target == "" || row.Workspace == target) || slices.ContainsFunc(item.Items, func(part transferPart) bool {
			return part.Target == id && (target == "" || target == part.SourceWorkspace)
		}) {
			blockers = append(blockers, row.Title+" (내용 전달 승인 대기)")
		}
	}
	// A Native instance can list the shells of sibling worktrees or of other
	// folders: only the commands of these workspaces block.
	seenShells := map[string]bool{}
	for _, shell := range shells {
		if seenShells[shell.provider+"~"+shell.id] {
			continue
		}
		seenShells[shell.provider+"~"+shell.id] = true
		row, known := s.sessions[shell.provider+"~"+shell.session]
		switch {
		case shell.session != "" && known:
			if row.Project == id && (target == "" || row.Workspace == target) {
				blockers = append(blockers, row.Title+" (명령 실행 중)")
			}
		case insideWorkspaces(shell.cwd, workspaces):
			blockers = append(blockers, "명령 실행 중: "+clippedText(shell.command, 60))
		}
	}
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
	s.mu.Unlock()
	if len(blockers) > 0 {
		slices.Sort(blockers)
		http.Error(w, "실행이 끝나거나 요청에 답한 후 등록을 해제하세요. "+strings.Join(blockers, ", "), http.StatusConflict)
		return
	}
	// Run SQLite unlink/detach outside State.mu; projectLock(id).Lock() already serializes mutations for this project.
	var updated Project
	if target == "" {
		if err := s.registry.unlink(id, project.Workspaces...); err != nil {
			http.Error(w, "등록 정보를 저장하지 못했습니다.", 500)
			return
		}
	} else {
		var err error
		updated, err = s.registry.detachWorkspace(id, target)
		if err != nil {
			http.Error(w, "작업 경로를 해제할 수 없습니다.", http.StatusConflict)
			return
		}
	}
	s.mu.Lock()
	if target == "" {
		delete(s.projects, id)
		delete(s.projectLife, id)
	} else {
		s.projects[id] = updated
	}
	s.projectsChanged()
	for _, key := range s.transfers.forget("", id, target) {
		s.transferChangedLocked(key)
	}
	s.forgetWorkspaceSessions(id, target, workspaces)
	s.emit("", "projects", s.projectList())
	s.mu.Unlock()
	s.forgetLeft(r.Context())
	s.commands.forget(r.Context())
	w.WriteHeader(204)
}

func (s *State) forgetWorkspaceSessions(id, target string, workspaces []Workspace) {
	s.forgetImports(workspaces...)
	left := make([]string, 0, len(workspaces))
	for _, ws := range workspaces {
		for provider := range s.providers {
			delete(s.scopeLocks, provider+"~"+ws.ID)
		}
		left = append(left, ws.ID)
	}
	// Removal waited until no terminal of these workspaces was active, so
	// what is left of them has ended and goes with the workspaces.
	s.terminals.forgetWorkspace(left...)
	for key, row := range s.sessions {
		if row.Project == id && (target == "" || row.Workspace == target) {
			s.removeSession(key)
		}
	}
}
