package ade

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestExecutionV2ProjectedRecovery(t *testing.T) {
	p := &Provider{Config: Config{Protocol: "v2"}, epoch: "one"}
	var tracker executionTracker
	live := func(id, typ string, seq int, stamp float64, data obj) bool {
		return tracker.apply(p, Session{}, typ, data, obj{"id": id, "created": stamp, "durable": obj{"seq": float64(seq)}})
	}
	rest := func(typ string, stamp float64, data obj) bool {
		return tracker.apply(p, Session{}, typ, data, obj{"source": "rest", "created": stamp})
	}
	tracker.reconcile(p, Session{Status: "running"})
	live("ev1", "session.execution.started", 1, 1000, nil)
	live("ev2", "session.step.started", 2, 1010, obj{"assistantMessageID": "m1"})
	live("ev3", "session.tool.input.started", 3, 1020, obj{"assistantMessageID": "m1", "id": "tool", "name": "read"})
	live("ev4", "session.tool.failed", 4, 1030, obj{"assistantMessageID": "m1", "id": "tool"})
	live("ev5", "session.step.ended", 5, 1040, obj{"assistantMessageID": "m1", "finish": "stop"})
	// Lose the terminal SSE and recover from the pinned session projection.
	if !rest("session.execution.snapshot", 1060, obj{"started": 1000.0, "ended": 1050.0, "status": "succeeded"}) {
		t.Fatal("run outcome was not recovered")
	}
	if rest("session.execution.snapshot", 1070, obj{"started": 1000.0, "ended": 1050.0, "status": "succeeded"}) ||
		live("ev4", "session.tool.failed", 4, 1030, obj{"assistantMessageID": "m1", "id": "tool"}) {
		t.Fatal("duplicate run snapshot or tool event changed the tracker")
	}
	if rest("session.tool.called", 1025, obj{"assistantMessageID": "m1", "id": "tool"}) {
		t.Fatal("late REST regressed tool failure")
	}
	if len(tracker.items()) != 3 || tracker.row("run:ev1").Status != "succeeded" ||
		tracker.row("step:m1").Parent != "run:ev1" || tracker.row("tool:m1:tool").Status != "failed" {
		t.Fatalf("unexpected recovered execution %+v", tracker.items())
	}
}

func TestExecutionV2JobsAndEpoch(t *testing.T) {
	p := &Provider{Config: Config{Protocol: "v2"}, epoch: "one"}
	var tracker executionTracker
	job := obj{"id": "j1", "kind": "subagent", "childSessionID": "child", "agent": "explore", "status": "running", "time": obj{"started": 1000.0}}
	tracker.reconcileJob(p, job)
	if tracker.row("subagent:child").Parent != "job:j1" || tracker.row("job:j1").Epoch != "one" {
		t.Fatalf("missing job and child link %+v", tracker.items())
	}
	tracker.apply(p, Session{}, "experimental.job.snapshot", obj{"ids": []any{}}, obj{"source": "rest", "created": 1100.0})
	if tracker.row("job:j1").Status != "unknown" || tracker.row("subagent:child").Status != "unknown" {
		t.Fatalf("missing job should become unknown %+v", tracker.items())
	}
	tracker.reconcile(p, Session{Status: "running"})
	first := tracker.current
	p.epoch = "two"
	tracker.reconcile(p, Session{Status: "running"})
	if tracker.current == first || tracker.row(first).Status != "unknown" || tracker.row(tracker.current).Epoch != "two" {
		t.Fatalf("active run leaked across epoch %+v", tracker.items())
	}
}

func TestExecutionHistoryIsBounded(t *testing.T) {
	p := &Provider{Config: Config{Protocol: "v2"}, epoch: "bounded"}
	var tracker executionTracker
	for i := 0; i < executionHistoryLimit+10; i++ {
		tracker.reconcile(p, Session{Status: "busy"})
		tracker.reconcile(p, Session{Status: "idle"})
	}
	if got := len(tracker.items()); got != executionHistoryLimit {
		t.Fatalf("history size %d, want %d", got, executionHistoryLimit)
	}
}

func TestExecutionV2PhaseEvidence(t *testing.T) {
	p := &Provider{Config: Config{Protocol: "v2"}, epoch: "one"}
	var tracker executionTracker
	apply := func(id, eventType string, seq int, stamp int, data obj) bool {
		return tracker.apply(p, Session{}, eventType, data, obj{
			"id": id, "created": float64(stamp), "durable": obj{"seq": float64(seq)},
		})
	}
	apply("begin", "session.execution.started", 1, 1000, nil)
	if tracker.row("run:begin").Phase != "" {
		t.Fatal("output-free execution was assigned a phase")
	}
	step := obj{"assistantMessageID": "m"}
	apply("step", "session.step.started", 2, 1100, step)
	apply("reason", "session.reasoning.started", 3, 1200, step)
	if tracker.row("run:begin").Phase != "reasoning" || tracker.row("step:m").PhaseObserved != 1200 {
		t.Fatalf("reasoning phase was not observed: %+v", tracker.items())
	}
	apply("text", "session.text.started", 4, 1300, step)
	if apply("delta", "session.text.delta", 5, 1400, step) {
		t.Fatal("a token changed the execution phase snapshot")
	}
	apply("interrupt", "session.execution.interrupted", 6, 1500, nil)
	run := tracker.row("run:begin")
	if run.Status != "interrupted" || run.Phase != "text" || run.PhaseSource != "sse.session.text.started" ||
		run.PhaseObserved != 1300 || run.Observed != 1500 {
		t.Fatalf("phase and outcome provenance should survive independently: %+v", run)
	}
}

