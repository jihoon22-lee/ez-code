package ade

import (
	"bufio"
	"bytes"
	"container/list"
	"database/sql"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// jsonlFileStamp identifies a specific on-disk revision of a JSONL transcript.
type jsonlFileStamp struct {
	Dev     uint64
	Ino     uint64
	Size    int64
	MtimeNS int64
	CtimeNS int64
}

func fileStampFromInfo(info os.FileInfo) (jsonlFileStamp, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return jsonlFileStamp{}, false
	}
	return jsonlFileStamp{
		Dev:     uint64(st.Dev),
		Ino:     uint64(st.Ino),
		Size:    info.Size(),
		MtimeNS: info.ModTime().UnixNano(),
		CtimeNS: time.Unix(st.Ctim.Sec, st.Ctim.Nsec).UnixNano(),
	}, true
}

// jsonlIndexRow holds only the byte span and tree/routing metadata of one JSONL line.
// Full message bodies are never kept in memory or SQLite; they are fetched on demand via ReadAt.
type jsonlIndexRow struct {
	Offset     int64  `json:"o"`
	Length     int64  `json:"l"`
	Type       string `json:"t,omitempty"`
	Role       string `json:"r,omitempty"`
	ID         string `json:"i,omitempty"`
	ParentID   string `json:"p,omitempty"`
	CustomType string `json:"c,omitempty"`
	HasUsage   bool   `json:"u,omitempty"`
}

type jsonlFileIndex struct {
	File      string
	Stamp     jsonlFileStamp
	SessionID string
	CWD       string
	LeafID    string
	Rows      []jsonlIndexRow
}

type jsonlIndexScanLine struct {
	Type       string          `json:"type"`
	ID         string          `json:"id"`
	ParentID   string          `json:"parentId"`
	CWD        string          `json:"cwd"`
	CustomType string          `json:"customType"`
	Usage      json.RawMessage `json:"usage"`
	Message    struct {
		Role string `json:"role"`
	} `json:"message"`
}

func parseJSONLIndexLine(line []byte) (jsonlIndexScanLine, error) {
	var rec jsonlIndexScanLine
	if err := jsonv2.Unmarshal(line, &rec); err == nil {
		return rec, nil
	}
	var raw obj
	if err := json.Unmarshal(line, &raw); err != nil {
		return jsonlIndexScanLine{}, err
	}
	rec.Type = str(raw["type"])
	rec.ID = str(raw["id"])
	rec.ParentID = str(raw["parentId"])
	rec.CWD = str(raw["cwd"])
	rec.CustomType = str(raw["customType"])
	if object(raw["usage"]) != nil {
		rec.Usage = json.RawMessage(`{}`)
	}
	if msg := object(raw["message"]); msg != nil {
		rec.Message.Role = str(msg["role"])
	}
	return rec, nil
}

