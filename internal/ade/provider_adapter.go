package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	protocolOpenCodeV2 = "v2"
	protocolOMPACP     = "omp-acp"
	protocolPiRPC      = "pi-rpc"
	protocolClaude     = "claude-code"
	protocolCodex      = "codex-app-server"
)

// isAgentProtocol: an adapter in this process stands in for the OpenCode server.
func isAgentProtocol(protocol string) bool {
	return keepsSessionFiles(protocol) || plainACP(protocol) || protocol == protocolClaude || protocol == protocolCodex
}

// keepsSessionFiles: the agent writes JSONL files the Daemon reads itself, below
// a folder of its own that a registration may move.
func keepsSessionFiles(protocol string) bool {
	return protocol == protocolOMPACP || protocol == protocolPiRPC
}

func validProviderProtocol(protocol string) bool {
	return protocol == "" || protocol == protocolOpenCodeV2 || isAgentProtocol(protocol)
}

func defaultProviderName(protocol, executable, version string) string {
	switch protocol {
	case protocolAntigravity:
		return "Antigravity " + version
	case protocolACP:
		return strings.TrimSpace(filepath.Base(executable) + " " + version)
	case protocolOMPACP:
		return "OMP " + version
	case protocolPiRPC:
		return "Pi " + version
	case protocolClaude:
		return "Claude Code " + version
	case protocolCodex:
		return "Codex " + version
	default:
		return "OpenCode " + version
	}
}

func detectProviderVersion(ctx context.Context, protocol, executable string) string {
	home, err := os.MkdirTemp("", "ez-code-version-probe-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(home)
	out, err := probeVersion(ctx, versionProbeTimeout, executable, []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"TMPDIR=" + home,
		"LANG=C.UTF-8",
	}, "")
	if err != nil {
		return ""
	}
	v := strings.TrimSpace(string(out))
	if nl := strings.IndexByte(v, '\n'); nl >= 0 {
		v = strings.TrimSpace(v[:nl])
	}
	switch protocol {
	case protocolAntigravity, protocolACP:
		return plainVersion.FindString(string(out))
	case protocolOMPACP:
		v = strings.TrimPrefix(v, "omp/")
		v = strings.TrimPrefix(v, "omp v")
		v = strings.TrimPrefix(v, "omp ")
	case protocolPiRPC:
		v = strings.TrimPrefix(v, "pi/")
		v = strings.TrimPrefix(v, "pi v")
		v = strings.TrimPrefix(v, "pi ")
	case protocolClaude:
		v = strings.TrimSuffix(v, " (Claude Code)")
	case protocolCodex:
		v = strings.TrimPrefix(v, "codex-cli ")
	default:
		v = strings.TrimPrefix(v, "opencode v")
	}
	v = strings.TrimPrefix(v, "v")
	return strings.TrimSpace(v)
}

func defaultAgentProfile(protocol string) string {
	if dir := os.Getenv(claudeHome); protocol == protocolClaude && filepath.IsAbs(dir) {
		return filepath.Clean(dir) // the user keeps it elsewhere
	}
	if dir := os.Getenv(codexHome); protocol == protocolCodex && filepath.IsAbs(dir) {
		return filepath.Clean(dir) // the user keeps it elsewhere
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		return ""
	}
	switch protocol {
	case protocolOMPACP:
		return filepath.Join(home, ".omp", "agent")
	case protocolPiRPC:
		return filepath.Join(home, ".pi", "agent")
	case protocolClaude:
		return filepath.Join(home, ".claude")
	case protocolCodex:
		return filepath.Join(home, ".codex")
	default:
		return ""
	}
}

