package ade

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// GET /api/sessions/{key}/export assembles a whole conversation from every
// Native history page. Pages arrive newest first while the document reads
// oldest first, so the export walks the pages twice: the first pass keeps
// only page cursors (plus the newest and oldest page) and settles range,
// cap and errors before any byte is sent; the second re-reads the middle
// pages oldest first and streams them. Memory stays at about one page.
//
// The Markdown format is shared with web/src/lib/conversation-format.ts;
// both render web/src/lib/export-fixture/ to the same bytes.

var (
	// Messages kept at most; older ones are left out with a notice.
	exportMessageCap = 5000
	// Document bytes written at most; later messages are left out with a notice.
	exportByteCap int64 = 64 << 20
	// Native pages walked at most (cursors only), whatever the range.
	exportPageCap = 2000
)

const exportOutputLines, exportOutputChars, exportSummaryChars = 20, 2000, 200
const exportFilenameTitleBytes = 180

type exportQuery struct {
	JSON     bool
	Tools    bool
	From, To string
}

func parseExportQuery(r *http.Request) (exportQuery, bool) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return exportQuery{}, false
	}
	var q exportQuery
	for key, list := range values {
		if len(list) != 1 {
			return exportQuery{}, false
		}
		value := list[0]
		switch key {
		case "format":
			if value != "markdown" && value != "json" {
				return exportQuery{}, false
			}
			q.JSON = value == "json"
		case "tools":
			if value != "0" && value != "1" {
				return exportQuery{}, false
			}
			q.Tools = value == "1"
		case "from", "to":
			if !historyMessageID(value) {
				return exportQuery{}, false
			}
			if key == "from" {
				q.From = value
			} else {
				q.To = value
			}
		default:
			return exportQuery{}, false
		}
	}
	return q, true
}

type exportMeta struct {
	Title, Project, Workspace, Provider, Model, Parent string
	ExportedAt                                         time.Time
	Running                                            bool // the session is still generating
}

func (s *State) exportMeta(scope historyContext) exportMeta {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.sessions[scope.Key]
	meta := exportMeta{Title: row.Title, Project: s.projects[row.Project].Name, Model: row.Model, ExportedAt: time.Now(),
		Running: executing(row.Status)}
	if workspace, ok := s.projects[row.Project].workspace(row.Workspace); ok {
		meta.Workspace = workspace.Branch
		if meta.Workspace == "" {
			meta.Workspace = filepath.Base(workspace.Directory)
		}
	}
	if p := s.providers[row.Provider]; p != nil {
		meta.Provider = p.Name
		if c := s.controls[row.Provider]; c != nil && c.config.Name != "" {
			meta.Provider = c.config.Name
		}
	}
	if row.ParentNative != "" {
		if parent, ok := s.sessions[row.Provider+"~"+row.ParentNative]; ok {
			meta.Parent = parent.Title
			if meta.Parent == "" {
				meta.Parent = "제목 없는 세션"
			}
		}
	}
	return meta
}

type surfaceSummary struct{ Message, Title, Kind string }

// Generated surfaces of the session, oldest first, summarised by title and kind.
func (s *State) exportSurfaces(ctx context.Context, scope historyContext) []surfaceSummary {
	if s.registry == nil {
		return nil
	}
	rows, err := s.registry.db.QueryContext(ctx, `SELECT message,document FROM generated_surfaces
WHERE project=? AND workspace=? AND provider=? AND native=? AND created>=? ORDER BY created,id LIMIT 1000`,
		scope.Project, scope.Workspace, scope.Provider, scope.Session, time.Now().Add(-surfaceLifetime).UnixMilli())
	if err != nil {
		return nil
	}
	defer rows.Close()
	var list []surfaceSummary
	for rows.Next() {
		var message, stored string
		var doc surfaceDocument
		if rows.Scan(&message, &stored) != nil || json.Unmarshal([]byte(stored), &doc) != nil {
			continue
		}
		list = append(list, surfaceSummary{Message: message, Title: doc.Title, Kind: doc.Kind})
	}
	return list
}

// exportPlan is the result of the first pass.
type exportPlan struct {
	cursors []historyCursor // cursor of every page, newest page first
	bounds  [][2]string     // first and last message ID of every page, to check re-reads
	head    []historyMessage
	tail    []historyMessage // oldest page read
	start   string           // first message ID to include ("" = from the oldest)
	omitted int              // messages kept when older ones were left out (0 = none left out)
}

func exportBounds(msgs []historyMessage) [2]string {
	if len(msgs) == 0 {
		return [2]string{}
	}
	return [2]string{msgs[0].ID, msgs[len(msgs)-1].ID}
}

