package ade

import (
	"context"
	"errors"
	"slices"
	"time"
)

type indexProgress struct {
	Owner          string
	Updated        int64
	Cursor         historyCursor
	Newest, StopAt string
	Complete       bool
}

func searchOwner(row Session, directory, profile string) string {
	return handoffDigest([]string{row.Project, row.Workspace, row.Provider, row.Native, directory, profile})
}

func (idx *messageSearchIndex) loadProgress(ctx context.Context) (map[string]indexProgress, error) {
	rows, err := idx.db.QueryContext(ctx, "SELECT session,owner,updated,cursor,anchor,newest,stop_at,complete FROM message_index_progress")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	progress := map[string]indexProgress{}
	for rows.Next() {
		var key string
		var p indexProgress
		if err := rows.Scan(&key, &p.Owner, &p.Updated, &p.Cursor.Native, &p.Cursor.Anchor, &p.Newest, &p.StopAt, &p.Complete); err != nil {
			return nil, err
		}
		progress[key] = p
	}
	return progress, rows.Err()
}

func (idx *messageSearchIndex) savePage(ctx context.Context, row Session, p indexProgress, reset bool, msgs []historyMessage) error {
	tx, err := idx.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if reset {
		if idx.useFTS {
			if _, err = tx.Exec("DELETE FROM message_search_terms WHERE rowid IN (SELECT rowid FROM session_messages_index WHERE session=?)", row.storedKey()); err != nil {
				return err
			}
		}
		if _, err = tx.Exec("DELETE FROM session_messages_index WHERE session=?", row.storedKey()); err != nil {
			return err
		}
	}
	if err = idx.writeMessages(tx, row, msgs); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT OR REPLACE INTO message_index_progress(session,owner,updated,cursor,anchor,newest,stop_at,complete)
		VALUES(?,?,?,?,?,?,?,?)`, row.storedKey(), p.Owner, p.Updated, p.Cursor.Native, p.Cursor.Anchor, p.Newest, p.StopAt, p.Complete)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Index at most one page per eligible session per sweep. No model invocation
// or browser request is needed, and an offline provider cannot starve its peer.
func (s *State) backfillMessages(ctx context.Context) {
	verified := map[string]string{}
	for ctx.Err() == nil {
		progress, err := s.searchIndex.loadProgress(ctx)
		advanced := false
		if err == nil {
			s.mu.Lock()
			var keys []string
			for _, row := range s.sessions {
				if !row.Archived && !executing(row.Status) && s.health[row.Provider].API {
					keys = append(keys, row.storedKey())
				}
			}
			s.mu.Unlock()
			slices.Sort(keys)
			for _, key := range keys {
				if ctx.Err() != nil {
					return
				}
				_, public := splitStoredKey(key)
				if s.indexSessionPage(ctx, public, progress[key], verified) {
					advanced = true
				}
			}
		}
		delay := time.Second
		if advanced {
			delay = 150 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (s *State) indexSessionPage(ctx context.Context, key string, prev indexProgress, verified map[string]string) bool {
	scope, provider, _, _, online := s.historyReady(key)
	// Nothing is read for a session of a Project without the answer.
	if provider == nil || !online || provider.withholds(scope.Directory) {
		return false
	}
	s.mu.Lock()
	row := s.sessions[key]
	s.mu.Unlock()
	if row.Archived || row.Key != key || row.StorageScope != provider.storageScope || executing(row.Status) {
		return false
	}
	owner := searchOwner(row, scope.Directory, provider.storageKey())
	if prev.Owner == owner && prev.Complete && prev.Updated == row.Updated && verified[row.storedKey()] == scope.Epoch {
		return false
	}
	reset := prev.Owner != owner
	next := prev
	if reset {
		next = indexProgress{Owner: owner}
	}
	if next.Complete {
		next.Cursor = historyCursor{}
		next.StopAt = next.Newest
		next.Newest = ""
		next.Complete = false
	}
	if next.Cursor.Native == "" {
		next.Updated = row.Updated
	}
	p := provider.inWorkspace(row.Project, Workspace{ID: row.Workspace, Directory: scope.Directory})
	msgs, older, err := p.historyPage(ctx, row.Native, next.Cursor, maxHistoryLimit, false)
	if errors.Is(err, errHistoryCursor) {
		// A deleted anchor invalidates the saved continuation. Rebuild from
		// Native history, replacing the stale local rows atomically.
		if !s.historyCurrent(scope, provider) {
			return false
		}
		return s.searchIndex.savePage(ctx, row, indexProgress{Owner: owner}, true, nil) == nil
	}
	if err != nil || !s.historyCurrent(scope, provider) {
		return false
	}
	if next.Newest == "" && len(msgs) > 0 {
		next.Newest = msgs[len(msgs)-1].ID
	}
	next.Cursor = older
	next.Complete = older.Native == ""
	if next.StopAt != "" {
		for _, msg := range msgs {
			if msg.ID == next.StopAt {
				next.Complete = true
				break
			}
		}
	}
	if next.Complete {
		next.Cursor = historyCursor{}
		next.StopAt = ""
	}
	if err = s.searchIndex.savePage(ctx, row, next, reset, msgs); err != nil {
		return false
	}
	verified[row.storedKey()] = scope.Epoch
	return true
}
