package ade

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"
)

// storeFixture is a Daemon state over a registry made the way a Daemon
// makes one, in a root of its own.
func storeFixture(t *testing.T) (*State, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	registry, _, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { registry.db.Close() })
	s := newState()
	s.registry = registry
	return s, root
}

func TestTheStoreCheckFindsAnIntactRegistry(t *testing.T) {
	s, root := storeFixture(t)
	if got := s.storeStatus()["integrity"].(obj)["state"]; got != "" {
		t.Fatalf("integrity before any check = %q", got)
	}
	s.checkStore(context.Background())
	status := s.storeStatus()
	integrity := status["integrity"].(obj)
	if integrity["state"] != "ok" || integrity["checkedAt"] == nil || integrity["findings"] != nil {
		t.Fatalf("integrity = %v", integrity)
	}
	if size, _ := status["size"].(int64); size <= 0 {
		t.Errorf("size = %v", status["size"])
	}
	if free, _ := status["free"].(int64); free <= 0 {
		t.Errorf("free = %v", status["free"])
	}
	if status["writeRefused"] != nil {
		t.Errorf("writeRefused = %v with no refused write", status["writeRefused"])
	}
	if events := s.diag.recent(16); len(events) != 0 {
		t.Errorf("an intact store left %d diagnostic events", len(events))
	}
	// The answer is sizes, times and fixed words: no location on this host.
	encoded, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), root) || strings.Contains(string(encoded), "/") {
		t.Errorf("the store status names a path: %s", encoded)
	}
}

