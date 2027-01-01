package ade

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Each accepted client operation is attempted at most once. Its row must commit
// before the Native write. Even an unobserved row must survive restarts because
// an absent Native message does not prove that a previous POST was never read.
type promptReceipt struct {
	PartialResults int    `json:"partialResults,omitempty"`
	ID             string `json:"requestID"`
	Message        string `json:"messageID"`
	Status         string `json:"status"`
	// Unresolved marks an uncertain receipt that nothing in this Daemon
	// sends or follows any more (prompt-receipt-unresolved-v1): Native could
	// not be asked about the message (a command does not carry its ID) or did
	// not say. A later read can still find the message.
	Unresolved bool `json:"unresolved,omitempty"`
	binding    string
	bodyHash   string
	// fresh marks the receipt the request itself stored, not one a replay
	// of its ID was answered from.
	fresh bool
}

// described is rec as an answer gives it: an uncertain receipt says whether
// a dispatch of this process still follows it.
func (s *State) described(rec promptReceipt) promptReceipt {
	if rec.Status != "uncertain" && rec.Status != "rejected" {
		return rec
	}
	s.mu.Lock()
	d := s.dispatches[rec.ID]
	var ready <-chan struct{}
	if rec.Status == "uncertain" {
		rec.Unresolved = d == nil
	} else if d != nil {
		ready = d.rejectionReady
	}
	s.mu.Unlock()
	if ready != nil {
		// SQLite has made the rejection visible. Let this dispatch
		// finish releasing its turn before inviting a new send.
		<-ready
	}
	return rec
}

var errSteerIdle = errors.New("실행이 끝났습니다. 일반 메시지로 보내세요.")
var errPromptConflict = errors.New("다른 세션 또는 메시지에 사용된 전송 ID입니다.")

// errSessionRunning refuses a plain prompt sent to a session whose run is
// under way. Native places such a prompt inside that turn; ez-code's ways to
// say something during a run are the queue and an immediate instruction.
var errSessionRunning = errors.New("세션이 실행 중입니다. 대기열에 넣거나 ‘지금 전달’로 보내세요.")

// errNoSteering is errSessionRunning for an agent that drops its turn when it
// gets another prompt (see acpRun), so that only the queue is left.
var errNoSteering = errors.New("세션이 실행 중입니다. 이 CLI는 실행 중에 지시를 더 받지 않으므로 대기열에 추가하세요.")

func (p *Provider) steers() bool { return acpCLIs[p.Protocol] == nil }

func (p *Provider) errRunning() error {
	if !p.steers() {
		return errNoSteering
	}
	return errSessionRunning
}

// errDispatchInFlight refuses a prompt for an idle session that another
// prompt is on its way to (see reserveDispatch).
var errDispatchInFlight = errors.New("이 세션에 먼저 보낸 요청을 전달하는 중입니다. 실행이 시작된 뒤 다시 보내세요.")
var (
	errHandoffScope     = errors.New("Native scope could not be verified")
	errHandoffRejected  = errors.New("Native rejected the request")
	errHandoffUncertain = errors.New("Native receipt could not be confirmed")
)

