// Package progress works out what a session's agent is doing from the events
// its Provider sends: which tool runs on what and since when, how far the plan
// is, which agents work for it and what it waits for. It reads no clock and
// does no I/O. All times are milliseconds since the epoch.
//
// The events are those of OpenCode V2. Adapters of other CLIs send the same
// ones, and a few of their own (see agent_signals.go in internal/ade).
package progress

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"ez-code/internal/redact"
)

// settle is how long a session whose agents have all ended still counts as
// working. OpenCode ends the run of a session as soon as it has delegated and
// starts the next one with the agents' results.
const settle = 2000

// handover bounds how long a session waits for the run that takes up a result
// it has been told of, or that the CLI says is still to come. On a busy machine
// both take much longer than settle.
const handover = 30_000

// A slightly later report can still describe the same end. A later run
// whose start was missed can have a genuinely newer end after this window.
const sameEnd = 100

// What a session keeps at most. Everything here comes from an agent.
const (
	maxCalls  = 64
	maxAgents = 64
	maxJobs   = 32
	maxTexts  = 16
	maxItems  = 100
	maxFiles  = 2000
	maxID     = 512 // bytes
	maxName   = 80  // runes
	maxText   = 200 // runes
)

// Event is one event of a history read.
type Event struct {
	Type string
	Data map[string]any
	At   int64
}

// Tracker follows one session. It is not safe for concurrent use.
type Tracker struct {
	dir      string
	run      run
	phase    string
	message  string // of the current model step
	calls    []call
	count    int
	files    map[string]bool
	oldFiles int    // files of a run the Daemon began to follow before it restarted
	last     string // the latest call and its input
	repeat   int
	plan     []Item
	agents   []Agent
	jobs     []job
	retry    *Wait
	note     *Note
	texts    []Text
	asked    string // a prompt that came after the last run lies under this ID in the inbox
	signal   int64
	// compacted is when the conversation was last cut down to a summary.
	compacted int64
}

// run is the work on one request of the user. It can take several runs of the
// CLI: the first ends when the agent has delegated, the next one begins with
// the results.
type run struct {
	Started int64 // 0 when not known
	Latest  int64 // start of the latest of its runs
	Ended   int64
	Outcome string // succeeded, failed, interrupted, cut or unknown
	open    bool
	found   bool  // a list read found it; its start may still arrive
	chore   bool  // so far it only compacted the conversation on request
	idle    bool  // one that Skip passed over began, and has done nothing so far
	stopped bool  // the user asked to end it
	limit   int64 // when the account's usage limit is over that it failed at
}

type call struct {
	id, message, name string
	kind, target      string
	started           int64
	files             []string
	agent             string // kind of agent an agent call starts
	inner             string // the call it is running itself
	innerTarget       string
	innerStarted      int64
}

type job struct {
	id, text string
	started  int64
}

// New follows a session that works in dir.
func New(dir string) *Tracker {
	t := &Tracker{}
	t.In(dir)
	return t
}

// In says where the session works from now on.
func (t *Tracker) In(dir string) { t.dir = strings.TrimRight(dir, "/") }

func object(v any) map[string]any { m, _ := v.(map[string]any); return m }
func list(v any) []any            { a, _ := v.([]any); return a }
func text(v any) string           { s, _ := v.(string); return s }
func number(v any) int64          { n, _ := v.(float64); return int64(n) }

// clip makes untrusted text one line of at most n runes that is safe to show
// in a list, store and send to a phone: without characters that nobody sees
// but that change how the rest reads, and without secrets. The first step
// comes first because such a character can split a secret.
func clip(s string, n int) string {
	var line strings.Builder
	space := false
	for _, r := range s {
		switch {
		case r == utf8.RuneError || unicode.Is(unicode.Cf, r):
			continue
		case unicode.IsSpace(r) || unicode.IsControl(r):
			space = line.Len() > 0
			continue
		case space:
			line.WriteByte(' ')
			space = false
		}
		if line.WriteRune(r); line.Len() > 8*n {
			break
		}
	}
	s = line.String()
	if len(s) > 8*n {
		// Half a secret does not look like one, so a word that is cut goes.
		s = strings.TrimRightFunc(s, func(r rune) bool { return r > ' ' && r < unicode.MaxASCII })
	}
	s = strings.TrimSpace(redact.Secrets(s))
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n-1])) + "…"
	}
	return s
}

