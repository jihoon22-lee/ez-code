package ade

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"
)

// claudeRun is the work of a chat from a message until nothing goes on for it
// any more: the answer, the messages that joined it, and the sub-agents.
type claudeRun struct {
	held       bool   // it began for a message that Claude Code does not have yet
	idle       bool   // Claude Code has nothing to do at the moment
	stopped    bool   // the user interrupted it
	outcome    string // of its last turn, once that has ended
	failure    obj    // why it failed
	text       string // the last message it took up
	compacting string // why the conversation is being summarized
}

// event follows what a process says about its chat. The reader calls it, one
// message after the other.
func (a *claudeAdapter) event(p *claudeProcess, f *claudeFrame, line []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := p.chat
	c.last = time.Now()
	switch {
	case f.Type == "stream_event":
		a.stream(c, line)
		return
	case f.Type == "assistant", f.Type == "user", f.Subtype == "compact_boundary":
		// These are what the conversation is made of.
		var entry claudeLine
		if claudeDecode(line, &entry) == nil {
			for _, b := range entry.Message.Content {
				delete(p.shells, b.ToolUse) // one that failed or was refused, and so moved nothing
			}
			a.said(c, &entry)
		}
		return
	}
	var m obj
	if json.Unmarshal(line, &m) != nil {
		return
	}
	switch f.Type {
	case "system":
		a.system(c, p, f.Subtype, m)
	case "result":
		a.result(c, p, m)
	case "command_lifecycle":
		a.taken(c, str(m["command_uuid"]), str(m["state"]))
	case "rate_limit_event":
		if info := object(m["rate_limit_info"]); info != nil {
			a.limitTold = str(info["rateLimitType"])
			a.limits[a.limitTold] = info
		}
	case "tool_progress", "tool_use_summary", "prompt_suggestion", "auth_status":
	default:
		a.unknown(c, f.Type, m)
	}
}

func (a *claudeAdapter) system(c *claudeChat, p *claudeProcess, kind string, m obj) {
	switch kind {
	case "session_state_changed":
		if m["state"] != "idle" {
			a.begin(c)
		} else if c.run != nil {
			c.run.idle = true
			a.rest(c)
		}
	case "init":
		a.ready(c, p, m)
	case "status":
		a.moded(c, p, str(m["permissionMode"]))
		a.compacted(c, m)
	case "session_title_changed":
		if title := strings.TrimSpace(str(m["title"])); title != "" {
			c.title = clippedText(title, 120)
			a.titled(c)
		}
	case "commands_changed":
		a.commands[c.dir] = claudeCommandsOf(m)
	case "api_retry":
		// What the broken answer had begun is asked for again.
		c.log.draft = nil
		attempt, counted := m["attempt"].(float64)
		if counted {
			attempt++ // it counts the retries, and the first of those is the second attempt
		}
		delay, _ := m["retry_delay_ms"].(float64)
		kind := str(m["error"])
		failure := obj{"type": kind, "message": cmp.Or(claudeReasons[kind], kind, claudeReasons["unknown"])}
		if status, ok := m["error_status"].(float64); ok {
			failure["status"] = status
		}
		a.hub.emit("session.retry.scheduled", c.id, obj{"attempt": attempt, "at": float64(time.Now().UnixMilli()) + delay, "error": failure})
	case "task_started", "task_progress", "task_updated", "task_notification":
		a.task(c, kind, m)
	case "background_tasks_changed":
		a.tasks(c, rows(m["tasks"]))
	case "hook_response":
		if m["outcome"] == "error" {
			a.notice(c, "warning", "Hook "+str(m["hook_name"])+"이(가) 실패했습니다.\n"+cmp.Or(str(m["stderr"]), str(m["output"])))
		}
	case "informational":
		if outcome := object(m["prompt_submit_outcome"]); m["prevent_continuation"] == true && outcome != nil && c.run != nil {
			// A hook of the user's did not let the message through.
			c.run.failure = claudeFailure(claudeBlocked, cmp.Or(str(outcome["reason"]), str(m["content"])), 0)
		}
		level := "info"
		if m["level"] == "warning" {
			level = "warning"
		}
		a.notice(c, level, str(m["content"]))
	case "model_fallback":
		a.notice(c, "warning", cmp.Or(str(m["content"]), "모델이 "+str(m["fallback_model"])+"(으)로 바뀌었습니다."))
	case "model_refusal_fallback", "model_refusal_no_fallback":
		text := str(m["original_model"]) + "이(가) 답변을 거절했습니다."
		if to := str(m["fallback_model"]); to != "" {
			text += " " + to + "(으)로 계속합니다."
		}
		a.notice(c, "warning", text)
	case "peer_message_hold":
		if m["state"] == "held" {
			a.notice(c, "warning", "다른 Claude Code 대화 ‘"+cmp.Or(str(m["from_name"]), "이름 없음")+"’에서 온 메시지를 Claude Code가 전달하지 않고 보류했습니다. 터미널의 Claude Code에서 확인할 수 있습니다.")
		}
	case "session_writes_lost":
		a.notice(c, "error", "Claude Code가 대화를 저장하지 못했습니다("+str(m["error_code"])+"). 디스크 공간을 확인하세요.")
	case "local_command", "hook_started", "hook_progress", "thinking_tokens", "ui_invalidate", "plugin_install", "memory_recall",
		"files_persisted", "elicitation_complete", "notification", "worker_shutting_down", "stop_hook_summary", "turn_duration":
	default:
		a.unknown(c, "system/"+kind, m)
	}
}

