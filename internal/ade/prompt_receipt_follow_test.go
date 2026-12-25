package ade

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// followNative stands in for a Native whose prompt POST ends without a usable
// answer. What it then says about the message, its inbox and the session
// decides the receipt.
type followNative struct {
	mu     sync.Mutex
	posts  atomic.Int32
	looks  atomic.Int32      // history lookups of one message
	stored map[string]string // message ID -> text held in history
	inbox  map[string]string // message ID -> text waiting to run
	// How the prompt POST ends: "" answers 502 and keeps nothing, "keep"
	// answers 502 but stores the message, "wait" answers 502 but puts it in
	// the inbox, "drop" closes the connection without an answer, "ok"
	// answers 200 without showing the message, and "hang" waits for
	// release, then stores the message and shows it.
	post          string
	release       chan struct{}
	lookFail      bool
	failLook      map[int32]bool // history lookups, by number, that fail
	activityFail  bool
	firstActivity <-chan struct{} // optional barrier before the first activity response
	running       bool
	// With "keep": the text Native shows for the message instead of the one
	// sent, as a message whose projection differs would.
	storeAs string
	// Commands posted; a command carries no message ID.
	commands atomic.Int32
	// The Workspace that the catalog and the review session report, once a
	// test sends Native inputs.
	workspace string
}

func (n *followNative) set(change func()) {
	n.mu.Lock()
	defer n.mu.Unlock()
	change()
}

func (n *followNative) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodPost && (strings.HasSuffix(r.URL.Path, "/prompt") || strings.HasSuffix(r.URL.Path, "/command")) {
		n.posts.Add(1)
		if strings.HasSuffix(r.URL.Path, "/command") {
			n.commands.Add(1)
		}
		var body struct{ ID, Text string }
		json.NewDecoder(r.Body).Decode(&body)
		n.mu.Lock()
		mode := n.post
		n.mu.Unlock()
		switch mode {
		case "keep":
			n.set(func() {
				n.stored[body.ID] = body.Text
				if n.storeAs != "" {
					n.stored[body.ID] = n.storeAs
				}
			})
			w.WriteHeader(502)
		case "wait":
			n.set(func() { n.inbox[body.ID] = body.Text })
			w.WriteHeader(502)
		case "drop":
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
		case "ok":
			w.Write([]byte(`{"data":{}}`))
		case "hang":
			<-n.release
			n.set(func() { n.stored[body.ID] = body.Text })
			json.NewEncoder(w).Encode(obj{"data": obj{"id": body.ID, "sessionID": "ses_1", "type": "user", "payload": obj{"text": body.Text}}})
		default:
			w.WriteHeader(502)
		}
		return
	}
	n.mu.Lock()
	if r.URL.Path == "/api/session/active" && n.firstActivity != nil {
		resume := n.firstActivity
		n.firstActivity = nil
		n.mu.Unlock()
		select {
		case <-resume:
		case <-r.Context().Done():
			return
		}
		n.mu.Lock()
	}
	defer n.mu.Unlock()
	switch {
	case r.URL.Path == "/api/session/active":
		if n.activityFail {
			w.WriteHeader(500)
			return
		}
		status := obj{}
		if n.running {
			status["ses_1"] = obj{"type": "busy"}
		}
		json.NewEncoder(w).Encode(obj{"data": status})
	case strings.HasPrefix(r.URL.Path, "/api/permission/request"), strings.HasPrefix(r.URL.Path, "/api/form"):
		w.Write([]byte(`{"data":[]}`))
	case r.URL.Path == "/api/agent", r.URL.Path == "/api/command", r.URL.Path == "/api/skill":
		name := map[string]string{"/api/agent": "explore", "/api/command": "init", "/api/skill": "fixture-skill"}[r.URL.Path]
		json.NewEncoder(w).Encode(obj{"location": obj{"directory": n.workspace}, "data": []obj{{"id": name, "name": name}}})
	case r.URL.Path == "/api/session/ses_1":
		// The session as a read-only review is made.
		json.NewEncoder(w).Encode(obj{"data": obj{"id": "ses_1", "location": obj{"directory": n.workspace},
			"metadata":    obj{"ezCodeReadOnlyReview": true},
			"permissions": []obj{{"action": "*", "resource": "*", "effect": "deny"}}}})
	case strings.HasSuffix(r.URL.Path, "/inbox"):
		if n.lookFail {
			w.WriteHeader(500)
			return
		}
		items := []obj{}
		for id, text := range n.inbox {
			items = append(items, obj{"id": id, "sessionID": "ses_1", "type": "user", "payload": obj{"text": text}})
		}
		json.NewEncoder(w).Encode(obj{"data": items})
	case strings.Contains(r.URL.Path, "/message/"):
		if look := n.looks.Add(1); n.lookFail || n.failLook[look] {
			w.WriteHeader(500)
			return
		}
		id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		text, ok := n.stored[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(obj{"data": obj{"id": id, "sessionID": "ses_1", "type": "user", "text": text}})
	default:
		http.NotFound(w, r)
	}
}

const followTick = 15 * time.Millisecond