// damagedRegistry is a registry file with a run of pages overwritten, away
// from its header and schema, opened again. The receipts table lies behind
// the overwritten pages and can still be read.
func damagedRegistry(t *testing.T, root string) *sql.DB {
	t.Helper()
	path := filepath.Join(root, storeFile)
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("CREATE TABLE filler(id INTEGER PRIMARY KEY, body TEXT); CREATE INDEX filler_body ON filler(body)"); err != nil {
		t.Fatal(err)
	}
	for i := range 400 {
		if _, err = db.Exec("INSERT INTO filler(body) VALUES(?)", strings.Repeat(string(rune('a'+i%26)), 300)); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-receiptKeep - time.Hour).UnixMilli()
	if _, err = db.Exec(`CREATE TABLE prompt_receipts(request_id TEXT PRIMARY KEY, binding TEXT NOT NULL, body_hash TEXT NOT NULL,
		message_id TEXT NOT NULL UNIQUE, status TEXT NOT NULL, created INTEGER NOT NULL DEFAULT 0);
		INSERT INTO prompt_receipts VALUES('old','b','h','msg_old','accepted',?)`, old); err != nil {
		t.Fatal(err)
	}
	var pageSize, pages int64
	if err = db.QueryRow("PRAGMA page_size").Scan(&pageSize); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow("PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if pages < 12 {
		t.Fatalf("the fixture has %d pages", pages)
	}
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Pages 4 to 9, of the filler table and its index.
	if _, err = file.WriteAt(bytes.Repeat([]byte{0xA5}, int(6*pageSize)), 3*pageSize); err != nil {
		t.Fatal(err)
	}
	file.Close()
	if db, err = sql.Open("sqlite3", path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// A registry whose pages no longer hold what SQLite wrote there is reported,
// and the Daemon that reads it keeps answering.
func TestTheStoreCheckReportsADamagedRegistry(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	db := damagedRegistry(t, root)
	s := newState()
	s.registry = &projectRegistry{db: db}
	s.checkStore(context.Background())
	integrity := s.storeStatus()["integrity"].(obj)
	if integrity["state"] != "damaged" {
		t.Fatalf("integrity = %v", integrity)
	}
	events := s.diag.recent(16)
	if len(events) != 1 || events[0].Code != "store.damaged" || events[0].Level != "error" {
		t.Fatalf("diagnostic events = %+v", events)
	}
	if strings.Contains(events[0].Message, root) {
		t.Errorf("the event names a path: %s", events[0].Message)
	}
	// A copy is made by reading the registry whole, so one cannot be made
	// from this file; what the attempt leaves is no file with a backup's name.
	if made, err := s.backupStore(context.Background()); err == nil {
		t.Fatalf("a backup of a damaged registry succeeded: %+v", made)
	} else if storeFailure(err) != "corrupt" {
		t.Errorf("the backup failed as %q (%v), want corrupt", storeFailure(err), err)
	}
	if names := backupNames(t, root); len(names) != 0 {
		t.Errorf("store-backups holds %v after a failed copy", names)
	}
}

func TestStoreFailuresAreNamedByKind(t *testing.T) {
	for code, want := range map[sqlite3.ErrNo]string{
		sqlite3.ErrFull:     "full",
		sqlite3.ErrReadonly: "readonly",
		sqlite3.ErrBusy:     "busy",
		sqlite3.ErrLocked:   "busy",
		sqlite3.ErrIoErr:    "io",
		sqlite3.ErrCorrupt:  "corrupt",
		sqlite3.ErrNotADB:   "corrupt",
		sqlite3.ErrPerm:     "other",
	} {
		if got := storeFailure(sqlite3.Error{Code: code}); got != want {
			t.Errorf("code %d = %q, want %q", code, got, want)
		}
	}
	if got := storeFailure(context.DeadlineExceeded); got != "timeout" {
		t.Errorf("a deadline = %q", got)
	}
	if got := storeFailure(errors.New("/home/someone/projects.sqlite: gone")); got != "other" {
		t.Errorf("an unknown error = %q", got)
	}
}

// The watermark write in front of every change is where a store that stopped
// taking writes shows first; the status carries when and what kind, and a
// later write that succeeds does not erase the record.
func TestARefusedWriteShowsInTheStoreStatus(t *testing.T) {
	s, _ := storeFixture(t)
	admission, err := openReleaseAdmission(s.registry.db)
	if err != nil {
		t.Fatal(err)
	}
	admission.refused = s.store.writeRefused
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/projects", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	handler := admission.wrap(mux)
	send := func() int {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("POST", "/api/projects", strings.NewReader("{}")))
		return rec.Code
	}
	if got := send(); got != http.StatusNoContent {
		t.Fatalf("a request to a writable store: %d", got)
	}
	if s.storeStatus()["writeRefused"] != nil {
		t.Fatal("a refused write is recorded before any was refused")
	}
	before := time.Now().UnixMilli()
	restore := refuseWrites(t, s.registry.db)
	if got := send(); got != http.StatusServiceUnavailable {
		t.Fatalf("a request to an unwritable store: %d", got)
	}
	refused, _ := s.storeStatus()["writeRefused"].(obj)
	if refused["kind"] != "readonly" || refused["at"].(int64) < before {
		t.Fatalf("writeRefused = %v", refused)
	}
	restore()
	if got := send(); got != http.StatusNoContent {
		t.Fatalf("a request after the store recovered: %d", got)
	}
	if again, _ := s.storeStatus()["writeRefused"].(obj); again["at"] != refused["at"] {
		t.Errorf("writeRefused = %v after a write succeeded, want it kept as %v", again, refused)
	}
}

func backupNames(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, storeBackupDir))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// A backup is a whole SQLite file only its owner can read, holding what the
// registry held when it was made.
func TestAStoreBackupIsAVerifiedPrivateCopy(t *testing.T) {
	s, root := storeFixture(t)
	if _, err := s.registry.db.Exec("CREATE TABLE backup_probe(word TEXT); INSERT INTO backup_probe VALUES('kept')"); err != nil {
		t.Fatal(err)
	}
	made, err := s.backupStore(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !storeBackupName.MatchString(made.Name) || made.Size <= 0 || made.At == 0 {
		t.Fatalf("backup = %+v", made)
	}
	if names := backupNames(t, root); len(names) != 1 || names[0] != made.Name {
		t.Fatalf("store-backups holds %v", names)
	}
	dir, err := os.Stat(filepath.Join(root, storeBackupDir))
	if err != nil {
		t.Fatal(err)
	}
	if dir.Mode().Perm() != 0700 {
		t.Errorf("store-backups mode = %o", dir.Mode().Perm())
	}
	path := filepath.Join(root, storeBackupDir, made.Name)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("backup mode = %o", info.Mode().Perm())
	}
	copied, err := sql.Open("sqlite3", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer copied.Close()
	var word string
	if err = copied.QueryRow("SELECT word FROM backup_probe").Scan(&word); err != nil || word != "kept" {
		t.Fatalf("the copy holds %q, %v", word, err)
	}
	var version, live int
	if err = copied.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err = s.registry.db.QueryRow("PRAGMA user_version").Scan(&live); err != nil {
		t.Fatal(err)
	}
	if version != live {
		t.Errorf("the copy's user_version = %d, the registry's = %d", version, live)
	}
	// The registry itself went on as it was.
	if _, err = s.registry.db.Exec("INSERT INTO backup_probe VALUES('after')"); err != nil {
		t.Fatalf("a write after the backup: %v", err)
	}
	status := s.storeStatus()
	if listed := status["backups"].([]storeBackup); len(listed) != 1 || listed[0] != made {
		t.Errorf("status lists %v, want %v", listed, made)
	}
}

// Only the newest few stay, and only files this code made are counted or
// removed.
func TestStoreBackupsKeepTheNewestFew(t *testing.T) {
	s, root := storeFixture(t)
	dir := filepath.Join(root, storeBackupDir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	old := []string{
		"projects-20200101T000000Z.sqlite",
		"projects-20200102T000000Z.sqlite",
		"projects-20200103T000000Z.sqlite",
		"projects-20200104T000000Z.sqlite",
		"projects-20200105T000000Z.sqlite",
		"projects-20200106T000000Z.sqlite",
		"projects-20200107T000000Z.sqlite",
	}
	other := []string{"notes.txt", "projects-20200101T000000Z.sqlite.partial", "projects-latest.sqlite"}
	for _, name := range append(append([]string{}, old...), other...) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	made, err := s.backupStore(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	listed := storeBackups(root)
	want := []string{made.Name, old[6], old[5], old[4], old[3], old[2], old[1]}
	if len(listed) != len(want) {
		t.Fatalf("backups = %+v, want %v", listed, want)
	}
	for i, name := range want {
		if listed[i].Name != name {
			t.Fatalf("backups = %+v, want %v", listed, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, old[0])); !os.IsNotExist(err) {
		t.Errorf("the oldest backup is still there: %v", err)
	}
	for _, name := range other {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s, which is not a backup, was touched: %v", name, err)
		}
	}
}

// A copy that cannot be made leaves no file with a backup's name, and the
// ones already there stay.
func TestAFailedStoreBackupLeavesNothingBehind(t *testing.T) {
	s, root := storeFixture(t)
	first, err := s.backupStore(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// A name of its own: backups are named to the second.
	clock := time.Now()
	for time.Now().Unix() == clock.Unix() {
		time.Sleep(20 * time.Millisecond)
	}
	if _, err = s.backupStore(ctx); err == nil {
		t.Fatal("a backup with its request gone succeeded")
	}
	if names := backupNames(t, root); len(names) != 1 || names[0] != first.Name {
		t.Fatalf("store-backups holds %v after a failed copy", names)
	}
	if !s.store.copying.TryLock() {
		t.Fatal("a failed backup still holds the copy lock")
	}
	s.store.copying.Unlock()
}

func TestAStoreCopyThatDoesNotReadBackIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "copy.sqlite")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("CREATE TABLE filler(id INTEGER PRIMARY KEY, body TEXT); CREATE INDEX filler_body ON filler(body)"); err != nil {
		t.Fatal(err)
	}
	for i := range 400 {
		if _, err = db.Exec("INSERT INTO filler(body) VALUES(?)", strings.Repeat(string(rune('a'+i%26)), 300)); err != nil {
			t.Fatal(err)
		}
	}
	var pageSize int64
	if err = db.QueryRow("PRAGMA page_size").Scan(&pageSize); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if err = verifyStoreCopy(context.Background(), path); err != nil {
		t.Fatalf("an intact copy: %v", err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.WriteAt(bytes.Repeat([]byte{0xA5}, int(6*pageSize)), 3*pageSize); err != nil {
		t.Fatal(err)
	}
	file.Close()
	if err = verifyStoreCopy(context.Background(), path); err == nil {
		t.Fatal("a copy with overwritten pages passed the check")
	}
}

// The two requests behind the diagnostics screen: making a copy is not
// counted as a change, an update's freeze still refuses it, and a download
// serves only a file this code made under its own name.
func TestStoreBackupRequests(t *testing.T) {
	s, root := storeFixture(t)
	admission, err := openReleaseAdmission(s.registry.db)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /ipc/update/admission", admission.change)
	s.storeRoutes(mux)
	handler := admission.wrap(mux)
	send := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}
	rec := send("POST", "/api/diagnostics/store/backups", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("make a backup: %d %s", rec.Code, rec.Body)
	}
	var made storeBackup
	if err = json.Unmarshal(rec.Body.Bytes(), &made); err != nil || !storeBackupName.MatchString(made.Name) {
		t.Fatalf("answer = %s (%v)", rec.Body, err)
	}
	if got := admission.watermark.Load(); got != 0 {
		t.Errorf("a backup moved the activity watermark to %d", got)
	}
	if events := s.diag.recent(16); len(events) != 1 || events[0].Code != "store.backup" {
		t.Errorf("diagnostic events = %+v", events)
	}

	rec = send("GET", "/api/diagnostics/store/backups/"+made.Name, "")
	onDisk, err := os.ReadFile(filepath.Join(root, storeBackupDir, made.Name))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), onDisk) {
		t.Fatalf("download: %d, %d bytes, want %d", rec.Code, rec.Body.Len(), len(onDisk))
	}
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="`+made.Name+`"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}

	// Things next to the backups, and the registry above them, are not served.
	dir := filepath.Join(root, storeBackupDir)
	if err = os.WriteFile(filepath.Join(dir, "notes.sqlite"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	linked := "projects-20200101T000000Z.sqlite"
	if err = os.Symlink(filepath.Join(root, storeFile), filepath.Join(dir, linked)); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(dir, "projects-20200102T000000Z.sqlite"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"notes.sqlite",
		linked,
		"projects-20200102T000000Z.sqlite",
		"projects-20200103T000000Z.sqlite",
		made.Name + ".partial",
		"..%2Fprojects.sqlite",
		"%2E%2E%2F" + storeFile,
	} {
		if rec = send("GET", "/api/diagnostics/store/backups/"+name, ""); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d, want 404", name, rec.Code)
		}
	}
	if listed := storeBackups(root); len(listed) != 1 || listed[0].Name != made.Name {
		t.Errorf("listed backups = %+v", listed)
	}

	token := strings.Repeat("a", 64)
	if rec = send("POST", "/ipc/update/admission", `{"action":"freeze","token":"`+token+`"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("freeze: %d", rec.Code)
	}
	if rec = send("POST", "/api/diagnostics/store/backups", ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("a backup during an update: %d, want 503", rec.Code)
	}
}

// Settled receipts go after their time; one still to be decided never does.
// A row written the way v0.8.1 writes it (after a rollback, or before the
// upgrade) has no time and ages from when this release first saw it.
func TestSettledReceiptsAreDroppedAfterTheirTime(t *testing.T) {
	s, _ := storeFixture(t)
	db := s.registry.db
	ctx := context.Background()
	now := time.Now()
	old := now.Add(-receiptKeep - time.Hour).UnixMilli()
	recent := now.Add(-receiptKeep + time.Hour).UnixMilli()
	for _, row := range []struct {
		id, status string
		created    int64
	}{
		{"old-accepted", "accepted", old},
		{"old-rejected", "rejected", old},
		{"old-uncertain", "uncertain", old},
		{"recent-accepted", "accepted", recent},
	} {
		if _, err := db.Exec("INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status,created) VALUES(?,?,?,?,?,?)",
			row.id, "binding", "hash", "msg_"+row.id, row.status, row.created); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status) VALUES(?,?,?,?,'accepted')",
		"v081-accepted", "binding", "hash", "msg_v081-accepted"); err != nil {
		t.Fatalf("the statement v0.8.1 writes a receipt with: %v", err)
	}
	left := func() string {
		t.Helper()
		rows, err := db.Query("SELECT request_id FROM prompt_receipts ORDER BY request_id")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		return strings.Join(ids, " ")
	}
	dropped, err := pruneReceipts(ctx, db, now)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := left(), "old-uncertain recent-accepted v081-accepted"; dropped != 2 || got != want {
		t.Fatalf("dropped %d, left %q, want 2 and %q", dropped, got, want)
	}
	var stamped int64
	if err = db.QueryRow("SELECT created FROM prompt_receipts WHERE request_id='v081-accepted'").Scan(&stamped); err != nil || stamped != now.UnixMilli() {
		t.Fatalf("the row without a time was stamped %d (%v), want %d", stamped, err, now.UnixMilli())
	}
	// A second pass at the same moment changes nothing.
	if dropped, err = pruneReceipts(ctx, db, now); err != nil || dropped != 0 {
		t.Fatalf("a second pass dropped %d (%v)", dropped, err)
	}
	later := now.Add(receiptKeep + time.Minute)
	if dropped, err = pruneReceipts(ctx, db, later); err != nil {
		t.Fatal(err)
	}
	if got, want := left(), "old-uncertain"; dropped != 2 || got != want {
		t.Fatalf("after the time passed: dropped %d, left %q, want 2 and %q", dropped, got, want)
	}
}

// The upkeep pass runs when the Daemon starts, after the check, and ends
// with the Daemon.
func TestStoreUpkeepRunsAtStartAndStopsWithTheDaemon(t *testing.T) {
	s, _ := storeFixture(t)
	old := time.Now().Add(-receiptKeep - time.Hour).UnixMilli()
	if _, err := s.registry.db.Exec("INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status,created) VALUES('old','b','h','msg_old','accepted',?)", old); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.keepStore(ctx) }()
	for wait := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var n int
		if err := s.registry.db.QueryRow("SELECT count(*) FROM prompt_receipts").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		if time.Now().After(wait) {
			t.Fatal("the old receipt is still there")
		}
	}
	if state := s.storeStatus()["integrity"].(obj)["state"]; state != "ok" {
		t.Fatalf("integrity after the upkeep pass = %v", state)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("upkeep went on after the Daemon's context ended")
	}
}

// Nothing is deleted from a registry the check has doubts about, and the
// doubt is reported once, not on every pass.
func TestStoreUpkeepLeavesADamagedRegistryAlone(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	s := newState()
	s.registry = &projectRegistry{db: damagedRegistry(t, root)}
	for range 2 {
		s.upkeepStore(context.Background())
	}
	if state := s.storeStatus()["integrity"].(obj)["state"]; state != "damaged" {
		t.Fatalf("integrity = %v", state)
	}
	var n int
	if err := s.registry.db.QueryRow("SELECT count(*) FROM prompt_receipts").Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d receipts left in a damaged registry (%v), want the old one kept", n, err)
	}
	if events := s.diag.recent(16); len(events) != 1 || events[0].Code != "store.damaged" {
		t.Fatalf("diagnostic events after two passes = %+v", events)
	}
}
