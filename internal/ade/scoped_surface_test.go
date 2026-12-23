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
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"ez-code/internal/tasks"
)

// scopedFixture is a surface broker over two Projects: demo, with the
// Workspaces main and side, and far, with one. The sessions owner, other and
// review (a read-only review) run in demo's main, side in side, far in far.
type scopedFixture struct {
	surfaceFixture
	main, side, farMain Workspace
}

func createScopedFixture(t *testing.T) scopedFixture {
	t.Helper()
	reg, projects, err := openProjects(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.db.Close() })
	demo := projects[0]
	main := demo.Workspaces[0]
	side := Workspace{ID: "workspace-side", Directory: t.TempDir()}
	demo.Workspaces = append(slices.Clone(demo.Workspaces), side)
	farMain := Workspace{ID: "workspace-far", Directory: t.TempDir()}
	far := Project{ID: "far", Name: "Far", Directory: farMain.Directory, Workspaces: []Workspace{farMain}}
	type place struct {
		project   string
		workspace Workspace
	}
	places := map[string]place{
		"ses_owner": {demo.ID, main}, "ses_other": {demo.ID, main}, "ses_review": {demo.ID, main},
		"ses_side": {demo.ID, side}, "ses_far": {far.ID, farMain},
	}
	calls := new(atomic.Int32)
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		rest, _ := strings.CutPrefix(r.URL.Path, "/api/session/")
		id, message, hasMessage := strings.Cut(rest, "/message/")
		at, known := places[id]
		if !known {
			http.NotFound(w, r)
			return
		}
		value := obj{"id": id, "location": obj{"directory": at.workspace.Directory}}
		if hasMessage {
			// A message runs the call its ID names, msg_burst six of them.
			// A call named remove… is one of ez_surface_remove, and
			// ez_tasks-1 one of ez_tasks.
			name := strings.TrimPrefix(message, "msg_")
			running := []string{name}
			if name == "burst" {
				running = []string{"burst-1", "burst-2", "burst-3", "burst-4", "burst-5", "burst-6"}
			}
			parts := []obj{}
			for _, call := range running {
				tool := "ez_surface"
				if strings.HasPrefix(call, "remove") {
					tool = "ez_surface_remove"
				} else if name, _, ok := strings.Cut(call, "-"); ok && strings.HasPrefix(name, "ez_") {
					tool = name
				}
				parts = append(parts, obj{"type": "tool", "id": call, "name": tool, "state": obj{"status": "running"}})
			}
			value = obj{"id": message, "type": "assistant", "content": parts}
		}
		writeJSON(w, obj{"data": value})
	}))
	t.Cleanup(native.Close)
	state := newState()
	state.registry = reg
	state.projects[demo.ID] = demo
	state.projects[far.ID] = far
	p := &Provider{Config: Config{ID: "provider", Protocol: "v2"}, epoch: "test-generation", pid: os.Getpid(),
		address: native.URL, client: native.Client()}
	state.providers[p.ID] = p
	state.health[p.ID] = Health{Process: true, API: true}
	for id, at := range places {
		key := p.ID + "~" + id
		state.sessions[key] = Session{Key: key, Native: id, Provider: p.ID, Project: at.project, Workspace: at.workspace.ID,
			Title: "Session " + id, ReadOnlyReview: id == "ses_review"}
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
	return scopedFixture{
		surfaceFixture: surfaceFixture{s: state, b: broker, p: p, mux: mux, socket: path, secret: secret,
			client: &http.Client{Transport: transport}, calls: calls},
		main: main, side: side, farMain: farMain,
	}
}

func scopedPanel(title string) surfaceDocument {
	return surfaceDocument{Kind: "panel", Title: title, Fallback: title + " in text.",
		Blocks: []surfaceBlock{{Kind: "text", Label: "Build", Text: "green"}}}
}

func scopedForm(title string) surfaceDocument {
	return surfaceDocument{Kind: "form", Title: title, Fallback: "Reply in text.", Fields: []surfaceField{{ID: "choice", Label: "A choice"}}}
}

// post sends a tool request over the Provider's socket.
func (f scopedFixture) post(ctx context.Context, path string, raw []byte) surfaceHTTPResult {
	r, err := http.NewRequestWithContext(ctx, "POST", "http://broker"+path, bytes.NewReader(raw))
	if err != nil {
		return surfaceHTTPResult{err: err}
	}
	r.Header.Set("Authorization", "Bearer "+f.secret)
	response, err := f.client.Do(r)
	if err != nil {
		return surfaceHTTPResult{err: err}
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	return surfaceHTTPResult{code: response.StatusCode, body: data, err: err}
}

// put is ez_surface showing doc in a slot (or, with scope "", in the
// session's timeline).
func (f scopedFixture) put(ctx context.Context, session, message, call, scope, slot string, doc surfaceDocument, actions ...surfaceAction) surfaceHTTPResult {
	return f.post(ctx, "/native/surfaces", surfaceJSON(nativeSurfaceRequest{Session: session, Message: message, Call: call,
		Scope: scope, Slot: slot, Actions: actions, Document: doc}))
}

func (f scopedFixture) remove(ctx context.Context, session, message, scope, slot string) surfaceHTTPResult {
	return f.post(ctx, "/native/surfaces/remove", surfaceJSON(nativeSurfaceRemoval{Session: session, Message: message, Scope: scope, Slot: slot}))
}

// toolText is what the tool tells the agent.
func toolText(t *testing.T, got surfaceHTTPResult) string {
	t.Helper()
	var result struct{ Text string }
	if got.err != nil || got.code != 200 || json.Unmarshal(got.body, &result) != nil {
		t.Fatalf("tool call returned %d %q: %v", got.code, got.body, got.err)
	}
	return result.Text
}

func (f scopedFixture) api(method, path string, body any) *httptest.ResponseRecorder {
	var reader io.Reader = http.NoBody
	if body != nil {
		reader = bytes.NewReader(surfaceJSON(body))
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(method, path, reader))
	return w
}

func (f scopedFixture) panels(t *testing.T, project, workspace string) []scopedSurfaceView {
	t.Helper()
	path := "/api/projects/" + project + "/surfaces"
	if workspace != "" {
		path += "?workspace=" + url.QueryEscape(workspace)
	}
	w := f.api("GET", path, nil)
	var list struct{ Surfaces []scopedSurfaceView }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || list.Surfaces == nil {
		t.Fatalf("panel read %d: %s", w.Code, w.Body)
	}
	return list.Surfaces
}

func (f scopedFixture) press(id, version, action, request string) *httptest.ResponseRecorder {
	return f.api("POST", "/api/surfaces/"+id+"/action", obj{"action": action, "version": version, "request": request})
}

// slots lists the stored slots as "project scope workspace slot writer rN".
func (f scopedFixture) slots(t *testing.T) []string {
	t.Helper()
	rows, err := f.s.registry.db.Query("SELECT project,scope,workspace,slot,native,revision FROM scoped_surfaces ORDER BY project,scope,workspace,slot")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var project, scope, workspace, slot, native string
		var revision int
		if err := rows.Scan(&project, &scope, &workspace, &slot, &native, &revision); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s %s %s %s %s r%d", project, scope, workspace, slot, native, revision))
	}
	return out
}