// Apply takes in a live event and reports whether it changed anything but the
// time of the last signal.
func (t *Tracker) Apply(typ string, data map[string]any, at int64) bool {
	if !Signals(typ) {
		t.inbox(typ, data, at)
		return false
	}
	if t.run.open {
		t.signal = max(t.signal, at)
	}
	return t.apply(typ, data, at)
}

// Signals reports whether an event says something about the work. What the user
// does to the session does not, nor do changes of its title or model.
func Signals(typ string) bool {
	if typ == "experimental.job.updated" || typ == "experimental.job.snapshot" {
		return true
	}
	rest, ok := strings.CutPrefix(typ, "session.")
	if !ok {
		return false
	}
	group, _, _ := strings.Cut(rest, ".")
	switch group {
	case "execution", "step", "text", "reasoning", "tool", "retry", "compaction", "plan", "subagent", "extension", "notice":
		return true
	}
	return false
}

func (t *Tracker) apply(typ string, data map[string]any, at int64) bool {
	switch typ {
	case "session.execution.started":
		t.begin(at)
	case "session.execution.succeeded", "session.execution.failed", "session.execution.interrupted":
		if reason := clip(text(object(data["error"])["message"]), maxText); reason != "" {
			t.note = &Note{Level: "error", Text: reason, At: at}
		}
		outcome := strings.TrimPrefix(typ, "session.execution.")
		if t.run.idle && outcome == "succeeded" {
			outcome = "interrupted" // so the work it was begun for stays
		}
		t.end(outcome, at)
		if until := number(object(data["error"])["resumeAt"]); until > 0 {
			t.run.limit = until
		}
	case "session.execution.snapshot":
		return t.snapshot(data)
	case "session.step.started":
		t.retry, t.run.chore, t.run.idle = nil, false, false
		if id := text(data["assistantMessageID"]); id != "" && id != t.message {
			// The model goes on only after the calls it waited for have ended.
			t.message = id
			t.calls = slices.DeleteFunc(t.calls, func(c call) bool { return c.message != id })
		}
		t.phase = "model"
	case "session.step.failed":
		if reason := clip(text(object(data["error"])["message"]), maxText); reason != "" {
			t.note = &Note{Level: "error", Text: reason, At: at}
			return true
		}
		return false
	case "session.reasoning.started", "session.reasoning.delta":
		return t.speak("thinking")
	case "session.text.started", "session.text.delta":
		return t.speak("writing")
	case "session.tool.input.started", "session.tool.called":
		t.called(typ == "session.tool.called", data, at)
	case "session.tool.progress":
		return t.progress(data, at)
	case "session.tool.success", "session.tool.failed":
		t.ended(typ == "session.tool.success", data, at)
	case "session.retry.scheduled":
		failure := object(data["error"])
		t.retry = &Wait{Kind: "retry", Until: number(data["at"]), Attempt: int(number(data["attempt"])), Text: clip(text(failure["message"]), maxText)}
	case "session.compaction.started":
		t.phase = "compacting"
		t.run.chore = t.run.open && t.message == "" && text(data["reason"]) == "manual"
	case "session.compaction.ended", "session.compaction.failed":
		t.phase = "model"
		if typ == "session.compaction.ended" {
			t.compacted = at
		}
	case "session.plan.updated":
		t.plan = items(list(data["entries"]))
	case "session.subagent.updated":
		return t.named(data, at)
	case "experimental.job.updated":
		return t.job(object(data["info"]), at)
	case "experimental.job.snapshot":
		return t.keepJobs(list(data["ids"]))
	case "session.notice":
		level := text(data["level"])
		if level != "warning" && level != "error" {
			return false
		}
		t.note = &Note{Level: level, Text: clip(text(data["message"]), maxText), At: at}
	case "session.extension.updated":
		return t.extension(clip(text(data["key"]), maxName), clip(text(data["text"]), maxText))
	default:
		return false
	}
	return true
}

// Heard notes that the session's work gave a sign that is no event: a running
// command wrote something.
func (t *Tracker) Heard(at int64) { t.signal = max(t.signal, at) }

func (t *Tracker) speak(phase string) bool {
	changed := t.phase != phase || t.retry != nil
	t.phase, t.retry = phase, nil
	return changed
}

