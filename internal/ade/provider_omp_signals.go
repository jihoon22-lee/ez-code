package ade

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
)

// ompCall is a tool call of the running turn: ACP names the message and the
// tool at most when the call starts, and only the call in later updates.
type ompCall struct{ message, name string }

// storedMessage is the session file's entry for a message.
type storedMessage struct {
	id string
	// spoken: it holds text or reasoning, which the stream sent before the
	// message's tool calls.
	spoken bool
}

func (s *ompSessionState) beginMessage(id string) {
	s.ActiveMsgID, s.activeEntry, s.ActiveStepSet = id, "", false
}

// callMessage is the message a starting tool call belongs to. OMP announces a
// message with its first text or reasoning. One that only calls tools is not
// announced, so its first call begins it here under an ID of our own.
// learned: the call is the first to tell the message's stored ID.
func (s *ompSessionState) callMessage(entry storedMessage) (id string, learned bool) {
	same := entry.id == "" || entry.id == s.activeEntry || s.activeEntry == "" && entry.spoken
	if s.ActiveMsgID == "" || !same {
		s.beginMessage("omp-msg-" + token()[:12])
	}
	learned = entry.id != "" && s.activeEntry == ""
	if learned {
		s.activeEntry = entry.id
	}
	return s.ActiveMsgID, learned
}

// storedCall finds the message a call of the running turn is part of. OMP
// writes the message to the session file before it starts the message's tools.
func (a *ompACPAdapter) storedCall(sid, callID string) storedMessage {
	a.mu.Lock()
	sess := a.sessions[sid]
	if sess == nil || !sess.Active {
		a.mu.Unlock()
		return storedMessage{}
	}
	file, native, search := sess.FilePath, sess.acpSessionID(), !sess.fileSought
	sess.fileSought = true
	a.mu.Unlock()
	if file == "" && search {
		if file = findAgentSessionFile(sessionStorage(a.cfg), native); file != "" {
			a.mu.Lock()
			sess.FilePath = file
			a.mu.Unlock()
		}
	}
	return findStoredCall(file, callID)
}

// findStoredCall looks for the latest message with this call. It reads the end
// of the file first: a call that is only now starting is among the last lines.
func findStoredCall(file, callID string) storedMessage {
	if file == "" || callID == "" {
		return storedMessage{}
	}
	if info, err := os.Lstat(file); err != nil || !info.Mode().IsRegular() {
		return storedMessage{}
	}
	f, err := os.Open(file)
	if err != nil {
		return storedMessage{}
	}
	defer f.Close()
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return storedMessage{}
	}
	mark, _ := json.Marshal(callID)
	for _, window := range []int64{64 << 10, 1 << 20, 16 << 20} {
		from := max(0, size-window)
		tail := make([]byte, size-from)
		if n, err := f.ReadAt(tail, from); err != nil && !errors.Is(err, io.EOF) {
			return storedMessage{}
		} else {
			tail = tail[:n]
		}
		for tail = bytes.TrimRight(tail, "\n"); len(tail) > 0; {
			start := bytes.LastIndexByte(tail, '\n') + 1
			if line := tail[start:]; bytes.Contains(line, mark) {
				if found := storedCallMessage(line, callID); found.id != "" {
					return found
				}
			}
			tail = tail[:max(0, start-1)]
		}
		if from == 0 {
			break
		}
	}
	return storedMessage{}
}

func storedCallMessage(line []byte, callID string) storedMessage {
	var entry struct {
		Type    string `json:"type"`
		ID      string `json:"id"`
		Message struct {
			Role    string `json:"role"`
			Content []struct {
				Type     string `json:"type"`
				ID       string `json:"id"`
				Text     string `json:"text"`
				Thinking string `json:"thinking"`
			} `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &entry) != nil || entry.Type != "message" || entry.Message.Role != "assistant" {
		return storedMessage{}
	}
	found := storedMessage{}
	for _, block := range entry.Message.Content {
		if block.Type == "toolCall" && block.ID == callID {
			found.id = entry.ID
		}
		if strings.TrimSpace(block.Text+block.Thinking) != "" {
			found.spoken = true
		}
	}
	return found
}

// ompSubagents is what a task call reports about the agents it runs.
func ompSubagents(update obj) []obj {
	var out []obj
	for _, raw := range rows(object(object(update["rawOutput"])["details"])["progress"]) {
		p := object(raw)
		id := str(p["id"])
		if id == "" {
			continue
		}
		task := str(p["assignment"])
		if task == "" {
			task = str(p["task"])
		}
		note := str(p["stage"])
		if note == "" {
			note = str(p["lastIntent"])
		}
		status := map[string]string{"pending": "queued", "completed": "succeeded", "failed": "failed", "aborted": "interrupted"}[str(p["status"])]
		if status == "" {
			status = "running"
			if object(p["retryState"]) != nil {
				status = "retry"
			}
		}
		agent := obj{"id": id, "name": id, "agent": str(p["agent"]), "task": task, "status": status, "note": note, "model": str(p["resolvedModelIdentity"])}
		if status == "running" {
			agent["tool"], agent["target"] = str(p["currentTool"]), str(p["currentToolArgs"])
			agent["toolStarted"] = p["currentToolStartMs"]
		}
		for _, key := range []string{"toolCount", "tokens", "cost", "durationMs"} {
			agent[key] = p[key]
		}
		out = append(out, agent)
	}
	return out
}

// ompReminder reports whether a plan only repeats what is left of the one
// before it. OMP sends that when a run ends with open items; taken as the
// whole plan, it would drop the finished ones.
func ompReminder(plan, next []any) bool {
	if len(next) == 0 || len(next) >= len(plan) {
		return false
	}
	left := make(map[any]any, len(plan))
	for _, raw := range plan {
		if entry := object(raw); entry["status"] != "completed" {
			left[entry["content"]] = entry["status"]
		}
	}
	for _, raw := range next {
		entry := object(raw)
		if status, ok := left[entry["content"]]; !ok || status != entry["status"] {
			return false
		}
		delete(left, entry["content"])
	}
	return len(left) == 0
}
