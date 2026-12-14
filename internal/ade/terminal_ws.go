package ade

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/coder/websocket"
)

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

	// Writer goroutine: stream replay + live PTY output as binary frames.
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		defer cancel()
		after := startAfter
		ping := time.NewTicker(25 * time.Second)
		defer ping.Stop()

		for ctx.Err() == nil {
			terminal.mu.Lock()
			_, end, data, _ := terminal.history.ring.Read(after, terminalReadChunk)
			view, wake := terminal.view, terminal.wake
			terminal.mu.Unlock()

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
