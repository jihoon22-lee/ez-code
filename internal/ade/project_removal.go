package ade

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Taking a Project, or one path of it, off the registry. Files, repositories
// and the agents' conversations stay. What works there has to be over first,
// and what waits or is open there goes with it: a person is shown all of it at
// once, and only what they were shown goes.

// projectRemoval is what stands between a registration and its end.
type projectRemoval struct {
	Blocks []removalBlock `json:"blocks"`
	Clears []removalClear `json:"clears"`
	// Grants counts the consents to use other Projects that end with it.
	Grants int `json:"grants"`
}

// removalBlock holds the removal back. Only a person can end it: it is their
// run to stop or their question to answer, or nobody can say what runs.
type removalBlock struct {
	Kind   string `json:"kind" ts:"'session' | 'command' | 'worktree' | 'trust' | 'provider' | 'unread'"`
	Title  string `json:"title"`
	Reason string `json:"reason"`
	// Where it can be ended.
	Session   string `json:"session,omitempty"`
	Provider  string `json:"provider,omitempty"`
	Workspace string `json:"workspace,omitempty"`
}

// removalClear goes with the registration: what waits to run is dropped, and
// what is open is closed.
type removalClear struct {
	ID        string `json:"id"`
	Kind      string `json:"kind" ts:"'schedule' | 'prompt' | 'terminal' | 'run'"`
	Title     string `json:"title,omitempty"`
	Workspace string `json:"workspace,omitempty"`
}

// removalKinds is the order the blocks are told in: what waits for the user
// first, and what nobody can answer last.
var removalKinds = []string{"session", "command", "worktree", "trust", "provider", "unread"}

// removalEndLimit is for the commands and terminals to end.
const removalEndLimit = 20 * time.Second

// leaving lists the Workspaces that go: target, or all of them.
func (p Project) leaving(target string) []Workspace {
	if target == "" {
		return p.Workspaces
	}
	if ws, found := p.workspace(target); found {
		return []Workspace{ws}
	}
	return nil
}

// sentence says all of it to a page that does not know the list.
func (r projectRemoval) sentence() string {
	var parts []string
	for _, block := range r.Blocks {
		parts = append(parts, cmp.Or(block.Title, "제목 없는 세션")+" ("+strings.TrimSuffix(block.Reason, ".")+")")
	}
	count := map[string]int{}
	for _, item := range r.Clears {
		count[item.Kind]++
	}
	for _, kind := range []struct{ id, name string }{{"schedule", "예약"}, {"prompt", "보내지 않은 메시지"}, {"terminal", "터미널"}, {"run", "실행 중인 명령"}} {
		if n := count[kind.id]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d개", kind.name, n))
		}
	}
	return "등록을 해제하려면 먼저 끝내거나 지우세요: " + strings.Join(parts, ", ")
}

func (s *State) removalRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/projects/{project}/removal", s.askRemoval)
	mux.HandleFunc("POST /api/projects/{project}/removal", s.confirmRemoval)
	// The pages of v0.14.2 and before: nothing may be left to do or to lose.
	mux.HandleFunc("DELETE /api/projects/{project}", s.unregister)
	mux.HandleFunc("DELETE /api/projects/{project}/workspaces/{workspace}", s.unregister)
}

// removalTarget finds the Project of a request and checks which part of it is
// to go.
func (s *State) removalTarget(w http.ResponseWriter, r *http.Request, target string) (Project, bool) {
	s.mu.Lock()
	project, ok := s.projects[r.PathValue("project")]
	s.mu.Unlock()
	if !ok || len(project.leaving(target)) == 0 && target != "" {
		http.NotFound(w, r)
		return project, false
	}
	if target != "" && len(project.Workspaces) == 1 {
		http.Error(w, "마지막 작업 경로는 프로젝트 등록 해제를 사용하세요.", http.StatusConflict)
		return project, false
	}
	return project, true
}

// askRemoval is a look at it: no lock is held, so nothing waits for a Provider
// that is slow to answer, and what it says can be over by the time it is read.
func (s *State) askRemoval(w http.ResponseWriter, r *http.Request) {
	target := r.URL.Query().Get("workspace")
	project, ok := s.removalTarget(w, r, target)
	if !ok {
		return
	}
	found, _ := s.removal(r.Context(), project, target, false)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, found)
}

