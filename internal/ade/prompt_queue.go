package ade

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

type queueItem struct {
	ID         string `json:"id"`
	Session    string `json:"session"`
	Project    string `json:"project"`
	Workspace  string `json:"workspace"`
	Epoch      string `json:"epoch"`
	Generation string `json:"generation"`
	Text       string `json:"text"`
	State      string `json:"state"`
	Revision   int64  `json:"revision"`
	// Why a blocked item cannot be sent, when the Daemon can tell:
	// "choices" means the session's model or agent mode is no longer offered,
	// "scope" that the Project boundary rules could not be confirmed. A
	// waiting item has "prepare" while the Worktree is being prepared, and
	// "prepare-failed" when that failed and the user has to decide.
	Reason string `json:"reason,omitempty"`
}

// queueBlockGrace is how long a session's model or agent must stay missing
// from a freshly read catalog before its queued item is blocked. A catalog
// right after a Provider restart can be briefly incomplete.
var queueBlockGrace = 15 * time.Second

// queueStallGrace is how long a row may fail to be sent, for a reason that
// proves it never reached Native, before it stops as "blocked". Until then
// it is retried every queueRetryDelay.
var (
	queueStallGrace = 30 * time.Second
	queueRetryDelay = 2 * time.Second
)

// queueDrainLimit is how many sessions the drain worker dispatches at once.
// It stays well under the registry's eight SQLite connections.
const queueDrainLimit = 4

// The drain worker keeps two facts per row in State.queueUnavailable, next
// to the catalog times stored under the row ID itself: the row it is
// dispatching right now, and when a row first failed to make progress.
type (
	queueFlight string
	queueStall  string
)

const queueColumns = "id,session,project,workspace,epoch,generation,text,state,revision"

func scanQueue(rows interface{ Scan(...any) error }) (queueItem, error) {
	var q queueItem
	err := rows.Scan(&q.ID, &q.Session, &q.Project, &q.Workspace, &q.Epoch, &q.Generation, &q.Text, &q.State, &q.Revision)
	return q, err
}

// The queue holds this many prompts for one session, and in all.
const (
	queueSessionLimit = 32
	queueLimit        = 512
	queueTextLimit    = 48000 // bytes
)

var errQueueFull = refuse(http.StatusConflict, "대기열 한도에 도달했습니다.")

// queuePrompt puts a prompt at the end of its session's queue. q.State and
// q.Revision are those of a new one. The queue looks at it once the caller's
// transaction is through and notifyQueue was called.
func queuePrompt(ctx context.Context, tx *sql.Tx, q queueItem) error {
	var count, total int
	if err := tx.QueryRowContext(ctx, "SELECT count(*),(SELECT count(*) FROM prompt_queue) FROM prompt_queue WHERE session=?", q.Session).Scan(&count, &total); err != nil {
		return err
	}
	if count >= queueSessionLimit || total >= queueLimit {
		return errQueueFull
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO prompt_queue("+queueColumns+",position) VALUES(?,?,?,?,?,?,?,'waiting',1,(SELECT coalesce(max(position),0)+1 FROM prompt_queue WHERE session=?))",
		q.ID, q.Session, q.Project, q.Workspace, q.Epoch, q.Generation, q.Text, q.Session)
	return err
}

// promptQueued reports whether the prompt with an ID waits in the queue or was
// handed to Native already: its row is gone then, and its receipt stays.
func promptQueued(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id string) (bool, error) {
	var seen int
	err := db.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM prompt_queue WHERE id=?)+(SELECT count(*) FROM prompt_receipts WHERE request_id=?)", id, id).Scan(&seen)
	return seen > 0, err
}

