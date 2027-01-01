package ade

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"ez-code/internal/tasks"
)

// claudeAsked is a request of the process that waits for the user.
type claudeAsked struct {
	id, kind string
	p        *claudeProcess // nil when ez-code itself asks
	request  obj            // of the process
	folder   string         // where the command starts, as the card says
	answer   <-chan pendingAttentionAnswer
	// reply makes the answer for the process out of the user's. Called with
	// claudeAdapter.mu held.
	reply func(pendingAttentionAnswer) obj
}

const claudeWithdrawn = "withdrawn"

// The shell of a conversation stays in the folder that a command went to, as long
// as that is the session's or below it, and so the next command starts there.
// Claude Code tells nobody but a hook, which it calls for every command: before
// it asks about that or runs it, and when it has run.
var claudeHooks = func() obj {
	shells := []any{obj{"matcher": strings.Join(claudeShells, "|"), "hookCallbackIds": []string{claudeRuns}}}
	return obj{"PreToolUse": shells, "PostToolUse": shells}
}()

const claudeRuns = "ez-code-runs"

// claudeStarted is a command between these two calls.
type claudeStarted struct {
	folder string // where it starts, "" when nobody can tell
	agent  bool   // a sub-agent has it, whose shell stays where the agent began
	moves  bool   // it can take the shell of the conversation elsewhere
}

var claudeMoves = regexp.MustCompile(`(?i)\b(cd|chdir|pushd|popd|sl|(set|push|pop)-location)\b`)

// runs takes note of what the hook tells. Called by the reader, so before the
// request to allow the command.
func (a *claudeAdapter) runs(p *claudeProcess, call obj) {
	a.mu.Lock()
	defer a.mu.Unlock()
	id, folder, agent := str(call["tool_use_id"]), str(call["cwd"]), str(call["agent_id"]) != ""
	if call["hook_event_name"] == "PreToolUse" {
		p.shells[id] = &claudeStarted{folder, agent, !agent && claudeMoves.MatchString(str(object(call["tool_input"])["command"]))}
		return
	}
	delete(p.shells, id)
	for _, beside := range p.shells {
		if !agent && !beside.agent && beside.folder != folder {
			beside.folder = "" // it began to wait before the shell went elsewhere
		}
	}
}

// startsIn is the folder that a command starts in, or "". Those that only read
// run side by side, so while one waits to be allowed another can move the shell.
// Called with claudeAdapter.mu held.
func (p *claudeProcess) startsIn(id string) string {
	shell := p.shells[id]
	if shell == nil {
		return ""
	}
	for other, beside := range p.shells {
		if other != id && beside.moves && !shell.agent {
			return ""
		}
	}
	return shell.folder
}

// request takes a request of the process. The reader calls it, so that the
// message that takes one back finds it. It does not write the answer itself:
// while a long message is on its way in, Claude Code may be waiting for the
// reader.
func (a *claudeAdapter) request(p *claudeProcess, id string, r obj) {
	kind, server := str(r["subtype"]), object(r["mcp_server"])
	switch {
	case p.chat == nil:
	case kind == "hook_callback" && r["callback_id"] == claudeRuns:
		a.runs(p, object(r["input"]))
		a.asksAgain(p)
		go p.answer(id, obj{}) // nothing about whether it may run
		return
	case kind == "mcp_message" && a.bridge != nil && r["server_name"] == claudeTools:
		a.relay(p, id, object(r["message"]))
		return
	case kind == "can_use_tool" && server["source"] == "sdk" && server["name"] == claudeTools && !claudeKeeps(str(r["tool_name"])):
		// The rule for ez-code's tools covers every mode but the one for plans.
		// There an agent may draw and read; what it would write down, the user
		// is asked about.
		go p.answer(id, claudeAllow(r))
		return
	case kind == "can_use_tool" || kind == "elicitation":
		a.asks(p, id, r)
		return
	}
	go p.refuse(id, "ez-code does not answer "+kind)
}

