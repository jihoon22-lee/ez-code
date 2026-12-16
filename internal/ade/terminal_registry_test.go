package ade

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type fakeTerminalProcess struct {
	pipe    *io.PipeReader
	output  *io.PipeWriter
	wait    chan int
	err     error
	cleanup func() error
	mu      sync.Mutex
	input   []byte
	size    terminalSize
	// accept, when set, decides how much of each write the shell takes, as a
	// slow reader would: a short count or a deadline instead of all of it.
	accept func(data []byte) (int, error)
}

func fakeTerminal(cols, rows uint16) *fakeTerminalProcess {
	r, w := io.Pipe()
	return &fakeTerminalProcess{pipe: r, output: w, wait: make(chan int, 1), size: terminalSize{cols, rows}}
}

func (p *fakeTerminalProcess) Read(data []byte) (int, error) {
	return p.pipe.Read(data)
}
func (p *fakeTerminalProcess) Write(data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	n, err := len(data), error(nil)
	if p.accept != nil {
		n, err = p.accept(data)
	}
	p.input = append(p.input, data[:n]...)
	return n, err
}

func (p *fakeTerminalProcess) received() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return bytes.Clone(p.input)
}
func (p *fakeTerminalProcess) Resize(cols, rows uint16) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.size = terminalSize{cols, rows}
	return nil
}
func (p *fakeTerminalProcess) Close() error {
	return p.output.Close()
}
func (p *fakeTerminalProcess) Cleanup() error {
	if p.cleanup != nil {
		return p.cleanup()
	}
	return nil
}
func (p *fakeTerminalProcess) Wait() (int, error) {
	code := <-p.wait
	return code, p.err
}

func setupTerminalRoutes(t *testing.T) (*State, *http.ServeMux, chan *fakeTerminalProcess) {
	t.Helper()
	s := newState()
	s.projects["project-a"] = Project{ID: "project-a", Workspaces: []Workspace{{ID: "a", Directory: "/safe/a"}, {ID: "sibling", Directory: "/safe/sibling"}}}
	s.projects["project-b"] = Project{ID: "project-b", Workspaces: []Workspace{{ID: "b", Directory: "/safe/b"}}}
	s.sessions["provider~linked"] = Session{Key: "provider~linked", Project: "project-a", Workspace: "a"}
	processes := make(chan *fakeTerminalProcess, terminalActiveLimit)
	s.terminals = newTerminalRegistry("daemon-epoch", func(workspace Workspace, _ string, cols, rows uint16) (terminalProcess, error) {
		if workspace.Directory != "/safe/a" {
			t.Errorf("unexpected workspace %+v", workspace)
		}
		process := fakeTerminal(cols, rows)
		processes <- process
		return process, nil
	})
	mux := http.NewServeMux()
	s.terminalRoutes(mux)
	return s, mux, processes
}

func terminalRequest(t *testing.T, mux *http.ServeMux, method, path, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(method, path, strings.NewReader(body)))
	if response.Code != status {
		t.Fatalf("%s %s: HTTP %d, want %d: %s", method, path, response.Code, status, response.Body)
	}
	return response
}

func createFixtureTerminal(t *testing.T, mux *http.ServeMux) terminalView {
	t.Helper()
	response := terminalRequest(t, mux, "POST", "/api/workspaces/a/terminals",
		`{"session":"provider~linked","cols":90,"rows":24}`, 201)
	var view terminalView
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Session != "provider~linked" || view.Workspace != "a" || view.Project != "project-a" ||
		view.Epoch != "daemon-epoch" || view.Status != "running" || view.ID == "" {
		t.Fatalf("invalid terminal view %+v", view)
	}
	return view
}

func waitForTerminal(t *testing.T, terminal *terminalSession) {
	t.Helper()
	select {
	case <-terminal.done:
	case <-time.After(2 * time.Second):
		t.Fatal("terminal wasn't reaped")
	}
}

