package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestAttentionNativeV2(t *testing.T) {
	ctx := context.Background()
	var replies []obj
	p := attentionNativeTestProvider(t, "v2", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" || r.Method == "POST" {
			payload := obj{}
			if r.Method == "POST" {
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
			}
			replies = append(replies, obj{"method": r.Method, "path": r.URL.Path, "payload": payload})
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Query().Get("location[directory]") != "/tmp/demo" {
			t.Errorf("request lost workspace %s", r.URL)
		}
		switch r.URL.Path {
		case "/api/permission/request":
			fmt.Fprint(w, `{"data":[{"id":"per_test","sessionID":"ses_test","action":"fetch","resources":["https://user:pass@example.com/path?token=private"],"save":[]}]}`)
		case "/api/form":
			fmt.Fprint(w, `{"data":[
			  {"id":"form_test","sessionID":"ses_test","title":"Fields","fields":[
			    {"key":"confirm","type":"boolean","required":true},
			    {"key":"number","type":"integer","minimum":2,"maximum":4,"required":true,"when":[{"key":"confirm","op":"eq","value":true}]},
			    {"key":"password","type":"string","hidden":true,"default":"private"},
			    {"key":"color","type":"multiselect","options":[{"value":"b","label":"Blue"}],"minItems":1,"maxItems":2}
			  ]},
			  {"id":"form_external","sessionID":"ses_test","title":"External","fields":[
			    {"key":"name","type":"string"}, {"key":"done","type":"external","title":"Visit identity provider","url":"https://example.com/private"}
			  ]}
			]}`)
		default:
			t.Errorf("unexpected path %s", r.URL)
			http.NotFound(w, r)
		}
	})
	items, err := p.attentionRequests(ctx)
	if err != nil || len(items) != 3 {
		t.Fatalf("attention list = %+v, %v", items, err)
	}
	permission, form, external := items[0], items[1], items[2]
	if slices.Contains(permission.Decisions, "always") || !slices.Equal(external.Decisions, []string{"reject"}) {
		t.Fatalf("unexpected authorization decisions: %+v", items)
	}
	serialized, _ := json.Marshal(items)
	if strings.Contains(string(serialized), "private") || strings.Contains(string(serialized), "user:pass") {
		t.Fatalf("native data escaped: %s", serialized)
	}
	invalid := []obj{
		{}, {"confirm": true}, {"confirm": false, "number": 3.0}, {"confirm": true, "number": 3.5},
		{"confirm": true, "number": 5.0}, {"confirm": false, "color": []string{}},
		{"confirm": false, "color": []string{"Red"}}, {"confirm": false, "unknown": true},
		{"confirm": false, "password": "override"}, {"confirm": obj{}}, {"confirm": []any{true}},
	}
	for _, answers := range invalid {
		if err := validateAttentionReply(form, AttentionReply{Action: "answer", Answers: answers}); err == nil {
			t.Errorf("invalid answers accepted: %v", answers)
		}
	}
	answer := obj{"confirm": true, "number": 3.0, "color": []any{"b"}}
	attempts := []struct {
		request AttentionRequest
		reply   AttentionReply
	}{
		{permission, AttentionReply{Action: "once"}},
		{form, AttentionReply{Action: "answer", Answers: answer}},
		{external, AttentionReply{Action: "reject"}},
	}
	for _, attempt := range attempts {
		if err := p.replyAttention(ctx, attempt.request, attempt.reply); err != nil {
			t.Fatal(err)
		}
	}
	want := []obj{
		{"method": "POST", "path": "/api/session/ses_test/permission/per_test/reply", "payload": obj{"decision": "once"}},
		{"method": "POST", "path": "/api/session/ses_test/form/form_test/reply", "payload": obj{
			"answer": obj{"confirm": true, "number": 3.0, "color": []any{"b"}, "password": "private"},
		}},
		{"method": "DELETE", "path": "/api/session/ses_test/form/form_external", "payload": obj{}},
	}
	if !reflect.DeepEqual(replies, want) {
		t.Fatalf("native replies = %#v, want %#v", replies, want)
	}
}