func (t *Tracker) begin(at int64) {
	switch {
	case t.run.found:
		t.run.found, t.run.Latest = false, at
		if t.run.Started == 0 {
			t.run.Started = at
		}
	case t.Delegating(at):
		t.run.Latest, t.run.Ended, t.run.Outcome, t.run.open, t.run.stopped, t.run.limit = at, 0, "", true, false, 0
	default:
		t.run = run{Started: at, Latest: at, open: true}
		t.count, t.files, t.oldFiles, t.last, t.repeat, t.note = 0, nil, 0, "", 0, nil
		t.agents = slices.DeleteFunc(t.agents, func(a Agent) bool { return !a.active() })
		if !slices.ContainsFunc(t.plan, func(i Item) bool { return i.open() }) {
			t.plan = nil
		}
	}
	t.phase, t.message, t.calls, t.retry = "model", "", nil, nil
	t.signal = max(t.signal, at)
}

// Delegating reports whether agents work on for the session although its own
// run ended, or have only just done so: their results start its next run.
func (t *Tracker) Delegating(now int64) bool {
	if t.run.open || t.run.Outcome == "cut" {
		return false
	}
	if slices.ContainsFunc(t.agents, func(a Agent) bool { return a.Session != "" && a.active() }) {
		return true
	}
	// A list can end the parent before the stream tells its outcome.
	// Give its agents the same chance to return their results then.
	return (t.run.Outcome == "succeeded" || t.run.Outcome == "unknown") && now < t.awaited()
}

// awaited is until when the session, its run ended, waits for the results of
// agents that have ended too; 0: for none.
func (t *Tracker) awaited() int64 {
	until := int64(0)
	for _, a := range t.agents {
		switch {
		case a.Session == "" || a.active():
		case a.owes():
			until = max(until, max(a.Ended, t.run.Ended)+handover)
		case a.Ended > t.run.Ended:
			until = max(until, a.Ended+settle)
		}
	}
	return until
}

// inbox takes in what becomes of the messages that wait for the session. What
// an agent brought back is a sign of its work, and a prompt of the user is not.
func (t *Tracker) inbox(typ string, data map[string]any, at int64) {
	id := text(data["inboxID"])
	if id == "" || len(id) > maxID {
		return
	}
	switch typ {
	case "session.inbox.enqueued":
		item := object(data["item"])
		if item["type"] == "user" {
			t.asked = id
		}
		if item["type"] != "synthetic" {
			return
		}
		// <background-result kind="subagent" sessionID="…" state="…" …>
		head, _, _ := strings.Cut(text(object(item["payload"])["text"]), "\n")
		for i := range t.agents {
			if a := &t.agents[i]; a.Session != "" && strings.Contains(head, `sessionID="`+a.Session+`"`) {
				a.due, a.result, a.since = false, id, at
			}
		}
	case "session.inbox.delivered", "session.inbox.cancelled":
		if t.asked == id {
			t.asked = ""
		}
		for i := range t.agents {
			if t.agents[i].result == id {
				t.agents[i].result = ""
			}
		}
	}
}

// Woken reports whether a run that begins now begins with what an agent of the
// session brought back, and not with a prompt.
func (t *Tracker) Woken(now int64) bool {
	return !t.run.open && t.asked == "" && slices.ContainsFunc(t.agents, func(a Agent) bool {
		return a.Session != "" && (a.active() || now < a.Ended+settle || a.owes() && now < max(a.Ended, t.run.Ended)+handover)
	})
}

// Skip passes over a run that is no work of its own: an agent of stopped work
// began it with what it brought back, and it is stopped as well. OpenCode can
// begin one more where nothing is left to do, which ends by itself.
func (t *Tracker) Skip(at int64) { t.run.Latest, t.run.idle = max(t.run.Latest, at), true }

// Stopped notes that the user ended the work. A run that is under way tells
// its end itself; where only agents work on, nothing else would.
func (t *Tracker) Stopped(at int64) {
	t.run.stopped = true
	if t.Delegating(at) {
		t.run.Ended, t.run.Outcome = at, "interrupted"
	}
}

// NotStopped takes that back: the CLI could not be told.
func (t *Tracker) NotStopped() { t.run.stopped = false }

