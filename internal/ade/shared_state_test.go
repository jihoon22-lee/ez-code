package ade

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// sharedFixture is a Daemon's shared-state routes behind admission, over a
// registry of its own, with two sessions it knows.
type sharedFixture struct {
	t         *testing.T
	s         *State
	admission *releaseAdmission
	handler   http.Handler
}

func newSharedFixture(t *testing.T) *sharedFixture {
	t.Helper()
	s, _ := storeFixture(t)
	admission, err := openReleaseAdmission(s.registry.db)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	for _, key := range []string{"v2~a", "v2~b"} {
		s.sessions[key] = Session{Key: key, Provider: "v2", Native: strings.TrimPrefix(key, "v2~")}
	}
	s.mu.Unlock()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /ipc/update/admission", admission.change)
	s.sharedRoutes(mux)
	return &sharedFixture{t, s, admission, admission.wrap(mux)}
}

func (f *sharedFixture) send(method, path string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	raw := ""
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			f.t.Fatal(err)
		}
		raw = string(b)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(raw)))
	return rec
}

type sharedWritten struct {
	Revision int64 `json:"revision"`
	Taken    bool  `json:"taken"`
}

func (f *sharedFixture) put(path string, body any) sharedWritten {
	f.t.Helper()
	rec := f.send("PUT", path, body)
	if rec.Code != http.StatusOK {
		f.t.Fatalf("PUT %s: %d %s", path, rec.Code, rec.Body)
	}
	var out sharedWritten
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		f.t.Fatal(err)
	}
	return out
}

type sharedListed struct {
	Drafts []sharedDraftRow `json:"drafts"`
	Pins   []sharedPinRow   `json:"pins"`
}

func (f *sharedFixture) list() sharedListed {
	f.t.Helper()
	rec := f.send("GET", "/api/shared", nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		f.t.Fatalf("GET /api/shared: %d %s (Cache-Control %q)", rec.Code, rec.Body, rec.Header().Get("Cache-Control"))
	}
	var out sharedListed
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		f.t.Fatal(err)
	}
	if out.Drafts == nil || out.Pins == nil {
		f.t.Fatalf("a list is null: %s", rec.Body)
	}
	return out
}

func TestTheDaemonAnnouncesSharedState(t *testing.T) {
	if !slices.Contains(daemonFeatures, "shared-state-v1") {
		t.Fatal("shared-state-v1 is not announced")
	}
	// A new Gateway must keep working with a Daemon that shares nothing.
	if slices.Contains(gatewayFeatures, "shared-state-v1") {
		t.Fatal("the Gateway requires shared-state-v1 of its Daemon")
	}
	if !gatewayAreas["shared"] {
		t.Fatal("the Gateway does not name /api/shared when the Daemon is out of reach")
	}
}

// A draft is written, read back, replaced and cleared, and every change has
// a revision greater than the one before, across drafts and pins.
func TestSharedValuesAreNumberedInOneGrowingOrder(t *testing.T) {
	f := newSharedFixture(t)
	if got := f.list(); len(got.Drafts) != 0 || len(got.Pins) != 0 {
		t.Fatalf("a new store lists %+v", got)
	}
	floor := time.Now().UnixMicro()
	first := f.put("/api/sessions/v2~a/draft", obj{"text": "테스트를 실행해 줘"})
	if !first.Taken || first.Revision < floor {
		t.Fatalf("first write = %+v, want a revision of at least the clock's %d", first, floor)
	}
	revisions := []int64{first.Revision}
	revisions = append(revisions, f.put("/api/sessions/v2~a/pin", obj{"pinned": true}).Revision)
	revisions = append(revisions, f.put("/api/sessions/v2~b/draft", obj{"text": "다른 세션의 글"}).Revision)
	revisions = append(revisions, f.put("/api/sessions/v2~a/draft", obj{"text": "고친 글"}).Revision)
	revisions = append(revisions, f.put("/api/sessions/v2~a/pin", obj{"pinned": false}).Revision)
	cleared := f.put("/api/sessions/v2~a/draft", obj{"text": ""})
	revisions = append(revisions, cleared.Revision)
	for i := 1; i < len(revisions); i++ {
		if revisions[i] <= revisions[i-1] {
			t.Fatalf("revisions %v do not grow", revisions)
		}
	}
	got := f.list()
	want := sharedListed{
		// The cleared draft and the removed pin stay as rows: "cleared" is
		// newer than the text it cleared.
		Drafts: []sharedDraftRow{{"v2~a", "", false, cleared.Revision}, {"v2~b", "다른 세션의 글", false, revisions[2]}},
		Pins:   []sharedPinRow{{"v2~a", false, revisions[4]}},
	}
	if !slices.Equal(got.Drafts, want.Drafts) || !slices.Equal(got.Pins, want.Pins) {
		t.Fatalf("listed %+v, want %+v", got, want)
	}
}