func handoffDigest(value any) string {
	raw, _ := json.Marshal(value)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (p *Provider) handoffBinding() (string, error) {
	if p.ID == "" || p.workspaceID == "" || p.projectID == "" || p.epoch == "" ||
		!filepath.IsAbs(p.workspace) || !filepath.IsAbs(p.Profile) || (p.Protocol != protocolOpenCodeV2 && !isAgentProtocol(p.Protocol)) {
		return "", errHandoffScope
	}
	identity := []string{p.ID, p.Protocol, p.projectID, p.workspaceID}
	if p.storageKey() != p.Profile {
		identity = append(identity, p.storageKey())
	}
	for _, path := range []string{p.workspace, p.Profile} {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || resolved != path {
			return "", errHandoffScope
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.IsDir() {
			return "", errHandoffScope
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return "", errHandoffScope
		}
		identity = append(identity, path, fmt.Sprintf("%d:%d", stat.Dev, stat.Ino))
	}
	return handoffDigest(identity), nil
}

func handoffWriteError(err error) error {
	switch nativeStatus(err) {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden,
		http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusUnprocessableEntity:
		return errHandoffRejected
	default:
		return errHandoffUncertain
	}
}

// receiptDoubt says why it is open whether Native took a prompt. The error's
// own text is not kept: it can repeat what was sent.
func receiptDoubt(err error) string {
	var transport *nativeTransportError
	status := nativeStatus(err)
	switch {
	case status != 0:
		return fmt.Sprintf("HTTP %d", status)
	case errors.Is(err, context.Canceled):
		return "요청 취소"
	case errors.As(err, &transport) && transport.timeout():
		return "응답 시간 초과"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "연결 거부"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return "연결 재설정"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "답 없이 연결 종료"
	case transport != nil:
		return "연결 실패"
	}
	return "읽을 수 없는 답"
}

func validPromptID(id string) bool {
	if len(id) != 32 || id != strings.ToLower(id) {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func promptBinding(p *Provider, session string) (string, error) {
	scope, err := p.handoffBinding()
	if err != nil {
		return "", err
	}
	return handoffDigest([]string{scope, session}), nil
}

// A fence row reserves a request ID that the client gave up on. Its body hash
// matches no prompt, so a late original POST with that ID takes the conflict
// path and never reaches Native. It reads as "abandoned" without a message.
const abandonedBodyHash = "abandoned"

func findPromptReceipt(ctx context.Context, db *sql.DB, id, binding string) (promptReceipt, error) {
	rec := promptReceipt{ID: id}
	err := db.QueryRowContext(ctx, `SELECT binding,body_hash,message_id,status FROM prompt_receipts WHERE request_id=?`, id).
		Scan(&rec.binding, &rec.bodyHash, &rec.Message, &rec.Status)
	if err == nil && rec.binding != binding {
		return rec, errPromptConflict
	}
	if err == nil && rec.bodyHash == abandonedBodyHash {
		rec.Status, rec.Message = "abandoned", ""
	}
	return rec, err
}

// abandonPromptReceipt fences a request ID before the client sends its prompt
// under a new ID or queues it. The reservation uses the same atomic INSERT as
// submitNativePrompt, so exactly one of them owns the ID: either the fence
// ("abandoned") or the original prompt, whose receipt is returned unchanged.
// A prompt refused before it was sent takes its row back (errDispatchInFlight);
// a fence that met that row finds it gone and writes its own.
func (s *State) abandonPromptReceipt(ctx context.Context, p *Provider, row Session, id string) (promptReceipt, error) {
	db := s.registry.db
	binding, err := promptBinding(p, row.Native)
	if err != nil {
		return promptReceipt{}, err
	}
	var rec promptReceipt
	for range 3 {
		if _, err = db.ExecContext(ctx, `INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status,created) VALUES(?,?,?,?,'rejected',?) ON CONFLICT(request_id) DO NOTHING`,
			id, binding, abandonedBodyHash, "abandoned_"+id, time.Now().UnixMilli()); err != nil {
			return promptReceipt{}, err
		}
		if rec, err = findPromptReceipt(ctx, db, id, binding); !errors.Is(err, sql.ErrNoRows) {
			break
		}
	}
	if err != nil {
		return rec, err
	}
	err = rec.observe(ctx, db, p, row.Native)
	return rec, err
}

// promptReceiptRoute serves GET …/prompt-receipts/{id}: the stored receipt,
// looked at again in Native while it is uncertain, or "unseen" when the ID has
// none in this session.
func (s *State) promptReceiptRoute(lookup func(http.ResponseWriter, *http.Request) (Session, *Provider)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		if !validPromptID(id) {
			http.Error(w, "전송 ID를 확인하세요.", 400)
			return
		}
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		binding, err := promptBinding(p, row.Native)
		if err != nil {
			http.Error(w, "작업 경로를 확인할 수 없습니다.", http.StatusConflict)
			return
		}
		rec, err := findPromptReceipt(r.Context(), s.registry.db, id, binding)
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, promptReceipt{ID: id, Status: "unseen"})
			return
		}
		if errors.Is(err, errPromptConflict) || errors.Is(err, errSteerIdle) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if err == nil {
			err = rec.observe(r.Context(), s.registry.db, p, row.Native)
		}
		if err != nil {
			http.Error(w, "전송 상태를 읽을 수 없습니다.", http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, s.described(rec))
	}
}

// abandonPromptReceiptRoute serves POST …/prompt-receipts/{id}/abandon with
// the same session and binding checks as the receipt read.
func (s *State) abandonPromptReceiptRoute(lookup func(http.ResponseWriter, *http.Request) (Session, *Provider)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		if !validPromptID(id) {
			http.Error(w, "전송 ID를 확인하세요.", 400)
			return
		}
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		rec, err := s.abandonPromptReceipt(r.Context(), p, row, id)
		if errors.Is(err, errPromptConflict) || errors.Is(err, errHandoffScope) {
			http.Error(w, "전송 ID 또는 작업 경로를 확인할 수 없습니다.", http.StatusConflict)
			return
		}
		if err != nil {
			http.Error(w, "전송 상태를 저장할 수 없습니다.", http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, s.described(rec))
	}
}

// receiptKeep is how long a settled receipt stays. A receipt answers a
// client that asks again about a request it sent, and keeps a request ID
// from being sent twice; the longest a client holds a request it is unsure
// of is as long as its browser keeps the page's storage, so the time is
// generous.
const receiptKeep = 90 * 24 * time.Hour

// pruneReceipts drops the settled receipts older than receiptKeep and
// returns how many. An uncertain one is never dropped: it is still to be
// decided. Rows without a time were written by a release before v0.9.0 (or
// after a rollback to one) and are given this moment, so they age from when
// this release first saw them.
func pruneReceipts(ctx context.Context, db *sql.DB, now time.Time) (int64, error) {
	if _, err := db.ExecContext(ctx, "UPDATE prompt_receipts SET created=? WHERE created=0", now.UnixMilli()); err != nil {
		return 0, err
	}
	dropped, err := db.ExecContext(ctx, "DELETE FROM prompt_receipts WHERE status<>'uncertain' AND created<?", now.Add(-receiptKeep).UnixMilli())
	if err != nil {
		return 0, err
	}
	return dropped.RowsAffected()
}

func (rec *promptReceipt) settle(ctx context.Context, db *sql.DB, status string) error {
	return db.QueryRowContext(ctx, `UPDATE prompt_receipts
		SET status=CASE WHEN status='uncertain' THEN ? ELSE status END
		WHERE request_id=? RETURNING status`, status, rec.ID).Scan(&rec.Status)
}

func (rec *promptReceipt) textHash() string { h, _, _ := strings.Cut(rec.bodyHash, ":"); return h }

func (rec *promptReceipt) inboxMatch(session string, item obj) bool {
	return item["id"] == rec.Message && item["sessionID"] == session && item["type"] == "user" &&
		handoffDigest(str(object(item["payload"])["text"])) == rec.textHash()
}

// What one look at Native says about a receipt.
type receiptSight int

const (
	// The lookups failed or disagreed; nothing is known.
	receiptUnknown receiptSight = iota
	// Native has the message in its history or inbox; the receipt is accepted.
	receiptSeen
	// Native answered both lookups and has it in neither place.
	receiptAbsent
	// The receipt was closed before this look; Native was not asked.
	receiptClosed
)

func (rec *promptReceipt) observe(ctx context.Context, db *sql.DB, p *Provider, session string) error {
	_, err := rec.look(ctx, db, p, session)
	return err
}

// look settles an uncertain receipt that Native has, and otherwise reports
// whether Native answered that it is absent. One absent answer proves nothing
// while the POST may still be read; followReceipt and settleStaleReceipts
// decide when absence does.
func (rec *promptReceipt) look(ctx context.Context, db *sql.DB, p *Provider, session string) (receiptSight, error) {
	if rec.Status != "uncertain" {
		return receiptClosed, nil
	}
	item, err := p.nativeMessage(ctx, session, rec.Message)
	if err == nil {
		msg, ok := p.messageProjection(item)
		if ok && msg.Role == "user" && handoffDigest(msg.Text) == rec.textHash() {
			return receiptSeen, rec.settle(ctx, db, "accepted")
		}
		return receiptUnknown, nil
	}
	if nativeStatus(err) != http.StatusNotFound {
		// HTTP failures leave the operation uncertain. A later look can
		// still settle it.
		return receiptUnknown, nil
	}
	value, err := p.call(ctx, http.MethodGet, p.sessionPath(session)+"/inbox", nil)
	if err != nil {
		return receiptUnknown, nil
	}
	for _, item := range rows(p.unwrap(value)) {
		if rec.inboxMatch(session, object(item)) {
			return receiptSeen, rec.settle(ctx, db, "accepted")
		}
	}
	// A queue-to-message transition between the two reads also lands here.
	return receiptAbsent, nil
}

// plain reports a receipt whose row shows that it was a prompt of text alone
// (a read-only review's evidence is attached after the digest), so not a
// command. The sweep of leftover receipts has only the row to go by.
func (rec *promptReceipt) plain() bool { return !strings.Contains(rec.bodyHash, ":") }

// A receiptPace is how long absence is watched before it counts.
type receiptPace struct {
	// The window: one look after each delay.
	delays []time.Duration
	// Looks in a row, the last ones of the window or later, that must find
	// the message absent.
	need int
	// Between looks once the window is over without a verdict.
	later time.Duration
	// Looks after the window that Native may leave undecided although it
	// answers otherwise, before the follow-up gives the session back.
	patience int
}

// After an answer from Native its handling of the request is over, and a few
// looks decide. Without one (a deadline, a request its sender gave up, a
// broken connection) Native may still be reading the prompt, so absence has
// to last minutes before it means anything.
var (
	receiptAnsweredPace   = receiptPace{delays: []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 6 * time.Second, 8 * time.Second}, need: 2, later: 30 * time.Second, patience: 10}
	receiptUnansweredPace = receiptPace{delays: slices.Repeat([]time.Duration{15 * time.Second}, 12), need: 8, later: 30 * time.Second, patience: 10}
)

// dispatchHoldLimit bounds the hold a dispatch puts on its session while
// Native does not show the session at work: a Native that answers nothing,
// or nothing that ends the hold, gives the session back after this long
// (see endHeldTooLong). It is longer than the window of
// receiptUnansweredPace, the time a prompt whose POST got no answer may
// still be being read: before that ends, a second prompt could still be
// folded into the first one's turn.
const dispatchHoldLimit = 4 * time.Minute

// How a failed dispatch ended, for its follow-up.
type receiptFollow struct {
	// Native answered the POST with a status.
	answered bool
	// Absence may close the receipt as rejected (see absenceCloses).
	// Otherwise the follow-up only accepts what it finds and ends the
	// sending mark.
	rejectable bool
}

// absenceCloses reports a send whose absence from Native means it was not
// taken: any prompt. Native keeps a prompt under the message ID it was sent
// with, in its inbox and then its history, whatever the prompt carries:
// attachments, references to files, skills or agents, steering, a review's
// evidence (seen on every pinned version, scripts/fault-injection-test.py).
// A command carries no ID: POST …/command takes none and answers without a
// body, so its absence proves nothing.
func absenceCloses(command string) bool { return command == "" }

// An openDispatch is a request this process is sending or still following.
// It is noted before the receipt row is written, so that nothing else takes
// the row for a leftover while its POST can still be read, and it keeps the
// session from being archived or deleted meanwhile.
type openDispatch struct {
	session, epoch string
	holds          int
	rejectionReady <-chan struct{}
}

func (s *State) holdDispatch(id, key, epoch string) (release func()) {
	s.mu.Lock()
	if s.dispatches == nil {
		s.dispatches = map[string]*openDispatch{}
	}
	d := s.dispatches[id]
	if d == nil {
		// A second holder is the same request arriving again; an ID reused
		// for another session never gets as far as its own POST.
		d = &openDispatch{session: key, epoch: epoch}
		s.dispatches[id] = d
	}
	d.holds++
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			if d.holds--; d.holds == 0 && s.dispatches[id] == d {
				delete(s.dispatches, id)
			}
			s.mu.Unlock()
		})
	}
}

