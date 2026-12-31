package ade

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"ez-code/internal/acp"
)

// An acpCard is what the user reads before deciding for the agent. It shows all
// that the agent says of a tool call, what decides first: the files, where they
// are, whether one is there already, and the command. Nobody can allow what the
// card does not show, so a request it has no room for can only be refused, and
// only then are its values cut.
type acpCard struct {
	title string
	dir   string     // the session's, where a relative path begins
	reads bool       // so the agent says, and a file has to be there
	on    []string   // the files and commands, for the request's resources
	files []string   // the paths it shows, also where they lead
	first []string   // the lines that decide
	small int        // the size of the short values among them
	rest  []acpValue // the long ones, below
	hides bool       // something cannot be shown at all
	input any        // as the agent sent it
}

// An acpValue is a text below its name. brief says the same in less room.
type acpValue struct {
	name, text string
	brief      *acpValue
}

const (
	acpCardSize   = 64<<10 - 512 // some lines get a mark on top
	acpCardFirst  = 56 << 10     // for what decides, on a card that is cut
	acpCardShort  = 1 << 10      // a value up to here comes before the long ones
	acpCardValues = 24           // long ones on a card that is cut; more share the last place
	acpCompared   = 4 << 20      // the longest file that a change is compared with
)

// More words in the names of inputs (inputNamed). A wrong guess only gives an
// input another place on the card.
var (
	acpCommandWords = []string{"command", "commands", "cmd", "script", "code", "args", "argv", "arguments", "url", "urls", "uri"}
	acpShellWords   = []string{"command", "commands", "cmd"}
	acpProgramWords = []string{"script", "code"}
	acpContentWords = []string{"content", "contents", "text", "string", "old", "new", "body"} // of a file
	acpLatterWords  = []string{"args", "argv", "arguments"}                                   // the rest of a command
	acpStartWords   = []string{"cwd", "workdir", "dir", "directory", "folder"}                // where one can start
	acpStartNames   = []string{"cwd", "workdir", "workingdir", "workingdirectory"}            // where it does
	acpPlainName    = regexp.MustCompile(`^[\w.-]{1,80}$`)
)

// acpFileText reports whether an input of a tool that edits is the text of a file.
// A word for a command counts more, but for the name that Antigravity has.
func acpFileText(key string) bool {
	return key == "CodeContent" || inputNamed(key, acpContentWords) && !inputNamed(key, acpCommandWords)
}

// acpPaths finds the paths in an input, also those further down in it. all is
// true when it has nothing else.
func acpPaths(key string, value any) (paths []acpValue, all bool) {
	switch value := value.(type) {
	case string:
		named := inputNamed(key, fileWords) || !inputNamed(key, acpCommandWords) &&
			(filepath.IsAbs(value) || wholePath(value) != "" && !inputNamed(key, acpContentWords))
		if named && value != "" && len(value) <= 4<<10 && !strings.Contains(value, "\n") {
			return []acpValue{{name: acpName(key), text: value}}, true
		}
	case []any:
		all = len(value) > 0
		for _, item := range value {
			more, whole := acpPaths(key, item)
			paths, all = append(paths, more...), all && whole
		}
		return paths, all
	case map[string]any:
		for _, name := range slices.Sorted(maps.Keys(value)) {
			more, _ := acpPaths(name, value[name])
			paths = append(paths, more...)
		}
	}
	return paths, false
}

