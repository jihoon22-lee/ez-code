package ade

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Scheduled prompts (예약 실행). The Daemon owns them: they live in
// prompt_schedules in projects.sqlite, and when one is due the Daemon puts
// its text into the target session's prompt queue. From there it goes the
// way of any queued prompt: the queue waits until the session is idle and
// nothing waits for an answer, stores the receipt, records the turn
// checkpoint and sends it. A schedule targets one existing session, or opens
// a new session in its workspace every time it runs.
//
// A run's queue row has an ID made from the schedule and the due time, and
// the row and the schedule's next due time are written in one transaction,
// so a due time is queued once even when the Daemon stops in between. A due
// time that passed more than scheduleMissAfter before the Daemon started is
// not run ("missed"). A run that an update holds back waits for it
// ("deferred"); one that waits for its Provider or its session gives up
// after scheduleGiveUp.

const (
	scheduleLimit      = 64
	scheduleTextBytes  = 48000
	scheduleTitleRunes = 240
	// A due time this long before the Daemon started passed while it was
	// down: it is not run.
	scheduleMissAfter = 2 * time.Minute
	// How long a due run may wait for its Provider, its catalog or its
	// session list. An update holding the Daemon is waited for instead.
	scheduleGiveUp = 10 * time.Minute
	// The loop looks again at least this often, so a changed wall clock is
	// noticed, and this soon while a run waits.
	scheduleTimerCap = time.Minute
	scheduleRetry    = 5 * time.Second
	// Bounds the Native calls of one run, which holds the release gate.
	scheduleCallLimit = 45 * time.Second
)

// scheduleUpdateWait is why a due run waits while an update holds the Daemon.
const scheduleUpdateWait = "Daemon 업데이트가 끝나면 실행합니다."

const (
	repeatOnce     = "once"
	repeatDaily    = "daily"
	repeatWeekdays = "weekdays"
	repeatWeekly   = "weekly"
)

// schedule is a row of prompt_schedules as the API shows it. Minute is the
// time of day in minutes after local midnight in the Daemon's time zone;
// Days is a weekday bitmask, Sunday 1<<0 to Saturday 1<<6, for weekly; At is
// the moment of a once schedule (unix ms). Next is the coming due time, 0
// while the schedule is off.
type schedule struct {
	ID          string `json:"id"`
	Project     string `json:"project"`
	Workspace   string `json:"workspace"`
	Session     string `json:"session"`
	Provider    string `json:"provider"`
	Agent       string `json:"agent"`
	Model       string `json:"model"`
	Title       string `json:"title"`
	Text        string `json:"text"`
	Repeat      string `json:"repeat"`
	Days        int    `json:"days"`
	Minute      int    `json:"minute"`
	At          int64  `json:"at"`
	Enabled     bool   `json:"enabled"`
	Next        int64  `json:"next"`
	Created     int64  `json:"created"`
	Updated     int64  `json:"updated"`
	LastAt      int64  `json:"lastAt"`
	LastStatus  string `json:"lastStatus"`
	LastDetail  string `json:"lastDetail"`
	LastSession string `json:"lastSession"`
}

const scheduleColumns = "id,project,workspace,session,provider,agent,model,title,text,repeat,days,minute,at,enabled,next,created,updated,last_at,last_status,last_detail,last_session"

func scanSchedule(row interface{ Scan(...any) error }) (schedule, error) {
	var sc schedule
	var enabled int
	err := row.Scan(&sc.ID, &sc.Project, &sc.Workspace, &sc.Session, &sc.Provider, &sc.Agent, &sc.Model, &sc.Title, &sc.Text,
		&sc.Repeat, &sc.Days, &sc.Minute, &sc.At, &enabled, &sc.Next, &sc.Created, &sc.Updated, &sc.LastAt, &sc.LastStatus, &sc.LastDetail, &sc.LastSession)
	sc.Enabled = enabled != 0
	return sc, err
}

