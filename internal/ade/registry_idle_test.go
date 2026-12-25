package ade

import (
	"database/sql"
	"testing"
	"testing/synctest"
	"time"
)

func TestRegistryRetiresOnlyUnusedConnections(t *testing.T) {
	root := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		reg, _, err := openProjects(root, "")
		if err != nil {
			t.Fatal(err)
		}
		db := reg.db
		defer db.Close()
		if _, err := db.Exec("CREATE TABLE idle_probe(n INTEGER)"); err != nil {
			t.Fatal(err)
		}
		if db.Stats().MaxOpenConnections != 8 {
			t.Fatal("parallel reader limit changed")
		}
		readers := make([]*sql.Conn, 8)
		for i := range readers {
			readers[i], err = db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
		}
		tx, err := readers[0].BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.Exec("INSERT INTO idle_probe VALUES(42)"); err != nil {
			t.Fatal(err)
		}
		for _, c := range readers[1:] {
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		time.Sleep(registryIdleTime / 2)
		if s := db.Stats(); s.Idle != 7 || s.InUse != 1 {
			t.Fatalf("recent connections not reusable: %+v", s)
		}
		time.Sleep(2 * registryIdleTime)
		synctest.Wait()
		if s := db.Stats(); s.Idle != 0 || s.InUse != 1 || s.MaxIdleTimeClosed < 7 {
			t.Fatalf("idle readers not retired: %+v", s)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if err := readers[0].Close(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		time.Sleep(2 * registryIdleTime)
		synctest.Wait()
		if s := db.Stats(); s.OpenConnections != 0 {
			t.Fatalf("last connection not retired: %+v", s)
		}
		// No open handle remains. A new connection must read the committed
		// row and carry the registry's connection-local settings.
		for query, want := range map[string]string{
			"SELECT n FROM idle_probe": "42",
			"PRAGMA journal_mode":      "wal",
			"PRAGMA foreign_keys":      "1",
			"PRAGMA synchronous":       "1",
			"PRAGMA busy_timeout":      "5000",
		} {
			var got string
			if err := db.QueryRow(query).Scan(&got); err != nil || got != want {
				t.Fatalf("%s returned %q, %v", query, got, err)
			}
		}
	})
}
