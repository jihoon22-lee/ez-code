package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestExtensionManagementPredicate(t *testing.T) {
	profile := "/srv/profiles/p"
	cases := []struct {
		name string
		cfg  Config
		want bool
	}{
		{"managed default", Config{Protocol: "v2", Management: "managed", Profile: profile}, true},
		{"legacy unset management", Config{Protocol: "v2", Profile: profile}, true},
		{"ez-code linked config inside profile", Config{Protocol: "v2", Management: "managed", Profile: profile, NativeConfig: profile + "/config/opencode.json"}, true},
		{"relative config inside profile", Config{Protocol: "v2", Management: "managed", Profile: profile, NativeConfig: "custom.json"}, true},
		{"external", Config{Protocol: "v2", Management: "external", Profile: profile}, false},
		{"user absolute config", Config{Protocol: "v2", Management: "managed", Profile: profile, NativeConfig: "/home/user/.config/opencode/opencode.json"}, false},
		{"escaping relative config", Config{Protocol: "v2", Profile: profile, NativeConfig: "../../user.json"}, false},
		{"relative profile", Config{Protocol: "v2", Profile: "profiles/p"}, false},
		{"v1", Config{Protocol: "v1", Profile: profile}, false},
	}
	for _, tc := range cases {
		got, reason := extensionManagement(tc.cfg)
		if got != tc.want || (!got && reason == "") {
			t.Errorf("%s: got %v %q", tc.name, got, reason)
		}
	}
}

func TestExtensionNameValidation(t *testing.T) {
	for _, name := range []string{"github", "my-server_2", "A1"} {
		if !validMCPName(name) {
			t.Errorf("%q should be valid", name)
		}
	}
	for _, name := range []string{"", "a/b", "../x", ".hidden", "-lead", "a b", "a\nb", "a%2Fb", strings.Repeat("a", 65)} {
		if validMCPName(name) {
			t.Errorf("%q should be invalid", name)
		}
	}
	for _, name := range []string{"Upper", "a_b", "a--b", "-a", "a/b", "..", strings.Repeat("a", 65)} {
		if _, err := skillDocument(name, "desc", "body"); err == nil {
			t.Errorf("skill %q should be invalid", name)
		}
	}
}

// extensionFixture is a managed provider with a fake Native serve.
type extensionFixture struct {
	s        *State
	cfg      Config
	profile  string
	mux      *http.ServeMux
	mu       sync.Mutex
	calls    []string
	bodies   []string
	active   map[string]any
	requests []any
	native   *httptest.Server
	skills   []any
	reloads  int
	docs     []any
	mcpDelay time.Duration
	mcpCode  int
}

func newExtensionFixture(t *testing.T, online bool) *extensionFixture {
	t.Helper()
	profile := t.TempDir()
	f := &extensionFixture{profile: profile, active: map[string]any{}, requests: []any{}}
	f.cfg = Config{ID: "prov", Name: "OpenCode", Version: "2.4.3", Protocol: "v2", Management: "managed", Profile: profile}
	f.s = newState()
	f.s.controls = map[string]*providerControl{"prov": {config: f.cfg, lifecycle: "stopped"}}
	f.s.providers["prov"] = inactiveProvider(f.cfg)
	if online {
		f.native = httptest.NewServer(http.HandlerFunc(f.serveNative))
		t.Cleanup(f.native.Close)
		p := &Provider{Config: f.cfg, epoch: "epoch-1", address: f.native.URL, client: f.native.Client(), workspace: "/work/demo"}
		f.s.providers["prov"] = p
		f.s.health["prov"] = Health{Process: true, API: true}
		f.s.controls["prov"].lifecycle = "running"
	}
	f.mux = http.NewServeMux()
	f.s.extensionRoutes(f.mux)
	f.s.contextInspectorRoutes(f.mux)
	return f
}

