package ade

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"ez-code/internal/tasks"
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
//
// Since v0.12.0 a schedule can work on a task of its Project
// (schedule_run.go), open each session in a Worktree of its own, run every so
// many minutes, and end by itself.

// A schedule's name is the name of each session it opens, so it is held to
// the 240 bytes a session's name may have (POST /api/sessions): counted in
// characters, a Korean name was cut short without a word.
const scheduleTitleTooLong = "예약 이름이 너무 깁니다. 한글은 80자, 영문은 240자까지 쓸 수 있습니다."

const (
	scheduleLimit      = 64
	scheduleTextBytes  = 48000
	scheduleTitleBytes = 240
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
	// Bounds the Native calls of one run.
	scheduleCallLimit = 45 * time.Second
	// Runs in flight at once, one per schedule: a run that waits for Native
	// to open its session does not hold back the others. Well under the
	// registry's eight SQLite connections, like the queue's drain.
	scheduleRunLimit = 4
)

// scheduleUpdateWait is why a due run waits while an update holds the Daemon.
const scheduleUpdateWait = "Daemon 업데이트가 끝나면 실행합니다."

type scheduleRepeat string

const (
	repeatOnce     scheduleRepeat = "once"
	repeatDaily    scheduleRepeat = "daily"
	repeatWeekdays scheduleRepeat = "weekdays"
	repeatWeekly   scheduleRepeat = "weekly"
	repeatInterval scheduleRepeat = "interval"
)

// scheduleStatus is how a run went.
type scheduleStatus string

const (
	notRun      scheduleStatus = ""         // not once
	runQueued   scheduleStatus = "queued"   // in its session's prompt queue
	runDeferred scheduleStatus = "deferred" // still due
	runMissed   scheduleStatus = "missed"   // its time passed
	runPassed   scheduleStatus = "passed"   // not made this time, as it is meant to be
	runEnded    scheduleStatus = "ended"    // the schedule's task is done
	runFailed   scheduleStatus = "failed"
)

// runSkipped is the outcome of a run whose schedule changed meanwhile. Nothing
// is recorded, so the API never shows it.
const runSkipped = "skipped"

const (
	// Minutes between the runs of an interval schedule.
	scheduleEveryMin = 5
	scheduleEveryMax = 7 * 24 * 60
	scheduleRunsMax  = 1000
)

// schedule is a row of prompt_schedules as the API shows it. Minute is the
// time of day in minutes after local midnight in the Daemon's time zone;
// Days is a weekday bitmask, Sunday 1<<0 to Saturday 1<<6, for weekly; At is
// the moment of a once schedule and of the first run of an interval one (unix
// ms). Next is the coming due time, 0 while the schedule is off. Session "" opens
// a new session on each run.
type schedule struct {
	storageScope string
	// ran is the stored key of the session that the last run went to.
	ran string
	// told is what a session without the task tools is told of the task.
	told        string
	ID          string         `json:"id"`
	Project     string         `json:"project"`
	Workspace   string         `json:"workspace"`
	Session     string         `json:"session"`
	Provider    string         `json:"provider"`
	Agent       string         `json:"agent"`
	Model       string         `json:"model"`
	Title       string         `json:"title"`
	Text        string         `json:"text"`
	Repeat      scheduleRepeat `json:"repeat"`
	Days        int            `json:"days"`
	Minute      int            `json:"minute"`
	At          int64          `json:"at"`
	Enabled     bool           `json:"enabled"`
	Next        int64          `json:"next"`
	Created     int64          `json:"created"`
	Updated     int64          `json:"updated"`
	LastAt      int64          `json:"lastAt"`
	LastStatus  scheduleStatus `json:"lastStatus"`
	LastDetail  string         `json:"lastDetail"`
	LastSession string         `json:"lastSession"` // of the last result; without one, where the last message went (see show)
	// Task is the ID of the task that every run works on, and Text is then what
	// the user adds to it.
	Task     string `json:"task,omitempty"`
	Variant  string `json:"variant,omitempty"`
	Worktree bool   `json:"worktree,omitempty"` // each new session gets one
	Every    int    `json:"every,omitempty"`    // minutes, for interval
	// The schedule turns itself off after so many runs, and after its last day
	// in the Daemon's time zone (yyyy-mm-dd).
	MaxRuns int    `json:"maxRuns,omitempty"`
	Runs    int    `json:"runs,omitempty"`
	Until   string `json:"until,omitempty"`
	// Preset is the ID of the preset that each new session gets its role from.
	Preset string `json:"preset,omitempty"`
	// Attention says that the schedule's target is gone (see review); the
	// API sets it, it is not stored.
	Attention *scheduleNotice `json:"attention,omitempty"`
}

// scheduleDue is a schedule's due time in SQL: see plain.
const scheduleDue = "CASE WHEN next>0 THEN next ELSE due END"

const scheduleColumns = "id,project,workspace,session,provider,agent,model,title,text,repeat,days,minute,at,enabled," + scheduleDue + ",created,updated,last_at,last_status,last_detail,last_session,storage_scope," +
	"task,note,worktree,variant,every,max_runs,runs,until,ran,preset"

func scanSchedule(row interface{ Scan(...any) error }) (schedule, error) {
	var sc schedule
	var note string
	err := row.Scan(&sc.ID, &sc.Project, &sc.Workspace, &sc.Session, &sc.Provider, &sc.Agent, &sc.Model, &sc.Title, &sc.Text,
		&sc.Repeat, &sc.Days, &sc.Minute, &sc.At, &sc.Enabled, &sc.Next, &sc.Created, &sc.Updated, &sc.LastAt, &sc.LastStatus, &sc.LastDetail, &sc.LastSession, &sc.storageScope,
		&sc.Task, &note, &sc.Worktree, &sc.Variant, &sc.Every, &sc.MaxRuns, &sc.Runs, &sc.Until, &sc.ran, &sc.Preset)
	if sc.Task != "" {
		sc.Text = note
	}
	if !sc.Enabled {
		sc.Next = 0
	}
	return sc, err
}

// plain is whether v0.11.0 would do with a schedule what the user set. It runs
// every row whose next is set and knows no other column, and it can find this
// registry: "release activate" puts an older Daemon on it as it is. So the due
// time of any other schedule is in a column of its own.
func (sc schedule) plain() bool {
	return sc.Task == "" && !sc.Worktree && sc.Variant == "" && sc.Preset == "" && sc.Repeat != repeatInterval && sc.MaxRuns == 0 && sc.Until == ""
}

