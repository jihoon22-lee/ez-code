package ade

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// trustNative is a Native double that keeps every request it was sent.
type trustNative struct {
	mu   sync.Mutex
	seen []string
	// loaded is what GET /api/debug/location answers, and own what GET
	// /api/location answers: the folder the serve was started in.
	loaded []string
	own    string
	// keeps makes it refuse to drop a location, and stuck to drop that one.
	keeps bool
	stuck string
	// on, when set, is told of each request before it is answered.
	on func(r *http.Request)
	// answers holds the answer to a GET of some paths.
	answers map[string]string
}

func (n *trustNative) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw := make([]byte, 0)
	if r.Body != nil {
		buf := make([]byte, 64<<10)
		size, _ := r.Body.Read(buf)
		raw = buf[:size]
	}
	n.mu.Lock()
	on := n.on
	n.mu.Unlock()
	if on != nil {
		on(r)
	}
	n.mu.Lock()
	query, _ := url.QueryUnescape(r.URL.RawQuery)
	n.seen = append(n.seen, r.Method+" "+r.URL.Path+"?"+query+" "+string(raw))
	if r.Method == http.MethodDelete && r.URL.Path == "/api/debug/location" {
		keeps := n.keeps || (n.stuck != "" && r.URL.Query().Get("location[directory]") == n.stuck)
		if !keeps {
			n.loaded = slices.DeleteFunc(slices.Clone(n.loaded), func(dir string) bool { return dir == r.URL.Query().Get("location[directory]") })
		}
		n.mu.Unlock()
		if keeps {
			http.Error(w, "kept", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	loaded, own, answer := n.loaded, n.own, n.answers[r.URL.Path]
	n.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet && answer != "" {
		_, _ = w.Write([]byte(answer))
		return
	}
	if r.URL.Path == "/api/location" {
		_ = json.NewEncoder(w).Encode(obj{"directory": own})
		return
	}
	if r.URL.Path == "/api/debug/location" {
		list := []obj{}
		for _, dir := range loaded {
			list = append(list, obj{"directory": dir})
		}
		_ = json.NewEncoder(w).Encode(list)
		return
	}
	if r.URL.Path == "/api/session/active" {
		// Nothing runs: a Project can be left.
		_, _ = w.Write([]byte(`{"data":{}}`))
		return
	}
	_, _ = w.Write([]byte(`{"data":[]}`))
}

func (n *trustNative) forget() {
	n.mu.Lock()
	n.seen = nil
	n.mu.Unlock()
}

// sent lists the requests whose line starts with prefix.
func (n *trustNative) sent(prefix string) []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	var found []string
	for _, line := range n.seen {
		if strings.HasPrefix(line, prefix) {
			found = append(found, line)
		}
	}
	return found
}

// about lists the requests that name directory, in the query or the body.
func (n *trustNative) about(directory string) []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	var found []string
	for _, line := range n.seen {
		if strings.Contains(line, directory) {
			found = append(found, line)
		}
	}
	return found
}

type trustFixture struct {
	s      *State
	mux    *http.ServeMux
	native *trustNative
	// reads is a running Provider that reads project config, plain one that
	// was started without it.
	reads, plain *Provider
}

func newTrustFixture(t *testing.T) *trustFixture {
	t.Helper()
	return newTrustFixtureOn(t, t.TempDir())
}

// newTrustFixtureOn is newTrustFixture on the registry of root, as an
// earlier release may have left it.
func newTrustFixtureOn(t *testing.T, root string) *trustFixture {
	t.Helper()
	// A home that no test path is inside of.
	t.Setenv("HOME", t.TempDir())
	f := &trustFixture{s: newState(), native: &trustNative{}}
	reg, projects, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.db.Close() })
	f.s.registry = reg
	f.s.mu.Lock()
	for _, project := range projects {
		f.s.projects[project.ID] = project
	}
	f.s.projectsChanged()
	f.s.mu.Unlock()
	server := httptest.NewServer(f.native)
	t.Cleanup(server.Close)
	off := false
	f.reads = &Provider{Config: Config{ID: "reads", Protocol: "v2", Profile: t.TempDir()}, epoch: "gen",
		address: server.URL, client: server.Client(), exited: make(chan struct{}), trust: f.s.trust}
	f.plain = &Provider{Config: Config{ID: "plain", Protocol: "v2", Profile: t.TempDir(), EnableProjectConfig: &off}, epoch: "gen",
		address: server.URL, client: server.Client(), exited: make(chan struct{}), trust: f.s.trust}
	f.s.controls = map[string]*providerControl{}
	for _, p := range []*Provider{f.reads, f.plain} {
		f.s.providers[p.ID] = p
		f.s.controls[p.ID] = &providerControl{config: p.Config, lifecycle: "running"}
		f.s.health[p.ID] = Health{Process: true, API: true, Stream: true}
		p.catalog = new(atomic.Pointer[nativeCatalog])
		p.catalog.Store(&nativeCatalog{models: []string{"demo/demo"}, agents: []string{"build"}})
	}
	f.mux = http.NewServeMux()
	f.s.projectRoutes(f.mux, context.Background())
	f.s.contextInspectorRoutes(f.mux)
	f.s.extensionRoutes(f.mux)
	f.s.importRoutes(f.mux)
	f.mux.HandleFunc("DELETE /api/projects/{project}", f.s.unregister)
	f.mux.HandleFunc("POST /api/sessions", f.s.createSessionRoute(context.Background()))
	return f
}

func (f *trustFixture) do(method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	f.mux.ServeHTTP(rec, req)
	return rec
}

func (f *trustFixture) register(t *testing.T, body string) Project {
	t.Helper()
	rec := f.do("POST", "/api/projects", body)
	if rec.Code != 200 {
		t.Fatalf("registration: %d %s", rec.Code, rec.Body)
	}
	var project Project
	if err := json.Unmarshal(rec.Body.Bytes(), &project); err != nil {
		t.Fatal(err)
	}
	return project
}

func lookupRequest(method, key string) *http.Request {
	r := httptest.NewRequest(method, "/api/sessions/"+key, nil)
	r.SetPathValue("key", key)
	return r
}

func jsonText(value any) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

