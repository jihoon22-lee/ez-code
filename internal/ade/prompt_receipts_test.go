package ade

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func promptTestState(t *testing.T, file string) *State {
	t.Helper()
	db, err := sql.Open("sqlite3", file)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	applyTestStoreSchema(t, db)
	s := newState()
	lifetime, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	s.lifetime = lifetime
	s.registry = &projectRegistry{db: db}
	return s
}

func TestPromptReceiptReservationSurvivesConcurrentLostResponses(t *testing.T) {
	var writes atomic.Int32
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			writes.Add(1)
			w.WriteHeader(502)
			return
		}
		http.NotFound(w, r)
	}))
	defer native.Close()
	ctx := context.Background()
	p := &Provider{Config: Config{ID: "one", Protocol: "v2", Profile: t.TempDir()}, projectID: "project", workspaceID: "workspace", workspace: t.TempDir(), epoch: "first", client: native.Client(), address: native.URL}
	file := filepath.Join(t.TempDir(), "receipts.sqlite")
	s := promptTestState(t, file)
	p.workspace = initTestGitRepo(t)
	s.projects[p.projectID] = Project{ID: p.projectID, Workspaces: []Workspace{{ID: p.workspaceID, Directory: p.workspace}}}
	row := Session{Key: "one~ses_1", Native: "ses_1", Project: p.projectID, Workspace: p.workspaceID}
	id := token()[:32]
	var concurrent sync.WaitGroup
	for range 8 {
		concurrent.Go(func() {
			r, err := s.submitIdentifiedPrompt(ctx, p, row, id, "hello")
			if err != nil || r.Status != "uncertain" {
				t.Errorf("concurrent submit: %+v %v", r, err)
			}
		})
	}
	concurrent.Wait()
	if writes.Load() != 1 {
		t.Fatal("Native writes", writes.Load())
	}
	checkpoints, err := s.listCheckpoints(row.Key)
	if err != nil || len(checkpoints) != 1 {
		t.Fatalf("concurrent retry created %d checkpoints: %v", len(checkpoints), err)
	}
	var message string
	if err := s.registry.db.QueryRow("SELECT message_id FROM prompt_receipts WHERE request_id=?", id).Scan(&message); err != nil || checkpoints[0].MessageID != message {
		t.Fatalf("checkpoint did not bind the dispatched Native message: %v", err)
	}
	s = promptTestState(t, file)
	p.epoch = "restarted"
	for _, test := range []struct {
		session, text string
		want          error
	}{{"ses_1", "hello", nil}, {"ses_1", "changed", errPromptConflict}, {"ses_2", "hello", errPromptConflict}} {
		row.Native = test.session
		_, err := s.submitIdentifiedPrompt(ctx, p, row, id, test.text)
		if !errors.Is(err, test.want) {
			t.Fatal(test, err)
		}
	}
	p.workspace = t.TempDir()
	row.Native = "ses_1"
	if _, err := s.submitIdentifiedPrompt(ctx, p, row, id, "hello"); !errors.Is(err, errPromptConflict) {
		t.Fatal("rebound workspace", err)
	}
	if writes.Load() != 1 {
		t.Fatal("Native writes after reopen", writes.Load())
	}
}

// fenceTestSetup is a provider whose Native records POSTs and answers 502
// (the receipt stays uncertain) and 404 to reads.
func fenceTestSetup(t *testing.T) (*State, *Provider, Session, *atomic.Int32) {
	t.Helper()
	var writes atomic.Int32
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			writes.Add(1)
			w.WriteHeader(502)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(native.Close)
	p := &Provider{Config: Config{ID: "one", Protocol: "v2", Profile: t.TempDir()}, projectID: "project", workspaceID: "workspace", epoch: "first", client: native.Client(), address: native.URL}
	s := promptTestState(t, filepath.Join(t.TempDir(), "receipts.sqlite"))
	p.workspace = initTestGitRepo(t)
	s.projects[p.projectID] = Project{ID: p.projectID, Workspaces: []Workspace{{ID: p.workspaceID, Directory: p.workspace}}}
	row := Session{Key: "one~ses_1", Native: "ses_1", Project: p.projectID, Workspace: p.workspaceID}
	return s, p, row, &writes
}

