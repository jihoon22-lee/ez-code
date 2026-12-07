package ade

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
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
	ID          string `json:"id"`
	Session     string `json:"session"`
	Project     string `json:"project"`
	Workspace   string `json:"workspace"`
	MessageID   string `json:"messageId"`
	Label       string `json:"label"`
	Unavailable string `json:"unavailable,omitempty"`
	TreeOID     string `json:"treeOid"`
	Created     int64  `json:"created"`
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

// checkpointIndex makes a private directory for Git's temporary index and lock.
func checkpointIndex(ctx context.Context, dir string, includeTracked bool) (string, error) {
	var source *os.File
	if includeTracked {
		path, err := readGit(ctx, dir, 8192, "rev-parse", "--path-format=absolute", "--git-path", "index")
		if err != nil {
			return "", err
		}
		source, err = os.Open(strings.TrimSuffix(string(path), "\n"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if source != nil {
			defer source.Close()
		}
	}

	scratch, err := os.MkdirTemp("", "ez-checkpoint-*")
	if err != nil {
		return "", err
	}
	index := filepath.Join(scratch, "index")
	if source == nil {
		// Legacy snapshots and new repositories start with an absent index.
		return index, nil
	}
	f, err := os.OpenFile(index, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		_, err = io.Copy(f, source)
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		os.RemoveAll(scratch)
		return "", err
	}
	return index, nil
}

func checkpointRoot(ctx context.Context, dir string) bool {
	top, err := readGit(ctx, dir, 8192, "rev-parse", "--show-toplevel")
	return err == nil && strings.TrimSuffix(string(top), "\n") == dir
}

// captureWorkspaceTree snapshots the entire working tree (tracked + untracked,
// respecting .gitignore) into a Git tree object using a temporary index file so
// the user's real .git/index staging area is never modified.
func captureWorkspaceTree(ctx context.Context, dir string) (string, error) {
	if dir == "" || !checkpointRoot(ctx, dir) {
		return "", nil
	}
	tmpPath, err := checkpointIndex(ctx, dir, true)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(filepath.Dir(tmpPath))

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
func restoreWorkspaceTree(ctx context.Context, dir string, treeOID string, includeTracked bool) error {
	if !validGitOID(treeOID) {
		return errors.New("invalid tree oid")
	}
	kind, err := readGit(ctx, dir, 32, "cat-file", "-t", treeOID)
	if err != nil || strings.TrimSpace(string(kind)) != "tree" {
		return errors.New("checkpoint tree object not found")
	}
	if !checkpointRoot(ctx, dir) {
		return errors.New("checkpoint requires a registered Git worktree root")
	}
	tmpPath, err := checkpointIndex(ctx, dir, includeTracked)
	if err != nil {
		return err
	}
	defer os.RemoveAll(filepath.Dir(tmpPath))

	extraEnv := []string{"GIT_INDEX_FILE=" + tmpPath}
	// Populate temporary index with the current working tree (including untracked files)
	// so `read-tree -u --reset <treeOID>` removes files added since the checkpoint.
	if _, err := gitCommand(ctx, dir, 64<<10, extraEnv, "add", "-A"); err != nil {
		return err
	}
	if _, err := gitCommand(ctx, dir, 64<<10, extraEnv, "read-tree", "-u", "--reset", treeOID); err != nil {
		return err
	}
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
	s.checkpointMu.Lock()
	defer s.checkpointMu.Unlock()
	tx, err := s.registry.db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer tx.Rollback()
	_, err = tx.Exec(
		`INSERT INTO session_checkpoints(id, session, project, workspace, message_id, label, tree_oid, created) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
		id, row.Key, row.Project, row.Workspace, messageID, label, oid, now,
	)
	if err != nil {
		return
	}
	// Prune older checkpoints beyond retention cap per session.
	_, err = tx.Exec(`
		DELETE FROM session_checkpoints
		WHERE session = ? AND id NOT IN (
			SELECT id FROM session_checkpoints WHERE session = ? ORDER BY created DESC, rowid DESC LIMIT ?
		)
	`, row.Key, row.Key, maxCheckpointsPerSession)
	if err != nil || tx.Commit() != nil {
		return
	}
	// SQLite is the desired set. Reconciliation can retry a failed ref update.
	_, _ = s.syncCheckpointRefs(ctx, row.Project, row.Workspace, row.Key, dir)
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
		 FROM session_checkpoints WHERE session = ? ORDER BY created DESC, rowid DESC LIMIT ?`,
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

// syncCheckpointRefs operates only in this instance's namespace and registered
// checkout. All callers serialize the DB snapshot and Git update with checkpointMu.
func (s *State) syncCheckpointRefs(ctx context.Context, project, workspace, key, dir string) ([]SessionCheckpoint, error) {
	list, err := s.listCheckpoints(key)
	if err != nil || len(list) == 0 {
		return list, err
	}
	prefix := fmt.Sprintf("refs/worktree/ez-code/checkpoints/%x/", sha256.Sum256([]byte(Root()+"\x00"+project+"\x00"+workspace+"\x00"+key)))
	if !checkpointRoot(ctx, dir) {
		return list, errors.New("등록된 Git 작업 경로를 확인할 수 없습니다")
	}
	var objects strings.Builder
	for _, cp := range list {
		if cp.Workspace != workspace || cp.Project != project || !validGitOID(cp.TreeOID) || len(cp.ID) != 27 || !strings.HasPrefix(cp.ID, "cp_") || !isHex(cp.ID[3:]) {
			return nil, errors.New("체크포인트 소유 범위 또는 ID가 올바르지 않습니다")
		}
		fmt.Fprintln(&objects, cp.TreeOID)
	}
	raw, err := gitCommandInput(ctx, dir, 8192, nil, strings.NewReader(objects.String()), "cat-file", "--batch-check=%(objecttype)")
	if err != nil {
		return list, err
	}
	// A missing object is reported as "<oid> missing"; split by lines.
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != len(list) {
		return list, errors.New("체크포인트 Git 응답을 확인할 수 없습니다")
	}
	raw, err = readGit(ctx, dir, 32<<10, "for-each-ref", "--format=%(refname) %(objectname)", prefix)
	if err != nil {
		return list, err
	}
	existing := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if ref, oid, ok := strings.Cut(line, " "); ok {
			existing[ref] = oid
		}
	}
	var edits strings.Builder
	for i, cp := range list {
		ref := prefix + cp.ID
		old := existing[ref]
		delete(existing, ref)
		if lines[i] != "tree" {
			list[i].Unavailable = "Git 객체가 없어 복원할 수 없습니다"
			continue
		}
		if old == "" {
			fmt.Fprintf(&edits, "create %s %s\n", ref, cp.TreeOID)
		} else if old != cp.TreeOID {
			return list, errors.New("체크포인트 Git 참조가 변경되었습니다")
		}
	}
	for ref, oid := range existing {
		fmt.Fprintf(&edits, "delete %s %s\n", ref, oid)
	}
	if edits.Len() > 0 {
		_, err = gitCommandInput(ctx, dir, 1024, nil, strings.NewReader(edits.String()), "update-ref", "--stdin")
	}
	return list, err
}

func (s *State) recoverCheckpointRefs(ctx context.Context) error {
	rows, err := s.registry.db.QueryContext(ctx, "SELECT DISTINCT project,workspace,session FROM session_checkpoints")
	if err != nil {
		return err
	}
	var owners [][3]string
	for rows.Next() {
		var owner [3]string
		if err = rows.Scan(&owner[0], &owner[1], &owner[2]); err != nil {
			rows.Close()
			return err
		}
		owners = append(owners, owner)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, owner := range owners {
		if err := ctx.Err(); err != nil {
			return err
		}
		if dir := s.workspaceDir(owner[0], owner[1]); dir != "" {
			op, cancel := context.WithTimeout(ctx, checkpointGitTimeout)
			s.checkpointMu.Lock()
			_, _ = s.syncCheckpointRefs(op, owner[0], owner[1], owner[2], dir)
			s.checkpointMu.Unlock()
			cancel()
		}
	}
	return nil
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
		row, exists := s.sessions[key]
		s.mu.Unlock()
		if !exists {
			http.NotFound(w, r)
			return
		}
		lock := s.projectLock(row.Project)
		if lock == nil {
			http.NotFound(w, r)
			return
		}
		lock.RLock()
		defer lock.RUnlock()
		dir := s.workspaceDir(row.Project, row.Workspace)
		s.checkpointMu.Lock()
		list, err := s.syncCheckpointRefs(r.Context(), row.Project, row.Workspace, key, dir)
		s.checkpointMu.Unlock()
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
		lock := s.projectLock(row.Project)
		if lock == nil {
			http.NotFound(w, r)
			return
		}
		lock.Lock()
		defer lock.Unlock()
		s.mu.Lock()
		current, exists := s.sessions[key]
		busy := false
		for k, peer := range s.sessions {
			if peer.Workspace == row.Workspace && (executing(peer.Status) || s.submitting[k]) {
				busy = true
				break
			}
		}
		s.mu.Unlock()
		if !exists || current.Workspace != row.Workspace || current.Project != row.Project {
			http.NotFound(w, r)
			return
		}
		if busy {
			http.Error(w, "이 작업 경로에서 실행 중인 작업을 중단한 뒤 복원하세요.", http.StatusConflict)
			return
		}

		cp, err := s.findCheckpoint(key, cpID)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "체크포인트 정보를 읽을 수 없습니다.", http.StatusInternalServerError)
			return
		}
		if cp.Project != row.Project || cp.Workspace != row.Workspace {
			http.Error(w, "체크포인트의 작업 경로가 다릅니다.", http.StatusConflict)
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
		if err := restoreWorkspaceTree(ctx, dir, cp.TreeOID, strings.HasPrefix(cp.MessageID, "msg_")); err != nil {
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
