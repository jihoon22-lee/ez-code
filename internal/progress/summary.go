package progress

import (
	"reflect"
	"slices"
)

// State is the one word for a session. Of several that hold, the first of
// these does.
type State string

const (
	Reply   State = "reply"   // it waits for the user's answer
	Failed  State = "failed"  // its run failed or was cut off, and nobody looked yet; or it cannot begin
	Done    State = "done"    // its run ended, and nobody looked yet
	Working State = "working" // it or an agent of its works
	Waiting State = "waiting" // it goes on by itself: a retry, a background job, a Worktree that is being prepared, checks of its work, the end of a usage limit
	Idle    State = "idle"
)

// Context is what the session's events do not tell.
type Context struct {
	Now           int64
	Status        string // of the session's row
	Seen          int64  // when the user last looked at the session
	Queued        int    // prompts that wait for the run to end
	Asks          []Ask  // requests of the session and of the agents below it
	Hold          *Hold  // what else keeps its prompts waiting
	Checks        *Hold  // the checks that look at what it did, and may send it back to work
	Resume        int64  // when it is told to go on after the usage limit its run failed at
	StopRequested bool   // a list alone must not announce completion after a stop
}

// Hold keeps the prompts of a session waiting although it is free: the
// preparation of its Worktree.
type Hold struct {
	Text   string
	Since  int64
	Failed bool // it does not go on by itself
}

// Ask is a request that waits for the user.
type Ask struct {
	// A form is one an agent drew in the conversation.
	Kind  string `json:"kind" ts:"'permission' | 'question' | 'form' | 'transfer'"`
	Text  string `json:"text,omitempty"`
	Since int64  `json:"since,omitempty"`
	Agent string `json:"agent,omitempty"` // Native ID of the agent's session that asks
}

// Summary is what every list, card and notification says about a session.
// Times are the Daemon's, in ms.
type Summary struct {
	State   State  `json:"state"`
	Since   int64  `json:"since,omitempty"` // start of the state
	Started int64  `json:"started,omitempty"`
	Ended   int64  `json:"ended,omitempty"`
	Outcome string `json:"outcome,omitempty" ts:"'succeeded' | 'failed' | 'interrupted' | 'cut' | 'unknown'"`
	Signal  int64  `json:"signal,omitempty"` // last sign of the work
	Phase   string `json:"phase,omitempty" ts:"'model' | 'thinking' | 'writing' | 'tool' | 'agents' | 'compacting'"`
	Tool    *Tool  `json:"tool,omitempty"`   // the call it is at: the one that has run longest
	Tools   int    `json:"tools,omitempty"`  // running calls, when several
	Calls   int    `json:"calls,omitempty"`  // calls of this run
	Files   int    `json:"files,omitempty"`  // files it edited
	Repeat  int    `json:"repeat,omitempty"` // equal calls in a row, once that is worth telling
	Plan    *Plan  `json:"plan,omitempty"`
	Agents  Agents `json:"agents,omitzero"`
	Jobs    int    `json:"jobs,omitempty"`   // commands that run on in the background
	Queued  int    `json:"queued,omitempty"` // prompts that wait for the run to end
	Ask     *Ask   `json:"ask,omitempty"`
	Asks    int    `json:"asks,omitempty"` // requests that wait, when several
	Wait    *Wait  `json:"wait,omitempty"`
	Note    *Note  `json:"note,omitempty"`
	// Limit is when the account's usage limit is over that the run failed at,
	// as far as the CLI says.
	Limit int64 `json:"limit,omitempty"`

	// Recheck is when the state changes with no event. 0: not by itself.
	Recheck int64 `json:"-"`
	// Busy: its run or an agent it sent out goes on.
	Busy bool `json:"-"`
	// Chore: all this run did was compact the conversation, as the user asked.
	Chore bool `json:"-"`
}

type Tool struct {
	Name    string `json:"name"`
	Kind    string `json:"kind" ts:"'shell' | 'edit' | 'read' | 'web' | 'agent' | 'plan' | 'ask' | 'mcp' | 'tool'"`
	Target  string `json:"target,omitempty"`
	Started int64  `json:"started,omitempty"`
}

type Plan struct {
	Done    int    `json:"done"`
	Total   int    `json:"total"`
	Current string `json:"current,omitempty"`
	Next    string `json:"next,omitempty"` // first open item when none is current
}

type Agents struct {
	Running int `json:"running,omitempty"`
	Waiting int `json:"waiting,omitempty"`
	Failed  int `json:"failed,omitempty"`
	Done    int `json:"done,omitempty"`
}

// Wait is what a waiting session waits for, or what one that cannot begin
// would need.
type Wait struct {
	Kind    string `json:"kind" ts:"'retry' | 'job' | 'prepare' | 'checks' | 'limit'"`
	Until   int64  `json:"until,omitempty"`
	Attempt int    `json:"attempt,omitempty"`
	Text    string `json:"text,omitempty"`
}

type Note struct {
	Level string `json:"level" ts:"'warning' | 'error'"`
	Text  string `json:"text"`
	At    int64  `json:"at"`
}