func scanJSONLIndexFrom(f *os.File, path string, info os.FileInfo, base *jsonlFileIndex) (*jsonlFileIndex, error) {
	stamp, ok := fileStampFromInfo(info)
	if !ok {
		return nil, errors.New("unsupported file stat")
	}
	var startOffset int64
	var rows []jsonlIndexRow
	var sessionID, cwd string
	valid := false

	// Append-only fast path: same inode, file grew, and previous end fell on a newline.
	if base != nil && base.File == path && base.Stamp.Dev == stamp.Dev && base.Stamp.Ino == stamp.Ino &&
		base.Stamp.Size > 0 && stamp.Size > base.Stamp.Size {
		var prev [1]byte
		if n, err := f.ReadAt(prev[:], base.Stamp.Size-1); err == nil && n == 1 && prev[0] == '\n' {
			if _, err := f.Seek(base.Stamp.Size, io.SeekStart); err == nil {
				startOffset = base.Stamp.Size
				rows = slices.Clone(base.Rows)
				sessionID = base.SessionID
				cwd = base.CWD
				valid = len(rows) > 0 || sessionID != ""
			}
		}
	}
	if startOffset == 0 {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		rows = make([]jsonlIndexRow, 0, min(int(info.Size()/256)+16, 8192))
	}

	reader := bufio.NewReaderSize(f, 64<<10)
	offset := startOffset
	var pending error
	for {
		rawLine, err := reader.ReadBytes('\n')
		if len(rawLine) == 0 {
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, err
			}
			continue
		}
		lineOffset := offset
		lineLen := int64(len(rawLine))
		offset += lineLen

		trimmed := bytes.TrimSpace(rawLine)
		if len(trimmed) == 0 {
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, err
			}
			continue
		}
		if pending != nil {
			return nil, pending
		}
		rec, decErr := parseJSONLIndexLine(trimmed)
		if decErr != nil {
			if !valid {
				return nil, decErr
			}
			pending = decErr
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, err
			}
			continue
		}
		valid = true
		switch rec.Type {
		case "title":
			// Non-tree metadata, not stored in Entries by readJSONLFile.
		case "session":
			if rec.ID != "" {
				sessionID = rec.ID
			}
			if rec.CWD != "" {
				cwd = rec.CWD
			}
		default:
			hasUsage := len(rec.Usage) > 0 && bytes.HasPrefix(bytes.TrimSpace(rec.Usage), []byte("{"))
			rows = append(rows, jsonlIndexRow{
				Offset:     lineOffset,
				Length:     lineLen,
				Type:       rec.Type,
				Role:       rec.Message.Role,
				ID:         rec.ID,
				ParentID:   rec.ParentID,
				CustomType: rec.CustomType,
				HasUsage:   hasUsage,
			})
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}

	if sessionID == "" {
		baseName := strings.TrimSuffix(filepath.Base(path), ".jsonl")
		if _, after, found := strings.Cut(baseName, "_"); found && after != "" {
			sessionID = after
		} else {
			sessionID = baseName
		}
	}
	_, leafID := resolveJSONLIndexBranch(rows)
	return &jsonlFileIndex{
		File:      path,
		Stamp:     stamp,
		SessionID: sessionID,
		CWD:       cwd,
		LeafID:    leafID,
		Rows:      rows,
	}, nil
}

func resolveJSONLIndexBranch(rows []jsonlIndexRow) ([]jsonlIndexRow, string) {
	if len(rows) == 0 {
		return nil, ""
	}
	byID := make(map[string]int, len(rows))
	hasTree := false
	var lastTreeID string
	for i, r := range rows {
		if r.ID != "" {
			byID[r.ID] = i
			hasTree = true
			if r.Type != "custom" || r.CustomType != "session_exit" {
				lastTreeID = r.ID
			}
		}
	}
	if !hasTree {
		return rows, ""
	}
	leafID := lastTreeID
	if leafID == "" {
		for i := len(rows) - 1; i >= 0; i-- {
			if rows[i].ID != "" {
				leafID = rows[i].ID
				break
			}
		}
	}
	branch := make([]jsonlIndexRow, 0, len(byID))
	for cur := leafID; cur != ""; {
		idx, ok := byID[cur]
		if !ok {
			break
		}
		delete(byID, cur)
		branch = append(branch, rows[idx])
		cur = rows[idx].ParentID
	}
	slices.Reverse(branch)
	return branch, leafID
}

type indexedMessageSlot struct {
	BranchIdx int
	ID        string
	MsgType   string
	Row       jsonlIndexRow
}

// collectIndexedMessages mirrors jsonlToV2Messages's emitted message list
// without decoding any message payloads.
func collectIndexedMessages(branch []jsonlIndexRow) []indexedMessageSlot {
	slots := make([]indexedMessageSlot, 0, len(branch))
	for idx, r := range branch {
		switch r.Type {
		case "compaction":
			id := r.ID
			if id == "" {
				id = "compaction-" + strconv.Itoa(idx)
			}
			slots = append(slots, indexedMessageSlot{BranchIdx: idx, ID: id, MsgType: "compaction", Row: r})
		case "usage", "branch_summary":
			if r.HasUsage {
				id := r.ID
				if id == "" {
					id = r.Type + "-" + strconv.Itoa(idx)
				}
				slots = append(slots, indexedMessageSlot{BranchIdx: idx, ID: id, MsgType: r.Type, Row: r})
			}
		case "message":
			switch r.Role {
			case "user", "assistant":
				id := r.ID
				if id == "" {
					id = r.Role + "-" + strconv.Itoa(idx)
				}
				slots = append(slots, indexedMessageSlot{BranchIdx: idx, ID: id, MsgType: r.Role, Row: r})
			}
		}
	}
	return slots
}