func TestPromptReceiptFenceBlocksLateOriginal(t *testing.T) {
	s, p, row, writes := fenceTestSetup(t)
	ctx := context.Background()
	id := token()[:32]
	rec, err := s.abandonPromptReceipt(ctx, p, row, id)
	if err != nil || rec.Status != "abandoned" || rec.Message != "" {
		t.Fatalf("fence: %+v %v", rec, err)
	}
	// Idempotent: a repeated abandon reports the same fence.
	if again, err := s.abandonPromptReceipt(ctx, p, row, id); err != nil || again.Status != "abandoned" {
		t.Fatalf("repeat fence: %+v %v", again, err)
	}
	// The original POST arrives late: it must never reach Native.
	if _, err := s.submitIdentifiedPrompt(ctx, p, row, id, "hello"); !errors.Is(err, errPromptConflict) {
		t.Fatal("late original after fence", err)
	}
	if writes.Load() != 0 {
		t.Fatal("Native writes after fence", writes.Load())
	}
	// The receipt reads as abandoned, never as a message ID.
	got, err := findPromptReceipt(ctx, s.registry.db, id, mustBinding(t, p, row))
	if err != nil || got.Status != "abandoned" || got.Message != "" {
		t.Fatalf("fenced receipt: %+v %v", got, err)
	}
}

func mustBinding(t *testing.T, p *Provider, row Session) string {
	t.Helper()
	binding, err := promptBinding(p, row.Native)
	if err != nil {
		t.Fatal(err)
	}
	return binding
}

func TestPromptReceiptFenceReturnsExistingReceipt(t *testing.T) {
	s, p, row, writes := fenceTestSetup(t)
	ctx := context.Background()
	id := token()[:32]
	sent, err := s.submitIdentifiedPrompt(ctx, p, row, id, "hello")
	if err != nil || sent.Status != "uncertain" {
		t.Fatalf("submit: %+v %v", sent, err)
	}
	rec, err := s.abandonPromptReceipt(ctx, p, row, id)
	if err != nil || rec.Status != "uncertain" || rec.Message != sent.Message {
		t.Fatalf("fence over uncertain receipt: %+v %v", rec, err)
	}
	if err := sent.settle(ctx, s.registry.db, "accepted"); err != nil {
		t.Fatal(err)
	}
	rec, err = s.abandonPromptReceipt(ctx, p, row, id)
	if err != nil || rec.Status != "accepted" || rec.Message != sent.Message {
		t.Fatalf("fence over accepted receipt: %+v %v", rec, err)
	}
	var hash, status string
	if err := s.registry.db.QueryRow("SELECT body_hash,status FROM prompt_receipts WHERE request_id=?", id).Scan(&hash, &status); err != nil || hash != handoffDigest("hello") || status != "accepted" {
		t.Fatalf("fence changed the receipt: %q %q %v", hash, status, err)
	}
	// Replaying the original still works and does not dispatch again.
	if again, err := s.submitIdentifiedPrompt(ctx, p, row, id, "hello"); err != nil || again.Status != "accepted" {
		t.Fatalf("replay: %+v %v", again, err)
	}
	if writes.Load() != 1 {
		t.Fatal("Native writes", writes.Load())
	}
}

func TestPromptReceiptFenceRacesOriginal(t *testing.T) {
	s, p, row, writes := fenceTestSetup(t)
	ctx := context.Background()
	for i := range 24 {
		// Each round is its own prompt. This Native reports no run, so the
		// round before would hold the session; its run is taken as over.
		s.mu.Lock()
		delete(s.submitting, row.Key)
		s.mu.Unlock()
		id := token()[:32]
		before := writes.Load()
		var sent, fenced promptReceipt
		var sendErr, fenceErr error
		var race sync.WaitGroup
		race.Go(func() { sent, sendErr = s.submitIdentifiedPrompt(ctx, p, row, id, "hello") })
		race.Go(func() { fenced, fenceErr = s.abandonPromptReceipt(ctx, p, row, id) })
		race.Wait()
		if fenceErr != nil {
			t.Fatal(i, fenceErr)
		}
		dispatched := writes.Load() - before
		switch fenced.Status {
		case "abandoned":
			if !errors.Is(sendErr, errPromptConflict) || dispatched != 0 {
				t.Fatalf("%d: fence won but original %+v %v dispatched %d", i, sent, sendErr, dispatched)
			}
		case "uncertain", "accepted":
			if sendErr != nil || fenced.Message != sent.Message || dispatched != 1 {
				t.Fatalf("%d: original won but %+v / %+v %v dispatched %d", i, fenced, sent, sendErr, dispatched)
			}
		default:
			t.Fatalf("%d: unexpected fence result %+v", i, fenced)
		}
	}
}