// The defect this file is about: a Provider that reads project config ran a
// registered directory's plugins and MCP commands with the first request
// scoped to it, and registering the directory was enough for that request.
func TestAProviderThatReadsProjectConfigIsNotScopedToAnUntrustedProject(t *testing.T) {
	f := newTrustFixture(t)
	dir := lifecycleDirectory(t, filepath.Join(t.TempDir(), "someone elses checkout"))
	// Registered by a client that does not know the question.
	project := f.register(t, jsonText(obj{"directory": dir}))
	if project.ConfigTrusted {
		t.Fatal("a Project registered without the answer counts as trusted")
	}
	ws := project.Workspaces[0]
	ctx := context.Background()

	// Everything the Daemon does by itself for a registered workspace.
	if err := f.s.reconcile(ctx, f.reads, nil); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	look := providerActivity{provider: f.reads}
	if look.ask(ctx, f.s, project.ID, project.Workspaces); len(look.blocks) != 0 || len(look.work) != 0 {
		t.Fatalf("an untrusted Project cannot be unregistered: %+v", look)
	}
	for _, scope := range f.s.pollScopes(f.reads, nil, 0) {
		_ = f.s.refreshScope(ctx, scope)
	}
	if impacts := f.s.impact(ctx, f.reads); len(impacts) != 0 {
		t.Fatalf("an untrusted Project holds the Provider back: %+v", impacts)
	}
	// What a browser asks for.
	created := f.do("POST", "/api/sessions", jsonText(obj{"provider": "reads", "project": project.ID, "workspace": ws.ID, "model": "demo/demo", "agent": "build"}))
	refusedWith(t, created, http.StatusConflict, errConfigUntrusted.Error(), codeProjectUntrusted)
	// And any request a scoped copy is used for, however it was built.
	for _, scope := range []*Provider{
		f.reads.inWorkspace(project.ID, ws),
		f.reads.inWorkspace("", Workspace{Directory: dir}),
		f.reads.inWorkspace("", Workspace{Directory: filepath.Join(dir, "not registered at all")}),
	} {
		if _, err := scope.call(ctx, "GET", "/api/permission/request?location%5Bdirectory%5D="+scope.workspace, nil); !errors.Is(err, errConfigUntrusted) {
			t.Fatalf("a request scoped to %s: %v", scope.workspace, err)
		}
	}
	if sent := f.native.about(dir); len(sent) != 0 {
		t.Fatalf("Native was asked about an untrusted directory:\n%s", strings.Join(sent, "\n"))
	}

	// Controls. A Provider started without project config reads nothing
	// from the directory and is scoped to it as before ...
	// (The double answers every request alike, so the reconcile itself
	// fails; what counts is that it was sent.)
	_ = f.s.reconcile(ctx, f.plain, nil)
	if len(f.native.about(dir)) == 0 {
		t.Fatal("the double did not see the request of a Provider that reads no project config")
	}
	// ... and the reading one is, once the user accepts the config.
	f.native.mu.Lock()
	f.native.seen = nil
	f.native.mu.Unlock()
	patched := f.do("PATCH", "/api/projects/"+project.ID, `{"configTrusted":true}`)
	if patched.Code != 200 || !strings.Contains(patched.Body.String(), `"configTrusted":true`) {
		t.Fatalf("accepting the config: %d %s", patched.Code, patched.Body)
	}
	_ = f.s.reconcile(ctx, f.reads, nil)
	if len(f.native.about(dir)) == 0 {
		t.Fatal("a trusted Project is still not asked about")
	}
	// Trust is not taken back under what may be running there.
	if back := f.do("PATCH", "/api/projects/"+project.ID, `{"configTrusted":false}`); back.Code != 400 {
		t.Fatalf("withdrawing trust: %d %s", back.Code, back.Body)
	}
}

// The same defect by another road: the Provider that serves every workspace
// is scoped to none, and a request names its location itself. A screen that
// asked about a workspace by name (the extensions of a session, a skill's
// text) reached the config of a Project without the answer.
func TestARequestThatNamesAnUnansweredProjectsDirectoryIsNotSent(t *testing.T) {
	f := newTrustFixture(t)
	root := t.TempDir()
	dir := lifecycleDirectory(t, filepath.Join(root, "someone elses checkout"))
	project := f.register(t, jsonText(obj{"directory": dir}))
	ws := project.Workspaces[0]
	mine := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "mine")), "trust": true}))
	ctx := context.Background()
	named := func(directory string) string { return "location%5Bdirectory%5D=" + url.QueryEscape(directory) }

	// The Provider as the Daemon holds it: scoped to nothing.
	inside := filepath.Join(dir, "packages", "one")
	for _, path := range []string{
		"/api/skill?" + named(dir),
		"/api/agent?" + named(inside),
		"/api/session?directory=" + url.QueryEscape(dir) + "&limit=100",
		"/api/permission/request?" + named(dir+"/"),
	} {
		if _, err := f.reads.call(ctx, "GET", path, nil); !errors.Is(err, errConfigUntrusted) {
			t.Fatalf("GET %s: %v", path, err)
		}
	}
	if _, err := f.reads.call(ctx, "PUT", "/api/experimental/mcp/one?"+named(dir), obj{"config": obj{}}); !errors.Is(err, errConfigUntrusted) {
		t.Fatalf("a runtime MCP change in the directory: %v", err)
	}
	// The routes that ask by name say why.
	f.s.mu.Lock()
	f.s.sessions["reads~ses_held"] = Session{Key: "reads~ses_held", Provider: "reads", Native: "ses_held", Project: project.ID, Workspace: ws.ID}
	f.s.mu.Unlock()
	f.s.historyRoutes(f.mux)
	f.s.exportRoutes(f.mux)
	f.s.insightRoutes(f.mux)
	for _, path := range []string{
		"/api/sessions/reads~ses_held/extensions",
		"/api/workspaces/" + ws.ID + "/extensions?provider=reads",
		"/api/providers/reads/skills/one?workspace=" + ws.ID,
		// By session ID: no folder in the request, the row's workspace decides.
		"/api/sessions/reads~ses_held/context-usage",
		"/api/sessions/reads~ses_held/insights/usage",
		"/api/sessions/reads~ses_held/messages",
		"/api/sessions/reads~ses_held/export?format=markdown",
	} {
		refusedWith(t, f.do("GET", path, ""), http.StatusConflict, errConfigUntrusted.Error(), codeProjectUntrusted)
	}
	// Nothing is taken for such a session to be refused later.
	f.mux.HandleFunc("POST /api/sessions/{key}/prompt", f.s.promptRoute(ctx, f.s.sessionLookup))
	refusedWith(t, f.do("POST", "/api/sessions/reads~ses_held/prompt", `{"text":"hello","requestID":"0123456789abcdef0123456789abcdef"}`),
		http.StatusConflict, errConfigUntrusted.Error(), codeProjectUntrusted)
	if _, p := f.s.sessionLookup(httptest.NewRecorder(), lookupRequest("GET", "reads~ses_held")); p == nil {
		t.Fatal("a read of the session row is refused")
	}
	// Native's own list of loaded locations is not followed into it (a
	// Project that was left and registered again is listed there).
	home := filepath.Join(f.reads.Profile, "home")
	f.native.mu.Lock()
	f.native.own, f.native.loaded = home, []string{home, dir, mine.Directory}
	f.native.mu.Unlock()
	if got := f.s.runtimeLocations(ctx, f.reads); !slices.Equal(got, []string{home, mine.Directory}) {
		t.Fatalf("the locations a saved MCP change is applied in: %v", got)
	}
	if sent := append(f.native.about(dir), f.native.about("ses_held")...); len(sent) != 0 {
		t.Fatalf("Native was asked about a directory without the answer, or a session in it:\n%s", strings.Join(sent, "\n"))
	}

	// Controls: the same requests are sent for a location that is not a
	// registered workspace (Native's own start folder), for a trusted
	// Project, and by a Provider that reads no project config.
	for _, directory := range []string{home, mine.Directory, filepath.Join(mine.Directory, "src")} {
		f.native.forget()
		if _, err := f.reads.call(ctx, "GET", "/api/skill?"+named(directory), nil); err != nil || len(f.native.about(directory)) != 1 {
			t.Fatalf("GET /api/skill in %s: %v, sent %v", directory, err, f.native.about(directory))
		}
	}
	f.native.forget()
	if _, err := f.plain.call(ctx, "GET", "/api/skill?"+named(dir), nil); err != nil || len(f.native.about(dir)) != 1 {
		t.Fatalf("a Provider that reads no project config: %v", err)
	}
	// And once the user accepts the config, by the reading one.
	f.native.forget()
	if patched := f.do("PATCH", "/api/projects/"+project.ID, `{"configTrusted":true}`); patched.Code != 200 {
		t.Fatalf("accepting the config: %d %s", patched.Code, patched.Body)
	}
	if rec := f.do("GET", "/api/sessions/reads~ses_held/extensions", ""); rec.Code != 200 || len(f.native.about(dir)) == 0 {
		t.Fatalf("the extensions of a session in an accepted Project: %d %s", rec.Code, rec.Body)
	}
}

