package ade

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// A transcript has one JSON entry on each line, and every entry of the
// conversation names the one before it: going back to an earlier message, or
// two programs on one chat, makes branches. The process reports the same
// entries with the same IDs before they are in the file. Both therefore go into
// one claudeLog, and a conversation keeps its message IDs whether it was
// watched live, read again during a run or loaded after a restart.
type claudeLine struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	UUID    string `json:"uuid"`
	Parent  string `json:"parentUuid"`
	Logical string `json:"logicalParentUuid"` // over a compaction
	Session string `json:"sessionId"`
	Asked   string `json:"requestSessionId"` // the chat a copied answer was made in

	Sidechain  bool   `json:"isSidechain"`
	ParentTool string `json:"parent_tool_use_id"`
	AgentID    string `json:"agent_id"`
	Meta       bool   `json:"isMeta"`
	Synthetic  bool   `json:"isSynthetic"`
	Summary    bool   `json:"isCompactSummary"`
	Origin     struct {
		Kind string `json:"kind"`
	} `json:"origin"`

	Timestamp string        `json:"timestamp"`
	Cwd       string        `json:"cwd"`
	Effort    string        `json:"effort"`
	Message   claudeMessage `json:"message"`
	Content   string        `json:"content"`
	Attached  struct {
		Type   string        `json:"type"`
		Mode   string        `json:"commandMode"`
		Source string        `json:"source_uuid"`
		Prompt claudeContent `json:"prompt"`
	} `json:"attachment"`

	// The transcript and the stream name these differently.
	Result       claudeDetail `json:"toolUseResult"`
	StreamResult claudeDetail `json:"tool_use_result"`
	Aborted      bool         `json:"isAbortedMidStream"`
	StreamAbort  bool         `json:"aborted"`
	Error        string       `json:"error"`
	Status       float64      `json:"apiErrorStatus"`
	StreamStatus float64      `json:"api_error_status"`

	Moved       string  `json:"relocatedCwd"`
	CustomTitle string  `json:"customTitle"`
	AITitle     string  `json:"aiTitle"`
	Spent       float64 `json:"totalCostUSD"`
}

type claudeMessage struct {
	ID      string        `json:"id"`
	Model   string        `json:"model"`
	Content claudeContent `json:"content"`
	Stop    string        `json:"stop_reason"`
	Usage   obj           `json:"usage"`
}

type claudeBlock struct {
	Type     string        `json:"type"`
	Text     string        `json:"text"`
	Thinking string        `json:"thinking"`
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Input    obj           `json:"input"`
	ToolUse  string        `json:"tool_use_id"`
	Content  claudeContent `json:"content"`
	Failed   bool          `json:"is_error"`
	Source   struct {
		Media string `json:"media_type"`
	} `json:"source"`
}

func (b *claudeBlock) tool() bool {
	return b.Type == "tool_use" || b.Type == "server_tool_use" || b.Type == "mcp_tool_use"
}

// claudeContent is text, or blocks.
type claudeContent []claudeBlock

func (c *claudeContent) UnmarshalJSON(raw []byte) error {
	*c = nil
	switch bytes.TrimSpace(raw)[0] {
	case '"':
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return err
		}
		*c = claudeContent{{Type: "text", Text: text}}
	case '[':
		var blocks []json.RawMessage
		if err := json.Unmarshal(raw, &blocks); err != nil {
			return err
		}
		for _, raw := range blocks {
			var b claudeBlock
			if claudeDecode(raw, &b) == nil {
				*c = append(*c, b)
			}
		}
	}
	return nil
}

func (c claudeContent) text() string {
	var out []string
	for _, b := range c {
		if b.Type == "text" && b.Text != "" {
			out = append(out, b.Text)
		}
	}
	return strings.Join(out, "\n")
}