// dueColumns are the values of next and due for a due time.
func (sc schedule) dueColumns(at int64) (next, due int64) {
	if sc.plain() {
		return at, 0
	}
	return 0, at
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
	// mu makes one change to prompt_schedules at a time: the API's, and the
	// runs' records. It is never held across a Native call. Order: the
	// release gate, then mu, then a project lock, then State.mu.
	mu sync.Mutex
	// runMu guards what follows. It is taken alone.
	runMu sync.Mutex
	// running is the schedules with a run in flight, at most
	// scheduleRunLimit; runs ends with each of them.
	running map[string]bool
	runs    sync.WaitGroup
	// turns orders the due runs for the slots (see byTurn): when each one
	// that is still due was last started, as a count of starts.
	turns map[string]uint64
	turn  uint64
	// opened remembers the session a scheduled run opened until its queue row
	// is written: a run that is tried again uses it instead of opening one
	// more. A run that stays due also keeps it in its schedule's record (see
	// openedFor), which outlives the Daemon.
	opened map[string]string
	// notices are the schedules whose target is gone, by ID, as review last
	// found them (nil before it first looked); deleted remembers the
	// sessions it proved gone. A save or delete bumps noticed: a review that
	// began before it throws its findings away.
	notices map[string]scheduleNotice
	deleted map[string]bool
	noticed int
	// again asks watch to look at the notices again.
	again chan struct{}
}

func newScheduler(s *State, db *sql.DB, admission *releaseAdmission) *scheduler {
	now := time.Now()
	return &scheduler{s: s, db: db, admission: admission, now: time.Now, loc: time.Local, zone: zoneName(time.Local, now), started: now,
		wake: make(chan struct{}, 1), again: make(chan struct{}, 1)}
}

