package ade

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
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

// holdTerminalWriters makes the writer of every terminal stream wait before
// it reads output, as a client too slow to take it holds the writer back.
// reached receives once a writer waits; release lets them all go on.
func holdTerminalWriters(t *testing.T) (reached <-chan struct{}, release func()) {
	t.Helper()
	held, waiting := make(chan struct{}), make(chan struct{}, 1)
	var once sync.Once
	release = func() { once.Do(func() { close(held) }) }
	pause := func() {
		select {
		case waiting <- struct{}{}:
		default:
		}
		<-held
	}
	terminalWriterPause.Store(&pause)
	t.Cleanup(func() {
		release()
		terminalWriterPause.Store(nil)
	})
	return waiting, release
}

// terminalControl is a text frame of a framed stream.
type terminalControl struct {
	Type    string `json:"type"`
	Start   uint64 `json:"start"`
	End     uint64 `json:"end"`
	Oldest  uint64 `json:"oldest"`
	Resumed bool   `json:"resumed"`
}

// followFrames checks a framed stream that was asked to start at after
// against the output: binary frames continue exactly where the stream is, a
// gap frame skips forward over bytes that are gone, and the stream reaches
// the end. It returns the replay frame and the number of gaps.
func followFrames(t *testing.T, frames []terminalFrame, output []byte, after uint64) (replay terminalControl, gaps int) {
	t.Helper()
	at := after
	for i, frame := range frames {
		if frame.kind == websocket.MessageText {
			var control terminalControl
			if err := json.Unmarshal(frame.data, &control); err != nil {
				t.Fatalf("frame %d is text but not a control frame: %q", i, frame.data)
			}
			switch {
			case control.Type == "replay" && i == 0:
				replay, at = control, control.Start
			case control.Type == "gap" && control.Start > at:
				at = control.Start
				gaps++
			default:
				t.Fatalf("unexpected control frame %d at %d: %+v", i, at, control)
			}
			continue
		}
		if at+uint64(len(frame.data)) > uint64(len(output)) || !bytes.Equal(frame.data, output[at:at+uint64(len(frame.data))]) {
			t.Fatalf("frame %d is not the output at %d: the stream skipped bytes without a gap frame", i, at)
		}
		at += uint64(len(frame.data))
	}
	if at != uint64(len(output)) {
		t.Fatalf("the stream ended at %d of %d bytes", at, len(output))
	}
	return replay, gaps
}

// A client slower than its terminal falls behind. In framed mode it then gets
// every byte from where it is, from the segments behind the ring, and where
// bytes are gone it is told so by a gap frame. It never skips bytes silently,
// as an unframed stream does (and keeps doing, byte for byte as before).
func TestTerminalFramedSocketNeverSkipsSilently(t *testing.T) {
	for _, tc := range []struct {
		name    string
		printed int
		gaps    int
	}{
		{"within what is kept", 12 << 10, 0},
		{"beyond what is kept", 64 << 10, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, mux, processes := setupTerminalRoutes(t)
			// A 4 KiB ring and four segments of 4 KiB: 20 KiB kept.
			s.terminals.ring = 4 << 10
			s.terminals.segments = newTerminalSegments(4<<10, 4, 64<<10)
			view := createFixtureTerminal(t, mux)
			process := <-processes
			reached, release := holdTerminalWriters(t)
			server := httptest.NewServer(mux)
			defer server.Close()
			url := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/workspaces/a/terminals/" + view.ID + "/ws?epoch=daemon-epoch&frames=1&after=0"
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			conn, _, err := websocket.Dial(ctx, url, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.CloseNow()
			<-reached
			output := terminalStream(tc.printed)
			if _, err := process.output.Write(output); err != nil {
				t.Fatal(err)
			}
			waitForPrinted(t, s.terminals.lookup("a", view.ID), len(output))
			release()
			settleFakeTerminal(t, s, view, process)
			var frames []terminalFrame
			for {
				kind, data, err := conn.Read(ctx)
				if err != nil {
					if reason := websocket.CloseStatus(err); reason != websocket.StatusNormalClosure {
						t.Fatalf("socket ended with %v", err)
					}
					break
				}
				frames = append(frames, terminalFrame{kind, data})
			}
			if _, gaps := followFrames(t, frames, output, 0); gaps != tc.gaps {
				t.Fatalf("%d gap frames, want %d", gaps, tc.gaps)
			}
		})
	}
}

