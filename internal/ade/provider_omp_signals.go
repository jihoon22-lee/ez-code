package ade

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"ez-code/internal/acp"
)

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
func ompSubagents(rawOutput any) []obj {
	var out []obj
	for _, raw := range rows(object(object(rawOutput)["details"])["progress"]) {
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
func ompReminder(plan, next []acp.PlanEntry) bool {
	if len(next) == 0 || len(next) >= len(plan) {
		return false
	}
	left := make(map[string]string, len(plan))
	for _, entry := range plan {
		if entry.Status != "completed" {
			left[entry.Content] = entry.Status
		}
	}
	for _, entry := range next {
		if status, ok := left[entry.Content]; !ok || status != entry.Status {
			return false
		}
		delete(left, entry.Content)
	}
	return len(left) == 0
}
