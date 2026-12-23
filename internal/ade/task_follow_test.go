package ade

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"ez-code/internal/tasks"
)

// What a session does, as a task that was given to it hears of it.
func TestRunOfASession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _ := progressHarness(t, "2.6.7", "ses_1")
		begun := time.Now().UnixMilli()
		is := func(when string, want tasks.Run, again time.Duration) {
			t.Helper()
			got, wait, ok := h.s.runOf(h.key, time.Now().UnixMilli())
			if !ok || got != want || wait != again {
				t.Errorf("%s: %+v, look again after %v, known %t; want %+v, %v", when, got, wait, ok, want, again)
			}
		}
		change := func(do func()) {
			h.s.mu.Lock()
			defer h.s.mu.Unlock()
			do()
		}
		send := func(typ string, data obj) {
			data["sessionID"] = "ses_1"
			h.send(typ, data)
		}
		working := func() tasks.Run { return tasks.Run{Working: true, Started: begun} }

		is("a session that did nothing", tasks.Run{}, 0)
		change(func() { h.s.queued[h.key] = 1 })
		is("a prompt in its queue", tasks.Run{Working: true}, 0)
		change(func() { delete(h.s.queued, h.key); h.s.submitting[h.key] = true })
		is("a prompt on its way", tasks.Run{Working: true}, 0)
		send("session.execution.started", obj{})
		change(func() { delete(h.s.submitting, h.key) })
		is("at work", working(), 0)
		h.s.syncAttention(h.p, []AttentionRequest{{ID: "per_1", Native: "ses_1", Kind: "permission", Title: "shell"}}, true, nil)
		is("waits for an answer", working(), 0)
		h.s.syncAttention(h.p, nil, true, nil)

		// The queue may send its next prompt right after a run.
		send("session.execution.succeeded", obj{})
		ended := time.Now().UnixMilli()
		is("just through", working(), followSettle)
		time.Sleep(followSettle)
		is("through", tasks.Run{Started: begun, Ended: ended, Outcome: "succeeded"}, 0)
		change(func() { h.s.queued[h.key] = 1 })
		is("through, with a prompt in its queue", working(), 0)
		change(func() { delete(h.s.queued, h.key) })

		// Compacting on request is no work on a task.
		send("session.execution.started", obj{})
		send("session.compaction.started", obj{"reason": "manual"})
		time.Sleep(time.Second)
		send("session.execution.succeeded", obj{})
		time.Sleep(followSettle)
		is("only compacted", tasks.Run{}, 0)

		// It failed, but an agent it sent out goes on.
		begun = time.Now().UnixMilli()
		send("session.execution.started", obj{})
		h.s.save(h.p, obj{"id": "ses_2", "title": "agent", "parentID": "ses_1"}, "idle", nil)
		send("session.tool.called", obj{"assistantMessageID": "msg_1", "id": "call_1", "name": "subagent", "input": obj{"description": "Look", "agent": "general"}})
		send("session.tool.success", obj{"assistantMessageID": "msg_1", "id": "call_1", "metadata": obj{"sessionID": "ses_2", "status": "running"}})
		h.send("session.execution.started", obj{"sessionID": "ses_2"})
		send("session.execution.failed", obj{"error": obj{"type": "provider", "message": "한도를 넘었습니다"}})
		time.Sleep(time.Minute)
		is("failed with an agent at work", working(), 0)
		h.send("session.execution.succeeded", obj{"sessionID": "ses_2"})
		ended = time.Now().UnixMilli()
		time.Sleep(time.Minute)
		is("failed", tasks.Run{Started: begun, Ended: ended, Outcome: "failed", Text: "한도를 넘었습니다"}, 0)

		// The user is to look at what was cut off as well.
		begun = time.Now().UnixMilli()
		send("session.execution.started", obj{})
		change(func() { h.s.cutProgress("v2") })
		ended = time.Now().UnixMilli()
		time.Sleep(followSettle)
		is("cut off", tasks.Run{Started: begun, Ended: ended, Outcome: "cut"}, 0)

		// Another store of the same Provider, a session that is gone.
		for _, key := range []string{"other/" + h.key, "v2~none", "none~ses_1", "none", ""} {
			if got, wait, ok := h.s.runOf(key, begun); ok || wait != 0 || got != (tasks.Run{}) {
				t.Errorf("%q: %+v %v %t", key, got, wait, ok)
			}
		}
	})
}