func (f scopedFixture) queued(t *testing.T) []queueItem {
	t.Helper()
	rows, err := f.s.registry.db.Query("SELECT " + queueColumns + " FROM prompt_queue ORDER BY position,id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []queueItem{}
	for rows.Next() {
		q, err := scanQueue(rows)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, q)
	}
	return out
}

func (f scopedFixture) scopedEvents() []Event { return f.events("scoped-surface") }

func (f scopedFixture) events(kind string) []Event {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	var events []Event
	for _, e := range f.s.history {
		if e.Kind == kind {
			events = append(events, e)
		}
	}
	return events
}

// formEvents lists the sessions of the surface-forms events, in order.
func (f scopedFixture) formEvents(t *testing.T) []string {
	t.Helper()
	sessions := []string{}
	for _, e := range f.events("surface-forms") {
		var data map[string]string
		if err := json.Unmarshal(e.Data, &data); err != nil || e.Key != "" || len(data) != 1 {
			t.Fatalf("surface-forms event %q %s", e.Key, e.Data)
		}
		sessions = append(sessions, data["session"])
	}
	return sessions
}

func pressID(n int) string { return fmt.Sprintf("%032x", n) }

// Where a surface goes is taken from the session that calls: one slot name
// in a Workspace, in its Project and in another Project is three slots, and a
// request that names a Project or a Workspace is refused before the Provider
// is asked anything.
func TestAScopedSurfaceGoesWhereItsSessionIs(t *testing.T) {
	f := createScopedFixture(t)
	ctx := context.Background()
	for _, w := range []struct{ session, message, scope, want string }{
		{"ses_owner", "msg_w1", "workspace", "Shown in the Workspace as build, revision 1."},
		{"ses_owner", "msg_p1", "project", "Shown in the Project as build, revision 1."},
		{"ses_far", "msg_f1", "project", "Shown in the Project as build, revision 1."},
	} {
		if got := toolText(t, f.put(ctx, w.session, w.message, "", w.scope, "build", scopedPanel("Build"))); got != w.want {
			t.Fatalf("%s was told %q, want %q", w.message, got, w.want)
		}
	}
	want := []string{
		"demo project  build ses_owner r1",
		"demo workspace " + f.main.ID + " build ses_owner r1",
		"far project  build ses_far r1",
	}
	if got := f.slots(t); !slices.Equal(got, want) {
		t.Fatalf("stored slots = %q, want %q", got, want)
	}

	body := surfaceJSON(nativeSurfaceRequest{Session: "ses_owner", Message: "msg_w2", Scope: "workspace", Slot: "build", Document: scopedPanel("Build")})
	before := f.calls.Load()
	for _, named := range [][]byte{
		bytes.Replace(body, []byte(`"session":`), []byte(`"project":"far","session":`), 1),
		bytes.Replace(body, []byte(`"session":`), []byte(`"workspace":"workspace-far","session":`), 1),
		bytes.Replace(body, []byte(`"session":`), []byte(`"Project":"far","session":`), 1),
		bytes.Replace(body, []byte(`"kind":`), []byte(`"project":"far","kind":`), 1),
		[]byte(`{"session":"ses_owner","message":"msg_remove-x","project":"far","scope":"project","slot":"build"}`),
	} {
		path := "/native/surfaces"
		if bytes.Contains(named, []byte("msg_remove")) {
			path += "/remove"
		}
		if got := f.post(ctx, path, named); got.err != nil || got.code != 400 {
			t.Fatalf("a request naming where to go returned %d: %s", got.code, named)
		}
	}
	if f.calls.Load() != before {
		t.Fatal("a request naming where to go reached the Provider")
	}
	if got := f.slots(t); !slices.Equal(got, want) {
		t.Fatalf("a refused request changed the slots: %q", got)
	}

	demo := f.panels(t, "demo", "")
	if len(demo) != 2 || demo[0].Scope != "project" || demo[0].Workspace != "" || demo[1].Scope != "workspace" ||
		demo[1].Workspace != f.main.ID || demo[0].Session != "provider~ses_owner" || demo[0].SessionTitle != "Session ses_owner" ||
		demo[0].SessionGone || demo[0].Revision != 1 || demo[0].State != "ready" || demo[0].Version == "" || demo[0].Message != "msg_p1" {
		t.Fatalf("demo's panels = %+v", demo)
	}
	if side := f.panels(t, "demo", f.side.ID); len(side) != 1 || side[0].Scope != "project" {
		t.Fatalf("side's Workspace shows %+v, want the Project's panel alone", side)
	}
	if far := f.panels(t, "far", ""); len(far) != 1 || far[0].Session != "provider~ses_far" {
		t.Fatalf("far's panels = %+v", far)
	}
	for _, path := range []string{"/api/projects/demo/surfaces?workspace=missing", "/api/projects/missing/surfaces"} {
		if code := f.api("GET", path, nil).Code; code != 404 {
			t.Fatalf("%s returned %d", path, code)
		}
	}

	// The timeline is unchanged: a panel is not listed in it, and a
	// session's own surface has no scope or slot.
	toolText(t, f.post(ctx, "/native/surfaces", surfaceJSON(surfaceTableRequest("plain"))))
	timeline := f.browser("ses_owner", "", "GET", nil)
	if listed := surfaceList(t, timeline); len(listed) != 1 || listed[0].Kind != "table" {
		t.Fatalf("the timeline lists %+v", listed)
	}
	if raw := timeline.Body.Bytes(); bytes.Contains(raw, []byte(`"scope"`)) || bytes.Contains(raw, []byte(`"slot"`)) {
		t.Fatalf("a session's surface gained a scope: %s", raw)
	}

	// Each write tells the browsers which panel changed, by IDs alone.
	events := f.scopedEvents()
	if len(events) != 3 {
		t.Fatalf("%d scoped-surface events, want 3", len(events))
	}
	for i, e := range events {
		var data map[string]string
		if err := json.Unmarshal(e.Data, &data); err != nil || e.Key != "" || len(data) != 4 || data["id"] == "" {
			t.Fatalf("event %d = %q %s", i, e.Key, e.Data)
		}
		if i == 2 && (data["project"] != "far" || data["scope"] != "project" || data["workspace"] != "") {
			t.Fatalf("far's event = %s", e.Data)
		}
	}
}

