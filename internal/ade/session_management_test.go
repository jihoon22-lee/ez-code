package ade

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestArchiveRestoresOnlyTheSameWorkspaceAndSession(t *testing.T) {
	file := filepath.Join(t.TempDir(), "registry.sqlite")
	open := func() *State {
		db, err := sql.Open("sqlite3", file)
		if err != nil {
			t.Fatal(err)
		}
		applyTestStoreSchema(t, db)
		s := newState()
		s.registry = &projectRegistry{db: db}
		if err := s.loadArchives(); err != nil {
			t.Fatal(err)
		}
		return s
	}
	row := Session{Key: "provider~id", Project: "A", Workspace: "first"}
	before := open()
	before.sessions[row.Key] = row
	if err := before.archiveSession(context.Background(), row, true); err != nil {
		t.Fatal(err)
	}
	before.registry.db.Close()
	after := open()
	defer after.registry.db.Close()
	if !after.archives[archiveKey{row.Project, row.Workspace, row.Key}] || after.archives[archiveKey{row.Project, "second", row.Key}] {
		t.Fatal("stored archive crossed scope")
	}
	after.sessions[row.Key] = row
	if err := after.archiveSession(context.Background(), row, false); err != nil {
		t.Fatal(err)
	}
	again := open()
	defer again.registry.db.Close()
	if len(again.archives) != 0 {
		t.Fatal("restored session remained archived")
	}
}
