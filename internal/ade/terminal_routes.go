package ade

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// terminalInputLimit bounds one input message (a WebSocket frame or a POST
// body). The panel splits a longer paste into messages of this size; a
// bigger one is refused whole rather than cut, so nothing reaches the shell
// in part.
const terminalInputLimit = 16 << 10

type terminalSize struct {
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

func (size terminalSize) valid() bool {
	return size.Cols >= 2 && size.Cols <= 512 && size.Rows >= 1 && size.Rows <= 256
}

func (s *State) terminalRoutes(mux *http.ServeMux) {
	const scope = "/api/workspaces/{workspace}/terminals"
	mux.HandleFunc("GET "+scope, s.listTerminals)
	mux.HandleFunc("POST "+scope, s.startTerminal)
	mux.HandleFunc("GET "+scope+"/{terminal}/ws", s.wsTerminal)
	mux.HandleFunc("GET "+scope+"/{terminal}/events", s.streamTerminal)
	mux.HandleFunc("GET "+scope+"/{terminal}/history", s.terminalHistoryPage)
	mux.HandleFunc("POST "+scope+"/{terminal}/input", s.inputTerminal)
	mux.HandleFunc("POST "+scope+"/{terminal}/resize", s.resizeTerminal)
	mux.HandleFunc("DELETE "+scope+"/{terminal}", s.closeTerminal)
}

func (s *State) listTerminals(w http.ResponseWriter, r *http.Request) {
	_, workspace, release, ok := s.acquireWorkspace(w, r)
	if !ok {
		return
	}
	defer release()
	items := s.terminals.list(workspace.ID)
	writeJSON(w, obj{"epoch": s.terminals.epoch, "items": items, "terminals": items})
}

func (s *State) startTerminal(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Session string `json:"session"`
		Cwd     string `json:"cwd"`
		terminalSize
	}
	if !input(w, r, &in) {
		return
	}
	if !validTerminalCwd(in.Cwd) {
		refuseWithCode(w, codeTerminalDirectoryInvalid, "터미널을 열 폴더를 확인하세요.", http.StatusBadRequest)
		return
	}
	if in.terminalSize == (terminalSize{}) {
		in.terminalSize = terminalSize{Cols: 80, Rows: 24}
	}
	if !in.valid() {
		http.Error(w, "터미널 크기를 확인하세요.", http.StatusBadRequest)
		return
	}
	project, workspace, release, ok := s.acquireWorkspace(w, r)
	if !ok {
		return
	}
	defer release()
	if in.Session != "" {
		s.mu.Lock()
		session, exists := s.sessions[in.Session]
		s.mu.Unlock()
		if !exists || session.Project != project.ID || session.Workspace != workspace.ID {
			http.NotFound(w, r)
			return
		}
	}
	view, err := s.terminals.start(project.ID, workspace, in.Session, in.Cwd, in.Cols, in.Rows)
	if errors.Is(err, errTerminalLimit) {
		http.Error(w, "실행 중인 터미널을 닫은 후 다시 시도하세요.", http.StatusConflict)
		return
	}
	if errors.Is(err, errTerminalCwdMissing) {
		refuseWithCode(w, codeTerminalDirectoryMissing, "터미널을 열 폴더를 찾을 수 없습니다.", http.StatusNotFound)
		return
	}
	if errors.Is(err, errTerminalCwd) {
		refuseWithCode(w, codeTerminalDirectoryInvalid, "터미널을 열 폴더를 확인하세요.", http.StatusBadRequest)
		return
	}
	if err != nil {
		terminalActionError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(view)
}

func (s *State) terminalTarget(w http.ResponseWriter, r *http.Request, epoch string) (*terminalSession, func()) {
	_, workspace, release, ok := s.acquireWorkspace(w, r)
	if !ok {
		return nil, nil
	}
	if epoch == "" || epoch != s.terminals.epoch {
		release()
		http.Error(w, "Daemon이 다시 시작되었습니다. 터미널 목록을 새로고침하세요.", http.StatusConflict)
		return nil, nil
	}
	terminal := s.terminals.lookup(workspace.ID, r.PathValue("terminal"))
	if terminal == nil {
		release()
		http.NotFound(w, r)
		return nil, nil
	}
	return terminal, release
}

func terminalActionError(w http.ResponseWriter, err error) {
	sentence, status := terminalSentence(err)
	http.Error(w, sentence, status)
}

// terminalSentence says what came of a terminal action that failed.
func terminalSentence(err error) (string, int) {
	switch {
	case errors.Is(err, errTerminalUnconfirmable):
		return "남은 프로세스를 확인할 수 없어 닫을 수 없습니다. Daemon을 다시 시작하면 정리됩니다.", http.StatusConflict
	case errors.Is(err, errTerminalCleanup):
		detail := strings.TrimPrefix(err.Error(), errTerminalCleanup.Error())
		if detail = strings.TrimPrefix(detail, ": "); detail != "" {
			detail = " " + detail + ". 잠시 후 다시 시도하세요."
		}
		return "터미널 정리를 확인하지 못했습니다." + detail, http.StatusConflict
	case errors.Is(err, errTerminalClosed):
		return "터미널이 종료되었거나 닫히는 중입니다.", http.StatusConflict
	case errors.Is(err, errTerminalInputStalled):
		return "터미널이 입력을 받지 않습니다. 실행 중인 프로그램이 입력을 읽는지 확인하세요. 입력 일부만 전달되었을 수 있습니다.", http.StatusServiceUnavailable
	case errors.Is(err, context.DeadlineExceeded):
		return "터미널이 시간 안에 끝나지 않았습니다.", http.StatusConflict
	}
	return "터미널 요청을 완료하지 못했습니다.", http.StatusBadGateway
}

func (s *State) inputTerminal(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Epoch string `json:"epoch"`
		Data  string `json:"data"`
	}
	if !input(w, r, &in) {
		return
	}
	data, err := base64.StdEncoding.Strict().DecodeString(in.Data)
	if err != nil || len(data) == 0 || len(data) > terminalInputLimit {
		http.Error(w, "터미널 입력은 1~16 KiB의 Base64 데이터여야 합니다.", http.StatusBadRequest)
		return
	}
	terminal, release := s.terminalTarget(w, r, in.Epoch)
	if terminal == nil {
		return
	}
	// The write can wait for a slow shell; the project registration lock must
	// not wait with it. The terminal itself refuses input once it stops running.
	release()
	if err := terminal.input(data); err != nil {
		terminalActionError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *State) resizeTerminal(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Epoch string `json:"epoch"`
		terminalSize
	}
	if !input(w, r, &in) {
		return
	}
	if !in.valid() {
		http.Error(w, "터미널 크기를 확인하세요.", http.StatusBadRequest)
		return
	}
	terminal, release := s.terminalTarget(w, r, in.Epoch)
	if terminal == nil {
		return
	}
	defer release()
	if err := terminal.resize(in.Cols, in.Rows); err != nil {
		terminalActionError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *State) closeTerminal(w http.ResponseWriter, r *http.Request) {
	terminal, release := s.terminalTargetOptionalEpoch(w, r, r.URL.Query().Get("epoch"))
	if terminal == nil {
		return
	}
	defer release()
	if err := s.terminals.dismiss(terminal); err != nil {
		terminalActionError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// streamTerminal sends a terminal's output as server-sent events. Framed
// (frames=1, see terminalStart) it opens with a replay event and reports bytes
// it can no longer send with gap events of the same data as the WebSocket's
// control frames. Unframed it is what v0.9.0 sent: the 256 KiB ring from the
// cursor or Last-Event-ID, after a gap event naming the first byte sent.
func (s *State) streamTerminal(w http.ResponseWriter, r *http.Request) {
	terminal, release := s.terminalTarget(w, r, r.URL.Query().Get("epoch"))
	if terminal == nil {
		return
	}
	// A disconnected client must not hold the project registration lock.
	release()
	want, ok := parseTerminalStart(r.URL.Query(), r.Header.Get("Last-Event-ID"))
	if !ok {
		http.Error(w, "올바른 터미널 출력 위치를 입력하세요.", http.StatusBadRequest)
		return
	}
	var after uint64
	if !want.framed {
		cursor := r.Header.Get("Last-Event-ID")
		if cursor == "" {
			cursor = r.URL.Query().Get("cursor")
		}
		if cursor != "" {
			var err error
			after, err = strconv.ParseUint(cursor, 10, 64)
			if err != nil {
				http.Error(w, "올바른 터미널 커서를 입력하세요.", http.StatusBadRequest)
				return
			}
		}
		terminal.mu.Lock()
		beyond := after > terminal.history.ring.End()
		terminal.mu.Unlock()
		if beyond {
			http.Error(w, "터미널 기록 위치가 변경되었습니다.", http.StatusConflict)
			return
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	write := func(kind string, id uint64, body any) bool {
		_ = controller.SetWriteDeadline(time.Now().Add(8 * time.Second))
		if id != 0 {
			if _, err := fmt.Fprintf(w, "id: %d\n", id); err != nil {
				return false
			}
		}
		raw, err := json.Marshal(body)
		if err != nil {
			return false
		}
		_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, raw)
		return err == nil && controller.Flush() == nil
	}

	if want.framed {
		terminal.mu.Lock()
		replay := terminal.history.replay(want)
		terminal.mu.Unlock()
		if !write("replay", 0, replay) {
			return
		}
		after = replay.Start
	}
	var previous string
	for r.Context().Err() == nil {
		pauseTerminalWriter()
		terminal.mu.Lock()
		var start, end uint64
		var data []byte
		var gap bool
		if want.framed {
			start, end, data, gap = terminal.history.read(after, terminalReadChunk)
		} else {
			start, end, data, gap = terminal.history.ring.Read(after, terminalReadChunk)
		}
		view, wake := terminal.view, terminal.wake
		terminal.mu.Unlock()
		if gap && want.framed {
			if !write("gap", 0, terminalGapFrame{Type: "gap", Start: start}) {
				return
			}
			after = start
		} else if gap && !write("gap", 0, obj{"first": start}) {
			return
		}
		if len(data) != 0 {
			if !write("output", end, obj{"data": base64.StdEncoding.EncodeToString(data)}) {
				return
			}
			after = end
			continue
		}
		if view.Status != previous {
			if !write("status", 0, view) {
				return
			}
			previous = view.Status
		}
		if view.Status == "exited" || view.Status == "failed" {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-wake:
		case <-heartbeat.C:
			_ = controller.SetWriteDeadline(time.Now().Add(8 * time.Second))
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil || controller.Flush() != nil {
				return
			}
		}
	}
}

// terminalPageLimit bounds one page of a terminal's older output.
const terminalPageLimit = 1 << 20

// terminalHistoryPage returns up to limit bytes (at most 1 MiB) of a
// terminal's output that end at before (default: the end), with where they
// start and the first byte still kept. A page cut by the limit starts at a
// line. The output never goes into a cache.
func (s *State) terminalHistoryPage(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	terminal, release := s.terminalTarget(w, r, query.Get("epoch"))
	if terminal == nil {
		return
	}
	release()
	limit := uint64(terminalPageLimit)
	if raw := query.Get("limit"); raw != "" {
		parsed, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || parsed == 0 {
			http.Error(w, "올바른 터미널 기록 크기를 입력하세요.", http.StatusBadRequest)
			return
		}
		limit = min(parsed, terminalPageLimit)
	}
	var before uint64
	hasBefore := query.Get("before") != ""
	if hasBefore {
		var err error
		if before, err = strconv.ParseUint(query.Get("before"), 10, 64); err != nil {
			http.Error(w, "올바른 터미널 출력 위치를 입력하세요.", http.StatusBadRequest)
			return
		}
	}
	terminal.mu.Lock()
	end := terminal.history.ring.End()
	if !hasBefore {
		before = end
	}
	if before > end {
		terminal.mu.Unlock()
		http.Error(w, "터미널 기록 위치가 변경되었습니다.", http.StatusConflict)
		return
	}
	start, oldest, data := terminal.history.page(before, int(limit))
	terminal.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, obj{"start": start, "end": before, "oldest": oldest, "data": base64.StdEncoding.EncodeToString(data)})
}