// dispatchOpen reports a request to the session that is still being sent or
// followed. The caller holds s.mu.
func (s *State) dispatchOpen(key string) bool {
	for _, d := range s.dispatches {
		if d.session == key {
			return true
		}
	}
	return false
}

// markSubmitting notes a dispatch in flight and returns its turn, so that a
// follow-up of an earlier dispatch cannot clear a later one.
func (s *State) markSubmitting(key string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.markSubmittingLocked(key)
}

// reserveDispatch marks the session as having a prompt on its way, unless
// one already is and its turn has not started. Native folds a prompt that
// arrives before the previous one's turn began into that turn, so the two
// senders that can both find a session idle, the queue and a direct send,
// take this mark in one step instead of reading it and setting it later.
// Once a run is under way the mark does not hold a prompt back: where that
// one lands is Native's decision, as it was.
func (s *State) reserveDispatch(key string) (turn uint64, free bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.submitting[key] && !executing(s.sessions[key].Status) {
		return 0, false
	}
	return s.markSubmittingLocked(key), true
}

// dispatchHeld reports whether another request's prompt is on its way to
// the session, before anything is written for this one. A request already
// noted under the same ID is this one arriving again, which the receipt row
// sorts out. reserveDispatch decides between two that pass here together.
func (s *State) dispatchHeld(key, id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.submitting[key] && !executing(s.sessions[key].Status) && s.dispatches[id] == nil
}