var (
	errExportStale    = errors.New("export scope changed")
	errExportNotFound = errors.New("export range not found")
)

func (s *State) planExport(ctx context.Context, scope historyContext, p, provider *Provider, q exportQuery) (exportPlan, error) {
	var plan exportPlan
	cursor := historyCursor{}
	inRange := q.To == ""
	count := 0
	for {
		if len(plan.cursors) >= exportPageCap {
			return plan, errors.New("대화 기록이 너무 길어 내보낼 수 없습니다.")
		}
		msgs, older, err := provider.historyPage(ctx, scope.Session, cursor, maxHistoryLimit, true)
		if !s.historyCurrent(scope, p) || errors.Is(err, errHistoryCursor) {
			return plan, errExportStale
		}
		if err != nil {
			return plan, err
		}
		plan.cursors = append(plan.cursors, cursor)
		plan.bounds = append(plan.bounds, exportBounds(msgs))
		if len(plan.cursors) == 1 {
			plan.head = msgs
		}
		plan.tail = msgs
		for i := len(msgs) - 1; i >= 0; i-- {
			id := msgs[i].ID
			if !inRange {
				inRange = id == q.To
				if !inRange {
					if id == q.From {
						return plan, errExportNotFound // from is newer than to
					}
					continue
				}
			}
			if count == exportMessageCap {
				plan.omitted = count
				return plan, nil
			}
			count++
			plan.start = id
			if id == q.From {
				return plan, nil
			}
		}
		if older.Native == "" {
			if q.From != "" || !inRange {
				return plan, errExportNotFound
			}
			plan.start = ""
			return plan, nil
		}
		cursor = older
	}
}

// --- Markdown ----------------------------------------------------------------

// Whitespace is the ASCII set, as in conversation-format.ts.
const exportSpaceSet = " \t\n\r\f\v"

var (
	exportLineBreak = regexp.MustCompile("[ \t\n\r\f\v]*\n[ \t\n\r\f\v]*")
	exportBadName   = regexp.MustCompile("[\x00-\x1f\x7f<>:\"/\\\\|?*]+")
	exportSpaces    = regexp.MustCompile("[ \t\n\r\f\v]+")
	exportFenceOpen = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})(.*)$")
	exportFenceEnd  = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})[ \t]*$")
	exportComment   = regexp.MustCompile("^ {0,3}<!--")
	// Blockquote markers at the start of a line ("> ", "> > ").
	exportQuotePrefix = regexp.MustCompile("^(?: {0,3}>[ \t]?)*")
	exportNewlines    = strings.NewReplacer("\r\n", "\n", "\r", "\n")
)

func exportTrim(text string) string { return strings.Trim(text, exportSpaceSet) }

func exportFirstLine(text string) string {
	return strings.SplitN(exportNewlines.Replace(text), "\n", 2)[0]
}

// exportBalance mirrors balanceMarkdown: close an unclosed fence and escape a
// line-initial "<!--" so one message cannot swallow the rest of the document.
func exportBalance(source string) string {
	lines := strings.Split(exportNewlines.Replace(source), "\n")
	type fence struct {
		ch           byte
		length       int
		depth        int
		prefix, lead string
	}
	var open *fence
	for i, line := range lines {
		quote := exportQuotePrefix.FindString(line)
		depth, rest := strings.Count(quote, ">"), line[len(quote):]
		if open != nil {
			if depth < open.depth {
				open = nil // the blockquote holding the fence ended, and the fence with it
			} else {
				if m := exportFenceEnd.FindStringSubmatch(rest); depth == open.depth && m != nil && m[1][0] == open.ch && len(m[1]) >= open.length {
					open = nil
				}
				continue
			}
		}
		if m := exportFenceOpen.FindStringSubmatch(rest); m != nil && !(m[1][0] == '`' && strings.Contains(m[2], "`")) {
			lead := rest[:len(rest)-len(strings.TrimLeft(rest, " "))]
			open = &fence{ch: m[1][0], length: len(m[1]), depth: depth, prefix: quote, lead: lead}
		} else if depth == 0 && exportComment.MatchString(line) {
			lines[i] = strings.Replace(line, "<!--", "\\<!--", 1)
		}
	}
	text := strings.Join(lines, "\n")
	if open != nil {
		// Close in the opener's container: the same quote prefix and indent
		// keep the closer inside a list item or blockquote.
		text += "\n" + open.prefix + open.lead + strings.Repeat(string(open.ch), open.length)
	}
	return text
}

var exportInputKeys = []string{"command", "filePath", "path", "file", "pattern", "query", "url", "description", "prompt"}