// waitForPrinted waits until a terminal appended n bytes: the pipe of a fake
// terminal hands them over before the terminal appends them.
func waitForPrinted(t *testing.T, terminal *terminalSession, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		terminal.mu.Lock()
		end := terminal.history.ring.End()
		terminal.mu.Unlock()
		if end == uint64(n) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the terminal appended %d of %d bytes", end, n)
		}
		time.Sleep(time.Millisecond)
	}
}

func smallHistory(s *State) {
	// A 4 KiB ring and four segments of 4 KiB: a terminal keeps 20 KiB.
	s.terminals.ring = 4 << 10
	s.terminals.segments = newTerminalSegments(4<<10, 4, 64<<10)
}

// lineStart holds that a framed stream or page that does not start where it
// was asked starts at a line found within terminalLineSearch bytes.
func lineStart(t *testing.T, output []byte, raw, start uint64) {
	t.Helper()
	if start != raw && (output[start-1] != '\n' || start-raw > terminalLineSearch || bytes.IndexByte(output[raw:start-1], '\n') >= 0) {
		t.Fatalf("start %d moved from %d but not to the next line", start, raw)
	}
}

// A framed stream resumes exactly where the client asks when every byte from
// there is kept, from the segments as from the ring, and otherwise starts at
// a tail that begins at a line. Either way it says so first.
func TestTerminalFramedSocketStartsWhereAsked(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	output := terminalStream(3<<20 + 77)
	view := endedTerminalWith(t, s, mux, processes, output)
	server := httptest.NewServer(mux)
	defer server.Close()
	base := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/workspaces/a/terminals/" + view.ID + "/ws?epoch=daemon-epoch&frames=1"
	end := uint64(len(output))
	for _, tc := range []struct {
		query   string
		resumed bool
		start   uint64 // where the stream starts, before it moves to a line
	}{
		{"", false, end - terminalTailDefault},
		{"&tail=1000", false, end - 1000},
		{"&tail=999999999", false, 0},
		{"&tail=0", false, end},
		{"&after=12345", true, 12345},
		{"&after=0", true, 0},
		{fmt.Sprintf("&after=%d", end), true, end},
		{fmt.Sprintf("&after=%d", end+5), false, end - terminalTailDefault},
		{"&after=12345&tail=10", true, 12345},
	} {
		frames, reason := readTerminalSocket(t, base+tc.query)
		if reason != "terminal exited" {
			t.Fatalf("%q closed with %q", tc.query, reason)
		}
		replay, gaps := followFrames(t, frames, output, 0)
		if replay.Type != "replay" || replay.Resumed != tc.resumed || replay.End != end || replay.Oldest != 0 || gaps != 0 {
			t.Fatalf("%q: replay %+v, %d gaps", tc.query, replay, gaps)
		}
		if tc.resumed && replay.Start != tc.start {
			t.Fatalf("%q resumed at %d, not exactly where asked", tc.query, replay.Start)
		}
		lineStart(t, output, tc.start, replay.Start)
	}
	for _, query := range []string{"&after=abc", "&after=-1", "&tail=x"} {
		path := "/api/workspaces/a/terminals/" + view.ID + "/ws?epoch=daemon-epoch&frames=1" + query
		terminalRequest(t, mux, "GET", path, "", http.StatusBadRequest)
	}
}