// unknown is for what a newer Claude Code may send: it is noted once, and
// shown when it has something to read.
func (a *claudeAdapter) unknown(c *claudeChat, kind string, m obj) {
	if a.heard[kind] {
		return
	}
	a.heard[kind] = true
	a.log("a message ez-code does not know: %s", clippedText(kind, 80))
	for _, key := range []string{"content", "message", "text"} {
		if text := str(m[key]); text != "" {
			a.notice(c, "info", text)
			return
		}
	}
}

// notice tells the user something that is not part of the conversation.
func (a *claudeAdapter) notice(c *claudeChat, level, text string) {
	if text = clippedText(terminalText(text), 2000); text != "" {
		a.hub.emit("session.notice", c.id, obj{"level": level, "message": text, "source": "claude-code"})
	}
}

const claudeBlocked = "blocked_by_hook"

// Claude Code names the reason of a failed request with one of these.
var claudeReasons = map[string]string{
	"authentication_failed": "로그인이 만료되었거나 인증에 실패했습니다.",
	"rate_limit":            "사용 한도에 도달했습니다.",
	"overloaded":            "모델 서버가 혼잡합니다.",
	"server_error":          "모델 서버에서 오류가 발생했습니다.",
	"billing_error":         "결제 정보를 확인해야 합니다.",
	"invalid_request":       "모델 서버가 요청을 거절했습니다.",
	"model_not_found":       "모델을 찾을 수 없습니다.",
	"unknown":               "모델 서버에 연결하지 못했습니다.",
}

func (a *claudeAdapter) begin(c *claudeChat) {
	if c.run != nil {
		c.run.idle = false
		return
	}
	c.run = &claudeRun{}
	c.updated = time.Now().UnixMilli()
	a.hub.emit("session.execution.started", c.id, obj{})
}

// How long the result of the last turn may take after Claude Code went idle.
// The two come in either order.
const claudeResultGrace = 2 * time.Second

// rest ends the run when nothing goes on any more. A command in the
// background does not hold it, a sub-agent does: its report starts the next
// turn.
func (a *claudeAdapter) rest(c *claudeChat) {
	run := c.run
	if run == nil || !run.idle || run.held || c.log.delegating() {
		return
	}
	if run.outcome != "" || run.stopped {
		a.end(c)
		return
	}
	time.AfterFunc(claudeResultGrace, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if c.run == run && run.idle && !c.log.delegating() {
			a.end(c)
		}
	})
}

