package ade

import (
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// end is an offset in the browser's UTF-16 string. The existing Text field stays
// canonical for receipts and old clients, including messages with mixed parts.
type conversationPart struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Call   string `json:"call,omitempty"`
	Name   string `json:"name,omitempty"`
	Status string `json:"status,omitempty"`
	Detail string `json:"detail,omitempty"`
	Path   string `json:"path,omitempty"`
	End    int    `json:"end,omitempty"`
}

func clippedText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit] + "…"
}

type historyMessage struct {
	Created int64 `json:"created,omitempty"`
	Message
	Parts []conversationPart `json:"parts,omitempty"`
}

func (p *Provider) conversationMessage(item obj, timeline bool) (historyMessage, bool) {
	base, ok := p.messageProjection(item)
	message := historyMessage{Message: base}
	if !timeline {
		return message, ok
	}
	info, parts := object(item["info"]), rows(item["parts"])
	if p.v2() {
		info, parts = item, rows(item["content"])
	}
	if n, ok := object(info["time"])["created"].(float64); ok {
		message.Created = int64(n)
	}
	if !ok {
		if !p.v2() {
			return historyMessage{}, false
		}
		kind := str(item["type"])
		switch kind {
		case "idle", "shell", "compaction":
		default:
			return historyMessage{}, false
		}
		message.Message = Message{ID: str(item["id"]), Role: "event"}
		part := conversationPart{ID: message.ID, Kind: kind, Status: str(item["status"])}
		switch kind {
		case "idle":
			part.Status = str(item["outcome"])
		case "shell":
			part.Name = clippedText(str(item["command"]), 1024)
			part.Detail = clippedText(str(item["output"]), 8192)
		case "compaction":
			part.Detail = clippedText(str(item["summary"]), 8192)
		}
		message.Parts = []conversationPart{part}
		return message, true
	}
	if message.Role != "assistant" {
		return message, true
	}
	end, budget := 0, 32768
	if p.v2() {
		for _, r := range str(item["text"]) {
			end += utf16.RuneLen(r)
		}
	}
	if end > 0 {
		message.Parts = append(message.Parts, conversationPart{ID: "body", Kind: "text", End: end})
	}
	for i, raw := range parts {
		part := object(raw)
		id := str(part["id"])
		if id == "" {
			id = "slot-" + strconv.Itoa(i)
		}
		next := conversationPart{ID: id, Kind: str(part["type"])}
		switch next.Kind {
		case "text":
			for _, r := range str(part["text"]) {
				end += utf16.RuneLen(r)
			}
			next.End = end
		case "reasoning":
			next.Detail = str(part["text"])
		case "tool":
			next.Call = str(part[p.path("callID", "id")])
			next.Name = clippedText(str(part[p.path("tool", "name")]), 240)
			state := object(part["state"])
			next.Status = str(state["status"])
			args := object(state["input"])
			for _, key := range []string{"filePath", "path"} {
				if value := str(args[key]); value != "" {
					next.Path = clippedText(value, 2048)
					break
				}
			}
			var detail []string
			for _, key := range []string{"command", "pattern", "query"} {
				if v := str(args[key]); v != "" {
					detail = append(detail, clippedText(v, 1024))
				}
			}
			for _, key := range []string{"title", "output", "error"} {
				if v := str(state[key]); v != "" {
					detail = append(detail, clippedText(v, 8192))
				}
			}
			for _, v := range rows(state["content"]) {
				if c := object(v); c["type"] == "text" {
					detail = append(detail, clippedText(str(c["text"]), 4096))
					if len(detail) >= 4 {
						break
					}
				}
			}
			next.Detail = strings.Join(detail, "\n")
		case "retry", "compaction", "subtask", "patch", "file":
			next.Name = clippedText(str(part["filename"]), 240)
			next.Detail = str(part["description"])
		default:
			continue
		}
		if len(message.Parts) >= 256 {
			break
		}
		next.Detail = clippedText(next.Detail, min(8192, budget))
		budget = max(0, budget-len(next.Detail))
		message.Parts = append(message.Parts, next)
	}
	if retry := object(info["retry"]); retry != nil {
		message.Parts = append(message.Parts, conversationPart{ID: "retry", Kind: "retry", Detail: clippedText(str(object(retry["error"])["message"]), 1024)})
	}
	if e := object(info["error"]); e != nil {
		message.Parts = append(message.Parts, conversationPart{ID: "error", Kind: "error", Name: clippedText(str(e["name"]), 240), Detail: clippedText(str(object(e["data"])["message"]), 2048)})
	}
	return message, true
}
