package ade

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"ez-code/internal/acp"
)

// Notified reads what the agent reports.
func (a *acpAdapter) Notified(method string, params json.RawMessage) {
	if method == "session/update" {
		var p acp.UpdateParams
		_ = acp.Decode(params, &p)
		a.sessionUpdated(p.SessionID, &p.Update)
	} else if a.cli.notified != nil {
		a.cli.notified(a, method, params)
	}
}

func (a *acpAdapter) sessionUpdated(sid string, u *acp.Update) {
	a.mu.Lock()
	sess := a.sessions[sid]
	a.mu.Unlock()
	if u.Kind == acp.CommandUpdate {
		a.keepCommands(sess, u.Commands)
	}
	if sess == nil || a.cli.update != nil && !a.cli.update(a, sess, u) {
		return
	}
	entry := a.history.entry(sess, u)

	a.followChoices(sess, u)

	a.mu.Lock()
	sid = sess.ID
	// session/load replays old chunks and tools before the first prompt.
	// Preserve tool locations for history, but never stream them as a new turn.
	if !sess.Active {
		switch u.Kind {
		case acp.UserChunk, acp.ThoughtChunk, acp.MessageChunk, acp.ToolStart, acp.ToolUpdate:
			if sess.Loaded { // an agent may go on working by itself, and ask
				sess.report(u, acpCall{})
			}
			a.mu.Unlock()
			if u.Kind == acp.ToolStart || u.Kind == acp.ToolUpdate {
				a.recordToolMeta(sid, u)
			}
			return
		case acp.PlanUpdate:
			if a.plain() { // one of an earlier turn
				a.mu.Unlock()
				return
			}
		}
	}
	var msgID, tool string
	emitStep, learned := false, false
	turn := sess.TurnID
	if sess.Active {
		sess.UpdatedMs = time.Now().UnixMilli()
		switch u.Kind {
		case acp.ThoughtChunk, acp.MessageChunk, acp.ToolStart:
			sess.findMessage(u, a.cli.name)
			msgID = sess.ActiveMsgID
			if u.Kind != acp.ToolStart {
				break
			}
			tool = acpToolName(u)
			if u.MessageID == "" {
				msgID, learned = sess.callMessage(entry, a.cli.name)
			}
			sess.report(u, acpCall{message: msgID, name: tool})
		case acp.ToolUpdate:
			call := sess.call(u.ID)
			msgID, tool = call.message, call.name
			sess.report(u, call)
		}
		if u.Kind != acp.ToolUpdate && msgID != "" && !sess.ActiveStepSet {
			sess.ActiveStepSet, emitStep = true, true
		}
	}
	a.mu.Unlock()

	if emitStep || learned {
		a.store.step(sid, turn, msgID, entry.id)
	}
	if emitStep {
		a.hub.emit("session.step.started", sid, obj{"assistantMessageID": msgID})
	}

	switch u.Kind {
	case acp.ThoughtChunk, acp.MessageChunk:
		event := "session.text.delta"
		if u.Kind == acp.ThoughtChunk {
			event = "session.reasoning.delta"
		}
		if text := u.Content.Text(); text != "" && msgID != "" {
			a.hub.emit(event, sid, obj{"assistantMessageID": msgID, "delta": text})
		}
	case acp.PlanUpdate:
		a.hub.emit("session.plan.updated", sid, obj{"entries": nonNilSlice(u.Entries)})
	case acp.ToolStart, acp.ToolUpdate:
		event, payload := "session.tool.called", obj{"assistantMessageID": msgID, "id": u.ID, "name": tool}
		meta := a.recordToolMeta(sid, u)
		if entry.diff != "" {
			meta["diff"] = entry.diff
		}
		if len(meta) > 0 {
			payload["metadata"] = meta
		}
		if u.Kind == acp.ToolStart {
			payload["input"] = u.RawInput
			if title := strings.TrimSpace(u.Title); title != "" {
				payload["title"] = title
			}
			a.hub.emit(event, sid, payload)
			if u.Status != "completed" && u.Status != "failed" {
				break
			}
			// It is over already, and nothing more need come of it.
			payload = maps.Clone(payload)
			delete(payload, "input")
			delete(payload, "title")
		}
		text := acpToolText(u)
		switch u.Status {
		case "completed":
			event, payload["output"] = "session.tool.success", text
		case "failed":
			event, payload["error"] = "session.tool.failed", text
		default:
			event, payload["output"] = "session.tool.progress", text
		}
		a.hub.emit(event, sid, payload)
	case acp.UsageUpdate:
		a.mu.Lock()
		sess.ContextUsed, sess.ContextSize = int64(u.Used), int64(u.Size)
		a.mu.Unlock()
	case acp.InfoUpdate:
		title := strings.TrimSpace(u.Title)
		a.mu.Lock()
		if title != "" {
			sess.Title = title
		}
		if ts := parseISOOrMs(u.UpdatedAt); ts > 0 {
			sess.UpdatedMs = ts
		}
		a.mu.Unlock()
		a.remember(sess)
		if title != "" {
			a.hub.emit("session.updated", sid, obj{"title": title})
		}
	}
}

