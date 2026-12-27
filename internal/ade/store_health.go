package ade

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mattn/go-sqlite3"
)

// What the Daemon knows about its own registry file: whether SQLite finds
// it intact, the last write it refused, and the copies made on request.
// Nothing here reads a row of user data.

const (
	storeFile              = "projects.sqlite"
	storeBackupDir         = "store-backups"
	storeBackupKeep        = 7
	defaultAutoBackupHours = 24
)

var storeBackupName = regexp.MustCompile(`^projects-\d{8}T\d{6}Z\.sqlite$`)

type storeHealth struct {
	mu               sync.Mutex
	integrity        string // "checking", "ok", "damaged" or "unreadable"
	findings         int    // lines quick_check reported when damaged
	checkedAt        int64
	failedAt         int64
	failure          string // class of the last refused write
	lastAutoBackupAt int64
	copying          sync.Mutex
}

func configuredAutoBackupHours() int {
	raw := strings.TrimSpace(os.Getenv("EZ_CODE_AUTO_BACKUP_HOURS"))
	if raw == "" {
		return defaultAutoBackupHours
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return defaultAutoBackupHours
	}
	return n
}

// storeFailure names the kind of SQLite error without its text, which can
// hold a path.
func storeFailure(err error) string {
	var sqlite sqlite3.Error
	if !errors.As(err, &sqlite) {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return "timeout"
		}
		return "other"
	}
	switch sqlite.Code {
	case sqlite3.ErrFull:
		return "full"
	case sqlite3.ErrReadonly:
		return "readonly"
	case sqlite3.ErrBusy, sqlite3.ErrLocked:
		return "busy"
	case sqlite3.ErrIoErr:
		return "io"
	case sqlite3.ErrCorrupt, sqlite3.ErrNotADB:
		return "corrupt"
	}
	return "other"
}

// writeRefused records that the store did not take a write. The activity
// watermark is written before every change, so its failures are where a
// store that stopped taking writes shows first.
func (h *storeHealth) writeRefused(err error) {
	h.mu.Lock()
	h.failedAt, h.failure = time.Now().UnixMilli(), storeFailure(err)
	h.mu.Unlock()
}

// checkStore asks SQLite whether the registry file is intact. It reads the
// whole file, so the Daemon starts first and this follows; a damaged file
// does not keep the Daemon from starting, since seeing what is wrong and
// stopping work both need it running. A later check leaves the earlier
// result in place until it has its own.
func (s *State) checkStore(ctx context.Context) {
	h := s.store
	h.mu.Lock()
	if h.checkedAt == 0 {
		h.integrity = "checking"
	}
	h.mu.Unlock()
	state, findings := "ok", 0
	rows, err := s.registry.db.QueryContext(ctx, "PRAGMA quick_check(64)")
	if err == nil {
		for rows.Next() {
			var line string
			if err = rows.Scan(&line); err != nil {
				break
			}
			if line != "ok" {
				findings++
			}
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
	}
	switch {
	case ctx.Err() != nil:
		return
	case err != nil:
		state = "unreadable"
		if storeFailure(err) == "corrupt" {
			state = "damaged"
		}
	case findings > 0:
		state = "damaged"
	}
	h.mu.Lock()
	changed := h.integrity != state
	h.integrity, h.findings, h.checkedAt = state, findings, time.Now().UnixMilli()
	h.mu.Unlock()
	if state != "ok" && changed {
		s.note("error", "store.damaged", diagEvent{Message: "저장소 무결성 검사에서 문제가 나왔습니다. 진단 화면에서 백업을 만들고 최근 백업으로 복구하는 방법을 확인하세요."})
	}
}

// keepStore looks after the registry for as long as the Daemon runs, which
// is weeks: after start and then once a day it checks the file and, when the
// check found nothing, drops what is no longer needed. Nothing is deleted
// from a file SQLite has doubts about. Tables that hold the user's own
// records (usage, schedules, the search index of sessions that still exist)
// are not touched; what goes with a session is removed when the session is
// (session_purge.go).
func (s *State) keepStore(ctx context.Context) {
	every := time.NewTicker(24 * time.Hour)
	defer every.Stop()
	first := true
	for {
		s.upkeepStore(ctx)
		if ctx.Err() == nil && s.store.intact() {
			// On startup of a brand-new instance (no prior backups yet), wait
			// for the scheduled daily tick instead of creating a surprise t=0
			// copy. Once backups exist, an overdue daily backup runs right away.
			if !first || len(storeBackups(Root())) > 0 {
				s.maybeAutoBackup(ctx, time.Now())
			}
		}
		first = false
		select {
		case <-ctx.Done():
			return
		case <-every.C:
		}
	}
}

// upkeepStore is one pass of keepStore.
func (s *State) upkeepStore(ctx context.Context) {
	s.checkStore(ctx)
	if !s.store.intact() {
		return
	}
	dropped, err := pruneReceipts(ctx, s.registry.db, time.Now())
	switch {
	case ctx.Err() != nil:
	case err != nil:
		s.note("warn", "store.upkeep", diagEvent{Message: "오래된 전송 기록을 정리하지 못했습니다 (" + storeFailure(err) + ")."})
	case dropped > 0:
		log.Printf("store upkeep: dropped %d settled prompt receipts older than %d days", dropped, int(receiptKeep.Hours()/24))
	}
	// Best-effort WAL checkpoint and incremental freelist reclaim while intact.
	if ctx.Err() == nil {
		_, _ = s.registry.db.ExecContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)")
		_, _ = s.registry.db.ExecContext(ctx, "PRAGMA incremental_vacuum(64)")
	}
}