func (s *State) markSubmittingLocked(key string) uint64 {
	// A new prompt owns its run even if the list sees it first and
	// clears the submitting flag before its start event arrives.
	if r := s.progress[key]; r != nil {
		r.stopped, r.again = false, 0
	}
	s.submitting[key] = true
	s.submitTurn++
	if s.submitTurns == nil {
		s.submitTurns = map[string]uint64{}
	}
	s.submitTurns[key] = s.submitTurn
	s.a2aObserveLocked(key, time.Now().UnixMilli())
	return s.submitTurn
}

// endSubmitting clears the mark of the given turn if no later dispatch or
// execution replaced it, and tells the queue and the lists. It reports
// whether it did.
func (s *State) endSubmitting(key string, turn uint64) bool {
	s.mu.Lock()
	row, ok := s.sessions[key]
	cleared := s.submitting[key] && s.submitTurns[key] == turn
	if cleared {
		delete(s.submitting, key)
		delete(s.submitTurns, key)
		if ok {
			s.emit("", "session", row)
		}
	}
	s.mu.Unlock()
	if cleared {
		s.notifyQueue()
	}
	return cleared
}

// endHeldTooLong ends the sending mark of a dispatch once holdLimit has
// passed since Native last showed the session at work, or since the
// dispatch if it never did. Only the mark ends: a receipt stays as its
// looks decide and its follow-up goes on, so a prompt that did arrive is
// still found, and nothing is sent again.
func (s *State) endHeldTooLong(p *Provider, row Session, turn uint64, since time.Time) {
	if time.Since(since) < s.holdLimit || !s.endSubmitting(row.Key, turn) {
		return
	}
	log.Printf("session %s: Native has not shown it at work for %s since a prompt was sent; it takes prompts again", row.Key, s.holdLimit)
	s.note("warn", "prompt.released", diagEvent{Provider: p.ID, Session: row.Key, Message: "Native가 세션의 실행을 알리지 않아, 전달 중인 프롬프트가 쥐고 있던 세션을 다음 프롬프트에 열었습니다."})
}

