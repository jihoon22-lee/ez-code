package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type surfaceFixture struct {
	s      *State
	b      *surfaceBroker
	p      *Provider
	mux    *http.ServeMux
	socket string
	secret string
	client *http.Client
	calls  *atomic.Int32
}

func createSurfaceFixture(t *testing.T, protocol string) surfaceFixture {
	t.Helper()
	reg, projects, err := openProjects(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.db.Close() })
	workspace := projects[0].Workspaces[0]
	calls := new(atomic.Int32)
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		path := r.URL.Path
		if protocol == "v1" && r.Header.Get("x-opencode-directory") == "" {
			t.Error("Native V1 request lost its registered workspace")
		}
		if !strings.Contains(path, "ses_owner") {
			http.NotFound(w, r)
			return
		}
		var value obj
		_, message, hasMessage := strings.Cut(path, "/message/")
		if hasMessage {
			call := strings.TrimPrefix(message, "msg_")
			if protocol == "v1" {
				value = obj{
					"info":  obj{"id": message, "role": "assistant", "sessionID": "ses_owner"},
					"parts": []obj{{"type": "tool", "callID": call, "tool": "ez_surface", "state": obj{"status": "running"}}},
				}
			} else {
				value = obj{"id": message, "type": "assistant",
					"content": []obj{{"type": "tool", "id": call, "name": "ez_surface", "state": obj{"status": "running"}}}}
			}
		} else if protocol == "v1" {
			value = obj{"id": "ses_owner", "directory": workspace.Directory}
		} else {
			value = obj{"id": "ses_owner", "location": obj{"directory": workspace.Directory}}
		}
		if protocol == "v2" {
			value = obj{"data": value}
		}
		writeJSON(w, value)
	}))
	t.Cleanup(native.Close)
	state := newState()
	state.registry = reg
	state.projects[projects[0].ID] = projects[0]
	p := &Provider{Config: Config{ID: "provider", Protocol: protocol}, epoch: "test-generation", pid: os.Getpid(), exited: make(chan struct{}),
		address: native.URL, client: native.Client()}
	state.providers[p.ID] = p
	state.health[p.ID] = Health{Process: true, API: true}
	for _, id := range []string{"ses_owner", "ses_other"} {
		key := p.ID + "~" + id
		state.sessions[key] = Session{Key: key, Native: id, Provider: p.ID, Project: projects[0].ID, Workspace: workspace.ID}
	}
	broker := newSurfaceBroker(state)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	path, secret, err := broker.startNative(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}
	t.Cleanup(transport.CloseIdleConnections)
	mux := http.NewServeMux()
	broker.routes(mux)
	return surfaceFixture{s: state, b: broker, p: p, mux: mux, socket: path, secret: secret,
		client: &http.Client{Transport: transport}, calls: calls}
}

func surfaceFormRequest(name string) nativeSurfaceRequest {
	return nativeSurfaceRequest{Session: "ses_owner", Message: "msg_" + name, Call: name,
		Document: surfaceDocument{Kind: "form", Title: "Choose", Fallback: "Reply in text.", Fields: []surfaceField{{ID: "choice", Label: "A choice"}}}}
}

func surfaceTableRequest(name string) nativeSurfaceRequest {
	return nativeSurfaceRequest{Session: "ses_owner", Message: "msg_" + name, Call: name,
		Document: surfaceDocument{Kind: "table", Title: "Summary", Fallback: "One row.",
			Columns: []string{"A", "B"}, Rows: [][]string{{"One", "Two"}}}}
}

type surfaceHTTPResult struct {
	code int
	body []byte
	err  error
}