func followSetup(t *testing.T) (*State, *Provider, Session, *followNative) {
	t.Helper()
	n := &followNative{stored: map[string]string{}, inbox: map[string]string{}, release: make(chan struct{})}
	native := httptest.NewServer(n)
	t.Cleanup(native.Close)
	s := promptTestState(t, filepath.Join(t.TempDir(), "receipts.sqlite"))
	lifetime, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	s.lifetime = lifetime
	s.receiptAnswered = receiptPace{delays: []time.Duration{followTick, followTick, followTick}, need: 2, later: followTick, patience: 4}
	s.receiptUnanswered = receiptPace{delays: []time.Duration{followTick, followTick, followTick, followTick, followTick, followTick}, need: 4, later: followTick, patience: 4}
	s.receiptIdle, s.receiptSweepGap = followTick, followTick
	p := &Provider{Config: Config{ID: "one", Protocol: "v2", Profile: t.TempDir()}, projectID: "project", workspaceID: "workspace", workspace: initTestGitRepo(t), epoch: "first", client: native.Client(), address: native.URL, exited: make(chan struct{})}
	s.projects[p.projectID] = Project{ID: p.projectID, Workspaces: []Workspace{{ID: p.workspaceID, Directory: p.workspace}}}
	s.providers[p.ID] = p
	row := Session{Key: "one~ses_1", Native: "ses_1", Provider: p.ID, Project: p.projectID, Workspace: p.workspaceID}
	s.sessions[row.Key] = row
	return s, p, row, n
}

func receiptStatus(t *testing.T, s *State, id string) string {
	t.Helper()
	var status string
	if err := s.registry.db.QueryRow("SELECT status FROM prompt_receipts WHERE request_id=?", id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

func sending(s *State, key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.submitting[key]
}

// followed reports a request that is still being sent or followed.
func followed(s *State, key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dispatchOpen(key)
}

func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal(what)
}

// settled waits until nothing follows the session any more.
func settled(t *testing.T, s *State, key string) {
	t.Helper()
	eventually(t, "the follow-up did not end", func() bool { return !followed(s, key) })
}

func send(t *testing.T, s *State, p *Provider, row Session, files ...promptAttachment) string {
	t.Helper()
	id := token()[:32]
	rec, err := s.submitIdentifiedPrompt(context.Background(), p, row, id, "hello", files...)
	if err != nil || rec.Status != "uncertain" || !sending(s, row.Key) || !followed(s, row.Key) {
		t.Fatalf("dispatch = %+v %v, sending %v, followed %v", rec, err, sending(s, row.Key), followed(s, row.Key))
	}
	return id
}

func TestReceiptClosesWhenNativeNeverTookThePrompt(t *testing.T) {
	s, p, row, native := followSetup(t)
	id := send(t, s, p, row)
	settled(t, s, row.Key)
	if got := receiptStatus(t, s, id); got != "rejected" || sending(s, row.Key) {
		t.Fatalf("receipt %s, sending %v", got, sending(s, row.Key))
	}
	// Closing it sends nothing, and the same request cannot be sent again.
	again, err := s.submitIdentifiedPrompt(context.Background(), p, row, id, "hello")
	if err != nil || again.Status != "rejected" || native.posts.Load() != 1 {
		t.Fatalf("after close: %+v %v, Native writes %d", again, err, native.posts.Load())
	}
}

// A user can submit a new prompt as soon as GET reports that the previous
// one was rejected. Hold the diagnostic write to make the interval between
// the SQLite commit and the end of the follow-up deterministic.
func TestRejectedReceiptDoesNotHoldTheNextPrompt(t *testing.T) {
	s, p, row, native := followSetup(t)
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	native.set(func() { native.firstActivity = resume })
	id := send(t, s, p, row)
	next := token()[:32]
	func() {
		s.diag.mu.Lock()
		defer s.diag.mu.Unlock()
		release()
		eventually(t, "rejection was not saved", func() bool { return receiptStatus(t, s, id) == "rejected" })
		r := httptest.NewRequest(http.MethodGet, "/api/sessions/"+row.Key+"/prompt-receipts/"+id, nil)
		r.SetPathValue("key", row.Key)
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		s.promptReceiptRoute(s.sessionLookup)(w, r)
		var rec promptReceipt
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &rec) != nil || rec.ID != id || rec.Status != "rejected" {
			t.Fatalf("receipt read = %d %s", w.Code, w.Body)
		}
		if s.dispatchHeld(row.Key, next) {
			t.Error("rejection was visible while the previous send still blocked the next prompt")
		}
	}()
	settled(t, s, row.Key)
	native.set(func() { native.post = "ok" })
	rec, err := s.submitIdentifiedPrompt(t.Context(), p, row, next, "another prompt")
	if err != nil || rec.Status != "accepted" || native.posts.Load() != 2 {
		t.Fatalf("next send = %+v %v, Native writes %d", rec, err, native.posts.Load())
	}
}

func TestOnlyTheRejectionBeingPublishedWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ready := make(chan struct{})
		s := &State{dispatches: map[string]*openDispatch{"first": {rejectionReady: ready}}}
		result := make(chan promptReceipt, 1)
		first := promptReceipt{ID: "first", Status: "rejected"}
		go func() { result <- s.described(first) }()
		synctest.Wait()
		select {
		case <-result:
			t.Fatal("rejection read overtook the dispatch")
		default:
		}
		for _, rec := range []promptReceipt{
			{ID: "first", Status: "uncertain"},
			{ID: "first", Status: "accepted"},
			{ID: "other", Status: "rejected"},
		} {
			if got := s.described(rec); got != rec {
				t.Fatalf("unrelated receipt changed: %+v", got)
			}
		}
		close(ready)
		if got := <-result; got != first {
			t.Fatalf("published receipt changed: %+v", got)
		}
	})
}

