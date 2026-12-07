package ade

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxCheckpointsPerSession = 50
	checkpointGitTimeout     = 4 * time.Second
)

type SessionCheckpoint struct {
	ID        string `json:"id"`
	Session   string `json:"session"`
	Project   string `json:"project"`
	Workspace string `json:"workspace"`
	MessageID string `json:"messageId"`
	Label     string `json:"label"`
	TreeOID   string `json:"treeOid"`
	Created   int64  `json:"created"`
}

func initCheckpoints(db *sql.DB) error {
	if db == nil {
		return nil
	}
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS session_checkpoints (
			id TEXT PRIMARY KEY,
			session TEXT NOT NULL,
			project TEXT NOT NULL,
			workspace TEXT NOT NULL,
			message_id TEXT NOT NULL DEFAULT '',
			label TEXT NOT NULL DEFAULT '',
			tree_oid TEXT NOT NULL,
			created INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_session_checkpoints_session ON session_checkpoints(session, created);
	`)
	return err
}

func newCheckpointID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "cp_" + hex.EncodeToString(b[:])
}

// captureWorkspaceTree snapshots the entire working tree (tracked + untracked,
// respecting .gitignore) into a Git tree object using a temporary index file so
// the user's real .git/index staging area is never modified.
func captureWorkspaceTree(ctx context.Context, dir string) (string, error) {
	if dir == "" {
		return "", nil
	}
	out, err := readGit(ctx, dir, 32, "rev-parse", "--is-inside-work-tree")
	if err != nil || strings.TrimSpace(string(out)) != "true" {
		return "", nil
	}
	tmp, err := os.CreateTemp("", "ez-cp-idx-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(tmpPath)
	defer os.Remove(tmpPath)

	extraEnv := []string{"GIT_INDEX_FILE=" + tmpPath}
	if _, err := gitCommand(ctx, dir, 64<<10, extraEnv, "add", "-A"); err != nil {
		return "", err
	}
	treeBytes, err := gitCommand(ctx, dir, 256, extraEnv, "write-tree")
	if err != nil {
		return "", err
	}
	oid := strings.TrimSpace(string(treeBytes))
	if !validGitOID(oid) {
		return "", errors.New("invalid checkpoint tree oid")
	}
	return oid, nil
}

// restoreWorkspaceTree restores the working tree to an exact previously captured
// tree object using a temporary index file. Newly created files after the
// checkpoint are removed and modified/deleted files are restored, while the
// user's real .git/index remains untouched.
func restoreWorkspaceTree(ctx context.Context, dir string, treeOID string) error {
	if !validGitOID(treeOID) {
		return errors.New("invalid tree oid")
	}
	kind, err := readGit(ctx, dir, 32, "cat-file", "-t", treeOID)
	if err != nil || strings.TrimSpace(string(kind)) != "tree" {
		return errors.New("checkpoint tree object not found")
	}
	tmp, err := os.CreateTemp("", "ez-cp-restore-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(tmpPath)
	defer os.Remove(tmpPath)

	extraEnv := []string{"GIT_INDEX_FILE=" + tmpPath}
	// Populate temporary index with the current working tree (including untracked files)
	// so `read-tree -u --reset <treeOID>` removes files added since the checkpoint.
	if _, err := gitCommand(ctx, dir, 64<<10, extraEnv, "add", "-A"); err != nil {
		return err
	}
	if _, err := gitCommand(ctx, dir, 64<<10, extraEnv, "read-tree", "-u", "--reset", treeOID); err != nil {
		return err
	}
	// Clean up any empty directories left behind by removed files (best-effort).
	_, _ = gitCommand(ctx, dir, 16<<10, nil, "clean", "-fd", "--exclude=.git")
	return nil
}

func (s *State) recordTurnCheckpoint(ctx context.Context, row Session, messageID, promptText string) {
	if s.registry == nil || s.registry.db == nil || row.Workspace == "" {
		return
	}
	dir := s.workspaceDir(row.Project, row.Workspace)
	if dir == "" {
		return
	}
	cpCtx, cancel := context.WithTimeout(ctx, checkpointGitTimeout)
	defer cancel()
	oid, err := captureWorkspaceTree(cpCtx, dir)
	if err != nil || oid == "" {
		return
	}
	label := strings.TrimSpace(promptText)
	if runes := []rune(label); len(runes) > 80 {
		label = string(runes[:80]) + "…"
	}
	now := time.Now().UnixMilli()
	id := newCheckpointID()
	_, err = s.registry.db.Exec(
		`INSERT INTO session_checkpoints(id, session, project, workspace, message_id, label, tree_oid, created) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
		id, row.Key, row.Project, row.Workspace, messageID, label, oid, now,
	)
	if err != nil {
		return
	}
	// Prune older checkpoints beyond retention cap per session.
	_, _ = s.registry.db.Exec(`
		DELETE FROM session_checkpoints
		WHERE session = ? AND id NOT IN (
			SELECT id FROM session_checkpoints WHERE session = ? ORDER BY created DESC LIMIT ?
		)
	`, row.Key, row.Key, maxCheckpointsPerSession)
}

