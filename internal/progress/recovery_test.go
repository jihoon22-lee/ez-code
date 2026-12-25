package progress

import (
	"fmt"
	"testing"
)

func TestChildWithoutTitlePublishesOnceAndCanResume(t *testing.T) {
	tr := New("/work")
	begin(tr, 100)
	update := func(id, status string, at int64) bool {
		return tr.Apply("experimental.job.updated", map[string]any{"info": map[string]any{
			"kind": "subagent", "childSessionID": id, "status": status,
		}}, at)
	}
	if update("", "busy", 101) || update("child", "unreported", 102) {
		t.Fatal("invented a child or status")
	}
	if !update("child", "busy", 110) || update("child", "running", 111) {
		t.Fatal("the first report must publish even when it has no title")
	}
	if tr.Woken(112) {
		t.Fatal("the original run is still open")
	}
	end(tr, 120, "succeeded")
	if !tr.Woken(130) || !tr.Lost("child", 140) || tr.Lost("child", 141) || tr.Lost("other", 142) {
		t.Fatal("only the active child was lost")
	}
	if !tr.Woken(141) || tr.Woken(140+settle) {
		t.Fatal("wrong child settling interval")
	}
	if !tr.Child("child", "pending", 150+settle) || !tr.Child("child", "error", 160+settle) {
		t.Fatal("resumed child not reflected")
	}
	child := tr.Detail().Agents[0]
	if child.Status != "failed" || child.Started != 150+settle || child.Ended != 160+settle {
		t.Fatalf("bad lifecycle: %+v", child)
	}
}

func TestAgentCapacityRetainsActiveWorkers(t *testing.T) {
	tr := New("/work")
	update := func(id, status string) bool {
		return tr.Apply("session.subagent.updated", map[string]any{
			"id": "task", "agents": []any{nil, map[string]any{"id": id, "status": status, "tool": "read", "target": "relative.go"}},
		}, 100)
	}
	if update("unused", "running") {
		t.Fatal("accepted a worker before the run")
	}
	begin(tr, 90)
	for i := range maxAgents {
		if !update(fmt.Sprint(i), "busy") {
			t.Fatalf("worker %d missing", i)
		}
	}
	if update("extra", "busy") || !update("1", "completed") || !update("extra", "pending") {
		t.Fatal("wrong replacement policy")
	}
	got := tr.Detail().Agents
	if len(got) != maxAgents || got[0].ID != "task/0" || got[0].Tool.Target != "relative.go" || got[1].ID != "task/2" || got[len(got)-1].Status != "queued" {
		t.Fatal("an active worker was replaced or lost its path")
	}
}

func TestJobSnapshotDropsOnlyMissingBackgroundWork(t *testing.T) {
	tr := New("")
	begin(tr, 1)
	for _, id := range []string{"old", "keep"} {
		apply(tr, 10, "experimental.job.updated", map[string]any{"info": map[string]any{"id": id, "status": "running", "title": id}})
	}
	snapshot := map[string]any{"ids": []any{"keep", "unseen"}}
	if !tr.Apply("experimental.job.snapshot", snapshot, 11) || tr.Apply("experimental.job.snapshot", snapshot, 12) {
		t.Fatal("expected one change")
	}
	if jobs := tr.Detail().Jobs; len(jobs) != 1 || jobs[0].ID != "keep" {
		t.Fatalf("jobs: %+v", jobs)
	}
	if tr.Apply("session.step.failed", nil, 13) || !tr.Apply("session.step.failed", map[string]any{"error": map[string]any{"message": "실패"}}, 14) {
		t.Fatal("failed step should report only an actual reason")
	}
	if note := tr.Summary(Context{Status: "running", Now: 15}).Note; note == nil || note.Text != "실패" || note.At != 14 {
		t.Fatalf("note: %+v", note)
	}
}

func TestRunSnapshotRejectsOlderDataAndKeepsUnknownOutcomes(t *testing.T) {
	tr := New("")
	begin(tr, 100)
	tell := func(at float64, status string) bool {
		return tr.Apply("session.execution.snapshot", map[string]any{"started": at, "ended": 120.0, "status": status}, 121)
	}
	if tell(99, "succeeded") || !tell(100, "new-state") || tr.run.Outcome != "unknown" {
		t.Fatalf("snapshot: %+v", tr.run)
	}
}