func (s *State) holdsSubmitting(key string, turn uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.submitting[key] && s.submitTurns[key] == turn
}

// followPause waits between two looks. It reports false when there is
// nothing left to follow: the Native process the request went to has exited,
// or the Daemon is stopping.
func (s *State) followPause(p *Provider, d time.Duration) bool {
	wait := time.NewTimer(d)
	defer wait.Stop()
	select {
	case <-wait.C:
		return true
	case <-p.exited:
	case <-s.lifetime.Done():
	}
	return false
}

// followEnded is the exit of a follow-up that could not finish. When the
// Native process is gone, nothing of the dispatch is in flight any more and
// nothing else would end its mark; the receipt waits for the next process,
// whose history decides it (settleStaleReceipts).
func (s *State) followEnded(p *Provider, key string, turn uint64) {
	select {
	case <-p.exited:
		s.endSubmitting(key, turn)
	default:
	}
}

// rejectAbsent keeps the session reserved if saving the decision fails.
// Coordinate only readers of this rejection, without holding the state
// lock during SQLite I/O or waiting for a diagnostic write.
func (s *State) rejectAbsent(ctx context.Context, rec *promptReceipt, key string, turn uint64) error {
	ready := make(chan struct{})
	defer close(ready)
	s.mu.Lock()
	if d := s.dispatches[rec.ID]; d != nil {
		d.rejectionReady = ready
	}
	s.mu.Unlock()
	if err := rec.settle(ctx, s.registry.db, "rejected"); err != nil {
		return err
	}
	s.endSubmitting(key, turn)
	return nil
}

// followReceipt ends the wait that a dispatch without a usable answer starts.
// The Daemon's own request is over by now. It looks for the message until
// Native has it (accepted), or, for a send whose absence closes it, until
// Native has answered for long enough that it has the message neither in
// history nor in its inbox and is not running the session: then the prompt
// did not arrive, the receipt closes as rejected and the session stops
// counting as sending. Nothing is sent again here or anywhere else on that
// result; a client offers the text back to the user.
//
// While Native does not answer at all, nothing is decided and the looks go on
// at a slower pace; the session is given back once the hold has lasted
// holdLimit without Native showing it at work (see endHeldTooLong), and the
// receipt stays uncertain until Native answers. When Native answers but
// cannot say anything about this message (the session is gone from it, the
// stored text differs), the follow-up gives the session back after a while
// and leaves the receipt uncertain. It also ends with the session and with
// the Native process.
func (s *State) followReceipt(p *Provider, row Session, rec promptReceipt, turn uint64, how receiptFollow, release func()) {
	defer release()
	db := s.registry.db
	pace := s.receiptUnanswered
	if how.answered {
		pace = s.receiptAnswered
	}
	absent, undecided := 0, 0
	worked := time.Now()
	for i := 0; ; i++ {
		delay := pace.later
		if i < len(pace.delays) {
			delay = pace.delays[i]
		}
		if !s.followPause(p, delay) {
			s.followEnded(p, row.Key, turn)
			return
		}
		s.mu.Lock()
		_, known := s.sessions[row.Key]
		s.mu.Unlock()
		if !known {
			// Removed, and its mark with it.
			return
		}
		s.endHeldTooLong(p, row, turn, worked)
		ctx, cancel := context.WithTimeout(s.lifetime, 10*time.Second)
		sight, _ := rec.look(ctx, db, p, row.Native)
		cancel()
		switch sight {
		case receiptSeen:
			// Its run normally reports the session's state from here.
			s.endSubmittingOnceIdle(p, row, rec.Message, turn, worked)
			return
		case receiptAbsent:
			absent++
		default:
			absent = 0
		}
		if i+1 < len(pace.delays) {
			continue
		}
		ctx, cancel = context.WithTimeout(s.lifetime, 10*time.Second)
		active, err := p.activity(ctx)
		if err == nil && executing(active[row.Native]) {
			worked = time.Now()
		}
		if err != nil || executing(active[row.Native]) {
			// Native does not answer, or is at work on the session.
			cancel()
			continue
		}
		switch {
		case sight != receiptAbsent:
			cancel()
			if undecided++; undecided < pace.patience {
				continue
			}
			log.Printf("prompt receipt %s: Native answers but not about this message; left uncertain", rec.ID)
			s.note("warn", "receipt.unconfirmed", diagEvent{Provider: p.ID, Session: row.Key, Message: "보낸 프롬프트가 Native에 도착했는지 확인하지 못했습니다."})
		case absent < pace.need:
			cancel()
			continue
		case how.rejectable:
			err = s.rejectAbsent(ctx, &rec, row.Key, turn)
			cancel()
			if err != nil {
				continue
			}
			if rec.Status == "rejected" {
				log.Printf("prompt receipt %s: Native answered that it does not have the message; closed as rejected", rec.ID)
				s.note("warn", "receipt.rejected", diagEvent{Provider: p.ID, Session: row.Key, Message: "Native에 없는 프롬프트를 전달되지 않은 것으로 닫았습니다."})
			}
			return
		default:
			cancel()
		}
		s.endSubmitting(row.Key, turn)
		return
	}
}

