package ade

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// codexQuestion is a request of the server that waits for the user.
type codexQuestion struct {
	session, id, kind string
	answer            <-chan pendingAttentionAnswer
	// reply makes the server's result out of the user's answer.
	reply func(pendingAttentionAnswer) obj
}

const codexWithdrawn = "withdrawn"

// request takes a request of the server. It runs in the reader: the notice that
// a request has gone must find it. It must not wait for the server to read.
func (a *codexAdapter) request(id json.RawMessage, method string, p obj) {
	q := codexQuestion{session: str(p["threadId"]), id: "codex-" + token()[:16], kind: "permission"}
	card, payload := &codexCard{}, obj{}
	a.mu.Lock()
	t := a.thread(q.session)
	item := t.log.item(p)
	switch method {
	case "item/commandExecution/requestApproval":
		q.reply = codexCommandApproval(card, p, payload, t.dir)
	case "item/fileChange/requestApproval":
		q.reply = codexChangeApproval(card, p, payload, item, t.dir)
	case "item/permissions/requestApproval":
		q.reply = codexPermissionApproval(card, p, payload, t.dir)
	case "item/tool/requestUserInput":
		q.kind, q.reply = "form", codexUserInput(p, payload)
	case "mcpServer/elicitation/request":
		meta, schema := object(p["_meta"]), object(p["requestedSchema"])
		switch asks := len(object(schema["properties"])) + len(rows(schema["required"])); {
		case p["mode"] == "form" && meta["codex_approval_kind"] == "mcp_tool_call":
			q.reply = codexToolApproval(card, p, meta, payload)
		case p["mode"] == "form" && meta["codex_approval_kind"] == nil && asks == 0:
			q.reply = codexConfirmation(card, p, payload)
		default:
			q.kind, q.reply = "form", codexElicitation(card, p, payload)
		}
	default:
		a.mu.Unlock()
		go a.write(obj{"id": id, "error": obj{"code": -32601, "message": "ez-code does not answer " + method}})
		return
	}
	if q.kind == "form" {
		// The Daemon offers no answer to a form it cannot read, so the server
		// would wait for ever.
		var read AttentionRequest
		if normalizeAttentionFields(&read, payload); !slices.Contains(read.Decisions, "answer") {
			card.refuse("표시할 수 없는 입력 항목")
		}
	}
	if card.problem != "" {
		detail := ""
		if message := str(p["message"]); message != "" {
			detail = "내용: " + codexLine(message)
		}
		a.notice(t, "warning", "Codex의 요청에 "+card.problem+"이(가) 있어 ez-code가 거절했습니다. 필요하면 터미널의 Codex에서 진행하세요.", detail)
		a.mu.Unlock()
		go a.write(obj{"id": id, "result": q.reply(pendingAttentionAnswer{Action: "reject"})})
		return
	}
	if q.kind == "permission" {
		card.reach.Directory, card.reach.Mode = t.dir, t.mode
		payload["resources"], payload["reach"] = card.lines, card.reach
	}
	if item != nil && item.kind == codexTool {
		payload["source"] = obj{"type": "tool", "messageID": a.step(t, item), "id": item.id}
		if len(item.over) > 0 {
			a.progress(t, item)
		}
	}
	payload["id"], payload["sessionID"] = q.id, q.session
	q.answer = a.attn.add(&pendingAttentionItem{ID: q.id, SessionID: q.session, Directory: t.dir, Kind: q.kind, Payload: payload})
	a.asked[string(id)] = q
	event := "permission.asked"
	if q.kind == "form" {
		event = "form.created"
	}
	a.hub.emit(event, q.session, maps.Clone(payload))
	a.mu.Unlock()
	go a.await(id, q)
}

