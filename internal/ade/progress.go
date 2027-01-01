package ade

import (
	"cmp"
	"context"
	"encoding/json"
	"iter"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"ez-code/internal/commands"
	"ez-code/internal/progress"
)

// How often browsers hear, for one session, of changes nobody waits for, in
// ms. What the user waits for (an answer is needed, the work ended, the plan
// moved on) is sent at once.
const (
	progressDetailEvery = 1000  // the tool it is at, counts
	progressSignalEvery = 15000 // only the time of its last sign
)

// progressStopTime is how long, in ms, a run that belongs to stopped work may
// take to end before it is shown as work. On a busy machine the end of a run
// arrives many seconds after the Provider has said that it stops it.
const progressStopTime = 15_000

// progressListLag is how long, in ms, a Provider may go on listing a session as
// active after it told the end of its run. OpenCode takes it from the list when
// all that belongs to the run is over, the command of a stopped agent too. That
// has taken more than 8 s on a busy machine. A new run is told by the stream, so
// the list only counts sooner when the stream could have missed that.
const progressListLag = 30_000

// progressLookLimit bounds how long a planned look is put off, so that a clock
// set back does not stop the updates for as long.
const progressLookLimit = 30 * time.Second

// sessionProgress is what the Daemon knows of the work in one session. It is
// guarded by State.mu, and kept while the session drops out of the lists.
type sessionProgress struct {
	tracker *progress.Tracker
	seen    int64 // end of the latest run the user has looked at
	// cut: its run ended with the Provider process, which the row does not
	// say while no new process answers.
	cut bool
	// stopped: the user ended this work. An agent it had sent out still
	// brings back that it was stopped, which begins the session again; that
	// run is stopped as well and shown as work only when it does not end.
	stopped  bool
	again    int64            // when that run began or was told to stop; 0: none since the last prompt
	stopping int              // requests to stop it that wait for their answer
	shown    progress.Summary // as the browsers have it
	sent     int64            // when they got it
	due      int64            // time of the next planned look; 0: none
	timer    *time.Timer
	held     int64 // when the preparation failed that the user was told of
	over     int64 // when the stream told the end of its run; 0: one began since
	stored   storedProgress
}

// storedProgress is what outlives the Daemon (table session_progress).
type storedProgress struct {
	seen int64
	run  string // progress.Saved as JSON
}

type progressEvent struct {
	Key     string           `json:"key"`
	Summary progress.Summary `json:"summary"`
}

// progressView is all of a session's work, for its own screen.
type progressView struct {
	Summary progress.Summary `json:"summary"`
	progress.Detail
}

// progressOf returns what is known of a session's work. Of a session met for
// the first time everything before that moment counts as seen: only what ends
// from then on is news.
func (s *State) progressOf(row Session, met int64) *sessionProgress {
	r := s.progress[row.Key]
	if r == nil {
		// To a browser, a session it has no summary of is one at rest.
		r = &sessionProgress{tracker: progress.New(""), seen: met - 1, shown: progress.Summary{State: progress.Idle}}
		if s.progress == nil {
			s.progress = map[string]*sessionProgress{}
		}
		s.progress[row.Key] = r
	}
	if ws, ok := s.projects[row.Project].workspace(row.Workspace); ok {
		r.tracker.In(ws.Directory)
	}
	return r
}

// above lists the sessions a session works for as an agent, its parent first.
// None of another Project: nothing is told across that boundary.
func (s *State) above(row Session) iter.Seq[Session] {
	return func(yield func(Session) bool) {
		for range 16 { // no agent is that deep; a circle ends here
			parent, ok := s.sessions[row.Provider+"~"+row.ParentNative]
			if row.ParentNative == "" || !ok || parent.Project != row.Project || !yield(parent) {
				return
			}
			row = parent
		}
	}
}

