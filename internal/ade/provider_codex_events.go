package ade

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Everything the server says about a thread names the thread, and most of it
// the turn and the item. All of these are taken at their word: the output of a
// command that outlives its turn comes while another one runs, and sub-agents
// report on the same connection as the thread they work for.

// notification runs in the reader, in the order of the lines. It must not wait
// for an answer from the server.
func (a *codexAdapter) notification(method string, p obj) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch method {
	case "account/updated":
		go a.checkSignIn(context.Background())
		return
	case "account/rateLimits/updated":
		a.keepLimits(object(p["rateLimits"]))
		a.limitTold = cmp.Or(str(object(p["rateLimits"])["limitId"]), "codex")
		return
	case "thread/started":
		// Sub-agents of some models are announced; others only appear.
		if raw := object(p["thread"]); str(raw["parentThreadId"]) != "" {
			if t := a.learn(raw, ""); t != nil {
				a.announce(t)
			}
		}
		return
	}
	id := str(p["threadId"])
	if id == "" {
		switch method {
		case "configWarning", "deprecationNotice", "warning":
			a.notice(nil, "warning", str(p["summary"])+str(p["message"]), str(p["details"]))
		}
		return
	}
	if !historyMessageID(id) {
		return
	}
	turnID := str(p["turnId"])
	switch method {
	case "thread/deleted":
		a.forget(id)
		return
	case "thread/closed":
		if t := a.threads[id]; t != nil && t.loaded {
			t.unload()
		}
		return
	case "serverRequest/resolved":
		a.withdraw(id, p["requestId"])
		return
	}
	t := a.thread(id)
	switch method {
	case "thread/name/updated":
		if name := str(p["threadName"]); name != t.name {
			t.name = name
			a.hub.emit("session.updated", id, obj{"title": t.title(), "info": t.view()})
		}
	case "thread/archived":
		t.archived = true
		t.unload()
	case "thread/unarchived":
		t.archived = false
	case "thread/settings/updated":
		a.settled(t, object(p["threadSettings"]))
	case "thread/tokenUsage/updated":
		a.count(t, turnID, object(p["tokenUsage"]))

	case "turn/started":
		a.begin(t, str(object(p["turn"])["id"]))
		a.overruled(t)
	case "turn/completed":
		a.end(t, object(p["turn"]))
	case "turn/plan/updated":
		entries := []any{}
		for _, v := range rows(p["plan"]) {
			step := object(v)
			status := str(step["status"])
			if status == "inProgress" {
				status = "in_progress"
			}
			entries = append(entries, obj{"content": str(step["step"]), "status": status})
		}
		a.hub.emit("session.plan.updated", id, obj{"entries": entries})

	case "item/started", "item/completed":
		done := method == "item/completed"
		started, _ := p["startedAtMs"].(float64)
		ended, _ := p["completedAtMs"].(float64)
		a.item(t, turnID, object(p["item"]), done, int64(started), int64(ended))
	// None of these is taken for an item of another kind.
	case "item/agentMessage/delta", "item/plan/delta":
		a.delta(t, p, codexText, "session.text.delta")
	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		a.delta(t, p, codexThinking, "session.reasoning.delta")
	case "item/reasoning/summaryPartAdded":
		if i := t.log.item(p); i != nil && i.text != "" {
			p["delta"] = "\n\n"
			a.delta(t, p, codexThinking, "session.reasoning.delta")
		}
	case "item/commandExecution/outputDelta":
		if i := t.log.item(p); i != nil && !i.done && i.command {
			i.print(str(p["delta"]))
			a.progress(t, i)
		}
	case "item/mcpToolCall/progress":
		if i := t.log.item(p); i != nil && !i.done && i.kind == codexTool {
			i.print(str(p["message"]) + "\n")
			a.progress(t, i)
		}
	case "item/fileChange/patchUpdated":
		if i := t.log.item(p); i != nil && !i.done && i.kind == codexTool && i.part["name"] == codexPatchTool {
			i.change(rows(p["changes"]), t.dir)
			a.progress(t, i)
		}

	case "error":
		a.failed(t, turnID, p)
	case "model/rerouted":
		to := str(p["toModel"])
		turn := t.log.turn(turnID)
		turn.model = codexModel(t.provider+"/"+to, str(turn.model["variant"]))
		a.notice(t, "warning", fmt.Sprintf("Codex가 이 요청을 %s 대신 %s 모델로 보냈습니다.", str(p["fromModel"]), to), "")
	case "model/safetyBuffering/updated":
		if p["showBufferingUi"] == true {
			a.notice(t, "info", str(p["model"])+" 모델의 응답을 안전 검사가 끝난 뒤에 보여줍니다.", "")
		}
	case "warning", "guardianWarning", "deprecationNotice", "configWarning":
		a.notice(t, "warning", str(p["message"])+str(p["summary"]), str(p["details"]))
	case "mcpServer/startupStatus/updated":
		if p["status"] == "failed" {
			a.notice(t, "warning", "MCP 서버 "+str(p["name"])+"를 시작하지 못했습니다.", str(p["error"]))
		}
	case "hook/completed":
		run := object(p["run"])
		if status := str(run["status"]); status == "failed" || status == "blocked" {
			why := str(run["statusMessage"])
			for _, v := range rows(run["entries"]) {
				why = cmp.Or(why, str(object(v)["text"]))
			}
			a.notice(t, "warning", "Codex 훅("+str(run["eventName"])+")이 "+map[string]string{"failed": "실패했습니다.", "blocked": "작업을 막았습니다."}[status], why)
		}
	}
}