func (f *extensionFixture) serveNative(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	delay := f.mcpDelay
	f.mu.Unlock()
	if strings.HasPrefix(r.URL.Path, "/api/experimental/mcp/") && delay > 0 {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
	f.bodies = append(f.bodies, string(body))
	data := func(v any) { writeJSON(w, map[string]any{"data": v}) }
	switch {
	case r.URL.Path == "/api/debug/location":
		writeJSON(w, []any{map[string]any{"directory": "/work/a"}, map[string]any{"directory": "/work/b"}})
	case strings.HasPrefix(r.URL.Path, "/api/experimental/mcp/"):
		if f.mcpCode != 0 {
			http.Error(w, "boom", f.mcpCode)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == "/api/location/reload":
		f.reloads++
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == "/api/session/active":
		data(f.active)
	case r.URL.Path == "/api/permission/request":
		data(f.requests)
	case r.URL.Path == "/api/form":
		data([]any{})
	case r.URL.Path == "/api/skill":
		data(f.skills)
	case r.URL.Path == "/api/config":
		writeJSON(w, f.docs)
	default:
		http.NotFound(w, r)
	}
}

func (f *extensionFixture) do(t *testing.T, method, path string, body any) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func (f *extensionFixture) managedFile(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.profile, managedExtensionConfig))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestManagedMCPWritePreservesUnknownKeysAndWritesV2Shape(t *testing.T) {
	f := newExtensionFixture(t, true)
	dir := filepath.Join(f.profile, managedExtensionDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	original := `{"$schema":"https://opencode.ai/config.json","model":"demo/demo","mcp":{"timeout":{"startup":5000},"servers":{"other":{"type":"remote","url":"https://example.test/mcp","oauth":false,"codemode":true}}},"futureKey":{"x":1}}`
	if err := os.WriteFile(filepath.Join(dir, "opencode.json"), []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	var logs logSink
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	code, body := f.do(t, http.MethodPut, "/api/providers/prov/mcp/fixture", map[string]any{
		"type": "local", "command": []string{"python3", "-I", "server.py"},
		"environment": map[string]any{"API_TOKEN": "secret-env-value"}, "create": true,
	})
	if code != http.StatusOK {
		t.Fatalf("put: %d %s", code, body)
	}
	if strings.Contains(body, "secret-env-value") || !strings.Contains(body, `"environment":["API_TOKEN"]`) || !strings.Contains(body, `"state":"live"`) {
		t.Fatalf("response must mask secrets and report live apply: %s", body)
	}
	doc := f.managedFile(t)
	if doc["$schema"] == nil || doc["model"] != "demo/demo" || object(doc["futureKey"])["x"] != float64(1) || object(object(doc["mcp"])["timeout"])["startup"] != float64(5000) {
		t.Fatalf("unknown keys lost: %v", doc)
	}
	servers := object(object(doc["mcp"])["servers"])
	if object(servers["other"])["codemode"] != true {
		t.Fatalf("other server changed: %v", servers["other"])
	}
	want := map[string]any{"type": "local", "command": []any{"python3", "-I", "server.py"}, "environment": map[string]any{"API_TOKEN": "secret-env-value"}}
	if got, _ := json.Marshal(servers["fixture"]); string(got) != mustJSON(want) {
		t.Fatalf("v2 shape: %s", got)
	}
	info, _ := os.Stat(filepath.Join(dir, "opencode.json"))
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
	if leftovers, _ := filepath.Glob(filepath.Join(dir, ".ez-extension-*")); len(leftovers) > 0 {
		t.Fatalf("temporary files left: %v", leftovers)
	}
	// Runtime apply reaches every loaded location, carrying the full definition.
	f.mu.Lock()
	puts := 0
	for i, call := range f.calls {
		if strings.HasPrefix(call, "PUT /api/experimental/mcp/fixture?") {
			puts++
			if !strings.Contains(f.bodies[i], `"command":["python3","-I","server.py"]`) {
				t.Errorf("runtime body: %s", f.bodies[i])
			}
		}
	}
	f.mu.Unlock()
	if puts != 2 {
		t.Fatalf("runtime PUT per location: %d (%v)", puts, f.calls)
	}
	if code, _ := f.do(t, http.MethodPut, "/api/providers/prov/mcp/fixture", map[string]any{"type": "local", "command": []string{"x"}, "create": true}); code != http.StatusConflict {
		t.Fatalf("duplicate create: %d", code)
	}
	// Editing keeps the stored secret when the value is omitted (null) and
	// the command is unchanged.
	code, body = f.do(t, http.MethodPut, "/api/providers/prov/mcp/fixture", map[string]any{
		"type": "local", "command": []string{"python3", "-I", "server.py"}, "environment": map[string]any{"API_TOKEN": nil, "EXTRA": "v2"},
	})
	if code != http.StatusOK {
		t.Fatalf("edit: %d %s", code, body)
	}
	env := object(object(object(object(f.managedFile(t)["mcp"])["servers"])["fixture"])["environment"])
	if env["API_TOKEN"] != "secret-env-value" || env["EXTRA"] != "v2" {
		t.Fatalf("secret not kept: %v", env)
	}
	// The toggle writes mcp.servers.<name>.disabled.
	if code, body := f.do(t, http.MethodPatch, "/api/providers/prov/mcp/fixture", map[string]any{"enabled": false}); code != http.StatusOK {
		t.Fatalf("disable: %d %s", code, body)
	}
	if object(object(object(f.managedFile(t)["mcp"])["servers"])["fixture"])["disabled"] != true {
		t.Fatal("disabled flag not written")
	}
	f.do(t, http.MethodPatch, "/api/providers/prov/mcp/fixture", map[string]any{"enabled": true})
	if _, ok := object(object(object(f.managedFile(t)["mcp"])["servers"])["fixture"])["disabled"]; ok {
		t.Fatal("enable must drop the disabled flag")
	}
	if code, _ := f.do(t, http.MethodPatch, "/api/providers/prov/mcp/unknown", map[string]any{"enabled": false}); code != http.StatusConflict {
		t.Fatalf("toggling a server ez-code does not manage: %d", code)
	}
	if code, body := f.do(t, http.MethodDelete, "/api/providers/prov/mcp/fixture", nil); code != http.StatusOK {
		t.Fatalf("delete: %d %s", code, body)
	}
	if object(object(f.managedFile(t)["mcp"])["servers"])["fixture"] != nil {
		t.Fatal("server not removed")
	}
	if strings.Contains(logs.String(), "secret-env-value") {
		t.Fatal("secret written to the Daemon log")
	}
}

func mustJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func TestMCPDefinitionValidation(t *testing.T) {
	bad := []mcpInput{
		{Type: "local"},
		{Type: "local", Command: []string{"ok", "bad\x00arg"}},
		{Type: "local", Command: []string{"x"}, Environment: map[string]*string{"BAD-NAME": ptr("v")}},
		{Type: "local", Command: []string{"x"}, Environment: map[string]*string{"KEEP": nil}},
		{Type: "local", Command: []string{"x"}, URL: "https://x"},
		{Type: "remote", URL: "ftp://x"},
		{Type: "remote", URL: "https://user:pw@example.test/mcp"},
		{Type: "remote", URL: "https://x", Headers: map[string]*string{"X-Key": ptr("a\r\nInjected: 1")}},
		{Type: "remote", URL: "https://x", Headers: map[string]*string{"Bad Header": ptr("v")}},
		{Type: "sse", URL: "https://x"},
		{Type: "local", Command: []string{"x"}, Timeout: &mcpTimeout{Startup: ptr(int64(0))}},
	}
	for i, in := range bad {
		if _, err := buildMCPEntry(in, nil); err == nil {
			t.Errorf("case %d should be rejected: %+v", i, in)
		}
	}
	// Switching type drops the other type's keys; untouched keys of the same type stay.
	existing := map[string]any{"type": "local", "command": []any{"a"}, "cwd": "/x", "environment": map[string]any{"K": "v"}, "pool": true}
	entry, err := buildMCPEntry(mcpInput{Type: "remote", URL: "https://example.test/mcp"}, existing)
	if err != nil || entry["cwd"] != nil || entry["environment"] != nil || entry["pool"] != nil || entry["url"] == nil {
		t.Fatalf("type switch: %v %v", entry, err)
	}
	entry, _ = buildMCPEntry(mcpInput{Type: "local", Command: []string{"b"}}, existing)
	if entry["cwd"] != "/x" || entry["pool"] != true || entry["environment"] != nil {
		t.Fatalf("same type edit: %v", entry)
	}
	view := maskedMCPDefinition(map[string]any{"type": "remote", "url": "https://example.test/mcp?api_key=secret-q&x=1", "headers": map[string]any{"Authorization": "Bearer secret-h"}})
	raw, _ := json.Marshal(view)
	if strings.Contains(string(raw), "secret-q") || strings.Contains(string(raw), "secret-h") || !strings.Contains(string(raw), "Authorization") {
		t.Fatalf("masked view leaks: %s", raw)
	}
	if got := scrubSecrets("failed with secret-h and secret-q", definitionSecrets(map[string]any{"url": "https://e/m?k=secret-q", "headers": map[string]any{"A": "secret-h"}})); strings.Contains(got, "secret") {
		t.Fatalf("scrub: %q", got)
	}
}

func ptr[T any](v T) *T { return &v }

func TestExternalProviderIsReadOnlyAndUntouched(t *testing.T) {
	f := newExtensionFixture(t, false)
	userConfig := filepath.Join(t.TempDir(), "opencode.json")
	original := []byte("{\"mcp\":{\"servers\":{\"mine\":{\"type\":\"local\",\"command\":[\"x\"]}}}}\n")
	if err := os.WriteFile(userConfig, original, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, cfg := range []Config{
		{ID: "prov", Protocol: "v2", Management: "external", Profile: f.profile, NativeConfig: userConfig},
		{ID: "prov", Protocol: "v2", Management: "managed", Profile: f.profile, NativeConfig: userConfig},
	} {
		f.s.controls["prov"].config = cfg
		for _, req := range []struct {
			method, path string
			body         any
		}{
			{http.MethodPut, "/api/providers/prov/mcp/mine", map[string]any{"type": "local", "command": []string{"y"}}},
			{http.MethodPatch, "/api/providers/prov/mcp/mine", map[string]any{"enabled": false}},
			{http.MethodDelete, "/api/providers/prov/mcp/mine", nil},
			{http.MethodPut, "/api/providers/prov/skills/new-skill", map[string]any{"description": "d", "content": "b"}},
			{http.MethodDelete, "/api/providers/prov/skills/new-skill", nil},
			{http.MethodPost, "/api/providers/prov/extensions/mcp-test", map[string]any{"definition": map[string]any{"type": "local", "command": []string{"true"}}}},
			{http.MethodPost, "/api/providers/prov/mcp/mine/tools", map[string]any{}},
		} {
			if code, body := f.do(t, req.method, req.path, req.body); code != http.StatusForbidden || body == "" {
				t.Errorf("%s %s on %s: %d %s", req.method, req.path, cfg.Management, code, body)
			}
		}
		if after, _ := os.ReadFile(userConfig); !bytes.Equal(after, original) {
			t.Fatal("user config changed")
		}
		if _, err := os.Stat(filepath.Join(f.profile, managedExtensionDir)); !os.IsNotExist(err) {
			t.Fatal("refused write created the managed directory")
		}
	}
	code, body := f.do(t, http.MethodGet, "/api/workspaces/none/extensions", nil)
	if code != http.StatusNotFound {
		t.Fatalf("unknown workspace: %d %s", code, body)
	}
}

func TestManagedStoreRefusesSymlinks(t *testing.T) {
	outside := t.TempDir()
	cases := map[string]func(profile string){
		"config dir": func(profile string) {
			os.MkdirAll(filepath.Join(profile, "config"), 0o700)
			os.Symlink(outside, filepath.Join(profile, managedExtensionDir))
		},
		"config file": func(profile string) {
			os.MkdirAll(filepath.Join(profile, managedExtensionDir), 0o700)
			os.WriteFile(filepath.Join(outside, "target.json"), []byte("{}"), 0o600)
			os.Symlink(filepath.Join(outside, "target.json"), filepath.Join(profile, managedExtensionConfig))
		},
		"skills dir": func(profile string) {
			os.MkdirAll(filepath.Join(profile, managedExtensionDir), 0o700)
			os.Symlink(outside, filepath.Join(profile, managedSkillDir))
		},
	}
	for name, setup := range cases {
		f := newExtensionFixture(t, false)
		setup(f.profile)
		code, body := f.do(t, http.MethodPut, "/api/providers/prov/mcp/x", map[string]any{"type": "local", "command": []string{"y"}})
		if name == "skills dir" {
			code, body = f.do(t, http.MethodPut, "/api/providers/prov/skills/new-skill", map[string]any{"description": "d", "content": "b"})
		}
		if code != http.StatusConflict {
			t.Errorf("%s: %d %s", name, code, body)
		}
		entries, _ := os.ReadDir(outside)
		for _, entry := range entries {
			if entry.Name() != "target.json" {
				t.Errorf("%s: wrote outside the profile: %s", name, entry.Name())
			}
		}
		if raw, _ := os.ReadFile(filepath.Join(outside, "target.json")); len(raw) > 0 && string(raw) != "{}" {
			t.Errorf("%s: symlink target modified", name)
		}
	}
}

func TestManagedSkillsLifecycleStaysInManagedDirectory(t *testing.T) {
	f := newExtensionFixture(t, false)
	other := filepath.Join(f.profile, "home/.agents/skills/kept")
	os.MkdirAll(other, 0o700)
	os.WriteFile(filepath.Join(other, "SKILL.md"), []byte("---\nname: kept\ndescription: d\n---\n"), 0o600)
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "victim"), []byte("keep"), 0o600)

	code, body := f.do(t, http.MethodPut, "/api/providers/prov/skills/release-notes", map[string]any{
		"description": `Writes notes: "quoted" & multi-word`, "content": "# Release notes\n\nSteps.", "create": true,
	})
	if code != http.StatusOK || !strings.Contains(body, `"state":"saved"`) {
		t.Fatalf("create: %d %s", code, body)
	}
	raw, err := os.ReadFile(filepath.Join(f.profile, skillFile("release-notes")))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "---\nname: \"release-notes\"\ndescription: \"Writes notes: \\\"quoted\\\" & multi-word\"\n---\n\n# Release notes") {
		t.Fatalf("frontmatter: %q", raw)
	}
	description, content := splitSkillDocument(string(raw))
	if description != `Writes notes: "quoted" & multi-word` || content != "# Release notes\n\nSteps.\n" {
		t.Fatalf("round trip: %q %q", description, content)
	}
	if code, body := f.do(t, http.MethodGet, "/api/providers/prov/skills/release-notes", nil); code != http.StatusOK || !strings.Contains(body, "Steps.") || !strings.Contains(body, `"editable":true`) {
		t.Fatalf("get: %d %s", code, body)
	}
	if code, _ := f.do(t, http.MethodPut, "/api/providers/prov/skills/release-notes", map[string]any{"description": "d", "content": "b", "create": true}); code != http.StatusConflict {
		t.Fatalf("duplicate: %d", code)
	}
	if code, _ := f.do(t, http.MethodPut, "/api/providers/prov/skills/big", map[string]any{"description": "d", "content": strings.Repeat("x", maxSkillBytes+1)}); code != http.StatusBadRequest {
		t.Fatalf("size limit: %d", code)
	}
	// A link inside a managed skill is removed, never followed.
	os.Symlink(outside, filepath.Join(f.profile, managedSkillDir, "release-notes", "link"))
	if code, body := f.do(t, http.MethodDelete, "/api/providers/prov/skills/release-notes", nil); code != http.StatusOK {
		t.Fatalf("delete: %d %s", code, body)
	}
	if _, err := os.Stat(filepath.Join(f.profile, managedSkillDir, "release-notes")); !os.IsNotExist(err) {
		t.Fatal("skill directory remains")
	}
	if raw, _ := os.ReadFile(filepath.Join(outside, "victim")); string(raw) != "keep" {
		t.Fatal("followed a link while deleting")
	}
	for _, name := range []string{"kept", "opencode", "a..b", "x%2F..%2Fy"} {
		if code, _ := f.do(t, http.MethodDelete, "/api/providers/prov/skills/"+name, nil); code != http.StatusNotFound {
			t.Errorf("delete %q: %d", name, code)
		}
	}
	if _, err := os.Stat(filepath.Join(other, "SKILL.md")); err != nil {
		t.Fatal("a skill outside the managed directory was touched")
	}
}

func TestSkillReloadAsksBeforeCancellingPendingRequests(t *testing.T) {
	f := newExtensionFixture(t, true)
	f.active = map[string]any{"ses_running": map[string]any{"type": "busy"}}
	f.skills = []any{map[string]any{"id": "first-skill", "name": "first-skill", "path": filepath.Join(f.profile, skillFile("first-skill"))}}
	// A running session alone does not block: a held run survives reload on both binaries.
	code, body := f.do(t, http.MethodPut, "/api/providers/prov/skills/first-skill", map[string]any{"description": "d", "content": "b"})
	if code != http.StatusOK || !strings.Contains(body, `"state":"live"`) || f.reloads != 1 {
		t.Fatalf("running-only reload: %d %s (reloads %d)", code, body, f.reloads)
	}
	// A pending permission is cancelled by reload: ask first.
	f.requests = []any{map[string]any{"id": "per_1", "sessionID": "ses_waiting", "permission": "read", "patterns": []any{"*"}}}
	code, body = f.do(t, http.MethodPut, "/api/providers/prov/skills/second-skill", map[string]any{"description": "d", "content": "b"})
	var out struct {
		Apply applyResult `json:"apply"`
	}
	json.Unmarshal([]byte(body), &out)
	if code != http.StatusOK || out.Apply.State != "pending" || out.Apply.Confirmation == "" || len(out.Apply.Affected) == 0 || f.reloads != 1 {
		t.Fatalf("pending apply: %d %s", code, body)
	}
	if _, err := os.Stat(filepath.Join(f.profile, skillFile("second-skill"))); err != nil {
		t.Fatal("the file is saved even when applying is deferred")
	}
	if !f.s.extensions.isPending("prov", "epoch-1") {
		t.Fatal("owed reload not recorded")
	}
	if code, body := f.do(t, http.MethodPost, "/api/providers/prov/extensions/apply", map[string]any{"epoch": "epoch-1", "confirmation": "wrong"}); code != http.StatusConflict || f.reloads != 1 {
		t.Fatalf("wrong token: %d %s", code, body)
	}
	var conflict struct {
		Confirmation string `json:"confirmation"`
	}
	_, body = f.do(t, http.MethodPost, "/api/providers/prov/extensions/apply", map[string]any{"epoch": "epoch-1"})
	json.Unmarshal([]byte(body), &conflict)
	code, body = f.do(t, http.MethodPost, "/api/providers/prov/extensions/apply", map[string]any{"epoch": "epoch-1", "confirmation": conflict.Confirmation})
	if code != http.StatusOK || f.reloads != 2 || f.s.extensions.isPending("prov", "epoch-1") {
		t.Fatalf("confirmed apply: %d %s (reloads %d)", code, body, f.reloads)
	}
	if code, _ := f.do(t, http.MethodPost, "/api/providers/prov/extensions/apply", map[string]any{"epoch": "stale"}); code != http.StatusConflict {
		t.Fatal("stale epoch accepted")
	}
}

func TestMCPToolCacheIsKeyedByDefinition(t *testing.T) {
	f := newExtensionFixture(t, false)
	command, env := helperCommand(t, "legacy")
	environment := map[string]any{}
	for _, kv := range env[1:] {
		key, value, _ := strings.Cut(kv, "=")
		environment[key] = value
	}
	write := func(extra string) {
		environment["EXTRA"] = extra
		doc := map[string]any{"mcp": map[string]any{"servers": map[string]any{"fixture": map[string]any{"type": "local", "command": command, "environment": environment, "protocol": "legacy"}}}}
		os.MkdirAll(filepath.Join(f.profile, managedExtensionDir), 0o700)
		os.WriteFile(filepath.Join(f.profile, managedExtensionConfig), []byte(mustJSON(doc)), 0o600)
	}
	write("one")
	tools := func(refresh bool) map[string]any {
		code, body := f.do(t, http.MethodPost, "/api/providers/prov/mcp/fixture/tools", map[string]any{"refresh": refresh})
		if code != http.StatusOK {
			t.Fatalf("tools: %d %s", code, body)
		}
		var out map[string]any
		json.Unmarshal([]byte(body), &out)
		return out
	}
	first := tools(false)
	if first["cached"] != false || len(rows(first["tools"])) != 3 {
		t.Fatalf("first: %v", first)
	}
	if again := tools(false); again["cached"] != true {
		t.Fatal("same definition must hit the cache")
	}
	if refreshed := tools(true); refreshed["cached"] != false {
		t.Fatal("refresh must probe again")
	}
	write("two")
	if changed := tools(false); changed["cached"] != false {
		t.Fatal("a changed definition must not reuse the cache")
	}
	if code, _ := f.do(t, http.MethodPost, "/api/providers/prov/mcp/absent/tools", map[string]any{}); code != http.StatusConflict {
		t.Fatalf("unknown server: %d", code)
	}
	// Unsaved definitions use the same path.
	code, body := f.do(t, http.MethodPost, "/api/providers/prov/extensions/mcp-test", map[string]any{"name": "draft", "definition": map[string]any{"type": "local", "command": []string{"/no/such/binary"}}})
	if code != http.StatusBadGateway || !strings.Contains(body, "시작할 수 없습니다") {
		t.Fatalf("test failure: %d %s", code, body)
	}
}

func TestExtensionReadMappingFromNativeFixtures(t *testing.T) {
	for _, version := range pinnedVersions() {
		raw, err := os.ReadFile(filepath.Join("testdata", "extensions-native-v"+version+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var fixture struct {
			MCP      map[string]any `json:"mcp"`
			Config   []any          `json:"config"`
			Plugin   map[string]any `json:"plugin"`
			SkillIDs [][]string     `json:"skill_ids"`
			Agents   [][]any        `json:"agents"`
			Commands []any          `json:"commands"`
		}
		if err := json.Unmarshal(raw, &fixture); err != nil {
			t.Fatal(err)
		}
		profile := "/fixture/profile"
		var skills []any
		for _, s := range fixture.SkillIDs {
			skills = append(skills, map[string]any{"id": s[0], "name": s[1], "path": s[2], "description": "d", "content": "long body"})
		}
		skills = append(skills, map[string]any{"id": "mine", "name": "mine", "path": profile + "/config/opencode/skills/mine/SKILL.md", "content": "x"})
		var agents []any
		for _, a := range fixture.Agents {
			agents = append(agents, map[string]any{"id": a[0], "name": a[1], "mode": a[2], "hidden": a[3]})
		}
		native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/mcp":
				writeJSON(w, fixture.MCP)
			case "/api/config":
				writeJSON(w, fixture.Config)
			case "/api/plugin":
				writeJSON(w, fixture.Plugin)
			case "/api/skill":
				writeJSON(w, map[string]any{"data": skills})
			case "/api/agent":
				writeJSON(w, map[string]any{"data": agents})
			case "/api/command":
				writeJSON(w, map[string]any{"data": fixture.Commands})
			}
		}))
		p := &Provider{Config: Config{ID: "p", Name: "OpenCode", Version: version, Protocol: "v2", Management: "managed", Profile: profile}, address: native.URL, client: native.Client()}
		out := queryProviderExtensions(context.Background(), p, "/fixture/workspaces/demo")
		native.Close()
		mcps := out["mcp"].([]extensionItem)
		byName := map[string]extensionItem{}
		for _, item := range mcps {
			byName[item.Name] = item
		}
		if byName["probe_file"].Status != "connected" || byName["rt_dis"].Status != "disabled" || byName["rt_fail"].Status != "failed" || !strings.Contains(byName["rt_fail"].Error, "exited") {
			t.Fatalf("%s: nested MCP status not mapped: %+v", version, mcps)
		}
		if byName["probe_file"].Origin != "config" && byName["probe_file"].Origin != "managed" || byName["probe_file"].Type != "local" || byName["rt_dis"].Origin != "runtime" {
			t.Fatalf("%s: origins: %+v", version, mcps)
		}
		plugins := out["plugins"].([]extensionItem)
		if len(plugins) < 2 || !slices.ContainsFunc(plugins, func(i extensionItem) bool { return i.Source == "local" && i.Status == "active" }) {
			t.Fatalf("%s: plugins from /api/plugin: %+v", version, plugins)
		}
		skillItems := out["skills"].([]extensionItem)
		origins := map[string]string{}
		for _, s := range skillItems {
			origins[s.ID] = s.Origin
			if s.Source == "" {
				t.Fatalf("%s: skill source from path missing: %+v", version, s)
			}
		}
		if origins["opencode"] != "builtin" || origins["mine"] != "managed" {
			t.Fatalf("%s: skill origins: %v", version, origins)
		}
		if strings.Contains(mustJSON(out), "long body") {
			t.Fatalf("%s: skill content must not be inlined in the list", version)
		}
		if agentItems := out["agents"].([]extensionItem); slices.ContainsFunc(agentItems, func(i extensionItem) bool { return i.Name == "compaction" }) {
			t.Fatalf("%s: hidden agent listed", version)
		}
	}
}