// followChoices takes over what the agent has chosen itself. It leaves the plan
// mode when the plan is done, for example, and the next prompt must not send it
// back. Only a read-only review stays in the mode it was made in.
func (a *acpAdapter) followChoices(s *acpSession, u *acp.Update) {
	if u.Kind != acp.OptionsUpdate && u.Kind != acp.ModeUpdate {
		return
	}
	a.mu.Lock()
	if s.options == nil { // ez-code is choosing
		a.mu.Unlock()
		return
	}
	if u.Kind == acp.OptionsUpdate {
		s.options = s.options.with(a.choices(acp.Session{ConfigOptions: u.ConfigOptions}))
	} else {
		s.options = s.options.chosen("mode", u.ModeID)
	}
	mode := s.options["mode"]
	if s.ReadOnly && mode.offered() && mode.current != "plan" {
		// It may only read. The next prompt goes back to that mode first.
		s.options = nil
		a.mu.Unlock()
		a.log("a read-only review left its mode and was stopped")
		a.hub.emit("session.notice", s.ID, obj{"level": "warning", "message": "읽기 전용 리뷰가 다른 모드로 넘어가 중단했습니다.", "source": a.cli.name})
		go a.stop(s) // the reader of the agent's output must not wait for the agent
		return
	}
	if !mode.offered() || mode.current == s.Agent || !s.options.allows("mode", mode.current) {
		a.mu.Unlock()
		return
	}
	s.Agent = mode.current
	settings := s.settings()
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := a.store.saveSettings(ctx, settings); err != nil {
		a.log("could not save the mode the agent has chosen: " + err.Error())
	}
	a.hub.emit("session.agent.selected", settings.id, obj{"sessionID": settings.id, "agent": settings.mode})
}

// acpCall is a tool call of the running turn: ACP names the message and the
// tool at most when the call starts, and only the call in later updates.
type acpCall struct {
	message, name string
	// said is what the agent has told about the call. A request for permission
	// may name only the call as well.
	said acp.Update
}

func (s *acpSession) call(id string) acpCall {
	if call, ok := s.calls[id]; ok {
		return call
	}
	return acpCall{message: s.ActiveMsgID}
}

// report keeps what an update says of a call until the call has ended.
func (s *acpSession) report(u *acp.Update, call acpCall) {
	if u.ID == "" || u.Kind != acp.ToolStart && u.Kind != acp.ToolUpdate {
		return
	}
	if u.Status == "completed" || u.Status == "failed" {
		call.said = acp.Update{}
	} else {
		call.said = withUpdate(s.calls[u.ID].said, u)
	}
	if s.calls == nil {
		s.calls = map[string]acpCall{}
	}
	s.calls[u.ID] = call
}

// withUpdate is what is known of a call after an update, which leaves out what
// has not changed.
func withUpdate(call acp.Update, u *acp.Update) acp.Update {
	call.Title, call.Name, call.ToolKind = cmp.Or(u.Title, call.Title), cmp.Or(u.Name, call.Name), cmp.Or(u.ToolKind, call.ToolKind)
	if input, isObject := u.RawInput.(map[string]any); u.RawInput != nil && (!isObject || len(input) > 0) {
		call.RawInput = u.RawInput
	}
	if len(u.Content) > 0 {
		call.Content = u.Content
	}
	if len(u.Locations) > 0 {
		call.Locations = u.Locations
	}
	return call
}

// storedMessage is what the history says about a message.
type storedMessage struct {
	id string
	// spoken: it holds text or reasoning, which the stream sent before the
	// message's tool calls.
	spoken bool
	diff   string // what the call changed in files
}

func (s *acpSession) beginMessage(id string) {
	s.ActiveMsgID, s.activeEntry, s.ActiveStepSet = id, "", false
	s.activeName, s.nameless = "", false
}

// findMessage begins the message an update is part of, unless it is the one
// that runs. The agent need not name it. Text without a name goes on with the
// running message, or begins the next one after its tool calls. A name that
// comes only with later text is that of the message begun without one.
func (s *acpSession) findMessage(u *acp.Update, prefix string) {
	switch {
	case u.MessageID == "":
		if u.Kind != acp.ToolStart && (s.ActiveMsgID == "" || s.activeEntry != "") {
			s.beginMessage(prefix + "-msg-" + token()[:12])
			s.nameless = true
		}
	case s.nameless:
		s.activeName, s.nameless = u.MessageID, false
	case u.MessageID != s.ActiveMsgID && u.MessageID != s.activeName:
		s.beginMessage(u.MessageID)
	}
	if u.Kind == acp.ToolStart {
		s.nameless = false
	}
}