func TestAttentionNativeUnsafeIdentity(t *testing.T) {
	p := attentionNativeTestProvider(t, "v2", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"..","sessionID":"ses_test"}]}`)
	})
	if _, err := p.attentionRequests(context.Background()); err == nil {
		t.Fatal("invalid native ownership reported as known")
	}
}

// What OpenCode 2.2.5 to 2.6.7 send while their question tool waits.
func TestAQuestionIsShownInItsOwnWordsAtItsCall(t *testing.T) {
	p := attentionNativeTestProvider(t, "v2", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/form" {
			fmt.Fprint(w, `{"data":[]}`)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"frm_1","sessionID":"ses_test","title":"Questions","metadata":{"kind":"question","tool":{"messageID":"msg_1","id":"call_1"}},"fields":[
		  {"key":"q0","type":"string","title":"Period","description":"How many days should it show?","custom":true,"options":[{"value":"30","label":"30"}]},
		  {"key":"q1","type":"string","title":"Order","description":"Newest first?","custom":true}
		]}]}`)
	})
	items, err := p.attentionRequests(context.Background())
	if err != nil || len(items) != 1 {
		t.Fatalf("attention list = %+v, %v", items, err)
	}
	got := items[0]
	if !got.Question || got.Title != "질문" || got.Message != "msg_1" || got.Call != "call_1" {
		t.Errorf("question %v, title %q, message %q, call %q", got.Question, got.Title, got.Message, got.Call)
	}
	if words := (&inboxEntry{AttentionRequest: got}).question(); words != "How many days should it show?" {
		t.Errorf("asks %q", words)
	}
}

// Claude Code and Codex ask like OpenCode's question tool does. The form of an
// MCP server names its fields, and is none of the agent's questions.
func TestOnlyWhatTheAgentAsksIsAQuestion(t *testing.T) {
	asked := []any{obj{"id": "days", "header": "Period", "question": "How many days should it show?", "options": []any{obj{"label": "30"}}}}
	claude, codex, server := obj{}, obj{}, obj{}
	claudeQuestions(obj{"input": obj{"questions": asked}}, claude)
	codexUserInput(obj{"questions": asked}, codex)
	claudeElicitation(&claudeCard{}, obj{"mcp_server_name": "stats", "message": "Which period?", "requested_schema": obj{"type": "object",
		"properties": obj{"days": obj{"type": "string", "title": "Period", "description": "In days"}}}}, server)
	forms := []obj{claude, codex, server}
	for i, form := range forms {
		form["id"], form["sessionID"], form["source"] = fmt.Sprint("form_", i), "ses_1", obj{"type": "tool", "messageID": "msg_1", "id": "call_1"}
	}
	p := attentionNativeTestProvider(t, "v2", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/form" {
			fmt.Fprint(w, `{"data":[]}`)
			return
		}
		_ = json.NewEncoder(w).Encode(obj{"data": forms})
	})
	items, err := p.attentionRequests(t.Context())
	if err != nil || len(items) != len(forms) {
		t.Fatalf("attention list = %+v, %v", items, err)
	}
	for i, want := range []struct {
		question     bool
		title, words string
	}{
		{true, "질문", "How many days should it show?"},
		{true, "질문", "How many days should it show?"},
		{false, "MCP 서버 ‘stats’의 입력 요청", "Which period?"},
	} {
		got := items[i]
		if words := (&inboxEntry{AttentionRequest: got}).question(); got.Question != want.question || got.Title != want.title || words != want.words || got.Call != "call_1" {
			t.Errorf("%d: question %v, title %q, asks %q, call %q", i, got.Question, got.Title, words, got.Call)
		}
	}
}