func TestTerminalRoutesKeepWorkspaceEpochAndActiveClose(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	terminalRequest(t, mux, "POST", "/api/workspaces/sibling/terminals", `{"session":"provider~linked"}`, 404)
	view := createFixtureTerminal(t, mux)
	process := <-processes
	target := "/api/workspaces/a/terminals/" + view.ID
	terminalRequest(t, mux, "POST", target+"/input", `{"epoch":"old","data":"YWJj"}`, 409)
	terminalRequest(t, mux, "POST", "/api/workspaces/b/terminals/"+view.ID+"/input",
		`{"epoch":"daemon-epoch","data":"YWJj"}`, 404)
	terminalRequest(t, mux, "POST", target+"/input", `{"epoch":"daemon-epoch","data":"YWJjAA=="}`, 204)
	terminalRequest(t, mux, "POST", target+"/resize", `{"epoch":"daemon-epoch","cols":110,"rows":32}`, 204)
	terminalRequest(t, mux, "POST", target+"/resize", `{"epoch":"daemon-epoch","cols":900,"rows":32}`, 400)
	if !bytes.Equal(process.input, []byte{'a', 'b', 'c', 0}) || process.size != (terminalSize{110, 32}) {
		t.Fatalf("input/resize mismatch: %q %+v", process.input, process.size)
	}

	terminalRequest(t, mux, "DELETE", target+"?epoch=daemon-epoch", "", 204)
	if active := s.terminals.active("a"); len(active) != 1 || active[0].Status != "closing" {
		t.Fatalf("closing terminal disappeared before reap: %+v", active)
	}
	if len(s.terminals.active("b")) != 0 {
		t.Fatal("active terminal leaked to another workspace")
	}
	terminalRequest(t, mux, "POST", target+"/input", `{"epoch":"daemon-epoch","data":"YWJj"}`, 409)
	// The reaper removes a closed terminal from the registry, so take it first.
	terminal := s.terminals.lookup("a", view.ID)
	process.wait <- 130
	waitForTerminal(t, terminal)
	final := terminal.snapshot()
	if final.Status != "exited" || final.ExitCode == nil || *final.ExitCode != 130 || len(s.terminals.active()) != 0 {
		t.Fatalf("unexpected settled terminal %+v", final)
	}
	// The close request removes the terminal once the process is reaped.
	terminalRequest(t, mux, "DELETE", target+"?epoch=daemon-epoch", "", 404)
}

func TestTerminalReplayGapAndLastEventID(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	view := createFixtureTerminal(t, mux)
	process := <-processes
	data := append(bytes.Repeat([]byte("01234567"), (terminalReplayCapacity+32)/8), []byte("last byte")...)
	if _, err := process.output.Write(data); err != nil {
		t.Fatal(err)
	}
	_ = process.Close()
	process.wait <- 0
	waitForTerminal(t, s.terminals.lookup("a", view.ID))

	url := "/api/workspaces/a/terminals/" + view.ID + "/events?epoch=daemon-epoch"
	full := terminalRequest(t, mux, "GET", url, "", 200).Body.String()
	if !strings.Contains(full, "event: gap\ndata: {\"first\":41}") || !strings.Contains(full, "event: status") {
		t.Fatalf("missing replay gap or state: %q", full[:min(100, len(full))])
	}
	request := httptest.NewRequest("GET", url+"&cursor=0", nil)
	request.Header.Set("Last-Event-ID", "262176")
	resumed := httptest.NewRecorder()
	mux.ServeHTTP(resumed, request)
	if resumed.Code != 200 || strings.Contains(resumed.Body.String(), "event: gap") ||
		!strings.Contains(resumed.Body.String(), base64.StdEncoding.EncodeToString([]byte("last byte"))) {
		t.Fatalf("unexpected resumed stream %d: %s", resumed.Code, resumed.Body.String())
	}
	terminalRequest(t, mux, "GET", url+"&cursor=999999", "", 409)
}

