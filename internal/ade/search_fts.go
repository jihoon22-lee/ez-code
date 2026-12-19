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
	// applyStoreSchema has brought up the index and, when this build has
	// FTS5, its terms.
	idx := &messageSearchIndex{db: db}
	if err := db.QueryRow("SELECT EXISTS (SELECT 1 FROM pragma_module_list WHERE name='fts5')").Scan(&idx.useFTS); err != nil {
		return nil, err
	}
	return idx, nil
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
			row.storedKey(), m.ID, row.Project, row.Title, m.Role, text, now)
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if idx.useFTS && changed != 0 {
			if _, err = tx.Exec(`INSERT OR REPLACE INTO message_search_terms(rowid,title,body)
				SELECT rowid,title,body FROM session_messages_index WHERE session=? AND message_id=?`, row.storedKey(), m.ID); err != nil {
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

// search returns one representative per visible session and the number of
// visible sessions whose indexing is complete. Partial histories are searchable.
func (idx *messageSearchIndex) search(ctx context.Context, query string, limit int, owners map[string]string) ([]messageSearchHit, int, error) {
	if len(owners) == 0 || len([]rune(query)) < 2 {
		return nil, 0, nil
	}
	data, err := json.Marshal(owners)
	if err != nil {
		return nil, 0, err
	}
	// Share the encoding across the coverage, FTS and substring queries
	// within this request. Recompute visibility on every request.
	const visible = `json_each(?) j JOIN message_index_progress p
		ON p.session=j.key AND p.owner=j.value`
	allowed := string(data)
	var complete int
	err = idx.db.QueryRowContext(ctx, "SELECT count(*) FROM "+visible+" WHERE p.complete=1", allowed).Scan(&complete)
	if err != nil {
		return nil, 0, err
	}
	seen := map[string]bool{}
	var out []messageSearchHit
	collect := func(source string, args ...any) error {
		// Rank only IDs and timestamps. In a long thread most matching
		// bodies are neither returned nor needed in the sort buffer.
		sqlText := `WITH ranked AS (
			SELECT m.rowid AS rid,m.session,m.updated,
			row_number() OVER (PARTITION BY m.session ORDER BY m.updated DESC,m.message_id) AS n
			FROM ` + source + `)
			SELECT m.session,m.project,m.title,m.body FROM ranked r
			JOIN session_messages_index m ON m.rowid=r.rid
			WHERE r.n=1 ORDER BY r.updated DESC,r.session LIMIT ?`
		rows, err := idx.db.QueryContext(ctx, sqlText, append(args, limit)...)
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
	if words := strings.Fields(query); idx.useFTS && len(words) > 0 {
		var terms []string
		for _, w := range words {
			terms = append(terms, `"`+strings.ReplaceAll(w, `"`, `""`)+`"*`)
		}
		// MATCH drives this join one hit at a time. SQLite builds the
		// uncorrelated IN list once, checking each session's owner once.
		const fullText = `session_messages_index m
			JOIN message_search_terms ON message_search_terms.rowid=m.rowid
			WHERE message_search_terms MATCH ?
			AND m.session IN (SELECT p.session FROM ` + visible + `)`
		if err := collect(fullText, strings.Join(terms, " AND "), allowed); err != nil {
			return nil, 0, err
		}
	}
	if len(out) < limit {
		// Substrings can start in the middle of a token. Start this
		// scan at the visible sessions and use the session index.
		const substring = visible + ` JOIN session_messages_index m ON m.session=p.session
			WHERE instr(lower(m.body),?)>0 OR instr(lower(m.title),?)>0`
		q := strings.ToLower(query)
		if err := collect(substring, allowed, q, q); err != nil {
			return nil, 0, err
		}
	}
	return out, complete, nil
}
