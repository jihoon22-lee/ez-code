package ade

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// ompSignalAdapter is an adapter with one running session. Its updates have the
// shapes OMP 19.8.0 and 19.8.11 sent while a scripted local model used tools.
func ompSignalAdapter(t *testing.T, stored ...string) (*ompACPAdapter, func(string), func() []obj) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "2026-12-23T00-00-00-000Z_native.jsonl")
	lines := append([]string{`{"type":"session","version":3,"id":"native","timestamp":"2026-12-23T00:00:00.000Z","cwd":"/work"}`,
		`{"type":"message","id":"u1","parentId":null,"timestamp":"2026-12-23T00:00:01.000Z","message":{"role":"user","content":"go"}}`}, stored...)
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sess := &ompSessionState{ID: "public", ACPID: "native", Active: true, TurnID: "msg_turn", FilePath: file}
	a := &ompACPAdapter{hub: newProviderSSEHub(), sessions: map[string]*ompSessionState{"public": sess, "native": sess}}
	send := func(update string) {
		t.Helper()
		var body obj
		if err := json.Unmarshal([]byte(update), &body); err != nil {
			t.Fatal(err)
		}
		a.handleSessionUpdate(obj{"sessionId": "native", "update": body})
	}
	return a, send, hubEvents(t, a.hub)
}

func eventsOf(events []obj, typ string) (out []obj) {
	for _, e := range events {
		if e["type"] == typ {
			out = append(out, object(e["data"]))
		}
	}
	return out
}

func storedAssistant(id string, blocks ...string) string {
	return `{"type":"message","id":"` + id + `","timestamp":"2026-12-23T00:00:02.000Z","message":{"role":"assistant","content":[` + strings.Join(blocks, ",") + `]}}`
}

func storedCall(id, name string) string {
	return `{"type":"toolCall","id":"` + id + `","name":"` + name + `","arguments":{}}`
}

const storedText = `{"type":"text","text":"Starting."}`

func ompChunk(id, text string) string {
	return `{"sessionUpdate":"agent_message_chunk","messageId":"` + id + `","content":{"type":"text","text":"` + text + `"}}`
}

func ompCallStart(id, name string) string {
	return `{"sessionUpdate":"tool_call","toolCallId":"` + id + `","name":"` + name + `","title":"` + name + `","kind":"execute","status":"pending","rawInput":{"command":"go test ./..."}}`
}

func ompCallDone(id string) string {
	return `{"sessionUpdate":"tool_call_update","toolCallId":"` + id + `","status":"completed","rawOutput":{"content":[],"details":{}},"content":[{"type":"content","content":{"type":"text","text":"ok"}}]}`
}

// A tool call names no message. A message that only calls tools announces
// nothing at all, so its calls used to join the message before it.
func TestOMPToolCallsBelongToTheMessageThatMadeThem(t *testing.T) {
	a, send, events := ompSignalAdapter(t,
		storedAssistant("e1", storedText, storedCall("c1", "todo")),
		storedAssistant("e2", storedCall("c2", "bash"), storedCall("c3", "bash")),
		storedAssistant("e3", storedCall("c4", "write")),
		storedAssistant("e4", storedText))
	send(ompChunk("live-1", "Starting."))
	send(ompCallStart("c1", "todo"))
	send(ompCallDone("c1"))
	// Two calls of one message run one after the other.
	send(ompCallStart("c2", "bash"))
	send(ompCallDone("c2"))
	send(ompCallStart("c3", "bash"))
	send(ompCallDone("c3"))
	send(ompCallStart("c4", "write"))
	send(ompChunk("live-4", "Done."))
	send(ompCallDone("c4"))

	got := events()
	message := map[string]string{}
	for _, call := range eventsOf(got, "session.tool.called") {
		message[str(call["id"])] = str(call["assistantMessageID"])
	}
	if message["c1"] != "live-1" || message["c2"] == "" || message["c2"] == "live-1" || message["c3"] != message["c2"] || message["c4"] == "" || message["c4"] == message["c2"] {
		t.Fatalf("calls joined the wrong message: %v", message)
	}
	var steps []string
	for _, step := range eventsOf(got, "session.step.started") {
		steps = append(steps, str(step["assistantMessageID"]))
	}
	if want := []string{"live-1", message["c2"], message["c4"], "live-4"}; !slices.Equal(steps, want) {
		t.Fatalf("steps = %v, want %v", steps, want)
	}
	// A result belongs to the call's message, also after a later one began.
	for _, done := range eventsOf(got, "session.tool.success") {
		if done["assistantMessageID"] != message[str(done["id"])] {
			t.Fatalf("result left its message: %v", done)
		}
	}
	// The stored history then shows each step under the ID the stream used.
	items := []obj{{"id": "u1", "type": "user", "text": "go"}, {"id": "e1", "type": "assistant"}, {"id": "e2", "type": "assistant"}, {"id": "e3", "type": "assistant"}, {"id": "e4", "type": "assistant"}}
	links := append([]agentMessageLink{{public: "msg_turn", digest: handoffDigest("go")}}, a.store.links["public"]...)
	linkAgentMessages(items, links)
	for i, want := range append([]string{"msg_turn"}, steps...) {
		if items[i]["id"] != want {
			t.Fatalf("stored message %d = %v, want %s", i, items[i], want)
		}
	}
}

