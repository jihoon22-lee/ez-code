package ade

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestFixtureModelReportsUsageOnlyUnderTestControl(t *testing.T) {
	read := func(barrier *modelBarrier) string {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		base, err := demoModel(ctx, new(atomic.Uint64), barrier)
		if err != nil {
			t.Fatal(err)
		}
		response, err := http.Post(base+"/chat/completions", "application/json",
			strings.NewReader(`{"stream":true,"messages":[{"role":"user","content":"hi"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		return string(body)
	}
	if testing.Short() {
		t.Skip("streams the fixture reply")
	}
	controlled := read(&modelBarrier{})
	if !strings.Contains(controlled, `"usage":{"completion_tokens":340`) || !strings.Contains(controlled, `"cached_tokens":800`) {
		t.Fatalf("no usage chunk: %s", controlled)
	}
	if demo := read(nil); strings.Contains(demo, `"usage"`) {
		t.Fatal("demo mode must not invent usage")
	}
}

// The usage harness asks the test-control model to call read once; the
// OpenTelemetry tool span comes from that call.
func TestFixtureModelCallsReadOnceUnderTestControl(t *testing.T) {
	ask := func(barrier *modelBarrier, body string) string {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		base, err := demoModel(ctx, new(atomic.Uint64), barrier)
		if err != nil {
			t.Fatal(err)
		}
		response, err := http.Post(base+"/chat/completions", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		raw, _ := io.ReadAll(response.Body)
		return string(raw)
	}
	tools := `"tools":[{"type":"function","function":{"name":"read"}}]`
	asked := `{"stream":true,` + tools + `,"messages":[{"role":"user","content":[{"type":"text","text":"[ez-code fixture: read file] /tmp/w/f.txt"}]}]}`
	call := ask(&modelBarrier{}, asked)
	if !strings.Contains(call, `"name":"read"`) || !strings.Contains(call, `"arguments":"{\"path\":\"/tmp/w/f.txt\"}"`) ||
		!strings.Contains(call, `"finish_reason":"tool_calls"`) || !strings.Contains(call, `"cached_tokens":800`) {
		t.Fatalf("no read call: %s", call)
	}
	if testing.Short() {
		t.Skip("streams the fixture reply")
	}
	answered := `{"stream":true,` + tools + `,"messages":[{"role":"user","content":"[ez-code fixture: read file] /tmp/w/f.txt"},
		{"role":"assistant","tool_calls":[]},{"role":"tool","content":"x"}]}`
	for name, reply := range map[string]string{
		"after the result":     ask(&modelBarrier{}, answered),
		"without test mode":    ask(nil, asked),
		"without read":         ask(&modelBarrier{}, strings.Replace(asked, `"read"`, `"glob"`, 1)),
		"with a relative path": ask(&modelBarrier{}, strings.Replace(asked, "/tmp/w/f.txt", "f.txt", 1)),
	} {
		if strings.Contains(reply, "tool_calls") {
			t.Fatalf("%s: a tool was called: %s", name, reply)
		}
	}
}
