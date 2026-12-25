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

func (idx *messageSearchIndex) writeMessages(tx *sql.Tx, row Session, msgs []historyMessage, reset bool) error {
	if len(msgs) == 0 {
		return nil
	}
	upsertStmt, err := tx.Prepare(`INSERT INTO session_messages_index(session,message_id,project,title,role,body,updated)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(session,message_id) DO UPDATE SET
		project=excluded.project,title=excluded.title,role=excluded.role,body=excluded.body,updated=excluded.updated
		WHERE project!=excluded.project OR title!=excluded.title OR role!=excluded.role OR body!=excluded.body OR updated!=excluded.updated`)
	if err != nil {
		return err
	}
	defer upsertStmt.Close()
	var ftsStmt *sql.Stmt
	if idx.useFTS && !reset {
		ftsStmt, err = tx.Prepare(`INSERT OR REPLACE INTO message_search_terms(rowid,title,body)
			SELECT rowid,title,body FROM session_messages_index WHERE session=? AND message_id=?`)
		if err != nil {
			return err
		}
		defer ftsStmt.Close()
	}
	storedKey := row.storedKey()
	now := time.Now().UnixMilli()
	for _, m := range msgs {
		if m.ID == "" {
			continue
		}
		text := strings.TrimSpace(m.Text)
		// Cap characters, not bytes. Most messages fit without a copy.
		if len(text) > searchMessageLimit {
			chars := 0
			for offset := range text {
				if chars == searchMessageLimit {
					text = text[:offset]
					break
				}
				chars++
			}
		}
		msgUpdated := m.Completed
		if msgUpdated <= 0 {
			msgUpdated = m.Created
		}
		if msgUpdated <= 0 {
			msgUpdated = row.Updated
		}
		if msgUpdated <= 0 {
			msgUpdated = now
		}
		result, err := upsertStmt.Exec(storedKey, m.ID, row.Project, row.Title, m.Role, text, msgUpdated)
		if err != nil {
			return err
		}
		if ftsStmt == nil {
			continue
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if changed != 0 {
			if _, err = ftsStmt.Exec(storedKey, m.ID); err != nil {
				return err
			}
		}
	}
	if reset && idx.useFTS {
		// The previous page and its terms were removed in this transaction.
		// Index each final row once, even if a Native page repeated an ID.
		_, err = tx.Exec(`INSERT OR REPLACE INTO message_search_terms(rowid,title,body)
			SELECT rowid,title,body FROM session_messages_index WHERE session=?`, storedKey)
		return err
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
		for _, word := range strings.Fields(lowerQ) {
			if idx := strings.Index(lowerClean, word); idx >= 0 && (pos < 0 || idx < pos) {
				pos = idx
			}
		}
	}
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
	allowed, err := json.Marshal(owners)
	if err != nil {
		return nil, 0, err
	}
	// Share the encoding across the coverage, FTS and substring queries
	// within this request. Recompute visibility on every request.
	const visible = `json_each(CAST(? AS TEXT)) j JOIN message_index_progress p
		ON p.session=j.key AND p.owner=j.value`
	var complete int
	err = idx.db.QueryRowContext(ctx, "SELECT count(*) FROM "+visible+" WHERE p.complete=1", allowed).Scan(&complete)
	if err != nil {
		return nil, 0, err
	}
	seen := map[string]bool{}
	var out []messageSearchHit
	collect := func(querySQL string, args ...any) error {
		rows, err := idx.db.QueryContext(ctx, querySQL, args...)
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
	// Walk each visible session newest first with its existing ordering
	// index. Stop on the first matching row, with message ID as the tie
	// breaker. Only those representatives enter the global ranking.
	bySession := func(filter string, args ...any) error {
		sqlText := `SELECT hit.session,hit.project,hit.title,hit.body FROM ` + visible + `
			JOIN session_messages_index hit ON hit.rowid=(
				SELECT m.rowid FROM session_messages_index m INDEXED BY idx_session_messages_order
				WHERE m.session=p.session AND ` + filter + `
				ORDER BY m.updated DESC,m.message_id LIMIT 1
			) ORDER BY hit.updated DESC,hit.session LIMIT ?`
		values := append([]any{allowed}, args...)
		// Leave room for sessions already collected by the FTS query.
		return collect(sqlText, append(values, limit+len(seen))...)
	}
	if words := strings.Fields(query); idx.useFTS && len(words) > 0 {
		var terms []string
		for _, w := range words {
			terms = append(terms, `"`+strings.ReplaceAll(w, `"`, `""`)+`"*`)
		}
		match := strings.Join(terms, " AND ")
		// A sparse match is cheaper to look up by row ID than by probing
		// every visible session. The bounded probe only chooses a plan. Both
		// statements apply MATCH and ownership again, even after a write.
		var many bool
		const probe = `SELECT EXISTS(SELECT 1 FROM message_search_terms WHERE message_search_terms MATCH ? LIMIT 1 OFFSET 32)`
		if err := idx.db.QueryRowContext(ctx, probe, match).Scan(&many); err != nil {
			return nil, 0, err
		}
		if many {
			const fullText = `m.rowid IN (SELECT rowid FROM message_search_terms WHERE message_search_terms MATCH ?)`
			err = bySession(fullText, match)
		} else {
			// Order the few rows directly. The collector picks the first of
			// each session and stops once it has enough distinct sessions.
			const few = `SELECT m.session,m.project,m.title,m.body FROM session_messages_index m
				JOIN message_search_terms ON message_search_terms.rowid=m.rowid
				WHERE message_search_terms MATCH ? AND m.session IN (SELECT p.session FROM ` + visible + `)
				ORDER BY m.updated DESC,m.session,m.message_id`
			err = collect(few, match, allowed)
		}
		if err != nil {
			return nil, 0, err
		}
	}
	if len(out) < limit {
		// Substrings can start in the middle of a token (e.g. Korean compound
		// suffixes or code identifiers). Match each query word independently
		// across body + title, and ask SQL for enough rows to cover already-seen
		// FTS sessions without under-returning.
		words := strings.Fields(strings.ToLower(query))
		if len(words) == 0 {
			words = []string{strings.ToLower(query)}
		}
		if len(words) > 6 {
			words = words[:6]
		}
		var conds []string
		var subArgs []any
		for _, w := range words {
			// lower() only folds ASCII letters. For mixed words first
			// require the longest unchanged part literally, so we do not
			// lowercase a whole message to rule out a missing identifier.
			switch fixed := literalPart(w); {
			case fixed == w:
				conds = append(conds, "(instr(m.body,?)>0 OR instr(m.title,?)>0)")
				subArgs = append(subArgs, w, w)
			case len(fixed) >= 3:
				conds = append(conds, `((instr(m.body,?)>0 AND instr(lower(m.body),?)>0)
					OR (instr(m.title,?)>0 AND instr(lower(m.title),?)>0))`)
				subArgs = append(subArgs, fixed, w, fixed, w)
			default:
				conds = append(conds, "(instr(lower(m.body),?)>0 OR instr(lower(m.title),?)>0)")
				subArgs = append(subArgs, w, w)
			}
		}
		if err := bySession(strings.Join(conds, " AND "), subArgs...); err != nil {
			return nil, 0, err
		}
	}
	return out, complete, nil
}

// literalPart returns the longest stretch of a lowercased search word
// that cannot have changed under SQLite's built-in lower().
func literalPart(word string) string {
	var best string
	start := 0
	for i, r := range word {
		if r >= 'a' && r <= 'z' {
			if i-start > len(best) {
				best = word[start:i]
			}
			start = i + 1
		}
	}
	if len(word)-start > len(best) {
		best = word[start:]
	}
	return best
}