func TestOMPTurnMayStartWithAToolCall(t *testing.T) {
	_, send, events := ompSignalAdapter(t, storedAssistant("e1", storedCall("c1", "bash")))
	send(ompCallStart("c1", "bash"))
	got := events()
	calls, steps := eventsOf(got, "session.tool.called"), eventsOf(got, "session.step.started")
	if len(calls) != 1 || len(steps) != 1 || str(calls[0]["assistantMessageID"]) == "" || calls[0]["assistantMessageID"] != steps[0]["assistantMessageID"] {
		t.Fatalf("the first call has no step: %v", got)
	}
}

// Without a stored entry the call stays with the message the stream is in.
func TestOMPToolCallWithoutAStoredMessage(t *testing.T) {
	_, send, events := ompSignalAdapter(t)
	send(ompChunk("live-1", "Starting."))
	send(ompCallStart("c1", "bash"))
	send(ompCallStart("c2", "bash"))
	for _, call := range eventsOf(events(), "session.tool.called") {
		if call["assistantMessageID"] != "live-1" {
			t.Fatalf("call = %v", call)
		}
	}
}

func TestOMPToolEventsCarryTheToolName(t *testing.T) {
	_, send, events := ompSignalAdapter(t, storedAssistant("e1", storedCall("c1", "bash")))
	send(ompCallStart("c1", "bash"))
	send(`{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"failed","content":[{"type":"content","content":{"type":"text","text":"exit 1"}}]}`)
	got := events()
	called, failed := eventsOf(got, "session.tool.called"), eventsOf(got, "session.tool.failed")
	if len(called) != 1 || called[0]["name"] != "bash" || object(called[0]["input"])["command"] != "go test ./..." {
		t.Fatalf("called = %v", called)
	}
	if len(failed) != 1 || failed[0]["name"] != "bash" || failed[0]["error"] != "exit 1" {
		t.Fatalf("failed = %v", failed)
	}
}

