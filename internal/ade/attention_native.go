package ade

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
)

type AttentionRequest struct {
	Message       string   `json:"message,omitempty"`
	Call          string   `json:"call,omitempty"`
	ID            string   `json:"id"`
	Native        string   `json:"native"`
	Kind          string   `json:"kind" ts:"'permission' | 'question' | 'form'"`
	Title         string   `json:"title"`
	Resources     []string `json:"resources"`
	SaveResources []string `json:"saveResources,omitempty"`
	// The reply verb alone does not say how long an adapter's grant lasts.
	OnceScope string   `json:"onceScope,omitempty" ts:"'turn'"`
	SaveScope string   `json:"saveScope,omitempty" ts:"'session' | 'provider'"`
	Fields    []obj    `json:"fields"`
	Decisions []string `json:"decisions"`
	// Server is the MCP server that asks for input, Prompt what it asks.
	Server string `json:"server,omitempty"`
	Prompt string `json:"prompt,omitempty"`
	// Called is what OpenCode is about to do. Its own words are the parts of a
	// command, or the folder of a file.
	Called *attentionCall `json:"called,omitempty"`
	// Unsure: OpenCode did not say which session the request is for, and
	// another running one may have caused it (attention_global.go).
	Unsure         bool   `json:"unsure,omitempty"`
	asks           string // the question in its own words, when no field's title is one
	replyTo        string
	digest         [32]byte
	answerFields   []obj
	hiddenDefaults obj

	// Boundary is "project" when the request has to do with other registered
	// Projects (attention_boundary.go). BoundaryTargets are those it uses and the
	// user has not allowed. BoundaryUnknown says that nobody can tell which
	// folders it uses, and BoundaryExpression what makes it so.
	Boundary           string            `json:"boundary,omitempty"`
	BoundaryTargets    []BoundaryProject `json:"boundaryTargets,omitempty"`
	BoundaryUnknown    bool              `json:"boundaryUnknown,omitempty"`
	BoundaryExpression string            `json:"boundaryExpression,omitempty"`
	BoundaryReason     string            `json:"boundaryReason,omitempty"`
	// BoundaryInside are more of them that lie in the folder it opens.
	BoundaryInside []BoundaryProject `json:"boundaryInside,omitempty"`
	// BoundaryProject are the names in one line, and BoundaryTarget is what the
	// answers "session" and "project" of a page before v0.15.0 allow.
	BoundaryProject string              `json:"boundaryProject,omitempty"`
	BoundaryTarget  *projectGrantTarget `json:"boundaryTarget,omitempty"`
	// BoundaryHeld is why the Daemon did not answer a request that is only about
	// Projects the user allowed, or one of a Project whose agents go on without
	// asking (attention_auto.go).
	BoundaryHeld string `json:"boundaryHeld,omitempty"`

	scopeMessage string     // of ez-code's own plugin, which raised the question
	scopePaths   scopePaths // the files and folders it uses
	command      bool       // it is about a command
	placeOnly    bool       // it is about nothing but the place of the files
	required     bool       // the agent, or a policy of it, wants a person to answer

	// What the switch of the Project goes by besides (project_auto.go).
	mode      string // of the session when it asked
	decision  bool   // it is a decision more than a permission
	byCommand bool   // the folders it uses are those of a command
	unread    bool   // Native did not tell this time what it is about, or for whom
	left      string // why the switch leaves it to the user
}

// attentionCall is the use of a tool that a request is about.
type attentionCall struct {
	Tool string `json:"tool"`
	// Input is the whole command, or the file or folder. Dir is where a command
	// starts, when it says so.
	Input string `json:"input"`
	Dir   string `json:"dir,omitempty"`
}

type AttentionReply struct {
	Action     string `json:"action"`
	Answers    obj    `json:"answers,omitempty"`
	GrantFiles bool   `json:"grantFiles,omitempty"`
	GrantShell bool   `json:"grantShell,omitempty"`
}

// attentionDetails is the kind of metadata with which an adapter tells what
// belongs to a request besides its resources: all that a tool is given, in
// lines (attentionLines). The resources of some requests are read as paths
// (boundary_grants.go), so it cannot stand among them.
const attentionDetails = "tool-details"

