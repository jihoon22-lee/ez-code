package ade

import (
	"bytes"
	"encoding/json"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

type a2aFixture struct {
	t     *testing.T
	root  string
	reg   *projectRegistry
	s     *State
	mux   *http.ServeMux
	alpha Project // two Workspaces: a Git repository and its linked worktree
	beta  Project
}

func newA2AFixture(t *testing.T) *a2aFixture {
	t.Helper()
	root := t.TempDir()
	main, linked := lifecycleWorktrees(t, root)
	plain := lifecycleDirectory(t, filepath.Join(root, "beta"))
	reg, _, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.db.Close() })
	for _, item := range [][2]string{{"alpha", main}, {"alpha-linked", linked}, {"beta", plain}} {
		if _, err := reg.register(item[0], item[1], ""); err != nil {
			t.Fatal(item[0], err)
		}
	}
	f := &a2aFixture{t: t, root: root, reg: reg, s: newState(), mux: http.NewServeMux()}
	f.s.registry = reg
	projects, err := listProjects(reg.db, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range projects {
		f.s.projects[p.ID] = p
		switch p.ID {
		case "alpha":
			f.alpha = p
		case "beta":
			f.beta = p
		}
	}
	if len(f.alpha.Workspaces) != 2 || len(f.beta.Workspaces) != 1 {
		t.Fatalf("fixture projects %+v", projects)
	}
	f.s.a2aRoutes(f.mux)
	f.mux.HandleFunc("DELETE /api/projects/{project}", f.s.unregister)
	return f
}

func (f *a2aFixture) do(method, path string, body []byte, header map[string]string) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	for k, v := range header {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	return w
}

func (f *a2aFixture) enable(project string) string {
	f.t.Helper()
	w := f.do("POST", "/ipc/a2a/"+project, nil, nil)
	if w.Code != 200 {
		f.t.Fatalf("enable %s: %d %s", project, w.Code, w.Body)
	}
	var out struct{ Token, Project, Path string }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		f.t.Fatal(err)
	}
	if out.Project != project || out.Path != "/a2a/"+project {
		f.t.Fatalf("enable answered %s", w.Body)
	}
	return out.Token
}

func (f *a2aFixture) rpc(project, token string, request any) (*httptest.ResponseRecorder, map[string]any) {
	f.t.Helper()
	body, ok := request.([]byte)
	if !ok {
		body, _ = json.Marshal(request)
	}
	w := f.do("POST", "/a2a/"+project, body, map[string]string{"Authorization": "Bearer " + token, "A2A-Version": "1.0", "Content-Type": "application/json"})
	var out map[string]any
	if w.Code == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			f.t.Fatalf("%s: %v", w.Body, err)
		}
		if w.Header().Get("Content-Type") != "application/json" {
			f.t.Fatalf("Content-Type %q", w.Header().Get("Content-Type"))
		}
	}
	return w, out
}

func call(method string, params any) map[string]any {
	request := map[string]any{"jsonrpc": "2.0", "id": 7, "method": method}
	if params != nil {
		request["params"] = params
	}
	return request
}

func rpcCode(out map[string]any) int {
	e, _ := out["error"].(map[string]any)
	n, _ := e["code"].(float64)
	return int(n)
}

func (f *a2aFixture) session(project Project, workspace int, native string, updated int64, change func(*Session)) Session {
	row := Session{Key: "v2~" + native, Native: native, Provider: "v2", Project: project.ID, Workspace: project.Workspaces[workspace].ID,
		Title: "제목 " + native, Status: "idle", Updated: updated, Attention: Attention{Known: true}}
	if change != nil {
		change(&row)
	}
	f.s.sessions[row.Key] = row
	return row
}

var a2aTokenShape = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

func TestA2ATokenIsStoredOnlyAsItsHashAndRotates(t *testing.T) {
	f := newA2AFixture(t)
	first := f.enable("alpha")
	if !a2aTokenShape.MatchString(first) {
		t.Fatalf("token %q is not 32 bytes of unpadded base64url", first)
	}
	var stored string
	var created int64
	if err := f.reg.db.QueryRow(`SELECT token_hash, created FROM a2a_tokens WHERE project='alpha'`).Scan(&stored, &created); err != nil {
		t.Fatal(err)
	}
	if stored != a2aTokenHash(first) || created <= 0 {
		t.Fatalf("stored %q, want the SHA-256 of the token", stored)
	}
	f.reg.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	for _, name := range []string{"projects.sqlite", "projects.sqlite-wal"} {
		if raw, err := os.ReadFile(filepath.Join(f.root, name)); err == nil && bytes.Contains(raw, []byte(first)) {
			t.Fatalf("%s holds the token itself", name)
		}
	}
	card := func(token string) int {
		return f.do("GET", "/a2a/alpha/.well-known/agent-card.json", nil, map[string]string{"Authorization": "Bearer " + token}).Code
	}
	if card(first) != 200 {
		t.Fatal("the issued token was refused")
	}
	// Enabling again rotates: the old token stops at once.
	second := f.enable("alpha")
	if second == first || card(first) != 401 || card(second) != 200 {
		t.Fatal("rotation did not replace the token")
	}
	var rows int
	f.reg.db.QueryRow(`SELECT count(*) FROM a2a_tokens`).Scan(&rows)
	if rows != 1 {
		t.Fatalf("%d rows after rotation", rows)
	}
	// Status lists the Project and never a token or its hash.
	w := f.do("GET", "/ipc/a2a", nil, nil)
	if w.Code != 200 || strings.Contains(w.Body.String(), second) || strings.Contains(w.Body.String(), a2aTokenHash(second)) {
		t.Fatalf("status %d %s", w.Code, w.Body)
	}
	var status struct {
		Projects []struct {
			ID, Name string
			Created  int64
		}
	}
	json.Unmarshal(w.Body.Bytes(), &status)
	if len(status.Projects) != 1 || status.Projects[0].ID != "alpha" || status.Projects[0].Name != f.alpha.Name || status.Projects[0].Created <= 0 {
		t.Fatalf("status %s", w.Body)
	}
	// Disable, twice: the second is no error for a registered Project.
	for range 2 {
		if w := f.do("DELETE", "/ipc/a2a/alpha", nil, nil); w.Code != 204 {
			t.Fatalf("disable %d %s", w.Code, w.Body)
		}
	}
	if card(second) != 401 {
		t.Fatal("a disabled Project still answered")
	}
	if w := f.do("GET", "/ipc/a2a", nil, nil); !strings.Contains(w.Body.String(), `"projects":[]`) {
		t.Fatalf("status after disable %s", w.Body)
	}
	// An unknown Project is a clear error, and leaves no row.
	for _, method := range []string{"POST", "DELETE"} {
		if w := f.do(method, "/ipc/a2a/nobody", nil, nil); w.Code != 404 || !strings.Contains(w.Body.String(), "등록된 프로젝트") {
			t.Fatalf("%s unknown project: %d %s", method, w.Code, w.Body)
		}
	}
	f.reg.db.QueryRow(`SELECT count(*) FROM a2a_tokens`).Scan(&rows)
	if rows != 0 {
		t.Fatalf("%d rows left", rows)
	}
}