// When the bytes from where the client asks to resume are gone, the stream
// starts at a tail instead, and says it did not resume.
func TestTerminalFramedSocketRedrawsWhenTheBytesAreGone(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	smallHistory(s)
	output := terminalStream(64 << 10)
	view := endedTerminalWith(t, s, mux, processes, output)
	server := httptest.NewServer(mux)
	defer server.Close()
	frames, _ := readTerminalSocket(t, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/workspaces/a/terminals/"+view.ID+"/ws?epoch=daemon-epoch&frames=1&after=100")
	replay, gaps := followFrames(t, frames, output, 0)
	if replay.Resumed || replay.Oldest != 44<<10 || replay.Start != replay.Oldest || gaps != 0 {
		t.Fatalf("replay %+v with %d gaps, want a tail from the oldest byte kept", replay, gaps)
	}
}

// sseEvent is one event of a terminal event stream.
type sseEvent struct {
	name, id string
	data     []byte
}

func parseEvents(t *testing.T, body string) []sseEvent {
	t.Helper()
	var events []sseEvent
	for _, block := range strings.Split(strings.TrimSuffix(body, "\n\n"), "\n\n") {
		var event sseEvent
		for _, line := range strings.Split(block, "\n") {
			key, value, _ := strings.Cut(line, ": ")
			switch key {
			case "event":
				event.name = value
			case "id":
				event.id = value
			case "data":
				event.data = []byte(value)
			}
		}
		events = append(events, event)
	}
	return events
}

// followEvents is followFrames for a framed event stream: a replay event
// first, output events whose id is the offset after them, gap events, and
// status events: one whenever the stream finds the status changed, the last
// when the terminal has ended.
func followEvents(t *testing.T, events []sseEvent, output []byte) (replay terminalControl, gaps int) {
	t.Helper()
	var at uint64
	for i, event := range events {
		switch {
		case event.name == "replay" && i == 0:
			if err := json.Unmarshal(event.data, &replay); err != nil || replay.Type != "replay" {
				t.Fatalf("replay event %q", event.data)
			}
			at = replay.Start
		case event.name == "gap":
			var gap terminalControl
			if err := json.Unmarshal(event.data, &gap); err != nil || gap.Type != "gap" || gap.Start <= at {
				t.Fatalf("gap event %q at %d", event.data, at)
			}
			at = gap.Start
			gaps++
		case event.name == "output":
			var payload struct{ Data string }
			if err := json.Unmarshal(event.data, &payload); err != nil {
				t.Fatal(err)
			}
			chunk, _ := base64.StdEncoding.DecodeString(payload.Data)
			if !bytes.Equal(chunk, output[at:at+uint64(len(chunk))]) || event.id != fmt.Sprint(at+uint64(len(chunk))) {
				t.Fatalf("output event %d (id %s) is not the output at %d", i, event.id, at)
			}
			at += uint64(len(chunk))
		case event.name == "status":
		default:
			t.Fatalf("unexpected event %d %q at %d", i, event.name, at)
		}
	}
	if len(events) == 0 || events[len(events)-1].name != "status" {
		t.Fatal("the event stream did not end with the status")
	}
	if at != uint64(len(output)) {
		t.Fatalf("the event stream ended at %d of %d bytes", at, len(output))
	}
	return replay, gaps
}

// The event stream has the same framed mode: a replay event first, Last-Event-ID
// in place of after, and a gap event where a slow client lost bytes.
func TestTerminalFramedEventStream(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	output := terminalStream(3<<20 + 77)
	view := endedTerminalWith(t, s, mux, processes, output)
	target := "/api/workspaces/a/terminals/" + view.ID + "/events?epoch=daemon-epoch&frames=1"
	replay, _ := followEvents(t, parseEvents(t, terminalRequest(t, mux, "GET", target+"&after=777", "", 200).Body.String()), output)
	if !replay.Resumed || replay.Start != 777 || replay.End != uint64(len(output)) {
		t.Fatalf("replay %+v", replay)
	}
	request := httptest.NewRequest("GET", target+"&after=777", nil)
	request.Header.Set("Last-Event-ID", "5000")
	resumed := httptest.NewRecorder()
	mux.ServeHTTP(resumed, request)
	if replay, _ := followEvents(t, parseEvents(t, resumed.Body.String()), output); !replay.Resumed || replay.Start != 5000 {
		t.Fatalf("Last-Event-ID did not decide where the stream resumed: %+v", replay)
	}
	replay, _ = followEvents(t, parseEvents(t, terminalRequest(t, mux, "GET", target, "", 200).Body.String()), output)
	if replay.Resumed {
		t.Fatalf("a stream that did not ask to resume resumed: %+v", replay)
	}
	lineStart(t, output, uint64(len(output))-terminalTailDefault, replay.Start)
	terminalRequest(t, mux, "GET", target+"&after=x", "", http.StatusBadRequest)

	// A slow client of a running terminal.
	s, mux, processes = setupTerminalRoutes(t)
	smallHistory(s)
	view = createFixtureTerminal(t, mux)
	process := <-processes
	reached, release := holdTerminalWriters(t)
	recorder := httptest.NewRecorder()
	served := make(chan struct{})
	go func() {
		defer close(served)
		mux.ServeHTTP(recorder, httptest.NewRequest("GET", "/api/workspaces/a/terminals/"+view.ID+"/events?epoch=daemon-epoch&frames=1&after=0", nil))
	}()
	<-reached
	output = terminalStream(64 << 10)
	if _, err := process.output.Write(output); err != nil {
		t.Fatal(err)
	}
	waitForPrinted(t, s.terminals.lookup("a", view.ID), len(output))
	release()
	settleFakeTerminal(t, s, view, process)
	<-served
	if replay, gaps := followEvents(t, parseEvents(t, recorder.Body.String()), output); !replay.Resumed || replay.Start != 0 || gaps != 1 {
		t.Fatalf("replay %+v with %d gaps, want a resumed stream with one gap", replay, gaps)
	}
}

type terminalPage struct {
	Start, End, Oldest uint64
	Data               []byte
}

func historyPage(t *testing.T, mux *http.ServeMux, path string) terminalPage {
	t.Helper()
	response := terminalRequest(t, mux, "GET", path, "", 200)
	if response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("page headers %v", response.Header())
	}
	var page terminalPage
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.End-page.Start != uint64(len(page.Data)) {
		t.Fatalf("page [%d,%d) carries %d bytes", page.Start, page.End, len(page.Data))
	}
	return page
}

