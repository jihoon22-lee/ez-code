package ade

import (
	"context"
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
	post         string
	release      chan struct{}
	lookFail     bool
	failLook     map[int32]bool // history lookups, by number, that fail
	activityFail bool
	running      bool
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
		var body struct{ ID, Text string }
		json.NewDecoder(r.Body).Decode(&body)
		n.mu.Lock()
		mode := n.post
		n.mu.Unlock()
		switch mode {
		case "keep":
			n.set(func() { n.stored[body.ID] = body.Text })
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
	native.set(func() { native.post = "ok" })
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

func TestAbsenceClosesOnlyAPlainPromptOutsideAReview(t *testing.T) {
	plain := promptReceipt{bodyHash: handoffDigest("hello")}
	other := promptReceipt{bodyHash: handoffDigest("hello") + ":" + handoffDigest("more")}
	for name, c := range map[string]struct {
		rec     promptReceipt
		command string
		review  bool
		want    bool
	}{
		"plain prompt":           {plain, "", false, true},
		"command":                {other, "review", false, false},
		"attachment or steering": {other, "", false, false},
		"read-only review":       {plain, "", true, false},
	} {
		if got := c.rec.absenceCloses(c.command, c.review); got != c.want {
			t.Errorf("%s: absence closes = %v, want %v", name, got, c.want)
		}
	}
}

// A send that is not a plain prompt was not observed to leave nothing behind
// when Native does not take it. Its absence ends the sending mark but never
// closes the receipt.
func TestOnlyAPlainPromptIsClosedAsRejected(t *testing.T) {
	t.Run("attachment", func(t *testing.T) {
		s, p, row, _ := followSetup(t)
		id := send(t, s, p, row, promptAttachment{Name: "a.txt", Mime: "text/plain", Data: "aGk="})
		settled(t, s, row.Key)
		if got := receiptStatus(t, s, id); got != "uncertain" || sending(s, row.Key) {
			t.Fatalf("receipt %s, sending %v", got, sending(s, row.Key))
		}
	})
	t.Run("command", func(t *testing.T) {
		// A command never carries the message ID, so it is never found.
		s, p, row, _ := followSetup(t)
		db := s.registry.db
		rec := promptReceipt{ID: token()[:32], Message: "msg_command", Status: "uncertain", binding: mustBinding(t, p, row), bodyHash: handoffDigest("hello") + ":" + handoffDigest("command")}
		if _, err := db.Exec("INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status) VALUES(?,?,?,?,'uncertain')", rec.ID, rec.binding, rec.bodyHash, rec.Message); err != nil {
			t.Fatal(err)
		}
		turn := s.markSubmitting(row.Key)
		s.followReceipt(p, row, rec, turn, receiptFollow{answered: true}, s.holdDispatch(rec.ID, row.Key, p.epoch))
		if got := receiptStatus(t, s, rec.ID); got != "uncertain" || sending(s, row.Key) || followed(s, row.Key) {
			t.Fatalf("receipt %s, sending %v, followed %v", got, sending(s, row.Key), followed(s, row.Key))
		}
	})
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
		"session is a review":     func(s *State, row Session, _ *followNative) { row.ReadOnlyReview = true; s.sessions[row.Key] = row },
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

// A request that is being followed keeps its session from being archived or
// deleted. A receipt that stayed uncertain afterwards does not.
func TestSessionChangeWaitsOnlyForAFollowedRequest(t *testing.T) {
	s, p, row, native := followSetup(t)
	native.set(func() { native.lookFail = true })
	id := send(t, s, p, row, promptAttachment{Name: "a.txt", Mime: "text/plain", Data: "aGk="})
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
