package ade

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestMCPHelperProcess is a stdio MCP server driven by EZ_MCP_HELPER.
func TestMCPHelperProcess(t *testing.T) {
	mode := os.Getenv("EZ_MCP_HELPER")
	if mode == "" {
		return
	}
	defer os.Exit(0)
	out := bufio.NewWriter(os.Stdout)
	send := func(v any) {
		raw, _ := json.Marshal(v)
		out.Write(append(raw, '\n'))
		out.Flush()
	}
	switch mode {
	case "huge":
		out.WriteString(`{"jsonrpc":"2.0","id":1,"result":{"pad":"` + strings.Repeat("x", mcpMaxMessage+10) + "\"}}\n")
		out.Flush()
		time.Sleep(time.Minute)
	case "garbage":
		for range mcpMaxJunkLines + 5 {
			out.WriteString("not json\n")
		}
		out.Flush()
		time.Sleep(time.Minute)
	case "flood":
		// Floods server requests and never reads stdin, so replies fill the pipe.
		_ = os.WriteFile(os.Getenv("EZ_MCP_PIDFILE"), []byte(strconv.Itoa(os.Getpid())), 0o600)
		for i := range 20000 {
			send(map[string]any{"jsonrpc": "2.0", "id": i, "method": "ping"})
		}
		time.Sleep(time.Minute)
	case "spawn":
		child := exec.Command("sleep", "60")
		_ = child.Start()
		_ = os.WriteFile(os.Getenv("EZ_MCP_PIDFILE"), []byte(strconv.Itoa(child.Process.Pid)), 0o600)
		time.Sleep(time.Minute)
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 1<<20)
	initialized := false
	for in.Scan() {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Cursor string         `json:"cursor"`
				Meta   map[string]any `json:"_meta"`
			} `json:"params"`
		}
		if json.Unmarshal(in.Bytes(), &msg) != nil || len(msg.ID) == 0 {
			continue
		}
		if mode == "hang" {
			continue
		}
		reply := func(result any) { send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result}) }
		fail := func(code int, text string) {
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": code, "message": text}})
		}
		tool := func(name string) map[string]any {
			return map[string]any{"name": name, "description": "fixture " + name, "inputSchema": map[string]any{"type": "object"}}
		}
		switch msg.Method {
		case "server/discover":
			switch mode {
			case "modern":
				reply(map[string]any{"resultType": "complete", "supportedVersions": []string{mcpModernVersion}, "capabilities": map[string]any{"tools": map[string]any{}},
					"_meta": map[string]any{"io.modelcontextprotocol/serverInfo": map[string]any{"name": "modern-fixture", "version": "2"}}})
			case "silent":
			default:
				fail(-32601, "Method not found")
			}
		case "initialize":
			if mode == "modern" {
				fail(-32601, "initialize is not supported")
				continue
			}
			initialized = true
			// A server-initiated request must not stall the client.
			send(map[string]any{"jsonrpc": "2.0", "id": "srv-1", "method": "roots/list"})
			reply(map[string]any{"protocolVersion": mcpLegacyVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "legacy-fixture", "version": "1"}})
		case "tools/list":
			if mode == "modern" && msg.Params.Meta["io.modelcontextprotocol/protocolVersion"] != mcpModernVersion {
				fail(-32602, "missing _meta")
				continue
			}
			if mode != "modern" && !initialized {
				fail(-32002, "not initialized")
				continue
			}
			if mode == "answer-exit" {
				reply(map[string]any{"tools": []any{tool("last")}})
				os.Exit(0)
			}
			if msg.Params.Cursor == "" {
				reply(map[string]any{"tools": []any{tool("alpha"), tool("beta")}, "nextCursor": "page-2"})
			} else {
				reply(map[string]any{"tools": []any{tool("gamma")}})
			}
		default:
			fail(-32601, "Method not found")
		}
	}
}

func helperCommand(t *testing.T, mode string, extra ...string) ([]string, []string) {
	t.Helper()
	env := append([]string{"PATH=/usr/bin:/bin", "EZ_MCP_HELPER=" + mode}, extra...)
	return []string{os.Args[0], "-test.run=^TestMCPHelperProcess$"}, env
}

