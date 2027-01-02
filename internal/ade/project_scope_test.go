package ade

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ez-code/internal/compat"
)

// scopeNative is a Native double that keeps each session's rules and
// metadata the way 2.2.5, 2.4.3 and 2.5.1 were seen to: POST /api/session
// keeps the ones it is sent, PATCH replaces each list whole, and a fork
// copies the rules (and, with forkMetadata, as those versions do, the
// metadata). Every change moves the session's time, one of the rules or the
// metadata too.
type scopeNative struct {
	mu               sync.Mutex
	scopePlugin      string
	emptyPluginLists int
	sessions         map[string]obj
	seen             []string // "METHOD path"
	// ignores makes PATCH answer 204 and keep nothing; fails makes it fail.
	// unread is how many of the next reads of a session fail.
	ignores, fails bool
	unread         int
	prompts        int
	compacts       int
	created        []obj // the bodies of POST /api/session
	// requests is what GET /api/permission/request lists; replies the
	// decisions answered, as "<request> <decision>".
	requests []obj
	replies  []string
	// answers is what a decision is answered with instead of being taken.
	answers int
	// agents are what GET /api/agent lists, plugins what GET /api/plugin does
	// besides OpenCode's own and that of scopePlugin.
	agents, plugins []obj
	// before is told of a request before it is answered.
	before func(line string)
	// bodies are the prompts sent; messages what GET .../message lists,
	// newest first; forkTo moves a fork to another folder.
	bodies   []obj
	messages map[string][]obj
	forkTo   string
	// forkMetadata makes a fork copy the source's metadata too, its marker
	// with it, as the pinned versions do (scripts/project-scope-test.py).
	forkMetadata bool
	// saved are OpenCode's saved grants, listed at every location, or only at
	// the folder "at"; deleted the IDs removed, and deletedAt the folders they
	// were removed at.
	saved     []obj
	deleted   []string
	deletedAt []string
}

func (n *scopeNative) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if n.before != nil {
		n.before(r.Method + " " + r.URL.Path)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.seen = append(n.seen, r.Method+" "+r.URL.Path)
	var body obj
	_ = json.NewDecoder(r.Body).Decode(&body)
	reply := func(value any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(obj{"data": value})
	}
	copyOf := func(value any) any {
		raw, _ := json.Marshal(value)
		var out any
		_ = json.Unmarshal(raw, &out)
		return out
	}
	if r.URL.Path == "/api/plugin" {
		if n.emptyPluginLists > 0 {
			n.emptyPluginLists--
			reply([]obj{})
			return
		}
		listed := []obj{{"id": "opencode.config.mcp", "source": obj{"type": "builtin"}, "state": obj{"status": "active"}}}
		if n.scopePlugin != "" {
			listed = append(listed, obj{"id": "ez-code-project-scope", "source": obj{"type": "local", "path": n.scopePlugin}, "state": obj{"status": "active"}})
		}
		reply(append(listed, n.plugins...))
		return
	}
	if r.URL.Path == "/api/agent" {
		reply(n.agents)
		return
	}
	if r.URL.Path == "/api/session" && r.Method == http.MethodGet {
		listed := []any{}
		for _, id := range slices.Sorted(maps.Keys(n.sessions)) {
			if m := n.sessions[id]; object(m["location"])["directory"] == r.URL.Query().Get("directory") {
				listed = append(listed, copyOf(m))
			}
		}
		reply(listed)
		return
	}
	if r.URL.Path == "/api/session/active" {
		reply(obj{})
		return
	}
	if r.URL.Path == "/api/permission/saved" && r.Method == http.MethodGet {
		listed := []any{}
		for _, grant := range n.saved {
			if at := grant["at"]; at == nil || at == r.URL.Query().Get("location[directory]") {
				listed = append(listed, copyOf(grant))
			}
		}
		reply(listed)
		return
	}
	if id, ok := strings.CutPrefix(r.URL.Path, "/api/permission/saved/"); ok && r.Method == http.MethodDelete {
		n.deleted, n.deletedAt = append(n.deleted, id), append(n.deletedAt, r.URL.Query().Get("location[directory]"))
		n.saved = slices.DeleteFunc(n.saved, func(grant obj) bool { return grant["id"] == id })
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.URL.Path == "/api/permission/request" {
		listed := []any{}
		for _, request := range n.requests {
			listed = append(listed, copyOf(request))
		}
		reply(listed)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/session") {
		reply([]any{})
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/session"), "/")
	if r.Method == http.MethodPost && len(parts) == 1 {
		n.created = append(n.created, copyOf(body).(obj))
		id := fmt.Sprintf("ses_new%d", len(n.created))
		m := obj{"id": id, "title": body["title"], "agent": body["agent"], "model": body["model"], "location": body["location"], "permissions": []any{}}
		touch(m)
		for _, field := range []string{"permissions", "metadata"} {
			if value, ok := body[field]; ok {
				m[field] = copyOf(value)
			}
		}
		n.sessions[id] = m
		reply(copyOf(m))
		return
	}
	if len(parts) < 2 {
		http.NotFound(w, r)
		return
	}
	m, ok := n.sessions[parts[1]]
	if !ok {
		http.NotFound(w, r)
		return
	}
	switch {
	case len(parts) == 2 && r.Method == http.MethodGet && n.unread > 0:
		n.unread--
		http.Error(w, "not now", http.StatusServiceUnavailable)
	case len(parts) == 2 && r.Method == http.MethodGet:
		reply(copyOf(m))
	case len(parts) == 2 && r.Method == http.MethodPatch:
		if n.fails {
			http.Error(w, "no", http.StatusInternalServerError)
			return
		}
		if !n.ignores {
			for _, field := range []string{"permissions", "metadata", "title"} {
				if value, ok := body[field]; ok {
					m[field] = copyOf(value)
				}
			}
			touch(m)
		}
		w.WriteHeader(http.StatusNoContent)
	case len(parts) == 3 && parts[2] == "message" && r.Method == http.MethodGet:
		listed := []any{}
		for _, message := range n.messages[parts[1]] {
			listed = append(listed, copyOf(message))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(obj{"data": listed, "cursor": obj{}})
	case len(parts) == 4 && parts[2] == "message" && r.Method == http.MethodGet:
		for _, message := range n.messages[parts[1]] {
			if message["id"] == parts[3] {
				reply(copyOf(message))
				return
			}
		}
		http.NotFound(w, r)
	case len(parts) == 3 && parts[2] == "prompt" && r.Method == http.MethodPost:
		n.bodies = append(n.bodies, copyOf(body).(obj))
		n.prompts++
		touch(m)
		reply(obj{"id": body["id"], "sessionID": parts[1], "type": "user"})
	case len(parts) == 3 && parts[2] == "compact" && r.Method == http.MethodPost:
		n.compacts++
		reply(obj{"id": "msg_compaction"})
	case len(parts) == 5 && parts[2] == "permission" && parts[4] == "reply" && n.answers != 0:
		http.Error(w, "no", n.answers)
	case len(parts) == 5 && parts[2] == "permission" && parts[4] == "reply" && r.Method == http.MethodPost:
		n.replies = append(n.replies, parts[3]+" "+str(body["decision"]))
		n.requests = slices.DeleteFunc(n.requests, func(request obj) bool { return request["id"] == parts[3] })
		w.WriteHeader(http.StatusNoContent)
	case len(parts) == 3 && parts[2] == "fork" && r.Method == http.MethodPost:
		id := fmt.Sprintf("ses_fork%d", len(n.sessions)+1)
		fork := obj{"id": id, "title": m["title"], "location": m["location"], "permissions": copyOf(m["permissions"])}
		if n.forkMetadata {
			fork["metadata"] = copyOf(m["metadata"])
		}
		if n.forkTo != "" {
			fork["location"] = obj{"directory": n.forkTo}
		}
		touch(fork)
		n.sessions[id] = fork
		reply(copyOf(fork))
	default:
		http.NotFound(w, r)
	}
}

// touch moves the time m last changed to now, and in any case on.
func touch(m obj) {
	now := float64(time.Now().UnixMilli())
	was, _ := object(m["time"])["updated"].(float64)
	created, known := object(m["time"])["created"].(float64)
	if !known {
		created = now
	}
	m["time"] = obj{"created": created, "updated": max(was+1, now)}
}

func (n *scopeNative) session(id string) obj {
	n.mu.Lock()
	defer n.mu.Unlock()
	raw, _ := json.Marshal(n.sessions[id])
	var out obj
	_ = json.Unmarshal(raw, &out)
	return out
}

func (n *scopeNative) put(id string, m obj) {
	n.mu.Lock()
	defer n.mu.Unlock()
	raw, _ := json.Marshal(m)
	var stored obj
	_ = json.Unmarshal(raw, &stored)
	n.sessions[id] = stored
}

// count is the number of requests seen whose line is line.
func (n *scopeNative) count(line string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	found := 0
	for _, seen := range n.seen {
		if seen == line {
			found++
		}
	}
	return found
}

func (n *scopeNative) sent() (prompts, compacts int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.prompts, n.compacts
}

func (n *scopeNative) set(ignores, fails bool) {
	n.mu.Lock()
	n.ignores, n.fails = ignores, fails
	n.mu.Unlock()
}

// scopeFixture is a Daemon with Project A (Workspaces w1 and w2) and
// Project B, and a session of A in w1 on a Provider the Daemon runs.
type scopeFixture struct {
	t          *testing.T
	s          *State
	native     *scopeNative
	p          *Provider
	w1, w2, b1 string
	row        Session
	mux        *http.ServeMux
}

func scopeDirectory(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func newScopeFixture(t *testing.T) *scopeFixture {
	t.Helper()
	native := &scopeNative{sessions: map[string]obj{}}
	native.agents = []obj{{"id": "build", "mode": "primary", "permissions": []obj{{"action": "*", "resource": "*", "effect": "allow"}}}}
	server := httptest.NewServer(native)
	t.Cleanup(server.Close)
	s := promptTestState(t, filepath.Join(t.TempDir(), "receipts.sqlite"))
	f := &scopeFixture{t: t, s: s, native: native, w1: scopeDirectory(t), w2: scopeDirectory(t), b1: scopeDirectory(t)}
	f.p = &Provider{Config: Config{ID: "one", Protocol: "v2", Version: "2.4.3", Profile: scopeDirectory(t), Management: "managed"}, epoch: "first",
		client: server.Client(), address: server.URL, manageSessions: true, upstream: true, boundary: true, jobSupport: new(atomic.Int32)}
	f.p.calls = &callMemory{}
	f.p.catalog = new(atomic.Pointer[nativeCatalog])
	f.p.catalog.Store(&nativeCatalog{agents: []string{"build"}, models: []string{"a/b"}})
	s.projects["a"] = Project{ID: "a", Name: "A", Directory: f.w1, Workspaces: []Workspace{{ID: "w1", Directory: f.w1}, {ID: "w2", Directory: f.w2}}}
	s.projects["b"] = Project{ID: "b", Name: "B", Directory: f.b1, Workspaces: []Workspace{{ID: "b1", Directory: f.b1}}}
	s.providers[f.p.ID] = f.p
	s.health[f.p.ID] = Health{Process: true, API: true, Stream: true}
	s.controls = map[string]*providerControl{f.p.ID: {config: f.p.Config, lifecycle: "running"}}
	f.row = Session{Key: "one~ses_1", Native: "ses_1", Provider: f.p.ID, Project: "a", Workspace: "w1", Title: "작업", Agent: "build", Model: "a/b", Status: "idle", Attention: Attention{Known: true}}
	s.sessions[f.row.Key] = f.row
	// A v0.9.0 session: a rule of the user's own, and no block.
	native.put("ses_1", obj{"id": "ses_1", "title": "작업", "location": obj{"directory": f.w1},
		"permissions": []any{obj{"action": "bash", "resource": "rm *", "effect": "deny"}}, "metadata": obj{"other": "kept"}})
	s.projectScope.index(s.scopeRegistryLocked())
	f.mux = http.NewServeMux()
	f.mux.HandleFunc("POST /api/sessions/{key}/prompt", s.promptRoute(context.Background(), s.sessionLookup))
	s.attentionRoutes(f.mux, context.Background())
	s.boundaryRoutes(f.mux)
	s.transferRoutes(f.mux)
	f.mux.HandleFunc("POST /api/sessions", s.createSessionRoute(context.Background()))
	s.sessionControlRoutes(context.Background(), f.mux, s.sessionLookup)
	s.managementRoutes(f.mux, s.sessionLookup)
	s.projectManagementRoutes(f.mux)
	t.Cleanup(s.background.Wait)
	return f
}

func (f *scopeFixture) post(path string, body obj) *httptest.ResponseRecorder {
	f.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		f.t.Fatal(err)
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(raw))))
	return w
}

func (f *scopeFixture) prompt(body obj) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.post("/api/sessions/"+f.row.Key+"/prompt", body)
}