// observeProgressEvent takes in a Native event of a session. It reports
// whether there is something new to show, which the caller does once the
// session's row is up to date (showProgress). Text arrives many times a
// second and mostly says no more than that the session is alive.
func (s *State) observeProgressEvent(ctx context.Context, p *Provider, row Session, typ string, data, event obj) bool {
	now := time.Now().UnixMilli()
	// A run can fail before the Daemon has read that it began.
	at := min(eventTimestampMs(event, now), now)
	if !progress.Signals(typ) {
		// Though no sign of work, it can say that what an agent brought back
		// waits for the session.
		if r := s.progress[row.Key]; r != nil {
			r.tracker.Apply(typ, data, at)
		}
		return false
	}
	r := s.progressOf(row, at)
	if typ == "session.execution.started" {
		r.cut, r.again, r.over = false, 0, 0
		if r.stopped = r.stopped && !s.submitting[row.Key] && r.tracker.Woken(at); r.stopped {
			r.again = now
			r.stopping++
			r.tracker.Skip(at)
			go s.stopAgain(ctx, p, row, r)
			return false
		}
	}
	// Don't let an in-flight list close a run mid-call. The active
	// sessions and outcomes in that refresh are two separate reads.
	switch typ {
	case "session.tool.called", "session.tool.success", "session.tool.failed", "experimental.job.updated":
		s.markNativeChange(row.Provider, row.Workspace, row.Native)
		// Nor let it start an agent again that has just ended.
		if info := object(data["info"]); info["status"] != "running" && nativeID(info["childSessionID"]) {
			s.markNativeChange(row.Provider, row.Workspace, str(info["childSessionID"]))
		}
	case "session.execution.succeeded", "session.execution.failed", "session.execution.interrupted":
		r.over = now
	}
	changed := r.tracker.Apply(typ, data, at)
	s.limitHit(typ, r)
	if !changed {
		s.lookAgain(row.Key, r, r.sent+progressSignalEvery, now)
	}
	s.heardAbove(row, now)
	return changed
}

// heardAbove tells the sessions this one works for that it is alive.
func (s *State) heardAbove(row Session, now int64) {
	for parent := range s.above(row) {
		if r := s.progress[parent.Key]; r != nil {
			r.tracker.Heard(now)
			s.lookAgain(parent.Key, r, r.sent+progressSignalEvery, now)
		}
	}
}

// heardProgress notes a sign of the work that is no event of the stream: a
// running command wrote something.
func (s *State) heardProgress(key string) {
	row, now := s.sessions[key], time.Now().UnixMilli()
	if r := s.progress[key]; r != nil && row.Key != "" {
		r.tracker.Heard(now)
		s.lookAgain(key, r, r.sent+progressSignalEvery, now)
		s.heardAbove(row, now)
	}
}

// endedAs tells how a session ended that a list read since the time given still
// names as active, or "" when it works. The stream would have told of a new run,
// if it has no gap since.
func (s *State) endedAs(p *Provider, listed obj, since int64) (status string) {
	over, row := int64(0), s.sessions[p.ID+"~"+str(listed["id"])]
	if executing(row.Status) {
		return ""
	}
	if r := s.progress[row.Key]; r != nil && r.over != 0 {
		status, over = row.Status, r.over
	} else if r = s.progress[p.ID+"~"+str(listed["parentID"])]; r != nil {
		// Nothing was heard of the session before it had a row. The one that sent
		// it out as an agent knows.
		status, over = r.tracker.AgentEnded(str(listed["id"]))
	}
	if c := s.controls[p.ID]; since-over >= progressListLag || c != nil && over <= c.connected {
		return ""
	}
	return status
}

// observeProgressRow takes in the status a list read gave a session, before
// the row is sent.
func (s *State) observeProgressRow(row Session) {
	r, now := s.progress[row.Key], time.Now().UnixMilli()
	switch {
	case executing(row.Status):
		// The end of the run it is at is news. On a busy computer that can be
		// before now, and the stream is yet to tell of it.
		r = s.progressOf(row, 1)
		r.cut = false
		// A list can beat the start of a run caused by a stopped
		// agent returning. Opening it here would discard the agents,
		// lose the interruption and report a completion on the next
		// idle list. Let the start event identify and interrupt it.
		if r.stopped && r.tracker.Woken(now) {
			if r.again == 0 {
				r.again = now
			}
			return
		}
	case r == nil:
		return
	case row.Cut:
		r.tracker.Cut(now)
		return
	}
	r.tracker.Observe(row.Status, now)
}

// observeProgressChange follows the other events the browsers get: what they
// tell of a session changes its summary too.
func (s *State) observeProgressChange(key, kind string, data any) {
	switch kind {
	case "session":
		row, ok := data.(Session)
		if !ok {
			return
		}
		for parent := range s.above(row) {
			// A newly listed child is initially idle, even when the parent
			// has already received the job's running event. Only its own
			// run (or a definite outcome) can turn that into a completion.
			if row.Status == "idle" && s.progress[row.Key] == nil {
				break
			}
			if r := s.progress[parent.Key]; r != nil && r.tracker.Child(row.Native, row.Status, time.Now().UnixMilli()) {
				s.showProgress(parent.Key)
			}
			break // the others know only their own agents
		}
		s.showProgress(row.Key)
	case "attention", "surface":
		if item, ok := data.(obj); ok && kind == "attention" {
			key = str(item["session"])
		}
		row, ok := s.sessions[key]
		if !ok {
			return
		}
		now := time.Now().UnixMilli()
		s.progressOf(row, now)
		s.showProgress(key)
		for parent := range s.above(row) {
			s.progressOf(parent, now)
			s.showProgress(parent.Key)
		}
	}
}

