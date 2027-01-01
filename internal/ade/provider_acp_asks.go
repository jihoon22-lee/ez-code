package ade

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"ez-code/internal/acp"
)

// Requested answers what the agent asks of the user.
func (a *acpAdapter) Requested(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "session/request_permission":
		var p acp.PermissionParams
		_ = acp.Decode(params, &p)
		return acp.PermissionResult{Outcome: a.askPermission(ctx, p)}, nil
	case "elicitation/create":
		var p acp.ElicitationParams
		_ = acp.Decode(params, &p)
		return a.askForm(ctx, p), nil
	}
	return nil, acp.MethodNotFound(method)
}

// known is the call a request is about, with what was said of it before.
func (a *acpAdapter) known(sid string, u *acp.Update) *acp.Update {
	a.mu.Lock()
	defer a.mu.Unlock()
	var call acp.Update
	if s := a.sessions[sid]; s != nil {
		call = s.calls[u.ID].said
	}
	call = withUpdate(call, u)
	return &call
}

// purpose is why the agent makes a call, if it says so. The conversation does not
// show the call while its request waits, so the card has to tell.
func (a *acpAdapter) purpose(sid string, call *acp.Update) string {
	if why := strings.TrimSpace(str(call.Meta["intent"])); why != "" {
		return clippedText(why, acpIntentSize)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.sessions[sid]; s != nil {
		return s.ToolMeta[call.ID].Intent
	}
	return ""
}

// ask shows a request to the user and waits for the answer. The agent that goes
// away takes it back.
func (a *acpAdapter) ask(ctx context.Context, kind, sid, dir string, payload obj) (answer pendingAttentionAnswer) {
	asked, answered, refused := "form.created", "form.replied", "form.cancelled"
	id := "acp-form-" + token()[:12]
	if kind == "permission" {
		asked, answered, refused = "permission.asked", "permission.replied", "permission.replied"
		id = "acp-perm-" + token()[:12]
	}
	payload["id"], payload["sessionID"] = id, sid
	a.mu.Lock()
	if s := a.sessions[sid]; s == nil || s.run != nil && s.run.stopping {
		// Nobody can be shown a request of no session. That of a run the user
		// has ended is answered by that.
		a.mu.Unlock()
		return pendingAttentionAnswer{Action: "reject", Cancelled: true}
	}
	replyCh := a.attn.add(&pendingAttentionItem{ID: id, SessionID: sid, Directory: dir, Kind: kind, Payload: payload})
	a.mu.Unlock()
	defer a.attn.remove(id)
	a.hub.emit(asked, sid, payload)
	select {
	case answer = <-replyCh:
	case <-ctx.Done():
		answer = pendingAttentionAnswer{Action: "reject", Cancelled: true}
	}
	about := obj{"id": id, "sessionID": sid}
	if kind == "permission" {
		about["decision"] = answer.Action
	}
	if answer.Action == "reject" {
		answered = refused
	}
	a.hub.emit(answered, sid, about)
	return answer
}

// What an option grants, by its kind. Its position says nothing, and its name
// is for the user to read.
var acpGrants = map[string]string{
	"allow_once": "이번만 허용", "allow_always": "앞으로도 허용", "reject_once": "이번만 거절", "reject_always": "앞으로도 거절",
}

func (a *acpAdapter) askPermission(ctx context.Context, p acp.PermissionParams) acp.Outcome {
	sid, dir := a.publicSession(p.SessionID)
	call := a.known(p.SessionID, &p.ToolCall)
	if option := a.grantOwn(sid, call, p.Options); option != "" {
		return acp.Selected(option)
	}
	card := newACPCard(call, dir)
	if why := a.purpose(sid, &p.ToolCall); why != "" {
		card.decides("목적", why) // the agent's own word for it, so below what it does
	}
	var options []acp.PermissionOption
	byKind, several := map[string][]string{}, false
	for _, option := range p.Options {
		if option.ID == "" || slices.ContainsFunc(options, func(o acp.PermissionOption) bool { return o.ID == option.ID }) {
			continue
		}
		option.Name = strings.ReplaceAll(visibleText(cmp.Or(strings.TrimSpace(option.Name), option.ID)), "\n", "⏎ ")
		options, byKind[option.Kind] = append(options, option), append(byKind[option.Kind], option.ID)
		several = several || acpGrants[option.Kind] != "" && len(byKind[option.Kind]) > 1
	}
	means := func(button, id string) string {
		if i := slices.IndexFunc(options, func(o acp.PermissionOption) bool { return o.ID == id }); i >= 0 {
			return button + " → CLI의 ‘" + options[i].Name + "’"
		}
		return button + " → 요청 취소"
	}
	// Of several options of one kind none is taken for the user.
	refusals := cmp.Or(len(byKind["reject_once"]), len(byKind["reject_always"]))
	reject := ""
	if refusals == 1 {
		reject = slices.Concat(byKind["reject_once"], byKind["reject_always"])[0]
	}
	refusal := means("거절", reject)
	if several {
		if lines, whole := card.lines(nil, refusal); whole {
			return a.askOption(ctx, sid, dir, options, reject, obj{"title": card.title, "metadata": obj{"kind": attentionDetails, "lines": lines}})
		}
	}

	allowOnce, allowAlways := "", ""
	var answers, without []string
	for _, option := range options {
		switch {
		case option.Kind == "allow_once":
			allowOnce = option.ID
		case option.Kind == "allow_always":
			allowAlways = option.ID
		case option.ID != reject:
			without = append(without, "‘"+option.Name+"’")
		}
	}
	if allowOnce != "" {
		answers = append(answers, means("이번만 허용", allowOnce))
	}
	if allowAlways != "" {
		answers = append(answers, means("CLI 규칙으로 허용", allowAlways))
	}
	if len(without) > 0 {
		refusal += "\n버튼이 없는 CLI의 선택지: " + strings.Join(without, ", ")
	}
	lines, whole := card.lines(answers, refusal)
	if !whole {
		allowOnce, allowAlways = "", ""
	}
	resources := []string{}
	for _, text := range card.on {
		if word := acpWord(text); !slices.Contains(resources, word) {
			resources = append(resources, word)
		}
	}
	reach := card.reach(call)
	reach.Decision = call.ToolKind == "switch_mode"
	payload := obj{"action": card.title, "resources": resources, "metadata": obj{"kind": attentionDetails, "lines": lines}}
	a.mu.Lock()
	if s := a.sessions[p.SessionID]; s != nil {
		reach.Mode = s.Agent
		if message := s.call(p.ToolCall.ID).message; message != "" && p.ToolCall.ID != "" {
			payload["source"] = obj{"type": "tool", "messageID": message, "id": p.ToolCall.ID}
		}
	}
	a.mu.Unlock()
	payload["reach"] = reach
	if allowAlways != "" {
		payload["save"] = []string{strings.TrimPrefix(means("", allowAlways), " → ")}
	}
	if allowOnce == "" {
		payload["once"] = false // so that it is not offered to the user
	}
	answer := a.ask(ctx, "permission", sid, dir, payload)
	option := reject
	switch answer.Action {
	case "once":
		option = allowOnce
	case "always":
		option = cmp.Or(allowAlways, allowOnce) // once grants less than asked for
	}
	if option == "" || answer.Cancelled {
		return acp.Cancelled
	}
	return acp.Selected(option)
}

// grantOwn is the option that allows a call of one of ez-code's tools this once,
// if that is what the agent asks about.
func (a *acpAdapter) grantOwn(sid string, call *acp.Update, options []acp.PermissionOption) (option string) {
	if a.cli.own == nil || !a.cli.own(call) {
		return ""
	}
	a.mu.Lock()
	s := a.sessions[sid]
	offered := s != nil && s.toolKey != "" && (s.run == nil || !s.run.stopping)
	a.mu.Unlock()
	if !offered {
		return ""
	}
	for _, o := range options {
		if o.Kind != "allow_once" {
			continue
		}
		if option != "" {
			return ""
		}
		option = o.ID
	}
	return option
}

// askOption lets the user choose by name when the agent has several options of
// one kind: which of them a button would mean is not for ez-code to decide.
func (a *acpAdapter) askOption(ctx context.Context, sid, dir string, options []acp.PermissionOption, reject string, payload obj) acp.Outcome {
	var choices []obj
	for i, option := range options {
		grants := cmp.Or(acpGrants[option.Kind], "CLI가 무엇을 허용하는지 알리지 않은 선택지")
		choices = append(choices, obj{"value": strconv.Itoa(i + 1), "label": option.Name, "description": grants})
	}
	payload["fields"] = []obj{{"key": "option", "type": "string", "title": "CLI가 제시한 선택지", "description": "", "required": true, "options": choices}}
	answer := a.ask(ctx, "form", sid, dir, payload)
	option := reject
	if answer.Action != "reject" {
		i, _ := strconv.Atoi(str(answer.Answers["option"]))
		if i < 1 || i > len(options) {
			return acp.Cancelled
		}
		option = options[i-1].ID
	}
	if option == "" || answer.Cancelled {
		return acp.Cancelled
	}
	return acp.Selected(option)
}

func (a *acpAdapter) askForm(ctx context.Context, p acp.ElicitationParams) acp.ElicitationResult {
	payload := acpQuestion(strings.TrimSpace(p.Message))
	props := p.Schema.Properties
	propTypes := map[string]string{}
	fields := make([]obj, 0, len(props))
	for _, key := range slices.Sorted(maps.Keys(props)) {
		prop := props[key]
		if prop == nil {
			continue
		}
		propTypes[key] = cmp.Or(str(prop["type"]), "string")
		field := obj{
			"key":         key,
			"type":        propTypes[key],
			"title":       clippedText(visibleText(cmp.Or(strings.TrimSpace(str(prop["title"])), key)), 240),
			"description": clippedText(visibleText(str(prop["description"])), acpFormText),
			"required":    slices.Contains(p.Schema.Required, key),
		}
		if def, ok := prop["default"]; ok && def != nil {
			field["default"] = def
		}
		choices := prop
		if items := object(prop["items"]); propTypes[key] == "array" && items != nil {
			// The protocol's only list: some of the given values.
			choices = items
			for _, limit := range []string{"minItems", "maxItems"} {
				if n, ok := prop[limit].(float64); ok {
					field[limit] = n
				}
			}
			field["type"] = "multiselect"
		}
		if options := acpFormOptions(choices); len(options) > 0 {
			field["options"] = options
		}
		fields = append(fields, field)
	}
	if len(fields) == 0 {
		fields = []obj{{"key": "value", "type": "string", "title": payload["title"], "description": "", "required": false}}
		propTypes["value"] = "string"
	}
	payload["fields"] = fields

	sid, dir := a.publicSession(p.SessionID)
	answer := a.ask(ctx, "form", sid, dir, payload)
	switch {
	case answer.Cancelled:
		return acp.ElicitationResult{Action: "cancel"}
	case answer.Action == "reject":
		return acp.ElicitationResult{Action: "decline"}
	}
	content := obj{}
	for k, v := range answer.Answers {
		switch propTypes[k] {
		case "boolean":
			switch bv := v.(type) {
			case bool:
				content[k] = bv
			case string:
				content[k] = strings.EqualFold(strings.TrimSpace(bv), "true") || bv == "1" || strings.EqualFold(strings.TrimSpace(bv), "yes")
			default:
				content[k] = false
			}
		case "number", "integer":
			switch nv := v.(type) {
			case float64:
				content[k] = nv
			case string:
				if parsed, err := strconv.ParseFloat(strings.TrimSpace(nv), 64); err == nil {
					content[k] = parsed
				} else {
					content[k] = nv
				}
			default:
				content[k] = v
			}
		default:
			content[k] = v
		}
	}
	return acp.ElicitationResult{Action: "accept", Content: content}
}

// acpFormText is the longest text of a field; the Daemon takes 16 KiB.
const acpFormText = 12 << 10

// acpQuestion is the title of a form and, where that cannot hold all of the
// question, the whole of it.
func acpQuestion(text string) obj {
	text = visibleText(text)
	first, more, _ := strings.Cut(text, "\n")
	if more != "" {
		first += " …"
	}
	title := cmp.Or(clippedText(first, 240), "입력 요청")
	if title == text || text == "" {
		return obj{"title": title}
	}
	if len(text) > acpCardSize {
		text = fmt.Sprintf("질문이 길어 일부만 표시했습니다(전체 %d바이트).\n", len(text)) + clippedText(text, acpCardSize)
	}
	return obj{"title": title, "metadata": obj{"kind": attentionDetails, "lines": attentionLines(text)}}
}

// acpFormOptions are the values a field lets choose from: a plain list, or one
// that names each.
func acpFormOptions(schema obj) (options []obj) {
	for _, value := range rows(schema["enum"]) {
		if s := str(value); s != "" {
			options = append(options, obj{"value": s, "label": visibleText(s)})
		}
	}
	for _, list := range []string{"oneOf", "anyOf"} {
		if len(options) > 0 {
			break
		}
		for _, item := range rows(schema[list]) {
			if value := str(object(item)["const"]); value != "" {
				options = append(options, obj{"value": value, "label": visibleText(cmp.Or(str(object(item)["title"]), value))})
			}
		}
	}
	return options
}

// publicSession is the ID the Daemon knows the agent's session by, and its folder.
func (a *acpAdapter) publicSession(id string) (public, dir string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if session := a.sessions[id]; session != nil {
		return session.ID, session.Directory
	}
	return id, ""
}
