package ade

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestM2InPlaceV2UpgradeAllowsForwardAndBlocksDowngrade(t *testing.T) {
	profile := t.TempDir()
	if err := os.Mkdir(filepath.Join(profile, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{ID: "corp-v2", Protocol: "v2", Version: "2.2.5", Profile: profile}
	if err := bindNativeProfile(cfg); err != nil {
		t.Fatalf("initial bind failed: %v", err)
	}
	// Forward upgrade 2.2.5 -> 2.4.3 -> 2.5.0 must succeed and update identity file
	cfg.Version = "2.4.3"
	if err := bindNativeProfile(cfg); err != nil {
		t.Fatalf("forward upgrade 2.2.5->2.4.3 failed: %v", err)
	}
	cfg.Version = "2.5.0"
	if err := bindNativeProfile(cfg); err != nil {
		t.Fatalf("forward upgrade 2.4.3->2.5.0 failed: %v", err)
	}
	// Downgrade 2.5.0 -> 2.4.3 must still be rejected
	cfg.Version = "2.4.3"
	if err := bindNativeProfile(cfg); err == nil {
		t.Fatal("expected downgrade onto newer DB to be rejected")
	}
	// Different provider ID must be rejected
	other := Config{ID: "other-v2", Protocol: "v2", Version: "2.6.0", Profile: profile}
	if err := bindNativeProfile(other); err == nil {
		t.Fatal("expected different provider ID to be rejected")
	}
}

func TestM2EnterpriseCloudEnvAllowlist(t *testing.T) {
	t.Setenv("AWS_REGION", "ap-northeast-2")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "corp-proj")
	t.Setenv("VERTEX_LOCATION", "us-central1")
	t.Setenv("AZURE_OPENAI_DEPLOYMENT", "gpt-4o")
	t.Setenv("OPENAI_ORG_ID", "org-123")
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent.sock")

	c := Config{
		Management: "external",
		Protocol:   "v2",
		Version:    "2.4.3",
		AllowEnv: []string{
			"AWS_REGION",
			"GOOGLE_CLOUD_PROJECT",
			"VERTEX_LOCATION",
			"AZURE_OPENAI_DEPLOYMENT",
			"OPENAI_ORG_ID",
			"SSH_AUTH_SOCK",
		},
	}
	env, err := externalEnvironment(c)
	if err != nil {
		t.Fatalf("expected enterprise cloud env vars to be allowed, got: %v", err)
	}
	if len(env) != 6 {
		t.Fatalf("expected 6 env entries, got %d: %v", len(env), env)
	}
	// Reserved vars must still fail closed
	for _, bad := range []string{"OPENCODE_CONFIG", "EZ_CODE_SECRET", "LD_PRELOAD", "PATH"} {
		if _, err := externalEnvironment(Config{Management: "external", Protocol: "v2", AllowEnv: []string{bad}}); err == nil {
			t.Fatalf("expected %q to be rejected", bad)
		}
	}
}

func TestM2ProviderConfigAndMCPToggleRoutes(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	profile := filepath.Join(root, "profiles", "p1")
	if err := os.MkdirAll(filepath.Join(profile, "config", "opencode"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(profile, "config", "opencode", "opencode.json")
	if err := os.WriteFile(cfgPath, []byte(`{"model":"pics/PICS LLM"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	s := newState()
	cfg := Config{ID: "p1", Name: "P1", Protocol: "v2", Version: "2.4.3", Profile: profile, NativeConfig: cfgPath}
	s.controls = map[string]*providerControl{"p1": {config: cfg, lifecycle: "stopped"}}
	mux := http.NewServeMux()
	s.providerConfigRoutes(mux)

	// GET config
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/providers/p1/config", nil))
	if rec.Code != 200 {
		t.Fatalf("GET config: %d %s", rec.Code, rec.Body.String())
	}

	// PUT invalid JSON -> 400
	badBody, _ := json.Marshal(obj{"content": "{not json"})
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/providers/p1/config", bytes.NewReader(badBody)))
	if rec.Code != 400 {
		t.Fatalf("expected 400 on invalid JSON, got %d", rec.Code)
	}

	// PUT valid JSON -> 200 and 0600 file permissions
	goodBody, _ := json.Marshal(obj{"version": testConfigVersion(t, mux, "/api/providers/p1/config"), "content": `{"model":"pics/PICS LLM","mcp":{"servers":{"docs":{"type":"local","command":["docs-mcp"]}}}}`})
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/providers/p1/config", bytes.NewReader(goodBody)))
	if rec.Code != 200 {
		t.Fatalf("PUT config: %d %s", rec.Code, rec.Body.String())
	}
	info, err := os.Stat(cfgPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions, got %v %v", info.Mode().Perm(), err)
	}

	// PATCH MCP toggle -> writes the V2 shape mcp.servers.<name>.disabled
	// in the file Native reads (<profile>/config/opencode/opencode.json).
	toggleBody, _ := json.Marshal(obj{"enabled": false})
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("PATCH", "/api/providers/p1/mcp/docs", bytes.NewReader(toggleBody)))
	if rec.Code != 200 {
		t.Fatalf("PATCH mcp: %d %s", rec.Code, rec.Body.String())
	}
	raw, _ := os.ReadFile(cfgPath)
	var updated map[string]any
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatal(err)
	}
	docs := object(object(object(updated["mcp"])["servers"])["docs"])
	if docs["disabled"] != true || docs["enabled"] != nil || updated["model"] != "pics/PICS LLM" {
		t.Fatalf("expected mcp.servers.docs.disabled=true, got %+v", updated)
	}
}

func TestM2ReadHeapAllocKiB(t *testing.T) {
	if got := readHeapAllocKiB(); got <= 0 {
		t.Fatalf("expected positive heapAllocKiB from runtime/metrics, got %d", got)
	}
}
