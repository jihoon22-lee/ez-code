package ade

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// A Codex thread is a list of turns, each with items: what the user wrote, what
// the model thought and said, and the tools it used. The same items arrive on
// the stream while they grow and from thread/items/list afterwards, so both go
// through codexTurn.groups: a conversation keeps its message IDs whether it was
// watched live, read again during a run or loaded after a restart.
type codexItem struct {
	id, turn string
	kind     codexKind
	command  bool   // it can go on when its turn has ended
	client   string // the ID ez-code gave a user message
	started  int64  // ms
	ended    int64
	done     bool
	text     string            // of a running tool: what it printed so far
	files    []any             // what the user attached
	part     obj               // a tool's V2 part; replaced, never changed
	changes  []any             // a file change as Codex sent it
	edits    []codexEdit       // every file it touches; none when that is not known
	over     map[string]string // its new files that were there when the user was asked
	message  string            // the message its first event named
	pending  bool              // an update of its output is about to be announced
}

type codexKind int

// In the order in which one model response gives them, for items that started
// in the same millisecond.
const (
	codexUser codexKind = iota
	codexThinking
	codexText
	codexTool
	codexCompaction
)

type codexTurn struct {
	id      string
	status  string // inProgress, completed, interrupted, failed
	failure obj
	ended   int64
	model   obj
	items   []*codexItem
}

// An ID is only sure to be one item within its turn.
type codexItemKey struct{ turn, id string }

type codexLog struct {
	turns  []*codexTurn
	items  map[codexItemKey]*codexItem
	tokens map[string]obj // by message
	models map[string]obj // of messages from before this process
}

func newCodexLog() *codexLog {
	return &codexLog{items: map[codexItemKey]*codexItem{}, tokens: map[string]obj{}, models: map[string]obj{}}
}

// Codex keeps the whole output of a command. The conversation shows its start
// and its end.
const codexOutputLimit = 32 << 10

func codexClip(s string) string {
	if len(s) <= codexOutputLimit {
		return s
	}
	half := codexOutputLimit/2 - 64
	head := strings.TrimSuffix(clippedText(s, half), "…")
	tail := strings.ToValidUTF8(s[len(s)-half:], "")
	return fmt.Sprintf("%s\n… %d바이트 생략 …\n%s", head, len(s)-len(head)-len(tail), tail)
}

// item is the one a notice or a request is about.
func (l *codexLog) item(p obj) *codexItem {
	return l.items[codexItemKey{str(p["turnId"]), str(p["itemId"])}]
}

func (l *codexLog) turn(id string) *codexTurn {
	for _, t := range slices.Backward(l.turns) {
		if t.id == id {
			return t
		}
	}
	t := &codexTurn{id: id, status: "inProgress"}
	l.turns = append(l.turns, t)
	return t
}