func (s *State) workspaceDir(projectID, workspaceID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if proj, ok := s.projects[projectID]; ok {
		for _, ws := range proj.Workspaces {
			if ws.ID == workspaceID {
				return ws.Directory
			}
		}
	}
	return ""
}

func (s *State) listCheckpoints(sessionKey string) ([]SessionCheckpoint, error) {
	if s.registry == nil || s.registry.db == nil {
		return []SessionCheckpoint{}, nil
	}
	rows, err := s.registry.db.Query(
		`SELECT id, session, project, workspace, message_id, label, tree_oid, created
		 FROM session_checkpoints WHERE session = ? ORDER BY created DESC LIMIT ?`,
		sessionKey, maxCheckpointsPerSession,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SessionCheckpoint{}
	for rows.Next() {
		var cp SessionCheckpoint
		if err := rows.Scan(&cp.ID, &cp.Session, &cp.Project, &cp.Workspace, &cp.MessageID, &cp.Label, &cp.TreeOID, &cp.Created); err != nil {
			return nil, err
		}
		out = append(out, cp)
	}
	return out, rows.Err()
}

func (s *State) findCheckpoint(sessionKey, id string) (SessionCheckpoint, error) {
	var cp SessionCheckpoint
	if s.registry == nil || s.registry.db == nil {
		return cp, sql.ErrNoRows
	}
	err := s.registry.db.QueryRow(
		`SELECT id, session, project, workspace, message_id, label, tree_oid, created
		 FROM session_checkpoints WHERE session = ? AND id = ?`,
		sessionKey, id,
	).Scan(&cp.ID, &cp.Session, &cp.Project, &cp.Workspace, &cp.MessageID, &cp.Label, &cp.TreeOID, &cp.Created)
	return cp, err
}

func (s *State) checkpointRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/sessions/{key}/checkpoints", func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("key")
		s.mu.Lock()
		_, exists := s.sessions[key]
		s.mu.Unlock()
		if !exists {
			http.NotFound(w, r)
			return
		}
		list, err := s.listCheckpoints(key)
		if err != nil {
			http.Error(w, "체크포인트 목록을 읽을 수 없습니다.", http.StatusInternalServerError)
			return
		}
		writeJSON(w, obj{"checkpoints": list})
	})

	mux.HandleFunc("POST /api/sessions/{key}/checkpoints/{id}/restore", func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("key")
		cpID := r.PathValue("id")
		s.mu.Lock()
		row, exists := s.sessions[key]
		s.mu.Unlock()
		if !exists {
			http.NotFound(w, r)
			return
		}
		if executing(row.Status) {
			http.Error(w, "에이전트가 실행 중일 때는 체크포인트로 복원할 수 없습니다. 먼저 실행을 중단하세요.", http.StatusConflict)
			return
		}
		lock := s.projectLock(row.Project)
		if lock == nil {
			http.NotFound(w, r)
			return
		}
		lock.RLock()
		defer lock.RUnlock()

		cp, err := s.findCheckpoint(key, cpID)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "체크포인트 정보를 읽을 수 없습니다.", http.StatusInternalServerError)
			return
		}
		dir := s.workspaceDir(cp.Project, cp.Workspace)
		if dir == "" {
			http.Error(w, "워크스페이스 경로를 찾을 수 없습니다.", http.StatusConflict)
			return
		}
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		if err := restoreWorkspaceTree(ctx, dir, cp.TreeOID); err != nil {
			http.Error(w, "체크포인트로 복원하지 못했습니다: "+err.Error(), http.StatusConflict)
			return
		}
		invalidateBranchCache(dir)
		s.mu.Lock()
		s.emit("", "workspace-changed", obj{"workspace": cp.Workspace, "kinds": []string{"files", "git"}})
		s.mu.Unlock()
		writeJSON(w, obj{"ok": true, "id": cp.ID, "treeOid": cp.TreeOID})
	})
}