// asksAgain takes back the questions about commands that would start in another
// folder by now than their cards say, and asks them anew. Beside a command that
// waits for the user others that only read can go on, and one of them can take the
// shell elsewhere. The reader calls it: what the process no longer waits for must
// not be asked again. It can tell of the end of a command before it takes back the
// question.
func (a *claudeAdapter) asksAgain(p *claudeProcess) {
	again := map[string]obj{}
	a.mu.Lock()
	for id, q := range p.chat.asked {
		call := str(q.request["tool_use_id"])
		if q.p == p && p.shells[call] != nil && p.startsIn(call) != q.folder && a.drop(p.chat, id) {
			again[id] = q.request
		}
	}
	a.mu.Unlock()
	for id, r := range again {
		a.asks(p, id, r)
	}
}

// claudeKeeps is true for a tool that changes the tasks or notes of the Project.
func claudeKeeps(name string) bool {
	return slices.ContainsFunc(tasks.Tools(), func(tool tasks.Tool) bool {
		return tool.Writes && name == "mcp__"+claudeTools+"__"+tool.Name
	})
}

func (a *claudeAdapter) asks(p *claudeProcess, id string, r obj) {
	c, q := p.chat, &claudeAsked{id: "claude-" + token()[:16], kind: "form", p: p, request: r}
	card, payload := &claudeCard{}, obj{}
	if a.vouches(p, r) {
		go p.answer(id, claudeAllow(r))
		return
	}
	// These look at the disk, which can take its time.
	if r["tool_name"] == "Skill" {
		about := &claudeCard{}
		files, _ := a.skillFiles(a.where(c), strings.TrimPrefix(str(object(r["input"])["skill"]), "/"))
		about.skill(files)
		card.brought = about.details
	}
	paths, problem := a.places(r)
	grant := claudeLasting(r, a.home, a.where(c))
	if problem != "" {
		card.refuse(problem)
	}
	made := !slices.ContainsFunc(paths, claudeIsFile)
	a.mu.Lock()
	switch tool := str(r["tool_name"]); {
	case r["subtype"] == "elicitation":
		q.reply = claudeElicitation(card, r, payload)
	case tool == "AskUserQuestion":
		q.reply = claudeQuestions(r, payload)
	case tool == "ExitPlanMode":
		q.reply = claudePlanned(card, r, payload)
	default:
		card.folder = p.startsIn(str(r["tool_use_id"]))
		q.folder = card.folder
		q.kind, q.reply = "permission", c.approval(card, r, payload, a.home, paths, made, grant)
		reach := object(payload["reach"])
		reach["placeOnly"], reach["mode"], reach["decision"] = p.placeOnly(r), p.mode(p.launch.mode), slices.Contains(claudeAlone, tool)
	}
	// The Daemon offers no answer to a request it cannot read, and Claude Code
	// would wait for ever.
	var read AttentionRequest
	if q.kind == "form" {
		normalizeAttentionFields(&read, payload)
	} else {
		new(Provider).normalizeAttentionPermission(&read, payload)
	}
	if !slices.Contains(read.Decisions, "answer") && !slices.Contains(read.Decisions, "once") {
		card.refuse("표시할 수 없는 내용이 있습니다")
	}
	if card.problem != "" {
		a.notice(c, "warning", "ez-code가 Claude Code의 요청을 거절했습니다: "+card.problem+". 필요하면 터미널의 Claude Code에서 진행하세요.")
		reply := q.reply(pendingAttentionAnswer{Action: "reject"})
		if reply["behavior"] == "deny" {
			reply = claudeDeny("ez-code가 사용자에게 묻지 않고 거절했습니다: " + card.problem + ".")
		}
		a.mu.Unlock()
		go p.answer(id, reply)
		return
	}
	call := c.log.calls[str(r["tool_use_id"])]
	if t := c.log.tasks[str(r["agent_id"])]; t != nil {
		call = c.log.calls[c.log.root(t).call] // the conversation has only this one
	}
	if call != nil {
		payload["source"] = obj{"type": "tool", "messageID": call.message, "id": call.id}
	}
	a.open(c, id, q, payload)
	a.mu.Unlock()
	go func() {
		if reply := a.await(c, id, q); reply != nil {
			p.answer(id, reply)
		}
	}()
}

// open puts a question to the user. Called with a.mu held.
func (a *claudeAdapter) open(c *claudeChat, id string, q *claudeAsked, payload obj) {
	payload["id"], payload["sessionID"] = q.id, c.id
	q.answer = a.attn.add(&pendingAttentionItem{ID: q.id, SessionID: c.id, Directory: c.dir, Kind: q.kind, Payload: payload})
	c.asked[id] = q
	event := "permission.asked"
	if q.kind == "form" {
		event = "form.created"
	}
	a.hub.emit(event, c.id, maps.Clone(payload))
}

