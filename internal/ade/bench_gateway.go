package ade

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const benchPrefix = "/api/integrations/bench/"
const benchTTL = 30 * time.Second

type benchConfig struct {
	Enabled bool   `json:"enabled"`
	Port    int    `json:"port"`
	State   string `json:"state"`
}

// This optional file never participates in access.json updates or IPC negotiation.
func readBenchConfig(root string) benchConfig {
	disabled, invalid := benchConfig{State: "disabled"}, benchConfig{State: "invalid_config"}
	f, err := os.OpenFile(filepath.Join(root, "bench.json"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return disabled
	}
	if err != nil {
		return invalid
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return invalid
	}
	var cfg struct {
		Enabled *bool `json:"enabled"`
		Port    int   `json:"port"`
	}
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &cfg, json.RejectUnknownMembers(true)) != nil || cfg.Enabled == nil {
		return invalid
	}
	if !*cfg.Enabled {
		return disabled
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return invalid
	}
	return benchConfig{Enabled: true, Port: cfg.Port, State: "configured"}
}

type benchQuery struct {
	provider, harness, model, thinking, benchmark string
}

var benchID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

func parseBenchQuery(raw string) (benchQuery, bool) {
	if len(raw) > 8192 {
		return benchQuery{}, false
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return benchQuery{}, false
	}
	for name, vs := range values {
		switch name {
		case "provider_id", "model", "harness", "thinking", "profile", "benchmark_id":
		default:
			return benchQuery{}, false
		}
		if len(vs) != 1 || !utf8.ValidString(vs[0]) || strings.IndexFunc(vs[0], unicode.IsControl) >= 0 {
			return benchQuery{}, false
		}
	}
	q := benchQuery{provider: values.Get("provider_id"), harness: values.Get("harness"), model: values.Get("model"), thinking: values.Get("thinking"), benchmark: values.Get("benchmark_id")}
	return q, validProviderID.MatchString(q.provider) && strings.TrimSpace(q.model) != "" &&
		slices.Contains([]string{"opencode", "pi", "omp"}, q.harness) && (!values.Has("profile") || values.Get("profile") == "stock") &&
		(!values.Has("benchmark_id") || benchID.MatchString(q.benchmark)) && (q.thinking == "" || strings.TrimSpace(q.thinking) != "")
}

func (q benchQuery) encode() string {
	v := url.Values{"provider_id": {q.provider}, "harness": {q.harness}, "model": {q.model}, "profile": {"stock"}}
	if q.thinking != "" {
		v.Set("thinking", q.thinking)
	}
	if q.benchmark != "" {
		v.Set("benchmark_id", q.benchmark)
	}
	return v.Encode()
}

type benchResponse struct {
	benchConfig
	QueriedAt  *int64 `json:"queriedAt"`
	Cached     bool   `json:"cached"`
	APIVersion int    `json:"api_version"`
	Results    []obj  `json:"results"`
}

type benchKey struct {
	benchQuery
	version string
}

type benchGateway struct {
	cfg              benchConfig
	daemon, upstream *http.Client
	mu               sync.Mutex
	cache            map[benchKey]benchResponse
}

func newBenchGateway(cfg benchConfig, daemon http.RoundTripper) *benchGateway {
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &benchGateway{
		cfg: cfg, cache: make(map[benchKey]benchResponse),
		daemon:   &http.Client{Transport: daemon, CheckRedirect: noRedirect},
		upstream: &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16384}, CheckRedirect: noRedirect},
	}
}

// Both reads share one deadline. Construct new GET requests with no incoming headers.
func benchRead(ctx context.Context, client *http.Client, endpoint string, limit int64) ([]byte, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "invalid_config"
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, "offline"
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 404, 405, 501:
		return nil, "unsupported"
	case 200:
	default:
		if res.StatusCode >= 500 {
			return nil, "offline"
		}
		return nil, "incompatible"
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, "offline"
	}
	if int64(len(data)) > limit {
		return nil, "incompatible"
	}
	return data, ""
}

// Check membership again on cache hits: registrations can change during the TTL.
func (b *benchGateway) registered(ctx context.Context, q benchQuery) (string, string) {
	data, state := benchRead(ctx, b.daemon, "http://daemon/api/providers/catalog", 4<<20)
	if state != "" {
		return "", "catalog_unavailable"
	}
	var catalog struct {
		Providers []struct {
			ID       string              `json:"id"`
			Protocol string              `json:"protocol"`
			Version  string              `json:"version"`
			Models   []string            `json:"models"`
			Variants map[string][]string `json:"variants"`
		} `json:"providers"`
	}
	if json.Unmarshal(data, &catalog) != nil || catalog.Providers == nil {
		return "", "catalog_unavailable"
	}
	harness := map[string]string{protocolOpenCodeV2: "opencode", protocolPiRPC: "pi", protocolOMPACP: "omp", protocolClaude: "claude-code", protocolCodex: "codex"}
	found, version := false, ""
	for _, p := range catalog.Providers {
		if p.ID != q.provider {
			continue
		}
		unique := func(values []string, value string) bool {
			i := slices.Index(values, value)
			return i >= 0 && !slices.Contains(values[i+1:], value)
		}
		if found || harness[p.Protocol] != q.harness || !unique(p.Models, q.model) ||
			q.thinking != "" && !unique(p.Variants[q.model], q.thinking) {
			return "", "invalid_selection"
		}
		found, version = true, p.Version
	}
	if !found {
		return "", "invalid_selection"
	}
	return version, ""
}

func (b *benchGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || r.Header.Get("Upgrade") != "" {
		w.Header().Set("Allow", "GET")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	out := benchResponse{benchConfig: b.cfg, APIVersion: 1, Results: []obj{}}
	switch r.URL.Path {
	case benchPrefix + "status":
		if r.URL.RawQuery != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	case benchPrefix + "results":
		q, ok := parseBenchQuery(r.URL.RawQuery)
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if b.cfg.Enabled {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			out = b.lookup(ctx, q, out)
		}
	default:
		http.NotFound(w, r)
		return
	}
	writeJSON(w, out)
}

func (b *benchGateway) lookup(ctx context.Context, q benchQuery, out benchResponse) benchResponse {
	version, state := b.registered(ctx, q)
	if state != "" {
		out.State = state
		return out
	}
	key := benchKey{q, version}
	b.mu.Lock()
	hit, ok := b.cache[key]
	b.mu.Unlock()
	now := time.Now().UnixMilli()
	if ok && now >= *hit.QueriedAt && now-*hit.QueriedAt < benchTTL.Milliseconds() {
		hit.Cached = true
		return hit
	}
	out.QueriedAt = &now
	endpoint := "http://127.0.0.1:" + strconv.Itoa(b.cfg.Port) + "/api/v1/results/latest?" + q.encode()
	data, state := benchRead(ctx, b.upstream, endpoint, 512<<10)
	if state != "" {
		out.State = state
		return out
	}
	out.Results, out.State = projectBenchResults(data, key)
	if ctx.Err() == nil && (out.State == "ok" || out.State == "empty") {
		b.mu.Lock()
		if old, ok := b.cache[key]; !ok || *old.QueriedAt < now {
			if len(b.cache) >= 64 {
				clear(b.cache)
			}
			b.cache[key] = out
		}
		b.mu.Unlock()
	}
	return out
}
