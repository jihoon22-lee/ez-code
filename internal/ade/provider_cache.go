package ade

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
)

// The native conversation remains in OpenCode. Only the user's intent and the
// last observed session summaries are needed to present a stopped profile.
func (s *State) openProviderCache() error {
	_, err := s.registry.db.Exec(`CREATE TABLE IF NOT EXISTS provider_intent(
 id TEXT NOT NULL, profile TEXT NOT NULL, stopped INTEGER NOT NULL, PRIMARY KEY(id,profile));
 CREATE TABLE IF NOT EXISTS provider_summary(
 id TEXT NOT NULL, profile TEXT NOT NULL, observed INTEGER NOT NULL, sessions BLOB NOT NULL, PRIMARY KEY(id,profile));`)
	return err
}
func (s *State) restoreProvider(p *Provider, c *providerControl) (bool, error) {
	var stopped bool
	err := s.registry.db.QueryRow("SELECT stopped FROM provider_intent WHERE id=? AND profile=?", p.ID, p.Profile).Scan(&stopped)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	var data []byte
	err = s.registry.db.QueryRow("SELECT observed,sessions FROM provider_summary WHERE id=? AND profile=?", p.ID, p.Profile).Scan(&c.lastSeen, &data)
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
		if row.Provider != p.ID || row.Key != p.ID+"~"+row.Native {
			continue
		}
		if _, registered := s.projects[row.Project].workspace(row.Workspace); registered {
			s.sessions[row.Key] = row
		}
	}
	return stopped, nil
}
func (s *State) setStopped(c Config, stopped bool) error {
	_, err := s.registry.db.Exec("INSERT INTO provider_intent VALUES(?,?,?) ON CONFLICT(id,profile) DO UPDATE SET stopped=excluded.stopped", c.ID, c.Profile, stopped)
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
	seen := s.controls[id].lastSeen
	rows := []Session{}
	for _, row := range s.sessions {
		if row.Provider == id {
			rows = append(rows, row)
		}
	}
	s.mu.Unlock()
	data, err := json.Marshal(rows)
	if err == nil {
		_, err = s.registry.db.Exec("INSERT INTO provider_summary VALUES(?,?,?,?) ON CONFLICT(id,profile) DO UPDATE SET observed=excluded.observed,sessions=excluded.sessions", id, p.Profile, seen, data)
	}
	if err != nil {
		s.mu.Lock()
		s.cacheDirty[id] = true
		s.mu.Unlock()
	}
	return err
}
func (s *State) flushProviderCache(force bool) {
	for id := range s.controls {
		if err := s.persistProvider(id, force); err != nil {
			log.Printf("could not save provider session summaries: %v", err)
		}
	}
}