// A request that names only a session carries no folder, and Native reads
// the session's folder for some of them: on 2.2.5, 2.4.3 and 2.5.1 a folder
// that had been dropped came back, with its plugins and MCP commands, for
// the pending permissions of a session in it and for a prompt, a command, a
// compaction or a fork. The Daemon's rows say where its sessions are, and
// Provider.request goes by them, whoever holds the Provider.
func TestARequestThatNamesOnlyASessionGoesByTheSessionsFolder(t *testing.T) {
	f := newTrustFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	held := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "held"))}))
	mine := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "mine")), "trust": true}))
	f.s.save(f.reads.inWorkspace(held.ID, held.Workspaces[0]), obj{"id": "ses_held", "title": "held"}, "", nil)
	f.s.save(f.reads.inWorkspace(mine.ID, mine.Workspaces[0]), obj{"id": "ses_mine", "title": "mine"}, "", nil)
	byID := []string{
		"GET /api/session/%s", "POST /api/session/%s/permission/per_1/reply", "POST /api/session/%s/prompt",
		"POST /api/session/%s/command", "POST /api/session/%s/fork", "PATCH /api/session/%s",
		"GET /api/experimental/session/%s/context/usage",
	}
	send := func(p *Provider, line, session string) error {
		method, path, _ := strings.Cut(line, " ")
		_, err := p.call(ctx, method, fmt.Sprintf(path, session), obj{})
		return err
	}
	for _, p := range []*Provider{f.reads, f.reads.inWorkspace(mine.ID, mine.Workspaces[0])} {
		for _, line := range byID {
			if err := send(p, line, "ses_held"); !errors.Is(err, errConfigUntrusted) {
				t.Fatalf("%s for a session of a Project without the answer, scoped to %q: %v", line, p.workspace, err)
			}
		}
	}
	// A folder in the body is a folder named.
	for path, body := range map[string]obj{
		"/api/session":               {"title": "t", "location": obj{"directory": held.Directory}},
		"/api/session/ses_mine/move": {"directory": filepath.Join(held.Directory, "sub")},
	} {
		if _, err := f.reads.call(ctx, "POST", path, body); !errors.Is(err, errConfigUntrusted) {
			t.Fatalf("POST %s naming the folder in its body: %v", path, err)
		}
	}
	if sent := append(f.native.about("ses_held"), f.native.about(held.Directory)...); len(sent) != 0 {
		t.Fatalf("Native was asked about a session of a Project without the answer:\n%s", strings.Join(sent, "\n"))
	}
	// A session the Daemon does not know: only what Native answers without
	// reading the session's folder goes out.
	for line, sent := range map[string]bool{
		"GET /api/session/%s": true, "GET /api/session/%s/message": true, "GET /api/session/%s/message/msg_1": true, "POST /api/session/%s/interrupt": true,
		"GET /api/experimental/session/%s/context/usage": true,
		"POST /api/session/%s/permission/per_1/reply":    false, "POST /api/session/%s/prompt": false,
		"POST /api/session/%s/compact": false, "POST /api/session/%s/fork": false, "GET /api/session/%s/message/msg_1/part": false, "DELETE /api/session/%s/message/msg_1": false,
		"POST /api/session/%s/agent": false,
	} {
		f.native.forget()
		err := send(f.reads, line, "ses_other")
		if went := len(f.native.about("ses_other")) == 1; went != sent || sent != (err == nil) || !sent && !errors.Is(err, errConfigUntrusted) {
			t.Errorf("%s for a session the Daemon does not know: sent %v, %v", line, went, err)
		}
	}
	// Controls: a session with the answer, a Provider that reads no project
	// config, and the session lists, which name no session.
	for _, line := range byID {
		f.native.forget()
		if err := send(f.reads, line, "ses_mine"); err != nil || len(f.native.about("ses_mine")) != 1 {
			t.Fatalf("%s for a session with the answer: %v", line, err)
		}
		f.native.forget()
		if err := send(f.plain, line, "ses_held"); err != nil || len(f.native.about("ses_held")) != 1 {
			t.Fatalf("%s by a Provider that reads no project config: %v", line, err)
		}
	}
	for _, path := range []string{"/api/session/active", "/api/session?limit=50"} {
		if _, err := f.reads.call(ctx, "GET", path, nil); err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
	}
	// Forgotten, the session is one the Daemon does not know.
	f.s.mu.Lock()
	f.s.removeSession("reads~ses_held")
	f.s.mu.Unlock()
	if err := send(f.reads, "GET /api/session/%s", "ses_held"); err != nil {
		t.Fatalf("reading a forgotten session: %v", err)
	}
	if err := send(f.reads, "POST /api/session/%s/prompt", "ses_held"); !errors.Is(err, errConfigUntrusted) {
		t.Fatalf("a prompt for a forgotten session: %v", err)
	}
}

// A saved MCP change is made live in the folders Native has loaded, each
// named as the location of the request. Native also lists a folder the
// Daemon could not have it drop (a Project that was left, a drop that
// failed), and a request that names it runs its config again. Only the
// folders the Daemon would ask about are named, and Native's own.
func TestAnMCPChangeIsAppliedOnlyWhereTheDaemonWouldAsk(t *testing.T) {
	f := newTrustFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	mine := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "mine")), "trust": true}))
	held := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "held"))}))
	own, gone, below := filepath.Join(root, "home"), filepath.Join(root, "left before"), filepath.Join(mine.Directory, "pkg")
	f.native.mu.Lock()
	f.native.own, f.native.loaded = own, []string{own, mine.Directory, below, held.Directory, gone}
	f.native.mu.Unlock()
	if got := f.s.runtimeLocations(ctx, f.reads); !slices.Equal(got, []string{own, mine.Directory, below}) {
		t.Fatalf("the locations of a Provider that reads project config: %v", got)
	}
	// A Provider that reads none loads nothing of a folder by naming it.
	if got := f.s.runtimeLocations(ctx, f.plain); !slices.Equal(got, []string{own, mine.Directory, below, held.Directory, gone}) {
		t.Fatalf("the locations of a Provider that reads no project config: %v", got)
	}
	// Without Native's own folder, nothing outside the registry is named.
	f.native.mu.Lock()
	f.native.own = ""
	f.native.mu.Unlock()
	if got := f.s.runtimeLocations(ctx, f.reads); !slices.Equal(got, []string{mine.Directory, below}) {
		t.Fatalf("the locations when Native does not name its own: %v", got)
	}
}