func runHelper(t *testing.T, mode, protocol string, timeout time.Duration, extra ...string) (*mcpToolList, error, *mcpStdio) {
	t.Helper()
	command, env := helperCommand(t, mode, extra...)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	conn, err := startMCPStdio(ctx, command, env, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	list, err := listMCPToolsOver(ctx, conn, protocol)
	conn.close()
	return list, err, conn
}

func toolNames(list *mcpToolList) string {
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	return strings.Join(names, ",")
}

func TestMCPStdioLegacyPaginationAndServerRequests(t *testing.T) {
	list, err, _ := runHelper(t, "legacy", "auto", 8*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if toolNames(list) != "alpha,beta,gamma" || list.ProtocolVersion != mcpLegacyVersion || list.ServerInfo.Name != "legacy-fixture" {
		t.Fatalf("unexpected result: %+v", list)
	}
}

func TestMCPStdioModernDiscover(t *testing.T) {
	for _, protocol := range []string{"", "auto", mcpModernVersion} {
		list, err, _ := runHelper(t, "modern", protocol, 8*time.Second)
		if err != nil {
			t.Fatalf("%q: %v", protocol, err)
		}
		if toolNames(list) != "alpha,beta,gamma" || list.ProtocolVersion != mcpModernVersion || list.ServerInfo.Name != "modern-fixture" {
			t.Fatalf("%q: unexpected result: %+v", protocol, list)
		}
	}
	if _, err, _ := runHelper(t, "modern", "legacy", 8*time.Second); err == nil {
		t.Fatal("a legacy-only client must not succeed against a modern-only server")
	}
}

func TestMCPStdioSilentLegacyFallsBackAfterDiscoverTimeout(t *testing.T) {
	start := time.Now()
	list, err, _ := runHelper(t, "silent", "auto", 8*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if toolNames(list) != "alpha,beta,gamma" || time.Since(start) < mcpDiscoverWait {
		t.Fatalf("expected fallback after the discover wait: %+v in %s", list, time.Since(start))
	}
}

func TestMCPStdioLimitsAndFailures(t *testing.T) {
	if _, err, _ := runHelper(t, "hang", "legacy", 700*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("hang: %v", err)
	}
	if _, err, _ := runHelper(t, "huge", "legacy", 8*time.Second); !errors.Is(err, errMCPTooLarge) {
		t.Fatalf("huge: %v", err)
	}
	if _, err, _ := runHelper(t, "garbage", "legacy", 8*time.Second); !errors.Is(err, errMCPMalformed) {
		t.Fatalf("garbage: %v", err)
	}
	conn, err := startMCPStdio(context.Background(), []string{"/bin/sh", "-c", "echo secret-token-value failed to start >&2; exit 3"}, []string{"PATH=/usr/bin:/bin"}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, err = listMCPToolsOver(context.Background(), conn, "legacy")
	conn.close()
	text := mcpErrorText(err, []string{"secret-token-value"})
	if !strings.Contains(text, "종료") || strings.Contains(text, "secret-token-value") {
		t.Fatalf("exit error not reported safely: %q", text)
	}
	if _, err := startMCPStdio(context.Background(), []string{"no-such-mcp-command"}, []string{"PATH=/usr/bin:/bin"}, t.TempDir()); err == nil {
		t.Fatal("missing command must fail")
	}
}

// A server that floods requests and never reads stdin must not escape the
// deadline: the call returns, the group is killed and nothing survives.
func TestMCPStdioFloodWithoutReadingStdinHonoursDeadline(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "flood.pid")
	type outcome struct {
		err  error
		conn *mcpStdio
	}
	done := make(chan outcome, 1)
	started := time.Now()
	go func() {
		_, err, conn := runHelper(t, "flood", "auto", 4*time.Second, "EZ_MCP_PIDFILE="+pidFile)
		done <- outcome{err, conn}
	}()
	var got outcome
	select {
	case got = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("probe did not return within its deadline")
	}
	if got.err == nil {
		t.Fatal("flood server never answers")
	}
	if elapsed := time.Since(started); elapsed > 6*time.Second {
		t.Fatalf("returned after %s", elapsed)
	}
	if !processGone(got.conn.pgid) {
		t.Fatalf("flood server %d survived", got.conn.pgid)
	}
}

// A reply written just before the server exits is still delivered.
func TestMCPStdioPrefersReplyOverExit(t *testing.T) {
	for range 20 {
		list, err, _ := runHelper(t, "answer-exit", "legacy", 5*time.Second)
		if err != nil || toolNames(list) != "last" {
			t.Fatalf("reply lost to exit: %v %v", list, err)
		}
	}
}

// Daemon shutdown kills running probes even when no deadline fired.
func TestKillMCPProbesEndsRunningProbes(t *testing.T) {
	command, env := helperCommand(t, "hang")
	conn, err := startMCPStdio(context.Background(), command, env, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	killMCPProbes()
	select {
	case <-conn.exited:
	case <-time.After(3 * time.Second):
		t.Fatal("probe survived killMCPProbes")
	}
	conn.close()
	if !processGone(conn.pgid) {
		t.Fatal("probe group survived")
	}
}

func processGone(pid int) bool {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return true
	}
	return endedState(string(raw))
}

// endedState reads the state letter of a /proc/<pid>/stat line: a zombie
// (Z) and a process being reaped (X) have ended.
func endedState(stat string) bool {
	fields := strings.Fields(stat[strings.LastIndex(stat, ")")+1:])
	return len(fields) > 0 && (fields[0] == "Z" || fields[0] == "X")
}

// A process that is being reaped reads as X between Z and its entry going
// away. Taken for alive, it made a group that had just been seen dead look
// like one that survived.
func TestAProcessBeingReapedHasEnded(t *testing.T) {
	for stat, ended := range map[string]bool{
		"20250 (sleep) Z 20243 20243 20243 0 -1": true,
		"20250 (sleep) X 20243 20243 20243 0 -1": true,
		"20250 (sleep) S 20243 20243 20243 0 -1": false,
		"20243 (a) b) R 1 20243 20243 0 -1":      false,
		"20243 (Z) X) S 1 20243 20243 0 -1":      false,
	} {
		if endedState(stat) != ended {
			t.Errorf("%q: ended is %v", stat, !ended)
		}
	}
}

func TestMCPStdioKillsWholeProcessGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	_, err, conn := runHelper(t, "spawn", "legacy", 600*time.Millisecond, "EZ_MCP_PIDFILE="+pidFile)
	if err == nil {
		t.Fatal("spawn helper never answers")
	}
	raw, readErr := os.ReadFile(pidFile)
	if readErr != nil {
		t.Fatal(readErr)
	}
	child, _ := strconv.Atoi(string(raw))
	deadline := time.Now().Add(3 * time.Second)
	// The kill reaches the group at once, but each process ends on its own:
	// either may be seen gone first.
	gone := func() bool { return processGone(child) && processGone(conn.pgid) }
	// An end is not taken back, so the look that saw both ended decides.
	ended := gone()
	for !ended && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		ended = gone()
	}
	if !ended {
		t.Fatalf("process group survived: leader %d child %d", conn.pgid, child)
	}
}

// streamableFixture is a legacy Streamable HTTP server that answers tools/list over SSE.
func streamableFixture(t *testing.T, seen *[]http.Header) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*seen = append(*seen, r.Header.Clone())
		if r.Header.Get("Authorization") != "Bearer secret-header-value" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Cursor string `json:"cursor"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&msg)
		if r.Header.Get("Mcp-Method") != "" {
			// A legacy server rejects modern requests without a JSON-RPC body.
			http.Error(w, "unsupported", http.StatusBadRequest)
			return
		}
		switch msg.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "session-1")
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"http-fixture"}}}`, msg.ID)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			if r.Header.Get("Mcp-Session-Id") != "session-1" || r.Header.Get("MCP-Protocol-Version") != "2025-06-18" {
				http.Error(w, "missing session", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "id: 1\ndata:\n\n")
			fmt.Fprint(w, "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\"}\n\n")
			if msg.Params.Cursor == "" {
				fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"tools\":[{\"name\":\"remote_one\"}],\"nextCursor\":\"c2\"}}\n\n", msg.ID)
			} else {
				fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\n", msg.ID)
				fmt.Fprint(w, "data: \"result\":{\"tools\":[{\"name\":\"remote_two\",\"annotations\":{\"title\":\"Two\"}}]}}\n\n")
			}
		default:
			http.Error(w, "bad", http.StatusBadRequest)
		}
	}))
}