const attentionHidden = "이 요청에는 있는 그대로 표시할 수 없는 내용이 있어 거절만 할 수 있습니다."

// attentionLines makes those lines of a text. What one line cannot hold goes
// on in the next, which says so.
func attentionLines(text string) (lines []string) {
	const most = 12 << 10 // the Daemon takes 16 KiB (attentionText)
	for line := range strings.SplitSeq(visibleText(text), "\n") {
		for len(line) > most {
			part := strings.TrimSuffix(clippedText(line, most), "…")
			lines, line = append(lines, part), "(이어서) "+line[len(part):]
		}
		lines = append(lines, line)
	}
	return lines
}

// attentionDetailText puts the lines together again. The user decides by them,
// so each has to look like what it is, and one of them has to say something.
func attentionDetailText(value any) (string, bool) {
	lines, ok := attentionStrings(value)
	odd := func(line string) bool {
		return !attentionText(line) || strings.Contains(line, "\n") || line != visibleText(line)
	}
	said := func(line string) bool { return strings.TrimSpace(line) != "" }
	if !ok || slices.ContainsFunc(lines, odd) || !slices.ContainsFunc(lines, said) {
		return "", false
	}
	return strings.Join(lines, "\n"), true
}

// visibleText writes out what a screen would not show, or would show in another
// order than it is: control characters, direction marks, odd spaces, and the
// letters, marks and signs that have no shape.
func visibleText(text string) string {
	const blank = "\u2800\U00016fe4\U0001d159"
	var out strings.Builder
	for _, r := range text {
		switch {
		case r == '\n' || r == '\t' || unicode.IsPrint(r) && !strings.ContainsRune(blank, r) &&
			!unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector):
			out.WriteRune(r)
		case r < 0x80:
			fmt.Fprintf(&out, `\x%02x`, r)
		default:
			fmt.Fprintf(&out, `\u{%x}`, r)
		}
	}
	return out.String()
}

func visibleTexts(texts []string) []string {
	shown := slices.Clone(texts)
	for i, text := range shown {
		shown[i] = visibleText(text)
	}
	return shown
}

// errAttentionItems comes with the requests that could be read. The user can
// answer those, but what else waits is not known.
var errAttentionItems = errors.New("some native attention items could not be read")

func (p *Provider) attentionRequests(ctx context.Context) ([]AttentionRequest, error) {
	location := "?location%5Bdirectory%5D=" + url.QueryEscape(p.workspace)
	paths := []string{"/api/permission/request" + location, "/api/form" + location}
	result := []AttentionRequest{}
	seen := map[[2]string]bool{}
	var odd error
	for i, path := range paths {
		raw, err := p.call(ctx, http.MethodGet, path, nil)
		if err != nil {
			return nil, err
		}
		items, ok := p.unwrap(raw).([]any)
		if !ok {
			return nil, errors.New("invalid native attention list")
		}
		kind := "permission"
		if i == 1 {
			kind = "form"
		}
		for _, value := range items {
			data := object(value)
			id, sessionID := str(data["id"]), str(data["sessionID"])
			key := [2]string{kind, id}
			canonical, err := json.Marshal(data)
			if !attentionID(id) || !attentionID(sessionID) || seen[key] || err != nil {
				odd = errAttentionItems
				continue
			}
			seen[key] = true
			request := AttentionRequest{
				ID: id, Native: sessionID, Kind: kind, Resources: []string{}, Fields: []obj{}, Decisions: []string{},
				digest: sha256.Sum256(canonical),
			}
			anchor := object(data["source"])
			if historyMessageID(str(anchor["messageID"])) {
				request.Message = str(anchor["messageID"])
				request.Call = str(anchor["id"])
			}
			switch kind {
			case "permission":
				request.required = object(data["metadata"])["required"] == true
				p.normalizeAttentionPermission(&request, data)
				p.readScope(ctx, &request, data)
			case "form":
				normalizeAttentionFields(&request, data)
				switch about := object(data["metadata"]); about["kind"] {
				case "mcp-elicitation":
					if name := str(about["server"]); name != "" && attentionText(name) {
						request.Server = clippedText(name, 120)
						request.Title = "MCP 서버 ‘" + request.Server + "’의 입력 요청"
					}
					if prompt := str(about["message"]); attentionText(prompt) {
						request.Prompt = prompt
					}
				case "question":
					// Native's question tool: every form of it is titled
					// "Questions", a field's title is only a short heading, and
					// the call stands here instead of in a source.
					request.Title = "질문"
					if len(request.Fields) > 0 {
						request.asks = str(request.Fields[0]["description"])
					}
					if tool := object(about["tool"]); historyMessageID(str(tool["messageID"])) {
						request.Message, request.Call = str(tool["messageID"]), str(tool["id"])
					}
				}
			}
			if about := object(data["metadata"]); about["kind"] == attentionDetails {
				text, ok := attentionDetailText(about["lines"])
				if !ok {
					// Nobody can allow what the request does not show.
					text = attentionHidden
					request.Decisions = slices.DeleteFunc(request.Decisions, func(decision string) bool { return decision != "reject" })
				}
				request.Prompt = text
			}
			result = append(result, request)
		}
	}
	return result, odd
}

