package ade

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// A minimal MCP client used only to list a configured server's tools. It
// speaks the stateless 2026-07-28 revision (server/discover) and the legacy
// initialize handshake (up to 2025-11-25), as negotiated by the spec's
// backward-compatibility rules, over stdio and Streamable HTTP.
const (
	mcpModernVersion  = "2026-07-28"
	mcpLegacyVersion  = "2025-11-25"
	mcpProbeTimeout   = 10 * time.Second
	mcpDiscoverWait   = 3 * time.Second
	mcpMaxMessage     = 4 << 20
	mcpMaxStream      = 16 << 20
	mcpMaxTools       = 1000
	mcpMaxPages       = 50
	mcpMaxSchemaBytes = 64 << 10
	mcpMaxStderr      = 8 << 10
	mcpMaxJunkLines   = 100
)

var mcpLegacyVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

type mcpTool struct {
	Name        string          `json:"name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

type mcpServerInfo struct {
	Name    string `json:"name,omitempty"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version,omitempty"`
}

type mcpToolList struct {
	Tools           []mcpTool      `json:"tools"`
	ServerInfo      *mcpServerInfo `json:"serverInfo,omitempty"`
	ProtocolVersion string         `json:"protocolVersion,omitempty"`
	Truncated       bool           `json:"truncated,omitempty"`
	FetchedAt       int64          `json:"fetchedAt"`
}

// mcpUserError carries a Korean message that is safe to show after scrubbing.
type mcpUserError struct{ msg string }

func (e *mcpUserError) Error() string { return e.msg }

var (
	errMCPNeedsAuth = &mcpUserError{"인증이 필요한 서버는 도구 목록을 불러올 수 없습니다."}
	errMCPTimeout   = &mcpUserError{"MCP 서버가 제한 시간(10초) 안에 응답하지 않았습니다."}
	errMCPTooLarge  = &mcpUserError{"MCP 서버 응답이 허용 크기를 초과했습니다."}
	errMCPMalformed = &mcpUserError{"MCP 서버가 올바른 JSON-RPC 응답을 보내지 않았습니다."}
)

type mcpRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *mcpRPCError) Error() string {
	return fmt.Sprintf("MCP 서버 오류 %d: %s", e.Code, clippedText(e.Message, 300))
}

type mcpMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *mcpRPCError    `json:"error,omitempty"`
}

// mcpConn sends one request and waits for its response.
type mcpConn interface {
	call(ctx context.Context, method string, params any, modern bool) (json.RawMessage, error)
	notify(ctx context.Context, method string, params any) error
	close()
}

func mcpClientInfo() obj { return obj{"name": "ez-code", "version": "1"} }

func modernMeta() obj {
	return obj{
		"io.modelcontextprotocol/protocolVersion":    mcpModernVersion,
		"io.modelcontextprotocol/clientInfo":         mcpClientInfo(),
		"io.modelcontextprotocol/clientCapabilities": obj{},
	}
}

