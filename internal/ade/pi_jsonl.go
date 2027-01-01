package ade

import (
	"bufio"
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

type agentSessionSummary struct {
	ID            string
	FilePath      string
	CWD           string
	Title         string
	ParentSession string
	Model         string
	ThinkingLevel string
	CreatedMs     int64
	UpdatedMs     int64
}

type jsonlEntry struct {
	Data      obj // message payload for a message, otherwise the original record
	Type      string
	ID        string
	ParentID  string
	Timestamp int64
	Order     int
}

type jsonlTreeNode struct {
	ID        string `json:"id"`
	ParentID  string `json:"parentId,omitempty"`
	Type      string `json:"type"`
	Role      string `json:"role,omitempty"`
	Preview   string `json:"preview,omitempty"`
	Model     string `json:"model,omitempty"`
	Timestamp int64  `json:"timestamp,omitempty"`
	OnBranch  bool   `json:"onBranch"`
}

type jsonlParsedSession struct {
	Summary      agentSessionSummary
	Entries      []jsonlEntry
	ActiveBranch []jsonlEntry
	ActiveLeafID string
	TreeNodes    []jsonlTreeNode
}

type agentModelMeta struct {
	Provider      string
	ID            string
	Name          string
	ContextWindow int64
	Reasoning     bool
}

func parseISOOrMs(v any) int64 {
	switch t := v.(type) {
	case float64:
		if t > 0 {
			return int64(t)
		}
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return 0
		}
		if parsed, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return parsed.UnixMilli()
		}

	}
	return 0
}

func agentSessionFiles(root string) ([]string, error) {
	var files []string
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		full := filepath.Join(root, entry.Name())
		if !entry.IsDir() {
			if strings.HasSuffix(entry.Name(), ".jsonl") && !strings.HasPrefix(entry.Name(), ".") {
				files = append(files, full)
			}
			continue
		}
		sub, err := os.ReadDir(full)
		if err != nil {
			return files, err
		}
		for _, f := range sub {
			if !f.IsDir() && strings.HasSuffix(f.Name(), ".jsonl") && !strings.HasPrefix(f.Name(), ".") {
				files = append(files, filepath.Join(full, f.Name()))
			}
		}
	}
	return files, nil
}

func scanAgentSessionFiles(root string) []string {
	files, _ := agentSessionFiles(root)
	return files
}

type jsonlReadMode int

const (
	summaryOnly jsonlReadMode = iota
	activeMessages
	fullTree
)

func parseJSONLFile(path string) (*jsonlParsedSession, error) {
	return readJSONLFile(path, fullTree)
}

// jsonlSummaryLine is a lightweight typed decoder for summaryOnly scans,
// avoiding generic map[string]any allocations across every JSONL record.
type jsonlSummaryLine struct {
	Type          string `json:"type"`
	Timestamp     any    `json:"timestamp"`
	UpdatedAt     any    `json:"updatedAt"`
	Title         string `json:"title"`
	ID            string `json:"id"`
	CWD           string `json:"cwd"`
	ParentSession string `json:"parentSession"`
	Name          string `json:"name"`
	Model         string `json:"model"`
	Provider      string `json:"provider"`
	ModelID       string `json:"modelId"`
	ThinkingLevel string `json:"thinkingLevel"`
}

