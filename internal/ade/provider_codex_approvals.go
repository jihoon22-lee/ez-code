package ade

import (
	"cmp"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The user answers for what an approval lets happen, so its card shows all of
// it. Nothing is cut or left out without a word: what is long takes several
// lines, what this version does not know is shown as it came, and a request
// that cannot be shown whole is refused with a notice that says why.
type codexCard struct {
	lines []any
	size  int
	// problem is the reason why the request cannot be shown.
	problem string
	reach   attentionReach
}

const (
	// One line may have 16 KiB (attentionText); escapes are written before.
	codexCardLine = 12 << 10
	codexCardSize = 256 << 10
)

// add shows a text of Codex, the model or an MCP server. The label in front of
// it is ez-code's: no line starts with words of somebody else, and none is
// broken, so nothing in the text can pass for another line of the card.
func (c *codexCard) add(label, text string) {
	if text == "" {
		return
	}
	text = codexLine(text)
	if c.size += len(text); c.size > codexCardSize {
		c.refuse("표시할 수 있는 길이를 넘는 내용")
		return
	}
	for more := ""; ; more = " (이어서)" {
		part := text
		if len(text) > codexCardLine {
			part = strings.TrimSuffix(clippedText(text, codexCardLine), "…")
		}
		c.lines = append(c.lines, label+more+": "+part)
		if text = text[len(part):]; text == "" {
			return
		}
	}
}

// path adds a path and, when links lead it elsewhere, the place it really is.
func (c *codexCard) path(label, path, dir string) {
	c.add(label, path)
	c.leads(path, dir, dir)
	c.uses(path, dir)
}

// uses notes a path for the Daemon, counted from the folder at.
func (c *codexCard) uses(path, at string) {
	if !filepath.IsAbs(path) && at != "" {
		path = at + "/" + path
	}
	c.reach.Paths = append(c.reach.Paths, path)
}

// leads takes a path from the folder at. Only for the session's own folder it
// goes without saying where a link to it leads.
func (c *codexCard) leads(path, at, dir string) {
	ends := codexEnds(at, path)
	if len(ends) == 0 {
		c.note("→ 이 경로가 실제로 어디를 가리키는지 확인하지 못했습니다.")
	}
	plain := path
	if !filepath.IsAbs(path) {
		plain = at + "/" + path
	}
	plain = filepath.Clean(plain)
	folder, _ := linkEnd(dir)
	below, inside := strings.CutPrefix(plain+"/", filepath.Clean(dir)+"/")
	for _, end := range ends {
		if end != plain && (!inside || end != filepath.Join(folder, below)) {
			c.add("→ 실제 위치", end)
		}
	}
}

// note is a line of ez-code's own.
func (c *codexCard) note(text string) { c.lines = append(c.lines, text) }

func (c *codexCard) refuse(problem string) { c.problem = cmp.Or(c.problem, problem) }

// rest shows what a request has beyond the known keys.
func (c *codexCard) rest(p obj, known ...string) {
	for _, key := range slices.Sorted(maps.Keys(p)) {
		switch {
		case p[key] == nil || slices.Contains(known, key):
		case !codexKey.MatchString(key):
			c.refuse("ez-code가 모르는 이름의 항목")
		default:
			c.add(key, codexExact(p[key]))
		}
	}
}

// A key that could be read as a label of ez-code is not one of Codex.
var codexKey = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)

// place shows where a request applies when that is not the session's folder.
func (c *codexCard) place(p obj, dir string) {
	if cwd := str(p["cwd"]); cwd != "" && (dir == "" || filepath.Clean(cwd) != filepath.Clean(dir)) {
		c.path("폴더", cwd, dir)
	}
	if where := str(p["environmentId"]); where != "local" {
		c.add("실행 환경", where)
	}
}