// A revision never goes back: not below what was given before a restart, and
// not below the clock when a rollback restored a registry with older rows.
func TestSharedRevisionsNeverGoBack(t *testing.T) {
	f := newSharedFixture(t)
	// A row from the future (a clock that was set back since).
	ahead := time.Now().Add(48 * time.Hour).UnixMicro()
	if _, err := f.s.registry.db.Exec("INSERT INTO shared_values(kind,session,value,revision,updated) VALUES('pin','v2~b','1',?,0)", ahead); err != nil {
		t.Fatal(err)
	}
	if got := f.put("/api/sessions/v2~a/draft", obj{"text": "글"}); got.Revision != ahead+1 {
		t.Fatalf("revision %d after a row at %d", got.Revision, ahead)
	}
	// Rows restored from long ago: the clock is the floor.
	if _, err := f.s.registry.db.Exec("UPDATE shared_values SET revision=7"); err != nil {
		t.Fatal(err)
	}
	floor := time.Now().UnixMicro()
	if got := f.put("/api/sessions/v2~a/draft", obj{"text": "다시 쓴 글"}); got.Revision < floor {
		t.Fatalf("revision %d is below the clock's %d", got.Revision, floor)
	}
}

// An offer is what a browser makes of a value the Daemon has no row for: it
// is taken once, and never replaces a row, a cleared one included.
func TestASharedOfferNeverReplacesARow(t *testing.T) {
	f := newSharedFixture(t)
	offered := f.put("/api/sessions/v2~a/draft", obj{"text": "이 기기에만 있던 글", "ifAbsent": true})
	if !offered.Taken {
		t.Fatalf("an offer for a session without a row = %+v", offered)
	}
	again := f.put("/api/sessions/v2~a/draft", obj{"text": "다른 기기에만 있던 글", "ifAbsent": true})
	if again.Taken || again.Revision != offered.Revision {
		t.Fatalf("a second offer = %+v, want the row at %d kept", again, offered.Revision)
	}
	cleared := f.put("/api/sessions/v2~a/draft", obj{"text": ""})
	late := f.put("/api/sessions/v2~a/draft", obj{"text": "보낸 뒤에 도착한 옛 글", "ifAbsent": true})
	if late.Taken || late.Revision != cleared.Revision {
		t.Fatalf("an offer over a cleared draft = %+v", late)
	}
	if got := f.list().Drafts; len(got) != 1 || got[0].Text != "" {
		t.Fatalf("drafts = %+v", got)
	}
	pin := f.put("/api/sessions/v2~a/pin", obj{"pinned": true, "ifAbsent": true})
	if again := f.put("/api/sessions/v2~a/pin", obj{"pinned": false, "ifAbsent": true}); !pin.Taken || again.Taken || again.Revision != pin.Revision {
		t.Fatalf("pin offers = %+v then %+v", pin, again)
	}
}