type jsonlSummaryMessage struct {
	Role     string `json:"role"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

type jsonlSummaryRecord struct {
	jsonlSummaryLine
	Message jsonlSummaryMessage `json:"message"`
}

// Most list scans only need timestamps and model names. Skip the message
// body entirely except for the first user text that can become the title.
// Match the original case folding, and keep the two-stage decoder for
// unusual records (e.g. a duplicate field or non-object message).
func decodeSummaryRecord(line []byte, firstText *string) (jsonlSummaryRecord, bool) {
	var rec jsonlSummaryRecord
	if err := jsonv2.Unmarshal(line, &rec, jsonv2.MatchCaseInsensitiveNames(true), json.MatchCaseSensitiveDelimiter(true)); err == nil &&
		(rec.Type != "message" || rec.Message.Role != "user" || *firstText != "") {
		return rec, true
	}
	var raw struct {
		jsonlSummaryLine
		Message json.RawMessage `json:"message"`
	}
	if json.Unmarshal(line, &raw) != nil {
		return jsonlSummaryRecord{}, false
	}
	rec = jsonlSummaryRecord{jsonlSummaryLine: raw.jsonlSummaryLine}
	if rec.Type == "message" {
		var msg struct {
			jsonlSummaryMessage
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(raw.Message, &msg) == nil {
			rec.Message = msg.jsonlSummaryMessage
			if msg.Role == "user" && *firstText == "" {
				*firstText = extractSummaryUserText(msg.Content)
			}
		}
	}
	return rec, true
}

func extractSummaryUserText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var b strings.Builder
		for _, p := range parts {
			if p.Type == "text" && p.Text != "" {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(p.Text)
			}
		}
		return b.String()
	}
	return ""
}

// Read the common message envelope into fixed fields. JSON v2 matches
// the provider's exact, case-sensitive property names. Non-message rows
// and unusual shapes (including duplicates) take the original map decoder.
type jsonlMessageRecord struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	ParentID  string `json:"parentId"`
	Timestamp any    `json:"timestamp"`
	Message   obj    `json:"message"`
}

func decodeJSONLRecord(line []byte, order int) (jsonlEntry, error) {
	var record jsonlMessageRecord
	if err := jsonv2.Unmarshal(line, &record); err == nil && record.Type == "message" {
		return jsonlEntry{Data: record.Message, Type: record.Type, ID: record.ID, ParentID: record.ParentID, Timestamp: parseISOOrMs(record.Timestamp), Order: order}, nil
	}
	var raw obj
	if err := json.Unmarshal(line, &raw); err != nil {
		return jsonlEntry{}, err
	}
	e := jsonlEntry{Data: raw, Type: str(raw["type"]), ID: str(raw["id"]), ParentID: str(raw["parentId"]), Timestamp: parseISOOrMs(raw["timestamp"]), Order: order}
	if e.Type == "message" {
		e.Data = object(raw["message"])
	}
	return e, nil
}

func readJSONLFile(path string, mode jsonlReadMode) (*jsonlParsedSession, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, _ := f.Stat()
	var mtimeMs int64
	if info != nil {
		mtimeMs = info.ModTime().UnixMilli()
	}

	parsed := &jsonlParsedSession{
		Summary: agentSessionSummary{
			FilePath:  path,
			UpdatedMs: mtimeMs,
		},
	}

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	order := 0
	var firstUserText string

	if mode == summaryOnly {
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}
			rec, ok := decodeSummaryRecord(line, &firstUserText)
			if !ok {
				continue
			}
			ts := parseISOOrMs(rec.Timestamp)
			switch rec.Type {
			case "title":
				if t := strings.TrimSpace(rec.Title); t != "" {
					parsed.Summary.Title = t
				}
				if u := parseISOOrMs(rec.UpdatedAt); u > parsed.Summary.UpdatedMs {
					parsed.Summary.UpdatedMs = u
				}
				continue
			case "session":
				if rec.ID != "" {
					parsed.Summary.ID = rec.ID
				}
				if rec.CWD != "" {
					parsed.Summary.CWD = rec.CWD
				}
				if rec.ParentSession != "" {
					parsed.Summary.ParentSession = rec.ParentSession
				}
				if ts > 0 {
					parsed.Summary.CreatedMs = ts
				}
				continue
			}
			if ts > parsed.Summary.UpdatedMs {
				parsed.Summary.UpdatedMs = ts
			}
			switch rec.Type {
			case "session_info":
				if name := strings.TrimSpace(rec.Name); name != "" {
					parsed.Summary.Title = name
				}
			case "model_change":
				if full := strings.TrimSpace(rec.Model); strings.Contains(full, "/") {
					parsed.Summary.Model = full
				} else if prov, mid := strings.TrimSpace(rec.Provider), strings.TrimSpace(rec.ModelID); prov != "" && mid != "" {
					parsed.Summary.Model = prov + "/" + mid
				}
			case "thinking_level_change":
				if rec.ThinkingLevel != "" {
					parsed.Summary.ThinkingLevel = rec.ThinkingLevel
				}
			case "message":
				if msg := rec.Message; msg.Role == "assistant" && msg.Provider != "" && msg.Model != "" {
					parsed.Summary.Model = msg.Provider + "/" + msg.Model
				}
			}
		}
		if err := scanner.Err(); err != nil {
			return nil, err
		}
	} else {
		// The scanner storage is valid until the next Scan. Decode in
		// place, delaying only a possible error: a partial last record is
		// tolerated when the file contains an earlier valid one.
		valid := false
		var pending error
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}
			if pending != nil {
				return nil, pending
			}
			entry, err := decodeJSONLRecord(line, order)
			if err != nil {
				if !valid {
					return nil, err
				}
				pending = err
				continue
			}
			valid = true
			raw, typ, ts := entry.Data, entry.Type, entry.Timestamp
			switch typ {
			case "title":
				if t := strings.TrimSpace(str(raw["title"])); t != "" {
					parsed.Summary.Title = t
				}
				if u := parseISOOrMs(raw["updatedAt"]); u > parsed.Summary.UpdatedMs {
					parsed.Summary.UpdatedMs = u
				}
				continue
			case "session":
				if id := str(raw["id"]); id != "" {
					parsed.Summary.ID = id
				}
				if cwd := str(raw["cwd"]); cwd != "" {
					parsed.Summary.CWD = cwd
				}
				if parent := str(raw["parentSession"]); parent != "" {
					parsed.Summary.ParentSession = parent
				}
				if ts > 0 {
					parsed.Summary.CreatedMs = ts
				}
				continue
			}

			if order == 0 && info != nil {
				// A rough initial capacity, capped even for multi-megabyte tool output.
				parsed.Entries = make([]jsonlEntry, 0, min(info.Size()/192, 4096))
			}
			order++
			parsed.Entries = append(parsed.Entries, entry)
			if ts > parsed.Summary.UpdatedMs {
				parsed.Summary.UpdatedMs = ts
			}
			switch typ {
			case "session_info":
				if name := strings.TrimSpace(str(raw["name"])); name != "" {
					parsed.Summary.Title = name
				}
			case "model_change":
				if m := extractModelChange(raw); m != "" {
					parsed.Summary.Model = m
				}
			case "thinking_level_change":
				if lvl := str(raw["thinkingLevel"]); lvl != "" {
					parsed.Summary.ThinkingLevel = lvl
				}
			case "message":
				msg := raw
				role := str(msg["role"])
				if role == "user" && firstUserText == "" {
					firstUserText = extractPiMessageText(msg)
				}
				if role == "assistant" {
					if prov, mod := str(msg["provider"]), str(msg["model"]); prov != "" && mod != "" {
						parsed.Summary.Model = prov + "/" + mod
					}
				}
			}
		}
		if err := scanner.Err(); err != nil {
			return nil, err
		}
	}

	if parsed.Summary.ID == "" {
		base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
		if _, after, ok := strings.Cut(base, "_"); ok && after != "" {
			parsed.Summary.ID = after
		} else {
			parsed.Summary.ID = base
		}
	}
	if parsed.Summary.CreatedMs == 0 {
		parsed.Summary.CreatedMs = parsed.Summary.UpdatedMs
	}
	if parsed.Summary.Title == "" {
		if firstUserText != "" {
			parsed.Summary.Title = clippedText(strings.ReplaceAll(strings.TrimSpace(firstUserText), "\n", " "), 80)
		} else {
			parsed.Summary.Title = "새 세션"
		}
	}

	if mode != summaryOnly {
		parsed.ActiveBranch, parsed.ActiveLeafID = resolveJSONLActiveBranch(parsed.Entries, "")
	}
	if mode == fullTree {
		parsed.TreeNodes = buildJSONLTreeNodes(parsed.Entries, parsed.ActiveBranch)
	}
	return parsed, scanner.Err()
}

func extractModelChange(raw obj) string {
	// OMP uses "model": "provider/id"; Pi uses "provider": "...", "modelId": "...".
	if full := strings.TrimSpace(str(raw["model"])); strings.Contains(full, "/") {
		return full
	}
	prov, mid := strings.TrimSpace(str(raw["provider"])), strings.TrimSpace(str(raw["modelId"]))
	if prov != "" && mid != "" {
		return prov + "/" + mid
	}
	return ""
}

func resolveJSONLActiveBranch(entries []jsonlEntry, targetLeafID string) ([]jsonlEntry, string) {
	if len(entries) == 0 {
		return nil, ""
	}
	byID := make(map[string]int, len(entries))
	hasTree := false
	var lastTreeID string
	for i, e := range entries {
		if e.ID != "" {
			byID[e.ID] = i
			hasTree = true
			if e.Type != "custom" || str(e.Data["customType"]) != "session_exit" {
				lastTreeID = e.ID
			}
		}
	}
	if !hasTree {
		return entries, ""
	}
	leafID := targetLeafID
	if _, ok := byID[leafID]; leafID == "" || !ok {
		if lastTreeID != "" {
			leafID = lastTreeID
		} else {
			for i := len(entries) - 1; i >= 0; i-- {
				if entries[i].ID != "" {
					leafID = entries[i].ID
					break
				}
			}
		}
	}
	branch := make([]jsonlEntry, 0, len(byID))
	for cur := leafID; cur != ""; {
		index, ok := byID[cur]
		if !ok {
			break
		}
		// An ID is followed at most once, even in a malformed cycle.
		delete(byID, cur)
		e := entries[index]
		branch = append(branch, e)
		cur = e.ParentID
	}
	slices.Reverse(branch)
	return branch, leafID
}

func buildJSONLTreeNodes(entries []jsonlEntry, activeBranch []jsonlEntry) []jsonlTreeNode {
	onBranch := make(map[string]bool, len(activeBranch))
	for _, e := range activeBranch {
		if e.ID != "" {
			onBranch[e.ID] = true
		}
	}
	nodes := make([]jsonlTreeNode, 0, len(entries))
	for _, e := range entries {
		if e.ID == "" {
			continue
		}
		switch e.Type {
		case "message", "compaction", "branch_summary":
		default:
			continue
		}
		node := jsonlTreeNode{
			ID:        e.ID,
			ParentID:  e.ParentID,
			Type:      e.Type,
			Timestamp: e.Timestamp,
			OnBranch:  onBranch[e.ID],
		}
		if e.Type == "message" {
			msg := e.Data
			role := str(msg["role"])
			if role == "system" || role == "toolResult" {
				continue
			}
			node.Role = role
			node.Preview = clippedText(strings.ReplaceAll(strings.TrimSpace(extractPiMessageText(msg)), "\n", " "), 120)
			if prov, mod := str(msg["provider"]), str(msg["model"]); prov != "" && mod != "" {
				node.Model = prov + "/" + mod
			}
		} else if e.Type == "compaction" || e.Type == "branch_summary" {
			node.Preview = clippedText(strings.ReplaceAll(strings.TrimSpace(str(e.Data["summary"])), "\n", " "), 120)
		}
		nodes = append(nodes, node)
	}
	return nodes
}

func extractPiMessageText(msg obj) string {
	if s, ok := msg["content"].(string); ok {
		return s
	}
	// A single text block among the tool calls is the common case.
	var first string
	var sb strings.Builder
	for _, raw := range rows(msg["content"]) {
		block := object(raw)
		if str(block["type"]) != "text" {
			continue
		}
		if first == "" {
			first = str(block["text"])
			continue
		}
		if sb.Len() == 0 {
			sb.WriteString(first)
		}
		sb.WriteString(str(block["text"]))
	}
	if sb.Len() == 0 {
		return first
	}
	return sb.String()
}

func extractPiToolResultText(msg obj) string {
	if s, ok := msg["content"].(string); ok {
		return s
	}
	var parts []string
	for _, raw := range rows(msg["content"]) {
		block := object(raw)
		switch str(block["type"]) {
		case "text":
			if t := str(block["text"]); t != "" {
				parts = append(parts, t)
			}
		case "image":
			parts = append(parts, "[image]")
		}
	}
	return strings.Join(parts, "\n")
}

// jsonlToV2Messages converts active-branch Pi/OMP JSONL entries into OpenCode V2
// message objects so ez-code's timeline, search, usage ledger, performance timing,
// and OTLP exporter work identically across OpenCode, OMP, and Pi.
func jsonlToV2Messages(entries []jsonlEntry) []obj {
	var messages []obj
	toolIndex := map[string]obj{} // toolCallId -> V2 tool part object

	for idx, entry := range entries {
		switch entry.Type {
		case "compaction":
			id := entry.ID
			if id == "" {
				id = "compaction-" + strconv.Itoa(idx)
			}
			cm := obj{
				"id":      id,
				"type":    "compaction",
				"status":  "completed",
				"summary": str(entry.Data["summary"]),
				"time":    obj{"created": float64(entry.Timestamp), "completed": float64(entry.Timestamp)},
			}
			attachPiUsageFields(cm, object(entry.Data["usage"]), str(entry.Data["provider"]), str(entry.Data["model"]))
			messages = append(messages, cm)
		case "usage", "branch_summary":
			if usage := object(entry.Data["usage"]); usage != nil {
				id := entry.ID
				if id == "" {
					id = entry.Type + "-" + strconv.Itoa(idx)
				}
				um := obj{
					"id":   id,
					"type": entry.Type,
					"kind": str(entry.Data["kind"]),
					"time": obj{"created": float64(entry.Timestamp), "completed": float64(entry.Timestamp)},
				}
				attachPiUsageFields(um, usage, str(entry.Data["provider"]), str(entry.Data["model"]))
				messages = append(messages, um)
			}
		case "message":
			msg := entry.Data
			role := str(msg["role"])
			if role == "system" {
				continue
			}
			msgTS := parseISOOrMs(msg["timestamp"])
			if msgTS == 0 {
				msgTS = entry.Timestamp
			}
			if role == "toolResult" {
				callID := str(msg["toolCallId"])
				if callID == "" {
					callID = str(msg["tool_call_id"])
				}
				if part, ok := toolIndex[callID]; ok {
					state := object(part["state"])
					if state == nil {
						state = obj{}
						part["state"] = state
					}
					outText := extractPiToolResultText(msg)
					facts := piResultFacts(str(msg["toolName"]), outText, object(msg["details"]))
					if locs := extractToolDetailsLocations(object(msg["details"])); len(locs) > 0 {
						facts["locations"] = locs
					}
					if len(facts) > 0 {
						if meta := object(state["metadata"]); meta != nil {
							maps.Copy(facts, meta) // the intent of the call
						}
						state["metadata"] = facts
					}
					if det := object(msg["details"]); det != nil {
						if ferr := strings.TrimSpace(str(det["fullOutputError"])); ferr != "" {
							if outText != "" {
								outText += "\n\n[출력 저장 실패: " + ferr + "]"
							} else {
								outText = "[출력 저장 실패: " + ferr + "]"
							}
						}
					}
					if isErr, _ := msg["isError"].(bool); isErr {
						state["status"] = "error"
						state["error"] = outText
					} else {
						state["status"] = "completed"
						state["output"] = outText
					}
					if msgTS > 0 {
						tObj := object(state["time"])
						if tObj == nil {
							tObj = obj{}
							state["time"] = tObj
						}
						tObj["end"] = float64(msgTS)
					}
				}
				continue
			}

			id := entry.ID
			if id == "" {
				id = role + "-" + strconv.Itoa(idx)
			}

			if role == "user" {
				var content []any
				var text string
				if s, ok := msg["content"].(string); ok {
					text = s
				} else {
					for i, raw := range rows(msg["content"]) {
						block := object(raw)
						switch str(block["type"]) {
						case "text":
							content = append(content, obj{"id": id + "-t-" + strconv.Itoa(i), "type": "text", "text": str(block["text"])})
						case "image":
							content = append(content, obj{
								"id":   id + "-img-" + strconv.Itoa(i),
								"type": "image",
								"name": "image",
								"mime": str(block["mimeType"]),
							})
						}
					}
				}
				m := obj{
					"id":   id,
					"type": "user",
					"text": text,
					"time": obj{"created": float64(msgTS)},
				}
				if len(content) > 0 {
					m["content"] = content
				}
				messages = append(messages, m)
				continue
			}

			if role == "assistant" {
				content := []any{}
				for i, raw := range rows(msg["content"]) {
					block := object(raw)
					switch str(block["type"]) {
					case "text":
						content = append(content, obj{
							"id":   id + "-text-" + strconv.Itoa(i),
							"type": "text",
							"text": str(block["text"]),
						})
					case "thinking":
						thinking := str(block["thinking"])
						if thinking == "" {
							thinking = str(block["text"])
						}
						content = append(content, obj{
							"id":   id + "-think-" + strconv.Itoa(i),
							"type": "reasoning",
							"text": thinking,
						})
					case "toolCall":
						callID := str(block["id"])
						if callID == "" {
							callID = id + "-call-" + strconv.Itoa(i)
						}
						args := object(block["arguments"])
						if args == nil {
							args = object(block["input"])
						}
						toolPart := obj{
							"id":   callID,
							"type": "tool",
							"name": str(block["name"]),
							"state": obj{
								"status": "completed",
								"input":  args,
								"time":   obj{"start": float64(msgTS)},
							},
						}
						if intent := strings.TrimSpace(str(block["intent"])); intent != "" {
							object(toolPart["state"])["metadata"] = obj{"intent": intent}
						}
						toolIndex[callID] = toolPart
						content = append(content, toolPart)
					}
				}

				completedMs := entry.Timestamp
				if completedMs < msgTS {
					completedMs = msgTS
				}
				m := obj{
					"id":      id,
					"type":    "assistant",
					"text":    "",
					"content": content,
					"time":    obj{"created": float64(msgTS), "completed": float64(completedMs)},
				}
				if prov, mod := str(msg["provider"]), str(msg["model"]); prov != "" && mod != "" {
					m["model"] = obj{"providerID": prov, "id": mod}
				}
				if stop := str(msg["stopReason"]); stop != "" {
					m["finish"] = stop
				}
				attachPiUsageFields(m, object(msg["usage"]), "", "")
				messages = append(messages, m)
			}
		}
	}
	return messages
}

func attachPiUsageFields(dst obj, usage obj, provider, model string) {
	if provider != "" && model != "" {
		if _, exists := dst["model"]; !exists {
			dst["model"] = obj{"providerID": provider, "id": model}
		}
	}
	if usage == nil {
		return
	}
	tokens := obj{}
	if v, ok := usage["input"].(float64); ok {
		tokens["input"] = v
	}
	if v, ok := usage["output"].(float64); ok {
		tokens["output"] = v
	}
	if v, ok := usage["reasoning"].(float64); ok {
		tokens["reasoning"] = v
	}
	if v, ok := usage["totalTokens"].(float64); ok {
		tokens["total"] = v
	}
	cache := obj{}
	if v, ok := usage["cacheRead"].(float64); ok {
		cache["read"] = v
	}
	if v, ok := usage["cacheWrite"].(float64); ok {
		cache["write"] = v
	}
	if len(cache) > 0 {
		tokens["cache"] = cache
	}
	if len(tokens) > 0 {
		dst["tokens"] = tokens
	}
	if costObj := object(usage["cost"]); costObj != nil {
		if totalCost, ok := costObj["total"].(float64); ok {
			dst["cost"] = totalCost
		}
	}
}

func extractToolDetailsLocations(details obj) []obj {
	if details == nil {
		return nil
	}
	var out []obj
	addLoc := func(path string, line float64) {
		p := strings.TrimSpace(path)
		if p == "" {
			return
		}
		item := obj{"path": p}
		if line > 0 {
			item["line"] = line
		}
		out = append(out, item)
	}
	if perFile := rows(details["perFileResults"]); len(perFile) > 0 {
		for _, rf := range perFile {
			f := object(rf)
			if f == nil {
				continue
			}
			line, _ := f["firstChangedLine"].(float64)
			p := str(f["path"])
			if p == "" {
				p = str(f["resolvedPath"])
			}
			addLoc(p, line)
		}
	}
	if len(out) == 0 {
		line, _ := details["firstChangedLine"].(float64)
		p := str(details["path"])
		if p == "" {
			p = str(details["resolvedPath"])
		}
		if p != "" && line > 0 {
			addLoc(p, line)
		}
	}
	return out
}

type agentFileSummary struct {
	info    os.FileInfo
	summary agentSessionSummary
}

// Called under agentSessions.mutations. The list cache holds only
// summaries and never includes messages or conversation trees.
func (a *agentSessions) list(root, directory string) ([]agentSessionSummary, error) {
	files, err := agentSessionFiles(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	normDir := ""
	if directory != "" {
		normDir = resolveExistingPath(directory)
	}
	next := make(map[string]agentFileSummary, len(files))
	out := make([]agentSessionSummary, 0, len(files))
	for _, file := range files {
		info, err := os.Lstat(file)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		cached, ok := a.summaries[file]
		if !ok || !sameAgentFile(cached.info, info) {
			parsed, err := readJSONLFile(file, summaryOnly)
			if err != nil {
				continue
			}
			cached = agentFileSummary{info, parsed.Summary}
		}
		next[file] = cached
		summary := cached.summary
		if normDir != "" && summary.CWD != "" && summary.CWD != normDir && resolveExistingPath(summary.CWD) != normDir {
			continue
		}
		out = append(out, summary)
	}
	a.summaries = next
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedMs == out[j].UpdatedMs {
			return out[i].ID < out[j].ID
		}
		return out[i].UpdatedMs > out[j].UpdatedMs
	})
	return out, nil
}

func findAgentSessionFile(root, sessionID string) string {
	files := scanAgentSessionFiles(root)
	for _, f := range files {
		if strings.HasSuffix(f, "_"+sessionID+".jsonl") || filepath.Base(f) == sessionID+".jsonl" {
			return f
		}
	}
	for _, f := range files {
		if id, _, err := agentHeader(f); err == nil && id == sessionID {
			return f
		}
	}
	return ""
}

// readAgentModelMetadata reads custom provider/model definitions from Pi's models.json
// and OMP's models.yml so context windows and custom local models (e.g. pics/PICS LLM)
// are always known without external YAML dependencies.
func readAgentModelMetadata(agentDir string) map[string]agentModelMeta {
	result := map[string]agentModelMeta{}
	// 1. models.json (Pi & OMP)
	if raw, err := os.ReadFile(filepath.Join(agentDir, "models.json")); err == nil {
		var doc struct {
			Providers map[string]struct {
				Models []struct {
					ID            string `json:"id"`
					Name          string `json:"name"`
					ContextWindow int64  `json:"contextWindow"`
					Reasoning     bool   `json:"reasoning"`
				} `json:"models"`
			} `json:"providers"`
		}
		if json.Unmarshal(raw, &doc) == nil {
			for prov, p := range doc.Providers {
				for _, m := range p.Models {
					if m.ID == "" {
						continue
					}
					key := prov + "/" + m.ID
					result[key] = agentModelMeta{
						Provider:      prov,
						ID:            m.ID,
						Name:          m.Name,
						ContextWindow: m.ContextWindow,
						Reasoning:     m.Reasoning,
					}
				}
			}
		}
	}
	// 2. models.yml (OMP) — lightweight indentation parser for providers -> <prov> -> models -> list items.
	if raw, err := os.ReadFile(filepath.Join(agentDir, "models.yml")); err == nil {
		parseModelsYAML(string(raw), result)
	}
	return result
}

func parseModelsYAML(content string, dst map[string]agentModelMeta) {
	lines := strings.Split(content, "\n")
	inProviders := false
	curProv := ""
	inModels := false
	var cur *agentModelMeta
	flush := func() {
		if cur != nil && curProv != "" && cur.ID != "" {
			cur.Provider = curProv
			key := curProv + "/" + cur.ID
			dst[key] = *cur
		}
		cur = nil
	}
	unquote := func(s string) string {
		s = strings.TrimSpace(s)
		if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
			return s[1 : len(s)-1]
		}
		return s
	}
	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(rawLine) - len(strings.TrimLeft(rawLine, " "))
		if indent == 0 {
			flush()
			inModels = false
			curProv = ""
			inProviders = strings.HasPrefix(trimmed, "providers:")
			continue
		}
		if !inProviders {
			continue
		}
		if indent == 2 && strings.HasSuffix(trimmed, ":") && !strings.HasPrefix(trimmed, "-") {
			flush()
			inModels = false
			curProv = unquote(strings.TrimSuffix(trimmed, ":"))
			continue
		}
		if curProv == "" {
			continue
		}
		if indent == 4 && strings.HasPrefix(trimmed, "models:") {
			inModels = true
			continue
		}
		if indent == 4 && !strings.HasPrefix(trimmed, "-") {
			flush()
			inModels = false
			continue
		}
		if !inModels {
			continue
		}
		if strings.HasPrefix(trimmed, "- ") {
			flush()
			cur = &agentModelMeta{}
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
			if k, v, ok := strings.Cut(rest, ":"); ok {
				applyModelYAMLField(cur, strings.TrimSpace(k), unquote(v))
			}
			continue
		}
		if cur != nil {
			if k, v, ok := strings.Cut(trimmed, ":"); ok {
				applyModelYAMLField(cur, strings.TrimSpace(k), unquote(v))
			}
		}
	}
	flush()
}

func applyModelYAMLField(m *agentModelMeta, key, val string) {
	switch key {
	case "id":
		m.ID = val
	case "name":
		m.Name = val
	case "contextWindow":
		if n, err := strconv.ParseInt(val, 10, 64); err == nil && n > 0 {
			m.ContextWindow = n
		}
	case "reasoning":
		m.Reasoning = strings.EqualFold(val, "true")
	}
}