// claudeDetail is what a tool gave besides the text for the model. Each tool
// has its own; these are the fields something is made of.
type claudeDetail struct {
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`

	BackgroundID string `json:"backgroundTaskId"`

	Type     string            `json:"type"`
	FilePath string            `json:"filePath"`
	Content  claudeContent     `json:"content"` // the text of a new file
	Patch    []claudePatchHunk `json:"structuredPatch"`

	Async   bool   `json:"isAsync"`
	AgentID string `json:"agentId"`

	Task struct {
		ID string `json:"id"`
	} `json:"task"`
	Success *bool `json:"success"`
	Tasks   []struct {
		ID      string `json:"id"`
		Subject string `json:"subject"`
		Status  string `json:"status"`
	} `json:"tasks"`
}

type claudePatchHunk struct {
	OldStart int      `json:"oldStart"`
	OldLines int      `json:"oldLines"`
	NewStart int      `json:"newStart"`
	NewLines int      `json:"newLines"`
	Lines    []string `json:"lines"`
}

// claudeDecode reads what fits. A field of a kind this version does not know
// says nothing against the others.
func claudeDecode(raw []byte, into any) error {
	err := json.Unmarshal(raw, into)
	if mismatch := (*json.UnmarshalTypeError)(nil); errors.As(err, &mismatch) {
		return nil
	}
	return err
}

type claudeKind int

const (
	claudeHiddenEntry claudeKind = iota
	claudeUser
	claudeAnswer
	claudeProgram  // Claude Code itself: what a command printed, a failure
	claudeShell    // a command the user ran in the terminal with "!"
	claudeShellOut // and what it printed
	claudeCompacted
	claudeSummary
	claudeStopped // the user interrupted what is before
	claudeReport  // the end of something in the background
)

type claudeEntry struct {
	id, parent string // the parent is only known from the transcript
	kind       claudeKind
	at         int64
	live       bool   // this adapter's process reported it
	filed      bool   // it is in the transcript
	message    string // the ID the message has for ez-code
	text       string
	files      []any
	parts      []claudePart
	model      string
	effort     string
	stop       string
	usage      obj
	failure    obj
	aborted    bool
}

// claudePart is a part of an answer: a thought, a text, or a tool.
type claudePart struct {
	kind string
	text string
	call *claudeCall
}

type claudeCall struct {
	id, name       string
	message        string // the answer that made it
	input          obj
	started, ended int64
	result         *claudeResult
	report         *claudeReported // of what went on in the background
}

type claudeResult struct {
	failed bool
	output string
	facts  obj          // what it says beside the text, under OpenCode's names
	detail claudeDetail // without the texts above
}

type claudeReported struct{ status, summary, text string }

type claudeLog struct {
	entries []*claudeEntry // of the transcript, in its order
	fresh   []*claudeEntry // reported by the process, not in the transcript yet
	byID    map[string]*claudeEntry
	said    map[string]*claudeEntry // the user's messages, by their public ID
	calls   map[string]*claudeCall
	usage   map[string]obj     // by answer, as its stream ended
	stops   map[string]string  // why an answer ended
	costs   map[string]float64 // by the last answer of a run
	draft   *claudeDraft
	tasks   map[string]*claudeTask // what goes on in the background
	title   string                 // set by the user in Claude Code
	aiTitle string
	spent   float64 // by all processes of the chat before this one
	origin  string  // the chat this one was copied from
	copied  int64   // when the last of the copied answers was made
	moved   string  // the folder Claude Code went on in, when it was moved
	loose   bool    // an entry follows one that is not here
}

// claudeDraft is the answer the model is writing. Its finished blocks are
// entries already.
type claudeDraft struct {
	message string
	model   string
	at      int64
	blocks  []*claudeBlock
}

func newClaudeLog() *claudeLog {
	return &claudeLog{byID: map[string]*claudeEntry{}, said: map[string]*claudeEntry{}, calls: map[string]*claudeCall{},
		usage: map[string]obj{}, stops: map[string]string{}, costs: map[string]float64{}, tasks: map[string]*claudeTask{}}
}

// ez-code gives a message its ID before it is sent. Claude Code wants a UUID,
// and keeps it, so the ID is written as one: version 8, which nobody else
// makes, with a mark. That way it needs no table to find it again.
const claudeMark = "ec0d"

func claudeUUID(public string) string {
	hex, ok := strings.CutPrefix(public, "msg_")
	if !ok || len(hex) != 26 || strings.Trim(hex, "0123456789abcdef") != "" {
		return ""
	}
	return hex[:8] + "-" + hex[8:12] + "-8" + hex[12:15] + "-8" + hex[15:18] + "-" + claudeMark + hex[18:]
}

// The button that summarizes a chat sends the command for it, which is no
// message of the user's as it is when they type it.
func claudeButton(uuid string) bool { return strings.HasSuffix(uuid, claudeMark) }

func claudePublic(uuid string) string {
	if len(uuid) == 36 && uuid[14] == '8' && uuid[19] == '8' && uuid[24:28] == claudeMark {
		return "msg_" + uuid[:8] + uuid[9:13] + uuid[15:18] + uuid[20:23] + uuid[28:]
	}
	return uuid
}

// Notes of Claude Code in the conversation, for the model.
const (
	claudeStop        = "[Request interrupted by user"
	claudeStoppedTool = "The user doesn't want to proceed with this tool use."
	claudeNoAnswer    = "No response requested."
	claudeModelSet    = "Set model to "
	claudeProgramID   = "<synthetic>" // the model of what the program itself says
)

// claudeTag is the text between <name> and </name>.
func claudeTag(text, name string) (string, bool) {
	_, rest, ok := strings.Cut(text, "<"+name+">")
	if !ok {
		return "", false
	}
	inner, _, closed := strings.Cut(rest, "</"+name+">")
	return strings.TrimSpace(inner), closed
}

// add takes an entry over, whichever of the two ways it came first. It returns
// it when it is new for the way it came.
func (l *claudeLog) add(line *claudeLine, live bool) *claudeEntry {
	switch line.Type {
	case "custom-title":
		l.title = line.CustomTitle
	case "ai-title":
		l.aiTitle = line.AITitle
	case "cost-state":
		l.spent = line.Spent
	case "relocated":
		l.moved = line.Moved
	}
	if line.UUID == "" || line.Sidechain || line.ParentTool != "" {
		return nil
	}
	parent := cmp.Or(line.Parent, line.Logical)
	if n := len(l.entries); n > 0 && (parent == "" && line.Type != "user" || parent != "" && l.byID[parent] == nil) {
		// Only a message begins another conversation. And what an entry names may
		// be a line that cannot be read: the ones before it are still there.
		l.loose = l.loose || parent != ""
		parent = l.entries[n-1].id
	}
	if known := l.byID[line.UUID]; known != nil {
		switch {
		case live && !known.live:
			known.live = true // the transcript was read before the pipe
			return known
		case !live && !known.filed:
			l.file(known, parent)
			l.settle(known, line)
		}
		return nil
	}
	if line.Asked != "" && line.Asked != line.Session {
		l.origin, l.copied = line.Asked, claudeTime(line.Timestamp)
	}
	e := &claudeEntry{id: line.UUID, live: live, at: claudeTime(line.Timestamp)}
	if e.at == 0 && live {
		e.at = time.Now().UnixMilli()
	}
	l.read(e, line)
	if old := l.said[e.message]; e.kind == claudeUser && old != nil && !old.filed {
		// A message that joined a running turn: known by its own ID, filed as an
		// attachment with another.
		old.id = e.id
		l.byID[e.id] = old
		if !live {
			l.file(old, parent)
		}
		return nil
	}
	if l.take(e); !live {
		l.file(e, parent)
	}
	return e
}

func (l *claudeLog) take(e *claudeEntry) {
	l.byID[e.id], l.fresh = e, append(l.fresh, e)
	if e.kind == claudeUser {
		l.said[e.message] = e
	}
}

// sent adds a message of the user's that the process has taken up. It does not
// repeat what it was sent, but may have filed it already.
func (l *claudeLog) sent(uuid, text string, files []any) {
	e := &claudeEntry{id: uuid, live: true, at: time.Now().UnixMilli()}
	e.say(uuid, text, files)
	if known := l.said[e.message]; known != nil {
		known.live = true
	} else if l.byID[uuid] == nil {
		l.take(e)
	}
}

// file puts an entry where the transcript has it.
func (l *claudeLog) file(e *claudeEntry, parent string) {
	if i := slices.Index(l.fresh, e); i >= 0 {
		l.fresh = slices.Delete(l.fresh, i, i+1)
	}
	e.filed, e.parent = true, parent
	l.entries = append(l.entries, e)
}

// back goes from the last entry to the first.
func (l *claudeLog) back(yield func(*claudeEntry) bool) {
	for _, list := range [][]*claudeEntry{l.fresh, l.entries} {
		for _, e := range slices.Backward(list) {
			if !yield(e) {
				return
			}
		}
	}
}

// say makes an entry a message of the user's.
func (e *claudeEntry) say(id, text string, files []any) {
	e.kind, e.message, e.text, e.files = claudeUser, claudePublic(id), text, files
	if text == claudeCompact && claudeButton(id) {
		e.kind = claudeHiddenEntry
	}
}

// settle adds what only the transcript says of an answer.
func (l *claudeLog) settle(e *claudeEntry, line *claudeLine) {
	if e.kind == claudeAnswer {
		e.effort = cmp.Or(line.Effort, e.effort)
		e.stop = cmp.Or(line.Message.Stop, e.stop)
		if line.Message.Usage != nil {
			e.usage = line.Message.Usage
		}
	}
}

func (l *claudeLog) read(e *claudeEntry, line *claudeLine) {
	switch line.Type {
	case "user":
		l.readUser(e, line)
	case "assistant":
		l.readAnswer(e, line)
	case "attachment":
		if line.Attached.Type != "queued_command" {
			return
		}
		text := line.Attached.Prompt.text()
		if line.Attached.Mode != "" && line.Attached.Mode != "prompt" {
			l.report(e, text)
			return
		}
		e.say(cmp.Or(line.Attached.Source, e.id), text, claudeFiles(e.id, line.Attached.Prompt))
	case "system":
		switch line.Subtype {
		case "compact_boundary":
			e.kind = claudeCompacted
		case "local_command":
			if name, ok := claudeTag(line.Content, "command-name"); ok {
				e.say(e.id, claudeCommandText(name, line.Content), nil)
				return
			}
			l.printed(e, line.Content)
		}
	}
}

func claudeCommandText(name, text string) string {
	args, _ := claudeTag(text, "command-args")
	return strings.TrimSpace("/" + strings.TrimPrefix(name, "/") + " " + args)
}

// printed is the output of a command of Claude Code itself.
func (l *claudeLog) printed(e *claudeEntry, text string) {
	for _, tag := range []string{"local-command-stdout", "local-command-stderr"} {
		if out, ok := claudeTag(text, tag); ok {
			text = out
			break
		}
	}
	text = strings.TrimSpace(terminalText(text))
	if text != "" && !strings.HasPrefix(text, "Compacted") && !strings.HasPrefix(text, claudeModelSet) {
		e.kind, e.text = claudeProgram, claudeClip(text)
	}
}

func (l *claudeLog) report(e *claudeEntry, text string) {
	call, ok := claudeTag(text, "tool-use-id")
	if !ok {
		return
	}
	e.kind = claudeReport
	status, _ := claudeTag(text, "status")
	summary, _ := claudeTag(text, "summary")
	result, _ := claudeTag(text, "result")
	if c := l.calls[call]; c != nil {
		c.report = &claudeReported{status, summary, claudeClip(result)}
	}
}

func (l *claudeLog) readUser(e *claudeEntry, line *claudeLine) {
	content := line.Message.Content
	for _, b := range content {
		if b.Type != "tool_result" {
			continue
		}
		if c := l.calls[b.ToolUse]; c != nil && c.result == nil {
			detail := line.Result
			if line.StreamResult.set() {
				detail = line.StreamResult
			}
			c.ended = max(e.at, c.started)
			c.result = claudeOutcome(c, b, detail)
		}
	}
	text := content.text()
	summary := line.Summary
	if n := len(l.fresh); n > 0 && line.Synthetic && l.fresh[n-1].kind == claudeCompacted {
		summary = true // the stream does not mark it
	}
	name, command := claudeTag(text, "command-name")
	switch {
	case claudePublic(e.id) != e.id:
		e.say(e.id, text, claudeFiles(e.id, content)) // whatever it looks like
	case strings.HasPrefix(text, claudeStop):
		e.kind = claudeStopped
	case summary:
		e.kind, e.text = claudeSummary, text
	case line.Origin.Kind == "task-notification" || strings.HasPrefix(text, "<task-notification>"):
		l.report(e, text)
	case line.Origin.Kind == "peer":
		if from, inner, ok := claudePeer(text); ok {
			text = "다른 Claude Code 대화 ‘" + from + "’에서 온 메시지입니다. 사용자가 보낸 것이 아닙니다.\n\n" + inner
		}
		e.kind, e.text = claudeProgram, claudeClip(text)
	case line.Meta || line.Synthetic:
	case command && name == "/model":
		// Claude Code notes every change of the model this way, those made here
		// too.
	case strings.HasPrefix(text, "<local-command-std"):
		l.printed(e, text)
	case strings.HasPrefix(text, "<bash-input>"):
		e.kind = claudeShell
		e.text, _ = claudeTag(text, "bash-input")
	case strings.HasPrefix(text, "<bash-stdout>"), strings.HasPrefix(text, "<bash-stderr>"):
		out, _ := claudeTag(text, "bash-stdout")
		failed, _ := claudeTag(text, "bash-stderr")
		e.kind, e.text = claudeShellOut, claudeClip(strings.TrimSpace(out+"\n"+failed))
	default:
		files := claudeFiles(e.id, content)
		if text == "" && len(files) == 0 {
			return
		}
		if command && strings.HasPrefix(text, "<command-") {
			text = claudeCommandText(name, text)
		}
		e.say(e.id, text, files)
	}
}

// claudePeer is a message from another chat and the name of that.
func claudePeer(text string) (from, inner string, ok bool) {
	_, rest, begun := strings.Cut(text, "<cross-session-message")
	head, rest, headed := strings.Cut(rest, ">")
	end := strings.LastIndex(rest, "</cross-session-message>")
	if !begun || !headed || end < 0 {
		return "", "", false
	}
	if _, name, named := strings.Cut(head, ` from-name="`); named {
		from, _, _ = strings.Cut(name, `"`)
	}
	return cmp.Or(clippedText(terminalText(from), 120), "이름 없음"), strings.TrimSpace(rest[:end]), true
}

