package ade

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// claudeCard shows what an approval lets happen, all of it. Nothing is cut or
// left out without a word: what this version does not know is shown as it came,
// and a request that cannot be shown whole, or whose place is not certain, is
// refused with a notice that says why.
type claudeCard struct {
	// on is what the tool works on: a command, files, or only the tool's name.
	// The Daemon looks there for other Projects, in a command by its text and
	// for a folder by its path.
	on []any
	// details are the lines about it.
	details []any
	size    int
	// problem is why the request cannot be shown.
	problem string
	// brought are the lines about the file of a skill.
	brought []any
	// folder is where a command starts, "" when nobody can tell.
	folder string
}

const (
	claudeCardPiece = 12 << 10 // the Daemon takes 16 KiB (attentionText)
	claudeCardSize  = 256 << 10
)

func (c *claudeCard) refuse(problem string) { c.problem = cmp.Or(c.problem, problem) }

// pieces cuts a text for the Daemon, at the end of a line where it can.
func claudePieces(text string) (parts []any) {
	for len(text) > claudeCardPiece {
		part := strings.TrimSuffix(clippedText(text, claudeCardPiece), "…")
		if i := strings.LastIndexByte(part, '\n'); i > 0 {
			parts, text = append(parts, part[:i]), text[i+1:]
		} else {
			parts, text = append(parts, part), "(이어서) "+text[len(part):]
		}
	}
	return append(parts, text)
}

// command puts a command on the card: among the details as it is, and as what
// the request is about.
func (c *claudeCard) command(text string) {
	c.add("명령", text)
	if c.problem != "" {
		return
	}
	for _, part := range claudePieces(claudeRunning(visibleText(text))) {
		if low := strings.ToLower(part.(string)); strings.HasPrefix(low, "http") {
			// Of a line that is an address the Daemon drops what follows a "?".
			part = "명령: " + part.(string)
		}
		c.on = append(c.on, part)
	}
}