func (s *State) queueRoutes(mux *http.ServeMux, lookup func(http.ResponseWriter, *http.Request) (Session, *Provider)) {
	db := s.registry.db
	path := "/api/sessions/{key}/queue"
	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		rows, err := db.QueryContext(r.Context(), "SELECT "+queueColumns+" FROM prompt_queue WHERE session=? AND project=? AND workspace=? ORDER BY position,id", row.storedKey(), row.Project, row.Workspace)
		if err != nil {
			http.Error(w, "대기열 조회 실패", 500)
			return
		}
		defer rows.Close()
		out := []queueItem{}
		for rows.Next() {
			q, err := scanQueue(rows)
			if err != nil {
				http.Error(w, "대기열 조회 실패", 500)
				return
			}
			q.Session = row.Key
			q.Reason = queueBlockReason(p, row, q)
			if q.Reason == "" && q.State == "blocked" && s.projectScope.sessionFailed(row.Key) {
				q.Reason = "scope" // see project_scope.go
			}
			if hold := s.commands.hold(row.Workspace); hold != nil && q.State == "waiting" {
				if q.Reason = "prepare"; hold.Failed {
					q.Reason = "prepare-failed"
				}
			}
			out = append(out, q)
		}
		if rows.Err() != nil {
			http.Error(w, "대기열 조회 실패", 500)
			return
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ID, Project, Workspace, Epoch, Generation, Text, Action string
			Revision                                                int64
		}
		if !input(w, r, &in) {
			return
		}
		if !validPromptID(in.ID) {
			http.Error(w, "잘못된 대기 항목", 400)
			return
		}
		lock := s.projectLock(in.Project)
		if lock == nil {
			http.NotFound(w, r)
			return
		}
		lock.RLock()
		defer lock.RUnlock()
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		if row.Project != in.Project || row.Workspace != in.Workspace || s.generation != in.Generation || p.epoch != in.Epoch {
			http.Error(w, "작업 경로 또는 Provider가 바뀌었습니다.", http.StatusConflict)
			return
		}
		if (in.Action == "add" || in.Action == "edit") && (strings.TrimSpace(in.Text) == "" || len(in.Text) > queueTextLimit) {
			http.Error(w, "대기 메시지 길이를 확인하세요.", 400)
			return
		}
		tx, err := db.BeginTx(r.Context(), nil)
		if err != nil {
			http.Error(w, "대기열 저장 실패", 500)
			return
		}
		defer tx.Rollback()
		q, readErr := scanQueue(tx.QueryRow("SELECT "+queueColumns+" FROM prompt_queue WHERE id=?", in.ID))
		if readErr != nil && !errors.Is(readErr, sql.ErrNoRows) {
			http.Error(w, "대기열 조회 실패", 500)
			return
		}
		if readErr == nil && (q.Session != row.storedKey() || q.Project != row.Project || q.Workspace != row.Workspace) {
			http.NotFound(w, r)
			return
		}
		if in.Action == "add" {
			if readErr == nil {
				if q.Text != in.Text {
					http.Error(w, "사용 중인 대기 ID", http.StatusConflict)
					return
				}
				writeJSON(w, q)
				return
			}
			// The response to adding a prompt can be lost after the worker has
			// already delivered and removed its row. Keep the same receipt ID.
			var deliveredBinding, deliveredHash string
			receiptErr := tx.QueryRow("SELECT binding,body_hash FROM prompt_receipts WHERE request_id=?", in.ID).Scan(&deliveredBinding, &deliveredHash)
			if receiptErr == nil {
				binding, bindingErr := promptBinding(p, row.Native)
				if bindingErr != nil || binding != deliveredBinding || handoffDigest(in.Text) != deliveredHash {
					http.Error(w, "전송 ID 충돌", http.StatusConflict)
					return
				}
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if !errors.Is(receiptErr, sql.ErrNoRows) {
				http.Error(w, "접수 확인 실패", 500)
				return
			}
			err = queuePrompt(r.Context(), tx, queueItem{ID: in.ID, Session: row.storedKey(), Project: row.Project, Workspace: row.Workspace, Epoch: p.epoch, Generation: s.generation, Text: in.Text})
			if errors.Is(err, errQueueFull) {
				http.Error(w, errQueueFull.message, errQueueFull.status)
				return
			}
		} else {
			if readErr != nil {
				http.NotFound(w, r)
				return
			}
			// Only a waiting row can be changed. Any row can be removed,
			// except the one the worker is dispatching at this moment: a
			// claimed row it is not dispatching is being recovered from
			// its receipt, and recovery never sends.
			_, dispatching := s.queueUnavailable.Load(queueFlight(q.ID))
			if q.Revision != in.Revision || dispatching || q.State != "waiting" && in.Action != "remove" {
				http.Error(w, "대기 항목이 변경되었습니다.", http.StatusConflict)
				return
			}
			switch in.Action {
			case "edit":
				_, err = tx.Exec("UPDATE prompt_queue SET text=?,revision=revision+1 WHERE id=?", in.Text, q.ID)
			case "remove":
				_, err = tx.Exec("DELETE FROM prompt_queue WHERE id=?", q.ID)
				if err == nil {
					s.queueUnavailable.Delete(q.ID)
					s.queueUnavailable.Delete(queueStall(q.ID))
				}
			case "resume":
				_, err = tx.Exec("UPDATE prompt_queue SET epoch=?,generation=?,revision=revision+1 WHERE id=?", p.epoch, s.generation, q.ID)
			case "up", "down":
				order, op := "DESC", "<"
				if in.Action == "down" {
					order, op = "ASC", ">"
				}
				var other string
				var pos, otherPos int64
				err = tx.QueryRow("SELECT position FROM prompt_queue WHERE id=?", q.ID).Scan(&pos)
				if err == nil {
					err = tx.QueryRow("SELECT id,position FROM prompt_queue WHERE session=? AND state='waiting' AND position "+op+" ? ORDER BY position "+order+" LIMIT 1", row.storedKey(), pos).Scan(&other, &otherPos)
				}
				if errors.Is(err, sql.ErrNoRows) {
					http.Error(w, "이동할 위치가 없습니다.", http.StatusConflict)
					return
				}
				if err == nil {
					_, err = tx.Exec("UPDATE prompt_queue SET revision=revision+1,position=CASE id WHEN ? THEN ? ELSE ? END WHERE id IN (?,?)", q.ID, otherPos, pos, q.ID, other)
				}
			default:
				http.Error(w, "알 수 없는 대기열 동작", 400)
				return
			}
		}
		if err != nil || tx.Commit() != nil {
			http.Error(w, "대기열 저장 실패", 500)
			return
		}
		s.notifyQueue()
		w.WriteHeader(http.StatusNoContent)
	})
}