func TestA2AUnregisterRemovesTheTokenAndIsNotHeldBackByIt(t *testing.T) {
	f := newA2AFixture(t)
	token := f.enable("beta")
	f.enable("alpha")
	if w := f.do("DELETE", "/api/projects/beta", nil, nil); w.Code != 204 {
		t.Fatalf("unregister with an A2A token: %d %s", w.Code, w.Body)
	}
	var rows int
	f.reg.db.QueryRow(`SELECT count(*) FROM a2a_tokens WHERE project='beta'`).Scan(&rows)
	if rows != 0 {
		t.Fatal("the token row outlived its Project")
	}
	if w := f.do("GET", "/a2a/beta/.well-known/agent-card.json", nil, map[string]string{"Authorization": "Bearer " + token}); w.Code != 401 {
		t.Fatalf("unregistered Project answered %d", w.Code)
	}
	// A row left by a release that did not know the table (a rollback) is
	// ignored while it is there and removed when the Daemon starts.
	if _, err := f.reg.db.Exec(`INSERT INTO a2a_tokens VALUES('gone', ?, 1)`, a2aTokenHash("stale")); err != nil {
		t.Fatal(err)
	}
	if w := f.do("GET", "/ipc/a2a", nil, nil); strings.Contains(w.Body.String(), "gone") {
		t.Fatalf("status lists an unregistered Project: %s", w.Body)
	}
	if err := f.reg.db.Close(); err != nil {
		t.Fatal(err)
	}
	reg, _, err := openProjects(f.root, "")
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()
	var left []string
	list, _ := reg.db.Query(`SELECT project FROM a2a_tokens ORDER BY project`)
	for list.Next() {
		var id string
		list.Scan(&id)
		left = append(left, id)
	}
	list.Close()
	var version int
	reg.db.QueryRow("PRAGMA user_version").Scan(&version)
	if !slices.Equal(left, []string{"alpha"}) || version != 6 {
		t.Fatalf("rows after restart %v, user_version %d", left, version)
	}
}

func TestA2ARefusalsLookTheSame(t *testing.T) {
	f := newA2AFixture(t)
	alpha := f.enable("alpha")
	beta := f.enable("beta")
	// A row whose Project the Daemon no longer has.
	if _, err := f.reg.db.Exec(`INSERT INTO a2a_tokens VALUES('ghost', ?, 1)`, a2aTokenHash("ghost-token")); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, project, auth string
	}{
		{"no header", "alpha", ""},
		{"empty bearer", "alpha", "Bearer "},
		{"basic scheme", "alpha", "Basic " + alpha},
		{"wrong token", "alpha", "Bearer " + alpha + "x"},
		{"another Project's token", "alpha", "Bearer " + beta},
		{"unknown Project", "nobody", "Bearer " + alpha},
		{"unregistered Project with a row", "ghost", "Bearer ghost-token"},
		{"over-long token", "alpha", "Bearer " + strings.Repeat("a", 300)},
	}
	var reference string
	for _, tc := range cases {
		for _, request := range []struct{ method, path string }{
			{"GET", "/a2a/" + tc.project + "/.well-known/agent-card.json"},
			{"POST", "/a2a/" + tc.project},
		} {
			header := map[string]string{"A2A-Version": "1.0"}
			if tc.auth != "" {
				header["Authorization"] = tc.auth
			}
			w := f.do(request.method, request.path, []byte(`{"jsonrpc":"2.0","id":1,"method":"ListTasks"}`), header)
			got := strconv.Itoa(w.Code) + "|" + w.Header().Get("WWW-Authenticate") + "|" + w.Header().Get("Content-Type") + "|" + w.Body.String()
			if reference == "" {
				reference = got
			}
			if w.Code != 401 || w.Header().Get("WWW-Authenticate") != `Bearer realm="ez-code-a2a"` || got != reference {
				t.Errorf("%s %s: %q, want %q", tc.name, request.method, got, reference)
			}
		}
	}
	// Disabling Project beta makes its token answer like the rest.
	f.do("DELETE", "/ipc/a2a/beta", nil, nil)
	w := f.do("GET", "/a2a/beta/.well-known/agent-card.json", nil, map[string]string{"Authorization": "Bearer " + beta})
	if got := strconv.Itoa(w.Code) + "|" + w.Header().Get("WWW-Authenticate") + "|" + w.Header().Get("Content-Type") + "|" + w.Body.String(); got != reference {
		t.Fatalf("disabled Project: %q", got)
	}
}