// claudeCommandLine is a command without the space around it that a shell does
// not see either. Every other sign there is part of a name, and so is a space
// that a backslash keeps.
func claudeCommandLine(text string) string {
	line := strings.Trim(text, " \t\n")
	if rest := strings.TrimLeft(text, " \t\n")[len(line):]; strings.HasSuffix(line, `\`) && rest != "" {
		line += rest[:1]
	}
	return line
}

// claudeRunning is a text for where it is drawn as running text: there only a
// sign tells the line after a comment from the comment, and several spaces, or
// one at the end of a line, from none or one.
func claudeRunning(text string) string {
	var out strings.Builder
	for i := 0; i < len(text); {
		n := len(text[i:]) - len(strings.TrimLeft(text[i:], " "))
		switch {
		case n > 1 || n == 1 && (i+1 == len(text) || text[i+1] == '\n'):
			out.WriteString(strings.Repeat("␣", n))
		case n == 1:
			out.WriteByte(' ')
		default:
			n = 1
			switch text[i] {
			case '\n':
				out.WriteString("⏎\n")
			case '\t':
				out.WriteString("⇥\t")
			default:
				out.WriteByte(text[i])
			}
		}
		i += n
	}
	return out.String()
}

// add puts a text below a name. The lines of a longer one are set in, so that
// none of them passes for a line of ez-code's.
func (c *claudeCard) add(name, text string) {
	if text == "" {
		return
	}
	if strings.TrimSpace(text) == "" {
		text = strconv.Quote(text)
	}
	if text = visibleText(text); strings.Contains(text, "\n") {
		text = "\n" + text
	} else {
		text = " " + text
	}
	if c.size += len(text); c.size > claudeCardSize {
		c.refuse(fmt.Sprintf("내용이 길어 모두 표시할 수 없습니다(%s %d바이트, 한도 %d바이트)", name, len(text), claudeCardSize))
		return
	}
	for line := range strings.SplitSeq(name+":"+strings.ReplaceAll(text, "\n", "\n    "), "\n") {
		c.details = append(c.details, claudePieces(line)...)
	}
}

// change puts what is done to a file on the card, whole, and gives the inputs
// that are shown with it. It is made of these alone and does not say where in
// the file. The conversation draws the same, but not everybody who answers has
// it before them.
func (c *claudeCard) change(tool string, input obj) []string {
	keys := map[string][]string{"Write": {"content"}, "Edit": {"old_string", "new_string"}}[tool]
	if len(keys) == 0 || slices.ContainsFunc(keys, func(key string) bool { _, ok := input[key].(string); return !ok }) {
		return nil
	}
	before, after := str(input["old_string"]), str(input[keys[len(keys)-1]])
	if tool == "Write" {
		before = ""
	}
	var lines []string
	for line := range strings.Lines(before) {
		lines = append(lines, "-"+strings.TrimSuffix(line, "\n"))
	}
	for line := range strings.Lines(after) {
		lines = append(lines, "+"+strings.TrimSuffix(line, "\n"))
	}
	if len(lines) == 0 {
		lines = []string{"(빈 내용)"}
	}
	c.add("변경", strings.Join(lines, "\n"))
	if ends := strings.HasSuffix(after, "\n"); before != "" && after != "" && ends != strings.HasSuffix(before, "\n") {
		c.add("줄 바꿈", map[bool]string{true: "바꾼 내용 뒤에 하나를 더함", false: "바꾼 내용 뒤의 하나를 없애 다음 줄과 이어짐"}[ends])
	}
	return keys
}

// claudeFilled are those of the keys that have a text. Only that can have been
// shown: whatever else is there is for rest.
func claudeFilled(input obj, keys ...string) []string {
	return slices.DeleteFunc(slices.Clone(keys), func(key string) bool { return str(input[key]) == "" })
}

// rest adds what a tool is given besides what was shown.
func (c *claudeCard) rest(input obj, shown ...string) {
	for _, key := range slices.Sorted(maps.Keys(input)) {
		if input[key] == nil || slices.Contains(shown, key) {
			continue
		}
		text, ok := input[key].(string)
		if !ok || text == "" {
			var raw strings.Builder
			out := json.NewEncoder(&raw)
			out.SetEscapeHTML(false)
			_ = out.Encode(input[key])
			text = strings.TrimSpace(raw.String())
		}
		if strings.ContainsFunc(key, func(r rune) bool { return r != '_' && !claudeWordRune(r) }) {
			key = visibleText(strconv.Quote(key))
		}
		c.add(key, text)
	}
}

func claudeWordRune(r rune) bool {
	return r <= unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r))
}

// into puts the card on the request for the Daemon.
func (c *claudeCard) into(payload obj) {
	if len(c.on) > 0 {
		payload["resources"] = c.on
	}
	if len(c.details) > 0 {
		payload["metadata"] = obj{"kind": attentionDetails, "lines": c.details}
	}
}

// What a tool does is known by its name alone: one of an MCP server can have
// any input, and that may look like a command or a path.
var (
	claudeWriters = []string{"Edit", "MultiEdit", "Write", "NotebookEdit"}
	claudeReaders = []string{"Read", "NotebookRead", "Glob", "Grep", "LS", "LSP"}
	// Monitor runs a command in the background and reads what it prints.
	claudeShells = []string{"Bash", "PowerShell", "Monitor"}
	// claudeAlone are asked about each time: other chats are not the same the
	// next time.
	claudeAlone = []string{"SendMessage", "ListAgents"}
	// claudePathKeys are the inputs of the first two that are a path.
	claudePathKeys = []string{"file_path", "notebook_path", "path", "filePath"}
)

// locate is where Claude Code finds a path. Most come resolved; the tools that
// search files send them as the model wrote them and take "~" for the home
// folder of their process. What can mean more than one thing has no place: a
// relative path begins where the last command went to, "~name" is a home for a
// shell and a file for the other tools, and some of them drop the spaces around
// a path.
func (a *claudeAdapter) locate(path string) (string, bool) {
	if rest, ok := strings.CutPrefix(path, "~"); ok && a.home != "" && (rest == "" || rest[0] == '/') {
		path = a.home + rest
	}
	last, _ := utf8.DecodeLastRuneInString(path)
	if !filepath.IsAbs(path) || !utf8.ValidString(path) || strings.ContainsRune(path, utf8.RuneError) || strings.ContainsFunc(path, unicode.IsControl) ||
		unicode.IsSpace(last) || !unicode.IsPrint(last) || !attentionText(path) {
		return "", false
	}
	return filepath.Clean(path), true
}

func claudeIsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// places are the files and folders a request is about: as they are written,
// and where links lead to. problem is why one has no certain place.
func (a *claudeAdapter) places(r obj) (paths []string, problem string) {
	named := []any{}
	if tool := str(r["tool_name"]); slices.Contains(claudeReaders, tool) || slices.Contains(claudeWriters, tool) {
		for _, key := range claudePathKeys {
			named = append(named, object(r["input"])[key])
		}
	}
	for _, v := range append(named, r["blocked_path"]) {
		if v == nil || v == "" {
			continue
		}
		unsure := "경로 ‘" + visibleText(clippedText(cmp.Or(str(v), fmt.Sprint(v)), 240)) + "’이(가) 어디를 가리키는지 확실하지 않습니다. "
		path, ok := a.locate(str(v))
		if !ok {
			return nil, unsure + "절대 경로가 필요합니다"
		}
		end, ok := linkEnd(path)
		if !ok {
			return nil, unsure + "경로에 있는 링크나 폴더를 끝까지 확인할 수 없습니다"
		}
		for _, form := range []string{path, end} {
			if !slices.Contains(paths, form) {
				paths = append(paths, form)
			}
		}
	}
	return paths, ""
}

// claudeWithin is true for a folder and what is below it.
func claudeWithin(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

// foreign is the folder of another Project a path is in, one that the user has
// not let this one use, whether or not they let the session read there. The
// Daemon has the session's rules name the folders of both kinds, the deepest
// last.
func (c *claudeChat) foreign(path string) string {
	for _, v := range slices.Backward(c.permissions) {
		rule := object(v)
		dir, ok := strings.CutSuffix(str(rule["resource"]), "/*")
		switch {
		case !ok || !claudeWithin(dir, path):
		case rule["action"] == scopeUsable:
			return ""
		case rule["action"] != "external_directory":
		case rule["effect"] == "ask":
			return dir
		case claudeWithin(dir, c.dir):
			return "" // the session's own folder, below that of another Project
		}
	}
	return ""
}

// holdsForeign is true for a folder with one of another Project in it.
func (c *claudeChat) holdsForeign(dir string) bool {
	return slices.ContainsFunc(c.permissions, func(v any) bool {
		other, ok := strings.CutSuffix(str(object(v)["resource"]), "/*")
		return ok && object(v)["action"] == "external_directory" && claudeWithin(dir, other) && c.foreign(other) != ""
	})
}

// grantable reports whether a lasting grant can name this folder: a rule is a
// pattern, which must open no other one, and never what is of another Project.
func (c *claudeChat) grantable(dir string) bool {
	return filepath.IsAbs(dir) && dir != "/" && !claudePattern(dir) && c.foreign(dir) == "" && !c.holdsForeign(dir)
}

func claudePattern(dir string) bool { return strings.ContainsAny(dir, `*?[]{}!\()`) }

// claudeOpens is the folder that a rule lets the tools for files into, for a
// session in dir.
func claudeOpens(home, dir, pattern string) string {
	path := dir + "/" + pattern
	switch {
	case pattern == "" || home == "":
		return "/" // everywhere, or nobody knows where
	case strings.HasPrefix(pattern, "//"):
		path = pattern[1:]
	case strings.HasPrefix(pattern, "~/"):
		path = home + pattern[1:]
	}
	return filepath.Clean(strings.TrimSuffix(path, "/**"))
}

// names are the folders of other Projects that are written anywhere in the
// input of a tool. For a tool whose input ez-code cannot read that is all it
// can go by, as the Daemon does for a command.
func (c *claudeChat) names(home string, input any) (found []string) {
	forms := map[string]string{c.dir: c.dir}
	for _, v := range c.permissions {
		rule := object(v)
		if dir, ok := strings.CutSuffix(str(rule["resource"]), "/*"); ok && (rule["action"] == "external_directory" || rule["action"] == scopeUsable) {
			forms[dir] = dir
		}
	}
	for _, dir := range slices.Collect(maps.Keys(forms)) {
		if below, ok := strings.CutPrefix(dir, home); ok && home != "" && strings.HasPrefix(below, "/") {
			forms["~"+below], forms["$HOME"+below], forms["${HOME}"+below] = dir, dir, dir
		}
	}
	// The longest first: the session's own folder can be below another one, or
	// have a name that only goes on after that of another.
	order := slices.SortedFunc(maps.Keys(forms), func(x, y string) int { return cmp.Or(len(y)-len(x), cmp.Compare(x, y)) })
	look := func(s string) {
		text := []byte(s)
		for _, form := range order {
			for from := 0; ; {
				at := bytes.Index(text[from:], []byte(form))
				if at < 0 {
					break
				}
				at, from = from+at, from+at+len(form)
				if after, _ := utf8.DecodeRune(bytes.TrimPrefix(text[from:], []byte("."))); after == '_' || after == '-' || claudeWordRune(after) {
					continue // the name goes on
				}
				if dir := c.foreign(forms[form]); dir != "" && !slices.Contains(found, dir) {
					found = append(found, dir)
				}
				clear(text[at:from])
			}
		}
	}
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			look(v)
			if plain, err := url.PathUnescape(v); err == nil && plain != v {
				look(plain) // the address of a file
			}
		case []any:
			for _, item := range v {
				walk(item)
			}
		case obj:
			for _, key := range slices.Sorted(maps.Keys(v)) {
				look(key)
				walk(v[key])
			}
		}
	}
	walk(input)
	return found
}

// approval puts the use of a tool on a card. What decides comes first: the
// command, the path or the tool, and what is done. The model's own words come
// last and under its name. The two actions with an English name are those the
// Daemon holds against the Project boundary. made says that there is no file at
// these paths yet.
func (c *claudeChat) approval(card *claudeCard, r, payload obj, home string, paths []string, made bool, grant claudeGrant) func(pendingAttentionAnswer) obj {
	tool, input := str(r["tool_name"]), object(r["input"])
	reads, writes := slices.Contains(claudeReaders, tool), slices.Contains(claudeWriters, tool)
	command := str(input["command"])
	runs := slices.Contains(claudeShells, tool) && strings.TrimSpace(command) != ""

	if runs && card.folder != "" && (!claudeWithin(c.dir, card.folder) || c.foreign(card.folder) != "") {
		paths = append(paths, card.folder)
	}
	if !writes { // the text of a file may tell of any folder
		for _, dir := range c.names(home, input) {
			if !slices.ContainsFunc(paths, func(path string) bool { return claudeWithin(dir, path) }) {
				paths = append(paths, dir)
			}
		}
	}
	outside, foreign := false, ""
	for _, path := range paths {
		outside, foreign = outside || !claudeWithin(c.dir, path), cmp.Or(foreign, c.foreign(path))
	}
	if foreign != "" || slices.ContainsFunc(grant.folders, func(dir string) bool { return !c.grantable(dir) }) {
		// What reaches into another Project is approved one by one. The Daemon
		// adds a grant for the session where one is possible.
		grant = claudeGrant{}
	}

	if slices.Contains(claudeAlone, tool) {
		grant = claudeGrant{}
	}

	name, about := visibleText(tool), ""
	kind := cmp.Or(map[string]string{"WebFetch": "웹 페이지 읽기", "WebSearch": "웹 검색", "Skill": "스킬 실행"}[tool], "도구 실행")
	switch {
	case strings.HasPrefix(tool, "mcp__"):
		name, kind = claudeServerTool(r), "MCP 도구 실행"
	case tool == "Skill":
		name = cmp.Or(visibleText(str(input["skill"])), name)
	case reads:
		kind = "파일 읽기"
	case writes:
		kind = "파일 변경"
	}
	switch {
	case runs:
		payload["action"] = "shell"
		card.command(claudeCommandLine(command))
		if card.folder != "" && card.folder != c.dir {
			card.add("폴더", card.folder)
		}
		for _, path := range paths {
			where := ""
			if c.foreign(path) != "" {
				where = "다른 Project의 경로"
			} else if !claudeWithin(c.dir, path) {
				where = "세션 폴더 밖의 경로"
			}
			if where != "" {
				card.on = append(card.on, where+": "+path)
				card.add(where, path)
			}
		}
		if tool != "Bash" {
			card.add("도구", name)
		}
		shown := claudeFilled(input, "command", "description")
		for _, option := range [][2]string{{"dangerouslyDisableSandbox", "샌드박스 없이"}, {"run_in_background", "백그라운드에서"}} {
			if input[option[0]] == true {
				shown = append(shown, option[0])
				card.add("실행", option[1])
			}
		}
		about = str(input["description"])
		card.rest(input, shown...)
	case tool == "SendMessage":
		payload["action"] = "다른 대화로 메시지 보내기"
		to, shown := cmp.Or(visibleText(str(input["to"])), "(없음)"), claudeFilled(input, "to", "message")
		card.on = []any{to}
		card.add("받는 대화", to)
		card.add("주의", "이 세션에서 지금 실행한 보조 에이전트의 ID가 아닙니다. 이 세션 밖의 다른 Claude Code 대화로 갈 수 있고, 받은 대화는 자기 폴더와 권한으로 작업을 시작할 수 있습니다.")
		card.add("메시지", str(input["message"]))
		for copied, of := range map[string]string{"recipient": "to", "content": "message"} {
			if text := str(input[copied]); text == str(input[of]) {
				shown = append(shown, claudeFilled(input, copied)...)
			}
		}
		card.rest(input, shown...)
	case tool == "ListAgents":
		payload["action"] = "다른 대화 목록 보기"
		card.on = []any{name}
		card.add("도구", name)
		card.add("주의", "이 컴퓨터에서 실행 중인 다른 Claude Code 대화의 이름과 상태를 에이전트에 보여 줍니다. 다른 Project의 대화도 포함됩니다.")
		card.rest(input)
	case foreign != "" || reads && outside:
		payload["action"] = "external_directory"
		card.files("경로", paths)
		card.add(kind, name)
		c.given(card, r, reads || writes, made)
		switch {
		case reads && foreign != "":
			if !claudePattern(foreign) { // see rules
				grant.words = []any{foreign + "/*"}
			}
		case reads:
			dir := paths[len(paths)-1]
			if !slices.Contains([]string{"Glob", "Grep", "LS"}, tool) {
				dir = filepath.Dir(dir)
			}
			grant = claudeGrant{}
			if rule := "/" + dir + "/**"; c.grantable(dir) {
				grant.updates = []any{obj{"type": "addRules", "behavior": "allow", "destination": "session", "rules": []any{obj{"toolName": "Read", "ruleContent": rule}}}}
				grant.words, grant.rules = []any{dir + "/*"}, []string{"Read(" + rule + ")"}
			}
		}
	case writes && len(paths) > 0:
		payload["action"] = kind
		card.files("파일", paths)
		card.add("도구", name)
		if outside {
			card.add("위치", "세션 폴더 밖")
		}
		c.given(card, r, true, made)
	default:
		payload["action"] = kind
		card.on = []any{name}
		card.add(kind, name)
		c.given(card, r, false, made)
	}
	if card.details = append(card.details, card.brought...); tool == "Skill" {
		// The suggestion of Claude Code would not hold against ez-code's rule to
		// ask (see rules), and can cover more than this one.
		grant = claudeGrant{}
		if skill := strings.TrimPrefix(str(input["skill"]), "/"); skill != "" && foreign == "" && r["suppress_always_allow_rule"] != true {
			grant.words, grant.skill = claudeSkillWords(skill), skill
		}
	}
	if tool == "" {
		card.refuse("도구의 이름이 없습니다")
	}
	card.add("이유", str(r["decision_reason"]))
	if agent := str(r["agent_id"]); agent != "" {
		if t := c.log.tasks[agent]; t != nil {
			agent = cmp.Or(t.title, t.agent, t.id)
		}
		card.add("보조 에이전트", agent)
	}
	card.add("모델의 설명", about)
	card.into(payload)
	reach := obj{"directory": c.dir, "paths": paths}
	if runs {
		reach["commands"], reach["unknown"] = []string{command}, card.folder == ""
		if card.folder != c.dir {
			reach["workdir"] = card.folder
		}
	} else if !reads && !writes {
		texts, _ := textsIn(input) // a longer one is refused
		reach["texts"], reach["workdir"] = texts, startIn(input)
	}
	payload["reach"] = reach
	if len(grant.words) > 0 {
		payload["save"] = grant.words
	}
	return func(answer pendingAttentionAnswer) obj {
		switch {
		case answer.Action == "once":
			return claudeAllow(r)
		case answer.Action == "always" && len(grant.words) > 0:
			for _, rule := range grant.rules {
				if !slices.Contains(c.granted, rule) {
					c.granted = append(c.granted, rule)
				}
			}
			if grant.skill != "" {
				c.skills = append(c.skills, grant.skill)
			}
			return claudeAllow(r, grant.updates...)
		}
		return claudeDeny(claudeRefused)
	}
}

// files are the paths a request is about.
func (c *claudeCard) files(name string, paths []string) {
	for _, path := range paths {
		c.on = append(c.on, path)
		c.add(name, path)
	}
}

// given adds what a tool is given: of one for files whose paths are shown the
// change, and what is left.
func (c *claudeChat) given(card *claudeCard, r obj, files, made bool) {
	tool, input, shown := str(r["tool_name"]), object(r["input"]), []string{}
	if files {
		switch {
		case made && (tool == "Write" || tool == "Edit" && input["old_string"] == ""):
			card.add("대상", "새 파일을 만듦")
		case tool == "Write":
			card.add("대상", "이미 있는 파일의 내용을 모두 바꿈") // the change reads like an addition
		}
		shown = slices.Concat(claudePathKeys, card.change(tool, input))
	}
	if tool == "Skill" {
		shown = append(shown, "skill")
	}
	shown = claudeFilled(input, shown...)
	if tool == "Edit" && input["replace_all"] == false {
		shown = append(shown, "replace_all") // as without it
	}
	card.rest(input, shown...)
	if !files {
		card.add("도구의 설명", str(r["description"]))
	}
}

// placeOnly reports whether Claude Code asks about nothing but the place of the
// files: what the tool does there it would do in the session's own folder
// without a question. It names one reason of several, so a rule of ez-code's
// counts only when nobody else has one for such a tool, and never for a change:
// that can be to a file Claude Code guards by itself. Called with
// claudeAdapter.mu held.
func (p *claudeProcess) placeOnly(r obj) bool {
	away := r["decision_reason_type"] == "workingDir"
	ours := func(tools ...string) bool {
		return r["decision_reason_type"] == "rule" && r["decision_reason_rule_source"] == "flagSettings" && p.guards != nil &&
			!slices.ContainsFunc(p.guards, func(tool string) bool { return slices.Contains(tools, tool) || strings.Contains(tool, "*") })
	}
	mode := p.mode(p.launch.mode)
	switch tool := str(r["tool_name"]); {
	case slices.Contains(claudeReaders, tool):
		return away || ours(claudeReaders...)
	case slices.Contains(claudeWriters, tool):
		return away && (mode == "acceptEdits" || mode == "bypassPermissions")
	case slices.Contains(claudeShells, tool):
		return mode == "bypassPermissions" && ours(claudeShells...)
	}
	return false
}

// claudeGuards are the tools that rules of the user's, the repository's or an
// administrator's ask about, or nil when that is not known.
func claudeGuards(settings obj) (tools []string) {
	for _, v := range rows(settings["sources"]) {
		source := object(v)
		if tools == nil {
			tools = []string{}
		}
		if source["source"] == "flagSettings" {
			continue // ez-code's own
		}
		for _, rule := range rows(object(object(source["settings"])["permissions"])["ask"]) {
			tool, _, _ := strings.Cut(str(rule), "(")
			tools = append(tools, tool)
		}
	}
	return tools
}

// claudeServerTool is a tool of an MCP server by the name of the server, as the
// user has it, and its own.
func claudeServerTool(r obj) string {
	tool := str(r["tool_name"])
	server, name, _ := strings.Cut(strings.TrimPrefix(tool, "mcp__"), "__")
	if known := str(object(r["mcp_server"])["name"]); known != "" && known != server {
		server, name = known, tool // which part of it is the tool's is not certain
	}
	return visibleText(server + " · " + name)
}

// claudeGrant is what "always" gives.
type claudeGrant struct {
	updates, words []any    // for Claude Code, and for the user
	rules          []string // for the next process of the chat
	folders        []string // that it opens, and where links lead to from there
	skill          string   // that ez-code no longer asks about
}

func (g *claudeGrant) open(dir string) {
	end, _ := linkEnd(dir)
	g.folders = append(g.folders, dir, end)
}

// claudeLasting is the grant Claude Code suggests, but for the session alone:
// its own dialog would write most of it into a settings file of the repository.
// A suggestion that has no words here is not offered, and nor are the others
// then.
func claudeLasting(r obj, home, dir string) (g claudeGrant) {
	list := rows(r["permission_suggestions"])
	if r["suppress_always_allow_rule"] == true {
		return claudeGrant{} // as for a skill that brings its own hooks
	}
	if only := slices.DeleteFunc(slices.Clone(list), func(v any) bool { return object(v)["type"] != "addRules" }); len(only) > 0 {
		// A rule covers the command. The mode that comes with it for some would
		// accept every other change to a file as well.
		list = only
	}
	for _, v := range list {
		s := object(v)
		update := obj{"type": s["type"], "destination": "session"}
		switch s["type"] {
		case "addRules":
			list := []any{}
			for _, v := range rows(s["rules"]) {
				name, content := str(object(v)["toolName"]), str(object(v)["ruleContent"])
				if slices.Contains(claudeReaders, name) || slices.Contains(claudeWriters, name) {
					g.open(claudeOpens(home, dir, content))
				}
				rule := obj{"toolName": name}
				if content != "" {
					rule["ruleContent"] = content
					name += "(" + content + ")"
				}
				list = append(list, rule)
				g.rules = append(g.rules, name)
				g.words = append(g.words, "이 세션에서 묻지 않음: "+claudeRunning(visibleText(name)))
			}
			if len(list) == 0 || s["behavior"] != "allow" {
				return claudeGrant{}
			}
			update["rules"], update["behavior"] = list, "allow"
		case "setMode":
			mode := claudeModeName(str(s["mode"]), "")
			if mode == claudeDefault || mode == "bypassPermissions" || claudeModeTexts[mode] == "" {
				return claudeGrant{}
			}
			update["mode"] = s["mode"]
			g.words = append(g.words, "이 세션의 모드를 ‘"+claudeModeTexts[mode]+"’(으)로 바꿈: "+claudeModeEffects[mode])
		case "addDirectories":
			for _, v := range rows(s["directories"]) {
				g.open(str(v))
				g.rules = append(g.rules, "Read(/"+str(v)+"/**)")
				g.words = append(g.words, "이 세션의 작업 폴더에 추가: "+claudeRunning(visibleText(str(v))))
			}
			update["directories"] = s["directories"]
		default:
			return claudeGrant{}
		}
		g.updates = append(g.updates, update)
	}
	return g
}

// rules are what the Daemon and the user set for this session, as Claude
// Code's own permission rules. There asking wins over allowing wherever both
// match, whatever their order; among the Daemon's the last one decides. A
// folder that is allowed again later therefore gets no rule to ask. One that has
// folders in it that the session may use, its own or those of a Project the user
// allowed, gets them for what lies beside these: with a rule for all of it
// Claude Code would ask for every file. It does where no pattern can tell them
// apart, and for commands it always does. Monitor goes by the rules for Bash and
// takes no pattern of its own, PowerShell does.
//
// Claude Code itself lets an agent write to other chats, and loads a skill
// whose text runs commands. In the mode that asks nobody it refuses whatever a
// rule asks about.
func (c *claudeChat) rules(tools bool) obj {
	ask, allow := []string{"SendMessage", "ListAgents", "Skill"}, []string{}
	if tools {
		// While ez-code offers its tools no other server gets their name.
		allow = append(allow, "mcp__"+claudeTools)
	}
	for i, v := range c.permissions {
		rule := object(v)
		resource := str(rule["resource"])
		dir, isDir := strings.CutSuffix(resource, "/*")
		switch {
		case rule["action"] == "shell" && rule["effect"] == "ask":
			ask = append(ask, "Bash("+resource+")", "PowerShell("+resource+")")
		case !isDir || rule["action"] != "external_directory" && rule["action"] != scopeUsable:
		case rule["effect"] == "allow" && !claudeWithin(c.dir, dir):
			// The rest Claude Code asks about as it does in the session's own
			// folder, or for the place alone (see placeOnly).
			if read := "Read(/" + dir + "/**)"; !claudePattern(dir) && !slices.Contains(allow, read) {
				allow = append(allow, read)
			}
		case rule["effect"] == "ask" && dir != c.dir && !slices.ContainsFunc(c.permissions[i+1:], func(v any) bool {
			later := object(v)
			above, ok := strings.CutSuffix(str(later["resource"]), "/*")
			return ok && later["action"] == "external_directory" && later["effect"] == "allow" && claudeWithin(above, dir)
		}):
			if inner := c.usableBelow(dir); len(inner) > 0 {
				for _, pattern := range claudeBeside(dir, inner...) {
					ask = append(ask, "Read("+pattern+")", "Edit("+pattern+")")
				}
				continue
			}
			// A bracket would start a choice of letters in such a pattern, and
			// a backslash would take the letter after it for itself.
			dir = strings.NewReplacer("[", "*", "]", "*", `\`, "*").Replace(dir)
			ask = append(ask, "Read(/"+dir+"/**)", "Edit(/"+dir+"/**)")
		}
	}
	return obj{"ask": ask, "allow": append(allow, c.granted...)}
}

// usableBelow are the folders inside of dir that the session may use and that
// patterns can tell from what is beside them. When its own is there and they
// cannot, it is nothing.
func (c *claudeChat) usableBelow(dir string) (inner []string) {
	if claudeWithin(dir, c.dir) {
		if !claudeTells(dir, c.dir) {
			return nil
		}
		inner = append(inner, c.dir)
	}
	for _, v := range c.permissions {
		rule := object(v)
		if below, ok := strings.CutSuffix(str(rule["resource"]), "/*"); ok && rule["action"] == scopeUsable && claudeTells(dir, below) && !slices.Contains(inner, below) {
			inner = append(inner, below)
		}
	}
	return inner
}

// claudeSigns mean something in the pattern of a rule, and nothing takes that
// from them.
const claudeSigns = `*?[]\`

// claudeTells reports whether claudeBeside can leave inner out of outer: no name
// on the way has a sign that means something in a pattern, or one beyond what a
// choice of letters can name.
func claudeTells(outer, inner string) bool {
	return outer != inner && claudeWithin(outer, inner) && !strings.ContainsAny(inner, claudeSigns) &&
		!strings.ContainsFunc(inner, func(r rune) bool { return unicode.IsControl(r) || r >= 0xd7ff })
}

// claudeBeside are the patterns for all that lies in outer but in none of the
// inner folders, which claudeTells apart from it. Claude Code knows no exception
// to a rule and no "none of these letters", but a choice of letters: at each
// letter of the ways down there is a pattern for every other one.
//
// It takes no notice of case. So two names beside a way remain that no rule can
// tell from it: the same one in other case, and one with a bracket or a
// backslash in place of a "z".
func claudeBeside(outer string, inner ...string) (patterns []string) {
	ways := map[string][]string{} // the folders below each one, by its first name
	for _, dir := range inner {
		if below, err := filepath.Rel(outer, dir); err == nil {
			name, _, _ := strings.Cut(below, "/")
			ways[name] = append(ways[name], dir)
		}
	}
	names := slices.Sorted(maps.Keys(ways))
	fold := func(s string) string { return strings.ToLower(strings.ToUpper(s)) }
	// What a name can begin with, what comes next in one of them, and whether
	// one ends there.
	next, whole := map[string][]rune{}, map[string]bool{}
	for _, name := range names {
		for i, letter := range name {
			next[fold(name[:i])] = append(next[fold(name[:i])], letter)
		}
		whole[fold(name)] = true
	}
	at, seen := "/"+strings.TrimSuffix(outer, "/")+"/", map[string]bool{}
	for _, name := range names {
		for i := 0; i <= len(name); i++ {
			begun := fold(name[:i])
			if i < len(name) && !utf8.RuneStart(name[i]) || seen[begun] {
				continue
			}
			seen[begun] = true
			if i > 0 && !whole[begun] {
				patterns = append(patterns, at+name[:i])
			}
			if letters := next[begun]; len(letters) > 0 {
				patterns = append(patterns, at+name[:i]+claudeOthers(letters...)+"*")
			} else {
				patterns = append(patterns, at+name+"?*")
			}
		}
	}
	for _, name := range names {
		if dir := filepath.Join(outer, name); !slices.Contains(ways[name], dir) {
			patterns = append(patterns, claudeBeside(dir, ways[name]...)...)
		}
	}
	return patterns
}

// claudeOthers is the choice of every letter but these. A sign that means
// something in a choice stands only between two others.
func claudeOthers(letters ...rune) string {
	leave := []rune{'-', '/', 0x10000}
	for _, letter := range letters {
		leave = append(leave, letter, unicode.ToUpper(letter), unicode.ToLower(letter))
	}
	slices.Sort(leave)
	var out strings.Builder
	out.WriteByte('[')
	if !slices.Contains(letters, '-') {
		out.WriteByte('-') // it stands for itself only here
	}
	low := rune(1)
	for _, r := range leave {
		high := r - 1
		for low <= high && strings.ContainsRune(claudeSigns, low) {
			low++
		}
		for low <= high && strings.ContainsRune(claudeSigns, high) {
			high--
		}
		if low <= high {
			out.WriteString(string(low) + "-" + string(high))
		}
		low = max(low, r+1)
	}
	out.WriteByte(']')
	return out.String()
}
