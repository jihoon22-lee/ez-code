package ade

import (
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

type toolLocation struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
}

// conversationPart is one stretch of a message: text, a tool call, a file. The
// message's Text stays canonical for receipts and old clients, including
// messages with mixed parts.
type conversationPart struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"`
	Call       string         `json:"call,omitempty"`
	Name       string         `json:"name,omitempty"`
	Title      string         `json:"title,omitempty"`
	Intent     string         `json:"intent,omitempty"`
	Status     string         `json:"status,omitempty"`
	Detail     string         `json:"detail,omitempty"`
	Path       string         `json:"path,omitempty"`
	Locations  []toolLocation `json:"locations,omitempty"`
	Input      map[string]any `json:"input,omitempty"`
	Output     string         `json:"output,omitempty"`
	Error      string         `json:"error,omitempty"`
	Diff       string         `json:"diff,omitempty"`
	DurationMs int64          `json:"durationMs,omitempty"`
	// Files are the ones a finished call changed, when its Provider says which.
	Files []changedFile `json:"files,omitempty"`
	// Exit is the code a command ended with, when its Provider says so.
	Exit *int `json:"exit,omitempty"`
	// Auto is why the user was not asked about it (attention_auto.go).
	Auto autoReason `json:"auto,omitempty" ts:"'access' | 'auto' | 'turn'"`
	// Where a text part ends in the message's text, as an offset in the
	// browser's UTF-16 string.
	End int `json:"end,omitempty"`
}

type messageUsage struct {
	Input      int64   `json:"input,omitempty"`
	Output     int64   `json:"output,omitempty"`
	Reasoning  int64   `json:"reasoning,omitempty"`
	CacheRead  int64   `json:"cacheRead,omitempty"`
	CacheWrite int64   `json:"cacheWrite,omitempty"`
	Total      int64   `json:"total,omitempty"`
	Cost       float64 `json:"cost,omitempty"`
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
	Created   int64 `json:"created,omitempty"`
	Completed int64 `json:"completed,omitempty"`
	Message
	Model  string             `json:"model,omitempty"`
	Finish string             `json:"finish,omitempty"`
	Usage  *messageUsage      `json:"usage,omitempty"`
	Timing *messageTiming     `json:"timing,omitempty"`
	Parts  []conversationPart `json:"parts,omitempty"`
}

func boundedToolInput(args obj) map[string]any {
	if len(args) == 0 {
		return nil
	}
	out := make(map[string]any, min(len(args), 16))
	count := 0
	for k, v := range args {
		if count >= 16 {
			break
		}
		count++
		switch val := v.(type) {
		case string:
			out[k] = clippedText(val, 8192)
		case float64, bool:
			out[k] = val
		case []any:
			out[k] = "[" + strconv.Itoa(len(val)) + " items]"
		case map[string]any:
			out[k] = "{...}"
		}
	}
	return out
}

func extractMessageUsage(info obj) *messageUsage {
	u, ok := readMessageUsage(info)
	if !ok || u.Total == 0 && u.Cost == 0 {
		return nil
	}
	return &u
}

// readMessageUsage maps Native token usage, keeping zero values. Native has
// no total, so it is computed from the parts when absent.
func readMessageUsage(info obj) (messageUsage, bool) {
	tokens := object(info["tokens"])
	cost, hasCost := info["cost"].(float64)
	if len(tokens) == 0 && !hasCost {
		return messageUsage{}, false
	}
	u := messageUsage{Cost: cost}
	intField := func(m obj, k string) int64 {
		if v, ok := m[k].(float64); ok {
			return int64(v)
		}
		return 0
	}
	u.Input = intField(tokens, "input")
	u.Output = intField(tokens, "output")
	u.Reasoning = intField(tokens, "reasoning")
	u.Total = intField(tokens, "total")
	if cache := object(tokens["cache"]); cache != nil {
		u.CacheRead = intField(cache, "read")
		u.CacheWrite = intField(cache, "write")
	} else {
		u.CacheRead = intField(tokens, "cacheRead")
		u.CacheWrite = intField(tokens, "cacheWrite")
	}
	if u.Total == 0 {
		u.Total = u.Input + u.Output + u.Reasoning + u.CacheRead + u.CacheWrite
	}
	return u, true
}