func TestExtensionFeatureTokenDeclared(t *testing.T) {
	if !slices.Contains(daemonFeatures, "extension-management") || !slices.Contains(gatewayFeatures, "extension-management") {
		t.Fatal("extension-management must be declared for the Daemon and required by the Gateway")
	}
}

func TestMCPRuntimeApplyTreatsSlowStartAsStarting(t *testing.T) {
	previous := mcpRuntimeWait
	mcpRuntimeWait = 150 * time.Millisecond
	defer func() { mcpRuntimeWait = previous }()
	f := newExtensionFixture(t, true)
	f.mcpDelay = time.Second
	start := time.Now()
	code, body := f.do(t, http.MethodPut, "/api/providers/prov/mcp/slow", map[string]any{"type": "local", "command": []string{"x"}})
	if code != http.StatusOK || !strings.Contains(body, `"state":"live"`) || !strings.Contains(body, "시작 중") {
		t.Fatalf("slow start: %d %s", code, body)
	}
	if elapsed := time.Since(start); elapsed > 900*time.Millisecond {
		t.Fatalf("locations must be applied concurrently and bounded: %s", elapsed)
	}
	f.mu.Lock()
	f.mcpDelay = 0
	f.mcpCode = http.StatusInternalServerError
	f.mu.Unlock()
	if code, body := f.do(t, http.MethodPut, "/api/providers/prov/mcp/slow", map[string]any{"type": "local", "command": []string{"x"}}); code != http.StatusOK || !strings.Contains(body, `"state":"failed"`) {
		t.Fatalf("failed apply: %d %s", code, body)
	}
}