func loadJSONLOffsetIndexDB(db *sql.DB, file string) *jsonlFileIndex {
	if db == nil {
		return nil
	}
	var idx jsonlFileIndex
	var blob []byte
	var dev, ino int64
	err := db.QueryRow(`SELECT dev,ino,size,mtime_ns,ctime_ns,native,cwd,leaf_id,entries
		FROM agent_history_offsets WHERE file_path=?`, file).Scan(
		&dev, &ino, &idx.Stamp.Size, &idx.Stamp.MtimeNS, &idx.Stamp.CtimeNS,
		&idx.SessionID, &idx.CWD, &idx.LeafID, &blob,
	)
	if err != nil {
		return nil
	}
	idx.File = file
	idx.Stamp.Dev = uint64(dev)
	idx.Stamp.Ino = uint64(ino)
	if err := json.Unmarshal(blob, &idx.Rows); err != nil {
		return nil
	}
	return &idx
}

func saveJSONLOffsetIndexDB(db *sql.DB, idx *jsonlFileIndex) {
	if db == nil || idx == nil {
		return
	}
	blob, err := json.Marshal(idx.Rows)
	if err != nil {
		return
	}
	_, _ = db.Exec(`INSERT INTO agent_history_offsets(file_path,dev,ino,size,mtime_ns,ctime_ns,native,cwd,leaf_id,entries,updated)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(file_path) DO UPDATE SET
			dev=excluded.dev,ino=excluded.ino,size=excluded.size,mtime_ns=excluded.mtime_ns,ctime_ns=excluded.ctime_ns,
			native=excluded.native,cwd=excluded.cwd,leaf_id=excluded.leaf_id,entries=excluded.entries,updated=excluded.updated`,
		idx.File, int64(idx.Stamp.Dev), int64(idx.Stamp.Ino), idx.Stamp.Size, idx.Stamp.MtimeNS, idx.Stamp.CtimeNS,
		idx.SessionID, idx.CWD, idx.LeafID, blob, time.Now().UnixMilli(),
	)
}

func (a *agentSessions) loadOrBuildOffsetIndex(native, directory, file string) (*jsonlFileIndex, os.FileInfo, error) {
	if file == "" {
		file = findAgentSessionFile(sessionStorage(a.cfg), native)
	}
	if file == "" {
		return nil, nil, nil
	}
	info, err := os.Lstat(file)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errors.New("invalid history file")
	}
	stamp, ok := fileStampFromInfo(info)
	if !ok {
		return nil, nil, errors.New("unsupported file stat")
	}

	var base *jsonlFileIndex
	if cached := a.offsetIndex.Load(); cached != nil && cached.File == file {
		if cached.Stamp == stamp {
			if err := verifyJSONLOwner(cached, native, directory); err != nil {
				return nil, nil, err
			}
			return cached, info, nil
		}
		base = cached
	}
	if base == nil {
		if fromDB := loadJSONLOffsetIndexDB(a.db, file); fromDB != nil {
			if fromDB.Stamp == stamp {
				if err := verifyJSONLOwner(fromDB, native, directory); err != nil {
					return nil, nil, err
				}
				a.offsetIndex.Store(fromDB)
				return fromDB, info, nil
			}
			base = fromDB
		}
	}

	f, err := os.Open(file)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	built, err := scanJSONLIndexFrom(f, file, info, base)
	if err != nil {
		return nil, nil, err
	}
	if err := verifyJSONLOwner(built, native, directory); err != nil {
		return nil, nil, err
	}
	if after, err := os.Lstat(file); err == nil {
		if afterStamp, ok := fileStampFromInfo(after); ok && afterStamp == stamp {
			a.offsetIndex.Store(built)
			saveJSONLOffsetIndexDB(a.db, built)
		}
	}
	return built, info, nil
}

func verifyJSONLOwner(idx *jsonlFileIndex, native, directory string) error {
	if idx.SessionID != native || (idx.CWD != "" && directory != "" && resolveExistingPath(idx.CWD) != resolveExistingPath(directory)) {
		return errors.New("session history has a different owner")
	}
	return nil
}