func TestFailedRejectionSaveKeepsTheTurnReserved(t *testing.T) {
	s := promptTestState(t, filepath.Join(t.TempDir(), "receipts.sqlite"))
	rec := promptReceipt{ID: token()[:32], Status: "uncertain"}
	if _, err := s.registry.db.Exec("INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status) VALUES(?,?,?,?,'uncertain')",
		rec.ID, "session", "hash", "msg_test"); err != nil {
		t.Fatal(err)
	}
	release := s.holdDispatch(rec.ID, "session", "first")
	defer release()
	turn := s.markSubmitting("session")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.rejectAbsent(ctx, &rec, "session", turn); !errors.Is(err, context.Canceled) {
		t.Fatalf("saving with canceled context: %v", err)
	}
	if !s.holdsSubmitting("session", turn) || receiptStatus(t, s, rec.ID) != "uncertain" {
		t.Fatal("failed save released the session or changed its receipt")
	}
	if err := s.rejectAbsent(t.Context(), &rec, "session", turn); err != nil {
		t.Fatal(err)
	}
	if s.described(rec).Status != "rejected" || sending(s, "session") {
		t.Fatal("successful retry did not close the receipt and release the session")
	}
}

// One failed look in between starts the count again: the looks that close a
// receipt are the last ones, in a row.
func TestReceiptClosesOnlyOnAbsentLooksInARow(t *testing.T) {
	s, p, row, native := followSetup(t)
	native.set(func() { native.failLook = map[int32]bool{2: true} })
	id := send(t, s, p, row)
	settled(t, s, row.Key)
	// absent, failed, absent ends the window one short; the fourth decides.
	if got, looks := receiptStatus(t, s, id), native.looks.Load(); got != "rejected" || looks != 4 {
		t.Fatalf("receipt %s after %d looks, want rejected after 4", got, looks)
	}
}

// Without an answer to the POST, Native may still be reading it. Absence
// counts only after the longer window.
func TestReceiptWaitsLongerWhenThePostWasNotAnswered(t *testing.T) {
	s, p, row, native := followSetup(t)
	native.set(func() { native.post = "drop" })
	id := send(t, s, p, row)
	settled(t, s, row.Key)
	if got, looks := receiptStatus(t, s, id), native.looks.Load(); got != "rejected" || looks != 6 {
		t.Fatalf("receipt %s after %d looks, want rejected after the 6 of the longer window", got, looks)
	}
}

// An unsettled receipt says in the diagnostics why it is open, without the text.
func TestUncertainReceiptSaysWhy(t *testing.T) {
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	for _, tc := range []struct {
		name, post, address, reason string
		status                      int
	}{
		{"error answer", "", "", "(HTTP 502)", 502},
		{"no answer", "drop", "", "(답 없이 연결 종료)", 0},
		{"no Provider", "", gone.URL, "(연결 거부)", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, row, native := followSetup(t)
			native.set(func() { native.post = tc.post })
			p.address = cmp.Or(tc.address, p.address)
			send(t, s, p, row)
			i := slices.IndexFunc(s.diag.recent(diagEventLimit), func(e diagEvent) bool { return e.Code == "receipt.uncertain" })
			if i < 0 {
				t.Fatal("nothing was noted")
			}
			e := s.diag.recent(diagEventLimit)[i]
			if e.Provider != p.ID || e.Session != row.Key || e.Status != tc.status || !strings.Contains(e.Message, tc.reason) || strings.Contains(e.Message, "hello") {
				t.Fatalf("noted %+v, want %s", e, tc.reason)
			}
		})
	}

	_, p, _, native := followSetup(t)
	native.set(func() { native.post = "hang" })
	defer close(native.release)
	late, stop := context.WithTimeout(t.Context(), followTick)
	defer stop()
	left, leave := context.WithCancel(t.Context())
	time.AfterFunc(followTick, leave)
	for want, ctx := range map[string]context.Context{"응답 시간 초과": late, "요청 취소": left} {
		if _, err := p.call(ctx, "POST", p.sessionPath("ses_1")+"/prompt", obj{"text": "hello"}); receiptDoubt(err) != want {
			t.Errorf("%v = %s, want %s", err, receiptDoubt(err), want)
		}
	}
}

func TestReceiptFollowUpAcceptsWhatNativeStored(t *testing.T) {
	s, p, row, native := followSetup(t)
	// The message waits in the inbox; its run has not been reported yet.
	native.set(func() { native.post = "wait" })
	id := send(t, s, p, row)
	eventually(t, "the waiting message was not found", func() bool { return receiptStatus(t, s, id) == "accepted" })
	time.Sleep(6 * followTick)
	if !sending(s, row.Key) || !followed(s, row.Key) {
		t.Fatal("the mark ended while the message was still waiting in the inbox")
	}
	// It ran and nothing reported it: the mark ends once Native is idle.
	native.set(func() {
		for message, text := range native.inbox {
			native.stored[message] = text
		}
		clear(native.inbox)
		native.running = true
	})
	time.Sleep(6 * followTick)
	if !sending(s, row.Key) {
		t.Fatal("the mark ended while the session was running")
	}
	native.set(func() { native.running = false })
	settled(t, s, row.Key)
	if sending(s, row.Key) || native.posts.Load() != 1 {
		t.Fatalf("sending %v, Native writes %d", sending(s, row.Key), native.posts.Load())
	}
}

