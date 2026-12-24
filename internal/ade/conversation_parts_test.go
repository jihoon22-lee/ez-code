package ade

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestConversationPartsPreserveNativeOrderAndSeparateToolCalls(t *testing.T) {
	var raw obj
	err := json.Unmarshal([]byte(`{"id":"msg_one","type":"assistant","sessionID":"ses_one","time":{"created":100},"content":[{"type":"text","id":"prt_a","text":"한🙂"},{"type":"tool","id":"call_one","name":"read","state":{"status":"completed","input":{"filePath":"a.go"},"output":"same"}},{"type":"tool","id":"call_two","name":"read","state":{"status":"completed","input":{"filePath":"a.go"},"output":"same"}},{"type":"text","id":"prt_d","text":"끝"}]}`), &raw)
	if err != nil {
		t.Fatal(err)
	}
	p := &Provider{Config: Config{Protocol: "v2"}}
	got, ok := p.conversationMessage(raw, true)
	if !ok || got.Created != 100 || got.Text != "한🙂끝" || len(got.Parts) != 4 || got.Parts[0].End != 3 || got.Parts[3].End != 4 || got.Parts[1].Call == got.Parts[2].Call {
		t.Fatalf("wrong part projection: %#v", got)
	}
	legacy, ok := p.conversationMessage(raw, false)
	if !ok || len(legacy.Parts) != 0 || legacy.Text != got.Text {
		t.Fatal("legacy projection changed")
	}
}

// OpenCode V2 keeps the files of a prompt beside its text, with their content,
// which the conversation does not carry (recorded from 2.6.7).
func TestConversationShowsTheFilesOfAPrompt(t *testing.T) {
	var raw obj
	err := json.Unmarshal([]byte(`{"id":"msg_one","type":"user","time":{"created":100},"text":"해 줘","files":[
	  {"data":"IyDsnbQ=","mime":"text/plain","source":{"type":"inline"},"name":"role-instructions.md"},
	  {"data":"iVBORw0=","mime":"image/png","source":{"type":"uri","uri":"data:image/png;base64,iVBORw0="},"name":"shot.png"},
	  {"data":"eA==","mime":"text/plain","source":{"type":"uri","uri":"file:///w/a.go"},"name":"a.go"}]}`), &raw)
	if err != nil {
		t.Fatal(err)
	}
	p := &Provider{Config: Config{Protocol: "v2"}}
	got, ok := p.conversationMessage(raw, true)
	want := []conversationPart{
		{ID: "user-file-0", Kind: "file", Name: "role-instructions.md", Detail: "text/plain"},
		{ID: "user-file-1", Kind: "image", Name: "shot.png", Detail: "image/png"},
		{ID: "user-file-2", Kind: "file", Name: "a.go", Path: "file:///w/a.go", Detail: "text/plain"},
	}
	if !ok || !reflect.DeepEqual(got.Parts, want) {
		t.Errorf("parts = %+v, want %+v", got.Parts, want)
	}
}

// V2 (2.2.5 and 2.4.3) sends tool and reply errors as Session.StructuredError
// objects {type, message}; V1 sends strings.
func TestConversationPartsReadStructuredErrors(t *testing.T) {
	var raw obj
	err := json.Unmarshal([]byte(`{"id":"msg_err","type":"assistant","finish":"error","content":[
	  {"type":"tool","id":"call_fetch","name":"webfetch","time":{"created":1},"state":{"status":"error","input":{"url":"https://example.com/slow"},
	   "error":{"type":"tool_error","message":"timeout after 30s"},"content":[{"type":"text","text":"partial"}]}}],
	  "error":{"type":"provider_error","message":"rate limited","status":429}}`), &raw)
	if err != nil {
		t.Fatal(err)
	}
	p := &Provider{Config: Config{Protocol: "v2"}}
	got, _ := p.conversationMessage(raw, true)
	var tool, reply conversationPart
	for _, part := range got.Parts {
		switch part.Kind {
		case "tool":
			tool = part
		case "error":
			reply = part
		}
	}
	if tool.Error != "timeout after 30s" || tool.Status != "error" {
		t.Fatalf("tool error = %#v", tool)
	}
	if reply.Name != "provider_error" || reply.Error != "rate limited" || reply.Detail != "rate limited" {
		t.Fatalf("reply error = %#v", reply)
	}
	var legacy obj
	_ = json.Unmarshal([]byte(`{"id":"msg_v1","type":"assistant","content":[{"type":"tool","id":"c","name":"bash","state":{"status":"error","error":"exit 1"}}],
	  "error":{"name":"APIError","data":{"message":"bad key"}}}`), &legacy)
	got, _ = p.conversationMessage(legacy, true)
	if got.Parts[0].Error != "exit 1" || got.Parts[1].Name != "APIError" || got.Parts[1].Error != "bad key" {
		t.Fatalf("string errors = %#v", got.Parts)
	}
}