// newACPCard is the card for a call in a session that works in dir.
func newACPCard(call *acp.Update, dir string) *acpCard {
	c := &acpCard{dir: dir, reads: call.ToolKind == "read" || call.ToolKind == "search", input: call.RawInput}
	input, _ := call.RawInput.(map[string]any)
	var further []acpValue
	var commands, others []string
	for _, key := range slices.Sorted(maps.Keys(input)) {
		paths, all := acpPaths(key, input[key])
		switch {
		case all:
			for _, path := range paths {
				c.file(path.name, path.text)
			}
			continue
		case inputNamed(key, acpCommandWords):
			commands = append(commands, key)
		default:
			others = append(others, key)
		}
		further = append(further, paths...)
	}
	for _, item := range call.Content {
		if item.IsDiff() {
			further = append(further, acpValue{name: "경로", text: item.Path})
		}
	}
	for _, at := range call.Locations {
		further = append(further, acpValue{name: "경로", text: at.Path})
	}
	for _, path := range further {
		if strings.TrimSpace(path.text) != "" && !slices.Contains(c.files, path.text) {
			c.file(path.name, path.text)
		}
	}
	command := ""
	for _, key := range commands {
		text := acpText(input[key])
		command += text + "\n"
		c.decides(acpName(key), text)
		c.on = append(c.on, text)
	}
	c.heading(call, command)
	c.content(call.Content)
	if len(input) == 0 && call.RawInput != nil {
		c.value("입력", acpText(call.RawInput))
	}
	// What takes one line, such as a flag, must not stand below a whole file.
	for _, long := range []bool{false, true} {
		for _, key := range others {
			if text := acpText(input[key]); strings.Contains(text, "\n") == long {
				c.value(acpName(key), text)
			}
		}
	}
	if len(c.first) == 0 && len(c.rest) == 0 {
		c.first = append(c.first, "CLI가 제목 말고는 무엇을 하려는지 알리지 않았습니다.")
	}
	if tool := slices.DeleteFunc([]string{call.Name, call.ToolKind}, func(s string) bool { return strings.TrimSpace(s) == "" }); len(tool) > 0 {
		c.decides("도구", strings.Join(tool, " · "))
	}
	return c
}

// reach is what the call uses, as far as it says (attention_boundary.go).
func (c *acpCard) reach(call *acp.Update) attentionReach {
	reach := attentionReach{Directory: c.dir, Paths: c.files, Texts: []string{call.Title}}
	input, _ := c.input.(map[string]any)
	if len(input) == 0 { // then it can stand in the words for the user
		if c.input != nil {
			reach.Texts = append(reach.Texts, acpText(c.input))
		}
		for _, item := range call.Content {
			if reach.Texts = append(reach.Texts, item.Text); item.Content != nil {
				reach.Texts = append(reach.Texts, item.Content.Text)
			}
		}
	}
	latter, whole, program, edits := "", true, false, call.ToolKind == "edit"
	for _, key := range slices.Sorted(maps.Keys(input)) {
		switch {
		case !inputNamed(key, acpCommandWords) || edits && acpFileText(key):
		case inputNamed(key, acpShellWords):
			commands := []any{input[key]}
			if several, _ := input[key].([]any); strings.EqualFold(key, "commands") && len(several) > 0 {
				commands = several
			}
			for _, command := range commands {
				line, ok := acpLine(command)
				if reach.Commands = append(reach.Commands, line); !ok {
					reach.Texts, reach.Unknown = append(reach.Texts, acpText(command)), true
				}
			}
		case inputNamed(key, acpLatterWords):
			line, ok := acpLine(input[key])
			latter, whole = latter+" "+line, whole && ok
			fallthrough
		default:
			reach.Texts = append(reach.Texts, acpText(input[key]))
			program = program || inputNamed(key, acpProgramWords)
		}
	}
	for i, command := range reach.Commands {
		reach.Commands[i], reach.Unknown = strings.TrimSpace(command+latter), reach.Unknown || !whole
	}
	if len(reach.Commands) > 0 {
		if reach.Starts = acpStarts(input); len(reach.Starts) > 8 { // each takes time to read
			reach.Starts, reach.Unknown = nil, true
		}
	}
	// What stands beside a command is about that. The input of all other tools is
	// read like that of one that nobody here knows (scopeOf), since the kind and
	// the names in it are the agent's own words.
	if len(reach.Commands) == 0 {
		given := c.input
		if edits {
			given = acpBare(given, false)
		}
		texts, all := textsIn(given)
		reach.Texts, reach.Unknown = append(reach.Texts, texts...), reach.Unknown || !all
	}
	// A program can use any folder, and so can a command that is in the title only,
	// or whatever it is that the agent says nothing about.
	reach.Unknown = reach.Unknown || program
	switch call.ToolKind {
	case "think", "fetch", "switch_mode":
	case "read", "edit", "delete", "move":
		reach.Unknown = reach.Unknown || len(c.files) == 0
	default:
		reach.Unknown = reach.Unknown || len(input) == 0 && len(c.files) == 0 || call.ToolKind == "execute" && len(reach.Commands) == 0
	}
	return reach
}