func exportClip(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

func exportLongestRun(text string, ch rune) int {
	best, run := 0, 0
	for _, c := range text {
		if c == ch {
			run++
			best = max(best, run)
		} else {
			run = 0
		}
	}
	return best
}

func exportInlineCode(value string) string {
	text := exportLineBreak.ReplaceAllString(exportNewlines.Replace(value), " ")
	ticks := strings.Repeat("`", exportLongestRun(text, '`')+1)
	if len(ticks) > 1 || strings.HasPrefix(text, "`") || strings.HasSuffix(text, "`") {
		text = " " + text + " "
	}
	return ticks + text + ticks
}

func exportFenced(body, lang string) string {
	fence := strings.Repeat("`", max(3, exportLongestRun(body, '`')+1))
	return fence + lang + "\n" + strings.TrimRight(body, "\n") + "\n" + fence
}

func exportQuote(block string) string {
	lines := strings.Split(block, "\n")
	for i, line := range lines {
		if line == "" {
			lines[i] = ">"
		} else {
			lines[i] = "> " + line
		}
	}
	return strings.Join(lines, "\n")
}

func exportRelative(path, dir string) string {
	root := strings.TrimRight(dir, "/")
	if root != "" {
		if path == root {
			return "."
		}
		if strings.HasPrefix(path, root+"/") {
			return path[len(root)+1:]
		}
	}
	return path
}

func exportStatus(part conversationPart, stopped bool) string {
	switch {
	case stopped:
		return "중단됨"
	case part.Status == "error" || part.Status == "failed" || part.Error != "":
		return "오류"
	case part.Status == "running" || part.Status == "pending":
		return "실행 중"
	}
	return "완료"
}

func exportDuration(ms int64) string {
	if ms <= 0 {
		return ""
	}
	if ms < 1000 {
		return strconv.FormatInt(ms, 10) + "ms"
	}
	tenths := (ms + 50) / 100 // half up, in integers on both sides
	return strconv.FormatInt(tenths/10, 10) + "." + strconv.FormatInt(tenths%10, 10) + "s"
}

func exportInputSummary(part conversationPart, dir string) string {
	for _, key := range exportInputKeys {
		value, _ := part.Input[key].(string)
		if exportTrim(value) == "" {
			continue
		}
		if key == "filePath" || key == "path" || key == "file" {
			return exportClip(exportRelative(value, dir), exportSummaryChars)
		}
		return exportClip(exportTrim(value), exportSummaryChars)
	}
	if part.Path != "" {
		return exportClip(exportRelative(part.Path, dir), exportSummaryChars)
	}
	return ""
}

// exportTrimOutput returns the excerpt, the omitted line count, and whether a
// line was cut by the character limit (mirrors trimOutput).
func exportTrimOutput(text string) (string, int, bool) {
	lines := strings.Split(strings.TrimRight(exportNewlines.Replace(text), "\n"), "\n")
	kept := lines[:min(len(lines), exportOutputLines)]
	body := strings.Join(kept, "\n")
	if runes := []rune(body); len(runes) > exportOutputChars {
		return string(runes[:exportOutputChars]), 0, true
	}
	return body, len(lines) - len(kept), false
}

var exportKindLabels = map[string]string{"shell": "셸", "patch": "패치", "file": "파일", "subtask": "하위 작업", "compaction": "대화 압축"}

func exportStep(part conversationPart, dir string, stopped bool) string {
	var lines []string
	switch part.Kind {
	case "tool":
		name := part.Name
		if name == "" {
			name = "tool"
		}
		head := []string{"**도구** " + exportInlineCode(name), exportStatus(part, stopped)}
		if part.Exit != nil && *part.Exit != 0 {
			head = append(head, "종료 코드 "+strconv.Itoa(*part.Exit))
		}
		if d := exportDuration(part.DurationMs); d != "" {
			head = append(head, d)
		}
		lines = append(lines, strings.Join(head, " · "))
		if summary := exportInputSummary(part, dir); summary != "" {
			lines = append(lines, "입력: "+exportInlineCode(summary))
		}
	case "shell":
		head := "**셸**"
		if part.Name != "" {
			head += " " + exportInlineCode(part.Name)
		}
		lines = append(lines, head+" · "+exportStatus(part, stopped))
	default:
		label := exportKindLabels[part.Kind]
		if label == "" {
			label = part.Kind
		}
		if part.Name != "" {
			lines = append(lines, "**"+label+"** "+exportInlineCode(exportRelative(part.Name, dir)))
		} else {
			lines = append(lines, "**"+label+"**")
		}
	}
	if part.Error != "" && !stopped {
		lines = append(lines, "오류: "+exportClip(exportFirstLine(part.Error), 300))
	}
	body := part.Diff
	if body == "" && stopped {
		body = exportStoppedOutput(part)
	} else if body == "" {
		body = part.Output
	}
	if body == "" && part.Kind != "tool" && part.Kind != "shell" {
		body = part.Detail
	}
	if exportTrim(body) != "" {
		excerpt, omitted, cut := exportTrimOutput(body)
		lang := ""
		if part.Diff != "" {
			lang = "diff"
		}
		lines = append(lines, "", exportFenced(excerpt, lang))
		if cut {
			lines = append(lines, "… 이후 생략")
		} else if omitted > 0 {
			lines = append(lines, "… "+strconv.Itoa(omitted)+"줄 생략")
		}
	}
	return exportQuote(strings.Join(lines, "\n"))
}

// What Native calls the error of a reply that was stopped: "aborted" is the
// type of V2's Session.StructuredError (message "Step interrupted"),
// "MessageAbortedError" the error class V1 names. Exact names only: any other
// error stays an error. The web formatter matches the same two
// (INTERRUPT_NAMES in conversation-format.ts).
var exportInterruptNames = []string{"aborted", "MessageAbortedError"}

// A stop is a state of the reply, not a failure: Markdown says so in words.
// Native writes the same part for a reply the user stopped and for one that
// ended with its Provider process, so the words do not say who stopped it.
// The JSON export keeps the error part as Native reported it.
const exportInterrupted = "**중단됨** 응답이 끝나기 전에 멈췄습니다"

func exportIsInterrupt(part conversationPart) bool {
	return part.Kind == "error" && slices.Contains(exportInterruptNames, part.Name)
}

// exportStoppedCall is the index of the tool call that was running when the
// reply was stopped, or -1 (stoppedCall in conversation-format.ts): every
// pinned version closes that call itself as an error and writes the interrupt
// part after it in the same message, also when the run ended with its
// Provider process. It is the message's last tool call, in an error state,
// with nothing after it but the interrupt part.
func exportStoppedCall(m historyMessage) int {
	if !slices.ContainsFunc(m.Parts, exportIsInterrupt) {
		return exportClosedCall(m)
	}
	for i := len(m.Parts) - 1; i >= 0; i-- {
		part := m.Parts[i]
		if exportIsInterrupt(part) {
			continue
		}
		if part.Kind == "tool" && exportStatus(part, false) == "오류" {
			return i
		}
		return -1
	}
	return -1
}

// exportClosedCall is the index of the call at the end of a reply that Native
// closed in its own words without closing the reply, or -1 (closedCall in
// conversation-format.ts): the process was gone before it wrote the interrupt
// part (seen on 2.5.1 on a busy machine).
func exportClosedCall(m historyMessage) int {
	last := len(m.Parts) - 1
	if m.Completed != 0 || last < 0 || m.Parts[last].Kind != "tool" || exportStatus(m.Parts[last], false) != "오류" {
		return -1
	}
	said := strings.TrimRightFunc(exportNewlines.Replace(m.Parts[last].Error), unicode.IsSpace)
	if !exportIsClosing(said[strings.LastIndex(said, "\n")+1:]) {
		return -1
	}
	return last
}

// Native's own words when it closes the call that was running at the stop,
// matched whole, line by line (STOP_CLOSING in conversation-format.ts).
var exportStopClosing = []*regexp.Regexp{
	regexp.MustCompile(`^Tool execution interrupted$`),
	regexp.MustCompile(`^\[no output; output file: .*\]$`),
	regexp.MustCompile(`^\[full output saved to .*\]$`),
	regexp.MustCompile(`^Command interrupted by the user \(shell ID: [^)]*\)\.$`),
}

func exportIsClosing(line string) bool {
	line = strings.TrimSpace(line)
	return slices.ContainsFunc(exportStopClosing, func(re *regexp.Regexp) bool { return re.MatchString(line) })
}

// exportStoppedOutput is what a stopped call printed before the stop: its
// output, or else the closing error without Native's closing lines.
func exportStoppedOutput(part conversationPart) string {
	if part.Output != "" {
		return part.Output
	}
	var kept []string
	for _, line := range strings.Split(exportNewlines.Replace(part.Error), "\n") {
		if !exportIsClosing(line) {
			kept = append(kept, line)
		}
	}
	return strings.TrimRightFunc(strings.TrimLeft(strings.Join(kept, "\n"), "\n"), unicode.IsSpace)
}

func exportErrorBlock(part conversationPart) string {
	if exportIsInterrupt(part) {
		return exportQuote(exportInterrupted)
	}
	detail := part.Detail
	if detail == "" {
		detail = part.Error
	}
	detail = exportFirstLine(detail)
	var text []string
	for _, v := range []string{part.Name, detail} {
		if v != "" {
			text = append(text, v)
		}
	}
	return exportQuote("**오류** " + exportClip(strings.Join(text, ": "), 500))
}

// Body blocks of one message: prose split at the text parts' UTF-16 offsets,
// with steps between them when tools are on.
func exportMessageBlocks(m historyMessage, tools bool, dir string) []string {
	text := utf16.Encode([]rune(m.Text))
	var blocks []string
	prose := func(start, end int) {
		if slice := exportTrim(string(utf16.Decode(text[start:end]))); slice != "" {
			blocks = append(blocks, exportBalance(slice))
		}
	}
	consumed := 0
	stopped := exportStoppedCall(m)
	for i, part := range m.Parts {
		switch {
		case part.Kind == "text":
			end := len(text)
			if part.End != 0 {
				end = min(len(text), max(consumed, part.End))
			}
			prose(consumed, end)
			consumed = end
		case part.Kind == "error":
			blocks = append(blocks, exportErrorBlock(part))
		case tools && part.Kind != "reasoning" && part.Kind != "retry" && m.Role != "user":
			blocks = append(blocks, exportStep(part, dir, i == stopped))
		case (part.Kind == "subtask" || part.Kind == "file") && m.Role == "assistant":
			blocks = append(blocks, exportSummaryLine(part, dir))
		}
	}
	prose(consumed, len(text))
	return blocks
}

// One line for a delegation or an attached file when steps are not shown.
func exportSummaryLine(part conversationPart, dir string) string {
	if part.Kind == "subtask" {
		what := part.Detail
		if what == "" {
			what = part.Name
		}
		if what = exportFirstLine(what); what != "" {
			return exportQuote("**하위 작업** " + exportClip(what, exportSummaryChars))
		}
		return exportQuote("**하위 작업**")
	}
	if part.Name != "" {
		return exportQuote("**파일** " + exportInlineCode(exportRelative(part.Name, dir)))
	}
	return exportQuote("**파일**")
}

const exportUnfinished = "_(응답이 끝나지 않았습니다 — 내보낸 시점까지의 내용입니다)_"

var exportSurfaceKinds = map[string]string{"panel": "패널", "table": "표", "review": "리뷰", "form": "입력 양식"}

func exportThousands(n int) string {
	digits := strconv.Itoa(n)
	var out []byte
	for i := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, digits[i])
	}
	return string(out)
}