// callMessage is the message a starting tool call belongs to. An agent
// announces a message with its first text or reasoning. One that only calls
// tools is not announced, so its first call begins it here under an ID of our own.
// learned: the call is the first to tell the message's stored ID.
func (s *acpSession) callMessage(entry storedMessage, prefix string) (id string, learned bool) {
	same := entry.id == "" || entry.id == s.activeEntry || s.activeEntry == "" && entry.spoken
	if s.ActiveMsgID == "" || !same {
		s.beginMessage(prefix + "-msg-" + token()[:12])
	}
	learned = entry.id != "" && s.activeEntry == ""
	if learned {
		s.activeEntry = entry.id
	}
	return s.ActiveMsgID, learned
}

// acpToolName is the tool's own name, which the stored message uses as well.
// The protocol asks only for a kind and a title.
func acpToolName(u *acp.Update) string {
	for _, name := range []string{u.Name, u.ToolKind} {
		if name = strings.TrimSpace(name); name != "" {
			return name
		}
	}
	if title := strings.TrimSpace(u.Title); telemetryToolName.MatchString(title) {
		return title
	}
	return "tool"
}

// acpToolText is the output of a call, which an agent may give only as its own.
func acpToolText(u *acp.Update) string {
	if text := u.Content.Text(); text != "" {
		return text
	}
	text, _ := u.RawOutput.(string)
	return text
}

const acpIntentSize = 240 // bytes

// acpToolMeta is what a call says beside its input and output.
type acpToolMeta struct {
	Intent    string
	Locations []obj
}

func (a *acpAdapter) recordToolMeta(sid string, u *acp.Update) obj {
	if u.ID == "" {
		return obj{}
	}
	intent := strings.TrimSpace(str(u.Meta["intent"]))
	var locs []obj
	for _, loc := range u.Locations {
		path := strings.TrimSpace(loc.Path)
		if path == "" {
			continue
		}
		entry := obj{"path": path}
		if loc.Line > 0 {
			entry["line"] = loc.Line
		}
		locs = append(locs, entry)
		if len(locs) >= 16 {
			break
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	sess := a.sessions[sid]
	var merged acpToolMeta
	if sess != nil {
		if sess.ToolMeta == nil {
			sess.ToolMeta = map[string]acpToolMeta{}
		}
		merged = sess.ToolMeta[u.ID]
		if intent != "" {
			merged.Intent = clippedText(intent, acpIntentSize)
		}
		if len(locs) > 0 {
			merged.Locations = locs
		}
		if (merged.Intent != "" || len(merged.Locations) > 0) && len(sess.ToolMeta) < 256 {
			sess.ToolMeta[u.ID] = merged
		}
	} else {
		merged = acpToolMeta{Intent: clippedText(intent, acpIntentSize), Locations: locs}
	}
	out := obj{}
	if merged.Intent != "" {
		out["intent"] = merged.Intent
	}
	if len(merged.Locations) > 0 {
		out["locations"] = merged.Locations
	}
	return out
}

func (a *acpAdapter) enrichMessagesWithToolMeta(sid string, msgs []obj) {
	a.mu.Lock()
	sess := a.sessions[sid]
	if sess == nil || len(sess.ToolMeta) == 0 {
		a.mu.Unlock()
		return
	}
	snapshot := make(map[string]acpToolMeta, len(sess.ToolMeta))
	for k, v := range sess.ToolMeta {
		snapshot[k] = v
	}
	a.mu.Unlock()
	for i, m := range msgs {
		var content []any
		for j, rawPart := range rows(m["content"]) {
			part := object(rawPart)
			if str(part["type"]) != "tool" {
				continue
			}
			tm, ok := snapshot[str(part["id"])]
			if !ok {
				continue
			}
			state := object(part["state"])
			if state == nil {
				continue
			}
			// History may be shared with a concurrent page, search or export.
			if content == nil {
				msgs[i] = maps.Clone(m)
				content = slices.Clone(rows(m["content"]))
				msgs[i]["content"] = content
			}
			part = maps.Clone(part)
			content[j] = part
			state = maps.Clone(state)
			part["state"] = state
			meta := maps.Clone(object(state["metadata"]))
			if meta == nil {
				meta = obj{}
			}
			state["metadata"] = meta
			if tm.Intent != "" && str(meta["intent"]) == "" {
				meta["intent"] = tm.Intent
			}
			if len(tm.Locations) > 0 && len(rows(meta["locations"])) == 0 {
				meta["locations"] = tm.Locations
			}
		}
	}
}