// acpStarts are the folders that a command can start in, "" for the session's,
// and none when the agent names none. What an input is called can also mean
// another folder, as that for the output.
func acpStarts(input map[string]any) []string {
	var named, others []string
	var walk func(name string, value any)
	walk = func(name string, value any) {
		switch value := value.(type) {
		case string:
			words := inputWords.FindAllString(name, -1)
			switch {
			case value == "":
			case slices.Contains(acpStartNames, strings.ToLower(strings.Join(words, ""))):
				named = append(named, value)
			case inputNamed(name, acpStartWords):
				others = append(others, value)
			}
		case []any:
			for _, item := range value {
				walk(name, item)
			}
		case map[string]any:
			for key, item := range value {
				walk(key, item)
			}
		}
	}
	walk("", input)
	if len(named) == 0 && len(others) > 0 {
		named = append(others, "")
	}
	slices.Sort(named)
	return slices.Compact(named)
}

// acpBare is an input without the texts of files, as value is one. They tell
// nothing of where the files are.
func acpBare(value any, ofFile bool) any {
	switch value := value.(type) {
	case string:
		if ofFile {
			return nil
		}
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = acpBare(item, ofFile)
		}
		return out
	case map[string]any:
		out := obj{}
		for key, item := range value {
			out[key] = acpBare(item, acpFileText(key))
		}
		return out
	}
	return value
}

// acpLine is an input as a part of a command line: a text as it is, a list as
// the words it has.
func acpLine(value any) (line string, ok bool) {
	if text, isText := value.(string); isText {
		return text, true
	}
	words, ok := value.([]any)
	for _, word := range words {
		switch word.(type) {
		case string, float64, bool:
			line += " '" + strings.ReplaceAll(fmt.Sprint(word), "'", `'\''`) + "'"
		default:
			ok = false
		}
	}
	return strings.TrimSpace(line), ok
}

// value puts a short text with the lines that decide, a long one below them.
func (c *acpCard) value(name, text string) {
	if len(text) > acpCardShort || c.small+len(text) > acpCardFirst/4 {
		c.rest = append(c.rest, acpValue{name: name, text: text})
		return
	}
	c.small += len(text)
	c.decides(name, text)
}

func (c *acpCard) decides(name, text string) { c.first = append(c.first, acpLines(name, text)) }

// heading takes the title, or the start of it. An agent may name a command only
// there, so a longer title is shown whole below.
func (c *acpCard) heading(call *acp.Update, command string) {
	for _, title := range []string{call.Title, call.Name, "도구 실행 승인"} {
		if title = strings.TrimSpace(title); title == "" {
			continue
		}
		line, _, _ := strings.Cut(visibleText(title), "\n")
		c.title = clippedText(strings.TrimSpace(line), 200)
		if c.title != visibleText(title) && !strings.Contains(command, title) {
			c.decides("제목", title)
		}
		break
	}
	if c.title == "shell" || c.title == "external_directory" {
		c.title = "도구 " + c.title // boundary_grants.go takes these for OpenCode's
	}
}