func (t *Tracker) end(outcome string, at int64) {
	if !t.run.open && t.run.Outcome == outcome && at-t.run.Ended < sameEnd {
		// A list read can beat the stream by more than sameEnd. An earlier
		// timestamp cannot identify later work. Rewinding would let a stale
		// read receipt dismiss the end the user was actually shown.
		at = t.run.Ended
	}
	t.run.open, t.run.found, t.run.idle, t.run.Ended, t.run.Outcome = false, false, false, at, outcome
	t.phase, t.message, t.calls, t.retry, t.asked = "", "", nil, nil, ""
	for i := range t.agents {
		// An agent inside the CLI has no session that would tell its end.
		if a := &t.agents[i]; a.Session == "" && a.active() {
			a.Status, a.Ended, a.Tool = "interrupted", at, nil
		}
		// What lies in the inbox when a run begins is taken up by it, also where
		// the word of that was missed. What a stopped run leaves there can begin
		// another, or waits for the user's next prompt.
		if a := &t.agents[i]; outcome == "succeeded" && a.since < t.run.Latest {
			a.result = ""
		}
	}
	if t.run.stopped && t.run.Outcome != "failed" && t.Delegating(at) {
		// It was over before the request reached it, and its agents were not.
		t.run.Outcome = "interrupted"
	}
}

// Observe takes in the status a list read gave the session. It tells what the
// stream did not: a run that was under way already, or one that ended.
func (t *Tracker) Observe(status string, at int64) bool {
	switch status {
	case "running", "busy", "retry":
		if t.run.open {
			return false
		}
		if t.Delegating(at) {
			t.run.Ended, t.run.Outcome, t.run.stopped = 0, "", false
		} else {
			t.begin(0)
		}
		t.run.open, t.run.found, t.phase = true, true, "model"
		return true
	}
	if !t.run.open {
		return false
	}
	if status != "succeeded" && status != "failed" && status != "interrupted" {
		status = "unknown"
	}
	t.end(status, at)
	return true
}

// Cut ends everything with the process it ran in.
func (t *Tracker) Cut(at int64) bool {
	changed := t.run.open || len(t.jobs) > 0
	t.jobs, t.asked = nil, ""
	if t.run.open || t.Delegating(at) {
		t.end("cut", at)
		changed = true
	}
	for i := range t.agents {
		a := &t.agents[i]
		a.due, a.result = false, ""
		if a.active() {
			a.Status, a.Ended, a.Tool = "interrupted", at, nil
			changed = true
		}
	}
	return changed
}

// snapshot is what the session itself says of its latest run.
func (t *Tracker) snapshot(data map[string]any) bool {
	started, ended, status := number(data["started"]), number(data["ended"]), text(data["status"])
	if started <= 0 || started < t.run.Latest {
		return false
	}
	before := t.run
	if started > t.run.Latest {
		t.begin(started)
	}
	if status != "running" && ended >= started && (t.run.open || t.run.Outcome == "unknown") {
		if status != "succeeded" && status != "failed" && status != "interrupted" {
			status = "unknown"
		}
		t.end(status, ended)
	}
	return t.run != before
}

// Recover puts what a history read tells in place of what the stream told,
// which may have a gap. The caller makes sure nothing changed during the read,
// and says how the sessions this one started stand.
func (t *Tracker) Recover(events []Event, children map[string]string) {
	before, agents := *t, slices.Clone(t.agents)
	t.calls, t.count, t.files, t.last, t.repeat, t.plan = nil, 0, nil, "", 0, nil
	sent, listed := map[string]int64{}, false
	for _, e := range events {
		job := strings.HasPrefix(e.Type, "experimental.job.")
		if meta := object(e.Data["metadata"]); e.Type == "session.tool.success" && meta["status"] == "running" && meta["sessionID"] != nil {
			sent[text(meta["sessionID"])] = e.At
		}
		if info := object(e.Data["info"]); job && info["status"] == "running" {
			delete(sent, text(info["childSessionID"]))
		}
		listed = listed || job && e.Data["ids"] != nil
		switch {
		case e.Type == "session.execution.snapshot", job && object(e.Data["info"])["status"] == "running", job && e.Data["ids"] != nil:
		case !job && !t.run.open, e.At < t.run.Started, t.run.Started == 0:
			// Of an earlier run.
			continue
		}
		t.apply(e.Type, e.Data, e.At)
	}
	if listed {
		t.returned(sent, agents, children)
	}
	if t.plan == nil {
		t.plan = before.plan
	}
	if t.run.Started == before.run.Started || before.run.Started == 0 {
		// The read reaches back only so far.
		t.count = max(t.count, before.count)
		if len(before.files) > len(t.files) {
			t.files = before.files
		}
	}
	for i := range t.calls {
		for _, old := range before.calls {
			if c := &t.calls[i]; c.id == old.id && c.target == "" {
				c.target, c.files, c.agent = old.target, old.files, old.agent
			}
		}
	}
	t.note, t.signal = before.note, max(before.signal, t.signal)
}

