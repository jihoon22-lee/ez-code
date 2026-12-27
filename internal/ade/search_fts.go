package ade

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type messageSearchHit struct {
	Session   string `json:"session"`
	Project   string `json:"project"`
	Provider  string `json:"provider,omitempty"`
	MessageID string `json:"messageId,omitempty"`
	Title     string `json:"title,omitempty"`
	Snippet   string `json:"snippet"`
	Updated   int64  `json:"updated,omitempty"`
}

type messageSearchFilter struct {
	Project  string
	Provider string
	From     int64
	To       int64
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

const (
	searchMessageLimit      = 4000
	searchMessageMaxBytes   = 128 << 10
	searchChunkOverlapRunes = 64
	searchMaxOverflowChunks = 32
)

// splitMessageForIndex returns the primary 4,000-rune prefix (for
// session_messages_index, keeping rollback compatibility) and any overflow
// chunks up to 128 KiB (for session_message_chunks) with a small rune overlap
// so search phrases crossing a 4,000-rune boundary are never missed.
func splitMessageForIndex(text string) (head string, overflow []string) {
	text = strings.TrimSpace(text)
	if len(text) > searchMessageMaxBytes {
		cut := searchMessageMaxBytes
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut]
	}
	// Fast path: ASCII or short UTF-8 message fits in chunk 0 without rune slice.
	if len(text) <= searchMessageLimit {
		return text, nil
	}
	runes := []rune(text)
	if len(runes) <= searchMessageLimit {
		return text, nil
	}
	head = string(runes[:searchMessageLimit])
	step := searchMessageLimit - searchChunkOverlapRunes
	for start := step; start < len(runes) && len(overflow) < searchMaxOverflowChunks; start += step {
		end := min(len(runes), start+searchMessageLimit)
		overflow = append(overflow, string(runes[start:end]))
		if end == len(runes) {
			break
		}
	}
	return head, overflow
}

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

	var chunkUpsert, chunkFTS, chunkPrune, chunkPruneFTS *sql.Stmt
	ensureChunkStmts := func() error {
		if chunkUpsert != nil {
			return nil
		}
		var prepErr error
		chunkUpsert, prepErr = tx.Prepare(`INSERT INTO session_message_chunks(session,message_id,chunk_index,project,provider,title,role,body,updated)
			VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(session,message_id,chunk_index) DO UPDATE SET
			project=excluded.project,provider=excluded.provider,title=excluded.title,role=excluded.role,body=excluded.body,updated=excluded.updated
			WHERE project!=excluded.project OR provider!=excluded.provider OR title!=excluded.title OR role!=excluded.role OR body!=excluded.body OR updated!=excluded.updated`)
		if prepErr != nil {
			return prepErr
		}
		if idx.useFTS && !reset {
			chunkFTS, prepErr = tx.Prepare(`INSERT OR REPLACE INTO message_chunks_fts(rowid,title,body)
				SELECT rowid,title,body FROM session_message_chunks WHERE session=? AND message_id=? AND chunk_index=?`)
			if prepErr != nil {
				return prepErr
			}
		}
		if !reset {
			chunkPrune, prepErr = tx.Prepare(`DELETE FROM session_message_chunks WHERE session=? AND message_id=? AND chunk_index>?`)
			if prepErr != nil {
				return prepErr
			}
			if idx.useFTS {
				chunkPruneFTS, prepErr = tx.Prepare(`DELETE FROM message_chunks_fts WHERE rowid IN (SELECT rowid FROM session_message_chunks WHERE session=? AND message_id=? AND chunk_index>?)`)
				if prepErr != nil {
					return prepErr
				}
			}
		}
		return nil
	}
	defer func() {
		if chunkUpsert != nil {
			chunkUpsert.Close()
		}
		if chunkFTS != nil {
			chunkFTS.Close()
		}
		if chunkPrune != nil {
			chunkPrune.Close()
		}
		if chunkPruneFTS != nil {
			chunkPruneFTS.Close()
		}
	}()

	storedKey := row.storedKey()
	now := time.Now().UnixMilli()
	wroteOverflow := false
	for _, m := range msgs {
		if m.ID == "" {
			continue
		}
		head, overflow := splitMessageForIndex(m.Text)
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
		result, err := upsertStmt.Exec(storedKey, m.ID, row.Project, row.Title, m.Role, head, msgUpdated)
		if err != nil {
			return err
		}
		changed := int64(0)
		if !reset {
			changed, err = result.RowsAffected()
			if err != nil {
				return err
			}
			if ftsStmt != nil && changed != 0 {
				if _, err = ftsStmt.Exec(storedKey, m.ID); err != nil {
					return err
				}
			}
		}
		if len(overflow) > 0 {
			wroteOverflow = true
			if err = ensureChunkStmts(); err != nil {
				return err
			}
			for i, chunkBody := range overflow {
				chunkIdx := i + 1
				res, err := chunkUpsert.Exec(storedKey, m.ID, chunkIdx, row.Project, row.Provider, row.Title, m.Role, chunkBody, msgUpdated)
				if err != nil {
					return err
				}
				if chunkFTS != nil {
					if n, _ := res.RowsAffected(); n != 0 {
						if _, err = chunkFTS.Exec(storedKey, m.ID, chunkIdx); err != nil {
							return err
						}
					}
				}
			}
			if chunkPruneFTS != nil {
				if _, err = chunkPruneFTS.Exec(storedKey, m.ID, len(overflow)); err != nil {
					return err
				}
			}
			if chunkPrune != nil {
				if _, err = chunkPrune.Exec(storedKey, m.ID, len(overflow)); err != nil {
					return err
				}
			}
		} else if !reset && changed != 0 {
			// A previously long message may have been edited shorter; prune any stale chunks.
			if err = ensureChunkStmts(); err != nil {
				return err
			}
			if chunkPruneFTS != nil {
				if _, err = chunkPruneFTS.Exec(storedKey, m.ID, 0); err != nil {
					return err
				}
			}
			if chunkPrune != nil {
				if _, err = chunkPrune.Exec(storedKey, m.ID, 0); err != nil {
					return err
				}
			}
		}
	}
	if reset && idx.useFTS {
		// The previous page and its terms were removed in this transaction.
		// Index each final row once, even if a Native page repeated an ID.
		if _, err = tx.Exec(`INSERT OR REPLACE INTO message_search_terms(rowid,title,body)
			SELECT rowid,title,body FROM session_messages_index WHERE session=?`, storedKey); err != nil {
			return err
		}
		if wroteOverflow {
			if _, err = tx.Exec(`INSERT OR REPLACE INTO message_chunks_fts(rowid,title,body)
				SELECT rowid,title,body FROM session_message_chunks WHERE session=?`, storedKey); err != nil {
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
	return idx.searchFiltered(ctx, query, limit, owners, messageSearchFilter{})
}

type scoredMessageHit struct {
	hit   messageSearchHit
	fts   bool
	chunk int
}

func (idx *messageSearchIndex) searchFiltered(ctx context.Context, query string, limit int, owners map[string]string, filter messageSearchFilter) ([]messageSearchHit, int, error) {
	if len(owners) == 0 || len([]rune(query)) < 2 || limit <= 0 {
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

	var timePred string
	var timeArgs []any
	if filter.From > 0 {
		timePred += " AND m.updated>=?"
		timeArgs = append(timeArgs, filter.From)
	}
	if filter.To > 0 {
		timePred += " AND m.updated<=?"
		timeArgs = append(timeArgs, filter.To)
	}
	if filter.Project != "" {
		timePred += " AND m.project=?"
		timeArgs = append(timeArgs, filter.Project)
	}

	candidates := map[string]scoredMessageHit{}
	better := func(a, b scoredMessageHit) bool {
		if a.fts != b.fts {
			return a.fts
		}
		if a.hit.Updated != b.hit.Updated {
			return a.hit.Updated > b.hit.Updated
		}
		if a.hit.MessageID != b.hit.MessageID {
			return a.hit.MessageID < b.hit.MessageID
		}
		return a.chunk < b.chunk
	}
	collect := func(isFTS bool, chunkNum int, querySQL string, args ...any) error {
		rows, err := idx.db.QueryContext(ctx, querySQL, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var hit messageSearchHit
			var body string
			if err := rows.Scan(&hit.Session, &hit.Project, &hit.MessageID, &hit.Title, &body, &hit.Updated); err != nil {
				return err
			}
			hit.Snippet = makeExcerpt(body, query)
			cand := scoredMessageHit{hit: hit, fts: isFTS, chunk: chunkNum}
			if prev, exists := candidates[hit.Session]; !exists || better(cand, prev) {
				candidates[hit.Session] = cand
			}
		}
		return rows.Err()
	}

	// Helper to run against a specific table (primary chunk-0 table or overflow chunk table).
	searchTable := func(tableName, ftsTable, orderIndex, extraOrder string, chunkNum int, isFTS bool, pred string, predArgs ...any) error {
		if isFTS {
			var many bool
			probe := `SELECT EXISTS(SELECT 1 FROM ` + ftsTable + ` WHERE ` + ftsTable + ` MATCH ? LIMIT 1 OFFSET 32)`
			if err := idx.db.QueryRowContext(ctx, probe, predArgs[0]).Scan(&many); err != nil {
				return err
			}
			if !many {
				few := `SELECT m.session,m.project,m.message_id,m.title,m.body,m.updated FROM ` + tableName + ` m
					JOIN ` + ftsTable + ` ON ` + ftsTable + `.rowid=m.rowid
					WHERE ` + ftsTable + ` MATCH ? AND m.session IN (SELECT p.session FROM ` + visible + `)` + timePred + `
					ORDER BY m.updated DESC,m.session,m.message_id` + extraOrder
				args := make([]any, 0, 2+len(timeArgs))
				args = append(args, predArgs[0], allowed)
				args = append(args, timeArgs...)
				return collect(true, chunkNum, few, args...)
			}
		}
		sqlText := `SELECT hit.session,hit.project,hit.message_id,hit.title,hit.body,hit.updated FROM ` + visible + `
			JOIN ` + tableName + ` hit ON hit.rowid=(
				SELECT m.rowid FROM ` + tableName + ` m INDEXED BY ` + orderIndex + `
				WHERE m.session=p.session` + timePred + ` AND ` + pred + `
				ORDER BY m.updated DESC,m.message_id` + extraOrder + ` LIMIT 1
			) ORDER BY hit.updated DESC,hit.session LIMIT ?`
		args := make([]any, 0, 1+len(timeArgs)+len(predArgs)+1)
		args = append(args, allowed)
		args = append(args, timeArgs...)
		args = append(args, predArgs...)
		args = append(args, limit+len(candidates))
		return collect(isFTS, chunkNum, sqlText, args...)
	}

	// Only probe overflow table if at least one overflow chunk exists.
	var hasChunks bool
	_ = idx.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM session_message_chunks LIMIT 1)").Scan(&hasChunks)

	if words := strings.Fields(query); idx.useFTS && len(words) > 0 {
		var terms []string
		for _, w := range words {
			terms = append(terms, `"`+strings.ReplaceAll(w, `"`, `""`)+`"*`)
		}
		match := strings.Join(terms, " AND ")
		if err := searchTable(
			"session_messages_index", "message_search_terms", "idx_session_messages_order", "",
			0, true, `m.rowid IN (SELECT rowid FROM message_search_terms WHERE message_search_terms MATCH ?)`, match,
		); err != nil {
			return nil, 0, err
		}
		if hasChunks {
			if err := searchTable(
				"session_message_chunks", "message_chunks_fts", "idx_session_message_chunks_order", ",m.chunk_index",
				1, true, `m.rowid IN (SELECT rowid FROM message_chunks_fts WHERE message_chunks_fts MATCH ?)`, match,
			); err != nil {
				return nil, 0, err
			}
		}
	}

	if len(candidates) < limit {
		// Substrings can start in the middle of a token (e.g. Korean compound
		// suffixes or code identifiers). Match each query word independently
		// across body + title.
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
		pred := strings.Join(conds, " AND ")
		if err := searchTable("session_messages_index", "", "idx_session_messages_order", "", 0, false, pred, subArgs...); err != nil {
			return nil, 0, err
		}
		if hasChunks {
			if err := searchTable("session_message_chunks", "", "idx_session_message_chunks_order", ",m.chunk_index", 1, false, pred, subArgs...); err != nil {
				return nil, 0, err
			}
		}
	}

	ranked := make([]scoredMessageHit, 0, len(candidates))
	for _, c := range candidates {
		ranked = append(ranked, c)
	}
	slices.SortFunc(ranked, func(a, b scoredMessageHit) int {
		if a.fts != b.fts {
			if a.fts {
				return -1
			}
			return 1
		}
		if n := cmp.Compare(b.hit.Updated, a.hit.Updated); n != 0 {
			return n
		}
		if n := strings.Compare(a.hit.Session, b.hit.Session); n != 0 {
			return n
		}
		return strings.Compare(a.hit.MessageID, b.hit.MessageID)
	})
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}
	out := make([]messageSearchHit, 0, len(ranked))
	for _, item := range ranked {
		out = append(out, item.hit)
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