func (a *claudeAdapter) end(c *claudeChat) {
	run := c.run
	c.run, c.log.draft = nil, nil
	c.last = time.Now()
	c.updated = c.last.UnixMilli()
	if run.compacting != "" {
		a.hub.emit("session.compaction.failed", c.id, obj{"reason": run.compacting, "error": obj{"message": "압축이 중단되었습니다."}})
	}
	switch {
	case run.stopped || run.outcome == "interrupted":
		a.hub.emit("session.execution.interrupted", c.id, obj{})
	case run.outcome == "failed":
		failure := maps.Clone(run.failure)
		if until := a.limitOver(); failure["type"] == "rate_limit" && until > 0 {
			failure["resumeAt"] = until
		}
		a.hub.emit("session.execution.failed", c.id, obj{"error": failure})
	default:
		a.hub.emit("session.execution.succeeded", c.id, obj{})
	}
	a.hub.emit("session.updated", c.id, obj{"info": a.view(c)})
}

// limitOver is when the limit is over that a run has just failed at: Claude Code
// reports how the account stands before it tells of the failure. 0: unknown.
func (a *claudeAdapter) limitOver() float64 {
	info := a.limits[a.limitTold]
	if at, _ := info["resetsAt"].(float64); info["status"] == "rejected" && at*1000 > float64(time.Now().UnixMilli()) {
		return at * 1000
	}
	return 0
}

// ready is the start of a turn.
func (a *claudeAdapter) ready(c *claudeChat, p *claudeProcess, m obj) {
	a.begin(c)
	c.run.held, c.run.outcome, c.run.failure, c.run.stopped = false, "", nil, false
	// None of the conversation's goes on from the turn before.
	maps.DeleteFunc(p.shells, func(_ string, shell *claudeStarted) bool { return !shell.agent })
	if !slices.Contains(rows(m["capabilities"]), any("msg_lifecycle_v1")) {
		// This one does not tell when it takes a message up.
		for _, q := range slices.Clone(c.queue) {
			a.taken(c, q.uuid, "started")
		}
	}
	a.moded(c, p, str(m["permissionMode"]))
	if p.greeted {
		return
	}
	p.greeted = true
	var missing []string
	for _, v := range rows(m["mcp_servers"]) {
		if server := object(v); server["status"] == "failed" || server["status"] == "needs-auth" {
			missing = append(missing, str(server["name"]))
		}
	}
	if len(missing) > 0 {
		a.notice(c, "info", "연결하지 못한 MCP 서버: "+strings.Join(missing, ", ")+". 터미널의 Claude Code에서 /mcp로 확인하세요.")
	}
	if c.log.moved != "" && resolveExistingPath(c.log.moved) != resolveExistingPath(c.dir) {
		a.toldFolder(c)
	}
	if plan := c.log.plan(); len(plan) > 0 {
		a.hub.emit("session.plan.updated", c.id, obj{"entries": plan})
	}
}

// result is the end of a turn.
func (a *claudeAdapter) result(c *claudeChat, p *claudeProcess, m obj) {
	// The costs are those of the process so far, sub-agents included.
	if total, ok := m["total_cost_usd"].(float64); ok {
		if last := c.log.lastAnswer(); last != nil && total > p.cost {
			c.log.costs[last.message] += total - p.cost
		}
		p.cost = total
	}
	run := c.run
	if run == nil {
		return
	}
	reason := str(m["terminal_reason"])
	switch {
	case strings.HasPrefix(reason, "aborted"):
		run.outcome = "interrupted"
	case run.failure != nil && run.failure["type"] == claudeBlocked:
		run.outcome = "failed"
	case m["is_error"] == true:
		run.outcome = "failed"
		if run.failure == nil {
			// The list of errors is for those who work on Claude Code.
			status, _ := m["api_error_status"].(float64)
			run.failure = claudeFailure(cmp.Or(reason, str(m["subtype"])), str(m["result"]), status)
		}
	default:
		run.outcome, run.failure = "succeeded", nil
	}
	a.rest(c)
}

// taken follows a message on its way into the conversation. Claude Code does
// not repeat its text.
func (a *claudeAdapter) taken(c *claudeChat, uuid, state string) {
	i := slices.IndexFunc(c.queue, func(q *claudeQueued) bool { return q.uuid == uuid })
	if i < 0 || state == "queued" {
		return
	}
	q := c.queue[i]
	c.queue = slices.Delete(c.queue, i, i+1)
	idle := c.run == nil || c.run.held
	a.begin(c)
	c.run.held = false
	if state == "cancelled" {
		a.unsent(c, q)
		if idle {
			// The Daemon was told that the message is on its way.
			c.run.stopped = true
			a.end(c)
		}
		return
	}
	c.run.text = q.text
	c.log.sent(q.uuid, q.text, q.files)
}

