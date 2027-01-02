package ade

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"time"
)

// A revision of the repository setting, not a change of membership. The
// general project edit cannot perform this operation as a side effect.
type trustWithdrawal struct {
	project string
	claude  bool
}

func (t *configTrust) pauseConfig(w trustWithdrawal) func() {
	t.mu.Lock()
	if t.withdrawing == nil {
		t.withdrawing = map[trustWithdrawal]bool{}
	}
	t.withdrawing[w] = true
	t.mu.Unlock()
	return func() {
		t.mu.Lock()
		delete(t.withdrawing, w)
		t.mu.Unlock()
	}
}

func (p Project) includesConfig(dir string) bool {
	if !filepath.IsAbs(dir) {
		return false
	}
	path := filepath.Clean(dir)
	for _, ws := range p.Workspaces {
		base := filepath.Clean(ws.Directory)
		if path == base || below(path, base) {
			return true
		}
	}
	return false
}

func (r *projectRegistry) withdrawTrust(ctx context.Context, w trustWithdrawal) (Project, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Project{}, err
	}
	defer tx.Rollback()
	if w.claude {
		_, err = tx.ExecContext(ctx, "DELETE FROM config_trust_claude WHERE project=?", w.project)
	} else {
		if _, err = tx.ExecContext(ctx, "UPDATE projects SET config_trusted=0 WHERE id=?", w.project); err == nil {
			_, err = tx.ExecContext(ctx, "DELETE FROM config_trust_carried WHERE project=?", w.project)
		}
	}
	if err != nil {
		return Project{}, err
	}
	return commitProject(tx, w.project)
}

// Only inspect locations the Provider already has. Checking whether a
// project may be forgotten must not load its repository settings.
func loadedConfigLocations(ctx context.Context, p *Provider, project Project) (map[string]bool, error) {
	data, err := p.call(ctx, http.MethodGet, "/api/debug/location", nil)
	if err != nil {
		return nil, err
	}
	list, ok := data.([]any)
	if !ok {
		return nil, errors.New("저장소 설정 사용 상태를 확인할 수 없습니다.")
	}
	dirs := map[string]bool{}
	for _, v := range list {
		dir := str(object(v)["directory"])
		if !filepath.IsAbs(dir) {
			return nil, errors.New("사용 중인 경로를 확인할 수 없습니다.")
		}
		if project.includesConfig(dir) {
			dirs[dir] = true
		}
	}
	return dirs, nil
}

