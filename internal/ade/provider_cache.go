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

func (s *State) restoreProvider(p *Provider, c *providerControl) (bool, error) {
	receipts, err := s.registry.db.Query("SELECT session,kind,request FROM attention_delivery WHERE provider=? AND profile=?", p.ID, p.storageKey())
	if err != nil {
		return false, err
	}
	for receipts.Next() {
		var key attentionKey
		if err := receipts.Scan(&key.Session, &key.Kind, &key.ID); err != nil {
			receipts.Close()
			return false, err
		}
		s.deliveries[key] = "uncertain"
	}
	err = receipts.Err()
	receipts.Close()
	if err != nil {
		return false, err
	}
	// When each session's A2A task state last changed, also for sessions the
	// cache below does not hold: a session that comes back keeps its time.
	marks, err := s.registry.db.Query("SELECT session,state,since FROM a2a_task_state WHERE substr(session,1,length(?))=?", p.ID+"~", p.ID+"~")
	if err != nil {
		return false, err
	}
	for marks.Next() {
		var key string
		var mark a2aMark
		if err := marks.Scan(&key, &mark.State, &mark.Since); err != nil {
			marks.Close()
			return false, err
		}
		if s.a2aMarks == nil {
			s.a2aMarks, s.a2aDirty = map[string]a2aMark{}, map[string]bool{}
		}
		s.a2aMarks[key] = mark
	}
	err = marks.Err()
	marks.Close()
	if err != nil {
		return false, err
	}
	var stopped bool
	err = s.registry.db.QueryRow("SELECT stopped FROM provider_intent WHERE id=? AND profile=?", p.ID, p.Profile).Scan(&stopped)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	var data []byte
	err = s.registry.db.QueryRow("SELECT observed,sessions FROM provider_summary WHERE id=? AND profile=?", p.ID, p.storageKey()).Scan(&c.lastSeen, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return stopped, nil
	}
	if err != nil {
		return false, err
	}
	var sessions []Session
	if err = json.Unmarshal(data, &sessions); err != nil {
		log.Printf("ignoring invalid cached summaries for provider %q", p.ID)
		return stopped, nil
	}
	for _, row := range sessions {
		if row.Provider != p.ID || row.Key != p.ID+"~"+row.Native || !s.importAllows(row.Workspace, p.ID, row.Native) {
			continue
		}
		if _, registered := s.projects[row.Project].workspace(row.Workspace); registered {
			row.Archived = s.archives[archiveKey{row.Project, row.Workspace, row.Key}]
			s.sessions[row.Key] = row
			s.trust.place(row.Key, row.Workspace)
		}
	}
	entries, err := s.registry.db.Query("SELECT session,items FROM execution_summary WHERE id=? AND profile=?", p.ID, p.storageKey())
	if err != nil {
		return false, err
	}
	defer entries.Close()
	for entries.Next() {
		var key string
		var data []byte
		if err := entries.Scan(&key, &data); err != nil {
			return false, err
		}
		row, ok := s.sessions[key]
		if !ok || row.Provider != p.ID {
			continue
		}
		var items []ExecutionItem
		if json.Unmarshal(data, &items) == nil {
			s.executionFor(key).tracker.restore(items)
		}
	}
	return stopped, entries.Err()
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
			marks[key] = &mark
		} else {
			marks[key] = nil
		}
		delete(s.a2aDirty, key)
	}
	s.mu.Unlock()
	err := s.writeProviderCache(id, p.storageKey(), seen, rows, changes, marks)
	if err == nil && s.telemetry != nil {
		// Tool calls that ended are queued for the export before the tracker
		// can evict them; nothing is queued while the export is off.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		s.telemetry.queueTools(ctx, changes)
		cancel()
	}
	if err != nil {
		s.mu.Lock()
		for key := range changes {
			s.dirtyExecutions[key] = true
		}
		for key := range marks {
			s.a2aDirty[key] = true
		}
		s.cacheDirty[id] = true
		s.mu.Unlock()
	}
	return err
}
func (s *State) writeProviderCache(id, profile string, seen int64, rows []Session, changes map[string][]ExecutionItem, marks map[string]*a2aMark) error {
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