func claudeFiles(id string, content claudeContent) (files []any) {
	for i, b := range content {
		if b.Type == "image" || b.Type == "document" {
			kind := "image"
			if b.Type == "document" {
				kind = "file"
			}
			files = append(files, obj{"type": kind, "id": fmt.Sprintf("%s-file-%d", id, i), "name": b.Type, "mime": b.Source.Media})
		}
	}
	return files
}

func (l *claudeLog) readAnswer(e *claudeEntry, line *claudeLine) {
	m := line.Message
	if m.Model == claudeProgramID {
		// Its message ID is another in the stream than in the transcript.
		text := strings.TrimSpace(m.Content.text())
		switch {
		case line.Error != "":
			e.kind, e.failure = claudeProgram, claudeFailure(line.Error, text, max(line.Status, line.StreamStatus))
		case text != "" && text != claudeNoAnswer:
			l.printed(e, text)
		}
		return
	}
	if m.ID == "" {
		return
	}
	e.kind, e.message, e.model, e.effort = claudeAnswer, m.ID, m.Model, line.Effort
	e.stop, e.usage, e.aborted = m.Stop, m.Usage, line.Aborted || line.StreamAbort
	for _, b := range m.Content {
		switch b.Type {
		case "text":
			e.parts = append(e.parts, claudePart{kind: "text", text: b.Text})
		case "thinking":
			e.parts = append(e.parts, claudePart{kind: "reasoning", text: b.Thinking})
		case "redacted_thinking":
			e.parts = append(e.parts, claudePart{kind: "reasoning"})
		case "tool_use", "server_tool_use", "mcp_tool_use":
			call := &claudeCall{id: b.ID, name: b.Name, message: m.ID, input: claudeInput(b.Input), started: e.at}
			l.calls[b.ID] = call
			e.parts = append(e.parts, claudePart{kind: "tool", call: call})
		default:
			// The result of a tool that ran at the model's side, or something new.
			if c := l.calls[b.ToolUse]; c != nil && c.result == nil {
				c.ended, c.result = e.at, claudeOutcome(c, b, claudeDetail{})
			} else if b.Type != "" {
				raw, _ := json.Marshal(b.Input)
				e.parts = append(e.parts, claudePart{kind: "text", text: strings.TrimSpace("[" + b.Type + "] " + b.Text + string(raw))})
			}
		}
	}
	if d := l.draft; d != nil && d.message == m.ID {
		// What was being written is written.
		d.blocks = d.blocks[min(len(m.Content), len(d.blocks)):]
	}
}