// The second defect: leaving a Project did not take its folder away from
// Native. A serve keeps what it read of a folder, and a reload that names no
// location runs the config of every folder it holds. On the three pinned
// binaries a repository that had been trusted, left and registered again
// without the answer ran all its plugins and MCP commands when the Provider
// was reloaded, as the Daemon does after a skill is saved.
func TestNativeIsToldToDropAFolderTheDaemonWouldNotAskAbout(t *testing.T) {
	f := newTrustFixture(t)
	root := t.TempDir()
	kept := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "kept")), "trust": true}))
	left := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "left")), "trust": true}))
	own, below := filepath.Join(root, "home"), filepath.Join(kept.Directory, "pkg")
	dropped := func() []string { return f.native.sent("DELETE /api/debug/location") }
	load := func(dirs ...string) {
		f.native.mu.Lock()
		f.native.own, f.native.loaded, f.native.seen = own, dirs, nil
		f.native.mu.Unlock()
	}
	// (The double cannot answer what unregistering a trusted Project asks
	// first, so the registry is told directly.)
	leave := func(project Project) {
		t.Helper()
		if err := f.s.registry.unlink(project.ID, project.Workspaces...); err != nil {
			t.Fatal(err)
		}
		f.s.mu.Lock()
		delete(f.s.projects, project.ID)
		f.s.projectsChanged()
		f.s.mu.Unlock()
	}

	// Nothing to drop: the serve's own start folder, a trusted folder and
	// one below it stay.
	load(own, kept.Directory, below, left.Directory)
	f.s.forgetLeft(context.Background())
	if len(dropped()) != 0 {
		t.Fatalf("with every loaded folder trusted: %q", f.native.seen)
	}

	// Left: its folder goes, and only that one. The Provider that does not
	// read project config is not told anything.
	leave(left)
	f.s.forgetLeft(context.Background())
	if got := dropped(); len(got) != 1 || !strings.Contains(got[0], "location[directory]="+left.Directory) {
		t.Fatalf("after the Project was left: %q", f.native.seen)
	}

	// Left and registered again without the answer: the gate refuses a
	// request that names the folder, and this one still goes out.
	again := f.register(t, jsonText(obj{"directory": left.Directory}))
	if again.ConfigTrusted {
		t.Fatalf("registered again without the answer: %+v", again)
	}
	load(own, kept.Directory, left.Directory, filepath.Join(left.Directory, "sub"))
	f.s.forgetLeft(context.Background())
	if got := dropped(); len(got) != 2 {
		t.Fatalf("a folder registered again without the answer and one below it: %q", f.native.seen)
	}

	// Leaving through the route does it.
	load(own, kept.Directory, left.Directory)
	f.s.mu.Lock()
	delete(f.s.providers, "plain")
	delete(f.s.controls, "plain")
	f.s.mu.Unlock()
	if rec := f.do("DELETE", "/api/projects/"+again.ID, ""); rec.Code/100 != 2 {
		t.Fatalf("unregistering: %d %s", rec.Code, rec.Body)
	}
	if got := dropped(); len(got) != 1 || !strings.Contains(got[0], left.Directory) {
		t.Fatalf("after leaving through the route: %q", f.native.seen)
	}

	// The reload the Daemon sends after a skill change: the folder
	// goes first.
	// (The double cannot say that nothing waits for an answer, so the
	// reload is confirmed as a user would.)
	reload := func() applyResult {
		control := f.s.controls["reads"]
		result := f.s.reloadExtensions(context.Background(), control, "reads", "", nil)
		if result.State == "pending" && result.Confirmation != "" {
			result = f.s.reloadExtensions(context.Background(), control, "reads", result.Confirmation, nil)
		}
		return result
	}
	load(own, kept.Directory, left.Directory)
	if result := reload(); result.State != "live" {
		t.Fatalf("a reload with a left folder loaded: %+v", result)
	}
	f.native.mu.Lock()
	order := slices.DeleteFunc(slices.Clone(f.native.seen), func(line string) bool {
		return !strings.HasPrefix(line, "DELETE /api/debug/location") && !strings.HasPrefix(line, "POST /api/location/reload")
	})
	f.native.mu.Unlock()
	if len(order) != 2 || !strings.Contains(order[0], left.Directory) || !strings.HasPrefix(order[1], "POST /api/location/reload") {
		t.Fatalf("the folder is dropped before the reload: %q", order)
	}
	// A serve that does not drop it is not reloaded: the reload would run
	// what was left.
	load(own, kept.Directory, left.Directory)
	f.native.keeps = true
	if result := reload(); result.State != "failed" {
		t.Fatalf("a reload while Native keeps a left folder: %+v", result)
	}
	if sent := f.native.sent("POST /api/location/reload"); len(sent) != 0 {
		t.Fatalf("reloaded with a left folder still loaded: %q", sent)
	}
	f.native.keeps = false
	// One folder that does not go does not keep the others: the Provider is
	// asked about each, and the reload still waits.
	other := filepath.Join(root, "other")
	load(own, kept.Directory, other, left.Directory)
	f.native.stuck = other
	if result := reload(); result.State != "failed" {
		t.Fatalf("a reload while Native keeps one folder: %+v", result)
	}
	f.native.mu.Lock()
	still := slices.Clone(f.native.loaded)
	f.native.mu.Unlock()
	if got := dropped(); len(got) != 2 || slices.Contains(still, left.Directory) {
		t.Fatalf("the folder after the one that did not go: asked %q, still loaded %q", got, still)
	}
	f.native.stuck = ""

	// An external serve is the operator's: it is not told to drop anything.
	load(own, kept.Directory, left.Directory)
	f.reads.Management = "external"
	f.s.forgetLeft(context.Background())
	if len(f.native.seen) != 0 {
		t.Fatalf("an external Provider was asked: %q", f.native.seen)
	}
}

// A Project that was left is gone from the registry whether or not whoever
// asked for it is still there to hear the answer, and so is what a running
// Provider read of it.
func TestALeftFolderIsDroppedAfterTheRequestToLeaveIsGone(t *testing.T) {
	f := newTrustFixture(t)
	root := t.TempDir()
	f.s.mu.Lock()
	delete(f.s.providers, "plain")
	delete(f.s.controls, "plain")
	f.s.mu.Unlock()
	// Loaded at the Provider: trusted once, left, and registered again
	// without the answer.
	project := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "left"))}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.native.mu.Lock()
	f.native.own, f.native.loaded = filepath.Join(root, "home"), []string{filepath.Join(root, "home"), project.Directory}
	// The client goes away while the Provider is asked what it holds.
	f.native.on = func(r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/debug/location" {
			cancel()
		}
	}
	f.native.mu.Unlock()
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/projects/"+project.ID, nil).WithContext(ctx))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("unregistering: %d %s", rec.Code, rec.Body)
	}
	if got := f.native.sent("DELETE /api/debug/location"); len(got) != 1 || !strings.Contains(got[0], project.Directory) {
		t.Fatalf("the left folder after the request was cancelled: %q", f.native.seen)
	}
}

// OpenCode reads the config of a folder and of every folder above it, up to
// the root: past the Git root, past the home folder (seen on 2.2.5, 2.4.3 and
// 2.5.1). A folder is held while any registered folder at or above it is,
// however near a trusted one is.
func TestAFolderIsHeldWhileAnyRegisteredFolderAboveItIs(t *testing.T) {
	trust := &configTrust{}
	trust.follow(map[string]Project{
		"held":   {Workspaces: []Workspace{{Directory: "/work/held"}}},
		"nested": {ConfigTrusted: true, Workspaces: []Workspace{{Directory: "/work/held/vendor/mine"}}},
		"mine":   {ConfigTrusted: true, Workspaces: []Workspace{{Directory: "/work/mine"}}},
		"inner":  {ConfigTrusted: true, Workspaces: []Workspace{{Directory: "/work/mine/inner"}}},
	})
	for directory, held := range map[string]bool{
		"/work/held": true, "/work/held/": true, "/work/held/a/b": true, "/work/held/vendor": true,
		"/work/held/vendor/mine": true, "/work/held/vendor/mine/src": true,
		"/work/mine": false, "/work/mine/src": false, "/work/mine/inner": false, "/work/mine/inner/src": false,
		"/work": false, "/": false, "/work/held-too": false, "": false, "work/held": false,
	} {
		if trust.holds("reads", directory) != held {
			t.Errorf("%q: held is %v", directory, !held)
		}
	}
	for directory, allowed := range map[string]bool{
		"/work/held/vendor/mine": false, "/work/mine": true, "/work/mine/inner": true, "/work/mine/src": false,
	} {
		if trust.allows("reads", directory) != allowed {
			t.Errorf("%q: allowed is %v", directory, !allowed)
		}
	}
	for directory, covered := range map[string]bool{
		"/work/held/vendor/mine": false, "/work/held/vendor/mine/src": false, "/work/mine/inner/src": true, "/work": false,
	} {
		if trust.covers("reads", directory) != covered {
			t.Errorf("%q: covered is %v", directory, !covered)
		}
	}
}