// queueSight is the queue as the browsers know it: per stored session key,
// what its rows look like.
type queueSight struct {
	mu   sync.Mutex
	rows map[string]string
}

// showQueue tells the browsers of every session whose queued prompts changed.
// Everything that writes the queue wakes the drain worker, which looks here
// before it sends and after each row.
func (s *State) showQueue(ctx context.Context) {
	s.queueSight.mu.Lock()
	defer s.queueSight.mu.Unlock()
	rows, err := s.registry.db.QueryContext(ctx, "SELECT session,id,state,revision,position FROM prompt_queue ORDER BY session,position,id")
	if err != nil {
		return
	}
	defer rows.Close()
	now, count := map[string]string{}, map[string]int{}
	for rows.Next() {
		var session, id, state string
		var revision, position int64
		if rows.Scan(&session, &id, &state, &revision, &position) != nil {
			return
		}
		now[session] += fmt.Sprintf("%s %s %d %d\n", id, state, revision, position)
		count[session]++
	}
	if rows.Err() != nil {
		return
	}
	var changed []string
	for session, sight := range now {
		if s.queueSight.rows[session] != sight {
			changed = append(changed, session)
		}
	}
	for session := range s.queueSight.rows {
		if now[session] == "" {
			changed = append(changed, session)
		}
	}
	s.queueSight.rows = now
	if len(changed) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queued = count
	for _, session := range changed {
		if _, key := splitStoredKey(session); s.sessions[key].storedKey() == session {
			s.emit("", "queue", obj{"session": key, "count": count[session]})
			s.progressOf(s.sessions[key], time.Now().UnixMilli())
			s.showProgress(key)
		}
	}
}

func (s *State) notifyQueue() {
	if s.wakeQueue == nil {
		return
	}
	select {
	case s.wakeQueue <- struct{}{}:
	default:
	}
}

