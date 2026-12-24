package ade

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"maps"
	"net/http"
	"time"
)

// A run can fail because the account has used up its limit. When the CLI says
// until when, the user can have the session go on after that: once, or, with
// the session's switch on, each time. Either way it is a schedule like any other
// (schedules.go), which the user sees, moves and deletes there.

const (
	resumeTitle = "한도가 풀리면 이어가기"
	resumeText  = "사용 한도가 풀렸습니다. 한도 때문에 멈춘 작업을 이어서 하세요. 이미 끝난 일은 다시 하지 마세요."
	// A limit is over some time after the CLI says, not before.
	resumeAfter = time.Minute
	// And one that is not over then has no hurry: a switch that is on waits at
	// least this long between two messages.
	resumeEvery = 10 * time.Minute
)

// sessionResume is how a session stands with the limit.
type sessionResume struct {
	Auto     bool   `json:"auto"`
	Limit    int64  `json:"limit,omitempty"`    // when the limit is over that its last run failed at
	Schedule string `json:"schedule,omitempty"` // the message that waits for that
	At       int64  `json:"at,omitempty"`       // when it is sent
}

func (c *scheduler) resumeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/sessions/{key}/resume", c.showResume)
	mux.HandleFunc("PUT /api/sessions/{key}/resume", c.switchResume)
	mux.HandleFunc("POST /api/sessions/{key}/resume", c.resumeOnce)
}

// limited is a session whose last run failed at the account's limit, and when
// that is over. 0: it did not, or the CLI did not say.
func (s *State) limited(stored string) (row Session, until int64, known bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key, active := s.activeKey(stored)
	row, listed := s.sessions[key]
	r := s.progress[key]
	if !active || !listed || row.storedKey() != stored || r == nil {
		return row, 0, false
	}
	if s.submitting[key] || s.queued[stored] > 0 {
		return row, 0, true
	}
	return row, s.summary(row, r, time.Now().UnixMilli()).Limit, true
}

func (c *scheduler) resumeOf(ctx context.Context, row Session) (sessionResume, error) {
	var out sessionResume
	var id sql.NullString
	var at sql.NullInt64
	err := c.db.QueryRowContext(ctx, `SELECT r.auto, sc.id, `+scheduleDue+` FROM session_resume r
		LEFT JOIN prompt_schedules sc ON sc.id=r.schedule AND sc.enabled=1 WHERE r.session=?`, row.storedKey()).Scan(&out.Auto, &id, &at)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	out.Schedule, out.At = id.String, at.Int64
	_, out.Limit, _ = c.s.limited(row.storedKey())
	return out, nil
}

func (c *scheduler) answerResume(w http.ResponseWriter, r *http.Request, row Session) {
	out, err := c.resumeOf(r.Context(), row)
	if err != nil {
		http.Error(w, "이어가기 설정을 읽지 못했습니다.", http.StatusInternalServerError)
		return
	}
	writeJSON(w, out)
}

func (c *scheduler) resumeSession(w http.ResponseWriter, r *http.Request) (Session, bool) {
	c.s.mu.Lock()
	row, ok := c.s.sessions[r.PathValue("key")]
	c.s.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return row, false
	}
	return row, acceptSessionStore(w, r, row.StorageScope)
}

func (c *scheduler) showResume(w http.ResponseWriter, r *http.Request) {
	if row, ok := c.resumeSession(w, r); ok {
		c.answerResume(w, r, row)
	}
}

func (c *scheduler) switchResume(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Auto *bool `json:"auto"`
	}
	if !input(w, r, &in) {
		return
	}
	row, ok := c.resumeSession(w, r)
	if !ok {
		return
	}
	if in.Auto == nil {
		http.Error(w, "요청 형식을 확인하세요.", http.StatusBadRequest)
		return
	}
	if *in.Auto && (row.ReadOnlyReview || row.ParentNative != "") {
		http.Error(w, "리뷰 세션과 하위 에이전트 세션에서는 켤 수 없습니다.", http.StatusConflict)
		return
	}
	c.mu.Lock()
	// Switched on again, it also takes up a limit whose message was deleted.
	_, err := c.db.ExecContext(r.Context(), `INSERT INTO session_resume(session,auto,until,schedule) VALUES(?,?,0,'')
		ON CONFLICT(session) DO UPDATE SET auto=excluded.auto,until=0`, row.storedKey(), *in.Auto)
	c.mu.Unlock()
	if err == nil && *in.Auto {
		err = c.resumeLimited(r.Context(), row.storedKey(), nil)
	}
	if err != nil {
		http.Error(w, "이어가기 설정을 저장하지 못했습니다.", http.StatusInternalServerError)
		return
	}
	c.poke()
	c.answerResume(w, r, row)
}

func (c *scheduler) resumeOnce(w http.ResponseWriter, r *http.Request) {
	row, ok := c.resumeSession(w, r)
	if !ok {
		return
	}
	_, until, _ := c.s.limited(row.storedKey())
	if until == 0 {
		http.Error(w, "이 세션은 사용 한도로 멈춰 있지 않거나 언제 풀리는지 알 수 없습니다.", http.StatusConflict)
		return
	}
	if refusal := c.planResume(r.Context(), row, until, false); refusal != nil {
		http.Error(w, refusal.message, refusal.status)
		return
	}
	c.poke()
	c.answerResume(w, r, row)
}