// The history route pages back through everything a terminal keeps, a page
// of at most 1 MiB at a time that starts at a line unless it reaches the
// oldest byte kept, and paging back always ends.
func TestTerminalHistoryRoutePagesBackToTheStart(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	output := terminalStream(3<<20 + 77)
	view := endedTerminalWith(t, s, mux, processes, output)
	target := "/api/workspaces/a/terminals/" + view.ID + "/history?epoch=daemon-epoch"
	page := historyPage(t, mux, target)
	if page.End != uint64(len(output)) || page.Oldest != 0 || page.End-page.Start > terminalPageLimit {
		t.Fatalf("first page [%d,%d) oldest %d", page.Start, page.End, page.Oldest)
	}
	lineStart(t, output, page.End-terminalPageLimit, page.Start)
	collected := page.Data
	for pages := 1; page.Start > page.Oldest; pages++ {
		if pages > 8 {
			t.Fatal("paging back does not end")
		}
		page = historyPage(t, mux, fmt.Sprintf("%s&before=%d", target, page.Start))
		collected = append(page.Data, collected...)
	}
	if !bytes.Equal(collected, output) {
		t.Fatalf("pages give %d bytes that differ from the %d printed", len(collected), len(output))
	}
	if page := historyPage(t, mux, target+"&before=5000&limit=100"); page.End != 5000 || page.Start < 4900 || page.Start >= 5000 {
		t.Fatalf("a page of 100 bytes is [%d,%d)", page.Start, page.End)
	}
	if page := historyPage(t, mux, target+"&limit=99999999"); page.End-page.Start > terminalPageLimit {
		t.Fatalf("a page is %d bytes, more than 1 MiB", page.End-page.Start)
	}
	for _, query := range []string{"&limit=0", "&limit=x", "&before=x", "&before=-1"} {
		terminalRequest(t, mux, "GET", target+query, "", http.StatusBadRequest)
	}
	terminalRequest(t, mux, "GET", fmt.Sprintf("%s&before=%d", target, len(output)+1), "", http.StatusConflict)
	terminalRequest(t, mux, "GET", "/api/workspaces/a/terminals/"+view.ID+"/history?epoch=stale", "", http.StatusConflict)
	terminalRequest(t, mux, "GET", "/api/workspaces/a/terminals/"+view.ID+"/history", "", http.StatusConflict)
	terminalRequest(t, mux, "GET", "/api/workspaces/a/terminals/unknown/history?epoch=daemon-epoch", "", http.StatusNotFound)
	terminalRequest(t, mux, "GET", "/api/workspaces/b/terminals/"+view.ID+"/history?epoch=daemon-epoch", "", http.StatusNotFound)
}