// listMCPToolsOver negotiates the protocol era and pages through tools/list.
// mode is the server's configured `protocol` (legacy, auto, 2026-07-28).
func listMCPToolsOver(ctx context.Context, conn mcpConn, mode string) (*mcpToolList, error) {
	result := &mcpToolList{Tools: []mcpTool{}}
	modern := false
	if mode == mcpModernVersion || mode == "auto" || mode == "" {
		probe := ctx
		cancel := func() {}
		if mode != mcpModernVersion {
			probe, cancel = context.WithTimeout(ctx, mcpDiscoverWait)
		}
		raw, err := conn.call(probe, "server/discover", obj{"_meta": modernMeta()}, true)
		cancel()
		if err == nil {
			var discovered struct {
				SupportedVersions []string       `json:"supportedVersions"`
				Meta              map[string]any `json:"_meta"`
			}
			if json.Unmarshal(raw, &discovered) == nil && slices.Contains(discovered.SupportedVersions, mcpModernVersion) {
				modern = true
				result.ProtocolVersion = mcpModernVersion
				if info, ok := discovered.Meta["io.modelcontextprotocol/serverInfo"].(map[string]any); ok {
					result.ServerInfo = &mcpServerInfo{Name: clippedText(str(info["name"]), 200), Title: clippedText(str(info["title"]), 200), Version: clippedText(str(info["version"]), 80)}
				}
			} else if mode == mcpModernVersion {
				return nil, &mcpUserError{"서버가 MCP 2026-07-28 프로토콜을 지원하지 않습니다."}
			}
		} else {
			var rpc *mcpRPCError
			if errors.As(err, &rpc) && rpc.Code == -32022 {
				var data struct {
					Supported []string `json:"supported"`
				}
				_ = json.Unmarshal(rpc.Data, &data)
				if mode == mcpModernVersion || !slices.ContainsFunc(data.Supported, func(v string) bool { return slices.Contains(mcpLegacyVersions, v) }) {
					return nil, &mcpUserError{"서버와 공통으로 지원하는 MCP 프로토콜 버전이 없습니다."}
				}
			} else if errors.Is(err, errMCPNeedsAuth) || ctx.Err() != nil {
				return nil, err
			} else if mode == mcpModernVersion {
				return nil, err
			}
		}
	}
	if !modern {
		raw, err := conn.call(ctx, "initialize", obj{
			"protocolVersion": mcpLegacyVersion,
			"capabilities":    obj{},
			"clientInfo":      mcpClientInfo(),
		}, false)
		if err != nil {
			return nil, err
		}
		var initialized struct {
			ProtocolVersion string         `json:"protocolVersion"`
			ServerInfo      *mcpServerInfo `json:"serverInfo"`
		}
		if json.Unmarshal(raw, &initialized) != nil {
			return nil, errMCPMalformed
		}
		if !slices.Contains(mcpLegacyVersions, initialized.ProtocolVersion) {
			return nil, &mcpUserError{"지원하지 않는 MCP 프로토콜 버전입니다: " + clippedText(initialized.ProtocolVersion, 40)}
		}
		result.ProtocolVersion = initialized.ProtocolVersion
		if info := initialized.ServerInfo; info != nil {
			result.ServerInfo = &mcpServerInfo{Name: clippedText(info.Name, 200), Title: clippedText(info.Title, 200), Version: clippedText(info.Version, 80)}
		}
		if setter, ok := conn.(interface{ setProtocol(string) }); ok {
			setter.setProtocol(initialized.ProtocolVersion)
		}
		if err := conn.notify(ctx, "notifications/initialized", nil); err != nil {
			return nil, err
		}
	}
	cursor := ""
	for page := 0; page < mcpMaxPages; page++ {
		params := obj{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		if modern {
			params["_meta"] = modernMeta()
		}
		raw, err := conn.call(ctx, "tools/list", params, modern)
		if err != nil {
			return nil, err
		}
		var listed struct {
			Tools []struct {
				Name        string          `json:"name"`
				Title       string          `json:"title"`
				Description string          `json:"description"`
				InputSchema json.RawMessage `json:"inputSchema"`
				Annotations struct {
					Title string `json:"title"`
				} `json:"annotations"`
			} `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if json.Unmarshal(raw, &listed) != nil {
			return nil, errMCPMalformed
		}
		for _, tool := range listed.Tools {
			if len(result.Tools) >= mcpMaxTools {
				result.Truncated = true
				break
			}
			if tool.Name == "" {
				continue
			}
			title := tool.Title
			if title == "" {
				title = tool.Annotations.Title
			}
			schema := tool.InputSchema
			if len(schema) > mcpMaxSchemaBytes || (len(schema) > 0 && !json.Valid(schema)) {
				schema = json.RawMessage(`{"type":"object","description":"(스키마가 너무 커서 생략했습니다)"}`)
			}
			result.Tools = append(result.Tools, mcpTool{
				Name: clippedText(tool.Name, 200), Title: clippedText(title, 200),
				Description: clippedText(tool.Description, 4000), InputSchema: schema,
			})
		}
		if result.Truncated || listed.NextCursor == "" || listed.NextCursor == cursor {
			break
		}
		cursor = listed.NextCursor
		if page == mcpMaxPages-1 {
			result.Truncated = true
		}
	}
	result.FetchedAt = time.Now().UnixMilli()
	return result, nil
}

// ---- stdio ----

type mcpStdio struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  *os.File // our read end; closed on kill so the reader always ends
	stderr  *cappedBuffer
	pgid    int
	outbox  chan []byte // drained by one writer goroutine; nobody else writes stdin
	nextID  int
	waiters map[string]chan mcpMessage
	mu      sync.Mutex
	readErr error
	done    chan struct{} // the reader returned
	exited  chan struct{} // the leader was reaped
	killed  chan struct{}
	kill    func()
	stop    func() bool // detaches the deadline watchdog
}

// mcpOutboxSize bounds queued writes. Replies to server requests are dropped
// when it is full: a server that floods requests without reading stdin
// cannot block the client.
const mcpOutboxSize = 64

// mcpLiveProbes tracks running stdio probes so Daemon shutdown can kill them.
var mcpLiveProbes = struct {
	sync.Mutex
	live map[*mcpStdio]struct{}
}{live: map[*mcpStdio]struct{}{}}

// killMCPProbes kills every running probe's process group. Pdeathsig covers
// a Daemon crash for the direct child; this covers the rest of the group on
// an ordinary stop. A grandchild that calls setsid escapes both.
func killMCPProbes() {
	mcpLiveProbes.Lock()
	probes := make([]*mcpStdio, 0, len(mcpLiveProbes.live))
	for s := range mcpLiveProbes.live {
		probes = append(probes, s)
	}
	mcpLiveProbes.Unlock()
	for _, s := range probes {
		s.kill()
	}
}

type cappedBuffer struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	more bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := mcpMaxStderr - b.buf.Len(); room > 0 {
		b.buf.Write(p[:min(len(p), room)])
	}
	if b.buf.Len() >= mcpMaxStderr {
		b.more = true
	}
	return len(p), nil
}

func (b *cappedBuffer) lastLine() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(b.buf.String()), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// startMCPStdio launches command in its own process group with env and dir.
// When ctx ends the whole group is killed, whatever the client is doing, so
// the deadline holds on every path including blocked writes to the child.
func startMCPStdio(ctx context.Context, command []string, env []string, dir string) (*mcpStdio, error) {
	if len(command) == 0 {
		return nil, &mcpUserError{"실행할 명령이 없습니다."}
	}
	path := command[0]
	if !strings.Contains(path, "/") {
		resolved, err := lookPathIn(path, env)
		if err != nil {
			return nil, &mcpUserError{"명령을 찾을 수 없습니다: " + clippedText(path, 120)}
		}
		path = resolved
	}
	cmd := exec.Command(path, command[1:]...)
	cmd.Args[0] = command[0]
	cmd.Env = env
	cmd.Dir = dir
	// Pdeathsig fires when the spawning thread exits, so that thread stays
	// locked until the leader is reaped (same as the Native serve spawn).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	cmd.WaitDelay = 2 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdoutRead, stdoutWrite, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	cmd.Stdout = stdoutWrite
	s := &mcpStdio{
		cmd: cmd, stdin: stdin, stdout: stdoutRead, stderr: &cappedBuffer{},
		outbox: make(chan []byte, mcpOutboxSize), waiters: map[string]chan mcpMessage{},
		done: make(chan struct{}), exited: make(chan struct{}), killed: make(chan struct{}),
	}
	cmd.Stderr = s.stderr
	started := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		err := cmd.Start()
		started <- err
		if err != nil {
			return
		}
		_ = cmd.Wait()
		close(s.exited)
	}()
	err = <-started
	_ = stdoutWrite.Close()
	if err != nil {
		_ = stdin.Close()
		_ = stdoutRead.Close()
		return nil, &mcpUserError{"MCP 서버를 시작할 수 없습니다: " + clippedText(err.Error(), 200)}
	}
	s.pgid = cmd.Process.Pid
	var once sync.Once
	s.kill = func() {
		once.Do(func() {
			close(s.killed)
			_ = unix.Kill(-s.pgid, unix.SIGKILL)
			// Closing our pipe ends unblocks a pending write and the reader,
			// even when a grandchild outside the group still holds the pipes.
			_ = s.stdin.Close()
			_ = s.stdout.Close()
		})
	}
	mcpLiveProbes.Lock()
	mcpLiveProbes.live[s] = struct{}{}
	mcpLiveProbes.Unlock()
	s.stop = context.AfterFunc(ctx, s.kill)
	go s.read(stdoutRead)
	go s.write()
	return s, nil
}

func (s *mcpStdio) write() {
	for {
		select {
		case raw := <-s.outbox:
			if _, err := s.stdin.Write(raw); err != nil {
				return
			}
		case <-s.killed:
			return
		}
	}
}

// lookPathIn resolves name against PATH from the child environment, not the Daemon's.
func lookPathIn(name string, env []string) (string, error) {
	pathList := ""
	for _, kv := range env {
		if value, ok := strings.CutPrefix(kv, "PATH="); ok {
			pathList = value
		}
	}
	for _, dir := range filepath.SplitList(pathList) {
		if !filepath.IsAbs(dir) {
			continue
		}
		candidate := filepath.Join(dir, name)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", exec.ErrNotFound
}

func (s *mcpStdio) read(stdout io.Reader) {
	defer close(s.done)
	reader := bufio.NewReaderSize(stdout, 64<<10)
	total, junk := 0, 0
	fail := func(err error) {
		s.mu.Lock()
		s.readErr = err
		s.mu.Unlock()
	}
	for {
		line, err := readLimitedLine(reader, mcpMaxMessage)
		total += len(line)
		if errors.Is(err, errMCPTooLarge) || total > mcpMaxStream {
			fail(errMCPTooLarge)
			return
		}
		if len(bytes.TrimSpace(line)) > 0 {
			var msg mcpMessage
			if json.Unmarshal(line, &msg) != nil || msg.JSONRPC != "2.0" {
				junk++
				if junk > mcpMaxJunkLines {
					fail(errMCPMalformed)
					return
				}
			} else {
				s.dispatch(msg)
			}
		}
		if err != nil {
			fail(io.EOF)
			return
		}
	}
}

func readLimitedLine(r *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(line)+len(chunk) > limit {
			return nil, errMCPTooLarge
		}
		line = append(line, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return line, err
	}
}

func (s *mcpStdio) dispatch(msg mcpMessage) {
	if msg.Method != "" {
		if len(msg.ID) > 0 {
			// Answer server-initiated requests so they do not stall the server.
			reply := obj{"jsonrpc": "2.0", "id": msg.ID}
			if msg.Method == "ping" {
				reply["result"] = obj{}
			} else {
				reply["error"] = obj{"code": -32601, "message": "Method not found"}
			}
			if raw, err := json.Marshal(reply); err == nil {
				select {
				case s.outbox <- append(raw, '\n'):
				default: // the server is not reading; drop rather than block
				}
			}
		}
		return
	}
	s.mu.Lock()
	ch := s.waiters[string(msg.ID)]
	delete(s.waiters, string(msg.ID))
	s.mu.Unlock()
	if ch != nil {
		ch <- msg
	}
}

func (s *mcpStdio) send(ctx context.Context, message any) error {
	raw, err := json.Marshal(message)
	if err != nil {
		return err
	}
	select {
	case s.outbox <- append(raw, '\n'):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-s.killed:
		return s.failure()
	case <-s.done:
		return s.failure()
	}
}

func (s *mcpStdio) call(ctx context.Context, method string, params any, _ bool) (json.RawMessage, error) {
	s.mu.Lock()
	s.nextID++
	id, _ := json.Marshal(s.nextID)
	ch := make(chan mcpMessage, 1)
	s.waiters[string(id)] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.waiters, string(id))
		s.mu.Unlock()
	}()
	if err := s.send(ctx, obj{"jsonrpc": "2.0", "id": json.RawMessage(id), "method": method, "params": params}); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	answer := func(msg mcpMessage) (json.RawMessage, error) {
		if msg.Error != nil {
			return nil, msg.Error
		}
		if len(msg.Result) == 0 {
			return nil, errMCPMalformed
		}
		return msg.Result, nil
	}
	select {
	case msg := <-ch:
		return answer(msg)
	case <-s.done:
		// The reader dispatches before it ends, so a reply sent just before
		// the server exited is already waiting here.
		select {
		case msg := <-ch:
			return answer(msg)
		default:
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, s.failure()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *mcpStdio) failure() error {
	s.mu.Lock()
	err := s.readErr
	s.mu.Unlock()
	if errors.Is(err, errMCPTooLarge) || errors.Is(err, errMCPMalformed) {
		return err
	}
	msg := "MCP 서버가 응답 전에 종료되었습니다."
	if line := s.stderr.lastLine(); line != "" {
		msg += " (" + clippedText(line, 300) + ")"
	}
	return &mcpUserError{msg}
}

func (s *mcpStdio) notify(ctx context.Context, method string, params any) error {
	message := obj{"jsonrpc": "2.0", "method": method}
	if params != nil {
		message["params"] = params
	}
	return s.send(ctx, message)
}

// close ends the session and always kills the whole process group, so no
// child (or grandchild started by an npx/uvx wrapper) survives the probe.
func (s *mcpStdio) close() {
	s.stop()
	// EOF first, so a well-behaved server can exit on its own.
	_ = s.stdin.Close()
	select {
	case <-s.exited:
	case <-time.After(300 * time.Millisecond):
	}
	s.kill()
	<-s.exited
	<-s.done
	mcpLiveProbes.Lock()
	delete(mcpLiveProbes.live, s)
	mcpLiveProbes.Unlock()
}

// ---- Streamable HTTP ----

type mcpHTTP struct {
	endpoint *url.URL
	headers  map[string]string
	client   *http.Client
	session  string
	protocol string
	nextID   int
}

func newMCPHTTP(raw string, headers map[string]string) (*mcpHTTP, error) {
	endpoint, err := url.Parse(raw)
	if err != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.Host == "" {
		return nil, &mcpUserError{"서버 URL 형식을 확인하세요."}
	}
	origin := endpoint.Scheme + "://" + endpoint.Host
	client := &http.Client{
		Transport: &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 1, ResponseHeaderTimeout: mcpProbeTimeout},
		// Configured headers may hold credentials: follow a redirect only within
		// the same origin, never to another host.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 || req.URL.Scheme+"://"+req.URL.Host != origin {
				return &mcpUserError{"다른 호스트로의 리디렉션은 따르지 않습니다."}
			}
			return nil
		},
	}
	return &mcpHTTP{endpoint: endpoint, headers: headers, client: client}, nil
}

func (h *mcpHTTP) setProtocol(version string) { h.protocol = version }

func (h *mcpHTTP) post(ctx context.Context, body any, method string, modern bool) (*http.Response, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.endpoint.String(), bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	for key, value := range h.headers {
		req.Header.Set(key, value)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if modern {
		req.Header.Set("MCP-Protocol-Version", mcpModernVersion)
		req.Header.Set("Mcp-Method", method)
	} else if h.protocol != "" {
		req.Header.Set("MCP-Protocol-Version", h.protocol)
	}
	if h.session != "" && !modern {
		req.Header.Set("Mcp-Session-Id", h.session)
	}
	res, err := h.client.Do(req)
	if err != nil {
		var user *mcpUserError
		if errors.As(err, &user) {
			return nil, user
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		detail := err.Error()
		var transport *url.Error
		if errors.As(err, &transport) && transport.Err != nil {
			detail = transport.Err.Error()
		}
		return nil, &mcpUserError{"MCP 서버에 연결할 수 없습니다: " + clippedText(detail, 200)}
	}
	return res, nil
}

func (h *mcpHTTP) call(ctx context.Context, method string, params any, modern bool) (json.RawMessage, error) {
	h.nextID++
	id := h.nextID
	res, err := h.post(ctx, obj{"jsonrpc": "2.0", "id": id, "method": method, "params": params}, method, modern)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return nil, errMCPNeedsAuth
	}
	if method == "initialize" {
		if session := res.Header.Get("Mcp-Session-Id"); session != "" && validSessionID(session) {
			h.session = session
		}
	}
	mediaType, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	body := io.LimitReader(res.Body, mcpMaxMessage+1)
	var msg *mcpMessage
	switch {
	case mediaType == "text/event-stream" && res.StatusCode == http.StatusOK:
		msg, err = readSSEResponse(body, id)
	case mediaType == "application/json":
		raw, readErr := io.ReadAll(body)
		if readErr != nil {
			return nil, readErr
		}
		if len(raw) > mcpMaxMessage {
			return nil, errMCPTooLarge
		}
		var decoded mcpMessage
		if json.Unmarshal(raw, &decoded) != nil {
			err = errMCPMalformed
		} else {
			msg = &decoded
		}
	default:
		err = errMCPMalformed
	}
	if msg != nil && msg.Error != nil {
		return nil, msg.Error
	}
	if res.StatusCode != http.StatusOK {
		return nil, &mcpUserError{fmt.Sprintf("MCP 서버가 HTTP %d로 응답했습니다.", res.StatusCode)}
	}
	if err != nil {
		return nil, err
	}
	if len(msg.Result) == 0 {
		return nil, errMCPMalformed
	}
	return msg.Result, nil
}

var sessionIDPattern = regexp.MustCompile(`^[\x21-\x7e]{1,256}$`)

func validSessionID(id string) bool { return sessionIDPattern.MatchString(id) }

// readSSEResponse reads events until the JSON-RPC response for id arrives.
func readSSEResponse(body io.Reader, id int) (*mcpMessage, error) {
	reader := bufio.NewReaderSize(body, 64<<10)
	want, _ := json.Marshal(id)
	var data []string
	total := 0
	for {
		line, err := readLimitedLine(reader, mcpMaxMessage)
		if errors.Is(err, errMCPTooLarge) {
			return nil, err
		}
		total += len(line)
		if total > mcpMaxMessage {
			return nil, errMCPTooLarge
		}
		text := strings.TrimRight(string(line), "\r\n")
		if text == "" && len(data) > 0 {
			var msg mcpMessage
			if json.Unmarshal([]byte(strings.Join(data, "\n")), &msg) == nil && msg.Method == "" && string(msg.ID) == string(want) {
				return &msg, nil
			}
			data = nil
		} else if value, ok := strings.CutPrefix(text, "data:"); ok {
			data = append(data, strings.TrimPrefix(value, " "))
		}
		if err != nil {
			if len(data) > 0 {
				var msg mcpMessage
				if json.Unmarshal([]byte(strings.Join(data, "\n")), &msg) == nil && string(msg.ID) == string(want) {
					return &msg, nil
				}
			}
			return nil, &mcpUserError{"MCP 서버가 응답을 보내기 전에 스트림을 닫았습니다."}
		}
	}
}

func (h *mcpHTTP) notify(ctx context.Context, method string, params any) error {
	message := obj{"jsonrpc": "2.0", "method": method}
	if params != nil {
		message["params"] = params
	}
	res, err := h.post(ctx, message, method, false)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	if res.StatusCode >= 300 {
		return &mcpUserError{fmt.Sprintf("MCP 서버가 초기화 알림을 HTTP %d로 거부했습니다.", res.StatusCode)}
	}
	return nil
}

func (h *mcpHTTP) close() {
	if h.session != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if req, err := http.NewRequestWithContext(ctx, http.MethodDelete, h.endpoint.String(), nil); err == nil {
			for key, value := range h.headers {
				req.Header.Set(key, value)
			}
			req.Header.Set("Mcp-Session-Id", h.session)
			if res, err := h.client.Do(req); err == nil {
				res.Body.Close()
			}
		}
	}
	h.client.CloseIdleConnections()
}

// ---- entry point ----

// mcpProbeEnvironment is the allow-listed child environment Native itself
// would give an MCP server: PATH, locale, profile-scoped HOME/XDG directories
// and the provider's approved variables. No Daemon or OpenCode secrets.
func mcpProbeEnvironment(c Config) ([]string, error) {
	allowed, err := externalEnvironment(c)
	if err != nil {
		return nil, err
	}
	env := []string{"PATH=" + buildProviderPATH(c), "LANG=C.UTF-8"}
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "TMPDIR", "XDG_RUNTIME_DIR"} {
		folder := map[string]string{"HOME": "home", "XDG_CONFIG_HOME": "config", "XDG_DATA_HOME": "data", "XDG_CACHE_HOME": "cache", "XDG_STATE_HOME": "state", "TMPDIR": "tmp", "XDG_RUNTIME_DIR": "runtime"}[key]
		env = append(env, key+"="+filepath.Join(c.Profile, folder))
	}
	return append(env, allowed...), nil
}

var envReference = regexp.MustCompile(`\{env:([A-Za-z_][A-Za-z0-9_]*)\}`)

// expandEnvReferences resolves Native's {env:NAME} syntax from the child env only.
func expandEnvReferences(value string, env []string) string {
	return envReference.ReplaceAllStringFunc(value, func(match string) string {
		name := envReference.FindStringSubmatch(match)[1]
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, name+"="); ok {
				return v
			}
		}
		return ""
	})
}

// probeMCPTools lists the tools of a server definition from the managed config.
func probeMCPTools(ctx context.Context, c Config, entry map[string]any) (*mcpToolList, error) {
	ctx, cancel := context.WithTimeout(ctx, mcpProbeTimeout)
	defer cancel()
	base, err := mcpProbeEnvironment(c)
	if err != nil {
		return nil, err
	}
	var conn mcpConn
	switch str(entry["type"]) {
	case "local":
		if oauth := entry["oauth"]; oauth != nil && oauth != false {
			return nil, errMCPNeedsAuth
		}
		env := slices.Clone(base)
		for key, value := range object(entry["environment"]) {
			env = slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, key+"=") })
			env = append(env, key+"="+expandEnvReferences(str(value), base))
		}
		var command []string
		for _, arg := range rows(entry["command"]) {
			command = append(command, expandEnvReferences(str(arg), base))
		}
		// Native starts the server in its configured cwd. Otherwise use a
		// fresh private directory, created without following any link.
		dir := str(entry["cwd"])
		if info, err := os.Stat(dir); dir == "" || !filepath.IsAbs(dir) || err != nil || !info.IsDir() {
			temp, err := os.MkdirTemp("", "ez-code-mcp-probe-")
			if err != nil {
				return nil, err
			}
			defer os.RemoveAll(temp)
			dir = temp
		}
		stdio, err := startMCPStdio(ctx, command, env, dir)
		if err != nil {
			return nil, err
		}
		conn = stdio
	case "remote":
		if _, isObject := entry["oauth"].(map[string]any); isObject {
			return nil, errMCPNeedsAuth
		}
		headers := map[string]string{}
		for key, value := range object(entry["headers"]) {
			headers[key] = expandEnvReferences(str(value), base)
		}
		remote, err := newMCPHTTP(str(entry["url"]), headers)
		if err != nil {
			return nil, err
		}
		conn = remote
	default:
		return nil, &mcpUserError{"서버 종류를 확인할 수 없습니다."}
	}
	defer conn.close()
	protocol := str(entry["protocol"])
	if protocol == "" {
		protocol = mcpDefaultProtocol(c.Version)
	}
	result, err := listMCPToolsOver(ctx, conn, protocol)
	if err != nil && (errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil) {
		return nil, errMCPTimeout
	}
	return result, err
}

// mcpDefaultProtocol is the binary's default for an unset protocol: the
// pinned 2.2.5 schema documents "legacy" as default, 2.4.3 documents "auto".
func mcpDefaultProtocol(version string) string {
	var major, minor int
	if _, err := fmt.Sscanf(version, "%d.%d", &major, &minor); err == nil && major == 2 && minor < 4 {
		return "legacy"
	}
	return "auto"
}

// mcpErrorText returns a displayable error with every secret removed.
func mcpErrorText(err error, secrets []string) string {
	var user *mcpUserError
	var rpc *mcpRPCError
	text := "도구 목록을 불러오지 못했습니다."
	switch {
	case errors.As(err, &user):
		text = user.msg
	case errors.As(err, &rpc):
		text = rpc.Error()
	case errors.Is(err, context.DeadlineExceeded):
		text = errMCPTimeout.msg
	}
	return scrubSecrets(text, secrets)
}