func (a *codexAdapter) await(id json.RawMessage, q codexQuestion) {
	answer := <-q.answer
	a.mu.Lock()
	delete(a.asked, string(id))
	a.mu.Unlock()
	if answer.Action != codexWithdrawn {
		_ = a.write(obj{"id": id, "result": q.reply(answer)})
	}
	closed := obj{"id": q.id, "sessionID": q.session}
	switch {
	case q.kind == "permission":
		closed["decision"] = answer.Action
		if answer.Action == codexWithdrawn {
			closed["decision"] = "reject"
		}
		a.hub.emit("permission.replied", q.session, closed)
	case answer.Action == "submit":
		a.hub.emit("form.replied", q.session, closed)
	default:
		a.hub.emit("form.cancelled", q.session, closed)
	}
}

// withdraw takes back a request the server no longer waits for. After an answer
// the same notice only confirms it. Called with a.mu held.
func (a *codexAdapter) withdraw(session string, request any) {
	raw, err := json.Marshal(request)
	if err != nil {
		return
	}
	if q, ok := a.asked[string(raw)]; ok && q.session == session {
		a.attn.reply(q.session, q.id, q.kind, pendingAttentionAnswer{Action: codexWithdrawn})
	}
}

func codexUserInput(p, payload obj) func(pendingAttentionAnswer) obj {
	fields := []any{}
	for _, v := range rows(p["questions"]) {
		q := object(v)
		field := obj{"key": str(q["id"]), "type": "string", "title": visibleText(str(q["header"])), "description": visibleText(str(q["question"])), "required": true}
		options := []any{}
		for _, v := range rows(q["options"]) {
			o := object(v)
			options = append(options, obj{"value": str(o["label"]), "label": visibleText(str(o["label"])), "description": visibleText(str(o["description"]))})
		}
		if len(options) > 0 {
			field["options"] = options
			field["custom"] = q["isOther"] == true
		}
		if q["isSecret"] == true {
			field["format"] = "password"
		}
		fields = append(fields, field)
	}
	payload["metadata"], payload["fields"] = obj{"kind": "question"}, fields
	return func(answer pendingAttentionAnswer) obj {
		answers := obj{}
		if answer.Action == "submit" {
			for key, value := range answer.Answers {
				if text := str(value); text != "" {
					answers[key] = obj{"answers": []string{text}}
				}
			}
		}
		return obj{"answers": answers} // none: the user did not answer
	}
}

// codexElicitation is a question of an MCP server. What a form cannot answer,
// a page to open or a proof to give, is refused, and so is a form that has more
// than ez-code can show: the server would get an answer to all of it.
func codexElicitation(c *codexCard, p, payload obj) func(pendingAttentionAnswer) obj {
	server, message := str(p["serverName"]), visibleText(str(p["message"]))
	fields, types := codexFormFields(object(p["requestedSchema"]))
	if p["mode"] != "form" || object(p["_meta"])["codex_approval_kind"] != nil {
		c.refuse("MCP 서버 ‘" + codexLine(server) + "’의 답할 수 없는 요청")
	}
	if !attentionText(message) {
		c.refuse("MCP 서버 ‘" + codexLine(server) + "’의 너무 긴 질문")
	}
	payload["title"], payload["fields"] = "입력 요청", fields
	payload["metadata"] = obj{"kind": "mcp-elicitation", "server": codexLine(server), "message": message}
	return func(answer pendingAttentionAnswer) obj {
		if answer.Action != "submit" {
			return obj{"action": "decline", "content": nil, "_meta": nil}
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
		return obj{"action": "accept", "content": content, "_meta": nil}
	}
}

// codexFormFields are the fields of a form, or none when one of them is of a
// type a form does not have.
func codexFormFields(schema obj) ([]any, map[string]string) {
	properties := object(schema["properties"])
	required := rows(schema["required"])
	types := map[string]string{}
	fields := []any{}
	for _, key := range slices.Sorted(maps.Keys(properties)) {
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
		field := obj{"key": key, "type": kind, "title": visibleText(cmp.Or(str(p["title"]), key)), "description": visibleText(str(p["description"])), "required": slices.Contains(required, any(key))}
		options := []any{}
		names := rows(p["enumNames"])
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
	if len(fields) == 0 {
		return nil, nil
	}
	return fields, types
}