// Only an unclaimed row may cause a Native submission. Recovery for a claimed
// row reads the receipt, including after a daemon restart or a transport error.
// Runs directly in-process against State methods without daemon self-HTTP dialing.
func (s *State) drainQueue(ctx context.Context) {
	// Event-driven via s.wakeQueue with a slow 30s safety sweep (no 1s idle DB churn).
	fallback := time.NewTicker(30 * time.Second)
	defer fallback.Stop()
	db := s.registry.db
	// Sessions drain side by side so that one session or Provider whose
	// Native does not answer (a send waits up to 30 s, a recovery 20 s) does
	// not hold back the others. A session has at most one row in flight: a
	// later pass sees that row claimed and would otherwise recover it while
	// its send is still running. Shutdown waits for rows in flight, as it
	// did when they ran on this goroutine.
	//
	// See queueFlights for which sessions a pass starts.
	var (
		items   sync.WaitGroup
		flights = queueFlights{flight: map[string]bool{}, owed: map[string]bool{}}
		again   = make(chan struct{}, 1)
	)
	defer items.Wait()
	s.notifyQueue()
	sweep := true
	// A pass and each row it dispatches are steps of the Daemon's work (see
	// workWatch); waiting for news is not.
	var step *workStep
	defer func() { step.done() }()
	for {
		step.done()
		news := true
		select {
		case <-ctx.Done():
			return
		case <-s.wakeQueue:
		case <-again:
			news = false
		case <-fallback.C:
			sweep = true
		}
		step = s.work.begin("prompt queue", queueStepLimit)
		if sweep {
			// Rows whose owner is gone can never be drained or removed
			// through their session; clear them on the slow sweep.
			sweep = false
			_, _ = s.queueBlockers(ctx, "", "")
		}
		s.showQueue(ctx)
		rows, err := db.QueryContext(ctx, "SELECT "+queueColumns+" FROM prompt_queue q WHERE NOT EXISTS(SELECT 1 FROM prompt_queue older WHERE older.session=q.session AND older.position<q.position) ORDER BY position")
		if err != nil {
			continue
		}
		var batch []queueItem
		for rows.Next() {
			q, e := scanQueue(rows)
			if e == nil {
				batch = append(batch, q)
			}
		}
		rows.Close()
		for _, q := range flights.start(batch, news) {
			items.Go(func() {
				row := s.work.begin("prompt queue", queueStepLimit)
				s.drainQueueItem(ctx, db, q)
				s.showQueue(ctx)
				row.done()
				if flights.done(q.Session) {
					select {
					case again <- struct{}{}:
					default:
					}
				}
			})
		}
	}
}

// queueFlights decides which sessions a pass of the drain worker starts.
//
// A pass that news started (a wake, the slow sweep) looks at the head row of
// every session. It may find a session in flight, or every slot taken; that
// session has not had its look at the news and is owed one. It gets it when a
// row returns, ahead of the others, in a pass that looks only at the sessions
// owed a look. If that pass looked at every session, rows that make no
// progress would start each other for ever.
type queueFlights struct {
	mu     sync.Mutex
	flight map[string]bool // session in flight -> news arrived meanwhile
	owed   map[string]bool // sessions owed a look
	slots  int
}

// start returns the rows to dispatch now, from the head rows in queue order.
func (f *queueFlights) start(heads []queueItem, news bool) []queueItem {
	f.mu.Lock()
	defer f.mu.Unlock()
	listed := make(map[string]bool, len(heads))
	for _, q := range heads {
		listed[q.Session] = true
	}
	for session := range f.owed {
		if !listed[session] {
			delete(f.owed, session)
		}
	}
	heads = slices.Clone(heads)
	slices.SortStableFunc(heads, func(a, b queueItem) int {
		switch {
		case f.owed[a.Session] == f.owed[b.Session]:
			return 0
		case f.owed[a.Session]:
			return -1
		}
		return 1
	})
	var now []queueItem
	for _, q := range heads {
		if !news && !f.owed[q.Session] {
			continue
		}
		if _, busy := f.flight[q.Session]; busy {
			if news {
				f.flight[q.Session] = true
			}
			continue
		}
		if f.slots == queueDrainLimit {
			f.owed[q.Session] = true
			continue
		}
		delete(f.owed, q.Session)
		f.flight[q.Session] = false
		f.slots++
		now = append(now, q)
	}
	return now
}

// done notes that the session's row returned and reports whether a session
// is owed a look.
func (f *queueFlights) done(session string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.flight[session] {
		f.owed[session] = true
	}
	delete(f.flight, session)
	f.slots--
	return len(f.owed) > 0
}