// Explicit agent directories take precedence over HOME-derived defaults.
// Keep the existing external or isolated profile when no override is set.
func resolveAgentDir(c Config) string {
	if plainACP(c.Protocol) {
		return filepath.Join(c.Profile, "cwd")
	}
	if dir := pathValue(c, agentHomeVariable(c.Protocol)); dir != "" {
		return filepath.Clean(dir)
	}
	if home := pathValue(c, "HOME"); home != "" && (c.Management != "external" || c.Profile == defaultAgentProfile(c.Protocol)) {
		if c.Protocol == protocolOMPACP {
			return filepath.Join(home, ".omp", "agent")
		}
		if c.Protocol == protocolClaude {
			return filepath.Join(home, ".claude")
		}
		if c.Protocol == protocolCodex {
			return filepath.Join(home, ".codex")
		}
		return filepath.Join(home, ".pi", "agent")
	}
	if c.Management == "external" {
		return c.Profile
	}
	return filepath.Join(c.Profile, "agent")
}

func buildAgentEnv(c Config) ([]string, error) {
	allowedEnv, err := externalEnvironment(c)
	if err != nil {
		return nil, err
	}
	env := []string{
		"PATH=" + buildProviderPATH(c),
		"LANG=C.UTF-8",
		"GIT_CONFIG_NOSYSTEM=1",
		"NO_COLOR=1",
	}
	env = appendProviderPaths(env, c)
	env = append(env, allowedEnv...)
	return env, nil
}

// providerSSEHub fans out V2-compatible SSE events from an in-process provider
// adapter (ACP or Pi RPC) to Provider.subscribe readers.
type providerSSEHub struct {
	mu     sync.Mutex
	subs   map[chan []byte]struct{}
	closed bool
}

func newProviderSSEHub() *providerSSEHub {
	return &providerSSEHub{subs: map[chan []byte]struct{}{}}
}

func (h *providerSSEHub) emit(eventType, sessionID string, data obj) {
	payload := obj{
		"type":      eventType,
		"timestamp": time.Now().UnixMilli(),
		"data":      data,
	}
	if sessionID != "" {
		payload["sessionID"] = sessionID
		if data != nil {
			if _, ok := data["sessionID"]; !ok {
				data["sessionID"] = sessionID
			}
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	frame := append(append([]byte("data: "), raw...), '\n', '\n')
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	for ch := range h.subs {
		select {
		case ch <- frame:
		default:
			// Slow subscriber overflowed: close its channel so the Daemon SSE
			// client observes EOF and performs a clean snapshot resync instead
			// of silently losing terminal/permission events.
			delete(h.subs, ch)
			close(ch)
		}
	}
}

func (h *providerSSEHub) close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	for ch := range h.subs {
		close(ch)
		delete(h.subs, ch)
	}
	h.mu.Unlock()
}

func (h *providerSSEHub) subscribe() (chan []byte, func()) {
	ch := make(chan []byte, 256)
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		if _, ok := h.subs[ch]; ok {
			delete(h.subs, ch)
			close(ch)
		}
		h.mu.Unlock()
	}
}

// inProcessTransport implements http.RoundTripper directly against an in-process
// http.Handler + SSE hub so ACP and Pi RPC providers need no loopback TCP port.
type inProcessTransport struct {
	handler http.Handler
	hub     *providerSSEHub
}

func (t *inProcessTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodGet && req.URL.Path == "/api/event" {
		pr, pw := io.Pipe()
		ch, unsub := t.hub.subscribe()
		go func() {
			defer unsub()
			defer pw.Close()
			for {
				select {
				case <-req.Context().Done():
					return
				case frame, ok := <-ch:
					if !ok {
						return
					}
					if _, err := pw.Write(frame); err != nil {
						return
					}
				}
			}
		}()
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       pr,
			Request:    req,
		}, nil
	}
	rec := httptest.NewRecorder()
	t.handler.ServeHTTP(rec, req)
	resp := rec.Result()
	resp.Request = req
	return resp, nil
}

// pendingAttention bridges interactive agent requests (OMP ACP permission requests
// and Pi RPC extension_ui_request dialogs) into ez-code's V2 Attention inbox.
type pendingAttentionItem struct {
	ID        string
	SessionID string
	Directory string
	Kind      string // "permission" or "form"
	Payload   obj
	replyCh   chan pendingAttentionAnswer
}

