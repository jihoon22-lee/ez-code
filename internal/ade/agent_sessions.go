package ade

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

// Pi can rename only through an attached worker. ACP has no portable
// persistent rename. Keep the user's display name with the rest of the
// daemon-owned session metadata, including while the worker is stopped.
type agentSessions struct {
	mutations   sync.Mutex
	linksMu     sync.Mutex
	links       map[string][]agentMessageLink
	state       *State
	db          *sql.DB
	cfg         Config
	titles      sync.Map
	settings    sync.Map
	settingsMu  sync.Mutex // held while one is stored
	summaries   map[string]agentFileSummary
	history     atomic.Pointer[agentHistorySnapshot]
	offsetIndex atomic.Pointer[jsonlFileIndex]
}

func (a *agentSessions) open(c Config, broker *surfaceBroker) error {
	a.cfg = c
	if broker == nil || broker.state == nil || broker.state.registry == nil {
		return nil
	}
	a.state = broker.state
	a.db = broker.state.registry.db
	prefix := c.storedKey(c.ID + "~")
	if err := a.loadSettings(prefix); err != nil {
		return err
	}
	rows, err := a.db.Query("SELECT session,title FROM agent_session_names WHERE instr(session,?)=1", prefix)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var session, title string
		if err = rows.Scan(&session, &title); err != nil {
			return err
		}
		a.titles.Store(strings.TrimPrefix(session, prefix), title)
	}
	return rows.Err()
}

func (a *agentSessions) name(sid, fallback string) string {
	if v, ok := a.titles.Load(sid); ok {
		return v.(string)
	}
	return fallback
}

func (a *agentSessions) rename(ctx context.Context, sid, title string) error {
	if a.db != nil {
		_, err := a.db.ExecContext(ctx, `INSERT INTO agent_session_names(session,title) VALUES(?,?)
 ON CONFLICT(session) DO UPDATE SET title=excluded.title`, a.cfg.storedKey(a.cfg.ID+"~"+sid), title)
		if err != nil {
			return err
		}
	}
	a.titles.Store(sid, title)
	return nil
}

// Deletion needs stronger evidence than a best-effort list. A missing file
// is normal for an empty session. A failed directory read, a replaced file
// or two histories claiming the same ID is not proof that it is gone.
func removeAgentHistory(root, sid, directory, known string) error {
	files, err := agentSessionFiles(root)
	if err != nil {
		return err
	}
	var path string
	var identity os.FileInfo
	for _, file := range files {
		info, err := os.Lstat(file)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("invalid session file")
		}
		// Check the header even when the path matches. The file could have
		// been moved or replaced independently since the last list.
		id, cwd, err := agentHeader(file)
		if err != nil {
			return err
		}
		if id != sid {
			if file == known || filepath.Base(file) == sid+".jsonl" || strings.HasSuffix(file, "_"+sid+".jsonl") {
				return errors.New("session id changed")
			}
			continue
		}
		if path != "" || cwd == "" || directory == "" || resolveExistingPath(cwd) != resolveExistingPath(directory) {
			return errors.New("ambiguous session owner")
		}
		path, identity = file, info
	}
	if path == "" {
		if known != "" {
			if _, err := os.Lstat(known); !errors.Is(err, os.ErrNotExist) {
				return errors.New("session location changed")
			}
		}
		return nil
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(identity, current) {
		return errors.New("session file changed")
	}
	if err = os.Remove(path); err != nil {
		return err
	}
	return nil
}

func agentHeader(path string) (string, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	type record struct{ Type, ID, Cwd string }
	dec := json.NewDecoder(io.LimitReader(f, 1<<20))
	var header record
	if err := dec.Decode(&header); err != nil {
		return "", "", err
	}
	// OMP 19.8.0 reserves the first line for a rewritable title. Only
	// the session record immediately after it can identify this file.
	if header.Type == "title" {
		header = record{}
		if err := dec.Decode(&header); err != nil {
			return "", "", err
		}
	}
	if header.Type != "session" || header.ID == "" {
		return "", "", errors.New("invalid session header")
	}
	return header.ID, header.Cwd, nil
}

func agentDeleteError(w http.ResponseWriter) {
	http.Error(w, "세션 파일을 삭제할 수 없습니다. 저장소와 파일 권한을 확인하세요.", http.StatusBadGateway)
}
