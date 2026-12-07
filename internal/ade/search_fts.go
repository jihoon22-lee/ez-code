package ade

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

type messageSearchHit struct {
	Session string `json:"session"`
	Project string `json:"project"`
	Title   string `json:"title,omitempty"`
	Snippet string `json:"snippet"`
}

type messageSearchIndex struct {
	db     *sql.DB
	useFTS bool
}

func initMessageSearchIndex(db *sql.DB) (*messageSearchIndex, error) {
	if db == nil {
		return nil, nil
	}
	// Always keep a standard normalized table (compatible with every SQLite build + v0.5.0 rollback)
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS session_messages_index (
			session TEXT NOT NULL,
			message_id TEXT NOT NULL,
			project TEXT NOT NULL,
			title TEXT NOT NULL DEFAULT '',
			role TEXT NOT NULL DEFAULT '',
			body TEXT NOT NULL DEFAULT '',
			updated INTEGER NOT NULL,
			PRIMARY KEY (session, message_id)
		);
		CREATE INDEX IF NOT EXISTS idx_session_messages_updated ON session_messages_index(updated DESC);
		CREATE TABLE IF NOT EXISTS message_search_backend(
			id INTEGER PRIMARY KEY CHECK(id=1), terms_current INTEGER NOT NULL DEFAULT 0
		);
		INSERT OR IGNORE INTO message_search_backend(id) VALUES(1);
		CREATE TABLE IF NOT EXISTS message_index_progress(
			session TEXT PRIMARY KEY, owner TEXT NOT NULL, updated INTEGER NOT NULL,
			cursor TEXT NOT NULL, anchor TEXT NOT NULL, newest TEXT NOT NULL,
			stop_at TEXT NOT NULL, complete INTEGER NOT NULL
		);
	`)
	if err != nil {
		return nil, err
	}
	idx := &messageSearchIndex{db: db}
	if err := db.QueryRow("SELECT EXISTS (SELECT 1 FROM pragma_module_list WHERE name='fts5')").Scan(&idx.useFTS); err != nil {
		return nil, err
	}
	if !idx.useFTS {
		_, err := db.Exec("UPDATE message_search_backend SET terms_current=0 WHERE id=1 AND terms_current<>0")
		return idx, err
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("CREATE VIRTUAL TABLE IF NOT EXISTS message_search_terms USING fts5(title,body,tokenize='unicode61')"); err != nil {
		return nil, err
	}
	var current bool
	if err = tx.QueryRow("SELECT terms_current FROM message_search_backend WHERE id=1").Scan(&current); err != nil {
		return nil, err
	}
	if !current {
		// Rebuild once when moving from an untagged or previous release.
		// Both tables use the same rowid for indexed lookups and replacements.
		if _, err = tx.Exec(`DELETE FROM message_search_terms;
			INSERT INTO message_search_terms(rowid,title,body) SELECT rowid,title,body FROM session_messages_index;
			UPDATE message_search_backend SET terms_current=1 WHERE id=1`); err != nil {
			return nil, err
		}
	}
	return idx, tx.Commit()
}

const searchMessageLimit = 4000

func (idx *messageSearchIndex) writeMessages(tx *sql.Tx, row Session, msgs []historyMessage) error {
	now := time.Now().UnixMilli()
	for _, m := range msgs {
		if m.ID == "" {
			continue
		}
		text := strings.TrimSpace(m.Text)
		if runes := []rune(text); len(runes) > searchMessageLimit {
			text = string(runes[:searchMessageLimit])
		}
		result, err := tx.Exec(`INSERT INTO session_messages_index(session,message_id,project,title,role,body,updated)
			VALUES(?,?,?,?,?,?,?) ON CONFLICT(session,message_id) DO UPDATE SET
			project=excluded.project,title=excluded.title,role=excluded.role,body=excluded.body,updated=excluded.updated
			WHERE project!=excluded.project OR title!=excluded.title OR role!=excluded.role OR body!=excluded.body`,
			row.Key, m.ID, row.Project, row.Title, m.Role, text, now)
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if idx.useFTS && changed != 0 {
			if _, err = tx.Exec(`INSERT OR REPLACE INTO message_search_terms(rowid,title,body)
				SELECT rowid,title,body FROM session_messages_index WHERE session=? AND message_id=?`, row.Key, m.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func makeExcerpt(body, query string) string {
	clean := strings.Join(strings.Fields(body), " ")
	runes := []rune(clean)
	if len(runes) <= 120 {
		return clean
	}
	lowerClean := strings.ToLower(clean)
	lowerQ := strings.ToLower(strings.TrimSpace(query))
	pos := strings.Index(lowerClean, lowerQ)
	if pos < 0 {
		return string(runes[:120]) + "…"
	}
	// Convert byte offset to rune offset cleanly
	runePos := len([]rune(lowerClean[:pos]))
	start := max(0, runePos-35)
	end := min(len(runes), start+120)
	prefix := ""
	if start > 0 {
		prefix = "…"
	}
	suffix := ""
	if end < len(runes) {
		suffix = "…"
	}
	return prefix + string(runes[start:end]) + suffix
}

// Filter to visible ownership before selecting one representative per session.
func (idx *messageSearchIndex) search(ctx context.Context, query string, limit int, owners map[string]string) ([]messageSearchHit, error) {
	if len(owners) == 0 || len([]rune(query)) < 2 {
		return nil, nil
	}
	allowed, err := json.Marshal(owners)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []messageSearchHit
	collect := func(from, predicate string, args ...any) error {
		sqlText := `WITH ranked AS (
			SELECT m.session,m.project,m.title,m.body,m.updated,
			row_number() OVER (PARTITION BY m.session ORDER BY m.updated DESC,m.message_id) AS n
			FROM ` + from + `
			JOIN message_index_progress p ON p.session=m.session
			JOIN json_each(?) scope ON scope.key=p.session AND scope.value=p.owner
			WHERE ` + predicate + `)
			SELECT session,project,title,body FROM ranked WHERE n=1 ORDER BY updated DESC,session LIMIT ?`
		values := append([]any{string(allowed)}, args...)
		rows, err := idx.db.QueryContext(ctx, sqlText, append(values, limit)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var hit messageSearchHit
			var body string
			if err := rows.Scan(&hit.Session, &hit.Project, &hit.Title, &body); err != nil {
				return err
			}
			if seen[hit.Session] {
				continue
			}
			seen[hit.Session] = true
			hit.Snippet = makeExcerpt(body, query)
			out = append(out, hit)
			if len(out) == limit {
				break
			}
		}
		return rows.Err()
	}
	if idx.useFTS && len(strings.Fields(query)) > 0 {
		var terms []string
		for _, w := range strings.Fields(query) {
			terms = append(terms, `"`+strings.ReplaceAll(w, `"`, `""`)+`"*`)
		}
		if err := collect("session_messages_index m JOIN message_search_terms ON message_search_terms.rowid=m.rowid", "message_search_terms MATCH ?", strings.Join(terms, " AND ")); err != nil {
			return nil, err
		}
	}
	if len(out) < limit {
		q := strings.ToLower(query)
		if err := collect("session_messages_index m", "instr(lower(m.body),?)>0 OR instr(lower(m.title),?)>0", q, q); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (idx *messageSearchIndex) coverage(ctx context.Context, owners map[string]string) (int, error) {
	if len(owners) == 0 {
		return 0, nil
	}
	data, err := json.Marshal(owners)
	if err != nil {
		return 0, err
	}
	var n int
	err = idx.db.QueryRowContext(ctx, `SELECT count(*) FROM message_index_progress p JOIN json_each(?) j
		ON p.session=j.key AND p.owner=j.value WHERE p.complete=1`, string(data)).Scan(&n)
	return n, err
}
