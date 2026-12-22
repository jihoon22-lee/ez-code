package ade

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"strings"
)

// sqliteFileURI builds an escaped SQLite file URI so paths containing ?, #, or %
// never corrupt the filename or drop connection pragmas.
func sqliteFileURI(path string, params url.Values) string {
	escaped := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(path)
	if len(params) == 0 {
		return "file:" + escaped
	}
	return "file:" + escaped + "?" + params.Encode()
}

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
	return sqliteFileURI(path, q)
}

// preparePrivateSQLite makes sure a database exists owner-only before SQLite
// opens it. SQLite creates a missing database 0644 minus the umask, and gives
// its -wal and -shm files the mode of the database, so creating the main file
// 0600 first keeps all three private whatever umask the process runs with.
func preparePrivateSQLite(path string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		info, err := os.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() && info.Mode().Perm()&0o077 != 0 {
			if err := os.Chmod(name, 0o600); err != nil {
				return err
			}
		}
	}
	return nil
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