func TestMCPStreamableHTTPLegacySession(t *testing.T) {
	var seen []http.Header
	server := streamableFixture(t, &seen)
	defer server.Close()
	cfg := Config{ID: "p", Protocol: "v2", Profile: t.TempDir()}
	entry := map[string]any{"type": "remote", "url": server.URL + "/mcp", "headers": map[string]any{"Authorization": "Bearer secret-header-value"}}
	list, err := probeMCPTools(context.Background(), cfg, entry)
	if err != nil {
		t.Fatal(err)
	}
	if toolNames(list) != "remote_one,remote_two" || list.Tools[1].Title != "Two" || list.ProtocolVersion != "2025-06-18" {
		t.Fatalf("unexpected list: %+v", list)
	}
	if last := seen[len(seen)-1]; last.Get("Mcp-Session-Id") != "session-1" {
		t.Fatalf("session was not terminated with DELETE: %v", last)
	}
	entry["headers"] = map[string]any{"Authorization": "Bearer wrong"}
	if _, err := probeMCPTools(context.Background(), cfg, entry); !errors.Is(err, errMCPNeedsAuth) {
		t.Fatalf("401 must report needs-auth: %v", err)
	}
	if _, err := probeMCPTools(context.Background(), cfg, map[string]any{"type": "remote", "url": server.URL, "oauth": map[string]any{"client_id": "x"}}); !errors.Is(err, errMCPNeedsAuth) {
		t.Fatalf("OAuth servers are not probed: %v", err)
	}
}

