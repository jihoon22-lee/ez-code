package ade

import "testing"

// An answer counts from when the model was given something to go on, and what
// it thinks without a word of it belongs to the answer that follows.
func TestCodexAnswersCountFromWhatWasAsked(t *testing.T) {
	log := newCodexLog()
	turn := log.turn("t1")
	hidden := &codexItem{id: "r1", turn: "t1", kind: codexThinking, started: 2000}
	turn.items = []*codexItem{
		{id: "u1", client: "msg_one", turn: "t1", kind: codexUser, text: "Go", started: 1000, ended: 1000, done: true},
		hidden,
		{id: "a1", turn: "t1", kind: codexText, text: "I look.", started: 4000, ended: 4500, done: true},
		{id: "c1", turn: "t1", kind: codexTool, part: obj{"id": "c1", "state": obj{"status": "completed"}}, started: 4600, ended: 9000, done: true},
		{id: "a2", turn: "t1", kind: codexText, text: "Done.", started: 12000, ended: 12500, done: true},
	}
	turn.status, turn.ended = "completed", 12600
	want := map[string][2]float64{"t1-1": {1000, 9000}, "t1-2": {9000, 12600}}
	for _, m := range log.messages() {
		if m["type"] != "assistant" {
			continue
		}
		clock := object(m["time"])
		if got := [2]float64{clock["created"].(float64), clock["completed"].(float64)}; got != want[str(m["id"])] {
			t.Errorf("%s: %v, want %v", m["id"], got, want[str(m["id"])])
		}
		delete(want, str(m["id"]))
	}
	if len(want) > 0 {
		t.Errorf("no answer %v", want)
	}
	if got := turn.messageOf(hidden); got != "t1-1" {
		t.Errorf("the hidden thoughts are in %q", got)
	}
}
