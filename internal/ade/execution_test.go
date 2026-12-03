package ade

import "testing"

func TestExecutionV1IdleAndErrors(t *testing.T) {
	p := &Provider{Config: Config{Protocol: "v1"}, epoch: "one"}
	var tracker executionTracker
	apply := func(id, typ string, data obj, stamp float64) bool {
		return tracker.apply(p, Session{}, typ, data, obj{"id": id, "created": stamp})
	}
	status := func(id, state string, stamp float64) bool {
		return apply(id, "session.status", obj{"status": obj{"type": state}}, stamp)
	}
	if status("idle0", "idle", 1) || len(tracker.items()) != 0 {
		t.Fatal("initial idle created an execution")
	}
	status("busy1", "busy", 2)
	run := tracker.current
	if status("busy2", "busy", 3) || tracker.current != run {
		t.Fatal("duplicate busy changed the active run")
	}
	status("idle1", "idle", 4)
	if tracker.row(run).Status != "unknown" || status("busy1", "busy", 5) {
		t.Fatal("idle represented a terminal outcome, or a replay reopened the run")
	}
	for i, tc := range []struct{ name, status string }{{"APIError", "failed"}, {"MessageAbortedError", "interrupted"}} {
		now := float64(10 + i*10)
		status("", "busy", now)
		run := tracker.current
		apply("", "session.error", obj{"error": obj{"name": tc.name}}, now+1)
		status("", "idle", now+2)
		if tracker.row(run).Status != tc.status {
			t.Fatalf("error %s produced %+v", tc.name, tracker.row(run))
		}
	}
}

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
	p := &Provider{Config: Config{Protocol: "v1"}, epoch: "bounded"}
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

func TestExecutionV1RecoverFailedToolAndInterruptedRun(t *testing.T) {
	p := &Provider{Config: Config{Protocol: "v1"}, epoch: "one"}
	var tracker executionTracker
	apply := func(eventType string, stamp int, data obj, rest bool) {
		event := obj{"created": float64(stamp)}
		if rest {
			event["source"] = "rest"
		}
		tracker.apply(p, Session{}, eventType, data, event)
	}
	apply("session.status", 1000, obj{"status": obj{"type": "busy"}}, false)
	apply("session.status", 1050, obj{"status": obj{"type": "idle"}}, false)
	apply("message.part.updated", 1010, obj{"part": obj{"id": "s", "messageID": "m", "type": "step-start"}}, true)
	apply("message.part.updated", 1020, obj{"part": obj{"id": "t", "messageID": "m", "type": "tool",
		"tool": "read", "state": obj{"status": "error"}}}, true)
	apply("message.updated", 1040, obj{"info": obj{"id": "m", "role": "assistant",
		"error": obj{"name": "MessageAbortedError"}}}, true)
	run := tracker.row(tracker.current)
	if run.Status != "interrupted" || tracker.row("step:m").Parent != run.ID || tracker.row("step:m").Status != "interrupted" ||
		tracker.row("tool:t").Status != "failed" {
		t.Fatalf("unexpected recovered V1 execution: %+v", tracker.items())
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
