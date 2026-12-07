package ade

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestM1FlushProviderCacheRaceAndNilGuard(t *testing.T) {
	s := &State{
		providers:     map[string]*Provider{},
		controls:      map[string]*providerControl{},
		cacheDirty:    map[string]bool{},
		sessions:      map[string]Session{},
		liveReasoning: map[string]*textPreview{},
		scopeLocks:    map[string]*scopeRefresh{},
	}
	s.controls["p-a"] = &providerControl{config: Config{ID: "p-a"}}
	s.cacheDirty["p-a"] = true

	// Must not panic when s.providers["p-a"] is nil
	if err := s.persistProvider("p-a", true); err != nil {
		t.Fatalf("persistProvider with nil provider should be no-op, got: %v", err)
	}

	// Concurrent flushProviderCache + mutating s.controls must not race under -race
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			s.flushProviderCache(false)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			s.mu.Lock()
			s.controls["p-tmp"] = &providerControl{config: Config{ID: "p-tmp"}}
			s.cacheDirty["p-tmp"] = true
			delete(s.controls, "p-tmp")
			delete(s.cacheDirty, "p-tmp")
			s.mu.Unlock()
		}
	}()
	wg.Wait()
}

func TestM1ModelChoicesAllowsRealModelsWithoutNativeConfigInProd(t *testing.T) {
	t.Setenv("EZ_CODE_TEST_MODEL_CONTROL", "")
	p := &Provider{Config: Config{ID: "p-v2", Protocol: "v2", NativeConfig: ""}}
	payload := obj{
		"data": []any{
			obj{
				"providerID": "pics",
				"id":         "PICS LLM",
				"enabled":    true,
			},
		},
	}
	models := p.modelChoices(payload)
	if len(models) != 1 || models[0] != "pics/PICS LLM" {
		t.Fatalf("expected [pics/PICS LLM], got %v", models)
	}
}

func TestM1TailscaleOriginPort443(t *testing.T) {
	g := &gate{
		cfg:      Access{DNS: "box.tail123.ts.net", Public: 443, Owner: "user@example.com"},
		identify: func(context.Context, string) string { return "user@example.com" },
	}
	h := g.handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), true)

	req := httptest.NewRequest(http.MethodPost, "https://box.tail123.ts.net/api/state", nil)
	req.Host = "box.tail123.ts.net"
	req.Header.Set("Origin", "https://box.tail123.ts.net")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for port 443 tailscale origin, got %d (%s)", rec.Code, rec.Body.String())
	}
}
