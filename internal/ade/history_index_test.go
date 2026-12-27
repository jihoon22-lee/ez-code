package ade

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeLargeJSONLFixture(t *testing.T, path, sid, cwd string, turns int) {
	t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, `{"type":"session","id":%q,"cwd":%q,"timestamp":"2026-01-01T00:00:00Z"}`+"\n", sid, cwd)
	prev := ""
	for i := range turns {
		uid := fmt.Sprintf("u_%05d", i)
		aid := fmt.Sprintf("a_%05d", i)
		if prev == "" {
			fmt.Fprintf(&b, `{"type":"message","id":%q,"timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":"User prompt %05d with context"}}`+"\n", uid, i)
		} else {
			fmt.Fprintf(&b, `{"type":"message","id":%q,"parentId":%q,"timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":"User prompt %05d with context"}}`+"\n", uid, prev, i)
		}
		if i%5 == 0 {
			tid := fmt.Sprintf("tr_%05d", i)
			cid := fmt.Sprintf("call_%05d", i)
			fmt.Fprintf(&b, `{"type":"message","id":%q,"parentId":%q,"timestamp":"2026-01-01T00:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"Assistant reply %05d"},{"type":"toolCall","id":%q,"name":"bash","arguments":{"cmd":"echo %d"}}]}}`+"\n", aid, uid, i, cid, i)
			fmt.Fprintf(&b, `{"type":"message","id":%q,"parentId":%q,"timestamp":"2026-01-01T00:00:03Z","message":{"role":"toolResult","toolCallId":%q,"content":[{"type":"text","text":"output-%05d"}]}}`+"\n", tid, aid, cid, i)
			prev = tid
		} else {
			fmt.Fprintf(&b, `{"type":"message","id":%q,"parentId":%q,"timestamp":"2026-01-01T00:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"Assistant reply %05d detailed body"}]}}`+"\n", aid, uid, i)
			prev = aid
		}
	}
	if err := os.WriteFile(path, []byte(b.String()), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestJSONLOffsetIndexAppendPersistenceAndToolResultParity(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "ses_idx.jsonl")
	writeLargeJSONLFixture(t, file, "ses_idx", dir, 60)

	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "registry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	applyTestStoreSchema(t, db)

	store := &agentSessions{db: db, cfg: Config{ID: "pi"}}
	full, err := store.readHistory("ses_idx", dir, file)
	if err != nil {
		t.Fatal(err)
	}

	// Serve newest 10 messages via byte-offset index and verify exact parity
	// including attached toolResult output on assistant turns.
	fetch := func(st *agentSessions, q string) (items []obj, next string) {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/session/ses_idx/message"+q, nil)
		handled, err := st.serveIndexedHistory(w, r, "ses_idx", "ses_idx", dir, file, nil)
		if err != nil || !handled || w.Code != http.StatusOK {
			t.Fatalf("serveIndexedHistory(%s): handled=%v code=%d err=%v body=%s", q, handled, w.Code, err, w.Body.String())
		}
		var resp struct {
			Data   []obj             `json:"data"`
			Cursor map[string]string `json:"cursor"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return resp.Data, resp.Cursor["next"]
	}

	// Walk all pages descending and compare IDs + tool outputs against full parse.
	var walked []obj
	cursor := ""
	for {
		q := "?order=desc&limit=17"
		if cursor != "" {
			q = "?limit=17&cursor=" + cursor
		}
		page, next := fetch(store, q)
		walked = append(walked, page...)
		if next == "" {
			break
		}
		cursor = next
	}
	slices.Reverse(walked)
	if len(walked) != len(full) {
		t.Fatalf("walked %d messages, full %d", len(walked), len(full))
	}
	for i := range full {
		if str(walked[i]["id"]) != str(full[i]["id"]) {
			t.Fatalf("index %d: got id %q, want %q", i, walked[i]["id"], full[i]["id"])
		}
	}
	// Verify toolResult attached to assistant turn 0 (a_00000).
	raw0, _ := json.Marshal(walked[1])
	if !strings.Contains(string(raw0), "output-00000") {
		t.Fatalf("toolResult output missing from indexed read: %s", string(raw0))
	}

	// Append 2 new messages (1 turn) and verify a fresh agentSessions loads
	// the persisted SQLite index and incrementally appends without full rescan.
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprintf(f, `{"type":"message","id":"u_00060","parentId":"a_00059","timestamp":"2026-01-01T00:05:00Z","message":{"role":"user","content":"appended turn"}}`+"\n")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()

	restarted := &agentSessions{db: db, cfg: Config{ID: "pi"}}
	latest, _ := fetch(restarted, "?order=desc&limit=1")
	if len(latest) != 1 || str(latest[0]["id"]) != "u_00060" {
		t.Fatalf("appended turn not seen after restart: %+v", latest)
	}

	// Verify single message lookup works with resolved public link IDs.
	if err := restarted.recordLink(context.Background(), "ses_idx", agentMessageLink{
		public: "pub_turn_60",
		native: "u_00060",
		digest: handoffDigest("appended turn"),
		sent:   time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/session/ses_idx/message/pub_turn_60", nil)
	req.SetPathValue("msgID", "pub_turn_60")
	handled, err := restarted.serveIndexedHistory(w, req, "ses_idx", "ses_idx", dir, file, nil)
	if err != nil || !handled || w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"pub_turn_60"`) {
		t.Fatalf("linked single message lookup failed: handled=%v code=%d err=%v body=%s", handled, w.Code, err, w.Body.String())
	}
}

func TestJSONLOffsetIndex5000TurnsPagingLatency(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "ses_5k.jsonl")
	// 2,500 turns = 5,000 user/assistant messages (+ 500 toolResult lines = 5,501 lines).
	writeLargeJSONLFixture(t, file, "ses_5k", dir, 2500)

	store := &agentSessions{cfg: Config{ID: "pi"}}
	// Warm the offset index once (first open).
	w0 := httptest.NewRecorder()
	handled, err := store.serveIndexedHistory(w0, httptest.NewRequest("GET", "/api/session/ses_5k/message?order=desc&limit=60", nil), "ses_5k", "ses_5k", dir, file, nil)
	if err != nil || !handled || w0.Code != http.StatusOK {
		t.Fatalf("warmup failed: handled=%v code=%d err=%v", handled, w0.Code, err)
	}
	var resp struct {
		Data   []obj             `json:"data"`
		Cursor map[string]string `json:"cursor"`
	}
	if err := json.Unmarshal(w0.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Data) != 60 || resp.Cursor["next"] == "" {
		t.Fatalf("unexpected warmup page: len=%d cursor=%v", len(resp.Data), resp.Cursor)
	}

	// Measure 25 consecutive pages of 60 messages through the 5,000-message JSONL file.
	cursor := resp.Cursor["next"]
	durations := make([]time.Duration, 0, 25)
	for range 25 {
		start := time.Now()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/session/ses_5k/message?limit=60&cursor="+cursor, nil)
		handled, err := store.serveIndexedHistory(w, r, "ses_5k", "ses_5k", dir, file, nil)
		elapsed := time.Since(start)
		if err != nil || !handled || w.Code != http.StatusOK {
			t.Fatalf("page failed: handled=%v code=%d err=%v", handled, w.Code, err)
		}
		durations = append(durations, elapsed)
		var p struct {
			Cursor map[string]string `json:"cursor"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		cursor = p.Cursor["next"]
		if cursor == "" {
			break
		}
	}
	slices.Sort(durations)
	p95 := durations[(len(durations)*95)/100]
	t.Logf("5,000-message JSONL indexed paging: pages=%d p50=%v p95=%v max=%v",
		len(durations), durations[len(durations)/2], p95, durations[len(durations)-1])
	if p95 > 200*time.Millisecond {
		t.Fatalf("indexed JSONL paging p95=%v exceeds 200ms target", p95)
	}
}

func TestHistoryPageCacheEvictionAndInvalidation(t *testing.T) {
	cache := newHistoryPageCache(4096)
	k1 := historyPageCacheKey{provider: "oc", epoch: "e1", session: "s1", cursorNative: "c1", limit: 60}
	k2 := historyPageCacheKey{provider: "oc", epoch: "e1", session: "s2", cursorNative: "c2", limit: 60}

	// Head page (empty cursor) is never cached.
	headKey := historyPageCacheKey{provider: "oc", epoch: "e1", session: "s1", cursorNative: "", limit: 60}
	cache.put(headKey, "oc~s1", []historyMessage{{Message: Message{ID: "m1", Text: "head"}}}, []obj{{"id": "m1"}}, historyCursor{})
	if _, _, _, ok := cache.get(headKey); ok {
		t.Fatal("head page should never be cached")
	}

	cache.put(k1, "oc~s1", []historyMessage{{Message: Message{ID: "m1", Text: "one"}}}, []obj{{"id": "m1"}}, historyCursor{Native: "c0"})
	cache.put(k2, "oc~s2", []historyMessage{{Message: Message{ID: "m2", Text: "two"}}}, []obj{{"id": "m2"}}, historyCursor{})

	got, _, older, ok := cache.get(k1)
	if !ok || len(got) != 1 || got[0].ID != "m1" || older.Native != "c0" {
		t.Fatalf("cache hit mismatch: ok=%v got=%+v older=%+v", ok, got, older)
	}
	// Mutating returned slice must not mutate cached copy.
	got[0].Text = "mutated"
	again, _, _, _ := cache.get(k1)
	if again[0].Text != "one" {
		t.Fatalf("cache leaked mutable reference: %q", again[0].Text)
	}

	cache.invalidateSession("oc~s1")
	if _, _, _, ok := cache.get(k1); ok {
		t.Fatal("invalidated session stayed in cache")
	}
	if _, _, _, ok := cache.get(k2); !ok {
		t.Fatal("other session was unexpectedly evicted")
	}
	cache.invalidateProvider("oc")
	if _, _, _, ok := cache.get(k2); ok {
		t.Fatal("invalidated provider stayed in cache")
	}
}

func TestApplyResolvedLinksProjectsAttachments(t *testing.T) {
	fullText := "Read this diff\n\n--- BEGIN FILE 7fd707282c3d6438 name=\"workspace-review.diff\" type=text/plain bytes=12 ---\n+probe-diff\n--- END FILE 7fd707282c3d6438 ---"
	meta := attachmentSummary(obj{
		"id":   "msg_diff",
		"text": "Read this diff",
		"files": []any{
			obj{"name": "workspace-review.diff", "uri": "data:text/plain;base64,K3Byb2JlLWRpZmYK"},
		},
	})
	items := []obj{
		{"id": "native-1", "type": "user", "text": fullText},
	}
	links := []agentMessageLink{
		{
			public:      "msg_diff",
			native:      "native-1",
			digest:      handoffDigest(fullText),
			attachments: meta,
		},
	}
	applyResolvedLinks(items, links)
	if items[0]["id"] != "msg_diff" || items[0]["nativeID"] != "native-1" {
		t.Fatalf("unexpected id rewrite: %+v", items[0])
	}
	if items[0]["text"] != "Read this diff" {
		t.Fatalf("attachments were not projected out of text: %q", items[0]["text"])
	}
	if len(rows(items[0]["content"])) != 1 {
		t.Fatalf("expected 1 projected attachment part, got %+v", items[0]["content"])
	}
}
