package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The acceptance runner holds the local model after its first chunk to make
// overlapping native runs reproducible even on a slow CI host.
// It can also fail the next model requests to reproduce a transient upstream
// error on both Native binaries.
type modelBarrier struct {
	mu   sync.Mutex
	held chan struct{}

	failStatus, failRemaining int
	failed                    uint64
}

// takeFailure consumes one armed failure and returns its status, or 0.
func (b *modelBarrier) takeFailure() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failRemaining == 0 {
		return 0
	}
	b.failRemaining--
	b.failed++
	return b.failStatus
}

func (b *modelBarrier) failRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		b.mu.Lock()
		view := obj{"remaining": b.failRemaining, "failed": b.failed}
		b.mu.Unlock()
		writeJSON(w, view)
		return
	}
	if r.Method == http.MethodDelete {
		b.mu.Lock()
		b.failRemaining = 0
		b.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var in struct {
		Status int `json:"status"`
		Count  int `json:"count"`
	}
	if !input(w, r, &in) {
		return
	}
	if in.Status < 400 || in.Status > 599 || in.Count < 1 || in.Count > 20 {
		http.Error(w, "status must be 400-599 and count 1-20", http.StatusBadRequest)
		return
	}
	b.mu.Lock()
	b.failStatus, b.failRemaining = in.Status, in.Count
	b.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (b *modelBarrier) hold() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.held == nil {
		b.held = make(chan struct{})
	}
}
func (b *modelBarrier) release() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.held != nil {
		close(b.held)
		b.held = nil
	}
}
func (b *modelBarrier) wait(ctx context.Context) error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	held := b.held
	b.mu.Unlock()
	if held == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-held:
		return nil
	}
}

func lastUserText(messages []obj) string {
	for i := len(messages) - 1; i >= 0; i-- {
		message := messages[i]
		if str(message["role"]) != "user" {
			continue
		}
		if parts, ok := message["content"].([]any); ok && len(parts) == 1 {
			return str(object(parts[0])["text"])
		}
		return str(message["content"])
	}
	return ""
}

// fixtureReadMarker asks the test-control model to call Native's read tool
// on the absolute path that follows it, once per user message (the usage
// harness's OpenTelemetry tool span).
const fixtureReadMarker = "[ez-code fixture: read file] "

// fixtureFormMarker asks the test-control model to put up one generated form
// (Native's ez_surface tool) per user message and to answer in text once the
// form was answered (the A2A harness's input-required task).
const fixtureFormMarker = "[ez-code fixture: generated form]"

// fixtureForm is the form the test-control model puts up.
var fixtureForm = obj{"kind": "form", "title": "Fixture input", "fields": []obj{{"id": "answer", "label": "Answer"}},
	"fallback": "Answer the fixture form in the local app."}

// fixtureToolCall reports the path to read when the latest user message asks
// for it, read is offered and no tool result has answered it yet.
func fixtureToolCall(messages []obj, tools []obj) (string, bool) {
	path, ok := strings.CutPrefix(lastUserText(messages), fixtureReadMarker)
	if !ok || !filepath.IsAbs(path) || !fixtureToolDue(messages, tools, "read") {
		return "", false
	}
	return path, true
}

// fixtureToolDue reports that the tool is offered and that no tool result
// came after the latest user message.
func fixtureToolDue(messages []obj, tools []obj, name string) bool {
	last := -1
	for i, message := range messages {
		if str(message["role"]) == "user" {
			last = i
		}
	}
	for _, message := range messages[last+1:] {
		if str(message["role"]) == "tool" {
			return false
		}
	}
	for _, tool := range tools {
		if str(object(tool["function"])["name"]) == name {
			return true
		}
	}
	return false
}