func (c *scheduler) poke() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// run looks at the schedules when the earliest one is due, at least once a
// minute, whenever one changes and whenever a run ends. On its way out it
// waits for the runs in flight, whose Native calls end with ctx.
func (c *scheduler) run(ctx context.Context) {
	defer c.runs.Wait()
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

// step starts a run for every enabled schedule that is due now and has none
// in flight, as far as the slots go, and returns how long the loop may wait
// before the next step. A run goes on after step returns.
func (c *scheduler) step(ctx context.Context) time.Duration {
	c.followLimits(ctx)
	now := c.now()
	rows, err := c.read(ctx, "WHERE enabled=1 AND "+scheduleDue+">0 ORDER BY "+scheduleDue+",id")
	if err != nil {
		return scheduleRetry
	}
	wait := scheduleTimerCap
	var due []schedule
	for _, sc := range rows {
		if at := time.UnixMilli(sc.Next); at.After(now) {
			wait = min(wait, at.Sub(now))
			continue
		}
		due = append(due, sc)
	}
	for _, sc := range c.byTurn(due) {
		if ctx.Err() != nil {
			return wait
		}
		// A run started now, one still out and one without a slot are all
		// looked at again soon: a run that ends done pokes the loop, one that
		// stays due waits for this.
		c.start(ctx, sc, now)
		wait = min(wait, scheduleRetry)
	}
	return wait
}

// byTurn orders the due runs for the slots: the ones not started yet first,
// then the ones started least recently, each group by due time. A run that
// stays due (an update holds the Daemon, its Provider is starting) is started
// again on every step, and the ones due first would otherwise take the slots
// every time: with more runs waiting than slots, the rest would never be
// tried, say why they wait or give up. It forgets the runs no longer due.
func (c *scheduler) byTurn(due []schedule) []schedule {
	c.runMu.Lock()
	defer c.runMu.Unlock()
	turns := make(map[string]uint64, len(due))
	for _, sc := range due {
		if n, ok := c.turns[sc.ID]; ok {
			turns[sc.ID] = n
		}
	}
	c.turns = turns
	slices.SortStableFunc(due, func(a, b schedule) int { return cmp.Compare(turns[a.ID], turns[b.ID]) })
	return due
}

// start runs sc on a goroutine of its own, unless a run of it is in flight
// already or every slot is taken.
func (c *scheduler) start(ctx context.Context, sc schedule, now time.Time) {
	c.runMu.Lock()
	defer c.runMu.Unlock()
	if c.running[sc.ID] || len(c.running) >= scheduleRunLimit {
		return
	}
	if c.running == nil {
		c.running = map[string]bool{}
	}
	if c.turns == nil {
		c.turns = map[string]uint64{}
	}
	c.running[sc.ID] = true
	c.turn++
	c.turns[sc.ID] = c.turn
	c.runs.Add(1)
	go func() {
		defer c.runs.Done()
		// The row step read can be older than a run of the schedule that
		// ended since (and moved it on): it runs only if it is still due
		// at the same time, as it is now.
		done := true
		if fresh, err := c.get(ctx, sc.ID); err == nil && fresh.Enabled && fresh.Next == sc.Next {
			done = c.fire(ctx, fresh, now)
		}
		c.runMu.Lock()
		delete(c.running, sc.ID)
		c.runMu.Unlock()
		if done {
			// A slot is free, and the schedule has its next due time.
			c.poke()
		}
	}()
}

// settleRuns waits for the runs in flight to end.
func (c *scheduler) settleRuns() { c.runs.Wait() }

// scheduleOutcome is what became of one run.
type scheduleOutcome struct {
	status scheduleStatus
	detail string
	// The session the prompt was queued for; for a run that stays due, the
	// session an attempt at it opened; for one that is left out, the session
	// that is still at work.
	session string
	disable bool // the schedule cannot run as it is: turn it off
	code    int  // the status "지금 실행" answers with when not queued
}

func deferredRun(detail string) *scheduleOutcome {
	return &scheduleOutcome{status: runDeferred, detail: detail, code: http.StatusConflict}
}

// scheduleScopeFailure is the record of a run whose session's Project
// boundary rules could not be verified.
const scheduleScopeFailure = "세션에 Project 경계 규칙을 적용했는지 확인하지 못해 실행하지 못했습니다."

func failedRun(detail string) *scheduleOutcome {
	return &scheduleOutcome{status: runFailed, detail: detail, code: http.StatusConflict}
}

func disabledRun(detail string) *scheduleOutcome {
	return &scheduleOutcome{status: runFailed, detail: detail, disable: true, code: http.StatusConflict}
}

// fire handles one due schedule. It reports false when the run stays due
// and is tried again on a later step.
func (c *scheduler) fire(ctx context.Context, sc schedule, now time.Time) bool {
	due := time.UnixMilli(sc.Next)
	// Nothing is decided while an update holds the Daemon (a release starts
	// its candidate held); a miss is still judged against this start after.
	if c.admission != nil && c.admission.held() {
		c.hold(ctx, sc, scheduleUpdateWait, openedFor(sc))
		return false
	}
	if due.Before(c.started.Add(-scheduleMissAfter)) {
		c.settle(ctx, sc, sc.Next, scheduleOutcome{status: runMissed, detail: "Daemon이 꺼져 있던 동안 실행 시각이 지났습니다."})
		c.abandon(ctx, sc, scheduleRunID(sc.ID, sc.Next), openedFor(sc))
		return true
	}
	if now.Sub(due) > scheduleMissAfter && openedFor(sc) == "" && sc.LastStatus != runDeferred {
		c.settle(ctx, sc, sc.Next, scheduleOutcome{status: runMissed, detail: "절전 또는 지연으로 실행 시각이 지났습니다."})
		return true
	}
	out := c.queue(ctx, sc, scheduleRunID(sc.ID, sc.Next), sc.Next)
	if out.status != runDeferred {
		return true
	}
	opened := cmp.Or(out.session, openedFor(sc))
	if now.Sub(due) > scheduleGiveUp && out.detail != scheduleUpdateWait {
		c.settle(ctx, sc, sc.Next, scheduleOutcome{status: runMissed, detail: fmt.Sprintf("%d분 동안 실행하지 못했습니다. %s", int(scheduleGiveUp/time.Minute), out.detail)})
		c.abandon(ctx, sc, scheduleRunID(sc.ID, sc.Next), opened)
		return true
	}
	c.hold(ctx, sc, out.detail, opened)
	return false
}

// openedFor is the session an earlier attempt at sc's due run opened and
// recorded while the run stayed due, or "".
func openedFor(sc schedule) string {
	if sc.Session == "" && sc.LastStatus == runDeferred && sc.LastAt == sc.Next {
		return sc.LastSession
	}
	return ""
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
// opens it first. Every outcome other than queued or deferred is recorded; a
// deferred one names the session the run opened, if it did.
func (c *scheduler) queue(ctx context.Context, sc schedule, id string, due int64) scheduleOutcome {
	// Automatic scheduled runs pause when personal budget cap (100%) is reached
	// with pauseAutoOnCap enabled; manual "지금 실행" (due == 0) remains allowed.
	if due > 0 && c.s.isAutoBudgetPaused(ctx, sc.Project) {
		return *deferredRun("개인 지출 예산(100%)에 도달해 자동 예약 실행을 일시 중지했습니다.")
	}
	row, out := c.target(ctx, sc)
	if out != nil {
		if out.status != runDeferred {
			c.settle(ctx, sc, due, *out)
		}
		return *out
	}
	recorded := false
	if due > 0 {
		// A drained row is gone but its receipt stays: look at both before
		// a new session is opened for a run that already happened.
		var err error
		if recorded, err = promptQueued(ctx, c.db, id); err != nil {
			return *deferredRun("실행 기록을 읽지 못해 다시 시도합니다.")
		}
	}
	if !recorded {
		if out := c.excused(ctx, sc, due); out != nil {
			if out.status != runDeferred {
				c.settle(ctx, sc, due, *out)
				if due > 0 {
					c.abandon(ctx, sc, id, openedFor(sc))
				}
			}
			return *out
		}
	}
	key, opened := row.Key, ""
	if key == "" && !recorded && due > 0 {
		var wait *scheduleOutcome
		if key, wait = c.reopened(ctx, sc, id); wait != nil {
			return *wait
		}
		opened = key
	}
	if key == "" && !recorded {
		if due > 0 && c.admission != nil {
			// The session opens outside the release gate: Native may take up
			// to scheduleCallLimit, and a release that freezes the Daemon
			// meanwhile is not to be refused for it. The activity is on
			// record first, so a rollback cannot restore the registry over
			// the session; once the Daemon is frozen, nothing opens.
			release, wait := c.admit(ctx)
			if wait != nil {
				return *wait
			}
			release()
		}
		created, err := c.open(ctx, sc, id)
		if err != nil {
			failure := sessionFailure(err)
			c.settle(ctx, sc, due, failure)
			c.abandon(ctx, sc, id, "")
			return failure
		}
		key, opened = created, created
		if due > 0 {
			c.remember(id, created)
		}
	}
	var result scheduleOutcome
	if !recorded && c.s.checkProjectScope(ctx, key) != nil {
		// The session's Project boundary rules, before the run is queued
		// and outside the release gate, like the session a run opens (the
		// check may wait on Native for up to 20 s): a run that cannot be
		// sent fails, and the schedule keeps its next due time (see
		// project_scope.go).
		result = *failedRun(scheduleScopeFailure)
	} else {
		result = c.record(ctx, sc, id, due, key, recorded)
	}
	switch {
	case result.status == runDeferred:
		// Kept for the next attempt, in the schedule's record as well.
		result.session = opened
	case opened != "" && (result.status == runSkipped || result.status == runFailed):
		// Nothing was queued for the session this run opened.
		c.abandon(ctx, sc, id, opened)
	}
	if result.status == runFailed {
		c.settle(ctx, sc, due, result)
	}
	if due > 0 && result.status != runDeferred {
		c.forget(id)
	}
	return result
}

// admit lets a scheduled run change something, the way the release
// admission lets a request (see enter).
func (c *scheduler) admit(ctx context.Context) (release func(), wait *scheduleOutcome) {
	release, err := c.admission.enter(ctx)
	if errors.Is(err, errUpdateHeld) {
		return nil, deferredRun(scheduleUpdateWait)
	}
	if err != nil {
		return nil, deferredRun("실행 기록을 남기지 못해 다시 시도합니다.")
	}
	return release, nil
}

// record writes a run's queue row and record (see commit), for a scheduled
// run under the release gate: never while an update holds the Daemon, and
// only once the activity is on record.
func (c *scheduler) record(ctx context.Context, sc schedule, id string, due int64, key string, recorded bool) scheduleOutcome {
	if due > 0 && c.admission != nil {
		release, wait := c.admit(ctx)
		if wait != nil {
			return *wait
		}
		defer release()
	}
	return c.commit(ctx, sc, id, due, key, recorded)
}

func (c *scheduler) remember(id, key string) {
	c.runMu.Lock()
	defer c.runMu.Unlock()
	if c.opened == nil || len(c.opened) >= scheduleLimit {
		c.opened = map[string]string{}
	}
	c.opened[id] = key
}

func (c *scheduler) forget(id string) {
	c.runMu.Lock()
	defer c.runMu.Unlock()
	delete(c.opened, id)
}

// reopened is the session an earlier attempt at the run id of sc opened, if
// it can still take the run: listed, in the schedule's workspace, opened with
// the schedule's Provider, agent and model. One that the schedule no longer
// fits is deleted while it is empty. One that is not listed and not proved
// gone (a Provider whose list has not loaded) keeps the run waiting.
func (c *scheduler) reopened(ctx context.Context, sc schedule, id string) (string, *scheduleOutcome) {
	c.runMu.Lock()
	key := c.opened[id]
	c.runMu.Unlock()
	if key == "" {
		key = openedFor(sc)
	}
	if key == "" {
		return "", nil
	}
	c.s.mu.Lock()
	row, listed := c.s.sessions[key]
	c.s.mu.Unlock()
	if listed {
		workspace, _, err := c.place(ctx, sc, id)
		if err != nil {
			return "", deferredRun("작업 경로 등록을 확인하고 있습니다.")
		}
		if row.Project == sc.Project && row.Workspace == workspace && row.Provider == sc.Provider && row.Agent == sc.Agent && row.Model == sc.Model {
			return key, nil
		}
		c.forget(id)
		c.discard(ctx, sc, key)
		return "", nil
	}
	workspace, _, err := c.place(ctx, sc, id)
	if err != nil {
		return "", deferredRun("작업 경로 등록을 확인하고 있습니다.")
	}
	probe, cancel := context.WithTimeout(ctx, 8*time.Second)
	gone := c.s.queueOwnerGone(probe, key, sc.Project, workspace)
	cancel()
	if gone {
		c.forget(id)
		return "", nil
	}
	return "", deferredRun("세션 목록을 기다리고 있습니다.")
}

// abandon takes back what a run that is not made has left: the session it
// opened, if it did, and the Worktree it made for that.
func (c *scheduler) abandon(ctx context.Context, sc schedule, id, opened string) {
	if opened != "" {
		c.discard(ctx, sc, opened)
	}
	c.forget(id)
	if sc.Worktree && sc.Session == "" {
		c.s.managedTrees.drop(ctx, id)
	}
}

// discard deletes a session a run opened and then queued nothing for.
func (c *scheduler) discard(ctx context.Context, sc schedule, key string) {
	if c.s.discardSession(ctx, sc.storageScope, key) {
		c.s.note("info", "schedule.discarded", diagEvent{Session: key, Message: "예약이 바뀌어 실행하지 않은 회차가 연 빈 세션을 지웠습니다."})
	}
}

// discardSession deletes a session the Daemon opened for a prompt that was
// then not queued: it would stay behind empty. Only while it still is empty
// and idle, with nothing queued for it; a session used meanwhile is left as it
// is. scope is the store it was opened in.
func (s *State) discardSession(ctx context.Context, scope, key string) bool {
	return s.discardEmpty(ctx, scope, key, "")
}

func (s *State) discardEmpty(ctx context.Context, scope, key, owner string) bool {
	s.mu.Lock()
	row, listed := s.sessions[key]
	p := s.providers[row.Provider]
	ws, inProject := s.projects[row.Project].workspace(row.Workspace)
	s.mu.Unlock()
	if !listed || p == nil || !inProject {
		return false
	}
	lock := s.projectLock(row.Project)
	if lock == nil {
		return false
	}
	if owner != "" {
		// Do not race a user's first submission or another assignment.
		if !lock.TryLock() {
			return false
		}
		defer lock.Unlock()
	} else {
		lock.RLock()
		defer lock.RUnlock()
	}
	if control := s.control(p.ID); control != nil {
		if !control.admission.TryRLock() {
			return false
		}
		defer control.admission.RUnlock()
	}
	s.mu.Lock()
	row, listed = s.sessions[key]
	busy := s.submitting[key] || executing(row.Status) || s.dispatchOpen(key)
	s.mu.Unlock()
	if !listed || busy || row.StorageScope != scope || p.storageScope != scope {
		return false
	}
	if owner != "" && (row.Archived || row.Attention.Permissions+row.Attention.Questions > 0 || openingOwner(row) != owner) {
		return false
	}
	// The Native calls end with the Daemon: a session left behind then is
	// what a schedule opened when the Daemon stopped, as before.
	callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var queued int
	if err := s.registry.db.QueryRowContext(callCtx, "SELECT count(*) FROM prompt_queue WHERE session=?", row.storedKey()).Scan(&queued); err != nil {
		return false
	}
	if queued > 0 {
		if owner != "" {
			s.claimedOpening(callCtx, row)
		}
		return false
	}
	if owner != "" && !s.unusedOpening(callCtx, row) {
		return false
	}
	scoped := p.inWorkspace(row.Project, ws)
	path := scoped.sessionPath(row.Native)
	raw, err := scoped.call(callCtx, http.MethodGet, path+"/message?limit=1&order=desc", nil)
	messages, ok := scoped.unwrap(raw).([]any)
	if err != nil || !ok {
		return false
	}
	if len(messages) > 0 {
		if owner != "" {
			s.claimedOpening(callCtx, row)
		}
		return false
	}
	if _, err = scoped.call(callCtx, http.MethodDelete, path, nil); err != nil {
		noteNativeFailure(err)
		return false
	}
	s.mu.Lock()
	if _, ok := s.sessions[key]; ok {
		s.removeSession(key)
	}
	s.mu.Unlock()
	// The Native session is gone; what was derived from it goes too, even
	// when the Daemon is stopping (as the delete action does).
	purge, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer done()
	binding, _ := promptBinding(scoped, row.Native)
	if err = s.purgeSession(purge, row, binding); err != nil {
		log.Printf("could not remove the stored data of an empty session: %v", err)
	}
	return true
}

// sessionFailure says why a schedule could not open its session, in
// ez-code's words: Native's error text never becomes a record or an event.
func sessionFailure(err error) scheduleOutcome {
	var refusal *requestError
	if errors.As(err, &refusal) {
		return scheduleOutcome{status: runFailed, detail: "새 세션을 만들지 못했습니다. " + refusal.message, code: refusal.status}
	}
	if errors.Is(err, errConfigUntrusted) {
		// Refused by the Daemon; Native was not asked.
		return scheduleOutcome{status: runFailed, detail: "새 세션을 만들지 못했습니다. " + trustSentence(err), code: http.StatusConflict}
	}
	noteNativeFailure(err)
	out := scheduleOutcome{status: runFailed, detail: "Provider가 새 세션을 만들지 못했습니다.", code: http.StatusBadGateway}
	if status := nativeStatus(err); status != 0 {
		out.detail = fmt.Sprintf("Provider가 새 세션을 만들지 못했습니다 (HTTP %d).", status)
	}
	return out
}

// target finds where a run of sc goes: the existing session it names, or a
// zero Session when it opens a new one. It looks in the order and with the
// proof of the schedule's notice (see gone). A target that cannot come back
// turns the schedule off; a folder that is gone fails the run; a target that
// is not ready yet leaves the run due.
func (c *scheduler) target(ctx context.Context, sc schedule) (Session, *scheduleOutcome) {
	s := c.s
	switch code, unsure := c.placeGone(ctx, sc); {
	case unsure:
		return Session{}, deferredRun("작업 경로 등록을 확인하고 있습니다.")
	case code == goneUnregistered:
		return Session{}, disabledRun("프로젝트 또는 작업 경로의 등록이 해제되어 예약을 껐습니다.")
	case code == goneStorage:
		return Session{}, disabledRun(scheduleNoticeMessages[goneStorage])
	case code == goneProvider:
		return Session{}, disabledRun("Provider가 더 이상 등록되어 있지 않아 예약을 껐습니다.")
	case code == goneFolder:
		return Session{}, failedRun("작업 경로 폴더를 찾을 수 없어 실행하지 못했습니다.")
	}
	providerID := scheduleProvider(sc)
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
	row, code, unsure := c.sessionGone(ctx, sc, nil)
	switch {
	case unsure:
		return Session{}, deferredRun("세션 목록을 기다리고 있습니다.")
	case code == goneStorage:
		return Session{}, disabledRun(scheduleNoticeMessages[goneStorage])
	case code == goneSession:
		return Session{}, disabledRun("대상 세션이 삭제되어 예약을 껐습니다.")
	case code == goneMoved:
		return Session{}, disabledRun("대상 세션의 작업 경로가 바뀌어 예약을 껐습니다.")
	}
	return row, nil
}

// What of a schedule's target can be gone, in the order gone and target look.
const (
	goneUnregistered = "unregistered"
	goneStorage      = "storage"
	goneProvider     = "provider"
	goneFolder       = "missing"
	goneSession      = "deleted"
	goneMoved        = "moved"
	goneTask         = "task"
)

// scheduleNotice says that a schedule's target is gone (see review). Code is
// one of the gone codes; Message says it in the user's words.
type scheduleNotice struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

var scheduleNoticeMessages = map[string]string{
	goneUnregistered: "작업 경로의 등록이 해제되었습니다.",
	goneProvider:     "Provider가 삭제되었습니다.",
	goneStorage:      "세션 저장소가 변경되었습니다. 원래 저장소로 돌아가거나 대상을 다시 지정하세요.",
	goneFolder:       "작업 경로 폴더를 찾을 수 없습니다.",
	goneSession:      "대상 세션이 삭제되었습니다.",
	goneMoved:        "대상 세션의 작업 경로가 바뀌었습니다.",
	goneTask:         "맡길 작업이 삭제되었습니다.",
}

// scheduleProvider is the Provider a run of sc uses: its session's, or the
// one it opens a new session with.
func scheduleProvider(sc schedule) string {
	if sc.Session != "" {
		id, _, _ := strings.Cut(sc.Session, "~")
		return id
	}
	return sc.Provider
}

// placeGone is what of the place sc runs in is proved gone: the workspace's
// registration, the Provider, or the workspace's folder, in that order; ""
// when all are there. unsure: State does not list the workspace and the
// registry does not say that it is gone.
func (c *scheduler) placeGone(ctx context.Context, sc schedule) (code string, unsure bool) {
	s := c.s
	s.mu.Lock()
	ws, registered := s.projects[sc.Project].workspace(sc.Workspace)
	s.mu.Unlock()
	if !registered {
		// State mirrors the registry; the registry itself must say the
		// workspace is gone.
		var listed int
		err := c.db.QueryRowContext(ctx, "SELECT 1 FROM workspaces WHERE id=? AND project=?", sc.Workspace, sc.Project).Scan(&listed)
		if errors.Is(err, sql.ErrNoRows) {
			return goneUnregistered, false
		}
		return "", true
	}
	s.mu.Lock()
	p := s.providers[scheduleProvider(sc)]
	s.mu.Unlock()
	if p != nil && p.storageScope != sc.storageScope {
		return goneStorage, false
	}
	if s.control(scheduleProvider(sc)) == nil {
		return goneProvider, false
	}
	// Only a folder that does not exist: one that cannot be read is there.
	if _, err := os.Stat(ws.Directory); errors.Is(err, os.ErrNotExist) {
		return goneFolder, false
	}
	return "", false
}

// sessionGone is whether the session sc targets is proved deleted, or has
// moved out of the schedule's workspace; row is the session when State lists
// it. unsure: State does not list it and Native did not say that it is gone
// (a list that has not loaded, a Provider that is not running). known holds
// sessions proved deleted before, which are not asked about again (nil asks).
func (c *scheduler) sessionGone(ctx context.Context, sc schedule, known map[string]bool) (row Session, code string, unsure bool) {
	s := c.s
	s.mu.Lock()
	row, loaded := s.sessions[sc.Session]
	p := s.providers[scheduleProvider(sc)]
	s.mu.Unlock()
	if loaded {
		if row.StorageScope != sc.storageScope {
			return row, goneStorage, false
		}
		if row.Project != sc.Project || row.Workspace != sc.Workspace {
			return row, goneMoved, false
		}
		return row, "", false
	}
	if known[sc.Session] {
		return Session{}, goneSession, false
	}
	if p == nil {
		return Session{}, "", true
	}
	// A session missing from State proves nothing (see queueOwnerGone).
	probe, cancel := context.WithTimeout(ctx, 8*time.Second)
	gone := s.queueOwnerGone(probe, sc.Session, sc.Project, sc.Workspace)
	cancel()
	if !gone {
		return Session{}, "", true
	}
	return Session{}, goneSession, false
}

// ---- notices ----

// scheduleWatchEvery is how often watch looks again when nothing asks it to:
// for a folder that was removed or put back, and a session list that loaded.
const scheduleWatchEvery = 30 * time.Second

// watch keeps the schedules' notices up to date (see review): at the start,
// whenever a session, a project or a Provider changes or a schedule is saved
// or deleted (lookAgain), and every scheduleWatchEvery. It runs beside the
// loop that runs them, so that asking Native about a session never holds a
// due run back.
func (c *scheduler) watch(ctx context.Context) {
	for {
		c.review(ctx)
		timer := time.NewTimer(scheduleWatchEvery)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-c.again:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// lookAgain asks watch to look at the notices again. It never blocks: State
// calls it as it sends an event, with State.mu held.
func (c *scheduler) lookAgain() {
	if c == nil {
		return
	}
	select {
	case c.again <- struct{}{}:
	default:
	}
}

// review finds every schedule whose target is gone, on or off, so that the
// user hears of it before its next due time rather than from a run that
// failed; a run that finds the same records it as it always did (target).
// Only proof counts (placeGone, sessionGone): a list that has not loaded or a
// Provider that is not running says nothing. The browsers are told when the
// notices change. The notices are not stored: a Daemon that starts finds
// them again.
func (c *scheduler) review(ctx context.Context) {
	c.runMu.Lock()
	noticed := c.noticed
	known := maps.Clone(c.deleted)
	c.runMu.Unlock()
	rows, err := c.read(ctx, "ORDER BY created,id")
	if err != nil {
		return
	}
	found := map[string]scheduleNotice{}
	deleted := map[string]bool{}
	for _, sc := range rows {
		if ctx.Err() != nil {
			return
		}
		code, unsure := c.placeGone(ctx, sc)
		if code == "" && !unsure && sc.Session != "" {
			_, code, _ = c.sessionGone(ctx, sc, known)
			if code == goneSession {
				deleted[sc.Session] = true
			}
		}
		if code == "" && !unsure && sc.Task != "" {
			if _, err := c.task(ctx, sc); errors.Is(err, tasks.ErrNotFound) {
				code = goneTask
			}
		}
		if code != "" {
			found[sc.ID] = scheduleNotice{Code: code, Message: scheduleNoticeMessages[code]}
		}
	}
	c.runMu.Lock()
	if noticed != c.noticed {
		// A schedule changed meanwhile; the look it asked for follows.
		c.runMu.Unlock()
		return
	}
	changed := !maps.Equal(c.notices, found)
	c.notices, c.deleted = found, deleted
	c.runMu.Unlock()
	if changed {
		c.announce(len(found))
	}
}

// announce tells the browsers that the notices changed; they read them with
// the schedules (GET /api/schedules).
func (c *scheduler) announce(count int) {
	c.s.mu.Lock()
	c.s.emit("", "schedules", obj{"attention": count})
	c.s.mu.Unlock()
}

// scheduleChanged is called once schedule id was saved or deleted: its
// notice goes at once when it was deleted or points elsewhere now (moved),
// and the notices are looked at again.
func (c *scheduler) scheduleChanged(id string, moved bool) {
	c.runMu.Lock()
	c.noticed++
	_, had := c.notices[id]
	if moved {
		delete(c.notices, id)
	}
	count := len(c.notices)
	c.runMu.Unlock()
	if had && moved {
		c.announce(count)
	}
	c.lookAgain()
}

// noticeOf is schedule id's notice, or nil.
func (c *scheduler) noticeOf(id string) *scheduleNotice {
	c.runMu.Lock()
	defer c.runMu.Unlock()
	if n, ok := c.notices[id]; ok {
		return &n
	}
	return nil
}

// commit writes the queue row and the schedule's record in one transaction.
// A scheduled run (due > 0) also moves the schedule to its next due time,
// and only if it is still due at due: an edit or a delete meanwhile wins.
// recorded means the run is queued or delivered already; it is not queued
// again.
func (c *scheduler) commit(ctx context.Context, sc schedule, id string, due int64, key string, recorded bool) scheduleOutcome {
	s := c.s
	retry := *deferredRun("실행 기록을 남기지 못해 다시 시도합니다.")
	workspace, links, err := c.place(ctx, sc, id)
	if err != nil {
		return retry
	}
	of := "" // whose task it is
	if sc.Task != "" {
		if of, err = c.s.tasks.place(ctx, sc.Project); err != nil {
			return retry
		}
	}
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
		return scheduleOutcome{status: runSkipped, detail: "예약을 찾을 수 없습니다.", code: http.StatusNotFound}
	}
	if err != nil {
		return retry
	}
	if due > 0 && (!fresh.Enabled || fresh.Next != due) {
		return scheduleOutcome{status: runSkipped}
	}
	if fresh.Project != sc.Project || fresh.Workspace != sc.Workspace || fresh.Session != sc.Session ||
		fresh.storageScope != sc.storageScope || fresh.Provider != sc.Provider || fresh.Agent != sc.Agent || fresh.Model != sc.Model ||
		fresh.Variant != sc.Variant || fresh.Worktree != sc.Worktree || fresh.Task != sc.Task {
		// Pointed elsewhere since the run began: the edit wins, and a run
		// still due goes where the schedule points now.
		return scheduleOutcome{status: runSkipped, detail: "예약의 대상이 바뀌었습니다. 다시 실행하세요.", code: http.StatusConflict}
	}
	if !recorded {
		if recorded, err = promptQueued(ctx, tx, id); err != nil {
			return retry
		}
	}
	inserted := !recorded
	s.mu.Lock()
	row, listed := s.sessions[key]
	p := s.providers[row.Provider]
	s.mu.Unlock()
	if inserted {
		if !listed || p == nil || row.StorageScope != sc.storageScope || row.Project != sc.Project || row.Workspace != workspace {
			return *deferredRun("세션 목록을 기다리고 있습니다.")
		}
		// The text as it is now: an edit made since the run began wins.
		if sc.Task != "" {
			err = s.tasks.handOver(ctx, tx, of, sc.Task, tasks.Actor{Kind: tasks.App}, id, row, p, fresh.Text, links...)
		} else {
			err = queuePrompt(ctx, tx, queueItem{ID: id, Session: row.storedKey(), Project: row.Project, Workspace: row.Workspace, Epoch: p.epoch, Generation: s.generation, Text: fresh.Text})
		}
		if err != nil {
			return refusedRun(err, retry)
		}
	}
	now := c.now()
	next, enabled, at := fresh.Next, fresh.Enabled, now.UnixMilli()
	if due > 0 {
		ref := now
		if dueTime := time.UnixMilli(due); dueTime.After(ref) {
			ref = dueTime
		}
		fresh.Runs++
		next, enabled = c.following(fresh, ref)
		at = due
	}
	if key != "" {
		fresh.LastSession, fresh.ran = key, storedKey(sc.storageScope, key)
	}
	old, other := fresh.dueColumns(next)
	_, err = tx.Exec("UPDATE prompt_schedules SET next=?,due=?,enabled=?,runs=?,last_at=?,last_status='queued',last_detail='',last_session=?,ran=? WHERE id=?",
		old, other, enabled, fresh.Runs, at, fresh.LastSession, fresh.ran, sc.ID)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		return retry
	}
	if inserted {
		s.notifyQueue()
		if sc.Task != "" {
			s.tasks.changed(of)
		}
		s.note("info", "schedule.fired", diagEvent{Session: key, Message: "예약한 프롬프트를 대기열에 넣었습니다. (예약 " + sc.ID + ")"})
	}
	return scheduleOutcome{status: runQueued, session: key}
}

// following is the due time after now for a schedule that just ran or was
// passed over, and whether there is one: a once schedule is done, and so is one
// that made its last run or is past its last day.
func (c *scheduler) following(sc schedule, now time.Time) (int64, bool) {
	var next time.Time
	switch {
	case sc.Repeat == repeatOnce, sc.MaxRuns > 0 && sc.Runs >= sc.MaxRuns:
		return 0, false
	case sc.Repeat == repeatInterval:
		next = nextInterval(sc.At, sc.Every, now)
	default:
		next = nextRun(sc.Repeat, sc.Days, sc.Minute, now, c.loc)
	}
	if next.IsZero() || sc.Until != "" && next.In(c.loc).Format(time.DateOnly) > sc.Until {
		return 0, false
	}
	return next.UnixMilli(), true
}

// settle records a run that did not reach the queue (missed, passed, ended or
// failed). A scheduled run moves the schedule on to its next due time; disable
// turns it off. "지금 실행" (due 0) leaves the due time as it is.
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
		ref := now
		if dueTime := time.UnixMilli(due); dueTime.After(ref) {
			ref = dueTime
		}
		next, enabled := c.following(sc, ref)
		if out.disable {
			next, enabled = 0, false
		}
		old, other := sc.dueColumns(next)
		_, err = c.db.ExecContext(ctx, "UPDATE prompt_schedules SET next=?,due=?,enabled=?,last_at=?,last_status=?,last_detail=?,last_session=? WHERE id=? AND enabled=1 AND "+scheduleDue+"=?",
			old, other, enabled, at, out.status, out.detail, out.session, sc.ID, due)
	case out.disable:
		_, err = c.db.ExecContext(ctx, "UPDATE prompt_schedules SET next=0,due=0,enabled=0,last_at=?,last_status=?,last_detail=?,last_session=? WHERE id=?", at, out.status, out.detail, out.session, sc.ID)
	default:
		_, err = c.db.ExecContext(ctx, "UPDATE prompt_schedules SET last_at=?,last_status=?,last_detail=?,last_session=? WHERE id=?", at, out.status, out.detail, out.session, sc.ID)
	}
	if err != nil {
		return
	}
	code, message := "schedule.failed", "예약을 실행하지 못했습니다. "
	switch out.status {
	case runMissed:
		code, message = "schedule.missed", "예약한 실행을 건너뛰었습니다. "
	case runPassed, runEnded:
		return // as it is meant to be: the schedule itself says so
	}
	c.s.note("warn", code, diagEvent{Session: sc.Session, Message: message + out.detail + " (예약 " + sc.ID + ")"})
}