// A prompt Native took normally ends its mark through the run's events. When
// those are lost, the mark still ends once Native is idle.
func TestSendingMarkOfATakenPromptEndsWithoutEvents(t *testing.T) {
	for name, post := range map[string]string{"shown": "hang", "answered 200 without the message": "ok"} {
		t.Run(name, func(t *testing.T) {
			s, p, row, native := followSetup(t)
			native.set(func() { native.post = post; native.running = true })
			close(native.release)
			id := token()[:32]
			rec, err := s.submitIdentifiedPrompt(context.Background(), p, row, id, "hello")
			if err != nil || rec.Status != "accepted" || followed(s, row.Key) {
				t.Fatalf("dispatch = %+v %v, followed %v", rec, err, followed(s, row.Key))
			}
			time.Sleep(6 * followTick)
			if !sending(s, row.Key) {
				t.Fatal("the mark ended while the session was running")
			}
			native.set(func() { native.running = false })
			eventually(t, "the mark stayed although Native is idle", func() bool { return !sending(s, row.Key) })
			if got := receiptStatus(t, s, id); got != "accepted" {
				t.Fatalf("receipt %s", got)
			}
		})
	}
}

// The hold a prompt puts on its session is bounded when no run ever reports
// in: Native took the prompt, no event followed, and two looks in a row find
// it idle. Until then a second prompt is refused; after that the next one is
// taken. Under a Daemon the looks are receiptIdle apart.
func TestAHeldSessionTakesTheNextPromptOnceNativeIsIdle(t *testing.T) {
	if idle := newState().receiptIdle; idle != 3*time.Second {
		t.Fatalf("the looks that end a hold are %s apart; the hold without a run lasts two of them", idle)
	}
	s, p, row, native := followSetup(t)
	// Native is idle throughout. Don't let two idle observations release
	// the hold while the test goroutine is still reaching the second prompt.
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	native.set(func() { native.post, native.firstActivity = "ok", resume })
	ctx := context.Background()
	if rec, err := s.submitIdentifiedPrompt(ctx, p, row, token()[:32], "first"); err != nil || rec.Status != "accepted" {
		t.Fatalf("first prompt = %+v %v", rec, err)
	}
	if _, err := s.submitIdentifiedPrompt(ctx, p, row, token()[:32], "second"); !errors.Is(err, errDispatchInFlight) {
		t.Fatalf("a prompt right behind the first: %v", err)
	}
	if got := native.posts.Load(); got != 1 {
		t.Fatalf("Native received %d prompts while the first held the session", got)
	}
	release()
	eventually(t, "the hold stayed although Native is idle and no run began", func() bool { return !sending(s, row.Key) })
	if rec, err := s.submitIdentifiedPrompt(ctx, p, row, token()[:32], "third"); err != nil || rec.Status != "accepted" {
		t.Fatalf("a prompt after the hold ended = %+v %v", rec, err)
	}
	if got := native.posts.Load(); got != 2 {
		t.Fatalf("Native received %d prompts, want the first and the third", got)
	}
}

func TestReceiptStaysUncertainUntilNativeAnswers(t *testing.T) {
	for name, c := range map[string]struct{ arrange, restore func(*followNative) }{
		"Native does not answer": {func(n *followNative) { n.lookFail, n.activityFail = true, true }, func(n *followNative) { n.lookFail, n.activityFail = false, false }},
		"activity fails":         {func(n *followNative) { n.activityFail = true }, func(n *followNative) { n.activityFail = false }},
		"session running":        {func(n *followNative) { n.running = true }, func(n *followNative) { n.running = false }},
	} {
		t.Run(name, func(t *testing.T) {
			s, p, row, native := followSetup(t)
			native.set(func() { c.arrange(native) })
			id := send(t, s, p, row)
			// Well past the window: nothing is decided, and it is still followed.
			time.Sleep(15 * followTick)
			if got := receiptStatus(t, s, id); got != "uncertain" || !sending(s, row.Key) || !followed(s, row.Key) {
				t.Fatalf("receipt %s, sending %v, followed %v", got, sending(s, row.Key), followed(s, row.Key))
			}
			// Native answers again: the same follow-up closes it.
			native.set(func() { c.restore(native) })
			settled(t, s, row.Key)
			if got := receiptStatus(t, s, id); got != "rejected" || sending(s, row.Key) {
				t.Fatalf("after Native answered: receipt %s, sending %v", got, sending(s, row.Key))
			}
		})
	}
}

// messageOf returns the message ID a receipt gave its prompt.
func messageOf(t *testing.T, s *State, id string) string {
	t.Helper()
	var message string
	if err := s.registry.db.QueryRow("SELECT message_id FROM prompt_receipts WHERE request_id=?", id).Scan(&message); err != nil {
		t.Fatal(err)
	}
	return message
}