func (a *codexAdapter) notice(t *codexThread, level, message, detail string) {
	message = strings.TrimSpace(message + "\n" + detail)
	if message = clippedText(terminalText(message), 2000); message == "" {
		return
	}
	if t != nil {
		a.hub.emit("session.notice", t.id, obj{"level": level, "message": message, "source": "codex"})
		return
	}
	// About the process: tell whoever is working with it, and keep a trace.
	_, _ = a.logs.Write([]byte("[codex] " + message + "\n"))
	for _, t := range a.threads {
		if t.turn != "" && t.parent == "" {
			a.hub.emit("session.notice", t.id, obj{"level": level, "message": message, "source": "codex"})
		}
	}
}

func (a *codexAdapter) announce(t *codexThread) {
	a.hub.emit("session.created", t.id, obj{"info": t.view()})
}

func (a *codexAdapter) begin(t *codexThread, id string) {
	if id == "" {
		return
	}
	turn := t.log.turn(id)
	if !turn.running() || t.turn == id {
		return // the answer to turn/start may come after the turn's events
	}
	t.starting, t.last = false, time.Now()
	t.updated = max(t.updated, time.Now().UnixMilli())
	turn.model = codexModel(t.model, t.effort)
	if t.parent != "" || turn.model == nil {
		turn.model = codexModel(t.provider+"/"+t.policy.Model, t.policy.Effort)
	}
	already := t.turn != ""
	t.turn = id
	if !already {
		a.hub.emit("session.execution.started", t.id, obj{})
	}
	a.worked(t, "running", "")
	if t.stop {
		t.stop = false
		go a.cut(t)
	}
}

func (a *codexAdapter) end(t *codexThread, raw obj) {
	id := str(raw["id"])
	if id == "" {
		return
	}
	turn := t.log.turn(id)
	if !turn.running() {
		return
	}
	t.log.drop(id)
	turn.settle(raw)
	if turn.status == "inProgress" {
		turn.status = "completed"
	}
	t.spend(turn, true)
	t.last, t.updated = time.Now(), max(t.updated, turn.ended)
	if t.compacting != "" {
		// Its item did not finish, or it would have been cleared.
		a.hub.emit("session.compaction.failed", t.id, obj{"reason": t.compacting, "error": obj{"message": cmp.Or(str(turn.failure["message"]), "압축이 중단되었습니다.")}})
		t.compacting = ""
	}
	if t.turn != id && t.turn != "" {
		return
	}
	t.turn, t.stop = "", t.stop && t.starting
	if turn.status != "interrupted" {
		for _, i := range t.commands() {
			a.progress(t, i) // it goes on in the background from here
		}
	}
	switch turn.status {
	case "failed":
		failure := maps.Clone(turn.failure)
		if until := a.limitOver(); failure["type"] == "usageLimitExceeded" && until > 0 {
			failure["resumeAt"] = until
		}
		a.hub.emit("session.execution.failed", t.id, obj{"error": failure})
		a.worked(t, "failed", str(turn.failure["message"]))
	case "interrupted":
		a.hub.emit("session.execution.interrupted", t.id, obj{})
		a.worked(t, "interrupted", "")
	default:
		a.hub.emit("session.execution.succeeded", t.id, obj{})
		a.worked(t, "succeeded", turn.lastText())
	}
	a.hub.emit("session.updated", t.id, obj{"info": t.view()})
}

