package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

// agent is the other end of a connection.
type agent struct {
	t      *testing.T
	conn   *Conn
	lines  chan string // what the client sent
	out    *io.PipeWriter
	notes  chan string
	asked  chan string
	answer chan any // of the next request to the client
	logs   chan string
}

func (a *agent) Notified(method string, params json.RawMessage) {
	a.notes <- method + string(params)
}

func (a *agent) Requested(ctx context.Context, method string, params json.RawMessage) (any, error) {
	a.asked <- method + string(params)
	select {
	case answer := <-a.answer:
		if err, ok := answer.(error); ok {
			return nil, err
		}
		return answer, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func newAgent(t *testing.T) *agent {
	in, out := io.Pipe()
	sent, w := io.Pipe()
	a := &agent{t: t, lines: make(chan string, 64), out: out, notes: make(chan string, 64), asked: make(chan string, 8), answer: make(chan any, 8), logs: make(chan string, 8)}
	go func() {
		for r := bufio.NewScanner(sent); r.Scan(); {
			a.lines <- r.Text()
		}
	}()
	a.conn = Connect(t.Context(), in, w, a, func(text string) { a.logs <- text })
	t.Cleanup(func() { a.conn.Close(); out.Close(); w.Close() })
	return a
}

func (a *agent) say(lines ...string) {
	a.t.Helper()
	if _, err := io.WriteString(a.out, strings.Join(lines, "\n")+"\n"); err != nil {
		a.t.Fatal(err)
	}
}

func next[T any](t *testing.T, from chan T) T {
	t.Helper()
	select {
	case v := <-from:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("nothing came")
		panic("unreachable")
	}
}

func expect(t *testing.T, from chan string, want string) {
	t.Helper()
	if got := next(t, from); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func (a *agent) prompt(ctx context.Context) (chan PromptResult, chan error) {
	results, errs := make(chan PromptResult, 1), make(chan error, 1)
	go func() {
		var result PromptResult
		err := a.conn.Call(ctx, "session/prompt", PromptParams{SessionID: "s", Prompt: []Block{Text("hi")}}, &result)
		results <- result
		errs <- err
	}()
	return results, errs
}

func TestCallsGetTheirOwnAnswers(t *testing.T) {
	a := newAgent(t)
	first, _ := a.prompt(t.Context())
	expect(t, a.lines, `{"jsonrpc":"2.0","id":1,"method":"session/prompt","params":{"sessionId":"s","prompt":[{"type":"text","text":"hi"}]}}`)
	second, _ := a.prompt(t.Context())
	next(t, a.lines)
	a.say(`{"jsonrpc":"2.0","id":2,"result":{"stopReason":"cancelled"}}`, `{"jsonrpc":"2.0","id":7,"result":{}}`, `{"jsonrpc":"2.0","id":"1","result":{}}`,
		`{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`, `{"jsonrpc":"2.0","id":1,"result":{"stopReason":"again"}}`)
	if one, two := next(t, first), next(t, second); one.StopReason != "end_turn" || two.StopReason != StopCancelled {
		t.Fatalf("answers = %v, %v", one, two)
	}
}

func TestCallErrors(t *testing.T) {
	a := newAgent(t)
	_, errs := a.prompt(t.Context())
	next(t, a.lines)
	a.say(`{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"sign in","data":{"x":1}}}`)
	var refusal *Error
	if err := next(t, errs); !errors.As(err, &refusal) || refusal.Code != -32000 || string(refusal.Data) != `{"x":1}` || err.Error() != "ACP error -32000: sign in" {
		t.Fatalf("error = %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	_, errs = a.prompt(ctx)
	next(t, a.lines)
	cancel()
	if err := next(t, errs); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
	// Giving up sends nothing, and a late answer goes nowhere.
	a.say(`{"jsonrpc":"2.0","id":2,"result":{}}`)
	if err := a.conn.Notify(t.Context(), "session/cancel", SessionID{"s"}); err != nil {
		t.Fatal(err)
	}
	expect(t, a.lines, `{"jsonrpc":"2.0","method":"session/cancel","params":{"sessionId":"s"}}`)
}

func TestNotificationsKeepTheirOrder(t *testing.T) {
	a := newAgent(t)
	results, _ := a.prompt(t.Context())
	next(t, a.lines)
	var lines []string
	for i := range 20 {
		lines = append(lines, fmt.Sprintf(`{"jsonrpc":"2.0","method":"n","params":%d}`, i))
	}
	a.say(append(lines, `{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`)...)
	next(t, results)
	if len(a.notes) != 20 {
		t.Fatalf("the answer overtook the notifications: %d were handled", len(a.notes))
	}
	for i := range 20 {
		expect(t, a.notes, fmt.Sprintf("n%d", i))
	}
}

func TestRequestsOfTheAgent(t *testing.T) {
	a := newAgent(t)
	a.say(`{"jsonrpc":"2.0","id":"p1","method":"ask","params":{"q":1}}`)
	expect(t, a.asked, `ask{"q":1}`)
	// One that waits for the user does not hold up the rest.
	a.say(`{"jsonrpc":"2.0","method":"n"}`)
	expect(t, a.notes, "n")
	a.answer <- PermissionResult{Outcome: Selected("yes")}
	expect(t, a.lines, `{"jsonrpc":"2.0","id":"p1","result":{"outcome":{"outcome":"selected","optionId":"yes"}}}`)
	for _, tc := range []struct {
		answer any
		want   string
	}{
		{MethodNotFound("fs/read"), `{"jsonrpc":"2.0","id":3,"error":{"code":-32601,"message":"method not supported: fs/read"}}`},
		{errors.New("broken"), `{"jsonrpc":"2.0","id":3,"error":{"code":-32603,"message":"broken"}}`},
		{nil, `{"jsonrpc":"2.0","id":3,"result":{}}`},
	} {
		a.say(`{"jsonrpc":"2.0","id":3,"method":"fs/read"}`)
		next(t, a.asked)
		a.answer <- tc.answer
		expect(t, a.lines, tc.want)
	}
}

func TestTheEndOfTheAgent(t *testing.T) {
	a := newAgent(t)
	_, errs := a.prompt(t.Context())
	next(t, a.lines)
	a.say(`{"jsonrpc":"2.0","id":"p1","method":"ask"}`)
	next(t, a.asked)
	a.out.Close()
	if err := next(t, errs); !errors.Is(err, ErrClosed) {
		t.Fatalf("error = %v", err)
	}
	next(t, a.lines) // the request ended as well
	if err := a.conn.Call(t.Context(), "late", nil, nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("error = %v", err)
	}
}

func TestTheLastLineCounts(t *testing.T) {
	a := newAgent(t)
	results, errs := a.prompt(t.Context())
	next(t, a.lines)
	go func() {
		_, _ = io.WriteString(a.out, `{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`)
		a.out.Close()
	}()
	if result, err := next(t, results), next(t, errs); err != nil || result.StopReason != "end_turn" {
		t.Fatalf("result = %v, %v", result, err)
	}
}

func TestUnusableLines(t *testing.T) {
	a := newAgent(t)
	in := strings.Join([]string{
		"", "Loading settings", `{"jsonrpc":`, `{"method":"short"}`,
		`{"method":"long","params":"` + strings.Repeat("x", 200<<10) + `"}`,
		`{"method":"after"}`,
	}, "\n")
	if err := a.conn.read(bufio.NewReaderSize(strings.NewReader(in), 16), 100<<10); err != nil {
		t.Fatal(err)
	}
	expect(t, a.notes, "short")
	expect(t, a.notes, "after")
	if got := next(t, a.logs); !strings.HasPrefix(got, "skipped a line of 2048") {
		t.Fatalf("log = %s", got)
	}
}

func TestDecodeKeepsWhatItUnderstands(t *testing.T) {
	var p UpdateParams
	raw := `{"sessionId":"s","update":{"sessionUpdate":"tool_call_update","toolCallId":"c","title":7,"_meta":"odd","status":"completed",
		"content":[{"type":"diff","path":"a"},{"type":"content","content":{"type":"text","text":"one"}},"odd",{"type":"text","text":"two"}],"locations":[{"path":"a","line":"x"},{"path":"b","line":2}]}}`
	if err := Decode([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	u := p.Update
	if u.ID != "c" || u.Status != "completed" || u.Title != "" || u.Content.Text() != "one\ntwo" || len(u.Locations) != 2 || u.Locations[1].Line != 2 {
		t.Fatalf("update = %+v", u)
	}
	u = Update{}
	if err := Decode([]byte(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hi"}}`), &u); err != nil || u.Content.Text() != "hi" {
		t.Fatalf("chunk = %+v, %v", u, err)
	}
	if err := Decode([]byte(`{`), &u); err == nil {
		t.Fatal("broken JSON was accepted")
	}
}

// An agent that has stopped reading costs its callers no more than their time.
func TestAnAgentThatDoesNotRead(t *testing.T) {
	in, out := io.Pipe()
	answers, _ := io.Pipe()
	c := Connect(t.Context(), answers, out, &agent{t: t}, func(string) {})
	defer c.Close()
	within := func(what string, call func(context.Context) error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- call(ctx) }()
		select {
		case err := <-done:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("%s: %v", what, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s goes on after its time", what)
		}
	}
	within("a call", func(ctx context.Context) error { return c.Call(ctx, "first", nil, nil) })
	within("the next", func(ctx context.Context) error { return c.Call(ctx, "given-up", nil, nil) })
	within("a notification", func(ctx context.Context) error { return c.Notify(ctx, "cancel", nil) })

	// Once it reads again, it finds whole lines, and none that was given up
	// before it was begun.
	sent := make(chan error, 1)
	go func() { sent <- c.Notify(t.Context(), "last", nil) }()
	lines := bufio.NewScanner(in)
	for _, want := range []string{"first", "last"} {
		var msg message
		if !lines.Scan() || json.Unmarshal(lines.Bytes(), &msg) != nil || msg.Method != want {
			t.Fatalf("the agent reads %q, want %s", lines.Text(), want)
		}
	}
	if err := <-sent; err != nil {
		t.Error(err)
	}
}