// Text is a line an extension of the CLI shows.
type Text struct {
	Key  string `json:"key"`
	Text string `json:"text"`
}

// repeats is how many equal calls in a row are worth telling.
const repeats = 5

// Summary says where the session stands.
func (t *Tracker) Summary(c Context) Summary {
	busy := c.Status == "running" || c.Status == "busy" || c.Status == "retry"
	delegating := !busy && t.Delegating(c.Now)
	s := Summary{
		Started: t.run.Started, Ended: t.run.Ended, Outcome: t.run.Outcome, Signal: t.signal,
		Calls: t.count, Files: t.fileCount(), Jobs: len(t.jobs), Queued: c.Queued,
		Plan: t.planSummary(), Agents: t.agentCount(c.Asks), Note: t.note,
		Busy: busy || delegating, Chore: t.run.chore,
	}
	for _, a := range t.agents {
		if a.Session != "" && !a.active() && s.Ended > 0 {
			s.Ended = max(s.Ended, a.Ended)
		}
	}
	if !busy && !delegating && s.Outcome == "failed" {
		s.Limit = t.run.limit
	}
	unseen := !busy && s.Ended > c.Seen && !t.run.chore
	held := c.Hold != nil && c.Queued > 0 && !busy && !delegating
	switch {
	case len(c.Asks) > 0:
		first := c.Asks[0]
		for _, a := range c.Asks[1:] {
			if a.Since < first.Since {
				first = a
			}
		}
		first.Text = clip(first.Text, maxText)
		s.State, s.Since, s.Ask = Reply, first.Since, &first
		if len(c.Asks) > 1 {
			s.Asks = len(c.Asks)
		}
	case held && c.Hold.Failed:
		// No look takes this away: the prompts wait until the user decides.
		s.State, s.Since, s.Wait = Failed, c.Hold.Since, &Wait{Kind: "prepare", Text: c.Hold.Text}
	case s.Limit > 0 && c.Resume > 0:
		s.State, s.Since, s.Wait = Waiting, s.Ended, &Wait{Kind: "limit", Until: c.Resume}
	case unseen && (s.Outcome == "failed" || s.Outcome == "cut"):
		s.State, s.Since = Failed, s.Ended
	case c.Checks != nil && !busy && !delegating:
		s.State, s.Since, s.Wait = Waiting, c.Checks.Since, &Wait{Kind: "checks"}
	case unseen && !delegating && (s.Outcome == "succeeded" || s.Outcome == "unknown" && !c.StopRequested):
		// A list can see idle before the interruption arrives. A request
		// to stop is not a result: still show an actual success or failure.
		s.State, s.Since = Done, s.Ended
	case busy && t.retry != nil:
		s.State, s.Since, s.Wait = Waiting, t.signal, t.retry
	case busy || delegating:
		s.State, s.Since = Working, s.Started
	case held:
		s.State, s.Since, s.Wait = Waiting, c.Hold.Since, &Wait{Kind: "prepare", Text: c.Hold.Text}
	case len(t.jobs) > 0:
		s.State, s.Since = Waiting, t.jobs[0].started
		s.Wait = &Wait{Kind: "job", Text: t.jobs[0].text}
	default:
		s.State, s.Since = Idle, s.Ended
	}
	if busy || delegating {
		t.current(&s, delegating)
	}
	if delegating && !slices.ContainsFunc(t.agents, func(a Agent) bool { return a.Session != "" && a.active() }) {
		// Its agents may all have ended without a word to it.
		s.Recheck = t.awaited()
	}
	return s
}

// current fills in what the session is at.
func (t *Tracker) current(s *Summary, delegating bool) {
	if s.State != Failed {
		s.Ended, s.Outcome = 0, ""
	}
	s.Phase = t.phase
	if s.Phase == "" {
		s.Phase = "model"
	}
	if t.repeat >= repeats {
		s.Repeat = t.repeat
	}
	if delegating {
		s.Phase = "agents"
		return
	}
	if len(t.calls) == 0 {
		return
	}
	if len(t.calls) > 1 {
		s.Tools = len(t.calls)
	}
	// The call that has run longest holds up the step. What agents do is told
	// by the agents.
	var first *call
	for i := range t.calls {
		c := &t.calls[i]
		if c.kind == "agent" && len(t.agents) > 0 {
			continue
		}
		if first == nil || c.started < first.started {
			first = c
		}
	}
	if first == nil {
		s.Phase, s.Tools = "agents", 0
		return
	}
	s.Phase = "tool"
	s.Tool = &Tool{Name: first.name, Kind: first.kind, Target: first.target, Started: first.started}
	if first.inner != "" {
		s.Tool = &Tool{Name: first.inner, Kind: "mcp", Target: first.innerTarget, Started: first.innerStarted}
	}
}

func (t *Tracker) planSummary() *Plan {
	p := Plan{}
	for _, i := range t.plan {
		if i.Status == "cancelled" {
			continue
		}
		p.Total++
		switch {
		case i.Status == "completed":
			p.Done++
		case i.Status == "in_progress" && p.Current == "":
			p.Current = i.Text
		case i.Status == "pending" && p.Next == "":
			p.Next = i.Text
		}
	}
	if p.Total == 0 {
		return nil
	}
	if p.Current != "" {
		p.Next = ""
	}
	return &p
}

