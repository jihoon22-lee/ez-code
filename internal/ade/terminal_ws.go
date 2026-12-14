package ade

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// terminalWriterPause, when a test sets it, runs before a terminal stream's
// writer reads the next output, so that the test can hold a client back.
var terminalWriterPause atomic.Pointer[func()]

func pauseTerminalWriter() {
	if pause := terminalWriterPause.Load(); pause != nil {
		(*pause)()
	}
}

const (
	// A framed stream that does not resume starts this far back unless the
	// client asks for another tail; it can ask for all a terminal keeps.
	terminalTailDefault = 1 << 20
	terminalTailLimit   = terminalReplayCapacity + terminalSegmentsEach*terminalSegmentSize
)

// terminalStart is where a client asks a terminal stream to start. With
// frames=1 the stream is framed: it resumes exactly at after when every byte
// from there is kept, else it starts at the last tail bytes, and it says
// which in a replay frame first. Without frames=1 the stream is unframed and
// answered byte for byte as v0.9.0 answered it, because a web client of that
// release writes any text frame into the terminal.
type terminalStart struct {
	framed, resume bool
	after, tail    uint64
}

// parseTerminalStart reads frames, after and tail; resumeID, the event
// stream's Last-Event-ID, takes the place of after when it is set.
func parseTerminalStart(query url.Values, resumeID string) (terminalStart, bool) {
	if query.Get("frames") != "1" {
		return terminalStart{}, true
	}
	start := terminalStart{framed: true, tail: terminalTailDefault}
	resume := resumeID
	if resume == "" {
		resume = query.Get("after")
	}
	if resume != "" {
		after, err := strconv.ParseUint(resume, 10, 64)
		if err != nil {
			return start, false
		}
		start.resume, start.after = true, after
	}
	if raw := query.Get("tail"); raw != "" {
		tail, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return start, false
		}
		start.tail = min(tail, terminalTailLimit)
	}
	return start, true
}

// terminalReplayFrame opens a framed stream: output follows from start, the
// terminal's output ended at end when the stream opened, and oldest is the
// first byte still kept. resumed says the stream continues exactly where the
// client asked; otherwise the client draws the screen again from start.
type terminalReplayFrame struct {
	Type    string `json:"type"`
	Start   uint64 `json:"start"`
	End     uint64 `json:"end"`
	Oldest  uint64 `json:"oldest"`
	Resumed bool   `json:"resumed"`
}

// terminalGapFrame says the bytes before start are gone: the client fell
// behind further than the terminal keeps, and output follows from start.
type terminalGapFrame struct {
	Type  string `json:"type"`
	Start uint64 `json:"start"`
}

// replay decides where a framed stream starts. The caller holds the
// terminal's mu.
func (h *terminalHistory) replay(want terminalStart) terminalReplayFrame {
	if oldest, end := h.bounds(); want.resume && oldest <= want.after && want.after <= end {
		return terminalReplayFrame{Type: "replay", Start: want.after, End: end, Oldest: oldest, Resumed: true}
	}
	start, oldest, end := h.tail(want.tail)
	return terminalReplayFrame{Type: "replay", Start: start, End: end, Oldest: oldest}
}

func (s *State) terminalTargetOptionalEpoch(w http.ResponseWriter, r *http.Request, epoch string) (*terminalSession, func()) {
	if epoch == "" {
		epoch = s.terminals.epoch
	}
	return s.terminalTarget(w, r, epoch)
}