// block is the block a session of project should hold now.
func (f *scopeFixture) block(project string, grants ...scopeGrant) []any {
	f.s.mu.Lock()
	registry := f.s.scopeRegistryLocked()
	f.s.mu.Unlock()
	var out []any
	for _, rule := range scopeRules(registry, project, scopeAccess{use: f.s.projectScope.usable(project), grants: grants}) {
		out = append(out, rule.native())
	}
	return out
}

func (f *scopeFixture) receipts() int {
	f.t.Helper()
	var n int
	if err := f.s.registry.db.QueryRow("SELECT count(*) FROM prompt_receipts").Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func ruleList(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func TestTheBoundaryRulesAskForOtherProjectsAndAllowTheSessionsOwn(t *testing.T) {
	root := scopeDirectory(t)
	mk := func(path string) string {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	a := mk(filepath.Join(root, "a"))
	tree := mk(filepath.Join(root, "trees", "a-two"))
	b := mk(filepath.Join(root, "b"))
	inner := mk(filepath.Join(b, "vendor", "c"))
	// A Worktree of A registered through a link: both forms are named.
	link := filepath.Join(root, "link")
	if err := os.Symlink(tree, link); err != nil {
		t.Fatal(err)
	}
	wild := mk(filepath.Join(root, "odd*name"))
	registry := []scopeProject{
		{id: "a", directories: []string{a, link + "/"}},
		{id: "b", directories: []string{b}},
		{id: "c", directories: []string{inner}},
		{id: "w", directories: []string{wild}},
	}
	got := scopeRules(registry, "a", scopeAccess{grants: []scopeGrant{{"external_directory", b + "/notes/*"}}})
	// The grant sorts at its folder's depth, after the registered folders of
	// that depth: C, registered deeper inside B, still asks after it. A
	// command whose text names B or C asks too.
	want := []scopeRule{
		{"external_directory", a + "/*", "allow"},
		{"shell", "*" + b + "*", "ask"},
		{"external_directory", b + "/*", "ask"},
		{"external_directory", link + "/*", "allow"},
		{"external_directory", tree + "/*", "allow"},
		{"external_directory", b + "/notes/*", "allow"},
		{"shell", "*" + inner + "*", "ask"},
		{"external_directory", inner + "/*", "ask"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("rules for A:\n got %v\nwant %v", got, want)
	}
	// A grant of shell commands for B takes B's shell rule away and adds
	// nothing: C's stays, and so does B's folder rule.
	shell := scopeRules(registry, "a", scopeAccess{grants: []scopeGrant{{"shell", "*" + b + "*"}}})
	if slices.Contains(shell, scopeRule{"shell", "*" + b + "*", "ask"}) || !slices.Contains(shell, scopeRule{"shell", "*" + inner + "*", "ask"}) ||
		!slices.Contains(shell, scopeRule{"external_directory", b + "/*", "ask"}) || slices.ContainsFunc(shell, func(r scopeRule) bool { return r.Action == "shell" && r.Effect != "ask" }) {
		t.Fatalf("rules for A with B's shell commands granted: %v", shell)
	}
	// Seen from C, nested in B: B asks, and C's own folder is allowed
	// after it, so C's files never ask while B's do.
	fromC := scopeRules(registry, "c", scopeAccess{})
	if fromC[len(fromC)-1] != (scopeRule{"external_directory", inner + "/*", "allow"}) || !slices.Contains(fromC, scopeRule{"external_directory", b + "/*", "ask"}) {
		t.Fatalf("rules for C: %v", fromC)
	}
	// Seen from B, C is asked about after B's own allow.
	fromB := scopeRules(registry, "b", scopeAccess{})
	if i, j := slices.Index(fromB, scopeRule{"external_directory", b + "/*", "allow"}), slices.Index(fromB, scopeRule{"external_directory", inner + "/*", "ask"}); i < 0 || j < i {
		t.Fatalf("rules for B: %v", fromB)
	}
	for _, rule := range got {
		folder := strings.TrimSuffix(rule.Resource, "/*")
		if rule.Action == "shell" {
			folder = strings.TrimSuffix(strings.TrimPrefix(rule.Resource, "*"), "*")
		}
		if strings.ContainsAny(folder, "*?") {
			t.Fatalf("a wildcard path became a rule: %v", rule)
		}
	}
	// Nothing outside the registered Workspaces, and nothing for MCP; a
	// shell rule only asks, about a registered folder.
	for _, rule := range append(got, fromB...) {
		shellRule := rule.Action == "shell" && rule.Effect == "ask" && slices.Contains([]string{"*" + b + "*", "*" + inner + "*", "*" + a + "*", "*" + link + "*", "*" + tree + "*"}, rule.Resource)
		if rule.Action != "external_directory" && !shellRule || rule.Resource == "*" || rule.Effect == "deny" {
			t.Fatalf("a rule beyond the boundary: %v", rule)
		}
	}
}

// A Project the user lets this one use is asked about no longer. Nothing in
// the block opens it either: what the user's own configuration closes stays
// closed, and a Project registered inside of it still asks.
func TestTheBoundaryRulesLeaveAnAllowedProjectAlone(t *testing.T) {
	root := scopeDirectory(t)
	mk := func(path ...string) string {
		dir := filepath.Join(append([]string{root}, path...)...)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	a, b, inner := mk("a"), mk("b"), mk("b", "vendor", "c")
	around, within := mk("d"), mk("d", "sub", "e")
	registry := []scopeProject{
		{id: "a", directories: []string{a}},
		{id: "b", directories: []string{b}},
		{id: "c", directories: []string{inner}},
		{id: "d", directories: []string{around}},
		{id: "e", directories: []string{within}},
	}
	use := map[string]bool{"b": true, "e": true}
	got := scopeRules(registry, "a", scopeAccess{use: use})
	want := []scopeRule{
		{"external_directory", a + "/*", "allow"},
		{"shell", "*" + around + "*", "ask"},
		{"external_directory", around + "/*", "ask"},
		{"shell", "*" + inner + "*", "ask"},
		{"external_directory", inner + "/*", "ask"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("rules for A:\n got %v\nwant %v", got, want)
	}
	closed := []scopeRule{{"*", "*", "allow"}, {"external_directory", "*", "deny"}}
	for _, check := range []struct {
		rules           []scopeRule
		action, on, say string
	}{
		{allowAll, "external_directory", b + "/src/*", "allow"},
		{allowAll, "shell", "cat " + b + "/x", "allow"},
		{allowAll, "external_directory", inner + "/*", "ask"},
		{allowAll, "shell", "cat " + inner + "/x", "ask"},
		{closed, "external_directory", b + "/src/*", "deny"},
		// The rule of the folder around it asks; the Daemon answers.
		{allowAll, "external_directory", within + "/*", "ask"},
		{allowAll, "shell", "cat " + within + "/x", "ask"},
	} {
		if effect := nativeEffect(slices.Concat(check.rules, got), check.action, check.on); effect != check.say {
			t.Errorf("%s on %s: %s, want %s", check.action, check.on, effect, check.say)
		}
	}
	// The other way round nothing changed.
	if back := scopeRules(registry, "b", scopeAccess{}); !slices.Contains(back, scopeRule{"external_directory", a + "/*", "ask"}) {
		t.Fatalf("rules for B: %v", back)
	}
	// An adapter that tells by itself whose folder a path is in is told the
	// folders the session may use, and every other rule is the same.
	named := scopeRules(registry, "a", scopeAccess{use: use, named: true})
	var folders []string
	for _, rule := range named {
		if rule.Action == scopeUsable {
			if rule.Effect != "allow" {
				t.Fatalf("%v", rule)
			}
			folders = append(folders, strings.TrimSuffix(rule.Resource, "/*"))
		}
	}
	rest := slices.DeleteFunc(slices.Clone(named), func(rule scopeRule) bool { return rule.Action == scopeUsable })
	if !slices.Equal(folders, []string{a, b, within}) || !slices.Equal(rest, want) {
		t.Fatalf("named %v among\n%v", folders, named)
	}
	if i, j := slices.Index(named, scopeRule{"external_directory", around + "/*", "ask"}), slices.Index(named, scopeRule{scopeUsable, within + "/*", "allow"}); j < i {
		t.Fatalf("the folder inside of another comes first: %v", named)
	}
}

func TestANewSessionIsCreatedWithTheBoundaryRules(t *testing.T) {
	f := newScopeFixture(t)
	w := f.post("/api/sessions", obj{"provider": "one", "project": "a", "workspace": "w2", "model": "a/b", "agent": "build"})
	if w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	f.native.mu.Lock()
	body := f.native.created[0]
	f.native.mu.Unlock()
	if ruleList(body["permissions"]) != ruleList(f.block("a")) {
		t.Fatalf("the create body's rules: %s", ruleList(body["permissions"]))
	}
	marker, ok := scopeMarkerOf(body["metadata"])
	if !ok || marker.Count != len(f.block("a")) {
		t.Fatalf("the create body's marker: %v", body["metadata"])
	}
	var created struct{ Key string }
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if f.s.projectScope.sessionFailed(created.Key) || f.native.count("PATCH /api/session/ses_new1") != 0 {
		t.Fatal("a session created with its rules was not taken as verified")
	}
	// The Daemon's own self-check, and a Provider it does not run, send none.
	f.p.boundary = false
	if w := f.post("/api/sessions", obj{"provider": "one", "project": "a", "workspace": "w1", "model": "a/b", "agent": "build"}); w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	f.native.mu.Lock()
	plain := f.native.created[1]
	f.native.mu.Unlock()
	if _, ok := plain["permissions"]; ok {
		t.Fatalf("rules were sent without the boundary: %v", plain)
	}
}

func TestAReadOnlyReviewKeepsOnlyItsDenyRule(t *testing.T) {
	f := newScopeFixture(t)
	if _, err := f.p.inWorkspace("a", Workspace{ID: "w1", Directory: f.w1}).createSession(context.Background(), "리뷰", "build", "a/b", "ses_review", nil); err == nil {
		// The double does not keep the review ID, so the create is refused
		// after it was sent; the body is what this is about.
		t.Fatal("the double was taken for a review")
	}
	f.native.mu.Lock()
	body := f.native.created[0]
	f.native.mu.Unlock()
	if ruleList(body["permissions"]) != `[{"action":"*","effect":"deny","resource":"*"}]` || ruleList(body["metadata"]) != `{"ezCodeReadOnlyReview":true}` {
		t.Fatalf("a review's create body: %v", body)
	}
	// And a prompt to a review is not given the block.
	review := f.row
	review.Key, review.Native, review.ReadOnlyReview = "one~ses_rev", "ses_rev", true
	if err := f.s.ensureProjectScope(context.Background(), f.p.inWorkspace("a", Workspace{ID: "w1", Directory: f.w1}), review, nil); err != nil || f.native.count("GET /api/session/ses_rev") != 0 {
		t.Fatalf("a review was checked for the block: %v", err)
	}
}

func TestAPromptIsSentOnlyAfterTheBoundaryRulesAreVerified(t *testing.T) {
	user := obj{"action": "bash", "resource": "rm *", "effect": "deny"}
	t.Run("a session without the rules gets them first, and keeps its own", func(t *testing.T) {
		f := newScopeFixture(t)
		if w := f.prompt(obj{"text": "계속", "requestId": token()[:32]}); w.Code != http.StatusAccepted {
			t.Fatalf("prompt: %d %s", w.Code, w.Body)
		}
		m := f.native.session("ses_1")
		if want := ruleList(append([]any{user}, f.block("a")...)); ruleList(m["permissions"]) != want {
			t.Fatalf("rules after the first prompt:\n got %s\nwant %s", ruleList(m["permissions"]), want)
		}
		if object(m["metadata"])["other"] != "kept" {
			t.Fatalf("the session's own metadata was lost: %v", m["metadata"])
		}
		if prompts, _ := f.native.sent(); prompts != 1 || f.native.count("PATCH /api/session/ses_1") != 1 {
			t.Fatalf("prompts %d, patches %d", prompts, f.native.count("PATCH /api/session/ses_1"))
		}
		// Verified: the next prompt reads the session once and writes nothing.
		f.s.mu.Lock()
		delete(f.s.submitting, f.row.Key)
		f.s.mu.Unlock()
		reads := f.native.count("GET /api/session/ses_1")
		if w := f.prompt(obj{"text": "다음", "requestId": token()[:32]}); w.Code != http.StatusAccepted {
			t.Fatalf("second prompt: %d %s", w.Code, w.Body)
		}
		if f.native.count("PATCH /api/session/ses_1") != 1 || f.native.count("GET /api/session/ses_1") != reads+1 {
			t.Fatalf("a verified session was written again: patches %d, reads %d", f.native.count("PATCH /api/session/ses_1"), f.native.count("GET /api/session/ses_1")-reads)
		}
	})
	t.Run("rules another client put after the block are kept before it", func(t *testing.T) {
		f := newScopeFixture(t)
		block := f.block("a")
		opened := obj{"action": "external_directory", "resource": "*", "effect": "allow"}
		f.native.put("ses_1", obj{"id": "ses_1", "location": obj{"directory": f.w1},
			"permissions": append(append([]any{user}, block...), opened),
			"metadata":    obj{"ezCodeScope": markerOf(scopeViewOf(block)).native()}})
		if w := f.prompt(obj{"text": "계속", "requestId": token()[:32]}); w.Code != http.StatusAccepted {
			t.Fatalf("prompt: %d %s", w.Code, w.Body)
		}
		if got, want := ruleList(f.native.session("ses_1")["permissions"]), ruleList(append([]any{user, opened}, block...)); got != want {
			t.Fatalf("rules:\n got %s\nwant %s", got, want)
		}
	})
	t.Run("a block changed in place is written again", func(t *testing.T) {
		f := newScopeFixture(t)
		block := f.block("a")
		changed := slices.Clone(block)
		changed[0] = obj{"action": "external_directory", "resource": f.b1 + "/*", "effect": "allow"}
		f.native.put("ses_1", obj{"id": "ses_1", "location": obj{"directory": f.w1},
			"permissions": changed, "metadata": obj{"ezCodeScope": markerOf(scopeViewOf(block)).native()}})
		if w := f.prompt(obj{"text": "계속", "requestId": token()[:32]}); w.Code != http.StatusAccepted {
			t.Fatalf("prompt: %d %s", w.Code, w.Body)
		}
		got := f.native.session("ses_1")["permissions"]
		if tail := rows(got)[len(rows(got))-len(block):]; ruleList(tail) != ruleList(block) {
			t.Fatalf("rules: %s", ruleList(got))
		}
	})
	for _, failure := range []struct {
		name           string
		ignores, fails bool
	}{
		{"Native does not keep the rules", true, false},
		{"Native refuses the change", false, true},
	} {
		t.Run(failure.name, func(t *testing.T) {
			f := newScopeFixture(t)
			f.native.set(failure.ignores, failure.fails)
			refusedWith(t, f.prompt(obj{"text": "계속", "requestId": token()[:32]}), http.StatusConflict, errProjectScopeUnverified.Error(), codeProjectScopeUnverified)
			if prompts, _ := f.native.sent(); prompts != 0 || f.receipts() != 0 {
				t.Fatalf("refused, yet %d prompts and %d receipts", prompts, f.receipts())
			}
			// A client older than receipts is refused the same way, before
			// the session is marked as sending.
			refusedWith(t, f.prompt(obj{"text": "계속"}), http.StatusConflict, errProjectScopeUnverified.Error(), codeProjectScopeUnverified)
			f.s.mu.Lock()
			marked := f.s.submitting[f.row.Key]
			f.s.mu.Unlock()
			if prompts, _ := f.native.sent(); prompts != 0 || marked {
				t.Fatalf("a plain prompt went on: %d prompts, marked %v", prompts, marked)
			}
			if !f.s.projectScope.sessionFailed(f.row.Key) {
				t.Fatal("the failure was not recorded")
			}
			// Once Native keeps them, the prompt goes.
			f.native.set(false, false)
			if w := f.prompt(obj{"text": "계속", "requestId": token()[:32]}); w.Code != http.StatusAccepted || f.s.projectScope.sessionFailed(f.row.Key) {
				t.Fatalf("after recovery: %d %s", w.Code, w.Body)
			}
		})
	}
}

func scopeViewOf(rules []any) []scopeRule {
	view := make([]scopeRule, len(rules))
	for i, rule := range rules {
		view[i] = scopeRuleOf(rule)
	}
	return view
}

func TestACompactionWaitsForTheBoundaryRules(t *testing.T) {
	f := newScopeFixture(t)
	f.native.set(true, false)
	refusedWith(t, f.post("/api/sessions/"+f.row.Key+"/compact", obj{}), http.StatusConflict, errProjectScopeUnverified.Error(), codeProjectScopeUnverified)
	if _, compacts := f.native.sent(); compacts != 0 {
		t.Fatal("a compaction was started without the rules")
	}
	f.native.set(false, false)
	if w := f.post("/api/sessions/"+f.row.Key+"/compact", obj{}); w.Code != http.StatusAccepted {
		t.Fatalf("compaction: %d %s", w.Code, w.Body)
	}
	if _, compacts := f.native.sent(); compacts != 1 || ruleList(rows(f.native.session("ses_1")["permissions"])[1:]) != ruleList(f.block("a")) {
		t.Fatalf("compactions %d, rules %s", compacts, ruleList(f.native.session("ses_1")["permissions"]))
	}
}

func TestAQueuedPromptWhoseRulesCannotBeVerifiedStaysQueuedWithTheReason(t *testing.T) {
	f := newQueueFixture(t)
	shortQueueGrace(t)
	// The double's session has no location: its rules cannot be verified.
	f.p.boundary = true
	f.insert(t, queueID(0), "waiting")
	f.drain(t, queueID(0))
	if got := f.state(t, queueID(0)); got != "blocked" || f.native.sent() != 0 || f.receipts(t) != 0 {
		t.Fatalf("state %s, Native writes %d, receipts %d", got, f.native.sent(), f.receipts(t))
	}
	items := f.listed(t)
	if len(items) != 1 || items[0].Reason != "scope" {
		t.Fatalf("listed %+v", items)
	}
	// The same row goes out once the rules can be checked (control).
	g := newQueueFixture(t)
	g.insert(t, queueID(0), "waiting")
	g.drain(t, queueID(0))
	if got := g.state(t, queueID(0)); got != "sending" || g.native.sent() != 1 {
		t.Fatalf("control: state %s, writes %d", got, g.native.sent())
	}
}

func TestAScheduledRunWhoseRulesCannotBeVerifiedIsRecordedAndTheScheduleGoesOn(t *testing.T) {
	f := newScheduleFixture(t)
	f.p.boundary = true
	sc := f.create(t, sessionSchedule(nil))
	f.at(seoul(t, f, 11, 9, 0, 1))
	f.step(t)
	got := f.row(t, sc.ID)
	if got.LastStatus != "failed" || got.LastDetail != scheduleScopeFailure || !got.Enabled || got.Next != seoul(t, f, 12, 9, 0, 0).UnixMilli() {
		t.Fatalf("after the refused run %+v", got)
	}
	if rows := f.queueRows(t); len(rows) != 0 || f.native.sent() != 0 {
		t.Fatalf("queued %d rows, sent %d", len(rows), f.native.sent())
	}
}

func TestAForkGetsTheRulesOfItsOwnAndNotTheGrantsOfItsSource(t *testing.T) {
	// Native copies the rules into a fork, and the pinned versions the
	// metadata, the source's marker with it, too; a Native that does not
	// is checked as well.
	for _, copies := range []bool{false, true} {
		t.Run(fmt.Sprintf("metadata copied %v", copies), func(t *testing.T) {
			f := newScopeFixture(t)
			f.native.forkMetadata = copies
			user := obj{"action": "bash", "resource": "rm *", "effect": "deny"}
			// The source holds its block with a grant to B, as "이 세션에서 허용" left it.
			f.s.projectScope.grants[f.row.Key] = []boundaryGrant{{ID: "g1", Action: "external_directory", Pattern: f.b1 + "/*"}}
			source := f.block("a", scopeGrant{"external_directory", f.b1 + "/*"})
			f.native.put("ses_1", obj{"id": "ses_1", "title": "작업", "location": obj{"directory": f.w1},
				"permissions": append([]any{user}, source...), "metadata": obj{"ezCodeScope": markerOf(scopeViewOf(source)).native()}})
			w := f.post("/api/sessions/"+f.row.Key+"/manage", obj{"project": "a", "workspace": "w1", "epoch": "first", "generation": f.s.generation, "action": "fork"})
			if w.Code != 200 {
				t.Fatalf("fork: %d %s", w.Code, w.Body)
			}
			var out struct{ Key string }
			_ = json.Unmarshal(w.Body.Bytes(), &out)
			_, id, _ := strings.Cut(out.Key, "~")
			fork := f.native.session(id)
			if got, want := ruleList(fork["permissions"]), ruleList(append([]any{user}, f.block("a")...)); got != want {
				t.Fatalf("the fork's rules:\n got %s\nwant %s", got, want)
			}
			if marker, ok := scopeMarkerOf(fork["metadata"]); !ok || marker != markerOf(scopeViewOf(f.block("a"))) {
				t.Fatalf("the fork's marker: %v", fork["metadata"])
			}
		})
	}
}

func TestRulesTheDaemonDidNotWriteAreCheckedAgain(t *testing.T) {
	f := newScopeFixture(t)
	if w := f.prompt(obj{"text": "계속", "requestId": token()[:32]}); w.Code != http.StatusAccepted {
		t.Fatalf("prompt: %d %s", w.Code, w.Body)
	}
	written := rows(f.native.session("ses_1")["permissions"])
	// The event of the Daemon's own write.
	f.s.nativeEvent(context.Background(), f.p, obj{"type": "session.permissions", "data": obj{"sessionID": "ses_1", "permissions": written}})
	if batch := f.s.projectScope.take(10); len(batch) != 0 {
		t.Fatalf("the Daemon's own write was queued: %v", batch)
	}
	// Another client opens B.
	opened := append(slices.Clone(written), obj{"action": "external_directory", "resource": f.b1 + "/*", "effect": "allow"})
	f.native.put("ses_1", obj{"id": "ses_1", "location": obj{"directory": f.w1}, "permissions": opened, "metadata": f.native.session("ses_1")["metadata"]})
	f.s.nativeEvent(context.Background(), f.p, obj{"type": "session.permissions", "data": obj{"sessionID": "ses_1", "permissions": opened}})
	batch := f.s.projectScope.take(10)
	if _, queued := batch[f.row.Key]; !queued {
		t.Fatalf("a foreign change was not queued: %v", batch)
	}
	for key, hint := range batch {
		f.s.recheckProjectScope(context.Background(), key, hint)
	}
	got := rows(f.native.session("ses_1")["permissions"])
	if ruleList(got[len(got)-len(f.block("a")):]) != ruleList(f.block("a")) {
		t.Fatalf("the block is not last again: %s", ruleList(got))
	}
}

func TestARegistryChangeChecksTheSessionsAgain(t *testing.T) {
	f := newScopeFixture(t)
	if w := f.prompt(obj{"text": "계속", "requestId": token()[:32]}); w.Code != http.StatusAccepted {
		t.Fatalf("prompt: %d %s", w.Code, w.Body)
	}
	before := f.s.projectScope.generation.Load()
	c := scopeDirectory(t)
	f.s.mu.Lock()
	f.s.projects["c"] = Project{ID: "c", Name: "C", Directory: c, Workspaces: []Workspace{{ID: "c1", Directory: c}}}
	f.s.projectsChanged()
	f.s.mu.Unlock()
	if f.s.projectScope.generation.Load() == before {
		t.Fatal("the registry change did not move the generation")
	}
	batch := f.s.projectScope.take(10)
	if _, queued := batch[f.row.Key]; !queued {
		t.Fatalf("the session was not queued: %v", batch)
	}
	for key, hint := range batch {
		f.s.recheckProjectScope(context.Background(), key, hint)
	}
	if !slices.ContainsFunc(rows(f.native.session("ses_1")["permissions"]), func(v any) bool {
		return scopeRuleOf(v) == scopeRule{"external_directory", c + "/*", "ask"}
	}) {
		t.Fatalf("the new Project is not asked about: %s", ruleList(f.native.session("ses_1")["permissions"]))
	}
}

// Projects come and go, and are allowed things, while a message waits for the
// check of its session. That is no reason to refuse it.
func TestAPromptIsSentWhileProjectsChange(t *testing.T) {
	const read = "GET /api/session/ses_1"
	// during runs change with each of the first n reads of the session.
	during := func(f *scopeFixture, n int32, change func(i int32)) {
		var reads atomic.Int32
		f.native.before = func(line string) {
			if line != read {
				return
			}
			if i := reads.Add(1); i <= n {
				change(i)
			}
		}
	}
	register := func(f *scopeFixture, id string) string {
		dir := scopeDirectory(f.t)
		f.s.mu.Lock()
		f.s.projects[id] = Project{ID: id, Name: id, Directory: dir, Workspaces: []Workspace{{ID: id + "1", Directory: dir}}}
		f.s.projectsChanged()
		f.s.mu.Unlock()
		return dir
	}
	sent := func(f *scopeFixture, what string) {
		f.t.Helper()
		f.s.mu.Lock()
		delete(f.s.submitting, f.row.Key)
		f.s.mu.Unlock()
		if w := f.prompt(obj{"text": what, "requestId": token()[:32]}); w.Code != http.StatusAccepted {
			f.t.Fatalf("%s: %d %s", what, w.Code, w.Body)
		}
	}
	t.Run("the precise check keeps nothing in the session that could change", func(t *testing.T) {
		f := newScopeFixture(t)
		f.p.scopeHook = &workspaceHooks{}
		f.native.scopePlugin = filepath.Join(f.p.Profile, boundaryPluginDir)
		sent(f, "the first message")
		reads, writes := f.native.count(read), f.native.count("PATCH /api/session/ses_1")
		during(f, 100, func(i int32) { register(f, fmt.Sprint("c", i)) })
		sent(f, "a message while Projects are registered")
		if n := f.native.count(read) - reads; n != 1 || f.native.count("PATCH /api/session/ses_1") != writes {
			t.Fatalf("the session was read %d times and written %d times", n, f.native.count("PATCH /api/session/ses_1")-writes)
		}
	})
	t.Run("what other Projects are allowed is not in the rules", func(t *testing.T) {
		f := newScopeFixture(t)
		register(f, "c")
		f.inDatabase()
		sent(f, "the first message")
		writes := f.native.count("PATCH /api/session/ses_1")
		during(f, 100, func(i int32) {
			if i%2 == 1 {
				f.allow("b", accessUse, "c")
			} else if _, err := f.s.revokeAccess(f.t.Context(), "b", "c", accessUse); err != nil {
				f.t.Error(err)
			}
		})
		sent(f, "a message while another Project is allowed things")
		if n := f.native.count("PATCH /api/session/ses_1") - writes; n != 0 {
			t.Fatalf("the same rules were written %d times", n)
		}
	})
	t.Run("rules that did change are written until they hold", func(t *testing.T) {
		f := newScopeFixture(t)
		var added []string
		during(f, 7, func(i int32) { added = append(added, register(f, fmt.Sprint("c", i))) })
		sent(f, "a message while Projects are registered")
		if len(added) != 7 {
			t.Fatalf("%d Projects were registered", len(added))
		}
		rules := scopeViewOf(rows(f.native.session("ses_1")["permissions"]))
		for _, dir := range added {
			if !slices.Contains(rules, scopeRule{"external_directory", dir + "/*", "ask"}) {
				t.Fatalf("sent without the rule for %s", dir)
			}
		}
	})
	t.Run("a consent that is taken back meanwhile does not hold any more", func(t *testing.T) {
		f := newScopeFixture(t)
		f.inDatabase()
		f.allow("a", accessUse, "b")
		sent(f, "the first message")
		during(f, 1, func(int32) {
			if _, err := f.s.revokeAccess(f.t.Context(), "a", "b", accessUse); err != nil {
				f.t.Error(err)
			}
		})
		asked := scopeRule{"external_directory", f.b1 + "/*", "ask"}
		if slices.Contains(scopeViewOf(rows(f.native.session("ses_1")["permissions"])), asked) {
			t.Fatal("asked about although it is allowed")
		}
		sent(f, "a message while the consent is taken back")
		if !slices.Contains(scopeViewOf(rows(f.native.session("ses_1")["permissions"])), asked) {
			t.Fatal("sent with the consent that was taken back")
		}
	})
}

func TestTheDaemonAnnouncesProjectScopeAndTheGatewayDoesNotRequireIt(t *testing.T) {
	if !slices.Contains(daemonFeatures, "project-scope-v2") || slices.Contains(gatewayFeatures, "project-scope-v2") {
		t.Fatal("project-scope-v2 must be negotiated with the browser")
	}
	if !slices.Contains(daemonFeatures, "project-scope-v1") {
		t.Fatal("project-scope-v1 is not announced")
	}
	if slices.Contains(gatewayFeatures, "project-scope-v1") {
		t.Fatal("the Gateway requires project-scope-v1 of its Daemon")
	}
}

func TestTheProviderShowsWhetherTheBoundaryIsApplied(t *testing.T) {
	f := newScopeFixture(t)
	status := func() (any, string) {
		f.s.mu.Lock()
		defer f.s.mu.Unlock()
		caps := f.s.providerCapabilities(f.p)
		return caps.ProjectScope, caps.Reasons["projectScope"]
	}
	// Not before its saved grants were read (boundary_saved.go).
	if got, reason := status(); got != "unverified" || reason == "" {
		t.Fatalf("before the saved grants were read: %v %q", got, reason)
	}
	if err := f.s.readSavedGrants(context.Background(), f.p); err != nil {
		t.Fatal(err)
	}
	if got, reason := status(); got != "applied" || reason != "" {
		t.Fatalf("a verified pin: %v %q", got, reason)
	}
	f.native.set(true, false)
	f.prompt(obj{"text": "계속", "requestId": token()[:32]})
	if got, reason := status(); got != "unverified" || reason == "" {
		t.Fatalf("after a failed check: %v %q", got, reason)
	}
	f.native.set(false, false)
	f.prompt(obj{"text": "계속", "requestId": token()[:32]})
	if got, _ := status(); got != "applied" {
		t.Fatalf("after the check passed again: %v", got)
	}
	// treatAs does not raise it: only an official pinned binary or an explicit
	// security boundary trust opt-in with a valid permission contract verifies it.
	f.p.upstream, f.p.treatedAs = false, "2.4.3"
	if got, _ := status(); got != "unverified" {
		t.Fatalf("a binary treated as a pin: %v", got)
	}
	schema := loadSchemaSummary(t, "2.4.3")
	f.p.compatChecks = compat.Default().EvaluateOpenAPISchema(protocolOpenCodeV2, schema.Operations, schema.Events, nil)
	f.p.Version = "2.6.8"
	f.p.TrustSecurityBoundaries, f.p.TrustSecurityMajor = true, 2
	if got, reason := status(); got != "applied" || reason != "" {
		t.Fatalf("unpinned binary with explicit trust opt-in: %v %q", got, reason)
	}
	// Moving to the next major revokes trust automatically.
	f.p.Version = "3.0.0"
	if got, _ := status(); got != "unverified" {
		t.Fatalf("after moving to major 3: %v", got)
	}
}

func TestAnImportedSessionIsCheckedForTheBoundaryRules(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "selected")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	registry, _, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	defer registry.db.Close()
	s := newState()
	s.registry = registry
	if err := s.initImports(); err != nil {
		t.Fatal(err)
	}
	p := &Provider{Config: Config{ID: "v2", Protocol: "v2"}, boundary: true}
	s.providers[p.ID] = p
	selection := importSelections{dirs: []string{path},
		paths:    map[string]importLocalPath{path: {info: importPathInfo(path)}},
		sessions: map[string][]obj{path: {{"id": "ses_selected", "title": "selected"}}},
	}
	if _, err := s.applyImport(p, selection, trusts{}); err != nil {
		t.Fatal(err)
	}
	if _, queued := s.projectScope.take(10)["v2~ses_selected"]; !queued {
		t.Fatal("the imported session was not queued for a check")
	}
}

// raise has Native ask for a permission. The message of the agent has the whole
// command by then, of which the request gives the parts.
func (f *scopeFixture) raise(request obj) {
	f.native.mu.Lock()
	defer f.native.mu.Unlock()
	f.native.requests = append(f.native.requests, request)
	if request["action"] != "shell" {
		return
	}
	id, session := str(request["id"]), str(request["sessionID"])
	command := strings.Join(request["resources"].([]string), " && ")
	if f.native.messages == nil {
		f.native.messages = map[string][]obj{}
	}
	f.native.messages[session] = append(f.native.messages[session], obj{"id": "msg_" + id, "type": "assistant", "content": []any{
		obj{"type": "tool", "id": "call_" + id, "name": "shell", "state": obj{"status": "running", "input": obj{"command": command}}}}})
	request["source"] = obj{"type": "tool", "messageID": "msg_" + id, "id": "call_" + id}
}

// ask has Native raise a permission request in session (a Native ID) and
// the Daemon read it, and returns what the inbox shows.
func (f *scopeFixture) ask(id, session, action string, resources, save []string) inboxEntry {
	f.t.Helper()
	request := obj{"id": id, "sessionID": session, "action": action, "resources": resources}
	if save != nil {
		request["save"] = save
	}
	f.raise(request)
	scoped := f.p.inWorkspace("a", Workspace{ID: "w1", Directory: f.w1})
	requests, err := scoped.attentionRequests(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	f.s.syncAttention(scoped, requests, true, nil)
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	entry := f.s.inbox[attentionKey{f.p.ID + "~" + session, "permission", id}]
	if entry == nil {
		f.t.Fatalf("request %s was not listed", id)
	}
	return *entry
}

func (f *scopeFixture) answer(entry inboxEntry, action string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.post("/api/sessions/"+entry.Session+"/attention/permission/"+entry.ID, obj{"epoch": entry.Epoch, "version": entry.Version, "action": action})
}

func (f *scopeFixture) replies() []string {
	f.native.mu.Lock()
	defer f.native.mu.Unlock()
	return slices.Clone(f.native.replies)
}

func (f *scopeFixture) ledger() []string {
	f.t.Helper()
	rows, err := f.s.registry.db.Query("SELECT session||' '||origin||' '||target||' '||action||' '||pattern FROM boundary_grants ORDER BY created,id")
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, line)
	}
	return out
}

func TestARequestIntoAnotherProjectIsMarkedWithThatProject(t *testing.T) {
	f := newScopeFixture(t)
	deep := filepath.Join(f.b1, "src", "deep")
	for _, tc := range []struct {
		name, action    string
		resources, save []string
		boundary, named string
		decisions       []string
	}{
		{"a file of B", "external_directory", []string{f.b1 + "/*"}, []string{f.b1 + "/*"}, "project", "B", []string{"access", "once", "session", "reject"}},
		{"a folder deep in B", "external_directory", []string{deep + "/*"}, []string{deep + "/*"}, "project", "B", []string{"access", "once", "session", "reject"}},
		{"B without a pattern to save", "external_directory", []string{f.b1 + "/*"}, nil, "project", "B", []string{"access", "once", "reject"}},
		// A command OpenCode could not read can reach every folder.
		{"a command OpenCode could not read", "external_directory", []string{"*"}, []string{"*"}, "project", "B", []string{"once", "reject"}},
		// Everything else is as it was.
		{"A's other Workspace", "external_directory", []string{f.w2 + "/*"}, []string{f.w2 + "/*"}, "", "", []string{"once", "always", "reject"}},
		{"a folder outside every Workspace", "external_directory", []string{"/tmp/elsewhere/*"}, []string{"/tmp/elsewhere/*"}, "", "", []string{"once", "always", "reject"}},
		{"another tool with B in its input", "deploy", []string{f.b1 + "/secret"}, []string{"*"}, "project", "B", []string{"access", "once", "reject"}},
		// A command whose text names B (the shell rule); its pattern to save
		// is the command's, which is never what "this session" grants.
		{"a command naming B", "shell", []string{"cat " + f.b1 + "/secret"}, []string{"cat *"}, "project", "B", []string{"access", "once", "session", "reject"}},
		{"a command naming no other Project", "shell", []string{"cat " + f.w1 + "/notes"}, []string{"cat *"}, "", "", []string{"once", "always", "reject"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := f.ask("per_"+strings.ReplaceAll(tc.name, " ", "_"), "ses_1", tc.action, tc.resources, tc.save)
			if entry.Boundary != tc.boundary || entry.BoundaryProject != tc.named || !slices.Equal(entry.Decisions, tc.decisions) {
				t.Fatalf("got %q %q %v", entry.Boundary, entry.BoundaryProject, entry.Decisions)
			}
		})
	}
	// A Workspace of a third Project inside the folder: the card names it, and
	// neither the consent for B nor one for the folder may open it.
	inner := filepath.Join(f.b1, "vendor", "c")
	if err := os.MkdirAll(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	f.s.mu.Lock()
	f.s.projects["c"] = Project{ID: "c", Name: "C", Directory: inner, Workspaces: []Workspace{{ID: "c1", Directory: inner}}}
	f.s.projectScope.index(f.s.scopeRegistryLocked())
	f.s.mu.Unlock()
	if entry := f.ask("per_wide", "ses_1", "external_directory", []string{f.b1 + "/*"}, []string{f.b1 + "/*"}); entry.BoundaryProject != "B" || !strings.Contains(entry.BoundaryReason, "‘C’") ||
		!slices.Equal(entry.BoundaryTargets, []BoundaryProject{{"b", "B"}}) || !slices.Equal(entry.Decisions, []string{"access", "once", "reject"}) {
		t.Fatalf("a pattern over a third Project: %+v", entry)
	}
	if entry := f.ask("per_inner", "ses_1", "external_directory", []string{inner + "/*"}, []string{inner + "/*"}); entry.BoundaryProject != "C" {
		t.Fatalf("the nearest registered folder decides: %q", entry.BoundaryProject)
	}
}

func TestABoundaryRequestIsNotSavedForEverySession(t *testing.T) {
	f := newScopeFixture(t)
	entry := f.ask("per_1", "ses_1", "external_directory", []string{f.b1 + "/*"}, []string{f.b1 + "/*"})
	if w := f.answer(entry, "always"); w.Code != http.StatusBadRequest {
		t.Fatalf("always: %d %s", w.Code, w.Body)
	}
	if got := f.replies(); len(got) != 0 {
		t.Fatalf("Native was answered: %v", got)
	}
	// The same request outside the boundary is still saved when asked.
	other := f.ask("per_2", "ses_1", "external_directory", []string{"/tmp/elsewhere/*"}, []string{"/tmp/elsewhere/*"})
	if w := f.answer(other, "always"); w.Code != http.StatusNoContent || !slices.Equal(f.replies(), []string{"per_2 always"}) {
		t.Fatalf("always outside the boundary: %d %v", w.Code, f.replies())
	}
}

func TestThisSessionGrantsShellCommandsNamingTheOtherProjectAndNothingMore(t *testing.T) {
	f := newScopeFixture(t)
	ask := obj{"action": "shell", "resource": "*" + f.b1 + "*", "effect": "ask"}
	// The block asks about commands naming B before any grant.
	if w := f.prompt(obj{"text": "계속", "requestId": token()[:32]}); w.Code != http.StatusAccepted {
		t.Fatalf("prompt: %d %s", w.Code, w.Body)
	}
	if !strings.Contains(ruleList(f.native.session("ses_1")["permissions"]), ruleList(ask)) {
		t.Fatalf("no shell rule for B: %s", ruleList(f.native.session("ses_1")["permissions"]))
	}
	// OpenCode's pattern to save is the command's ("cat *"): granting it
	// would let every cat through. The grant is B's folder for commands.
	entry := f.ask("per_shell", "ses_1", "shell", []string{"cat " + f.b1 + "/secret"}, []string{"cat *"})
	if w := f.answer(entry, "always"); w.Code != http.StatusBadRequest {
		t.Fatalf("always: %d %s", w.Code, w.Body)
	}
	if w := f.answer(entry, "session"); w.Code != http.StatusNoContent {
		t.Fatalf("session: %d %s", w.Code, w.Body)
	}
	if got := f.replies(); !slices.Equal(got, []string{"per_shell once"}) {
		t.Fatalf("Native was answered %v", got)
	}
	if got := f.ledger(); !slices.Equal(got, []string{"one~ses_1 one~ses_1 b shell *" + f.b1 + "*"}) {
		t.Fatalf("ledger %v", got)
	}
	// The session's rules lose B's shell rule and gain no allow: B's folder
	// rule stays, and so does nothing that lets "cat *" through.
	rules := ruleList(f.native.session("ses_1")["permissions"])
	if strings.Contains(rules, ruleList(ask)) || !strings.Contains(rules, ruleList(obj{"action": "external_directory", "resource": f.b1 + "/*", "effect": "ask"})) ||
		strings.Contains(rules, `"action":"shell","effect":"allow"`) || strings.Contains(rules, `"cat *"`) {
		t.Fatalf("the rules after the grant: %s", rules)
	}
	// Revoked, the shell rule is back.
	grants := f.s.projectScope.grantsOf(f.row.Key)
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/sessions/"+f.row.Key+"/boundary/grants/"+grants[0].ID, nil))
	if w.Code != http.StatusNoContent || !strings.Contains(ruleList(f.native.session("ses_1")["permissions"]), ruleList(ask)) {
		t.Fatalf("revoke: %d %s, rules %s", w.Code, w.Body, ruleList(f.native.session("ses_1")["permissions"]))
	}
}

func TestThisSessionWritesTheGrantBeforeTheRequestIsAnswered(t *testing.T) {
	f := newScopeFixture(t)
	// A sub-agent's session asks; the grant holds in it and in its root.
	child := Session{Key: "one~ses_child", Native: "ses_child", ParentNative: "ses_1", Provider: f.p.ID, Project: "a", Workspace: "w1", Title: "explore", Status: "running", Attention: Attention{Known: true}}
	f.s.mu.Lock()
	f.s.sessions[child.Key] = child
	f.s.mu.Unlock()
	f.native.put("ses_child", obj{"id": "ses_child", "location": obj{"directory": f.w1}, "permissions": []any{}})
	pattern := f.b1 + "/*"
	entry := f.ask("per_1", "ses_child", "external_directory", []string{pattern}, []string{pattern})
	if w := f.answer(entry, "session"); w.Code != http.StatusNoContent {
		t.Fatalf("session: %d %s", w.Code, w.Body)
	}
	if got := f.replies(); !slices.Equal(got, []string{"per_1 once"}) {
		t.Fatalf("Native was answered %v", got)
	}
	if got := f.ledger(); !slices.Equal(got, []string{"one~ses_1 one~ses_child b external_directory " + pattern}) {
		t.Fatalf("ledger %v", got)
	}
	grant := obj{"action": "external_directory", "resource": pattern, "effect": "allow"}
	for _, id := range []string{"ses_child", "ses_1"} {
		rules := rows(f.native.session(id)["permissions"])
		if ruleList(rules[len(rules)-1]) != ruleList(grant) {
			t.Fatalf("%s does not end with the grant: %s", id, ruleList(rules))
		}
	}
	// Both sessions were written before the answer.
	f.native.mu.Lock()
	seen := slices.Clone(f.native.seen)
	f.native.mu.Unlock()
	reply := slices.Index(seen, "POST /api/session/ses_child/permission/per_1/reply")
	for _, write := range []string{"PATCH /api/session/ses_child", "PATCH /api/session/ses_1"} {
		if at := slices.Index(seen, write); at < 0 || at > reply {
			t.Fatalf("%s at %d, the answer at %d:\n%s", write, at, reply, strings.Join(seen, "\n"))
		}
	}
	// The chip lists it under the root, from either session.
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sessions/"+child.Key+"/boundary/grants", nil))
	var listed struct {
		Session string
		Grants  []boundaryGrantView
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil || listed.Session != f.row.Key || len(listed.Grants) != 1 ||
		listed.Grants[0].TargetName != "B" || listed.Grants[0].OriginTitle != "explore" || listed.Grants[0].Pattern != pattern {
		t.Fatalf("listed %s", w.Body)
	}
	// Revoked: the ledger and both sessions lose it.
	w = httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/sessions/"+f.row.Key+"/boundary/grants/"+listed.Grants[0].ID, nil))
	if w.Code != http.StatusNoContent || len(f.ledger()) != 0 {
		t.Fatalf("revoke: %d %s, ledger %v", w.Code, w.Body, f.ledger())
	}
	for _, id := range []string{"ses_child", "ses_1"} {
		if strings.Contains(ruleList(f.native.session(id)["permissions"]), `"effect":"allow","resource":"`+pattern+`"`) {
			t.Fatalf("%s still holds the grant: %s", id, ruleList(f.native.session(id)["permissions"]))
		}
	}
	// A grant is remembered across a Daemon restart.
	g := newScopeFixture(t)
	pattern = g.b1 + "/*"
	if err := g.s.storeBoundaryGrants(context.Background(), []boundaryGrant{{ID: "bg_1", Session: g.row.Key, Origin: g.row.Key, Project: "a", Workspace: "w1", Target: "b", Action: "external_directory", Pattern: pattern, Created: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := g.s.loadBoundaryGrants(context.Background()); err != nil || !slices.Equal(g.s.projectScope.applied(g.row.Key), []scopeGrant{{"external_directory", pattern}}) {
		t.Fatalf("loaded %v: %v", g.s.projectScope.applied(g.row.Key), err)
	}
}

func TestAGrantThatCannotBeWrittenLeavesTheRequestPending(t *testing.T) {
	f := newScopeFixture(t)
	entry := f.ask("per_1", "ses_1", "external_directory", []string{f.b1 + "/*"}, []string{f.b1 + "/*"})
	f.native.set(false, true)
	if w := f.answer(entry, "session"); w.Code != http.StatusBadGateway || w.Body.String() != errBoundaryGrant.Error()+"\n" {
		t.Fatalf("session with a failing write: %d %s", w.Code, w.Body)
	}
	if got := f.replies(); len(got) != 0 || len(f.ledger()) != 0 || len(f.s.projectScope.applied(f.row.Key)) != 0 {
		t.Fatalf("answered %v, ledger %v", got, f.ledger())
	}
	f.s.mu.Lock()
	status := f.s.inbox[attentionKey{f.row.Key, "permission", "per_1"}].Status
	f.s.mu.Unlock()
	if status != "pending" {
		t.Fatalf("the request is %s", status)
	}
}

func TestASessionHoldsAtMostSixtyFourGrants(t *testing.T) {
	f := newScopeFixture(t)
	for i := range boundaryGrantLimit {
		f.s.projectScope.grants[f.row.Key] = append(f.s.projectScope.grants[f.row.Key], boundaryGrant{ID: fmt.Sprint(i), Pattern: fmt.Sprintf("%s/%d/*", f.b1, i)})
	}
	entry := f.ask("per_1", "ses_1", "external_directory", []string{f.b1 + "/*"}, []string{f.b1 + "/*"})
	if w := f.answer(entry, "session"); w.Code != http.StatusBadRequest || w.Body.String() != errBoundaryGrantLimit.Error()+"\n" {
		t.Fatalf("a 65th grant: %d %s", w.Code, w.Body)
	}
	if got := f.replies(); len(got) != 0 {
		t.Fatalf("answered %v", got)
	}
	// Once is still there.
	if w := f.answer(entry, "once"); w.Code != http.StatusNoContent {
		t.Fatalf("once: %d %s", w.Code, w.Body)
	}
}

func (f *scopeFixture) lastPrompt() obj {
	f.native.mu.Lock()
	defer f.native.mu.Unlock()
	if len(f.native.bodies) == 0 {
		return nil
	}
	return f.native.bodies[len(f.native.bodies)-1]
}

// referencePrompt sends a prompt with one composer reference.
func (f *scopeFixture) referencePrompt(ref obj, grants ...string) *httptest.ResponseRecorder {
	return f.transferPrompt(token()[:32], "이 내용을 참고해", []obj{ref}, grants...)
}

func (f *scopeFixture) transferPrompt(id, text string, refs []obj, grants ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	f.s.mu.Lock()
	delete(f.s.submitting, f.row.Key)
	f.s.mu.Unlock()
	native := obj{"references": refs}
	if grants != nil {
		native["grants"] = grants
	}
	return f.prompt(obj{"text": text, "requestId": id, "project": "a", "workspace": "w1", "epoch": "first", "generation": f.s.generation, "native": native})
}

// attached is the text of the files the last prompt carried, by name.
func (f *scopeFixture) attached() map[string]string {
	out := map[string]string{}
	for _, file := range rows(f.lastPrompt()["files"]) {
		uri := str(object(file)["uri"])
		_, data, _ := strings.Cut(uri, "base64,")
		raw, _ := base64.StdEncoding.DecodeString(data)
		out[str(object(file)["name"])] = string(raw)
	}
	return out
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAFileOfAnotherWorkspaceOfTheSameProjectIsTakenWithoutAsking(t *testing.T) {
	f := newScopeFixture(t)
	writeFile(t, f.w2, "notes.md", "worktree notes")
	if w := f.referencePrompt(obj{"kind": "file", "value": "notes.md", "workspace": "w2"}); w.Code != http.StatusAccepted {
		t.Fatalf("prompt: %d %s", w.Code, w.Body)
	}
	if got := f.attached()["notes.md"]; got != "worktree notes" {
		t.Fatalf("attached %v", f.attached())
	}
}

func TestAFileOfAnotherProjectIsSentOnlyWithTheUsersApproval(t *testing.T) {
	f := newScopeFixture(t)
	writeFile(t, f.b1, "secret.txt", "B's secret")
	ref := obj{"kind": "file", "value": "secret.txt", "workspace": "b1"}
	request := token()[:32]
	w := f.transferPrompt(request, "이 내용을 참고해", []obj{ref})
	refusedWith(t, w, http.StatusConflict, errProjectBoundary.Error(), codeProjectBoundary)
	id := w.Header().Get("Ez-Approval")
	if prompts, _ := f.native.sent(); id == "" || prompts != 0 || f.receipts() != 0 {
		t.Fatalf("approval %q, prompts %d, receipts %d", id, prompts, f.receipts())
	}
	// The card reads it, and the same reference asks with the same approval.
	r := httptest.NewRecorder()
	f.mux.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/api/sessions/"+f.row.Key+"/boundary/"+id, nil))
	var item transferApproval
	if err := json.Unmarshal(r.Body.Bytes(), &item); err != nil || item.TargetName != "B" || item.Status != "pending" || item.Value != "secret.txt" {
		t.Fatalf("approval %s", r.Body)
	}
	if again := f.transferPrompt(request, "이 내용을 참고해", []obj{ref}); again.Header().Get("Ez-Approval") != id {
		t.Fatalf("a second refusal opened another approval: %s", again.Header().Get("Ez-Approval"))
	}
	// A grant that was not given is not taken.
	refusedWith(t, f.transferPrompt(request, "이 내용을 참고해", []obj{ref}, id), http.StatusConflict, errProjectBoundary.Error(), codeProjectBoundary)
	if w := f.post("/api/sessions/"+f.row.Key+"/boundary/"+id, obj{"action": "once"}); w.Code != 200 {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	if w := f.transferPrompt(request, "이 내용을 참고해", []obj{ref}, id); w.Code != http.StatusAccepted {
		t.Fatalf("with the approval: %d %s", w.Code, w.Body)
	}
	if got := f.attached()["secret.txt"]; got != "B's secret" {
		t.Fatalf("attached %v", f.attached())
	}
	// Once: the next prompt with the same reference asks again.
	refusedWith(t, f.referencePrompt(ref, id), http.StatusConflict, errProjectBoundary.Error(), codeProjectBoundary)
	// A rejected approval is no grant either.
	next := f.referencePrompt(ref).Header().Get("Ez-Approval")
	if w := f.post("/api/sessions/"+f.row.Key+"/boundary/"+next, obj{"action": "reject"}); w.Code != 200 {
		t.Fatalf("reject: %d %s", w.Code, w.Body)
	}
	refusedWith(t, f.referencePrompt(ref, next), http.StatusConflict, errProjectBoundary.Error(), codeProjectBoundary)
	if prompts, _ := f.native.sent(); prompts != 1 {
		t.Fatalf("prompts sent %d", prompts)
	}
	// Another session of the same Workspace can neither read nor answer it.
	other := f.row
	other.Key, other.Native = "one~ses_other", "ses_other"
	f.s.mu.Lock()
	f.s.sessions[other.Key] = other
	f.s.mu.Unlock()
	f.native.put("ses_other", obj{"id": "ses_other", "location": obj{"directory": f.w1}})
	pending := f.referencePrompt(ref).Header().Get("Ez-Approval")
	if w := f.post("/api/sessions/"+other.Key+"/boundary/"+pending, obj{"action": "once"}); w.Code != http.StatusConflict {
		t.Fatalf("another session answered: %d %s", w.Code, w.Body)
	}
	r = httptest.NewRecorder()
	f.mux.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/api/sessions/"+other.Key+"/boundary/"+pending, nil))
	if r.Code != http.StatusNotFound {
		t.Fatalf("another session read it: %d %s", r.Code, r.Body)
	}
	// Nor send with it once it is approved.
	if w := f.post("/api/sessions/"+f.row.Key+"/boundary/"+pending, obj{"action": "once"}); w.Code != 200 {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	w = f.post("/api/sessions/"+other.Key+"/prompt", obj{"text": "이 내용을 참고해", "requestId": token()[:32], "project": "a", "workspace": "w1", "epoch": "first", "generation": f.s.generation,
		"native": obj{"references": []obj{ref}, "grants": []string{pending}}})
	refusedWith(t, w, http.StatusConflict, errProjectBoundary.Error(), codeProjectBoundary)
	if prompts, _ := f.native.sent(); prompts != 1 {
		t.Fatalf("prompts sent %d", prompts)
	}
}

func TestASessionResultIsSentFromTheSameProjectAndFromAnotherOnlyWithApproval(t *testing.T) {
	f := newScopeFixture(t)
	f.s.mu.Lock()
	f.s.sessions["one~ses_b"] = Session{Key: "one~ses_b", Native: "ses_b", Provider: "one", Project: "b", Workspace: "b1", Title: "B 분석"}
	f.s.sessions["one~ses_a2"] = Session{Key: "one~ses_a2", Native: "ses_a2", Provider: "one", Project: "a", Workspace: "w2", Title: "A 정리"}
	f.s.mu.Unlock()
	f.native.put("ses_b", obj{"id": "ses_b", "location": obj{"directory": f.b1}})
	f.native.put("ses_a2", obj{"id": "ses_a2", "location": obj{"directory": f.w2}})
	f.native.mu.Lock()
	f.native.messages = map[string][]obj{
		"ses_b":  {{"id": "msg_3", "type": "user", "text": "고마워"}, {"id": "msg_2", "type": "assistant", "text": "B의 결론"}, {"id": "msg_1", "type": "user", "text": "분석해"}},
		"ses_a2": {{"id": "msg_2", "type": "assistant", "text": "A의 결론"}},
	}
	f.native.mu.Unlock()
	if w := f.referencePrompt(obj{"kind": "session", "value": "one~ses_a2", "workspace": "w2"}); w.Code != http.StatusAccepted {
		t.Fatalf("a result of the same Project: %d %s", w.Code, w.Body)
	}
	if got := f.attached()["세션 결과 - A 정리.md"]; got != "A의 결론" {
		t.Fatalf("attached %v", f.attached())
	}
	ref := obj{"kind": "session", "value": "one~ses_b", "workspace": "b1"}
	request := token()[:32]
	w := f.transferPrompt(request, "이 내용을 참고해", []obj{ref})
	refusedWith(t, w, http.StatusConflict, errProjectBoundary.Error(), codeProjectBoundary)
	id := w.Header().Get("Ez-Approval")
	if w := f.post("/api/sessions/"+f.row.Key+"/boundary/"+id, obj{"action": "once"}); w.Code != 200 {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	if w := f.transferPrompt(request, "이 내용을 참고해", []obj{ref}, id); w.Code != http.StatusAccepted {
		t.Fatalf("with the approval: %d %s", w.Code, w.Body)
	}
	if got := f.attached()["세션 결과 - B 분석.md"]; got != "B의 결론" {
		t.Fatalf("attached %v", f.attached())
	}
	// A reference whose workspace is not the session's is refused.
	if w := f.referencePrompt(obj{"kind": "session", "value": "one~ses_b", "workspace": "w2"}); w.Code != http.StatusBadRequest {
		t.Fatalf("a mismatched result reference: %d %s", w.Code, w.Body)
	}
}

func TestTheRefusalsThatKeepASessionInItsWorkspaceHold(t *testing.T) {
	t.Run("a review of a session of another Workspace", func(t *testing.T) {
		f := newScopeFixture(t)
		w := f.post("/api/sessions", obj{"provider": "one", "project": "a", "workspace": "w2", "model": "a/b", "agent": "build", "reviewSource": f.row.Key})
		if w.Code != http.StatusConflict || w.Body.String() != "원본 리뷰 세션의 작업 경로가 다릅니다.\n" || f.native.count("POST /api/session") != 0 {
			t.Fatalf("%d %s, creates %d", w.Code, w.Body, f.native.count("POST /api/session"))
		}
	})
	t.Run("an import that pairs a session with another folder", func(t *testing.T) {
		f := newScopeFixture(t)
		if _, err := f.p.importSession(context.Background(), "ses_1", f.b1); err == nil {
			t.Fatal("a session of A was imported as one of B")
		}
		if row, err := f.p.importSession(context.Background(), "ses_1", f.w1); err != nil || row["id"] != "ses_1" {
			t.Fatalf("the session's own folder: %v %v", row, err)
		}
	})
	t.Run("a fork that Native places in another folder", func(t *testing.T) {
		f := newScopeFixture(t)
		f.native.mu.Lock()
		f.native.forkTo = f.b1
		f.native.mu.Unlock()
		w := f.post("/api/sessions/"+f.row.Key+"/manage", obj{"project": "a", "workspace": "w1", "epoch": "first", "generation": f.s.generation, "action": "fork"})
		f.s.mu.Lock()
		count := len(f.s.sessions)
		f.s.mu.Unlock()
		if w.Code != http.StatusBadGateway || count != 1 {
			t.Fatalf("%d %s, sessions %d", w.Code, w.Body, count)
		}
	})
}
