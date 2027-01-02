package ade

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
)

type archiveKey struct{ Project, Workspace, Session string }

func (s *State) loadArchives() error {
	rows, err := s.registry.db.Query("SELECT project,workspace,session FROM session_archives")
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
	if _, err := s.registry.db.ExecContext(ctx, query, row.Project, row.Workspace, row.storedKey()); err != nil {
		return err
	}
	k := archiveKey{row.Project, row.Workspace, row.storedKey()}
	s.mu.Lock()
	defer s.mu.Unlock()
	if archive {
		s.archives[k] = true
	} else {
		delete(s.archives, k)
	}
	if current, ok := s.sessions[row.Key]; ok && current.Project == row.Project && current.Workspace == row.Workspace && current.StorageScope == row.StorageScope && current.Archived != archive {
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
	following := s.dispatchOpen(row.Key)
	s.mu.Unlock()
	if following {
		return errors.New("전송 결과를 확인하는 중입니다. 잠시 후 다시 시도하세요.")
	}
	active, err := p.activity(ctx)
	if err != nil || busy || executing(active[row.Native]) {
		return errors.New("실행 상태를 확인하고, 실행이 끝난 뒤 다시 시도하세요.")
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
	// A request still being sent or followed was refused above. A receipt
	// that stayed uncertain after its follow-up ended, or was left by an
	// earlier Daemon, has nothing in flight and holds nothing back.
	if _, err := promptBinding(p, row.Native); err != nil {
		return err
	}
	var waiting int
	if err := s.registry.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM prompt_queue WHERE session=?)", row.storedKey()).Scan(&waiting); err != nil || waiting != 0 {
		return errors.New("프롬프트 대기열을 먼저 확인하세요.")
	}
	if deleting {
		if slices.ContainsFunc(s.terminals.active(row.Workspace), func(t terminalView) bool { return t.Session == row.Key }) {
			return errors.New("세션에 연결된 터미널을 먼저 종료하세요.")
		}
	}
	return nil
}
func (s *State) managementRoutes(mux *http.ServeMux, lookup func(http.ResponseWriter, *http.Request) (Session, *Provider)) {
	s.sessionTreeRoutes(mux)
	s.sessionAssetRoutes(mux, lookup)
	s.sessionSpeedRoutes(mux, lookup)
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
		if row.ReadOnlyReview && in.Action == "fork" {
			http.Error(w, "읽기 전용 리뷰를 일반 세션으로 분기할 수 없습니다.", http.StatusConflict)
			return
		}
		if !p.manageSessions {
			http.Error(w, "확인된 Native 버전에서만 세션을 관리할 수 있습니다.", http.StatusConflict)
			return
		}
		if row.Workspace != in.Workspace || row.Project != in.Project || p.epoch != in.Epoch || s.generation != in.Generation {
			http.Error(w, "세션 소유 범위가 변경되었습니다.", http.StatusConflict)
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
			http.Error(w, "Provider를 다시 확인하세요.", http.StatusConflict)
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
		// A name takes nothing from a run or from a request that waits, and
		// neither does a session that leaves the archive.
		if in.Action != "restore" && in.Action != "rename" {
			if err := s.sessionIdleForChange(ctx, row, p, in.Action == "delete"); err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
		}
		switch in.Action {
		case "archive", "restore":
			if p.Protocol == protocolCodex {
				// Codex has an archive of its own, which its other programs see.
				res, err := p.requestAgentAdapter(ctx, "POST", path+"/"+in.Action, nil)
				if err != nil {
					nativeError(w, err)
					return
				}
				res.Body.Close()
			}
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
			if !p.sessionAbilities().fork {
				http.Error(w, "이 CLI는 세션 분기를 지원하지 않습니다.", http.StatusConflict)
				return
			}
			raw, err := p.call(ctx, "POST", path+"/fork", obj{})
			if err != nil {
				if nativeStatus(err) == 400 {
					http.Error(w, "대화 이력이 있는 세션을 선택하세요.", 400)
				} else {
					nativeError(w, err)
				}
				return
			}
			fork := object(p.unwrap(raw))
			id := str(fork["id"])
			if !nativeID(id) || id == row.Native || p.sessionDirectory(fork) != p.workspace {
				http.Error(w, "분기된 Native 세션의 소유 범위를 확인할 수 없습니다.", http.StatusBadGateway)
				return
			}
			if err := s.allowCreatedSession(row.Workspace, p.ID, id); err != nil {
				http.Error(w, "분기 결과를 Native 세션 가져오기에서 확인하세요.", 500)
				return
			}
			s.save(p, fork, "", nil)
			// Native copies the source's rules into the fork, and its
			// metadata too (2.2.5, 2.4.3 and 2.5.1, as
			// scripts/project-scope-test.py records): the source's marker,
			// as the fork's own copy or as this hint, finds the block to
			// replace. A failure is recorded; the fork's first turn is
			// refused until its rules are verified.
			s.mu.Lock()
			forked, saved := s.sessions[p.ID+"~"+id]
			s.mu.Unlock()
			var hint *scopeMarker
			if marker, marked := scopeMarkerOf(m["metadata"]); marked {
				hint = &marker
			}
			if saved {
				_ = s.ensureProjectScope(ctx, p, forked, hint)
			}
			writeJSON(w, obj{"key": p.ID + "~" + id})
			return
		case "delete":
			if !p.sessionAbilities().remove {
				http.Error(w, "이 CLI는 세션 삭제를 지원하지 않습니다. 보관하거나 CLI에서 직접 삭제하세요.", http.StatusConflict)
				return
			}
			if in.Title == "" || in.Title != str(m["title"]) {
				http.Error(w, "현재 세션 이름을 정확히 입력하세요.", http.StatusConflict)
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
			// The Native session is gone. What was derived from it goes too,
			// even when the client has stopped waiting for this answer.
			binding, _ := promptBinding(p, row.Native)
			purge, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			err = s.purgeSession(purge, row, binding)
			cancel()
			if err != nil {
				log.Printf("could not remove the stored data of a deleted session: %v", err)
				http.Error(w, "삭제 결과를 새로고침해 확인하세요.", 500)
				return
			}
		}
		w.WriteHeader(204)
	})
}
