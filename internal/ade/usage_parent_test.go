package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// pagedUsageNative serves the history of ses_one (oldest first) the way V2
// pages it: the newest page with order=desc, then a cursor per older page,
// each page newest first.
type pagedUsageNative struct {
	mu        sync.Mutex
	history   []obj
	requested []string // the cursor of each page read ("" for the newest)
}

func (f *pagedUsageNative) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.HasSuffix(r.URL.Path, "/ses_one/message") {
		json.NewEncoder(w).Encode(obj{"data": []obj{}, "cursor": obj{}})
		return
	}
	cursor := r.URL.Query().Get("cursor")
	f.requested = append(f.requested, cursor)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	end := len(f.history)
	if cursor != "" {
		end, _ = strconv.Atoi(strings.TrimPrefix(cursor, "before-"))
	}
	start := max(end-limit, 0)
	page := slices.Clone(f.history[start:end])
	slices.Reverse(page)
	next := obj{}
	if start > 0 {
		next["next"] = "before-" + strconv.Itoa(start)
	}
	json.NewEncoder(w).Encode(obj{"data": page, "cursor": next})
}

func (f *pagedUsageNative) reads() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requested)
}

// usageTurn is a user message and n responses after it, msg_<prefix>NNN.
func usageTurn(user, prefix string, n int, created int64) []obj {
	items := []obj{{"id": user, "type": "user", "time": obj{"created": float64(created)}}}
	for i := range n {
		items = append(items, usageItem(fmt.Sprintf("msg_%s%03d", prefix, i+1), created+int64(i+1)*1000, 10))
	}
	return items
}

func ledgerParents(t *testing.T, s *State, key string) map[string]string {
	t.Helper()
	rows, err := s.usage.db.Query("SELECT message_id, parent_message FROM usage_ledger WHERE session=?", key)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	parents := map[string]string{}
	for rows.Next() {
		var message, parent string
		if err := rows.Scan(&message, &parent); err != nil {
			t.Fatal(err)
		}
		parents[message] = parent
	}
	return parents
}

// exportOn gives the State a usage export that is on, sending to endpoint.
func exportOn(t *testing.T, s *State, endpoint string) {
	t.Helper()
	tel, err := openTelemetry(t.TempDir(), "0.9.1-test", s.usage.db, func(string, string, diagEvent) {})
	if err != nil {
		t.Fatal(err)
	}
	settings, err := normalizeTelemetry(telemetrySettings{Enabled: true, Endpoint: endpoint, Since: 1})
	if err != nil {
		t.Fatal(err)
	}
	tel.settings = settings
	s.telemetry = tel
}