// initSchedules adds the table; v0.7.1 neither knows nor reads it.
func initSchedules(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS prompt_schedules(id TEXT PRIMARY KEY, project TEXT NOT NULL, workspace TEXT NOT NULL,
		session TEXT NOT NULL DEFAULT '', provider TEXT NOT NULL DEFAULT '', agent TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '', text TEXT NOT NULL, repeat TEXT NOT NULL, days INTEGER NOT NULL DEFAULT 0,
		minute INTEGER NOT NULL DEFAULT 0, at INTEGER NOT NULL DEFAULT 0, enabled INTEGER NOT NULL DEFAULT 1, next INTEGER NOT NULL DEFAULT 0,
		created INTEGER NOT NULL, updated INTEGER NOT NULL, last_at INTEGER NOT NULL DEFAULT 0, last_status TEXT NOT NULL DEFAULT '',
		last_detail TEXT NOT NULL DEFAULT '', last_session TEXT NOT NULL DEFAULT '')`)
	return err
}

// scheduleCount counts the schedules of a project, or of one of its
// workspaces; unregistering either waits until they are deleted.
func scheduleCount(ctx context.Context, db *sql.DB, project, workspace string) (int, error) {
	var n int
	err := db.QueryRowContext(ctx, "SELECT count(*) FROM prompt_schedules WHERE project=? AND (?='' OR workspace=?)", project, workspace, workspace).Scan(&n)
	return n, err
}

type scheduler struct {
	s  *State
	db *sql.DB
	// admission is the Daemon's release admission; nil when nothing can
	// hold the Daemon (tests).
	admission *releaseAdmission
	now       func() time.Time
	loc       *time.Location
	// zone names loc for the browser ("" when the host does not say).
	zone    string
	started time.Time
	wake    chan struct{}
	// opened remembers the session a scheduled run opened until its queue row
	// is written: a run that is tried again uses it instead of opening one
	// more. Only the loop touches it.
	opened map[string]string
	// mu makes one change to prompt_schedules at a time: the API's, and the
	// loop's records. It is never held across a Native call. Order: the
	// release gate, then mu, then a project lock, then State.mu.
	mu sync.Mutex
}

func newScheduler(s *State, db *sql.DB, admission *releaseAdmission) *scheduler {
	now := time.Now()
	return &scheduler{s: s, db: db, admission: admission, now: time.Now, loc: time.Local, zone: zoneName(time.Local, now), started: now, wake: make(chan struct{}, 1)}
}

func (c *scheduler) poke() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// run looks at the schedules when the earliest one is due, at least once a
// minute, and whenever one changes.
func (c *scheduler) run(ctx context.Context) {
	for {
		timer := time.NewTimer(c.step(ctx))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-c.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// step handles every enabled schedule that is due now and returns how long
// the loop may wait before the next step.
func (c *scheduler) step(ctx context.Context) time.Duration {
	now := c.now()
	rows, err := c.read(ctx, "WHERE enabled=1 AND next>0 ORDER BY next,id")
	if err != nil {
		return scheduleRetry
	}
	wait := scheduleTimerCap
	for _, sc := range rows {
		if ctx.Err() != nil {
			return wait
		}
		due := time.UnixMilli(sc.Next)
		if due.After(now) {
			wait = min(wait, due.Sub(now))
			continue
		}
		if !c.fire(ctx, sc, now) {
			wait = min(wait, scheduleRetry)
		}
	}
	return wait
}

// scheduleOutcome is what became of one run.
type scheduleOutcome struct {
	// queued, deferred (still due), missed, failed, or skipped: the schedule
	// changed meanwhile and nothing was recorded.
	status  string
	detail  string
	session string // the session the prompt was queued for
	disable bool   // the schedule cannot run as it is: turn it off
	code    int    // the status "지금 실행" answers with when not queued
}

func deferredRun(detail string) *scheduleOutcome {
	return &scheduleOutcome{status: "deferred", detail: detail, code: http.StatusConflict}
}

func failedRun(detail string) *scheduleOutcome {
	return &scheduleOutcome{status: "failed", detail: detail, code: http.StatusConflict}
}

func disabledRun(detail string) *scheduleOutcome {
	return &scheduleOutcome{status: "failed", detail: detail, disable: true, code: http.StatusConflict}
}

// fire handles one due schedule. It reports false when the run stays due
// and is tried again on a later step.
func (c *scheduler) fire(ctx context.Context, sc schedule, now time.Time) bool {
	due := time.UnixMilli(sc.Next)
	// Nothing is decided while an update holds the Daemon (a release starts
	// its candidate held); a miss is still judged against this start after.
	if c.admission != nil && c.admission.held() {
		c.hold(ctx, sc, scheduleUpdateWait)
		return false
	}
	if due.Before(c.started.Add(-scheduleMissAfter)) {
		c.settle(ctx, sc, sc.Next, scheduleOutcome{status: "missed", detail: "Daemon이 꺼져 있던 동안 실행 시각이 지났습니다."})
		return true
	}
	out := c.queue(ctx, sc, scheduleRunID(sc.ID, sc.Next), sc.Next)
	if out.status != "deferred" {
		return true
	}
	if now.Sub(due) > scheduleGiveUp && out.detail != scheduleUpdateWait {
		c.settle(ctx, sc, sc.Next, scheduleOutcome{status: "missed", detail: fmt.Sprintf("%d분 동안 실행하지 못했습니다. %s", int(scheduleGiveUp/time.Minute), out.detail)})
		return true
	}
	c.hold(ctx, sc, out.detail)
	return false
}

// scheduleRunID is the queue row and receipt ID of the run of schedule id
// due at due: the same on every attempt, so that a due time is queued once.
// Queue IDs are 32 lowercase hex digits like the browser's request IDs; every
// queue action (and v0.7.1) checks that.
func scheduleRunID(id string, due int64) string {
	sum := sha256.Sum256([]byte("ez-code/schedule-run\x00" + id + "\x00" + strconv.FormatInt(due, 10)))
	return hex.EncodeToString(sum[:16])
}

// queue puts one run of sc into its target session's prompt queue under id.
// due is the run's due time, or 0 for "지금 실행" (whose request the release
// admission already admitted). A schedule that opens a new session each time
// opens it first. Every outcome other than queued or deferred is recorded.
func (c *scheduler) queue(ctx context.Context, sc schedule, id string, due int64) scheduleOutcome {
	row, out := c.target(ctx, sc)
	if out != nil {
		if out.status != "deferred" {
			c.settle(ctx, sc, due, *out)
		}
		return *out
	}
	if due > 0 && c.admission != nil {
		// Like a request: never while an update holds the Daemon, and only
		// once the activity that follows is on record (see enter).
		release, err := c.admission.enter(ctx)
		if errors.Is(err, errUpdateHeld) {
			return *deferredRun(scheduleUpdateWait)
		}
		if err != nil {
			return *deferredRun("실행 기록을 남기지 못해 다시 시도합니다.")
		}
		defer release()
	}
	recorded := false
	if due > 0 {
		// A drained row is gone but its receipt stays: look at both before
		// a new session is opened for a run that already happened.
		var err error
		if recorded, err = c.recorded(ctx, id); err != nil {
			return *deferredRun("실행 기록을 읽지 못해 다시 시도합니다.")
		}
	}
	key := row.Key
	if key == "" && !recorded && due > 0 {
		key = c.reopened(id)
	}
	if key == "" && !recorded {
		callCtx, cancel := context.WithTimeout(ctx, scheduleCallLimit)
		created, _, err := c.s.createSession(callCtx, sessionRequest{Provider: sc.Provider, Agent: sc.Agent, Model: sc.Model,
			Project: sc.Project, Workspace: sc.Workspace, Title: scheduleSessionTitle(sc)})
		cancel()
		if err != nil {
			failure := sessionFailure(err)
			c.settle(ctx, sc, due, failure)
			return failure
		}
		key = created
		if due > 0 {
			if c.opened == nil || len(c.opened) >= scheduleLimit {
				c.opened = map[string]string{}
			}
			c.opened[id] = created
		}
	}
	result := c.commit(ctx, sc, id, due, key, recorded)
	if result.status == "failed" {
		c.settle(ctx, sc, due, result)
	}
	if due > 0 && result.status != "deferred" {
		delete(c.opened, id)
	}
	return result
}

// reopened is the session an earlier attempt at the run id opened, if the
// Daemon still lists it.
func (c *scheduler) reopened(id string) string {
	key := c.opened[id]
	if key == "" {
		return ""
	}
	c.s.mu.Lock()
	_, listed := c.s.sessions[key]
	c.s.mu.Unlock()
	if !listed {
		delete(c.opened, id)
		return ""
	}
	return key
}

// sessionFailure says why a schedule could not open its session, in
// ez-code's words: Native's error text never becomes a record or an event.
func sessionFailure(err error) scheduleOutcome {
	var refusal *requestError
	if errors.As(err, &refusal) {
		return scheduleOutcome{status: "failed", detail: "새 세션을 만들지 못했습니다. " + refusal.message, code: refusal.status}
	}
	noteNativeFailure(err)
	out := scheduleOutcome{status: "failed", detail: "Provider가 새 세션을 만들지 못했습니다.", code: http.StatusBadGateway}
	if status := nativeStatus(err); status != 0 {
		out.detail = fmt.Sprintf("Provider가 새 세션을 만들지 못했습니다 (HTTP %d).", status)
	}
	return out
}

// target finds where a run of sc goes: the existing session it names, or a
// zero Session when it opens a new one. A target that cannot come back turns
// the schedule off; one that is not ready yet leaves the run due.
func (c *scheduler) target(ctx context.Context, sc schedule) (Session, *scheduleOutcome) {
	s := c.s
	s.mu.Lock()
	_, registered := s.projects[sc.Project].workspace(sc.Workspace)
	s.mu.Unlock()
	if !registered {
		// State mirrors the registry; before the schedule is turned off,
		// the registry itself must say the workspace is gone.
		var listed int
		err := c.db.QueryRowContext(ctx, "SELECT 1 FROM workspaces WHERE id=? AND project=?", sc.Workspace, sc.Project).Scan(&listed)
		if errors.Is(err, sql.ErrNoRows) {
			return Session{}, disabledRun("프로젝트 또는 작업 경로의 등록이 해제되어 예약을 껐습니다.")
		}
		return Session{}, deferredRun("작업 경로 등록을 확인하고 있습니다.")
	}
	providerID := sc.Provider
	if sc.Session != "" {
		providerID, _, _ = strings.Cut(sc.Session, "~")
	}
	control := s.control(providerID)
	if control == nil {
		return Session{}, disabledRun("Provider가 더 이상 등록되어 있지 않아 예약을 껐습니다.")
	}
	s.mu.Lock()
	lifecycle, restarting := control.lifecycle, control.autoRestart
	p := s.providers[providerID]
	health := s.health[providerID]
	s.mu.Unlock()
	switch {
	case lifecycle == "running" && health.API && health.Stream && p != nil:
	case lifecycle == "running" || lifecycle == "starting" || lifecycle == "restarting" || restarting:
		return Session{}, deferredRun("Provider가 준비되기를 기다리고 있습니다.")
	default:
		return Session{}, failedRun("Provider가 실행 중이 아니라 실행하지 못했습니다.")
	}
	if sc.Session == "" {
		if !catalogLoaded(p.choices()) {
			return Session{}, deferredRun("Provider의 모델 목록을 기다리고 있습니다.")
		}
		return Session{}, nil
	}
	s.mu.Lock()
	row, loaded := s.sessions[sc.Session]
	s.mu.Unlock()
	if !loaded {
		// A session missing from State proves nothing (see queueOwnerGone).
		probe, cancel := context.WithTimeout(ctx, 8*time.Second)
		gone := s.queueOwnerGone(probe, sc.Session, sc.Project, sc.Workspace)
		cancel()
		if gone {
			return Session{}, disabledRun("대상 세션이 삭제되어 예약을 껐습니다.")
		}
		return Session{}, deferredRun("세션 목록을 기다리고 있습니다.")
	}
	if row.Project != sc.Project || row.Workspace != sc.Workspace {
		return Session{}, disabledRun("대상 세션의 작업 경로가 바뀌어 예약을 껐습니다.")
	}
	return row, nil
}

func (c *scheduler) recorded(ctx context.Context, id string) (bool, error) {
	var seen int
	err := c.db.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM prompt_queue WHERE id=?)+(SELECT count(*) FROM prompt_receipts WHERE request_id=?)", id, id).Scan(&seen)
	return seen > 0, err
}

// commit writes the queue row and the schedule's record in one transaction.
// A scheduled run (due > 0) also moves the schedule to its next due time,
// and only if it is still due at due: an edit or a delete meanwhile wins.
// recorded means the run is queued or delivered already; it is not queued
// again.
func (c *scheduler) commit(ctx context.Context, sc schedule, id string, due int64, key string, recorded bool) scheduleOutcome {
	s := c.s
	retry := *deferredRun("실행 기록을 남기지 못해 다시 시도합니다.")
	c.mu.Lock()
	defer c.mu.Unlock()
	// Serialised with an unregister of the project, like any queue change.
	lock := s.projectLock(sc.Project)
	if lock == nil {
		return *deferredRun("작업 경로 등록을 확인하고 있습니다.")
	}
	lock.RLock()
	defer lock.RUnlock()
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return retry
	}
	defer tx.Rollback()
	fresh, err := scanSchedule(tx.QueryRow("SELECT "+scheduleColumns+" FROM prompt_schedules WHERE id=?", sc.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return scheduleOutcome{status: "skipped", detail: "예약을 찾을 수 없습니다.", code: http.StatusNotFound}
	}
	if err != nil {
		return retry
	}
	if due > 0 && (!fresh.Enabled || fresh.Next != due) {
		return scheduleOutcome{status: "skipped"}
	}
	if !recorded {
		var seen int
		if err = tx.QueryRow("SELECT (SELECT count(*) FROM prompt_queue WHERE id=?)+(SELECT count(*) FROM prompt_receipts WHERE request_id=?)", id, id).Scan(&seen); err != nil {
			return retry
		}
		recorded = seen > 0
	}
	inserted := !recorded
	if inserted {
		s.mu.Lock()
		row, ok := s.sessions[key]
		p := s.providers[row.Provider]
		generation := s.generation
		s.mu.Unlock()
		if !ok || p == nil || row.Project != sc.Project || row.Workspace != sc.Workspace {
			return *deferredRun("세션 목록을 기다리고 있습니다.")
		}
		var count, total int
		if err = tx.QueryRow("SELECT count(*),(SELECT count(*) FROM prompt_queue) FROM prompt_queue WHERE session=?", key).Scan(&count, &total); err != nil {
			return retry
		}
		if count >= 32 || total >= 512 {
			return *failedRun("대기열 한도에 도달했습니다.")
		}
		// The text as it is now: an edit made since the run began wins.
		_, err = tx.Exec("INSERT INTO prompt_queue("+queueColumns+",position) VALUES(?,?,?,?,?,?,?,'waiting',1,(SELECT coalesce(max(position),0)+1 FROM prompt_queue WHERE session=?))",
			id, key, row.Project, row.Workspace, p.epoch, generation, fresh.Text, key)
		if err != nil {
			return retry
		}
	}
	now := c.now()
	next, enabled, at := fresh.Next, fresh.Enabled, now.UnixMilli()
	if due > 0 {
		next, enabled = c.following(fresh, now)
		at = due
	}
	_, err = tx.Exec("UPDATE prompt_schedules SET next=?,enabled=?,last_at=?,last_status='queued',last_detail='',last_session=CASE WHEN ?='' THEN last_session ELSE ? END WHERE id=?",
		next, enabled, at, key, key, sc.ID)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		return retry
	}
	if inserted {
		s.notifyQueue()
		s.note("info", "schedule.fired", diagEvent{Session: key, Message: "예약한 프롬프트를 대기열에 넣었습니다. (예약 " + sc.ID + ")"})
	}
	return scheduleOutcome{status: "queued", session: key}
}

// following is the due time after now for a schedule that just ran or was
// passed over; a once schedule is done.
func (c *scheduler) following(sc schedule, now time.Time) (int64, bool) {
	if sc.Repeat == repeatOnce {
		return 0, false
	}
	next := nextRun(sc.Repeat, sc.Days, sc.Minute, now, c.loc)
	if next.IsZero() {
		return 0, false
	}
	return next.UnixMilli(), true
}

// settle records a run that did not reach the queue (missed or failed). A
// scheduled run moves the schedule on to its next due time; disable turns it
// off. "지금 실행" (due 0) leaves the due time as it is.
func (c *scheduler) settle(ctx context.Context, sc schedule, due int64, out scheduleOutcome) {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	at := due
	if at == 0 {
		at = now.UnixMilli()
	}
	var err error
	switch {
	case due > 0:
		next, enabled := c.following(sc, now)
		if out.disable {
			next, enabled = 0, false
		}
		_, err = c.db.ExecContext(ctx, "UPDATE prompt_schedules SET next=?,enabled=?,last_at=?,last_status=?,last_detail=?,last_session='' WHERE id=? AND enabled=1 AND next=?",
			next, enabled, at, out.status, out.detail, sc.ID, due)
	case out.disable:
		_, err = c.db.ExecContext(ctx, "UPDATE prompt_schedules SET next=0,enabled=0,last_at=?,last_status=?,last_detail=?,last_session='' WHERE id=?", at, out.status, out.detail, sc.ID)
	default:
		_, err = c.db.ExecContext(ctx, "UPDATE prompt_schedules SET last_at=?,last_status=?,last_detail=?,last_session='' WHERE id=?", at, out.status, out.detail, sc.ID)
	}
	if err != nil {
		return
	}
	code, message := "schedule.failed", "예약을 실행하지 못했습니다. "
	if out.status == "missed" {
		code, message = "schedule.missed", "예약한 실행을 건너뛰었습니다. "
	}
	c.s.note("warn", code, diagEvent{Session: sc.Session, Message: message + out.detail + " (예약 " + sc.ID + ")"})
}

// hold leaves a due run due for a later step and says why, once.
func (c *scheduler) hold(ctx context.Context, sc schedule, detail string) {
	if sc.LastStatus == "deferred" && sc.LastDetail == detail && sc.LastAt == sc.Next {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, _ = c.db.ExecContext(ctx, "UPDATE prompt_schedules SET last_at=?,last_status='deferred',last_detail=?,last_session='' WHERE id=? AND enabled=1 AND next=?",
		sc.Next, detail, sc.ID, sc.Next)
}

// scheduleSessionTitle names the session a schedule opens: the schedule's
// title, or the start of its text the way a first prompt names a session,
// within the 240 bytes the session route accepts.
func scheduleSessionTitle(sc schedule) string {
	title := strings.TrimSpace(sc.Title)
	if title == "" {
		title = firstPromptTitle(sc.Text)
	}
	for len(title) > 240 {
		_, size := utf8.DecodeLastRuneInString(title)
		title = title[:len(title)-size]
	}
	return strings.TrimSpace(title)
}

// scheduleDay reports whether a repeating schedule runs on weekday wd.
func scheduleDay(repeat string, days int, wd time.Weekday) bool {
	switch repeat {
	case repeatDaily:
		return true
	case repeatWeekdays:
		return wd >= time.Monday && wd <= time.Friday
	case repeatWeekly:
		return days&(1<<wd) != 0
	}
	return false
}

// nextRun is the first run of a repeating schedule strictly after after.
// Each calendar day that the schedule runs on has one candidate, made with
// time.Date at minute past local midnight in loc. time.Date puts a time that
// a DST change skips or repeats on one side of the change, so no day is
// passed over or run twice; the weekday is read at noon of the date.
func nextRun(repeat string, days, minute int, after time.Time, loc *time.Location) time.Time {
	y, m, d := after.In(loc).Date()
	for i := 0; i <= 8; i++ {
		if !scheduleDay(repeat, days, time.Date(y, m, d+i, 12, 0, 0, 0, loc).Weekday()) {
			continue
		}
		if at := time.Date(y, m, d+i, minute/60, minute%60, 0, 0, loc); at.After(after) {
			return at
		}
	}
	return time.Time{}
}

// zoneName names loc for the browser: an IANA name when the host says which
// zone it is (TZ, the /etc/localtime link, /etc/timezone) and that zone has
// loc's offsets over the coming year; otherwise "". Go calls the zone it read
// from /etc/localtime "Local".
func zoneName(loc *time.Location, now time.Time) string {
	var candidates []string
	if tz, ok := os.LookupEnv("TZ"); ok {
		if tz == "" {
			tz = "UTC"
		}
		candidates = append(candidates, strings.TrimPrefix(tz, ":"))
	} else {
		if target, err := os.Readlink("/etc/localtime"); err == nil {
			candidates = append(candidates, target)
		}
		if raw, err := os.ReadFile("/etc/timezone"); err == nil {
			candidates = append(candidates, strings.TrimSpace(string(raw)))
		}
	}
	candidates = append(candidates, loc.String())
	for _, name := range candidates {
		if i := strings.LastIndex(name, "zoneinfo/"); i >= 0 {
			name = name[i+len("zoneinfo/"):]
		}
		if name == "" || name == "Local" || len(name) > 64 || !usageZonePattern.MatchString(name) {
			continue
		}
		zone, err := time.LoadLocation(name)
		if err == nil && sameOffsets(zone, loc, now) {
			return name
		}
	}
	return ""
}

func sameOffsets(a, b *time.Location, from time.Time) bool {
	for i := range 12 {
		t := from.AddDate(0, i, 0)
		_, x := t.In(a).Zone()
		_, y := t.In(b).Zone()
		if x != y {
			return false
		}
	}
	return true
}

// ---- API ----

var scheduleIDPattern = regexp.MustCompile(`^sch_[0-9a-f]{16}$`)

func (c *scheduler) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/schedules", c.list)
	mux.HandleFunc("POST /api/schedules", c.create)
	mux.HandleFunc("PATCH /api/schedules/{id}", c.update)
	mux.HandleFunc("DELETE /api/schedules/{id}", c.remove)
	mux.HandleFunc("POST /api/schedules/{id}/run", c.runNow)
}

func (c *scheduler) read(ctx context.Context, tail string, args ...any) ([]schedule, error) {
	rows, err := c.db.QueryContext(ctx, "SELECT "+scheduleColumns+" FROM prompt_schedules "+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []schedule{}
	for rows.Next() {
		sc, err := scanSchedule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

func (c *scheduler) get(ctx context.Context, id string) (schedule, error) {
	return scanSchedule(c.db.QueryRowContext(ctx, "SELECT "+scheduleColumns+" FROM prompt_schedules WHERE id=?", id))
}

// list answers with every schedule, and the Daemon's time zone and clock:
// times of day are the Daemon's, due times are instants.
func (c *scheduler) list(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	rows, err := c.read(r.Context(), "ORDER BY created,id")
	if err != nil {
		http.Error(w, "예약을 읽지 못했습니다.", 500)
		return
	}
	now := c.now()
	_, offset := now.In(c.loc).Zone()
	writeJSON(w, obj{"timezone": c.zone, "offset": offset / 60, "now": now.UnixMilli(), "schedules": rows})
}

type scheduleInput struct {
	Project, Workspace, Session, Provider, Agent, Model, Title, Text, Repeat *string
	Days, Minute                                                             *int
	At                                                                       *int64
	Enabled                                                                  *bool
}

// apply copies the fields the request names onto sc and reports whether its
// target or its timing changed.
func (in scheduleInput) apply(sc *schedule) (target, timing bool) {
	text := func(dst *string, src *string, changed *bool) {
		if src != nil && *src != *dst {
			*dst = *src
			*changed = true
		}
	}
	number := func(dst *int, src *int) {
		if src != nil && *src != *dst {
			*dst = *src
			timing = true
		}
	}
	text(&sc.Project, in.Project, &target)
	text(&sc.Workspace, in.Workspace, &target)
	text(&sc.Session, in.Session, &target)
	text(&sc.Provider, in.Provider, &target)
	text(&sc.Agent, in.Agent, &target)
	text(&sc.Model, in.Model, &target)
	var unused bool
	text(&sc.Title, in.Title, &unused)
	text(&sc.Text, in.Text, &unused)
	text(&sc.Repeat, in.Repeat, &timing)
	number(&sc.Days, in.Days)
	number(&sc.Minute, in.Minute)
	if in.At != nil && *in.At != sc.At {
		sc.At = *in.At
		timing = true
	}
	if in.Enabled != nil && *in.Enabled != sc.Enabled {
		sc.Enabled = *in.Enabled
		timing = true
	}
	return target, timing
}

// check validates a schedule as it is about to be stored, fills in the
// project's defaults for a new session's Provider, model and agent, and sets
// the next due time. The Provider's catalog is consulted when the target
// changed (it needs a running Provider); the session when the target changed
// or the schedule is being turned on. On success the target project stays
// read-locked until unlock is called, so an unregister cannot slip in before
// the row is written.
func (c *scheduler) check(sc *schedule, target, timing bool, now time.Time) (unlock func(), refusal *requestError) {
	s := c.s
	sc.Title = strings.TrimSpace(sc.Title)
	if utf8.RuneCountInString(sc.Title) > scheduleTitleRunes {
		return nil, refuse(400, fmt.Sprintf("예약 이름을 %d자 이내로 줄여 주세요.", scheduleTitleRunes))
	}
	if strings.ContainsFunc(sc.Title, unicode.IsControl) {
		return nil, refuse(400, "예약 이름은 한 줄로 입력하세요.")
	}
	if strings.TrimSpace(sc.Text) == "" || len(sc.Text) > scheduleTextBytes {
		return nil, refuse(400, "예약할 메시지 길이를 확인하세요.")
	}
	switch sc.Repeat {
	case repeatOnce:
		sc.Days, sc.Minute = 0, 0
		if sc.At <= 0 || sc.At > now.AddDate(10, 0, 0).UnixMilli() {
			return nil, refuse(400, "실행 시각을 확인하세요.")
		}
		if sc.Enabled && timing && sc.At <= now.UnixMilli() {
			return nil, refuse(400, "실행 시각이 이미 지났습니다. 앞으로의 시각을 고르세요.")
		}
	case repeatDaily, repeatWeekdays, repeatWeekly:
		sc.At = 0
		if sc.Minute < 0 || sc.Minute >= 24*60 {
			return nil, refuse(400, "실행 시각을 확인하세요.")
		}
		if sc.Repeat != repeatWeekly {
			sc.Days = 0
		} else if sc.Days <= 0 || sc.Days >= 1<<7 {
			return nil, refuse(400, "요일을 하나 이상 고르세요.")
		}
	default:
		return nil, refuse(400, "반복 방식을 확인하세요.")
	}
	lock := s.projectLock(sc.Project)
	if lock == nil {
		return nil, refuse(400, "등록된 프로젝트와 작업 경로를 선택하세요.")
	}
	lock.RLock()
	fail := func(status int, message string) (func(), *requestError) {
		lock.RUnlock()
		return nil, refuse(status, message)
	}
	s.mu.Lock()
	project, ok := s.projects[sc.Project]
	_, inProject := project.workspace(sc.Workspace)
	row, loaded := s.sessions[sc.Session]
	s.mu.Unlock()
	if !ok || !inProject {
		return fail(400, "등록된 프로젝트와 작업 경로를 선택하세요.")
	}
	if sc.Session != "" {
		if sc.Provider != "" || sc.Agent != "" || sc.Model != "" {
			return fail(400, "대상 세션과 새 세션 설정을 함께 지정할 수 없습니다.")
		}
		if target || (sc.Enabled && timing) {
			if !loaded {
				return fail(400, "예약할 세션을 찾을 수 없습니다.")
			}
			if row.Project != sc.Project || row.Workspace != sc.Workspace {
				return fail(400, "세션의 프로젝트와 작업 경로를 확인하세요.")
			}
			if row.ReadOnlyReview {
				return fail(400, "읽기 전용 리뷰 세션에는 예약할 수 없습니다.")
			}
		}
	} else {
		if sc.Provider == "" {
			sc.Provider = project.DefaultProvider
		}
		if sc.Provider != "" && sc.Provider == project.DefaultProvider {
			if sc.Model == "" {
				sc.Model = project.DefaultModel
			}
			if sc.Agent == "" {
				sc.Agent = project.DefaultAgent
			}
		}
		if s.control(sc.Provider) == nil {
			return fail(400, "등록된 Provider를 선택하세요.")
		}
		if target {
			s.mu.Lock()
			p := s.providers[sc.Provider]
			s.mu.Unlock()
			var choices nativeCatalog
			if p != nil {
				choices = p.choices()
			}
			if !catalogLoaded(choices) {
				return fail(409, "Provider가 실행 중이어야 모델과 Agent 모드를 확인할 수 있습니다. Provider를 시작한 뒤 다시 시도하세요.")
			}
			if !slices.Contains(choices.agents, sc.Agent) || !slices.Contains(choices.models, sc.Model) {
				return fail(400, "사용 가능한 모델과 Agent 모드를 다시 선택하세요.")
			}
		}
	}
	switch {
	case !sc.Enabled:
		sc.Next = 0
	case timing || sc.Next == 0:
		if sc.Repeat == repeatOnce {
			sc.Next = sc.At
		} else {
			sc.Next, _ = c.following(*sc, now)
		}
	}
	return lock.RUnlock, nil
}

func (c *scheduler) create(w http.ResponseWriter, r *http.Request) {
	var in scheduleInput
	if !inputLimit(w, r, &in, 256<<10) {
		return
	}
	now := c.now()
	sc := schedule{ID: "sch_" + token()[:16], Enabled: true, Created: now.UnixMilli(), Updated: now.UnixMilli()}
	in.apply(&sc)
	c.mu.Lock()
	defer c.mu.Unlock()
	unlock, refusal := c.check(&sc, true, true, now)
	if refusal != nil {
		http.Error(w, refusal.message, refusal.status)
		return
	}
	defer unlock()
	var count int
	if err := c.db.QueryRowContext(r.Context(), "SELECT count(*) FROM prompt_schedules").Scan(&count); err != nil {
		http.Error(w, "예약을 저장하지 못했습니다.", 500)
		return
	}
	if count >= scheduleLimit {
		http.Error(w, fmt.Sprintf("예약은 %d개까지 만들 수 있습니다.", scheduleLimit), 409)
		return
	}
	_, err := c.db.ExecContext(r.Context(), "INSERT INTO prompt_schedules("+scheduleColumns+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,0,'','','')",
		sc.ID, sc.Project, sc.Workspace, sc.Session, sc.Provider, sc.Agent, sc.Model, sc.Title, sc.Text, sc.Repeat, sc.Days, sc.Minute, sc.At, sc.Enabled, sc.Next, sc.Created, sc.Updated)
	if err != nil {
		http.Error(w, "예약을 저장하지 못했습니다.", 500)
		return
	}
	c.poke()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, sc)
}

func (c *scheduler) update(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !scheduleIDPattern.MatchString(id) {
		http.Error(w, "예약을 찾을 수 없습니다.", 404)
		return
	}
	var in scheduleInput
	if !inputLimit(w, r, &in, 256<<10) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	sc, err := c.get(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "예약을 찾을 수 없습니다.", 404)
		return
	}
	if err != nil {
		http.Error(w, "예약을 읽지 못했습니다.", 500)
		return
	}
	wasOn := sc.Enabled
	target, timing := in.apply(&sc)
	if sc.Enabled && !wasOn {
		timing = true
	}
	now := c.now()
	unlock, refusal := c.check(&sc, target, timing, now)
	if refusal != nil {
		http.Error(w, refusal.message, refusal.status)
		return
	}
	defer unlock()
	sc.Updated = now.UnixMilli()
	res, err := c.db.ExecContext(r.Context(), "UPDATE prompt_schedules SET project=?,workspace=?,session=?,provider=?,agent=?,model=?,title=?,text=?,repeat=?,days=?,minute=?,at=?,enabled=?,next=?,updated=? WHERE id=?",
		sc.Project, sc.Workspace, sc.Session, sc.Provider, sc.Agent, sc.Model, sc.Title, sc.Text, sc.Repeat, sc.Days, sc.Minute, sc.At, sc.Enabled, sc.Next, sc.Updated, sc.ID)
	if err != nil {
		http.Error(w, "예약을 저장하지 못했습니다.", 500)
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		http.Error(w, "예약을 찾을 수 없습니다.", 404)
		return
	}
	c.poke()
	writeJSON(w, sc)
}

func (c *scheduler) remove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !scheduleIDPattern.MatchString(id) {
		http.Error(w, "예약을 찾을 수 없습니다.", 404)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	res, err := c.db.ExecContext(r.Context(), "DELETE FROM prompt_schedules WHERE id=?", id)
	if err != nil {
		http.Error(w, "예약을 지우지 못했습니다.", 500)
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		http.Error(w, "예약을 찾을 수 없습니다.", 404)
		return
	}
	c.poke()
	w.WriteHeader(http.StatusNoContent)
}

// runNow queues one run of a schedule now, on or off, without changing its
// due time. Each press is a run of its own.
func (c *scheduler) runNow(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !scheduleIDPattern.MatchString(id) {
		http.Error(w, "예약을 찾을 수 없습니다.", 404)
		return
	}
	sc, err := c.get(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "예약을 찾을 수 없습니다.", 404)
		return
	}
	if err != nil {
		http.Error(w, "예약을 읽지 못했습니다.", 500)
		return
	}
	// The Daemon's lifetime, as for POST /api/sessions: a session opened
	// for this run outlives a browser that stops waiting.
	ctx, cancel := context.WithTimeout(c.s.lifetime, scheduleCallLimit+10*time.Second)
	defer cancel()
	out := c.queue(ctx, sc, token()[:32], 0)
	if out.status != "queued" {
		code := out.code
		if code == 0 {
			code = http.StatusConflict
		}
		detail := out.detail
		if detail == "" {
			detail = "예약을 실행하지 못했습니다."
		}
		http.Error(w, detail, code)
		return
	}
	fresh, err := c.get(r.Context(), id)
	if err != nil {
		fresh = sc
	}
	writeJSON(w, obj{"schedule": fresh, "session": out.session})
}