func (s *State) withdrawConfigTrust(w http.ResponseWriter, r *http.Request) {
	id, kind := r.PathValue("project"), r.PathValue("kind")
	lock := s.projectLock(id)
	if lock == nil || kind != "repository" && kind != "claude" {
		http.NotFound(w, r)
		return
	}
	lock.Lock()
	defer lock.Unlock()
	s.mu.Lock()
	project, exists := s.projects[id]
	s.mu.Unlock()
	if !exists || s.trust == nil {
		http.NotFound(w, r)
		return
	}
	choice := trustWithdrawal{id, kind == "claude"}
	if choice.claude && !project.ConfigTrustClaude || !choice.claude && !project.ConfigTrusted {
		writeJSON(w, project)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	refuse := func(reason string) {
		http.Error(w, reason+" 신뢰는 변경되지 않았습니다.", http.StatusConflict)
	}

	var release []func()
	defer func() {
		for _, unlock := range slices.Backward(release) {
			unlock()
		}
	}()
	readers, projects, err := s.holdTrustReaders(choice, &release)
	if err != nil {
		refuse(err.Error())
		return
	}
	affected, paths, err := s.idleConfigWorkspaces(ctx, project, projects)
	if err != nil {
		refuse(err.Error())
		return
	}
	loaded, err := s.checkedConfigLocations(ctx, project, readers, affected, paths)
	if err != nil {
		refuse(err.Error())
		return
	}
	resume := s.trust.pauseConfig(choice)
	defer resume()
	for _, p := range readers {
		if err := s.dropCheckedLocations(ctx, p, project, loaded[p.ID]); err != nil {
			refuse(p.ID + "에서 저장소 설정 해제를 확인하지 못했습니다. 실행 중인 세션을 확인하거나 Provider를 중지한 뒤 다시 시도하세요.")
			return
		}
	}
	if _, err := s.registry.withdrawTrust(ctx, choice); err != nil {
		refuse("신뢰 설정을 저장하지 못했습니다.")
		return
	}
	s.mu.Lock()
	// Clear only the answer on the latest registration. A concurrent
	// worktree registration must not disappear with a stale snapshot.
	current := s.projects[id]
	if choice.claude {
		current.ConfigTrustClaude = false
	} else {
		current.ConfigTrusted = false
		current.ConfigTrustCarried = false
	}
	s.projects[id] = current
	for _, p := range readers {
		if p.scopeHook != nil {
			for workspace := range paths {
				p.scopeHook.active.Delete(workspace)
			}
		}
	}
	s.projectsChanged()
	s.emit("", "projects", s.projectList())
	s.mu.Unlock()
	writeJSON(w, current)
}

func (w trustWithdrawal) reads(c Config) bool {
	return (c.Protocol == protocolClaude) == w.claude && useProjectConfig(c)
}

func (s *State) holdTrustReaders(choice trustWithdrawal, release *[]func()) ([]*Provider, []Project, error) {
	// Hold admission while inspecting sessions and evicting their locations.
	// Never stop a Provider or cancel work as part of this user action.
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, p := range s.providers {
		if s.controls[id] == nil && choice.reads(p.Config) {
			return nil, nil, errors.New(id + "의 실행 상태를 확인할 수 없습니다.")
		}
	}
	var readers []*Provider
	for pid, c := range s.controls {
		p := s.providers[pid]
		// The process may still be using a previous setting until restarted.
		if !choice.reads(c.config) && (p == nil || !choice.reads(p.Config)) {
			continue
		}
		if !c.admission.TryLock() {
			return nil, nil, errors.New(pid + "에서 진행 중인 요청이 끝난 뒤 다시 시도하세요.")
		}
		*release = append(*release, c.admission.Unlock)
		if c.lifecycle == "stopped" && !c.autoRestart {
			continue
		}
		if p == nil || c.lifecycle != "running" || c.autoRestart || !s.health[pid].API || !s.health[pid].Stream {
			return nil, nil, errors.New(pid + " 실행 상태를 확인할 수 없습니다.")
		}
		if !choice.reads(p.Config) {
			continue
		}
		if p.keepsFolders() || (p.Protocol != protocolOpenCodeV2 && p.Protocol != protocolClaude) {
			return nil, nil, errors.New(pid + "의 설정 해제를 확인하려면 실행이 끝난 뒤 해당 Provider를 중지하세요.")
		}
		readers = append(readers, p)
	}
	return readers, s.projectList(), nil
}

func (s *State) idleConfigWorkspaces(ctx context.Context, project Project, projects []Project) ([]Project, map[string]bool, error) {
	var affected []Project
	paths := map[string]bool{}
	for _, pr := range projects {
		pr.Workspaces = slices.DeleteFunc(pr.Workspaces, func(ws Workspace) bool { return !project.includesConfig(ws.Directory) })
		if len(pr.Workspaces) == 0 {
			continue
		}
		affected = append(affected, pr)
		for _, ws := range pr.Workspaces {
			paths[ws.ID] = true
			if s.surfaces.hasPending(pr.ID, ws.ID) {
				return nil, nil, errors.New(pr.Name + "에서 화면 입력을 기다리고 있습니다.")
			}
			if waiting, err := s.queueBlockers(ctx, pr.ID, ws.ID); err != nil || len(waiting) > 0 {
				return nil, nil, errors.New(pr.Name + "의 메시지 대기열을 확인하세요.")
			}
			if running, err := s.commands.active(ctx, pr.ID, ws.ID); err != nil || len(running) > 0 {
				return nil, nil, errors.New(pr.Name + "의 명령 실행 상태를 확인하세요.")
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, item := range s.transfers.pending("") {
		if paths[s.sessions[item.Session].Workspace] || slices.ContainsFunc(item.Items, func(p transferPart) bool { return paths[p.SourceWorkspace] }) {
			return nil, nil, errors.New("프로젝트 간 자료 전달 승인을 먼저 처리하세요.")
		}
	}
	for key, row := range s.sessions {
		if !paths[row.Workspace] {
			continue
		}
		if s.submitting[key] || s.dispatchOpen(key) || executing(row.Status) || row.Attention.Permissions+row.Attention.Questions > 0 {
			return nil, nil, errors.New(row.Title + " 세션의 실행이 끝나고 요청에 답한 뒤 다시 시도하세요.")
		}
		if rec := s.executions[key]; rec != nil {
			for _, e := range rec.tracker.rows {
				if e.Kind == "job" && executionActive(e.Status) {
					return nil, nil, errors.New(row.Title + " 세션의 백그라운드 작업이 실행 중입니다.")
				}
			}
		}
	}

	return affected, paths, nil
}

func (s *State) checkedConfigLocations(ctx context.Context, project Project, readers []*Provider, affected []Project, paths map[string]bool) (map[string]map[string]bool, error) {
	loaded := map[string]map[string]bool{}
	for _, p := range readers {
		dirs, err := loadedConfigLocations(ctx, p, project)
		if err != nil {
			return nil, errors.New(p.ID + "의 설정 상태를 확인할 수 없습니다. 해당 Provider를 중지한 뒤 다시 시도하세요.")
		}
		loaded[p.ID] = dirs
		if len(dirs) == 0 {
			continue
		}
		checked := []Project{}
		for _, pr := range affected {
			pr.Workspaces = slices.DeleteFunc(slices.Clone(pr.Workspaces), func(ws Workspace) bool { return !dirs[ws.Directory] })
			if len(pr.Workspaces) > 0 {
				checked = append(checked, pr)
			}
		}
		if len(checked) == 0 {
			return nil, errors.New(p.ID + "의 사용 중인 경로를 확인할 수 없습니다. 해당 Provider를 중지하세요.")
		}
		for _, item := range s.impactIn(ctx, p, checked) {
			s.mu.Lock()
			row, ok := s.sessions[item.Key]
			s.mu.Unlock()
			if ok && !paths[row.Workspace] {
				continue
			}
			return nil, fmt.Errorf("%s · %s · %s", p.ID, item.Title, item.Reason)
		}
	}

	return loaded, nil
}

func (s *State) dropCheckedLocations(ctx context.Context, p *Provider, project Project, checked map[string]bool) error {
	if err := s.trust.landed(ctx, p.ID, project.includesConfig); err != nil {
		return err
	}
	loaded, err := loadedConfigLocations(ctx, p, project)
	if err != nil || len(loaded) == 0 {
		return err
	}
	own, err := p.call(ctx, http.MethodGet, "/api/location", nil)
	if err != nil {
		return err
	}
	start := str(object(own)["directory"])
	if !filepath.IsAbs(start) || project.includesConfig(start) {
		return errConfigUntrusted
	}
	for dir := range loaded {
		if !checked[dir] {
			return errConfigUntrusted
		}
		query := url.Values{"location[directory]": {dir}}.Encode()
		if _, err := p.trusting().call(ctx, http.MethodDelete, "/api/debug/location?"+query, nil); err != nil {
			return err
		}
	}
	remaining, err := loadedConfigLocations(ctx, p, project)
	if err != nil || len(remaining) != 0 {
		return errConfigUntrusted
	}
	return nil
}

// Counts the same rows as the respective DELETE transactions. This route
// never returns grant contents or changes consent.
func (s *State) boundaryRemovalImpact(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	project, workspace, provider := q.Get("project"), q.Get("workspace"), q.Get("provider")
	var count int
	var err error
	switch {
	case provider != "" && project == "" && workspace == "":
		err = s.registry.db.QueryRowContext(r.Context(), "SELECT count(*) FROM project_boundary_grants WHERE provider=?", provider).Scan(&count)
	case provider == "" && project != "":
		count, err = s.grantsAbout(r.Context(), project, workspace)
	default:
		http.Error(w, "등록 해제 대상을 확인하세요.", 400)
		return
	}
	if err != nil {
		http.Error(w, "접근 권한 수를 확인하지 못했습니다.", 500)
		return
	}
	writeJSON(w, obj{"grants": count})
}

// grantsAbout counts the consents that end with a Project, or with one
// Workspace of it.
func (s *State) grantsAbout(ctx context.Context, project, workspace string) (count int, err error) {
	if workspace != "" {
		err = s.registry.db.QueryRowContext(ctx, "SELECT count(*) FROM project_boundary_grants WHERE target=? AND workspace=?", project, workspace).Scan(&count)
		return count, err
	}
	if err = s.registry.db.QueryRowContext(ctx, "SELECT count(*) FROM project_boundary_grants WHERE project=? OR target=?", project, project).Scan(&count); err != nil {
		return 0, err
	}
	access, err := s.accessCount(ctx, project)
	return count + access, err
}