// A response's user message, once the ledger knows it, is the one it keeps:
// another read cannot move the response to another turn, and a response
// already sent as its own turn (its user message was not known then) stays
// that turn.
func TestUsageParentOnceKnownStays(t *testing.T) {
	db, ledger := openUsageTestDB(t, filepath.Join(t.TempDir(), "projects.sqlite"))
	defer db.Close()
	row := Session{Key: "provider~ses_one", Provider: "provider", Native: "ses_one", Project: "one", Workspace: "ws-one"}
	ctx := context.Background()
	save := func(message, parent string) {
		t.Helper()
		record, _ := nativeUsageRecord(usageItem(message, 1_700_000_000_000, 10))
		record.Parent = parent
		if err := ledger.save(ctx, row, nil, []usageRecord{record}); err != nil {
			t.Fatal(err)
		}
	}
	parent := func(message string) string {
		t.Helper()
		var p string
		if err := db.QueryRow("SELECT parent_message FROM usage_ledger WHERE session=? AND message_id=?", row.Key, message).Scan(&p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	save("msg_a", "")
	save("msg_a", "msg_u1")
	if got := parent("msg_a"); got != "msg_u1" {
		t.Fatalf("learned %q", got)
	}
	save("msg_a", "msg_u2")
	save("msg_a", "")
	if got := parent("msg_a"); got != "msg_u1" {
		t.Fatalf("a later read moved the response to %q", got)
	}
	// Sent while its user message was not known: its trace was its own.
	save("msg_b", "")
	if _, err := db.Exec("INSERT INTO usage_export(session,message_id,exported) VALUES(?,?,1)", row.Key, "msg_b"); err != nil {
		t.Fatal(err)
	}
	save("msg_b", "msg_u1")
	if got := parent("msg_b"); got != "msg_b" {
		t.Fatalf("a response sent as its own turn moved to %q", got)
	}
}

// The newest page of a long turn starts with responses whose user message is
// on an older page. While the export is on a head read or the sweep finds it
// there (or in the ledger, once a response of theirs is stored with it); with
// the export off nothing more is read.
func TestUsageReadsFindTheUserMessageOfAPagesFirstResponses(t *testing.T) {
	fake := &pagedUsageNative{history: usageTurn("msg_u1", "", 150, 1_700_000_000_000)}
	s, _ := historyTestState(t, "v2", fake.handler)
	db, ledger := openUsageTestDB(t, filepath.Join(t.TempDir(), "projects.sqlite"))
	defer db.Close()
	s.usage = ledger
	ctx := context.Background()
	key := "provider~ses_one"
	if ok, err := s.ingestUsageHead(ctx, key); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if reads := fake.reads(); !slices.Equal(reads, []string{""}) {
		t.Fatalf("the export is off, yet %v were read", reads)
	}
	exportOn(t, s, "http://127.0.0.1:1")
	if ok, err := s.ingestUsageHead(ctx, key); !ok || err != nil {
		t.Fatal(ok, err)
	}
	parents := ledgerParents(t, s, key)
	if len(parents) != 100 || parents["msg_051"] != "msg_u1" || parents["msg_150"] != "msg_u1" {
		t.Fatalf("parents %v", parents)
	}
	if reads := fake.reads(); !slices.Equal(reads, []string{"", "", "before-51"}) {
		t.Fatalf("reads %v", reads)
	}
	// Known now: the ledger answers, no older page is read.
	if ok, err := s.ingestUsageHead(ctx, key); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if reads := fake.reads(); len(reads) != 4 {
		t.Fatalf("reads %v", reads)
	}
	// The sweep reads the older page itself; its responses follow the user
	// message on it.
	for _, prev := range []usageProgress{{}, {Cursor: historyCursor{Native: "before-51"}}} {
		prev.Owner = searchOwner(s.sessions[key], "/tmp/one", "")
		prev.Fork = usageFork{Known: true}
		if ok, err := s.ingestUsagePage(ctx, key, prev); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	parents = ledgerParents(t, s, key)
	for message, parent := range parents {
		if parent != "msg_u1" {
			t.Fatalf("%s answers %q", message, parent)
		}
	}
	if len(parents) != 150 || len(fake.reads()) != 6 {
		t.Fatalf("%d rows, reads %v", len(parents), fake.reads())
	}
}

// A first response with no user message before it in the whole history, or
// none within the pages a read looks through, is its own turn.
func TestUsageResponseWithNoUserMessageFoundIsItsOwnTurn(t *testing.T) {
	ctx := context.Background()
	key := "provider~ses_one"
	for _, tc := range []struct {
		name    string
		history []obj
		reads   []string
	}{
		{"the history starts with responses", usageTurn("msg_u1", "", 40, 1_700_000_000_000)[1:], []string{""}},
		// The newest page and usageParentPages older ones hold no user message.
		{"too far back", usageTurn("msg_u1", "", 100*(usageParentPages+1)+20, 1_700_000_000_000),
			[]string{"", "before-421", "before-321", "before-221", "before-121"}},
	} {
		fake := &pagedUsageNative{history: tc.history}
		s, _ := historyTestState(t, "v2", fake.handler)
		db, ledger := openUsageTestDB(t, filepath.Join(t.TempDir(), "projects.sqlite"))
		s.usage = ledger
		exportOn(t, s, "http://127.0.0.1:1")
		if ok, err := s.ingestUsageHead(ctx, key); !ok || err != nil {
			t.Fatal(tc.name, ok, err)
		}
		parents := ledgerParents(t, s, key)
		if len(parents) == 0 {
			t.Fatalf("%s: nothing stored", tc.name)
		}
		for message, parent := range parents {
			if parent != message {
				t.Fatalf("%s: %s answers %q", tc.name, message, parent)
			}
		}
		if reads := fake.reads(); !slices.Equal(reads, tc.reads) {
			t.Fatalf("%s: reads %v", tc.name, reads)
		}
		db.Close()
	}
}

// A browser reading the newest page of a long turn while the export is on
// sees responses whose user message is on an older page. They are left to
// the head read after the run, which finds it, so that each response is sent
// once in its question's trace and the question is one turn.
func TestUsageResponsesOfALongTurnAreSentInOneTrace(t *testing.T) {
	withSettle(t, 0)
	h := newTelemetryHarness(t)
	rec, server := newReceiver(t, nil)
	h.enable(server.URL, nil, 1)
	fake := &pagedUsageNative{history: usageTurn("msg_u1", "", 80, 1_700_000_000_000)}
	s, mux := historyTestState(t, "v2", fake.handler)
	ledger, err := initUsageLedger(h.db)
	if err != nil {
		t.Fatal(err)
	}
	s.usage, s.telemetry = ledger, h.tel
	key := "provider~ses_one"
	ctx := context.Background()
	if err := s.usage.setFork(ctx, s.sessions[key], usageFork{Known: true}); err != nil {
		t.Fatal(err)
	}
	// The browser shows the newest 60 responses during the run.
	if w := historyTestGET(mux, key, "?limit=60"); w.Code != 200 {
		t.Fatalf("history %d %s", w.Code, w.Body)
	}
	waitFor(t, func() bool { return len(s.usage.reads) == 0 })
	h.tel.round(ctx)
	// The run ended: the head read.
	if ok, err := s.ingestUsageHead(ctx, key); !ok || err != nil {
		t.Fatal(ok, err)
	}
	h.tel.round(ctx)
	h.tel.round(ctx)
	trace := otlpID(16, "trace", key, "msg_u1")
	chats := rec.named("chat ")
	if len(chats) != 80 {
		t.Fatalf("%d responses sent", len(chats))
	}
	for _, chat := range chats {
		if chat.TraceID != trace || chat.ParentSpanID != otlpID(8, "turn", key, "msg_u1") {
			t.Fatalf("a response outside its question's trace: %+v", chat)
		}
	}
	if turns := rec.named("invoke_agent"); len(turns) != 1 || turns[0].TraceID != trace {
		t.Fatalf("turns %+v", turns)
	}
}
