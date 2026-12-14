package ade

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Strings that stand for conversation content: none may reach the receiver.
const (
	turnSecretPrompt = "secret-prompt-text-7f3a"
	turnSecretPath   = "/home/someone/secret-project/credentials.env"
	turnSecretResult = "secret-tool-result-9c21"
	turnSecretError  = "secret-tool-error-4b88"
	turnSecretTitle  = "secret-session-title-1d0e"
)

func withSettle(t *testing.T, d time.Duration) {
	t.Helper()
	previous := telemetrySettle
	telemetrySettle = d
	t.Cleanup(func() { telemetrySettle = previous })
}

// turnRow stores one response of a turn as the ledger does, with its agent.
func (h *telemetryHarness) turnRow(session, message, parent, agent string, created, completed int64) {
	h.t.Helper()
	_, err := h.db.Exec(`INSERT INTO usage_ledger(session,message_id,project,workspace,provider,native,model,agent,created,completed,
		input,output,reasoning,cache_read,cache_write,parent_message) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		session, message, "proj", "ws", "provider-v2", "ses_1", "demo/demo", agent, created, completed, 400, 280, 60, 800, 0, parent)
	if err != nil {
		h.t.Fatal(err)
	}
}

// toolEvents feeds a tool call through the execution tracker the way the
// Native stream reports it, with arguments and a result or error that must
// stay inside the Daemon.
func toolEvents(tracker *executionTracker, message, call, name string, at int64, failed bool) {
	p := &Provider{epoch: "epoch-1"}
	seq := float64(at)
	send := func(typ string, created int64, data obj) {
		data["sessionID"], data["assistantMessageID"], data["id"] = "ses_1", message, call
		seq++
		tracker.apply(p, Session{}, typ, data, obj{"id": "evt_" + call + typ, "created": float64(created), "durable": obj{"seq": seq}})
	}
	send("session.tool.input.started", at, obj{"name": name})
	send("session.tool.called", at+10, obj{"input": obj{"path": turnSecretPath, "prompt": turnSecretPrompt}, "executed": true})
	if failed {
		send("session.tool.failed", at+40, obj{"error": obj{"type": "unknown", "message": turnSecretError}, "executed": true})
	} else {
		send("session.tool.success", at+40, obj{"content": []obj{{"type": "text", "text": turnSecretResult}}, "executed": true})
	}
}

func (h *telemetryHarness) queue(tracker *executionTracker, session string) {
	h.t.Helper()
	h.tel.queueTools(context.Background(), map[string][]ExecutionItem{session: tracker.items()})
}

func (h *telemetryHarness) count(query string, args ...any) int {
	h.t.Helper()
	var n int
	if err := h.db.QueryRow(query, args...).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

func attributeMap(t *testing.T, span otlpSpan) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, a := range span.Attributes {
		if _, dup := got[a.Key]; dup {
			t.Fatalf("%s twice in %s", a.Key, span.Name)
		}
		if a.Value.String == nil {
			t.Fatalf("%s of %s is not a string", a.Key, span.Name)
		}
		got[a.Key] = *a.Value.String
	}
	return got
}

func nanos(ms int64) string { return strconv.FormatInt(ms*int64(time.Millisecond), 10) }

func TestTelemetryTurnToolAndChatSpansFormOneTrace(t *testing.T) {
	withSettle(t, 30*time.Second)
	h := newTelemetryHarness(t)
	rec, server := newReceiver(t, nil)
	base := time.Now().Add(-10 * time.Minute).UnixMilli()
	h.enable(server.URL, nil, base-1000)
	// One turn: a response that called two tools, then the answer.
	h.turnRow("s1", "msg_a1", "msg_u1", "build", base+100, base+1000)
	h.turnRow("s1", "msg_a2", "msg_u1", "build", base+1100, base+2000)
	var tracker executionTracker
	tracker.advance("epoch-1")
	toolEvents(&tracker, "msg_a1", "call_read", "read", base+500, false)
	toolEvents(&tracker, "msg_a1", "call_bash", "bash", base+600, true)
	// Not tool calls, or not ones that can be named: nothing is queued.
	tracker.put(ExecutionItem{ID: "job:j1", Kind: "job", Status: "succeeded", Title: turnSecretTitle, Source: "sse", Observed: base + 700})
	tracker.put(ExecutionItem{ID: "tool:msg_a1:call_anon", Message: "msg_a1", Part: "call_anon", Kind: "tool", Status: "succeeded", Source: "sse", Observed: base + 700})
	tracker.put(ExecutionItem{ID: "tool:msg_a1:call_open", Message: "msg_a1", Part: "call_open", Kind: "tool", Status: "running", Title: "grep", Source: "sse", Observed: base + 700})
	h.queue(&tracker, "s1")
	if n := h.count("SELECT count(*) FROM usage_tool_export"); n != 2 {
		t.Fatalf("%d tool calls queued", n)
	}

	h.tel.round(context.Background())
	if len(rec.requests) != 1 {
		t.Fatalf("%d requests: a turn, its responses and its tools go in one batch", len(rec.requests))
	}
	spans := rec.spans()
	if len(spans) != 5 {
		t.Fatalf("%d spans", len(spans))
	}
	trace, turnID := otlpID(16, "trace", "s1", "msg_u1"), otlpID(8, "turn", "s1", "msg_u1")
	turns := rec.named("invoke_agent")
	if len(turns) != 1 {
		t.Fatalf("turns %+v", turns)
	}
	turn := turns[0]
	if turn.Name != "invoke_agent build" || turn.Kind != 1 || turn.TraceID != trace || turn.SpanID != turnID || turn.ParentSpanID != "" ||
		turn.Start != nanos(base+100) || turn.End != nanos(base+2000) || turn.Status != nil {
		t.Fatalf("turn span %+v", turn)
	}
	if got := attributeMap(t, turn); len(got) != 3 || got["gen_ai.operation.name"] != "invoke_agent" ||
		got["gen_ai.conversation.id"] != "ses_1" || got["gen_ai.agent.name"] != "build" {
		t.Fatalf("turn attributes %v", got)
	}
	chats := rec.named("chat ")
	if len(chats) != 2 {
		t.Fatalf("chats %+v", chats)
	}
	for _, chat := range chats {
		if chat.TraceID != trace || chat.ParentSpanID != turnID || chat.Kind != 3 {
			t.Fatalf("chat span outside its turn: %+v", chat)
		}
	}
	tools := map[string]otlpSpan{}
	for _, span := range rec.named("execute_tool ") {
		tools[span.Name] = span
	}
	read, bash := tools["execute_tool read"], tools["execute_tool bash"]
	if len(tools) != 2 || read.Kind != 1 || read.TraceID != trace || read.ParentSpanID != turnID || read.SpanID != otlpID(8, "tool", "s1", "call_read") ||
		read.Start != nanos(base+500) || read.End != nanos(base+540) || read.Status != nil {
		t.Fatalf("tool spans %+v", tools)
	}
	if got := attributeMap(t, read); len(got) != 3 || got["gen_ai.operation.name"] != "execute_tool" || got["gen_ai.tool.name"] != "read" ||
		got["gen_ai.tool.call.id"] != "call_read" {
		t.Fatalf("tool attributes %v", got)
	}
	// A failed call: status ERROR and a fixed error.type, never its message.
	if bash.Status == nil || bash.Status.Code != 2 || bash.Status.Message != "" || bash.SpanID != otlpID(8, "tool", "s1", "call_bash") ||
		bash.Start != nanos(base+600) || bash.End != nanos(base+640) {
		t.Fatalf("failed tool %+v", bash)
	}
	if got := attributeMap(t, bash); len(got) != 4 || got["error.type"] != "tool_error" || got["gen_ai.tool.name"] != "bash" {
		t.Fatalf("failed tool attributes %v", got)
	}
	// Spans carry no part of the conversation: no prompt, argument, path,
	// result, error message or title.
	raw := string(rec.requests[0].raw)
	for _, secret := range []string{turnSecretPrompt, turnSecretPath, turnSecretResult, turnSecretError, turnSecretTitle, "secret"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("%q reached the receiver: %s", secret, raw)
		}
	}
	// Built again from the same session and IDs, the spans carry the same IDs.
	if turnSpan(telemetryTurn{Session: "s1", Turn: "msg_u1"}).SpanID != turnID || toolSpan(telemetryTool{Session: "s1", Call: "call_read", Turn: "msg_u1", Ended: 1}).SpanID != read.SpanID {
		t.Fatal("IDs are not derived deterministically")
	}
	if status := h.tel.status(context.Background()); status["pending"] != int64(0) || status["exported"] != int64(5) {
		t.Fatalf("status %v", status)
	}
}

func TestTelemetryTurnIsSentOnceItSettlesAndOnlyOnce(t *testing.T) {
	withSettle(t, 2*time.Second)
	h := newTelemetryHarness(t)
	rec, server := newReceiver(t, nil)
	now := time.Now().UnixMilli()
	h.enable(server.URL, nil, now-60_000)
	h.turnRow("s1", "msg_a1", "msg_u1", "build", now-3000, now-500)
	h.turnRow("s1", "msg_a2", "msg_u1", "build", now-400, 0) // still answering
	var tracker executionTracker
	tracker.advance("epoch-1")
	toolEvents(&tracker, "msg_a1", "call_1", "read", now-2000, false)
	h.queue(&tracker, "s1")

	// A response of the turn is still open: its finished response is sent,
	// the turn and its tool wait, and neither counts as owed.
	wait := h.tel.round(context.Background())
	if len(rec.named("chat ")) != 1 || len(rec.named("invoke_agent")) != 0 || len(rec.named("execute_tool")) != 0 || wait != telemetryIdle {
		t.Fatalf("spans %+v, wait %v", rec.spans(), wait)
	}
	if status := h.tel.status(context.Background()); status["pending"] != int64(0) {
		t.Fatalf("status %v", status)
	}
	// Completed just now: owed, but not sent until nothing new has completed
	// for telemetrySettle; the exporter wakes up for it.
	done := time.Now().UnixMilli()
	if _, err := h.db.Exec("UPDATE usage_ledger SET completed=? WHERE message_id='msg_a2'", done); err != nil {
		t.Fatal(err)
	}
	wait = h.tel.round(context.Background())
	if len(rec.named("chat ")) != 2 || len(rec.named("invoke_agent")) != 0 || len(rec.named("execute_tool")) != 0 {
		t.Fatalf("a turn was sent before it settled: %+v", rec.spans())
	}
	if wait <= 0 || wait > 2*time.Second+time.Millisecond {
		t.Fatalf("waits %v for a turn that settles within 2s", wait)
	}
	if status := h.tel.status(context.Background()); status["pending"] != int64(2) {
		t.Fatalf("the settling turn and its tool are not owed: %v", status)
	}
	time.Sleep(wait)
	h.tel.round(context.Background())
	if len(rec.named("invoke_agent")) != 1 || len(rec.named("execute_tool")) != 1 {
		t.Fatalf("after settling: %+v", rec.spans())
	}
	if n := h.count("SELECT count(*) FROM usage_turn_export WHERE session='s1' AND turn='msg_u1' AND accepted=1"); n != 1 {
		t.Fatal("the turn was not recorded")
	}
	// Not again, also after the Daemon starts again.
	h.queue(&tracker, "s1")
	h.tel.round(context.Background())
	again, err := openTelemetry(h.tel.root, "0.8.0-test", h.db, func(string, string, diagEvent) {})
	if err != nil {
		t.Fatal(err)
	}
	again.settings = h.tel.settings
	again.round(context.Background())
	again.queueTools(context.Background(), map[string][]ExecutionItem{"s1": tracker.items()})
	again.round(context.Background())
	if n := len(rec.spans()); n != 4 {
		t.Fatalf("%d spans: something was sent twice", n)
	}
	ids := map[string]bool{}
	for _, span := range rec.spans() {
		if ids[span.SpanID] {
			t.Fatalf("%s sent twice", span.Name)
		}
		ids[span.SpanID] = true
	}
	if status := again.status(context.Background()); status["pending"] != int64(0) {
		t.Fatalf("status %v", status)
	}
}

// On OpenCode 2.4.3 a sub-agent's result starts another run in the same
// turn, after the turn may have been sent. Its response and tools join the
// trace under the turn already sent; the turn is not sent again.
func TestTelemetryLateRowsJoinASentTurn(t *testing.T) {
	withSettle(t, 30*time.Second)
	h := newTelemetryHarness(t)
	rec, server := newReceiver(t, nil)
	base := time.Now().Add(-10 * time.Minute).UnixMilli()
	h.enable(server.URL, nil, base-1000)
	h.turnRow("s1", "msg_a1", "msg_u1", "build", base, base+1000)
	h.tel.round(context.Background())
	if len(rec.named("invoke_agent")) != 1 {
		t.Fatalf("spans %+v", rec.spans())
	}
	h.turnRow("s1", "msg_a2", "msg_u1", "build", base+60_000, base+61_000)
	var tracker executionTracker
	tracker.advance("epoch-1")
	toolEvents(&tracker, "msg_a2", "call_late", "read", base+60_100, false)
	h.queue(&tracker, "s1")
	h.tel.round(context.Background())
	h.tel.round(context.Background())
	turnID := otlpID(8, "turn", "s1", "msg_u1")
	if len(rec.named("invoke_agent")) != 1 || len(rec.named("chat ")) != 2 || len(rec.named("execute_tool")) != 1 {
		t.Fatalf("spans %+v", rec.spans())
	}
	if late := rec.named("execute_tool")[0]; late.ParentSpanID != turnID || late.TraceID != otlpID(16, "trace", "s1", "msg_u1") {
		t.Fatalf("late tool %+v", late)
	}
	if status := h.tel.status(context.Background()); status["pending"] != int64(0) {
		t.Fatalf("status %v", status)
	}
}

func TestTelemetryTurnsAndToolsFollowTheSettings(t *testing.T) {
	withSettle(t, 0)
	h := newTelemetryHarness(t)
	rec, server := newReceiver(t, nil)
	base := time.Now().Add(-10 * time.Minute).UnixMilli()
	h.turnRow("s1", "msg_a1", "msg_u1", "build", base, base+1000)
	var tracker executionTracker
	tracker.advance("epoch-1")
	toolEvents(&tracker, "msg_a1", "call_off", "read", base+100, false)
	// Off: nothing is queued or sent.
	h.queue(&tracker, "s1")
	if wait := h.tel.round(context.Background()); wait != time.Hour || len(rec.requests) != 0 || h.count("SELECT count(*) FROM usage_tool_export") != 0 {
		t.Fatalf("sent or queued while off: wait %v, %d requests", wait, len(rec.requests))
	}
	// Turned on after that turn and tool ended: still nothing.
	since := base + 5000
	h.enable(server.URL, nil, since)
	h.queue(&tracker, "s1")
	h.tel.round(context.Background())
	if len(rec.requests) != 0 || h.count("SELECT count(*) FROM usage_tool_export") != 0 {
		t.Fatalf("what ended before the export was turned on was sent: %+v", rec.spans())
	}
	if status := h.tel.status(context.Background()); status["pending"] != int64(0) {
		t.Fatalf("status %v", status)
	}
	// A turn with no response owed (no usage) is not sent either.
	if _, err := h.db.Exec(`INSERT INTO usage_ledger(session,message_id,project,workspace,provider,native,created,completed,parent_message)
		VALUES('s1','msg_z','proj','ws','provider-v2','ses_1',?,?,'msg_u2')`, since+10, since+20); err != nil {
		t.Fatal(err)
	}
	h.tel.round(context.Background())
	if len(rec.requests) != 0 {
		t.Fatalf("a turn without usage was sent: %+v", rec.spans())
	}
	// What ends after: sent, under a turn that has no agent name when its
	// responses disagree.
	h.turnRow("s1", "msg_a3", "msg_u3", "build", since+100, since+200)
	h.turnRow("s1", "msg_a4", "msg_u3", "plan", since+300, since+400)
	toolEvents(&tracker, "msg_a3", "call_on", "glob", since+150, false)
	h.queue(&tracker, "s1")
	h.tel.round(context.Background())
	turns := rec.named("invoke_agent")
	if len(turns) != 1 || turns[0].Name != "invoke_agent" || len(rec.named("execute_tool glob")) != 1 || len(rec.named("chat ")) != 2 {
		t.Fatalf("spans %+v", rec.spans())
	}
	if got := attributeMap(t, turns[0]); len(got) != 2 || got["gen_ai.agent.name"] != "" {
		t.Fatalf("turn attributes %v", got)
	}
	// Turned off and on again: a call queued before is not sent.
	toolEvents(&tracker, "msg_a3", "call_between", "read", since+500, false)
	h.queue(&tracker, "s1")
	h.enable(server.URL, nil, time.Now().UnixMilli())
	h.tel.round(context.Background())
	if len(rec.named("execute_tool")) != 1 {
		t.Fatalf("a call queued before the export was turned on again was sent: %+v", rec.spans())
	}
}

// Retries are those of stage 1: nothing is recorded while the receiver
// cannot take the batch, and the same spans go once it can.
func TestTelemetryTurnsAndToolsAreRetriedLikeResponses(t *testing.T) {
	withSettle(t, 0)
	h := newTelemetryHarness(t)
	rec, server := newReceiver(t, func(w http.ResponseWriter, n int) {
		if n == 1 {
			w.WriteHeader(503)
			return
		}
		w.Write([]byte("{}"))
	})
	base := time.Now().Add(-10 * time.Minute).UnixMilli()
	h.enable(server.URL, nil, base-1000)
	h.turnRow("s1", "msg_a1", "msg_u1", "", base, base+1000)
	var tracker executionTracker
	tracker.advance("epoch-1")
	toolEvents(&tracker, "msg_a1", "call_1", "read", base+100, false)
	h.queue(&tracker, "s1")
	if wait := h.tel.round(context.Background()); wait <= 0 {
		t.Fatalf("wait %v after a 503", wait)
	}
	if h.count("SELECT count(*) FROM usage_turn_export")+h.count("SELECT count(*) FROM usage_tool_export WHERE exported>0") != 0 {
		t.Fatal("a batch the receiver could not take was recorded")
	}
	h.tel.mu.Lock()
	h.tel.retryAt = time.Time{}
	h.tel.mu.Unlock()
	h.tel.round(context.Background())
	h.tel.round(context.Background())
	if len(rec.requests) != 2 {
		t.Fatalf("%d requests", len(rec.requests))
	}
	names := func(request receivedRequest) []string {
		out := []string{}
		for _, span := range request.body.ResourceSpans[0].ScopeSpans[0].Spans {
			out = append(out, span.SpanID)
		}
		slices.Sort(out)
		return out
	}
	if first, second := names(rec.requests[0]), names(rec.requests[1]); !slices.Equal(first, second) || len(first) != 3 {
		t.Fatalf("the retry differs: %v %v", first, second)
	}
	// No agent name: the turn span is just "invoke_agent".
	if turns := rec.named("invoke_agent"); turns[0].Name != "invoke_agent" {
		t.Fatalf("%+v", turns)
	}
	if h.count("SELECT count(*) FROM usage_tool_export WHERE exported>0 AND accepted=1") != 1 {
		t.Fatal("the tool call was not recorded as sent")
	}
}

func TestToolItemsKeepWhenTheyWereFirstSeen(t *testing.T) {
	var tracker executionTracker
	tracker.advance("epoch-1")
	p := &Provider{epoch: "epoch-1"}
	rest := func(typ string, created int64) {
		tracker.apply(p, Session{}, typ, obj{"assistantMessageID": "m1", "id": "c1", "name": "read"}, obj{"source": "rest", "created": float64(created)})
	}
	// A REST replay can bring the end before the start.
	rest("session.tool.success", 150)
	if row := tracker.row("tool:m1:c1"); row == nil || row.Started != 150 {
		t.Fatalf("%+v", row)
	}
	rest("session.tool.input.started", 100)
	rest("session.tool.called", 120)
	row := tracker.row("tool:m1:c1")
	if row.Started != 100 || row.Status != "succeeded" || row.Observed != 150 {
		t.Fatalf("%+v", row)
	}
	// Stored as before ("started"), so v0.7.1 reads the same trackers.
	raw, _ := json.Marshal(tracker.items())
	if !strings.Contains(string(raw), `"started":100`) {
		t.Fatalf("%s", raw)
	}
	var restored executionTracker
	var items []ExecutionItem
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatal(err)
	}
	restored.restore(items)
	if again := restored.row("tool:m1:c1"); again == nil || again.Started != 100 {
		t.Fatalf("%+v", again)
	}
	// Only tool items: a job keeps no start of this kind.
	tracker.put(ExecutionItem{ID: "job:j", Kind: "job", Status: "running", Source: "sse", Observed: 5})
	if tracker.row("job:j").Started != 0 {
		t.Fatal("a job item was given a start")
	}
}

// The Daemon queues the tool calls a tracker saw end when it saves the
// trackers, so a call is sent even after the tracker has evicted it.
func TestSavedTrackersQueueTheirEndedToolCalls(t *testing.T) {
	s := newState()
	reg, projects, err := openProjects(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()
	s.registry = reg
	if _, err := initUsageLedger(reg.db); err != nil {
		t.Fatal(err)
	}
	if s.telemetry, err = openTelemetry(t.TempDir(), "0.8.0-test", reg.db, func(string, string, diagEvent) {}); err != nil {
		t.Fatal(err)
	}
	project := projects[0]
	s.projects[project.ID] = project
	p := inactiveProvider(Config{ID: "p", Protocol: "v2", Profile: t.TempDir()})
	s.controls = map[string]*providerControl{"p": {config: p.Config}}
	s.providers["p"] = p
	row := Session{Key: "p~s", Native: "s", Provider: "p", Project: project.ID, Workspace: project.Workspaces[0].ID}
	s.sessions[row.Key] = row
	tool := func(call, typ string, at int64) {
		s.observeExecutionEvent(p, row, typ, obj{"sessionID": "s", "assistantMessageID": "msg_a", "id": call, "name": "read"},
			obj{"id": "evt_" + call + typ, "created": float64(at)})
	}
	base := time.Now().UnixMilli()
	tool("call_off", "session.tool.input.started", base)
	tool("call_off", "session.tool.success", base+5)
	if err := s.persistProvider("p", true); err != nil {
		t.Fatal(err)
	}
	queued := func() int {
		var n int
		if err := reg.db.QueryRow("SELECT count(*) FROM usage_tool_export").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if queued() != 0 {
		t.Fatal("a tool call was queued while the export was off")
	}
	s.telemetry.settings = telemetrySettings{Enabled: true, Endpoint: "http://127.0.0.1:4318/v1/traces", Since: base + 10}
	tool("call_on", "session.tool.input.started", base+20)
	tool("call_open", "session.tool.input.started", base+20)
	if err := s.persistProvider("p", false); err != nil {
		t.Fatal(err)
	}
	if queued() != 0 {
		t.Fatal("a running tool call was queued")
	}
	tool("call_on", "session.tool.failed", base+30)
	if err := s.persistProvider("p", false); err != nil {
		t.Fatal(err)
	}
	var call, name, status string
	var started, ended int64
	if err := reg.db.QueryRow("SELECT call_id, name, status, started, ended FROM usage_tool_export").Scan(&call, &name, &status, &started, &ended); err != nil ||
		call != "call_on" || name != "read" || status != "failed" || started != base+20 || ended != base+30 {
		t.Fatalf("%s %s %s %d %d %v", call, name, status, started-base, ended-base, err)
	}
}

// daemonView is the Daemon state the exporter asks about sessions: one
// Provider "p" whose process, stream and reconciliation a test drives through
// the same calls refreshNative and monitor make.
type daemonView struct {
	t *testing.T
	s *State
	p *Provider
}

func newDaemonView(h *telemetryHarness) *daemonView {
	h.t.Helper()
	s := newState()
	p := inactiveProvider(Config{ID: "p", Protocol: "v2"})
	s.controls = map[string]*providerControl{"p": {config: p.Config, lifecycle: "running"}}
	s.providers["p"] = p
	ledger, err := initUsageLedger(h.db)
	if err != nil {
		h.t.Fatal(err)
	}
	s.usage = ledger
	h.tel.idle = s.knownIdle
	return &daemonView{t: h.t, s: s, p: p}
}

// online: the process answers and its stream connects; reconciled says
// whether a reconcile then read Native without error.
func (d *daemonView) online(reconciled bool) {
	d.s.mu.Lock()
	d.s.health["p"] = Health{Process: true, API: true}
	d.s.mu.Unlock()
	d.s.streamConnected(d.p)
	d.s.mu.Lock()
	d.s.health["p"] = Health{Process: true, API: true, Stream: true}
	d.s.mu.Unlock()
	if reconciled {
		d.s.markReconciled(d.p, d.s.reconcileConnection(d.p))
	}
}

func (d *daemonView) lifecycle(phase string, health Health) {
	d.s.mu.Lock()
	d.s.controls["p"].lifecycle = phase
	d.s.health["p"] = health
	d.s.mu.Unlock()
}

func (d *daemonView) session(key, status string, attention Attention) {
	d.s.mu.Lock()
	d.s.sessions[key] = Session{Key: key, Native: "ses_1", Provider: "p", Project: "proj", Status: status, Attention: attention}
	d.s.mu.Unlock()
}

var knownNone = Attention{Known: true}

// openTurn stores a turn whose first response completed long ago and whose
// second (another agent) never will, with a tool call on each.
func openTurn(h *telemetryHarness, session string, base int64) *executionTracker {
	h.turnRow(session, "msg_a1", "msg_u1", "build", base, base+1000)
	h.turnRow(session, "msg_a2", "msg_u1", "plan", base+1100, 0)
	tracker := &executionTracker{}
	tracker.advance("epoch-1")
	toolEvents(tracker, "msg_a1", "call_1", "read", base+500, false)
	toolEvents(tracker, "msg_a2", "call_2", "grep", base+1500, false)
	h.queue(tracker, session)
	return tracker
}

// settledRound runs rounds until the exporter has nothing that settles within
// the wait it reports, sleeping through that wait once.
func settledRound(h *telemetryHarness) {
	h.t.Helper()
	if wait := h.tel.round(context.Background()); wait < telemetryIdle {
		time.Sleep(wait)
		h.tel.round(context.Background())
	}
}

func TestTelemetryOpenResponseOfAnIdleSessionReleasesItsTurn(t *testing.T) {
	withSettle(t, 300*time.Millisecond)
	h := newTelemetryHarness(t)
	rec, server := newReceiver(t, nil)
	base := time.Now().Add(-10 * time.Minute).UnixMilli()
	h.enable(server.URL, nil, base-1000)
	openTurn(h, "p~s1", base)
	d := newDaemonView(h)
	d.online(true)
	d.session("p~s1", "idle", knownNone)

	// The ledger still owes a read of the session: its response may yet be
	// stamped completed, so the turn waits.
	d.s.usage.markDirty("p~s1")
	wait := h.tel.round(context.Background())
	if len(rec.named("chat ")) != 1 || len(rec.named("invoke_agent")) != 0 || len(rec.named("execute_tool")) != 0 || wait != telemetryIdle {
		t.Fatalf("spans %+v, wait %v", rec.spans(), wait)
	}
	if status := h.tel.status(context.Background()); status["pending"] != int64(0) {
		t.Fatalf("a turn the ledger owes a read is owed: %v", status)
	}
	d.s.usage.takeDirty()
	// Known idle from now: settling starts now, not from the response that
	// completed minutes ago.
	wait = h.tel.round(context.Background())
	if len(rec.named("invoke_agent")) != 0 || wait <= 0 || wait > telemetrySettle+time.Millisecond {
		t.Fatalf("sent before settling from the first idle sighting: %+v, wait %v", rec.spans(), wait)
	}
	if status := h.tel.status(context.Background()); status["pending"] != int64(3) {
		t.Fatalf("the settling turn and its tools are not owed: %v", status)
	}
	time.Sleep(wait)
	h.tel.round(context.Background())
	h.tel.round(context.Background())
	turns, chats, tools := rec.named("invoke_agent"), rec.named("chat "), rec.named("execute_tool ")
	if len(turns) != 1 || len(chats) != 1 || len(tools) != 2 {
		t.Fatalf("spans %+v", rec.spans())
	}
	trace, turnID := otlpID(16, "trace", "p~s1", "msg_u1"), otlpID(8, "turn", "p~s1", "msg_u1")
	// Times and agent are those of the completed response alone.
	turn := turns[0]
	if turn.Name != "invoke_agent build" || turn.TraceID != trace || turn.SpanID != turnID || turn.ParentSpanID != "" ||
		turn.Start != nanos(base) || turn.End != nanos(base+1000) {
		t.Fatalf("turn span %+v", turn)
	}
	if got := attributeMap(t, turn); len(got) != 3 || got["gen_ai.agent.name"] != "build" || got["gen_ai.conversation.id"] != "ses_1" {
		t.Fatalf("turn attributes %v", got)
	}
	if chats[0].SpanID != otlpID(8, "span", "p~s1", "msg_a1") || chats[0].ParentSpanID != turnID {
		t.Fatalf("chat %+v", chats[0])
	}
	for _, tool := range tools {
		if tool.TraceID != trace || tool.ParentSpanID != turnID {
			t.Fatalf("tool outside its turn: %+v", tool)
		}
	}
	if h.count("SELECT count(*) FROM usage_turn_export WHERE session='p~s1' AND turn='msg_u1'") != 1 {
		t.Fatal("the turn was not recorded")
	}
	if n := len(rec.spans()); n != 4 {
		t.Fatalf("%d spans", n)
	}
	if status := h.tel.status(context.Background()); status["pending"] != int64(0) {
		t.Fatalf("status %v", status)
	}
}

// A turn with only an open response has no completed usage: never sent.
func TestTelemetryTurnWithOnlyAnOpenResponseIsNotSent(t *testing.T) {
	withSettle(t, 0)
	h := newTelemetryHarness(t)
	rec, server := newReceiver(t, nil)
	base := time.Now().Add(-10 * time.Minute).UnixMilli()
	h.enable(server.URL, nil, base-1000)
	h.turnRow("p~s1", "msg_a1", "msg_u1", "build", base, 0)
	d := newDaemonView(h)
	d.online(true)
	d.session("p~s1", "idle", knownNone)
	h.tel.round(context.Background())
	h.tel.round(context.Background())
	if len(rec.requests) != 0 {
		t.Fatalf("spans %+v", rec.spans())
	}
}

func TestTelemetryOpenResponseOfABusySessionHoldsItsTurn(t *testing.T) {
	withSettle(t, 0)
	h := newTelemetryHarness(t)
	rec, server := newReceiver(t, nil)
	base := time.Now().Add(-10 * time.Minute).UnixMilli()
	h.enable(server.URL, nil, base-1000)
	openTurn(h, "p~s1", base)
	d := newDaemonView(h)
	d.online(true)
	held := func(what string) {
		t.Helper()
		settledRound(h)
		if len(rec.named("invoke_agent")) != 0 || len(rec.named("execute_tool")) != 0 {
			t.Fatalf("sent while %s: %+v", what, rec.spans())
		}
		if status := h.tel.status(context.Background()); status["pending"] != int64(0) {
			t.Fatalf("owed while %s: %v", what, status)
		}
	}
	d.session("p~s1", "busy", knownNone)
	held("running")
	d.session("p~s1", "retry", knownNone)
	held("retrying")
	d.session("p~s1", "idle", knownNone)
	d.s.mu.Lock()
	row := d.s.sessions["p~s1"]
	row.Compaction = SessionCompaction{State: "running"}
	d.s.sessions["p~s1"] = row
	d.s.mu.Unlock()
	held("compacting")
	d.session("p~s1", "idle", Attention{Known: true, Permissions: 1})
	held("a permission is pending")
	d.session("p~s1", "idle", Attention{})
	held("its requests are not known")
	d.session("p~s1", "idle", knownNone)
	d.s.mu.Lock()
	d.s.submitting["p~s1"] = true
	d.s.mu.Unlock()
	held("a prompt is being sent")
	d.s.mu.Lock()
	delete(d.s.submitting, "p~s1")
	d.s.mu.Unlock()
	// Idle at last: the same turn goes.
	settledRound(h)
	if len(rec.named("invoke_agent")) != 1 || len(rec.named("execute_tool")) != 2 {
		t.Fatalf("spans %+v", rec.spans())
	}
}

func TestTelemetryOpenResponseWaitsWhileTheProviderIsNotKnown(t *testing.T) {
	withSettle(t, 0)
	h := newTelemetryHarness(t)
	rec, server := newReceiver(t, nil)
	base := time.Now().Add(-10 * time.Minute).UnixMilli()
	h.enable(server.URL, nil, base-1000)
	openTurn(h, "p~s1", base)
	// One turn of a session the Daemon no longer has.
	h.turnRow("p~gone", "msg_b1", "msg_v1", "build", base, base+1000)
	h.turnRow("p~gone", "msg_b2", "msg_v1", "build", base+1100, 0)
	d := newDaemonView(h)
	d.session("p~s1", "idle", knownNone)
	held := func(what string) {
		t.Helper()
		settledRound(h)
		if len(rec.named("invoke_agent")) != 0 || len(rec.named("execute_tool")) != 0 {
			t.Fatalf("sent while %s: %+v", what, rec.spans())
		}
	}
	held("the Provider's stream never connected")
	for _, phase := range []string{"stopped", "starting", "restarting", "failed"} {
		d.lifecycle(phase, Health{})
		held("the Provider is " + phase)
	}
	d.lifecycle("running", Health{Process: true, API: true})
	held("the stream is down")
	d.online(false)
	held("the state is not reconciled")
	// Reconciled, then the stream drops and connects again: owed again.
	d.online(true)
	d.lifecycle("running", Health{Process: true, API: true})
	held("the stream dropped")
	d.online(false)
	held("the stream connected again without a reconcile")
	// A reconcile that began before the stream connected again does not count.
	stale := d.s.reconcileConnection(d.p)
	d.s.streamConnected(d.p)
	d.s.markReconciled(d.p, stale)
	held("a reconcile from the earlier connection finished")
	d.lifecycle("running", Health{Process: true, API: false, Stream: true})
	held("the API does not answer")
	d.s.mu.Lock()
	d.s.health["p"] = Health{Process: true, API: true, Stream: true}
	d.s.mu.Unlock()
	d.s.markReconciled(d.p, d.s.reconcileConnection(d.p))
	// Known: the session idle in the state goes, and so does the one no
	// longer in it, which the reconciled Provider did not list.
	settledRound(h)
	turns := rec.named("invoke_agent")
	slices.SortFunc(turns, func(a, b otlpSpan) int { return strings.Compare(a.TraceID, b.TraceID) })
	want := []string{otlpID(16, "trace", "p~s1", "msg_u1"), otlpID(16, "trace", "p~gone", "msg_v1")}
	slices.Sort(want)
	if len(turns) != 2 || turns[0].TraceID != want[0] || turns[1].TraceID != want[1] || len(rec.named("execute_tool")) != 2 {
		t.Fatalf("spans %+v", rec.spans())
	}
	if idle := d.s.knownIdle([]string{"p~s1", "p~gone", "nokey"}); len(idle) != 2 || !idle["p~s1"] || !idle["p~gone"] {
		t.Fatalf("idle %v", idle)
	}
	// Another Provider's process: its state says nothing of "p".
	d.s.mu.Lock()
	d.s.providers["p"] = inactiveProvider(d.p.Config)
	d.s.mu.Unlock()
	if idle := d.s.knownIdle([]string{"p~s1", "p~gone", "nokey"}); len(idle) != 0 {
		t.Fatalf("idle %v after the process changed", idle)
	}
}

// A session the Daemon no longer has (deleted, its Project unregistered, its
// Provider removed) runs nothing the Daemon will see: once its Provider is
// reconciled without it, or is no longer configured, its open response stops
// holding the turn, which settles from then with the times of its completed
// responses.
func TestTelemetryOpenResponseOfASessionNoLongerFollowedReleasesItsTurn(t *testing.T) {
	withSettle(t, 300*time.Millisecond)
	h := newTelemetryHarness(t)
	rec, server := newReceiver(t, nil)
	base := time.Now().Add(-10 * time.Minute).UnixMilli()
	h.enable(server.URL, nil, base-1000)
	openTurn(h, "p~gone", base)
	// A session of Provider "q", which was removed.
	h.turnRow("q~gone", "msg_b1", "msg_v1", "build", base, base+1000)
	h.turnRow("q~gone", "msg_b2", "msg_v1", "build", base+1100, 0)
	d := newDaemonView(h)
	turnOf := func(session, turn string) []otlpSpan {
		var spans []otlpSpan
		for _, span := range rec.named("invoke_agent") {
			if span.TraceID == otlpID(16, "trace", session, turn) {
				spans = append(spans, span)
			}
		}
		return spans
	}
	// "p" has not been reconciled since the Daemon started: it may still
	// list the session, so the turn waits. "q" is gone: its turn settles.
	if idle := d.s.knownIdle([]string{"p~gone", "q~gone"}); len(idle) != 1 || !idle["q~gone"] {
		t.Fatalf("idle %v", idle)
	}
	settledRound(h)
	settledRound(h)
	if got := turnOf("q~gone", "msg_v1"); len(got) != 1 || got[0].Start != nanos(base) || got[0].End != nanos(base+1000) {
		t.Fatalf("the removed Provider's turn: %+v", rec.spans())
	}
	if len(turnOf("p~gone", "msg_u1")) != 0 || len(rec.named("execute_tool")) != 0 {
		t.Fatalf("sent before the Provider was reconciled: %+v", rec.spans())
	}
	// Reconciled without the session: its turn settles from now.
	d.online(true)
	wait := h.tel.round(context.Background())
	if len(turnOf("p~gone", "msg_u1")) != 0 || wait <= 0 || wait > telemetrySettle+time.Millisecond {
		t.Fatalf("sent before settling from the first sighting: %+v, wait %v", rec.spans(), wait)
	}
	if status := h.tel.status(context.Background()); status["pending"] != int64(3) {
		t.Fatalf("the settling turn and its tools are not owed: %v", status)
	}
	time.Sleep(wait)
	h.tel.round(context.Background())
	h.tel.round(context.Background())
	turn := turnOf("p~gone", "msg_u1")
	if len(turn) != 1 || turn[0].Start != nanos(base) || turn[0].End != nanos(base+1000) || turn[0].Name != "invoke_agent build" {
		t.Fatalf("turn %+v", rec.spans())
	}
	if tools := rec.named("execute_tool "); len(tools) != 2 || tools[0].ParentSpanID != turn[0].SpanID || tools[1].ParentSpanID != turn[0].SpanID {
		t.Fatalf("tools %+v", tools)
	}
	if status := h.tel.status(context.Background()); status["pending"] != int64(0) {
		t.Fatalf("status %v", status)
	}
	if n := len(rec.spans()); n != 6 {
		t.Fatalf("%d spans: two chats, two turns, two tool calls", n)
	}
}

// After a Daemon restart in the middle of a turn nothing is sent until the
// new Daemon's Provider is back and reconciled; then the turn goes once.
func TestTelemetryOpenResponseAfterADaemonRestart(t *testing.T) {
	withSettle(t, 300*time.Millisecond)
	h := newTelemetryHarness(t)
	rec, server := newReceiver(t, nil)
	base := time.Now().Add(-10 * time.Minute).UnixMilli()
	h.enable(server.URL, nil, base-1000)
	tracker := openTurn(h, "p~s1", base)
	d := newDaemonView(h)
	d.online(true)
	d.session("p~s1", "idle", knownNone)
	// Seen idle, still settling, when the Daemon stops.
	if wait := h.tel.round(context.Background()); wait <= 0 || len(rec.named("invoke_agent")) != 0 {
		t.Fatalf("wait %v, spans %+v", wait, rec.spans())
	}
	restart := func() *State {
		t.Helper()
		again, err := openTelemetry(h.tel.root, "0.8.0-test", h.db, func(string, string, diagEvent) {})
		if err != nil {
			t.Fatal(err)
		}
		again.settings = h.tel.settings
		h.tel = again
		// The new Daemon restored the session as last cached; its Provider
		// has not started yet.
		fresh := newDaemonView(h)
		fresh.lifecycle("starting", Health{})
		fresh.session("p~s1", "idle", knownNone)
		d = fresh
		return fresh.s
	}
	restart()
	time.Sleep(telemetrySettle)
	settledRound(h)
	h.queue(tracker, "p~s1")
	if len(rec.named("invoke_agent")) != 0 || len(rec.named("execute_tool")) != 0 {
		t.Fatalf("sent before the Provider was back: %+v", rec.spans())
	}
	d.lifecycle("running", Health{Process: true, API: true})
	d.online(false)
	settledRound(h)
	if len(rec.named("invoke_agent")) != 0 {
		t.Fatalf("sent before the state was reconciled: %+v", rec.spans())
	}
	d.s.markReconciled(d.p, d.s.reconcileConnection(d.p))
	settledRound(h)
	if len(rec.named("invoke_agent")) != 1 || len(rec.named("execute_tool")) != 2 || len(rec.named("chat ")) != 1 {
		t.Fatalf("spans %+v", rec.spans())
	}
	// And not again after one more restart.
	restart()
	d.lifecycle("running", Health{Process: true, API: true})
	d.online(true)
	h.queue(tracker, "p~s1")
	settledRound(h)
	if n := len(rec.spans()); n != 4 {
		t.Fatalf("%d spans: something was sent twice", n)
	}
}

// Native may still finish the response after the turn went out (it marks the
// message after a restart, say): its span joins the turn, which is not sent
// again.
func TestTelemetryOpenResponseCompletedAfterItsTurnWasSent(t *testing.T) {
	withSettle(t, 0)
	h := newTelemetryHarness(t)
	rec, server := newReceiver(t, nil)
	base := time.Now().Add(-10 * time.Minute).UnixMilli()
	h.enable(server.URL, nil, base-1000)
	openTurn(h, "p~s1", base)
	d := newDaemonView(h)
	d.online(true)
	d.session("p~s1", "idle", knownNone)
	settledRound(h)
	if len(rec.named("invoke_agent")) != 1 || len(rec.named("chat ")) != 1 {
		t.Fatalf("spans %+v", rec.spans())
	}
	if _, err := h.db.Exec("UPDATE usage_ledger SET completed=? WHERE session='p~s1' AND message_id='msg_a2'", base+90_000); err != nil {
		t.Fatal(err)
	}
	settledRound(h)
	settledRound(h)
	chats := rec.named("chat ")
	if len(rec.named("invoke_agent")) != 1 || len(chats) != 2 || len(rec.named("execute_tool")) != 2 {
		t.Fatalf("spans %+v", rec.spans())
	}
	late := chats[1]
	if late.SpanID != otlpID(8, "span", "p~s1", "msg_a2") || late.ParentSpanID != otlpID(8, "turn", "p~s1", "msg_u1") ||
		late.TraceID != otlpID(16, "trace", "p~s1", "msg_u1") {
		t.Fatalf("late response %+v", late)
	}
	if status := h.tel.status(context.Background()); status["pending"] != int64(0) {
		t.Fatalf("status %v", status)
	}
}
