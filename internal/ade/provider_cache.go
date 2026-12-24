package ade

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"
)

// Load without State.mu. On a switch the old rows and the new cache are
// exchanged under one lock, so no request can see a mixed snapshot.
type providerSnapshot struct {
	stopped    bool
	lastSeen   int64
	deliveries []attentionKey
	marks      map[string]a2aMark
	progress   map[string]storedProgress
	sessions   []Session
	executions map[string][]ExecutionItem
}

func (s *State) restoreProvider(p *Provider, c *providerControl) (bool, error) {
	cached, err := s.readProviderSnapshot(p)
	if err != nil {
		return false, err
	}
	cached.apply(s, p, c)
	return cached.stopped, nil
}

func (cached providerSnapshot) apply(s *State, p *Provider, c *providerControl) {
	c.lastSeen = cached.lastSeen
	for _, key := range cached.deliveries {
		s.deliveries[key] = "uncertain"
	}
	if s.a2aMarks == nil {
		s.a2aMarks, s.a2aDirty = map[string]a2aMark{}, map[string]bool{}
	}
	for key, mark := range cached.marks {
		s.a2aMarks[key] = mark
	}
	s.restoreProgress(cached.progress)
	for _, row := range cached.sessions {
		if row.Provider != p.ID || row.Key != p.ID+"~"+row.Native || !s.importAllows(row.Workspace, p.ID, row.Native) {
			continue
		}
		if _, registered := s.projects[row.Project].workspace(row.Workspace); registered {
			row.StorageScope = p.storageScope
			row.storageProfile = p.storageKey()
			row.Archived = s.archives[archiveKey{row.Project, row.Workspace, row.storedKey()}] || p.Protocol == protocolCodex && row.Archived
			s.sessions[row.Key] = row
			s.trust.place(row.Key, row.Workspace)
		}
	}

	for key, items := range cached.executions {
		if row, ok := s.sessions[key]; ok && row.Provider == p.ID && row.StorageScope == p.storageScope {
			s.executionFor(key).tracker.restore(items)
		}
	}
}

func (s *State) readProviderSnapshot(p *Provider) (providerSnapshot, error) {
	cached := providerSnapshot{marks: map[string]a2aMark{}, progress: map[string]storedProgress{}, executions: map[string][]ExecutionItem{}}
	receipts, err := s.registry.db.Query("SELECT session,kind,request FROM attention_delivery WHERE provider=? AND profile=?", p.ID, p.storageKey())
	if err != nil {
		return providerSnapshot{}, err
	}
	for receipts.Next() {
		var key attentionKey
		if err := receipts.Scan(&key.Session, &key.Kind, &key.ID); err != nil {
			receipts.Close()
			return providerSnapshot{}, err
		}
		cached.deliveries = append(cached.deliveries, key)
	}
	err = receipts.Err()
	receipts.Close()
	if err != nil {
		return providerSnapshot{}, err
	}
	// When each session's A2A task state last changed, also for sessions the
	// cache below does not hold: a session that comes back keeps its time.
	marks, err := s.registry.db.Query("SELECT session,state,since FROM a2a_task_state WHERE substr(session,1,length(?))=?", p.storedKey(p.ID+"~"), p.storedKey(p.ID+"~"))
	if err != nil {
		return providerSnapshot{}, err
	}
	for marks.Next() {
		var key string
		var mark a2aMark
		if err := marks.Scan(&key, &mark.State, &mark.Since); err != nil {
			marks.Close()
			return providerSnapshot{}, err
		}
		_, public := splitStoredKey(key)
		cached.marks[public] = mark
	}
	err = marks.Err()
	marks.Close()
	if err != nil {
		return providerSnapshot{}, err
	}
	// How far each session's work was and what the user has seen of it.
	work, err := s.registry.db.Query("SELECT session,seen,run FROM session_progress WHERE substr(session,1,length(?))=?", p.storedKey(p.ID+"~"), p.storedKey(p.ID+"~"))
	if err != nil {
		return providerSnapshot{}, err
	}
	for work.Next() {
		var key string
		var kept storedProgress
		if err := work.Scan(&key, &kept.seen, &kept.run); err != nil {
			work.Close()
			return providerSnapshot{}, err
		}
		_, public := splitStoredKey(key)
		cached.progress[public] = kept
	}
	err = work.Err()
	work.Close()
	if err != nil {
		return providerSnapshot{}, err
	}

	err = s.registry.db.QueryRow("SELECT stopped FROM provider_intent WHERE id=? AND profile=?", p.ID, p.Profile).Scan(&cached.stopped)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return providerSnapshot{}, err
	}
	var data []byte
	err = s.registry.db.QueryRow("SELECT observed,sessions FROM provider_summary WHERE id=? AND profile=?", p.ID, p.storageKey()).Scan(&cached.lastSeen, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return cached, nil
	}
	if err != nil {
		return providerSnapshot{}, err
	}

	if err = json.Unmarshal(data, &cached.sessions); err != nil {
		cached.sessions = nil
		log.Printf("ignoring invalid cached summaries for provider %q", p.ID)
		return cached, nil
	}
	entries, err := s.registry.db.Query("SELECT session,items FROM execution_summary WHERE id=? AND profile=?", p.ID, p.storageKey())
	if err != nil {
		return providerSnapshot{}, err
	}
	defer entries.Close()
	for entries.Next() {
		var key string
		var data []byte
		if err := entries.Scan(&key, &data); err != nil {
			return providerSnapshot{}, err
		}
		var items []ExecutionItem
		if json.Unmarshal(data, &items) == nil {
			cached.executions[key] = items
		}
	}
	return cached, entries.Err()
}
func (s *State) setStopped(c Config, stopped bool) error {
	_, err := s.registry.db.Exec("INSERT INTO provider_intent VALUES(?,?,?) ON CONFLICT(id,profile) DO UPDATE SET stopped=excluded.stopped", c.ID, c.Profile, stopped)
	return err
}