// A later write to a slot, by any session of its Workspace, is the slot's
// next revision with a new version. A button press or a removal made against
// an older version is refused, and a button queues its prompt, once, for the
// session that wrote the revision shown.
func TestAWriteToASlotIsItsNextRevision(t *testing.T) {
	f := createScopedFixture(t)
	ctx := context.Background()
	rerun, skip, notes := surfaceAction{ID: "rerun", Label: "Re-run checks"}, surfaceAction{ID: "skip", Label: "Skip"}, surfaceAction{ID: "notes", Label: "Write notes"}
	toolText(t, f.put(ctx, "ses_owner", "msg_c1", "", "workspace", "checks", scopedPanel("Checks"), rerun, skip))
	first := f.panels(t, "demo", f.main.ID)[0]
	if got := toolText(t, f.put(ctx, "ses_other", "msg_c2", "", "workspace", "checks", scopedPanel("Checks again"), rerun, notes)); got != "Shown in the Workspace as checks, revision 2." {
		t.Fatalf("the second write was told %q", got)
	}
	// Another Workspace has a slot of that name of its own.
	if got := toolText(t, f.put(ctx, "ses_side", "msg_c3", "", "workspace", "checks", scopedPanel("Side checks"))); got != "Shown in the Workspace as checks, revision 1." {
		t.Fatalf("side's write was told %q", got)
	}
	panels := f.panels(t, "demo", f.main.ID)
	second := panels[0]
	if len(panels) != 1 || second.ID != first.ID || second.Revision != 2 || second.Version == first.Version ||
		second.Session != "provider~ses_other" || second.Message != "msg_c2" || second.Created != first.Created ||
		second.Updated < first.Updated || second.Title != "Checks again" || !slices.Equal(second.Actions, []surfaceAction{rerun, notes}) {
		t.Fatalf("revision 2 = %+v (revision 1 = %+v)", second, first)
	}
	if messages := surfaceJSON(second.Messages); !bytes.Contains(messages, []byte(`"event":{"name":"notes"}`)) ||
		!bytes.Contains(messages, []byte(`"text":"Write notes"`)) || bytes.Contains(messages, []byte(`"skip"`)) {
		t.Fatalf("the A2UI messages do not carry the buttons of revision 2: %s", messages)
	}

	for _, refused := range []struct {
		name string
		w    *httptest.ResponseRecorder
		want int
	}{
		{"a press of revision 1", f.press(first.ID, first.Version, "rerun", pressID(1)), 409},
		{"a removal of revision 1", f.api("DELETE", "/api/surfaces/"+first.ID+"?version="+first.Version, nil), 409},
		{"a removal without a version", f.api("DELETE", "/api/surfaces/"+first.ID, nil), 400},
		{"a button revision 2 does not have", f.press(first.ID, second.Version, "skip", pressID(2)), 400},
		{"a request ID that is no prompt ID", f.press(first.ID, second.Version, "rerun", "press one"), 400},
		{"a press of no surface", f.press("surface-missing", second.Version, "rerun", pressID(3)), 404},
	} {
		if refused.w.Code != refused.want {
			t.Fatalf("%s returned %d, want %d: %s", refused.name, refused.w.Code, refused.want, refused.w.Body)
		}
	}
	if queued := f.queued(t); len(queued) != 0 {
		t.Fatalf("a refused press queued %+v", queued)
	}

	pressed := f.press(first.ID, second.Version, "rerun", pressID(4))
	var sent struct{ Session, ID string }
	if pressed.Code != 200 || json.Unmarshal(pressed.Body.Bytes(), &sent) != nil || sent.Session != "provider~ses_other" || sent.ID != pressID(4) {
		t.Fatalf("the press returned %d %s", pressed.Code, pressed.Body)
	}
	if again := f.press(first.ID, second.Version, "rerun", pressID(4)); again.Code != 200 {
		t.Fatalf("the repeated press returned %d", again.Code)
	}
	if other := f.press(first.ID, second.Version, "notes", pressID(4)); other.Code != 409 {
		t.Fatalf("another button under the same request ID returned %d", other.Code)
	}
	queued := f.queued(t)
	const prompt = `[ez-code surface action] The user pressed "Re-run checks" (action rerun) on the workspace surface "Checks again" in the slot checks, revision 2.`
	if len(queued) != 1 || queued[0].ID != pressID(4) || queued[0].Session != "provider~ses_other" || queued[0].Project != "demo" ||
		queued[0].Workspace != f.main.ID || queued[0].Epoch != f.p.epoch || queued[0].Generation != f.s.generation ||
		queued[0].State != "waiting" || queued[0].Text != prompt {
		t.Fatalf("queued = %+v", queued)
	}

	if code := f.api("DELETE", "/api/surfaces/"+first.ID+"?version="+second.Version, nil).Code; code != 204 {
		t.Fatalf("the removal returned %d", code)
	}
	if panels := f.panels(t, "demo", f.main.ID); len(panels) != 0 {
		t.Fatalf("a removed slot is still shown: %+v", panels)
	}
	if code := f.api("DELETE", "/api/surfaces/"+first.ID+"?version="+second.Version, nil).Code; code != 404 {
		t.Fatalf("a second removal returned %d", code)
	}
	if code := f.press(first.ID, second.Version, "rerun", pressID(5)).Code; code != 404 {
		t.Fatalf("a press of a removed slot returned %d", code)
	}
	if side := f.panels(t, "demo", f.side.ID); len(side) != 1 || side[0].Title != "Side checks" {
		t.Fatalf("removing main's slot changed side's: %+v", side)
	}
}