// What an adapter tells about a tool is longer than one text may be, and part
// of the question. A line that looks like something else than it is, or a card
// that says nothing, leaves only the refusal.
func TestAttentionNativeToolDetails(t *testing.T) {
	long := strings.Repeat("a", 12<<10)
	for name, tc := range map[string]struct {
		lines any
		shown bool
	}{
		"plain":              {[]string{long, long, "", "\tthe end, 끝 é 🙂 \\u{202e}"}, true},
		"a control sequence": {[]string{"ls", "\x1b[8m"}, false},
		"a bidi override":    {[]string{"ls \u202e# txt.sh"}, false},
		"a bidi isolate":     {[]string{"ls \u2066# txt.sh"}, false},
		"a zero-width space": {[]string{"rm\u200b -rf ~"}, false},
		"a joiner":           {[]string{"ls", "rm\u200d -rf ~"}, false},
		"a line separator":   {[]string{"ls # list\u2028rm -rf ~"}, false},
		"a paragraph":        {[]string{"ls # list\u2029rm -rf ~"}, false},
		"a line break":       {[]string{"ls\nOverwrite: false"}, false},
		"a filler":           {[]string{"ls \u3164 rm"}, false},
		"a blank sign":       {[]string{"ls \u2800 rm"}, false},
		"an odd space":       {[]string{"ls\u00a0rm"}, false},
		"too long":           {[]string{long + long}, false},
		"no line":            {[]string{}, false},
		"empty lines":        {[]string{"", " \t"}, false},
		"no lines":           {nil, false},
		"no texts":           {[]any{"ls", 1}, false},
	} {
		p := attentionNativeTestProvider(t, "v2", func(w http.ResponseWriter, r *http.Request) {
			details := obj{"kind": attentionDetails, "lines": tc.lines}
			item := obj{"id": "per_1", "sessionID": "ses_1", "action": "Run", "resources": []string{"ls"}, "save": []string{"ls"}, "metadata": details}
			if r.URL.Path == "/api/form" {
				item = obj{"id": "form_1", "sessionID": "ses_1", "title": "Run", "fields": []obj{{"key": "a", "type": "string"}}, "metadata": details}
			}
			_ = json.NewEncoder(w).Encode(obj{"data": []obj{item}})
		})
		items, err := p.attentionRequests(t.Context())
		if err != nil || len(items) != 2 {
			t.Fatalf("%s: %v, %v", name, items, err)
		}
		for i, offered := range [][]string{{"once", "always", "reject"}, {"answer", "reject"}} {
			if !tc.shown {
				offered = []string{"reject"}
			}
			if !slices.Equal(items[i].Decisions, offered) {
				t.Errorf("%s: offered %v", name, items[i].Decisions)
			}
			if lines, _ := tc.lines.([]string); tc.shown && items[i].Prompt != strings.Join(lines, "\n") {
				t.Errorf("%s: shown %.300q", name, items[i].Prompt)
			} else if !tc.shown && !strings.Contains(items[i].Prompt, "거절만") {
				t.Errorf("%s: no reason, but %.300q", name, items[i].Prompt)
			}
		}
	}
}

// An adapter writes such characters out, so that a command that has one can be
// allowed for what it is.
func TestAttentionLinesShowWhatIsHidden(t *testing.T) {
	hidden := []rune{0, 0x07, 0x1b, 0x7f, '\r', 0x85, 0xa0, 0xad, 0x034f, 0x061c, 0x115f, 0x1160, 0x180e, 0x2028, 0x2029, 0x2060, 0x2800, 0x3000, 0x3164, 0xfe0f, 0xfeff, 0xffa0, 0x16fe4, 0x1d159, 0xe0001, 0xe0061, 0xe0100}
	for _, span := range [][2]rune{{0x200b, 0x200f}, {0x202a, 0x202e}, {0x2066, 0x2069}} {
		for r := span[0]; r <= span[1]; r++ {
			hidden = append(hidden, r)
		}
	}
	for _, r := range hidden {
		written := fmt.Sprintf(`a\u{%x}b`, r)
		if r < 0x80 {
			written = fmt.Sprintf(`a\x%02xb`, r)
		}
		if got := attentionLines("a" + string(r) + "b"); !slices.Equal(got, []string{written}) {
			t.Errorf("%U: %q", r, got)
		}
	}
	plain := "for f in *; do\n\techo \"$f\" # 끝 é 🙂\n\ndone"
	if got := attentionLines(plain); strings.Join(got, "\n") != plain || len(got) != 4 {
		t.Errorf("%q", got)
	}
	long := "x" + strings.Repeat("가", 10<<10)
	lines := attentionLines("first\n" + long + "\u202e\nlast")
	if text, ok := attentionDetailText(lines); !ok || strings.ReplaceAll(text, "\n(이어서) ", "") != "first\n"+long+"\\u{202e}\nlast" || len(lines) != 5 {
		t.Errorf("%d lines, taken %v", len(lines), ok)
	}
}