// The same through the routes: two repositories, one inside the other, each
// registered as its own Project. The inner one has the answer, the outer one
// does not, and a Provider asked about the inner one reads both.
func TestATrustedProjectInsideAnUnansweredOneWaitsForIt(t *testing.T) {
	f := newTrustFixture(t)
	ctx := context.Background()
	outerDir := overlapRepo(t, filepath.Join(t.TempDir(), "outer"))
	innerDir := overlapRepo(t, filepath.Join(outerDir, "vendor", "inner"))
	inner := f.register(t, jsonText(obj{"directory": innerDir, "trust": true}))
	outer := f.register(t, jsonText(obj{"directory": outerDir}))
	if !inner.ConfigTrusted || outer.ConfigTrusted {
		t.Fatalf("the two registrations: %+v %+v", inner, outer)
	}
	ws := inner.Workspaces[0]
	named := "location%5Bdirectory%5D=" + url.QueryEscape(filepath.Join(innerDir, "src"))
	for _, attempt := range []func() error{
		func() error {
			_, err := f.reads.inWorkspace(inner.ID, ws).call(ctx, "GET", "/api/skill", nil)
			return err
		},
		func() error { _, err := f.reads.call(ctx, "GET", "/api/agent?"+named, nil); return err },
	} {
		if err := attempt(); !errors.Is(err, errConfigUntrusted) || !strings.Contains(err.Error(), outer.Name) {
			t.Fatalf("a request about the inner Project: %v", err)
		}
	}
	created := f.do("POST", "/api/sessions", jsonText(obj{"provider": "reads", "project": inner.ID, "workspace": ws.ID, "model": "demo/demo", "agent": "build"}))
	if created.Code != http.StatusConflict || created.Header().Get("Ez-Error") != codeProjectUntrusted || !strings.Contains(created.Body.String(), outer.Name) {
		t.Fatalf("a session in the inner Project: %d %s", created.Code, created.Body)
	}
	if sent := f.native.about(innerDir); len(sent) != 0 {
		t.Fatalf("Native was asked about the inner Project:\n%s", strings.Join(sent, "\n"))
	}
	// What the Provider may run in the inner Project, which had the answer,
	// cannot be asked about now; it is not left on the word of the rows
	// alone.
	f.s.mu.Lock()
	delete(f.s.providers, "plain")
	delete(f.s.controls, "plain")
	f.s.mu.Unlock()
	if left := f.do("DELETE", "/api/projects/"+inner.ID, ""); left.Code != http.StatusConflict || !strings.Contains(left.Body.String(), outer.Name) {
		t.Fatalf("leaving the inner Project: %d %s", left.Code, left.Body)
	}
	// The answer for the outer one lets both through.
	if patched := f.do("PATCH", "/api/projects/"+outer.ID, `{"configTrusted":true}`); patched.Code != 200 {
		t.Fatalf("accepting the outer config: %d %s", patched.Code, patched.Body)
	}
	if _, err := f.reads.inWorkspace(inner.ID, ws).call(ctx, "GET", "/api/skill?"+named, nil); err != nil || len(f.native.about(innerDir)) == 0 {
		t.Fatalf("the inner Project once the outer one has the answer: %v", err)
	}
}

// Native names a folder without the slash a row from an older registry may
// end with (seen on the three pinned binaries). A trusted folder kept under
// that spelling is still one the Daemon asks about, so it is not dropped,
// and an unanswered one is still held.
func TestARowThatEndsWithASlashIsTheSameFolder(t *testing.T) {
	trust := &configTrust{}
	trust.follow(map[string]Project{
		"old":  {ConfigTrusted: true, Workspaces: []Workspace{{Directory: "/work/old/"}}},
		"held": {Workspaces: []Workspace{{Directory: "/work/held/"}}},
	})
	if !trust.covers("reads", "/work/old") || !trust.covers("reads", "/work/old/src") || !trust.allows("reads", "/work/old/") || !trust.allows("reads", "/work/old") {
		t.Error("a trusted row that ends with a slash is not found under Native's spelling")
	}
	if !trust.holds("reads", "/work/held") || !trust.holds("reads", "/work/held/src") || trust.covers("reads", "/work/held") {
		t.Error("an unanswered row that ends with a slash is not held under Native's spelling")
	}
}

func TestRegistrationCarriesTheAnswerAboutTheRepositoryConfig(t *testing.T) {
	f := newTrustFixture(t)
	root := t.TempDir()
	trusted := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "mine")), "trust": true}))
	if !trusted.ConfigTrusted || !f.s.trust.allows("reads", trusted.Directory) {
		t.Fatalf("registered with the answer: %+v", trusted)
	}
	// A new folder is asked about as well: the answer is about the
	// registration, and the folder gets its content afterwards.
	made := f.do("POST", "/api/projects/new", jsonText(obj{"directory": filepath.Join(root, "new one")}))
	if made.Code != 200 || !strings.Contains(made.Body.String(), `"configTrusted":false`) {
		t.Fatalf("a new folder without the answer: %d %s", made.Code, made.Body)
	}
	made = f.do("POST", "/api/projects/new", jsonText(obj{"directory": filepath.Join(root, "new two"), "trust": true}))
	if made.Code != 200 || !strings.Contains(made.Body.String(), `"configTrusted":true`) {
		t.Fatalf("a new folder with the answer: %d %s", made.Code, made.Body)
	}

	// A worktree follows its Project; saying yes for one says it for the
	// repository.
	repo := overlapRepo(t, filepath.Join(root, "repo"))
	project := f.register(t, jsonText(obj{"directory": repo}))
	linked := filepath.Join(root, "linked")
	lifecycleGit(t, "-C", repo, "worktree", "add", "-q", "-b", "side", linked)
	attached := f.do("POST", "/api/projects/"+project.ID+"/workspaces", jsonText(obj{"directory": linked}))
	if attached.Code != 200 || f.s.trust.allows("reads", linked) || f.s.trust.allows("reads", repo) {
		t.Fatalf("a worktree of an untrusted Project: %d %s", attached.Code, attached.Body)
	}
	again := f.register(t, jsonText(obj{"directory": linked, "trust": true}))
	if again.ID != project.ID || !again.ConfigTrusted || !f.s.trust.allows("reads", linked) || !f.s.trust.allows("reads", repo) {
		t.Fatalf("the answer for a worktree: %+v", again)
	}
	// Leaving takes the directories out of the sets. (A Project without the
	// answer: nothing of it is at a Provider, so nothing is asked first. The
	// double cannot answer the activity question for a trusted one.)
	other := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "left"))}))
	if !f.s.trust.holds("reads", other.Directory) {
		t.Fatal("a Project without the answer is not held")
	}
	f.s.mu.Lock()
	delete(f.s.providers, "plain")
	delete(f.s.controls, "plain")
	f.s.mu.Unlock()
	if left := f.do("DELETE", "/api/projects/"+other.ID, ""); left.Code/100 != 2 {
		t.Fatalf("unregistering: %d %s", left.Code, left.Body)
	}
	if f.s.trust.holds("reads", other.Directory) || f.s.trust.allows("reads", other.Directory) {
		t.Fatal("an unregistered directory is still in the sets")
	}
	f.s.mu.Lock()
	delete(f.s.projects, project.ID)
	f.s.projectsChanged()
	f.s.mu.Unlock()
	if f.s.trust.allows("reads", repo) || f.s.trust.allows("reads", linked) {
		t.Fatal("an unregistered directory is still trusted")
	}
}

