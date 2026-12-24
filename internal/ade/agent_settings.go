package ade

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"
)

// RPC workers and ACP sessions are transient. The configuration requested
// by the user and the ACP ID behind a public review ID must outlive them.
// Stored values are intent only: a restarted provider must confirm them.
type agentSettings struct {
	id, native, dir       string
	model, mode, thinking string
	review                bool
	about                 agentRecord
}

// agentRecord is what else is known of a session when it changes here. An agent
// that keeps its sessions to itself need not tell it again.
type agentRecord struct {
	title            string
	created, updated int64
	fork             string // the session it was forked from
}

func (a *agentSessions) loadSettings(prefix string) error {
	rows, err := a.db.Query(`SELECT session,native,directory,model,mode,thinking,review,title,created,updated,forked_from FROM agent_session_settings WHERE instr(session,?)=1`, prefix)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var s agentSettings
		if err := rows.Scan(&s.id, &s.native, &s.dir, &s.model, &s.mode, &s.thinking, &s.review, &s.about.title, &s.about.created, &s.about.updated, &s.about.fork); err != nil {
			return err
		}
		if !strings.HasPrefix(s.native, prefix) {
			return errors.New("session settings belong to another store")
		}
		s.id = strings.TrimPrefix(s.id, prefix)
		s.native = strings.TrimPrefix(s.native, prefix)
		a.cacheSettings(s)
	}
	return rows.Err()
}

func (a *agentSessions) cacheSettings(s agentSettings) {
	a.settings.Store(s.id, s)
	if s.native != s.id {
		a.settings.Store(s.native, s)
	}
}

func (a *agentSessions) forgetSettings(id string) {
	if s, ok := a.settings.LoadAndDelete(id); ok {
		settings := s.(agentSettings)
		a.settings.Delete(settings.id)
		a.settings.Delete(settings.native)
	}
}

// saveSettings stores the choices, and the record of a session that is new.
func (a *agentSessions) saveSettings(ctx context.Context, s agentSettings) error {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	if known, ok := a.settings.Load(s.id); ok {
		s.about = known.(agentSettings).about
	}
	if a.db != nil {
		prefix := a.cfg.storedKey(a.cfg.ID + "~")
		res, err := a.db.ExecContext(ctx, `INSERT INTO agent_session_settings(session,native,directory,model,mode,thinking,review,title,created,updated,forked_from)
			VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(session) DO UPDATE SET model=excluded.model,mode=excluded.mode,thinking=excluded.thinking
			WHERE native=excluded.native AND directory=excluded.directory AND review=excluded.review`,
			prefix+s.id, prefix+s.native, s.dir, s.model, s.mode, s.thinking, s.review,
			s.about.title, s.about.created, s.about.updated, s.about.fork)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errors.New("session settings owner changed")
		}
	}
	a.cacheSettings(s)
	return nil
}

// remember stores the record of a session whose settings are saved. Of another
// one the agent has told all there is.
func (a *agentSessions) remember(id string, about agentRecord) error {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	known, ok := a.settings.Load(id)
	if !ok || known.(agentSettings).about == about {
		return nil
	}
	s := known.(agentSettings)
	s.about = about
	if a.db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if _, err := a.db.ExecContext(ctx, "UPDATE agent_session_settings SET title=?,created=?,updated=?,forked_from=? WHERE session=?",
			about.title, about.created, about.updated, about.fork, a.cfg.storedKey(a.cfg.ID+"~"+s.id)); err != nil {
			return err
		}
	}
	a.cacheSettings(s)
	return nil
}

func (a *agentSessions) settingsFor(d agentSessionSummary, mode string) agentSettings {
	if setting, ok := a.settings.Load(d.ID); ok {
		s := setting.(agentSettings)
		if s.native == d.ID && s.dir == d.CWD {
			return s
		}
	}
	return agentSettings{id: d.ID, native: d.ID, dir: d.CWD, mode: mode, model: d.Model, thinking: d.ThinkingLevel}
}

func (s *agentSettings) restoreReview(metadata *obj, permissions *[]any) {
	if !s.review {
		return
	}
	*metadata = obj{"ezCodeReadOnlyReview": true}
	*permissions = []any{obj{"action": "*", "resource": "*", "effect": "deny"}}
}

func (s *piSessionState) settings() agentSettings {
	return agentSettings{s.ID, s.ID, s.Directory, s.Model, s.Agent, s.Thinking, s.ReadOnly, agentRecord{}}
}

func (a *piRPCAdapter) fromDisk(d agentSessionSummary) *piSessionState {
	v := a.store.settingsFor(d, "build")
	s := &piSessionState{ID: v.id, Directory: v.dir, Title: d.Title, Model: v.model, Agent: v.mode, Thinking: v.thinking, ReadOnly: v.review, CreatedMs: d.CreatedMs, UpdatedMs: d.UpdatedMs, FilePath: d.FilePath}
	v.restoreReview(&s.Metadata, &s.Permissions)
	return s
}

func (s *acpSession) settings() agentSettings {
	return agentSettings{s.ID, s.nativeID(), s.Directory, s.Model, s.Agent, s.Thinking, s.ReadOnly, agentRecord{s.Title, s.CreatedMs, s.UpdatedMs, s.ForkOf}}
}

func (a *acpAdapter) remember(s *acpSession) {
	a.mu.Lock()
	id, about := s.ID, s.settings().about
	a.mu.Unlock()
	if err := a.store.remember(id, about); err != nil {
		a.log("could not save the title and time of a session: " + err.Error())
	}
}

func (a *acpAdapter) fromStored(d agentSessionSummary) *acpSession {
	mode := "default"
	if a.plain() {
		mode = "" // known when the session is opened
	}
	v := a.store.settingsFor(d, mode)
	if a.plain() {
		d.Title, d.CreatedMs, d.UpdatedMs = cmp.Or(d.Title, v.about.title), cmp.Or(v.about.created, d.CreatedMs), cmp.Or(d.UpdatedMs, v.about.updated)
	}
	s := &acpSession{ForkOf: v.about.fork, ID: v.id, ACPID: d.ID, Directory: v.dir, Title: d.Title, Model: v.model, Agent: v.mode, Thinking: v.thinking, ReadOnly: v.review, CreatedMs: d.CreatedMs, UpdatedMs: d.UpdatedMs, FilePath: d.FilePath}
	v.restoreReview(&s.Metadata, &s.Permissions)
	return s
}
