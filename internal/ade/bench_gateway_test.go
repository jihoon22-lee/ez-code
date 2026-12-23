package ade

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBenchConfigIsOptional(t *testing.T) {
	root := t.TempDir()
	if readBenchConfig(root).State != "disabled" {
		t.Fatal("missing config")
	}
	path := filepath.Join(root, "bench.json")
	cases := map[string]string{
		`{"enabled":true,"port":31234}`: "configured", `{"enabled":false}`: "disabled",
		`{"port":1234}`: "invalid_config", `{"enabled":true}`: "invalid_config", `{`: "invalid_config",
		`{"enabled":true,"port":65536}`: "invalid_config", `{"enabled":true,"port":-1}`: "invalid_config",
		`{"enabled":true,"port":1,"url":"other"}`: "invalid_config",
		`{"enabled":true,"port":1,"port":2}`:      "invalid_config",
	}
	for data, want := range cases {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		cfg := readBenchConfig(root)
		if cfg.State != want || cfg.Enabled != (want == "configured") {
			t.Error(want)
		}
		if !cfg.Enabled {
			b := newBenchGateway(cfg, nil)
			if response := benchRequest(t, b, benchFixtureQuery); response.State != want || response.QueriedAt != nil {
				t.Fatal("disabled lookup")
			}
		}
	}
}

type benchCatalogTransport struct{ removed atomic.Bool }

func (catalog *benchCatalogTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.String() != "http://daemon/api/providers/catalog" || r.Method != "GET" || len(r.Header) != 0 {
		return nil, http.ErrNotSupported
	}
	data := `{"providers":[{"id":"lab-pi","protocol":"pi-rpc","version":"1.10.0","models":["lab/테스트 모델/A +#"],"variants":{"lab/테스트 모델/A +#":["low","high"]}}]}`
	if catalog.removed.Load() {
		data = `{"providers":[]}`
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
}

func benchServer(t *testing.T, handler http.HandlerFunc) *benchGateway {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return newBenchGateway(benchConfig{Enabled: true, Port: server.Listener.Addr().(*net.TCPAddr).Port, State: "configured"}, &benchCatalogTransport{})
}

func benchRequest(t *testing.T, b *benchGateway, q benchQuery) benchResponse {
	t.Helper()
	r := httptest.NewRequest("GET", benchPrefix+"results?"+q.encode(), nil)
	for _, name := range []string{"Authorization", "Cookie", "Tailscale-User-Login", "X-Session", "X-Forwarded-For", "User-Agent"} {
		r.Header.Set(name, "private")
	}
	w := httptest.NewRecorder()
	b.ServeHTTP(w, r)
	var response benchResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || strings.Contains(w.Body.String(), "private") {
		t.Fatalf("unexpected response status or projection: %d", w.Code)
	}
	return response
}

func TestBenchFixedReadAndCache(t *testing.T) {
	var calls atomic.Int32
	q := benchFixtureQuery
	q.benchmark = "ez-sanity"
	payload := benchPayload(benchFixture(t))
	b := benchServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || r.URL.Path != "/api/v1/results/latest" || r.URL.RawQuery != q.encode() || !strings.HasPrefix(r.Host, "127.0.0.1:") {
			t.Error("unexpected upstream route")
		}
		for _, values := range r.Header {
			if strings.Contains(strings.Join(values, ","), "private") {
				t.Error("leaked headers")
			}
		}
		w.Header().Set("Set-Cookie", "private")
		w.Write(payload)
	})
	if b.upstream.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("environment proxy")
	}
	first := benchRequest(t, b, q)
	hit := benchRequest(t, b, q)
	if first.State != "ok" || first.Cached || len(first.Results) != 1 || !hit.Cached || first.QueriedAt == nil || *hit.QueriedAt != *first.QueriedAt || calls.Load() != 1 {
		t.Fatal("wrong cached result")
	}
	key := benchKey{q, "1.10.0"}
	*b.cache[key].QueriedAt -= 30000
	if benchRequest(t, b, q).Cached || calls.Load() != 2 {
		t.Fatal("cache expiry")
	}
	for _, modify := range []func(*benchQuery){
		func(s *benchQuery) { s.provider = "other" }, func(s *benchQuery) { s.model = "other" },
		func(s *benchQuery) { s.thinking = "other" }, func(s *benchQuery) { s.harness = "omp" },
	} {
		wrong := q
		modify(&wrong)
		if benchRequest(t, b, wrong).State != "invalid_selection" {
			t.Error("unregistered selection")
		}
	}
	b.daemon.Transport.(*benchCatalogTransport).removed.Store(true)
	if benchRequest(t, b, q).State != "invalid_selection" || calls.Load() != 2 {
		t.Fatal("stale registration")
	}
}

