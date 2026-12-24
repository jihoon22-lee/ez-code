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
// It reads one page at a time and never holds State.mu across I/O. A session
// whose reads fail is retried with its own growing delay; the others go on.
// An offline provider's sessions are skipped through its health.
func (s *State) backfillUsage(ctx context.Context) {
	if s.usage == nil {
		return
	}
	idleDelay := time.Second
	for ctx.Err() == nil {
		advanced := false
		now := time.Now()
		for key := range s.usage.takeDirty() {
			if ctx.Err() != nil {
				return
			}
			if s.usage.retryLater(key, now) {
				s.usage.markDirtyLater(key)
				continue
			}
			ok, err := s.ingestUsageHead(ctx, key)
			s.usage.noteResult(key, err)
			if err != nil {
				s.usage.markDirtyLater(key)
			} else if ok {
				advanced = true
			}
		}
		progress, err := s.usage.loadProgress(ctx)
		if err == nil {
			s.mu.Lock()
			var keys []string
			for _, row := range s.sessions {
				if !executing(row.Status) && s.health[row.Provider].API {
					keys = append(keys, row.storedKey())
				}
			}
			s.mu.Unlock()
			slices.Sort(keys)
			for _, key := range keys {
				if ctx.Err() != nil {
					return
				}
				if s.usage.retryLater(key, time.Now()) {
					continue
				}
				ok, err := s.ingestUsagePage(ctx, key, progress[key])
				s.usage.noteResult(key, err)
				if err == nil && ok {
					advanced = true
				}
			}
		}
		delay := idleDelay
		if advanced {
			delay = 150 * time.Millisecond
			idleDelay = time.Second
		} else {
			idleDelay = min(idleDelay*2, 5*time.Second)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.usage.wake:
			idleDelay = time.Second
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
func (s *State) usageTarget(stored string) (Session, historyContext, *Provider, bool) {
	_, key := splitStoredKey(stored)
	scope, provider, _, _, online := s.historyReady(key)
	// Nothing is read for a session of a Project without the answer.
	if provider == nil || !online || provider.withholds(scope.Directory) {
		return Session{}, historyContext{}, nil, false
	}
	s.mu.Lock()
	row := s.sessions[key]
	s.mu.Unlock()
	if row.storedKey() != stored || row.StorageScope != scope.StorageScope || executing(row.Status) {
		return Session{}, historyContext{}, nil, false
	}
	return row, scope, provider, true
}

// readUsageFork reads whether Native created the session as a fork, and when.
func readUsageFork(ctx context.Context, p *Provider, native string) (usageFork, error) {
	raw, err := p.call(ctx, "GET", p.sessionPath(native), nil)
	if err != nil {
		return usageFork{}, err
	}
	info := object(p.unwrap(raw))
	fork := usageFork{Known: true}
	if source := str(object(info["fork"])["sessionID"]); source != "" {
		created, _ := object(info["time"])["created"].(float64)
		if created <= 0 {
			return usageFork{}, errors.New("native fork without a creation time")
		}
		fork.Of, fork.At = source, int64(created)
	}
	return fork, nil
}

// ingestUsageHead re-reads the newest page after a run finished; upserts make
// it safe to repeat.
func (s *State) ingestUsageHead(ctx context.Context, key string) (bool, error) {
	row, scope, provider, ok := s.usageTarget(key)
	if !ok || !provider.followed(row.Native) {
		return false, nil
	}
	p := provider.inWorkspace(row.Project, Workspace{ID: row.Workspace, Directory: scope.Directory})
	if !s.usage.forkState(row.storedKey()).Known {
		fork, err := readUsageFork(ctx, p, row.Native)
		if err != nil {
			return false, err
		}
		if err := s.usage.setFork(ctx, row, fork); err != nil {
			return false, err
		}
	}
	_, items, older, err := p.historyPageItems(ctx, row.Native, historyCursor{}, maxHistoryLimit, false)
	if err != nil {
		return false, err
	}
	records, err := s.usageParents(ctx, p, row, s.attachLiveTimings(row.storedKey(), nativeUsageRecords(items)), older, true)
	if err != nil {
		return false, err
	}
	if !s.historyCurrent(scope, provider) {
		return false, nil
	}
	return true, s.usage.save(ctx, row, nil, records)
}

// usageParentPages bounds how many older pages a read looks through for the
// user message the first responses of its page answer.
const usageParentPages = 4

// usageParents gives the responses at the start of a page, whose user
// message is on an older page, the user message they answer, when the usage
// export may send one of them: the export names a response's turn after it,
// and a turn sent under another name would split the question in two. It is
// the one a response of theirs is stored with, else the newest one before
// them on up to usageParentPages pages read from older (walk); before the
// first user message of the history, or past those pages, a response is its
// own turn. A read that does not walk on (a browser's) leaves such responses
// out instead: the head read after the run, or the sweep, stores them.
func (s *State) usageParents(ctx context.Context, p *Provider, row Session, records []usageRecord, older historyCursor, walk bool) ([]usageRecord, error) {
	var leading []string
	wanted := false
	for _, r := range records {
		if r.Parent == "" {
			leading = append(leading, r.Message)
			wanted = wanted || s.telemetry.wants(r.Completed)
		}
	}
	if !wanted {
		return records, nil
	}
	parent, err := s.usage.knownParent(ctx, row.storedKey(), leading)
	if err != nil {
		return nil, err
	}
	own := parent == "" && older.Native == ""
	if parent == "" && !own && walk {
		if parent, err = s.olderUserMessage(ctx, p, row, older); err != nil {
			return nil, err
		}
		own = parent == ""
	}
	out := make([]usageRecord, 0, len(records))
	for _, r := range records {
		if r.Parent == "" {
			switch {
			case own:
				r.Parent = r.Message
			case parent == "":
				continue
			default:
				r.Parent = parent
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// olderUserMessage reads up to usageParentPages pages from cursor for the
// newest user message, or a response stored with one; "" when there is none
// before the start of the history, within those pages, or the continuation
// is gone.
func (s *State) olderUserMessage(ctx context.Context, p *Provider, row Session, cursor historyCursor) (string, error) {
	for range usageParentPages {
		if cursor.Native == "" {
			return "", nil
		}
		_, items, older, err := p.historyPageItems(ctx, row.Native, cursor, maxHistoryLimit, false)
		if errors.Is(err, errHistoryCursor) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		var responses []string
		for i := len(items) - 1; i >= 0; i-- {
			id := str(items[i]["id"])
			if str(items[i]["type"]) == "user" || str(items[i]["role"]) == "user" {
				if historyMessageID(id) {
					return id, nil
				}
				continue
			}
			responses = append(responses, id)
		}
		// A page of responses only: one of them may be stored with it.
		if parent, err := s.usage.knownParent(ctx, row.storedKey(), responses); err != nil || parent != "" {
			return parent, err
		}
		cursor = older
	}
	return "", nil
}

func (s *State) ingestUsagePage(ctx context.Context, key string, prev usageProgress) (bool, error) {
	row, scope, provider, ok := s.usageTarget(key)
	if !ok {
		return false, nil
	}
	owner := searchOwner(row, scope.Directory, provider.storageKey())
	if prev.Owner == owner && prev.Complete && prev.Updated == row.Updated {
		return false, nil
	}
	next := prev
	if prev.Owner != owner {
		next = usageProgress{Owner: owner, Fork: prev.Fork}
	}
	if !provider.followed(row.Native) {
		// Read through: its history tells no usage that is not stored yet.
		next.Updated, next.Complete, next.Cursor, next.StopAt = row.Updated, true, historyCursor{}, ""
		return true, s.usage.save(ctx, row, &next, nil)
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
	if !next.Fork.Known {
		fork, err := readUsageFork(ctx, p, row.Native)
		if err != nil {
			return false, err
		}
		next.Fork = fork
	}
	_, items, older, err := p.historyPageItems(ctx, row.Native, next.Cursor, maxHistoryLimit, false)
	if errors.Is(err, errHistoryCursor) {
		if !s.historyCurrent(scope, provider) {
			return false, nil
		}
		// The saved continuation is gone; walk again from the newest page.
		// Rows already recorded stay and are upserted again.
		return true, s.usage.save(ctx, row, &usageProgress{Owner: owner, Fork: next.Fork}, nil)
	}
	if err != nil {
		return false, err
	}
	records, err := s.usageParents(ctx, p, row, s.attachLiveTimings(row.storedKey(), nativeUsageRecords(items)), older, true)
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
	return true, s.usage.save(ctx, row, &next, records)
}

// recordUsagePage stores usage from a history page a browser read anyway. It
// runs in the background and drops the work when another write is in flight:
// the sweep reads the same rows later, so the response never waits on SQLite.
// older is the page's continuation: without one it starts the history.
func (s *State) recordUsagePage(stored string, items []obj, older historyCursor) {
	_, key := splitStoredKey(stored)
	if s.usage == nil || len(items) == 0 {
		return
	}
	records := s.attachLiveTimings(stored, nativeUsageRecords(items))
	// Until the session info was read, the rows may be a fork's copies of its
	// source's history; the sweep reads them later.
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
	if row.storedKey() != stored || !s.usage.forkState(stored).Known {
		<-s.usage.reads
		return
	}
	go func() {
		defer func() { <-s.usage.reads }()
		ctx, cancel := context.WithTimeout(s.usage.ctx, 5*time.Second)
		defer cancel()
		if records, err := s.usageParents(ctx, nil, row, records, older, false); err == nil && len(records) > 0 {
			_ = s.usage.save(ctx, row, nil, records)
		}
	}()
}
