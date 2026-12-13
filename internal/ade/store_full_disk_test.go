package ade

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestStoppingWorksOnAFullDisk is the stop path against the real thing: a
// registry on a filesystem with no room left, where SQLite itself refuses
// the write. A test cannot make such a filesystem, so it is given one:
// EZ_CODE_TEST_FULL_DISK names an empty directory on a small filesystem of
// its own (CI mounts a tmpfs of a few megabytes). The other tests of this
// file's subject stand in for it with a connection that accepts queries only.
func TestStoppingWorksOnAFullDisk(t *testing.T) {
	dir := os.Getenv("EZ_CODE_TEST_FULL_DISK")
	if dir == "" {
		t.Skip("EZ_CODE_TEST_FULL_DISK names no small filesystem")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("%s must be an empty directory (%d entries, %v)", dir, len(entries), err)
	}
	var disk syscall.Statfs_t
	if err := syscall.Statfs(dir, &disk); err != nil {
		t.Fatal(err)
	}
	if size := int64(disk.Blocks) * int64(disk.Bsize); size > 64<<20 {
		t.Fatalf("%s is on a filesystem of %d bytes; filling it is not this test's to do", dir, size)
	}
	t.Cleanup(func() {
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			_ = os.RemoveAll(filepath.Join(dir, entry.Name()))
		}
	})
	t.Setenv("EZ_CODE_INSTANCE_ROOT", dir)
	h := newStopHarnessAt(t, dir, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/session/ses_a/interrupt" {
			t.Errorf("unexpected Native call %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	db := h.s.registry.db
	if rec := h.post("/api/projects", "{}"); rec.Code != http.StatusNoContent {
		t.Fatalf("a change with room on the disk: %d %s", rec.Code, rec.Body)
	}
	before := storedWatermark(t, db)
	// An emptied write-ahead log has no frames to reuse, so the next write
	// has to grow a file.
	if _, err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	ballast, err := os.Create(filepath.Join(dir, "ballast"))
	if err != nil {
		t.Fatal(err)
	}
	defer ballast.Close()
	for _, size := range []int{1 << 16, 1 << 12, 1 << 9, 1} {
		chunk := make([]byte, size)
		for {
			if _, err := ballast.Write(chunk); err != nil {
				if !errors.Is(err, syscall.ENOSPC) {
					t.Fatalf("filling the disk: %v", err)
				}
				break
			}
		}
	}

	if rec := h.post("/api/projects", "{}"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("a change on a full disk: %d %s, want 503", rec.Code, rec.Body)
	}
	if rec := h.post("/api/sessions/p~ses_a/interrupt", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("an interrupt on a full disk: %d %s", rec.Code, rec.Body)
	}
	h.sent(t, "POST /api/session/ses_a/interrupt")
	if got := storedWatermark(t, db); got != before {
		t.Fatalf("watermark on disk moved from %d to %d on a full disk", before, got)
	}
	status := h.s.storeStatus()
	refused, _ := status["writeRefused"].(obj)
	if refused["kind"] != "full" {
		t.Errorf("the refused write is reported as %v, want full", refused["kind"])
	}
	if free, _ := status["free"].(int64); free >= 1<<12 {
		t.Errorf("free space is reported as %d bytes on a full disk", free)
	}
	// A backup needs room too, and says so the same way.
	if _, err := h.s.backupStore(t.Context()); err == nil {
		t.Error("a backup was made on a full disk")
	} else if kind := storeFailure(err); kind != "full" && !errors.Is(err, syscall.ENOSPC) {
		t.Errorf("the backup failed as %q (%v)", kind, err)
	}
	if names, _ := filepath.Glob(filepath.Join(dir, storeBackupDir, "*")); len(names) != 0 {
		t.Errorf("a failed backup left %v", names)
	}

	// Room again: changes pass and everything counted meanwhile is written.
	if err := ballast.Truncate(0); err != nil {
		t.Fatal(err)
	}
	if rec := h.post("/api/projects", "{}"); rec.Code != http.StatusNoContent {
		t.Fatalf("a change after room was made: %d %s", rec.Code, rec.Body)
	}
	if got, want := storedWatermark(t, db), before+3; got != want {
		t.Errorf("watermark on disk = %d after room was made, want %d", got, want)
	}
}