// Every browser is told that a row changed, and which; the text goes to no
// event, and an offer that was not taken tells nobody.
func TestASharedChangeIsAnnouncedWithoutItsText(t *testing.T) {
	f := newSharedFixture(t)
	const secret = "아직 보내지 않은 비밀 문장"
	written := f.put("/api/sessions/v2~a/draft", obj{"text": secret})
	f.put("/api/sessions/v2~a/draft", obj{"text": "다른 글", "ifAbsent": true})
	f.s.mu.Lock()
	history := slices.Clone(f.s.history)
	f.s.mu.Unlock()
	if len(history) != 1 || history[0].Kind != "shared" || history[0].Key != "" {
		t.Fatalf("events = %+v", history)
	}
	var data struct {
		Kind, Session string
		Revision      int64
	}
	if err := json.Unmarshal(history[0].Data, &data); err != nil || data.Kind != "draft" || data.Session != "v2~a" || data.Revision != written.Revision {
		t.Fatalf("event data = %s (%v)", history[0].Data, err)
	}
	if strings.Contains(string(history[0].Data), secret) || strings.Contains(string(history[0].Data), "text") {
		t.Fatalf("the event carries the draft: %s", history[0].Data)
	}
	if events := f.s.diag.recent(16); len(events) != 0 {
		t.Fatalf("diagnostic events = %+v", events)
	}
}

func TestSharedWritesAreRefusedForWhatTheDaemonDoesNotKeep(t *testing.T) {
	f := newSharedFixture(t)
	if rec := f.send("PUT", "/api/sessions/v2~unknown/draft", obj{"text": "글"}); rec.Code != http.StatusNotFound {
		t.Fatalf("a session the Daemon does not know: %d %s", rec.Code, rec.Body)
	}
	if rec := f.send("PUT", "/api/sessions/v2~unknown/pin", obj{"pinned": true}); rec.Code != http.StatusNotFound {
		t.Fatalf("a pin for a session the Daemon does not know: %d %s", rec.Code, rec.Body)
	}
	if rec := f.send("PUT", "/api/sessions/v2~a/draft", obj{"text": strings.Repeat("가", sharedDraftBytes/3+1)}); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("a draft over the limit: %d", rec.Code)
	}
	f.put("/api/sessions/v2~a/draft", obj{"text": strings.Repeat("가", sharedDraftBytes/3)})
	if rec := f.send("PUT", "/api/sessions/v2~a/draft", obj{"text": "글", "extra": 1}); rec.Code != http.StatusBadRequest {
		t.Fatalf("an unknown field: %d", rec.Code)
	}
	if got := f.list(); len(got.Drafts) != 1 || len(got.Pins) != 0 {
		t.Fatalf("listed %d drafts and %d pins", len(got.Drafts), len(got.Pins))
	}
}

// There is room for sharedKeys sessions of each kind. A session that has a
// row can still change it when the room is used up; a new one is refused.
func TestSharedRowsHaveALimit(t *testing.T) {
	f := newSharedFixture(t)
	tx, err := f.s.registry.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < sharedKeys-1; i++ {
		if _, err = tx.Exec("INSERT INTO shared_values(kind,session,value,revision,updated) VALUES('draft',?,'',?,0)", "v2~old"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+strings.Repeat("y", i/26), i+1); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	f.put("/api/sessions/v2~a/draft", obj{"text": "마지막 자리"})
	if rec := f.send("PUT", "/api/sessions/v2~b/draft", obj{"text": "자리가 없는 글"}); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), errSharedFull.Error()) {
		t.Fatalf("a new session past the limit: %d %s", rec.Code, rec.Body)
	}
	if rec := f.send("PUT", "/api/sessions/v2~b/draft", obj{"text": "자리가 없는 글", "ifAbsent": true}); rec.Code != http.StatusConflict {
		t.Fatalf("an offer past the limit: %d %s", rec.Code, rec.Body)
	}
	f.put("/api/sessions/v2~a/draft", obj{"text": "있던 자리는 고칠 수 있다"})
	// The limit is per kind: pins have their own room.
	f.put("/api/sessions/v2~b/pin", obj{"pinned": true})
}