// vouches reports whether the user has no question to answer. That is so for a
// skill they allowed for the session, unless it is told of another Project, and
// for a message to a sub-agent that this process started: by its ID, as another
// chat can have any name.
func (a *claudeAdapter) vouches(p *claudeProcess, r obj) bool {
	input := object(r["input"])
	a.mu.Lock()
	defer a.mu.Unlock()
	switch c := p.chat; r["tool_name"] {
	case "Skill":
		return slices.Contains(c.skills, strings.TrimPrefix(str(input["skill"]), "/")) && r["suppress_always_allow_rule"] != true && len(c.names(a.home, input)) == 0
	case "SendMessage":
		to := str(input["to"])
		if to == "" || r["decision_reason_type"] != "rule" || r["decision_reason_rule_source"] != "flagSettings" {
			return false // more than ez-code's own rule is against it
		}
		for _, call := range c.log.calls {
			if call.name == "Agent" && call.started >= p.started && call.result != nil && !call.result.failed && call.result.detail.AgentID == to {
				return true
			}
		}
	}
	return false
}

// await is what the process is told once the user has answered, or nothing when
// nobody waits for that any more.
func (a *claudeAdapter) await(c *claudeChat, id string, q *claudeAsked) (reply obj) {
	answer := <-q.answer
	a.mu.Lock()
	if c.asked[id] == q {
		delete(c.asked, id)
	}
	if answer.Action != claudeWithdrawn {
		reply = q.reply(answer)
	}
	c.last = time.Now()
	a.mu.Unlock()
	closed := obj{"id": q.id, "sessionID": c.id}
	switch {
	case q.kind == "permission":
		closed["decision"] = answer.Action
		if reply == nil {
			closed["decision"] = "reject"
		}
		a.hub.emit("permission.replied", c.id, closed)
	case answer.Action == "submit":
		a.hub.emit("form.replied", c.id, closed)
	default:
		a.hub.emit("form.cancelled", c.id, closed)
	}
	return reply
}

// withdraw takes back a request the process no longer waits for. It gets no
// answer.
func (a *claudeAdapter) withdraw(p *claudeProcess, id string) {
	p.mu.Lock()
	stop := p.calls[id]
	delete(p.calls, id)
	p.mu.Unlock()
	if stop != nil {
		stop()
	}
	if p.chat != nil {
		a.mu.Lock()
		a.drop(p.chat, id)
		a.mu.Unlock()
	}
}

// drop is called with a.mu held. It is false when the request has its answer, or
// never was.
func (a *claudeAdapter) drop(c *claudeChat, id string) bool {
	q := c.asked[id]
	if q == nil {
		return false
	}
	delete(c.asked, id)
	return a.attn.reply(c.id, q.id, q.kind, pendingAttentionAnswer{Action: claudeWithdrawn})
}

func claudeAllow(r obj, updates ...any) obj {
	input := object(r["input"])
	if input == nil {
		input = obj{}
	}
	out := obj{"behavior": "allow", "updatedInput": input}
	if len(updates) > 0 {
		out["updatedPermissions"] = updates
	}
	return out
}

// The refusal is also what the conversation shows as the result of the tool.
func claudeDeny(why string) obj { return obj{"behavior": "deny", "message": why} }

const claudeRefused = "사용자가 허용하지 않았습니다."

// The permission modes in words.
var (
	claudeModeTexts = map[string]string{
		claudeDefault: "기본", claudeManual: "변경마다 확인", "acceptEdits": "파일 수정 자동 승인", claudePlan: "계획",
		"auto": "자동", "dontAsk": "묻지 않고 거절", "bypassPermissions": "모든 확인 생략",
	}
	claudeModeEffects = map[string]string{
		claudeDefault: "Claude Code 설정에 정한 모드를 따릅니다.", claudeManual: "미리 허용한 것 외에는 파일 수정과 명령 실행 전에 묻습니다.",
		"acceptEdits": "세션 폴더의 파일을 묻지 않고 만들고, 고치고, 덮어쓰고, 옮기고, 삭제합니다. rm, mv, cp, sed 같은 명령도 묻지 않고 실행합니다.",
		claudePlan:    "파일을 바꾸지 않고 계획을 세웁니다.", "auto": "Claude Code가 위험하다고 판단한 작업만 막습니다.",
		"dontAsk": "미리 허용하지 않은 작업과 스킬 실행은 묻지 않고 거절합니다.", "bypassPermissions": "묻지 않고 모두 실행합니다.",
	}
)

