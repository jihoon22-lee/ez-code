package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ez-code/internal/tasks"
)

type bridgeFixture struct {
	surfaceFixture
	*toolBridge
	stop context.CancelFunc
}

func startBridgeFixture(t *testing.T) bridgeFixture {
	t.Helper()
	f := bridgeFixture{surfaceFixture: createSurfaceFixture(t, "v2")}
	ctx, stop := context.WithCancel(t.Context())
	t.Cleanup(stop)
	f.stop = stop
	var err error
	if f.toolBridge, err = f.b.startMCPBridge(ctx, f.p); err != nil {
		t.Fatal(err)
	}
	f.secret = f.key("ses_owner", "")
	return f
}

// send makes a request as the client of ses_owner would. Pairs of headers
// change it; an empty value takes one away.
func (f bridgeFixture) send(ctx context.Context, method, body string, headers ...string) (int, string) {
	req, err := http.NewRequestWithContext(ctx, method, f.url, strings.NewReader(body))
	if err != nil {
		return 0, err.Error()
	}
	base := []string{"Authorization", "Bearer " + f.secret, "Content-Type", "application/json",
		"Accept", "application/json, text/event-stream"}
	headers = append(base, headers...)
	for i := 0; i < len(headers); i += 2 {
		switch name, value := headers[i], headers[i+1]; {
		case value == "":
			req.Header.Del(name)
		case name == "Host":
			req.Host = value
		default:
			req.Header.Set(name, value)
		}
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}

func bridgeCall(tool, args, meta string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s%s}}`, tool, args, meta)
}

const (
	bridgeTable  = `{"session_id":"ses_owner","document":{"kind":"table","title":"T","fallback":"One row.","columns":["A"],"rows":[["1"]]}}`
	bridgeForm   = `{"session_id":"ses_owner","document":{"kind":"form","title":"Pick","fallback":"Reply in text.","fields":[{"id":"choice","label":"A choice"}]}}`
	bridgeRemove = `{"session_id":"ses_owner","scope":"workspace","slot":"nothing"}`
)

func TestMCPBridgeAnswersAsTheProtocolSays(t *testing.T) {
	f := startBridgeFixture(t)
	initialize := func(version string) string {
		return `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` + version + `","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	}
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	for _, tc := range []struct {
		name, method, body string
		headers            []string
		code               int
		want               string
	}{
		{"initialize 2024-11-05", "POST", initialize("2024-11-05"), nil, 200, `"protocolVersion":"2024-11-05"`},
		{"initialize 2025-03-26", "POST", initialize("2025-03-26"), nil, 200, `"protocolVersion":"2025-03-26"`},
		{"initialize 2025-06-18", "POST", initialize("2025-06-18"), nil, 200, `"protocolVersion":"2025-06-18"`},
		{"initialize 2025-11-25", "POST", initialize("2025-11-25"), nil, 200, `"protocolVersion":"2025-11-25"`},
		{"initialize with a version of the future", "POST", initialize("2999-01-01"), nil, 200, `"protocolVersion":"2025-11-25"`},
		{"product version", "POST", initialize("2025-06-18"), nil, 200, `"serverInfo":{"name":"ez-code-surface","version":"` + productVersion + `"}`},
		{"only tools are offered", "POST", initialize("2025-06-18"), nil, 200, `"capabilities":{"tools":{}}`},
		{"initialized", "POST", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil, 202, ""},
		{"ping", "POST", ping, nil, 200, `"result":{}`},
		{"no Accept header", "POST", ping, []string{"Accept", ""}, 200, `"result":{}`},
		{"batch", "POST", "[" + ping + "]", nil, 200, `[{"jsonrpc":"2.0","id":1,"result":{}}]`},
		{"batch in a version without batches", "POST", "[" + ping + "]", []string{"MCP-Protocol-Version", "2025-06-18"}, 400, ""},
		{"unsupported version", "POST", ping, []string{"MCP-Protocol-Version", "1999-01-01"}, 400, ""},
		{"unknown method", "POST", `{"jsonrpc":"2.0","id":1,"method":"no/such"}`, nil, 400, ""},
		{"not JSON", "POST", "hello", nil, 400, ""},
		{"stream", "GET", "", []string{"Accept", "text/event-stream"}, 405, ""},
		{"end of session", "DELETE", "", nil, 405, ""},
		{"too large", "POST", bridgeCall("ez_surface", `{"x":"`+strings.Repeat("a", surfaceNativeLimit+8192)+`"}`, ""), nil, 413, ""},
		{"no token", "POST", ping, []string{"Authorization", ""}, 401, ""},
		{"wrong token", "POST", ping, []string{"Authorization", "Bearer x"}, 401, ""},
		{"wrong token goes before anything else", "POST", "hello", []string{"Authorization", "Bearer x", "Host", "evil.example"}, 401, ""},
		{"rebound host name", "POST", ping, []string{"Host", "evil.example"}, 403, ""},
		{"page of another origin", "POST", ping, []string{"Origin", "http://evil.example"}, 403, ""},

		{"table", "POST", bridgeCall("ez_surface", bridgeTable, ""), nil, 200, `"content":[{"type":"text","text":"One row."}]`},
		{"unknown tool", "POST", bridgeCall("no_such", "{}", ""), nil, 200, `"code":-32602`},
		{"unknown argument", "POST", bridgeCall("ez_surface", strings.Replace(bridgeTable, "{", `{"x":1,`, 1), ""), nil, 200, `"isError":true`},
		{"argument given twice", "POST", bridgeCall("ez_surface", strings.Replace(bridgeTable, "{", `{"session_id":"ses_owner",`, 1), ""), nil, 200, `"text":"invalid ez_surface arguments"`},
		{"arguments too deep", "POST", bridgeCall("ez_surface", strings.Replace(bridgeTable, `[["1"]]`, strings.Repeat("[", 60)+strings.Repeat("]", 60), 1), ""), nil, 200, `"text":"invalid ez_surface arguments"`},
		{"another session", "POST", bridgeCall("ez_surface", strings.Replace(bridgeTable, "ses_owner", "ses_other", 1), ""), nil, 200, `"text":"cross-session surface access denied"`},
		{"no session named", "POST", bridgeCall("ez_surface_remove", strings.Replace(bridgeRemove, `"session_id":"ses_owner",`, "", 1), ""), nil, 200, `"content":[{"type":"text","text":`},
		{"key of another session", "POST", bridgeCall("ez_surface", bridgeTable, ""), []string{"Authorization", "Bearer " + f.key("ses_other", "")}, 200, `"text":"cross-session surface access denied"`},
		{"key for another folder", "POST", bridgeCall("ez_surface", bridgeTable, ""), []string{"Authorization", "Bearer " + f.key("ses_owner", "/elsewhere")}, 200, `"text":"cross-workspace surface access denied"`},
	} {
		code, body := f.send(t.Context(), tc.method, tc.body, tc.headers...)
		if code != tc.code || !strings.Contains(body, tc.want) {
			t.Errorf("%s: %d %s", tc.name, code, body)
		}
	}
}

