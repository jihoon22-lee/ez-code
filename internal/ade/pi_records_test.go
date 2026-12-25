package ade

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The optimized path must agree with the map decoder, including the casing
// of Native IDs, the last duplicate field and the data of unknown tools.
func TestPiMessageEnvelopeKeepsOriginalFields(t *testing.T) {
	for _, line := range []string{
		`{"type":"message","id":"first","parentId":"root","timestamp":"2026-11-03T23:59:49.030Z","message":{"content":[{"type":"text","text":"한글"},{"type":"toolCall","id":"a","arguments":{"count":17},"unknown":true}],"role":"assistant","usage":{"n":1.2}}}`,
		`{"type":"message","id":"current","ID":"other","parentID":"other","Timestamp":1,"message":{"role":"user","content":"hello","cost":0}}`,
		`{"type":"message","id":"first","id":"last","parentId":null,"timestamp":500,"message":{"role":"user","content":"a","content":"b"}}`,
		`{"type":"message","id":33,"parentId":{},"message":{"role":"toolResult","toolCallId":"다음","details":{"locations":[]}}}`,
		`{"type":"message","timestamp":false,"message":"old shape"}`,
		`{"type":"message","message":null}`,
		`{"type":"message","message":{"role":"user","content":"\uD800"}}`,
		`{"type":"custom","customType":"session_exit","id":"done","parentId":"last"}`,
		`{"type":"branch_summary","message":42,"summary":"정리"}`,
		`null`, `[]`, `"text"`, `{"type":"message","message":{"role":"user"}`,
	} {
		var raw obj
		before := json.Unmarshal([]byte(line), &raw)
		got, err := decodeJSONLRecord([]byte(line), 7)
		if (err == nil) != (before == nil) {
			t.Errorf("accepted differently for %s: %v vs %v", line, before, err)
			continue
		}
		if before != nil {
			continue
		}
		want := jsonlEntry{Data: raw, Type: str(raw["type"]), ID: str(raw["id"]), ParentID: str(raw["parentId"]), Timestamp: parseISOOrMs(raw["timestamp"]), Order: 7}
		if want.Type == "message" {
			want.Data = object(raw["message"])
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v, want %+v", got, want)
		}
	}
}

func TestPiMessageLinesOwnTheirContents(t *testing.T) {
	file := filepath.Join(t.TempDir(), "history.jsonl")
	body := strings.Repeat("검증", 14000)
	first := `{"type":"session","id":"native","cwd":"/fixture"}` + "\n" +
		`{"type":"message","id":"one","timestamp":1,"message":{"role":"user","content":"질문"}}` + "\n" +
		`{"type":"message","id":"two","parentId":"one","timestamp":2,"message":{"role":"assistant","content":"` + body + `"}}` + "\n"
	tail := `{"type":"message","id":"unfinished"`
	for _, test := range []struct {
		raw    string
		accept bool
	}{
		{first + tail + "\r\n \n", true},
		{first + tail + "\n \n" + first, false},
		{tail + "\n", false},
		{first + tail + "\n" + tail, false},
	} {
		if err := os.WriteFile(file, []byte(test.raw), 0600); err != nil {
			t.Fatal(err)
		}
		for _, mode := range []jsonlReadMode{activeMessages, fullTree} {
			got, err := readJSONLFile(file, mode)
			if !test.accept {
				if err == nil {
					t.Error("accepted corruption before the final line")
				}
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Summary.ID != "native" || got.Summary.Title != "질문" || got.ActiveLeafID != "two" || len(got.ActiveBranch) != 2 || str(got.ActiveBranch[1].Data["content"]) != body {
				t.Fatal("a scanner refill changed earlier entries")
			}
		}
	}
}

func TestPiBranchStopsAtAMissingOrRepeatedParent(t *testing.T) {
	entries := []jsonlEntry{
		{ID: "one", ParentID: "two"},
		{ID: "two", ParentID: "one"},
		{ID: "three", ParentID: "missing"},
		{ID: "exit", Type: "custom", Data: obj{"customType": "session_exit"}},
	}
	for _, test := range []struct {
		ask, leaf string
		ids       []string
	}{
		{"one", "one", []string{"two", "one"}}, {"two", "two", []string{"one", "two"}}, {"", "three", []string{"three"}}, {"unknown", "three", []string{"three"}},
	} {
		view, leaf := resolveJSONLActiveBranch(entries, test.ask)
		var ids []string
		for _, v := range view {
			ids = append(ids, v.ID)
		}
		if leaf != test.leaf || !slices.Equal(ids, test.ids) {
			t.Errorf("got %q %v, wanted %q %v", leaf, ids, test.leaf, test.ids)
		}
	}
}

func TestPiSummaryReadsOnlyFirstUserTitleAndLastAssistantModel(t *testing.T) {
	header := `{"type":"session","id":"one","cwd":"/project","parentSession":"other","timestamp":"2026-11-03T23:59:49.030Z"}`
	lines := []string{
		header,
		`{"type":"message","id":"a","message":{"role":"user","content":[]}}`,
		`{"type":"message","id":"b","message":{"role":"user","content":[{"type":"text","text":"첫 질문"}]}}`,
		`{"type":"message","id":"c","message":{"role":"user","content":"ignored"}}`,
		`{"type":"message","id":"d","message":{"role":"assistant","provider":"p","model":"earlier"}}`,
		`{"type":"thinking_level_change","thinkingLevel":"high"}`,
		`{"type":"message","id":"e","message":{"role":"assistant","provider":"p","model":"last"}}`,
	}
	path := filepath.Join(t.TempDir(), "summary.jsonl")
	read := func(extra ...string) agentSessionSummary {
		t.Helper()
		body := strings.Join(append(slices.Clone(lines), extra...), "\n")
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		short, err := readJSONLFile(path, summaryOnly)
		if err != nil {
			t.Fatal(err)
		}
		if len(short.Entries) != 0 || len(short.ActiveBranch) != 0 || len(short.TreeNodes) != 0 {
			t.Fatal("list read retained messages")
		}
		return short.Summary
	}
	first := read()
	if first.ID != "one" || first.Title != "첫 질문" || first.Model != "p/last" || first.ThinkingLevel != "high" || first.ParentSession != "other" {
		t.Errorf("summary lost metadata: %+v", first)
	}
	full, err := parseJSONLFile(path)
	if err != nil || full.Summary != first {
		t.Fatalf("list and details disagree: %+v %v", full, err)
	}
	last := read(
		`{"type":"model_change","provider":"q","modelId":"v2"}`,
		`{"type":"message","message":{"role":"assistant","provider":"old","model":"wrong"},"message":false}`,
		`{"type":"message","message":{"role":"assistant","provider":"old","model":"wrong"},"message":{"model":"x"}}`,
		`{"type":"model_change","provider":"test","model_id":"notModelId"}`,
		`{"type":"TITLE","title":"not a title"}`,
		`{"Type":"title","TITLE":" 새 제목 "}`,
		`{"type":"message"`,
	)
	if last.Title != "새 제목" || last.Model != "q/v2" {
		t.Errorf("lost title or model in unusual history: %+v", last)
	}
}

func TestPiTextStillConcatenatesSplitBlocks(t *testing.T) {
	for _, want := range []string{"", "첫", "첫줄", "첫줄\n끝"} {
		var parts []any
		for _, r := range want {
			parts = append(parts, obj{"type": "toolCall"}, obj{"type": "text", "text": ""}, obj{"type": "text", "text": string(r)})
		}
		if got := extractPiMessageText(obj{"content": parts}); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