// A prompt whose POST got no answer, to a Native that then answers nothing
// at all, holds its session for holdLimit and no longer: the next prompt is
// taken after that. The wait decides nothing about the first prompt. Its
// receipt stays uncertain and followed, sending its ID again sends nothing,
// and once Native answers again its history decides, as it would have
// without the wait.
func TestASilentNativeHoldsTheSessionForABoundedTime(t *testing.T) {
	for name, c := range map[string]struct {
		kept bool
		want string
	}{
		"Native kept the prompt":      {true, "accepted"},
		"Native never got the prompt": {false, "rejected"},
	} {
		t.Run(name, func(t *testing.T) {
			s, p, row, native := followSetup(t)
			s.holdLimit = 20 * followTick
			native.set(func() { native.post, native.lookFail, native.activityFail = "drop", true, true })
			ctx := context.Background()
			began := time.Now()
			first := send(t, s, p, row)
			if _, err := s.submitIdentifiedPrompt(ctx, p, row, token()[:32], "second"); !errors.Is(err, errDispatchInFlight) {
				t.Fatalf("a prompt right behind the first: %v", err)
			}
			eventually(t, "the session stayed held although Native answered nothing", func() bool { return !sending(s, row.Key) })
			if held := time.Since(began); held < s.holdLimit {
				t.Fatalf("the hold ended after %s, before its limit of %s", held, s.holdLimit)
			}
			if got := receiptStatus(t, s, first); got != "uncertain" || !followed(s, row.Key) {
				t.Fatalf("when the hold ended: receipt %s, followed %v", got, followed(s, row.Key))
			}
			if again, err := s.submitIdentifiedPrompt(ctx, p, row, first, "hello"); err != nil || again.Status != "uncertain" || native.posts.Load() != 1 {
				t.Fatalf("the first request sent again: %+v %v, Native writes %d", again, err, native.posts.Load())
			}
			native.set(func() { native.post = "ok" })
			if rec, err := s.submitIdentifiedPrompt(ctx, p, row, token()[:32], "third"); err != nil || rec.Status != "accepted" || native.posts.Load() != 2 {
				t.Fatalf("a prompt after the hold ended: %+v %v, Native writes %d", rec, err, native.posts.Load())
			}
			message := messageOf(t, s, first)
			native.set(func() {
				if c.kept {
					native.stored[message] = "hello"
				}
				native.lookFail, native.activityFail = false, false
			})
			eventually(t, "the first receipt was not decided once Native answered", func() bool { return receiptStatus(t, s, first) == c.want })
			settled(t, s, row.Key)
			if got := native.posts.Load(); got != 2 {
				t.Fatalf("Native received %d prompts, want the first and the third", got)
			}
		})
	}
}

// While Native reports the session at work, the hold has no limit: the run
// decides when the session takes the next prompt. When Native stops
// answering after it took a prompt, the hold ends once the limit has passed
// since it last reported the session at work.
func TestAHoldLastsWhileNativeReportsTheSessionAtWork(t *testing.T) {
	s, p, row, native := followSetup(t)
	s.holdLimit = 10 * followTick
	native.set(func() { native.post, native.running = "ok", true })
	id := token()[:32]
	if rec, err := s.submitIdentifiedPrompt(context.Background(), p, row, id, "hello"); err != nil || rec.Status != "accepted" {
		t.Fatalf("dispatch = %+v %v", rec, err)
	}
	time.Sleep(3 * s.holdLimit)
	if !sending(s, row.Key) {
		t.Fatal("the hold ended while Native reported the session running")
	}
	native.set(func() { native.running, native.activityFail = false, true })
	eventually(t, "the hold stayed although Native answered nothing", func() bool { return !sending(s, row.Key) })
	if got := receiptStatus(t, s, id); got != "accepted" {
		t.Fatalf("receipt %s", got)
	}
}

// A prompt sent without a request ID, whose POST failed, is held no longer
// than one with a receipt.
func TestTheHoldOfAnUnidentifiedPromptIsBounded(t *testing.T) {
	s, p, row, native := followSetup(t)
	s.holdLimit = 20 * followTick
	native.set(func() { native.activityFail = true })
	began := time.Now()
	turn := s.markSubmitting(row.Key)
	done := make(chan struct{})
	go func() { defer close(done); s.endSubmittingAfterWindow(p, row, turn, false) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the mark stayed although Native answered nothing")
	}
	if held := time.Since(began); sending(s, row.Key) || held < s.holdLimit {
		t.Fatalf("sending %v; the hold ended after %s, its limit is %s", sending(s, row.Key), held, s.holdLimit)
	}
}

// Native answers, but never about this message (its lookups keep failing
// while the rest works). The follow-up must not hold the session for ever:
// it gives it back and leaves the receipt uncertain.
func TestFollowUpGivesTheSessionBackWhenNativeCannotSay(t *testing.T) {
	s, p, row, native := followSetup(t)
	native.set(func() { native.lookFail = true })
	id := send(t, s, p, row)
	settled(t, s, row.Key)
	// The window (3 looks) and then the patience (4 undecided looks).
	if got, looks := receiptStatus(t, s, id), native.looks.Load(); got != "uncertain" || sending(s, row.Key) || looks != 6 {
		t.Fatalf("receipt %s, sending %v, after %d looks (want uncertain after 6)", got, sending(s, row.Key), looks)
	}
}

func TestFollowUpEndsWithTheSession(t *testing.T) {
	s, p, row, native := followSetup(t)
	native.set(func() { native.lookFail, native.activityFail = true, true })
	id := send(t, s, p, row)
	s.mu.Lock()
	s.removeSession(row.Key)
	s.mu.Unlock()
	settled(t, s, row.Key)
	if got := receiptStatus(t, s, id); got != "uncertain" {
		t.Fatalf("receipt %s", got)
	}
}

// The prompts a browser sends besides plain text. Each carries its message ID
// to Native.
var promptKinds = []string{"attachment", "steering", "file reference", "skill reference", "agent reference", "read-only review"}