// readJSONLRange decodes only the requested branch indices (plus any trailing
// toolResult entries belonging to assistant messages in that slice) using ReadAt.
func readJSONLRange(file string, expectedStamp jsonlFileStamp, branch []jsonlIndexRow, selected []indexedMessageSlot) ([]obj, error) {
	if len(selected) == 0 {
		return []obj{}, nil
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	// Collect all branch indices to decode: every selected slot, plus any
	// toolResult entries following a selected assistant message until the next user turn.
	needed := make(map[int]bool, len(selected)*2)
	selectedIDs := make(map[string]bool, len(selected))
	for _, slot := range selected {
		needed[slot.BranchIdx] = true
		selectedIDs[slot.ID] = true
		if slot.MsgType == "assistant" {
			for j := slot.BranchIdx + 1; j < len(branch); j++ {
				if branch[j].Type == "message" && branch[j].Role == "user" {
					break
				}
				if branch[j].Type == "message" && branch[j].Role == "toolResult" {
					needed[j] = true
				}
			}
		}
	}
	indices := make([]int, 0, len(needed))
	for idx := range needed {
		indices = append(indices, idx)
	}
	slices.Sort(indices)

	entries := make([]jsonlEntry, 0, len(indices))
	var buf []byte
	for _, bIdx := range indices {
		row := branch[bIdx]
		if row.Length <= 0 || row.Length > 16<<20 {
			return nil, errors.New("invalid jsonl offset length")
		}
		if cap(buf) < int(row.Length) {
			buf = make([]byte, row.Length)
		} else {
			buf = buf[:row.Length]
		}
		if _, err := f.ReadAt(buf, row.Offset); err != nil {
			return nil, err
		}
		trimmed := bytes.TrimSpace(buf)
		entry, err := decodeJSONLRecord(trimmed, bIdx)
		if err != nil {
			return nil, err
		}
		// Preserve exact synthetic fallback ID when entry.ID is empty.
		if entry.ID == "" {
			switch entry.Type {
			case "compaction":
				entry.ID = "compaction-" + strconv.Itoa(bIdx)
			case "usage", "branch_summary":
				entry.ID = entry.Type + "-" + strconv.Itoa(bIdx)
			case "message":
				if role := str(entry.Data["role"]); role == "user" || role == "assistant" {
					entry.ID = role + "-" + strconv.Itoa(bIdx)
				}
			}
		}
		entries = append(entries, entry)
	}

	if after, err := f.Stat(); err != nil {
		return nil, err
	} else if afterStamp, ok := fileStampFromInfo(after); !ok || afterStamp != expectedStamp {
		return nil, errHistoryFileChanged
	}

	all := jsonlToV2Messages(entries)
	out := make([]obj, 0, len(selected))
	for _, m := range all {
		if selectedIDs[str(m["id"])] {
			out = append(out, m)
		}
	}
	return out, nil
}

var errHistoryFileChanged = errors.New("history file changed during indexed read")

// applyResolvedLinks rewrites native IDs to public IDs and restores attachment
// summaries for a page of messages when all links for sid are already resolved.
func applyResolvedLinks(items []obj, links []agentMessageLink) {
	if len(items) == 0 || len(links) == 0 {
		return
	}
	byNative := make(map[string]agentMessageLink, len(links))
	for _, l := range links {
		if l.native != "" {
			byNative[l.native] = l
		}
	}
	for _, item := range items {
		nid := str(item["id"])
		l, ok := byNative[nid]
		if !ok {
			continue
		}
		if l.public != nid {
			item["nativeID"] = nid
			item["id"] = l.public
		}
		if l.attachments != "" {
			if raw, err := json.Marshal(item); err == nil {
				var copied obj
				if json.Unmarshal(raw, &copied) == nil {
					attachSavedSummary(copied, l.attachments)
					for k, v := range copied {
						item[k] = v
					}
				}
			}
		}
	}
}

func attachSavedSummary(item obj, summary string) {
	if summary == "" {
		return
	}
	if _, ok := item["attachments"]; ok {
		return
	}
	var parsed any
	if json.Unmarshal([]byte(summary), &parsed) == nil {
		item["attachments"] = parsed
	}
}

// serveIndexedHistory serves GET /api/session/{id}/message and /message/{msgID}
// using the O(page_size) JSONL byte-offset index when all links are already resolved.
// Returns handled=false if a caller should fall back to full readHistory + resolveLinks.
func (a *agentSessions) serveIndexedHistory(
	w http.ResponseWriter,
	r *http.Request,
	sid, native, directory, file string,
	enrich func([]obj),
) (handled bool, err error) {
	links, err := a.messageLinks(r.Context(), sid)
	if err != nil {
		return false, err
	}
	for _, l := range links {
		if l.native == "" {
			// At least one newly dispatched turn needs full-order matching once.
			return false, nil
		}
	}

	idx, _, err := a.loadOrBuildOffsetIndex(native, directory, file)
	if err != nil {
		return false, err
	}
	if idx == nil {
		serveAgentHistory(w, r, []obj{}, nil)
		return true, nil
	}

	publicToNative := make(map[string]string, len(links))
	for _, l := range links {
		if l.public != "" && l.native != "" {
			publicToNative[l.public] = l.native
		}
	}

	branch, _ := resolveJSONLIndexBranch(idx.Rows)
	slots := collectIndexedMessages(branch)

	// Single-message lookup (/message/{msgID})
	if mid := r.PathValue("msgID"); mid != "" {
		targetNative := mid
		if mapped, ok := publicToNative[mid]; ok {
			targetNative = mapped
		}
		for _, slot := range slots {
			if slot.ID == targetNative || slot.ID == mid {
				msgs, readErr := readJSONLRange(idx.File, idx.Stamp, branch, []indexedMessageSlot{slot})
				if errors.Is(readErr, errHistoryFileChanged) {
					return false, nil
				}
				if readErr != nil {
					return false, readErr
				}
				applyResolvedLinks(msgs, links)
				if enrich != nil {
					enrich(msgs)
				}
				if len(msgs) > 0 {
					writeWrappedJSON(w, msgs[0])
					return true, nil
				}
			}
		}
		http.NotFound(w, r)
		return true, nil
	}

	// Paginated listing (/message?limit=...&cursor=...&order=...&type=...)
	query := r.URL.Query()
	limit := maxHistoryLimit
	if query.Has("limit") {
		n, parseErr := strconv.Atoi(query.Get("limit"))
		if parseErr != nil || n <= 0 || n > maxHistoryLimit {
			http.Error(w, "invalid history limit", http.StatusBadRequest)
			return true, nil
		}
		limit = n
	}
	if typ := query.Get("type"); typ != "" {
		slots = slices.DeleteFunc(slots, func(s indexedMessageSlot) bool { return s.MsgType != typ })
	}
	if query.Has("cursor") {
		anchor := query.Get("cursor")
		if !historyMessageID(anchor) {
			http.Error(w, "missing history anchor", http.StatusBadRequest)
			return true, nil
		}
		targetNative := anchor
		if mapped, ok := publicToNative[anchor]; ok {
			targetNative = mapped
		}
		pos := slices.IndexFunc(slots, func(s indexedMessageSlot) bool {
			return s.ID == targetNative || s.ID == anchor
		})
		if pos < 0 {
			http.Error(w, "missing history anchor", http.StatusBadRequest)
			return true, nil
		}
		slots = slots[:pos]
	}

	desc := query.Has("cursor") || query.Get("order") == "desc"
	hasMore := len(slots) > limit
	var pageSlots []indexedMessageSlot
	if desc {
		start := max(0, len(slots)-limit)
		pageSlots = slices.Clone(slots[start:])
	} else {
		end := min(len(slots), limit)
		pageSlots = slices.Clone(slots[:end])
	}

	msgs, readErr := readJSONLRange(idx.File, idx.Stamp, branch, pageSlots)
	if errors.Is(readErr, errHistoryFileChanged) {
		return false, nil
	}
	if readErr != nil {
		return false, readErr
	}
	applyResolvedLinks(msgs, links)
	if enrich != nil {
		enrich(msgs)
	}
	if desc {
		slices.Reverse(msgs)
	}
	cursor := obj{}
	if hasMore && desc && len(msgs) > 0 {
		cursor["next"] = msgs[len(msgs)-1]["id"]
	}
	if msgs == nil {
		msgs = []obj{}
	}
	writeJSON(w, obj{"data": msgs, "cursor": cursor})
	return true, nil
}

// ---------------------------------------------------------------------------
// Settled OpenCode REST history page LRU cache (max 32 MiB).
// Only historical pages with a non-empty anchor cursor are cached; the head
// page (cursor == "") is always read live from the Provider.

const (
	historyPageCacheMaxBytes   = 32 << 20
	historyPageCacheMaxEntries = 512
)

type historyPageCacheKey struct {
	storageScope string
	provider     string
	epoch        string
	session      string
	cursorNative string
	limit        int
	timeline     bool
}

type historyPageCacheEntry struct {
	key        historyPageCacheKey
	sessionKey string
	messages   []historyMessage
	raw        []obj
	older      historyCursor
	bytes      int64
}

type historyPageCache struct {
	mu       sync.Mutex
	maxBytes int64
	curBytes int64
	order    *list.List
	byKey    map[historyPageCacheKey]*list.Element
}

func newHistoryPageCache(maxBytes int64) *historyPageCache {
	if maxBytes <= 0 {
		maxBytes = historyPageCacheMaxBytes
	}
	return &historyPageCache{
		maxBytes: maxBytes,
		order:    list.New(),
		byKey:    map[historyPageCacheKey]*list.Element{},
	}
}

func estimateHistoryPageBytes(msgs []historyMessage, raw []obj) int64 {
	var total int64 = 512
	for _, m := range msgs {
		total += int64(len(m.ID)+len(m.Role)+len(m.Text)+len(m.Model)+len(m.Finish)) + 128
		for _, p := range m.Parts {
			total += int64(len(p.ID)+len(p.Kind)+len(p.Name)+len(p.Detail)+len(p.Output)+len(p.Error)+len(p.Diff)+len(p.Path)) + 96
		}
	}
	total += int64(len(raw)) * 256
	return total
}

func cloneHistoryMessages(src []historyMessage) []historyMessage {
	if len(src) == 0 {
		return []historyMessage{}
	}
	out := make([]historyMessage, len(src))
	for i, m := range src {
		if len(m.Parts) > 0 {
			m.Parts = slices.Clone(m.Parts)
		}
		if m.Usage != nil {
			u := *m.Usage
			m.Usage = &u
		}
		if m.Timing != nil {
			t := *m.Timing
			m.Timing = &t
		}
		out[i] = m
	}
	return out
}

func (c *historyPageCache) get(key historyPageCacheKey) ([]historyMessage, []obj, historyCursor, bool) {
	if c == nil || key.cursorNative == "" {
		return nil, nil, historyCursor{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.byKey[key]
	if !ok {
		return nil, nil, historyCursor{}, false
	}
	c.order.MoveToFront(elem)
	entry := elem.Value.(*historyPageCacheEntry)
	return cloneHistoryMessages(entry.messages), slices.Clone(entry.raw), entry.older, true
}

func (c *historyPageCache) put(key historyPageCacheKey, sessionKey string, msgs []historyMessage, raw []obj, older historyCursor) {
	if c == nil || key.cursorNative == "" {
		return
	}
	size := estimateHistoryPageBytes(msgs, raw)
	if size > c.maxBytes/2 {
		return
	}
	entry := &historyPageCacheEntry{
		key:        key,
		sessionKey: sessionKey,
		messages:   cloneHistoryMessages(msgs),
		raw:        slices.Clone(raw),
		older:      older,
		bytes:      size,
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if existing, ok := c.byKey[key]; ok {
		old := existing.Value.(*historyPageCacheEntry)
		c.curBytes -= old.bytes
		existing.Value = entry
		c.curBytes += entry.bytes
		c.order.MoveToFront(existing)
	} else {
		elem := c.order.PushFront(entry)
		c.byKey[key] = elem
		c.curBytes += entry.bytes
	}
	for c.order.Len() > historyPageCacheMaxEntries || c.curBytes > c.maxBytes {
		back := c.order.Back()
		if back == nil {
			break
		}
		evicted := back.Value.(*historyPageCacheEntry)
		c.curBytes -= evicted.bytes
		delete(c.byKey, evicted.key)
		c.order.Remove(back)
	}
}

func (c *historyPageCache) invalidateSession(sessionKey string) {
	if c == nil || sessionKey == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for e := c.order.Front(); e != nil; {
		next := e.Next()
		entry := e.Value.(*historyPageCacheEntry)
		if entry.sessionKey == sessionKey {
			c.curBytes -= entry.bytes
			delete(c.byKey, entry.key)
			c.order.Remove(e)
		}
		e = next
	}
}

func (c *historyPageCache) invalidateProvider(providerID string) {
	if c == nil || providerID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for e := c.order.Front(); e != nil; {
		next := e.Next()
		entry := e.Value.(*historyPageCacheEntry)
		if entry.key.provider == providerID {
			c.curBytes -= entry.bytes
			delete(c.byKey, entry.key)
			c.order.Remove(e)
		}
		e = next
	}
}