func (s *State) wsTerminal(w http.ResponseWriter, r *http.Request) {
	terminal, release := s.terminalTargetOptionalEpoch(w, r, r.URL.Query().Get("epoch"))
	if terminal == nil {
		return
	}
	// Never hold the project registration lock for the lifetime of a WebSocket.
	release()
	want, ok := parseTerminalStart(r.URL.Query(), "")
	if !ok {
		http.Error(w, "올바른 터미널 출력 위치를 입력하세요.", http.StatusBadRequest)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// Gateway enforces Origin, Host, and pairing/Tailscale authentication.
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	// Room for a frame somewhat over the input limit, so it is refused below
	// with a reason; a far bigger one is closed by the library with the same code.
	conn.SetReadLimit(terminalInputLimit * 4)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var startAfter uint64
	if rawAfter := r.URL.Query().Get("after"); rawAfter != "" {
		if parsed, err := strconv.ParseUint(rawAfter, 10, 64); err == nil {
			startAfter = parsed
		}
	}

	// Writer goroutine: stream replay + live PTY output as binary frames. A
	// framed stream also sends its replay frame first and a gap frame where
	// bytes it would send next are gone, as text frames; an unframed one
	// reads the 256 KiB ring alone and skips what it lost, as before.
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		defer cancel()
		after := startAfter
		ping := time.NewTicker(25 * time.Second)
		defer ping.Stop()
		control := func(frame any) bool {
			raw, err := json.Marshal(frame)
			if err != nil {
				return false
			}
			wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
			defer wcancel()
			return conn.Write(wctx, websocket.MessageText, raw) == nil
		}
		if want.framed {
			terminal.mu.Lock()
			replay := terminal.history.replay(want)
			terminal.mu.Unlock()
			if !control(replay) {
				return
			}
			after = replay.Start
		}

		for ctx.Err() == nil {
			pauseTerminalWriter()
			terminal.mu.Lock()
			var start, end uint64
			var data []byte
			var gap bool
			if want.framed {
				start, end, data, gap = terminal.history.read(after, terminalReadChunk)
			} else {
				_, end, data, _ = terminal.history.ring.Read(after, terminalReadChunk)
			}
			view, wake := terminal.view, terminal.wake
			terminal.mu.Unlock()

			if gap {
				if !control(terminalGapFrame{Type: "gap", Start: start}) {
					return
				}
				after = start
			}
			if len(data) > 0 {
				wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Write(wctx, websocket.MessageBinary, data)
				wcancel()
				if err != nil {
					return
				}
				after = end
				continue
			}

			if !isTerminalActive(view) || view.Status == "failed" {
				// The terminal ended or its cleanup failed; notify the client and close.
				_ = conn.Close(websocket.StatusNormalClosure, "terminal exited")
				return
			}

			select {
			case <-ctx.Done():
				return
			case <-wake:
			case <-ping.C:
				// The pong is only read by the reader loop, which may be waiting up
				// to terminalInputPatience for the shell to take a paste.
				pctx, pcancel := context.WithTimeout(ctx, terminalInputPatience+5*time.Second)
				err := conn.Ping(pctx)
				pcancel()
				if err != nil {
					return
				}
			}
		}
	}()

	// Reader loop: forward binary/text input to PTY and handle JSON resize controls.
	for ctx.Err() == nil {
		msgType, payload, err := conn.Read(ctx)
		if err != nil {
			break
		}
		if len(payload) == 0 {
			continue
		}
		if msgType == websocket.MessageText && payload[0] == '{' {
			var ctrl struct {
				Type string `json:"type"`
				Cols uint16 `json:"cols"`
				Rows uint16 `json:"rows"`
			}
			if json.Unmarshal(payload, &ctrl) == nil && ctrl.Type == "resize" {
				size := terminalSize{Cols: ctrl.Cols, Rows: ctrl.Rows}
				if size.valid() {
					_ = terminal.resize(size.Cols, size.Rows)
				}
				continue
			}
		}
		// Close reasons are kept short: a close frame carries at most 123 bytes.
		if len(payload) > terminalInputLimit {
			_ = conn.Close(websocket.StatusMessageTooBig, "터미널 입력이 16 KiB를 넘어 받지 않았습니다")
			break
		}
		if err := terminal.input(payload); err != nil {
			switch {
			case errors.Is(err, errTerminalClosed):
				// The shell is gone; the writer reports the exit.
			case errors.Is(err, errTerminalInputStalled):
				_ = conn.Close(websocket.StatusTryAgainLater, "터미널이 입력을 읽지 않아 연결을 닫았습니다")
			default:
				_ = conn.Close(websocket.StatusInternalError, "터미널 입력을 전달하지 못했습니다")
			}
			break
		}
	}

	cancel()
	<-writeDone
}