func attentionID(id string) bool {
	return nativeID(id) && id != "." && id != ".." && !strings.ContainsAny(id, "/\\") && strings.IndexFunc(id, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) < 0
}

func attentionText(value string) bool {
	return len(value) <= 16<<10 && strings.IndexFunc(value, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\t'
	}) < 0
}

func attentionResources(value any) ([]string, bool) {
	items, ok := attentionStrings(value)
	if !ok {
		return nil, false
	}
	for i, resource := range items {
		if resource == "" || !attentionText(resource) {
			return nil, false
		}
		if parsed, err := url.Parse(resource); err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") &&
			(parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "") {
			parsed.User, parsed.RawQuery, parsed.Fragment, parsed.ForceQuery = nil, "", "", false
			items[i] = parsed.String() + " […]"
		}
	}
	return items, true
}

func (p *Provider) normalizeAttentionPermission(request *AttentionRequest, data obj) {
	request.Title = "권한 요청"
	title := str(data["action"])
	resources, ok := attentionResources(data["resources"])
	if title == "" || !attentionText(title) || !ok {
		request.Decisions, request.Prompt = []string{"reject"}, attentionHidden
		return
	}
	request.Title, request.Resources = title, resources
	request.Decisions = []string{"once", "reject"}
	if saved, ok := attentionResources(data["save"]); ok && len(saved) != 0 {
		request.SaveResources = saved
		switch p.Protocol {
		case protocolCodex, protocolClaude:
			request.SaveScope = "session"
		case protocolPiRPC, protocolOMPACP, protocolACP, protocolAntigravity:
			request.SaveScope = "provider"
		}
		request.Decisions = []string{"once", "always", "reject"}
	}
	if p.Protocol == protocolCodex && data["onceScope"] == "turn" {
		request.OnceScope = "turn"
	}
	if data["once"] == false { // an agent CLI that offers no one-time permission
		request.Decisions = request.Decisions[1:]
	}
}

func normalizeAttentionFields(request *AttentionRequest, data obj) {
	request.Title = "질문"
	question := request.Kind == "question"
	fieldKey := "questions"
	if !question {
		fieldKey = "fields"
		request.Title = "입력 요청"
		if title := str(data["title"]); title != "" && attentionText(title) {
			request.Title = title
		}
	}
	// Until each field is known to be one the user can fill in.
	request.Decisions, request.Prompt = []string{"reject"}, attentionHidden
	items, ok := data[fieldKey].([]any)
	if !ok || len(items) == 0 {
		return
	}
	fields := make([]obj, 0, len(items))
	hidden := obj{}
	hasHidden := false
	keys := map[string]bool{}
	external := false
	for i, value := range items {
		raw := object(value)
		field, ok := nativeAttentionField(raw, question, i)
		if !ok {
			return
		}
		key := str(field["key"])
		if _, duplicate := keys[key]; duplicate {
			return
		}
		for _, condition := range attentionObjects(field["when"]) {
			if !keys[str(condition["key"])] {
				return
			}
		}
		keys[key] = field["type"] != "external"
		if field["type"] == "external" {
			external = true
		}
		if field["hidden"] == true {
			hasHidden = true
			if value, ok := raw["default"]; ok && validAttentionFieldValue(field, value) {
				hidden[key] = value
			}
		}
		fields = append(fields, field)
	}
	answerable := !external
	if hasHidden {
		request.answerFields, request.hiddenDefaults = fields, hidden
		var blocked bool
		request.Fields, blocked = visibleAttentionFields(fields, hidden)
		answerable = answerable && !blocked
	} else {
		request.Fields = fields
	}
	request.Prompt = ""
	if answerable {
		request.Decisions = []string{"answer", "reject"}
	}
}