// A row moves waiting -> sending -> (checking ->) gone, or stops as blocked.
//
//   - waiting: not sent. Only this state can cause a Native write.
//   - sending: claimed. Its receipt, stored before the Native write, says
//     what became of it; without a receipt it was never sent.
//   - checking: sent, and Native has not confirmed it yet.
//   - blocked: provably not delivered and not going to be. The client
//     offers the text for editing and sending again, so a row whose
//     delivery is merely unconfirmed must never end up here.
//
// No state is a dead end: every row can be removed unless it is being
// dispatched at that moment, and a row that cannot make progress either
// returns to waiting, stops as blocked, or stays checking where the user
// can remove it.
func (s *State) drainQueueItem(ctx context.Context, db *sql.DB, q queueItem) {
	s.mu.Lock()
	_, public := splitStoredKey(q.Session)
	row, ok := s.sessions[public]
	p := s.providers[row.Provider]
	project, hasProject := s.projects[row.Project]
	healthy := p != nil && s.health[row.Provider].API && s.health[row.Provider].Stream
	s.mu.Unlock()
	if !ok || row.storedKey() != q.Session || !healthy || !hasProject || row.Project != q.Project || row.Workspace != q.Workspace {
		return
	}
	ws, hasWS := project.workspace(row.Workspace)
	if !hasWS {
		return
	}
	lock := s.projectLock(row.Project)
	if lock == nil {
		return
	}
	lock.RLock()
	defer lock.RUnlock()

	if c := s.control(p.ID); c != nil {
		if !c.admission.TryRLock() {
			return
		}
		defer c.admission.RUnlock()
		s.mu.Lock()
		cur := s.providers[p.ID]
		ready := c.lifecycle == "running" && cur != nil && cur.epoch == p.epoch
		s.mu.Unlock()
		if !ready {
			return
		}
	}
	q.Session = public
	scoped := p.inWorkspace(row.Project, ws)
	switch q.State {
	case "waiting":
		s.sendQueueItem(ctx, db, p, scoped, row.Key, q)
	case "sending", "checking":
		s.recoverQueueItem(ctx, db, scoped, row, q)
	}
}

