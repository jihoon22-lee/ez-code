package ade

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	maxCheckpointsPerSession = 50
	checkpointGitTimeout     = 4 * time.Second

	// A restore first stores the working tree it is about to replace. These
	// rows are reachable only by the ID the restore returns, never listed,
	// and have their own retention so neither kind evicts the other.
	maxPreRestorePerSession = 5
	preRestoreMessage       = "prerestore:"
	preRestoreLabel         = "복원 전 상태"
	preRestoreRow           = "substr(message_id,1,11)='prerestore:'"

	checkpointColumns = "id, session, project, workspace, message_id, label, tree_oid, created, unfiltered"

	// The files of one snapshot that go through a Git filter are hashed again
	// for every snapshot. More than this is not a snapshot's work.
	checkpointUnfilteredLimit = 128 << 20
)

const checkpointFilteredReason = "이전 버전이 Git 필터를 거친 내용으로 저장한 체크포인트라 복원할 수 없습니다"

var errCheckpointFiltered = errors.New("Git 필터를 거치는 파일이 커서 작업 경로의 상태를 저장할 수 없습니다")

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
	// Unfiltered is false for a row of v0.7.1 and earlier, whose tree holds
	// what a Git filter made of a file wherever the repository had one.
	Unfiltered bool `json:"-"`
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
		CREATE TABLE IF NOT EXISTS checkpoint_failures (
			id TEXT PRIMARY KEY,
			session TEXT NOT NULL,
			project TEXT NOT NULL,
			workspace TEXT NOT NULL,
			message_id TEXT NOT NULL DEFAULT '',
			label TEXT NOT NULL DEFAULT '',
			reason TEXT NOT NULL,
			created INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_checkpoint_failures_session ON checkpoint_failures(session, created);
		CREATE TABLE IF NOT EXISTS checkpoint_restore_failures (
			session TEXT PRIMARY KEY,
			project TEXT NOT NULL,
			workspace TEXT NOT NULL,
			checkpoint TEXT NOT NULL,
			undo TEXT NOT NULL,
			reason TEXT NOT NULL,
			created INTEGER NOT NULL
		);
	`)
	if err != nil {
		return err
	}
	// An earlier version writes rows without the column and so leaves it 0.
	var exists bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('session_checkpoints') WHERE name='unfiltered')").Scan(&exists); err != nil || exists {
		return err
	}
	_, err = db.Exec("ALTER TABLE session_checkpoints ADD COLUMN unfiltered INTEGER NOT NULL DEFAULT 0")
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

// unfilterCheckpointIndex makes the temporary index hold a file's own content
// where the file goes through a Git filter. The copy of the user's index
// holds what the filter made of it (a Git LFS pointer, ciphertext), and
// `git add -A` keeps that for a file unchanged since. No filter runs here, so
// restoring such a tree would write the filtered content over the file.
func unfilterCheckpointIndex(ctx context.Context, dir string, env []string) error {
	drivers, err := readGitDrivers(ctx, dir)
	if err != nil || len(drivers.filter) == 0 {
		return err
	}
	names := map[string]bool{}
	for name := range drivers.filter {
		names[name] = true
	}
	list, err := gitCommand(ctx, dir, gitIndexLimit, env, "ls-files", "-z", "--cached")
	if err != nil {
		return err
	}
	used, err := gitAttributePaths(ctx, dir, env, drivers, "", "filter", names, list)
	if err != nil {
		return err
	}
	var paths strings.Builder
	var size int64
	for path := range used {
		// A missing file is dropped by `git add -A`; a submodule is not a file.
		info, err := os.Lstat(filepath.Join(dir, path))
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if size += info.Size(); size > checkpointUnfilteredLimit {
			return errCheckpointFiltered
		}
		paths.WriteString(path + "\x00")
	}
	if paths.Len() == 0 {
		return nil
	}
	// An entry whose file has not changed is not hashed again, so it goes
	// first and comes back from the file.
	if _, err := gitCommandInput(ctx, dir, 1024, env, strings.NewReader(paths.String()), "update-index", "--force-remove", "-z", "--stdin"); err != nil {
		return err
	}
	_, err = gitCommandInput(ctx, dir, 1024, env, strings.NewReader(paths.String()), "update-index", "--add", "-z", "--stdin")
	return err
}

func checkpointRoot(ctx context.Context, dir string) bool {
	root, _ := checkpointRootOrError(ctx, dir)
	return root
}

// checkpointRootOrError tells a directory that is no worktree root, which
// has no checkpoints, from a Git that could not answer.
func checkpointRootOrError(ctx context.Context, dir string) (bool, error) {
	top, err := readGit(ctx, dir, 8192, "rev-parse", "--show-toplevel")
	if gitExit(err, 128) {
		return false, nil
	}
	return err == nil && strings.TrimSuffix(string(top), "\n") == dir, err
}

// captureWorkspaceTree snapshots the entire working tree (tracked + untracked,
// respecting .gitignore) into a Git tree object using a temporary index file so
// the user's real .git/index staging area is never modified.
func captureWorkspaceTree(ctx context.Context, dir string) (string, error) {
	return captureWorkspaceTreeBefore(ctx, dir, "")
}

// captureWorkspaceTreeBefore also keeps what restoring the tree `restoring`
// would overwrite although .gitignore now covers it. `git add -A` leaves such
// a file out, and the restore would replace it with no copy anywhere.
func captureWorkspaceTreeBefore(ctx context.Context, dir, restoring string) (string, error) {
	if dir == "" {
		return "", nil
	}
	// A Git that ran out of time or could not be run safely is a failed
	// capture, not a Workspace without a repository.
	if root, err := checkpointRootOrError(ctx, dir); err != nil || !root {
		return "", cmp.Or(ctx.Err(), err)
	}
	tmpPath, err := checkpointIndex(ctx, dir, true)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(filepath.Dir(tmpPath))

	extraEnv := []string{"GIT_INDEX_FILE=" + tmpPath}
	if err := unfilterCheckpointIndex(ctx, dir, extraEnv); err != nil {
		return "", err
	}
	if _, err := gitCommand(ctx, dir, 64<<10, extraEnv, "add", "-A"); err != nil {
		return "", err
	}
	if restoring != "" {
		// Paths of the tree being restored that the working tree ignores now.
		target := []string{"GIT_INDEX_FILE=" + filepath.Join(filepath.Dir(tmpPath), "restoring")}
		if _, err := gitCommand(ctx, dir, 1024, target, "read-tree", restoring); err != nil {
			return "", err
		}
		ignored, err := gitCommand(ctx, dir, 16<<20, target, "ls-files", "-z", "--cached", "--ignored", "--exclude-standard")
		if err != nil {
			return "", err
		}
		var paths strings.Builder
		for _, name := range strings.Split(string(ignored), "\x00") {
			if name == "" {
				continue
			}
			if info, err := os.Lstat(filepath.Join(dir, name)); err == nil && (info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
				paths.WriteString(name + "\x00")
			}
		}
		if paths.Len() > 0 {
			if _, err := gitCommandInput(ctx, dir, 1024, extraEnv, strings.NewReader(paths.String()), "update-index", "--add", "-z", "--stdin"); err != nil {
				return "", err
			}
		}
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
	if err := unfilterCheckpointIndex(ctx, dir, extraEnv); err != nil {
		return err
	}
	if _, err := gitCommand(ctx, dir, 64<<10, extraEnv, "add", "-A"); err != nil {
		return err
	}
	if _, err := gitCommand(ctx, dir, 64<<10, extraEnv, "read-tree", "-u", "--reset", treeOID); err != nil {
		return err
	}
	return nil
}

// restoreCheckpointTree is restoreWorkspaceTree; a test replaces it to make
// a restore and the put-back after it fail.
var restoreCheckpointTree = restoreWorkspaceTree

func (s *State) recordTurnCheckpoint(ctx context.Context, row Session, messageID, promptText string) {
	if s.registry == nil || s.registry.db == nil || row.Workspace == "" {
		return
	}
	dir := s.workspaceDir(row.Project, row.Workspace)
	if dir == "" {
		return
	}
	label := strings.TrimSpace(promptText)
	if runes := []rune(label); len(runes) > 80 {
		label = string(runes[:80]) + "…"
	}
	cpCtx, cancel := context.WithTimeout(ctx, checkpointGitTimeout)
	defer cancel()
	oid, err := captureWorkspaceTree(cpCtx, dir)
	if err != nil {
		s.recordCheckpointFailure(row, messageID, label, checkpointFailureReason(cpCtx, err))
		return
	}
	if oid == "" {
		return // Not a Git worktree root: there is nothing to capture.
	}
	now := time.Now().UnixMilli()
	id := newCheckpointID()
	s.checkpointMu.Lock()
	defer s.checkpointMu.Unlock()
	tx, err := s.registry.db.BeginTx(ctx, nil)
	if err == nil {
		defer tx.Rollback()
		_, err = tx.Exec(
			`INSERT INTO session_checkpoints(`+checkpointColumns+`) VALUES(?, ?, ?, ?, ?, ?, ?, ?, 1)`,
			id, row.Key, row.Project, row.Workspace, messageID, label, oid, now,
		)
	}
	if err == nil {
		// Prune older turn checkpoints beyond the retention cap per session.
		_, err = tx.Exec(`
			DELETE FROM session_checkpoints
			WHERE session = ? AND NOT `+preRestoreRow+` AND id NOT IN (
				SELECT id FROM session_checkpoints WHERE session = ? AND NOT `+preRestoreRow+` ORDER BY created DESC, rowid DESC LIMIT ?
			)
		`, row.Key, row.Key, maxCheckpointsPerSession)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		s.recordCheckpointFailure(row, messageID, label, "체크포인트 기록을 저장하지 못했습니다 ("+err.Error()+")")
		return
	}
	// SQLite is the desired set. Reconciliation can retry a failed ref update.
	// checkpointMu is held, so the update gets its own deadline.
	refCtx, refCancel := context.WithTimeout(ctx, checkpointGitTimeout)
	defer refCancel()
	if _, err = s.syncCheckpointRefs(refCtx, row.Project, row.Workspace, row.Key, dir, true); err != nil {
		log.Printf("could not protect a new checkpoint from Git collection: %v", err)
	}
}

// checkpointFailureReason says in the user's terms why a capture failed.
func checkpointFailureReason(ctx context.Context, err error) string {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Sprintf("Git이 %d초 안에 끝나지 않았습니다", int(checkpointGitTimeout/time.Second))
	case ctx.Err() != nil:
		return "요청이 취소되었습니다"
	}
	switch {
	case errors.Is(err, errCheckpointFiltered):
		return err.Error()
	case errors.Is(err, errGitConfiguration):
		return "Git 설정을 읽을 수 없어 Git을 실행하지 않았습니다"
	case errors.Is(err, errGitSubmodules):
		return fmt.Sprintf("체크아웃된 서브모듈이 %d개를 넘어 Git을 실행하지 않았습니다", gitSubmoduleLimit)
	}
	return "Git 명령이 실패했습니다 (" + err.Error() + ")"
}

// recordCheckpointFailure keeps the reason a turn has no checkpoint, so the
// list can show it on that turn. The rows are in their own table: a release
// that does not know them reads session_checkpoints as before.
func (s *State) recordCheckpointFailure(row Session, messageID, label, reason string) {
	log.Printf("could not capture the checkpoint of session %s before message %s: %s", row.Key, messageID, reason)
	s.note("warn", "checkpoint.capture", diagEvent{Provider: row.Provider, Session: row.Key, Message: "이 턴 전의 체크포인트를 만들지 못했습니다. 이유는 대화의 체크포인트 목록에 있습니다."})
	// The capture may have failed because the request ended; the record must not.
	ctx, cancel := context.WithTimeout(context.Background(), checkpointGitTimeout)
	defer cancel()
	var b [12]byte
	_, _ = rand.Read(b[:])
	tx, err := s.registry.db.BeginTx(ctx, nil)
	if err == nil {
		defer tx.Rollback()
		_, err = tx.Exec(`INSERT INTO checkpoint_failures(id, session, project, workspace, message_id, label, reason, created) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
			"cpf_"+hex.EncodeToString(b[:]), row.Key, row.Project, row.Workspace, messageID, label, reason, time.Now().UnixMilli())
	}
	if err == nil {
		_, err = tx.Exec(`DELETE FROM checkpoint_failures WHERE session = ? AND id NOT IN (
			SELECT id FROM checkpoint_failures WHERE session = ? ORDER BY created DESC, rowid DESC LIMIT ?)`, row.Key, row.Key, maxCheckpointsPerSession)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		log.Printf("could not record the checkpoint failure: %v", err)
	}
}

