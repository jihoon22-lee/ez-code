package ade

import (
	"encoding/json"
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
	local := map[string]any{"type": "local", "command": []any{"npx", "-y", "server"}, "environment": map[string]any{"K": "secret-value-1"}}
	if _, err := buildMCPEntry(mcpInput{Type: "local", Command: []string{"/tmp/other", "-y"}, Environment: map[string]*string{"K": nil}}, local); err == nil || !strings.Contains(err.Error(), "다시 입력") {
		t.Fatalf("env followed a new command: %v", err)
	}
	if entry, err := buildMCPEntry(mcpInput{Type: "local", Command: []string{"npx", "-y", "server@2"}, Environment: map[string]*string{"K": nil}}, local); err != nil || object(entry["environment"])["K"] != "secret-value-1" {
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
