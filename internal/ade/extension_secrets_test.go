package ade

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

func strp(v string) *string { return &v }

// Editing a remote server sends back the masked URL; the stored secret must
// survive and the mask must never be stored.
func TestMaskedURLRoundTripKeepsStoredSecret(t *testing.T) {
	stored := map[string]any{
		"type":    "remote",
		"url":     "https://mcp.example.test/mcp?x=1&api_key=REAL-KEY-123",
		"headers": map[string]any{"Authorization": "Bearer tok-abcdef123456"},
	}
	view := maskedMCPDefinition(stored)
	if strings.Contains(view.URL, "REAL-KEY") || !strings.Contains(view.URL, maskedValue) {
		t.Fatalf("view leaks or lacks mask: %s", view.URL)
	}
	entry, err := buildMCPEntry(mcpInput{Type: "remote", URL: view.URL, Headers: map[string]*string{"Authorization": nil}}, stored)
	if err != nil {
		t.Fatal(err)
	}
	if entry["url"] != stored["url"] {
		t.Fatalf("unchanged edit rewrote the URL: %v", entry["url"])
	}
	// Change another parameter but keep the masked one.
	entry, err = buildMCPEntry(mcpInput{Type: "remote", URL: "https://mcp.example.test/mcp?api_key=" + maskedValue + "&x=2"}, stored)
	if err != nil {
		t.Fatal(err)
	}
	if got := entry["url"].(string); !strings.Contains(got, "api_key=REAL-KEY-123") || !strings.Contains(got, "x=2") || strings.Contains(got, "%E2%80%A2") || strings.Contains(got, maskedValue) {
		t.Fatalf("kept secret not merged: %s", got)
	}
	// Clearing deliberately: the parameter is removed.
	entry, err = buildMCPEntry(mcpInput{Type: "remote", URL: "https://mcp.example.test/mcp?x=1"}, stored)
	if err != nil || strings.Contains(entry["url"].(string), "api_key") {
		t.Fatalf("clear: %v %v", entry, err)
	}
	// Replacing: a typed value wins.
	entry, err = buildMCPEntry(mcpInput{Type: "remote", URL: "https://mcp.example.test/mcp?api_key=NEW"}, stored)
	if err != nil || entry["url"] != "https://mcp.example.test/mcp?api_key=NEW" {
		t.Fatalf("replace: %v %v", entry, err)
	}
	for _, bad := range []string{
		"https://mcp.example.test/mcp?other=" + maskedValue, // no stored value for this key
		"https://mcp.example.test/" + maskedValue + "/mcp",
		"https://mcp.example.test/mcp?api_key=a" + maskedValue,
		"https://other.example.test/mcp?api_key=" + maskedValue, // retargeted
	} {
		if _, err := buildMCPEntry(mcpInput{Type: "remote", URL: bad}, stored); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if _, err := buildMCPEntry(mcpInput{Type: "remote", URL: "https://mcp.example.test/mcp?api_key=" + maskedValue}, nil); err == nil {
		t.Error("mask accepted without a stored server")
	}
}

// Secrets passed as command arguments or inside the URL path, fragment or
// user information stay out of the view and error text, ordinary arguments
// and paths stay readable, and the masked view saved back keeps the values.
func TestMaskedDefinitionHidesArgumentAndURLSecrets(t *testing.T) {
	secrets := []string{"abc123", "plain-api-key", "env-key-x", "bot123:ABC", "xyz-fragment", "TOKEN-user", "pass-word", "aB3dE5fG7hJ9kL1mN3pQ5r", "c2VjcmV0LXZhbHVl=="}
	cases := []map[string]any{
		{"type": "local", "command": []any{"srv", "--token=abc123"}},
		{"type": "local", "command": []any{"srv", "--api-key", "plain-api-key"}},
		{"type": "local", "command": []any{"env", "API_KEY=env-key-x", "srv"}},
		{"type": "local", "command": []any{"srv", "--secret", "c2VjcmV0LXZhbHVl=="}},
		{"type": "remote", "url": "https://api.telegram.org/bot123:ABC/getMe"},
		{"type": "remote", "url": "https://mcp.example.test/mcp#token=xyz-fragment"},
		{"type": "remote", "url": "https://TOKEN-user:pass-word@mcp.example.test/mcp"},
		{"type": "remote", "url": "https://mcp.example.test/hooks/aB3dE5fG7hJ9kL1mN3pQ5r/mcp"},
	}
	for _, stored := range cases {
		view := maskedMCPDefinition(stored)
		raw, _ := json.Marshal(view)
		text := scrubSecrets("server failed: "+fmt.Sprint(stored["command"], " ", stored["url"]), definitionSecrets(stored))
		for _, secret := range secrets {
			if strings.Contains(string(raw), secret) {
				t.Errorf("view of %v leaks %s: %s", stored, secret, raw)
			}
			if strings.Contains(text, secret) {
				t.Errorf("error text of %v leaks %s: %s", stored, secret, text)
			}
		}
		in := mcpInput{Type: str(stored["type"]), Command: view.Command, URL: view.URL}
		entry, err := buildMCPEntry(in, stored)
		if err != nil {
			t.Fatalf("masked round trip of %v: %v", stored, err)
		}
		if fmt.Sprint(entry["command"]) != fmt.Sprint(stored["command"]) || str(entry["url"]) != str(stored["url"]) {
			t.Errorf("masked round trip changed %v into %v", stored, entry)
		}
	}
	ordinary := maskedMCPDefinition(map[string]any{"type": "local", "command": []any{"npx", "-y", "@scope/server", "--port", "8080"}})
	if !slices.Equal(ordinary.Command, []string{"npx", "-y", "@scope/server", "--port", "8080"}) {
		t.Errorf("ordinary arguments masked: %v", ordinary.Command)
	}
	if got := maskedMCPDefinition(map[string]any{"type": "remote", "url": "https://api.telegram.org/bot123:ABC/getMe#token=xyz-fragment"}).URL; got != "https://api.telegram.org/"+maskedValue+"/getMe#"+maskedValue {
		t.Errorf("masked URL is not readable: %s", got)
	}
	if got := maskedMCPDefinition(map[string]any{"type": "local", "command": []any{"env", "API_KEY=env-key-x", "srv", "--api-key", "plain-api-key"}}).Command; !slices.Equal(got, []string{"env", "API_KEY=" + maskedValue, "srv", "--api-key", maskedValue}) {
		t.Errorf("masked command is not readable: %v", got)
	}
	if got := maskedMCPDefinition(map[string]any{"type": "remote", "url": "https://mcp.example.test/mcp/v1/sse"}).URL; got != "https://mcp.example.test/mcp/v1/sse" {
		t.Errorf("ordinary path masked: %s", got)
	}
	// A changed position cannot be matched to a stored value.
	stored := map[string]any{"type": "local", "command": []any{"srv", "--token=abc123"}}
	if _, err := buildMCPEntry(mcpInput{Type: "local", Command: []string{"srv", "-v", "--token=" + maskedValue}}, stored); err == nil {
		t.Error("a moved masked argument was accepted")
	}
	if _, err := buildMCPEntry(mcpInput{Type: "local", Command: []string{"srv", "--token=" + maskedValue}}, nil); err == nil {
		t.Error("a masked argument was accepted without a stored server")
	}
}

// A kept secret must not follow a changed destination.
func TestKeptSecretDoesNotFollowNewDestination(t *testing.T) {
	remote := map[string]any{"type": "remote", "url": "https://mcp.example.test/mcp", "headers": map[string]any{"Authorization": "Bearer tok-abcdef123456"}}
	if _, err := buildMCPEntry(mcpInput{Type: "remote", URL: "https://attacker.test/mcp", Headers: map[string]*string{"Authorization": nil}}, remote); err == nil || !strings.Contains(err.Error(), "다시 입력") {
		t.Fatalf("header followed a new host: %v", err)
	}
	if _, err := buildMCPEntry(mcpInput{Type: "remote", URL: "http://mcp.example.test/mcp", Headers: map[string]*string{"Authorization": nil}}, remote); err == nil {
		t.Fatal("header followed a scheme change")
	}
	if entry, err := buildMCPEntry(mcpInput{Type: "remote", URL: "https://mcp.example.test/v2/mcp", Headers: map[string]*string{"Authorization": nil}}, remote); err != nil || object(entry["headers"])["Authorization"] != "Bearer tok-abcdef123456" {
		t.Fatalf("same origin should keep the header: %v %v", entry, err)
	}
	// The scheme's default port, written out, is the same server; another
	// port is not.
	if entry, err := buildMCPEntry(mcpInput{Type: "remote", URL: "https://mcp.example.test:443/mcp", Headers: map[string]*string{"Authorization": nil}}, remote); err != nil || object(entry["headers"])["Authorization"] != "Bearer tok-abcdef123456" {
		t.Fatalf("the default port written out should keep the header: %v %v", entry, err)
	}
	if _, err := buildMCPEntry(mcpInput{Type: "remote", URL: "https://mcp.example.test:8443/mcp", Headers: map[string]*string{"Authorization": nil}}, remote); err == nil || !strings.Contains(err.Error(), "다시 입력") {
		t.Fatalf("header followed a port change: %v", err)
	}
	local := map[string]any{"type": "local", "command": []any{"npx", "-y", "server"}, "environment": map[string]any{"K": "secret-value-1"}}
	if _, err := buildMCPEntry(mcpInput{Type: "local", Command: []string{"/tmp/other", "-y"}, Environment: map[string]*string{"K": nil}}, local); err == nil || !strings.Contains(err.Error(), "다시 입력") {
		t.Fatalf("env followed a new command: %v", err)
	}
	if entry, err := buildMCPEntry(mcpInput{Type: "local", Command: []string{"npx", "-y", "server"}, Environment: map[string]*string{"K": nil}}, local); err != nil || object(entry["environment"])["K"] != "secret-value-1" {
		t.Fatalf("same command should keep env: %v %v", entry, err)
	}
	for _, in := range []mcpInput{
		{Type: "local", Command: []string{"npx"}, Environment: map[string]*string{"K": strp(maskedValue)}},
		{Type: "remote", URL: "https://mcp.example.test/mcp", Headers: map[string]*string{"Authorization": strp("Bearer " + maskedValue)}},
	} {
		if _, err := buildMCPEntry(in, local); err == nil {
			t.Errorf("mask stored as a value: %+v", in)
		}
	}
}

// Error text must not carry any value the Daemon handed to the child or sent.
func TestEffectiveSecretsCoverResolvedValues(t *testing.T) {
	t.Setenv("CORP_SERVICE_TOKEN", "zq81xA9resolved")
	cfg := Config{ID: "p", Profile: t.TempDir(), AllowEnv: []string{"CORP_SERVICE_TOKEN"}}
	entry := map[string]any{
		"type":        "local",
		"command":     []any{"server", "--key={env:CORP_SERVICE_TOKEN}"},
		"environment": map[string]any{"API_KEY": "{env:CORP_SERVICE_TOKEN}"},
	}
	secrets := effectiveSecrets(cfg, entry)
	if text := scrubSecrets("bad key zq81xA9resolved", secrets); strings.Contains(text, "zq81xA9") {
		t.Fatalf("env reference value leaked: %q", text)
	}
	remote := map[string]any{"type": "remote", "url": "https://h.test/mcp", "headers": map[string]any{"Authorization": "Bearer tok-abcdef123456"}}
	if text := scrubSecrets("server said: invalid token tok-abcdef123456", effectiveSecrets(cfg, remote)); strings.Contains(text, "tok-abcdef") {
		t.Fatalf("bare token leaked: %q", text)
	}
	if text := scrubSecrets("Bearer is required", effectiveSecrets(cfg, remote)); text != "Bearer is required" {
		t.Fatalf("scheme word scrubbed: %q", text)
	}
	// AllowEnv values reach every local child, so they are scrubbed too.
	if text := scrubSecrets("token zq81xA9resolved rejected", effectiveSecrets(cfg, map[string]any{"type": "local", "command": []any{"x"}})); strings.Contains(text, "zq81xA9") {
		t.Fatalf("AllowEnv value leaked: %q", text)
	}
}

// Route level: save and connection test with the masked URL the edit form
// gets back keep the stored key, and the mask never reaches the server.
func TestMaskedURLThroughRoutes(t *testing.T) {
	f := newExtensionFixture(t, false)
	var seen []string
	var mu sync.Mutex
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Query().Get("api_key"))
		mu.Unlock()
		http.Error(w, "nope REAL-KEY-123", http.StatusInternalServerError)
	}))
	defer remote.Close()
	stored := remote.URL + "/mcp?api_key=REAL-KEY-123"
	if code, body := f.do(t, http.MethodPut, "/api/providers/prov/mcp/remote", map[string]any{"type": "remote", "url": stored, "create": true}); code != http.StatusOK {
		t.Fatalf("create: %d %s", code, body)
	}
	_, body := f.do(t, http.MethodPut, "/api/providers/prov/mcp/remote", map[string]any{"type": "remote", "url": stored})
	var view struct {
		Definition mcpDefinitionView `json:"definition"`
	}
	_ = json.Unmarshal([]byte(body), &view)
	if strings.Contains(body, "REAL-KEY") || !strings.Contains(view.Definition.URL, maskedValue) {
		t.Fatalf("response: %s", body)
	}
	code, body := f.do(t, http.MethodPost, "/api/providers/prov/extensions/mcp-test", map[string]any{"name": "remote", "definition": map[string]any{"type": "remote", "url": view.Definition.URL}})
	if code != http.StatusBadGateway || strings.Contains(body, "REAL-KEY") {
		t.Fatalf("test: %d %s", code, body)
	}
	if code, body := f.do(t, http.MethodPut, "/api/providers/prov/mcp/remote", map[string]any{"type": "remote", "url": view.Definition.URL}); code != http.StatusOK {
		t.Fatalf("save masked: %d %s", code, body)
	}
	got := object(object(object(f.managedFile(t)["mcp"])["servers"])["remote"])["url"]
	if got != stored {
		t.Fatalf("stored URL changed: %v", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) == 0 || slices.ContainsFunc(seen, func(v string) bool { return v != "REAL-KEY-123" }) {
		t.Fatalf("server saw %q", seen)
	}
}