// Typing is not Daemon activity: it does not move the watermark a rollback
// compares. An update still holds a write back, with the code that tells a
// browser to keep the value and send it again.
func TestSharedWritesAreNotActivityAndWaitForAnUpdate(t *testing.T) {
	f := newSharedFixture(t)
	f.put("/api/sessions/v2~a/draft", obj{"text": "글"})
	f.put("/api/sessions/v2~a/pin", obj{"pinned": true})
	if got := f.admission.watermark.Load(); got != 0 {
		t.Fatalf("a draft and a pin moved the activity watermark to %d", got)
	}
	token := strings.Repeat("a", 64)
	if rec := f.send("POST", "/ipc/update/admission", obj{"action": "freeze", "token": token}); rec.Code != http.StatusNoContent {
		t.Fatalf("freeze: %d %s", rec.Code, rec.Body)
	}
	rec := f.send("PUT", "/api/sessions/v2~a/draft", obj{"text": "업데이트 중에 쓴 글"})
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get(errorCodeHeader) != codeUpdateHeld {
		t.Fatalf("a write during an update: %d %s with code %q", rec.Code, rec.Body, rec.Header().Get(errorCodeHeader))
	}
	// Reading stays possible, and shows what was there.
	if got := f.list().Drafts; len(got) != 1 || got[0].Text != "글" {
		t.Fatalf("drafts during an update = %+v", got)
	}
}

// A store that cannot be written answers with the code that means "keep it
// and send it again", for the write and for the read.
func TestSharedRequestsOverAStoreThatFailsCarryTheStoreCode(t *testing.T) {
	f := newSharedFixture(t)
	f.s.registry.db.Close()
	if rec := f.send("GET", "/api/shared", nil); rec.Code != http.StatusServiceUnavailable || rec.Header().Get(errorCodeHeader) != codeStoreUnavailable {
		t.Fatalf("read: %d with code %q", rec.Code, rec.Header().Get(errorCodeHeader))
	}
	if rec := f.send("PUT", "/api/sessions/v2~a/pin", obj{"pinned": true}); rec.Code != http.StatusServiceUnavailable || rec.Header().Get(errorCodeHeader) != codeStoreUnavailable {
		t.Fatalf("write: %d with code %q", rec.Code, rec.Header().Get(errorCodeHeader))
	}
}

// A session deleted while its draft is being written leaves no row: a
// deletion forgets the session first and removes its rows after, so a write
// that lands in between is taken out by the write itself.
func TestASharedWriteForASessionThatGoesMeanwhileLeavesNoRow(t *testing.T) {
	f := newSharedFixture(t)
	f.put("/api/sessions/v2~b/draft", obj{"text": "다른 세션의 글"})
	// The moment between the check and the row: the session is forgotten
	// and its rows are purged, as a deletion does, before the write lands.
	var once bool
	forget := func() {
		if once {
			return
		}
		once = true
		f.s.mu.Lock()
		f.s.removeSession("v2~a")
		f.s.mu.Unlock()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/sessions/{key}/draft", func(w http.ResponseWriter, r *http.Request) {
		f.s.putSharedAfter(w, r, sharedDrafts, "지워지는 세션의 글", false, false, forget)
	})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/sessions/v2~a/draft", strings.NewReader("{}")))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("a write for a session that went meanwhile: %d %s", rec.Code, rec.Body)
	}
	got := f.list()
	if len(got.Drafts) != 1 || got.Drafts[0].Session != "v2~b" {
		t.Fatalf("drafts = %+v, want only the other session's", got.Drafts)
	}
	// Nobody is told of a row that is not there.
	f.s.mu.Lock()
	announced := 0
	for _, event := range f.s.history {
		if event.Kind == "shared" {
			announced++
		}
	}
	f.s.mu.Unlock()
	if announced != 1 {
		t.Fatalf("%d shared events, want only the other session's write", announced)
	}
}