// checkpointFailures lists a session's failed captures as entries that name
// their turn and cannot be restored.
func (s *State) checkpointFailures(sessionKey string) ([]SessionCheckpoint, error) {
	rows, err := s.registry.db.Query(`SELECT id, session, project, workspace, message_id, label, reason, created
		FROM checkpoint_failures WHERE session = ? ORDER BY created DESC, rowid DESC LIMIT ?`, sessionKey, maxCheckpointsPerSession)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SessionCheckpoint{}
	for rows.Next() {
		var cp SessionCheckpoint
		var reason string
		if err := rows.Scan(&cp.ID, &cp.Session, &cp.Project, &cp.Workspace, &cp.MessageID, &cp.Label, &reason, &cp.Created); err != nil {
			return nil, err
		}
		cp.Unavailable = "체크포인트를 저장하지 못했습니다: " + reason
		out = append(out, cp)
	}
	return out, rows.Err()
}

// withFailures merges the failed captures into a listed set, newest first.
func (s *State) withFailures(sessionKey string, listed []SessionCheckpoint) []SessionCheckpoint {
	if s.registry == nil || s.registry.db == nil {
		return listed
	}
	failures, err := s.checkpointFailures(sessionKey)
	if err != nil {
		log.Printf("could not read checkpoint failures: %v", err)
		return listed
	}
	if len(failures) == 0 {
		return listed
	}
	out := append(slices.Clone(listed), failures...)
	slices.SortStableFunc(out, func(a, b SessionCheckpoint) int { return cmp.Compare(b.Created, a.Created) })
	return out
}