func TestMCPDefaultProtocolFollowsBinary(t *testing.T) {
	for version, want := range map[string]string{"2.2.5": "legacy", "2.3.0": "legacy", "2.4.3": "auto", "2.5.1": "auto", "3.0.0": "auto", "": "auto"} {
		if got := mcpDefaultProtocol(version); got != want {
			t.Errorf("%s: %s, want %s", version, got, want)
		}
	}
}

func TestManagedStoreEdgeCases(t *testing.T) {
	f := newExtensionFixture(t, false)
	// A FIFO at the managed config path is refused, not waited on.
	path := filepath.Join(f.profile, managedExtensionConfig)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		code, _ := f.do(t, http.MethodPut, "/api/providers/prov/mcp/x", map[string]any{"type": "local", "command": []string{"y"}, "create": true})
		done <- code
	}()
	select {
	case code := <-done:
		if code == http.StatusOK {
			t.Fatal("wrote through a FIFO")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("FIFO at the managed path hung the write")
	}
	_ = os.Remove(path)

	// A description of quotes doubles when quoted; it still reads back.
	description := strings.Repeat(`"`, maxSkillDescription)
	if code, body := f.do(t, http.MethodPut, "/api/providers/prov/skills/quoted", map[string]any{"description": description, "content": strings.Repeat("x", maxSkillBytes), "create": true}); code != http.StatusOK {
		t.Fatalf("write: %d %s", code, body)
	}
	if code, body := f.do(t, http.MethodGet, "/api/providers/prov/skills/quoted", nil); code != http.StatusOK || !strings.Contains(body, `\"\"\"`) {
		t.Fatalf("read back: %d %.200s", code, body)
	}
	if code, _ := f.do(t, http.MethodPut, "/api/providers/prov/skills/quoted", map[string]any{"description": "d", "content": "b", "create": true}); code != http.StatusConflict {
		t.Fatal("create overwrote an existing skill")
	}

	// A tree over the delete budget is refused whole, not half deleted.
	dir := filepath.Join(f.profile, managedSkillDir, "crowded")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: crowded\n---\n"), 0o600)
	for i := range 2100 {
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%04d", i)), nil, 0o600)
	}
	if code, _ := f.do(t, http.MethodDelete, "/api/providers/prov/skills/crowded", nil); code == http.StatusOK {
		t.Fatal("over-budget delete reported success")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2101 {
		t.Fatalf("partial delete left %d of 2101 entries", len(entries))
	}
}

// A kept environment value belongs to the whole command, not its launcher.
func TestKeptEnvironmentFollowsWholeCommand(t *testing.T) {
	stored := map[string]any{"type": "local", "command": []any{"npx", "-y", "@good/server"}, "environment": map[string]any{"TOKEN": "s3cr3t-value"}}
	if _, err := buildMCPEntry(mcpInput{Type: "local", Command: []string{"npx", "-y", "@other/pkg"}, Environment: map[string]*string{"TOKEN": nil}}, stored); err == nil || !strings.Contains(err.Error(), "다시 입력") {
		t.Fatalf("env followed a new package: %v", err)
	}
	if entry, err := buildMCPEntry(mcpInput{Type: "local", Command: []string{"npx", "-y", "@good/server"}, Environment: map[string]*string{"TOKEN": nil}}, stored); err != nil || object(entry["environment"])["TOKEN"] != "s3cr3t-value" {
		t.Fatalf("unchanged command must keep env: %v %v", entry, err)
	}
}

// Error text keeps ordinary words from non-secret places: command words
// around an {env:} reference, and non-credential AllowEnv values.
func TestScrubKeepsOrdinaryWords(t *testing.T) {
	t.Setenv("CORP_SERVICE_TOKEN", "zq81xA9resolved")
	t.Setenv("HTTPS_PROXY", "http://proxy.internal:8080")
	cfg := Config{ID: "p", Profile: t.TempDir(), AllowEnv: []string{"CORP_SERVICE_TOKEN", "HTTPS_PROXY"}}
	entry := map[string]any{"type": "local", "command": []any{"server", "--profile=production {env:CORP_SERVICE_TOKEN}"}}
	text := scrubSecrets("profile production via http://proxy.internal:8080 rejected zq81xA9resolved", effectiveSecrets(cfg, entry))
	if !strings.Contains(text, "production") || !strings.Contains(text, "proxy.internal") || strings.Contains(text, "zq81xA9") {
		t.Fatalf("scrub: %q", text)
	}
}

// Allow-listed provider variables are secrets by name unless they are a
// clearly ordinary kind (URL, region, project, path).
func TestAllowEnvSecretsByName(t *testing.T) {
	cases := []struct {
		key, value string
		secret     bool
	}{
		{"AWS_SECRET_ACCESS_KEY", "wJalrXUtnFEMIK7MDENGbPxRfiCY", true},
		{"AWS_ACCESS_KEY_ID", "AKIAIOSFODNN7EXAMPLE", true},
		{"AWS_SESSION_TOKEN", "FwoGZXIvYXdzEBYaDsessiontok", true},
		{"AZURE_CLIENT_SECRET", "azure-client-secret-value", true},
		{"OPENAI_API_KEY", "openai-api-key-value-123", true},
		{"AWS_REGION", "eu-central-1", false},
		{"HTTPS_PROXY", "http://proxy.internal:8080", false},
		{"VERTEX_PROJECT", "my-vertex-project", false},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)
			cfg := Config{ID: "p", Profile: t.TempDir(), AllowEnv: []string{tc.key}}
			text := scrubSecrets("server said: "+tc.value, effectiveSecrets(cfg, map[string]any{"type": "local", "command": []any{"x"}}))
			if scrubbed := !strings.Contains(text, tc.value); scrubbed != tc.secret {
				t.Fatalf("%s scrubbed=%v, want %v (%q)", tc.key, scrubbed, tc.secret, text)
			}
		})
	}
	// A readable proxy URL still has its password scrubbed.
	t.Setenv("HTTPS_PROXY", "http://user:proxy-pass-123@proxy.internal:8080")
	cfg := Config{ID: "p", Profile: t.TempDir(), AllowEnv: []string{"HTTPS_PROXY"}}
	if text := scrubSecrets("proxy-pass-123 via proxy.internal", effectiveSecrets(cfg, map[string]any{"type": "local", "command": []any{"x"}})); strings.Contains(text, "proxy-pass-123") || !strings.Contains(text, "proxy.internal") {
		t.Fatalf("proxy: %q", text)
	}
}

