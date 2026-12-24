package ade

import (
	"encoding/json"
	"testing"
	"time"
)

// An answer counts from when the model was given something to go on: the prompt,
// or what the last tool gave. What is filed is only when some of it was there.
func TestClaudeAnswersCountFromWhatWasAsked(t *testing.T) {
	const start = int64(1_790_000_000_000)
	at := func(e obj, ms int64) obj {
		e["timestamp"] = time.UnixMilli(start + ms).UTC().Format("2006-01-02T15:04:05.000Z")
		return e
	}
	log := newClaudeLog()
	for _, raw := range claudeEntries(t.TempDir(),
		at(claudeSaid("Go"), 0),
		at(claudeAnswers("msg_a", claudeSays("I look."), claudeCallsAs("toolu_a", "Bash", obj{"command": "ls"})), 3000),
		at(claudeGives("toolu_a", "a", obj{"stdout": "a"}), 5000),
		at(claudeAnswers("msg_b", claudeSays("Done.")), 9000),
		at(claudeSaid("More"), 60000),
		at(claudeAnswers("msg_c", claudeSays("Yes.")), 61000)) {
		var line claudeLine
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatal(err)
		}
		log.add(&line, false)
	}
	log.draft = &claudeDraft{message: "msg_d", at: start + 64000}
	want := map[string][2]int64{"msg_a": {0, 5000}, "msg_b": {5000, 9000}, "msg_c": {60000, 61000}, "msg_d": {61000, 0}}
	for _, m := range log.messages(start) {
		if m["type"] != "assistant" {
			continue
		}
		clock, times := object(m["time"]), want[str(m["id"])]
		created, _ := clock["created"].(float64)
		done, _ := clock["completed"].(float64)
		if int64(created)-start != times[0] || times[1] != 0 && int64(done)-start != times[1] || times[1] == 0 && done != 0 {
			t.Errorf("%s: %v, want %v after the start", m["id"], clock, times)
		}
		delete(want, str(m["id"]))
	}
	if len(want) > 0 {
		t.Errorf("no answer %v", want)
	}
}

// While an answer is being written the web counts from what this event says.
func TestClaudeTellsSinceWhenItWorksOnAnAnswer(t *testing.T) {
	c, stage := startStagedClaude(t)
	sid := c.create(claudeManual, "anthropic/haiku")
	p := c.turn(stage, sid, "Go")
	time.Sleep(20 * time.Millisecond)
	before := time.Now().UnixMilli()
	p.says(obj{"type": "stream_event", "event": obj{"type": "message_start", "message": obj{"id": "msg_a", "model": "haiku"}}})
	asked, _ := c.sees("session.step.started")["asked"].(float64)
	if asked <= 0 || int64(asked) >= before {
		t.Errorf("asked at %.0f, first word at %d", asked, before)
	}
	// It may think without a word of it.
	p.says(obj{"type": "stream_event", "event": obj{"type": "content_block_start", "content_block": obj{"type": "thinking", "thinking": ""}}})
	if id := c.sees("session.reasoning.started")["assistantMessageID"]; id != "msg_a" {
		t.Errorf("thinks for %v", id)
	}
	p.ends()
}