// mixedRestoreMessage tells the user that a restore and the put-back after
// it both failed, and which snapshot brings their files back.
func mixedRestoreMessage(undo, reason string) string {
	return "체크포인트로 복원하지 못했고 복원 전 상태로도 되돌리지 못했습니다. 작업 경로에 두 상태의 파일이 섞여 있을 수 있습니다. " +
		"복원 전 상태는 체크포인트 " + undo + "에 저장되어 있으니 그 체크포인트로 복원해 되돌리세요: " + reason
}

// recordMixedRestore keeps the last restore of a session that left the
// working tree mixed, so the list still names the snapshot after the answer
// is gone. Its own table: an older release never reads it.
func (s *State) recordMixedRestore(row Session, checkpoint, undo, reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), checkpointGitTimeout)
	defer cancel()
	if _, err := s.registry.db.ExecContext(ctx, `INSERT OR REPLACE INTO checkpoint_restore_failures(session, project, workspace, checkpoint, undo, reason, created) VALUES(?, ?, ?, ?, ?, ?, ?)`,
		row.Key, row.Project, row.Workspace, checkpoint, undo, reason, time.Now().UnixMilli()); err != nil {
		log.Printf("could not record the mixed restore: %v", err)
	}
}

// clearMixedRestore forgets it once a restore of the session succeeded: the
// working tree is then a whole checkpoint again.
func (s *State) clearMixedRestore(sessionKey string) {
	if _, err := s.registry.db.Exec("DELETE FROM checkpoint_restore_failures WHERE session = ?", sessionKey); err != nil {
		log.Printf("could not clear the mixed restore: %v", err)
	}
}