func TestOMPReportsPlanNoticeAndSubagents(t *testing.T) {
	_, send, events := ompSignalAdapter(t, storedAssistant("e1", storedCall("c1", "task")))
	send(`{"sessionUpdate":"plan","entries":[{"content":"Write notes","priority":"medium","status":"completed"},{"content":"Run checks","priority":"medium","status":"in_progress"}]}`)
	send(ompCallStart("c1", "task"))
	send(`{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"in_progress","rawOutput":{"content":[],"details":{"progress":[{"index":0,"id":"Reader","agent":"explore","status":"running","task":"Complete assignment thoroughly:\n\nLook at README","assignment":"Look at README","recentTools":[],"toolCount":1,"tokens":32,"cost":0.5,"durationMs":12,"resolvedModelIdentity":"mock/mock-llm","currentTool":"read","currentToolArgs":"README.md","currentToolStartMs":1798026112895}],"async":{"state":"running"}}}}`)
	send(`{"sessionUpdate":"user_message_chunk","messageId":"note-1","content":{"type":"text","text":"Background job Reader finished after 644ms: Reader"}}`)
	send(ompChunk("live-2", "Reader finished."))
	got := events()

	plan := eventsOf(got, "session.plan.updated")
	if len(plan) != 1 || len(rows(plan[0]["entries"])) != 2 {
		t.Fatalf("plan = %v", plan)
	}
	if entry := object(rows(plan[0]["entries"])[1]); entry["content"] != "Run checks" || entry["status"] != "in_progress" {
		t.Fatalf("entry = %v", entry)
	}
	agents := eventsOf(got, "session.subagent.updated")
	if len(agents) != 1 || agents[0]["id"] != "c1" || str(agents[0]["assistantMessageID"]) == "" {
		t.Fatalf("subagents = %v", agents)
	}
	agent := object(rows(agents[0]["agents"])[0])
	want := obj{"id": "Reader", "name": "Reader", "agent": "explore", "task": "Look at README", "status": "running", "tool": "read", "target": "README.md",
		"toolStarted": float64(1798026112895), "toolCount": float64(1), "tokens": float64(32), "cost": 0.5, "durationMs": float64(12), "model": "mock/mock-llm"}
	for key, want := range want {
		if agent[key] != want {
			t.Errorf("subagent %s = %v, want %v", key, agent[key], want)
		}
	}
	notes := eventsOf(got, "session.notice")
	if len(notes) != 1 || notes[0]["message"] != "Background job Reader finished after 644ms: Reader" || notes[0]["level"] != "info" {
		t.Fatalf("notices = %v", notes)
	}
	// The note is OMP's own message; the next answer is not part of it.
	if steps := eventsOf(got, "session.step.started"); len(steps) != 2 || steps[1]["assistantMessageID"] != "live-2" {
		t.Fatalf("steps = %v", steps)
	}
}

// When a run ends with open items, OMP repeats them without the finished ones.
func TestOMPReminderKeepsFinishedItems(t *testing.T) {
	_, send, events := ompSignalAdapter(t)
	entry := func(content, status string) string {
		return `{"content":"` + content + `","priority":"medium","status":"` + status + `"}`
	}
	plan := func(entries ...string) string {
		return `{"sessionUpdate":"plan","entries":[` + strings.Join(entries, ",") + `]}`
	}
	done, open := entry("one", "completed"), entry("two", "in_progress")
	for _, tc := range []struct {
		name, update string
		want         int
	}{
		{"first plan", plan(done, open), 2},
		{"reminder", plan(open), 0},
		{"the open item is finished", plan(done, entry("two", "completed")), 2},
		{"new, shorter plan", plan(entry("three", "pending")), 1},
		{"cleared", plan(), 0},
	} {
		send(tc.update)
		got := eventsOf(events(), "session.plan.updated")
		if sent := tc.name != "reminder"; sent != (len(got) == 1) || sent && len(rows(got[0]["entries"])) != tc.want {
			t.Fatalf("%s: %v", tc.name, got)
		}
	}
}

// session/load repeats the conversation before the first prompt.
func TestOMPReplayIsNotStreamed(t *testing.T) {
	a, send, events := ompSignalAdapter(t, storedAssistant("e1", storedCall("c1", "task")))
	a.sessions["public"].Active = false
	send(ompChunk("old", "Before."))
	send(`{"sessionUpdate":"user_message_chunk","messageId":"old-user","content":{"type":"text","text":"Earlier prompt"}}`)
	send(ompCallStart("c1", "task"))
	send(`{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"completed","rawOutput":{"details":{"progress":[{"id":"Reader","status":"completed"}]}}}`)
	if got := events(); len(got) != 0 {
		t.Fatalf("replay reached the stream: %v", got)
	}
	// A plan is the session's current state, not a repeated message.
	send(`{"sessionUpdate":"plan","entries":[]}`)
	if got := eventsOf(events(), "session.plan.updated"); len(got) != 1 || len(rows(got[0]["entries"])) != 0 {
		t.Fatalf("cleared plan = %v", got)
	}
}