// sendKind sends one kind of request through the dispatch, as a browser does,
// and returns its request ID; "command" sends a Native command.
func sendKind(t *testing.T, s *State, p *Provider, row Session, native *followNative, kind string) string {
	t.Helper()
	p.manageSessions, p.upstream, p.Version = true, true, "2.4.3"
	native.set(func() { native.workspace = p.workspace })
	if err := os.WriteFile(filepath.Join(p.workspace, "notes.txt"), []byte("notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ref := func(kind, value string) nativePromptOptions {
		return nativePromptOptions{References: []nativeReference{{Kind: kind, Value: value, Workspace: p.workspaceID}}}
	}
	var opt nativePromptOptions
	var files []promptAttachment
	switch kind {
	case "attachment":
		files = []promptAttachment{{Name: "a.txt", Mime: "text/plain", Data: "aGk="}}
	case "steering":
		opt.Delivery, row.Status = "steer", "busy"
	case "file reference":
		opt = ref("file", "notes.txt")
	case "skill reference":
		opt = ref("skill", "fixture-skill")
	case "agent reference":
		opt = ref("agent", "explore")
	case "read-only review":
		row.ReadOnlyReview = true
	case "command":
		opt = ref("command", "init")
	default:
		t.Fatalf("unknown kind %q", kind)
	}
	s.mu.Lock()
	s.sessions[row.Key] = row
	s.mu.Unlock()
	id := token()[:32]
	rec, err := s.submitNativePrompt(context.Background(), p, row, id, "hello", opt, files...)
	if err != nil || rec.Status != "uncertain" || !followed(s, row.Key) {
		t.Fatalf("%s: dispatch = %+v %v, followed %v", kind, rec, err, followed(s, row.Key))
	}
	return id
}

// Native keeps every prompt under the message ID it was sent with, whatever
// the prompt holds (scripts/fault-injection-test.py sees this on each pinned
// version). Its absence closes the receipt as rejected, as for plain text.
func TestReceiptOfAnyPromptClosesWhenNativeNeverTookIt(t *testing.T) {
	for _, kind := range promptKinds {
		t.Run(kind, func(t *testing.T) {
			s, p, row, native := followSetup(t)
			id := sendKind(t, s, p, row, native, kind)
			settled(t, s, row.Key)
			if got := receiptStatus(t, s, id); got != "rejected" || sending(s, row.Key) || native.posts.Load() != 1 {
				t.Fatalf("receipt %s, sending %v, Native writes %d", got, sending(s, row.Key), native.posts.Load())
			}
		})
	}
}

// What Native holds under the message ID is never closed as rejected, also
// when it shows other text than was sent: the receipt stays uncertain, for
// the follow-up and for the sweep of a later Native process alike.
func TestAPromptNativeHoldsIsNeverClosedAsRejected(t *testing.T) {
	for _, kind := range append([]string{"plain text"}, promptKinds...) {
		t.Run(kind, func(t *testing.T) {
			s, p, row, native := followSetup(t)
			native.set(func() { native.post, native.storeAs = "keep", "hello, as Native shows it" })
			var id string
			if kind == "plain text" {
				id = send(t, s, p, row)
			} else {
				id = sendKind(t, s, p, row, native, kind)
			}
			settled(t, s, row.Key)
			if got := receiptStatus(t, s, id); got != "uncertain" || sending(s, row.Key) {
				t.Fatalf("after the follow-up: receipt %s, sending %v", got, sending(s, row.Key))
			}
			s.settleStaleReceipts(p)
			if got := receiptStatus(t, s, id); got != "uncertain" {
				t.Fatalf("after the sweep: receipt %s", got)
			}
		})
	}
}

// A command never carries the message ID: POST …/command takes none and
// answers without a body. Nothing about it can be looked up, so whatever
// Native did with it, neither the follow-up nor the sweep of a later Native
// process closes its receipt.
func TestACommandReceiptIsNeverClosed(t *testing.T) {
	for name, post := range map[string]string{"not taken": "", "taken": "keep"} {
		t.Run(name, func(t *testing.T) {
			s, p, row, native := followSetup(t)
			native.set(func() { native.post = post })
			id := sendKind(t, s, p, row, native, "command")
			settled(t, s, row.Key)
			if got := receiptStatus(t, s, id); got != "uncertain" || sending(s, row.Key) || native.commands.Load() != 1 {
				t.Fatalf("after the follow-up: receipt %s, sending %v, commands %d", got, sending(s, row.Key), native.commands.Load())
			}
			s.settleStaleReceipts(p)
			if got := receiptStatus(t, s, id); got != "uncertain" {
				t.Fatalf("after the sweep: receipt %s", got)
			}
		})
	}
}

func TestClosingAnEarlierReceiptKeepsALaterDispatchSending(t *testing.T) {
	s, p, row, _ := followSetup(t)
	first := send(t, s, p, row)
	later := s.markSubmitting(row.Key)
	settled(t, s, row.Key)
	if got := receiptStatus(t, s, first); got != "rejected" || !sending(s, row.Key) {
		t.Fatalf("first receipt %s; the mark of the later dispatch: %v", got, sending(s, row.Key))
	}
	s.endSubmitting(row.Key, later)
	if sending(s, row.Key) {
		t.Fatal("the later dispatch could not end its own mark")
	}
}

// When the Native process is gone, nothing of the dispatch is in flight and
// no event will end its mark. The receipt waits for the next process.
func TestFollowUpEndsWithTheNativeProcess(t *testing.T) {
	s, p, row, native := followSetup(t)
	native.set(func() { native.lookFail = true })
	id := send(t, s, p, row)
	close(p.exited)
	settled(t, s, row.Key)
	if got := receiptStatus(t, s, id); got != "uncertain" || sending(s, row.Key) {
		t.Fatalf("receipt %s, sending %v", got, sending(s, row.Key))
	}
}

func TestFollowUpStopsWithTheDaemon(t *testing.T) {
	s, p, row, native := followSetup(t)
	native.set(func() { native.lookFail = true })
	lifetime, stop := context.WithCancel(context.Background())
	s.lifetime = lifetime
	id := send(t, s, p, row)
	stop()
	settled(t, s, row.Key)
	// Stopping decides nothing; the mark is this process's and goes with it.
	if got := receiptStatus(t, s, id); got != "uncertain" {
		t.Fatalf("receipt %s", got)
	}
}

// A prompt sent without a request ID has no receipt; only its mark is ended.
func TestSendingMarkOfAnUnidentifiedPromptEndsOnceNativeIsIdle(t *testing.T) {
	s, p, row, native := followSetup(t)
	native.set(func() { native.running = true })
	turn := s.markSubmitting(row.Key)
	done := make(chan struct{})
	go func() { defer close(done); s.endSubmittingAfterWindow(p, row, turn, true) }()
	time.Sleep(10 * followTick)
	if !sending(s, row.Key) {
		t.Fatal("the mark ended while Native was running the session")
	}
	native.set(func() { native.running = false })
	<-done
	if sending(s, row.Key) {
		t.Fatal("the mark stayed although Native is idle")
	}
}

func TestReceiptsLeftByAnEarlierNativeAreClosedFromItsHistory(t *testing.T) {
	s, p, row, native := followSetup(t)
	db := s.registry.db
	binding := mustBinding(t, p, row)
	insert := func(message, hash string) string {
		id := token()[:32]
		if _, err := db.Exec("INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status) VALUES(?,?,?,?,'uncertain')", id, binding, hash, message); err != nil {
			t.Fatal(err)
		}
		return id
	}
	plain := handoffDigest("hello")
	gone := insert("msg_gone", plain)
	kept := insert("msg_kept", plain)
	current := insert("msg_current", plain)
	earlier := insert("msg_earlier", plain)
	// The row of a send with attachments or Native options does not say
	// whether it was a command, which Native holds under no ID of ours.
	other := insert("msg_other", plain+":"+handoffDigest("attachment"))
	otherKept := insert("msg_other_kept", plain+":"+handoffDigest("attachment"))
	native.set(func() { native.stored["msg_kept"], native.stored["msg_other_kept"] = "hello", "hello" })
	// One is being sent to this process right now, one was sent to an
	// earlier process whose follow-up has not gone yet.
	defer s.holdDispatch(current, row.Key, p.epoch)()
	defer s.holdDispatch(earlier, row.Key, "earlier")()

	s.settleStaleReceipts(p)

	for id, want := range map[string]string{gone: "rejected", kept: "accepted", current: "uncertain", earlier: "rejected", other: "uncertain", otherKept: "accepted"} {
		if got := receiptStatus(t, s, id); got != want {
			t.Errorf("receipt with status %s, want %s (%s)", got, want, map[string]string{gone: "gone", kept: "kept", current: "current", earlier: "earlier", other: "other", otherKept: "otherKept"}[id])
		}
	}
	if native.posts.Load() != 0 {
		t.Fatal("closing leftover receipts wrote to Native")
	}
}

func TestLeftoverReceiptsStayUncertainWithoutTwoAbsentAnswers(t *testing.T) {
	for name, arrange := range map[string]func(*State, Session, *followNative){
		"Native does not answer":  func(_ *State, _ Session, n *followNative) { n.lookFail = true },
		"second look fails":       func(_ *State, _ Session, n *followNative) { n.failLook = map[int32]bool{2: true} },
		"activity is unknown":     func(_ *State, _ Session, n *followNative) { n.activityFail = true },
		"session is running":      func(_ *State, _ Session, n *followNative) { n.running = true },
		"message arrives between": func(_ *State, _ Session, n *followNative) { n.failLook = nil },
	} {
		t.Run(name, func(t *testing.T) {
			s, p, row, native := followSetup(t)
			id := token()[:32]
			if _, err := s.registry.db.Exec("INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status) VALUES(?,?,?,?,'uncertain')", id, mustBinding(t, p, row), handoffDigest("hello"), "msg_left"); err != nil {
				t.Fatal(err)
			}
			native.set(func() { arrange(s, row, native) })
			want := "uncertain"
			if name == "message arrives between" {
				s.receiptSweepGap = 20 * followTick
				time.AfterFunc(5*followTick, func() { native.set(func() { native.stored["msg_left"] = "hello" }) })
				want = "accepted"
			}
			s.settleStaleReceipts(p)
			if got := receiptStatus(t, s, id); got != want {
				t.Fatalf("receipt %s, want %s", got, want)
			}
		})
	}
}

// A read-only review's prompt carries its evidence as an attachment, which
// Native keeps under the message ID like any other, and its row holds the
// digest of the text alone. A leftover of it is closed like a plain prompt's.
func TestLeftoverReceiptOfAReviewIsClosedFromItsHistory(t *testing.T) {
	s, p, row, native := followSetup(t)
	row.ReadOnlyReview = true
	s.sessions[row.Key] = row
	insert := func(message string) string {
		id := token()[:32]
		if _, err := s.registry.db.Exec("INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status) VALUES(?,?,?,?,'uncertain')", id, mustBinding(t, p, row), handoffDigest("hello"), message); err != nil {
			t.Fatal(err)
		}
		return id
	}
	gone, kept := insert("msg_gone"), insert("msg_kept")
	native.set(func() { native.stored["msg_kept"] = "hello" })
	s.settleStaleReceipts(p)
	if got, held := receiptStatus(t, s, gone), receiptStatus(t, s, kept); got != "rejected" || held != "accepted" {
		t.Fatalf("absent review prompt %s, held one %s", got, held)
	}
}

// The row of a prompt whose POST is still on its way to this very process is
// not a leftover, however long the POST takes.
func TestLeftoverSweepLeavesAPromptInFlightAlone(t *testing.T) {
	s, p, row, native := followSetup(t)
	native.set(func() { native.post = "hang" })
	id := token()[:32]
	result := make(chan promptReceipt, 1)
	go func() {
		rec, _ := s.submitIdentifiedPrompt(context.Background(), p, row, id, "hello")
		result <- rec
	}()
	eventually(t, "the prompt was not sent", func() bool { return native.posts.Load() == 1 })
	s.settleStaleReceipts(p)
	if got := receiptStatus(t, s, id); got != "uncertain" {
		t.Errorf("the sweep closed a prompt in flight as %s", got)
	}
	close(native.release)
	if rec := <-result; rec.Status != "accepted" {
		t.Errorf("the prompt Native took ended as %s", rec.Status)
	}
}

// A receipt that stays uncertain once nothing in the Daemon follows it any
// more says so, for the browser to say what is known; one that is still
// being sent or followed, or that is settled, does not.
func TestAReceiptLeftUncertainSaysThatNothingFollowsIt(t *testing.T) {
	s, p, row, native := followSetup(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/sessions/{key}/prompt-receipts/{id}", s.promptReceiptRoute(s.sessionLookup))
	read := func(id string) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sessions/"+row.Key+"/prompt-receipts/"+id, nil))
		var out map[string]any
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("read %s = %d %s", id, w.Code, w.Body)
		}
		return out
	}
	// Native answers, but not about this message: the follow-up looks on.
	native.set(func() { native.lookFail = true })
	followedID := send(t, s, p, row)
	if got := read(followedID); got["status"] != "uncertain" || got["unresolved"] != nil {
		t.Fatalf("while followed: %v", got)
	}
	// It gives up: the receipt stays uncertain and nothing follows it.
	settled(t, s, row.Key)
	if got := read(followedID); got["status"] != "uncertain" || got["unresolved"] != true {
		t.Fatalf("after the follow-up: %v", got)
	}
	// A command: Native cannot be asked about it at all.
	command := promptReceipt{ID: token()[:32], Message: "msg_command", Status: "uncertain", binding: mustBinding(t, p, row), bodyHash: handoffDigest("hello") + ":" + handoffDigest("command")}
	if _, err := s.registry.db.Exec("INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status) VALUES(?,?,?,?,'uncertain')", command.ID, command.binding, command.bodyHash, command.Message); err != nil {
		t.Fatal(err)
	}
	native.set(func() { native.lookFail = false })
	turn := s.markSubmitting(row.Key)
	s.followReceipt(p, row, command, turn, receiptFollow{answered: true}, s.holdDispatch(command.ID, row.Key, p.epoch))
	if got := read(command.ID); got["status"] != "uncertain" || got["unresolved"] != true {
		t.Fatalf("a command after its follow-up: %v", got)
	}
	// Settled receipts say nothing of the kind.
	rejected := send(t, s, p, row)
	settled(t, s, row.Key)
	if got := read(rejected); got["status"] != "rejected" || got["unresolved"] != nil {
		t.Fatalf("a closed receipt: %v", got)
	}
}