// codexLine is a text on one line of a card. The web draws a line break or a
// tab as a space, and several spaces as one: the command after a comment would
// look like a part of it. The signs for them are themselves written out.
func codexLine(text string) string {
	var out strings.Builder
	runes := []rune(visibleText(text))
	space := func(i int) bool { return i < 0 || i == len(runes) || runes[i] == ' ' }
	for i, r := range runes {
		switch {
		case r == '\n':
			out.WriteRune('⏎')
		case r == '\t':
			out.WriteRune('⇥')
		case r == ' ' && (space(i-1) || space(i+1)):
			out.WriteRune('␣')
		case r == '⏎' || r == '⇥' || r == '␣':
			fmt.Fprintf(&out, `\u{%x}`, r)
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}

// codexDecision answers an approval with what the server offers. Codex would
// also write a rule into the user's profile to never ask again; ez-code leaves
// that profile alone, so "always" lasts as long as the session. Without words
// for what it covers it is not offered.
func codexDecision(p, payload obj, covers string) func(pendingAttentionAnswer) obj {
	offered, listed := p["availableDecisions"].([]any)
	session := covers != "" && (!listed || slices.Contains(offered, any("acceptForSession")))
	if session {
		payload["save"] = []any{covers}
	}
	return func(answer pendingAttentionAnswer) obj {
		switch {
		case answer.Action == "once":
			return obj{"decision": "accept"}
		case answer.Action == "always" && session:
			return obj{"decision": "acceptForSession"}
		}
		// The list may only offer "cancel", which stops the turn as well.
		// Refusing one command is always understood and lets it go on.
		return obj{"decision": "decline"}
	}
}

var codexRequestKeys = []string{"threadId", "turnId", "itemId", "startedAtMs", "reason", "cwd", "environmentId"}

// The shells whose name is as good as showing them. Another program of the
// same name could do anything with the script.
var codexShells = []string{"/bin/bash", "/usr/bin/bash", "/bin/sh", "/usr/bin/sh", "/bin/zsh", "/usr/bin/zsh"}

func codexCommandApproval(c *codexCard, p, payload obj, dir string) func(pendingAttentionAnswer) obj {
	payload["action"] = "명령 실행"
	covers := "이 세션에서 위와 같은 명령을 같은 폴더에서 실행"
	network := object(p["networkApprovalContext"])
	if network != nil {
		host := str(network["host"])
		if host == "" {
			c.refuse("접근할 주소가 없는 네트워크 요청")
		}
		payload["action"] = "네트워크 접근"
		covers = "이 세션에서 위의 주소에 접근"
		c.add("주소", str(network["protocol"])+"://"+host)
		c.rest(network, "host", "protocol")
	}
	label, command := "명령", str(p["command"])
	switch kind := str(p["kind"]); kind {
	case "", "command":
		command = codexCommand(command, func(shell string) bool { return slices.Contains(codexShells, shell) })
	case "humanCommand": // for a person to decide, each one by itself
		covers, c.reach.Person = "", true
	case "writeStdin":
		label, payload["action"], covers = "입력", "실행 중인 명령에 입력", ""
	default:
		c.refuse("ez-code가 모르는 종류의 명령")
	}
	if strings.TrimSpace(command) == "" && network == nil {
		c.refuse("내용이 없는 명령")
	}
	c.add(label, command)
	c.reach.Workdir = str(p["cwd"])
	switch {
	case p["kind"] == "writeStdin": // read by whatever program runs
		c.reach.Texts, c.reach.Unknown = append(c.reach.Texts, command), true
	case strings.TrimSpace(command) != "":
		c.reach.Commands = append(c.reach.Commands, command)
	}
	c.place(p, dir)
	if extra := object(p["additionalPermissions"]); extra != nil {
		codexAccess(c, extra, cmp.Or(str(p["cwd"]), dir), dir)
	}
	c.add("이유", str(p["reason"]))
	// The actions are Codex' reading of the command above. The amendments are
	// rules for the user's profile, which ez-code never accepts.
	c.rest(p, append([]string{"kind", "approvalId", "command", "commandActions", "networkApprovalContext", "additionalPermissions",
		"proposedExecpolicyAmendment", "proposedNetworkPolicyAmendments", "availableDecisions"}, codexRequestKeys...)...)
	return codexDecision(p, payload, covers)
}

// codexChangeApproval shows the files of the change, which the request itself
// does not name: they are in the item it is about.
func codexChangeApproval(c *codexCard, p, payload obj, change *codexItem, dir string) func(pendingAttentionAnswer) obj {
	payload["action"] = "파일 변경"
	if change == nil || change.done || len(change.edits) == 0 {
		c.refuse("바꿀 파일을 모두 알 수 없는 변경")
	} else {
		change.look(dir)
		var inside []codexEdit
		for _, edit := range change.edits {
			if codexWithin(dir, edit.path) {
				inside = append(inside, edit)
			} else {
				c.path("세션 폴더 밖 "+change.label(edit), edit.path, dir)
			}
		}
		for _, edit := range inside {
			c.path(change.label(edit), edit.path, dir)
		}
		if object(object(change.part["state"])["metadata"])["truncated"] == true {
			c.note("변경 내용이 길어 대화에는 앞부분만 보입니다.")
		}
	}
	covers := "이 세션에서 위의 파일을 다시 변경"
	if root := str(p["grantRoot"]); root != "" {
		c.path("쓰기 허용 범위", root, dir)
		covers = "이 세션에서 위의 파일과 쓰기 허용 범위 전체를 변경"
	}
	c.place(p, dir)
	c.add("이유", str(p["reason"]))
	c.rest(p, append([]string{"grantRoot", "availableDecisions"}, codexRequestKeys...)...)
	return codexDecision(p, payload, covers)
}

// codexWithin is true for a path that ends below the folder, whatever links are
// on the way. An unknown folder has none, and neither has an unknown end.
func codexWithin(dir, path string) bool {
	folder, known := linkEnd(dir)
	ends := codexEnds(dir, path)
	return dir != "" && known && len(ends) > 0 && !slices.ContainsFunc(ends, func(end string) bool {
		rel, err := filepath.Rel(folder, end)
		return err != nil || !filepath.IsLocal(rel)
	})
}

func codexEnds(dir, path string) []string {
	switch {
	case filepath.IsAbs(path):
		return pathEnds(path)
	case dir == "":
		return nil
	}
	return pathEnds(dir + "/" + path)
}

func codexPermissionApproval(c *codexCard, p, payload obj, dir string) func(pendingAttentionAnswer) obj {
	payload["onceScope"] = "turn"
	payload["action"], payload["save"] = "추가 권한", []any{"이 세션 동안 위의 권한"}
	shown := codexAccess(c, object(p["permissions"]), cmp.Or(str(p["cwd"]), dir), dir)
	if len(shown) == 0 {
		c.refuse("내용이 없는 권한 요청")
	}
	c.note("이번만 허용해도 이번 실행이 끝날 때까지 유지됩니다.")
	c.place(p, dir)
	c.add("이유", str(p["reason"]))
	c.rest(p, append([]string{"permissions"}, codexRequestKeys...)...)
	return func(answer pendingAttentionAnswer) obj {
		switch answer.Action {
		case "once":
			return obj{"permissions": shown, "scope": "turn"}
		case "always":
			return obj{"permissions": shown, "scope": "session"}
		}
		return obj{"permissions": obj{}, "scope": "turn"}
	}
}

// codexAccess shows permissions and returns those it has shown, which is all
// that is ever granted. One it does not know refuses the request. at is where
// the request applies, which need not be the session's folder.
func codexAccess(c *codexCard, wants obj, at, dir string) obj {
	shown := obj{}
	unknown := func(key string, value any) {
		c.refuse("ez-code가 모르는 권한 ‘" + codexLine(clippedText(key+" "+codexExact(value), 200)) + "’")
	}
	for _, key := range slices.Sorted(maps.Keys(wants)) {
		value := wants[key]
		switch {
		case value == nil:
		case key == "network":
			network := object(value)
			for name, v := range network {
				if _, isBool := v.(bool); name != "enabled" || v != nil && !isBool {
					unknown(key, value)
				}
			}
			if network == nil {
				unknown(key, value)
			} else if network["enabled"] == true {
				c.note("네트워크 접근")
				shown[key] = obj{"enabled": true}
			}
		case key == "fileSystem":
			if files := codexFileAccess(c, object(value), at, dir, unknown); len(files) > 0 {
				shown[key] = files
			} else if object(value) == nil {
				unknown(key, value)
			}
		default:
			unknown(key, value)
		}
	}
	return shown
}

func codexFileAccess(c *codexCard, wants obj, at, dir string, unknown func(string, any)) obj {
	names := map[string]string{"read": "읽기", "write": "쓰기", "deny": "접근 금지"}
	shown := obj{}
	for _, key := range slices.Sorted(maps.Keys(wants)) {
		value := wants[key]
		if value == nil {
			continue
		}
		list, isList := value.([]any)
		switch key {
		case "read", "write", "entries":
			if !isList {
				unknown(key, value)
			}
			for _, v := range list {
				access, where := key, any(obj{"type": "path", "path": v})
				if key == "entries" {
					access, where = str(object(v)["access"]), object(v)["path"]
				}
				kind, place, from := codexPlace(where)
				if place == "" || names[access] == "" || key == "entries" && len(object(v)) != 2 {
					unknown(key, v)
					continue
				}
				c.add(names[access]+kind, place)
				if from != "" {
					c.leads(from, at, dir)
				}
				if from != "" && access != "deny" {
					c.uses(from, at)
				}
			}
			if len(list) > 0 {
				shown[key] = list
			}
		case "globScanMaxDepth":
			depth, isNumber := value.(float64)
			if !isNumber {
				unknown(key, value)
			}
			c.add("패턴 탐색 깊이", fmt.Sprint(depth))
			shown[key] = value
		default:
			unknown(key, value)
		}
	}
	return shown
}

// codexPlace names the place of a permission and, for the label, its kind. It
// returns nothing for one it does not know. Only a real path has no kind, so
// that a folder cannot be called like one of the special places. from is the
// path that says where it is, for a pattern the folder it begins in.
func codexPlace(v any) (kind, place, from string) {
	where := object(v)
	if len(where) != 2 {
		return "", "", ""
	}
	switch where["type"] {
	case "path":
		if path := str(where["path"]); filepath.IsAbs(path) {
			return "", path, path
		}
	case "glob_pattern":
		pattern := str(where["pattern"])
		from = pattern
		if i := strings.IndexAny(pattern, `*?[{\`); i >= 0 {
			from = pattern[:strings.LastIndexByte(pattern[:i], '/')+1]
		}
		return " (패턴)", pattern, cmp.Or(from, ".")
	case "special":
		special := object(where["value"])
		inside := ""
		for key, v := range special {
			switch {
			case key == "kind" || v == nil:
			case key == "subpath" && special["kind"] == "project_roots" && str(v) != "":
				inside = str(v)
			default:
				return "", "", ""
			}
		}
		if filepath.IsAbs(inside) { // which place that means is up to Codex
			return "", "", ""
		}
		if inside != "" {
			return " (프로젝트 폴더 기준)", inside, "./" + inside
		}
		name := str(special["kind"])
		return " (범위)", map[string]string{"root": "파일 시스템 전체 (/)", "minimal": "실행에 필요한 시스템 파일", "project_roots": "프로젝트 폴더",
			"tmpdir": "임시 폴더 ($TMPDIR)", "slash_tmp": "/tmp"}[name], map[string]string{"root": "/", "slash_tmp": "/tmp"}[name]
	}
	return "", "", ""
}

// codexToolApproval asks whether a tool of an MCP server may run. Codex sends
// it in the form of a question of that server.
func codexToolApproval(c *codexCard, p, meta, payload obj) func(pendingAttentionAnswer) obj {
	payload["action"] = "MCP 도구 실행"
	server, tool := str(p["serverName"]), str(meta["tool_name"])
	if server == "" || tool == "" {
		c.refuse("이름이 없는 MCP 도구")
	}
	if len(object(object(p["requestedSchema"])["properties"])) > 0 {
		c.refuse("입력까지 요구하는 MCP 도구 승인")
	}
	c.add("서버", server)
	c.add("도구", tool)
	c.add("도구 이름", str(meta["tool_title"]))
	if params := meta["tool_params"]; params != nil {
		c.add("입력", codexExact(params))
	} else {
		c.add("입력", "없음")
	}
	c.add("설명", str(meta["tool_description"]))
	c.add("이유", str(p["message"]))
	given, all := textsIn(meta["tool_params"])
	c.reach.Texts, c.reach.Unknown = slices.Concat(c.reach.Texts, given, []string{str(p["message"])}), c.reach.Unknown || !all
	c.reach.Workdir = startIn(meta["tool_params"])
	c.rest(meta, "codex_approval_kind", "persist", "tool_name", "tool_title", "tool_description", "tool_params",
		"tool_params_display") // Codex makes this list out of tool_params
	c.rest(p, "threadId", "turnId", "serverName", "mode", "_meta", "message", "requestedSchema")
	session := meta["persist"] == "session" || slices.Contains(rows(meta["persist"]), any("session"))
	if session {
		payload["save"] = []any{"이 세션에서 위의 도구 (입력이 달라도 허용)"}
	}
	return func(answer pendingAttentionAnswer) obj {
		switch {
		case answer.Action == "always" && session:
			return obj{"action": "accept", "content": obj{}, "_meta": obj{"persist": "session"}}
		case answer.Action == "once":
			return obj{"action": "accept", "content": obj{}, "_meta": nil}
		}
		return obj{"action": "decline", "content": nil, "_meta": nil}
	}
}

// codexConfirmation is a question of an MCP server that asks for nothing but a
// yes. A form without fields could not be answered.
func codexConfirmation(c *codexCard, p, payload obj) func(pendingAttentionAnswer) obj {
	payload["action"], c.reach.Decision = "MCP 서버의 확인 요청", true
	if str(p["message"]) == "" {
		c.refuse("내용이 없는 확인 요청")
	}
	c.add("서버", str(p["serverName"]))
	c.add("내용", str(p["message"]))
	c.reach.Texts = append(c.reach.Texts, str(p["message"]))
	c.rest(object(p["requestedSchema"]), "type", "properties", "required", "$schema")
	c.rest(object(p["_meta"]))
	c.rest(p, "threadId", "turnId", "serverName", "mode", "_meta", "message", "requestedSchema")
	return func(answer pendingAttentionAnswer) obj {
		if answer.Action == "once" {
			return obj{"action": "accept", "content": obj{}, "_meta": nil}
		}
		return obj{"action": "decline", "content": nil, "_meta": nil}
	}
}