// resumeLimited plans the message for the sessions whose switch is on and whose
// last run failed at a limit nothing was planned for yet; session "" stands for
// all of them. A plan the user deleted is not made again. The Daemon's own look
// passes the release admission, as a request has: it is only asked when there
// is something to write.
func (c *scheduler) resumeLimited(ctx context.Context, session string, admission *releaseAdmission) error {
	rows, err := c.db.QueryContext(ctx, "SELECT session,until FROM session_resume WHERE auto=1 AND (?='' OR session=?)", session, session)
	if err != nil {
		return err
	}
	planned := map[string]int64{}
	for rows.Next() {
		var key string
		var until int64
		if err = rows.Scan(&key, &until); err != nil {
			break
		}
		planned[key] = until
	}
	if err = errors.Join(err, rows.Close(), rows.Err()); err != nil {
		return err
	}
	for key, before := range planned {
		row, until, _ := c.s.limited(key)
		if until == 0 || until == before {
			continue
		}
		if admission != nil {
			release, err := admission.enter(ctx)
			if err != nil {
				return err
			}
			defer release()
			admission = nil
		}
		// What stands against it (an archived session, too many schedules) can
		// pass: the next look tries again.
		_ = c.planResume(ctx, row, until, true)
	}
	return nil
}

// planResume makes the schedule for a limit that is over at until. It takes the
// place of the one before.
func (c *scheduler) planResume(ctx context.Context, row Session, until int64, auto bool) *requestError {
	failed := refuse(http.StatusInternalServerError, "예약을 저장하지 못했습니다.")
	c.mu.Lock()
	defer c.mu.Unlock()
	now, stored := c.now(), row.storedKey()
	var id string
	var before, last int64
	// Only a message that was sent keeps the next one at a distance.
	err := c.db.QueryRowContext(ctx, `SELECT r.schedule,r.until,coalesce(sc.at,0) FROM session_resume r
		LEFT JOIN prompt_schedules sc ON sc.id=r.schedule AND sc.enabled=0 AND sc.last_at>0 WHERE r.session=?`, stored).Scan(&id, &before, &last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return failed
	}
	if auto && before == until {
		return nil // meanwhile
	}
	at := max(until, now.UnixMilli()) + resumeAfter.Milliseconds()
	if auto {
		at = max(at, last+resumeEvery.Milliseconds())
	}
	sc := schedule{ID: "sch_" + token()[:16], Enabled: true, Created: now.UnixMilli(), Updated: now.UnixMilli(), Project: row.Project, Workspace: row.Workspace,
		Session: row.Key, Title: resumeTitle, Text: resumeText, Repeat: repeatOnce, At: at}
	unlock, refusal := c.check(ctx, &sc, true, true, now)
	if refusal != nil {
		return refusal
	}
	defer unlock()
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return failed
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM prompt_schedules WHERE id=?", id); err != nil {
		return failed
	}
	if refusal := addSchedule(ctx, tx, sc); refusal != nil {
		return refusal
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO session_resume(session,auto,until,schedule) VALUES(?,0,?,?)
		ON CONFLICT(session) DO UPDATE SET until=excluded.until,schedule=excluded.schedule`, stored, until, sc.ID); err != nil {
		return failed
	}
	if err = tx.Commit(); err != nil {
		return failed
	}
	c.scheduleChanged(id, true)
	c.scheduleChanged(sc.ID, true)
	return nil
}

// wentOn is why the message after a limit is not sent: the session is past it.
func (c *scheduler) wentOn(ctx context.Context, sc schedule, due int64) *scheduleOutcome {
	if due == 0 || sc.Session == "" || sc.Repeat != repeatOnce {
		return nil
	}
	var session string
	if c.db.QueryRowContext(ctx, "SELECT session FROM session_resume WHERE schedule=?", sc.ID).Scan(&session) != nil {
		return nil
	}
	if _, until, known := c.s.limited(session); known && until == 0 {
		return passedRun("그사이 세션이 작업을 이어 가서 보내지 않았습니다.")
	}
	return nil
}

// followLimits is a step's look at the sessions that a limit has stopped: it
// plans what is to be planned and shows which of them go on, and when.
func (c *scheduler) followLimits(ctx context.Context) {
	if err := c.resumeLimited(ctx, "", c.admission); err != nil && !errors.Is(err, errUpdateHeld) && ctx.Err() == nil {
		log.Printf("could not look at the sessions stopped by a usage limit: %v", err)
	}
	rows, err := c.db.QueryContext(ctx, "SELECT r.session,"+scheduleDue+" FROM session_resume r JOIN prompt_schedules sc ON sc.id=r.schedule AND sc.enabled=1")
	if err != nil {
		return
	}
	defer rows.Close()
	now := map[string]int64{}
	for rows.Next() {
		var session string
		var at int64
		if rows.Scan(&session, &at) != nil {
			return
		}
		now[session] = at
	}
	if rows.Err() == nil {
		c.s.setResumes(now)
	}
}

// setResumes shows which sessions go on after their limit.
func (s *State) setResumes(now map[string]int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	before := s.resumes
	if maps.Equal(before, now) {
		return
	}
	s.resumes = now
	for key, row := range s.sessions {
		if stored := row.storedKey(); before[stored] != now[stored] && s.progress[key] != nil {
			s.showProgress(key)
		}
	}
}

// limitHit has the scheduler look when a run has failed at a limit. Called with
// State.mu held.
func (s *State) limitHit(typ string, r *sessionProgress) {
	if typ == "session.execution.failed" && s.schedules != nil && r.tracker.Limit() > 0 {
		s.schedules.poke()
	}
}