// progressGone is called before a session leaves State.sessions.
func (s *State) progressGone(key string) {
	row, ok := s.sessions[key]
	if !ok {
		return
	}
	if r := s.progress[key]; r != nil && r.timer != nil {
		r.timer.Stop()
		r.due = 0
	}
	for parent := range s.above(row) {
		if r := s.progress[parent.Key]; r != nil && r.tracker.Lost(row.Native, time.Now().UnixMilli()) {
			s.showProgress(parent.Key)
		}
		break
	}
}

// cutProgress ends what ran in a Provider process that is gone. A stop of the
// Daemon itself is left to the next one: the run may have been on a server
// that goes on without it.
func (s *State) cutProgress(provider string) {
	if s.providersClosing {
		return
	}
	now := time.Now().UnixMilli()
	for key, r := range s.progress {
		if row, ok := s.sessions[key]; ok && row.Provider == provider && r.tracker.Cut(now) {
			r.cut = true
			s.showProgress(key)
		}
	}
}

// recoverProgress takes in a complete read of a session's history.
func (s *State) recoverProgress(row Session, events []obj) {
	working := executing(row.Status)
	list := make([]progress.Event, 0, len(events))
	for _, e := range events {
		data := object(e["data"])
		working = working || str(object(data["info"])["status"]) == "running"
		created, _ := e["created"].(float64)
		list = append(list, progress.Event{Type: str(e["type"]), Data: data, At: int64(created)})
	}
	if s.progress[row.Key] == nil && !working {
		return
	}
	children := map[string]string{}
	for _, at := range s.sessions {
		if at.Provider == row.Provider && at.ParentNative == row.Native {
			children[at.Native] = at.Status
		}
	}
	s.progressOf(row, time.Now().UnixMilli()).tracker.Recover(list, children)
	s.showProgress(row.Key)
}

// lookAgain plans to show a session at a time, unless it is looked at before
// that anyway.
func (s *State) lookAgain(key string, r *sessionProgress, at, now int64) {
	if r.due != 0 && r.due <= at {
		return
	}
	if r.timer != nil {
		r.timer.Stop()
	}
	r.due = at
	r.timer = time.AfterFunc(min(time.Duration(max(at-now, 0))*time.Millisecond, progressLookLimit), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.progress[key] == r && r.due == at {
			r.due = 0
			s.showProgress(key)
		}
	})
}

// summary says where a session stands.
func (s *State) summary(row Session, r *sessionProgress, now int64) progress.Summary {
	c := progress.Context{Now: now, Status: row.Status, Seen: r.seen, StopRequested: r.stopped, Queued: s.queued[row.storedKey()], Asks: s.asksOf(row), Hold: s.commands.hold(row.Workspace), Checks: s.checking[row.storedKey()], Resume: s.resumes[row.storedKey()]}
	if r.cut {
		c.Status = "interrupted"
	}
	if row.ParentNative != "" {
		// Its result goes to the agent that asked for it.
		c.Seen = math.MaxInt64
	}
	until, stopping := r.again+progressStopTime, r.stopped && r.stopping > 0
	if stopping {
		until = 0 // a busy Provider takes its time, and stopAgain looks when it has answered
	}
	if stopping || now < until {
		c.Status = "interrupted"
		next := r.tracker.Summary(c)
		next.Recheck = until
		return next
	}
	return r.tracker.Summary(c)
}

