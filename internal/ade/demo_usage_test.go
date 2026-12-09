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