func (t *codexTurn) lastText() string {
	text, at := "", int64(-1)
	for _, i := range t.items {
		if i.kind == codexText && i.started >= at {
			text, at = i.text, i.started
		}
	}
	return text
}

// step gives the item its message and announces a new one.
func (a *codexAdapter) step(t *codexThread, i *codexItem) string {
	if i.message != "" {
		return i.message
	}
	turn := t.log.turn(i.turn)
	first := false
	for _, g := range turn.groups(nil) {
		for at, other := range g.items {
			if other == i {
				i.message, first = g.id, at == 0
			}
		}
	}
	if first {
		data := obj{"assistantMessageID": i.message}
		for _, m := range slices.Backward(t.log.messages()) {
			if m["id"] == i.message {
				data["asked"] = object(m["time"])["created"]
				break
			}
		}
		a.hub.emit("session.step.started", t.id, data)
	}
	return i.message
}

func (a *codexAdapter) item(t *codexThread, turnID string, raw obj, done bool, started, ended int64) {
	before := t.log.items[codexItemKey{turnID, str(raw["id"])}]
	seen, finished := before != nil, before != nil && before.done
	i := t.log.put(turnID, raw, t.dir, done, started, ended)
	if i == nil || finished {
		return
	}
	t.last = time.Now()
	switch i.kind {
	case codexUser:
		if t.preview == "" {
			t.preview = i.text
			a.hub.emit("session.updated", t.id, obj{"title": t.title(), "info": t.view()})
		}
	case codexCompaction:
		if !seen {
			t.compacting = cmp.Or(t.compacting, "auto")
			a.hub.emit("session.compaction.started", t.id, obj{"reason": t.compacting})
		}
		if done {
			a.hub.emit("session.compaction.ended", t.id, obj{"reason": t.compacting})
			t.compacting = ""
		}
	case codexText, codexThinking:
		if !seen && i.kind == codexThinking {
			// Its words may never come, and its tokens are counted all the same.
			a.hub.emit("session.reasoning.started", t.id, obj{"assistantMessageID": t.log.turn(turnID).messageOf(i)})
		}
		if done && i.text != "" {
			// Its deltas may not have come; a reader then takes the message.
			a.step(t, i)
		}
	case codexTool:
		message := a.step(t, i)
		state := object(i.part["state"])
		if !seen {
			a.hub.emit("session.tool.called", t.id, obj{"assistantMessageID": message, "id": i.id, "name": i.part["name"], "input": state["input"]})
			a.using(t, i)
		}
		if done {
			out := obj{"assistantMessageID": message, "id": i.id, "name": i.part["name"], "output": state["output"]}
			if meta := state["metadata"]; meta != nil {
				out["metadata"] = meta
			}
			if state["status"] == "error" {
				out["error"] = state["error"]
				a.hub.emit("session.tool.failed", t.id, out)
			} else {
				a.hub.emit("session.tool.success", t.id, out)
			}
		}
		a.delegated(t, i, raw)
	}
}

func (a *codexAdapter) delta(t *codexThread, p obj, kind codexKind, event string) {
	text := str(p["delta"])
	i := t.log.item(p)
	if i == nil || i.done || i.kind != kind || text == "" {
		return
	}
	i.text += text
	a.hub.emit(event, t.id, obj{"assistantMessageID": a.step(t, i), "delta": text})
}

// Output of a command comes in many small pieces, and each announcement makes
// readers fetch the message again.
const codexProgressEvery = 250 * time.Millisecond