func TestTerminalStreamDoesNotHoldWorkspaceRegistration(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	view := createFixtureTerminal(t, mux)
	process := <-processes
	server := httptest.NewServer(mux)
	defer server.Close()
	req, err := http.NewRequestWithContext(context.Background(), "GET",
		server.URL+"/api/workspaces/a/terminals/"+view.ID+"/events?epoch=daemon-epoch", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	lock := s.projectLock("project-a")
	if !lock.TryLock() {
		t.Fatal("SSE request prevented project lifecycle locking")
	}
	lock.Unlock()
	_ = process.Close()
	process.wait <- 0
	waitForTerminal(t, s.terminals.lookup("a", view.ID))
}

func TestTerminalWorkspaceLimitReleasesOnlyAfterReap(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	views := make([]terminalView, terminalWorkspaceLimit)
	runners := make([]*fakeTerminalProcess, terminalWorkspaceLimit)
	for i := range views {
		views[i], runners[i] = createFixtureTerminal(t, mux), <-processes
	}
	url := "/api/workspaces/a/terminals/" + views[0].ID + "?epoch=daemon-epoch"
	terminalRequest(t, mux, "POST", "/api/workspaces/a/terminals", `{}`, 409)
	terminalRequest(t, mux, "DELETE", url, "", 204)
	terminalRequest(t, mux, "POST", "/api/workspaces/a/terminals", `{}`, 409)
	// A dismissed terminal leaves the registry once it is reaped, which may
	// be before this goroutine runs again: it is looked up first.
	dismissed := s.terminals.lookup("a", views[0].ID)
	runners[0].wait <- 0
	waitForTerminal(t, dismissed)
	views[0], runners[0] = createFixtureTerminal(t, mux), <-processes

	for i, runner := range runners {
		_ = runner.Close()
		runner.wait <- 0
		waitForTerminal(t, s.terminals.lookup("a", views[i].ID))
	}
	if len(s.terminals.active()) != 0 {
		t.Fatal("active count not released")
	}
}

func terminalList(t *testing.T, mux *http.ServeMux) []terminalView {
	t.Helper()
	var body struct {
		Items []terminalView `json:"items"`
	}
	response := terminalRequest(t, mux, "GET", "/api/workspaces/a/terminals", "", 200)
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Items
}

func waitForTerminalGone(t *testing.T, mux *http.ServeMux) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for len(terminalList(t, mux)) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("closed terminal is still listed: %+v", terminalList(t, mux))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestTerminalSelfExitStaysListedUntilDismissed(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	view := createFixtureTerminal(t, mux)
	process := <-processes
	_ = process.Close()
	process.wait <- 3
	terminal := s.terminals.lookup("a", view.ID)
	waitForTerminal(t, terminal)
	if items := terminalList(t, mux); len(items) != 1 || items[0].Status != "exited" {
		t.Fatalf("self-exited terminal must stay listed for replay: %+v", items)
	}
	target := "/api/workspaces/a/terminals/" + view.ID
	terminalRequest(t, mux, "DELETE", target+"?epoch=stale", "", 409)
	terminalRequest(t, mux, "DELETE", target+"?epoch=daemon-epoch", "", 204)
	if items := terminalList(t, mux); len(items) != 0 {
		t.Fatalf("dismissed terminal is still listed: %+v", items)
	}
	if s.terminals.lookup("a", view.ID) != nil {
		t.Fatal("dismissed terminal is still registered")
	}
	terminalRequest(t, mux, "DELETE", target, "", 404)
}

func TestTerminalCloseRunningRemovesEntryAfterReap(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	view := createFixtureTerminal(t, mux)
	process := <-processes
	target := "/api/workspaces/a/terminals/" + view.ID + "?epoch=daemon-epoch"
	terminalRequest(t, mux, "DELETE", target, "", 204)
	if items := terminalList(t, mux); len(items) != 1 || items[0].Status != "closing" {
		t.Fatalf("terminal must stay visible as closing until reaped: %+v", items)
	}
	terminalRequest(t, mux, "DELETE", target, "", 204)
	process.wait <- 143
	waitForTerminalGone(t, mux)
	if s.terminals.lookup("a", view.ID) != nil {
		t.Fatal("closed terminal is still registered")
	}
}

func failTerminal(t *testing.T, s *State, view terminalView, process *fakeTerminalProcess, cleanup func() error) *terminalSession {
	t.Helper()
	process.err = errors.New("cleanup unconfirmed")
	process.cleanup = cleanup
	_ = process.Close()
	process.wait <- -1
	terminal := s.terminals.lookup("a", view.ID)
	waitForTerminal(t, terminal)
	if terminal.snapshot().Status != "failed" {
		t.Fatalf("terminal did not fail: %+v", terminal.snapshot())
	}
	return terminal
}

func TestTerminalDismissFreesWorkspaceLimitAndFailedIsDismissable(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	views := make([]terminalView, terminalWorkspaceLimit)
	runners := make([]*fakeTerminalProcess, terminalWorkspaceLimit)
	for i := range views {
		views[i], runners[i] = createFixtureTerminal(t, mux), <-processes
	}
	terminalRequest(t, mux, "POST", "/api/workspaces/a/terminals", `{}`, 409)

	failTerminal(t, s, views[0], runners[0], nil)
	if len(s.terminals.active("a")) != terminalWorkspaceLimit {
		t.Fatal("failed terminal must keep counting against the limit")
	}
	terminalRequest(t, mux, "POST", "/api/workspaces/a/terminals", `{}`, 409)
	terminalRequest(t, mux, "DELETE", "/api/workspaces/a/terminals/"+views[0].ID, "", 204)
	if len(s.terminals.active("a")) != terminalWorkspaceLimit-1 || s.terminals.lookup("a", views[0].ID) != nil {
		t.Fatal("dismissed failed terminal still counts")
	}
	views[0], runners[0] = createFixtureTerminal(t, mux), <-processes
	for i, runner := range runners {
		_ = runner.Close()
		runner.wait <- 0
		waitForTerminal(t, s.terminals.lookup("a", views[i].ID))
	}
}

func TestTerminalFailedDismissRetriesCleanupAndKeepsEntryWhileSurvivorsRemain(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	view := createFixtureTerminal(t, mux)
	process := <-processes
	attempts := 0
	terminal := failTerminal(t, s, view, process, func() error {
		attempts++
		if attempts < 3 {
			return errors.New("프로세스 1개(PID 42 sleep)가 종료되지 않았습니다")
		}
		return nil
	})
	target := "/api/workspaces/a/terminals/" + view.ID
	for range 2 {
		response := terminalRequest(t, mux, "DELETE", target, "", 409)
		if !strings.Contains(response.Body.String(), "PID 42 sleep") {
			t.Fatalf("409 must explain the survivor: %q", response.Body)
		}
		if s.terminals.lookup("a", view.ID) != terminal || len(s.terminals.active("a")) != 1 || terminal.snapshot().Status != "failed" {
			t.Fatal("terminal with survivors must stay listed, failed and active")
		}
	}
	terminalRequest(t, mux, "DELETE", target, "", 204)
	if attempts != 3 || s.terminals.lookup("a", view.ID) != nil || len(s.terminals.active()) != 0 {
		t.Fatalf("survivor killed on retry must dismiss the terminal (attempts %d)", attempts)
	}
}

func TestTerminalFailedWithUnknownLivenessIsNotDismissed(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	view := createFixtureTerminal(t, mux)
	process := <-processes
	failTerminal(t, s, view, process, func() error { return errTerminalUnconfirmable })
	response := terminalRequest(t, mux, "DELETE", "/api/workspaces/a/terminals/"+view.ID, "", 409)
	if !strings.Contains(response.Body.String(), "Daemon을 다시 시작하면 정리됩니다") || strings.Contains(response.Body.String(), "다시 시도") {
		t.Fatalf("unconfirmable cleanup needs a truthful message: %q", response.Body)
	}
	if len(s.terminals.active("a")) != 1 {
		t.Fatal("unconfirmed cleanup must keep blocking")
	}
}

func TestTerminalWebSocketClosesNormallyOnExit(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	view := createFixtureTerminal(t, mux)
	process := <-processes
	server := httptest.NewServer(mux)
	defer server.Close()
	url := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/workspaces/a/terminals/" + view.ID + "/ws?epoch=daemon-epoch"
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	_ = process.Close()
	process.wait <- 0
	waitForTerminal(t, s.terminals.lookup("a", view.ID))
	_, _, err = conn.Read(ctx)
	if status := websocket.CloseStatus(err); status != websocket.StatusNormalClosure {
		t.Fatalf("close status %v (%v), want normal closure", status, err)
	}
}

func TestTerminalWebSocketClosesNormallyWhenCleanupFailed(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	view := createFixtureTerminal(t, mux)
	process := <-processes
	server := httptest.NewServer(mux)
	defer server.Close()
	url := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/workspaces/a/terminals/" + view.ID + "/ws?epoch=daemon-epoch"
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	failTerminal(t, s, view, process, nil)
	_, _, err = conn.Read(ctx)
	if status := websocket.CloseStatus(err); status != websocket.StatusNormalClosure {
		t.Fatalf("close status %v (%v), want normal closure for a failed terminal", status, err)
	}
}

// terminalPaste is a paste of n bytes mixing ASCII, Korean and an emoji, so
// 16 KiB frames cut through multi-byte characters as a byte split would.
func terminalPaste(n int) []byte {
	line := []byte("paste 붙여넣기 한글 확인 🙂 0123456789\n")
	return bytes.Repeat(line, n/len(line)+1)[:n]
}

// slowTerminalReader takes a little of each write and sometimes nothing
// before its deadline, as a shell that reads slowly does.
func slowTerminalReader() func([]byte) (int, error) {
	calls := 0
	return func(data []byte) (int, error) {
		calls++
		switch calls % 3 {
		case 0:
			return min(len(data), 700), os.ErrDeadlineExceeded
		case 1:
			return min(len(data), 1000), nil
		default:
			return 0, os.ErrDeadlineExceeded
		}
	}
}

func dialTerminal(t *testing.T, mux *http.ServeMux, view terminalView) (*websocket.Conn, context.Context) {
	t.Helper()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	url := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/workspaces/a/terminals/" + view.ID + "/ws?epoch=daemon-epoch"
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	return conn, ctx
}

func settleFakeTerminal(t *testing.T, s *State, view terminalView, process *fakeTerminalProcess) {
	t.Helper()
	_ = process.Close()
	process.wait <- 0
	waitForTerminal(t, s.terminals.lookup("a", view.ID))
}

func TestTerminalWebSocketDeliversLargePasteThroughSlowReader(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	view := createFixtureTerminal(t, mux)
	process := <-processes
	process.mu.Lock()
	process.accept = slowTerminalReader()
	process.mu.Unlock()
	conn, ctx := dialTerminal(t, mux, view)

	paste := terminalPaste(1 << 20)
	for rest := paste; len(rest) > 0; {
		frame := rest[:min(len(rest), terminalInputLimit)]
		if err := conn.Write(ctx, websocket.MessageBinary, frame); err != nil {
			t.Fatalf("socket refused input after %d bytes: %v", len(paste)-len(rest), err)
		}
		rest = rest[len(frame):]
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(process.received()) < len(paste) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := process.received(); sha256.Sum256(got) != sha256.Sum256(paste) {
		t.Fatalf("the shell received %d of %d bytes, or out of order", len(got), len(paste))
	}
	settleFakeTerminal(t, s, view, process)
}

func TestTerminalWebSocketRefusesOversizedFrame(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	view := createFixtureTerminal(t, mux)
	process := <-processes
	conn, ctx := dialTerminal(t, mux, view)

	if err := conn.Write(ctx, websocket.MessageBinary, terminalPaste(terminalInputLimit+1)); err != nil {
		t.Fatal(err)
	}
	_, _, err := conn.Read(ctx)
	if status := websocket.CloseStatus(err); status != websocket.StatusMessageTooBig {
		t.Fatalf("close status %v (%v), want an explicit refusal of the oversized frame", status, err)
	}
	if got := process.received(); len(got) != 0 {
		t.Fatalf("an oversized frame must not reach the shell in part: %d bytes written", len(got))
	}
	settleFakeTerminal(t, s, view, process)
}

func TestTerminalWebSocketClosesWithReasonWhenShellStopsReading(t *testing.T) {
	patience := terminalInputPatience
	terminalInputPatience = 300 * time.Millisecond
	t.Cleanup(func() { terminalInputPatience = patience })
	s, mux, processes := setupTerminalRoutes(t)
	view := createFixtureTerminal(t, mux)
	process := <-processes
	process.mu.Lock()
	process.accept = func([]byte) (int, error) {
		time.Sleep(10 * time.Millisecond)
		return 0, os.ErrDeadlineExceeded
	}
	process.mu.Unlock()
	conn, ctx := dialTerminal(t, mux, view)

	if err := conn.Write(ctx, websocket.MessageBinary, []byte("ls\n")); err != nil {
		t.Fatal(err)
	}
	_, _, err := conn.Read(ctx)
	var closed websocket.CloseError
	if !errors.As(err, &closed) || closed.Code != websocket.StatusTryAgainLater || closed.Reason == "" {
		t.Fatalf("close %v, want try-again-later with a reason the panel can show", err)
	}
	settleFakeTerminal(t, s, view, process)
}

func TestTerminalInputRouteWritesWholeBodiesOrFails(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	view := createFixtureTerminal(t, mux)
	process := <-processes
	process.mu.Lock()
	process.accept = slowTerminalReader()
	process.mu.Unlock()
	target := "/api/workspaces/a/terminals/" + view.ID + "/input"
	body := func(data []byte) string {
		encoded, _ := json.Marshal(map[string]string{"epoch": "daemon-epoch", "data": base64.StdEncoding.EncodeToString(data)})
		return string(encoded)
	}

	// More than the old 16 KiB limit in total, sent as the panel splits it.
	paste := terminalPaste(4*terminalInputLimit + 123)
	for rest := paste; len(rest) > 0; {
		chunk := rest[:min(len(rest), terminalInputLimit)]
		terminalRequest(t, mux, "POST", target, body(chunk), 204)
		rest = rest[len(chunk):]
	}
	if got := process.received(); !bytes.Equal(got, paste) {
		t.Fatalf("the shell received %d of %d bytes, or out of order", len(got), len(paste))
	}

	response := terminalRequest(t, mux, "POST", target, body(terminalPaste(terminalInputLimit+1)), 400)
	if !strings.Contains(response.Body.String(), "16 KiB") || len(process.received()) != len(paste) {
		t.Fatalf("an oversized body must be refused whole: %q", response.Body)
	}

	patience := terminalInputPatience
	terminalInputPatience = 300 * time.Millisecond
	t.Cleanup(func() { terminalInputPatience = patience })
	process.mu.Lock()
	process.accept = func([]byte) (int, error) {
		time.Sleep(10 * time.Millisecond)
		return 0, os.ErrDeadlineExceeded
	}
	process.mu.Unlock()
	response = terminalRequest(t, mux, "POST", target, body([]byte("ls\n")), 503)
	if !strings.Contains(response.Body.String(), "입력을 받지 않") {
		t.Fatalf("a stalled shell needs a reason: %q", response.Body)
	}
	settleFakeTerminal(t, s, view, process)
}