func TestTheDaemonAnnouncesSharedRowsOnTheStream(t *testing.T) {
	if !slices.Contains(daemonFeatures, "shared-state-v2") {
		t.Fatal("shared-state-v2 is not announced")
	}
	// A v0.9.0 Daemon behind a new Gateway lacks it: the web falls back to v1.
	if slices.Contains(gatewayFeatures, "shared-state-v2") {
		t.Fatal("the Gateway requires shared-state-v2 of its Daemon")
	}
}

// sharedEvents is what the Daemon emitted as shared events, oldest first.
func (f *sharedFixture) sharedEvents() []map[string]any {
	f.t.Helper()
	return sharedEventsOf(f.t, f.s)
}

func sharedEventsOf(t *testing.T, s *State) []map[string]any {
	t.Helper()
	s.mu.Lock()
	history := slices.Clone(s.history)
	s.mu.Unlock()
	var out []map[string]any
	for _, e := range history {
		if e.Kind != "shared" {
			continue
		}
		var data map[string]any
		if err := json.Unmarshal(e.Data, &data); err != nil {
			t.Fatal(err)
		}
		out = append(out, data)
	}
	return out
}

func TestASharedEventCarriesAPinOrAClearedDraftButNeverText(t *testing.T) {
	f := newSharedFixture(t)
	const secret = "아직 보내지 않은 문장"
	f.put("/api/sessions/v2~a/pin", obj{"pinned": true})
	f.put("/api/sessions/v2~a/pin", obj{"pinned": false})
	f.put("/api/sessions/v2~a/draft", obj{"text": secret})
	cleared := f.put("/api/sessions/v2~a/draft", obj{"text": ""})
	events := f.sharedEvents()
	if len(events) != 4 {
		t.Fatalf("events = %v", events)
	}
	if events[0]["pinned"] != true || events[1]["pinned"] != false {
		t.Fatalf("pin events = %v, %v", events[0], events[1])
	}
	if _, ok := events[2]["cleared"]; ok || len(events[2]) != 3 {
		t.Fatalf("a draft with text is announced with more than which row changed: %v", events[2])
	}
	if events[3]["cleared"] != true || events[3]["revision"] != float64(cleared.Revision) {
		t.Fatalf("cleared draft event = %v", events[3])
	}
	for _, e := range events {
		raw, _ := json.Marshal(e)
		if strings.Contains(string(raw), secret) || strings.Contains(string(raw), "text") {
			t.Fatalf("an event carries the draft: %s", raw)
		}
	}
}