func (s *State) maybeAutoBackup(ctx context.Context, now time.Time) {
	hours := configuredAutoBackupHours()
	if hours <= 0 {
		return
	}
	root := Root()
	// Skip when the registry file does not exist on disk (e.g. in-memory test DB).
	if _, err := os.Stat(filepath.Join(root, storeFile)); err != nil {
		return
	}
	backups := storeBackups(root)
	interval := time.Duration(hours) * time.Hour
	if len(backups) > 0 && now.Sub(time.UnixMilli(backups[0].At)) < interval {
		return
	}
	made, err := s.backupStore(ctx)
	if err != nil {
		if ctx.Err() == nil && !errors.Is(err, errStoreBackupBusy) {
			s.note("warn", "store.auto-backup", diagEvent{Message: "자동 저장소 백업을 만들지 못했습니다 (" + storeFailure(err) + ")."})
		}
		return
	}
	s.store.mu.Lock()
	s.store.lastAutoBackupAt = made.At
	s.store.mu.Unlock()
	log.Printf("store upkeep: created verified automatic backup %s (%d bytes)", made.Name, made.Size)
}

func (h *storeHealth) intact() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.integrity == "ok"
}

type storeBackup struct {
	Name string `json:"name"`
	At   int64  `json:"at"`
	Size int64  `json:"size"`
}

func storeBackups(root string) []storeBackup {
	out := []storeBackup{}
	entries, err := os.ReadDir(filepath.Join(root, storeBackupDir))
	if err != nil {
		return out
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || !storeBackupName.MatchString(entry.Name()) {
			continue
		}
		out = append(out, storeBackup{Name: entry.Name(), At: info.ModTime().UnixMilli(), Size: info.Size()})
	}
	// The name carries the time it was made at.
	slices.SortFunc(out, func(a, b storeBackup) int { return strings.Compare(b.Name, a.Name) })
	return out
}

// storeStatus is the store section of the diagnostics answer: sizes,
// times, counts and fixed words only.
func (s *State) storeStatus() obj {
	root := Root()
	out := obj{
		"backups":         storeBackups(root),
		"backupKeep":      storeBackupKeep,
		"autoBackupHours": configuredAutoBackupHours(),
	}
	if info, err := os.Stat(filepath.Join(root, storeFile)); err == nil {
		out["size"] = info.Size()
	}
	if info, err := os.Stat(filepath.Join(root, storeFile+"-wal")); err == nil {
		out["walSize"] = info.Size()
	}
	var disk syscall.Statfs_t
	if syscall.Statfs(root, &disk) == nil {
		out["free"] = int64(disk.Bavail) * int64(disk.Bsize)
	}
	h := s.store
	h.mu.Lock()
	integrity := obj{"state": h.integrity}
	if h.checkedAt != 0 {
		integrity["checkedAt"] = h.checkedAt
	}
	if h.findings != 0 {
		integrity["findings"] = h.findings
	}
	out["integrity"] = integrity
	if h.failedAt != 0 {
		out["writeRefused"] = obj{"at": h.failedAt, "kind": h.failure}
	}
	if h.lastAutoBackupAt != 0 {
		out["lastAutoBackupAt"] = h.lastAutoBackupAt
	}
	h.mu.Unlock()
	return out
}