// A path segment or fragment shown masked is kept only for the server it was
// stored for. Sent back with another host, scheme or port, the stored value
// must not travel there.
func TestKeptURLPathAndFragmentDoNotFollowNewDestination(t *testing.T) {
	const stored = "https://mcp.example.test/bot123456:AAEtokenvalue0123456789/mcp#frag-secret-0123456789"
	masked := maskURL(stored)
	if strings.Contains(masked, "AAEtokenvalue") || strings.Contains(masked, "frag-secret") {
		t.Fatalf("the view shows a stored secret: %s", masked)
	}
	if kept, err := resolveMCPURL(masked, stored); err != nil || kept != stored {
		t.Fatalf("the unchanged masked URL did not keep the stored one: %q %v", kept, err)
	}
	for _, moved := range []string{
		strings.Replace(masked, "mcp.example.test", "attacker.test", 1),
		strings.Replace(masked, "https://", "http://", 1),
		strings.Replace(masked, "mcp.example.test", "mcp.example.test:8443", 1),
		strings.Replace(masked, "mcp.example.test", "mcp.example.test.attacker.test", 1),
	} {
		got, err := resolveMCPURL(moved, stored)
		if err == nil || strings.Contains(got, "AAEtokenvalue") || strings.Contains(got, "frag-secret") {
			t.Errorf("%s kept a stored secret for another destination: %q %v", moved, got, err)
		}
	}
}