// mixedRestore returns the recorded mixed restore of a session, or nil.
func (s *State) mixedRestore(sessionKey string) obj {
	if s.registry == nil || s.registry.db == nil {
		return nil
	}
	var checkpoint, undo, reason string
	var created int64
	err := s.registry.db.QueryRow("SELECT checkpoint, undo, reason, created FROM checkpoint_restore_failures WHERE session = ?", sessionKey).Scan(&checkpoint, &undo, &reason, &created)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Printf("could not read the mixed restore: %v", err)
		}
		return nil
	}
	return obj{"checkpoint": checkpoint, "undo": undo, "message": mixedRestoreMessage(undo, reason), "created": created}
}

// recordPreRestore stores the working tree as it was before `restoring`
// replaces it and returns the new row's ID. It reports success only once the
// tree has its protective ref: a restore must not run without this copy.
func (s *State) recordPreRestore(ctx context.Context, row Session, restoring SessionCheckpoint, tree, dir string) (string, error) {
	id := newCheckpointID()
	db := s.registry.db
	s.checkpointMu.Lock()
	defer s.checkpointMu.Unlock()
	_, err := db.ExecContext(ctx,
		`INSERT INTO session_checkpoints(`+checkpointColumns+`) VALUES(?, ?, ?, ?, ?, ?, ?, ?, 1)`,
		id, row.Key, row.Project, row.Workspace, preRestoreMessage+restoring.ID, preRestoreLabel, tree, time.Now().UnixMilli(),
	)
	if err != nil {
		return "", err
	}
	list, err := s.syncCheckpointRefs(ctx, row.Project, row.Workspace, row.Key, dir, true)
	if err == nil && !slices.ContainsFunc(list, func(cp SessionCheckpoint) bool { return cp.ID == id && cp.Unavailable == "" }) {
		err = errors.New("pre-restore snapshot has no protective ref")
	}
	if err != nil {
		// A restore that will not run leaves no row, and has pruned nothing.
		_, _ = db.Exec("DELETE FROM session_checkpoints WHERE id = ?", id)
		return "", err
	}
	// Older snapshots go only now that the new one is safe. The snapshot
	// being restored is counted first, so it is not removed while in use.
	_, err = db.ExecContext(ctx, `
		DELETE FROM session_checkpoints
		WHERE session = ? AND `+preRestoreRow+` AND id NOT IN (
			SELECT id FROM session_checkpoints WHERE session = ? AND `+preRestoreRow+`
			ORDER BY (id = ?) DESC, created DESC, rowid DESC LIMIT ?
		)
	`, row.Key, row.Key, restoring.ID, maxPreRestorePerSession)
	if err == nil {
		_, err = s.syncCheckpointRefs(ctx, row.Project, row.Workspace, row.Key, dir, true)
	}
	if err != nil {
		log.Printf("could not prune older pre-restore snapshots: %v", err)
	}
	return id, nil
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

// checkpointRows returns every row of a session whose tree must stay
// reachable: the turn checkpoints a client is shown, then the pre-restore
// snapshots it is not.
func (s *State) checkpointRows(sessionKey string) ([]SessionCheckpoint, error) {
	out := []SessionCheckpoint{}
	if s.registry == nil || s.registry.db == nil {
		return out, nil
	}
	for _, kind := range []struct {
		where string
		limit int
	}{{"NOT " + preRestoreRow, maxCheckpointsPerSession}, {preRestoreRow, maxPreRestorePerSession + 1}} {
		rows, err := s.registry.db.Query(
			`SELECT `+checkpointColumns+` FROM session_checkpoints WHERE session = ? AND `+kind.where+` ORDER BY created DESC, rowid DESC LIMIT ?`,
			sessionKey, kind.limit,
		)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var cp SessionCheckpoint
			if err := rows.Scan(&cp.ID, &cp.Session, &cp.Project, &cp.Workspace, &cp.MessageID, &cp.Label, &cp.TreeOID, &cp.Created, &cp.Unfiltered); err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, cp)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// listedCheckpoints drops the pre-restore snapshots, which a client reaches
// only through the ID a restore returned.
func listedCheckpoints(rows []SessionCheckpoint) []SessionCheckpoint {
	out := []SessionCheckpoint{}
	for _, cp := range rows {
		if !strings.HasPrefix(cp.MessageID, preRestoreMessage) {
			out = append(out, cp)
		}
	}
	return out
}

// listCheckpoints returns the turn checkpoints of a session, newest first.
func (s *State) listCheckpoints(sessionKey string) ([]SessionCheckpoint, error) {
	rows, err := s.checkpointRows(sessionKey)
	if err != nil {
		return nil, err
	}
	return listedCheckpoints(rows), nil
}

func validCheckpointID(id string) bool {
	return len(id) == 27 && strings.HasPrefix(id, "cp_") && isHex(id[3:])
}

func checkpointRefs(ctx context.Context, dir, prefix string) (map[string]string, error) {
	return checkpointRefsWithin(ctx, dir, prefix, 64<<10)
}

func checkpointRefsWithin(ctx context.Context, dir, prefix string, limit int) (map[string]string, error) {
	raw, err := readGit(ctx, dir, limit, "for-each-ref", "--format=%(refname) %(objectname)", prefix)
	if err != nil {
		return nil, err
	}
	refs := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if ref, oid, ok := strings.Cut(line, " "); ok && strings.HasPrefix(ref, prefix) && validGitOID(oid) {
			refs[ref] = oid
		}
	}
	return refs, nil
}

// checkpointRefPrefix names the per-worktree refs that keep one session's
// checkpoint trees of one registration from being collected.
func checkpointRefPrefix(project, workspace, key string) string {
	return fmt.Sprintf("refs/worktree/ez-code/checkpoints/%x/", sha256.Sum256([]byte(Root()+"\x00"+project+"\x00"+workspace+"\x00"+key)))
}

// A ref under refs/worktree/ belongs to one checkout, and Git run in another
// checkout of the same repository does not see it: `git gc --prune=now`
// there deletes the trees it holds. Each checkpoint therefore has a second
// ref that every checkout shares. The per-worktree ref stays the one that
// decides: v0.7.1 reads and writes only that one.
//
// A shared ref is seen by `git for-each-ref` and sent by `git push --mirror`.

// checkpointKeepRoot holds the shared refs of this instance.
func checkpointKeepRoot() string {
	sum := sha256.Sum256([]byte(Root()))
	return fmt.Sprintf("refs/ez-code/checkpoints/%x/", sum[:8])
}

// checkpointKeepPrefix names the shared refs of one session's checkpoints.
func checkpointKeepPrefix(project, workspace, key string) string {
	return checkpointKeepRoot() + strings.TrimPrefix(checkpointRefPrefix(project, workspace, key), "refs/worktree/ez-code/checkpoints/")
}

// syncCheckpointRefs makes the protective refs of one session in its
// Workspace's checkout match the session's rows, and reports every row with
// the reason it cannot be restored, if any. It operates only in this
// instance's namespace. All callers serialize the DB snapshot and Git update
// with checkpointMu.
//
// Each row is judged on its own: one that cannot be protected is marked and
// the others are still synced. The returned error concerns the refs only; the
// rows are usable whenever they are not nil.
//
// A row stored under another project or workspace ID comes from an earlier
// registration of the same path, since a session key belongs to one
// directory. With rebind, which requires that project and workspace come from
// the live session row, such a row whose tree is in this repository is moved
// to the current IDs together with its ref. Without it (startup knows only
// the stored owner) such rows are left alone.
func (s *State) syncCheckpointRefs(ctx context.Context, project, workspace, key, dir string, rebind bool) ([]SessionCheckpoint, error) {
	list, err := s.checkpointRows(key)
	if err != nil || len(list) == 0 {
		return list, err
	}
	mark := func(reason string) {
		for i := range list {
			if list[i].Unavailable == "" {
				list[i].Unavailable = reason
			}
		}
	}
	if dir == "" || !checkpointRoot(ctx, dir) {
		mark("등록된 Git 작업 경로를 확인할 수 없어 복원할 수 없습니다")
		return list, nil
	}
	var objects strings.Builder
	var checked []int
	for i, cp := range list {
		// The ID becomes part of a ref name written to `git update-ref`.
		if !validGitOID(cp.TreeOID) || !validCheckpointID(cp.ID) {
			list[i].Unavailable = "체크포인트 정보가 올바르지 않아 복원할 수 없습니다"
			continue
		}
		checked = append(checked, i)
		fmt.Fprintln(&objects, cp.TreeOID)
	}
	var kinds []string
	if len(checked) > 0 {
		raw, err := gitCommandInput(ctx, dir, 16<<10, nil, strings.NewReader(objects.String()), "cat-file", "--batch-check=%(objecttype)")
		// A missing object is reported as "<oid> missing"; split by lines.
		kinds = strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
		if err == nil && len(kinds) != len(checked) {
			err = errors.New("체크포인트 Git 응답을 확인할 수 없습니다")
		}
		if err != nil {
			mark("Git 객체를 확인할 수 없어 복원할 수 없습니다")
			return list, err
		}
	}
	prefix := checkpointRefPrefix(project, workspace, key)
	existing, err := checkpointRefs(ctx, dir, prefix)
	if err != nil {
		return list, err
	}
	keep := checkpointKeepPrefix(project, workspace, key)
	kept, err := checkpointRefs(ctx, dir, keep)
	if err != nil {
		return list, err
	}
	var edits strings.Builder
	var rebound []int
	earlier := map[string]bool{}
	for n, i := range checked {
		cp := list[i]
		foreign := cp.Project != project || cp.Workspace != workspace
		ref := prefix + cp.ID
		old, present := existing[ref]
		// A ref of any row of this session stays. A foreign row can already
		// have its ref here: an earlier re-binding moved the ref and then
		// failed to move the row.
		delete(existing, ref)
		shared, sharing := kept[keep+cp.ID]
		delete(kept, keep+cp.ID)
		if foreign && !rebind {
			list[i].Unavailable = "체크포인트의 작업 경로가 달라 복원할 수 없습니다"
			continue
		}
		if kinds[n] != "tree" {
			list[i].Unavailable = "Git 객체가 없어 복원할 수 없습니다"
			continue
		}
		if present && old != cp.TreeOID {
			list[i].Unavailable = "체크포인트 Git 참조가 변경되어 복원할 수 없습니다"
			continue
		}
		if !present {
			fmt.Fprintf(&edits, "create %s %s\n", ref, cp.TreeOID)
		}
		switch {
		case !sharing:
			fmt.Fprintf(&edits, "create %s %s\n", keep+cp.ID, cp.TreeOID)
		case shared != cp.TreeOID:
			fmt.Fprintf(&edits, "update %s %s %s\n", keep+cp.ID, cp.TreeOID, shared)
		}
		if foreign {
			rebound = append(rebound, i)
			earlier[checkpointRefPrefix(cp.Project, cp.Workspace, key)] = true
			earlier[checkpointKeepPrefix(cp.Project, cp.Workspace, key)] = true
		}
	}
	for _, left := range []map[string]string{existing, kept} {
		for ref, oid := range left {
			fmt.Fprintf(&edits, "delete %s %s\n", ref, oid)
		}
	}
	// The earlier registration's refs live in this same checkout. Only refs
	// seen now are deleted, each with the value it was seen with.
	for old := range earlier {
		refs, err := checkpointRefs(ctx, dir, old)
		if err != nil {
			return list, err
		}
		for ref, oid := range refs {
			fmt.Fprintf(&edits, "delete %s %s\n", ref, oid)
		}
	}
	if edits.Len() > 0 {
		if _, err = gitCommandInput(ctx, dir, 1024, nil, strings.NewReader(edits.String()), "update-ref", "--stdin"); err != nil {
			return list, err
		}
	}
	// The rows move after their refs: a failure here leaves rows that the
	// next sync still recognizes as belonging to the earlier registration.
	if len(rebound) > 0 {
		tx, err := s.registry.db.BeginTx(ctx, nil)
		if err != nil {
			return list, err
		}
		defer tx.Rollback()
		for _, i := range rebound {
			if _, err = tx.Exec("UPDATE session_checkpoints SET project = ?, workspace = ? WHERE id = ? AND session = ?", project, workspace, list[i].ID, key); err != nil {
				return list, err
			}
		}
		if err = tx.Commit(); err != nil {
			return list, err
		}
		for _, i := range rebound {
			list[i].Project, list[i].Workspace = project, workspace
		}
	}
	// A tree of an earlier version holds filtered content for a path that
	// goes through a filter, and no filter runs here to turn it back.
	var filtered *bool
	for i, cp := range list {
		if cp.Unfiltered || cp.Unavailable != "" {
			continue
		}
		if filtered == nil {
			reason, err := gitBlocked(ctx, dir, gitGuard{})
			filtered = new(bool)
			*filtered = reason != "" || err != nil
		}
		if *filtered {
			list[i].Unavailable = checkpointFilteredReason
		}
	}
	return list, nil
}

// sweepCheckpointKeepRefs deletes the shared refs of this instance that no
// row accounts for. An earlier version running after this one removes rows
// and per-worktree refs and does not know the shared ones.
func (s *State) sweepCheckpointKeepRefs(ctx context.Context) error {
	s.mu.Lock()
	var dirs []string
	for _, project := range s.projects {
		for _, ws := range project.Workspaces {
			dirs = append(dirs, ws.Directory)
		}
	}
	s.mu.Unlock()
	s.checkpointMu.Lock()
	defer s.checkpointMu.Unlock()
	rows, err := s.registry.db.QueryContext(ctx, "SELECT project,workspace,session,id FROM session_checkpoints")
	if err != nil {
		return err
	}
	wanted := map[string]bool{}
	for rows.Next() {
		var project, workspace, session, id string
		if err = rows.Scan(&project, &workspace, &session, &id); err != nil {
			rows.Close()
			return err
		}
		wanted[checkpointKeepPrefix(project, workspace, session)+id] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return err
		}
		op, cancel := context.WithTimeout(ctx, checkpointGitTimeout)
		// Linked worktrees share these refs: the first one visited removes
		// them for all. A directory that is no Git checkout has none.
		refs, err := checkpointRefsWithin(op, dir, checkpointKeepRoot(), 8<<20)
		var edits strings.Builder
		for ref, oid := range refs {
			if !wanted[ref] {
				fmt.Fprintf(&edits, "delete %s %s\n", ref, oid)
			}
		}
		if err == nil && edits.Len() > 0 {
			if _, err = gitCommandInput(op, dir, 1024, nil, strings.NewReader(edits.String()), "update-ref", "--stdin"); err != nil {
				log.Printf("could not remove unused checkpoint refs: %v", err)
			}
		}
		cancel()
	}
	return nil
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
			// Startup knows only the stored owner, so nothing is re-bound here.
			_, _ = s.syncCheckpointRefs(op, owner[0], owner[1], owner[2], dir, false)
			s.checkpointMu.Unlock()
			cancel()
		}
	}
	return s.sweepCheckpointKeepRefs(ctx)
}