// file shows a path and where it leads, whatever the agent calls what it does
// there. That is its own word, which only decides whether a file that is there
// already is worth a line.
func (c *acpCard) file(name, path string) {
	shown, where := path, "→ 실제 위치"
	if path != strings.TrimSpace(path) {
		shown = strconv.Quote(path)
	}
	if !filepath.IsAbs(path) {
		where += " (세션 폴더 기준)"
	}
	c.decides(name, shown)
	c.on, c.files = append(c.on, path), append(c.files, path)
	ends := c.leads(path)
	if len(ends) == 0 {
		c.first = append(c.first, "→ 이 경로가 실제로 어디를 가리키는지 확인하지 못했습니다.")
	}
	for _, end := range ends {
		if c.files = append(c.files, end); end != path && end+"/" != path {
			c.decides(where, end)
		}
		if info, err := os.Stat(end); err == nil && info.Mode().IsRegular() && !c.reads {
			c.first = append(c.first, fmt.Sprintf("→ 이미 파일이 있습니다 (%d바이트).", info.Size()))
		}
	}
}

// leads is where a path ends, or nothing when only the CLI knows.
func (c *acpCard) leads(path string) []string {
	if path != strings.TrimSpace(path) {
		return nil
	}
	if !filepath.IsAbs(path) {
		if c.dir == "" || strings.HasPrefix(path, "~") || strings.HasPrefix(path, "$") || strings.Contains(path, "://") {
			return nil
		}
		path = c.dir + "/" + path
	}
	return pathEnds(path)
}

// content shows what the agent adds to the call. The type of a block tells
// whether that can be done: words beside a picture do not make it a text.
func (c *acpCard) content(content acp.Content) {
	for _, item := range content {
		var hidden []string
		texts := []string{item.Text}
		if block := item.Content; block != nil {
			if block.Type != "text" || block.Data != "" {
				hidden = append(hidden, block.Type+" "+block.MimeType)
			}
			texts = append(texts, block.Text)
		}
		if holds := item.Type == "content" && item.Content != nil; item.Data != "" || !holds && !item.IsDiff() && item.Type != "text" {
			hidden = append(hidden, item.Type+" "+item.MimeType)
		}
		for _, kind := range hidden {
			c.decides("표시할 수 없는 내용", cmp.Or(strings.TrimSpace(kind), "종류를 알 수 없음"))
			c.hides = true
		}
		if item.IsDiff() {
			c.change(item.Path, item.OldText, item.NewText)
		}
		for _, text := range texts {
			if text != "" {
				c.rest = append(c.rest, acpValue{name: "내용", text: text})
			}
		}
	}
}