// recordIntent saves whether the user wants this Provider stopped. A
// decision the store refused is kept on the control, where stoppedIntent
// reads it first and flushProviderCache tries to save it again.
func (s *State) recordIntent(c *providerControl, stopped bool) error {
	s.mu.Lock()
	cfg := c.config
	s.mu.Unlock()
	err := s.setStopped(cfg, stopped)
	s.mu.Lock()
	if err != nil {
		c.unsavedIntent = &stopped
	} else {
		c.unsavedIntent = nil
	}
	s.mu.Unlock()
	return err
}

func (s *State) persistProvider(id string, force bool) error {
	s.cacheWrite.Lock()
	defer s.cacheWrite.Unlock()
	s.mu.Lock()
	if !force && !s.cacheDirty[id] {
		s.mu.Unlock()
		return nil
	}
	delete(s.cacheDirty, id)
	p := s.providers[id]
	ctrl := s.controls[id]
	if p == nil || ctrl == nil {
		s.mu.Unlock()
		return nil
	}
	seen := ctrl.lastSeen
	rows := []Session{}
	for _, row := range s.sessions {
		if row.Provider == id {
			// What the stream shows lasts only as long as this process.
			row.Retry, row.Compaction = SessionRetry{}, SessionCompaction{}
			rows = append(rows, row)
		}
	}
	changes := map[string][]ExecutionItem{}
	for key := range s.dirtyExecutions {
		provider, _, _ := strings.Cut(key, "~")
		if provider != id {
			continue
		}
		if record := s.executions[key]; record != nil {
			changes[key] = record.tracker.items()
		} else {
			changes[key] = nil
		}
		delete(s.dirtyExecutions, key)
	}
	// The A2A task state marks of this Provider's sessions; nil deletes.
	marks := map[string]*a2aMark{}
	for key := range s.a2aDirty {
		if provider, _, _ := strings.Cut(key, "~"); provider != id {
			continue
		}
		if mark, ok := s.a2aMarks[key]; ok {
			marks[p.storedKey(key)] = &mark
		} else {
			marks[p.storedKey(key)] = nil
		}
		delete(s.a2aDirty, key)
	}
	work := s.progressToStore(p)
	s.mu.Unlock()
	err := s.writeProviderCache(id, p.storageKey(), seen, rows, changes, marks, work)
	if err == nil && s.telemetry != nil {
		// Tool calls that ended are queued for the export before the tracker
		// can evict them; nothing is queued while the export is off.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		tools := changes
		if p.storageScope != "" {
			tools = make(map[string][]ExecutionItem, len(changes))
			for key, items := range changes {
				tools[p.storedKey(key)] = items
			}
		}
		s.telemetry.queueTools(ctx, tools)
		cancel()
	}
	if err != nil {
		s.mu.Lock()
		if current := s.providers[id]; current == nil || current.storageScope != p.storageScope {
			s.mu.Unlock()
			return err
		}
		for key := range changes {
			s.dirtyExecutions[key] = true
		}
		for key := range marks {
			_, public := splitStoredKey(key)
			s.a2aDirty[public] = true
		}
		for key := range work {
			_, public := splitStoredKey(key)
			s.progressDirty[public] = true
			if r := s.progress[public]; r != nil {
				r.stored = storedProgress{}
			}
		}
		s.cacheDirty[id] = true
		s.mu.Unlock()
	}
	return err
}
func (s *State) writeProviderCache(id, profile string, seen int64, rows []Session, changes map[string][]ExecutionItem, marks map[string]*a2aMark, work map[string]*storedProgress) error {
	tx, err := s.registry.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	data, err := json.Marshal(rows)
	if err == nil {
		_, err = tx.Exec("INSERT INTO provider_summary VALUES(?,?,?,?) ON CONFLICT(id,profile) DO UPDATE SET observed=excluded.observed,sessions=excluded.sessions", id, profile, seen, data)
	}
	if err != nil {
		return err
	}
	for key, items := range changes {
		if len(items) == 0 {
			_, err = tx.Exec("DELETE FROM execution_summary WHERE id=? AND profile=? AND session=?", id, profile, key)
		} else {
			var data []byte
			data, err = json.Marshal(items)
			if err == nil {
				_, err = tx.Exec("INSERT INTO execution_summary VALUES(?,?,?,?) ON CONFLICT(id,profile,session) DO UPDATE SET items=excluded.items", id, profile, key, data)
			}
		}
		if err != nil {
			return err
		}
	}
	for key, mark := range marks {
		if mark == nil {
			_, err = tx.Exec("DELETE FROM a2a_task_state WHERE session=?", key)
		} else {
			_, err = tx.Exec(`INSERT INTO a2a_task_state(session,state,since) VALUES(?,?,?)
				ON CONFLICT(session) DO UPDATE SET state=excluded.state,since=excluded.since`, key, mark.State, mark.Since)
		}
		if err != nil {
			return err
		}
	}
	for key, kept := range work {
		if kept == nil {
			_, err = tx.Exec("DELETE FROM session_progress WHERE session=?", key)
		} else {
			_, err = tx.Exec(`INSERT INTO session_progress(session,seen,run) VALUES(?,?,?)
				ON CONFLICT(session) DO UPDATE SET seen=excluded.seen,run=excluded.run`, key, kept.seen, kept.run)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (s *State) flushProviderCache(force bool) {
	s.mu.Lock()
	ids := make([]string, 0, len(s.controls))
	var intents []*providerControl
	for id, c := range s.controls {
		ids = append(ids, id)
		if c.unsavedIntent != nil {
			intents = append(intents, c)
		}
	}
	s.mu.Unlock()
	for _, c := range intents {
		s.mu.Lock()
		cfg, held := c.config, c.unsavedIntent
		s.mu.Unlock()
		if held == nil || s.setStopped(cfg, *held) != nil {
			continue
		}
		s.mu.Lock()
		if c.unsavedIntent == held {
			c.unsavedIntent = nil
		}
		s.mu.Unlock()
	}
	for _, id := range ids {
		if err := s.persistProvider(id, force); err != nil {
			log.Printf("could not save provider session summaries: %v", err)
		}
	}
}