// asksOf lists what waits for the user in a session and in the agents below
// it, the oldest first.
func (s *State) asksOf(row Session) []progress.Ask {
	var asks []progress.Ask
	add := func(session, kind, text string, since int64) {
		at, ok := s.sessions[session]
		agent := ""
		if ok && at.Key != row.Key {
			ok, agent = false, at.Native
			for parent := range s.above(at) {
				if ok = parent.Key == row.Key; ok {
					break
				}
				agent = parent.Native
			}
		}
		if ok {
			asks = append(asks, progress.Ask{Kind: kind, Text: text, Since: since, Agent: agent})
		}
	}
	for _, transfer := range s.transfers.pending(row.Key) {
		add(row.Key, "transfer", "다른 프로젝트의 내용 전달", transfer.Created.UnixMilli())
	}
	for _, entry := range s.inbox {
		if entry.Provider != row.Provider || entry.Status == "sending" {
			continue
		}
		kind := "question"
		if entry.Kind == "permission" {
			kind = "permission"
		}
		add(entry.Session, kind, entry.question(), entry.Since)
	}
	if s.surfaces != nil {
		// Read under State.mu alone, as a2aFormsWaitingLocked explains.
		for _, form := range s.surfaces.pending {
			if form.owner.Session != "" && (form.ctx == nil || form.ctx.Err() == nil) {
				add(form.owner.Session, "form", form.surface.Title, form.surface.Created)
			}
		}
	}
	slices.SortFunc(asks, func(a, b progress.Ask) int {
		return cmp.Or(cmp.Compare(a.Since, b.Since), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Text, b.Text), cmp.Compare(a.Agent, b.Agent))
	})
	return asks
}

// question is a request in the words of the one who asks.
func (e *inboxEntry) question() string {
	if e.Kind == "permission" {
		tool, what := e.Title, strings.Join(e.Resources[:min(1, len(e.Resources))], "")
		if e.Called != nil {
			tool, what = e.Called.Tool, e.Called.Input
		}
		if what != "" && (tool == "shell" || tool == "bash") {
			return what // the command says it all
		}
		return strings.TrimSpace(tool + " " + what)
	}
	if words := cmp.Or(e.Prompt, e.asks); words != "" {
		return words
	}
	for _, field := range e.Fields {
		for _, name := range []string{"question", "label", "title", "description"} {
			if text := str(field[name]); text != "" {
				return text
			}
		}
	}
	return e.Title
}

// showProgress sends a session's summary when it changed, at once or, when
// nobody waits for the change, with the next planned look. The caller holds
// State.mu.
func (s *State) showProgress(key string) {
	r, row := s.progress[key], s.sessions[key]
	if r == nil || row.Key == "" {
		return
	}
	now := time.Now().UnixMilli()
	before, next := r.shown, s.summary(row, r, now)
	change, after := progress.Compare(before, next), int64(0)
	switch change {
	case progress.SignalOnly:
		after = r.sent + progressSignalEvery
	case progress.Details:
		after = r.sent + progressDetailEvery
	}
	switch {
	case change == progress.Same:
	case after > now && r.sent <= now:
		s.lookAgain(key, r, after, now)
	default:
		r.shown, r.sent = next, now
		s.emit("", "progress", progressEvent{key, next})
	}
	if next.Recheck > 0 {
		s.lookAgain(key, r, next.Recheck, now)
	}
	if change >= progress.Details {
		s.keepProgress(row)
	}
	if next.State != before.State {
		// An agent's end changes these with no event of the session itself.
		s.a2aObserveLocked(key, now)
		s.notifyQueue()
	}
	if change == progress.Now {
		s.tasks.look()
	}
	s.announceEnd(row, next)
	s.announceHeld(row, r, next)
}

// keepProgress has the Provider cache store what outlives the Daemon.
func (s *State) keepProgress(row Session) {
	if s.progressDirty == nil {
		s.progressDirty = map[string]bool{}
	}
	s.progressDirty[row.Key] = true
	if s.cacheDirty != nil {
		s.cacheDirty[row.Provider] = true
	}
}

// announceEnd posts one notification for a run that began on the stream of
// this Provider process, when the work is really over: agents it started may
// go on after the run itself ended, and so may the checks of its task. An
// agent's own run is part of its parent's, and one that was cut off is no
// result.
func (s *State) announceEnd(row Session, now progress.Summary) {
	armed := s.pushArmed[row.Key]
	if armed == "" || now.Ended == 0 || now.State == progress.Working || now.State == progress.Reply {
		return
	}
	// An idle list says only that the run ended. Its result can still be
	// a refusal. Keep the notification for the actual execution outcome.
	if now.Outcome == "unknown" {
		return
	}
	if mark, checked := s.rounds[row.storedKey()]; checked && now.State != progress.Failed && now.Outcome != "cut" && mark.holds(now.Ended) {
		return // showChecking asks again
	}
	delete(s.pushArmed, row.Key)
	p := s.providers[row.Provider]
	if p == nil || armed != p.epoch || row.ParentNative != "" || now.Outcome == "cut" {
		return
	}
	// A session that cannot begin its next run is failed too, whatever became
	// of its last one (announceHeld).
	if now.State == progress.Done || now.State == progress.Failed && now.Outcome == "failed" {
		s.push.post(turnEndPush(row, now.State == progress.Failed))
	}
}