func (a *claudeAdapter) titled(c *claudeChat) {
	a.hub.emit("session.renamed", c.id, obj{"title": a.nameOf(c), "info": a.view(c)})
}

// moded follows a mode Claude Code changed by itself: with the approval of a
// plan, or to accept edits from now on.
func (a *claudeAdapter) moded(c *claudeChat, p *claudeProcess, mode string) {
	if mode == "" || c.proc != p || mode == p.mode(p.launch.mode) {
		return // of one that is only starting nobody knows yet what it runs with
	}
	p.launch.mode = claudeModeName(mode, "")
	if mode == p.mode(c.settings.mode) {
		return // that is what the user has just chosen
	}
	a.shift(c, p.launch.mode)
}

// shift shows a mode that the user has not chosen here.
func (a *claudeAdapter) shift(c *claudeChat, mode string) {
	c.settings.mode = mode
	a.hub.emit("session.agent.selected", c.id, obj{"agent": mode})
	go a.remember(c)
}

// remember stores the settings of a chat as they are when it gets to it.
func (a *claudeAdapter) remember(c *claudeChat) {
	c.op.Lock()
	defer c.op.Unlock()
	a.mu.Lock()
	settings := c.settings
	a.mu.Unlock()
	if err := a.store.saveSettings(a.ctx, settings); err != nil && a.ctx.Err() == nil {
		a.log("session settings: %v", err)
	}
}

func (a *claudeAdapter) compacted(c *claudeChat, m obj) {
	run := c.run
	if run == nil {
		return
	}
	if m["status"] == "compacting" && run.compacting == "" {
		run.compacting = "auto"
		if strings.HasPrefix(run.text, claudeCompact) {
			run.compacting = "manual"
		}
		a.hub.emit("session.compaction.started", c.id, obj{"reason": run.compacting})
		return
	}
	result := str(m["compact_result"])
	if run.compacting == "" || result == "" {
		return
	}
	if result == "success" {
		a.hub.emit("session.compaction.ended", c.id, obj{"reason": run.compacting})
	} else {
		a.hub.emit("session.compaction.failed", c.id, obj{"reason": run.compacting,
			"error": obj{"message": clippedText(cmp.Or(str(m["compact_error"]), "대화를 압축하지 못했습니다."), 500)}})
	}
	run.compacting = ""
}

// step announces the answer the following events are about, and since when the
// model has been at it.
func (a *claudeAdapter) step(c *claudeChat, message string) {
	if c.step == message {
		return
	}
	c.step = message
	data := obj{"assistantMessageID": message}
	for _, m := range slices.Backward(c.log.messages(c.since())) {
		if m["id"] == message {
			data["asked"] = object(m["time"])["created"]
			break
		}
	}
	a.hub.emit("session.step.started", c.id, data)
}

// claudeStream is a piece of the answer the model is writing, in the words of
// the Messages API.
type claudeStream struct {
	Parent string `json:"parent_tool_use_id"`
	Event  struct {
		Type    string        `json:"type"`
		Message claudeMessage `json:"message"`
		Block   claudeBlock   `json:"content_block"`
		Delta   struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Thinking string `json:"thinking"`
			Stop     string `json:"stop_reason"`
		} `json:"delta"`
		Usage obj `json:"usage"`
	} `json:"event"`
}

