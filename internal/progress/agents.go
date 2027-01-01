package progress

import (
	"slices"
	"strings"
)

// Agent is one that works for the session: a session of its own (OpenCode) or
// one the CLI runs inside.
type Agent struct {
	ID      string `json:"id"`
	Session string `json:"session,omitempty"` // Native ID of its own session
	Name    string `json:"name,omitempty"`
	Kind    string `json:"kind,omitempty"`
	Task    string `json:"task,omitempty"`
	Status  string `json:"status" ts:"'queued' | 'running' | 'retry' | 'succeeded' | 'failed' | 'interrupted'"`
	Note    string `json:"note,omitempty"`
	Tool    *Tool  `json:"tool,omitempty"`
	Calls   int    `json:"calls,omitempty"`
	Started int64  `json:"started,omitempty"`
	Ended   int64  `json:"ended,omitempty"`
	due     bool   // it works in the background, and nothing has come back from there yet
	result  string // what it brought back lies under this ID in the session's inbox
	since   int64  // when it was put there
}

func (a Agent) active() bool {
	return a.Status == "running" || a.Status == "queued" || a.Status == "retry"
}

// owes reports whether the session has yet to take up what the agent brings
// back, which its own end does not tell.
func (a Agent) owes() bool { return a.due || a.result != "" }

// behind notes whether something is still to come from an agent in the
// background. It reports whether that is new: the session waits as long for it.
func (t *Tracker) behind(session string, due bool) bool {
	a := t.agent(session)
	if a == nil || a.Session == "" || a.due == due {
		return false
	}
	a.due = due
	return true
}

func agentStatus(s string) string {
	switch s {
	case "running", "queued", "retry", "succeeded", "failed", "interrupted":
		return s
	case "busy":
		return "running"
	case "pending":
		return "queued"
	case "completed", "idle", "unknown":
		return "succeeded"
	case "error":
		return "failed"
	case "cancelled", "aborted":
		return "interrupted"
	}
	return ""
}

func (t *Tracker) agent(id string) *Agent {
	for i := range t.agents {
		if t.agents[i].ID == id {
			return &t.agents[i]
		}
	}
	return nil
}

// setAgent adds an agent or brings it up to date. Empty fields say nothing.
func (t *Tracker) setAgent(next Agent, at int64) bool {
	next.Status = agentStatus(next.Status)
	if next.ID == "" || len(next.ID) > maxID || next.Status == "" {
		return false
	}
	a := t.agent(next.ID)
	// A new worker is a change even before its name or tool arrives.
	added := a == nil
	if added {
		if len(t.agents) == maxAgents {
			done := slices.IndexFunc(t.agents, func(a Agent) bool { return !a.active() })
			if done < 0 {
				return false
			}
			t.agents = slices.Delete(t.agents, done, done+1)
		}
		t.agents = append(t.agents, Agent{ID: next.ID, Session: next.Session, Status: next.Status, Started: at})
		a = &t.agents[len(t.agents)-1]
	}
	before := *a
	for _, f := range []struct {
		to   *string
		from string
	}{{&a.Name, next.Name}, {&a.Kind, next.Kind}, {&a.Task, next.Task}, {&a.Note, next.Note}} {
		if f.from != "" {
			*f.to = f.from
		}
	}
	if next.Status != "queued" || a.Status != "running" {
		if next.Status != a.Status && !a.active() {
			a.Started = at // it works again
		}
		a.Status = next.Status
	}
	a.Calls = max(a.Calls, next.Calls)
	a.Tool = next.Tool
	switch {
	case a.active():
		a.Ended = 0
	case a.Ended == 0:
		a.Ended, a.Tool = at, nil
	}
	same := before.Tool == nil && a.Tool == nil || before.Tool != nil && a.Tool != nil && *before.Tool == *a.Tool
	tool := a.Tool
	before.Tool, a.Tool = nil, nil
	changed := added || before != *a || !same
	a.Tool = tool
	return changed
}

// child takes in what an agent call tells of the session it started.
func (t *Tracker) child(c *call, meta map[string]any, status string, at int64) bool {
	id := text(meta["sessionID"])
	if id == "" || c.kind != "agent" {
		return false
	}
	if status == "" {
		status = text(meta["status"])
	}
	return t.setAgent(Agent{ID: id, Session: id, Name: c.target, Kind: c.agent, Status: status}, at)
}

