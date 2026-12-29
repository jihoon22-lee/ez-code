package ade

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// A tab can name an older store while its event stream is disconnected.
// Compare against the owner actually used by the handler, not an earlier
// lookup in middleware. Unscoped clients predate session-storage-v1. An
// explicit "v1:" identifies the original store, not a missing condition.
func requestedSessionStore(r *http.Request) (*string, bool) {
	values := r.Header.Values("X-Ez-Session-Store")
	if len(values) == 0 {
		return nil, true
	}
	scope, versioned := strings.CutPrefix(values[0], "v1:")
	return &scope, len(values) == 1 && versioned
}

func acceptSessionStore(w http.ResponseWriter, r *http.Request, scope string) bool {
	requested, valid := requestedSessionStore(r)
	if valid && (requested == nil || *requested == scope) {
		return true
	}
	refuseStoreChange(w)
	return false
}

func refuseStoreChange(w http.ResponseWriter) {
	refuseWithCode(w, codeSessionStoreChanged, "세션 저장소가 변경되었습니다.", http.StatusConflict)
}

// A public session key identifies a session in the *currently registered*
// store. Its durable key must still identify that store after a switch. A
// slash is forbidden in provider IDs and Native IDs. Keep the original
// spelling for the first store so older registries, links and Git refs work.
func storedKey(scope, public string) string {
	if scope == "" || public == "" {
		return public
	}
	return scope + "/" + public
}

func splitStoredKey(stored string) (scope, public string) {
	if s, k, ok := strings.Cut(stored, "/"); ok {
		return s, k
	}
	return "", stored
}

func (row Session) storedKey() string        { return storedKey(row.StorageScope, row.Key) }
func (c Config) storedKey(key string) string { return storedKey(c.storageScope, key) }

func storageIdentity(c Config) string {
	return handoffDigest([]string{c.Protocol, resolveExistingPath(sessionStorage(c))})
}