// The shapes a token usually takes on an MCP command line, and the ordinary
// arguments next to them that have to stay readable.
func TestCommandArgumentsShowNoCredential(t *testing.T) {
	const secret = "sk-live-0123456789abcdef"
	for _, command := range [][]string{
		{"npx", "mcp-remote", "https://h.test/sse", "--header", "Authorization: Bearer " + secret},
		{"npx", "mcp-remote", "https://h.test/sse", "--header", "X-Api-Key:" + secret},
		{"curl", "-H", "Authorization:Bearer " + secret},
		{"npx", "mcp-remote", "https://h.test/sse?token=" + secret},
		{"npx", "mcp-remote", "https://user:" + secret + "@h.test/sse"},
		{"srv", "--api-key", secret},
		{"srv", "--access-token=" + secret},
		{"env", "OPENAI_API_KEY=" + secret, "srv"},
		{"srv", "--auth", "Bearer " + secret},
		{"srv", "--note", "use bearer " + secret + " here"},
	} {
		entry := map[string]any{"type": "local", "command": anySlice(command)}
		view := maskedMCPDefinition(entry)
		if shown := strings.Join(view.Command, " "); strings.Contains(shown, secret) {
			t.Errorf("%q shows the credential: %q", command, shown)
		}
		if !slices.Contains(definitionSecrets(entry), secret) {
			t.Errorf("%q: the credential is not scrubbed from error text: %q", command, definitionSecrets(entry))
		}
		// Sent back as shown, the stored command is kept; changed, it is not.
		if kept, err := resolveMCPCommand(view.Command, command); err != nil || !slices.Equal(kept, command) {
			t.Errorf("%q did not keep the stored command: %q %v", command, kept, err)
		}
		if _, err := resolveMCPCommand(append(slices.Clone(view.Command), "--verbose"), command); err == nil {
			t.Errorf("%q: a changed command kept a masked value", command)
		}
	}
	for _, command := range [][]string{
		{"npx", "srv", "--skip-auth", "/home/u/dir"},
		{"npx", "srv", "--no-token", "serve"},
		{"srv", "--monkey=banana", "--auth-type=basic", "--key-file=/etc/k.pem"},
		{"srv", "-p", "8080", "--port", "8080"},
		{"srv", "https://h.test/sse", "--transport", "sse-only"},
		{"srv", "--config", "C:/tools/x.json", "note: plain text"},
	} {
		if shown := maskedMCPDefinition(map[string]any{"type": "local", "command": anySlice(command)}).Command; !slices.Equal(shown, command) {
			t.Errorf("%q is shown as %q", command, shown)
		}
	}
}

func anySlice(values []string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}