// sendQueueItem sends a waiting row if its session is idle right now. p is
// the registered Provider, whose catalog a refresh updates; scoped is the
// same Provider bound to the row's workspace.
func (s *State) sendQueueItem(ctx context.Context, db *sql.DB, p, scoped *Provider, key string, q queueItem) {
	if q.Generation != s.generation || q.Epoch != p.epoch {
		return
	}
	// Not a failure of the row's own: it can wait for the preparation of its
	// Worktree as long as that takes.
	if s.commands.hold(q.Workspace) != nil {
		return
	}
	// Read the session again now that the project lock and the Provider's
	// admission are held. Waiting for them can take as long as a file save
	// or a worktree operation, and a prompt sent directly in that time has
	// made the session busy. Both sides hold the lock shared, so a direct
	// send that starts after this read is still possible; the window is the
	// few statements up to the receipt, no longer the wait for the lock.
	s.mu.Lock()
	row, ok := s.sessions[key]
	// Agents that go on after the run that started them still work on it: the
	// next prompt is for after their results.
	idle := ok && row.Project == q.Project && row.Workspace == q.Workspace && !executing(row.Status) && !s.submitting[key] && !s.agentsAtWork(key) &&
		row.Attention.Known && row.Attention.Permissions+row.Attention.Questions == 0
	s.mu.Unlock()
	if !idle {
		return
	}
	if !sessionChoicesAvailable(p, row) {
		s.holdOrBlockQueueItem(ctx, db, p, row, q)
		return
	}
	s.queueUnavailable.Delete(q.ID)
	// Bind before claiming. A workspace that cannot be bound (deleted, or
	// replaced by a link) cannot be sent to, and a row claimed for it would
	// have nothing to recover from.
	if _, err := promptBinding(scoped, row.Native); err != nil {
		s.stallQueueItem(ctx, db, q)
		return
	}
	// The mark comes before the claim so that a claimed row is never seen
	// without it while its dispatch can still happen.
	s.queueUnavailable.Store(queueFlight(q.ID), true)
	defer s.queueUnavailable.Delete(queueFlight(q.ID))
	res, e := db.ExecContext(ctx, "UPDATE prompt_queue SET state='sending', revision=revision+1 WHERE id=? AND state='waiting' AND revision=?", q.ID, q.Revision)
	if e != nil {
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// A queued prompt is the session's first as much as a typed one is (a
	// schedule's run into a fresh session, a queue filled before the first
	// send): it names an unnamed session the same way.
	untitled := s.awaitsFirstPromptTitle(callCtx, scoped, row, q.Text)
	rec, err := s.submitNativePrompt(callCtx, scoped, row, q.ID, q.Text, nativePromptOptions{})
	switch {
	case errors.Is(err, errPromptConflict) || errors.Is(err, errSteerIdle) || errors.Is(err, errNativeInput):
		// Definite: this ID or input can never be sent as it is.
		_, _ = db.Exec("UPDATE prompt_queue SET state='blocked',revision=revision+1 WHERE id=? AND state='sending'", q.ID)
		s.queueUnavailable.Delete(queueStall(q.ID))
		s.note("warn", "queue.blocked", diagEvent{Session: q.Session, Message: "Native가 받을 수 없는 프롬프트라 대기열에서 멈췄습니다."})
	case errors.Is(err, errDispatchInFlight) || errors.Is(err, errNoSteering):
		// A prompt sent directly took the session between the look above
		// and the dispatch. Nothing was stored or sent for this row, and
		// that is no failure of its own: it waits for that turn like any
		// other row behind a run.
		_, _ = db.Exec("UPDATE prompt_queue SET state='waiting',revision=revision+1 WHERE id=? AND state='sending'", q.ID)
		time.AfterFunc(queueRetryDelay, s.notifyQueue)
	case err != nil:
		s.releaseQueueClaim(ctx, db, q)
	default:
		s.queueUnavailable.Delete(queueStall(q.ID))
		time.AfterFunc(500*time.Millisecond, s.notifyQueue)
		if untitled && rec.Status == "accepted" {
			s.nameSessionFromFirstPrompt(ctx, scoped, row, q.Text)
		}
	}
}

// releaseQueueClaim handles a send that returned an error. The receipt row
// commits before the Native write, so a claimed row without one was never
// sent: it goes back to waiting and is tried again, or stops once the
// failure has lasted. With a receipt, or when that cannot be read, the row
// stays claimed and the next pass recovers it from the receipt.
func (s *State) releaseQueueClaim(ctx context.Context, db *sql.DB, q queueItem) {
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var stored int
	err := db.QueryRowContext(readCtx, "SELECT 1 FROM prompt_receipts WHERE request_id=?", q.ID).Scan(&stored)
	if !errors.Is(err, sql.ErrNoRows) {
		time.AfterFunc(queueRetryDelay, s.notifyQueue)
		return
	}
	q.State, q.Revision = "sending", q.Revision+1 // as the claim left it
	s.stallQueueItem(readCtx, db, q)
}

// queueStalledFor notes that a row made no progress on this pass and returns
// how long that has lasted. Passes follow each other within the retry delay
// or the slow sweep; a longer gap means the row did progress in between
// (its session ran, the Provider was away), and the count starts over.
func (s *State) queueStalledFor(id string) time.Duration {
	type streak struct{ first, last time.Time }
	now := time.Now()
	current, _ := s.queueUnavailable.Load(queueStall(id))
	run, _ := current.(streak)
	if run.first.IsZero() || now.Sub(run.last) > queueStallGrace+10*queueRetryDelay+time.Minute {
		run.first = now
	}
	run.last = now
	s.queueUnavailable.Store(queueStall(id), run)
	return now.Sub(run.first)
}

// stallQueueItem handles a row that could not be sent for a reason that
// proves it never reached Native. It stays (or becomes) waiting and is
// retried until the failure has lasted queueStallGrace; then it stops as
// blocked, where the user sees it and can edit or remove it.
func (s *State) stallQueueItem(ctx context.Context, db *sql.DB, q queueItem) {
	next := "waiting"
	if s.queueStalledFor(q.ID) >= queueStallGrace {
		next = "blocked"
	}
	if next != q.State {
		_, _ = db.ExecContext(ctx, "UPDATE prompt_queue SET state=?,revision=revision+1 WHERE id=? AND state=? AND revision=?", next, q.ID, q.State, q.Revision)
		if next == "blocked" {
			s.note("warn", "queue.blocked", diagEvent{Session: q.Session, Message: fmt.Sprintf("%s 동안 보내지 못해 대기열의 프롬프트를 멈췄습니다.", queueStallGrace)})
		}
	}
	if next == "blocked" {
		s.queueUnavailable.Delete(queueStall(q.ID))
		s.notifyQueue()
		return
	}
	time.AfterFunc(queueRetryDelay, s.notifyQueue)
}

// recoverQueueItem settles a claimed row from its receipt. It never sends.
func (s *State) recoverQueueItem(ctx context.Context, db *sql.DB, p *Provider, row Session, q queueItem) {
	callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// The receipt is read by its ID alone. Requiring today's binding to
	// match would strand a row whose workspace was replaced or removed
	// after the send; the stored text and the session's own history decide.
	rec := promptReceipt{ID: q.ID}
	err := db.QueryRowContext(callCtx, `SELECT binding,body_hash,message_id,status FROM prompt_receipts WHERE request_id=?`, q.ID).
		Scan(&rec.binding, &rec.bodyHash, &rec.Message, &rec.Status)
	switch {
	case errors.Is(err, sql.ErrNoRows) && q.State == "sending":
		// Claimed, and nothing was ever written for it: sendable again.
		_, _ = db.ExecContext(ctx, "UPDATE prompt_queue SET state='waiting',revision=revision+1 WHERE id=? AND state='sending' AND revision=?", q.ID, q.Revision)
		s.notifyQueue()
		return
	case errors.Is(err, sql.ErrNoRows):
		// A checked row had a receipt. Without it nothing can be confirmed.
		s.blockQueueItem(ctx, db, q)
		return
	case err != nil:
		time.AfterFunc(queueRetryDelay, s.notifyQueue)
		return
	}
	if rec.bodyHash != handoffDigest(q.Text) {
		// The ID was fenced or belongs to another message: this row was
		// never sent and cannot be under this ID.
		s.blockQueueItem(ctx, db, q)
		return
	}
	// A failed observation leaves the receipt uncertain for the next pass.
	_ = rec.observe(callCtx, db, p, row.Native)
	switch rec.Status {
	case "accepted":
		_, _ = db.ExecContext(ctx, "DELETE FROM prompt_queue WHERE id=?", q.ID)
		s.queueUnavailable.Delete(queueStall(q.ID))
		s.notifyQueue()
	case "rejected":
		s.blockQueueItem(ctx, db, q)
	default:
		// Uncertain: it may have arrived. Keep observing, quickly at first
		// and then on the slow sweep, and leave the row removable.
		if q.State == "sending" {
			_, _ = db.ExecContext(ctx, "UPDATE prompt_queue SET state='checking',revision=revision+1 WHERE id=? AND state='sending'", q.ID)
		}
		if s.queueStalledFor(q.ID) < queueStallGrace {
			time.AfterFunc(queueRetryDelay, s.notifyQueue)
		}
	}
}

func (s *State) blockQueueItem(ctx context.Context, db *sql.DB, q queueItem) {
	_, _ = db.ExecContext(ctx, "UPDATE prompt_queue SET state='blocked',revision=revision+1 WHERE id=? AND state=?", q.ID, q.State)
	s.queueUnavailable.Delete(queueStall(q.ID))
	s.note("warn", "queue.blocked", diagEvent{Session: q.Session, Message: "대기열의 프롬프트를 보낼 수 없어 멈췄습니다."})
}

// holdOrBlockQueueItem handles a waiting item whose session's model or agent
// the current catalog does not offer. Waiting forever would hide the problem,
// but a catalog can be briefly incomplete (still loading, or a Provider that
// restarted). So the item is blocked only on a definite answer: a fresh,
// complete catalog read that still lacks the choice, after the grace period.
// Otherwise it keeps waiting and is checked again.
func (s *State) holdOrBlockQueueItem(ctx context.Context, db *sql.DB, p *Provider, row Session, q queueItem) {
	recheck := func() { time.AfterFunc(queueBlockGrace/3+time.Second, s.notifyQueue) }
	now := time.Now()
	first, _ := s.queueUnavailable.LoadOrStore(q.ID, now)
	if now.Sub(first.(time.Time)) < queueBlockGrace {
		recheck()
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// refreshCatalog stores what it reads; a full minute until the next
	// refresh means the read succeeded and found models and agents.
	if s.refreshCatalog(callCtx, p) != time.Minute {
		recheck()
		return
	}
	if catalogAllows(p.choices(), row) {
		s.queueUnavailable.Delete(q.ID)
		s.notifyQueue()
		return
	}
	s.queueUnavailable.Delete(q.ID)
	_, _ = db.ExecContext(ctx, "UPDATE prompt_queue SET state='blocked',revision=revision+1 WHERE id=? AND state='waiting' AND revision=?", q.ID, q.Revision)
	s.note("warn", "queue.blocked", diagEvent{Provider: p.ID, Session: q.Session, Message: "세션의 모델 또는 Agent를 Provider가 더 이상 제공하지 않아 대기열의 프롬프트를 멈췄습니다."})
	s.notifyQueue()
}

// queueBlockReason says why a blocked item cannot be sent, when known:
// "choices" when the session's model or agent mode is no longer offered,
// "workspace" when the workspace directory can no longer be bound. (The
// queue route adds "scope" when the session's Project boundary rules could
// not be verified.)
func queueBlockReason(p *Provider, row Session, q queueItem) string {
	if q.State != "blocked" {
		return ""
	}
	if catalogLoaded(p.choices()) && !catalogAllows(p.choices(), row) {
		return "choices"
	}
	if _, err := promptBinding(p, row.Native); err != nil {
		return "workspace"
	}
	return ""
}

// queueBlockers names the sessions whose queued prompts hold back a Daemon
// update (project and workspace empty) or the unregister of one workspace,
// each as "title (대기 프롬프트 N개)".
//
// Rows whose owner is provably gone are deleted instead of reported: no
// session route reaches them, so they would block forever.
func (s *State) queueBlockers(ctx context.Context, project, workspace string) ([]string, error) {
	db := s.registry.db
	query := "SELECT session,project,workspace,count(*) FROM prompt_queue"
	var args []any
	if project != "" || workspace != "" {
		query += " WHERE project=? AND workspace=?"
		args = []any{project, workspace}
	}
	rows, err := db.QueryContext(ctx, query+" GROUP BY session,project,workspace ORDER BY min(position)", args...)
	if err != nil {
		return nil, err
	}
	type owner struct {
		session, project, workspace string
		count                       int
	}
	var owners []owner
	for rows.Next() {
		var o owner
		if err = rows.Scan(&o.session, &o.project, &o.workspace, &o.count); err != nil {
			break
		}
		owners = append(owners, o)
	}
	rows.Close()
	if err == nil {
		err = rows.Err()
	}
	if err != nil {
		return nil, err
	}
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var blockers []string
	for _, o := range owners {
		s.mu.Lock()
		public, active := s.activeKey(o.session)
		s.mu.Unlock()
		if !active {
			continue
		}
		if s.queueOwnerGone(probeCtx, public, o.project, o.workspace) {
			if _, err := db.ExecContext(ctx, "DELETE FROM prompt_queue WHERE session=? AND project=? AND workspace=?", o.session, o.project, o.workspace); err != nil {
				return nil, err
			}
			continue
		}
		s.mu.Lock()
		name := s.sessions[public].Title
		s.mu.Unlock()
		if name == "" {
			name = public
		}
		blockers = append(blockers, fmt.Sprintf("%s (대기 프롬프트 %d개)", name, o.count))
	}
	return blockers, nil
}

// queueOwnerGone reports proof that a queue row's session will not come
// back: its workspace is no longer registered, its Provider is no longer
// configured, or Native itself answers that the session does not exist.
// A session that is only missing from State is no proof: a Provider whose
// session list has not loaded, or that is stopped, has no rows either.
func (s *State) queueOwnerGone(ctx context.Context, session, project, workspace string) bool {
	providerID, native, _ := strings.Cut(session, "~")
	s.mu.Lock()
	_, loaded := s.sessions[session]
	ws, registered := s.projects[project].workspace(workspace)
	p := s.providers[providerID]
	control := s.controls[providerID]
	reachable := p != nil && s.health[providerID].API && (control == nil || control.lifecycle == "running")
	s.mu.Unlock()
	if !registered {
		// State mirrors the registry. Before a user's queued text is
		// deleted, the registry itself must say the workspace is gone.
		var listed int
		err := s.registry.db.QueryRowContext(ctx, "SELECT 1 FROM workspaces WHERE id=? AND project=?", workspace, project).Scan(&listed)
		return errors.Is(err, sql.ErrNoRows)
	}
	if p == nil {
		return true
	}
	if loaded || !reachable || native == "" {
		return false
	}
	scoped := p.inWorkspace(project, ws)
	_, err := scoped.call(ctx, http.MethodGet, scoped.sessionPath(native), nil)
	return nativeStatus(err) == http.StatusNotFound
}