// Replacing, toggling or removing a server while sessions run asks first and
// writes nothing until confirmed; adding a new server does not ask.
func TestMCPChangesDuringActiveWorkAskFirst(t *testing.T) {
	f := newExtensionFixture(t, true)
	if code, body := f.do(t, http.MethodPut, "/api/providers/prov/mcp/docs", map[string]any{"type": "local", "command": []string{"a"}, "create": true}); code != http.StatusOK {
		t.Fatalf("create: %d %s", code, body)
	}
	f.mu.Lock()
	f.active = map[string]any{"ses_running": map[string]any{"type": "busy"}}
	f.mu.Unlock()
	if code, body := f.do(t, http.MethodPut, "/api/providers/prov/mcp/other", map[string]any{"type": "local", "command": []string{"a"}, "create": true}); code != http.StatusOK {
		t.Fatalf("adding a new server must not ask: %d %s", code, body)
	}
	type conflict struct {
		Confirmation string   `json:"confirmation"`
		Affected     []impact `json:"affected"`
	}
	ask := func(method, path string, body map[string]any) conflict {
		t.Helper()
		before := mustJSON(f.managedFile(t))
		code, raw := f.do(t, method, path, body)
		var out conflict
		_ = json.Unmarshal([]byte(raw), &out)
		if code != http.StatusConflict || out.Confirmation == "" || len(out.Affected) == 0 {
			t.Fatalf("%s %s did not ask: %d %s", method, path, code, raw)
		}
		if mustJSON(f.managedFile(t)) != before {
			t.Fatalf("%s %s wrote before confirmation", method, path)
		}
		return out
	}
	c := ask(http.MethodPut, "/api/providers/prov/mcp/docs", map[string]any{"type": "local", "command": []string{"b"}})
	if code, body := f.do(t, http.MethodPut, "/api/providers/prov/mcp/docs", map[string]any{"type": "local", "command": []string{"b"}, "confirmation": c.Confirmation}); code != http.StatusOK {
		t.Fatalf("confirmed edit: %d %s", code, body)
	}
	c = ask(http.MethodPatch, "/api/providers/prov/mcp/docs", map[string]any{"enabled": false})
	if code, body := f.do(t, http.MethodPatch, "/api/providers/prov/mcp/docs", map[string]any{"enabled": false, "confirmation": "wrong"}); code != http.StatusConflict {
		t.Fatalf("wrong token: %d %s", code, body)
	}
	c = ask(http.MethodPatch, "/api/providers/prov/mcp/docs", map[string]any{"enabled": false})
	if code, body := f.do(t, http.MethodPatch, "/api/providers/prov/mcp/docs", map[string]any{"enabled": false, "confirmation": c.Confirmation}); code != http.StatusOK {
		t.Fatalf("confirmed toggle: %d %s", code, body)
	}
	c = ask(http.MethodDelete, "/api/providers/prov/mcp/docs", nil)
	if code, body := f.do(t, http.MethodDelete, "/api/providers/prov/mcp/docs?confirmation="+c.Confirmation, nil); code != http.StatusOK {
		t.Fatalf("confirmed delete: %d %s", code, body)
	}
}