// Child takes in the status of a session the tracked one started. It reports
// false for a session it does not know as such. An ended agent stays how it
// ended when a list only says that it does nothing.
func (t *Tracker) Child(session, status string, at int64) bool {
	a := t.agent(session)
	if a == nil || !a.active() && (status == "idle" || status == "unknown") {
		return false
	}
	return t.setAgent(Agent{ID: session, Session: session, Status: status}, at)
}

// AgentEnded tells how an agent with a session of its own ended, and when. status is
// "" while it works, and when there is none.
func (t *Tracker) AgentEnded(session string) (status string, at int64) {
	if a := t.agent(session); a != nil && !a.active() {
		return a.Status, a.Ended
	}
	return "", 0
}

// returned ends the agents that work in the background no more. The call that
// sent one there, at the time given, says for ever that it is running. agents
// is what was known of them before that call was read once more.
func (t *Tracker) returned(sent map[string]int64, agents []Agent, children map[string]string) {
	for i := range t.agents {
		a := &t.agents[i]
		at, ok := sent[a.Session]
		if !ok || !a.active() {
			continue
		}
		if known := slices.IndexFunc(agents, func(b Agent) bool { return b.ID == a.ID && !b.active() }); known >= 0 {
			*a = agents[known]
			a.due = false
			continue
		}
		// It ended unseen, so how long it took is not known.
		a.Status, a.Tool, a.Started, a.Ended = "succeeded", nil, 0, at
		if how := children[a.Session]; how == "failed" || how == "interrupted" {
			a.Status = how
		}
	}
}

// Lost tells that the session of an agent is gone.
func (t *Tracker) Lost(session string, at int64) bool {
	t.behind(session, false)
	a := t.agent(session)
	return a != nil && a.active() && t.Child(session, "interrupted", at)
}

// named takes in what a call reports about the agents the CLI runs inside.
func (t *Tracker) named(data map[string]any, at int64) bool {
	if !t.run.open {
		return false
	}
	changed := false
	for _, v := range list(data["agents"]) {
		a := object(v)
		if text(a["id"]) == "" {
			continue
		}
		next := Agent{
			ID: text(data["id"]) + "/" + text(a["id"]), Name: clip(text(a["name"]), maxName), Kind: clip(text(a["agent"]), maxName),
			Task: clip(text(a["task"]), maxText), Note: clip(text(a["note"]), maxText), Status: text(a["status"]), Calls: int(number(a["toolCount"])),
		}
		if name := clip(text(a["tool"]), maxName); name != "" {
			next.Tool = &Tool{Name: name, Kind: kindOf(name), Target: clip(t.relative(text(a["target"])), maxText), Started: number(a["toolStarted"])}
		}
		changed = t.setAgent(next, at) || changed
	}
	return changed
}

func (t *Tracker) relative(path string) string {
	if strings.HasPrefix(path, "/") {
		return relative(t.dir, path)
	}
	return path
}

func (t *Tracker) job(info map[string]any, at int64) bool {
	id, status := text(info["id"]), text(info["status"])
	if info["kind"] == "subagent" {
		child := text(info["childSessionID"])
		if child == "" {
			return false
		}
		if ended := number(object(info["time"])["completed"]); ended > 0 {
			at = min(at, ended)
		}
		changed := t.setAgent(Agent{ID: child, Session: child, Name: clip(text(info["title"]), maxText), Kind: clip(text(info["agent"]), maxName), Status: status}, at)
		return t.behind(child, Agent{Status: agentStatus(status)}.active()) || changed
	}
	known := slices.IndexFunc(t.jobs, func(j job) bool { return j.id == id })
	switch {
	case id == "" || len(id) > maxID || status == "running" && (known >= 0 || len(t.jobs) == maxJobs) || status != "running" && known < 0:
		return false
	case status == "running":
		started := number(object(info["time"])["started"])
		if started == 0 || started > at {
			started = at
		}
		t.jobs = append(t.jobs, job{id: id, text: clip(text(info["title"]), maxText), started: started})
	default:
		t.jobs = slices.Delete(t.jobs, known, known+1)
	}
	return true
}

// keepJobs drops the jobs the CLI no longer lists.
func (t *Tracker) keepJobs(ids []any) bool {
	before, changed := len(t.jobs), false
	t.jobs = slices.DeleteFunc(t.jobs, func(j job) bool { return !slices.Contains(ids, any(j.id)) })
	for _, a := range t.agents {
		if !slices.Contains(ids, any(a.Session)) {
			changed = t.behind(a.Session, false) || changed
		}
	}
	return len(t.jobs) != before || changed
}