// Names of the web for what the tools call otherwise.
var claudeInputNames = map[string]string{"file_path": "filePath", "notebook_path": "filePath", "old_string": "oldString", "new_string": "newString", "replace_all": "replaceAll"}

func claudeInput(input obj) obj {
	out := obj{}
	for key, v := range input {
		if text, ok := v.(string); ok {
			v = claudeClip(text)
		}
		out[cmp.Or(claudeInputNames[key], key)] = v
	}
	return out
}

func (d *claudeDetail) set() bool {
	return d.Stdout != "" || d.Stderr != "" || d.BackgroundID != "" || d.FilePath != "" || d.AgentID != "" || d.Task.ID != "" ||
		d.Success != nil || len(d.Tasks) > 0
}

func claudeOutcome(c *claudeCall, b claudeBlock, d claudeDetail) *claudeResult {
	r := &claudeResult{failed: b.Failed, output: b.Content.text()}
	if r.failed && strings.HasPrefix(r.output, claudeStoppedTool) {
		r.output = "Tool execution interrupted" // as the web knows it
	}
	if m := claudeExit.FindStringSubmatch(r.output); m != nil && r.failed && c.name == "Bash" {
		code, _ := strconv.Atoi(m[1])
		r.facts = obj{"exit": float64(code)}
	}
	if !r.failed {
		if d.BackgroundID == "" && (d.Stdout != "" || d.Stderr != "") {
			// Of a long output the model gets only the start.
			r.output = strings.TrimRight(d.Stdout, "\n")
			if d.Stderr != "" {
				r.output = strings.TrimLeft(r.output+"\n"+d.Stderr, "\n")
			}
		}
		if d.FilePath != "" {
			diff, file := claudeDiff(d)
			r.facts = obj{"diff": diff, "files": []any{file.native()}}
		}
	}
	for _, part := range b.Content {
		if part.Type == "image" {
			r.output = strings.TrimSpace(r.output + "\n[이미지 " + part.Source.Media + "]")
		}
	}
	r.output = claudeClip(terminalText(r.output))
	d.Stdout, d.Stderr, d.Content, d.Patch = "", "", nil, nil
	r.detail = d
	return r
}

// The first line of what a command that failed says.
var claudeExit = regexp.MustCompile(`^Exit code (\d+)(?:\n|$)`)

// claudeDiff is the change of a file as a unified diff, and the file with its
// lines counted. A long diff is cut, the count is not.
func claudeDiff(d claudeDetail) (string, changedFile) {
	var out strings.Builder
	before, file := "a/"+strings.TrimPrefix(d.FilePath, "/"), changedFile{Path: d.FilePath, What: fileChanged}
	patch := d.Patch
	if d.Type == "create" && len(patch) == 0 {
		before, file.What = "/dev/null", fileAdded
		lines := textLines(d.Content.text())
		file.count(len(lines), 0)
		if len(lines) > 0 {
			patch = []claudePatchHunk{{NewStart: 1, NewLines: len(lines)}}
			for _, line := range lines {
				patch[0].Lines = append(patch[0].Lines, "+"+line)
			}
		}
	}
	if len(patch) == 0 {
		return "", file
	}
	added, deleted := 0, 0
	fmt.Fprintf(&out, "--- %s\n+++ b/%s\n", before, strings.TrimPrefix(d.FilePath, "/"))
	for _, h := range patch {
		if out.Len() <= claudeOutputLimit {
			fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n", h.OldStart, h.OldLines, h.NewStart, h.NewLines)
		}
		for _, line := range h.Lines {
			if strings.HasPrefix(line, "+") {
				added++
			} else if strings.HasPrefix(line, "-") {
				deleted++
			}
			if out.Len() <= claudeOutputLimit {
				out.WriteString(line + "\n")
			}
		}
	}
	file.count(added, deleted)
	return out.String(), file
}