// Put the winning row between the lookup and the reservation. A replay
// gets the original message, a conflicting body gets an error, and neither
// can send a second prompt to Native.
func TestPromptReceiptRaceDuringReservation(t *testing.T) {
	for _, tc := range []struct {
		name, hashSQL string
		want          error
	}{
		{"same body", "NEW.body_hash", nil},
		{"different body", "'other-body'", errPromptConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, row, writes := fenceTestSetup(t)
			db := s.registry.db
			if _, err := db.Exec(`CREATE TEMP TRIGGER win_reservation BEFORE INSERT ON prompt_receipts
				WHEN NEW.status = 'uncertain' BEGIN
					INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status,created)
					VALUES(NEW.request_id,NEW.binding,` + tc.hashSQL + `,'msg_winner','accepted',NEW.created);
				END`); err != nil {
				t.Fatal(err)
			}
			id := token()[:32]
			rec, err := s.submitIdentifiedPrompt(t.Context(), p, row, id, "new body")
			if !errors.Is(err, tc.want) || rec.Message != "msg_winner" || rec.fresh || writes.Load() != 0 {
				t.Fatalf("retry: receipt %+v, err %v, Native writes %d", rec, err, writes.Load())
			}
			stored, err := findPromptReceipt(t.Context(), db, id, mustBinding(t, p, row))
			if err != nil || stored.Status != "accepted" || stored.Message != rec.Message || stored.bodyHash != rec.bodyHash {
				t.Fatalf("winning receipt after retry: %+v, %v", stored, err)
			}
		})
	}
}

func TestPromptReceiptPruningRecoversAfterDeleteFails(t *testing.T) {
	db := promptTestState(t, ":memory:").registry.db
	now := time.Now()
	if _, err := db.Exec(`INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status,created)
		VALUES('done','binding','body','msg_done','accepted',1),
		      ('pending','binding','body','msg_pending','uncertain',1);
		CREATE TEMP TRIGGER abort_prune AFTER DELETE ON prompt_receipts BEGIN
			SELECT RAISE(ABORT, 'prune refused');
		END`); err != nil {
		t.Fatal(err)
	}
	if n, err := pruneReceipts(t.Context(), db, now); err == nil || !strings.Contains(err.Error(), "prune refused") || n != 0 {
		t.Fatalf("failed cleanup: dropped %d, err %v", n, err)
	}
	if rec, err := findPromptReceipt(t.Context(), db, "done", "binding"); err != nil || rec.Status != "accepted" {
		t.Fatalf("lost the settled receipt after a failed delete: %+v, %v", rec, err)
	}
	if _, err := db.Exec("DROP TRIGGER abort_prune"); err != nil {
		t.Fatal(err)
	}
	if n, err := pruneReceipts(t.Context(), db, now); err != nil || n != 1 {
		t.Fatalf("cleanup retry: dropped %d, err %v", n, err)
	}
	if rec, err := findPromptReceipt(t.Context(), db, "pending", "binding"); err != nil || rec.Status != "uncertain" {
		t.Fatalf("lost the pending receipt after retry: %+v, %v", rec, err)
	}
}