func (a *codexAdapter) progress(t *codexThread, i *codexItem) {
	if i.pending {
		return
	}
	i.pending = true
	time.AfterFunc(codexProgressEvery, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		i.pending = false
		if i.done {
			return
		}
		state := object(i.tool(t.log.turn(i.turn))["state"])
		out := obj{"assistantMessageID": a.step(t, i), "id": i.id, "name": i.part["name"], "output": state["output"]}
		if meta := state["metadata"]; meta != nil {
			out["metadata"] = meta
		}
		a.hub.emit("session.tool.progress", t.id, out)
	})
}

var codexAttempt = regexp.MustCompile(`(\d+)/\d+`)

func (a *codexAdapter) failed(t *codexThread, turnID string, p obj) {
	failure := codexFailure(object(p["error"]))
	if p["willRetry"] != true {
		return // turn/completed says it again and ends the run
	}
	// What the broken answer had begun is asked for again.
	t.log.drop(turnID)
	attempt := 1
	if m := codexAttempt.FindStringSubmatch(str(object(p["error"])["message"])); m != nil {
		attempt, _ = strconv.Atoi(m[1])
	}
	retry := obj{"type": failure["type"], "message": failure["message"]}
	if status := failure["statusCode"]; status != nil {
		retry["status"] = status
	}
	a.hub.emit("session.retry.scheduled", t.id, obj{"attempt": float64(attempt), "at": float64(time.Now().UnixMilli()), "error": retry})
}

// count notes what the model has used since the last count. A count without a
// new total only repeats the last one, and the first after opening a thread may
// be of a turn before that.
func (a *codexAdapter) count(t *codexThread, turnID string, use obj) {
	total, spent := codexTokens(object(use["total"])), codexTokens(object(use["last"]))
	if window, ok := use["modelContextWindow"].(float64); ok {
		t.window = int64(window)
	}
	t.used = int64(spent["total"].(float64))
	before := t.counted
	t.counted = total
	if before != nil {
		spent = codexTokensAdd(total, before, -1)
	} else if t.turn != turnID {
		return
	}
	if spent["total"].(float64) <= 0 {
		return
	}
	t.spent = codexTokensAdd(spent, t.spent, 1)
	t.spend(t.log.turn(turnID), false)
	if parent := a.threads[t.parent]; parent != nil {
		if agent := parent.agents[t.id]; agent != nil {
			agent.tokens = total["total"].(float64)
			a.agents(parent, agent.call)
		}
	}
}

// spend gives the tokens to the message they were used for. Not every request
// has one of its own: commands that follow each other share one, and what a
// question took is added to the next answer, or to the last when the turn ends.
func (t *codexThread) spend(turn *codexTurn, ended bool) {
	if t.spent == nil {
		return
	}
	id := ""
	for _, g := range turn.groups(nil) {
		if g.kind == codexText || g.kind == codexCompaction && (ended || !g.items[0].done) {
			id = g.id
		} else if !ended {
			id = "" // what follows is not there yet
		}
	}
	if id == "" && turn.status == "failed" {
		id = turn.failureID()
	}
	if id != "" {
		t.log.tokens[id], t.spent = codexTokensAdd(t.spent, t.log.tokens[id], 1), nil
	}
}

// codexAgent is a sub-agent as the thread it works for shows it.
type codexAgent struct {
	id, name, role, task, model string
	call, message               string // the tool call that started it
	status, note                string
	tool, target                string
	toolStarted, started, ended int64
	tools                       int
	tokens                      float64
}

var codexAgentStatus = map[string]string{
	"pendingInit": "queued", "running": "running", "interrupted": "interrupted",
	"completed": "succeeded", "errored": "failed", "shutdown": "interrupted", "notFound": "failed",
}