// claudeChange is the change to a file that a call asks for. It is made of the
// input alone and does not say where in the file. Claude Code tells more once
// the change is made, but the user has to judge it before.
func claudeChange(tool string, input obj) string {
	before, after := str(input["oldString"]), str(input["newString"])
	if tool == "Write" {
		before, after = "", str(input["content"])
	}
	var out strings.Builder
	path := strings.TrimPrefix(str(input["filePath"]), "/")
	fmt.Fprintf(&out, "--- a/%s\n+++ b/%s\n", path, path)
	for line := range strings.Lines(before) {
		out.WriteString("-" + strings.TrimSuffix(line, "\n") + "\n")
	}
	for line := range strings.Lines(after) {
		out.WriteString("+" + strings.TrimSuffix(line, "\n") + "\n")
	}
	return out.String()
}

// The conversation shows the start and the end of a long output.
const claudeOutputLimit = 32 << 10

func claudeClip(s string) string {
	if len(s) <= claudeOutputLimit {
		return s
	}
	half := claudeOutputLimit/2 - 64
	head := strings.TrimSuffix(clippedText(s, half), "…")
	tail := strings.ToValidUTF8(s[len(s)-half:], "")
	return fmt.Sprintf("%s\n… %d바이트 생략 …\n%s", head, len(s)-len(head)-len(tail), tail)
}

func claudeTime(stamp string) int64 {
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return 0
	}
	return at.UnixMilli()
}

func claudeFailure(kind, text string, status float64) obj {
	text = cmp.Or(text, claudeReasons[kind], "Claude Code가 이유를 알리지 않고 실행을 끝냈습니다.")
	if kind == "authentication_failed" {
		text += "\n터미널의 Claude Code에서 다시 로그인하세요."
	}
	out := obj{"type": kind, "message": clippedText(text, 4096)}
	if status > 0 {
		out["statusCode"] = status
	}
	return out
}

// branch is the conversation as Claude Code continues it: from the entry
// written last back to the first, and what has been reported since. The parts of
// one answer and the results of tools that ran side by side hang beside that
// line; an answer belongs to it as a whole, and results are found by their call.
func (l *claudeLog) branch() []*claudeEntry {
	on, answers := map[*claudeEntry]bool{}, map[string]bool{}
	if n := len(l.entries); n > 0 {
		for e := l.entries[n-1]; e != nil && !on[e]; e = l.byID[e.parent] {
			on[e] = true
			if e.kind == claudeAnswer {
				answers[e.message] = true
			}
		}
	}
	out := make([]*claudeEntry, 0, len(on))
	for _, e := range l.entries {
		if on[e] || e.kind == claudeAnswer && answers[e.message] {
			out = append(out, e)
		}
	}
	return append(out, l.fresh...)
}

// messages is the whole conversation, oldest first. since is when the process
// started that works on it now, or 0: what an earlier one left unfinished stays
// so.
func (l *claudeLog) messages(since int64) []obj {
	out, running := []obj{}, since > 0
	user, shell := "", -1
	answers := map[string]int{}
	last := -1 // the last answer
	// When the model was last given something to go on. An answer is filed when
	// some of it is there, and counted from then its first word would always
	// have come at once.
	asked := int64(0)
	open := func(id string, at int64) int {
		began := at
		if asked > 0 && asked < at {
			began = asked
		}
		m := obj{"id": id, "type": "assistant", "text": "", "content": []any{}, "time": obj{"created": float64(began), "completed": float64(at)}}
		if user != "" {
			m["parentID"] = user
		}
		out = append(out, m)
		last = len(out) - 1
		return last
	}
	for _, e := range l.branch() {
		clock := obj{"created": float64(e.at)}
		switch e.kind {
		case claudeUser:
			user, asked = e.message, max(asked, e.at)
			m := obj{"id": user, "type": "user", "text": e.text, "time": clock}
			if len(e.files) > 0 {
				m["content"] = e.files
			}
			out = append(out, m)
			if n := len(out) - 2; n >= 0 && out[n]["type"] == "compaction" && strings.HasPrefix(e.text, claudeCompact) {
				out[n], out[n+1] = m, out[n] // filed after what it asked for
			}
		case claudeAnswer:
			i, ok := answers[e.message]
			if !ok {
				i = open(e.message, e.at)
				answers[e.message] = i
			}
			l.answer(out[i], e, since)
			done, _ := object(out[i]["time"])["completed"].(float64)
			asked = max(asked, int64(done))
		case claudeProgram:
			m := out[open(e.id, e.at)]
			if e.failure != nil {
				m["error"], m["finish"] = e.failure, "error"
			} else {
				m["content"], m["finish"] = []any{obj{"id": e.id + "-0", "type": "text", "text": e.text}}, "stop"
			}
		case claudeStopped:
			if last >= 0 && str(out[last]["parentID"]) == user {
				out[last]["error"] = obj{"type": "aborted", "message": "Step interrupted"}
				delete(out[last], "finish")
			}
		case claudeShell:
			shell = len(out)
			out = append(out, obj{"id": e.id, "type": "shell", "command": e.text, "output": "", "status": "completed", "time": clock})
		case claudeShellOut:
			if shell >= 0 {
				out[shell]["output"], shell = e.text, -1
			}
		case claudeCompacted:
			clock["completed"], asked = clock["created"], max(asked, e.at)
			out = append(out, obj{"id": e.id, "type": "compaction", "status": "completed", "summary": "", "time": clock})
		case claudeSummary:
			for i := len(out) - 1; i >= 0; i-- {
				if out[i]["type"] == "compaction" {
					out[i]["summary"] = e.text
					break
				}
			}
		}
	}
	if d := l.draft; d != nil && running {
		i, ok := answers[d.message]
		if !ok {
			i = open(d.message, d.at)
			out[i]["model"] = obj{"providerID": claudeProvider, "id": d.model}
		}
		content := out[i]["content"].([]any)
		for _, b := range d.blocks {
			part := obj{"id": fmt.Sprintf("%s-%d", d.message, len(content)), "type": "text", "text": b.Text}
			if b.tool() {
				part = obj{"id": b.ID, "type": "tool", "name": b.Name, "state": obj{"status": "streaming", "input": obj{}, "time": obj{"start": float64(d.at)}}}
			} else if b.Type != "text" {
				if b.Thinking == "" {
					continue // as in a finished answer
				}
				part["type"], part["text"] = "reasoning", b.Thinking
			}
			content = append(content, part)
		}
		out[i]["content"] = content
		last = i
	}
	if running && last >= 0 && out[last]["error"] == nil && str(out[last]["parentID"]) == user {
		// More of it may come.
		out[last]["time"] = obj{"created": object(out[last]["time"])["created"]}
	}
	return out
}