// announceHeld posts one notification for a session that cannot begin, because
// its Worktree could not be prepared. Of what failed before this Daemon started
// the earlier one has told, and one who stopped the command knows.
func (s *State) announceHeld(row Session, r *sessionProgress, now progress.Summary) {
	if now.State != progress.Failed || now.Wait == nil || now.Since == r.held || now.Since < s.startedAt {
		return
	}
	r.held = now.Since
	if gate, closed := s.commands.runs.Gate(row.Workspace); closed && gate.Run.State != commands.Cancelled {
		s.push.post(prepareFailedPush(row))
	}
}

// agentsAtWork reports that a session's agents go on although its own run
// ended. Their results start its next run.
func (s *State) agentsAtWork(key string) bool {
	r := s.progress[key]
	return r != nil && r.tracker.Delegating(time.Now().UnixMilli())
}

// progressViews are the summaries of all sessions that did something, for a
// browser that connects.
func (s *State) progressViews() map[string]progress.Summary {
	views := map[string]progress.Summary{}
	now := time.Now().UnixMilli()
	for key, r := range s.progress {
		if row, ok := s.sessions[key]; ok {
			views[key] = s.summary(row, r, now)
		}
	}
	return views
}

// restoreProgress puts back what an earlier Daemon stored. The caller holds
// State.mu.
func (s *State) restoreProgress(kept map[string]storedProgress) {
	if s.progress == nil {
		s.progress = map[string]*sessionProgress{}
	}
	for key, stored := range kept {
		r := &sessionProgress{tracker: progress.New(""), seen: stored.seen, stored: stored}
		var run progress.Saved
		if json.Unmarshal([]byte(stored.run), &run) == nil {
			r.tracker.Restore(run)
		}
		s.progress[key] = r
	}
}

// progressToStore takes what changed since the last write for a Provider's
// sessions, by stored key; nil deletes a row.
func (s *State) progressToStore(p *Provider) map[string]*storedProgress {
	changes := map[string]*storedProgress{}
	for key := range s.progressDirty {
		if !strings.HasPrefix(key, p.ID+"~") {
			continue
		}
		delete(s.progressDirty, key)
		r := s.progress[key]
		if r == nil {
			changes[p.storedKey(key)] = nil
			continue
		}
		run, err := json.Marshal(r.tracker.Save())
		next := storedProgress{r.seen, string(run)}
		if err == nil && next != r.stored {
			r.stored = next
			changes[p.storedKey(key)] = &next
		}
	}
	return changes
}

func (s *State) progressRoutes(mux *http.ServeMux) {
	session := func(w http.ResponseWriter, r *http.Request) (Session, bool) {
		s.mu.Lock()
		row, ok := s.sessions[r.PathValue("key")]
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return row, false
		}
		return row, acceptSessionStore(w, r, row.StorageScope)
	}
	mux.HandleFunc("GET /api/sessions/{key}/progress", func(w http.ResponseWriter, r *http.Request) {
		row, ok := session(w, r)
		if !ok {
			return
		}
		var view progressView
		s.mu.Lock()
		known := s.progress[row.Key]
		if known == nil {
			known = &sessionProgress{tracker: progress.New("")}
		}
		view.Summary, view.Detail = s.summary(row, known, time.Now().UnixMilli()), known.tracker.Detail()
		s.mu.Unlock()
		writeJSON(w, view)
	})
	mux.HandleFunc("POST /api/sessions/{key}/seen", func(w http.ResponseWriter, r *http.Request) {
		// The end of the run the browser showed, so that one that ended
		// meanwhile stays news.
		var in struct {
			Ended int64 `json:"ended"`
		}
		if !input(w, r, &in) {
			return
		}
		row, ok := session(w, r)
		if !ok {
			return
		}
		s.mu.Lock()
		if known := s.progress[row.Key]; known != nil {
			ended := s.summary(row, known, time.Now().UnixMilli()).Ended
			if until := min(in.Ended, ended); until > known.seen {
				known.seen = until
				s.keepProgress(row)
				s.showProgress(row.Key)
			}
		}
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
}
