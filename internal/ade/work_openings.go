package ade

import (
	"context"
	"log"
	"time"
)

// A Native session is external to SQLite. Remember each newly opened
// session before trying to link it. A successful queue insert and removal
// of the marker commit together. This never covers an existing session.
func (t *taskService) markOpening(ctx context.Context, row Session, req workRequest) error {
	if row.Key == "" {
		return errSessionStoreChanged
	}
	_, err := t.db.ExecContext(ctx, "INSERT INTO work_openings(session,generation,owner,request) VALUES(?,?,?,?)",
		row.storedKey(), t.s.generation, openingOwner(row), req.id)
	return err
}

func openingOwner(row Session) string {
	return handoffDigest([]string{row.Project, row.Workspace, row.storedKey(), row.Title})
}

func (s *State) discardOpening(ctx context.Context, row Session) {
	if row.Key != "" {
		s.discardEmpty(ctx, row.StorageScope, row.Key, openingOwner(row))
	}
}

// A draft, pin, link or schedule in an otherwise empty session is work too.
func (s *State) unusedOpening(ctx context.Context, row Session) bool {
	var used bool
	err := s.registry.db.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM shared_values WHERE session=?1 UNION ALL
		SELECT 1 FROM task_links WHERE kind='session' AND target=?1 UNION ALL
		SELECT 1 FROM prompt_schedules WHERE session=?1 UNION ALL
		SELECT 1 FROM claude_drafts WHERE session=?1)`, row.storedKey()).Scan(&used)
	if err == nil && used {
		s.claimedOpening(ctx, row)
	}
	return err == nil && !used
}

// Once a session has been used, never reconsider it for automatic cleanup,
// even if the user later removes the draft or the link that claimed it.
func (s *State) claimedOpening(ctx context.Context, row Session) {
	if _, err := s.registry.db.ExecContext(ctx, "DELETE FROM work_openings WHERE session=?", row.storedKey()); err != nil && ctx.Err() == nil {
		log.Print("could not retire a work opening")
	}
}

// recoverOpenings considers only a previous Daemon's uncommitted openings.
// It leaves them alone while a Provider or its scoped list is unavailable.
// It stops polling as soon as there are none.
func (t *taskService) recoverOpenings(ctx context.Context) bool {
	rows, err := t.db.QueryContext(ctx, "SELECT session,owner FROM work_openings WHERE generation<>?", t.s.generation)
	if err != nil {
		return true
	}
	var found bool
	var candidates []Session
	var claimed []Session
	for rows.Next() {
		var session, owner string
		if err = rows.Scan(&session, &owner); err != nil {
			break
		}
		found = true
		t.s.mu.Lock()
		key, active := t.s.activeKey(session)
		row, listed := t.s.sessions[key]
		t.s.mu.Unlock()
		if active && listed && row.storedKey() == session {
			if row.Archived || openingOwner(row) != owner {
				claimed = append(claimed, row)
			} else {
				candidates = append(candidates, row)
			}
		}
	}
	rows.Close()
	if err != nil || rows.Err() != nil {
		return true
	}
	if len(candidates)+len(claimed) > 0 {
		release, err := t.admission.enter(ctx)
		if err != nil {
			return true
		}
		defer release()
		limited, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		for _, row := range claimed {
			t.s.claimedOpening(limited, row)
		}
		for _, row := range candidates {
			if limited.Err() != nil {
				break
			}
			if t.s.discardEmpty(limited, row.StorageScope, row.Key, openingOwner(row)) {
				log.Print("removed an unused empty session from an interrupted work request")
			}
		}
	}
	return found
}