func (a *claudeAdapter) stream(c *claudeChat, line []byte) {
	var s claudeStream
	if claudeDecode(line, &s) != nil || s.Parent != "" {
		return
	}
	log, e := c.log, &s.Event
	if e.Type == "message_start" && e.Message.ID != "" {
		log.draft = &claudeDraft{message: e.Message.ID, model: e.Message.Model, at: time.Now().UnixMilli()}
		log.use(e.Message.ID, e.Message.Usage)
		a.step(c, e.Message.ID)
		return
	}
	d := log.draft
	if d == nil {
		return
	}
	switch e.Type {
	case "content_block_start":
		d.blocks = append(d.blocks, &e.Block)
		if e.Block.tool() {
			a.hub.emit("session.tool.input.started", c.id, obj{"assistantMessageID": d.message, "id": e.Block.ID, "name": e.Block.Name})
		} else if strings.HasSuffix(e.Block.Type, "thinking") {
			// Its words may never come, and its tokens are counted all the same.
			a.hub.emit("session.reasoning.started", c.id, obj{"assistantMessageID": d.message})
		}
	case "content_block_delta":
		if len(d.blocks) == 0 {
			return
		}
		b := d.blocks[len(d.blocks)-1]
		switch {
		case e.Delta.Text != "":
			b.Text += e.Delta.Text
			a.hub.emit("session.text.delta", c.id, obj{"assistantMessageID": d.message, "delta": e.Delta.Text})
		case e.Delta.Thinking != "":
			b.Thinking += e.Delta.Thinking
			a.hub.emit("session.reasoning.delta", c.id, obj{"assistantMessageID": d.message, "delta": e.Delta.Thinking})
		}
	case "message_delta":
		log.use(d.message, e.Usage)
		if e.Delta.Stop != "" {
			log.stops[d.message] = e.Delta.Stop
		}
	case "message_stop":
		log.draft = nil
	}
}

// use adds what the stream says of the tokens of an answer: first those that
// went in, at its end those that came out.
func (l *claudeLog) use(message string, usage obj) {
	if usage == nil {
		return
	}
	known := l.usage[message]
	if known == nil {
		known = obj{}
		l.usage[message] = known
	}
	for key, v := range usage {
		if v != nil {
			known[key] = v
		}
	}
}

// said takes a finished part of the conversation.
func (a *claudeAdapter) said(c *claudeChat, line *claudeLine) {
	if line.ParentTool != "" {
		a.worked(c, line)
		return
	}
	streamed := c.log.usage[line.Message.ID] != nil
	e := c.log.add(line, true)
	if e == nil {
		return
	}
	switch e.kind {
	case claudeAnswer:
		a.step(c, e.message)
		for _, part := range e.parts {
			if part.call != nil && slices.Contains(claudePlanners, part.call.name) && c.proc != nil && !c.proc.planned {
				c.proc.planned = true
				a.notice(c, "info", "Claude Code가 스스로 반복하거나 나중에 실행하려고 했지만 이 세션에서는 할 수 없습니다. 반복 작업은 ez-code의 예약으로 만드세요.")
			}
			if part.call != nil {
				a.hub.emit("session.tool.called", c.id, obj{"assistantMessageID": e.message, "id": part.call.id, "name": part.call.name, "input": part.call.input})
			} else if !streamed && part.text != "" {
				event := map[string]string{"text": "session.text.delta", "reasoning": "session.reasoning.delta"}[part.kind]
				a.hub.emit(event, c.id, obj{"assistantMessageID": e.message, "delta": part.text})
			}
		}
	case claudeProgram:
		a.step(c, e.id)
		if e.failure == nil {
			a.hub.emit("session.text.delta", c.id, obj{"assistantMessageID": e.id, "delta": e.text})
			return
		}
		if c.run != nil && c.run.failure == nil {
			c.run.failure = e.failure
		}
		if e.failure["type"] == "authentication_failed" {
			go a.checkSignIn(a.ctx)
		}
	}
	for _, b := range line.Message.Content {
		if call := c.log.calls[b.ToolUse]; b.ToolUse != "" && call != nil && call.result != nil {
			a.returned(c, call)
		}
	}
}

// returned announces what a tool gave. A sub-agent's call goes on until the
// agent has ended.
func (a *claudeAdapter) returned(c *claudeChat, call *claudeCall) {
	state := object(c.log.tool(call, c.since())["state"])
	out := obj{"assistantMessageID": call.message, "id": call.id, "name": call.name, "output": state["output"]}
	if meta := state["metadata"]; meta != nil {
		out["metadata"] = meta
	}
	switch state["status"] {
	case "completed":
		a.hub.emit("session.tool.success", c.id, out)
	case "error":
		out["error"] = state["error"]
		a.hub.emit("session.tool.failed", c.id, out)
	}
	if slices.Contains(claudePlans, call.name) {
		a.hub.emit("session.plan.updated", c.id, obj{"entries": c.log.plan()})
	}
}