// put adds what an item says now to what is known of it. A finished item does
// not change any more: a history page read while the run went on may be older.
func (l *codexLog) put(turnID string, raw obj, dir string, done bool, started, ended int64) *codexItem {
	id := str(raw["id"])
	if id == "" || turnID == "" {
		return nil
	}
	key := codexItemKey{turnID, id}
	item := l.items[key]
	if item == nil {
		item = &codexItem{id: id, turn: turnID}
		l.items[key] = item
		t := l.turn(turnID)
		t.items = append(t.items, item)
	} else if item.done {
		return item
	}
	item.done = done
	if v, ok := raw["startedAtMs"].(float64); ok && v > 0 {
		started = int64(v)
	}
	if item.started == 0 {
		item.started = started
	}
	if v, ok := raw["completedAtMs"].(float64); ok && v > 0 {
		ended = int64(v)
	}
	if done {
		item.ended = max(ended, item.started)
	}
	switch typ := str(raw["type"]); typ {
	case "userMessage":
		item.kind, item.client = codexUser, str(raw["clientId"])
		item.text, item.files = codexInput(rows(raw["content"]))
	case "agentMessage", "plan":
		item.kind = codexText
		if text := str(raw["text"]); text != "" || done {
			item.text = text
		}
	case "reasoning":
		item.kind = codexThinking
		// The model's own reasoning is only there for open models.
		lines := rows(raw["summary"])
		if len(lines) == 0 {
			lines = rows(raw["content"])
		}
		if text := codexLines(lines); text != "" || done {
			item.text = text
		}
	case "contextCompaction":
		item.kind = codexCompaction
	default:
		item.kind, item.command = codexTool, typ == "commandExecution"
		item.part = codexToolPart(typ, raw, dir, item.over)
		if typ == "fileChange" {
			item.changes = rows(raw["changes"])
			item.edits = codexEdits(item.changes)
		}
		state := object(item.part["state"])
		if done && state["status"] == "running" {
			state["status"] = "completed"
		}
		if str(state["output"]) == "" && item.text != "" {
			state["output"] = codexClip(item.text)
		}
		clock := obj{"start": float64(item.started)}
		if done {
			clock["end"] = float64(item.ended)
			item.text = ""
		}
		state["time"] = clock
	}
	return item
}

// change replaces the files of a change that has not been made yet.
func (i *codexItem) change(changes []any, dir string) {
	i.changes, i.edits = changes, codexEdits(changes)
	i.part = codexToolPart("fileChange", obj{"id": i.id, "status": "inProgress", "changes": changes}, dir, i.over)
	object(i.part["state"])["time"] = obj{"start": float64(i.started)}
}

// look finds out which added or moved files would replace another. Codex calls
// it "add" all the same and shows nothing of the old content.
func (i *codexItem) look(dir string) {
	i.over = map[string]string{}
	for _, edit := range i.edits {
		if edit.what != codexAdded && edit.what != codexMoved {
			continue
		}
		path := edit.path
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		info, err := os.Lstat(path)
		switch {
		case err == nil && info.IsDir():
			i.over[edit.path] = codexReplaces + " (이미 있는 폴더)"
		case err == nil:
			i.over[edit.path] = codexReplaces + " (이미 있는 파일)"
		case !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR):
			i.over[edit.path] = "이미 있는지 확인하지 못함"
		}
	}
	i.change(i.changes, dir)
}

// label says on a card what happens to the path.
func (i *codexItem) label(edit codexEdit) string {
	over := i.over[edit.path]
	switch {
	case over == "" || edit.what != codexAdded && edit.what != codexMoved:
		return edit.what
	case edit.what == codexAdded && strings.HasPrefix(over, codexReplaces):
		return over
	}
	return edit.what + ", " + over
}

// print adds to what a running tool has shown. Its end is enough: the finished
// item brings the whole output.
func (i *codexItem) print(text string) {
	i.text += text
	if len(i.text) > 4*codexOutputLimit {
		i.text = strings.ToValidUTF8(i.text[len(i.text)-codexOutputLimit:], "")
	}
}

// tool is the part as it is now.
func (i *codexItem) tool(turn *codexTurn) obj {
	if i.done {
		return i.part
	}
	state := maps.Clone(object(i.part["state"]))
	if i.text != "" {
		state["output"] = codexClip(i.text)
	}
	switch {
	case turn.running():
	case i.command && turn.status != "interrupted":
		// The model left it running, as a server it goes on working with.
		state["metadata"] = obj{"intent": "백그라운드에서 실행 중"}
	default:
		// What ran when the turn ended. A command may still finish; its
		// result then replaces this.
		state["status"], state["error"] = "error", "Tool execution interrupted"
	}
	part := maps.Clone(i.part)
	part["state"] = state
	return part
}

// drop forgets items the server started and will not finish, as when a stream
// breaks in the middle of an answer: Codex asks the model again.
func (l *codexLog) drop(turnID string) {
	t := l.turn(turnID)
	t.items = slices.DeleteFunc(t.items, func(i *codexItem) bool {
		gone := !i.done && (i.kind == codexText || i.kind == codexThinking)
		if gone {
			delete(l.items, codexItemKey{turnID, i.id})
		}
		return gone
	})
}