func TestExecutionV2RestoreKeepsProjectedIdentity(t *testing.T) {
	p := &Provider{Config: Config{Protocol: "v2"}, epoch: "old"}
	var previous executionTracker
	session := Session{Status: "interrupted"}
	previous.apply(p, session, "session.execution.started", nil,
		obj{"created": 1000.0, "id": "start", "durable": obj{"seq": 1.0}})
	previous.apply(p, session, "session.execution.interrupted", nil,
		obj{"created": 1500.0, "id": "end", "durable": obj{"seq": 2.0}})
	var restored executionTracker
	restored.restore(previous.items())
	p.epoch = "new"
	restored.reconcile(p, session)
	restored.apply(p, session, "session.execution.snapshot", obj{"started": 1000.0, "ended": 1500.0, "status": session.Status},
		obj{"created": 1500.0, "source": "rest"})
	if got := restored.items(); len(got) != 1 || got[0].ID != "run:start" || got[0].Epoch != "old" ||
		got[0].Status != "interrupted" || got[0].Started != 1000 {
		t.Fatalf("restore created a duplicate or changed prior observation: %+v", got)
	}
}

// A run whose Provider process was replaced while it ran is the session's
// newest run until another one starts, also after the rows were stored and
// read back by a new Daemon.
func TestARunCutWithItsProviderProcessIsRecognised(t *testing.T) {
	p := &Provider{Config: Config{Protocol: "v2"}, epoch: "one"}
	var tracker executionTracker
	tracker.reconcile(p, Session{Status: "running"})
	tracker.finishRun(tracker.current, "succeeded", "sse.session.execution.succeeded", time.Now().UnixMilli())
	tracker.reconcile(p, Session{Status: "running"})
	if len(tracker.rows) != 2 || tracker.cut() {
		t.Fatalf("a run under way reads as cut: %+v", tracker.items())
	}
	var restored executionTracker
	restored.restore(tracker.items())
	time.Sleep(2 * time.Millisecond)
	if !restored.advance("two") || !restored.cut() {
		t.Fatalf("the run of the replaced process is not the cut one: %+v", restored.items())
	}
	p.epoch = "two"
	restored.reconcile(p, Session{Status: "running"})
	if restored.cut() {
		t.Fatalf("a later run did not end it: %+v", restored.items())
	}

	var finished executionTracker
	p.epoch = "one"
	finished.reconcile(p, Session{Status: "running"})
	finished.finishRun(finished.current, "succeeded", "sse.session.execution.succeeded", time.Now().UnixMilli())
	finished.advance("two")
	if finished.cut() {
		t.Fatalf("a run that had ended reads as cut: %+v", finished.items())
	}
}

// lastEvent is the newest of a kind that browsers were sent. Callers hold the lock.
func lastEvent(s *State, kind string) Event {
	for _, e := range slices.Backward(s.history) {
		if e.Kind == kind {
			return e
		}
	}
	return Event{}
}

// The session row says when its "interrupted" is that of a run cut with its
// Provider process, which nobody stopped, and stops saying so with the next
// run. A run the user stopped is not marked, and its row carries no field.
func TestTheSessionRowSaysItsRunWasCut(t *testing.T) {
	s := newState()
	p := &Provider{Config: Config{ID: "p", Protocol: "v2"}, epoch: "one", projectID: "project", workspaceID: "ws"}
	s.providers[p.ID] = p
	const key = "p~ses_1"
	native := obj{"id": "ses_1", "title": "t"}
	row := func() Session {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.sessions[key]
	}
	save := func(status string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.saveSession(p, key, native, status, nil)
	}

	save("running")
	save("interrupted")
	if got := row(); got.Status != "interrupted" || got.Cut {
		t.Fatalf("a run the user stopped: %+v", got)
	}
	if raw, _ := json.Marshal(row()); strings.Contains(string(raw), `"cut"`) {
		t.Fatalf("the row of a run nobody cut carries the field: %s", raw)
	}

	// The Provider process is replaced under a run.
	save("running")
	s.mu.Lock()
	s.executions[key].tracker.advance("two")
	p.epoch = "two"
	s.mu.Unlock()
	save("interrupted")
	if got := row(); !got.Cut {
		t.Fatalf("the row of a run cut with its Provider: %+v", got)
	}
	s.mu.Lock()
	last := lastEvent(s, "session")
	s.mu.Unlock()
	if !strings.Contains(string(last.Data), `"cut":true`) {
		t.Fatalf("the browsers were not told: %s", last.Data)
	}

	save("running")
	if got := row(); got.Cut {
		t.Fatalf("a later run did not end it: %+v", got)
	}

	// The next run is heard of on the stream before any list read: the row
	// changes there, and takes the mark off as well.
	s.mu.Lock()
	s.executions[key].tracker.advance("three")
	p.epoch = "three"
	s.mu.Unlock()
	save("interrupted")
	if got := row(); !got.Cut {
		t.Fatalf("the row of a second run cut with its Provider: %+v", got)
	}
	for _, typ := range []string{"session.execution.started", "session.execution.succeeded"} {
		s.nativeEvent(context.Background(), p, obj{"type": typ, "data": obj{"sessionID": "ses_1"}})
		got := row()
		if got.Cut {
			t.Fatalf("after %s the row still says its run was cut: %+v", typ, got)
		}
		if raw, _ := json.Marshal(got); strings.Contains(string(raw), `"cut"`) {
			t.Fatalf("after %s the row carries the field: %s", typ, raw)
		}
	}
	if got := row(); got.Status != "succeeded" {
		t.Fatalf("the run on the stream: %+v", got)
	}
}