func (l *claudeLog) answer(m obj, e *claudeEntry, since int64) {
	content := m["content"].([]any)
	ended := float64(e.at)
	for _, p := range e.parts {
		if p.call != nil {
			content = append(content, l.tool(p.call, since))
			ended = max(ended, float64(p.call.ended))
			continue
		}
		if p.text != "" || p.kind == "text" {
			content = append(content, obj{"id": fmt.Sprintf("%s-%d", e.message, len(content)), "type": p.kind, "text": p.text})
		}
	}
	m["content"] = content
	clock := object(m["time"])
	done, _ := clock["completed"].(float64)
	clock["completed"] = max(done, ended)
	if m["model"] == nil {
		model := obj{"providerID": claudeProvider, "id": e.model}
		if e.effort != "" {
			model["variant"] = e.effort
		}
		m["model"] = model
	}
	if usage := l.usage[e.message]; usage != nil {
		m["tokens"] = claudeTokens(usage)
	} else if e.usage != nil {
		m["tokens"] = claudeTokens(e.usage)
	}
	if cost, ok := l.costs[e.message]; ok {
		m["cost"] = cost
	}
	switch stop := cmp.Or(e.stop, l.stops[e.message]); stop {
	case "":
	case "end_turn", "stop_sequence":
		m["finish"] = "stop"
	case "tool_use":
		m["finish"] = "tool-calls"
	case "max_tokens":
		m["finish"] = "length"
	case "refusal":
		m["finish"] = "content-filter"
	default:
		m["finish"] = stop
	}
	if e.aborted {
		m["error"] = obj{"type": "aborted", "message": "Step interrupted"}
	}
}

func claudeTokens(use obj) obj {
	n := func(key string) float64 { v, _ := use[key].(float64); return v }
	thinking, _ := object(use["output_tokens_details"])["thinking_tokens"].(float64)
	return obj{
		"input":     n("input_tokens"),
		"output":    max(0, n("output_tokens")-thinking),
		"reasoning": thinking,
		"cache":     obj{"read": n("cache_read_input_tokens"), "write": n("cache_creation_input_tokens")},
	}
}

// tool is a call as it stands now (see messages).
func (l *claudeLog) tool(c *claudeCall, since int64) obj {
	running := since > 0 && c.started >= since
	state := obj{"status": "completed", "input": c.input}
	clock := obj{"start": float64(c.started)}
	if c.ended > 0 {
		clock["end"] = float64(c.ended)
	}
	state["time"] = clock
	switch r := c.result; {
	case r == nil && running:
		state["status"] = "running"
		if c.name == "Write" || c.name == "Edit" {
			state["metadata"] = obj{"diff": claudeChange(c.name, c.input)}
		}
	case r == nil:
		state["status"], state["error"] = "error", "Tool execution interrupted"
	default:
		state["output"] = r.output
		if r.failed {
			state["status"], state["error"] = "error", cmp.Or(r.output, "도구가 실패했습니다.")
			delete(state, "output")
		}
		if r.facts != nil {
			state["metadata"] = maps.Clone(r.facts)
		}
		l.background(c, state, running)
	}
	return obj{"id": c.id, "type": "tool", "name": c.name, "state": state}
}

// background follows a call whose result only says that it goes on: a command
// or a sub-agent. The call of a sub-agent runs as long as that works.
func (l *claudeLog) background(c *claudeCall, state obj, running bool) {
	id := cmp.Or(c.result.detail.BackgroundID, c.result.detail.AgentID)
	if id == "" || c.result.failed {
		return
	}
	agent := c.result.detail.AgentID != ""
	switch task := l.tasks[id]; {
	case c.report != nil:
		if text := cmp.Or(c.report.text, c.report.summary); text != "" {
			if agent {
				state["output"] = text
			} else {
				state["output"] = str(state["output"]) + "\n" + text
			}
		}
		if agent && c.report.status != "completed" {
			state["status"], state["error"] = "error", cmp.Or(c.report.summary, "보조 에이전트가 끝나지 못했습니다.")
		}
	case !agent || !c.result.detail.Async:
	case task != nil && task.running() || task == nil && running:
		state["status"] = "running"
		delete(object(state["time"]), "end")
	case task == nil:
		state["status"], state["error"] = "error", "보조 에이전트가 끝나기 전에 Claude Code가 종료되었습니다."
	}
}

// lastAnswer is the answer the conversation ends with, for its costs.
func (l *claudeLog) lastAnswer() *claudeEntry {
	for e := range l.back {
		if e.kind == claudeAnswer {
			return e
		}
	}
	return nil
}

// end is the last answer, for a copy that is to stop there whatever comes
// after it. It has to be a finished one that Claude Code can still name.
func (l *claudeLog) end() string {
	for e := range l.back {
		switch e.kind {
		case claudeAnswer:
			if e.filed && !slices.ContainsFunc(e.parts, func(p claudePart) bool { return p.call != nil }) {
				return e.id
			}
			return ""
		case claudeUser, claudeCompacted, claudeSummary:
			return ""
		}
	}
	return ""
}

// context is what the last answer had before it and added, and its model. After
// a compaction nobody knows until the next answer.
func (l *claudeLog) context() (used float64, model string) {
	for _, e := range slices.Backward(l.branch()) {
		if e.kind == claudeCompacted {
			return 0, model
		}
		if e.kind != claudeAnswer {
			continue
		}
		for _, use := range []obj{l.usage[e.message], e.usage} {
			for _, key := range []string{"input_tokens", "cache_read_input_tokens", "cache_creation_input_tokens", "output_tokens"} {
				n, _ := use[key].(float64)
				used += n
			}
			if used > 0 {
				return used, e.model
			}
		}
	}
	return 0, ""
}