func (s *State) confirmRemoval(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Workspace string   `json:"workspace"`
		Clear     []string `json:"clear"` // the IDs of what the user was shown
	}
	if !input(w, r, &in) {
		return
	}
	s.remove(w, r, in.Workspace, in.Clear, func(found projectRemoval) {
		w.Header().Set(errorCodeHeader, codeRemovalChanged)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		writeJSON(w, obj{"message": "그사이 달라진 것이 있어 등록을 해제하지 않았습니다. 다시 확인하세요.", "removal": found})
	})
}

func (s *State) unregister(w http.ResponseWriter, r *http.Request) {
	s.remove(w, r, r.PathValue("workspace"), nil, func(found projectRemoval) {
		http.Error(w, found.sentence(), http.StatusConflict)
	})
}

// remove ends a registration. It looks once more with the Project held, where
// nothing new can begin, and goes on only when nothing blocks and the user was
// shown everything that goes.
func (s *State) remove(w http.ResponseWriter, r *http.Request, target string, shown []string, refuse func(projectRemoval)) {
	id := r.PathValue("project")
	lock := s.projectLock(id)
	if lock == nil {
		http.NotFound(w, r)
		return
	}
	lock.Lock()
	defer lock.Unlock()
	project, ok := s.removalTarget(w, r, target)
	if !ok {
		return
	}
	found, release := s.removal(r.Context(), project, target, true)
	defer release()
	if len(found.Blocks) > 0 || slices.ContainsFunc(found.Clears, func(item removalClear) bool { return !slices.Contains(shown, item.ID) }) {
		refuse(found)
		return
	}
	workspaces := project.leaving(target)
	if err := s.endWork(r.Context(), workspaces); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	// Outside State.mu: the Project's lock keeps everything else away from it.
	var updated Project
	if target == "" {
		if err := s.registry.unlink(id, project.Workspaces...); err != nil {
			http.Error(w, "등록 정보를 저장하지 못했습니다.", http.StatusInternalServerError)
			return
		}
	} else {
		var err error
		if updated, err = s.registry.detachWorkspace(id, target, dropWaiting); err != nil {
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
	s.schedules.gone(found.ids("schedule"))
	s.notifyQueue()
	w.WriteHeader(http.StatusNoContent)
}

func (r projectRemoval) ids(kind string) (ids []string) {
	for _, item := range r.Clears {
		if item.Kind == kind {
			ids = append(ids, strings.TrimPrefix(item.ID, kind+":"))
		}
	}
	return ids
}

// endWork ends the commands and terminals of Workspaces that go. The user
// decided that, so a browser that stops waiting does not leave it half done.
func (s *State) endWork(ctx context.Context, workspaces []Workspace) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), removalEndLimit)
	defer cancel()
	for _, ws := range workspaces {
		// This also lets go of the reservations nothing came of.
		if s.managedTrees.busy(ws.ID) {
			return errors.New("Worktree의 상태를 확인하지 못해 등록을 해제하지 않았습니다. 다시 시도하세요.")
		}
	}
	for _, ws := range workspaces {
		if err := s.commands.quit(ctx, ws.ID); err != nil {
			return errors.New("실행 중인 명령을 멈추지 못해 등록을 해제하지 않았습니다. 다시 시도하세요.")
		}
	}
	for _, ws := range workspaces {
		if err := s.terminals.end(ctx, ws.ID); err != nil {
			why, _ := terminalSentence(err)
			return errors.New("터미널을 닫지 못해 등록을 해제하지 않았습니다. " + why)
		}
	}
	return nil
}

// dropWaiting deletes what was to run later in a Project, or in one Workspace
// of it, that leaves the registry.
func dropWaiting(tx *sql.Tx, project, workspace string) error {
	for _, table := range []string{"prompt_schedules", "prompt_queue"} {
		if _, err := tx.Exec("DELETE FROM "+table+" WHERE project=? AND (?='' OR workspace=?)", project, workspace, workspace); err != nil {
			return err
		}
	}
	return nil
}