func (t *Tracker) agentCount(asks []Ask) Agents {
	var n Agents
	for _, a := range t.agents {
		switch {
		case a.active() && (a.Status != "running" || a.Session != "" && slices.ContainsFunc(asks, func(q Ask) bool { return q.Agent == a.Session })):
			n.Waiting++
		case a.active():
			n.Running++
		case a.Status == "succeeded":
			n.Done++
		default:
			n.Failed++
		}
	}
	return n
}

// Change is how much a new summary matters.
type Change int

const (
	Same       Change = iota
	SignalOnly        // only the time of the last signal
	Details           // what it is at, which changes with every call
	Now               // what the user waits for
)

// Compare tells how much changed from one summary to the next.
func Compare(a, b Summary) Change {
	a.Recheck, b.Recheck = 0, 0
	if reflect.DeepEqual(a, b) {
		return Same
	}
	a.Signal, b.Signal = 0, 0
	if reflect.DeepEqual(a, b) {
		return SignalOnly
	}
	// The first tool's input and result can arrive in one stream batch.
	// Show its target once before pacing later detail changes.
	if b.Calls == 1 && b.Tool != nil && b.Tool.Target != "" && (a.Tool == nil || a.Tool.Target == "") {
		return Now
	}
	for _, s := range []*Summary{&a, &b} {
		s.Phase, s.Tool, s.Tools, s.Calls, s.Files, s.Repeat = "", nil, 0, 0, 0, 0
	}
	if reflect.DeepEqual(a, b) {
		return Details
	}
	return Now
}

// Detail is what the session's own panel shows beside the summary.
type Detail struct {
	Plan   []Item   `json:"plan"`
	Agents []Agent  `json:"agents"`
	Calls  []Tool   `json:"calls"`
	Jobs   []Job    `json:"jobs"`
	Files  []string `json:"files"`
	Texts  []Text   `json:"texts"`
}

// Job is a command that runs on in the background.
type Job struct {
	ID      string `json:"id"`
	Text    string `json:"text,omitempty"`
	Started int64  `json:"started,omitempty"`
}

func (t *Tracker) Detail() Detail {
	d := Detail{Plan: append([]Item{}, t.plan...), Agents: append([]Agent{}, t.agents...), Calls: []Tool{}, Jobs: []Job{}, Files: []string{}, Texts: append([]Text{}, t.texts...)}
	for _, c := range t.calls {
		d.Calls = append(d.Calls, Tool{Name: c.name, Kind: c.kind, Target: c.target, Started: c.started})
	}
	for _, j := range t.jobs {
		d.Jobs = append(d.Jobs, Job{ID: j.id, Text: j.text, Started: j.started})
	}
	for name := range t.files {
		d.Files = append(d.Files, name)
	}
	slices.Sort(d.Files)
	if len(d.Files) > maxItems {
		d.Files = d.Files[:maxItems]
	}
	return d
}

// Saved is what outlives the Daemon.
type Saved struct {
	Started int64  `json:"started,omitempty"`
	Latest  int64  `json:"latest,omitempty"`
	Ended   int64  `json:"ended,omitempty"`
	Outcome string `json:"outcome,omitempty"`
	Chore   bool   `json:"chore,omitempty"`
	Files   int    `json:"files,omitempty"`
	Plan    []Item `json:"plan,omitempty"`
	// Compacted is when the conversation was last cut down to a summary.
	Compacted int64 `json:"compacted,omitempty"`
	Limit     int64 `json:"limit,omitempty"`
}

// Limit is when the account's usage limit is over that the last run failed at;
// 0: it did not, or that is not known.
func (t *Tracker) Limit() int64 { return t.run.limit }

// Compacted is when the conversation was last cut down to a summary; 0: never.
func (t *Tracker) Compacted() int64 { return t.compacted }

// Ended is when the last run ended; 0: none did, or one is under way.
func (t *Tracker) Ended() int64 { return t.run.Ended }

func (t *Tracker) Save() Saved {
	return Saved{Started: t.run.Started, Latest: t.run.Latest, Ended: t.run.Ended, Outcome: t.run.Outcome,
		Chore: t.run.chore, Files: t.fileCount(), Plan: slices.Clone(t.plan), Compacted: t.compacted, Limit: t.run.limit}
}

// Restore puts a new tracker where the saved one was. A run that had not ended
// is still open: Observe or Recover tells what became of it.
func (t *Tracker) Restore(s Saved) {
	t.run = run{Started: s.Started, Latest: s.Latest, Ended: s.Ended, Outcome: s.Outcome, chore: s.Chore, limit: s.Limit, open: s.Started > 0 && s.Ended == 0}
	t.oldFiles, t.plan, t.compacted = s.Files, slices.Clone(s.Plan), s.Compacted
}

func (t *Tracker) fileCount() int { return max(len(t.files), t.oldFiles) }