func (f surfaceFixture) native(ctx context.Context, raw []byte, secret string) surfaceHTTPResult {
	r, err := http.NewRequestWithContext(ctx, "POST", "http://broker/native/surfaces", bytes.NewReader(raw))
	if err != nil {
		return surfaceHTTPResult{err: err}
	}
	if secret != "" {
		r.Header.Set("Authorization", "Bearer "+secret)
	}
	response, err := f.client.Do(r)
	if err != nil {
		return surfaceHTTPResult{err: err}
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	return surfaceHTTPResult{code: response.StatusCode, body: data, err: err}
}

func surfaceJSON(value any) []byte {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data
}

func (f surfaceFixture) browser(session, suffix, method string, body any) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/sessions/provider~"+session+"/surfaces"+suffix, bytes.NewReader(surfaceJSON(body)))
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	return w
}

func surfaceList(t *testing.T, response *httptest.ResponseRecorder) []generatedSurface {
	t.Helper()
	var list struct{ Surfaces []generatedSurface }
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &list) != nil {
		t.Fatalf("surface read %d: %s", response.Code, response.Body.String())
	}
	return list.Surfaces
}

func waitSurface(t *testing.T, ready func() bool) {
	t.Helper()
	end := time.Now().Add(4 * time.Second)
	for !ready() {
		if time.Now().After(end) {
			t.Fatal("surface observation did not arrive")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestGeneratedSurfaceFormExactWaiterAndRestarts(t *testing.T) {
	for _, protocol := range []string{"v2"} {
		t.Run(protocol, func(t *testing.T) {
			f := createSurfaceFixture(t, protocol)
			ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			done := make(chan surfaceHTTPResult, 1)
			go func() { done <- f.native(ctx, surfaceJSON(surfaceFormRequest("formcall")), f.secret) }()
			var form generatedSurface
			waitSurface(t, func() bool {
				rows := surfaceList(t, f.browser("ses_owner", "", "GET", nil))
				if len(rows) == 1 && rows[0].State == "pending" {
					form = rows[0]
					return true
				}
				return false
			})
			if form.Version == "" || form.Session != "provider~ses_owner" || form.Message != "msg_formcall" ||
				!bytes.Contains(surfaceJSON(form.Messages), []byte("/values/choice")) {
				t.Fatalf("pending form is not bound: %+v", form)
			}
			if other := surfaceList(t, f.browser("ses_other", "", "GET", nil)); len(other) != 0 {
				t.Fatalf("other session received form: %+v", other)
			}
			suffix := "/" + form.ID + "/answer"
			answer := surfaceAnswer{Action: "submit", Version: form.Version, Values: map[string]string{"choice": "selected answer"}}
			for _, tc := range []struct {
				session string
				answer  surfaceAnswer
				want    int
			}{
				{"ses_other", answer, 404},
				{"ses_owner", surfaceAnswer{Action: "openUrl", Version: form.Version, Values: answer.Values}, 400},
				{"ses_owner", surfaceAnswer{Action: "submit", Version: "stale", Values: answer.Values}, 409},
				{"ses_owner", surfaceAnswer{Action: "submit", Version: form.Version, Values: map[string]string{"other": "invalid"}}, 400},
			} {
				if got := f.browser(tc.session, suffix, "POST", tc.answer).Code; got != tc.want {
					t.Fatalf("invalid reply returned %d, want %d", got, tc.want)
				}
			}
			attempts := make(chan int, 2)
			for range 2 {
				go func() { attempts <- f.browser("ses_owner", suffix, "POST", answer).Code }()
			}
			first, second := <-attempts, <-attempts
			if min(first, second) != 204 || max(first, second) != 409 {
				t.Fatalf("duplicate replies returned %d and %d", first, second)
			}
			response := <-done
			want := `{"answers":{"choice":"selected answer"}}`
			var result struct{ Text string }
			if response.err != nil || response.code != 200 || json.Unmarshal(response.body, &result) != nil || result.Text != want {
				t.Fatalf("wrong original native waiter response: %+v, %#v", response, result)
			}

			// A new broker/cache models a daemon restart. Persisted fallback
			// exists, but the form, values and action never survive it.
			restarted := newSurfaceBroker(f.s)
			mux := http.NewServeMux()
			restarted.routes(mux)
			f.mux = mux
			retired := surfaceList(t, f.browser("ses_owner", "", "GET", nil))
			content := surfaceJSON(retired)
			if len(retired) != 1 || retired[0].State != "retired" || retired[0].Version != "" ||
				bytes.Contains(content, []byte("selected answer")) || bytes.Contains(content, []byte("TextField")) ||
				!bytes.Contains(content, []byte("Reply in text.")) {
				t.Fatalf("retired form replayed actionable content: %s", content)
			}
			if code := f.browser("ses_owner", suffix, "POST", answer).Code; code != 409 {
				t.Fatalf("expired form became actionable after restart: %d", code)
			}
		})
	}
}

func TestGeneratedSurfaceNativePeerSchemaAndReports(t *testing.T) {
	f := createSurfaceFixture(t, "v2")
	request := surfaceTableRequest("tablecall")
	body := surfaceJSON(request)
	h := f.b.nativeHandler(f.p, f.secret)
	req := httptest.NewRequest("POST", "/native/surfaces", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+f.secret)
	req = req.WithContext(context.WithValue(req.Context(), surfacePeerKey{}, unix.Ucred{Pid: int32(f.p.pid + 1), Uid: uint32(os.Geteuid())}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 401 || f.calls.Load() != 0 {
		t.Fatalf("same-UID wrong PID reached native: %d", w.Code)
	}
	ctx := context.Background()
	if got := f.native(ctx, body, "wrong"); got.err != nil || got.code != 401 || f.calls.Load() != 0 {
		t.Fatalf("bad bearer reached native: %+v", got)
	}
	for _, malformed := range [][]byte{
		bytes.Replace(body, []byte(`"title":`), []byte(`"html":"<img src=x>","title":`), 1),
		bytes.Replace(body, []byte(`"title":`), []byte(`"Title":"duplicate","title":`), 1),
		bytes.Replace(body, []byte(`"rows":[["One","Two"]]`), []byte(`"rows":[["only one"]]`), 1),
		bytes.Replace(body, []byte(`"rows":[["One","Two"]]`), []byte(`"rows":[[[[[[[["x"]]]]]]]]`), 1),
		append(append([]byte(nil), body...), []byte(`{}`)...),
		append([]byte(`{"invalid":"`), bytes.Repeat([]byte("a"), surfaceNativeLimit)...),
	} {
		got := f.native(ctx, malformed, f.secret)
		if got.err != nil || (got.code != 400 && got.code != 413) || f.calls.Load() != 0 {
			t.Fatalf("invalid schema reached native: %+v", got)
		}
	}
	wrong := request
	wrong.Directory = "/wrong/workspace"
	if got := f.native(ctx, surfaceJSON(wrong), f.secret); got.err != nil || got.code != 404 {
		t.Fatalf("outside workspace accepted: %+v", got)
	}
	wrong = request
	wrong.Call = "other-call"
	if got := f.native(ctx, surfaceJSON(wrong), f.secret); got.err != nil || got.code != 409 {
		t.Fatalf("unverified native call accepted: %+v", got)
	}
	if got := f.native(ctx, body, f.secret); got.err != nil || got.code != 200 {
		t.Fatalf("table failed: %+v", got)
	}
	if got := f.native(ctx, body, f.secret); got.err != nil || got.code != 409 {
		t.Fatalf("duplicate native tool call accepted: %+v", got)
	}
	review := nativeSurfaceRequest{Session: "ses_owner", Message: "msg_review", Call: "review",
		Document: surfaceDocument{Kind: "review", Title: "Review", Fallback: "Plain fallback", Sections: []surfaceSection{
			{Title: "Markup test", Text: "![not a fetch](https://example.invalid/no-fetch.png)"},
		}}}
	if got := f.native(ctx, surfaceJSON(review), f.secret); got.err != nil || got.code != 200 {
		t.Fatalf("review failed: %+v", got)
	}
	var index int
	var schema, database string
	if err := f.s.registry.db.QueryRow("PRAGMA database_list").Scan(&index, &schema, &database); err != nil {
		t.Fatal(err)
	}
	f.s.mu.Lock()
	next := *f.p
	next.epoch = "new-generation"
	f.s.providers[f.p.ID] = &next
	f.s.mu.Unlock()
	workspace := f.s.projects["demo"].Directory
	registry, projects, err := openProjects(filepath.Dir(database), workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer registry.db.Close()
	restarted := newState()
	restarted.registry = registry
	restarted.providers[next.ID] = &next
	for _, project := range projects {
		restarted.projects[project.ID] = project
	}
	restarted.sessions = f.s.sessions
	mux := http.NewServeMux()
	newSurfaceBroker(restarted).routes(mux)
	f.mux = mux
	tables := surfaceList(t, f.browser("ses_owner", "", "GET", nil))
	if len(tables) != 2 {
		t.Fatalf("reports lost after restart: %+v", tables)
	}
	envelopes := surfaceJSON(tables)
	for _, expected := range []string{`"component":"EzTable"`, `"/table/rows"`, `"variant":"caption"`, surfaceCatalogID} {
		if !bytes.Contains(envelopes, []byte(expected)) {
			t.Fatalf("missing safe envelope marker %q: %s", expected, envelopes)
		}
	}
	if got := f.native(ctx, body, f.secret); got.err != nil || got.code != 401 {
		t.Fatalf("prior provider generation remained authorized: %+v", got)
	}
}

func TestGeneratedSurfaceNativeCancellationRetiresForm(t *testing.T) {
	f := createSurfaceFixture(t, "v2")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan surfaceHTTPResult, 1)
	go func() { done <- f.native(ctx, surfaceJSON(surfaceFormRequest("cancelled")), f.secret) }()
	defer cancel()
	waitSurface(t, func() bool { return f.b.hasPending("", "") })
	cancel()
	<-done
	waitSurface(t, func() bool { return !f.b.hasPending("", "") })
	retired := surfaceList(t, f.browser("ses_owner", "", "GET", nil))
	if len(retired) != 1 || retired[0].State != "retired" || retired[0].Version != "" {
		t.Fatalf("disconnected native form remained actionable: %+v", retired)
	}
}

func TestGeneratedSurfaceOwnerRetentionAndPendingLimits(t *testing.T) {
	f := createSurfaceFixture(t, "v2")
	ctx := context.Background()
	owner, _, unlock, ok := f.b.acquireOwner("provider~ses_owner")
	if !ok {
		t.Fatal("fixture owner missing")
	}
	unlock()
	for index := range surfaceSessionRetained + 3 {
		request := surfaceTableRequest(fmt.Sprintf("report-%02d", index))
		got, pending, err := f.b.admit(ctx, f.p, f.p.epoch, owner, request)
		if err != nil || pending != nil || got.ID == "" {
			t.Fatalf("report admission %d: %+v %v", index, got, err)
		}
	}
	records, err := f.b.listSurfaces(owner, f.p)
	if err != nil || len(records) != surfaceSessionRetained {
		t.Fatalf("expected retained owner limit, got %d: %v", len(records), err)
	}
	if _, err := f.s.registry.db.Exec("UPDATE generated_surfaces SET created=? WHERE id=?", time.Now().Add(-31*24*time.Hour).UnixMilli(), records[0].ID); err != nil {
		t.Fatal(err)
	}
	records, err = f.b.listSurfaces(owner, f.p)
	if err != nil || len(records) != surfaceSessionRetained-1 {
		t.Fatalf("expired report was listed, got %d: %v", len(records), err)
	}
	form, pending, err := f.b.admit(ctx, f.p, f.p.epoch, owner, surfaceFormRequest("first"))
	if err != nil || pending == nil || !f.b.hasPending(owner.Project, owner.Workspace) {
		t.Fatalf("first form was not admitted: %+v %v", form, err)
	}
	defer f.b.clearPending(form.ID, pending)
	if _, _, err := f.b.admit(ctx, f.p, f.p.epoch, owner, surfaceFormRequest("second")); err != errSurfaceLimit {
		t.Fatalf("second simultaneous form in the same session admitted: %v", err)
	}
	if f.b.hasPending(owner.Project, "different-workspace") {
		t.Fatal("pending form leaked across workspace")
	}
	invalid := surfaceFormRequest("duplicate").Document
	invalid.Fields = append(invalid.Fields, surfaceField{ID: "Choice", Label: "duplicate alias"})
	if invalid.valid() {
		t.Fatal("case-insensitive duplicate keys made an unanswerable form")
	}
}

func TestPanelBindingsAndChoiceAnswers(t *testing.T) {
	number := 1.0
	doc := surfaceDocument{Kind: "panel", Title: "Measured", Fallback: "One point", Layout: "row", Blocks: []surfaceBlock{{Kind: "line", Label: "Series", Points: []surfacePoint{{Label: "Build", Value: &number}}}}}
	if !doc.valid() || len(generatedSurfaceMessages("owned", doc, false)) != 3 {
		t.Fatal("valid panel rejected")
	}
	for _, block := range []surfaceBlock{{Kind: "file", Label: "Outside", Path: "../other"}, {Kind: "markdown", Label: "Extra", Points: []surfacePoint{}}, {Kind: "line", Label: "Missing value", Points: []surfacePoint{{Label: "x"}}}} {
		doc.Blocks = []surfaceBlock{block}
		if doc.valid() {
			t.Fatal("unexpected block accepted")
		}
	}
	doc = surfaceDocument{Kind: "form", Title: "Owner", Fallback: "Answer", Fields: []surfaceField{{ID: "choice", Label: "Option", Type: "select", Options: []string{"One", "Two"}}, {ID: "done", Label: "Reviewed", Type: "checkbox"}}}
	if !doc.valid() || !doc.validAnswer(map[string]string{"choice": "One", "done": "true"}) || doc.validAnswer(map[string]string{"choice": "Third", "done": "true"}) || doc.validAnswer(map[string]string{"choice": "Two", "done": ""}) {
		t.Fatal("form validation failed")
	}
}

// The larger retention bound belongs to one Project. A Project that keeps
// producing surfaces must not discard what another Project still shows.
func TestGeneratedSurfaceRetentionStaysInsideTheProject(t *testing.T) {
	f := createSurfaceFixture(t, "v2")
	owner, _, unlock, ok := f.b.acquireOwner("provider~ses_owner")
	if !ok {
		t.Fatal("fixture owner missing")
	}
	unlock()
	now := time.Now().UnixMilli()
	for index := range surfaceRetained {
		if _, err := f.s.registry.db.Exec(`INSERT INTO generated_surfaces
(id,project,workspace,provider,native,epoch,message,call_id,created,document)
VALUES(?,?,?,?,?,?,?,?,?,?)`, fmt.Sprintf("other-%03d", index), "other-project", "other-workspace", "provider", fmt.Sprintf("ses_other_%03d", index), "epoch", "msg", fmt.Sprintf("call-%03d", index), now, "{}"); err != nil {
			t.Fatal(err)
		}
	}
	got, pending, err := f.b.admit(context.Background(), f.p, f.p.epoch, owner, surfaceTableRequest("report"))
	if err != nil || pending != nil || got.ID == "" {
		t.Fatalf("admission: %+v %v", got, err)
	}
	var others int
	if err := f.s.registry.db.QueryRow("SELECT count(*) FROM generated_surfaces WHERE project='other-project'").Scan(&others); err != nil {
		t.Fatal(err)
	}
	if others != surfaceRetained {
		t.Fatalf("another Project kept %d of its %d surfaces", others, surfaceRetained)
	}
}

// A waiting form holds its tool request open. However many wait, other tool
// calls must still get through.
func TestWaitingFormsLeaveRoomForOtherToolCalls(t *testing.T) {
	b := newSurfaceBroker(&State{})
	for range surfacePendingLimit {
		b.native <- struct{}{}
	}
	if free := cap(b.native) - len(b.native); free < surfaceProviderPending {
		t.Fatalf("room for %d more tool requests", free)
	}
}
