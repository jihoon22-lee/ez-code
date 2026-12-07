package ade

import (
	"database/sql"
	"net/url"
)

// sqliteDSN builds a file URI with connection-level pragmas so every pooled
// connection inherits WAL, NORMAL sync, busy_timeout, foreign_keys, and
// immediate write transactions for parallel WAL reads without SQLITE_BUSY.
func sqliteDSN(path string) string {
	q := url.Values{
		"_journal_mode": {"WAL"},
		"_synchronous":  {"NORMAL"},
		"_busy_timeout": {"5000"},
		"_foreign_keys": {"ON"},
		"_txlock":       {"immediate"},
	}
	return "file:" + path + "?" + q.Encode()
}

// configureSQLite applies WAL journaling, NORMAL synchronous mode, busy_timeout,
// and foreign_keys enforcement on every SQLite database opened by ez-code.
func configureSQLite(db *sql.DB, maxOpen int) error {
	if maxOpen > 0 {
		db.SetMaxOpenConns(maxOpen)
		if maxOpen > 1 {
			db.SetMaxIdleConns(maxOpen)
		}
	}
	pragmas := []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA busy_timeout=5000",
		"PRAGMA foreign_keys=ON",
	}
	for _, stmt := range pragmas {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}