// Native finishes a delete or disable after the client gives up while the
// server is still connecting (verified live), so a timeout is not a failure.
func TestMCPRuntimeRemovalTimeoutIsInProgress(t *testing.T) {
	f := newExtensionFixture(t, true)
	f.do(t, http.MethodPut, "/api/providers/prov/mcp/docs", map[string]any{"type": "local", "command": []string{"a"}, "create": true})
	previous := mcpRuntimeWait
	mcpRuntimeWait = 50 * time.Millisecond
	defer func() { mcpRuntimeWait = previous }()
	f.mu.Lock()
	f.mcpDelay = time.Second
	f.mu.Unlock()
	_, body := f.do(t, http.MethodPatch, "/api/providers/prov/mcp/docs", map[string]any{"enabled": false})
	if !strings.Contains(body, `"state":"live"`) || !strings.Contains(body, "껐습니다") {
		t.Fatalf("disable timeout: %s", body)
	}
	_, body = f.do(t, http.MethodDelete, "/api/providers/prov/mcp/docs", nil)
	if !strings.Contains(body, `"state":"live"`) || !strings.Contains(body, "삭제했습니다") {
		t.Fatalf("delete timeout: %s", body)
	}
}

// Turning on a server that is already on changes nothing: no write, no
// reconnect and no confirmation.
func TestMCPEnableWhenAlreadyOnIsNoOp(t *testing.T) {
	f := newExtensionFixture(t, true)
	f.do(t, http.MethodPut, "/api/providers/prov/mcp/docs", map[string]any{"type": "local", "command": []string{"a"}, "create": true})
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
	code, body := f.do(t, http.MethodPatch, "/api/providers/prov/mcp/docs", map[string]any{"enabled": true})
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, call := range f.calls {
		if strings.Contains(call, "/api/experimental/mcp/") {
			t.Fatalf("reconnected an enabled server: %v", f.calls)
		}
	}
	if code != http.StatusOK || !strings.Contains(body, `"state":"live"`) {
		t.Fatalf("enable no-op: %d %s", code, body)
	}
}