type pendingAttentionAnswer struct {
	Action    string
	Answers   obj
	Cancelled bool // the run ended, the user did not answer
}

type pendingAttentionStore struct {
	mu    sync.Mutex
	items map[string]*pendingAttentionItem
}

func newPendingAttentionStore() *pendingAttentionStore {
	return &pendingAttentionStore{items: map[string]*pendingAttentionItem{}}
}

func (a *pendingAttentionStore) add(item *pendingAttentionItem) <-chan pendingAttentionAnswer {
	item.replyCh = make(chan pendingAttentionAnswer, 1)
	a.mu.Lock()
	a.items[item.ID] = item
	a.mu.Unlock()
	return item.replyCh
}

func (a *pendingAttentionStore) remove(id string) {
	a.mu.Lock()
	delete(a.items, id)
	a.mu.Unlock()
}

func (a *pendingAttentionStore) list(kind, directory string) []obj {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []obj{}
	for _, it := range a.items {
		if it.Kind != kind {
			continue
		}
		if directory != "" && it.Directory != "" && resolveExistingPath(it.Directory) != resolveExistingPath(directory) {
			continue
		}
		out = append(out, it.Payload)
	}
	return out
}

func (a *pendingAttentionStore) reply(sessionID, id, kind string, ans pendingAttentionAnswer) bool {
	a.mu.Lock()
	it, ok := a.items[id]
	if !ok || it.Kind != kind || (sessionID != "" && it.SessionID != sessionID) {
		a.mu.Unlock()
		return false
	}
	delete(a.items, id)
	a.mu.Unlock()
	select {
	case it.replyCh <- ans:
	default:
	}
	return true
}

func (a *pendingAttentionStore) cancelSession(sessionID string) {
	a.mu.Lock()
	var canceled []*pendingAttentionItem
	for id, it := range a.items {
		if it.SessionID == sessionID {
			canceled = append(canceled, it)
			delete(a.items, id)
		}
	}
	a.mu.Unlock()
	for _, it := range canceled {
		select {
		case it.replyCh <- pendingAttentionAnswer{Action: "reject", Cancelled: true}:
		default:
		}
	}
}

func (a *pendingAttentionStore) cancelAll() {
	a.mu.Lock()
	items := a.items
	a.items = map[string]*pendingAttentionItem{}
	a.mu.Unlock()
	for _, it := range items {
		select {
		case it.replyCh <- pendingAttentionAnswer{Action: "reject", Cancelled: true}:
		default:
		}
	}
}

// gatedSubprocess wraps a stdio subprocess started via nativeGateExecutable and
// tracked in native-processes.json so crashes never leave orphan child processes.
type gatedSubprocess struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	pid    int
	exited chan struct{}
	cancel context.CancelFunc
}

// gatedOutput is what a process writes, for the one who reads it. What it
// wrote last is still in the pipe when it has gone.
type gatedOutput struct {
	pipe  *os.File
	once  sync.Once
	ended chan struct{} // closed once the reader has seen the end
}

func (o *gatedOutput) Read(b []byte) (int, error) {
	n, err := o.pipe.Read(b)
	if err != nil {
		o.once.Do(func() { close(o.ended) })
	}
	return n, err
}

func (o *gatedOutput) Close() error {
	o.once.Do(func() { close(o.ended) })
	return o.pipe.Close()
}