// A CLI gets the key of a new session before it says which ID the session has.
func TestMCPBridgeKeyOfASessionNotNamedYet(t *testing.T) {
	f := startBridgeFixture(t)
	key := f.key("", "")
	ask := func(body string) string {
		t.Helper()
		_, answer := f.send(t.Context(), "POST", body, "Authorization", "Bearer "+key)
		return answer
	}
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if got := ask(list); !strings.Contains(got, `"name":"ez_surface_remove"`) {
		t.Fatalf("the tools are not listed: %s", got)
	}
	remove := strings.Replace(bridgeRemove, `"session_id":"ses_owner",`, "", 1)
	for _, args := range []string{bridgeRemove, remove} {
		if got := ask(bridgeCall("ez_surface_remove", args, "")); !strings.Contains(got, `"isError":true`) {
			t.Fatalf("a key of no session ran a tool: %s", got)
		}
	}
	f.bind(key, "ses_owner")
	f.bind(key, "ses_other")
	for _, args := range []string{bridgeRemove, remove} {
		if got := ask(bridgeCall("ez_surface_remove", args, "")); strings.Contains(got, `"isError":true`) || !strings.Contains(got, `"result"`) {
			t.Fatalf("the session's key ran no tool: %s", got)
		}
	}
	f.forget(key)
	if got := ask(list); !strings.Contains(got, "unauthorized") {
		t.Fatalf("a key of a closed session still answers: %s", got)
	}
	var none *toolBridge
	none.bind(key, "ses_owner")
	none.forget(key)
}

