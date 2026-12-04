package ade

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
)

type archiveKey struct{ Project, Workspace, Session string }

func (s *State) loadArchives() error {
	db := s.registry.db
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS session_archives(project TEXT NOT NULL,workspace TEXT NOT NULL,session TEXT NOT NULL, PRIMARY KEY(project,workspace,session))"); err != nil {
		return err
	}
	rows, err := db.Query("SELECT project,workspace,session FROM session_archives")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k archiveKey
		if err := rows.Scan(&k.Project, &k.Workspace, &k.Session); err != nil {
			return err
		}
		s.archives[k] = true
	}
	return rows.Err()
}
func (s *State) archiveSession(ctx context.Context, row Session, archive bool) error {
	query := "DELETE FROM session_archives WHERE project=? AND workspace=? AND session=?"
	if archive {
		query = "INSERT OR IGNORE INTO session_archives(project,workspace,session) VALUES(?,?,?)"
	}
	if _, err := s.registry.db.ExecContext(ctx, query, row.Project, row.Workspace, row.Key); err != nil {
		return err
	}
	k := archiveKey{row.Project, row.Workspace, row.Key}
	s.mu.Lock()
	defer s.mu.Unlock()
	if archive {
		s.archives[k] = true
	} else {
		delete(s.archives, k)
	}
	if current, ok := s.sessions[row.Key]; ok && current.Project == row.Project && current.Workspace == row.Workspace && current.Archived != archive {
		current.Archived = archive
		s.sessions[row.Key] = current
		s.emit("", "session", current)
	}
	return nil
}
func (s *State) sessionIdleForChange(ctx context.Context, row Session, p *Provider, deleting bool) error {
	s.mu.Lock()
	current, ok := s.sessions[row.Key]
	busy := !ok || current.Project != row.Project || current.Workspace != row.Workspace || s.submitting[row.Key] || executing(current.Status)
	s.mu.Unlock()
	active, err := p.activity(ctx)
	if err != nil || busy || executing(active[row.Native]) {
		return errors.New("실행 상태를 확인하고 작업이 끝난 뒤 다시 시도하세요.")
	}
	pending, known := p.pending(ctx)
	if !known || pending[row.Native].Questions+pending[row.Native].Permissions > 0 {
		return errors.New("세션 요청 상태를 확인하세요.")
	}
	s.surfaces.mu.Lock()
	for _, form := range s.surfaces.pending {
		if form.owner.Session == row.Key {
			busy = true
			break
		}
	}
	s.surfaces.mu.Unlock()
	if busy {
		return errors.New("입력 양식이 응답을 기다리고 있습니다.")
	}
	var waiting int
	bind, err := promptBinding(p, row.Native)
	if err != nil {
		return err
	}
	if err := s.registry.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM prompt_queue WHERE session=?) OR EXISTS(SELECT 1 FROM prompt_receipts WHERE binding=? AND status='uncertain')", row.Key, bind).Scan(&waiting); err != nil || waiting != 0 {
		return errors.New("프롬프트 대기열이나 미확인 전송을 먼저 확인하세요.")
	}
	workflows, err := s.workflows.list(ctx, true)
	if err != nil {
		return err
	}
	for _, wf := range workflows {
		if wf.Record.Source.Session == row.Key || slices.ContainsFunc(wf.Record.Tasks, func(t workflowTask) bool { return t.Session == row.Key }) {
			return errors.New("이 세션의 협업이 진행 중입니다.")
		}
	}
	if deleting {
		if slices.ContainsFunc(s.terminals.active(row.Workspace), func(t terminalView) bool { return t.Session == row.Key }) {
			return errors.New("세션에 연결된 터미널을 먼저 종료하세요.")
		}
		if !p.v2() {
			raw, err := p.call(ctx, "GET", p.sessionPath(row.Native)+"/children", nil)
			children, ok := raw.([]any)
			if err != nil || !ok || len(children) != 0 {
				return errors.New("하위 세션이 있거나 상태를 확인할 수 없어 삭제를 보류했습니다.")
			}
		}
	}
	return nil
}
func (s *State) managementRoutes(mux *http.ServeMux, lookup func(http.ResponseWriter, *http.Request) (Session, *Provider)) {
	mux.HandleFunc("POST /api/sessions/{key}/manage", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Project, Workspace, Epoch, Generation, Action, Title string }
		if !input(w, r, &in) {
			return
		}
		lock := s.projectLock(in.Project)
		if lock == nil {
			http.NotFound(w, r)
			return
		}
		lock.Lock()
		defer lock.Unlock()
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		if !p.manageSessions {
			http.Error(w, "확인된 Native 버전에서만 세션을 관리할 수 있습니다.", 409)
			return
		}
		if row.Workspace != in.Workspace || row.Project != in.Project || p.epoch != in.Epoch || s.generation != in.Generation {
			http.Error(w, "세션 소유 범위가 변경되었습니다.", 409)
			return
		}
		if !slices.Contains([]string{"rename", "fork", "archive", "restore", "delete"}, in.Action) {
			http.Error(w, "세션 작업을 확인하세요.", 400)
			return
		}
		provider, release := s.admit(w, p.ID)
		if provider == nil {
			return
		}
		defer release()
		if provider.epoch != p.epoch {
			http.Error(w, "Provider를 다시 확인하세요.", 409)
			return
		}
		ctx := r.Context()
		path := p.sessionPath(row.Native)
		read := func() (obj, error) {
			raw, err := p.call(ctx, "GET", path, nil)
			if err != nil {
				return nil, err
			}
			m := object(p.unwrap(raw))
			if str(m["id"]) != row.Native || p.sessionDirectory(m) != p.workspace {
				return nil, errors.New("Native 세션 소유 범위가 변경되었습니다.")
			}
			return m, nil
		}
		m, err := read()
		if err != nil {
			nativeError(w, err)
			return
		}
		if in.Action != "restore" {
			if err := s.sessionIdleForChange(ctx, row, p, in.Action == "delete"); err != nil {
				http.Error(w, err.Error(), 409)
				return
			}
		}
		switch in.Action {
		case "archive", "restore":
			if err = s.archiveSession(ctx, row, in.Action == "archive"); err != nil {
				http.Error(w, "보관 상태를 저장하지 못했습니다.", 500)
				return
			}
		case "rename":
			title := strings.TrimSpace(in.Title)
			if !surfaceLabel(title) {
				http.Error(w, "세션 이름을 확인하세요.", 400)
				return
			}
			if _, err = p.call(ctx, "PATCH", path, obj{"title": title}); err == nil {
				m, err = read()
			}
			if err != nil {
				nativeError(w, err)
				return
			}
			s.save(p, m, "", nil)
		case "fork":
			raw, err := p.call(ctx, "POST", path+"/fork", obj{})
			if err != nil {
				if p.v2() && nativeStatus(err) == 400 {
					http.Error(w, "대화 이력이 있는 세션을 선택하세요.", 400)
				} else {
					nativeError(w, err)
				}
				return
			}
			fork := object(p.unwrap(raw))
			id := str(fork["id"])
			if !nativeID(id) || id == row.Native || p.sessionDirectory(fork) != p.workspace {
				http.Error(w, "분기된 Native 세션의 소유 범위를 확인할 수 없습니다.", 502)
				return
			}
			if err := s.allowCreatedSession(row.Workspace, p.ID, id); err != nil {
				http.Error(w, "분기 결과를 Native 세션 가져오기에서 확인하세요.", 500)
				return
			}
			s.save(p, fork, "", nil)
			writeJSON(w, obj{"key": p.ID + "~" + id})
			return
		case "delete":
			if in.Title == "" || in.Title != str(m["title"]) {
				http.Error(w, "현재 세션 이름을 정확히 입력하세요.", 409)
				return
			}
			if _, err = p.call(ctx, "DELETE", path, nil); err != nil {
				nativeError(w, err)
				return
			}
			s.mu.Lock()
			if _, ok := s.sessions[row.Key]; ok {
				s.removeSession(row.Key)
			}
			s.mu.Unlock()
			if err = s.archiveSession(ctx, row, false); err != nil {
				http.Error(w, "삭제 결과를 새로고침해 확인하세요.", 500)
				return
			}
		}
		w.WriteHeader(204)
	})
}