func (p *Provider) conversationMessage(item obj, timeline bool) (historyMessage, bool) {
	base, ok := p.messageProjection(item)
	message := historyMessage{Message: base}
	if !timeline {
		return message, ok
	}
	info, parts := item, rows(item["content"])
	if times := object(info["time"]); times != nil {
		if n, ok := times["created"].(float64); ok {
			message.Created = int64(n)
		}
		if n, ok := times["completed"].(float64); ok {
			message.Completed = int64(n)
		}
	}
	if !ok {
		kind := str(item["type"])
		switch kind {
		// Suppress internal idle outcome rows from rendering as phantom chat bubbles;
		// session status already displays completion/failure cleanly.
		case "shell", "compaction":
		default:
			return historyMessage{}, false
		}
		message.Message = Message{ID: str(item["id"]), Role: "event"}
		part := conversationPart{ID: message.ID, Kind: kind, Status: str(item["status"])}
		switch kind {
		case "shell":
			part.Name = clippedText(str(item["command"]), 1024)
			part.Detail = clippedText(str(item["output"]), 16384)
			part.Output = part.Detail
		case "compaction":
			part.Detail = clippedText(str(item["summary"]), 16384)
		}
		message.Parts = []conversationPart{part}
		return message, true
	}
	if message.Role == "user" {
		// Preserve user file/image attachments and workspace references in history.
		for i, raw := range parts {
			part := object(raw)
			kind := str(part["type"])
			if kind != "file" && kind != "image" && kind != "agent" && kind != "skill" {
				continue
			}
			id := str(part["id"])
			if id == "" {
				id = "user-part-" + strconv.Itoa(i)
			}
			name := str(part["filename"])
			if name == "" {
				name = str(part["name"])
			}
			path := str(object(part["source"])["uri"])
			if path == "" {
				path = str(part["path"])
			}
			message.Parts = append(message.Parts, conversationPart{
				ID:     id,
				Kind:   kind,
				Name:   clippedText(name, 240),
				Path:   clippedText(path, 2048),
				Detail: clippedText(str(part["mime"]), 120),
			})
		}
		// OpenCode V2 keeps what a prompt was sent with beside its text.
		for i, raw := range rows(info["files"]) {
			file, kind := object(raw), "file"
			mime, path := str(file["mime"]), str(object(file["source"])["uri"])
			if strings.HasPrefix(path, "data:") {
				path = ""
			}
			if strings.HasPrefix(mime, "image/") {
				kind = "image"
			}
			message.Parts = append(message.Parts, conversationPart{
				ID:     "user-file-" + strconv.Itoa(i),
				Kind:   kind,
				Name:   clippedText(str(file["name"]), 240),
				Path:   clippedText(path, 2048),
				Detail: clippedText(mime, 120),
			})
		}
		return message, true
	}
	if message.Role != "assistant" {
		return message, true
	}
	message.Model = nativeModel(info)
	if message.Model == "" {
		message.Model = str(info["modelID"])
	}
	message.Finish = str(info["finish"])
	if message.Finish == "" {
		message.Finish = str(info["finishReason"])
	}
	message.Usage = extractMessageUsage(info)
	var outTok, reasonTok int64
	if message.Usage != nil {
		outTok, reasonTok = message.Usage.Output, message.Usage.Reasoning
	}
	toolMs := extractNativeToolMs(item, message.Created, message.Completed)
	message.Timing = computeStepTiming(message.Created, message.Completed, 0, 0, toolMs, "", outTok, reasonTok)

	end, budget, diffs := 0, 524288, messageDiffLimit
	for _, r := range str(item["text"]) {
		end += utf16.RuneLen(r)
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
		case "reasoning", "thinking":
			next.Kind = "reasoning"
			text := str(part["text"])
			if text == "" {
				text = str(part["reasoning"])
			}
			next.Detail = text
		case "tool":
			next.Call = str(part["id"])
			next.Name = clippedText(str(part["name"]), 240)
			state := object(part["state"])
			next.Status = str(state["status"])
			next.Title = clippedText(str(state["title"]), 240)
			args := object(state["input"])
			if args == nil {
				args = object(part["input"])
			}
			next.Input = boundedToolInput(args)
			for _, key := range []string{"filePath", "path", "file"} {
				if value := str(args[key]); value != "" {
					next.Path = clippedText(value, 2048)
					break
				}
			}
			if timing := object(part["time"]); timing != nil {
				s0, ok1 := timing["ran"].(float64)
				if !ok1 || s0 <= 0 {
					s0, ok1 = timing["created"].(float64)
				}
				if s1, ok2 := timing["completed"].(float64); ok1 && ok2 && s1 >= s0 && s0 > 0 {
					next.DurationMs = int64(s1 - s0)
				}
			}
			if next.DurationMs == 0 {
				if timing := object(state["time"]); timing != nil {
					if s0, ok1 := timing["start"].(float64); ok1 {
						if s1, ok2 := timing["end"].(float64); ok2 && s1 >= s0 {
							next.DurationMs = int64(s1 - s0)
						}
					}
				}
			}
			meta := object(state["metadata"])
			if meta != nil {
				if code, ok := meta["exit"].(float64); ok {
					exit := int(code)
					next.Exit = &exit
				}
				if intent := strings.TrimSpace(str(meta["intent"])); intent != "" {
					next.Intent = clippedText(intent, 240)
				}
				if rawLocs := rows(meta["locations"]); len(rawLocs) > 0 {
					for _, rawLoc := range rawLocs {
						loc := object(rawLoc)
						p := strings.TrimSpace(str(loc["path"]))
						if p == "" {
							continue
						}
						lineNum, _ := loc["line"].(float64)
						next.Locations = append(next.Locations, toolLocation{Path: clippedText(p, 2048), Line: int(lineNum)})
						if len(next.Locations) >= 16 {
							break
						}
					}
					if next.Path == "" && len(next.Locations) > 0 {
						next.Path = next.Locations[0].Path
					}
				}
			}
			if out := str(state["output"]); out != "" {
				next.Output = clippedText(out, 32768)
			}
			errText := structuredErrorMessage(state["error"])
			if errText != "" {
				next.Error = clippedText(errText, 8192)
			}
			var detail []string
			for _, key := range []string{"command", "pattern", "query", "url"} {
				if v := str(args[key]); v != "" {
					detail = append(detail, clippedText(v, 1024))
				}
			}
			for _, v := range []string{str(state["title"]), str(state["output"]), errText} {
				if v != "" {
					detail = append(detail, clippedText(v, 16384))
				}
			}
			for _, v := range rows(state["content"]) {
				if c := object(v); c["type"] == "text" {
					text := clippedText(str(c["text"]), 8192)
					if errText != "" && strings.TrimSpace(text) == strings.TrimSpace(errText) {
						// V2 repeats a failed call's message in content; show it once, as the error.
						continue
					}
					detail = append(detail, text)
					if next.Output == "" {
						next.Output = text
					}
					if len(detail) >= 6 {
						break
					}
				}
			}
			if next.Error != "" && strings.TrimSpace(next.Output) == strings.TrimSpace(next.Error) {
				next.Output = ""
			}
			next.Detail = strings.Join(detail, "\n")
			next.setChanges(args, meta)
			if len(next.Diff) > diffs {
				next.Diff = ""
			}
			diffs -= len(next.Diff)
		case "retry", "compaction", "subtask", "patch", "file":
			next.Name = clippedText(str(part["filename"]), 240)
			next.Detail = str(part["description"])
		default:
			continue
		}
		if len(message.Parts) >= 256 {
			break
		}
		partLimit := min(65536, budget)
		next.Detail = clippedText(next.Detail, partLimit)
		budget = max(0, budget-len(next.Detail))
		message.Parts = append(message.Parts, next)
	}
	if retry := object(info["retry"]); retry != nil {
		msg := str(object(retry["error"])["message"])
		if msg == "" {
			msg = str(retry["message"])
		}
		message.Parts = append(message.Parts, conversationPart{ID: "retry", Kind: "retry", Detail: clippedText(msg, 2048)})
	}
	if e := object(info["error"]); e != nil {
		errMsg := str(object(e["data"])["message"])
		if errMsg == "" {
			errMsg = str(e["message"])
		}
		// V1 names the error class; V2's Session.StructuredError has a type.
		label := str(e["name"])
		if label == "" {
			label = str(e["type"])
		}
		if label == "rate_limit" || label == "usageLimitExceeded" {
			label = "사용 한도 초과"
		}
		message.Parts = append(message.Parts, conversationPart{ID: "error", Kind: "error", Name: clippedText(label, 240), Detail: clippedText(errMsg, 4096), Error: clippedText(errMsg, 4096)})
	}
	return message, true
}

// The text of a tool error: V2 sends Session.StructuredError {type, message},
// V1 a plain string.
func structuredErrorMessage(value any) string {
	if e := object(value); e != nil {
		return str(e["message"])
	}
	return str(value)
}