// endSubmittingOnceIdle ends the sending mark of a dispatch when no event
// did: once Native, on two checks in a row, is not running the session and
// no longer holds the message in its inbox. A dispatch without a message to
// look for passes "". The hold is counted from since (see endHeldTooLong):
// the dispatch, or the last time Native showed the session at work.
func (s *State) endSubmittingOnceIdle(p *Provider, row Session, message string, turn uint64, since time.Time) {
	quiet := 0
	for i := 0; s.holdsSubmitting(row.Key, turn); i++ {
		delay := s.receiptIdle
		if i >= 10 {
			delay = s.receiptAnswered.later
		}
		if !s.followPause(p, delay) {
			s.followEnded(p, row.Key, turn)
			return
		}
		ctx, cancel := context.WithTimeout(s.lifetime, 10*time.Second)
		active, err := p.activity(ctx)
		if err == nil && executing(active[row.Native]) {
			since = time.Now()
		}
		idle := err == nil && !executing(active[row.Native])
		if idle && message != "" {
			value, err := p.call(ctx, http.MethodGet, p.sessionPath(row.Native)+"/inbox", nil)
			idle = err == nil && !slices.ContainsFunc(rows(p.unwrap(value)), func(item any) bool { return object(item)["id"] == message })
		}
		cancel()
		if !idle {
			quiet = 0
			s.endHeldTooLong(p, row, turn, since)
			continue
		}
		if quiet++; quiet >= 2 {
			s.endSubmitting(row.Key, turn)
			return
		}
	}
}

// endSubmittingAfterWindow is the follow-up of a prompt sent without a
// request ID. It has no receipt and no message to look for, so the mark ends
// when Native, after the same wait as a receipt's, is not running the session.
func (s *State) endSubmittingAfterWindow(p *Provider, row Session, turn uint64, answered bool) {
	began := time.Now()
	pace := s.receiptUnanswered
	if answered {
		pace = s.receiptAnswered
	}
	var window time.Duration
	for _, delay := range pace.delays {
		window += delay
	}
	if !s.followPause(p, window) {
		s.followEnded(p, row.Key, turn)
		return
	}
	s.endSubmittingOnceIdle(p, row, "", turn, began)
}