// What Claude Code takes from a repository is asked about in the same dialog,
// and recorded only for a client that did ask: one from before says trust and
// means what OpenCode reads.
func TestARegistrationRecordsTheAnswersItCarries(t *testing.T) {
	f := newTrustFixture(t)
	root := t.TempDir()
	answers := func(p Project) [2]bool { return [2]bool{p.ConfigTrusted, p.ConfigTrustClaude} }
	folder := func(name string) string { return lifecycleDirectory(t, filepath.Join(root, name)) }
	for name, want := range map[string][2]bool{
		`{}`: {}, `{"trust":true}`: {true, false}, `{"trustClaude":true}`: {false, true}, `{"trust":true,"trustClaude":true}`: {true, true},
	} {
		body := obj{}
		if err := json.Unmarshal([]byte(name), &body); err != nil {
			t.Fatal(err)
		}
		body["directory"] = folder("here " + name)
		if got := answers(f.register(t, jsonText(body))); got != want {
			t.Errorf("a folder registered with %s: %v", name, got)
		}
		body["directory"] = filepath.Join(root, "made "+name)
		var made Project
		if rec := f.do("POST", "/api/projects/new", jsonText(body)); rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &made) != nil || answers(made) != want {
			t.Errorf("a new folder with %s: %d %s", name, rec.Code, rec.Body)
		}
	}

	// One repository has one answer, whichever of its worktrees it was given for.
	repo := overlapRepo(t, filepath.Join(root, "repo"))
	project := f.register(t, jsonText(obj{"directory": repo}))
	linked := filepath.Join(root, "linked")
	lifecycleGit(t, "-C", repo, "worktree", "add", "-q", "-b", "side", linked)
	again := f.register(t, jsonText(obj{"directory": linked, "trust": true, "trustClaude": true}))
	if again.ID != project.ID || answers(again) != [2]bool{true, true} {
		t.Fatalf("both answers for a worktree: %+v", again)
	}
	// Registered once more without them, it keeps what was said.
	if again = f.register(t, jsonText(obj{"directory": repo})); again.ID != project.ID || answers(again) != [2]bool{true, true} {
		t.Fatalf("registered again without an answer: %+v", again)
	}

	// A registration that fails leaves no answer behind either.
	said := func() (n int) {
		if err := f.s.registry.db.QueryRow("SELECT count(*) FROM config_trust_claude").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := said()
	if _, err := f.s.registry.db.Exec("CREATE TRIGGER full BEFORE INSERT ON workspaces BEGIN SELECT RAISE(ABORT,'full'); END"); err != nil {
		t.Fatal(err)
	}
	if rec := f.do("POST", "/api/projects", jsonText(obj{"directory": folder("late"), "trust": true, "trustClaude": true})); rec.Code == 200 {
		t.Fatal("registered without a workspace")
	}
	if now := said(); before == 0 || now != before {
		t.Fatalf("%d answers after a registration that failed, %d before it", now, before)
	}
}

