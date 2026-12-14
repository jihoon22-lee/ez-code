package ade

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// terminalStream is n bytes of terminal output: numbered lines that mix
// ASCII, Korean and an emoji, with a colour sequence now and then, so that a
// cut anywhere can fall inside a character, a sequence or a line.
func terminalStream(n int) []byte {
	var out bytes.Buffer
	for line := 1; out.Len() < n; line++ {
		if line%7 == 0 {
			out.WriteString("\x1b[32m")
		}
		fmt.Fprintf(&out, "L%06d 터미널 출력 🙂 %s\x1b[0m\r\n", line, strings.Repeat("x", line%61))
	}
	return out.Bytes()[:n]
}

// endedTerminalWith starts a terminal, has it print output and lets it exit
// with code 0, so that what it retains no longer changes.
func endedTerminalWith(t *testing.T, s *State, mux *http.ServeMux, processes chan *fakeTerminalProcess, output []byte) terminalView {
	t.Helper()
	view := createFixtureTerminal(t, mux)
	process := <-processes
	if _, err := process.output.Write(output); err != nil {
		t.Fatal(err)
	}
	settleFakeTerminal(t, s, view, process)
	return view
}

// legacyTerminalEvents is the SSE body a v0.9.0 Daemon sends for an ended
// terminal: the 256 KiB it retains, read from the cursor in 8 KiB pieces,
// after a gap event when the cursor was older than that, then the status.
func legacyTerminalEvents(output []byte, cursor int, status terminalView) string {
	oldest := max(0, len(output)-terminalReplayCapacity)
	start := max(oldest, min(cursor, len(output)))
	var body strings.Builder
	if start != cursor {
		fmt.Fprintf(&body, "event: gap\ndata: {\"first\":%d}\n\n", start)
	}
	for at := start; at < len(output); at += terminalReadChunk {
		end := min(at+terminalReadChunk, len(output))
		fmt.Fprintf(&body, "id: %d\nevent: output\ndata: {\"data\":%q}\n\n", end, base64.StdEncoding.EncodeToString(output[at:end]))
	}
	raw, _ := json.Marshal(status)
	fmt.Fprintf(&body, "event: status\ndata: %s\n\n", raw)
	return body.String()
}

// A request without frames=1 is what a web client of v0.9.0 or earlier sends.
// The Daemon answers it byte for byte as v0.9.0 did, however much more output
// it keeps: the event stream and the WebSocket start at the retained 256 KiB.
func TestTerminalLegacyStreamsAreByteIdentical(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	output := terminalStream(1<<20 + 123)
	view := endedTerminalWith(t, s, mux, processes, output)
	status := s.terminals.lookup("a", view.ID).snapshot()
	target := "/api/workspaces/a/terminals/" + view.ID

	for _, cursor := range []int{0, 1000, len(output) - terminalReplayCapacity, len(output) - 5000, len(output)} {
		path := target + "/events?epoch=daemon-epoch"
		if cursor != 0 {
			path += fmt.Sprintf("&cursor=%d", cursor)
		}
		got := terminalRequest(t, mux, "GET", path, "", 200).Body.String()
		if want := legacyTerminalEvents(output, cursor, status); got != want {
			t.Fatalf("event stream from %d differs from v0.9.0's (%d bytes, want %d)", cursor, len(got), len(want))
		}
	}
	// Last-Event-ID takes the place of the cursor, as before.
	request := httptest.NewRequest("GET", target+"/events?epoch=daemon-epoch", nil)
	request.Header.Set("Last-Event-ID", fmt.Sprint(len(output)-100))
	resumed := httptest.NewRecorder()
	mux.ServeHTTP(resumed, request)
	if want := legacyTerminalEvents(output, len(output)-100, status); resumed.Body.String() != want {
		t.Fatalf("resumed event stream differs from v0.9.0's: %q", resumed.Body.String())
	}

	server := httptest.NewServer(mux)
	defer server.Close()
	for _, after := range []string{"", "0", "1000", fmt.Sprint(len(output) - 5000), "not-a-number"} {
		url := "ws" + strings.TrimPrefix(server.URL, "http") + target + "/ws?epoch=daemon-epoch"
		if after != "" {
			url += "&after=" + after
		}
		frames, reason := readTerminalSocket(t, url)
		start := max(0, len(output)-terminalReplayCapacity)
		if after == fmt.Sprint(len(output)-5000) {
			start = len(output) - 5000
		}
		var want [][]byte
		for at := start; at < len(output); at += terminalReadChunk {
			want = append(want, output[at:min(at+terminalReadChunk, len(output))])
		}
		if len(frames) != len(want) || reason != "terminal exited" {
			t.Fatalf("after=%q: %d frames closed with %q, want %d frames and the exit reason", after, len(frames), reason, len(want))
		}
		for i, frame := range frames {
			if frame.kind != websocket.MessageBinary || !bytes.Equal(frame.data, want[i]) {
				t.Fatalf("after=%q: frame %d differs from v0.9.0's", after, i)
			}
		}
	}
}

type terminalFrame struct {
	kind websocket.MessageType
	data []byte
}

// readTerminalSocket reads a terminal WebSocket until the Daemon closes it
// and returns its frames and the close reason.
func readTerminalSocket(t *testing.T, url string) ([]terminalFrame, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(-1)
	var frames []terminalFrame
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			var closed websocket.CloseError
			if !errors.As(err, &closed) {
				t.Fatalf("socket ended without a close frame: %v", err)
			}
			return frames, closed.Reason
		}
		frames = append(frames, terminalFrame{kind, data})
	}
}

// What a client sends stays what it was: resize is the only control message,
// and any other text, JSON included, is typed into the shell. A web client
// that sent a new control message to a v0.9.0 Daemon would type it.
func TestTerminalSocketInputIsUnchanged(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	view := createFixtureTerminal(t, mux)
	process := <-processes
	conn, ctx := dialTerminal(t, mux, view)
	typed := []string{`{"type":"replay","after":5}`, `{"type":"history"}`, "ls\n"}
	for _, text := range typed {
		if err := conn.Write(ctx, websocket.MessageText, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"resize","cols":120,"rows":40}`)); err != nil {
		t.Fatal(err)
	}
	want := strings.Join(typed, "")
	deadline := time.Now().Add(5 * time.Second)
	for {
		process.mu.Lock()
		size := process.size
		process.mu.Unlock()
		if string(process.received()) == want && size == (terminalSize{120, 40}) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the shell received %q at %+v, want %q at 120x40", process.received(), size, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
	settleFakeTerminal(t, s, view, process)
}