func TestA2AThrottlesFailedAttemptsPerProjectPath(t *testing.T) {
	f := newA2AFixture(t)
	token := f.enable("alpha")
	now := time.Date(2026, 12, 11, 10, 0, 15, 0, time.UTC)
	f.s.a2a.throttle.now = func() time.Time { return now }
	card := func(project, token string) *httptest.ResponseRecorder {
		return f.do("GET", "/a2a/"+project+"/.well-known/agent-card.json", nil, map[string]string{"Authorization": "Bearer " + token})
	}
	for i := range a2aFailureLimit {
		if w := card("alpha", "wrong"); w.Code != 401 {
			t.Fatalf("attempt %d: %d", i+1, w.Code)
		}
	}
	w := card("alpha", "wrong")
	if w.Code != 429 || w.Header().Get("Retry-After") != "45" || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("21st attempt: %d Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}
	// The right token still passes, on both routes: a guesser gains nothing
	// from a 256-bit token, and refusing it would let anyone who reaches the
	// path lock the real client out.
	if card("alpha", token).Code != 200 {
		t.Fatal("the right token was refused on a throttled path")
	}
	if w, _ := f.rpc("alpha", token, call("ListTasks", nil)); w.Code != 200 {
		t.Fatalf("JSON-RPC with the right token on a throttled path: %d", w.Code)
	}
	// A request without a token is refused before the database is read, and
	// the JSON-RPC route shares the count.
	if w := f.do("GET", "/a2a/alpha/.well-known/agent-card.json", nil, nil); w.Code != 429 {
		t.Fatalf("no token on a throttled path: %d", w.Code)
	}
	if w, _ := f.rpc("alpha", "wrong", call("ListTasks", nil)); w.Code != 429 {
		t.Fatalf("JSON-RPC with a wrong token on a throttled path: %d", w.Code)
	}
	// Another path is counted on its own, and an unknown Project is throttled
	// the same way, so a 429 does not tell that a Project exists.
	if card("beta", "wrong").Code != 401 {
		t.Fatal("another Project was throttled with alpha")
	}
	for range a2aFailureLimit - 1 {
		card("nobody", "wrong")
	}
	if card("nobody", "wrong").Code != 401 || card("nobody", "wrong").Code != 429 {
		t.Fatal("an unknown Project path was not throttled like a known one")
	}
	// The next minute starts over.
	now = now.Add(45 * time.Second)
	if card("alpha", token).Code != 200 {
		t.Fatal("the path stayed refused into the next minute")
	}
	// With too many paths tracked, earlier minutes are dropped first and new
	// paths then share one bucket.
	th := newA2AThrottle(func() time.Time { return now })
	for i := range a2aThrottleKeys {
		th.fail("p" + strconv.Itoa(i))
	}
	for range a2aFailureLimit {
		th.fail("spray-a")
	}
	if _, blocked := th.blocked("spray-b"); !blocked || len(th.windows) != a2aThrottleKeys+1 {
		t.Fatalf("overflow bucket: blocked %v, %d keys", blocked, len(th.windows))
	}
	now = now.Add(time.Minute)
	th.fail("fresh")
	if len(th.windows) != 1 {
		t.Fatalf("stale windows kept: %d", len(th.windows))
	}
}

func TestA2ABodyIsLimitedAfterAuthentication(t *testing.T) {
	f := newA2AFixture(t)
	token := f.enable("alpha")
	big := []byte(`{"jsonrpc":"2.0","id":1,"method":"ListTasks","params":{"contextId":"` + strings.Repeat("x", a2aBodyLimit) + `"}}`)
	if w, _ := f.rpc("alpha", token, big); w.Code != 413 || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("over 64 KiB: %d", w.Code)
	}
	if w, _ := f.rpc("alpha", "wrong", big); w.Code != 401 {
		t.Fatalf("an unauthenticated large body: %d", w.Code)
	}
	fits := []byte(`{"jsonrpc":"2.0","id":1,"method":"ListTasks","params":{"contextId":"` + strings.Repeat("x", a2aBodyLimit-200) + `"}}`)
	if w, out := f.rpc("alpha", token, fits); w.Code != 200 || out["result"] == nil {
		t.Fatalf("a body under the limit: %d %v", w.Code, out)
	}
}

