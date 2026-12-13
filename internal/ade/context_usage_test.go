package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// testdata/context-usage-v2.5.1.json is a sanitized answer of the pinned
// 2.5.1 binary after the journey's turns (scripts/journey-test.py step n):
// ids, paths, prompt and command text replaced, one item per bucket and two
// steps kept. Its labels must never reach the route's answer.
const contextUsageFixtureSession = "ses_fixture0001"

var contextUsageFixtureText = []string{
	"Base harness prompt", "Model identity", "Tool definitions", "fixture prompt text",
	"/workspace/journey", "echo fixture-approved", "fixture reasoning text", "core/system", "tool/edit", "msg_fixture",
}

type contextUsageDouble struct {
	mu         sync.Mutex
	usageCalls []string // raw queries of the usage calls
	usage      func(w http.ResponseWriter)
	session    func(w http.ResponseWriter)
}

func (d *contextUsageDouble) calls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.usageCalls)
}

func contextUsageFixture(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "context-usage-v2.5.1.json"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func contextUsageHarness(t *testing.T) (*featureHarness, *http.ServeMux, *contextUsageDouble) {
	t.Helper()
	fixture := contextUsageFixture(t)
	d := &contextUsageDouble{
		usage: func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			w.Write(fixture)
		},
		session: func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(obj{"data": obj{"id": contextUsageFixtureSession}})
		},
	}
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/experimental/session/" + contextUsageFixtureSession + "/context/usage":
			d.mu.Lock()
			d.usageCalls = append(d.usageCalls, r.URL.RawQuery)
			d.mu.Unlock()
			d.usage(w)
		case "/api/session/" + contextUsageFixtureSession:
			d.session(w)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(native.Close)
	h := newFeatureHarness(t, "2.5.1", contextUsageFixtureSession, native.URL, native.Client())
	h.p.contextUsage = new(atomic.Int32)
	mux := http.NewServeMux()
	h.s.contextInspectorRoutes(mux)
	return h, mux, d
}

func getContextUsage(mux *http.ServeMux, key, query string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sessions/"+key+"/context-usage"+query, nil))
	return w
}

func (h *featureHarness) contextCapability() (bool, string) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	caps := h.s.providers[h.p.ID].nativeCapabilities()
	return caps["contextUsage"] == true, caps["reasons"].(map[string]string)["contextUsage"]
}

func TestContextUsageRouteShape(t *testing.T) {
	h, mux, d := contextUsageHarness(t)
	if on, reason := h.contextCapability(); on || reason != "세션의 컨텍스트 사용량을 처음 읽으면 확인됩니다." {
		t.Fatalf("before the first call: %v %q", on, reason)
	}
	seq := h.seq()
	// The browser cannot ask for prompt text or more items.
	w := getContextUsage(mux, h.key, "?includeText=true&topItems=50")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %q %s", w.Code, w.Header().Get("Cache-Control"), w.Body)
	}
	if got := d.calls(); !slices.Equal(got, []string{"includeText=false&topItems=1"}) {
		t.Fatalf("Native was asked %q", got)
	}
	body := w.Body.String()
	for _, text := range contextUsageFixtureText {
		if strings.Contains(body, text) {
			t.Fatalf("the answer carries %q: %s", text, body)
		}
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(got))
	for k := range got {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if want := []string{"buckets", "cache", "compacted", "compactionCount", "estimatedTotal", "provider", "session", "window"}; !slices.Equal(keys, want) {
		t.Fatalf("keys %v", keys)
	}
	var view contextUsageView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	win := view.Window
	if view.Session != h.key || view.Provider != h.p.ID || view.EstimatedTotal != 5605 || view.Compacted || view.CompactionCount != 0 ||
		win.Measured != 10 || win.Limit != 200000 || win.CompactionTrigger == nil || *win.CompactionTrigger != 170000 ||
		win.Reserve == nil || *win.Reserve != 30000 || win.Model == nil || *win.Model != (contextUsageModel{"local", "fixture", "default"}) {
		t.Fatalf("view %+v", view)
	}
	if view.Cache.Last != (contextCacheTokens{10, 0, 0}) || view.Cache.Session != (contextCacheTokens{130, 0, 0}) || view.Cache.Misses != 12 {
		t.Fatalf("cache %+v", view.Cache)
	}
	want := []contextUsageBucket{{"cm_catalog", 4235, 2}, {"baseline", 604, 4}, {"skills", 314, 1}, {"files", 241, 4}, {"chat", 188, 19}, {"shell", 16, 1}, {"reasoning", 7, 1}}
	if !slices.Equal(view.Buckets, want) {
		t.Fatalf("buckets %+v", view.Buckets)
	}
	for _, b := range got["buckets"].([]any) {
		if len(b.(map[string]any)) != 3 {
			t.Fatalf("bucket %v", b)
		}
	}
	if on, reason := h.contextCapability(); !on || reason != "" {
		t.Fatalf("after a served call: %v %q", on, reason)
	}
	if len(h.events("providers", seq)) != 1 {
		t.Fatal("the capability change was not announced")
	}
	// Known now: no further announcement.
	seq = h.seq()
	if w := getContextUsage(mux, h.key, ""); w.Code != 200 || len(h.events("providers", seq)) != 0 {
		t.Fatalf("%d %d", w.Code, len(h.events("providers", seq)))
	}
}