// claudeQuestions is the agent's own question. An answer can be one of its
// options, several, or words of the user's.
func claudeQuestions(r, payload obj) func(pendingAttentionAnswer) obj {
	input := object(r["input"])
	questions, fields := rows(input["questions"]), []any{}
	key := func(i int) string { return "q" + strconv.Itoa(i) }
	for i, v := range questions {
		q := object(v)
		options := []any{}
		for _, v := range rows(q["options"]) {
			o := object(v)
			about := strings.TrimSpace(str(o["description"]) + "\n" + str(o["preview"]))
			options = append(options, obj{"value": str(o["label"]), "label": visibleText(str(o["label"])), "description": visibleText(about)})
		}
		field := obj{"key": key(i), "type": "string", "title": visibleText(cmp.Or(str(q["header"]), "질문")), "description": visibleText(str(q["question"])),
			"options": options, "custom": true}
		if q["multiSelect"] == true {
			field["type"] = "multiselect"
		}
		fields = append(fields, field)
	}
	payload["metadata"], payload["fields"] = obj{"kind": "question"}, fields
	return func(answer pendingAttentionAnswer) obj {
		if answer.Action != "submit" {
			return claudeDeny("사용자가 질문에 답하지 않았습니다.")
		}
		answers, skipped := obj{}, obj{}
		for i, v := range questions {
			text, _ := answer.Answers[key(i)].(string)
			if chosen, ok := attentionStrings(answer.Answers[key(i)]); ok {
				text = strings.Join(chosen, ", ")
			}
			if question := str(object(v)["question"]); text != "" {
				answers[question] = text
			} else {
				skipped[question] = obj{"unanswered": "skipped"}
			}
		}
		out := maps.Clone(input)
		out["answers"] = answers
		if len(skipped) > 0 {
			out["annotations"] = skipped
		}
		return claudeAllow(obj{"input": out})
	}
}

// The answers to a plan.
const (
	claudeGoEdits  = "acceptEdits"
	claudeGoManual = "default"
	claudeRevise   = "revise"
)

// claudeWanted reports whether an entry of a plan is one a line can stand for:
// a tool and what it is for, and nothing else.
func claudeWanted(entry obj) bool {
	_, named := entry["tool"].(string)
	prompt, _ := entry["prompt"].(string)
	return named && strings.TrimSpace(prompt) != "" && len(entry) == 2
}

// claudePlanned shows the plan and asks how to go on.
func claudePlanned(card *claudeCard, r, payload obj) func(pendingAttentionAnswer) obj {
	input := object(r["input"])
	card.add("계획", cmp.Or(strings.TrimSpace(str(input["plan"])), "내용이 없습니다. Claude Code가 계획을 적지 않고 승인을 요청했습니다."))
	shown := []string{}
	if strings.TrimSpace(str(input["plan"])) != "" {
		shown = append(shown, "plan")
	}
	if wants, ok := input["allowedPrompts"].([]any); ok && !slices.ContainsFunc(wants, func(v any) bool { return !claudeWanted(object(v)) }) {
		shown = append(shown, "allowedPrompts")
		for _, v := range wants {
			card.add("계획에 적은 작업", strings.TrimSpace(str(object(v)["tool"])+" "+str(object(v)["prompt"])))
		}
	}
	card.rest(input, shown...)
	card.into(payload)
	option := func(value, label, about string) obj { return obj{"value": value, "label": label, "description": about} }
	payload["title"] = "계획 승인"
	payload["fields"] = []any{
		obj{"key": "next", "type": "string", "title": "이 계획대로 진행할까요?", "description": "", "required": true, "options": []any{
			option(claudeGoEdits, "진행하고 파일 수정은 자동 승인", claudeModeEffects["acceptEdits"]),
			option(claudeGoManual, "진행하면서 변경마다 확인", claudeModeEffects[claudeManual]),
			option(claudeRevise, "계획을 더 다듬기", "계획 모드에 머무릅니다."),
		}},
		obj{"key": "feedback", "type": "string", "title": "다듬을 내용", "description": "", "when": []any{obj{"key": "next", "op": "eq", "value": claudeRevise}}},
	}
	return func(answer pendingAttentionAnswer) obj {
		next := str(answer.Answers["next"])
		if answer.Action == "submit" && (next == claudeGoEdits || next == claudeGoManual) {
			return claudeAllow(r, obj{"type": "setMode", "mode": next, "destination": "session"})
		}
		return claudeDeny(cmp.Or(strings.TrimSpace(str(answer.Answers["feedback"])), "사용자가 계획을 승인하지 않았습니다. 계획 모드를 유지하세요."))
	}
}

