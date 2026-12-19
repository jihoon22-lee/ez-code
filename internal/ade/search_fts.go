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
	collect := func(fts bool, predicate string, args ...any) error {
		from, scope, with := "session_messages_index m", "json_each(?)", ""
		if fts {
			// MATCH drives this join one hit at a time. Parse the visibility
			// map once so SQLite can index it instead of scanning json_each
			// for every hit. The substring plan already starts at the map.
			from += " JOIN message_search_terms ON message_search_terms.rowid=m.rowid"
			with = "allowed(key,value) AS MATERIALIZED (SELECT key,value FROM json_each(?)), "
			scope = "allowed"
		}
		// Rank only IDs and timestamps. In a long thread most matching
		// bodies are neither returned nor needed in the sort buffer.
		sqlText := `WITH ` + with + `ranked AS (
			SELECT m.rowid AS rid,m.session,m.updated,
			row_number() OVER (PARTITION BY m.session ORDER BY m.updated DESC,m.message_id) AS n
			FROM ` + from + `
			JOIN message_index_progress p ON p.session=m.session
			JOIN ` + scope + ` scope ON scope.key=p.session AND scope.value=p.owner
			WHERE ` + predicate + `)
			SELECT m.session,m.project,m.title,m.body FROM ranked r
			JOIN session_messages_index m ON m.rowid=r.rid
			WHERE r.n=1 ORDER BY r.updated DESC,r.session LIMIT ?`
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
		if err := collect(true, "message_search_terms MATCH ?", strings.Join(terms, " AND ")); err != nil {
			return nil, err
		}
	}
	if len(out) < limit {
		q := strings.ToLower(query)
		if err := collect(false, "instr(lower(m.body),?)>0 OR instr(lower(m.title),?)>0", q, q); err != nil {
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