func TestContextUsageUnsupportedIsNotAskedAgain(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			h, mux, d := contextUsageHarness(t)
			// 2.2.5 and 2.4.3 answer an unknown path with an empty 404.
			d.usage = func(w http.ResponseWriter) { w.WriteHeader(status) }
			seq := h.seq()
			w := getContextUsage(mux, h.key, "")
			if w.Code != 409 || !strings.Contains(w.Body.String(), "확인되지 않았습니다") || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if on, reason := h.contextCapability(); on || reason != "이 OpenCode 버전에서는 컨텍스트 사용량 API가 확인되지 않았습니다." {
				t.Fatalf("%v %q", on, reason)
			}
			if len(h.events("providers", seq)) != 1 {
				t.Fatal("the capability change was not announced")
			}
			if w := getContextUsage(mux, h.key, ""); w.Code != 409 {
				t.Fatalf("again: %d", w.Code)
			}
			if n := len(d.calls()); n != 1 {
				t.Fatalf("Native asked %d times", n)
			}
		})
	}
}

func TestContextUsageMissingSessionKeepsCapability(t *testing.T) {
	h, mux, d := contextUsageHarness(t)
	// 2.5.1 answers a deleted session with SessionNotFoundError, and so does the session itself.
	gone := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(404)
		w.Write([]byte(`{"_tag":"SessionNotFoundError","sessionID":"` + contextUsageFixtureSession + `","message":"Session not found"}`))
	}
	d.usage, d.session = gone, gone
	if w := getContextUsage(mux, h.key, ""); w.Code != 404 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := h.p.contextUsage.Load(); got != 0 {
		t.Fatalf("capability state %d", got)
	}
	// The next session is asked again, and answers.
	fixture := contextUsageFixture(t)
	d.usage = func(w http.ResponseWriter) { w.Write(fixture) }
	if w := getContextUsage(mux, h.key, ""); w.Code != 200 || len(d.calls()) != 2 {
		t.Fatalf("%d after %d calls", w.Code, len(d.calls()))
	}
}

func TestContextUsageRejectsAnotherSessionsAnswer(t *testing.T) {
	h, mux, d := contextUsageHarness(t)
	other := strings.ReplaceAll(string(contextUsageFixture(t)), contextUsageFixtureSession, "ses_other")
	d.usage = func(w http.ResponseWriter) { w.Write([]byte(other)) }
	if w := getContextUsage(mux, h.key, ""); w.Code != 502 || strings.Contains(w.Body.String(), "ses_other") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := h.p.contextUsage.Load(); got != 0 {
		t.Fatalf("capability state %d", got)
	}
	d.usage = func(w http.ResponseWriter) {
		w.Write([]byte(`{"data":{"sessionID":"` + contextUsageFixtureSession + `","window":{"measured":-1,"limit":1},"cache":{}}}`))
	}
	if w := getContextUsage(mux, h.key, ""); w.Code != 502 {
		t.Fatalf("negative: %d", w.Code)
	}
}

func TestContextUsageScope(t *testing.T) {
	h, mux, d := contextUsageHarness(t)
	if w := getContextUsage(mux, "v2~ses_unknown", ""); w.Code != 404 {
		t.Fatalf("unknown session: %d", w.Code)
	}
	// A session the import filter does not admit is not this browser's.
	h.s.mu.Lock()
	if h.s.imports.filters == nil {
		h.s.imports.filters = map[string]importFilter{}
	}
	h.s.imports.filters["workspace"] = importFilter{}
	h.s.mu.Unlock()
	if w := getContextUsage(mux, h.key, ""); w.Code != 404 {
		t.Fatalf("filtered session: %d", w.Code)
	}
	h.s.mu.Lock()
	delete(h.s.imports.filters, "workspace")
	h.s.health["v2"] = Health{Process: true}
	h.s.mu.Unlock()
	if w := getContextUsage(mux, h.key, ""); w.Code != 503 {
		t.Fatalf("offline: %d", w.Code)
	}
	// The workspace is no longer registered.
	h.s.mu.Lock()
	h.s.health["v2"] = Health{Process: true, API: true, Stream: true}
	project := h.s.projects["project"]
	project.Workspaces = nil
	h.s.projects["project"] = project
	h.s.mu.Unlock()
	if w := getContextUsage(mux, h.key, ""); w.Code != 404 {
		t.Fatalf("unregistered workspace: %d", w.Code)
	}
	if n := len(d.calls()); n != 0 {
		t.Fatalf("Native asked %d times outside the scope", n)
	}
}

func TestContextUsageFixtureMatchesSchema(t *testing.T) {
	var raw nativeContextUsage
	if err := json.Unmarshal(contextUsageFixture(t), &raw); err != nil {
		t.Fatal(err)
	}
	view, err := contextUsageFromNative(raw, contextUsageFixtureSession)
	if err != nil || len(view.Buckets) != 7 || view.Window.Limit <= 0 || view.Window.Measured <= 0 {
		t.Fatalf("%v %+v", err, view)
	}
	// Bucket ids outside the documented shape are dropped.
	raw.Data.Buckets = append(raw.Data.Buckets, contextUsageBucket{ID: "Not An Id", Tokens: 1}, contextUsageBucket{ID: "chat", Tokens: 9})
	view, _ = contextUsageFromNative(raw, contextUsageFixtureSession)
	if len(view.Buckets) != 7 {
		t.Fatalf("%+v", view.Buckets)
	}
}