// claudeTask is something that goes on beside the conversation: a sub-agent,
// or a command the agent did not wait for.
type claudeTask struct {
	id, run, kind string
	call          string // the tool call that started it
	parent        string // the sub-agent that did, when it was one
	title, model  string
	agent, prompt string
	mode          string // the permission mode of its own, in words
	behind        bool   // the answer does not wait for it
	ambient       bool   // Claude Code's own, not part of the work
	status, note  string
	first         int64 // when it was first heard of
	started       int64
	ended         int64 // 0 while it goes on
	tools         float64
	tokens        float64
	tool, target  string // what a sub-agent does now
	toolStarted   int64
}

func (t *claudeTask) isAgent() bool { return t.agent != "" || strings.HasSuffix(t.kind, "_agent") }

// running is for what goes on after the answer.
func (t *claudeTask) running() bool { return t.ended == 0 && t.behind && !t.ambient }

// sorted are the tasks in the order they were first heard of.
func (l *claudeLog) sorted() []*claudeTask {
	return slices.SortedFunc(maps.Values(l.tasks), func(x, y *claudeTask) int {
		return cmp.Or(cmp.Compare(x.first, y.first), cmp.Compare(x.id, y.id))
	})
}

// delegating reports whether a sub-agent works.
func (l *claudeLog) delegating() bool {
	for _, t := range l.tasks {
		if t.isAgent() && t.running() {
			return true
		}
	}
	return false
}

// The words Claude Code ends a task with, as ez-code has them for an agent
// and for a job.
var claudeEnds = map[string][2]string{
	"completed": {"succeeded", "completed"}, "failed": {"failed", "error"},
	"stopped": {"interrupted", "cancelled"}, "killed": {"interrupted", "cancelled"},
}

func (a *claudeAdapter) task(c *claudeChat, kind string, m obj) {
	id := str(m["task_id"])
	t := c.log.tasks[id]
	if id == "" || t == nil && kind != "task_started" {
		return
	}
	switch kind {
	case "task_started":
		if t == nil {
			t = &claudeTask{id: id, first: time.Now().UnixMilli()}
			c.log.tasks[id] = t
		}
		// An agent that has ended starts again when a command it left behind is
		// done. It then comes without what it was told.
		t.run, t.kind, t.status, t.ended, t.started = str(m["run_id"]), str(m["task_type"]), "", 0, time.Now().UnixMilli()
		t.call, t.parent = cmp.Or(str(m["tool_use_id"]), t.call), cmp.Or(str(m["parent_task_id"]), t.parent)
		t.title, t.agent = cmp.Or(str(m["description"]), t.title), cmp.Or(str(m["subagent_type"]), t.agent)
		t.prompt = cmp.Or(str(m["prompt"]), t.prompt)
		t.behind, t.ambient = m["is_backgrounded"] == true, m["ambient"] == true
		if t.agent != "" {
			go a.tellAgentMode(c, t, t.agent) // it reads files
		}
		if t.isAgent() && t.running() && c.run == nil {
			// Its report will start a turn, which this is the beginning of.
			a.begin(c)
			c.run.idle = true
		}
	case "task_progress":
		t.count(object(m["usage"]))
	case "task_updated":
		patch := object(m["patch"])
		t.title = cmp.Or(str(patch["description"]), t.title)
		if behind, ok := patch["is_backgrounded"].(bool); ok {
			t.behind = behind
		}
		if _, over := claudeEnds[str(patch["status"])]; !over {
			break
		}
		t.finish(str(patch["status"]), str(patch["error"]))
		a.tell(c, t)
		return // the same is said once more, with the report
	case "task_notification":
		t.count(object(m["usage"]))
		t.finish(str(m["status"]), str(m["summary"]))
		if call := c.log.calls[t.call]; call != nil && call.result != nil && t.behind {
			call.report = &claudeReported{status: str(m["status"]), summary: str(m["summary"])}
			a.returned(c, call)
		}
	}
	a.tell(c, t)
	if t.ended > 0 {
		a.rest(c)
	}
}