// change shows what becomes of a file. The old text is only what the agent says
// of it, and some CLIs send no more than the piece they replace. So the file
// itself decides whether a difference tells everything; where it does not, the
// whole new text does.
func (c *acpCard) change(path, before, after string) {
	now, there, known := c.now(path)
	size, breaks, file := len(now), "", cmp.Or(acpWord(path), "경로 없는 파일")
	plain := strings.ReplaceAll(now, "\r\n", "\n")
	crlf := plain != now && !strings.Contains(before, "\r\n") && strings.Contains(before, "\n")
	if crlf {
		breaks = "→ 지금 파일의 줄바꿈은 CRLF인데 CLI는 LF로 알렸습니다.\n"
	}
	if before != "" && after != "" && strings.HasSuffix(before, "\n") != strings.HasSuffix(after, "\n") {
		breaks += "→ 끝의 줄바꿈이 " + map[bool]string{true: "생깁니다", false: "없어집니다"}[strings.HasSuffix(after, "\n")] + ".\n"
	}
	whole := acpValue{name: fmt.Sprintf("%s의 새 내용 (%d바이트)", file, len(after)), text: after}
	piece := before != "" && before != now && strings.Contains(now, before)
	if crlf {
		piece, now = before != plain && strings.Contains(plain, before), plain
	}
	why := "지금 파일과 비교하지 못했으므로"
	switch {
	case there && !piece && !crlf && after == now:
		c.decides("변경 내용", "없음 (지금 파일과 같습니다)")
		return
	case there && !piece && crlf && after == now:
		c.first = append(c.first, breaks+"변경 내용: 줄바꿈 문자만 CRLF에서 LF로 바뀔 수 있습니다")
		return
	case known && !there && before == "" && after == "":
		c.decides("변경 내용", "빈 파일을 만듭니다")
		return
	case known && before == now:
		diff := acpValue{name: breaks + "변경 내용", text: fileDiff(path, before, after, 3)}
		if there {
			whole.name = fmt.Sprintf("%s→ 지금 내용 %d바이트를 모두 바꿉니다.\n%s", breaks, size, whole.name)
			diff.brief = &whole
		}
		c.rest = append(c.rest, diff)
		return
	case there && piece && acpHolds(c.input, after) && !acpHolds(c.input, before):
		// It is given a text for the file and nothing to look for in it.
		whole.name = fmt.Sprintf("→ 지금 파일 전체(%d바이트)를 새 내용으로 바꿉니다. CLI가 알린 이전 내용은 그 일부(%d바이트)입니다.\n%s", size, len(before), whole.name)
		c.rest = append(c.rest, whole)
		return
	case there && piece && before != after:
		name := fmt.Sprintf("%s→ 이전 내용은 지금 파일의 일부입니다 (전체 %d바이트 중 %d바이트). CLI는 이 부분만 바꾸는지 파일 전체를 바꾸는지 알리지 않았습니다.\n", breaks, size, len(before))
		if times := strings.Count(now, before); times > 1 {
			name += fmt.Sprintf("→ 이전 내용은 지금 파일에 %d번 나옵니다.\n", times)
		}
		c.rest = append(c.rest, acpValue{name: name + "변경 내용", text: fileDiff(path, before, after, len(before))})
		return
	case !known:
	case !there:
		why = "지금은 그 파일이 없으므로"
	case before == "":
		why = "CLI가 지금 파일의 내용을 알리지 않았으므로"
	case before == after:
		why = "CLI는 바뀌는 것이 없다고 알렸지만 새 내용이 지금 파일과 다르므로"
	default:
		why = "CLI가 알린 이전 내용이 지금 파일에 없으므로"
	}
	whole.name = fmt.Sprintf("→ %s 새 내용을 모두 표시합니다.\n%s", why, whole.name)
	c.rest = append(c.rest, whole)
}

// acpHolds is true for an input with this text anywhere in it.
func acpHolds(input any, text string) bool {
	switch input := input.(type) {
	case string:
		return input == text
	case []any:
		return slices.ContainsFunc(input, func(item any) bool { return acpHolds(item, text) })
	case map[string]any:
		for _, item := range input {
			if acpHolds(item, text) {
				return true
			}
		}
	}
	return false
}

// now is what a file holds before a change. known is false when it cannot be
// compared; a file that is not there yet is known to be empty.
func (c *acpCard) now(path string) (text string, there, known bool) {
	ends := c.leads(path)
	if len(ends) != 1 {
		return "", false, false
	}
	info, err := os.Stat(ends[0])
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, true
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > acpCompared {
		return "", false, false
	}
	// It may be a pipe by now, which must not hold the request.
	f, err := os.OpenFile(ends[0], os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", false, false
	}
	defer f.Close()
	if info, err = f.Stat(); err != nil || !info.Mode().IsRegular() {
		return "", false, false
	}
	raw, err := io.ReadAll(io.LimitReader(f, acpCompared+1))
	if err != nil || len(raw) > acpCompared {
		return "", false, false
	}
	return string(raw), true, true
}