func codexLines(lines []any) string {
	var out []string
	for _, v := range lines {
		if line := strings.TrimSpace(str(v)); line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n\n")
}

func codexInput(content []any) (string, []any) {
	var text []string
	var files []any
	for i, v := range content {
		in := object(v)
		switch str(in["type"]) {
		case "text":
			text = append(text, str(in["text"]))
		case "skill", "mention":
			text = append(text, "$"+str(in["name"]))
		case "image", "localImage":
			name := "image"
			if path := str(in["path"]); path != "" {
				name = filepath.Base(path)
			}
			files = append(files, obj{"type": "image", "id": fmt.Sprintf("image-%d", i), "name": name})
		default:
			files = append(files, obj{"type": "file", "id": fmt.Sprintf("file-%d", i), "name": str(in["type"])})
		}
	}
	return strings.Join(text, "\n"), files
}

// codexGroup is one message of the conversation.
type codexGroup struct {
	id    string
	kind  codexKind // codexUser, codexCompaction, or codexText for an answer
	items []*codexItem
}

// groups splits a turn into messages. An answer is what one request to the
// model gave: its thoughts, then its text, then its tools. What has no text is
// left out, but for kept.
func (t *codexTurn) groups(kept *codexItem) []codexGroup {
	items := slices.DeleteFunc(slices.Clone(t.items), func(i *codexItem) bool {
		return i != kept && i.text == "" && (i.kind == codexThinking || i.kind == codexText)
	})
	slices.SortStableFunc(items, func(a, b *codexItem) int {
		return cmp.Or(cmp.Compare(a.started, b.started), cmp.Compare(a.kind, b.kind), strings.Compare(a.id, b.id))
	})
	var out []codexGroup
	answers, last := 0, codexCompaction
	for _, i := range items {
		switch i.kind {
		case codexUser:
			id := i.client
			if !historyMessageID(id) {
				id = i.id
			}
			out = append(out, codexGroup{id, codexUser, []*codexItem{i}})
		case codexCompaction:
			out = append(out, codexGroup{i.id, codexCompaction, []*codexItem{i}})
		default:
			if last == codexUser || last == codexCompaction || i.kind != codexTool && last != codexThinking {
				answers++
				out = append(out, codexGroup{id: fmt.Sprintf("%s-%d", t.id, answers), kind: codexText})
			}
			g := &out[len(out)-1]
			g.items = append(g.items, i)
		}
		last = i.kind
	}
	return out
}

// messageOf is the message an item without text yet will be in.
func (t *codexTurn) messageOf(i *codexItem) string {
	for _, g := range t.groups(i) {
		if slices.Contains(g.items, i) {
			return g.id
		}
	}
	return ""
}

func (t *codexTurn) running() bool { return t.status == "inProgress" }

// failureID names the message of a turn that failed before the first answer.
func (t *codexTurn) failureID() string { return t.id + "-1" }

// messages is the whole conversation, oldest first.
func (l *codexLog) messages() []obj {
	out := []obj{}
	user, asked := "", int64(0) // when the model was last given something to go on
	for _, t := range l.turns {
		groups := t.groups(nil)
		answer := -1
		for i, g := range groups {
			if g.kind == codexText {
				answer = i
			}
		}
		if t.status == "failed" && answer < 0 {
			// The model never answered. The reason belongs into the conversation.
			groups = append(groups, codexGroup{id: t.failureID(), kind: codexText})
			answer = len(groups) - 1
		}
		for i, g := range groups {
			created := t.ended
			if len(g.items) > 0 {
				created = g.items[0].started
			}
			if g.kind == codexText && asked > 0 && asked < created {
				// Codex dates an answer by its first word. The time to that
				// would always be none.
				created = asked
			}
			asked = max(asked, created)
			for _, item := range g.items {
				asked = max(asked, item.started, item.ended)
			}
			m := obj{"id": g.id, "time": obj{"created": float64(created)}}
			switch g.kind {
			case codexUser:
				item := g.items[0]
				user = g.id
				m["type"], m["text"] = "user", item.text
				if len(item.files) > 0 {
					m["content"] = item.files
				}
			case codexCompaction:
				item := g.items[0]
				m["type"], m["status"], m["summary"] = "compaction", "completed", ""
				if item.done {
					m["time"] = obj{"created": float64(created), "completed": float64(item.ended)}
				} else if t.running() {
					m["status"] = "running"
				} else {
					m["status"] = "failed"
				}
				l.used(m, t, g.id)
			default:
				l.answer(m, t, g, i == answer)
				if user != "" {
					m["parentID"] = user
				}
			}
			out = append(out, m)
		}
	}
	return out
}

func (l *codexLog) answer(m obj, t *codexTurn, g codexGroup, last bool) {
	content := []any{}
	done, ended := true, int64(0)
	for _, i := range g.items {
		done, ended = done && i.done, max(ended, i.ended)
		switch i.kind {
		case codexThinking:
			content = append(content, obj{"id": i.id, "type": "reasoning", "text": i.text})
		case codexText:
			content = append(content, obj{"id": i.id, "type": "text", "text": i.text})
		default:
			content = append(content, i.tool(t))
		}
	}
	m["type"], m["text"], m["content"] = "assistant", "", content
	l.used(m, t, g.id)
	if last && !t.running() {
		done, ended = true, max(ended, t.ended)
		switch t.status {
		case "failed":
			m["error"], m["finish"] = t.failure, "error"
		case "interrupted":
			m["error"] = obj{"type": "aborted", "message": "Step interrupted"}
		default:
			m["finish"] = "stop"
		}
	} else if last {
		done = false // more of it may come
	}
	if done {
		created, _ := object(m["time"])["created"].(float64)
		m["time"] = obj{"created": created, "completed": max(created, float64(ended))}
	}
}

// used says what a message took from which model.
func (l *codexLog) used(m obj, t *codexTurn, id string) {
	for _, model := range []obj{t.model, l.models[id]} {
		if model != nil {
			m["model"] = model
			break
		}
	}
	if tokens := l.tokens[id]; tokens != nil {
		m["tokens"] = tokens
	}
}

// codexTokensAdd is a new count: readers may still hold the old ones.
func codexTokensAdd(a, b obj, sign float64) obj {
	out := obj{}
	for key, v := range a {
		if n, ok := v.(float64); ok {
			more, _ := b[key].(float64)
			out[key] = n + sign*more
		} else {
			out[key] = codexTokensAdd(object(v), object(b[key]), sign)
		}
	}
	return out
}

// codexTokens turns Codex' count into the parts the usage records add up:
// there the cached input is part of the input and the thinking of the output.
func codexTokens(use obj) obj {
	n := func(key string) float64 { v, _ := use[key].(float64); return v }
	read, write, thinking := n("cachedInputTokens"), n("cacheWriteInputTokens"), n("reasoningOutputTokens")
	return obj{
		"input":     max(0, n("inputTokens")-read-write),
		"output":    max(0, n("outputTokens")-thinking),
		"reasoning": thinking,
		"total":     n("totalTokens"),
		"cache":     obj{"read": read, "write": write},
	}
}

func codexFailure(e obj) obj {
	message := str(e["message"])
	if detail := str(e["additionalDetails"]); detail != "" && !strings.Contains(message, detail) {
		message = strings.TrimSpace(message + "\n" + detail)
	}
	if message == "" {
		message = "Codex가 이유를 알리지 않고 실행을 끝냈습니다."
	}
	kind, status := codexErrorKind(e["codexErrorInfo"])
	if kind == "unauthorized" {
		message += "\n" + codexSignIn
	}
	out := obj{"type": kind, "message": clippedText(message, 4096)}
	if status > 0 {
		out["statusCode"] = status
	}
	return out
}

// codexErrorInfo is a name, or a name with details below it.
func codexErrorKind(v any) (string, float64) {
	if name := str(v); name != "" {
		return name, 0
	}
	for name, detail := range object(v) {
		status, _ := object(detail)["httpStatusCode"].(float64)
		return name, status
	}
	return "codexError", 0
}

const codexPatchTool = "apply_patch"

func codexToolPart(typ string, raw obj, dir string, over map[string]string) obj {
	name, input := typ, obj{}
	state := obj{"status": "running"}
	switch str(raw["status"]) {
	case "completed":
		state["status"] = "completed"
	case "failed":
		state["status"] = "error"
	case "declined":
		state["status"], state["error"] = "error", "실행이 거부되었습니다."
	}
	failed := func(why string) {
		if state["status"] == "error" && str(state["error"]) == "" {
			state["error"] = why
		}
	}
	switch typ {
	case "commandExecution":
		name = "shell"
		input["command"] = codexCommand(str(raw["command"]), func(shell string) bool { return strings.HasSuffix(shell, "sh") })
		if cwd := str(raw["cwd"]); cwd != "" && cwd != dir {
			input["workdir"] = cwd
		}
		state["output"] = codexClip(str(raw["aggregatedOutput"]))
		code, exited := raw["exitCode"].(float64)
		if exited {
			state["metadata"] = obj{"exit": code}
			failed(fmt.Sprintf("종료 코드 %d", int(code)))
		}
		failed("명령이 실패했습니다.")
	case "fileChange":
		name = codexPatchTool
		codexChanges(rows(raw["changes"]), dir, over, input, state)
		failed("변경을 적용하지 못했습니다.")
	case "mcpToolCall":
		name = "mcp__" + str(raw["server"]) + "__" + str(raw["tool"])
		input = codexArguments(raw["arguments"])
		state["output"] = codexClip(codexContent(rows(object(raw["result"])["content"])))
		failed(cmp.Or(str(object(raw["error"])["message"]), str(state["output"]), "MCP 도구가 실패했습니다."))
	case "dynamicToolCall":
		name = str(raw["tool"])
		input = codexArguments(raw["arguments"])
		state["output"] = codexClip(codexContent(rows(raw["contentItems"])))
		failed("도구가 실패했습니다.")
	case "webSearch":
		name = "web_search"
		input["query"] = str(raw["query"])
		if action := object(raw["action"]); str(action["url"]) != "" {
			name, input = "web_fetch", obj{"url": str(action["url"])}
			if pattern := str(action["pattern"]); pattern != "" {
				input["pattern"] = pattern
			}
		}
		if found := rows(raw["results"]); len(found) > 0 {
			state["output"] = codexJSON(found)
		}
	case "imageView":
		name = "view"
		input["path"] = str(raw["path"])
	case "imageGeneration":
		name = "image_generation"
		input["prompt"] = str(raw["revisedPrompt"])
		if path := str(raw["savedPath"]); path != "" {
			state["output"] = path
		}
	case "collabAgentToolCall":
		name = map[string]string{"spawnAgent": "spawn_agent", "sendInput": "send_message", "sendMessage": "send_message", "wait": "wait_agent"}[str(raw["tool"])]
		if name == "" {
			name = str(raw["tool"])
		}
		if prompt := str(raw["prompt"]); prompt != "" {
			input["prompt"] = prompt
		}
		if model := str(raw["model"]); model != "" {
			input["model"] = model
		}
		var answers []string
		for _, v := range object(raw["agentsStates"]) {
			if text := str(object(v)["message"]); text != "" {
				answers = append(answers, text)
			}
		}
		slices.Sort(answers)
		state["output"] = codexClip(strings.Join(answers, "\n\n"))
		failed("보조 에이전트 도구가 실패했습니다.")
	case "subAgentActivity":
		name = map[string]string{"started": "spawn_agent", "interacted": "send_message", "interrupted": "interrupt_agent", "completed": "agent_finished"}[str(raw["kind"])]
		if name == "" {
			name = "subagent"
		}
		input["name"] = codexAgentName(str(raw["agentPath"]))
		if model := str(raw["model"]); model != "" {
			input["model"] = model
		}
	default:
		// A type this version of ez-code does not know: show what came.
		for k, v := range raw {
			switch k {
			case "id", "type", "status", "startedAtMs", "completedAtMs":
			default:
				if v != nil {
					input[k] = v
				}
			}
		}
		if text := codexJSON(input); len(text) > 4096 {
			input = obj{"value": clippedText(text, 4096)}
		}
		failed("도구가 실패했습니다.")
	}
	state["input"] = input
	return obj{"id": str(raw["id"]), "type": "tool", "name": name, "state": state}
}

func codexAgentName(path string) string {
	return cmp.Or(strings.TrimPrefix(path, "/root/"), path)
}

// codexCommand is the script a shell line runs, when that line is nothing but a
// known shell with one quoted script. Codex starts every command that way. Any
// other line stays as it is.
func codexCommand(line string, known func(shell string) bool) string {
	shell, rest, _ := strings.Cut(line, " ")
	flag, word, _ := strings.Cut(rest, " ")
	if !known(shell) || flag != "-lc" && flag != "-c" {
		return line
	}
	if script, ok := codexUnquote(word); ok {
		return script
	}
	return line
}

// codexUnquote undoes the quotes of one shell word. It gives up on whatever a
// shell would do more with than remove quotes: a variable, a command in
// backticks, a second word.
func codexUnquote(word string) (string, bool) {
	var out strings.Builder
	quote := byte(0)
	for i := 0; i < len(word); i++ {
		c := word[i]
		switch {
		case quote == '\'' && c != quote:
			out.WriteByte(c)
		case quote != 0 && c == quote:
			quote = 0
		case c == '\\':
			if i++; i == len(word) || word[i] == '\n' {
				return "", false
			}
			if quote != 0 && strings.IndexByte("\"\\$`", word[i]) < 0 {
				out.WriteByte(c)
			}
			out.WriteByte(word[i])
		case quote != 0:
			if c == '$' || c == '`' {
				return "", false
			}
			out.WriteByte(c)
		case c == '\'' || c == '"':
			quote = c
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("_@%+=:,./-", c) >= 0:
			out.WriteByte(c)
		default:
			return "", false
		}
	}
	return out.String(), quote == 0 && out.Len() > 0
}

// codexEdit is one path a change touches. A move has two.
type codexEdit struct{ what, path string }

const codexAdded, codexMoved, codexReplaces = "추가", "이동 대상", "덮어쓰기"

// codexEdits returns nothing when a path is missing or what is done to it is
// not known: a list with a gap must not look whole.
func codexEdits(changes []any) []codexEdit {
	names := map[string]string{"add": codexAdded, "delete": "삭제", "update": "수정"}
	var out []codexEdit
	for _, v := range changes {
		c := object(v)
		path, kind := str(c["path"]), object(c["kind"])
		what := names[str(kind["type"])]
		if path == "" || what == "" {
			return nil
		}
		out = append(out, codexEdit{what, path})
		if to := str(kind["move_path"]); to != "" && filepath.Clean(to) != filepath.Clean(path) {
			out = append(out, codexEdit{codexMoved, to})
		}
	}
	return out
}

// codexChanges shows a change as the unified diff and the list of files the
// web reads from other edit tools. For a new or a deleted file Codex sends the
// content alone. A long diff is cut; the files are all listed, with the lines
// counted before that.
func codexChanges(changes []any, dir string, over map[string]string, input, state obj) {
	var diff, heads strings.Builder
	var places, files []any
	for _, v := range changes {
		c := object(v)
		path, body := str(c["path"]), str(c["diff"])
		short := path
		if rel, err := filepath.Rel(dir, path); dir != "" && err == nil && filepath.IsLocal(rel) {
			short = rel
		}
		kind := object(c["kind"])
		moved := str(kind["move_path"])
		places = append(places, obj{"path": path})
		if moved != "" {
			places = append(places, obj{"path": moved})
		}
		if input["path"] == nil {
			input["path"] = path
		}
		room := diff.Len() <= codexOutputLimit
		old, file := "/dev/null", changedFile{Path: cmp.Or(moved, path), What: fileChanged}
		note := over[file.Path]
		if note != "" && room && (moved != "" || kind["type"] == "add") {
			fmt.Fprintf(&diff, "%s: %s\n", note, codexLine(cmp.Or(moved, short)))
			old = "a/" + short
		}
		switch str(kind["type"]) {
		case "add":
			if !strings.HasPrefix(note, codexReplaces) { // else the old lines are not known
				file.What = fileAdded
				file.count(len(textLines(body)), 0)
			}
			fmt.Fprintf(&heads, "*** Add File: %s\n", path)
			if room {
				fmt.Fprintf(&diff, "--- %s\n+++ b/%s\n%s", old, short, codexWhole(body, '+'))
			}
		case "delete":
			file.What = fileDeleted
			file.count(0, len(textLines(body)))
			fmt.Fprintf(&heads, "*** Delete File: %s\n", path)
			if room {
				fmt.Fprintf(&diff, "--- a/%s\n+++ /dev/null\n%s", short, codexWhole(body, '-'))
			}
		default:
			if whole := diffFiles("--- old\n+++ new\n" + body); len(whole) == 1 {
				file.Added, file.Deleted = whole[0].Added, whole[0].Deleted
			}
			fmt.Fprintf(&heads, "*** Update File: %s\n", path)
			target := short
			if moved != "" {
				fmt.Fprintf(&heads, "*** Move to: %s\n", moved)
				target = moved
			}
			if room {
				fmt.Fprintf(&diff, "--- a/%s\n+++ b/%s\n%s\n", short, target, strings.TrimSuffix(body, "\n"))
			}
		}
		files = append(files, file.native())
	}
	if len(places) > 1 {
		input["patchText"] = heads.String()
	}
	state["metadata"] = obj{"diff": clippedText(diff.String(), codexOutputLimit), "files": files, "locations": places, "truncated": diff.Len() > codexOutputLimit}
}

func codexWhole(body string, sign byte) string {
	if body == "" {
		return ""
	}
	lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	at := fmt.Sprintf("@@ -0,0 +1,%d @@\n", len(lines))
	if sign == '-' {
		at = fmt.Sprintf("@@ -1,%d +0,0 @@\n", len(lines))
	}
	var out strings.Builder
	out.WriteString(at)
	for _, line := range lines {
		out.WriteByte(sign)
		out.WriteString(line)
		out.WriteByte('\n')
		if out.Len() > codexOutputLimit {
			break
		}
	}
	return out.String()
}

func codexArguments(v any) obj {
	if m := object(v); m != nil {
		return m
	}
	if v == nil {
		return obj{}
	}
	return obj{"value": v}
}

func codexContent(content []any) string {
	var out []string
	for _, v := range content {
		c := object(v)
		if text := str(c["text"]); text != "" {
			out = append(out, text)
		} else if typ := str(c["type"]); typ != "" {
			out = append(out, "["+typ+"]")
		}
	}
	return strings.Join(out, "\n")
}

func codexJSON(v any) string { return codexClip(codexExact(v)) }

// codexExact is all of a value, with <, > and & as they are.
func codexExact(v any) string {
	var out strings.Builder
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	if e.Encode(v) != nil {
		return ""
	}
	return strings.TrimSuffix(out.String(), "\n")
}