// claudeElicitation is a question of an MCP server. What a form cannot answer,
// as a page to open, is refused, and so is a form that has more than ez-code
// can show: the server would get an answer to all of it.
func claudeElicitation(card *claudeCard, r, payload obj) func(pendingAttentionAnswer) obj {
	server, message := visibleText(str(r["mcp_server_name"])), visibleText(str(r["message"]))
	fields, types := claudeFormFields(object(r["requested_schema"]), rows(r["property_order"]))
	if mode := str(r["mode"]); mode != "" && mode != "form" {
		card.refuse("MCP 서버 ‘" + server + "’의 요청에는 ez-code에서 답할 수 없습니다")
	}
	if !attentionText(message) {
		card.refuse("MCP 서버 ‘" + server + "’의 질문이 너무 깁니다")
	}
	payload["title"], payload["fields"] = "입력 요청", fields
	payload["metadata"] = obj{"kind": "mcp-elicitation", "server": server, "message": message}
	return func(answer pendingAttentionAnswer) obj {
		if answer.Action != "submit" {
			return obj{"action": "decline"}
		}
		content := obj{}
		for key, value := range answer.Answers {
			text, isText := value.(string)
			switch types[key] {
			case "boolean":
				if isText {
					value = text == "true"
				}
			case "number", "integer":
				if n, err := strconv.ParseFloat(strings.TrimSpace(text), 64); isText && err == nil {
					value = n
				}
			}
			content[key] = value
		}
		return obj{"action": "accept", "content": content}
	}
}

// claudeFormFields are the fields of a form, or none when one of them is of a
// type a form does not have.
func claudeFormFields(schema obj, order []any) ([]any, map[string]string) {
	properties, types, fields := object(schema["properties"]), map[string]string{}, []any{}
	keys := slices.Sorted(maps.Keys(properties))
	at := func(key string) int {
		if i := slices.Index(order, any(key)); i >= 0 {
			return i
		}
		return len(order)
	}
	slices.SortStableFunc(keys, func(x, y string) int { return cmp.Compare(at(x), at(y)) })
	for _, key := range keys {
		p := object(properties[key])
		kind := cmp.Or(str(p["type"]), "string")
		choices := p
		switch kind {
		case "string", "number", "integer", "boolean":
		case "array":
			kind, choices = "multiselect", object(p["items"])
		default:
			return nil, nil
		}
		field := obj{"key": key, "type": kind, "title": visibleText(cmp.Or(str(p["title"]), key)), "description": visibleText(str(p["description"])),
			"required": slices.Contains(rows(schema["required"]), any(key))}
		options, names := []any{}, rows(p["enumNames"])
		for i, v := range rows(choices["enum"]) {
			label := str(v)
			if i < len(names) {
				label = cmp.Or(str(names[i]), label)
			}
			options = append(options, obj{"value": str(v), "label": visibleText(label)})
		}
		for _, v := range append(rows(choices["oneOf"]), rows(choices["anyOf"])...) {
			o := object(v)
			options = append(options, obj{"value": str(o["const"]), "label": visibleText(cmp.Or(str(o["title"]), str(o["const"])))})
		}
		if len(options) > 0 {
			field["options"] = options
		}
		for _, name := range []string{"default", "format", "minLength", "maxLength", "minItems", "maxItems", "minimum", "maximum"} {
			if p[name] != nil {
				field[name] = p[name]
			}
		}
		types[key] = kind
		fields = append(fields, field)
	}
	return fields, types
}