func (t *claudeTask) count(usage obj) {
	tokens, _ := usage["total_tokens"].(float64)
	tools, _ := usage["tool_uses"].(float64)
	t.tokens, t.tools = max(t.tokens, tokens), max(t.tools, tools)
}

func (t *claudeTask) finish(status, note string) {
	if t.ended == 0 {
		t.ended = time.Now().UnixMilli()
	}
	t.status, t.tool, t.target = status, "", ""
	t.note = cmp.Or(clippedText(note, 500), t.note)
}

// tasks takes the list of what goes on in the background. It can be ahead of
// the message about the start of one, but not of the one about an end.
func (a *claudeAdapter) tasks(c *claudeChat, list []any) {
	for _, t := range c.log.tasks {
		if t.running() && !slices.ContainsFunc(list, func(v any) bool { return object(v)["task_id"] == t.id }) {
			t.finish("stopped", "")
			a.tell(c, t)
		}
	}
	a.rest(c)
}

// tell announces how a task stands.
func (a *claudeAdapter) tell(c *claudeChat, t *claudeTask) {
	switch {
	case t.ambient:
	case !t.isAgent():
		if t.behind {
			a.hub.emit("experimental.job.updated", c.id, obj{"info": c.job(t)})
		}
	default:
		root, message := c.log.root(t), ""
		if call := c.log.calls[root.call]; call != nil {
			message = call.message
		}
		agents := []obj{}
		for _, other := range c.log.sorted() {
			if other.isAgent() && !other.ambient && c.log.root(other).call == root.call {
				agents = append(agents, other.view())
			}
		}
		a.hub.emit("session.subagent.updated", c.id, obj{"id": root.call, "assistantMessageID": message, "agents": agents})
	}
}

// root is the sub-agent the conversation itself started, for one that works
// for another.
func (l *claudeLog) root(t *claudeTask) *claudeTask {
	for range len(l.tasks) {
		parent := l.tasks[t.parent]
		if parent == nil {
			break
		}
		t = parent
	}
	return t
}

func (t *claudeTask) view() obj {
	agent := t.agent
	if t.mode != "" {
		agent += " (" + t.mode + ")"
	}
	view := obj{"id": t.id, "name": cmp.Or(t.title, t.agent, t.id), "agent": agent, "task": clippedText(t.prompt, 2000), "status": "running",
		"note": t.note, "model": t.model, "toolCount": t.tools, "tokens": t.tokens}
	if t.ended > 0 {
		view["status"], view["durationMs"] = cmp.Or(claudeEnds[t.status][0], "interrupted"), t.ended-t.started
	} else if t.tool != "" {
		view["tool"], view["target"], view["toolStarted"] = t.tool, t.target, t.toolStarted
	}
	return view
}

func (c *claudeChat) job(t *claudeTask) obj {
	clock, status := obj{"started": float64(t.started)}, "running"
	if t.ended > 0 {
		clock["completed"], status = float64(t.ended), cmp.Or(claudeEnds[t.status][1], "cancelled")
	}
	return obj{"id": t.id, "sessionID": c.id, "kind": "shell", "status": status, "title": t.title, "time": clock}
}

// worked follows what a sub-agent does, from the messages it exchanges.
func (a *claudeAdapter) worked(c *claudeChat, line *claudeLine) {
	t := c.log.tasks[line.AgentID]
	if t == nil || t.ended > 0 {
		return
	}
	if line.Message.Model != claudeProgramID {
		t.model = cmp.Or(line.Message.Model, t.model)
	}
	before := t.tool
	for _, b := range line.Message.Content {
		switch {
		case b.tool():
			t.tools++
			t.tool, t.target, t.toolStarted = b.Name, claudeTarget(b.Input), time.Now().UnixMilli()
		case b.Type == "tool_result":
			t.tool, t.target = "", ""
		}
	}
	if t.tool != "" || before != "" {
		a.tell(c, t)
	}
}

// claudeTarget is what a tool works on, in a few words.
func claudeTarget(input obj) string {
	for _, key := range []string{"command", "file_path", "notebook_path", "pattern", "query", "url", "description", "subject"} {
		if text := str(input[key]); text != "" {
			return clippedText(text, 200)
		}
	}
	return ""
}