// The user can turn the guide off for one session. Pi asks with its key, as it
// tells its extension nothing of the session.
func TestMCPBridgeGuideIsThatOfTheSession(t *testing.T) {
	f := startBridgeFixture(t)
	f.url = strings.TrimSuffix(f.url, "/mcp") + "/ui-guide"
	mux := http.NewServeMux()
	f.b.guide.routes(mux)
	off := httptest.NewRequest(http.MethodPut, "/api/ui-guide", strings.NewReader(`{"sessionKey":"`+f.p.ID+`~ses_owner","enabled":false}`))
	mux.ServeHTTP(httptest.NewRecorder(), off)
	for session, want := range map[string]string{"ses_owner": `"enabled":false`, "ses_other": `"enabled":true`, "": `"enabled":true`} {
		if code, body := f.send(t.Context(), "GET", "", "Authorization", "Bearer "+f.key(session, "")); code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("guide of %q: %d %s", session, code, body)
		}
	}
	if code, _ := f.send(t.Context(), "GET", "", "Authorization", "Bearer "+token()); code != http.StatusUnauthorized {
		t.Errorf("a stranger reads the guide: %d", code)
	}
}

type bridgeClient struct{ secret string }

func (c bridgeClient) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+c.secret)
	return http.DefaultTransport.RoundTrip(r)
}

func TestMCPBridgeServesTheSDKClient(t *testing.T) {
	f := startBridgeFixture(t)
	connect := func(version string) *mcp.ClientSession {
		t.Helper()
		session, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(t.Context(),
			&mcp.StreamableClientTransport{Endpoint: f.url, HTTPClient: &http.Client{Transport: bridgeClient{f.secret}}},
			&mcp.ClientSessionOptions{ProtocolVersion: version})
		if err != nil {
			t.Fatalf("%s: %v", version, err)
		}
		t.Cleanup(func() { session.Close() })
		return session
	}
	for _, version := range mcp.SupportedProtocolVersions() {
		session := connect(version)
		if got := session.InitializeResult(); got.ProtocolVersion != version || got.Instructions != richUIGuideText {
			t.Fatalf("%s: connected with %+v", version, got)
		}
		list, err := session.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatalf("%s: %v", version, err)
		}
		// Models read these: they reach the client as they were written, by name.
		var got, want any
		tools := append(mcpSurfaceToolDefs(), mcpProjectTools()...)
		slices.SortFunc(tools, func(a, b bridgeTool) int { return strings.Compare(a.Name, b.Name) })
		_ = json.Unmarshal(surfaceJSON(list.Tools), &got)
		_ = json.Unmarshal(surfaceJSON(tools), &want)
		if len(list.Tools) != 2+len(tasks.Tools()) || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: tools = %s", version, surfaceJSON(got))
		}
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "ez_surface_remove",
			Arguments: obj{"session_id": "ses_owner", "message_id": "msg-" + version, "scope": "workspace", "slot": "nothing"}})
		if err != nil || result.IsError || len(result.Content) != 1 {
			t.Fatalf("%s: remove = %+v %v", version, result, err)
		}
		result, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "ez_surface", Arguments: obj{"session_id": "ses_other"}})
		if err != nil || !result.IsError {
			t.Fatalf("%s: another session = %+v %v", version, result, err)
		}
	}
	f.b.guide.mu.Lock()
	f.b.guide.enabled = false
	f.b.guide.mu.Unlock()
	if got := connect("").InitializeResult(); got.Instructions != "" {
		t.Fatalf("the guide is off, but a client got %q", got.Instructions)
	}
}