// works has the session of the fixture begin a run and end it.
func (f *assignFixture) works(t *testing.T, outcome string) {
	t.Helper()
	for _, typ := range []string{"started", outcome} {
		time.Sleep(2 * time.Millisecond) // later than what the task has in its history
		f.s.nativeEvent(t.Context(), f.p, obj{"type": "session.execution." + typ, "data": obj{"sessionID": f.chat.Native}})
	}
}

// later is a clock by which a run that has just ended is over for good.
func later() time.Time { return time.Now().Add(followSettle) }

func (f *assignFixture) read(t *testing.T, task tasks.Task) tasks.Task {
	t.Helper()
	return decoded[tasks.Task](t, f.call(t, "GET", "/api/projects/home/tasks/"+task.ID, nil), 200)
}

// The task a session was given is for the user to check when the session is
// through with it. Only that is written, and not while an update goes on.
func TestATaskFollowsItsSession(t *testing.T) {
	f := newAssignFixture(t)
	task := f.task(t, tasks.Draft{Title: "작업"})
	decoded[assignedTask](t, f.assign(t, task, obj{"requestId": managedRequestID(1), "session": f.chat.Key}), 200)
	service, before := f.s.tasks, f.watermark()
	for range 2 { // its prompt waits in the queue
		if next := service.follow(t.Context()); next != followEvery {
			t.Errorf("looks again after %v", next)
		}
	}
	if _, err := f.db.Exec("DELETE FROM prompt_queue"); err != nil {
		t.Fatal(err)
	}
	f.s.mu.Lock()
	f.s.queued = map[string]int{}
	f.s.mu.Unlock()
	f.works(t, "failed")
	if next := service.follow(t.Context()); next <= 0 || next > followSettle {
		t.Errorf("looks again after %v", next)
	}
	if got := f.read(t, task); got.Status != tasks.Doing || f.watermark() != before {
		t.Errorf("before the session is through: %s, watermark %d, was %d", got.Status, f.watermark(), before)
	}

	service.now = later
	f.freeze(t)
	service.follow(t.Context())
	if got := f.read(t, task); got.Status != tasks.Doing || f.watermark() != before {
		t.Errorf("during an update: %s, watermark %d, was %d", got.Status, f.watermark(), before)
	}
	f.thaw(t)
	service.follow(t.Context())
	got := f.read(t, task)
	last := got.History[len(got.History)-1]
	ran := slices.IndexFunc(got.History, func(e tasks.Entry) bool { return e.Kind == "run" && e.To == "failed" && e.Session == f.chat.Key })
	if got.Status != tasks.Review || last.To != tasks.Review || ran < 0 || f.watermark() != before+1 {
		t.Errorf("after: %s, watermark %d, was %d, history %+v", got.Status, f.watermark(), before, got.History)
	}
	service.follow(t.Context())
	if f.watermark() != before+1 {
		t.Error("wrote again without news")
	}
}

// The service looks at the sessions when it starts and when it is asked to.
func TestTheServiceLooksAgain(t *testing.T) {
	f := newAssignFixture(t)
	task := f.task(t, tasks.Draft{Title: "작업", Status: tasks.Doing, Links: []tasks.Link{{Kind: tasks.LinkSession, Target: f.chat.Key, Role: tasks.Assigned}}})
	f.s.tasks.now = later
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { f.s.tasks.run(ctx); close(done) }()
	defer func() { stop(); <-done }()
	f.works(t, "succeeded")
	f.s.tasks.look()
	for range 200 {
		if f.read(t, task).Status == tasks.Review {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("still %s", f.read(t, task).Status)
}