func TestA2AAgentCardShape(t *testing.T) {
	f := newA2AFixture(t)
	token := f.enable("alpha")
	f.s.a2a.version = "v0.8.0"
	w := f.do("GET", "/a2a/alpha/.well-known/agent-card.json", nil, map[string]string{
		"Authorization": "Bearer " + token, "X-Forwarded-Proto": "https", "X-Forwarded-Host": "ez.example.ts.net",
	})
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("card %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	t.Logf("agent card: %s", w.Body)
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	json.Unmarshal([]byte(`{
		"name": "ez-code · `+f.alpha.Name+`",
		"description": "Read-only and experimental: lists this ez-code project's sessions as tasks with their state, the time they entered it, title and provider. It accepts no messages.",
		"version": "v0.8.0",
		"supportedInterfaces": [{"url": "https://ez.example.ts.net/a2a/alpha", "protocolBinding": "JSONRPC", "protocolVersion": "1.0"}],
		"capabilities": {"streaming": false, "pushNotifications": false, "extendedAgentCard": false},
		"defaultInputModes": ["application/json"],
		"defaultOutputModes": ["application/json"],
		"skills": [{"id": "session-status", "name": "Session status",
			"description": "Use ListTasks and GetTask to see each session of this project as a task: working, input required, completed, failed or canceled, with the time it entered that state, its title and provider. Message text, files and history are never returned.",
			"tags": ["sessions", "status", "read-only"]}],
		"securitySchemes": {"bearer": {"httpAuthSecurityScheme": {"scheme": "Bearer", "bearerFormat": "opaque"}}},
		"securityRequirements": [{"schemes": {"bearer": {"list": []}}}]
	}`), &want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("card\n%s\nwant\n%v", w.Body, want)
	}
	for _, field := range []string{"name", "description", "supportedInterfaces", "version", "capabilities", "defaultInputModes", "defaultOutputModes", "skills"} {
		if _, ok := got[field]; !ok {
			t.Errorf("required field %s missing", field)
		}
	}
	for _, field := range []string{"kind", "url", "protocolVersion", "preferredTransport"} {
		if _, ok := got[field]; ok {
			t.Errorf("0.3 field %s present", field)
		}
	}
	// Without forwarded headers (a direct socket call) the address is plain HTTP.
	w = f.do("GET", "/a2a/alpha/.well-known/agent-card.json", nil, map[string]string{"Authorization": "Bearer " + token, "X-Forwarded-Host": "evil/path"})
	if !strings.Contains(w.Body.String(), `"url":"http://example.com/a2a/alpha"`) {
		t.Fatalf("fallback address: %s", w.Body)
	}
}

func TestA2AJSONRPCEnvelopeAndErrors(t *testing.T) {
	f := newA2AFixture(t)
	token := f.enable("alpha")
	post := func(body string, header map[string]string) *httptest.ResponseRecorder {
		h := map[string]string{"Authorization": "Bearer " + token, "A2A-Version": "1.0"}
		for k, v := range header {
			h[k] = v
		}
		return f.do("POST", "/a2a/alpha", []byte(body), h)
	}
	for _, tc := range []struct {
		name, body string
		header     map[string]string
		code       int
		id         string
	}{
		{"parse error", `{"jsonrpc":`, nil, -32700, "null"},
		{"batch", `[{"jsonrpc":"2.0","id":1,"method":"ListTasks"}]`, nil, -32600, "null"},
		{"empty batch", `[]`, nil, -32600, "null"},
		{"not an object", `"ListTasks"`, nil, -32600, "null"},
		{"jsonrpc 1.0", `{"jsonrpc":"1.0","id":3,"method":"ListTasks"}`, nil, -32600, "3"},
		{"no method", `{"jsonrpc":"2.0","id":3}`, nil, -32600, "3"},
		{"object id", `{"jsonrpc":"2.0","id":{},"method":"ListTasks"}`, nil, -32600, "null"},
		{"scalar params", `{"jsonrpc":"2.0","id":3,"method":"ListTasks","params":5}`, nil, -32600, "3"},
		{"no A2A-Version means 0.3", `{"jsonrpc":"2.0","id":"a","method":"ListTasks"}`, map[string]string{"A2A-Version": ""}, -32009, `"a"`},
		{"A2A-Version 0.3", `{"jsonrpc":"2.0","id":"a","method":"ListTasks"}`, map[string]string{"A2A-Version": "0.3"}, -32009, `"a"`},
		{"A2A-Version 2.0", `{"jsonrpc":"2.0","id":"a","method":"ListTasks"}`, map[string]string{"A2A-Version": "2.0"}, -32009, `"a"`},
		{"SendMessage", `{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{}}}`, nil, -32004, "1"},
		{"CancelTask", `{"jsonrpc":"2.0","id":1,"method":"CancelTask","params":{"id":"x"}}`, nil, -32004, "1"},
		{"SendStreamingMessage", `{"jsonrpc":"2.0","id":1,"method":"SendStreamingMessage"}`, nil, -32004, "1"},
		{"SubscribeToTask", `{"jsonrpc":"2.0","id":1,"method":"SubscribeToTask"}`, nil, -32004, "1"},
		{"GetExtendedAgentCard", `{"jsonrpc":"2.0","id":1,"method":"GetExtendedAgentCard"}`, nil, -32004, "1"},
		{"CreateTaskPushNotificationConfig", `{"jsonrpc":"2.0","id":1,"method":"CreateTaskPushNotificationConfig"}`, nil, -32003, "1"},
		{"GetTaskPushNotificationConfig", `{"jsonrpc":"2.0","id":1,"method":"GetTaskPushNotificationConfig"}`, nil, -32003, "1"},
		{"ListTaskPushNotificationConfigs", `{"jsonrpc":"2.0","id":1,"method":"ListTaskPushNotificationConfigs"}`, nil, -32003, "1"},
		{"DeleteTaskPushNotificationConfig", `{"jsonrpc":"2.0","id":1,"method":"DeleteTaskPushNotificationConfig"}`, nil, -32003, "1"},
		{"0.3 method name", `{"jsonrpc":"2.0","id":1,"method":"tasks/list"}`, nil, -32601, "1"},
		{"unknown method", `{"jsonrpc":"2.0","id":1.5,"method":"DeleteEverything"}`, nil, -32601, "1.5"},
		{"array params", `{"jsonrpc":"2.0","id":1,"method":"ListTasks","params":[]}`, nil, -32602, "1"},
	} {
		w := post(tc.body, tc.header)
		var out struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Error   *a2aError       `json:"error"`
			Result  any             `json:"result"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Error == nil {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body)
			continue
		}
		if out.JSONRPC != "2.0" || string(out.ID) != tc.id || out.Error.Code != tc.code || out.Error.Message != a2aMessages[tc.code] || out.Result != nil {
			t.Errorf("%s: %s", tc.name, w.Body)
		}
		if tc.code == -32009 && tc.name == "no A2A-Version means 0.3" {
			t.Logf("error response: %s", w.Body)
		}
	}
	// A notification gets no answer, whatever it names.
	for _, body := range []string{
		`{"jsonrpc":"2.0","method":"ListTasks"}`,
		`{"jsonrpc":"2.0","method":"SendMessage","params":{"message":{}}}`,
	} {
		for _, version := range []string{"1.0", ""} {
			if w := post(body, map[string]string{"A2A-Version": version}); w.Code != 204 || w.Body.Len() != 0 {
				t.Errorf("notification %s: %d %q", body, w.Code, w.Body)
			}
		}
	}
	// A null id is a request.
	if w := post(`{"jsonrpc":"2.0","id":null,"method":"ListTasks"}`, nil); !strings.Contains(w.Body.String(), `"id":null,"result"`) {
		t.Errorf("null id: %s", w.Body)
	}
	// Other methods and paths are not routed.
	if w := f.do("PUT", "/a2a/alpha", nil, map[string]string{"Authorization": "Bearer " + token}); w.Code != 405 {
		t.Errorf("PUT: %d", w.Code)
	}
}

func TestA2AListTasksFiltersAndPages(t *testing.T) {
	f := newA2AFixture(t)
	token := f.enable("alpha")
	base := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC).UnixMilli()
	// Two ties in state time (a session first met takes its update time);
	// both Workspaces of alpha; one running.
	f.session(f.alpha, 0, "ses_a", base+5000, nil)
	f.session(f.alpha, 1, "ses_b", base+4000, func(r *Session) { r.Status = "busy" })
	f.session(f.alpha, 0, "ses_c", base+4000, func(r *Session) { r.Status = "failed" })
	f.session(f.alpha, 1, "ses_d", base+3000, func(r *Session) { r.Status = "interrupted" })
	f.session(f.alpha, 0, "ses_e", base+2000, func(r *Session) { r.Attention.Questions = 1; r.Status = "busy" })
	f.session(f.alpha, 0, "ses_f", base+2000, nil)
	f.session(f.alpha, 1, "ses_g", 0, nil)
	// Left out: archived, another Project, a Workspace that is not registered.
	f.session(f.alpha, 0, "ses_archived", base+9000, func(r *Session) { r.Archived = true })
	f.session(f.beta, 0, "ses_beta", base+9000, nil)
	f.session(f.alpha, 0, "ses_stray", base+9000, func(r *Session) { r.Workspace = "ws-detached" })
	order := []string{"v2~ses_a", "v2~ses_b", "v2~ses_c", "v2~ses_d", "v2~ses_e", "v2~ses_f", "v2~ses_g"}

	list := func(params map[string]any) (map[string]any, []string) {
		t.Helper()
		w, out := f.rpc("alpha", token, call("ListTasks", params))
		if w.Code != 200 {
			t.Fatalf("ListTasks %v: %d", params, w.Code)
		}
		result, _ := out["result"].(map[string]any)
		var keys []string
		if result != nil {
			for _, task := range result["tasks"].([]any) {
				keys = append(keys, task.(map[string]any)["id"].(string))
			}
		}
		return out, keys
	}
	out, keys := list(nil)
	result := out["result"].(map[string]any)
	if !slices.Equal(keys, order) || result["totalSize"] != float64(7) || result["pageSize"] != float64(50) || result["nextPageToken"] != "" {
		t.Fatalf("default page %v %v", keys, result)
	}
	raw, _ := json.Marshal(out)
	t.Logf("ListTasks response (pageSize 2): %s", func() []byte {
		w, _ := f.rpc("alpha", token, call("ListTasks", map[string]any{"pageSize": 2}))
		return w.Body.Bytes()
	}())
	if strings.Contains(string(raw), "history") || strings.Contains(string(raw), "artifacts") || strings.Contains(string(raw), "kind") {
		t.Fatalf("a task carries more than it should: %s", raw)
	}
	tasks := result["tasks"].([]any)
	first := tasks[0].(map[string]any)
	if !reflect.DeepEqual(first, map[string]any{
		"id": "v2~ses_a", "contextId": "v2~ses_a",
		"status":   map[string]any{"state": "TASK_STATE_COMPLETED", "timestamp": "2026-12-11T09:00:05.000Z"},
		"metadata": map[string]any{"title": "제목 ses_a", "provider": "v2"},
	}) {
		t.Fatalf("task %v", first)
	}
	if status := tasks[6].(map[string]any)["status"].(map[string]any); len(status) != 1 {
		t.Fatalf("a task that never said when it changed has a timestamp: %v", status)
	}
	states := map[string]string{}
	for _, task := range tasks {
		task := task.(map[string]any)
		states[task["id"].(string)] = task["status"].(map[string]any)["state"].(string)
	}
	if !reflect.DeepEqual(states, map[string]string{"v2~ses_a": "TASK_STATE_COMPLETED", "v2~ses_b": "TASK_STATE_WORKING", "v2~ses_c": "TASK_STATE_FAILED",
		"v2~ses_d": "TASK_STATE_CANCELED", "v2~ses_e": "TASK_STATE_INPUT_REQUIRED", "v2~ses_f": "TASK_STATE_COMPLETED", "v2~ses_g": "TASK_STATE_COMPLETED"}) {
		t.Fatalf("states %v", states)
	}

	// Paging walks the same order, across ties, without repeats.
	var walked []string
	token3 := ""
	for pages := 0; ; pages++ {
		params := map[string]any{"pageSize": 3}
		if token3 != "" {
			params["pageToken"] = token3
		}
		out, keys := list(params)
		result := out["result"].(map[string]any)
		if result["totalSize"] != float64(7) || result["pageSize"] != float64(3) || len(keys) > 3 {
			t.Fatalf("page %d: %v", pages, result)
		}
		walked = append(walked, keys...)
		token3 = result["nextPageToken"].(string)
		if token3 == "" {
			if pages != 2 {
				t.Fatalf("%d pages", pages+1)
			}
			break
		}
	}
	if !slices.Equal(walked, order) {
		t.Fatalf("paged %v", walked)
	}
	// A string pageSize is how ProtoJSON may write an int32.
	if _, keys := list(map[string]any{"pageSize": "1"}); !slices.Equal(keys, order[:1]) {
		t.Fatalf("string pageSize %v", keys)
	}

	// Filters, and totalSize counts what they kept.
	for _, tc := range []struct {
		params map[string]any
		want   []string
	}{
		{map[string]any{"status": "TASK_STATE_WORKING"}, []string{"v2~ses_b"}},
		{map[string]any{"status": 3}, []string{"v2~ses_a", "v2~ses_f", "v2~ses_g"}},
		{map[string]any{"status": "TASK_STATE_UNSPECIFIED"}, order},
		{map[string]any{"contextId": "v2~ses_d"}, []string{"v2~ses_d"}},
		{map[string]any{"contextId": "v2~ses_beta"}, nil},
		{map[string]any{"statusTimestampAfter": "2026-12-11T09:00:04Z"}, []string{"v2~ses_a", "v2~ses_b", "v2~ses_c"}},
		{map[string]any{"statusTimestampAfter": "2026-12-11T18:00:04.000+09:00", "status": "TASK_STATE_FAILED"}, []string{"v2~ses_c"}},
		{map[string]any{"historyLength": 0, "includeArtifacts": true, "tenant": ""}, order},
	} {
		out, keys := list(tc.params)
		result := out["result"].(map[string]any)
		if !slices.Equal(keys, tc.want) || result["totalSize"] != float64(len(tc.want)) {
			t.Errorf("%v: %v (total %v)", tc.params, keys, result["totalSize"])
		}
		if tasks, ok := result["tasks"].([]any); !ok || tasks == nil {
			t.Errorf("%v: tasks is not an array: %v", tc.params, result["tasks"])
		}
	}
	// Bounds and malformed values.
	for _, params := range []map[string]any{
		{"pageSize": 0}, {"pageSize": 101}, {"pageSize": -1}, {"pageSize": 1.5}, {"pageSize": "x"}, {"pageSize": true},
		{"pageToken": "not a token"}, {"pageToken": "bm9jb2xvbg"}, {"pageToken": 5},
		{"status": "working"}, {"status": 9}, {"status": true},
		{"statusTimestampAfter": "yesterday"}, {"statusTimestampAfter": "2026-12-11"},
		{"historyLength": -1}, {"includeArtifacts": "yes"}, {"contextId": 3},
	} {
		if out, _ := list(params); rpcCode(out) != -32602 {
			t.Errorf("%v: %v", params, out)
		}
	}
}

func TestA2AGetTaskStaysInsideItsProject(t *testing.T) {
	f := newA2AFixture(t)
	token := f.enable("alpha")
	f.session(f.alpha, 1, "ses_mine", 1000, func(r *Session) { r.Status = "running" })
	f.session(f.beta, 0, "ses_theirs", 2000, nil)
	f.session(f.alpha, 0, "ses_old", 3000, func(r *Session) { r.Archived = true })
	_, out := f.rpc("alpha", token, call("GetTask", map[string]any{"id": "v2~ses_mine", "historyLength": 5}))
	task, _ := out["result"].(map[string]any)
	if task["id"] != "v2~ses_mine" || task["status"].(map[string]any)["state"] != "TASK_STATE_WORKING" {
		t.Fatalf("own task %v", out)
	}
	errorOf := func(id string) map[string]any {
		_, out := f.rpc("alpha", token, call("GetTask", map[string]any{"id": id}))
		e, _ := out["error"].(map[string]any)
		if e == nil {
			t.Fatalf("GetTask %s: %v", id, out)
		}
		data := e["data"].([]any)[0].(map[string]any)
		metadata := data["metadata"].(map[string]any)
		if metadata["taskId"] != id {
			t.Fatalf("%v", e)
		}
		delete(metadata, "taskId")
		delete(metadata, "timestamp")
		return e
	}
	reference := errorOf("v2~ses_missing")
	if reference["code"] != float64(-32001) || reference["message"] != "Task not found" {
		t.Fatalf("%v", reference)
	}
	for _, id := range []string{"v2~ses_theirs", "v2~ses_old"} {
		if got := errorOf(id); !reflect.DeepEqual(got, reference) {
			t.Fatalf("%s: %v, want %v", id, got, reference)
		}
	}
	w, _ := f.rpc("alpha", token, call("GetTask", map[string]any{"id": "v2~ses_theirs"}))
	var shape struct {
		Error struct {
			Data []map[string]any `json:"data"`
		} `json:"error"`
	}
	json.Unmarshal(w.Body.Bytes(), &shape)
	if len(shape.Error.Data) != 1 || shape.Error.Data[0]["@type"] != "type.googleapis.com/google.rpc.ErrorInfo" ||
		shape.Error.Data[0]["reason"] != "TASK_NOT_FOUND" || shape.Error.Data[0]["domain"] != "a2a-protocol.org" {
		t.Fatalf("error detail %s", w.Body)
	}
	t.Logf("GetTask of another Project's session: %s", w.Body)
	for _, params := range []any{nil, map[string]any{}, map[string]any{"id": ""}, map[string]any{"id": 4}, map[string]any{"id": "v2~ses_mine", "historyLength": -2}} {
		if _, out := f.rpc("alpha", token, call("GetTask", params)); rpcCode(out) != -32602 {
			t.Errorf("GetTask %v: %v", params, out)
		}
	}
}

func TestA2ATaskStateFollowsTheSessionState(t *testing.T) {
	waiting := Attention{Known: true, Permissions: 1}
	for _, tc := range []struct {
		name       string
		row        Session
		submitting bool
		forms      int
		lastRun    string
		want       string
	}{
		{"running", Session{Status: "running"}, false, 0, "", "TASK_STATE_WORKING"},
		{"busy", Session{Status: "busy"}, false, 0, "", "TASK_STATE_WORKING"},
		{"retry", Session{Status: "retry"}, false, 0, "", "TASK_STATE_WORKING"},
		{"being sent", Session{Status: "idle"}, true, 0, "", "TASK_STATE_WORKING"},
		{"waiting for a permission while busy", Session{Status: "busy", Attention: waiting}, false, 0, "", "TASK_STATE_INPUT_REQUIRED"},
		{"waiting for an answer", Session{Status: "idle", Attention: Attention{Known: true, Questions: 2}}, false, 0, "", "TASK_STATE_INPUT_REQUIRED"},
		{"requests not yet known", Session{Status: "busy", Attention: Attention{Permissions: 1}}, false, 0, "", "TASK_STATE_WORKING"},
		// A generated form waits whether or not the requests are known.
		{"waiting for a generated form", Session{Status: "busy", Attention: Attention{Known: true}}, false, 1, "", "TASK_STATE_INPUT_REQUIRED"},
		{"a form, requests not yet known", Session{Status: "busy"}, false, 2, "", "TASK_STATE_INPUT_REQUIRED"},
		{"failed", Session{Status: "failed"}, false, 0, "", "TASK_STATE_FAILED"},
		{"error", Session{Status: "error"}, false, 0, "", "TASK_STATE_FAILED"},
		{"interrupted", Session{Status: "interrupted"}, false, 0, "", "TASK_STATE_CANCELED"},
		{"succeeded", Session{Status: "succeeded"}, false, 0, "failed", "TASK_STATE_COMPLETED"},
		{"idle", Session{Status: "idle"}, false, 0, "", "TASK_STATE_COMPLETED"},
		{"never run", Session{}, false, 0, "", "TASK_STATE_COMPLETED"},
		// A list refresh without Native's outcome turns the status back to
		// idle; the execution history still knows how the run ended.
		{"failed, then listed as idle", Session{Status: "idle"}, false, 0, "failed", "TASK_STATE_FAILED"},
		{"interrupted, then listed as idle", Session{Status: "idle"}, false, 0, "interrupted", "TASK_STATE_CANCELED"},
		{"last run unknown", Session{Status: "idle"}, false, 0, "unknown", "TASK_STATE_COMPLETED"},
	} {
		if got := a2aTaskState(tc.row, tc.submitting, tc.forms, tc.lastRun); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
	// The latest run of the execution history decides.
	record := &sessionExecution{}
	record.tracker.rows = []executionEntry{
		{ExecutionItem: ExecutionItem{ID: "run:1", Kind: "run", Status: "succeeded", Started: 100, Observed: 200}},
		{ExecutionItem: ExecutionItem{ID: "step:x", Kind: "step", Status: "failed", Started: 400, Observed: 500}},
		{ExecutionItem: ExecutionItem{ID: "run:2", Kind: "run", Status: "failed", Started: 300, Observed: 400}},
	}
	if got := a2aLastRun(record); got != "failed" {
		t.Fatalf("last run %q", got)
	}
	if a2aLastRun(nil) != "" || a2aLastRun(&sessionExecution{}) != "" {
		t.Fatal("no history must give no outcome")
	}
	// The real tracker: a run that failed on the stream, then a list read
	// without Native's outcome, reads FAILED; a later run seen only by
	// polling (no start time) then decides, and reads COMPLETED.
	p := &Provider{Config: Config{ID: "v2", Protocol: "v2"}, epoch: "epoch-1"}
	live := &sessionExecution{}
	row := Session{Key: "v2~ses_t", Native: "ses_t", Provider: "v2", Status: "running"}
	data := obj{"sessionID": "ses_t"}
	live.tracker.apply(p, row, "session.execution.started", data, obj{"id": "evt_1", "created": float64(1000)})
	live.tracker.apply(p, row, "session.execution.failed", data, obj{"id": "evt_2", "created": float64(2000)})
	row.Status = "idle"
	live.tracker.reconcile(p, row)
	if got := a2aTaskState(row, false, 0, a2aLastRun(live)); got != "TASK_STATE_FAILED" {
		t.Fatalf("failed on the stream, then listed idle: %s (%+v)", got, live.tracker.rows)
	}
	row.Status = "busy"
	live.tracker.reconcile(p, row)
	if got := a2aTaskState(row, false, 0, a2aLastRun(live)); got != "TASK_STATE_WORKING" {
		t.Fatalf("polled run: %s", got)
	}
	row.Status = "idle"
	live.tracker.reconcile(p, row)
	if got := a2aTaskState(row, false, 0, a2aLastRun(live)); got != "TASK_STATE_COMPLETED" {
		t.Fatalf("a later run seen only by polling: %s (%+v)", got, live.tracker.rows)
	}
	f := newA2AFixture(t)
	token := f.enable("alpha")
	stored := f.session(f.alpha, 0, "ses_x", 10, nil)
	f.s.executions[stored.Key] = record
	if _, out := f.rpc("alpha", token, call("GetTask", map[string]any{"id": stored.Key})); out["result"].(map[string]any)["status"].(map[string]any)["state"] != "TASK_STATE_FAILED" {
		t.Fatalf("%v", out)
	}
}

// The token reaches the operator once, in the enable answer, and nowhere else.
func TestA2ATokenNeverReachesLogsStateOrEvents(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	log.SetOutput(&logs)
	t.Cleanup(func() { slog.SetDefault(previous); log.SetOutput(os.Stderr) })
	f := newA2AFixture(t)
	f.session(f.alpha, 0, "ses_x", 10, nil)
	first := f.enable("alpha")
	second := f.enable("alpha")
	var answers bytes.Buffer
	for _, token := range []string{first, second} {
		for _, body := range []string{`{"jsonrpc":"2.0","id":1,"method":"ListTasks"}`, `{bad`, `{"jsonrpc":"2.0","id":1,"method":"GetTask","params":{"id":"` + token + `"}}`} {
			w := f.do("POST", "/a2a/alpha", []byte(body), map[string]string{"Authorization": "Bearer " + token, "A2A-Version": "1.0"})
			if !strings.Contains(body, token) {
				answers.Write(w.Body.Bytes())
			}
		}
		w := f.do("GET", "/a2a/alpha/.well-known/agent-card.json", nil, map[string]string{"Authorization": "Bearer " + token})
		answers.Write(w.Body.Bytes())
	}
	f.do("DELETE", "/ipc/a2a/alpha", nil, nil)
	f.s.mu.Lock()
	snapshot, _ := json.Marshal(f.s.snapshot())
	var history bytes.Buffer
	for _, e := range f.s.history {
		history.Write(e.Data)
	}
	f.s.mu.Unlock()
	events, _ := json.Marshal(f.s.diag.recent(100))
	for name, text := range map[string][]byte{"logs": logs.Bytes(), "state": snapshot, "events": history.Bytes(), "diagnostics": events, "answers": answers.Bytes()} {
		for _, token := range []string{first, second} {
			if bytes.Contains(text, []byte(token)) || bytes.Contains(text, []byte(a2aTokenHash(token))) {
				t.Fatalf("%s holds a token or its hash", name)
			}
		}
	}
	codes := []string{}
	for _, e := range f.s.diag.recent(100) {
		codes = append(codes, e.Code)
	}
	if !slices.Equal(codes, []string{"a2a.disabled", "a2a.enabled", "a2a.enabled"}) || !bytes.Contains(logs.Bytes(), []byte(`"event":"a2a.enabled"`)) {
		t.Fatalf("diagnostics events %v", codes)
	}
}

func TestA2AIsADaemonFeatureOnly(t *testing.T) {
	if !slices.Contains(daemonFeatures, "a2a-v1") || slices.Contains(gatewayFeatures, "a2a-v1") || ipcVersion != 1 {
		t.Fatal("a2a-v1 must be offered by the Daemon and not required by the Gateway")
	}
}

// An A2A client keeps polling after an update. Its lookups write nothing, so
// they must not count as the activity that stops a rollback, and they are
// still answered while the Daemon is frozen for a switch. Turning the
// endpoint on or off is a change and counts.
func TestA2ALookupsAreNotReleaseActivity(t *testing.T) {
	f := newA2AFixture(t)
	token := f.enable("alpha")
	admission, err := openReleaseAdmission(f.reg.db)
	if err != nil {
		t.Fatal(err)
	}
	f.mux.HandleFunc("POST /api/work", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusAccepted) })
	f.mux.HandleFunc("POST /ipc/update/admission", admission.change)
	app := admission.wrap(f.mux)
	post := func(path, token, body string) int {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("A2A-Version", "1.0")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w.Code
	}
	watermark := func() (n int) {
		t.Helper()
		if err := f.reg.db.QueryRow("SELECT watermark FROM release_activity WHERE id=1").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	list := `{"jsonrpc":"2.0","id":1,"method":"ListTasks"}`
	if got := post("/a2a/alpha", token, list); got != 200 {
		t.Fatalf("lookup: %d", got)
	}
	if got := post("/a2a/alpha", "wrong", list); got != 401 {
		t.Fatalf("refused lookup: %d", got)
	}
	if got := watermark(); got != 0 {
		t.Fatalf("A2A lookups recorded activity: watermark %d", got)
	}
	// Only the endpoint's own route is let through: a path that merely starts
	// like it is fenced with the rest.
	if got := post("/a2a/alpha/extra", token, list); got == 200 || watermark() != 1 {
		t.Fatalf("a path beside the endpoint: %d, watermark %d", got, watermark())
	}
	if got := post("/ipc/a2a/beta", "", ""); got != 200 || watermark() != 2 {
		t.Fatalf("enable: %d, watermark %d", got, watermark())
	}
	if got := post("/ipc/update/admission", "", `{"action":"freeze","token":"`+strings.Repeat("a", 64)+`"}`); got != http.StatusNoContent {
		t.Fatalf("freeze: %d", got)
	}
	if got := post("/api/work", "", "{}"); got != http.StatusServiceUnavailable {
		t.Fatalf("work while frozen: %d", got)
	}
	if got := post("/a2a/alpha", token, list); got != 200 {
		t.Fatalf("lookup while frozen: %d", got)
	}
	if got := watermark(); got != 2 {
		t.Fatalf("watermark moved while frozen: %d", got)
	}
}