func TestMCPStreamableHTTPDoesNotLeakHeadersAcrossRedirects(t *testing.T) {
	leaked := make(chan string, 4)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked <- r.Header.Get("X-Api-Key")
	}))
	defer other.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/mcp", http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	cfg := Config{ID: "p", Protocol: "v2", Profile: t.TempDir()}
	_, err := probeMCPTools(context.Background(), cfg, map[string]any{"type": "remote", "url": redirect.URL, "headers": map[string]any{"X-Api-Key": "secret-key-value"}})
	if err == nil || !strings.Contains(mcpErrorText(err, nil), "리디렉션") {
		t.Fatalf("cross-host redirect must be refused: %v", err)
	}
	select {
	case value := <-leaked:
		t.Fatalf("redirect target received a request (header %q)", value)
	default:
	}
}

func TestMCPProbeEnvironmentIsAllowListed(t *testing.T) {
	t.Setenv("EZ_SECRET_DAEMON_VALUE", "do-not-pass")
	t.Setenv("ANTHROPIC_API_KEY", "allowed-only-when-listed")
	cfg := Config{ID: "p", Protocol: "v2", Profile: "/profile"}
	env, err := mcpProbeEnvironment(cfg)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "do-not-pass") || strings.Contains(joined, "allowed-only-when-listed") || !strings.Contains(joined, "HOME=/profile/home") {
		t.Fatalf("unexpected child environment: %s", joined)
	}
	cfg.AllowEnv = []string{"ANTHROPIC_API_KEY"}
	env, _ = mcpProbeEnvironment(cfg)
	if !strings.Contains(strings.Join(env, "\n"), "ANTHROPIC_API_KEY=allowed-only-when-listed") {
		t.Fatal("an allow-listed variable must pass")
	}
	if got := expandEnvReferences("Bearer {env:ANTHROPIC_API_KEY}{env:MISSING}", env); got != "Bearer allowed-only-when-listed" {
		t.Fatalf("env reference: %q", got)
	}
}