// cached sums up what the answers took from the cache, and counts how often the
// conversation was summarized. An answer after another that finds nothing in the
// cache is a miss.
func (l *claudeLog) cached() (compactions int, cache obj) {
	var all, last [3]float64
	misses, seen := 0, map[string]bool{}
	for _, e := range l.branch() {
		if e.kind == claudeCompacted {
			compactions++
		}
		if e.kind != claudeAnswer || seen[e.message] {
			continue
		}
		seen[e.message] = true
		use := l.usage[e.message]
		if use == nil {
			use = e.usage
		}
		for i, key := range []string{"input_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"} {
			last[i], _ = use[key].(float64)
			all[i] += last[i]
		}
		if len(seen) > 1 && last[1] == 0 {
			misses++
		}
	}
	view := func(n [3]float64) obj { return obj{"input": n[0], "cacheRead": n[1], "cacheWrite": n[2]} }
	return compactions, obj{"last": view(last), "session": view(all), "misses": misses}
}

// plan is the task list after all its changes, in the order the tasks were
// made. Older versions, and those with the setting, write the whole list at once.
func (l *claudeLog) plan() []any {
	type step struct{ id, text, status string }
	var steps []step
	at := func(id string) int { return slices.IndexFunc(steps, func(s step) bool { return s.id == id }) }
	for _, e := range l.branch() {
		for _, p := range e.parts {
			c := p.call
			if c == nil || c.result == nil || c.result.failed {
				continue
			}
			d := c.result.detail
			switch c.name {
			case "TodoWrite":
				steps = nil
				for _, v := range rows(c.input["todos"]) {
					todo := object(v)
					steps = append(steps, step{text: str(todo["content"]), status: str(todo["status"])})
				}
			case "TaskCreate":
				if d.Task.ID != "" && at(d.Task.ID) < 0 {
					steps = append(steps, step{d.Task.ID, str(c.input["subject"]), "pending"})
				}
			case "TaskUpdate":
				i := at(str(c.input["taskId"]))
				if i < 0 || d.Success != nil && !*d.Success {
					continue
				}
				if status := str(c.input["status"]); status == "deleted" {
					steps = slices.Delete(steps, i, i+1)
				} else {
					steps[i].status = cmp.Or(status, steps[i].status)
					steps[i].text = cmp.Or(str(c.input["subject"]), steps[i].text)
				}
			case "TaskList":
				// What a sub-agent or another program added is only seen here.
				for _, t := range d.Tasks {
					if i := at(t.ID); i >= 0 {
						steps[i].text, steps[i].status = t.Subject, t.Status
					} else {
						steps = append(steps, step{t.ID, t.Subject, t.Status})
					}
				}
			}
		}
	}
	entries := []any{}
	for _, s := range steps {
		entries = append(entries, obj{"content": s.text, "status": s.status})
	}
	return entries
}

// claudePlans are the tools that change the task list.
var claudePlans = []string{"TodoWrite", "TaskCreate", "TaskUpdate", "TaskList"}

// A line can hold a whole image or file. One that is longer than this is not a
// message any more.
const claudeLineLimit = 64 << 20

// claudeReadLine is the next line without its end. whole is false for the rest
// of a file whose last line is not finished.
func claudeReadLine(r *bufio.Reader) (line []byte, size int64, whole bool, err error) {
	for {
		part, err := r.ReadSlice('\n')
		if size += int64(len(part)); size <= claudeLineLimit {
			line = append(line, part...)
		} else {
			line = nil // forget it, but find its end
		}
		if err != bufio.ErrBufferFull {
			return bytes.TrimSpace(line), size, err == nil, err
		}
	}
}

// claudeReader follows a transcript while it grows.
type claudeReader struct {
	info os.FileInfo
	at   int64 // the end of the last whole line that was read
}

// next gives the entries written since the last time. again means that it is
// another file than before, read from its start.
func (r *claudeReader) next(path string) (lines []*claudeLine, again bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			again = r.at > 0
			*r = claudeReader{}
			return nil, again, nil
		}
		return nil, false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, errors.New("not a transcript")
	}
	if r.info != nil && !os.SameFile(r.info, info) || info.Size() < r.at {
		again = r.at > 0
		r.at = 0
	}
	r.info = info
	if info.Size() == r.at {
		return nil, again, nil
	}
	if _, err = f.Seek(r.at, io.SeekStart); err != nil {
		return nil, again, err
	}
	in := bufio.NewReaderSize(f, 256<<10)
	for {
		raw, size, whole, err := claudeReadLine(in)
		if !whole {
			if err == io.EOF {
				err = nil // the rest is still being written, or never will be
			}
			return lines, again, err
		}
		r.at += size
		var line claudeLine
		if len(raw) > 0 && claudeDecode(raw, &line) == nil {
			lines = append(lines, &line)
		}
	}
}

// claudeFile is what the list of chats shows of a transcript.
type claudeFile struct {
	size             int64
	modified         time.Time
	dir              string // where the chat was started; empty for what is no chat
	title, model     string
	forked           string // the chat it was copied from
	created, updated int64
}

// claudeEnd reads the whole lines from a place in a file on. That need not be
// the beginning of one.
func claudeEnd(f io.ReaderAt, start, size int64, take func([]byte)) {
	from := max(start-1, 0)
	in := bufio.NewReaderSize(io.NewSectionReader(f, from, size-from), 256<<10)
	if start > 0 {
		_, _, _, _ = claudeReadLine(in)
	}
	for {
		raw, _, whole, _ := claudeReadLine(in)
		if !whole {
			return
		}
		take(raw)
	}
}

// claudeLatest is the end of a conversation, with this many answers in it when
// it has them: as much of the file is read as that takes, and nothing kept.
func claudeLatest(path string, answers int, costs map[string]float64) ([]obj, error) {
	return claudeLatestBy(claudePeek, path, answers, costs)
}

func claudeLatestBy(step int64, path string, answers int, costs map[string]float64) ([]obj, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, cmp.Or(err, errors.New("not a transcript"))
	}
	for size := step; ; size *= 4 {
		log, start := newClaudeLog(), max(info.Size()-size, 0)
		log.costs = maps.Clone(costs)
		claudeEnd(f, start, info.Size(), func(raw []byte) {
			var line claudeLine
			if len(raw) > 0 && claudeDecode(raw, &line) == nil {
				log.add(&line, false)
			}
		})
		items := log.messages(0)
		if start == 0 {
			return items, nil
		}
		// An answer is whole when the message it answers is there. And where all
		// follow one another, what came before does not change which of them are
		// the conversation.
		for i, left := len(items)-1, answers; i >= 0 && !log.loose; i-- {
			if items[i]["type"] == "assistant" {
				left--
			} else if items[i]["type"] == "user" && left <= 0 {
				return items[i:], nil
			}
		}
	}
}