func (s *State) findCheckpoint(sessionKey, id string) (SessionCheckpoint, error) {
	var cp SessionCheckpoint
	if s.registry == nil || s.registry.db == nil {
		return cp, sql.ErrNoRows
	}
	err := s.registry.db.QueryRow(
		`SELECT `+checkpointColumns+` FROM session_checkpoints WHERE session = ? AND id = ?`,
		sessionKey, id,
	).Scan(&cp.ID, &cp.Session, &cp.Project, &cp.Workspace, &cp.MessageID, &cp.Label, &cp.TreeOID, &cp.Created, &cp.Unfiltered)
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
		// The project lock and checkpointMu are held while Git runs.
		ctx, cancel := context.WithTimeout(r.Context(), checkpointGitTimeout)
		defer cancel()
		s.checkpointMu.Lock()
		list, err := s.syncCheckpointRefs(ctx, row.Project, row.Workspace, key, dir, true)
		s.checkpointMu.Unlock()
		if list == nil {
			http.Error(w, "체크포인트 목록을 읽을 수 없습니다.", http.StatusInternalServerError)
			return
		}
		if err != nil {
			// The rows were read; only their refs could not be brought up to date.
			log.Printf("could not update checkpoint refs: %v", err)
		}
		answer := obj{"checkpoints": s.withFailures(key, listedCheckpoints(list))}
		if mixed := s.mixedRestore(key); mixed != nil {
			answer["restoreFailure"] = mixed
		}
		writeJSON(w, answer)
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

		dir := s.workspaceDir(row.Project, row.Workspace)
		if abs, err := filepath.Abs(dir); dir != "" && err == nil {
			dir = abs
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		// A checkpoint of an earlier registration of this path is re-bound
		// here, so a restore does not depend on an earlier list request.
		s.checkpointMu.Lock()
		known, syncErr := s.syncCheckpointRefs(ctx, row.Project, row.Workspace, key, dir, true)
		cp, err := s.findCheckpoint(key, cpID)
		s.checkpointMu.Unlock()
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "체크포인트 정보를 읽을 수 없습니다.", http.StatusInternalServerError)
			return
		}
		if dir == "" {
			http.Error(w, "워크스페이스 경로를 찾을 수 없습니다.", http.StatusConflict)
			return
		}
		for _, item := range known {
			if item.ID == cp.ID && item.Unavailable != "" {
				http.Error(w, item.Unavailable+".", http.StatusConflict)
				return
			}
		}
		if syncErr != nil {
			// What makes a checkpoint unfit to restore is found at the end
			// of a check that did not get there.
			http.Error(w, "체크포인트 상태를 확인하지 못해 복원하지 않았습니다. 잠시 후 다시 시도하세요.", http.StatusConflict)
			return
		}
		if !cp.Unfiltered {
			// A path that exists only in the tree of an earlier version is
			// not among the files the check above examined.
			if reason, err := gitBlocked(ctx, dir, gitGuard{source: cp.TreeOID}); err != nil || reason != "" {
				http.Error(w, checkpointFilteredReason+".", http.StatusConflict)
				return
			}
		}
		if cp.Project != row.Project || cp.Workspace != row.Workspace {
			http.Error(w, "체크포인트의 작업 경로가 다릅니다.", http.StatusConflict)
			return
		}
		// Nothing in the working tree is replaced before a copy of it exists.
		refused := "현재 작업 경로의 상태를 저장하지 못해 복원하지 않았습니다. Git 상태를 확인한 뒤 다시 시도하세요."
		before, err := captureWorkspaceTreeBefore(ctx, dir, cp.TreeOID)
		if err != nil || before == "" {
			http.Error(w, refused, http.StatusConflict)
			return
		}
		undo, err := s.recordPreRestore(ctx, row, cp, before, dir)
		if err != nil {
			http.Error(w, refused, http.StatusConflict)
			return
		}
		// Turn checkpoints and pre-restore snapshots start from the user's
		// index and so hold tracked files that .gitignore covers; v0.6.1
		// rows do not, and restoring them leaves such files alone.
		includeTracked := strings.HasPrefix(cp.MessageID, "msg_") || strings.HasPrefix(cp.MessageID, preRestoreMessage)
		err = restoreCheckpointTree(ctx, dir, cp.TreeOID, includeTracked)
		if err != nil {
			// Git may have stopped part-way. Put the copy back rather than
			// leave a mixture the client has no ID to undo.
			back, stop := context.WithTimeout(context.WithoutCancel(r.Context()), 15*time.Second)
			reverted := restoreCheckpointTree(back, dir, before, true) == nil
			stop()
			invalidateBranchCache(dir)
			s.emitWorkspaceChanged(cp.Workspace, "files", "git")
			if reverted {
				http.Error(w, "체크포인트로 복원하지 못해 복원 전 상태로 되돌렸습니다: "+err.Error(), http.StatusConflict)
				return
			}
			// Neither state is on disk now. The pre-restore snapshot is
			// reachable only by its ID, so the answer carries it: restoring
			// it is how the user gets their files back.
			log.Printf("checkpoint %s of session %s: restore failed and the working tree could not be put back; pre-restore snapshot %s: %v", cp.ID, key, undo, err)
			s.note("error", "checkpoint.restore", diagEvent{Provider: row.Provider, Session: key, Message: "체크포인트 복원이 실패했고 작업 트리를 되돌리지 못했습니다. 대화 위의 안내로 복원을 취소할 수 있습니다."})
			s.recordMixedRestore(row, cp.ID, undo, err.Error())
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			writeJSON(w, obj{"message": mixedRestoreMessage(undo, err.Error()), "mixed": true, "undo": undo})
			return
		}
		s.clearMixedRestore(key)
		invalidateBranchCache(dir)
		s.emitWorkspaceChanged(cp.Workspace, "files", "git")
		writeJSON(w, obj{"ok": true, "id": cp.ID, "treeOid": cp.TreeOID, "undo": undo})
	})
}