func TestMCPBridgeFormWaitsForItsAnswer(t *testing.T) {
	// The protocol of 2026-07-28 names itself in every request.
	modern := `,"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"t","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}}`
	for _, protocol := range []struct {
		version, meta string
		headers       []string
	}{
		{"2025-06-18", "", []string{"MCP-Protocol-Version", "2025-06-18"}},
		{"2026-07-28", modern, []string{"MCP-Protocol-Version", "2026-07-28", "Mcp-Method", "tools/call", "Mcp-Name", "ez_surface"}},
	} {
		type answer struct {
			code int
			body string
		}
		ask := func(t *testing.T, f bridgeFixture) (chan answer, context.CancelFunc) {
			t.Helper()
			ctx, leave := context.WithCancel(t.Context())
			t.Cleanup(leave)
			done := make(chan answer, 1)
			go func() {
				code, body := f.send(ctx, "POST", bridgeCall("ez_surface", bridgeForm, protocol.meta), protocol.headers...)
				done <- answer{code, body}
			}()
			waitSurface(t, func() bool { return f.b.hasPending("", "") })
			return done, leave
		}
		t.Run(protocol.version+" answered", func(t *testing.T) {
			f := startBridgeFixture(t)
			done, _ := ask(t, f)
			form := surfaceList(t, f.browser("ses_owner", "", "GET", nil))[0]
			if code := f.browser("ses_owner", "/"+form.ID+"/answer", "POST", surfaceAnswer{Action: "submit", Version: form.Version, Values: map[string]string{"choice": "the second"}}).Code; code != 204 {
				t.Fatalf("answer: %d", code)
			}
			if got := <-done; got.code != 200 || !strings.Contains(got.body, `{\"answers\":{\"choice\":\"the second\"}}`) {
				t.Fatalf("result = %+v", got)
			}
		})
		for name, end := range map[string]func(bridgeFixture, context.CancelFunc){
			"client gone":    func(_ bridgeFixture, leave context.CancelFunc) { leave() },
			"Provider ended": func(f bridgeFixture, _ context.CancelFunc) { close(f.p.exited) },
			"Daemon stopped": func(f bridgeFixture, _ context.CancelFunc) { f.stop() },
		} {
			t.Run(protocol.version+" "+name, func(t *testing.T) {
				f := startBridgeFixture(t)
				done, leave := ask(t, f)
				end(f, leave)
				<-done
				waitSurface(t, func() bool { return !f.b.hasPending("", "") })
			})
		}
	}
}

func TestMCPBridgeRunsTwelveCallsAtOnce(t *testing.T) {
	f := startBridgeFixture(t)
	answers := make(chan string, 13)
	// Every call that got in needs the state.
	f.s.mu.Lock()
	for range 13 {
		go func() {
			_, body := f.send(t.Context(), "POST", bridgeCall("ez_surface_remove", bridgeRemove, ""))
			answers <- body
		}()
	}
	var refused string
	select {
	case refused = <-answers:
	case <-time.After(5 * time.Second):
	}
	f.s.mu.Unlock()
	if !strings.Contains(refused, `"error":{"code":-32000,"message":"surface request limit reached"}`) {
		t.Fatalf("the thirteenth call = %q", refused)
	}
	for range 12 {
		if body := <-answers; strings.Contains(body, "-32000") {
			t.Fatalf("a call within the limit = %s", body)
		}
	}
	if _, body := f.send(t.Context(), "POST", bridgeCall("ez_surface_remove", bridgeRemove, "")); strings.Contains(body, "-32000") {
		t.Fatalf("the calls are over, but %s", body)
	}
}

func TestAPanicInAnMCPToolEndsTheDaemon(t *testing.T) {
	exits, crash := recordExits(t)
	f := createSurfaceFixture(t, "v2")
	f.b.state = nil // every tool needs it
	bridge := bridgeFixture{surfaceFixture: f}
	var err error
	if bridge.toolBridge, err = f.b.startMCPBridge(t.Context(), f.p); err != nil {
		t.Fatal(err)
	}
	bridge.secret = bridge.key("ses_owner", "")
	_, _ = bridge.send(t.Context(), "POST", bridgeCall("ez_surface", bridgeTable, ""))
	select {
	case code := <-exits:
		if code != exitHandlerPanic {
			t.Fatalf("exit code %d, want %d", code, exitHandlerPanic)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the Daemon went on after a panic in a tool")
	}
	if got := crash(); !strings.Contains(got, "mcp tool ez_surface") {
		t.Fatalf("crash record: %s", got)
	}
}
