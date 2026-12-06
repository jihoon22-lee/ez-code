package ade

import "database/sql"

// configureSQLite applies WAL journaling, NORMAL synchronous mode, busy_timeout,
// and foreign_keys enforcement on every SQLite database opened by ez-code.
func configureSQLite(db *sql.DB, maxOpen int) error {
	if maxOpen > 0 {
		db.SetMaxOpenConns(maxOpen)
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