// What a request may put where is bounded, each refusal says why, and none
// of the refused requests below reaches the Provider.
func TestScopedSurfaceRequestsStayWithinTheirBounds(t *testing.T) {
	f := createScopedFixture(t)
	ctx := context.Background()
	files := map[string]surfaceDocument{}
	for _, kind := range []string{"file", "diff", "code"} {
		doc := scopedPanel("Files")
		doc.Blocks = []surfaceBlock{{Kind: kind, Label: "Main", Path: "main.go"}}
		files[kind] = doc
	}
	five := []surfaceAction{{"a", "A"}, {"b", "B"}, {"c", "C"}, {"d", "D"}, {"e", "E"}}
	before := f.calls.Load()
	for _, bad := range []struct {
		request nativeSurfaceRequest
		reason  string
	}{
		{nativeSurfaceRequest{Scope: "global", Slot: "build"}, "scope must be"},
		{nativeSurfaceRequest{Scope: "workspace"}, "needs a slot"},
		{nativeSurfaceRequest{Scope: "workspace", Slot: "../build"}, "needs a slot"},
		{nativeSurfaceRequest{Scope: "workspace", Slot: "-build"}, "needs a slot"},
		{nativeSurfaceRequest{Scope: "workspace", Slot: strings.Repeat("b", 49)}, "needs a slot"},
		{nativeSurfaceRequest{Scope: "workspace", Slot: "two words"}, "needs a slot"},
		{nativeSurfaceRequest{Slot: "build"}, "belong to a workspace or project surface"},
		{nativeSurfaceRequest{Scope: "session", Actions: []surfaceAction{{"go", "Go"}}}, "belong to a workspace or project surface"},
		{nativeSurfaceRequest{Scope: "workspace", Slot: "build", Actions: five}, "at most 4 actions"},
		{nativeSurfaceRequest{Scope: "workspace", Slot: "build", Actions: []surfaceAction{{"go", "Go"}, {"Go", "Again"}}}, "at most 4 actions"},
		{nativeSurfaceRequest{Scope: "workspace", Slot: "build", Actions: []surfaceAction{{"1go", "Go"}}}, "at most 4 actions"},
		{nativeSurfaceRequest{Scope: "workspace", Slot: "build", Actions: []surfaceAction{{"go", " "}}}, "at most 4 actions"},
		{nativeSurfaceRequest{Scope: "workspace", Slot: "build", Actions: []surfaceAction{{"go", "Go"}}, Call: "bad", Document: scopedForm("Ask")}, "a form has no actions"},
		{nativeSurfaceRequest{Scope: "project", Slot: "build", Document: files["file"]}, "no file, diff or code blocks"},
		{nativeSurfaceRequest{Scope: "project", Slot: "build", Document: files["diff"]}, "no file, diff or code blocks"},
		{nativeSurfaceRequest{Scope: "project", Slot: "build", Document: files["code"]}, "no file, diff or code blocks"},
	} {
		request := bad.request
		request.Session, request.Message = "ses_owner", "msg_bad"
		if request.Document.Kind == "" {
			request.Document = scopedPanel("Build")
		}
		got := f.post(ctx, "/native/surfaces", surfaceJSON(request))
		if got.err != nil || got.code != 400 || !bytes.Contains(got.body, []byte(bad.reason)) {
			t.Fatalf("%+v returned %d %q, want 400 saying %q", request, got.code, got.body, bad.reason)
		}
	}
	if f.calls.Load() != before {
		t.Fatal("a refused request reached the Provider")
	}
	// A Workspace's panel may show a file: it has a folder to open it in.
	toolText(t, f.put(ctx, "ses_owner", "msg_files", "", "workspace", "files", files["file"]))

	removal := surfaceJSON(nativeSurfaceRemoval{Session: "ses_owner", Message: "msg_remove-big", Scope: "workspace", Slot: strings.Repeat("s", surfaceRemovalLimit)})
	if got := f.post(ctx, "/native/surfaces/remove", removal); got.code != 413 {
		t.Fatalf("an oversized removal returned %d", got.code)
	}
	if code := f.press("surface-any", "version", "go", strings.Repeat("0", surfaceActionLimit)).Code; code != 413 {
		t.Fatalf("an oversized press returned %d", code)
	}
	oversized := surfaceAnswer{Action: "submit", Version: "version", Values: map[string]string{"choice": strings.Repeat("a", surfaceAnswerLimit)}}
	if code := f.api("POST", "/api/surfaces/surface-any/answer", oversized).Code; code != 413 {
		t.Fatalf("an oversized answer returned %d", code)
	}

	// Twelve slots in a Workspace; a slot already there still takes a new
	// revision, and the Project's slots are counted apart.
	for i := range scopedSurfaceSlots - 1 {
		toolText(t, f.put(ctx, "ses_owner", fmt.Sprintf("msg_slot%d", i), "", "workspace", fmt.Sprintf("slot-%d", i), scopedPanel("Slot")))
	}
	if got := f.put(ctx, "ses_owner", "msg_slotmore", "", "workspace", "one-more", scopedPanel("Slot")); got.code != 429 {
		t.Fatalf("a 13th slot returned %d %s", got.code, got.body)
	}
	toolText(t, f.put(ctx, "ses_owner", "msg_again", "", "workspace", "slot-0", scopedPanel("Slot")))
	toolText(t, f.put(ctx, "ses_owner", "msg_proj", "", "project", "one-more", scopedPanel("Slot")))

	// One Native message writes at most four times, each call once.
	for i := 1; i <= scopedSurfaceWrites; i++ {
		toolText(t, f.put(ctx, "ses_other", "msg_burst", fmt.Sprintf("burst-%d", i), "project", "burst", scopedPanel("Burst")))
	}
	if got := f.put(ctx, "ses_other", "msg_burst", "burst-5", "project", "burst", scopedPanel("Burst")); got.code != 429 {
		t.Fatalf("a 5th write of one message returned %d %s", got.code, got.body)
	}
	if got := f.put(ctx, "ses_other", "msg_burst", "burst-1", "project", "burst", scopedPanel("Burst")); got.code != 409 {
		t.Fatalf("a call that wrote before returned %d %s", got.code, got.body)
	}
	if slots := f.slots(t); !slices.Contains(slots, "demo project  burst ses_other r4") {
		t.Fatalf("refused writes changed the slot: %q", slots)
	}

	// A form in a slot counts as the session's one pending form.
	formCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan surfaceHTTPResult, 1)
	go func() { done <- f.put(formCtx, "ses_owner", "msg_ask", "ask", "project", "ask", scopedForm("Ask")) }()
	waitSurface(t, func() bool { return f.b.hasPending("demo", f.main.ID) })
	if got := f.post(ctx, "/native/surfaces", surfaceJSON(surfaceFormRequest("second"))); got.code != 429 {
		t.Fatalf("a session form beside a pending panel form returned %d", got.code)
	}
	if got := f.put(ctx, "ses_owner", "msg_ask2", "ask2", "workspace", "ask2", scopedForm("Ask")); got.code != 429 {
		t.Fatalf("a second panel form of the session returned %d", got.code)
	}
	cancel()
	<-done
	waitSurface(t, func() bool { return !f.b.hasPending("", "") })
}

