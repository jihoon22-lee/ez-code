package ade

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// scriptedReply is one answer of a scriptedModel.
type scriptedReply struct {
	think, text string
	calls       []scriptedCall
}

type scriptedCall struct {
	name string
	args obj
}

// scriptedModel is an OpenAI-compatible server on this machine that answers
// as the script says, so a real CLI uses its tools without an account.
type scriptedModel struct {
	url string
	mu  sync.Mutex
	// tools are the names of all tools a request has offered.
	tools []string
	// system and results are the instructions and all tool results of the
	// conversation in the latest request.
	system  string
	results []string
	calls   int
}

// The script gets the latest user text and how many tool results followed it.
func newScriptedModel(t *testing.T, script func(user string, results int) scriptedReply) *scriptedModel {
	t.Helper()
	m := &scriptedModel{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		system, user, results, before := "", "", []string(nil), 0
		for _, msg := range body.Messages {
			switch msg.Role {
			case "system", "developer":
				system += string(msg.Content)
			case "user":
				user, before = string(msg.Content), len(results)
			case "tool":
				results = append(results, string(msg.Content))
			}
		}
		m.mu.Lock()
		m.system, m.results = system, results
		m.calls++
		number := m.calls
		for _, tool := range body.Tools {
			if !slices.Contains(m.tools, tool.Function.Name) {
				m.tools = append(m.tools, tool.Function.Name)
			}
		}
		m.mu.Unlock()
		// A script that no longer matches what the CLI does must not loop.
		reply := scriptedReply{text: "stop"}
		if number <= 40 {
			reply = script(user, len(results)-before)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(delta obj, finish any) {
			raw, _ := json.Marshal(obj{"id": "c1", "object": "chat.completion.chunk", "created": 1, "model": "mock-llm",
				"choices": []obj{{"index": 0, "delta": delta, "finish_reason": finish}}, "usage": obj{"prompt_tokens": 25, "completion_tokens": 7, "total_tokens": 32}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
			w.(http.Flusher).Flush()
		}
		if reply.think != "" {
			send(obj{"role": "assistant", "reasoning_content": reply.think}, nil)
		}
		if reply.text != "" {
			send(obj{"role": "assistant", "content": reply.text}, nil)
		}
		finish := "stop"
		for i, call := range reply.calls {
			finish = "tool_calls"
			args, _ := json.Marshal(call.args)
			send(obj{"tool_calls": []obj{{"index": i, "id": fmt.Sprintf("call_%d_%d", number, i), "type": "function", "function": obj{"name": call.name, "arguments": string(args)}}}}, nil)
		}
		send(obj{}, finish)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	m.url = srv.URL
	return m
}

func (m *scriptedModel) offered(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Contains(m.tools, name)
}

// scriptedClient talks to a real CLI the way the Daemon does.
type scriptedClient struct {
	t      *testing.T
	p      *Provider
	stream chan obj
	seen   func(obj) // told of every event of a run as it comes
}

func newScriptedClient(t *testing.T, p *Provider, dir string) *scriptedClient {
	t.Helper()
	ctx := t.Context()
	choices, err := p.discoverChoices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p.catalog.Store(choices)
	c := &scriptedClient{t: t, p: p.inWorkspace("p1", Workspace{ID: "w1", Directory: dir}), stream: make(chan obj, 1024)}
	connected := make(chan struct{})
	go func() {
		_ = p.subscribe(ctx, func() { close(connected) }, func(e obj) { c.stream <- e }, nil)
	}()
	<-connected
	return c
}

// create opens a session, which is a read-only review if review is its ID.
func (c *scriptedClient) create(agent, review string) string {
	c.t.Helper()
	session, err := c.p.createSession(c.t.Context(), "Signals", agent, "mock/mock-llm", review, nil)
	if err != nil {
		c.t.Fatalf("create: %v", err)
	}
	return str(session["id"])
}

// prompt sends one message, allows what the CLI asks for and returns the
// events until the run is over.
func (c *scriptedClient) prompt(sid, agent, message, text string, files ...promptAttachment) (events []obj) {
	c.t.Helper()
	ctx := c.t.Context()
	if _, err := c.p.sendPrompt(ctx, sid, text, agent, "mock/mock-llm", message, files...); err != nil {
		c.t.Fatalf("prompt: %v", err)
	}
	limit := time.After(45 * time.Second)
	for {
		select {
		case e := <-c.stream:
			events = append(events, e)
			if c.seen != nil {
				c.seen(e)
			}
			switch e["type"] {
			case "permission.asked":
				requests, err := c.p.attentionRequests(ctx)
				if err != nil {
					c.t.Fatal(err)
				}
				for _, request := range requests {
					if err := c.p.replyAttention(ctx, request, AttentionReply{Action: "once"}); err != nil {
						c.t.Fatalf("allow: %v", err)
					}
				}
			case "session.execution.succeeded":
				return events
			case "session.execution.failed", "session.execution.interrupted":
				c.t.Fatalf("run ended badly: %v", e)
			}
		case <-limit:
			c.t.Fatalf("the run did not end: %v", events[max(0, len(events)-6):])
		}
	}
}

// checkLiveMessages compares the stream with the stored conversation: every
// step and every tool call must be under the ID the history shows for it.
func checkLiveMessages(t *testing.T, p *Provider, dir, sid string, events []obj) {
	t.Helper()
	scoped := p.inWorkspace("p1", Workspace{ID: "w1", Directory: dir})
	res, err := scoped.call(t.Context(), "GET", scoped.sessionPath(sid)+"/message", nil)
	if err != nil {
		t.Fatal(err)
	}
	var stored []string
	owner := map[string]string{}
	for _, raw := range rows(scoped.unwrap(res)) {
		m := object(raw)
		if m["type"] != "assistant" {
			continue
		}
		stored = append(stored, str(m["id"]))
		for _, part := range rows(m["content"]) {
			if part := object(part); part["type"] == "tool" {
				owner[str(part["id"])] = str(m["id"])
			}
		}
	}
	var steps []string
	for _, step := range eventsOf(events, "session.step.started") {
		steps = append(steps, str(step["assistantMessageID"]))
	}
	if !slices.Equal(steps, stored) {
		t.Fatalf("streamed messages %q, stored %q", steps, stored)
	}
	calls := eventsOf(events, "session.tool.called")
	if len(calls) == 0 || len(calls) != len(owner) {
		t.Fatalf("streamed %d calls, stored %d", len(calls), len(owner))
	}
	for _, call := range append(calls, eventsOf(events, "session.tool.success")...) {
		if id := str(call["id"]); call["assistantMessageID"] != owner[id] || str(call["name"]) == "" {
			t.Fatalf("call %v is stored in message %s", call, owner[id])
		}
	}
}

func hasNotice(events []obj, text string) bool {
	return slices.ContainsFunc(eventsOf(events, "session.notice"), func(n obj) bool { return strings.Contains(str(n["message"]), text) })
}
