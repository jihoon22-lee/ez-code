package ade

import (
	"database/sql"
	"strings"
	"sync"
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
	mu     sync.Mutex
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
	`)
	if err != nil {
		return nil, err
	}
	idx := &messageSearchIndex{db: db}
	// Probe FTS5 support; activate FTS5 virtual table if compiled into SQLite.
	if _, ftsErr := db.Exec(`
		CREATE VIRTUAL TABLE IF NOT EXISTS session_messages_fts USING fts5(
			session UNINDEXED,
			message_id UNINDEXED,
			project UNINDEXED,
			title,
			body,
			tokenize='unicode61'
		);
	`); ftsErr == nil {
		idx.useFTS = true
	}
	return idx, nil
}

func (idx *messageSearchIndex) indexMessages(sessionKey, projectID, sessionTitle string, msgs []Message) {
	if idx == nil || idx.db == nil || sessionKey == "" || len(msgs) == 0 {
		return
	}
	now := time.Now().UnixMilli()
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()

	for _, m := range msgs {
		if m.ID == "" {
			continue
		}
		text := strings.TrimSpace(m.Text)
		if text == "" {
			continue
		}
		// Bound stored text per message to keep index lean and fast
		if runes := []rune(text); len(runes) > 4000 {
			text = string(runes[:4000])
		}
		_, _ = tx.Exec(
			`INSERT INTO session_messages_index(session, message_id, project, title, role, body, updated)
			 VALUES(?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(session, message_id) DO UPDATE SET
			   project=excluded.project,
			   title=excluded.title,
			   body=excluded.body,
			   updated=excluded.updated`,
			sessionKey, m.ID, projectID, sessionTitle, m.Role, text, now,
		)
		if idx.useFTS {
			_, _ = tx.Exec(`DELETE FROM session_messages_fts WHERE session = ? AND message_id = ?`, sessionKey, m.ID)
			_, _ = tx.Exec(
				`INSERT INTO session_messages_fts(session, message_id, project, title, body) VALUES(?, ?, ?, ?, ?)`,
				sessionKey, m.ID, projectID, sessionTitle, text,
			)
		}
	}
	_ = tx.Commit()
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

func (idx *messageSearchIndex) search(query string, limit int) []messageSearchHit {
	if idx == nil || idx.db == nil {
		return nil
	}
	q := strings.TrimSpace(query)
	if len([]rune(q)) < 2 {
		return nil
	}
	if limit <= 0 || limit > 30 {
		limit = 12
	}

	seen := map[string]bool{}
	out := make([]messageSearchHit, 0, limit)

	if idx.useFTS {
		// Quote each word safely for FTS5 prefix matching
		words := strings.Fields(q)
		terms := make([]string, 0, len(words))
		for _, w := range words {
			escaped := strings.ReplaceAll(w, `"`, `""`)
			terms = append(terms, `"`+escaped+`"*`)
		}
		ftsQuery := strings.Join(terms, " AND ")
		rows, err := idx.db.Query(
			`SELECT session, project, title, body FROM session_messages_fts
			 WHERE session_messages_fts MATCH ? LIMIT ?`,
			ftsQuery, limit*2,
		)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var hit messageSearchHit
				var body string
				if rows.Scan(&hit.Session, &hit.Project, &hit.Title, &body) != nil {
					continue
				}
				if seen[hit.Session] {
					continue
				}
				seen[hit.Session] = true
				hit.Snippet = makeExcerpt(body, q)
				out = append(out, hit)
				if len(out) >= limit {
					return out
				}
			}
		}
	}

	// Fallback or substring match (handles Korean substrings when FTS5 unicode61 tokenizes by whitespace)
	if len(out) < limit {
		pattern := "%" + strings.ToLower(q) + "%"
		rows, err := idx.db.Query(
			`SELECT session, project, title, body FROM session_messages_index
			 WHERE lower(body) LIKE ? OR lower(title) LIKE ?
			 ORDER BY updated DESC LIMIT ?`,
			pattern, pattern, limit*2,
		)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var hit messageSearchHit
				var body string
				if rows.Scan(&hit.Session, &hit.Project, &hit.Title, &body) != nil {
					continue
				}
				if seen[hit.Session] {
					continue
				}
				seen[hit.Session] = true
				hit.Snippet = makeExcerpt(body, q)
				out = append(out, hit)
				if len(out) >= limit {
					return out
				}
			}
		}
	}
	return out
}