func TestMCPRemovalRechecksImpactBeforeDeleting(t *testing.T) {
	f := newExtensionFixture(t, true)
	path := "/api/providers/prov/mcp/docs"
	if code, body := f.do(t, http.MethodPut, path, obj{"type": "local", "command": []string{"a"}, "create": true}); code != 200 {
		t.Fatal(body)
	}
	before := mustJSON(f.managedFile(t))
	type preview struct {
		Confirmation string   `json:"confirmation"`
		Affected     []impact `json:"affected"`
	}
	check := func(method, path string, status int) preview {
		t.Helper()
		code, raw := f.do(t, method, path, nil)
		var res preview
		if code != status || json.Unmarshal([]byte(raw), &res) != nil || res.Confirmation == "" || res.Affected == nil {
			t.Fatalf("preview: %d %s", code, raw)
		}
		if mustJSON(f.managedFile(t)) != before {
			t.Fatal("deleted before review")
		}
		return res
	}
	first := check("GET", path+"/delete-impact", 200)
	if len(first.Affected) != 0 {
		t.Fatalf("unexpected sessions: %v", first.Affected)
	}
	f.mu.Lock()
	f.active = map[string]any{"ses_running": map[string]any{"type": "busy"}}
	f.mu.Unlock()
	next := check("DELETE", path+"?confirmation="+first.Confirmation, 409)
	if next.Confirmation == first.Confirmation || len(next.Affected) == 0 {
		t.Fatalf("stale approval: %+v", next)
	}
	if code, raw := f.do(t, http.MethodDelete, path+"?confirmation="+next.Confirmation, nil); code != 200 {
		t.Fatalf("confirmed deletion: %d %s", code, raw)
	}
	if code, _ := f.do(t, "GET", path+"/delete-impact", nil); code != 404 {
		t.Fatalf("server exists after deletion: %d", code)
	}
}