// A read-only review session shows surfaces in its own timeline alone, as
// the registry or its Native metadata marks it.
func TestAReadOnlyReviewWritesNoPanel(t *testing.T) {
	f := createScopedFixture(t)
	ctx := context.Background()
	for _, scope := range []string{"workspace", "project"} {
		got := f.put(ctx, "ses_review", "msg_r"+scope, "", scope, "review", scopedPanel("Review"))
		if got.code != 403 || !bytes.Contains(got.body, []byte("read-only review")) {
			t.Fatalf("a review's %s write returned %d %q", scope, got.code, got.body)
		}
	}
	if got := f.remove(ctx, "ses_review", "msg_remove-r", "workspace", "review"); got.code != 403 {
		t.Fatalf("a review's removal returned %d", got.code)
	}
	toolText(t, f.put(ctx, "ses_review", "msg_rs", "", "", "", scopedPanel("Review")))
	f.s.mu.Lock()
	f.s.reviews[archiveKey{"demo", f.main.ID, "provider~ses_other"}] = true
	f.s.mu.Unlock()
	if got := f.put(ctx, "ses_other", "msg_ro", "", "project", "review", scopedPanel("Review")); got.code != 403 {
		t.Fatalf("a registry-marked review's write returned %d", got.code)
	}
	if slots := f.slots(t); len(slots) != 0 {
		t.Fatalf("a review wrote %q", slots)
	}
}

// A form in a slot waits in its writer's call. It is answered once, from the
// panel or from the writer's timeline (where a v0.9.0 web answers it), and
// only its fallback is kept.
func TestAFormInASlotIsAnsweredOnceThroughEitherRoute(t *testing.T) {
	f := createScopedFixture(t)
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	done := make(chan surfaceHTTPResult, 1)
	go func() {
		done <- f.put(ctx, "ses_owner", "msg_approve", "approve", "project", "approve", scopedForm("Approve"))
	}()
	var form scopedSurfaceView
	waitSurface(t, func() bool {
		panels := f.panels(t, "demo", "")
		if len(panels) == 1 && panels[0].State == "pending" {
			form = panels[0]
			return true
		}
		return false
	})
	if form.Version == "" || form.Document == nil || len(form.Document.Fields) != 1 || !bytes.Contains(surfaceJSON(form.Messages), []byte("/values/choice")) {
		t.Fatalf("the pending form is not answerable: %+v", form)
	}
	timeline := surfaceList(t, f.browser("ses_owner", "", "GET", nil))
	if len(timeline) != 1 || timeline[0].ID != form.ID || timeline[0].State != "pending" || timeline[0].Version != form.Version ||
		timeline[0].Scope != "project" || timeline[0].Slot != "approve" {
		t.Fatalf("the writer's timeline lists %+v", timeline)
	}
	if other := surfaceList(t, f.browser("ses_other", "", "GET", nil)); len(other) != 0 {
		t.Fatalf("another session lists %+v", other)
	}
	if !f.b.hasPending("demo", f.main.ID) {
		t.Fatal("the pending form does not hold its Workspace")
	}
	answer := surfaceAnswer{Action: "submit", Version: form.Version, Values: map[string]string{"choice": "ship it"}}
	for _, refused := range []struct {
		answer surfaceAnswer
		want   int
	}{
		{surfaceAnswer{Action: "submit", Version: "stale", Values: answer.Values}, 409},
		{surfaceAnswer{Action: "submit", Version: form.Version, Values: map[string]string{"other": "x"}}, 400},
		{surfaceAnswer{Action: "openUrl", Version: form.Version, Values: answer.Values}, 400},
	} {
		if code := f.api("POST", "/api/surfaces/"+form.ID+"/answer", refused.answer).Code; code != refused.want {
			t.Fatalf("%+v returned %d, want %d", refused.answer, code, refused.want)
		}
	}
	codes := make(chan int, 2)
	go func() { codes <- f.api("POST", "/api/surfaces/"+form.ID+"/answer", answer).Code }()
	go func() { codes <- f.browser("ses_owner", "/"+form.ID+"/answer", "POST", answer).Code }()
	if first, second := <-codes, <-codes; min(first, second) != 204 || max(first, second) != 409 {
		t.Fatalf("the two routes returned %d and %d", first, second)
	}
	if text := toolText(t, <-done); text != `{"answers":{"choice":"ship it"}}` {
		t.Fatalf("the writer's call returned %q", text)
	}
	waitSurface(t, func() bool { return !f.b.hasPending("", "") })
	panels := f.panels(t, "demo", "")
	content := surfaceJSON(panels)
	if len(panels) != 1 || panels[0].State != "retired" || panels[0].Document.Fields != nil || bytes.Contains(content, []byte("ship it")) ||
		bytes.Contains(content, []byte("TextField")) || !bytes.Contains(content, []byte("Reply in text.")) {
		t.Fatalf("the answered form still shows its fields or answer: %s", content)
	}
	if code := f.api("POST", "/api/surfaces/"+form.ID+"/answer", answer).Code; code != 409 {
		t.Fatalf("a late answer returned %d", code)
	}
	// Every browser heard that the form started and stopped waiting, for the
	// status surface.
	if got := f.formEvents(t); !slices.Equal(got, []string{"provider~ses_owner", "provider~ses_owner"}) {
		t.Fatalf("surface-forms events = %q", got)
	}
	if code := f.api("POST", "/api/surfaces/surface-missing/answer", answer).Code; code != 404 {
		t.Fatalf("an answer to no surface returned %d", code)
	}
	var stored string
	if err := f.s.registry.db.QueryRow("SELECT document FROM scoped_surfaces WHERE id=?", form.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "choice") || strings.Contains(stored, "ship it") {
		t.Fatalf("the store kept a field or the answer: %s", stored)
	}
}