func TestPromptReceiptAbandonRoute(t *testing.T) {
	s, p, row, _ := fenceTestSetup(t)
	other := Session{Key: "one~ses_2", Native: "ses_2", Project: p.projectID, Workspace: p.workspaceID}
	lookup := func(w http.ResponseWriter, r *http.Request) (Session, *Provider) {
		switch r.PathValue("key") {
		case row.Key:
			return row, p
		case other.Key:
			return other, p
		}
		http.NotFound(w, r)
		return Session{}, nil
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/sessions/{key}/prompt-receipts/{id}/abandon", s.abandonPromptReceiptRoute(lookup))
	call := func(key, id string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/sessions/"+key+"/prompt-receipts/"+id+"/abandon", nil))
		return w
	}
	id := token()[:32]
	if w := call(row.Key, "not-an-id"); w.Code != 400 {
		t.Fatal("invalid id", w.Code)
	}
	if w := call("one~missing", id); w.Code != 404 {
		t.Fatal("unknown session", w.Code)
	}
	w := call(row.Key, id)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"abandoned"`) {
		t.Fatal("fence", w.Code, w.Body.String())
	}
	// The same request ID belongs to another session: no access to it.
	if w := call(other.Key, id); w.Code != 409 {
		t.Fatal("foreign session", w.Code, w.Body.String())
	}
}

// heldDispatchSetup is fenceTestSetup with a Native that keeps each prompt
// waiting until the test lets it answer.
func heldDispatchSetup(t *testing.T) (s *State, p *Provider, row Session, arrived chan string, answer chan struct{}) {
	t.Helper()
	arrived, answer = make(chan string, 8), make(chan struct{})
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		arrived <- r.URL.Path
		<-answer
		w.WriteHeader(502)
	}))
	t.Cleanup(native.Close)
	t.Cleanup(func() { close(answer) })
	p = &Provider{Config: Config{ID: "one", Protocol: "v2", Profile: t.TempDir()}, projectID: "project", workspaceID: "workspace", epoch: "first", client: native.Client(), address: native.URL}
	s = promptTestState(t, filepath.Join(t.TempDir(), "receipts.sqlite"))
	p.workspace = initTestGitRepo(t)
	s.projects[p.projectID] = Project{ID: p.projectID, Workspaces: []Workspace{{ID: p.workspaceID, Directory: p.workspace}}}
	row = Session{Key: "one~ses_1", Native: "ses_1", Project: p.projectID, Workspace: p.workspaceID}
	s.sessions[row.Key] = row
	return s, p, row, arrived, answer
}

// Native folds a prompt that arrives before the previous one's turn has
// started into that turn: two user messages, one run, one answer. A queue
// row being handed over and a prompt sent directly both saw the session
// idle and met there. While one prompt is on its way to an idle session, a
// second one is refused before anything is stored for it.
func TestASecondPromptIsRefusedWhileOneIsOnItsWayToAnIdleSession(t *testing.T) {
	s, p, row, arrived, _ := heldDispatchSetup(t)
	ctx := context.Background()
	first, second := token()[:32], token()[:32]
	go s.submitIdentifiedPrompt(ctx, p, row, first, "from the queue")
	select {
	case <-arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the first prompt did not reach Native")
	}
	if _, err := s.submitIdentifiedPrompt(ctx, p, row, second, "sent directly"); !errors.Is(err, errDispatchInFlight) {
		t.Fatalf("second prompt while the first is on its way: %v", err)
	}
	select {
	case path := <-arrived:
		t.Fatalf("Native received a second prompt: %s", path)
	case <-time.After(200 * time.Millisecond):
	}
	if _, err := findPromptReceipt(ctx, s.registry.db, second, mustBinding(t, p, row)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("a receipt was stored for the refused prompt: %v", err)
	}
	// The same request again is the first one's replay, not a second prompt.
	if rec, err := s.submitIdentifiedPrompt(ctx, p, row, first, "from the queue"); errors.Is(err, errDispatchInFlight) {
		t.Fatalf("replay of the prompt on its way: %+v %v", rec, err)
	}
}

// Two prompts that both found the session free are decided after each has
// written its receipt: the one that lost sends nothing and takes its row
// back. Whatever read that row meanwhile holds: a replay of the refused
// request is refused the same way, and a fence of its ID owns the ID.
func TestAPromptThatLosesTheSessionTakesItsReceiptBack(t *testing.T) {
	s, p, row, arrived, _ := heldDispatchSetup(t)
	ctx := context.Background()
	first, second := token()[:32], token()[:32]
	go s.submitIdentifiedPrompt(ctx, p, row, first, "arrived first")
	select {
	case <-arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the first prompt did not reach Native")
	}
	// The second passed the look before the first took the session: it is
	// already noted as a request under way, as one that far along would be.
	release := s.holdDispatch(second, row.Key, p.epoch)
	_, err := s.submitIdentifiedPrompt(ctx, p, row, second, "arrived with it")
	release()
	if !errors.Is(err, errDispatchInFlight) {
		t.Fatalf("the prompt that lost the session: %v", err)
	}
	select {
	case path := <-arrived:
		t.Fatalf("Native received the prompt that lost: %s", path)
	case <-time.After(200 * time.Millisecond):
	}
	binding := mustBinding(t, p, row)
	if _, err := findPromptReceipt(ctx, s.registry.db, second, binding); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("the refused prompt's receipt is still stored: %v", err)
	}
	fenced, err := s.abandonPromptReceipt(ctx, p, row, second)
	if err != nil || fenced.Status != "abandoned" {
		t.Fatalf("a fence of the refused ID: %+v %v", fenced, err)
	}
	// Both ways a receipt is written give it its time (see pruneReceipts).
	var untimed int
	if err := s.registry.db.QueryRow("SELECT count(*) FROM prompt_receipts WHERE created=0 OR request_id NOT IN (?,?)", first, second).Scan(&untimed); err != nil || untimed != 0 {
		t.Fatalf("%d receipts without a time, or not of this test (%v)", untimed, err)
	}
	if _, err := s.submitIdentifiedPrompt(ctx, p, row, second, "arrived with it"); !errors.Is(err, errPromptConflict) {
		t.Fatalf("the fenced ID sent again: %v", err)
	}
}

// The mark does not hold back what is sent while a run is under way (an
// immediate instruction, or a prompt that raced the run's start): where
// that lands is Native's to decide, as before.
func TestAPromptDuringARunIsNotHeldBack(t *testing.T) {
	s, p, row, arrived, _ := heldDispatchSetup(t)
	ctx := context.Background()
	row.Status = "running"
	s.mu.Lock()
	s.sessions[row.Key] = row
	s.mu.Unlock()
	for range 2 {
		go s.submitIdentifiedPrompt(ctx, p, row, token()[:32], "during the run")
		select {
		case <-arrived:
		case <-time.After(10 * time.Second):
			t.Fatal("a prompt during a run did not reach Native")
		}
	}
}

// Two tabs that send the same lost first prompt again derive the same request
// ID (web/src/request-id.ts). Through the prompt route, the Daemon hands that
// ID to Native once: a second POST that arrives while the first is still with
// Native, and one after it, are answered from the first one's receipt.
func TestTwoPostsOfOneRequestIDReachNativeOnce(t *testing.T) {
	f := newTitleFixture(t)
	f.native.gate, f.native.arrived = make(chan struct{}), make(chan struct{}, 4)
	body := obj{"text": "결제 모듈의 반올림 오류를 고쳐 줘", "requestId": token()[:32]}
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- f.prompt(body) }()
	select {
	case <-f.native.arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the first POST did not reach Native")
	}
	answers := []*httptest.ResponseRecorder{f.prompt(body)}
	close(f.native.gate)
	answers = append(answers, <-first, f.prompt(body))
	var message string
	for i, w := range answers {
		var rec struct {
			MessageID string `json:"messageID"`
		}
		if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &rec) != nil || rec.MessageID == "" {
			t.Fatalf("answer %d = %d %s", i, w.Code, w.Body)
		}
		if message == "" {
			message = rec.MessageID
		} else if rec.MessageID != message {
			t.Fatalf("answer %d names message %s, the first %s", i, rec.MessageID, message)
		}
	}
	f.native.mu.Lock()
	delivered := len(f.native.messages)
	f.native.mu.Unlock()
	if delivered != 1 {
		t.Fatalf("Native took the prompt %d times", delivered)
	}
	// An ID a tab gave up on (fenced) is never handed to Native.
	fenced := token()[:32]
	f.mux.HandleFunc("POST /api/sessions/{key}/prompt-receipts/{id}/abandon", f.s.abandonPromptReceiptRoute(f.s.sessionLookup))
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/sessions/"+f.row.Key+"/prompt-receipts/"+fenced+"/abandon", strings.NewReader("{}")))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"abandoned"`) {
		t.Fatalf("abandon = %d %s", w.Code, w.Body)
	}
	f.s.mu.Lock()
	delete(f.s.submitting, f.row.Key)
	f.s.mu.Unlock()
	if w := f.prompt(obj{"text": "결제 모듈의 반올림 오류를 고쳐 줘", "requestId": fenced}); w.Code != http.StatusConflict {
		t.Fatalf("a fenced ID = %d %s", w.Code, w.Body)
	}
	f.native.mu.Lock()
	delivered = len(f.native.messages)
	f.native.mu.Unlock()
	if delivered != 1 {
		t.Fatalf("Native took a fenced ID: %d prompts", delivered)
	}
}