// streamFixtureToolCall answers with one call of the tool and the fixture usage.
func streamFixtureToolCall(w http.ResponseWriter, name string, input obj) {
	id := "chatcmpl-" + token()[:12]
	arguments, _ := json.Marshal(input)
	w.Header().Set("Content-Type", "text/event-stream")
	flush := w.(http.Flusher)
	emit := func(chunk obj) {
		chunk["id"], chunk["object"], chunk["created"], chunk["model"] = id, "chat.completion.chunk", time.Now().Unix(), "demo"
		b, _ := json.Marshal(chunk)
		fmt.Fprintf(w, "data: %s\n\n", b)
		flush.Flush()
	}
	emit(obj{"choices": []obj{{"index": 0, "delta": obj{"role": "assistant"}, "finish_reason": nil}}})
	call := obj{"index": 0, "id": "call_ezfixture_" + token()[:12], "type": "function", "function": obj{"name": name, "arguments": string(arguments)}}
	emit(obj{"choices": []obj{{"index": 0, "delta": obj{"tool_calls": []obj{call}}, "finish_reason": nil}}})
	emit(obj{"choices": []obj{{"index": 0, "delta": obj{}, "finish_reason": "tool_calls"}}})
	emit(obj{"choices": []obj{}, "usage": fixtureUsage})
	fmt.Fprint(w, "data: [DONE]\n\n")
	flush.Flush()
}

// fixtureUsage is the OpenAI-style usage the test-control model reports for
// every streamed reply (prompt tokens include the cached ones).
var fixtureUsage = obj{
	"prompt_tokens": 1200, "completion_tokens": 340, "total_tokens": 1540,
	"prompt_tokens_details":     obj{"cached_tokens": 800},
	"completion_tokens_details": obj{"reasoning_tokens": 60},
}

// Serve a deterministic chat-completions stream to the real native engines.
func demoModel(ctx context.Context, requests *atomic.Uint64, barrier *modelBarrier) (string, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Stream   bool  `json:"stream"`
			Messages []obj `json:"messages"`
			Tools    []obj `json:"tools"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&input) != nil {
			http.Error(w, "bad request", 400)
			return
		}
		requests.Add(1)
		if barrier != nil {
			if status := barrier.takeFailure(); status != 0 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				writeJSON(w, obj{"error": obj{"message": "Fixture upstream failure", "type": "server_error"}})
				return
			}
			switch lastUserText(input.Messages) {
			case "[ez-code fixture: reject model request]":
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				writeJSON(w, obj{"error": obj{"message": "Fixture rejected the model request", "type": "invalid_request_error"}})
				return
			case "[ez-code fixture: wait before output]":
				if barrier.wait(r.Context()) != nil {
					return
				}
			}
			if path, ok := fixtureToolCall(input.Messages, input.Tools); ok && input.Stream {
				streamFixtureToolCall(w, "read", obj{"path": path})
				return
			}
			if lastUserText(input.Messages) == fixtureFormMarker && fixtureToolDue(input.Messages, input.Tools, "ez_surface") && input.Stream {
				streamFixtureToolCall(w, "ez_surface", fixtureForm)
				return
			}
		}
		reply := []string{"데모 작업을 시작했습니다. ", "두 Provider는 독립된 환경에서 실행됩니다. ", "현재 세션의 이벤트를 수집하고 있습니다. ", "Gateway 연결이 끊겨도 작업은 계속됩니다. ", "로컬 모델 응답을 완료했습니다."}
		id := "chatcmpl-" + token()[:12]
		if !input.Stream {
			var text string
			for _, part := range reply {
				text += part
			}
			writeJSON(w, obj{"id": id, "model": "demo", "object": "chat.completion", "choices": []obj{{"index": 0, "message": obj{"role": "assistant", "content": text}, "finish_reason": "stop"}}})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flush := w.(http.Flusher)
		emit := func(delta obj, finish any) {
			b, _ := json.Marshal(obj{"id": id, "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": "demo", "choices": []obj{{"index": 0, "delta": delta, "finish_reason": finish}}})
			fmt.Fprintf(w, "data: %s\n\n", b)
			flush.Flush()
		}
		emit(obj{"role": "assistant"}, nil)
		for index, part := range reply {
			emit(obj{"content": part}, nil)
			if index == 0 && barrier.wait(r.Context()) != nil {
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(900 * time.Millisecond):
			}
		}
		emit(obj{}, "stop")
		if barrier != nil {
			// Test-control only: deterministic usage so the live suites can
			// prove ledger ingestion on both Native binaries end to end.
			b, _ := json.Marshal(obj{"id": id, "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": "demo", "choices": []obj{},
				"usage": fixtureUsage})
			fmt.Fprintf(w, "data: %s\n\n", b)
			flush.Flush()
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
		flush.Flush()
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(listener)
	go func() { <-ctx.Done(); srv.Close() }()
	return "http://" + listener.Addr().String() + "/v1", nil
}