func startGatedSubprocess(parentCtx context.Context, c Config, args []string, cwd string, env []string, stderr io.Writer) (*gatedSubprocess, error) {
	ctx, cancel := context.WithCancel(parentCtx)
	server := exec.Command(c.Executable, args...)
	if server.Err != nil {
		cancel()
		return nil, server.Err
	}
	cmd := exec.CommandContext(ctx, nativeGateExecutable, append([]string{nativeGateArg, server.Path}, server.Args...)...)
	if cwd != "" {
		if info, err := os.Stat(cwd); err == nil && info.IsDir() {
			cmd.Dir = cwd
		}
	}
	if cmd.Dir == "" {
		if info, err := os.Stat(c.Profile); err == nil && info.IsDir() {
			cmd.Dir = c.Profile
		}
	}
	cmd.Env = env
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	// Not cmd.StdoutPipe: Wait closes that one as soon as the process has gone,
	// whether or not somebody has read the end of it.
	output, written, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		cancel()
		return nil, err
	}
	stdout := &gatedOutput{pipe: output, ended: make(chan struct{})}
	cmd.Stdout = written
	var ownership sync.Mutex
	group := 0
	cmd.Cancel = func() error {
		ownership.Lock()
		defer ownership.Unlock()
		if group == 0 {
			return os.ErrProcessDone
		}
		err := unix.Kill(-group, unix.SIGTERM)
		if errors.Is(err, unix.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 3 * time.Second

	records := nativeRecordsOf(parentCtx)
	gate, err := newNativeGate(cmd)
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = written.Close()
		cancel()
		return nil, err
	}
	exited := make(chan struct{})
	started := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		ownership.Lock()
		startErr := cmd.Start()
		if startErr == nil {
			group = cmd.Process.Pid
		}
		ownership.Unlock()
		_ = written.Close() // the process has its own
		var recorded string
		if startErr == nil {
			gate.started()
			pid := cmd.Process.Pid
			if recorded, startErr = records.started(c.ID, c.Profile, pid); startErr == nil {
				startErr = gate.open(server.Path)
			}
		}
		gate.close()
		started <- startErr
		if cmd.Process != nil {
			var info unix.Siginfo
			for {
				waitErr := unix.Waitid(unix.P_PID, cmd.Process.Pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
				if !errors.Is(waitErr, unix.EINTR) {
					ownership.Lock()
					pid, killed := group, waitErr == nil
					if killed {
						_ = unix.Kill(-group, unix.SIGKILL)
					}
					group = 0
					ownership.Unlock()
					// Wait may spend WaitDelay draining stderr. Start the
					// deadline for our own stdout pipe at the same time: a
					// descendant outside the group can keep both writers.
					// Wait does not close the reader we made with os.Pipe.
					deadline := time.After(cmd.WaitDelay)
					_ = cmd.Wait()
					select {
					case <-stdout.ended:
					case <-deadline:
					}
					_ = stdout.Close()
					if killed {
						records.reaped(pid, recorded)
					}
					break
				}
			}
		}
		close(exited)
	}()
	if err := <-started; err != nil {
		_ = stdout.Close()
		cancel()
		if cmd.Process != nil {
			<-exited
		}
		return nil, err
	}
	return &gatedSubprocess{
		cmd:    cmd,
		stdin:  stdin,
		stdout: stdout,
		pid:    cmd.Process.Pid,
		exited: exited,
		cancel: cancel,
	}, nil
}

func (g *gatedSubprocess) stop() {
	if g == nil {
		return
	}
	_ = g.stdin.Close()
	select {
	case <-g.exited:
		g.cancel()
		return
	case <-time.After(1500 * time.Millisecond):
	}
	g.cancel()
	<-g.exited
}

func registerAdapterRoute(mux *http.ServeMux, method, path string, h http.HandlerFunc) {
	mux.Handle(method+" "+path, h)
}

func writeWrappedJSON(w http.ResponseWriter, data any) {
	writeJSON(w, obj{"data": data})
}

func decodeBodyJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func splitModelID(full string) (provider, id string) {
	provider, id, ok := strings.Cut(strings.TrimSpace(full), "/")
	if !ok {
		return "", strings.TrimSpace(full)
	}
	return provider, id
}

func parseDataURI(uri string) (mimeType, base64Data string, ok bool) {
	if !strings.HasPrefix(uri, "data:") {
		return "", "", false
	}
	rest := strings.TrimPrefix(uri, "data:")
	meta, data, found := strings.Cut(rest, ",")
	if !found || !strings.Contains(meta, ";base64") {
		return "", "", false
	}
	mimeType = strings.TrimSuffix(meta, ";base64")
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	return mimeType, data, true
}