// The Projects that were there before the question are not asked about
// again; a row a Daemon that does not know the column adds to a registry
// that has it is. A registry put back without the column is one from before
// the question again, with whatever was registered in it since.
func TestOnlyTheProjectsRegisteredBeforeTheQuestionAreTrustedWithoutIt(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "projects.sqlite")
	db, err := sql.Open("sqlite3", sqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	// The registry as v0.8.1 left it: the same file without the column.
	reg, _, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	reg.db.Close()
	before := lifecycleDirectory(t, filepath.Join(root, "before"))
	for _, stmt := range []string{
		"ALTER TABLE projects DROP COLUMN config_trusted",
		"INSERT INTO projects(id,name,directory,repository) VALUES('before','before','" + before + "','')",
		"INSERT INTO workspaces(id,project,directory,git_common) VALUES('ws-before','before','" + before + "','')",
	} {
		if _, err = db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	trusted := func() map[string]bool {
		t.Helper()
		reg, projects, err := openProjects(root, "")
		if err != nil {
			t.Fatal(err)
		}
		defer reg.db.Close()
		found := map[string]bool{}
		for _, project := range projects {
			found[project.ID] = project.ConfigTrusted
		}
		return found
	}
	if got := trusted(); !got["before"] {
		t.Fatalf("a Project from before the question: %v", got)
	}
	// v0.8.1 activated on this registry, nothing put back: it registers
	// without naming the column.
	during := lifecycleDirectory(t, filepath.Join(root, "during"))
	for _, stmt := range []string{
		"INSERT INTO projects(id,name,directory,repository) VALUES('during','during','" + during + "','')",
		"INSERT INTO workspaces(id,project,directory,git_common) VALUES('ws-during','during','" + during + "','')",
	} {
		if _, err = db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if got := trusted(); !got["before"] || got["during"] {
		t.Fatalf("after v0.8.1 ran on the registry and the update that follows: %v", got)
	}
	// A rollback puts back the copy made before the update, which has no
	// column, and v0.8.1 keeps registering in it. That release asked its
	// Provider about each folder when it was registered.
	if _, err = db.Exec("ALTER TABLE projects DROP COLUMN config_trusted"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if got := trusted(); !got["before"] || !got["during"] {
		t.Fatalf("after a rollback that put the registry back and the update that follows: %v", got)
	}
}

// earlierRegistry writes the registry of root as v0.9.0 leaves it: the
// answer column, and no record of what came over from before it. The rows
// are Projects with one workspace each, trusted or not.
func earlierRegistry(t *testing.T, root string, trusted map[string]bool) map[string]string {
	t.Helper()
	reg, _, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()
	dirs := map[string]string{}
	for _, stmt := range []string{"DROP TABLE IF EXISTS config_trust_carried", "DROP TABLE IF EXISTS config_trust_carriers"} {
		if _, err = reg.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	for id, answered := range trusted {
		dirs[id] = lifecycleDirectory(t, filepath.Join(root, "workspaces", id))
		if _, err = reg.db.Exec("INSERT INTO projects(id,name,directory,repository,config_trusted) VALUES(?,?,?,'',?)", id, id, dirs[id], answered); err != nil {
			t.Fatal(err)
		}
		if _, err = reg.db.Exec("INSERT INTO workspaces(id,project,directory,git_common) VALUES(?,?,?,'')", "ws-"+id, id, dirs[id]); err != nil {
			t.Fatal(err)
		}
	}
	return dirs
}

// The Projects a registry trusts when this release first opens it were
// trusted without the question about each Provider: by the migration of a
// registry from before the question, or by an answer of a release that kept
// both alike. They are marked carried; an answer given since is not.
func TestTrustFromBeforeThisReleaseIsMarkedCarried(t *testing.T) {
	root := t.TempDir()
	earlierRegistry(t, root, map[string]bool{"kept": true, "waits": false})
	carried := func() map[string][2]bool {
		t.Helper()
		reg, projects, err := openProjects(root, "")
		if err != nil {
			t.Fatal(err)
		}
		defer reg.db.Close()
		found := map[string][2]bool{}
		for _, project := range projects {
			found[project.ID] = [2]bool{project.ConfigTrusted, project.ConfigTrustCarried}
		}
		return found
	}
	if got := carried(); got["kept"] != [2]bool{true, true} || got["waits"] != [2]bool{false, false} {
		t.Fatalf("opened after v0.9.0: %v", got)
	}
	// Opened again, nothing more is carried.
	if got := carried(); got["kept"] != [2]bool{true, true} || got["waits"] != [2]bool{false, false} {
		t.Fatalf("opened again: %v", got)
	}
	// The answer given now replaces what was carried.
	reg, _, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = reg.updateProject("kept", projectPatch{ConfigTrusted: projectEdit[bool]{value: true, set: true}}, nil); err != nil {
		t.Fatal(err)
	}
	reg.db.Close()
	if got := carried(); got["kept"] != [2]bool{true, false} {
		t.Fatalf("answered: %v", got)
	}
	// A rollback that puts back the copy without the column makes every
	// Project one from before the question again.
	db, err := sql.Open("sqlite3", sqliteDSN(filepath.Join(root, "projects.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("ALTER TABLE projects DROP COLUMN config_trusted"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if got := carried(); got["kept"] != [2]bool{true, true} || got["waits"] != [2]bool{true, true} {
		t.Fatalf("after a rollback to a copy without the column: %v", got)
	}
}

// A trust that came over from before the question covers the Providers that
// read the Project's config then: the ones providers.json lists as reading
// project config when this release first opens the registry. Any other
// Provider, and one whose project config was switched off and on again
// since, is asked about first.
func TestCarriedTrustHoldsForAProviderThatDidNotReadTheConfig(t *testing.T) {
	root := t.TempDir()
	dirs := earlierRegistry(t, root, map[string]bool{"old": true})
	disabled := false
	writeProvidersAt(t, root, Config{ID: "reads", Protocol: "v2"}, Config{ID: "plain", Protocol: "v2", EnableProjectConfig: &disabled})
	f := newTrustFixtureOn(t, root)
	ctx := context.Background()
	f.s.mu.Lock()
	project := f.s.projects["old"]
	f.s.mu.Unlock()
	if !project.ConfigTrustCarried {
		t.Fatalf("the Project an earlier release trusted: %+v", project)
	}
	ws := project.Workspaces[0]
	late := &Provider{Config: Config{ID: "late", Protocol: "v2", Profile: t.TempDir()}, epoch: "gen",
		address: f.reads.address, client: f.reads.client, exited: make(chan struct{}), trust: f.s.trust}
	plainOn, readsOff := *f.plain, *f.reads
	plainOn.EnableProjectConfig = nil
	off := false
	readsOff.EnableProjectConfig = &off
	asked := func(p *Provider) error {
		f.native.forget()
		_, err := p.inWorkspace(project.ID, ws).call(ctx, "GET", "/api/skill?location%5Bdirectory%5D="+url.QueryEscape(dirs["old"]), nil)
		if sent := len(f.native.about(dirs["old"])) != 0; sent != (err == nil) {
			t.Fatalf("%s: sent %v with %v", p.ID, sent, err)
		}
		return err
	}
	// The first start: reads reads project config, plain does not.
	if err := f.s.keepCarriers([]Config{f.reads.Config, f.plain.Config}); err != nil {
		t.Fatal(err)
	}
	if err := asked(f.reads); err != nil {
		t.Fatalf("a Provider that read the config when the trust came over: %v", err)
	}
	if err := asked(f.plain); err != nil {
		t.Fatalf("a Provider that reads no project config: %v", err)
	}
	// Added later.
	if err := f.s.keepCarriers([]Config{f.reads.Config, f.plain.Config, late.Config}); err != nil {
		t.Fatal(err)
	}
	if err := asked(late); !errors.Is(err, errConfigUntrusted) || err.Error() == errConfigUntrusted.Error() {
		t.Fatalf("a Provider added after the trust came over: %v", err)
	}
	// Switched to read project config.
	if err := f.s.keepCarriers([]Config{f.reads.Config, plainOn.Config, late.Config}); err != nil {
		t.Fatal(err)
	}
	if err := asked(&plainOn); !errors.Is(err, errConfigUntrusted) {
		t.Fatalf("a Provider whose project config was switched on: %v", err)
	}
	views := func() map[string]bool {
		f.s.mu.Lock()
		defer f.s.mu.Unlock()
		found := map[string]bool{}
		for _, view := range f.s.providerViews() {
			found[view.ID] = view.ConfigTrustCarrier
		}
		return found
	}
	if got := views(); !got["reads"] || got["plain"] {
		t.Fatalf("the Providers that carry the trust, as the screens see them: %v", got)
	}
	// Switched off and on again.
	for _, configs := range [][]Config{{readsOff.Config, plainOn.Config, late.Config}, {f.reads.Config, plainOn.Config, late.Config}} {
		if err := f.s.keepCarriers(configs); err != nil {
			t.Fatal(err)
		}
	}
	if err := asked(f.reads); !errors.Is(err, errConfigUntrusted) {
		t.Fatalf("a Provider whose project config was switched off and on again: %v", err)
	}
	// The answer covers every Provider.
	patched := f.do("PATCH", "/api/projects/"+project.ID, `{"configTrusted":true}`)
	if patched.Code != 200 || strings.Contains(patched.Body.String(), "configTrustCarried") {
		t.Fatalf("the answer: %d %s", patched.Code, patched.Body)
	}
	for _, p := range []*Provider{f.reads, late, &plainOn} {
		if err := asked(p); err != nil {
			t.Fatalf("%s once the user answered: %v", p.ID, err)
		}
	}
}

func TestAHomeOrSystemFolderIsRegisteredOnlyWhenConfirmed(t *testing.T) {
	f := newTrustFixture(t)
	home, err := filepath.EvalSymlinks(os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	inside := lifecycleDirectory(t, filepath.Join(home, "projects", "one"))
	for path, wide := range map[string]bool{
		home: true, filepath.Dir(home): true, "/": true, "/usr": true, "/tmp": true, "/mnt/c": true, "/media/disk": true,
		inside: false, "/usr/local/src": false, "/mnt/c/Users/someone/repo": false, "/tmp/work": false,
	} {
		if wideProjectDirectory(path) != wide {
			t.Errorf("%s: wide is %v", path, !wide)
		}
	}
	refused := f.do("POST", "/api/projects", jsonText(obj{"directory": home, "trust": true}))
	refusedWith(t, refused, http.StatusConflict, errWideProjectDirectory.Error(), codeProjectPathWide)
	f.s.mu.Lock()
	registered := len(f.s.projects)
	f.s.mu.Unlock()
	if registered != 0 {
		t.Fatal("the refused folder was registered")
	}
	project := f.register(t, jsonText(obj{"directory": inside}))
	if project.Directory != inside {
		t.Fatalf("a folder inside home: %+v", project)
	}
	// A path added to a Project is held to the same rule, before anything
	// else is asked of it.
	attached := f.do("POST", "/api/projects/"+project.ID+"/workspaces", jsonText(obj{"directory": "/usr"}))
	refusedWith(t, attached, http.StatusConflict, errWideProjectDirectory.Error(), codeProjectPathWide)
	if confirmed := f.do("POST", "/api/projects/"+project.ID+"/workspaces", jsonText(obj{"directory": "/usr", "confirmWide": true})); confirmed.Header().Get("Ez-Error") == codeProjectPathWide {
		t.Fatalf("a confirmed wide path is refused as wide: %d %s", confirmed.Code, confirmed.Body)
	}
	// Confirmation allows the parent as a separate, untrusted Project.
	confirmed := f.register(t, jsonText(obj{"directory": home, "confirmWide": true}))
	if confirmed.Directory != home || confirmed.ConfigTrusted || confirmed.ID == project.ID {
		t.Fatalf("a confirmed home folder: %+v", confirmed)
	}
}

// The home of another account is as wide as the user's own, in each layout a
// system or a mounted drive keeps homes in, and so is the root of a drive.
func TestAnotherAccountsHomeOrADriveIsAWideFolder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	accounts := filepath.Join(t.TempDir(), "passwd")
	if err := os.WriteFile(accounts, []byte("root:x:0:0:root:/root:/bin/bash\n"+
		"svc:x:998:998:service:/srv/accounts/svc:/usr/sbin/nologin\n"+
		"# a comment\nbroken line\nnobody:x:65534:65534:nobody:/nonexistent:/usr/sbin/nologin\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	was := accountsFile
	accountsFile = accounts
	t.Cleanup(func() { accountsFile = was })
	for path, wide := range map[string]bool{
		"/root": true, "/root/repo": false,
		"/home/other": true, "/home/other/": true, "/home/other/repo": false,
		"/Users/someone": true, "/Users/someone/code": false,
		"/var/home": true, "/var/home/someone": true, "/var/home/someone/code": false,
		"/mnt/c/Users": true, "/mnt/c/Users/someone": true, "/mnt/c/Users/someone/repo": false,
		"/mnt/c/Documents and Settings/someone": true, "/mnt/d/home/someone": true, "/mnt/d/home/someone/x": false,
		"/media/someone/disk": true, "/media/someone/disk/project": false,
		"/run/media/someone": true, "/run/media/someone/disk": true, "/run/media/someone/disk/project": false,
		"/Volumes/Backup": true, "/Volumes/Backup/project": false,
		// An account's home wherever it is, and the folders that hold it.
		"/srv/accounts/svc": true, "/srv/accounts": true, "/srv/accounts/svc/repo": false, "/srv/other": false,
		"/usr/local/src": false, "/tmp/work": false, "/var/lib/thing": false, "/opt/tool/src": false,
	} {
		if wideProjectDirectory(path) != wide {
			t.Errorf("%s: wide is %v", path, !wide)
		}
	}
	// Without a readable account list the layouts still hold.
	accountsFile = filepath.Join(t.TempDir(), "missing")
	if !wideProjectDirectory("/home/other") || wideProjectDirectory("/srv/accounts/svc") {
		t.Error("without the account list")
	}
}

func TestAnImportReadsAnUnregisteredDirectoryOnlyWithTheAnswer(t *testing.T) {
	f := newTrustFixture(t)
	dir := lifecycleDirectory(t, filepath.Join(t.TempDir(), "used before"))
	if _, err := f.reads.importSession(context.Background(), "ses_one", dir); !errors.Is(err, errConfigUntrusted) {
		t.Fatalf("reading a session of a directory nobody accepted: %v", err)
	}
	if sent := f.native.about(dir); len(sent) != 0 {
		t.Fatalf("Native was asked:\n%s", strings.Join(sent, "\n"))
	}
	// With the answer the request goes out (the double's empty answer is
	// then not the session, which is all this needs).
	if _, err := f.reads.trusting().importSession(context.Background(), "ses_one", dir); errors.Is(err, errConfigUntrusted) {
		t.Fatal("the answer in the request was not taken")
	}
	f.native.mu.Lock()
	asked := len(f.native.seen)
	f.native.mu.Unlock()
	if asked == 0 {
		t.Fatal("the session was not read")
	}
}

// The route of the same import: without the answer nothing is read and
// nothing is registered, and a home or system folder needs its own word.
func TestTheImportRouteTakesTheAnswerAndTheConfirmation(t *testing.T) {
	f := newTrustFixture(t)
	dir := lifecycleDirectory(t, filepath.Join(t.TempDir(), "used before"))
	apply := func(extra obj, directory string) *httptest.ResponseRecorder {
		body := obj{"provider": "reads", "epoch": "gen", "items": []obj{{"directory": directory, "native": "ses_one"}}}
		for key, value := range extra {
			body[key] = value
		}
		return f.do("POST", "/api/import", jsonText(body))
	}
	refusedWith(t, apply(nil, dir), http.StatusConflict, errConfigUntrusted.Error(), codeProjectUntrusted)
	home, err := filepath.EvalSymlinks(os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	refusedWith(t, apply(obj{"trust": true}, home), http.StatusConflict, errWideProjectDirectory.Error(), codeProjectPathWide)
	// A link to the home folder is the home folder.
	link := filepath.Join(t.TempDir(), "elsewhere")
	if err = os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	refusedWith(t, apply(obj{"trust": true}, link), http.StatusConflict, errWideProjectDirectory.Error(), codeProjectPathWide)
	f.s.mu.Lock()
	registered := len(f.s.projects)
	f.s.mu.Unlock()
	// The session is read by its ID, by a Provider scoped to the folder.
	if sent := f.native.about("ses_one"); registered != 0 || len(sent) != 0 {
		t.Fatalf("a refused import registered %d Projects and asked Native:\n%s", registered, strings.Join(sent, "\n"))
	}
	// With the answer it is read. (The double's empty answer is not that
	// session, so the import ends there, for another reason.)
	if rec := apply(obj{"trust": true}, dir); rec.Header().Get("Ez-Error") == codeProjectUntrusted || len(f.native.about("ses_one")) == 0 {
		t.Fatalf("an import with the answer: %d %s, asked %v", rec.Code, rec.Body, f.native.about("ses_one"))
	}

	// The answer that counts is the one about what this Provider reads.
	f.reads.Protocol = protocolClaude
	f.native.forget()
	refusedWith(t, apply(obj{"trust": true}, dir), http.StatusConflict, f.reads.worded(errConfigUntrusted).Error(), codeProjectUntrusted)
	if sent := f.native.about("ses_one"); len(sent) != 0 {
		t.Fatalf("asked about a session without Claude Code's answer:\n%s", strings.Join(sent, "\n"))
	}
	if rec := apply(obj{"trustClaude": true}, dir); rec.Header().Get("Ez-Error") == codeProjectUntrusted || len(f.native.about("ses_one")) == 0 {
		t.Fatalf("an import with Claude Code's answer: %d %s, asked %v", rec.Code, rec.Body, f.native.about("ses_one"))
	}
	f.reads.Protocol = protocolOpenCodeV2

	// The pair is the caller's. A session the Daemon knows to be in a
	// Project without the answer is not asked for by its ID under the name
	// of a folder that has one.
	held := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(t.TempDir(), "held"))}))
	has := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(t.TempDir(), "has")), "trust": true}))
	f.s.mu.Lock()
	f.s.sessions["reads~ses_held"] = Session{Key: "reads~ses_held", Provider: "reads", Native: "ses_held", Project: held.ID, Workspace: held.Workspaces[0].ID}
	f.s.mu.Unlock()
	f.native.forget()
	paired := f.do("POST", "/api/import", jsonText(obj{"provider": "reads", "epoch": "gen", "items": []obj{{"directory": has.Directory, "native": "ses_held"}}}))
	refusedWith(t, paired, http.StatusConflict, errConfigUntrusted.Error(), codeProjectUntrusted)
	if sent := f.native.about("ses_held"); len(sent) != 0 {
		t.Fatalf("a held session paired with a trusted folder was asked for:\n%s", strings.Join(sent, "\n"))
	}
}

func TestTheDaemonAnnouncesProjectTrustAndTheGatewayDoesNotRequireIt(t *testing.T) {
	for _, token := range []string{"project-trust-v1", "project-trust-carry-v1"} {
		if !slices.Contains(daemonFeatures, token) {
			t.Fatalf("%s is not announced", token)
		}
		// A Gateway restarted alone in front of an older Daemon keeps
		// working: the web asks only a Daemon that announces the token.
		if slices.Contains(gatewayFeatures, token) {
			t.Fatalf("the Gateway requires %s of its Daemon", token)
		}
	}
}