// delegated reads the items that tell about sub-agents. Newer models report
// each step as an activity; older ones have tools whose result lists them.
func (a *codexAdapter) delegated(t *codexThread, i *codexItem, raw obj) {
	switch str(raw["type"]) {
	case "subAgentActivity":
		agent := a.agent(t, str(raw["agentThreadId"]))
		if agent == nil {
			return
		}
		agent.name = codexAgentName(str(raw["agentPath"]))
		agent.model = cmp.Or(str(raw["model"]), agent.model)
		switch str(raw["kind"]) {
		case "started":
			agent.call, agent.message = i.id, i.message
			agent.status = cmp.Or(agent.status, "running")
		case "interrupted":
			agent.status = "interrupted"
		case "completed":
			if agent.status == "running" || agent.status == "" {
				agent.status = "succeeded"
			}
		}
		a.agents(t, agent.call)
	case "collabAgentToolCall":
		calls := map[string]bool{}
		for _, v := range rows(raw["receiverThreadIds"]) {
			agent := a.agent(t, str(v))
			if agent == nil {
				continue
			}
			if raw["tool"] == "spawnAgent" {
				agent.call, agent.message = i.id, i.message
				agent.task, agent.model = str(raw["prompt"]), str(raw["model"])
			}
			state := object(object(raw["agentsStates"])[agent.id])
			if status := codexAgentStatus[str(state["status"])]; status != "" {
				agent.status = status
			}
			agent.note = cmp.Or(clippedText(str(state["message"]), 500), agent.note)
			calls[agent.call] = true
		}
		for call := range calls {
			a.agents(t, call)
		}
	}
}

func (a *codexAdapter) agent(t *codexThread, id string) *codexAgent {
	if !historyMessageID(id) || id == t.id {
		return nil
	}
	if t.agents == nil {
		t.agents = map[string]*codexAgent{}
	}
	agent := t.agents[id]
	if agent != nil {
		return agent
	}
	agent = &codexAgent{id: id, started: time.Now().UnixMilli()}
	t.agents[id] = agent
	child := a.thread(id)
	if child.dir == "" {
		// Nothing announced it. It is a session of its own from here on.
		child.dir, child.parent, child.provider, child.mode = t.dir, t.id, t.provider, codexDefault
		child.created, child.updated = agent.started, agent.started
		a.announce(child)
	}
	agent.role = child.name
	if child.turn != "" {
		agent.status = "running"
	}
	return agent
}

// worked passes the state of a sub-agent's own run to its parent.
func (a *codexAdapter) worked(t *codexThread, status, note string) {
	parent := a.threads[t.parent]
	if parent == nil || parent.agents[t.id] == nil {
		return
	}
	agent := parent.agents[t.id]
	agent.status, agent.tool, agent.target, agent.ended = status, "", "", 0
	if note != "" {
		agent.note = clippedText(note, 500)
	}
	if status != "running" {
		agent.ended = time.Now().UnixMilli()
	}
	a.agents(parent, agent.call)
}

func (a *codexAdapter) using(t *codexThread, i *codexItem) {
	parent := a.threads[t.parent]
	if parent == nil || parent.agents[t.id] == nil {
		return
	}
	agent := parent.agents[t.id]
	input := object(object(i.part["state"])["input"])
	agent.tools++
	agent.tool, agent.toolStarted, agent.target = str(i.part["name"]), i.started, ""
	for _, key := range []string{"command", "path", "query", "url", "name"} {
		agent.target = cmp.Or(agent.target, clippedText(str(input[key]), 200))
	}
	a.agents(parent, agent.call)
}

func (a *codexAdapter) agents(t *codexThread, call string) {
	if call == "" {
		return
	}
	list, message := []obj{}, ""
	for _, agent := range t.agents {
		if agent.call != call {
			continue
		}
		message = agent.message
		view := obj{"id": agent.id, "name": cmp.Or(agent.name, agent.role, agent.id), "agent": agent.role, "task": agent.task,
			"status": cmp.Or(agent.status, "queued"), "note": agent.note, "model": agent.model, "toolCount": agent.tools, "tokens": agent.tokens}
		if agent.status == "running" && agent.tool != "" {
			view["tool"], view["target"], view["toolStarted"] = agent.tool, agent.target, agent.toolStarted
		}
		if agent.ended > 0 {
			view["durationMs"] = agent.ended - agent.started
		}
		list = append(list, view)
	}
	a.hub.emit("session.subagent.updated", t.id, obj{"id": call, "assistantMessageID": message, "agents": list})
}
