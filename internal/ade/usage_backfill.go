package ade

import (
	"context"
	"errors"
	"slices"
	"time"
)

// backfillUsage walks every reachable, idle session of a registered workspace
// one page per sweep with its own resumable cursor (independent of the search
// index), and re-reads the newest page of sessions that just finished a run.
// It reads one page at a time and never holds State.mu across I/O. A provider
// whose reads fail is skipped with a growing delay.
func (s *State) backfillUsage(ctx context.Context) {
	if s.usage == nil {
		return
	}
	retry := map[string]time.Time{}
	failures := map[string]int{}
	fail := func(provider string) {
		failures[provider]++
		retry[provider] = time.Now().Add(min(time.Minute, time.Second<<min(failures[provider], 6)))
	}
	for ctx.Err() == nil {
		advanced := false
		for key := range s.usage.takeDirty() {
			if ctx.Err() != nil {
				return
			}
			if ok, err := s.ingestUsageHead(ctx, key); err != nil {
				s.usage.markDirtyLater(key)
			} else if ok {
				advanced = true
			}
		}
		progress, err := s.usage.loadProgress(ctx)
		if err == nil {
			s.mu.Lock()
			var keys []string
			for key, row := range s.sessions {
				if !executing(row.Status) && s.health[row.Provider].API {
					keys = append(keys, key)
				}
			}
			s.mu.Unlock()
			slices.Sort(keys)
			now := time.Now()
			for _, key := range keys {
				if ctx.Err() != nil {
					return
				}
				provider, _, _ := splitSessionKey(key)
				if now.Before(retry[provider]) {
					continue
				}
				ok, err := s.ingestUsagePage(ctx, key, progress[key])
				switch {
				case err != nil:
					fail(provider)
				case ok:
					advanced = true
					delete(failures, provider)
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
		case <-s.usage.wake:
		case <-time.After(delay):
		}
	}
}

// markDirtyLater keeps a failed head re-read for the next sweep without
// waking the loop immediately.
func (l *usageLedger) markDirtyLater(key string) {
	l.mu.Lock()
	l.dirty[key] = true
	l.mu.Unlock()
}

func splitSessionKey(key string) (string, string, bool) {
	for i := range len(key) {
		if key[i] == '~' {
			return key[:i], key[i+1:], true
		}
	}
	return "", "", false
}

// usageTarget resolves a session to its scoped provider while it is idle,
// registered and reachable.
func (s *State) usageTarget(key string) (Session, historyContext, *Provider, bool) {
	scope, provider, _, _, online := s.historyReady(key)
	if provider == nil || !online {
		return Session{}, historyContext{}, nil, false
	}
	s.mu.Lock()
	row := s.sessions[key]
	s.mu.Unlock()
	if row.Key != key || executing(row.Status) {
		return Session{}, historyContext{}, nil, false
	}
	return row, scope, provider, true
}

// ingestUsageHead re-reads the newest page after a run finished; upserts make
// it safe to repeat.
func (s *State) ingestUsageHead(ctx context.Context, key string) (bool, error) {
	row, scope, provider, ok := s.usageTarget(key)
	if !ok {
		return false, nil
	}
	p := provider.inWorkspace(row.Project, Workspace{ID: row.Workspace, Directory: scope.Directory})
	_, items, _, err := p.historyPageItems(ctx, row.Native, historyCursor{}, maxHistoryLimit, false)
	if err != nil {
		return false, err
	}
	if !s.historyCurrent(scope, provider) {
		return false, nil
	}
	return true, s.usage.save(ctx, row, nil, nativeUsageRecords(items))
}

func (s *State) ingestUsagePage(ctx context.Context, key string, prev usageProgress) (bool, error) {
	row, scope, provider, ok := s.usageTarget(key)
	if !ok {
		return false, nil
	}
	owner := searchOwner(row, scope.Directory, provider.Profile)
	if prev.Owner == owner && prev.Complete && prev.Updated == row.Updated {
		return false, nil
	}
	next := prev
	if prev.Owner != owner {
		next = usageProgress{Owner: owner}
	}
	if next.Complete {
		// Something changed since the last complete walk: read newest pages
		// until the previous newest message is seen again.
		next.Cursor = historyCursor{}
		next.StopAt = next.Newest
		next.Newest = ""
		next.Complete = false
	}
	if next.Cursor.Native == "" {
		next.Updated = row.Updated
	}
	p := provider.inWorkspace(row.Project, Workspace{ID: row.Workspace, Directory: scope.Directory})
	_, items, older, err := p.historyPageItems(ctx, row.Native, next.Cursor, maxHistoryLimit, false)
	if errors.Is(err, errHistoryCursor) {
		if !s.historyCurrent(scope, provider) {
			return false, nil
		}
		// The saved continuation is gone; walk again from the newest page.
		// Rows already recorded stay and are upserted again.
		return true, s.usage.save(ctx, row, &usageProgress{Owner: owner}, nil)
	}
	if err != nil {
		return false, err
	}
	if !s.historyCurrent(scope, provider) {
		return false, nil
	}
	if next.Newest == "" && len(items) > 0 {
		next.Newest = str(items[len(items)-1]["id"])
	}
	next.Cursor = older
	next.Complete = older.Native == ""
	if next.StopAt != "" {
		for _, item := range items {
			if str(item["id"]) == next.StopAt {
				next.Complete = true
				break
			}
		}
	}
	if next.Complete {
		next.Cursor = historyCursor{}
		next.StopAt = ""
	}
	return true, s.usage.save(ctx, row, &next, nativeUsageRecords(items))
}

// recordUsagePage stores usage from a history page a browser read anyway. It
// runs in the background and drops the work when another write is in flight:
// the sweep reads the same rows later, so the response never waits on SQLite.
func (s *State) recordUsagePage(key string, items []obj) {
	if s.usage == nil || len(items) == 0 {
		return
	}
	records := nativeUsageRecords(items)
	if len(records) == 0 {
		return
	}
	select {
	case s.usage.reads <- struct{}{}:
	default:
		return
	}
	s.mu.Lock()
	row := s.sessions[key]
	s.mu.Unlock()
	if row.Key != key {
		<-s.usage.reads
		return
	}
	go func() {
		defer func() { <-s.usage.reads }()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.usage.save(ctx, row, nil, records)
	}()
}
