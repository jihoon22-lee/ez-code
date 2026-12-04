package ade

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestManaged225PendingBackgroundOwnership(t *testing.T) {
	p := &Provider{upstream: true, pid: os.Getpid(), jobSupport: new(atomic.Int32), Config: Config{Management: "managed", Protocol: "v2", Version: "2.2.5", Profile: t.TempDir()}}
	p.jobSupport.Store(-1)
	dir := filepath.Join(p.Profile, "data", "opencode")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(dir, "opencode.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE job(session_id TEXT, child_session_id TEXT); INSERT INTO job VALUES('source','child')"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if p.managed225JobsIdle(ctx, "source") || p.managed225JobsIdle(ctx, "child") || !p.managed225JobsIdle(ctx, "idle") {
		t.Fatal("pending ownership mismatch")
	}
	p.Management = "external"
	if p.managed225JobsIdle(ctx, "idle") {
		t.Fatal("unmanaged database accepted")
	}
	p.Management = "managed"
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if p.managed225JobsIdle(ctx, "idle") {
		t.Fatal("database without live Native owner accepted")
	}
}
