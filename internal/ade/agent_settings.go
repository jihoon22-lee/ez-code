package ade

import (
	"context"
	"errors"
	"strings"
)

// RPC workers and ACP sessions are transient. The configuration requested
// by the user and the ACP ID behind a public review ID must outlive them.
// Stored values are intent only: a restarted provider must confirm them.
type agentSettings struct {
	id, native, dir       string
	model, mode, thinking string
	review                bool
}

func (a *agentSessions) loadSettings(prefix string) error {
	rows, err := a.db.Query(`SELECT session,native,directory,model,mode,thinking,review FROM agent_session_settings WHERE instr(session,?)=1`, prefix)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var s agentSettings
		if err := rows.Scan(&s.id, &s.native, &s.dir, &s.model, &s.mode, &s.thinking, &s.review); err != nil {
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

func (a *agentSessions) saveSettings(ctx context.Context, s agentSettings) error {
	if a.db != nil {
		prefix := a.cfg.storedKey(a.cfg.ID + "~")
		res, err := a.db.ExecContext(ctx, `INSERT INTO agent_session_settings(session,native,directory,model,mode,thinking,review)
			VALUES(?,?,?,?,?,?,?) ON CONFLICT(session) DO UPDATE SET model=excluded.model,mode=excluded.mode,thinking=excluded.thinking
			WHERE native=excluded.native AND directory=excluded.directory AND review=excluded.review`,
			prefix+s.id, prefix+s.native, s.dir, s.model, s.mode, s.thinking, s.review)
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

func (a *agentSessions) settingsFor(d jsonlSessionSummary, mode string) agentSettings {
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
	return agentSettings{s.ID, s.ID, s.Directory, s.Model, s.Agent, s.Thinking, s.ReadOnly}
}

func (a *piRPCAdapter) fromDisk(d jsonlSessionSummary) *piSessionState {
	v := a.store.settingsFor(d, "build")
	s := &piSessionState{ID: v.id, Directory: v.dir, Title: d.Title, Model: v.model, Agent: v.mode, Thinking: v.thinking, ReadOnly: v.review, CreatedMs: d.CreatedMs, UpdatedMs: d.UpdatedMs, FilePath: d.FilePath}
	v.restoreReview(&s.Metadata, &s.Permissions)
	return s
}

func (s *ompSessionState) settings() agentSettings {
	return agentSettings{s.ID, s.acpSessionID(), s.Directory, s.Model, s.Agent, s.Thinking, s.ReadOnly}
}

func (a *ompACPAdapter) fromDisk(d jsonlSessionSummary) *ompSessionState {
	v := a.store.settingsFor(d, "default")
	s := &ompSessionState{ID: v.id, ACPID: d.ID, Directory: v.dir, Title: d.Title, Model: v.model, Agent: v.mode, Thinking: v.thinking, ReadOnly: v.review, CreatedMs: d.CreatedMs, UpdatedMs: d.UpdatedMs, FilePath: d.FilePath}
	v.restoreReview(&s.Metadata, &s.Permissions)
	return s
}
