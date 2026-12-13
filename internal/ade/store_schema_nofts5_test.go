//go:build !sqlite_fts5

package ade

// storeHasFTS5 is what this build is expected to declare: without the
// sqlite_fts5 tag SQLite has no FTS5 module, so the registry has no
// message_search_terms and its terms are marked stale.
const storeHasFTS5 = false
