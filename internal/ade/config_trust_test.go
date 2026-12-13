package ade

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
	// loaded is what GET /api/debug/location answers.
	loaded []string
}

func (n *trustNative) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw := make([]byte, 0)
	if r.Body != nil {
		buf := make([]byte, 64<<10)
		size, _ := r.Body.Read(buf)
		raw = buf[:size]
	}
	n.mu.Lock()
	query, _ := url.QueryUnescape(r.URL.RawQuery)
	n.seen = append(n.seen, r.Method+" "+r.URL.Path+"?"+query+" "+string(raw))
	loaded := n.loaded
	n.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/api/debug/location" {
		list := []obj{}
		for _, dir := range loaded {
			list = append(list, obj{"directory": dir})
		}
		_ = json.NewEncoder(w).Encode(list)
		return
	}
	_, _ = w.Write([]byte(`{"data":[]}`))
}

func (n *trustNative) forget() {
	n.mu.Lock()
	n.seen = nil
	n.mu.Unlock()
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
	// A home that no test path is inside of.
	t.Setenv("HOME", t.TempDir())
	f := &trustFixture{s: newState(), native: &trustNative{}}
	reg, projects, err := openProjects(t.TempDir(), "")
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
	if err := f.s.reconcile(ctx, f.reads); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if err := f.s.refreshScope(ctx, f.reads.inWorkspace(project.ID, ws), true); err != nil {
		t.Fatalf("a strict refresh of an untrusted workspace: %v", err)
	}
	for _, scope := range f.s.pollScopes(f.reads, nil, 0) {
		_ = f.s.refreshScope(ctx, scope, false)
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
	_ = f.s.reconcile(ctx, f.plain)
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
	_ = f.s.reconcile(ctx, f.reads)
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
	f.native.loaded = []string{home, dir, mine.Directory}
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

// The nearest registered folder decides for a directory below it.
func TestAFolderBelowARegisteredOneFollowsTheNearest(t *testing.T) {
	trust := &configTrust{}
	trust.follow(map[string]Project{
		"held":   {Workspaces: []Workspace{{Directory: "/work/held"}}},
		"nested": {ConfigTrusted: true, Workspaces: []Workspace{{Directory: "/work/held/vendor/mine"}}},
		"mine":   {ConfigTrusted: true, Workspaces: []Workspace{{Directory: "/work/mine"}}},
	})
	for directory, held := range map[string]bool{
		"/work/held": true, "/work/held/": true, "/work/held/a/b": true, "/work/held/vendor": true,
		"/work/held/vendor/mine": false, "/work/held/vendor/mine/src": false,
		"/work/mine": false, "/work/mine/src": false, "/work": false, "/": false, "/work/held-too": false,
		"": false, "work/held": false,
	} {
		if trust.holds(directory) != held {
			t.Errorf("%q: held is %v", directory, !held)
		}
	}
}

func TestRegistrationCarriesTheAnswerAboutTheRepositoryConfig(t *testing.T) {
	f := newTrustFixture(t)
	root := t.TempDir()
	trusted := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "mine")), "trust": true}))
	if !trusted.ConfigTrusted || !f.s.trust.allows(trusted.Directory) {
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
	if attached.Code != 200 || f.s.trust.allows(linked) || f.s.trust.allows(repo) {
		t.Fatalf("a worktree of an untrusted Project: %d %s", attached.Code, attached.Body)
	}
	again := f.register(t, jsonText(obj{"directory": linked, "trust": true}))
	if again.ID != project.ID || !again.ConfigTrusted || !f.s.trust.allows(linked) || !f.s.trust.allows(repo) {
		t.Fatalf("the answer for a worktree: %+v", again)
	}
	// Leaving takes the directories out of the sets. (A Project without the
	// answer: nothing of it is at a Provider, so nothing is asked first. The
	// double cannot answer the activity question for a trusted one.)
	other := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "left"))}))
	if !f.s.trust.holds(other.Directory) {
		t.Fatal("a Project without the answer is not held")
	}
	f.s.mu.Lock()
	delete(f.s.providers, "plain")
	delete(f.s.controls, "plain")
	f.s.mu.Unlock()
	if left := f.do("DELETE", "/api/projects/"+other.ID, ""); left.Code/100 != 2 {
		t.Fatalf("unregistering: %d %s", left.Code, left.Body)
	}
	if f.s.trust.holds(other.Directory) || f.s.trust.allows(other.Directory) {
		t.Fatal("an unregistered directory is still in the sets")
	}
	f.s.mu.Lock()
	delete(f.s.projects, project.ID)
	f.s.projectsChanged()
	f.s.mu.Unlock()
	if f.s.trust.allows(repo) || f.s.trust.allows(linked) {
		t.Fatal("an unregistered directory is still trusted")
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
	// Confirmed, it is registered like any other. (The folder inside it has
	// to go first: two registered paths do not contain each other.)
	f2 := newTrustFixture(t)
	home2, _ := filepath.EvalSymlinks(os.Getenv("HOME"))
	if project := f2.register(t, jsonText(obj{"directory": home2, "confirmWide": true})); project.Directory != home2 || project.ConfigTrusted {
		t.Fatalf("a confirmed home folder: %+v", project)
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
}

func TestTheDaemonAnnouncesProjectTrustAndTheGatewayDoesNotRequireIt(t *testing.T) {
	if !slices.Contains(daemonFeatures, "project-trust-v1") {
		t.Fatal("project-trust-v1 is not announced")
	}
	// A Gateway restarted alone in front of a v0.8.1 Daemon keeps working:
	// the web sends the answer only to a Daemon that announces the token.
	if slices.Contains(gatewayFeatures, "project-trust-v1") {
		t.Fatal("the Gateway requires project-trust-v1 of its Daemon")
	}
}
