package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestProviderCatalogReadOnlyProjection(t *testing.T) {
	const model = "lab/테스트 모델/A"
	cfg := Config{ID: "lab-pi", Name: "Lab Pi", Protocol: protocolPiRPC, Version: "1.10.0", Management: "external",
		Executable: "/opt/example/pi", Profile: "/profiles/lab-pi", NativeConfig: "models.json", SessionPath: "/private",
		Env:      map[string]string{agentHome: "/profiles/lab-pi", "LAB_API_KEY": "private", "XDG_DATA_HOME": "private", "HOME": "https://private", "OPENCODE_DB": "/private", piSessions: "/private"},
		AllowEnv: []string{"LAB_API_KEY", "NAME=private"}}
	s := newState()
	p := &Provider{Config: cfg, upstream: true, password: "private", catalog: new(atomic.Pointer[nativeCatalog])}
	p.catalog.Store(&nativeCatalog{models: []string{model}, agents: []string{"private"}, defaultModel: model, variants: map[string][]string{model: {"low", "high"}}})
	s.providers[cfg.ID] = p
	c := &providerControl{config: cfg, lifecycle: "running", problem: "private", restartTimes: []time.Time{{}}}
	s.controls = map[string]*providerControl{cfg.ID: c}
	s.projects["private"] = Project{Name: "private"}
	s.sessions["private"] = Session{Title: "private"}
	mux := http.NewServeMux()
	s.providerCRUDRoutes(mux, t.Context(), "", "")
	const path = "/api/providers/catalog"
	var got, want map[string]any
	usageGET(t, mux, path, 200, &got)
	if err := json.Unmarshal([]byte(`{"providers":[{"id":"lab-pi","name":"Lab Pi","protocol":"pi-rpc","version":"1.10.0","management":"external","executable":"/opt/example/pi","profile":"/profiles/lab-pi","nativeConfig":"models.json","env":{"PI_CODING_AGENT_DIR":"/profiles/lab-pi"},"allowEnv":["LAB_API_KEY"],"models":["lab/테스트 모델/A"],"defaultModel":"lab/테스트 모델/A","variants":{"lab/테스트 모델/A":["low","high"]},"catalogState":"ready","lifecycle":"running","distribution":{"verified":true}}]}`), &want); err != nil {
		t.Fatal(err)
	}
	features := got["features"].([]any)
	delete(got, "features")
	if !reflect.DeepEqual(got, want) || len(c.restartTimes) != 1 {
		t.Fatalf("unexpected catalog or mutation: %+v", got)
	}
	contract := ReleaseContract()
	for _, name := range []string{"provider-catalog-v1", "usage-provider-model-v1", "usage-ledger", "usage-performance-v1"} {
		if !slices.Contains(features, any(name)) || !slices.Contains(contract.Provides, name) || slices.Contains(contract.Requires, name) {
			t.Fatal(name)
		}
	}
	for _, method := range []string{"PUT", "POST"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		if w.Code != 405 {
			t.Fatal(method, w.Code)
		}
	}
}

func TestProviderCatalogPaths(t *testing.T) {
	for _, value := range []string{"secret", `{"key":"private"}`, "NAME=private", "/config\nprivate", "../private.json", "/private/../a.json", "https://example.test/a.json", "/a?secret=value", "/bin/tool --token=private", "/bin/tool --key private"} {
		if catalogPath(value, false) != "" || catalogPath(value, true) != "" {
			t.Errorf("accepted %q", value)
		}
	}
}