// settleStaleReceipts closes the uncertain receipts that a newly started
// Native finds for its sessions. Whatever an earlier Native process had in
// flight ended with that process, so the history decides: what it holds is
// accepted, and a plain prompt that it answers twice, some seconds apart, it
// does not hold is rejected. A send with attachments or Native options stays
// uncertain when absent: its row does not tell a prompt from a command (see
// absenceCloses). Requests sent to this process are left to their follow-up.
// It runs once per Native process, on its own goroutine.
func (s *State) settleStaleReceipts(p *Provider) {
	if s.registry == nil {
		return
	}
	db := s.registry.db
	ctx, cancel := context.WithCancel(s.lifetime)
	defer cancel()
	defer s.notifyQueue()
	var open int
	if db.QueryRowContext(ctx, "SELECT count(*) FROM prompt_receipts WHERE status='uncertain'").Scan(&open) != nil || open == 0 {
		return
	}
	type leftover struct {
		scoped  *Provider
		session string
		rec     promptReceipt
	}
	var targets []leftover
	s.mu.Lock()
	for _, row := range s.sessions {
		if row.Provider != p.ID {
			continue
		}
		if ws, ok := s.projects[row.Project].workspace(row.Workspace); ok {
			targets = append(targets, leftover{scoped: p.inWorkspace(row.Project, ws), session: row.Native})
		}
	}
	s.mu.Unlock()
	// Sent to this very process: a follow-up owns it.
	current := func(id string) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		d := s.dispatches[id]
		return d != nil && d.epoch == p.epoch
	}
	var absent []leftover
	for _, t := range targets {
		binding, err := promptBinding(t.scoped, t.session)
		if err != nil {
			continue
		}
		found, err := db.QueryContext(ctx, "SELECT request_id,body_hash,message_id FROM prompt_receipts WHERE binding=? AND status='uncertain'", binding)
		if err != nil {
			return
		}
		var stale []promptReceipt
		for found.Next() {
			rec := promptReceipt{binding: binding, Status: "uncertain"}
			if found.Scan(&rec.ID, &rec.bodyHash, &rec.Message) == nil {
				stale = append(stale, rec)
			}
		}
		found.Close()
		for _, rec := range stale {
			if current(rec.ID) {
				continue
			}
			look, done := context.WithTimeout(ctx, 10*time.Second)
			sight, _ := rec.look(look, db, t.scoped, t.session)
			done()
			if sight == receiptAbsent && rec.plain() {
				t.rec = rec
				absent = append(absent, t)
			}
		}
	}
	if len(absent) == 0 || !s.followPause(p, s.receiptSweepGap) {
		return
	}
	check, done := context.WithTimeout(ctx, 10*time.Second)
	active, err := p.activity(check)
	done()
	if err != nil {
		return
	}
	for _, t := range absent {
		look, done := context.WithTimeout(ctx, 10*time.Second)
		sight, _ := t.rec.look(look, db, t.scoped, t.session)
		if sight == receiptAbsent && !executing(active[t.session]) && !current(t.rec.ID) {
			if t.rec.settle(look, db, "rejected") == nil && t.rec.Status == "rejected" {
				log.Printf("prompt receipt %s: left by an earlier Native process and absent from the history; closed as rejected", t.rec.ID)
				s.note("warn", "receipt.rejected", diagEvent{Provider: p.ID, Session: p.ID + "~" + t.session, Message: "이전 Native 프로세스가 받지 못한 프롬프트를 전달되지 않은 것으로 닫았습니다."})
			}
		}
		done()
	}
}

func (s *State) submitIdentifiedPrompt(ctx context.Context, p *Provider, row Session, id, text string, files ...promptAttachment) (promptReceipt, error) {
	return s.submitNativePrompt(ctx, p, row, id, text, nativePromptOptions{}, files...)
}

// promptSeen reports whether the request ID already has a receipt in this
// session. When that cannot be told it says yes, and submitNativePrompt
// reports why.
func (s *State) promptSeen(ctx context.Context, p *Provider, row Session, id string) bool {
	binding, err := promptBinding(p, row.Native)
	if err != nil {
		return true
	}
	_, err = findPromptReceipt(ctx, s.registry.db, id, binding)
	return !errors.Is(err, sql.ErrNoRows)
}