func visibleAttentionFields(fields []obj, hiddenDefaults obj) ([]obj, bool) {
	visible := make([]obj, 0, len(fields))
	hiddenConditions := map[string][]obj{}
	inactive := map[string]bool{}
	blocked := false
	for _, field := range fields {
		key := str(field["key"])
		conditions := []obj{}
		seen := map[[3]any]bool{}
		addConditions := func(items ...obj) {
			for _, condition := range items {
				// Conditions were normalized to scalar values before projection.
				identity := [3]any{condition["key"], condition["op"], condition["value"]}
				if !seen[identity] {
					seen[identity] = true
					conditions = append(conditions, condition)
				}
			}
		}
		for _, condition := range attentionObjects(field["when"]) {
			target := str(condition["key"])
			if inactive[target] {
				inactive[key] = true
			}
			if triggers, isHidden := hiddenConditions[target]; isHidden {
				value, present := hiddenDefaults[target]
				if !present || !attentionConditionMatches(value, condition) {
					inactive[key] = true
				}
				addConditions(triggers...)
			} else {
				addConditions(condition)
			}
		}
		if field["hidden"] == true {
			hiddenConditions[key] = conditions
			if !inactive[key] && len(conditions) == 0 && field["required"] == true && hiddenDefaults[key] == nil {
				blocked = true
			}
			continue
		}
		if inactive[key] {
			continue
		}
		copy := maps.Clone(field)
		delete(copy, "when")
		if len(conditions) > 0 {
			copy["when"] = conditions
		}
		visible = append(visible, copy)
	}
	return visible, blocked
}

func nativeAttentionField(raw obj, question bool, index int) (obj, bool) {
	key, kind := str(raw["key"]), str(raw["type"])
	title, description := str(raw["title"]), str(raw["description"])
	if question {
		key, kind = "q"+strconv.Itoa(index), "string"
		if raw["multiple"] == true {
			kind = "multiselect"
		}
		title, description = str(raw["header"]), str(raw["question"])
		if title == "" || description == "" {
			return nil, false
		}
	}
	if key == "" || key == "__proto__" || key == "constructor" || key == "prototype" ||
		!attentionText(key) || !attentionText(title) || !attentionText(description) {
		return nil, false
	}
	field := obj{"key": key, "type": kind, "title": title, "description": description}
	switch kind {
	case "external":
		// Native external actions may carry sensitive or arbitrary URLs.
		return field, true
	case "string", "multiselect", "boolean", "number", "integer":
	default:
		return nil, false
	}
	if values := raw["options"]; values != nil || question || kind == "multiselect" {
		options, ok := attentionOptions(values, question)
		if !ok {
			return nil, false
		}
		field["options"] = options
	}
	for _, name := range []string{"required", "hidden", "custom"} {
		if value, ok := raw[name].(bool); ok {
			field[name] = value
		}
	}
	if question {
		field["custom"] = raw["custom"] != false
		field["multiple"] = kind == "multiselect"
	}
	for _, name := range []string{"placeholder", "format"} {
		if value, ok := raw[name].(string); ok && attentionText(value) {
			field[name] = value
		}
	}
	for _, name := range []string{"minLength", "maxLength", "minItems", "maxItems", "minimum", "maximum"} {
		if value, ok := raw[name].(float64); ok {
			field[name] = value
		}
	}
	if value, ok := raw["default"]; ok && field["hidden"] != true && validAttentionFieldValue(field, value) {
		field["default"] = value
	}
	if conditions := raw["when"]; conditions != nil {
		items, ok := conditions.([]any)
		if !ok {
			return nil, false
		}
		when := make([]obj, 0, len(items))
		for _, item := range items {
			condition := object(item)
			key, op := str(condition["key"]), str(condition["op"])
			if key == "" || !attentionText(key) || op != "eq" && op != "neq" || !attentionConditionValue(condition["value"]) {
				return nil, false
			}
			when = append(when, obj{"key": key, "op": op, "value": condition["value"]})
		}
		field["when"] = when
	}
	return field, true
}