// markdownExport writes the document block by block, grouping consecutive
// assistant (and step) messages under one heading like the transcript does.
type markdownExport struct {
	w        io.Writer
	loc      *time.Location
	tools    bool
	dir      string
	surfaces []surfaceSummary
	wrote    bool
	sections bool // a message section was written
	running  bool
	// The last user or assistant message was a reply without a finish reason.
	unfinished bool
	open       bool // an assistant section is open
	body       bool // the open section has a block
	ids        map[string]bool
}

func (e *markdownExport) block(text string) error {
	if e.wrote {
		if _, err := io.WriteString(e.w, "\n\n"); err != nil {
			return err
		}
	}
	e.wrote = true
	_, err := io.WriteString(e.w, text)
	return err
}

func (e *markdownExport) stamp(ms int64) string {
	return time.UnixMilli(ms).In(e.loc).Format("2006-01-02 15:04")
}

func (e *markdownExport) header(meta exportMeta, omitted int) error {
	title := strings.TrimSpace(meta.Title)
	if title == "" {
		title = "제목 없는 세션"
	}
	var place []string
	for _, item := range [][2]string{{"프로젝트", meta.Project}, {"워크스페이스", meta.Workspace}, {"Provider", meta.Provider}, {"모델", meta.Model}} {
		if item[1] != "" {
			place = append(place, item[0]+": "+item[1])
		}
	}
	var facts []string
	if len(place) > 0 {
		facts = append(facts, "- "+strings.Join(place, " · "))
	}
	if meta.Parent != "" {
		facts = append(facts, "- 상위 세션: "+meta.Parent)
	}
	_, offset := meta.ExportedAt.In(e.loc).Zone()
	sign := "+"
	if offset < 0 {
		sign, offset = "-", -offset
	}
	zone := fmt.Sprintf("UTC%s%02d:%02d", sign, offset/3600, offset%3600/60)
	facts = append(facts, "- 내보낸 시각: "+e.stamp(meta.ExportedAt.UnixMilli())+" · 시각은 모두 "+zone+" 기준")
	blocks := []string{"# " + title, strings.Join(facts, "\n")}
	if omitted > 0 {
		blocks = append(blocks, exportQuote("최근 메시지 "+exportThousands(omitted)+"개만 포함했습니다. 이전 기록은 생략되었습니다."))
	}
	blocks = append(blocks, "---")
	for _, b := range blocks {
		if err := e.block(b); err != nil {
			return err
		}
	}
	return nil
}

