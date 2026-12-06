package ade

import (
	"encoding/json"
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