func attentionOptions(raw any, question bool) ([]obj, bool) {
	items, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	options := make([]obj, 0, len(items))
	for _, item := range items {
		data := object(item)
		value, valueOK := data["value"].(string)
		label, labelOK := data["label"].(string)
		description := str(data["description"])
		if question {
			value = label
		}
		if !labelOK || !question && !valueOK ||
			!attentionText(value) || !attentionText(label) || !attentionText(description) {
			return nil, false
		}
		options = append(options, obj{"value": value, "label": label, "description": description})
	}
	return options, true
}

func attentionConditionValue(value any) bool {
	switch value := value.(type) {
	case string:
		return attentionText(value)
	case bool, float64:
		return true
	}
	return false
}

func validateAttentionReply(request AttentionRequest, reply AttentionReply) error {
	_, err := attentionReplyAnswers(request, reply)
	return err
}

func attentionReplyAnswers(request AttentionRequest, reply AttentionReply) (obj, error) {
	if !slices.Contains(request.Decisions, reply.Action) {
		return nil, errors.New("사용할 수 없는 응답입니다")
	}
	if reply.Action == "project" {
		t := request.BoundaryTarget
		if t == nil || request.Kind != "permission" || request.Boundary != "project" || !(t.Action == "files" && reply.GrantFiles || t.Action == "shell" && reply.GrantShell) {
			return nil, errors.New("요청한 작업을 포함한 허용 범위를 확인하세요.")
		}
	} else if reply.GrantFiles || reply.GrantShell {
		return nil, errors.New("이 응답은 프로젝트 권한을 저장하지 않습니다.")
	}
	if reply.Action != "answer" {
		if len(reply.Answers) != 0 {
			return nil, errors.New("이 응답에는 입력값을 보낼 수 없습니다")
		}
		return nil, nil
	}
	fields := request.Fields
	if request.answerFields != nil {
		fields = request.answerFields
	}
	answers := make(obj, len(reply.Answers))
	provided := 0
	for _, field := range fields {
		key := str(field["key"])
		value, exists := reply.Answers[key]
		hidden := field["hidden"] == true
		if hidden && exists {
			return nil, errors.New("사용자에게 표시되지 않은 입력 항목에 답변할 수 없습니다")
		}
		if !attentionFieldActive(field, answers) {
			if exists {
				return nil, errors.New("비활성 입력 항목에 답변할 수 없습니다")
			}
			continue
		}
		if hidden {
			value, exists = request.hiddenDefaults[key]
		}
		if !exists {
			if field["required"] == true {
				return nil, errors.New("필수 입력 항목을 확인하세요")
			}
			continue
		}
		if !validAttentionFieldValue(field, value) {
			return nil, fmt.Errorf("입력 항목 %s의 답변을 확인하세요", key)
		}
		answers[key] = value
		if !hidden {
			provided++
		}
	}
	if provided != len(reply.Answers) {
		return nil, errors.New("알 수 없는 입력 항목입니다")
	}
	return answers, nil
}

func attentionObjects(value any) []obj {
	items, _ := value.([]obj)
	return items
}

func attentionStrings(value any) ([]string, bool) {
	switch items := value.(type) {
	case []string:
		return slices.Clone(items), true
	case []any:
		result := make([]string, 0, len(items))
		for _, value := range items {
			item, ok := value.(string)
			if !ok {
				return nil, false
			}
			result = append(result, item)
		}
		return result, true
	}
	return nil, false
}