func (e *markdownExport) heading(m historyMessage) error {
	who := "사용자"
	if m.Role != "user" {
		who = "어시스턴트"
		if m.Model != "" {
			who += " (" + m.Model + ")"
		}
	}
	if m.Created > 0 {
		who += " · " + e.stamp(m.Created)
	}
	return e.block("## " + who)
}

// closeSection ends an open assistant section with its surfaces.
func (e *markdownExport) closeSection() error {
	if !e.open {
		return nil
	}
	e.open = false
	for _, s := range e.surfaces {
		if e.ids[s.Message] {
			kind := exportSurfaceKinds[s.Kind]
			if kind == "" {
				kind = s.Kind
			}
			e.body = true
			if err := e.block(exportQuote("생성된 화면 · " + kind + ": " + s.Title)); err != nil {
				return err
			}
		}
	}
	if !e.body {
		return e.block("_(텍스트 응답 없음)_")
	}
	return nil
}

func (e *markdownExport) message(m historyMessage) error {
	if m.Role != "event" || e.tools {
		e.sections = true
	}
	switch m.Role {
	case "user":
		e.unfinished = false
	case "assistant":
		e.unfinished = m.Finish == ""
	}
	if m.Role == "user" {
		if err := e.closeSection(); err != nil {
			return err
		}
		if err := e.heading(m); err != nil {
			return err
		}
		if text := strings.TrimRight(m.Text, exportSpaceSet); text != "" {
			if err := e.block(exportBalance(text)); err != nil {
				return err
			}
		}
		var names []string
		for _, part := range m.Parts {
			if part.Kind == "file" || part.Kind == "image" || part.Kind == "agent" || part.Kind == "skill" {
				name := part.Name
				if name == "" {
					name = part.Path
				}
				if name == "" {
					name = part.Kind
				}
				if known := briefingNames[name]; part.Kind == "file" && known != "" {
					name = known
				}
				names = append(names, exportInlineCode(exportRelative(name, e.dir)))
			}
		}
		if len(names) > 0 {
			return e.block("첨부: " + strings.Join(names, " · "))
		}
		return nil
	}
	if m.Role == "event" && !e.tools {
		return nil
	}
	if !e.open {
		e.open, e.body, e.ids = true, false, map[string]bool{}
		if err := e.heading(m); err != nil {
			return err
		}
	}
	e.ids[m.ID] = true
	for _, b := range exportMessageBlocks(m, e.tools, e.dir) {
		e.body = true
		if err := e.block(b); err != nil {
			return err
		}
	}
	return nil
}