func attentionNativeTestProvider(t *testing.T, protocol string, handler http.HandlerFunc) *Provider {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &Provider{Config: Config{Protocol: protocol}, workspace: "/tmp/demo", address: server.URL, client: server.Client()}
}

func TestAttentionNativeHiddenConditions(t *testing.T) {
	var source obj
	if err := json.Unmarshal([]byte(`{"title":"Hidden default","fields":[
		{"key":"active","type":"boolean","required":true},
		{"key":"hidden","type":"string","hidden":true,"default":"sensitive","required":true,"when":[{"key":"active","op":"eq","value":true}]},
		{"key":"dependent","type":"string","required":true,"when":[{"key":"hidden","op":"eq","value":"sensitive"}]},
		{"key":"unavailable","type":"string","when":[{"key":"hidden","op":"neq","value":"sensitive"}]}
	]}`), &source); err != nil {
		t.Fatal(err)
	}
	request := AttentionRequest{Kind: "form"}
	normalizeAttentionFields(&request, source)
	want := []obj{{"key": "active", "op": "eq", "value": true}}
	if len(request.Fields) != 2 || !reflect.DeepEqual(request.Fields[1]["when"], want) {
		t.Fatalf("projected fields = %#v", request.Fields)
	}
	serialized, _ := json.Marshal(request)
	if strings.Contains(string(serialized), "sensitive") || strings.Contains(string(serialized), "unavailable") {
		t.Fatal("private visibility condition was exposed")
	}
	_, err := attentionReplyAnswers(request, AttentionReply{Action: "answer", Answers: obj{"active": true}})
	if err == nil {
		t.Fatal("visible dependent should remain required")
	}
	values, err := attentionReplyAnswers(request, AttentionReply{Action: "answer", Answers: obj{"active": false}})
	if err != nil || !reflect.DeepEqual(values, obj{"active": false}) {
		t.Fatalf("inactive hidden default was added: %v, %v", values, err)
	}
	values, err = attentionReplyAnswers(request, AttentionReply{Action: "answer", Answers: obj{"active": true, "dependent": "yes"}})
	if err != nil || !reflect.DeepEqual(values, obj{"active": true, "hidden": "sensitive", "dependent": "yes"}) {
		t.Fatalf("active hidden default missing: %v, %v", values, err)
	}
	delete(object(rows(source["fields"])[1]), "default")
	object(rows(source["fields"])[1])["when"] = nil
	unanswerable := AttentionRequest{Kind: "form"}
	normalizeAttentionFields(&unanswerable, source)
	if !slices.Equal(unanswerable.Decisions, []string{"reject"}) {
		t.Fatalf("required hidden value without default: %v", unanswerable.Decisions)
	}
}

func TestAttentionNativeUnexpectedAcknowledgement(t *testing.T) {
	p := attentionNativeTestProvider(t, "v2", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "false")
	})
	request := AttentionRequest{ID: "per_test", Native: "ses_test", Kind: "permission", Decisions: []string{"once"}}
	if err := p.replyAttention(context.Background(), request, AttentionReply{Action: "once"}); err == nil {
		t.Fatal("unexpected native response was accepted")
	}
}