// A form whose slot is written again or removed is answered by nobody: its
// call ends saying why. A Daemon restart retires it and keeps the fallback.
func TestAFormInASlotEndsWithItsSlot(t *testing.T) {
	f := createScopedFixture(t)
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	ask := func(ctx context.Context, message string) (scopedSurfaceView, chan surfaceHTTPResult) {
		t.Helper()
		done := make(chan surfaceHTTPResult, 1)
		go func() {
			done <- f.put(ctx, "ses_owner", message, strings.TrimPrefix(message, "msg_"), "workspace", "ask", scopedForm("Ask"))
		}()
		var form scopedSurfaceView
		waitSurface(t, func() bool {
			for _, panel := range f.panels(t, "demo", f.main.ID) {
				if panel.Slot == "ask" && panel.State == "pending" {
					form = panel
					return true
				}
			}
			return false
		})
		return form, done
	}
	late := func(form scopedSurfaceView) surfaceAnswer {
		return surfaceAnswer{Action: "submit", Version: form.Version, Values: map[string]string{"choice": "late"}}
	}

	form, done := ask(ctx, "msg_ask1")
	toolText(t, f.put(ctx, "ses_other", "msg_over", "", "workspace", "ask", scopedPanel("Replaced")))
	if text := toolText(t, <-done); text != "The surface in the workspace slot ask was replaced before the user answered." {
		t.Fatalf("the replaced form's call returned %q", text)
	}
	if f.b.hasPending("", "") {
		t.Fatal("the replaced form is still pending")
	}
	if code := f.api("POST", "/api/surfaces/"+form.ID+"/answer", late(form)).Code; code != 409 {
		t.Fatalf("an answer to the replaced form returned %d", code)
	}

	form, done = ask(ctx, "msg_ask2")
	if code := f.api("DELETE", "/api/surfaces/"+form.ID+"?version="+form.Version, nil).Code; code != 204 {
		t.Fatalf("the user's removal returned %d", code)
	}
	if text := toolText(t, <-done); text != "The user removed the surface before answering." {
		t.Fatalf("the removed form's call returned %q", text)
	}

	_, done = ask(ctx, "msg_ask3")
	if text := toolText(t, f.remove(ctx, "ses_other", "msg_remove-1", "workspace", "ask")); text != "Removed the surface in the slot ask from the Workspace." {
		t.Fatalf("the removal was told %q", text)
	}
	if text := toolText(t, <-done); text != "The surface in the workspace slot ask was removed before the user answered." {
		t.Fatalf("the form removed by an agent returned %q", text)
	}
	if got := f.formEvents(t); len(got) != 6 {
		t.Fatalf("three forms that started and ended made %d surface-forms events: %q", len(got), got)
	}
	if text := toolText(t, f.remove(ctx, "ses_other", "msg_remove-2", "workspace", "ask")); text != "The Workspace has no surface in the slot ask." {
		t.Fatalf("a removal of an empty slot was told %q", text)
	}
	// A removal is taken from an ez_surface_remove call alone, a write from
	// an ez_surface call alone.
	if got := f.remove(ctx, "ses_other", "msg_notremove", "workspace", "ask"); got.code != 409 {
		t.Fatalf("a removal from an ez_surface call returned %d", got.code)
	}
	if got := f.put(ctx, "ses_other", "msg_remove-3", "", "workspace", "ask", scopedPanel("Ask")); got.code != 409 {
		t.Fatalf("a write from an ez_surface_remove call returned %d", got.code)
	}

	waiting, cancel := context.WithCancel(ctx)
	defer cancel()
	form, done = ask(waiting, "msg_ask4")
	restarted := f
	mux := http.NewServeMux()
	newSurfaceBroker(f.s).routes(mux)
	restarted.mux = mux
	panels := restarted.panels(t, "demo", f.main.ID)
	if len(panels) != 1 || panels[0].State != "retired" || panels[0].Document.Fields != nil || panels[0].Fallback != "Reply in text." {
		t.Fatalf("after a restart the form shows %+v", panels)
	}
	if code := restarted.api("POST", "/api/surfaces/"+form.ID+"/answer", late(form)).Code; code != 409 {
		t.Fatalf("after a restart an answer returned %d", code)
	}
	cancel()
	<-done
}

// A slot ages out 30 days after its last write: it is no longer listed or
// counted, it no longer takes one of the twelve places, and the next write
// to the panel removes it.
func TestASlotAgesOutThirtyDaysAfterItsLastWrite(t *testing.T) {
	f := createScopedFixture(t)
	ctx := context.Background()
	toolText(t, f.put(ctx, "ses_owner", "msg_old", "", "workspace", "old", scopedPanel("Old")))
	toolText(t, f.put(ctx, "ses_owner", "msg_new", "", "workspace", "new", scopedPanel("New")))
	old := time.Now().Add(-surfaceLifetime - 24*time.Hour).UnixMilli()
	if _, err := f.s.registry.db.Exec("UPDATE scoped_surfaces SET created=?,updated=? WHERE slot='old'", old, old); err != nil {
		t.Fatal(err)
	}
	if panels := f.panels(t, "demo", f.main.ID); len(panels) != 1 || panels[0].Slot != "new" {
		t.Fatalf("listed after 30 days: %+v", panels)
	}
	var status struct {
		Projects map[string]struct{ Surfaces int }
	}
	if w := f.api("GET", "/api/surfaces/status", nil); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil || status.Projects["demo"].Surfaces != 1 {
		t.Fatalf("counted after 30 days: %d %s", w.Code, w.Body)
	}
	for i := range scopedSurfaceSlots - 1 {
		toolText(t, f.put(ctx, "ses_owner", fmt.Sprintf("msg_more%d", i), "", "workspace", fmt.Sprintf("more-%d", i), scopedPanel("More")))
	}
	if slots := f.slots(t); len(slots) != scopedSurfaceSlots || slices.ContainsFunc(slots, func(s string) bool { return strings.Contains(s, " old ") }) {
		t.Fatalf("after twelve writes the store holds %q", slots)
	}
}

// One stored slot this release cannot show (a later release wrote it, and a
// rollback kept the store) leaves the Project's other panels listed; the
// agent can still remove it by its name.
func TestAPanelTheDaemonCannotReadLeavesTheOthersListed(t *testing.T) {
	f := createScopedFixture(t)
	ctx := context.Background()
	toolText(t, f.put(ctx, "ses_owner", "msg_good", "", "workspace", "good", scopedPanel("Good")))
	later := `{"kind":"panel","title":"Later","fallback":"A block this release does not know.","blocks":[{"kind":"hologram","label":"New"}]}`
	now := time.Now().UnixMilli()
	if _, err := f.s.registry.db.Exec("INSERT INTO scoped_surfaces("+scopedColumns+`) VALUES('surface-later','workspace','demo',?,'later','provider','ses_owner','msg','call','epoch',1,'version',?,?,?,'[]')`,
		f.main.ID, now, now, later); err != nil {
		t.Fatal(err)
	}
	if panels := f.panels(t, "demo", f.main.ID); len(panels) != 1 || panels[0].Slot != "good" {
		t.Fatalf("the Project's list = %+v", panels)
	}
	if text := toolText(t, f.remove(ctx, "ses_owner", "msg_remove-later", "workspace", "later")); text != "Removed the surface in the slot later from the Workspace." {
		t.Fatalf("the removal was told %q", text)
	}
	if slots := f.slots(t); len(slots) != 1 {
		t.Fatalf("after the removal the store holds %q", slots)
	}
}

