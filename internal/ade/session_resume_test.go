package ade

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"ez-code/internal/progress"
)

// resumeFixture has a session whose run can fail at the account's limit.
type resumeFixture struct {
	*scheduleFixture
}

const resumePath = "/api/sessions/native~s1/resume"

func newResumeFixture(t *testing.T) *resumeFixture {
	t.Helper()
	f := &resumeFixture{newScheduleFixture(t)}
	f.at(time.Now())
	f.c.started = time.Now()
	return f
}

func (f *resumeFixture) ran(t *testing.T, outcome string, until int64) {
	t.Helper()
	failure := obj{"type": "limit", "message": "used up"}
	if until > 0 {
		failure["resumeAt"] = float64(until)
	}
	f.s.nativeEvent(t.Context(), f.p, obj{"type": "session.execution.started", "data": obj{"sessionID": "s1"}})
	data := obj{"sessionID": "s1"}
	if outcome == "failed" {
		data["error"] = failure
	}
	f.s.nativeEvent(t.Context(), f.p, obj{"type": "session.execution." + outcome, "data": data})
}

func (f *resumeFixture) state(t *testing.T, method string, body any, code int) sessionResume {
	t.Helper()
	w := f.call(t, method, resumePath, body)
	if code != 200 {
		if w.Code != code {
			t.Errorf("%s = %d: %s", method, w.Code, w.Body)
		}
		return sessionResume{}
	}
	return decoded[sessionResume](t, w, 200)
}

func (f *resumeFixture) shown() progress.Summary {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	return f.s.summary(f.s.sessions["native~s1"], f.s.progress["native~s1"], time.Now().UnixMilli())
}

// passes lets the time pass to when the message is due.
func (f *resumeFixture) passes(t *testing.T, at int64) {
	t.Helper()
	f.at(time.UnixMilli(at + 1000))
	f.step(t)
}

func TestASessionGoesOnAfterTheLimitOnce(t *testing.T) {
	f := newResumeFixture(t)
	until := time.Now().Add(3 * time.Hour).UnixMilli()
	f.state(t, "POST", obj{}, http.StatusConflict)
	f.ran(t, "failed", 0) // nothing says when
	f.state(t, "POST", obj{}, http.StatusConflict)

	f.ran(t, "failed", until)
	f.step(t)
	if got := f.shown(); got.State != progress.Failed || got.Limit != until || got.Wait != nil {
		t.Errorf("stopped by the limit: %+v", got)
	}
	if got := f.state(t, "GET", nil, 200); got != (sessionResume{Limit: until}) {
		t.Errorf("before the user asked: %+v", got)
	}
	planned := f.state(t, "POST", obj{}, 200)
	at := until + resumeAfter.Milliseconds()
	if planned.Auto || planned.Limit != until || planned.At != at || planned.Schedule == "" {
		t.Errorf("planned = %+v", planned)
	}
	if again := f.state(t, "POST", obj{}, 200); again.Schedule == planned.Schedule || again.At != at {
		t.Errorf("asked twice: %+v", again)
	} else {
		planned = again
	}
	var count int
	if err := f.db.QueryRow("SELECT count(*) FROM prompt_schedules").Scan(&count); err != nil || count != 1 {
		t.Errorf("%d schedules, %v", count, err)
	}
	// The switch beside the button takes up the same limit, at the same time.
	if got := f.state(t, "PUT", obj{"auto": true}, 200); got.At != at {
		t.Errorf("switched on after the button: %+v", got)
	}
	if planned = f.state(t, "PUT", obj{"auto": false}, 200); planned.At != at {
		t.Errorf("switched off again: %+v", planned)
	}
	f.step(t)
	if got := f.shown(); got.State != progress.Waiting || got.Wait == nil || *got.Wait != (progress.Wait{Kind: "limit", Until: at}) {
		t.Errorf("waits for the limit: %+v", got)
	}
	f.passes(t, at)
	if rows := f.queueRows(t); len(rows) != 1 || rows[0].Text != resumeText {
		t.Errorf("queue = %+v", rows)
	}
	if got := f.row(t, planned.Schedule); got.Enabled || got.LastStatus != runQueued {
		t.Errorf("schedule = %+v", got)
	}
}

func TestASessionThatWentOnIsNotToldTo(t *testing.T) {
	f := newResumeFixture(t)
	until := time.Now().Add(time.Hour).UnixMilli()
	f.ran(t, "failed", until)
	planned := f.state(t, "POST", obj{}, 200)
	f.ran(t, "succeeded", 0) // with another model, say
	f.step(t)
	if got := f.shown(); got.State != progress.Done || got.Limit != 0 {
		t.Errorf("went on: %+v", got)
	}
	f.passes(t, planned.At)
	if rows := f.queueRows(t); len(rows) != 0 {
		t.Errorf("queue = %+v", rows)
	}
	if got := f.row(t, planned.Schedule); got.Enabled || got.LastStatus != runPassed {
		t.Errorf("schedule = %+v", got)
	}
}