// The browser reads the mark when it is there; a Daemon without it is
// answered as before, so the Gateway does not require it.
func TestUnresolvedReceiptsAreAnOptionalDaemonFeature(t *testing.T) {
	if !slices.Contains(daemonFeatures, "prompt-receipt-unresolved-v1") || slices.Contains(gatewayFeatures, "prompt-receipt-unresolved-v1") {
		t.Fatal("prompt-receipt-unresolved-v1 is to be announced by the Daemon and not required by the Gateway")
	}
}

// A request that is being followed keeps its session from being archived or
// deleted. A receipt that stayed uncertain afterwards does not.
func TestSessionChangeWaitsOnlyForAFollowedRequest(t *testing.T) {
	s, p, row, native := followSetup(t)
	native.set(func() { native.lookFail = true })
	// A command: absence never closes its receipt, so it stays uncertain once
	// the follow-up has ended.
	id := sendKind(t, s, p, row, native, "command")
	if err := s.sessionIdleForChange(context.Background(), row, p, true); err == nil || !strings.Contains(err.Error(), "전송 결과") {
		t.Fatalf("change while a request is followed: %v", err)
	}
	native.set(func() { native.lookFail = false })
	settled(t, s, row.Key)
	if got := receiptStatus(t, s, id); got != "uncertain" {
		t.Fatalf("receipt %s", got)
	}
	if err := s.sessionIdleForChange(context.Background(), row, p, true); err != nil {
		t.Fatalf("change after the follow-up ended: %v", err)
	}
}