// A button's prompt goes to the session that wrote the surface and nowhere
// else: when its queue is full it is refused, and when the session is gone
// the panel stays, shows it gone, and refuses the button.
func TestAButtonSendsItsPromptOnlyToItsWriter(t *testing.T) {
	f := createScopedFixture(t)
	ctx := context.Background()
	toolText(t, f.put(ctx, "ses_owner", "msg_b1", "", "project", "deploy", scopedPanel("Deploy"), surfaceAction{ID: "go", Label: "Deploy now"}))
	panel := f.panels(t, "demo", "")[0]
	for i := range 32 {
		if _, err := f.s.registry.db.Exec("INSERT INTO prompt_queue("+queueColumns+",position) VALUES(?,?,?,?,?,?,?,'waiting',1,?)",
			fmt.Sprintf("full-%02d", i), "provider~ses_owner", "demo", f.main.ID, f.p.epoch, f.s.generation, "queued", i); err != nil {
			t.Fatal(err)
		}
	}
	if code := f.press(panel.ID, panel.Version, "go", pressID(1)).Code; code != 429 {
		t.Fatalf("a press into a full queue returned %d", code)
	}
	if _, err := f.s.registry.db.Exec("DELETE FROM prompt_queue"); err != nil {
		t.Fatal(err)
	}
	f.s.mu.Lock()
	delete(f.s.sessions, "provider~ses_owner")
	f.s.mu.Unlock()
	panels := f.panels(t, "demo", "")
	if len(panels) != 1 || !panels[0].SessionGone || panels[0].SessionTitle != "" || panels[0].Session != "provider~ses_owner" {
		t.Fatalf("the panel of a gone writer = %+v", panels)
	}
	if w := f.press(panel.ID, panel.Version, "go", pressID(2)); w.Code != 410 {
		t.Fatalf("a press for a gone writer returned %d %s", w.Code, w.Body)
	}
	if queued := f.queued(t); len(queued) != 0 {
		t.Fatalf("a refused press queued %+v", queued)
	}
}