func TestTheSwitchPlansEachLimitOnce(t *testing.T) {
	f := newResumeFixture(t)
	f.step(t)
	before := f.watermark()
	f.state(t, "PUT", obj{}, http.StatusBadRequest)
	if got := f.state(t, "PUT", obj{"auto": true}, 200); got != (sessionResume{Auto: true}) {
		t.Errorf("switched on: %+v", got)
	}
	f.step(t)
	if f.watermark() != before {
		t.Error("a look that found nothing counted as activity")
	}
	until := time.Now().Add(time.Hour).UnixMilli()
	f.ran(t, "failed", until)
	f.freeze(t)
	f.step(t)
	if got := f.state(t, "GET", nil, 200); got.Schedule != "" {
		t.Errorf("planned while an update holds the Daemon: %+v", got)
	}
	f.thaw(t)
	f.step(t)
	first := f.state(t, "GET", nil, 200)
	if first.At != until+resumeAfter.Milliseconds() {
		t.Fatalf("planned = %+v", first)
	}

	// What the user deletes stays deleted, and the next limit is another one.
	if w := f.call(t, "DELETE", "/api/schedules/"+first.Schedule, nil); w.Code != http.StatusNoContent {
		t.Fatal(w.Code)
	}
	f.step(t)
	if got := f.state(t, "GET", nil, 200); got.Schedule != "" || f.shown().State != progress.Failed {
		t.Errorf("planned again: %+v", got)
	}
	later := until + time.Hour.Milliseconds()
	f.ran(t, "failed", later)
	f.step(t)
	second := f.state(t, "GET", nil, 200)
	if second.At != later+resumeAfter.Milliseconds() {
		t.Errorf("the next limit: %+v", second)
	}

	// A limit that moves on by seconds does not make it ask all the time.
	f.passes(t, second.At)
	if rows := f.queueRows(t); len(rows) != 1 {
		t.Fatalf("queue = %+v", rows)
	}
	if _, err := f.db.Exec("DELETE FROM prompt_queue"); err != nil {
		t.Fatal(err)
	}
	f.s.mu.Lock()
	clear(f.s.queued)
	f.s.mu.Unlock()
	f.ran(t, "failed", second.At+2000)
	f.step(t)
	if got := f.state(t, "GET", nil, 200); got.At != second.At+resumeEvery.Milliseconds() {
		t.Errorf("right after the last: %v later", time.Duration(got.At-second.At)*time.Millisecond)
	}
	if got := f.state(t, "PUT", obj{"auto": false}, 200); got.Auto || got.Schedule == "" {
		t.Errorf("switched off: %+v", got)
	}
}

func TestAdaptersSayWhenALimitIsOver(t *testing.T) {
	soon, late, past := time.Now().Add(time.Hour).Unix(), time.Now().Add(72*time.Hour).Unix(), time.Now().Add(-time.Hour).Unix()
	used := func(percent int, at int64) obj {
		return obj{"usedPercent": percent, "windowDurationMins": 300, "resetsAt": at}
	}
	for name, test := range map[string]struct {
		limits obj
		kind   string
		want   int64
	}{
		"the window that is used up":  {obj{"primary": used(100, soon), "secondary": used(60, late)}, "usageLimitExceeded", soon},
		"the later of two":            {obj{"primary": used(100, soon), "secondary": used(100, late)}, "usageLimitExceeded", late},
		"another failure":             {obj{"primary": used(100, soon)}, "serverOverloaded", 0},
		"nothing is used up":          {obj{"primary": used(99, soon)}, "usageLimitExceeded", 0},
		"a time that has passed":      {obj{"primary": used(100, past)}, "usageLimitExceeded", 0},
		"a window without a time":     {obj{"primary": obj{"usedPercent": 100}}, "usageLimitExceeded", 0},
		"another limit than the last": {obj{"limitId": "other", "primary": used(5, soon)}, "usageLimitExceeded", 0},
	} {
		c := newCodexSession(t)
		c.says("account/rateLimits/updated", obj{"rateLimits": obj{"limitId": "codex", "primary": used(100, late)}})
		c.says("account/rateLimits/updated", obj{"rateLimits": test.limits})
		c.says("turn/started", obj{"threadId": "s1", "turn": obj{"id": "turn-1"}})
		c.says("turn/completed", obj{"threadId": "s1", "turn": obj{"id": "turn-1", "status": "failed", "error": obj{"message": "used up", "codexErrorInfo": test.kind}}})
		failure := object(c.sees("session.execution.failed", 1)[0]["error"])
		if at, _ := failure["resumeAt"].(float64); int64(at) != test.want*1000 {
			t.Errorf("Codex, %s: %v, want %d", name, failure, test.want*1000)
		}
	}

	for name, test := range map[string]struct {
		status, kind string
		at, want     int64
	}{
		"used up":              {"rejected", "rate_limit", soon, soon},
		"a warning":            {"allowed_warning", "rate_limit", soon, 0},
		"another failure":      {"rejected", "overloaded", soon, 0},
		"a time that has past": {"rejected", "rate_limit", past, 0},
	} {
		c := newScriptedClaude(t)
		c.note("turn", fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"status":%q,"resetsAt":%d,"rateLimitType":"five_hour"}}`+"\n", test.status, test.at)+
			claudeScriptedTurn(obj{"type": "result", "subtype": "success", "is_error": true, "terminal_reason": test.kind, "result": "used up", "api_error_status": 429}))
		c.start()
		sid := c.create(claudeDefault, "anthropic/haiku")
		c.send(sid, "msg_00000000000000000000000001", "go")
		if how := c.ends(sid); how != "failed" {
			t.Fatalf("Claude Code, %s: %s", name, how)
		}
		failure := object(eventsOf(c.events, "session.execution.failed")[0]["error"])
		if at, _ := failure["resumeAt"].(float64); int64(at) != test.want*1000 {
			t.Errorf("Claude Code, %s: %v, want %d", name, failure, test.want*1000)
		}
	}
}