// The start of a file has its folder and the first message, its end the title
// and the last answer. Claude Code makes its own list the same way.
const (
	claudePeek = 64 << 10
	// A long line, or many that are no message, can be behind the last answer.
	claudePeekMost = 16 << 20
)

// claudeSummarize looks a file through that has changed since known.
func claudeSummarize(path string, info os.FileInfo, known claudeFile) (claudeFile, error) {
	out := claudeFile{size: info.Size(), modified: info.ModTime()}
	f, err := os.Open(path)
	if err != nil {
		return out, err
	}
	defer f.Close()
	log := newClaudeLog()
	first, chat, found, copied := "", false, false, false
	take := func(raw []byte) {
		var line claudeLine
		if len(raw) == 0 || claudeDecode(raw, &line) != nil {
			return
		}
		if line.Sidechain {
			return
		}
		out.dir = cmp.Or(out.dir, line.Cwd)
		if line.Type == "assistant" {
			copied = line.Asked != "" && line.Asked != line.Session
		}
		// The first stamp is that of the file. The messages of a copy are older.
		out.created = cmp.Or(out.created, claudeTime(line.Timestamp))
		e := log.add(&line, false)
		if e == nil || e.kind == claudeHiddenEntry {
			return
		}
		chat, found = true, true
		out.updated = max(out.updated, e.at)
		if first == "" && e.kind == claudeUser {
			first = claudeTitle(e.text)
		}
		if e.kind == claudeAnswer {
			out.model = e.model
		}
	}
	// A first message with a picture is longer than the usual start. And a copy
	// begins after all it was made from: usage is not to count that again.
	in := bufio.NewReaderSize(f, claudePeek)
	read := int64(0)
	for read < claudePeek || copied || read < claudePeekMost && (first == "" || out.dir == "") {
		raw, size, whole, _ := claudeReadLine(in)
		read += size
		if !whole {
			break
		}
		take(raw)
	}
	if read < info.Size() {
		found = false
		for size := int64(claudePeek); !found; size *= 4 {
			start := max(read, info.Size()-size)
			if claudeEnd(f, start, info.Size(), take); start == read || size >= claudePeekMost {
				break
			}
		}
		if !found && known.updated > 0 {
			out.updated, out.model = max(out.updated, known.updated), cmp.Or(known.model, out.model)
		}
	}
	if !chat {
		out.dir = ""
	}
	if out.updated == 0 {
		out.updated = out.modified.UnixMilli()
	}
	if log.origin != "" {
		out.forked, out.created = log.origin, max(out.created, log.copied+1)
	}
	out.title = cmp.Or(claudeTitle(log.title), claudeTitle(log.aiTitle), first)
	return out, nil
}

// claudeTitle is the first line of a text.
func claudeTitle(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(terminalText(text)), "\n")
	return clippedText(strings.TrimSpace(line), 120)
}

// claudeProjectName is the folder below projects/ for a working directory. The
// name loses information, so every file is asked for its own directory. A long
// one is cut and gets a suffix.
func claudeProjectName(dir string) (name string, long bool) {
	var out strings.Builder
	for _, r := range dir {
		switch {
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9':
			out.WriteRune(r)
		default:
			// Claude Code counts as JavaScript does: some letters are two.
			out.WriteString(strings.Repeat("-", max(1, utf16.RuneLen(r))))
		}
	}
	if name = out.String(); len(name) > 200 {
		return name[:200], true
	}
	return name, false
}

func claudeIsChatID(id string) bool {
	if len(id) != 36 || strings.Trim(id, "0123456789abcdef-") != "" {
		return false
	}
	for _, i := range []int{8, 13, 18, 23} {
		if id[i] != '-' {
			return false
		}
	}
	return true
}

// transcripts are the files that can be chats of a folder, by their chat ID.
func (a *claudeAdapter) transcripts(dir string) (map[string]string, error) {
	root := filepath.Join(a.folder, "projects")
	folders := []string{}
	for _, dir := range slices.Compact([]string{resolveExistingPath(dir), dir}) {
		name, long := claudeProjectName(dir)
		if !long {
			folders = append(folders, filepath.Join(root, name))
			continue
		}
		found, _ := os.ReadDir(root)
		for _, folder := range found {
			if strings.HasPrefix(folder.Name(), name) {
				folders = append(folders, filepath.Join(root, folder.Name()))
			}
		}
	}
	out := map[string]string{}
	for _, folder := range folders {
		files, err := os.ReadDir(folder)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		for _, file := range files {
			if id, ok := strings.CutSuffix(file.Name(), ".jsonl"); ok && claudeIsChatID(id) && file.Type().IsRegular() {
				out[id] = filepath.Join(folder, file.Name())
			}
		}
	}
	return out, nil
}

// everywhere are the files of all chats.
func (a *claudeAdapter) everywhere() map[string]string {
	out := map[string]string{}
	found, _ := filepath.Glob(filepath.Join(a.folder, "projects", "*", "*.jsonl"))
	for _, path := range found {
		if id := strings.TrimSuffix(filepath.Base(path), ".jsonl"); claudeIsChatID(id) {
			out[id] = path
		}
	}
	return out
}

// transcript finds the file of a chat whose folder is not known.
func (a *claudeAdapter) transcript(id string) string {
	if !claudeIsChatID(id) {
		return ""
	}
	root := filepath.Join(a.folder, "projects")
	folders, _ := os.ReadDir(root)
	for _, folder := range folders {
		path := filepath.Join(root, folder.Name(), id+".jsonl")
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return ""
}

// summary is what a file says of its chat, read again only when it changed.
func (a *claudeAdapter) summary(path string) (claudeFile, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return claudeFile{}, false
	}
	a.mu.Lock()
	known, ok := a.files[path]
	a.mu.Unlock()
	if ok && known.size == info.Size() && known.modified.Equal(info.ModTime()) {
		return known, known.dir != ""
	}
	known, err = claudeSummarize(path, info, known)
	if err != nil {
		a.log("transcript: %v", err)
		return claudeFile{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.files) > 20000 {
		maps.DeleteFunc(a.files, func(path string, _ claudeFile) bool { _, err := os.Lstat(path); return err != nil })
	}
	a.files[path] = known
	return known, known.dir != ""
}
