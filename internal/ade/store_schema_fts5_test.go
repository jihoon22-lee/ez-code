//go:build sqlite_fts5

package ade

// storeHasFTS5 is what this build is expected to declare: the release build
// has the sqlite_fts5 tag, and with it message_search_terms.
const storeHasFTS5 = true