func (e *markdownExport) finish(truncated bool) error {
	if truncated {
		e.open = false
		if err := e.block(exportQuote("문서 크기 한도에 도달해 이후 메시지를 생략했습니다.")); err != nil {
			return err
		}
	} else if err := e.closeSection(); err != nil {
		return err
	} else if e.sections && (e.running || e.unfinished) {
		if err := e.block(exportUnfinished); err != nil {
			return err
		}
	}
	_, err := io.WriteString(e.w, "\n")
	return err
}

// --- JSON ----------------------------------------------------------------------

// The JSON export ("ez-code.conversation/1") has its own types, so a change to
// the internal history projection cannot silently change the published format.
type exportJSONMessage struct {
	ID      string           `json:"id"`
	Role    string           `json:"role"`
	Created int64            `json:"created,omitempty"`
	Model   string           `json:"model,omitempty"`
	Finish  string           `json:"finish,omitempty"`
	Text    string           `json:"text"`
	Parts   []exportJSONPart `json:"parts,omitempty"`
}

type exportJSONPart struct {
	Kind       string         `json:"kind"`
	Call       string         `json:"call,omitempty"`
	Name       string         `json:"name,omitempty"`
	Title      string         `json:"title,omitempty"`
	Status     string         `json:"status,omitempty"`
	Text       string         `json:"text,omitempty"` // a text part's own prose
	Path       string         `json:"path,omitempty"` // relative to the workspace when inside it
	Input      map[string]any `json:"input,omitempty"`
	Output     string         `json:"output,omitempty"`
	Error      string         `json:"error,omitempty"`
	Diff       string         `json:"diff,omitempty"`
	Detail     string         `json:"detail,omitempty"`
	DurationMs int64          `json:"durationMs,omitempty"`
}

