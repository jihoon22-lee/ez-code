package ade

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxPreviewBytes = 512 << 10
	maxReplayBytes  = 16 << 20
	maxReplayEvents = 2048
)

// The Builder is append-only and lives behind a pointer. Its immutable
// String views can be sent after releasing State.mu without copying a prefix
// on every Native event. Only legacy clients request cumulative text.
type textPreview struct {
	id         string
	body       strings.Builder
	truncated  bool
	unverified bool
	references int // replay entries retaining this backing buffer
}

func (p *textPreview) message() Message {
	return Message{ID: p.id, Role: "assistant", Text: p.body.String(), Truncated: p.truncated, Unverified: p.unverified}
}

type textDelta struct {
	Key           string `json:"key"`
	ProviderEpoch string `json:"providerEpoch"`
	ID            string `json:"id"`
	Offset        int    `json:"offset"` // UTF-8 bytes before this delta
	Delta         string `json:"delta"`
	Truncated     bool   `json:"truncated,omitempty"`
	Unverified    bool   `json:"unverified,omitempty"`
	StartedAt     int64  `json:"startedAt,omitempty"`
	FirstTokenAt  int64  `json:"firstTokenAt,omitempty"`
	FirstTextAt   int64  `json:"firstTextAt,omitempty"`
}

func (s *State) appendLiveText(key, id, chunk string) {
	s.appendLiveTextAt(key, id, chunk, time.Now().UnixMilli())
}

func (s *State) appendLiveTextAt(key, id, chunk string, at int64) {
	if chunk == "" {
		return
	}
	startedAt, firstTokenAt, firstTextAt := s.timings.noteDelta(storedKey(s.sessions[key].StorageScope, key), id, at, true, s.liveGap[key])
	p := s.live[key]
	if p == nil || p.id != id {
		p = &textPreview{id: id, unverified: s.liveGap[key]}
		s.live[key] = p
	}
	if p.truncated {
		return
	}
	offset := p.body.Len()
	if remaining := maxPreviewBytes - offset; len(chunk) > remaining {
		end := remaining
		for end > 0 && !utf8.RuneStart(chunk[end]) {
			end--
		}
		chunk = chunk[:end]
		p.truncated = true
	}
	oldCap := p.body.Cap()
	p.body.WriteString(chunk)
	if p.references > 0 {
		s.replayBytes += p.body.Cap() - oldCap
	}
	s.emit(key, "text-delta", textDelta{
		ID: id, Offset: offset, Delta: chunk, Truncated: p.truncated, Unverified: p.unverified,
		StartedAt: startedAt, FirstTokenAt: firstTokenAt, FirstTextAt: firstTextAt,
	})
}

func (s *State) appendLiveReasoning(key, id, chunk string) {
	s.appendLiveReasoningAt(key, id, chunk, time.Now().UnixMilli())
}

func (s *State) appendLiveReasoningAt(key, id, chunk string, at int64) {
	if chunk == "" {
		return
	}
	startedAt, firstTokenAt, firstTextAt := s.timings.noteDelta(storedKey(s.sessions[key].StorageScope, key), id, at, false, s.liveGap[key])
	p := s.liveReasoning[key]
	if p == nil || p.id != id {
		p = &textPreview{id: id}
		s.liveReasoning[key] = p
	}
	if p.truncated {
		return
	}
	offset := p.body.Len()
	if remaining := maxPreviewBytes - offset; len(chunk) > remaining {
		end := remaining
		for end > 0 && !utf8.RuneStart(chunk[end]) {
			end--
		}
		chunk = chunk[:end]
		p.truncated = true
	}
	p.body.WriteString(chunk)
	s.emit(key, "reasoning-delta", textDelta{
		ID: id, Offset: offset, Delta: chunk, Truncated: p.truncated,
		StartedAt: startedAt, FirstTokenAt: firstTokenAt, FirstTextAt: firstTextAt,
	})
}

// emitToolUpdate shows a failed tool call (session.tool.failed) at once; the
// other tool events reach the screen through the message history. started is
// the name the call began with (session.tool.input.started): the result of a
// pinned V2 version names neither the tool nor its input.
func (s *State) emitToolUpdate(key string, data obj, started string) {
	state := object(data["state"])
	args := object(state["input"])
	if args == nil {
		args = object(data["input"])
	}
	name := str(data["name"])
	if name == "" {
		name = str(data["tool"])
	}
	if name == "" {
		name = started
	}
	callID := str(data["callID"])
	if callID == "" {
		callID = str(data["toolCallID"])
	}
	if callID == "" {
		callID = str(data["id"])
	}
	status := str(state["status"])
	if status == "" {
		status = "error"
	}
	summary := ""
	for _, k := range []string{"command", "filePath", "path", "pattern", "query", "url"} {
		if v := str(args[k]); v != "" {
			summary = clippedText(v, 240)
			break
		}
	}
	payload := obj{
		"key":       key,
		"messageID": eventMessageID(data),
		"call":      callID,
		"name":      clippedText(name, 120),
		"status":    status,
		"summary":   summary,
	}
	if out := str(state["output"]); out != "" {
		payload["output"] = clippedText(out, 2048)
	}
	errText := str(state["error"])
	if errText == "" {
		// V2: {"error": {"type": "tool.execution", "message": …}}
		errText = str(object(data["error"])["message"])
	}
	if errText == "" {
		// OMP ACP / Pi RPC: {"error": "message"}
		errText = str(data["error"])
	}
	if errText != "" {
		payload["error"] = clippedText(errText, 1024)
	}
	s.emit(key, "tool-update", payload)
}

func (s *State) retainEvent(e Event) {
	if p := e.preview; p != nil {
		if p.references == 0 {
			s.replayBytes += p.body.Cap()
		}
		p.references++
	}
	s.replayBytes += len(e.Data)
	s.history = append(s.history, e)
	for len(s.history) > maxReplayEvents || s.replayBytes > maxReplayBytes {
		old := s.history[0]
		s.replayBytes -= len(old.Data)
		if p := old.preview; p != nil {
			p.references--
			if p.references == 0 {
				s.replayBytes -= p.body.Cap()
			}
		}
		s.replayFloor = old.Seq
		s.history[0] = Event{}
		s.history = s.history[1:]
	}
}

type wireEvent struct {
	seq    uint64
	kind   string
	data   json.RawMessage
	legacy scopedText
}

// Capture the immutable prefix under the state lock. A slow legacy subscriber
// serializes its own full views outside the broker's critical section.
func (e Event) forClient(delta bool) wireEvent {
	if delta || e.preview == nil {
		return wireEvent{seq: e.Seq, kind: e.Kind, data: e.Data}
	}
	msg := e.preview.message()
	msg.Text = msg.Text[:e.end]
	msg.Truncated, msg.Unverified = e.truncated, e.unverified
	return wireEvent{seq: e.Seq, kind: "text", legacy: scopedText{msg, e.Key, e.ProviderEpoch}}
}

func (e wireEvent) payload() []byte {
	if e.data != nil {
		return e.data
	}
	b, _ := json.Marshal(e.legacy)
	return b
}