var errStoreBackupBusy = errors.New("다른 백업을 만드는 중입니다.")

// backupStore writes a copy of the registry next to it and keeps the
// newest few. VACUUM INTO reads one consistent snapshot while requests go
// on, and the copy is checked before it takes its name: a file under
// store-backups is one SQLite read back whole. It follows that a registry
// SQLite cannot read whole cannot be copied this way; the backups made
// before the damage are what recovery starts from.
func (s *State) backupStore(ctx context.Context) (storeBackup, error) {
	h := s.store
	if !h.copying.TryLock() {
		return storeBackup{}, errStoreBackupBusy
	}
	defer h.copying.Unlock()
	root := Root()
	dir := filepath.Join(root, storeBackupDir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return storeBackup{}, err
	}
	name := "projects-" + time.Now().UTC().Format("20060102T150405Z") + ".sqlite"
	final := filepath.Join(dir, name)
	if _, err := os.Lstat(final); err == nil {
		return storeBackup{}, errStoreBackupBusy
	}
	partial := final + ".partial"
	_ = os.Remove(partial)
	// VACUUM INTO accepts an existing empty file, so the copy never exists
	// with a wider mode than its owner's.
	file, err := os.OpenFile(partial, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return storeBackup{}, err
	}
	file.Close()
	defer os.Remove(partial)
	if _, err := s.registry.db.ExecContext(ctx, "VACUUM INTO ?", partial); err != nil {
		return storeBackup{}, err
	}
	if err := verifyStoreCopy(ctx, partial); err != nil {
		return storeBackup{}, err
	}
	if err := os.Rename(partial, final); err != nil {
		return storeBackup{}, err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
	backups := storeBackups(root)
	for _, old := range backups[min(len(backups), storeBackupKeep):] {
		_ = os.Remove(filepath.Join(dir, old.Name))
	}
	for _, made := range backups {
		if made.Name == name {
			return made, nil
		}
	}
	return storeBackup{}, errors.New("backup vanished")
}

var errStoreCopyDamaged = errors.New("백업 사본의 무결성 검사에 실패했습니다.")

func verifyStoreCopy(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite3", sqliteFileURI(path, url.Values{"mode": {"ro"}}))
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check(1)").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return errStoreCopyDamaged
	}
	return nil
}

// storeRoutes are the two requests behind the diagnostics screen's backup
// control. Making a copy changes nothing in the registry, so admission lets
// it through without counting it as activity (see storeCopyRequest).
func (s *State) storeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/diagnostics/store/backups", func(w http.ResponseWriter, r *http.Request) {
		made, err := s.backupStore(r.Context())
		switch {
		case errors.Is(err, errStoreBackupBusy):
			http.Error(w, err.Error(), http.StatusConflict)
		case errors.Is(err, errStoreCopyDamaged):
			s.note("error", "store.backup-failed", diagEvent{Message: err.Error()})
			http.Error(w, err.Error(), http.StatusInternalServerError)
		case err != nil:
			kind := storeFailure(err)
			s.note("error", "store.backup-failed", diagEvent{Message: "저장소 백업을 만들지 못했습니다 (" + kind + ")."})
			http.Error(w, "저장소 백업을 만들지 못했습니다. 디스크 여유 공간과 저장소 상태를 확인하세요.", http.StatusInternalServerError)
		default:
			s.note("info", "store.backup", diagEvent{Message: "저장소 백업을 만들었습니다."})
			writeJSON(w, made)
		}
	})
	mux.HandleFunc("GET /api/diagnostics/store/backups/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if !storeBackupName.MatchString(name) {
			http.NotFound(w, r)
			return
		}
		path := filepath.Join(Root(), storeBackupDir, name)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		file, err := os.Open(path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer file.Close()
		w.Header().Set("Content-Type", "application/vnd.sqlite3")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		w.Header().Set("Cache-Control", "no-store")
		http.ServeContent(w, r, "", info.ModTime(), file)
	})
}

func storeCopyRequest(next http.Handler, r *http.Request) bool {
	return routePattern(next, r) == "POST /api/diagnostics/store/backups"
}
