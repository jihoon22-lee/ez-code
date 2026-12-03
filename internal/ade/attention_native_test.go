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

func TestAttentionNativeV1(t *testing.T) {
	ctx := context.Background()
	var replies []obj
	p := attentionNativeTestProvider(t, "v1", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-opencode-directory") != "%2Ftmp%2Fdemo" {
			t.Errorf("request lost workspace %s", r.URL)
		}
		if r.Method == "POST" {
			payload := obj{}
			if r.URL.Path != "/question/que_test/reject" {
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
			}
			replies = append(replies, obj{"path": r.URL.Path, "payload": payload})
			fmt.Fprint(w, "true")
			return
		}
		switch r.URL.Path {
		case "/permission":
			fmt.Fprint(w, `[
			  {"id":"per_test","sessionID":"ses_test","permission":"read","patterns":["hello.txt"],"always":["*.txt"],"metadata":{"token":"private"}},
			  {"id":"per_old","sessionID":"ses_test"}
			]`)
		case "/question":
			fmt.Fprint(w, `[{"id":"que_test","sessionID":"ses_test","questions":[
			  {"header":"Color","question":"Pick a color","options":[{"label":"Blue","description":"blue choice"}],"custom":false},
			  {"header":"Shape","question":"Pick some shapes","multiple":true,"options":[{"label":"Circle","description":"circle choice"}]}
			]}]`)
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	})
	items, err := p.attentionRequests(ctx)
	if err != nil || len(items) != 3 {
		t.Fatalf("attention list = %+v, %v", items, err)
	}
	permission, old, question := items[0], items[1], items[2]
	if permission.Native != "ses_test" || permission.Title != "read" || !slices.Contains(permission.Decisions, "always") ||
		!slices.Equal(permission.SaveResources, []string{"*.txt"}) || len(old.Decisions) != 0 || len(question.Fields) != 2 {
		t.Fatalf("incorrect normalized items %+v", items)
	}
	serialized, _ := json.Marshal(items)
	if strings.Contains(string(serialized), "private") {
		t.Fatalf("arbitrary permission metadata escaped: %s", serialized)
	}
	if err := validateAttentionReply(question, AttentionReply{Action: "answer", Answers: obj{"q0": "Red"}}); err == nil {
		t.Fatal("undeclared closed choice accepted")
	}
	if err := validateAttentionReply(question, AttentionReply{Action: "answer", Answers: obj{"q0": []string{"Blue", "Red"}}}); err == nil {
		t.Fatal("multiple selections on single choice accepted")
	}
	attempts := []struct {
		request AttentionRequest
		reply   AttentionReply
	}{
		{permission, AttentionReply{Action: "always"}},
		{question, AttentionReply{Action: "answer", Answers: obj{"q0": "Blue", "q1": []string{"Square"}}}},
		{question, AttentionReply{Action: "reject"}},
	}
	for _, attempt := range attempts {
		if err := p.replyAttention(ctx, attempt.request, attempt.reply); err != nil {
			t.Fatal(err)
		}
	}
	want := []obj{
		{"path": "/permission/per_test/reply", "payload": obj{"reply": "always"}},
		{"path": "/question/que_test/reply", "payload": obj{"answers": []any{[]any{"Blue"}, []any{"Square"}}}},
		{"path": "/question/que_test/reject", "payload": obj{}},
	}
	if !reflect.DeepEqual(replies, want) {
		t.Fatalf("native replies = %#v, want %#v", replies, want)
	}
}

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
	p := attentionNativeTestProvider(t, "v1", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"id":"..","sessionID":"ses_test"}]`)
	})
	if _, err := p.attentionRequests(context.Background()); err == nil {
		t.Fatal("invalid native ownership reported as known")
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
	for _, protocol := range []string{"v1", "v2"} {
		t.Run(protocol, func(t *testing.T) {
			p := attentionNativeTestProvider(t, protocol, func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, "false")
			})
			request := AttentionRequest{ID: "per_test", Native: "ses_test", Kind: "permission", Decisions: []string{"once"}}
			if err := p.replyAttention(context.Background(), request, AttentionReply{Action: "once"}); err == nil {
				t.Fatal("unexpected native response was accepted")
			}
		})
	}
}