// lines is the card with what each answer means. whole is false when it does
// not show everything: nobody can allow what the card does not show, so then it
// tells only of the refusal.
func (c *acpCard) lines(answers []string, refusal string) (lines []string, whole bool) {
	var notice []string
	if c.hides {
		notice, answers = []string{"표시할 수 없는 내용이 있으므로 거절만 할 수 있습니다."}, nil
	}
	for _, brief := range []bool{false, true} {
		parts := slices.Concat(notice, c.first, answers, []string{refusal})
		for _, value := range c.rest {
			if brief && value.brief != nil {
				value = *value.brief
			}
			parts = append(parts, value.lines())
		}
		if text := strings.Join(parts, "\n"); len(text) <= acpCardSize {
			return attentionLines(text), !c.hides
		}
	}
	return attentionLines(c.cut(refusal)), false
}

// cut is the card of a request that is too long to be allowed.
func (c *acpCard) cut(refusal string) string {
	const notice = "내용이 너무 길어 모두 표시할 수 없으므로 거절만 할 수 있습니다. 줄인 값에는 전체 길이를 적었습니다.\n"
	first := strings.Join(c.first, "\n")
	if len(first) > acpCardFirst {
		first = fmt.Sprintf("%s\n(여기까지 전체 %d바이트 중 앞부분만 표시)", acpClipped(first, acpCardFirst), len(first))
	}
	first += "\n" + acpClipped(refusal, acpCardShort)
	rest := c.rest
	if len(rest) > acpCardValues {
		var more []string
		for _, value := range rest[acpCardValues-1:] {
			more = append(more, value.name+": "+value.text)
		}
		rest = append(rest[:acpCardValues-1:acpCardValues-1], acpValue{name: fmt.Sprintf("그 밖의 값 %d개", len(more)), text: strings.Join(more, "\n")})
	}
	// Short values take what they need, the others share what is left.
	order := make([]int, len(rest))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(len(rest[a].text), len(rest[b].text)) })
	room, shown := acpCardSize-len(first)-len(notice), make([]string, len(rest))
	for i, at := range order {
		shown[at] = rest[at].fit(room/(len(order)-i) - 1)
		room -= len(shown[at]) + 1
	}
	return notice + strings.Join(append([]string{first}, shown...), "\n")
}

func (v acpValue) lines() string {
	if v.text == "" {
		return v.name
	}
	return acpLines(v.name, v.text)
}

// fit is the value in the room it gets, with a word about what is cut.
func (v acpValue) fit(room int) string {
	if len(v.text) <= room {
		if text := v.lines(); len(text) <= room {
			return text
		}
	}
	name := fmt.Sprintf("%s (전체 %d바이트 중 앞부분만 표시)", v.name, len(v.text))
	return acpClipped(acpLines(name, acpClipped(v.text, room)), max(room, len(name)+1))
}

// acpLines is a text below its name. The lines of a longer one are set in, so
// that none of them passes for a line of the card's own.
func acpLines(name, text string) string {
	if text = visibleText(strings.TrimSuffix(text, "\n")); strings.Contains(text, "\n") {
		text = "\n" + text
	} else {
		text = " " + text
	}
	return name + ":" + strings.ReplaceAll(text, "\n", "\n    ")
}

func acpClipped(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.TrimSuffix(clippedText(text, max(0, limit)), "…")
}

// acpText is an input as it came: a text as it is, anything else as JSON.
func acpText(value any) string {
	if text, _ := value.(string); strings.TrimSpace(text) != "" {
		return text
	}
	var raw bytes.Buffer
	out := json.NewEncoder(&raw)
	out.SetEscapeHTML(false)
	_ = out.Encode(value)
	return strings.TrimSpace(raw.String())
}

func acpName(key string) string {
	if acpPlainName.MatchString(key) {
		return key
	}
	return clippedText(visibleText(strconv.Quote(key)), 200)
}

// acpWord is a path or a command as one word of the request's resources, which
// the web draws without its line breaks. The card shows it whole.
func acpWord(text string) string {
	word := strings.NewReplacer("\n", "⏎ ", "\t", "⇥ ").Replace(visibleText(text))
	if len(word) <= 512 {
		return word
	}
	return fmt.Sprintf("%s (전체 %d바이트)", clippedText(word, 512), len(text))
}