func (t *Tracker) call(id string) *call {
	for i := range t.calls {
		if t.calls[i].id == id {
			return &t.calls[i]
		}
	}
	return nil
}

func (t *Tracker) called(running bool, data map[string]any, at int64) {
	t.phase, t.retry = "tool", nil
	id, input := text(data["id"]), object(data["input"])
	c := t.call(id)
	if c == nil {
		t.count++
		if len(t.calls) == maxCalls {
			t.calls = t.calls[1:]
		}
		t.calls = append(t.calls, call{id: id, message: text(data["assistantMessageID"]), started: at})
		c = &t.calls[len(t.calls)-1]
	}
	if name := clip(text(data["name"]), maxName); name != "" {
		c.name, c.kind = name, kindOf(name)
	}
	if !running {
		return
	}
	c.started = at
	c.target = target(t.dir, input)
	if at := places(t.dir, data); c.target == "" && len(at) > 0 {
		c.target = at[0]
	}
	if c.target == "" {
		c.target = clip(text(data["title"]), maxText)
	}
	switch c.kind {
	case "edit":
		if c.files = files(t.dir, input); len(c.files) == 0 {
			c.files = places(t.dir, data)
		}
	case "agent":
		for _, key := range []string{"agent", "subagent_type"} {
			if c.agent == "" {
				c.agent = clip(text(input[key]), maxName)
			}
		}
	}
	if key := signature(c.name, input); key != t.last {
		t.last, t.repeat = key, 1
	} else {
		t.repeat++
	}
	if todos := list(input["todos"]); len(todos) > 0 {
		t.setPlan(todos)
	}
}

// setPlan takes the list a todo tool was given. Each such tool replaces the
// whole list. One of another shape is no plan.
func (t *Tracker) setPlan(todos []any) {
	if next := items(todos); len(next) > 0 {
		t.plan = next
	}
}

func (t *Tracker) progress(data map[string]any, at int64) bool {
	c, meta := t.call(text(data["id"])), object(data["metadata"])
	if c == nil {
		return false
	}
	changed := t.child(c, meta, "", at)
	calls, ok := meta["toolCalls"].([]any)
	if !ok {
		return changed
	}
	name, on := "", ""
	for _, v := range calls {
		if inner := object(v); inner["status"] == "running" {
			name, on = clip(text(inner["tool"]), maxName), target(t.dir, object(inner["input"]))
			break
		}
	}
	if name == c.inner && on == c.innerTarget {
		return changed
	}
	c.inner, c.innerTarget, c.innerStarted = name, on, at
	return true
}

func (t *Tracker) ended(ok bool, data map[string]any, at int64) {
	id, meta := text(data["id"]), object(data["metadata"])
	c := t.call(id)
	if c != nil {
		if ok {
			if c.kind == "edit" && len(c.files) == 0 {
				c.files = places(t.dir, data)
			}
			for _, name := range c.files {
				if t.files == nil {
					t.files = map[string]bool{}
				}
				if len(t.files) < maxFiles {
					t.files[name] = true
				}
			}
		}
		failed := ""
		if !ok {
			failed = "failed"
		}
		t.child(c, meta, failed, at)
		if ok && meta["status"] == "running" {
			t.behind(text(meta["sessionID"]), true) // the call is over, and its agent is not
		}
	}
	if todos := list(meta["todos"]); ok && len(todos) > 0 {
		t.setPlan(todos)
	}
	t.calls = slices.DeleteFunc(t.calls, func(c call) bool { return c.id == id })
	if len(t.calls) == 0 && t.run.open {
		t.phase = "model"
	}
}

func (t *Tracker) extension(key, value string) bool {
	at := slices.IndexFunc(t.texts, func(x Text) bool { return x.Key == key })
	switch {
	case key == "" || at < 0 && (value == "" || len(t.texts) == maxTexts) || at >= 0 && t.texts[at].Text == value:
		return false
	case value == "":
		t.texts = slices.Delete(t.texts, at, at+1)
	case at < 0:
		t.texts = append(t.texts, Text{Key: key, Text: value})
	default:
		t.texts[at].Text = value
	}
	return true
}