// Preserve a verified, private copy before assigning old records. A fresh
// registry has no session records, and the origin rows make this one-shot.
func (s *State) backupLegacyStores(ctx context.Context) error {
	var needed bool
	err := s.registry.db.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT 1 FROM provider_origins)
        AND EXISTS (SELECT 1 FROM provider_summary UNION ALL SELECT 1 FROM shared_values
          UNION ALL SELECT 1 FROM usage_sessions UNION ALL SELECT 1 FROM prompt_queue
          UNION ALL SELECT 1 FROM session_checkpoints UNION ALL SELECT 1 FROM prompt_schedules
          UNION ALL SELECT 1 FROM boundary_grants UNION ALL SELECT 1 FROM execution_summary
          UNION ALL SELECT 1 FROM session_plans UNION ALL SELECT 1 FROM session_archives
          UNION ALL SELECT 1 FROM read_only_reviews UNION ALL SELECT 1 FROM import_sessions
          UNION ALL SELECT 1 FROM generated_surfaces UNION ALL SELECT 1 FROM scoped_surfaces
          UNION ALL SELECT 1 FROM message_index_progress UNION ALL SELECT 1 FROM a2a_task_state
          UNION ALL SELECT 1 FROM session_progress)`).Scan(&needed)
	if err != nil || !needed {
		return err
	}
	if _, err := s.backupStore(ctx); err != nil {
		return fmt.Errorf("세션 저장소를 구분하기 전 레지스트리 백업 실패: %w", err)
	}
	return nil
}

// Older derived records had only a Provider ID. The resume cache
// supplies the missing storage evidence. Never guess between multiple
// histories or adopt an orphan on re-registration.
func (s *State) bindStore(ctx context.Context, c *Config) error {
	if s.registry == nil || s.registry.db == nil || c.Protocol == "v1" {
		return nil
	}
	db := s.registry.db
	id := storageIdentity(*c)
	var origin string
	err := db.QueryRowContext(ctx, "SELECT identity FROM provider_origins WHERE provider=?", c.ID).Scan(&origin)
	if errors.Is(err, sql.ErrNoRows) {
		var profiles, matching int
		if err = db.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(profile=?),0) FROM (
      SELECT profile FROM provider_summary WHERE id=? UNION SELECT profile FROM execution_summary WHERE id=?
      UNION SELECT profile FROM attention_delivery WHERE provider=?)`, c.storageKey(), c.ID, c.ID, c.ID).Scan(&profiles, &matching); err != nil {
			return err
		}
		origin = id
		if profiles > 1 || profiles == 1 && matching == 0 {
			origin = "unassigned"
		}
		if profiles == 0 {
			any, err := hasLegacyRecords(ctx, db, c.ID)
			if err != nil {
				return err
			}
			if any {
				origin = "unassigned"
			}
		}
		if err = db.QueryRowContext(ctx, `INSERT INTO provider_origins(provider,identity) VALUES(?,?)
      ON CONFLICT(provider) DO UPDATE SET identity=provider_origins.identity RETURNING identity`, c.ID, origin).Scan(&origin); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	c.storageScope = ""
	if id != origin {
		c.storageScope = id
	}
	if origin == "unassigned" {
		var drafts, pins, queue, usage int
		err := db.QueryRowContext(ctx, `SELECT
            (SELECT count(*) FROM shared_values WHERE instr(session,?1)=1 AND kind='draft' AND (value<>'' OR has_references<>0)),
            (SELECT count(*) FROM shared_values WHERE instr(session,?1)=1 AND kind='pin' AND value<>''),
            (SELECT count(*) FROM prompt_queue WHERE instr(session,?1)=1),
            (SELECT count(*) FROM usage_sessions WHERE instr(session,?1)=1)`, c.ID+"~").Scan(&drafts, &pins, &queue, &usage)
		if err != nil {
			return err
		}
		s.note("warn", "storage.unassigned", diagEvent{Provider: c.ID, Message: fmt.Sprintf("저장소를 확인할 수 없는 초안 %d개, 고정 %d개, 대기 입력 %d개와 세션 %d개의 사용량을 레지스트리에 별도로 보존했습니다. 진단 화면에서 이전 백업을 확인하세요.", drafts, pins, queue, usage)})
	}
	return nil
}

func hasLegacyRecords(ctx context.Context, db *sql.DB, provider string) (bool, error) {
	// The table names are compile-time constants. Compare the whole provider
	// prefix, including the separator, even for IDs containing '_' or '%'.
	var probes []string
	for _, t := range []string{"shared_values", "usage_sessions", "session_checkpoints", "session_archives", "session_plans", "read_only_reviews", "prompt_queue", "prompt_schedules", "boundary_grants", "message_index_progress", "a2a_task_state", "session_progress", "checkpoint_failures", "checkpoint_restore_failures", "usage_ledger"} {
		probes = append(probes, fmt.Sprintf("SELECT 1 FROM %s WHERE instr(session,?1)=1", t))
	}
	for _, t := range []string{"generated_surfaces", "scoped_surfaces", "import_sessions", "prompt_schedules"} {
		probes = append(probes, "SELECT 1 FROM "+t+" WHERE provider=?2")
	}
	var exists bool
	err := db.QueryRowContext(ctx, "SELECT EXISTS("+strings.Join(probes, " UNION ALL ")+")", provider+"~", provider).Scan(&exists)
	return exists, err
}

// Used under State.mu. Persisted rows from other stores stay on disk.
func (s *State) activeKey(stored string) (string, bool) {
	scope, key := splitStoredKey(stored)
	id, _, ok := splitSessionKey(key)
	p := s.providers[id]
	if !ok {
		return key, false
	}
	if p == nil {
		row, known := s.sessions[key]
		return key, known && scope == row.StorageScope || !known && scope == ""
	}
	return key, p.storageScope == scope
}