func attentionFieldActive(field, answers obj) bool {
	for _, condition := range attentionObjects(field["when"]) {
		value, exists := answers[str(condition["key"])]
		if !exists || !attentionConditionMatches(value, condition) {
			return false
		}
	}
	return true
}

func attentionConditionMatches(actual any, condition obj) bool {
	expected := condition["value"]
	match := false
	switch value := actual.(type) {
	case string:
		wanted, ok := expected.(string)
		match = ok && value == wanted
	case bool:
		wanted, ok := expected.(bool)
		match = ok && value == wanted
	case float64:
		wanted, ok := expected.(float64)
		match = ok && value == wanted
	default:
		selected, ok := attentionStrings(value)
		wanted, stringValue := expected.(string)
		match = ok && stringValue && slices.Contains(selected, wanted)
	}
	return (condition["op"] == "eq") == match
}

func attentionRange(field obj, value float64, minKey, maxKey string) bool {
	minimum, hasMin := field[minKey].(float64)
	maximum, hasMax := field[maxKey].(float64)
	return (!hasMin || value >= minimum) && (!hasMax || value <= maximum)
}

func validAttentionFieldValue(field obj, value any) bool {
	options, hasOptions := field["options"].([]obj)
	choice := func(value string) bool {
		if !attentionText(value) {
			return false
		}
		return !hasOptions || field["custom"] == true || slices.ContainsFunc(options, func(option obj) bool {
			return option["value"] == value
		})
	}
	required := field["required"] == true
	switch field["type"] {
	case "string":
		text, ok := value.(string)
		if !ok || required && text == "" || !choice(text) ||
			!attentionRange(field, float64(len(utf16.Encode([]rune(text)))), "minLength", "maxLength") {
			return false
		}
		switch field["format"] {
		case "email":
			local, domain, ok := strings.Cut(text, "@")
			separator := strings.LastIndex(domain, ".")
			return ok && local != "" && separator > 0 && separator < len(domain)-1 &&
				!strings.Contains(domain, "@") && strings.IndexFunc(text, unicode.IsSpace) == -1
		case "uri":
			parsed, err := url.Parse(text)
			return err == nil && parsed.IsAbs()
		case "date":
			_, err := time.Parse(time.DateOnly, text)
			return err == nil
		}
		// Native handles JavaScript date-time parsing and ECMAScript patterns.
		return true
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "number", "integer":
		number, ok := value.(float64)
		return ok && !math.IsNaN(number) && !math.IsInf(number, 0) &&
			(field["type"] != "integer" || number == math.Trunc(number)) &&
			attentionRange(field, number, "minimum", "maximum")
	case "multiselect":
		values, ok := attentionStrings(value)
		if !ok || required && len(values) == 0 || !attentionRange(field, float64(len(values)), "minItems", "maxItems") {
			return false
		}
		for _, value := range values {
			if !choice(value) {
				return false
			}
		}
		return true
	}
	return false
}

func (p *Provider) replyAttention(ctx context.Context, request AttentionRequest, reply AttentionReply) error {
	if !attentionID(request.ID) || !attentionID(request.address()) {
		return errors.New("invalid native attention ownership")
	}
	values, err := attentionReplyAnswers(request, reply)
	if err != nil {
		return err
	}
	id := url.PathEscape(request.ID)
	path := p.sessionPath(request.address())
	method := http.MethodPost
	var payload obj
	switch request.Kind {
	case "permission":
		path += "/permission/" + id + "/reply"
		payload = obj{"decision": reply.Action}
	case "form":
		path += "/form/" + id
		if reply.Action == "reject" {
			method = http.MethodDelete
		} else {
			path += "/reply"
			payload = obj{"answer": values}
		}
	default:
		return errors.New("unsupported native attention kind")
	}
	if request.replyTo != "" {
		// A session names its folder. "global" does not, and Native would
		// look for the request in the folder it was started in.
		path += "?location%5Bdirectory%5D=" + url.QueryEscape(p.workspace)
	}
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	response, err := p.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNoContent {
		return nil
	}
	return errors.New("native reply acknowledgement missing")
}