// hold leaves a due run due for a later step and says why, once. session is
// the session an attempt at it opened, kept for the next one (openedFor).
func (c *scheduler) hold(ctx context.Context, sc schedule, detail, session string) {
	if sc.LastStatus == runDeferred && sc.LastDetail == detail && sc.LastAt == sc.Next && sc.LastSession == session {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, _ = c.db.ExecContext(ctx, "UPDATE prompt_schedules SET last_at=?,last_status='deferred',last_detail=?,last_session=? WHERE id=? AND enabled=1 AND "+scheduleDue+"=?",
		sc.Next, detail, session, sc.ID, sc.Next)
}

// scheduleSessionTitle names the session a schedule opens: the schedule's
// title, or the start of its text the way a first prompt names a session,
// within the 240 bytes the session route accepts. A name is checked against
// that when it is saved; only one saved before v0.9.1, when the limit was
// 240 characters, is still cut here.
func scheduleSessionTitle(sc schedule) string {
	title := strings.TrimSpace(sc.Title)
	if title == "" {
		title = firstPromptTitle(sc.Text)
	}
	return cutTitle(title)
}

// scheduleDay reports whether a repeating schedule runs on weekday wd.
func scheduleDay(repeat scheduleRepeat, days int, wd time.Weekday) bool {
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
func nextRun(repeat scheduleRepeat, days, minute int, after time.Time, loc *time.Location) time.Time {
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

// nextInterval is the first run of an interval schedule after after: its first
// one, or that and so many times its minutes. What a run took, or one that was
// missed, does not move the ones that follow.
func nextInterval(first int64, every int, after time.Time) time.Time {
	step := int64(every) * time.Minute.Milliseconds()
	if step <= 0 {
		return time.Time{}
	}
	if behind := after.UnixMilli() - first; behind >= 0 {
		first += (behind/step + 1) * step
	}
	return time.UnixMilli(first)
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
	mux.HandleFunc("GET /api/calendar", c.calendar)
	mux.HandleFunc("POST /api/schedules", c.create)
	mux.HandleFunc("PATCH /api/schedules/{id}", c.update)
	mux.HandleFunc("DELETE /api/schedules/{id}", c.remove)
	mux.HandleFunc("POST /api/schedules/{id}/run", c.runNow)
	c.resumeRoutes(mux)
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

type scheduleList struct {
	Timezone  string     `json:"timezone"` // an IANA name, "" when the host does not say
	Offset    int        `json:"offset"`   // now, in minutes east of UTC
	Now       int64      `json:"now"`
	Schedules []schedule `json:"schedules"`
}

// show adds to a schedule what the API tells of it and its row does not hold:
// its notice, and the session that its last message went to when its last
// result has none. A run that was missed, left out or failed takes nothing away
// from the work of the one before.
func (c *scheduler) show(sc *schedule) {
	sc.Attention = c.noticeOf(sc.ID)
	if sc.LastSession != "" || sc.ran == "" {
		return
	}
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	if key, active := c.s.activeKey(sc.ran); active {
		sc.LastSession = key
	}
}

// list answers with every schedule as show has it, and the Daemon's time
// zone and clock: times of day are the Daemon's, due times are instants.
func (c *scheduler) list(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	rows, err := c.read(r.Context(), "ORDER BY created,id")
	if err != nil {
		http.Error(w, "예약을 읽지 못했습니다.", 500)
		return
	}
	for i := range rows {
		c.show(&rows[i])
	}
	now := c.now()
	_, offset := now.In(c.loc).Zone()
	writeJSON(w, scheduleList{c.zone, offset / 60, now.UnixMilli(), rows})
}

type scheduleInput struct {
	Project, Workspace, Session, Provider, Agent, Model, Variant, Title, Text, Task, Until, Preset *string

	Repeat                       *scheduleRepeat
	Days, Minute, Every, MaxRuns *int
	At                           *int64
	Enabled, Worktree            *bool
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
	text(&sc.Variant, in.Variant, &target)
	text(&sc.Task, in.Task, &target)
	text(&sc.Preset, in.Preset, &target)
	var unused bool
	text(&sc.Title, in.Title, &unused)
	text(&sc.Text, in.Text, &unused)
	if in.Repeat != nil && *in.Repeat != sc.Repeat {
		sc.Repeat = *in.Repeat
		timing = true
	}
	text(&sc.Until, in.Until, &timing)
	number(&sc.Days, in.Days)
	number(&sc.Minute, in.Minute)
	number(&sc.Every, in.Every)
	number(&sc.MaxRuns, in.MaxRuns)
	if in.At != nil && *in.At != sc.At {
		sc.At = *in.At
		timing = true
	}
	flag := func(dst *bool, src *bool, changed *bool) {
		if src != nil && *src != *dst {
			*dst = *src
			*changed = true
		}
	}
	flag(&sc.Worktree, in.Worktree, &target)
	flag(&sc.Enabled, in.Enabled, &timing)
	return target, timing
}

// check validates a schedule as it is about to be stored, fills in the
// project's defaults for a new session's Provider, model and agent, and sets
// the next due time. The Provider's catalog is consulted when the target
// changed (it needs a running Provider); the session when the target changed
// or the schedule is being turned on. On success the target project stays
// read-locked until unlock is called, so an unregister cannot slip in before
// the row is written.
func (c *scheduler) check(ctx context.Context, sc *schedule, target, timing bool, now time.Time) (unlock func(), refusal *requestError) {
	s := c.s
	sc.Title = strings.TrimSpace(sc.Title)
	if len(sc.Title) > scheduleTitleBytes {
		return nil, refuse(400, scheduleTitleTooLong)
	}
	if strings.ContainsFunc(sc.Title, unicode.IsControl) {
		return nil, refuse(400, "예약 이름은 한 줄로 입력하세요.")
	}
	if sc.Task == "" && strings.TrimSpace(sc.Text) == "" || len(sc.Text) > scheduleTextBytes {
		return nil, refuse(400, "예약할 메시지 길이를 확인하세요.")
	}
	switch sc.Repeat {
	case repeatOnce:
		sc.Days, sc.Minute, sc.Every, sc.MaxRuns, sc.Until = 0, 0, 0, 0, ""
		if sc.At <= 0 || sc.At > now.AddDate(10, 0, 0).UnixMilli() {
			return nil, refuse(400, "실행 시각을 확인하세요.")
		}
		if sc.Enabled && timing && sc.At <= now.UnixMilli() {
			return nil, refuse(400, "실행 시각이 이미 지났습니다. 앞으로의 시각을 고르세요.")
		}
	case repeatInterval:
		sc.Days, sc.Minute = 0, 0
		if sc.Every < scheduleEveryMin || sc.Every > scheduleEveryMax {
			return nil, refuse(400, "실행 간격은 5분부터 7일까지 정할 수 있습니다.")
		}
		if sc.At <= 0 {
			sc.At = now.Add(time.Duration(sc.Every) * time.Minute).UnixMilli()
		}
		if sc.At > now.AddDate(10, 0, 0).UnixMilli() {
			return nil, refuse(400, "실행 시각을 확인하세요.")
		}
	case repeatDaily, repeatWeekdays, repeatWeekly:
		sc.At, sc.Every = 0, 0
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
	if _, err := time.Parse(time.DateOnly, sc.Until); err != nil && sc.Until != "" {
		return nil, refuse(400, "종료일을 확인하세요.")
	}
	if sc.MaxRuns < 0 || sc.MaxRuns > scheduleRunsMax {
		return nil, refuse(400, fmt.Sprintf("최대 횟수는 %d번까지 정할 수 있습니다.", scheduleRunsMax))
	}
	if sc.Enabled && sc.MaxRuns > 0 && sc.Runs >= sc.MaxRuns {
		return nil, refuse(400, fmt.Sprintf("이미 %d번 실행했습니다. 최대 횟수를 더 크게 정하세요.", sc.Runs))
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
		if sc.Provider != "" || sc.Agent != "" || sc.Model != "" || sc.Variant != "" || sc.Worktree || sc.Preset != "" {
			return fail(400, "대상 세션과 새 세션 설정을 함께 지정할 수 없습니다.")
		}
		if target || (sc.Enabled && timing) {
			if !loaded {
				return fail(400, "예약할 세션을 찾을 수 없습니다.")
			}
			if !target && row.StorageScope != sc.storageScope {
				return fail(409, scheduleNoticeMessages[goneStorage])
			}
			if row.Project != sc.Project || row.Workspace != sc.Workspace {
				return fail(400, "세션의 프로젝트와 작업 경로를 확인하세요.")
			}
			if target {
				sc.storageScope = row.StorageScope
			}
			if row.ReadOnlyReview {
				return fail(400, "읽기 전용 리뷰 세션에는 예약할 수 없습니다.")
			}
			// The screen does not offer these; a request that names one
			// anyway is refused the same way.
			if row.Archived {
				return fail(400, "보관된 세션에는 예약할 수 없습니다. 먼저 복원하세요.")
			}
			if row.ParentNative != "" {
				return fail(400, "하위 에이전트 세션에는 예약할 수 없습니다.")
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
				sc.storageScope = p.storageScope
			}
			if !catalogLoaded(choices) {
				return fail(409, "Provider가 실행 중이어야 모델과 Agent 모드를 확인할 수 있습니다. Provider를 시작한 뒤 다시 시도하세요.")
			}
			if !slices.Contains(choices.agents, sc.Agent) || !slices.Contains(choices.models, sc.Model) {
				return fail(400, "사용 가능한 모델과 Agent 모드를 다시 선택하세요.")
			}
			if sc.Variant != "" && !slices.Contains(choices.variants[sc.Model], sc.Variant) {
				return fail(400, "선택한 모델에서 쓸 수 있는 Variant를 다시 선택하세요.")
			}
			if _, err := s.presetRole(ctx, sc.Preset); err != nil {
				return fail(409, err.Error())
			}
		}
	}
	if sc.Task != "" {
		if refusal := c.checkTask(ctx, sc, target); refusal != nil {
			return fail(refusal.status, refusal.message)
		}
	}
	switch {
	case !sc.Enabled:
		sc.Next = 0
	case sc.Repeat == repeatOnce && (timing || sc.Next == 0):
		sc.Next = sc.At
	case timing || sc.Next == 0:
		if sc.Next, ok = c.following(*sc, now); !ok {
			return fail(400, "종료일까지 실행할 시각이 없습니다. 종료일을 늦추세요.")
		}
	}
	return lock.RUnlocker(), nil
}

// scheduleSet are the columns that a request sets, in the order of values.
var scheduleSet = []string{"project", "workspace", "session", "provider", "agent", "model", "variant", "title", "text", "note", "task", "worktree",
	"repeat", "days", "minute", "at", "every", "max_runs", "runs", "until", "preset", "enabled", "next", "due", "updated", "storage_scope"}

func (sc schedule) values() []any {
	text, note := sc.Text, ""
	if sc.Task != "" {
		text, note = sc.told, sc.Text // an older version sends the text as it is
	}
	next, due := sc.dueColumns(sc.Next)
	return []any{sc.Project, sc.Workspace, sc.Session, sc.Provider, sc.Agent, sc.Model, sc.Variant, sc.Title, text, note, sc.Task, sc.Worktree,
		sc.Repeat, sc.Days, sc.Minute, sc.At, sc.Every, sc.MaxRuns, sc.Runs, sc.Until, sc.Preset, sc.Enabled, next, due, sc.Updated, sc.storageScope}
}

// addSchedule stores a new schedule that check let pass, with scheduler.mu held.
func addSchedule(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, sc schedule) *requestError {
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM prompt_schedules").Scan(&count); err != nil {
		return refuse(http.StatusInternalServerError, "예약을 저장하지 못했습니다.")
	}
	if count >= scheduleLimit {
		return refuse(http.StatusConflict, fmt.Sprintf("예약은 %d개까지 만들 수 있습니다.", scheduleLimit))
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO prompt_schedules(id,created,"+strings.Join(scheduleSet, ",")+") VALUES(?,?"+strings.Repeat(",?", len(scheduleSet))+")",
		append([]any{sc.ID, sc.Created}, sc.values()...)...); err != nil {
		return refuse(http.StatusInternalServerError, "예약을 저장하지 못했습니다.")
	}
	return nil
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
	unlock, refusal := c.check(r.Context(), &sc, true, true, now)
	if refusal != nil {
		http.Error(w, refusal.message, refusal.status)
		return
	}
	defer unlock()
	if refusal := addSchedule(r.Context(), c.db, sc); refusal != nil {
		http.Error(w, refusal.message, refusal.status)
		return
	}
	c.poke()
	c.scheduleChanged(sc.ID, true)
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
		if sc.MaxRuns > 0 && sc.Runs >= sc.MaxRuns {
			sc.Runs = 0 // it made them all: again from the start
		}
	}
	now := c.now()
	unlock, refusal := c.check(r.Context(), &sc, target, timing, now)
	if refusal != nil {
		http.Error(w, refusal.message, refusal.status)
		return
	}
	defer unlock()
	sc.Updated = now.UnixMilli()
	res, err := c.db.ExecContext(r.Context(), "UPDATE prompt_schedules SET "+strings.Join(scheduleSet, "=?,")+"=? WHERE id=?", append(sc.values(), sc.ID)...)
	if err != nil {
		http.Error(w, "예약을 저장하지 못했습니다.", 500)
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		http.Error(w, "예약을 찾을 수 없습니다.", 404)
		return
	}
	c.poke()
	// A notice stays with a schedule that still points where it did.
	c.scheduleChanged(sc.ID, target)
	c.show(&sc)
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
	c.scheduleChanged(id, true)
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
	limit := scheduleCallLimit
	if sc.Worktree {
		limit = assignTimeLimit
	}
	ctx, cancel := context.WithTimeout(c.s.lifetime, limit+10*time.Second)
	defer cancel()
	out := c.queue(ctx, sc, token()[:32], 0)
	if out.status != runQueued {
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
	c.show(&fresh)
	writeJSON(w, obj{"schedule": fresh, "session": out.session})
}
