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

// A bad history must not keep a whole sweep busy while a different
// session advances a page every 150ms. A restart or a new turn immediately
// re-enables the read.
type indexVisit struct {
	epoch    string
	updated  int64
	verified bool
	failures int
	retryAt  time.Time
}

func (v *indexVisit) failed(now time.Time) {
	v.verified = false
	v.retryAt = now.Add(min(10*time.Minute, 2*time.Second<<min(v.failures, 10)))
	v.failures++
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
			if _, err = tx.Exec("DELETE FROM message_chunks_fts WHERE rowid IN (SELECT rowid FROM session_message_chunks WHERE session=?)", row.storedKey()); err != nil {
				return err
			}
		}
		if _, err = tx.Exec("DELETE FROM session_messages_index WHERE session=?", row.storedKey()); err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM session_message_chunks WHERE session=?", row.storedKey()); err != nil {
			return err
		}
	}
	if err = idx.writeMessages(tx, row, msgs, reset); err != nil {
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
	visits := map[string]indexVisit{}
	for ctx.Err() == nil {
		progress, err := s.searchIndex.loadProgress(ctx)
		advanced := false
		if err == nil {
			s.mu.Lock()
			for key := range visits {
				_, public := splitStoredKey(key)
				if s.sessions[public].storedKey() != key {
					delete(visits, key)
				}
			}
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
				if s.indexSessionPage(ctx, public, progress[key], visits) {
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

func (s *State) indexSessionPage(ctx context.Context, key string, prev indexProgress, visits map[string]indexVisit) bool {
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
	stored := row.storedKey()
	visit := visits[stored]
	if visit.epoch != scope.Epoch || visit.updated != row.Updated {
		visit = indexVisit{epoch: scope.Epoch, updated: row.Updated}
	}
	if time.Now().Before(visit.retryAt) {
		return false
	}
	owner := searchOwner(row, scope.Directory, provider.storageKey())
	if prev.Owner == owner && prev.Complete && prev.Updated == row.Updated && visit.verified {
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
	if !s.historyCurrent(scope, provider) {
		return false
	}
	if errors.Is(err, errHistoryCursor) {
		// A deleted anchor invalidates the saved continuation.
		err = s.searchIndex.savePage(ctx, row, indexProgress{Owner: owner}, true, nil)
		if err == nil {
			delete(visits, stored)
			return true
		}
	}
	if err != nil {
		visit.failed(time.Now())
		visits[stored] = visit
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
		visit.failed(time.Now())
		visits[stored] = visit
		return false
	}
	visits[stored] = indexVisit{epoch: scope.Epoch, updated: row.Updated, verified: true}
	return true
}