// A Workspace's panels go when it is detached, a Project's and its
// Workspaces' when it is unregistered, and what a release that does not know
// the table left behind goes when the store is next opened.
func TestPanelsGoWithTheirWorkspaceAndProject(t *testing.T) {
	root := t.TempDir()
	main, linked := lifecycleWorktrees(t, root)
	plain := filepath.Join(root, "plain")
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	reg, _, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { reg.db.Close() }()
	project, err := reg.register("main", main, "")
	if err != nil {
		t.Fatal(err)
	}
	if project, err = reg.attachWorkspace(project.ID, linked, false); err != nil || len(project.Workspaces) != 2 {
		t.Fatalf("attach = %+v, %v", project, err)
	}
	other, err := reg.register("plain", plain, "")
	if err != nil {
		t.Fatal(err)
	}
	kept, detached := project.Workspaces[0], project.Workspaces[1]
	insert := func(id, scope, project, workspace string) {
		t.Helper()
		if _, err := reg.db.Exec("INSERT INTO scoped_surfaces("+scopedColumns+`) VALUES(?,?,?,?,'slot','provider','ses_owner','msg','call','epoch',1,'version',0,?,?,'[]')`,
			id, scope, project, workspace, time.Now().UnixMilli(), string(surfaceJSON(scopedPanel("Panel")))); err != nil {
			t.Fatal(err)
		}
	}
	left := func() []string {
		t.Helper()
		rows, err := reg.db.Query("SELECT id FROM scoped_surfaces ORDER BY id")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		ids := []string{}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		return ids
	}
	insert("a-project", "project", project.ID, "")
	insert("b-kept", "workspace", project.ID, kept.ID)
	insert("c-detached", "workspace", project.ID, detached.ID)
	insert("d-other", "project", other.ID, "")
	insert("e-other-workspace", "workspace", other.ID, other.Workspaces[0].ID)

	if _, err := reg.detachWorkspace(project.ID, detached.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := left(), []string{"a-project", "b-kept", "d-other", "e-other-workspace"}; !slices.Equal(got, want) {
		t.Fatalf("after the detach = %q, want %q", got, want)
	}

	insert("f-orphan-project", "project", "gone", "")
	insert("g-orphan-workspace", "workspace", project.ID, "workspace-gone")
	reg.db.Close()
	if reg, _, err = openProjects(root, ""); err != nil {
		t.Fatal(err)
	}
	if got, want := left(), []string{"a-project", "b-kept", "d-other", "e-other-workspace"}; !slices.Equal(got, want) {
		t.Fatalf("after opening the store again = %q, want %q", got, want)
	}

	if err := reg.unlink(project.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := left(), []string{"d-other", "e-other-workspace"}; !slices.Equal(got, want) {
		t.Fatalf("after the unregistration = %q, want %q", got, want)
	}
}

// The status surface is a panel an agent could have written: at most 16
// blocks whatever the number of sessions, every title on one line within a
// block's limit, and every row it points to a session that waits.
func TestTheStatusSurfaceIsAValidPanelForAnyNumberOfSessions(t *testing.T) {
	f := createScopedFixture(t)
	ctx := context.Background()
	toolText(t, f.put(ctx, "ses_other", "msg_s1", "", "project", "one", scopedPanel("One")))
	toolText(t, f.put(ctx, "ses_other", "msg_s2", "", "workspace", "two", scopedPanel("Two")))
	// A form in a slot and one in a session's timeline wait.
	waiting, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan surfaceHTTPResult, 2)
	go func() { done <- f.put(waiting, "ses_owner", "msg_ask", "ask", "project", "ask", scopedForm("Ask")) }()
	go func() { done <- f.put(waiting, "ses_side", "msg_side", "side", "", "", scopedForm("Side")) }()
	waitSurface(t, func() bool { return f.b.hasPending("demo", f.main.ID) && f.b.hasPending("demo", f.side.ID) })
	if got := f.formEvents(t); len(got) != 2 || !slices.Contains(got, "provider~ses_owner") || !slices.Contains(got, "provider~ses_side") {
		t.Fatalf("two forms that wait made the surface-forms events %q", got)
	}

	long := strings.Repeat("긴 제목\n", 80)
	f.s.mu.Lock()
	for i := range 200 {
		key := fmt.Sprintf("provider~ses_many_%03d", i)
		project, workspace := "demo", f.main.ID
		if i%2 == 1 {
			project, workspace = "far", f.farMain.ID
		}
		title := long
		if i == 7 {
			title = "\xffbroken\x00title"
		}
		f.s.sessions[key] = Session{Key: key, Native: key[len("provider~"):], Provider: "provider", Project: project, Workspace: workspace,
			Title: title, Updated: int64(i), Attention: Attention{Permissions: i % 3, Questions: i % 2, Known: i%5 != 0}}
	}
	var permissions, questions, unknown, rows int
	for _, session := range f.s.sessions {
		permissions, questions = permissions+session.Attention.Permissions, questions+session.Attention.Questions
		if !session.Attention.Known {
			unknown++
		}
		if session.Attention.Permissions+session.Attention.Questions > 0 || !session.Attention.Known ||
			session.Key == "provider~ses_owner" || session.Key == "provider~ses_side" {
			rows++
		}
	}
	f.s.mu.Unlock()

	w := f.api("GET", "/api/surfaces/status", nil)
	var status struct {
		Document surfaceDocument
		Messages []obj
		Targets  map[string]string
		Revision uint64
		Projects map[string]struct{ Surfaces, Pending int }
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil {
		t.Fatalf("status read %d: %s", w.Code, w.Body)
	}
	doc := status.Document
	if !doc.valid() || doc.Kind != "panel" || len(doc.Blocks) != 16 || doc.Title != "전체 상태" {
		t.Fatalf("the status surface is no valid panel: %+v", doc)
	}
	for i, want := range []struct{ label, text string }{
		{"권한 요청", fmt.Sprint(permissions)}, {"질문", fmt.Sprint(questions)}, {"입력 대기", "2"}, {"요청 확인 중", fmt.Sprint(unknown)},
	} {
		if block := doc.Blocks[i]; block.Kind != "metric" || block.Label != want.label || block.Text != want.text {
			t.Fatalf("count %d = %+v, want %+v", i, block, want)
		}
	}
	if want := fmt.Sprintf("권한 요청 %d, 질문 %d, 입력 대기 2, 요청 확인 중 %d", permissions, questions, unknown); doc.Fallback != want {
		t.Fatalf("fallback = %q, want %q", doc.Fallback, want)
	}
	if len(status.Targets) != statusSurfaceRows-1 {
		t.Fatalf("%d targets, want %d", len(status.Targets), statusSurfaceRows-1)
	}
	f.s.mu.Lock()
	for block, key := range status.Targets {
		var index int
		if _, err := fmt.Sscanf(block, "block_%d", &index); err != nil || index < 4 || index >= 15 || doc.Blocks[index].Kind != "status" {
			t.Fatalf("target %s -> %s is no status row", block, key)
		}
		if session, ok := f.s.sessions[key]; !ok || session.Attention.Permissions+session.Attention.Questions == 0 &&
			session.Key != "provider~ses_owner" && session.Key != "provider~ses_side" {
			t.Fatalf("target %s -> %s waits for nothing", block, key)
		}
	}
	f.s.mu.Unlock()
	if rest := doc.Blocks[15]; rest.Kind != "text" || rest.Label != fmt.Sprintf("그 밖의 세션 %d개", rows-(statusSurfaceRows-1)) {
		t.Fatalf("the last block = %+v, want the %d sessions not shown", rest, rows-(statusSurfaceRows-1))
	}
	// The most waiting first (two permissions and a question), the latest
	// among them.
	if first := status.Targets["block_4"]; first != "provider~ses_many_197" {
		t.Fatalf("the first row is %s", first)
	}
	if demo, far := status.Projects["demo"], status.Projects["far"]; demo.Surfaces != 3 || demo.Pending != 2 || far.Surfaces != 0 || far.Pending != 0 {
		t.Fatalf("Project counts = %+v", status.Projects)
	}
	if messages := surfaceJSON(status.Messages); !bytes.Contains(messages, []byte(`"surfaceId":"status"`)) || !bytes.Contains(messages, []byte(surfaceCatalogID)) {
		t.Fatalf("the status messages are no A2UI surface: %s", messages)
	}
	cancel()
	<-done
	<-done

	empty := createScopedFixture(t)
	empty.s.mu.Lock()
	clear(empty.s.sessions)
	empty.s.mu.Unlock()
	if doc, _ := empty.b.statusSurface(nil)["document"].(surfaceDocument); !doc.valid() || len(doc.Blocks) != 4 {
		t.Fatalf("with no session the status surface = %+v", doc)
	}
}

func TestStatusLabelsFitABlock(t *testing.T) {
	for _, value := range []string{strings.Repeat("가", 200), strings.Repeat("a", 300), "\xff\xfe", "  \n\t ", "line\nbreak\x00"} {
		label := statusLabel(value, "없음", 240)
		if !surfaceLabel(label) || !utf8.ValidString(label) || strings.ContainsAny(label, "\n\x00") {
			t.Fatalf("statusLabel(%q) = %q", value, label)
		}
	}
	if got := statusLabel(strings.Repeat("가", 200), "없음", 240); !strings.HasSuffix(got, "…") || len(got) > 240 {
		t.Fatalf("a long title became %q", got)
	}
	if got := statusLabel(" \n ", "없음", 240); got != "없음" {
		t.Fatalf("an empty title became %q", got)
	}
}

// The browser learns of scoped surfaces from the Daemon; a new Gateway does
// not require them of its Daemon, and names their routes in its logs.
func TestTheDaemonAnnouncesScopedSurfaces(t *testing.T) {
	if !slices.Contains(daemonFeatures, "scoped-surfaces-v1") {
		t.Fatal("scoped-surfaces-v1 is not announced")
	}
	if slices.Contains(gatewayFeatures, "scoped-surfaces-v1") {
		t.Fatal("the Gateway requires scoped-surfaces-v1 of its Daemon")
	}
	if !gatewayAreas["surfaces"] {
		t.Fatal("the Gateway does not name /api/surfaces when the Daemon is out of reach")
	}
}

// Native asks before running a tool it has no rule for; the overlay lets the
// agent use all of ez-code's.
func TestTheToolOverlayAllowsTheToolsOfEzCode(t *testing.T) {
	profile := t.TempDir()
	if err := os.Mkdir(filepath.Join(profile, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	env, err := prepareNativeSurfaceTool(Config{Protocol: "v2", Profile: profile}, "/tmp/private.sock", strings.Repeat("proof", 12))
	if err != nil {
		t.Fatal(err)
	}
	var overlay struct {
		Permissions []struct{ Action, Resource, Effect string }
	}
	i := slices.IndexFunc(env, func(s string) bool { return strings.HasPrefix(s, "OPENCODE_CONFIG_CONTENT=") })
	if i < 0 || json.Unmarshal([]byte(strings.TrimPrefix(env[i], "OPENCODE_CONFIG_CONTENT=")), &overlay) != nil {
		t.Fatalf("no overlay in %q", env)
	}
	allowed := []string{"ez_surface", "ez_surface_remove"}
	for _, tool := range tasks.Tools() {
		allowed = append(allowed, tool.Name)
	}
	for _, tool := range allowed {
		if !slices.ContainsFunc(overlay.Permissions, func(p struct{ Action, Resource, Effect string }) bool {
			return p.Action == tool && p.Resource == "*" && p.Effect == "allow"
		}) {
			t.Fatalf("the overlay does not allow %s: %+v", tool, overlay.Permissions)
		}
	}
	source, err := nativeSurfaceAssets.ReadFile("native_surface/server.mjs")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`ez_surface_remove`, `"session", "workspace", "project"`, `callSurfaceRemove`} {
		if !bytes.Contains(source, []byte(want)) {
			t.Fatalf("server.mjs does not contain %s", want)
		}
	}
}
