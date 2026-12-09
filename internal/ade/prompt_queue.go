package ade

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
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
	// "choices" means the session's model or agent mode is no longer offered.
	Reason string `json:"reason,omitempty"`
}

// queueBlockGrace is how long a session's model or agent must stay missing
// from a freshly read catalog before its queued item is blocked. A catalog
// right after a Provider restart can be briefly incomplete.
var queueBlockGrace = 15 * time.Second

const queueColumns = "id,session,project,workspace,epoch,generation,text,state,revision"

func scanQueue(rows interface{ Scan(...any) error }) (queueItem, error) {
	var q queueItem
	err := rows.Scan(&q.ID, &q.Session, &q.Project, &q.Workspace, &q.Epoch, &q.Generation, &q.Text, &q.State, &q.Revision)
	return q, err
}
func initQueue(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS prompt_queue(id TEXT PRIMARY KEY, session TEXT NOT NULL, project TEXT NOT NULL, workspace TEXT NOT NULL, epoch TEXT NOT NULL, generation TEXT NOT NULL, text TEXT NOT NULL, state TEXT NOT NULL, revision INTEGER NOT NULL, position INTEGER NOT NULL);
	CREATE INDEX IF NOT EXISTS ix_prompt_queue_session ON prompt_queue(session,position);`)
	return err
}

func (s *State) queueRoutes(mux *http.ServeMux, lookup func(http.ResponseWriter, *http.Request) (Session, *Provider)) {
	db := s.registry.db
	path := "/api/sessions/{key}/queue"
	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		rows, err := db.QueryContext(r.Context(), "SELECT "+queueColumns+" FROM prompt_queue WHERE session=? AND project=? AND workspace=? ORDER BY position,id", row.Key, row.Project, row.Workspace)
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
			q.Reason = queueBlockReason(p, row, q)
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
			http.Error(w, "작업 경로 또는 Provider가 바뀌었습니다.", 409)
			return
		}
		if (in.Action == "add" || in.Action == "edit") && (strings.TrimSpace(in.Text) == "" || len(in.Text) > 48000) {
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
		if readErr == nil && (q.Session != row.Key || q.Project != row.Project || q.Workspace != row.Workspace) {
			http.NotFound(w, r)
			return
		}
		if in.Action == "add" {
			if readErr == nil {
				if q.Text != in.Text {
					http.Error(w, "사용 중인 대기 ID", 409)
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
					http.Error(w, "전송 ID 충돌", 409)
					return
				}
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if !errors.Is(receiptErr, sql.ErrNoRows) {
				http.Error(w, "접수 확인 실패", 500)
				return
			}
			var count, total int
			err = tx.QueryRow("SELECT count(*),(SELECT count(*) FROM prompt_queue) FROM prompt_queue WHERE session=?", row.Key).Scan(&count, &total)
			if err != nil || count >= 32 || total >= 512 {
				http.Error(w, "대기열 한도에 도달했습니다.", 409)
				return
			}
			_, err = tx.Exec("INSERT INTO prompt_queue("+queueColumns+",position) VALUES(?,?,?,?,?,?,?,'waiting',1,(SELECT coalesce(max(position),0)+1 FROM prompt_queue WHERE session=?))", in.ID, row.Key, row.Project, row.Workspace, p.epoch, s.generation, in.Text, row.Key)
		} else {
			if readErr != nil {
				http.NotFound(w, r)
				return
			}
			if q.Revision != in.Revision || q.State == "sending" || q.State != "waiting" && in.Action != "remove" {
				http.Error(w, "대기 항목이 변경되었습니다.", 409)
				return
			}
			switch in.Action {
			case "edit":
				_, err = tx.Exec("UPDATE prompt_queue SET text=?,revision=revision+1 WHERE id=?", in.Text, q.ID)
			case "remove":
				_, err = tx.Exec("DELETE FROM prompt_queue WHERE id=?", q.ID)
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
					err = tx.QueryRow("SELECT id,position FROM prompt_queue WHERE session=? AND state='waiting' AND position "+op+" ? ORDER BY position "+order+" LIMIT 1", row.Key, pos).Scan(&other, &otherPos)
				}
				if errors.Is(err, sql.ErrNoRows) {
					http.Error(w, "이동할 위치가 없습니다.", 409)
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
	s.notifyQueue()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wakeQueue:
		case <-fallback.C:
		}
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
		for _, q := range batch {
			s.drainQueueItem(ctx, db, q)
		}
	}
}

func (s *State) drainQueueItem(ctx context.Context, db *sql.DB, q queueItem) {
	s.mu.Lock()
	row, ok := s.sessions[q.Session]
	p := s.providers[row.Provider]
	project, hasProject := s.projects[row.Project]
	healthy := p != nil && s.health[row.Provider].API && s.health[row.Provider].Stream
	idle := !executing(row.Status) && !s.submitting[row.Key] && row.Attention.Known && row.Attention.Permissions+row.Attention.Questions == 0
	s.mu.Unlock()
	if !ok || !healthy || !hasProject || row.Project != q.Project || row.Workspace != q.Workspace {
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
	scoped := p.inWorkspace(row.Project, ws)

	if q.State == "waiting" {
		if !idle || q.Generation != s.generation || q.Epoch != p.epoch {
			return
		}
		if !sessionChoicesAvailable(p, row) {
			s.holdOrBlockQueueItem(ctx, db, p, row, q)
			return
		}
		s.queueUnavailable.Delete(q.ID)
		res, e := db.ExecContext(ctx, "UPDATE prompt_queue SET state='sending', revision=revision+1 WHERE id=? AND state='waiting' AND revision=?", q.ID, q.Revision)
		if e != nil {
			return
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			return
		}
		callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		_, err := s.submitNativePrompt(callCtx, scoped, row, q.ID, q.Text, nativePromptOptions{})
		if errors.Is(err, errPromptConflict) || errors.Is(err, errSteerIdle) || errors.Is(err, errNativeInput) {
			_, _ = db.Exec("UPDATE prompt_queue SET state='blocked',revision=revision+1 WHERE id=?", q.ID)
		} else {
			time.AfterFunc(500*time.Millisecond, s.notifyQueue)
		}
		return
	}
	if q.State != "sending" && q.State != "checking" {
		return
	}
	binding, err := promptBinding(scoped, row.Native)
	if err != nil {
		time.AfterFunc(2*time.Second, s.notifyQueue)
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	rec, err := findPromptReceipt(callCtx, db, q.ID, binding)
	if errors.Is(err, sql.ErrNoRows) {
		rec = promptReceipt{ID: q.ID, Status: "unseen"}
		err = nil
	} else if err == nil {
		err = rec.observe(callCtx, db, scoped, row.Native)
	}
	if err != nil || rec.ID != q.ID {
		time.AfterFunc(2*time.Second, s.notifyQueue)
		return
	}
	if rec.Status == "accepted" {
		_, _ = db.ExecContext(ctx, "DELETE FROM prompt_queue WHERE id=?", q.ID)
		s.notifyQueue()
	} else if rec.Status == "uncertain" && q.State == "sending" {
		_, _ = db.ExecContext(ctx, "UPDATE prompt_queue SET state='checking',revision=revision+1 WHERE id=? AND state='sending'", q.ID)
		time.AfterFunc(1*time.Second, s.notifyQueue)
	} else if rec.Status == "uncertain" {
		time.AfterFunc(2*time.Second, s.notifyQueue)
	} else if rec.Status == "rejected" || rec.Status == "unseen" {
		_, _ = db.ExecContext(ctx, "UPDATE prompt_queue SET state='blocked',revision=revision+1 WHERE id=?", q.ID)
	}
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
	s.notifyQueue()
}

// queueBlockReason says why a blocked item cannot be sent, when known.
func queueBlockReason(p *Provider, row Session, q queueItem) string {
	if q.State == "blocked" && catalogLoaded(p.choices()) && !catalogAllows(p.choices(), row) {
		return "choices"
	}
	return ""
}