func TestTheSharedListCanBeReadForOneSession(t *testing.T) {
	f := newSharedFixture(t)
	a := f.put("/api/sessions/v2~a/draft", obj{"text": "에이"})
	f.put("/api/sessions/v2~b/draft", obj{"text": "비"})
	pin := f.put("/api/sessions/v2~a/pin", obj{"pinned": true})
	rec := f.send("GET", "/api/shared?session=v2~a", nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET: %d %s", rec.Code, rec.Body)
	}
	var out sharedListed
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(out.Drafts, []sharedDraftRow{{"v2~a", "에이", false, a.Revision}}) || !slices.Equal(out.Pins, []sharedPinRow{{"v2~a", true, pin.Revision}}) {
		t.Fatalf("one session's rows = %+v", out)
	}
	if rec := f.send("GET", "/api/shared?session=v2~none", nil); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"drafts":[],"pins":[]}` {
		t.Fatalf("a session without rows: %d %s", rec.Code, rec.Body)
	}
	if got := f.list(); len(got.Drafts) != 2 {
		t.Fatalf("the whole list = %+v", got)
	}
}

type promptDraftAnswer struct {
	Status        string `json:"status"`
	DraftRevision int64  `json:"draftRevision"`
}

func (f *titleFixture) draftRow() sharedValue {
	f.t.Helper()
	rows, err := f.s.registry.listShared(context.Background(), sharedDrafts, "")
	if err != nil || len(rows) != 1 {
		f.t.Fatalf("draft rows = %+v (%v)", rows, err)
	}
	return rows[0]
}

func (f *titleFixture) promptAnswer(body obj) promptDraftAnswer {
	f.t.Helper()
	w := f.prompt(body)
	if w.Code != http.StatusAccepted {
		f.t.Fatalf("prompt returned %d: %s", w.Code, w.Body)
	}
	var out promptDraftAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func TestAPromptThatAsksClearsItsSessionsDraftOnceTheDaemonTakesIt(t *testing.T) {
	f := newTitleFixture(t)
	ctx := context.Background()
	typed, _, err := f.s.registry.writeShared(ctx, sharedDrafts, f.row.Key, "보낼 글", false)
	if err != nil {
		t.Fatal(err)
	}
	body := obj{"text": "보낼 글", "requestId": token()[:32], "clearDraft": true}
	answer := f.promptAnswer(body)
	row := f.draftRow()
	if answer.DraftRevision <= typed || row.Value != "" || row.Revision != answer.DraftRevision {
		t.Fatalf("answer %+v, row %+v (typed at %d)", answer, row, typed)
	}
	events := sharedEventsOf(t, f.s)
	if len(events) != 1 || events[0]["cleared"] != true || events[0]["session"] != f.row.Key || events[0]["revision"] != float64(answer.DraftRevision) {
		t.Fatalf("events = %v", events)
	}

	// The user typed again; the same request sent again (its answer was
	// lost) is answered from its receipt and clears nothing.
	if _, _, err := f.s.registry.writeShared(ctx, sharedDrafts, f.row.Key, "다음 글", false); err != nil {
		t.Fatal(err)
	}
	again := f.promptAnswer(body)
	if again.DraftRevision != 0 || f.draftRow().Value != "다음 글" {
		t.Fatalf("a replay cleared the draft: %+v, row %+v", again, f.draftRow())
	}
}

func TestAPromptThatDoesNotAskOrIsRefusedLeavesTheDraft(t *testing.T) {
	f := newTitleFixture(t)
	ctx := context.Background()
	if _, _, err := f.s.registry.writeShared(ctx, sharedDrafts, f.row.Key, "남는 글", false); err != nil {
		t.Fatal(err)
	}
	if w := f.prompt(obj{"text": "  ", "requestId": token()[:32], "clearDraft": true}); w.Code != http.StatusBadRequest {
		t.Fatalf("an empty prompt: %d %s", w.Code, w.Body)
	}
	if answer := f.promptAnswer(obj{"text": "보낸 글", "requestId": token()[:32]}); answer.DraftRevision != 0 {
		t.Fatalf("answer = %+v", answer)
	}
	if row := f.draftRow(); row.Value != "남는 글" {
		t.Fatalf("row = %+v", row)
	}
	if events := sharedEventsOf(t, f.s); len(events) != 0 {
		t.Fatalf("events = %v", events)
	}
}

func TestSharedDraftOnlyRecordsPresenceOfUnsentReferences(t *testing.T) {
	f := newSharedFixture(t)
	const path = "/api/sessions/v2~a/draft"
	first := f.put(path, obj{"text": "첨부를 비교해 줘", "hasReferences": true})
	if got := f.list().Drafts; len(got) != 1 || !got[0].HasReferences || got[0].Revision != first.Revision {
		t.Fatalf("missing warning: %+v", got)
	}
	if got := f.send("PUT", path, obj{"text": "other", "references": []string{"file"}}); got.Code != 400 {
		t.Fatalf("unexpected reference data accepted: %d", got.Code)
	}
	f.put(path, obj{"text": "", "hasReferences": true})
	if got := f.sharedEvents(); len(got) != 2 || len(got[1]) != 3 || got[1]["cleared"] != nil {
		t.Fatalf("a draft with attachments alone must be fetched: %+v", got)
	}
	f.put(path, obj{"text": ""})
	if got := f.list().Drafts; len(got) != 1 || got[0].HasReferences || got[0].Text != "" {
		t.Fatalf("clear left a stale warning: %+v", got)
	}
}