func exportJSON(m historyMessage, tools bool, dir string) (exportJSONMessage, bool) {
	if m.Role == "event" && !tools {
		return exportJSONMessage{}, false
	}
	out := exportJSONMessage{ID: m.ID, Role: m.Role, Created: m.Created, Model: m.Model, Finish: m.Finish, Text: m.Text}
	text := utf16.Encode([]rune(m.Text))
	consumed := 0
	for _, part := range m.Parts {
		switch part.Kind {
		case "reasoning", "retry":
			continue
		case "text":
			end := len(text)
			if part.End != 0 {
				end = min(len(text), max(consumed, part.End))
			}
			out.Parts = append(out.Parts, exportJSONPart{Kind: "text", Text: string(utf16.Decode(text[consumed:end]))})
			consumed = end
			continue
		case "error", "file", "image", "agent", "skill", "subtask":
		default:
			if !tools {
				continue
			}
		}
		item := exportJSONPart{Kind: part.Kind, Call: part.Call, Name: part.Name, Title: part.Title, Status: part.Status,
			Path: exportRelative(part.Path, dir), Output: part.Output, Error: part.Error, Diff: part.Diff,
			Detail: part.Detail, DurationMs: part.DurationMs}
		if len(part.Input) > 0 {
			item.Input = make(map[string]any, len(part.Input))
			for key, value := range part.Input {
				if path, ok := value.(string); ok && (key == "filePath" || key == "path" || key == "file") {
					value = exportRelative(path, dir)
				}
				item.Input[key] = value
			}
		}
		// A tool's detail only repeats its input, title, output and error.
		if part.Kind == "tool" || item.Detail == item.Output {
			item.Detail = ""
		}
		out.Parts = append(out.Parts, item)
	}
	return out, true
}

// --- response ------------------------------------------------------------------

// exportFilename mirrors exportFilename in conversation-format.ts.
func exportFilename(title string, at time.Time, ext string) string {
	base := exportSpaces.ReplaceAllString(exportBadName.ReplaceAllString(title, " "), " ")
	base = strings.Trim(exportTrim(base), ". ")
	// Filesystems cap names at 255 bytes: keep the title to 180 UTF-8 bytes.
	if len(base) > exportFilenameTitleBytes {
		cut := exportFilenameTitleBytes
		for cut > 0 && !utf8.RuneStart(base[cut]) {
			cut--
		}
		base = exportTrim(base[:cut])
	}
	if base == "" {
		base = "대화"
	}
	return base + "-" + at.Format("20060102-1504") + "." + ext
}

// exportDisposition names the file, and for a client that reads only ASCII what
// it is.
func exportDisposition(what, name string, at time.Time, ext string) string {
	var encoded strings.Builder
	for _, b := range []byte(name) {
		if b < 0x80 && (b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || strings.IndexByte("!#$&+-.^_`|~", b) >= 0) {
			encoded.WriteByte(b)
		} else {
			encoded.WriteString("%" + strings.ToUpper(strconv.FormatUint(uint64(b)|0x100, 16)[1:]))
		}
	}
	return `attachment; filename="` + what + "-" + at.Format("20060102-1504") + "." + ext + `"; filename*=UTF-8''` + encoded.String()
}

// At most exportSessionLimit exports of one session run at a time: each walks
// every Native page.
const exportSessionLimit = 2

// exportWriteTimeout bounds how long one flush may wait for a stalled client.
const exportWriteTimeout = time.Minute

type exportLimiter struct {
	mu     sync.Mutex
	active map[string]int
}

var exportSlots = &exportLimiter{active: map[string]int{}}