func (s *State) submitNativePrompt(ctx context.Context, p *Provider, row Session, id, text string, opt nativePromptOptions, files ...promptAttachment) (promptReceipt, error) {
	db := s.registry.db
	binding, err := promptBinding(p, row.Native)
	if err != nil {
		return promptReceipt{}, err
	}
	rec := promptReceipt{ID: id, binding: binding, bodyHash: handoffDigest(text), Status: "uncertain"}
	var attachmentHash string
	if len(files) > 0 {
		attachmentHash = handoffDigest(files)
		rec.bodyHash += ":" + attachmentHash
	}
	if opt.Delivery != "" || len(opt.References) > 0 {
		rec.bodyHash += ":" + handoffDigest(opt)
	}
	// Observe an earlier operation even if the catalog or file has since changed.
	if existing, err := findPromptReceipt(ctx, db, id, binding); err == nil {
		if existing.bodyHash != rec.bodyHash {
			return existing, errPromptConflict
		}
		err = existing.observe(ctx, db, p, row.Native)
		return existing, err
	} else if !errors.Is(err, sql.ErrNoRows) {
		return rec, err
	}
	if s.dispatchHeld(row.Key, id) {
		return rec, errDispatchInFlight
	}
	if opt.Delivery == "steer" && !executing(row.Status) {
		return rec, errSteerIdle
	}
	if opt.Delivery == "steer" && !p.steers() {
		return rec, errNoSteering
	}
	if row.ReadOnlyReview {
		if len(files) > 0 || len(opt.References) > 0 {
			return rec, errReadOnlyReview
		}
		evidence, err := s.reviewEvidence(ctx, p, row)
		if err != nil {
			return rec, err
		}
		files = []promptAttachment{evidence}
	}
	// The session's Project boundary rules, before anything is stored for
	// the turn (see project_scope.go).
	if err := s.ensureProjectScope(ctx, p, row, nil); err != nil {
		return rec, err
	}
	body, command, err := s.nativeInput(ctx, p, row, opt, id, text, attachmentHash, &rec.PartialResults)
	if err != nil {
		return rec, err
	}
	var told func()
	if command == "" && opt.Delivery != "steer" {
		more, sent, err := s.briefing(ctx, row)
		if err != nil {
			return rec, err
		}
		if len(more) > 0 {
			files, told = append(slices.Clone(files), more...), sent
		}
	}
	if isAgentProtocol(p.Protocol) {
		if len(rows(body["agents"])) > 0 || len(rows(body["skills"])) > 0 {
			return rec, errNativeInput
		}
		if _, _, err := p.agentFiles[row.Model].prepare(text, promptFiles(rows(body["files"]), files), row.ReadOnlyReview); err != nil {
			return rec, err
		}
	}
	rec.Message = fmt.Sprintf("msg_%012x%s", (uint64(time.Now().UnixMilli())<<12)&((1<<48)-1), token()[:14])
	// Noted before the row exists; see openDispatch.
	release := s.holdDispatch(id, row.Key, p.epoch)
	following := false
	defer func() {
		if !following {
			release()
		}
	}()
	insert, err := db.ExecContext(ctx, `INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status,created) VALUES(?,?,?,?,'uncertain',?) ON CONFLICT(request_id) DO NOTHING`, id, binding, rec.bodyHash, rec.Message, time.Now().UnixMilli())
	if err != nil {
		return rec, err
	}
	n, err := insert.RowsAffected()
	if err != nil {
		return rec, err
	}
	if n == 0 {
		old, err := findPromptReceipt(ctx, db, id, binding)
		if errors.Is(err, sql.ErrNoRows) {
			// The request that owned this ID was refused below and took its
			// row back between the two statements; this replay of it gets
			// the same answer.
			return rec, errDispatchInFlight
		}
		if err != nil {
			return old, err
		}
		if old.bodyHash != rec.bodyHash {
			return old, errPromptConflict
		}
		err = old.observe(ctx, db, p, row.Native)
		return old, err
	}
	rec.fresh = true
	// The row is this request's own (a replay of the same ID returned
	// above). If another prompt took the session since dispatchHeld looked,
	// nothing is sent and the row just written is taken back, so the same
	// ID can be sent later.
	takeBack := func() {
		if _, err := db.ExecContext(ctx, `DELETE FROM prompt_receipts WHERE request_id=? AND message_id=? AND status='uncertain'`, id, rec.Message); err != nil {
			_ = rec.settle(ctx, db, "rejected")
		}
	}
	turn, free := s.reserveDispatch(row.Key)
	if !free {
		takeBack()
		return rec, errDispatchInFlight
	}
	if opt.Delivery != "steer" && !row.ReadOnlyReview {
		s.recordTurnCheckpoint(ctx, row, rec.Message, text)
	}
	value, err := p.dispatchNativeInput(ctx, row.Native, text, row.Agent, row.Model, row.Variant, rec.Message, body, command, files...)
	if !p.steers() && nativeStatus(err) == http.StatusConflict {
		// The adapter's own word: a run came first and nothing was sent.
		s.endSubmitting(row.Key, turn)
		takeBack()
		return rec, errNoSteering
	}
	// The Provider value belongs to the request; what follows outlives it.
	followed := *p
	if err != nil && !errors.Is(handoffWriteError(err), errHandoffRejected) {
		following = true
		s.note("warn", "receipt.uncertain", diagEvent{Provider: p.ID, Session: row.Key, Status: nativeStatus(err), Message: "보낸 프롬프트를 Native가 받았는지 알 수 없어 다시 확인합니다 (" + receiptDoubt(err) + ")."})
		go s.followReceipt(&followed, row, rec, turn, receiptFollow{answered: nativeStatus(err) != 0, rejectable: absenceCloses(command)}, release)
		return rec, nil
	}
	if err != nil {
		s.endSubmitting(row.Key, turn)
		configFailed := isAgentProtocol(p.Protocol) && nativeStatus(err) == http.StatusUnprocessableEntity
		err = rec.settle(ctx, db, "rejected")
		if configFailed && err == nil {
			return rec, errAgentSelection
		}
		return rec, err
	}
	// Native answered that it took the request. Its events normally end the
	// sending mark within moments; the watch covers the ones that get lost.
	message := rec.Message
	if command != "" {
		message = "" // a command does not carry the ID
	} else if !rec.inboxMatch(row.Native, object(p.unwrap(value))) {
		log.Printf("prompt receipt %s: Native took the prompt without showing the message it made", rec.ID)
		s.note("info", "receipt.unshown", diagEvent{Provider: p.ID, Session: row.Key, Message: "Native가 프롬프트를 받았지만 만든 메시지를 보여 주지 않았습니다."})
	}
	go s.endSubmittingOnceIdle(&followed, row, message, turn, time.Now())
	if told != nil {
		told()
	}
	err = rec.settle(ctx, db, "accepted")
	return rec, err
}