func TestBenchReadBoundaries(t *testing.T) {
	for _, tc := range []struct {
		code        int
		body, state string
	}{
		{302, "private", "incompatible"}, {404, "private", "unsupported"}, {503, "private", "offline"},
		{200, `{"api_version":2,"results":[]}`, "unsupported"}, {200, `{"api_version":1,"results":[]}`, "empty"},
		{200, strings.Repeat("x", 513<<10), "incompatible"}, {200, "private", "incompatible"},
	} {
		var calls atomic.Int32
		b := benchServer(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Location", "/other")
			w.WriteHeader(tc.code)
			io.WriteString(w, tc.body)
		})
		if out := benchRequest(t, b, benchFixtureQuery); out.State != tc.state || len(out.Results) != 0 || calls.Load() != 1 {
			t.Errorf("got %s, want %s", out.State, tc.state)
		}
	}
}

func TestBenchGatewayGateAndQuery(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	browsers, err := openBrowserSessions(root)
	if err != nil {
		t.Fatal(err)
	}
	defer browsers.db.Close()
	g := gate{cfg: Access{Local: 15420, Public: 443, DNS: staticTestHost, Owner: "fixture"}, browsers: browsers, identify: func(context.Context, string) string { return "fixture" }}
	mux := gatewayMux(http.NotFoundHandler(), nil, root)
	mux.Handle(benchPrefix, newBenchGateway(benchConfig{State: "disabled"}, nil))
	local, tail := g.handler(mux, false), g.handler(mux, true)
	send := func(method, path, origin string, paired bool, want int) {
		t.Helper()
		host, handler := "https://"+staticTestHost, tail
		if !paired {
			host, handler = "http://localhost:15420", local
		}
		r := httptest.NewRequest(method, host+benchPrefix+path, nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want || !strings.Contains(w.Header().Get("Content-Security-Policy"), "connect-src 'self'") || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s got %d, want %d", path, w.Code, want)
		}
	}
	send("GET", "status", "", false, 401)
	send("GET", "status", "", true, 200)
	send("GET", "status", "https://other.invalid", true, 403)
	send("POST", "results", "https://"+staticTestHost, true, 405)
	send("GET", "other", "", true, 404)
	send("GET", "status?url=x", "", true, 400)
	for _, bad := range []string{"url=x", "model=x", "provider_id=x", "session=x", "benchmark_id=", "profile=other"} {
		send("GET", "results?"+benchFixtureQuery.encode()+"&"+bad, "", true, 400)
	}
	params, _ := url.ParseQuery(benchFixtureQuery.encode())
	params.Del("profile")
	params.Set("thinking", "")
	q, ok := parseBenchQuery(params.Encode())
	if !ok || q.thinking != "" || q.model != benchFixtureQuery.model || strings.Contains(q.encode(), "thinking") || !strings.Contains(q.encode(), "profile=stock") {
		t.Fatal("default selection")
	}
}

func TestBenchCancellationAndTimeout(t *testing.T) {
	started := make(chan struct{}, 2)
	b := benchServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("thinking") == "low" {
			io.WriteString(w, `{"api_version":1,"results":[]}`)
			return
		}
		started <- struct{}{}
		<-r.Context().Done()
	})
	q := benchFixtureQuery
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		r := httptest.NewRequestWithContext(ctx, "GET", benchPrefix+"results?"+q.encode(), nil)
		b.ServeHTTP(httptest.NewRecorder(), r)
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request did not start")
	}
	next := q
	next.thinking = "low"
	if benchRequest(t, b, next).State != "empty" {
		t.Fatal("new choice blocked")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancellation not propagated")
	}
	start := time.Now()
	if out := benchRequest(t, b, q); out.State != "offline" || out.Cached || time.Since(start) > 3*time.Second {
		t.Fatal("deadline or cancellation cache")
	}
}