func (l *exportLimiter) acquire(key string) (func(), bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.active[key] >= exportSessionLimit {
		return nil, false
	}
	l.active[key]++
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.active[key]--; l.active[key] == 0 {
			delete(l.active, key)
		}
	}, true
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func (s *State) exportRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/sessions/{key}/export", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "GET으로 요청하세요.", http.StatusMethodNotAllowed)
			return
		}
		q, ok := parseExportQuery(r)
		if !ok {
			http.Error(w, "내보낼 형식과 범위를 확인하세요.", http.StatusBadRequest)
			return
		}
		scope, p, _, _, online := s.requestHistory(w, r)
		if p == nil {
			return
		}
		if withheld(w, p, scope.Directory) {
			return
		}
		if !online {
			http.Error(w, "Provider가 오프라인이라 대화 기록을 읽을 수 없습니다. Provider를 다시 시작한 뒤 내보내세요.", http.StatusServiceUnavailable)
			return
		}
		release, admitted := exportSlots.acquire(storedKey(scope.StorageScope, scope.Key))
		if !admitted {
			http.Error(w, "이 대화를 이미 내보내고 있습니다. 끝난 뒤 다시 시도하세요.", http.StatusTooManyRequests)
			return
		}
		defer release()
		provider := p.inWorkspace(scope.Project, Workspace{ID: scope.Workspace, Directory: scope.Directory})
		plan, err := s.planExport(r.Context(), scope, p, provider, q)
		switch {
		case errors.Is(err, errExportStale):
			http.Error(w, "대화 기록이 변경되었습니다. 다시 내보내세요.", http.StatusConflict)
			return
		case errors.Is(err, errExportNotFound):
			http.Error(w, "선택한 메시지를 대화 기록에서 찾을 수 없습니다.", http.StatusNotFound)
			return
		case err != nil && nativeStatus(err) == http.StatusNotFound:
			http.NotFound(w, r)
			return
		case err != nil && nativeStatus(err) != 0:
			nativeError(w, err)
			return
		case err != nil:
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		meta := s.exportMeta(scope)
		surfaces := s.exportSurfaces(r.Context(), scope)

		ext, contentType := "md", "text/markdown; charset=utf-8"
		if q.JSON {
			ext, contentType = "json", "application/json; charset=utf-8"
		}
		header := w.Header()
		header.Set("Content-Type", contentType)
		header.Set("Content-Disposition", exportDisposition("conversation", exportFilename(meta.Title, meta.ExportedAt, ext), meta.ExportedAt, ext))
		header.Set("Cache-Control", "no-store")
		header.Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)

		counter := &countingWriter{w: w}
		out := bufio.NewWriterSize(counter, 32<<10)
		// A client that stops reading would hold its export slot; each flush
		// must make progress within exportWriteTimeout.
		control := http.NewResponseController(w)
		_ = control.SetWriteDeadline(time.Now().Add(exportWriteTimeout))
		flush := func() {
			if out.Flush() != nil {
				panic(http.ErrAbortHandler)
			}
			_ = control.Flush()
			_ = control.SetWriteDeadline(time.Now().Add(exportWriteTimeout))
		}
		// A failure after the headers must not look like a complete file.
		abort := func(err error) {
			if err != nil {
				panic(http.ErrAbortHandler)
			}
		}
		var md *markdownExport
		var jsonFirst = true
		if q.JSON {
			head, _ := json.Marshal(map[string]any{"title": meta.Title, "project": meta.Project, "workspace": meta.Workspace,
				"provider": meta.Provider, "model": meta.Model, "parent": meta.Parent, "running": meta.Running})
			_, err := io.WriteString(out, `{"format":"ez-code.conversation/1","session":`+string(head)+
				`,"exportedAt":"`+meta.ExportedAt.Format(time.RFC3339)+`","tools":`+strconv.FormatBool(q.Tools)+
				`,"omittedOlder":`+strconv.Itoa(plan.omitted)+`,"messages":[`)
			abort(err)
		} else {
			md = &markdownExport{w: out, loc: time.Local, tools: q.Tools, dir: scope.Directory, surfaces: surfaces,
				// A from/to export ends on a turn of its own; only an open-ended one reaches what is still running.
				running: meta.Running && q.To == ""}
			abort(md.header(meta, plan.omitted))
		}

		started, truncated := plan.start == "", false
		write := func(msgs []historyMessage) bool {
			for _, m := range msgs {
				if !started {
					if started = m.ID == plan.start; !started {
						continue
					}
				}
				if counter.n+int64(out.Buffered()) > exportByteCap {
					truncated = true
					return false
				}
				if q.JSON {
					if item, ok := exportJSON(m, q.Tools, scope.Directory); ok {
						encoded, err := json.Marshal(item)
						abort(err)
						if !jsonFirst {
							abort(out.WriteByte(','))
						}
						jsonFirst = false
						_, err = out.Write(encoded)
						abort(err)
					}
				} else {
					abort(md.message(m))
				}
				if m.ID == q.To {
					return false
				}
			}
			return true
		}
		for i := len(plan.cursors) - 1; i >= 0; i-- {
			msgs := plan.tail
			switch {
			case i == 0:
				msgs = plan.head
			case i < len(plan.cursors)-1:
				msgs, _, err = provider.historyPage(r.Context(), scope.Session, plan.cursors[i], maxHistoryLimit, true)
				// A page that changed since the first pass would leave a gap or a duplicate.
				if err != nil || !s.historyCurrent(scope, p) || exportBounds(msgs) != plan.bounds[i] {
					panic(http.ErrAbortHandler)
				}
			}
			more := write(msgs)
			flush()
			if !more {
				break
			}
		}
		if q.JSON {
			_, err := io.WriteString(out, `],"truncated":`+strconv.FormatBool(truncated)+"}\n")
			abort(err)
		} else {
			abort(md.finish(truncated))
		}
		flush()
	})
}