// Pages of a terminal that lost its oldest bytes end at the oldest byte it
// keeps, and output without a newline pages back as well.
func TestTerminalHistoryRouteEndsAtTheOldestByteKept(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	smallHistory(s)
	output := bytes.Repeat([]byte("x한"), 16<<10)
	view := endedTerminalWith(t, s, mux, processes, output)
	target := "/api/workspaces/a/terminals/" + view.ID + "/history?epoch=daemon-epoch"
	page := historyPage(t, mux, target+"&limit=1000")
	oldest := page.Oldest
	if oldest != uint64(len(output))-20<<10 {
		t.Fatalf("oldest %d", oldest)
	}
	pages := 1
	collected := page.Data
	for page.Start > page.Oldest {
		if pages++; pages > 40 {
			t.Fatal("paging back does not end")
		}
		page = historyPage(t, mux, fmt.Sprintf("%s&limit=1000&before=%d", target, page.Start))
		if len(page.Data) == 0 {
			t.Fatalf("an empty page at %d before the oldest byte %d", page.Start, page.Oldest)
		}
		collected = append(page.Data, collected...)
	}
	if !bytes.Equal(collected, output[oldest:]) {
		t.Fatal("pages differ from the output kept")
	}
	for _, before := range []uint64{oldest, oldest - 1, 0} {
		if page := historyPage(t, mux, fmt.Sprintf("%s&before=%d", target, before)); len(page.Data) != 0 || page.Oldest != oldest {
			t.Fatalf("a page before %d returned %d bytes, oldest %d", before, len(page.Data), page.Oldest)
		}
	}
}

func TestTerminalHistoryFeatureIsOptionalForGateway(t *testing.T) {
	if !slices.Contains(daemonFeatures, "terminal-history-v1") || !slices.Contains(ReleaseContract().Provides, "terminal-history-v1") {
		t.Fatal("terminal-history-v1 is not announced")
	}
	if slices.Contains(gatewayFeatures, "terminal-history-v1") {
		t.Fatal("the Gateway requires terminal-history-v1 of its Daemon")
	}
	if ipcVersion != 1 {
		t.Fatalf("ipcVersion %d: a bump fails the check of either release against the other", ipcVersion)
	}
}

// Terminal output can carry secrets. A secret printed before the last
// 256 KiB is served by the history route, and read back through every route
// and dismissed it reaches neither the Daemon's log, which becomes a role
// log, nor its diagnostics, which go into the diagnose bundle.
func TestTerminalOutputReachesNoLog(t *testing.T) {
	const secret = "TERMINAL-SECRET-41c7f0"
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	t.Setenv("EZ_CODE_INSTANCE_ROOT", t.TempDir())
	s, mux, processes := setupTerminalRoutes(t)
	output := append([]byte(secret+"\r\n"), terminalStream(terminalReplayCapacity+64<<10)...)
	view := endedTerminalWith(t, s, mux, processes, output)
	target := "/api/workspaces/a/terminals/" + view.ID
	page := historyPage(t, mux, target+"/history?epoch=daemon-epoch")
	if page.Start != 0 || !bytes.HasPrefix(page.Data, []byte(secret)) {
		t.Fatalf("the history route does not serve the secret printed first: page [%d,%d)", page.Start, page.End)
	}
	for _, query := range []string{"", "&frames=1&after=0", "&frames=1"} {
		terminalRequest(t, mux, "GET", target+"/events?epoch=daemon-epoch"+query, "", 200)
	}
	server := httptest.NewServer(mux)
	defer server.Close()
	for _, query := range []string{"", "&frames=1&after=0"} {
		readTerminalSocket(t, "ws"+strings.TrimPrefix(server.URL, "http")+target+"/ws?epoch=daemon-epoch"+query)
	}
	terminalRequest(t, mux, "DELETE", target+"?epoch=daemon-epoch", "", 204)
	if bytes.Contains(logs.Bytes(), []byte(secret)) {
		t.Fatalf("the log holds terminal output: %q", logs.String())
	}
	diagnostics := httptest.NewRecorder()
	s.diagnostics(diagnostics, httptest.NewRequest("GET", "/api/diagnostics", nil))
	if diagnostics.Code != 200 || strings.Contains(diagnostics.Body.String(), secret) {
		t.Fatalf("diagnostics (HTTP %d) hold terminal output: %s", diagnostics.Code, diagnostics.Body)
	}
}
