package ade

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"log/slog"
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

type telemetryHarness struct {
	t      *testing.T
	db     *sql.DB
	tel    *telemetry
	events []diagEvent
	mu     sync.Mutex
}

func newTelemetryHarness(t *testing.T) *telemetryHarness {
	t.Helper()
	root := t.TempDir()
	db, _ := openUsageTestDB(t, filepath.Join(root, "projects.sqlite"))
	t.Cleanup(func() { db.Close() })
	h := &telemetryHarness{t: t, db: db}
	tel, err := openTelemetry(root, "0.8.0-test", db, func(level, code string, e diagEvent) {
		h.mu.Lock()
		e.Level, e.Code = level, code
		h.events = append(h.events, e)
		h.mu.Unlock()
		// As State.note does: the event is a line of the role log too.
		logEvent(e)
	})
	if err != nil {
		t.Fatal(err)
	}
	h.tel = tel
	return h
}

func (h *telemetryHarness) row(session, message, parent string, created, completed, input, output, reasoning, read, write int64) {
	h.t.Helper()
	_, err := h.db.Exec(`INSERT INTO usage_ledger(session,message_id,project,workspace,provider,native,model,created,completed,
		input,output,reasoning,cache_read,cache_write,parent_message) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		session, message, "proj", "ws", "provider-v2", "ses_native", "anthropic/claude-sonnet-4-5", created, completed,
		input, output, reasoning, read, write, parent)
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *telemetryHarness) enable(endpoint string, headers map[string]string, since int64) {
	h.t.Helper()
	settings, err := normalizeTelemetry(telemetrySettings{Enabled: true, Endpoint: endpoint, Headers: headers, Since: since})
	if err != nil {
		h.t.Fatal(err)
	}
	h.tel.mu.Lock()
	h.tel.settings = settings
	h.tel.mu.Unlock()
}

func (h *telemetryHarness) exported() []string {
	h.t.Helper()
	rows, err := h.db.Query("SELECT message_id || ':' || accepted FROM usage_export ORDER BY message_id")
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		rows.Scan(&s)
		out = append(out, s)
	}
	return out
}

// receiver is a local OTLP/HTTP endpoint that records what it was sent.
type receiver struct {
	mu       sync.Mutex
	requests []receivedRequest
	answer   func(w http.ResponseWriter, n int)
}

type receivedRequest struct {
	header http.Header
	body   otlpTraceRequest
	raw    []byte
}

func newReceiver(t *testing.T, answer func(w http.ResponseWriter, n int)) (*receiver, *httptest.Server) {
	rec := &receiver{answer: answer}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body otlpTraceRequest
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("the request is not OTLP JSON: %v", err)
		}
		rec.mu.Lock()
		rec.requests = append(rec.requests, receivedRequest{r.Header.Clone(), body, raw})
		n := len(rec.requests)
		rec.mu.Unlock()
		if r.URL.Path != "/v1/traces" || r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request %s %s %q", r.Method, r.URL.Path, r.Header.Get("Content-Type"))
		}
		if rec.answer != nil {
			rec.answer(w, n)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte("{}"))
	}))
	t.Cleanup(server.Close)
	return rec, server
}

// named are the spans whose name starts with prefix ("chat ", "invoke_agent",
// "execute_tool ").
func (r *receiver) named(prefix string) []otlpSpan {
	out := []otlpSpan{}
	for _, span := range r.spans() {
		if strings.HasPrefix(span.Name, prefix) {
			out = append(out, span)
		}
	}
	return out
}

func (r *receiver) spans() []otlpSpan {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []otlpSpan{}
	for _, request := range r.requests {
		for _, resource := range request.body.ResourceSpans {
			for _, scope := range resource.ScopeSpans {
				out = append(out, scope.Spans...)
			}
		}
	}
	return out
}

func TestUsageSpanFollowsTheGenAIConventions(t *testing.T) {
	row := telemetryRow{
		Session: "provider-v2~ses_1", Message: "msg_a", Parent: "msg_u", Native: "ses_1", Model: "anthropic/claude-sonnet-4-5",
		Created: 1_765_000_000_000, Completed: 1_765_000_004_500, Input: 400, Output: 280, Reasoning: 60, CacheRead: 800, Write: 11,
	}
	span := usageSpan(row)
	// A child of its turn's span, in the turn's trace.
	if span.Name != "chat claude-sonnet-4-5" || span.Kind != 3 || span.ParentSpanID != otlpID(8, "turn", "provider-v2~ses_1", "msg_u") || span.Status != nil {
		t.Fatalf("span %+v", span)
	}
	if span.Start != "1765000000000000000" || span.End != "1765000004500000000" {
		t.Fatalf("times %s %s", span.Start, span.End)
	}
	if len(span.TraceID) != 32 || len(span.SpanID) != 16 {
		t.Fatalf("ids %s %s", span.TraceID, span.SpanID)
	}
	// Every response to one user message is in the same trace; spans differ.
	other := row
	other.Message = "msg_b"
	if usageSpan(other).TraceID != span.TraceID || usageSpan(other).SpanID == span.SpanID {
		t.Fatal("responses to one user message are not one trace of distinct spans")
	}
	if usageSpan(row).SpanID != span.SpanID {
		t.Fatal("the IDs are not stable")
	}
	got := map[string]string{}
	for _, a := range span.Attributes {
		switch {
		case a.Value.String != nil:
			got[a.Key] = *a.Value.String
		case a.Value.Int != nil:
			got[a.Key] = "int:" + *a.Value.Int
		case a.Value.Bool != nil:
			got[a.Key] = fmt.Sprint("bool:", *a.Value.Bool)
		case a.Value.Double != nil:
			got[a.Key] = fmt.Sprintf("double:%.3f", *a.Value.Double)
		default:
			t.Fatalf("unexpected value type for %s", a.Key)
		}
	}
	want := map[string]string{
		"gen_ai.operation.name":                 "chat",
		"gen_ai.provider.name":                  "anthropic",
		"gen_ai.request.stream":                 "bool:true",
		"gen_ai.request.model":                  "claude-sonnet-4-5",
		"gen_ai.conversation.id":                "ses_1",
		"gen_ai.usage.input_tokens":             "int:1211",
		"gen_ai.usage.output_tokens":            "int:340",
		"gen_ai.usage.reasoning.output_tokens":  "int:60",
		"gen_ai.usage.cache_read.input_tokens":  "int:800",
		"gen_ai.usage.cache_write.input_tokens": "int:11",
		"ez_code.performance.tokens_per_second": "double:75.600",
		"ez_code.performance.timing_source":     "estimated",
	}
	if len(got) != len(want) {
		t.Fatalf("attributes %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %q, want %q (all: %v)", k, got[k], v, got)
		}
	}
	// Zero counts that are only recommended when non-zero are left out.
	plain := usageSpan(telemetryRow{Session: "s", Message: "m", Model: "openrouter/anthropic/claude", Created: 1, Completed: 2, Input: 5, Output: 7})
	keys := []string{}
	for _, a := range plain.Attributes {
		keys = append(keys, a.Key)
	}
	slices.Sort(keys)
	if strings.Join(keys, ",") != "gen_ai.operation.name,gen_ai.provider.name,gen_ai.request.model,gen_ai.request.stream,gen_ai.usage.input_tokens,gen_ai.usage.output_tokens" {
		t.Fatalf("keys %v", keys)
	}
	if plain.Name != "chat anthropic/claude" {
		t.Fatalf("the model was not split at its first slash: %q", plain.Name)
	}
}

func TestUsageSpanLivePerformanceAttributes(t *testing.T) {
	row := telemetryRow{
		Session: "provider-v2~ses_1", Message: "msg_live", Parent: "msg_u", Native: "ses_1", Model: "pics/PICS LLM",
		Created: 1_765_000_000_000, Completed: 1_765_000_005_000,
		FirstTokenAt: 1_765_000_000_600, FirstTextAt: 1_765_000_001_400, ToolMs: 1_400, TimingSource: "live",
		Input: 1000, Output: 240, Reasoning: 60,
	}
	span := usageSpan(row)
	got := map[string]string{}
	for _, a := range span.Attributes {
		switch {
		case a.Value.String != nil:
			got[a.Key] = *a.Value.String
		case a.Value.Int != nil:
			got[a.Key] = "int:" + *a.Value.Int
		case a.Value.Bool != nil:
			got[a.Key] = fmt.Sprint("bool:", *a.Value.Bool)
		case a.Value.Double != nil:
			got[a.Key] = fmt.Sprintf("double:%.3f", *a.Value.Double)
		}
	}
	// Pure gen duration: (5000 - 600) - 1400 = 3000ms -> 300 tok / 3s = 100.0 tok/s.
	for k, want := range map[string]string{
		"gen_ai.server.time_to_first_token":     "double:0.600",
		"ez_code.performance.ttfa_seconds":      "double:1.400",
		"ez_code.performance.tokens_per_second": "double:100.000",
		"ez_code.performance.timing_source":     "live",
		"ez_code.performance.tool_duration_ms":  "int:1400",
	} {
		if got[k] != want {
			t.Fatalf("%s = %q, want %q (all: %v)", k, got[k], want, got)
		}
	}
}

func TestGenAIProviderNames(t *testing.T) {
	for id, want := range map[string]string{
		"anthropic": "anthropic", "google": "gcp.gemini", "google-vertex-anthropic": "gcp.vertex_ai",
		"amazon-bedrock": "aws.bedrock", "xai": "x_ai", "moonshotai-cn": "moonshot_ai", "openrouter": "openrouter", "demo": "demo",
	} {
		if got := genAIProvider(id); got != want {
			t.Errorf("%s -> %s, want %s", id, got, want)
		}
	}
}

func TestEncodedTracesAreOTLPJSON(t *testing.T) {
	body, err := encodeTraces("0.8.0", []otlpSpan{usageSpan(telemetryRow{Session: "s", Message: "m", Model: "demo/demo", Created: 1, Completed: 2, Input: 3, Output: 4})})
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	resource := raw["resourceSpans"].([]any)[0].(map[string]any)
	attrs := resource["resource"].(map[string]any)["attributes"].([]any)
	if len(attrs) != 2 || attrs[0].(map[string]any)["key"] != "service.name" || attrs[0].(map[string]any)["value"].(map[string]any)["stringValue"] != "ez-code" {
		t.Fatalf("resource %v", attrs)
	}
	scope := resource["scopeSpans"].([]any)[0].(map[string]any)
	if scope["scope"].(map[string]any)["name"] != "ez-code" || scope["scope"].(map[string]any)["version"] != "0.8.0" {
		t.Fatalf("scope %v", scope["scope"])
	}
	span := scope["spans"].([]any)[0].(map[string]any)
	if span["kind"] != float64(3) || span["startTimeUnixNano"] != "1000000" {
		t.Fatalf("span %v", span)
	}
	for _, a := range span["attributes"].([]any) {
		entry := a.(map[string]any)
		if entry["key"] == "gen_ai.usage.input_tokens" && entry["value"].(map[string]any)["intValue"] != "3" {
			t.Fatalf("int64 not written as a decimal string: %v", entry)
		}
	}
}

func TestTelemetrySettingsAreChecked(t *testing.T) {
	ok := func(endpoint, want string) {
		t.Helper()
		got, err := normalizeTelemetry(telemetrySettings{Enabled: true, Endpoint: endpoint})
		if err != nil || got.Endpoint != want {
			t.Fatalf("%q -> %q %v, want %q", endpoint, got.Endpoint, err, want)
		}
	}
	ok("http://127.0.0.1:4318", "http://127.0.0.1:4318/v1/traces")
	ok("https://collector.example/", "https://collector.example/v1/traces")
	ok("https://collector.example/otlp/v1/traces", "https://collector.example/otlp/v1/traces")
	for _, bad := range []string{"", "collector:4318", "ftp://x/", "http://user:pw@x/", "http://x/v1/traces?key=1", "http://x/#a", "http:///v1/traces"} {
		if _, err := normalizeTelemetry(telemetrySettings{Enabled: true, Endpoint: bad}); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if _, err := normalizeTelemetry(telemetrySettings{}); err != nil {
		t.Fatalf("off without an endpoint: %v", err)
	}
	for name, value := range map[string]string{"Bad Name": "v", "Host": "x", "content-type": "x", "Authorization": "a\nb", "X-Empty": ""} {
		if _, err := normalizeTelemetry(telemetrySettings{Endpoint: "http://x", Headers: map[string]string{name: value}}); err == nil {
			t.Errorf("header %q: %q was accepted", name, value)
		}
	}
}

func TestTelemetrySettingsKeepHeaderValuesInside(t *testing.T) {
	h := newTelemetryHarness(t)
	mux := http.NewServeMux()
	h.tel.routes(mux)
	put := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("PUT", "/api/telemetry", strings.NewReader(body)))
		return w
	}
	const secret = "Bearer sk-telemetry-0123456789"
	w := put(`{"enabled":true,"endpoint":"http://127.0.0.1:4318","headers":[{"name":"authorization","value":"` + secret + `"}]}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), secret) || !strings.Contains(w.Body.String(), `"Authorization"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	file := filepath.Join(h.tel.root, telemetryFile)
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("settings file %v %v", info, err)
	}
	since := h.tel.view()["since"].(int64)
	if since == 0 {
		t.Fatal("turning the export on did not set since")
	}
	// The value is kept when only the name is sent again, and since stays.
	if w = put(`{"enabled":true,"endpoint":"http://127.0.0.1:4318/v1/traces","headers":[{"name":"Authorization"}]}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	h.tel.mu.Lock()
	kept, keptSince := h.tel.settings.Headers["Authorization"], h.tel.settings.Since
	h.tel.mu.Unlock()
	if kept != secret || keptSince != since {
		t.Fatalf("kept %q since %d", kept, keptSince)
	}
	// A new name needs a value.
	if w = put(`{"enabled":true,"endpoint":"http://127.0.0.1:4318","headers":[{"name":"X-Other"}]}`); w.Code != 400 {
		t.Fatalf("a header without a value was accepted: %d", w.Code)
	}
	// A stored value stays with the collector it was entered for: another
	// host, scheme or port needs it entered again, and nothing changes.
	for _, endpoint := range []string{"http://collector.invalid:4318", "https://127.0.0.1:4318", "http://127.0.0.1:4319", "http://127.0.0.1.evil.invalid:4318"} {
		if w = put(`{"enabled":true,"endpoint":"` + endpoint + `","headers":[{"name":"Authorization"}]}`); w.Code != 400 || !strings.Contains(w.Body.String(), "다시 입력") {
			t.Fatalf("%s kept the stored value: %d %s", endpoint, w.Code, w.Body)
		}
	}
	h.tel.mu.Lock()
	unchanged := h.tel.settings
	h.tel.mu.Unlock()
	if unchanged.Endpoint != "http://127.0.0.1:4318/v1/traces" || unchanged.Headers["Authorization"] != secret {
		t.Fatalf("a refused change was stored: %+v", unchanged)
	}
	// Another path on the same collector keeps it.
	if w = put(`{"enabled":true,"endpoint":"HTTP://127.0.0.1:4318/otlp/v1/traces","headers":[{"name":"Authorization"}]}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// With the value entered again the move is accepted.
	moved := "Bearer moved-0123"
	if w = put(`{"enabled":true,"endpoint":"http://collector.invalid:4318","headers":[{"name":"Authorization","value":"` + moved + `"}]}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	h.tel.mu.Lock()
	movedTo := h.tel.settings
	h.tel.mu.Unlock()
	if movedTo.Headers["Authorization"] != moved || movedTo.Endpoint != "http://collector.invalid:4318/v1/traces" {
		t.Fatalf("%+v", movedTo)
	}
	if w = put(`{"enabled":true,"endpoint":"http://127.0.0.1:4318","headers":[{"name":"Authorization","value":"` + secret + `"}]}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	status, _ := json.Marshal(h.tel.status(context.Background()))
	if strings.Contains(string(status), secret) {
		t.Fatal("the diagnostics status holds the header value")
	}
	// Nor the address or the header names: those are the settings', and
	// diagnostics are shared.
	if strings.Contains(string(status), "127.0.0.1") || strings.Contains(string(status), "Authorization") ||
		!strings.Contains(string(status), `"configured":true`) || !strings.Contains(string(status), `"headerCount":1`) {
		t.Fatalf("diagnostics status %s", status)
	}
	// Read again at the next start.
	again, err := openTelemetry(h.tel.root, "x", h.db, func(string, string, diagEvent) {})
	if err != nil || again.settings.Headers["Authorization"] != secret || !again.settings.Enabled {
		t.Fatalf("%+v %v", again.settings, err)
	}
	// Turned off and on again: only usage from then on is sent.
	put(`{"enabled":false,"endpoint":"http://127.0.0.1:4318","headers":[{"name":"Authorization"}]}`)
	time.Sleep(2 * time.Millisecond)
	put(`{"enabled":true,"endpoint":"http://127.0.0.1:4318","headers":[{"name":"Authorization"}]}`)
	if h.tel.view()["since"].(int64) <= since {
		t.Fatal("turning the export on again did not move since")
	}
}

// The scheme's default port, written or not, names the same collector: the
// stored value stays. Any other port is another collector.
func TestTelemetryDefaultPortIsTheSameCollector(t *testing.T) {
	h := newTelemetryHarness(t)
	mux := http.NewServeMux()
	h.tel.routes(mux)
	put := func(endpoint, header string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		body := `{"enabled":true,"endpoint":"` + endpoint + `","headers":[` + header + `]}`
		mux.ServeHTTP(w, httptest.NewRequest("PUT", "/api/telemetry", strings.NewReader(body)))
		return w
	}
	const secret = "Bearer sk-default-port-0123"
	for _, pair := range [][2]string{
		{"http://collector.invalid", "http://collector.invalid:80/v1/traces"},
		{"http://collector.invalid:80", "HTTP://Collector.Invalid/v1/traces"},
		{"https://collector.invalid", "https://collector.invalid:443"},
		{"https://collector.invalid:443/otlp", "https://collector.invalid/otlp/v1/traces"},
		{"http://[::1]", "http://[::1]:80"},
	} {
		if w := put(pair[0], `{"name":"Authorization","value":"`+secret+`"}`); w.Code != 200 {
			t.Fatalf("%s: %d %s", pair[0], w.Code, w.Body)
		}
		if w := put(pair[1], `{"name":"Authorization"}`); w.Code != 200 {
			t.Fatalf("%s -> %s asked for the value again: %d %s", pair[0], pair[1], w.Code, w.Body)
		}
		h.tel.mu.Lock()
		kept := h.tel.settings.Headers["Authorization"]
		h.tel.mu.Unlock()
		if kept != secret {
			t.Fatalf("%s -> %s: kept %q", pair[0], pair[1], kept)
		}
	}
	for _, pair := range [][2]string{
		{"http://collector.invalid", "http://collector.invalid:8080"},
		{"http://collector.invalid", "http://collector.invalid:443"},
		{"https://collector.invalid", "https://collector.invalid:80"},
		{"https://collector.invalid", "http://collector.invalid:443"},
	} {
		if w := put(pair[0], `{"name":"Authorization","value":"`+secret+`"}`); w.Code != 200 {
			t.Fatalf("%s: %d %s", pair[0], w.Code, w.Body)
		}
		if w := put(pair[1], `{"name":"Authorization"}`); w.Code != 400 || !strings.Contains(w.Body.String(), "다시 입력") {
			t.Fatalf("%s -> %s kept the stored value: %d %s", pair[0], pair[1], w.Code, w.Body)
		}
	}
}

func TestTelemetrySendsEachCompletedMessageOnceAfterItWasTurnedOn(t *testing.T) {
	h := newTelemetryHarness(t)
	rec, server := newReceiver(t, nil)
	since := int64(1_765_000_000_000)
	h.row("s1", "msg_before", "msg_u0", since-10_000, since-1, 10, 10, 0, 0, 0) // completed before
	h.row("s1", "msg_open", "msg_u1", since+1, 0, 10, 10, 0, 0, 0)              // not completed
	h.row("s1", "msg_zero", "msg_u1", since+1, since+2, 0, 0, 0, 0, 0)          // no usage
	h.row("s1", "msg_a", "msg_u1", since+1, since+5, 400, 280, 60, 800, 0)
	h.row("s2", "msg_b", "", since+2, since+6, 1, 2, 0, 0, 0)
	h.enable(server.URL, map[string]string{"Authorization": "Bearer x"}, since)
	if wait := h.tel.round(context.Background()); wait != telemetryIdle {
		t.Fatalf("wait %v", wait)
	}
	// Two responses; msg_b's turn has settled too, msg_a's waits for msg_open.
	spans := rec.named("chat ")
	if len(spans) != 2 || len(rec.named("invoke_agent")) != 1 {
		t.Fatalf("%d chat spans of %d", len(spans), len(rec.spans()))
	}
	if got := h.exported(); !slices.Equal(got, []string{"msg_a:1", "msg_b:1"}) {
		t.Fatalf("exported %v", got)
	}
	if rec.requests[0].header.Get("Authorization") != "Bearer x" || !strings.HasPrefix(rec.requests[0].header.Get("User-Agent"), "ez-code/") {
		t.Fatalf("headers %v", rec.requests[0].header)
	}
	// Nothing is sent twice; a message completed later is.
	h.tel.round(context.Background())
	if len(rec.spans()) != 3 {
		t.Fatal("a message was sent again")
	}
	if _, err := h.db.Exec("UPDATE usage_ledger SET completed=? WHERE message_id='msg_open'", since+9); err != nil {
		t.Fatal(err)
	}
	h.tel.round(context.Background())
	if len(rec.named("chat ")) != 3 || len(rec.named("invoke_agent")) != 2 {
		t.Fatalf("%d spans after the message completed", len(rec.spans()))
	}
	status := h.tel.status(context.Background())
	if status["exported"] != int64(5) || status["pending"] != int64(0) || status["lastExportAt"] == nil {
		t.Fatalf("status %v", status)
	}
}

func TestTelemetryRetriesOnlyWhatMaySucceedLater(t *testing.T) {
	h := newTelemetryHarness(t)
	answers := []func(w http.ResponseWriter){
		func(w http.ResponseWriter) { w.Header().Set("Retry-After", "7"); w.WriteHeader(503) },
		func(w http.ResponseWriter) {
			w.Write([]byte(`{"partialSuccess":{"rejectedSpans":"1","errorMessage":"one span was bad: msg_a"}}`))
		},
		func(w http.ResponseWriter) {
			w.WriteHeader(400)
			w.Write([]byte("bad data about sk-should-not-appear"))
		},
	}
	_, server := newReceiver(t, func(w http.ResponseWriter, n int) { answers[min(n, len(answers))-1](w) })
	h.row("s1", "msg_a", "", 10, 20, 1, 1, 0, 0, 0)
	h.row("s1", "msg_b", "", 11, 21, 1, 1, 0, 0, 0)
	h.enable(server.URL, nil, 0)

	// 503 with Retry-After: kept for later, after at least that long.
	before := time.Now()
	wait := h.tel.round(context.Background())
	if len(h.exported()) != 0 || wait < 6*time.Second || wait > 8*time.Second {
		t.Fatalf("after 503: exported %v, wait %v", h.exported(), wait)
	}
	if h.tel.round(context.Background()) <= 0 || len(h.exported()) != 0 {
		t.Fatal("sent again before the receiver's Retry-After")
	}
	h.tel.mu.Lock()
	h.tel.retryAt = before
	h.tel.mu.Unlock()
	// A partial success is not sent again; the refused span is counted.
	// The batch held two responses and their two turns.
	h.tel.round(context.Background())
	if got := h.exported(); len(got) != 2 {
		t.Fatalf("after a partial success: %v", got)
	}
	status := h.tel.status(context.Background())
	if status["exported"] != int64(3) || status["rejected"] != int64(1) || status["pending"] != int64(0) {
		t.Fatalf("status %v", status)
	}
	// A 400 is not retried: the batch is dropped and said so.
	h.row("s1", "msg_c", "", 12, 22, 1, 1, 0, 0, 0)
	h.tel.round(context.Background())
	if got := h.exported(); !slices.Contains(got, "msg_c:0") {
		t.Fatalf("after 400: %v", got)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	last := h.events[len(h.events)-1]
	if last.Code != "telemetry.export" || last.Status != 400 || last.Level != "error" {
		t.Fatalf("events %+v", h.events)
	}
	for _, e := range h.events {
		if strings.Contains(e.Message, "sk-should-not-appear") || strings.Contains(e.Message, "msg_a") {
			t.Fatalf("the receiver's text reached an event: %q", e.Message)
		}
	}
}

func TestTelemetryDoesNotFollowRedirects(t *testing.T) {
	var reached sync.Mutex
	hits := 0
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Lock()
		hits++
		reached.Unlock()
	}))
	defer elsewhere.Close()
	h := newTelemetryHarness(t)
	_, server := newReceiver(t, func(w http.ResponseWriter, _ int) {
		w.Header().Set("Location", elsewhere.URL+"/v1/traces")
		w.WriteHeader(http.StatusTemporaryRedirect)
	})
	h.row("s1", "msg_a", "", 10, 20, 1, 1, 0, 0, 0)
	h.enable(server.URL, map[string]string{"Authorization": "Bearer x"}, 0)
	h.tel.round(context.Background())
	reached.Lock()
	defer reached.Unlock()
	if hits != 0 {
		t.Fatal("the headers followed a redirect")
	}
	if got := h.exported(); !slices.Equal(got, []string{"msg_a:0"}) {
		t.Fatalf("exported %v", got)
	}
}

func TestTelemetryStopsWithTheDaemon(t *testing.T) {
	h := newTelemetryHarness(t)
	release := make(chan struct{})
	_, server := newReceiver(t, func(w http.ResponseWriter, _ int) { <-release })
	defer close(release)
	h.row("s1", "msg_a", "", 10, 20, 1, 1, 0, 0, 0)
	h.enable(server.URL, nil, 0)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.tel.run(ctx); close(done) }()
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the exporter kept the Daemon from stopping")
	}
	if len(h.exported()) != 0 {
		t.Fatal("a request ended by the Daemon's stop was counted as sent")
	}
}

func TestTelemetryDownReceiverIsReportedNotLogged(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { log.SetOutput(os.Stderr); slog.SetDefault(previous) })
	h := newTelemetryHarness(t)
	server := httptest.NewServer(http.NotFoundHandler())
	endpoint := server.URL
	server.Close() // nothing listens there now
	h.row("s1", "msg_a", "", 10, 20, 1, 1, 0, 0, 0)
	h.enable(endpoint, map[string]string{"Authorization": "Bearer sk-down-0123456789"}, 0)
	wait := h.tel.round(context.Background())
	if wait <= 0 || len(h.exported()) != 0 {
		t.Fatalf("wait %v exported %v", wait, h.exported())
	}
	status := h.tel.status(context.Background())
	// The response and its turn are owed.
	if status["lastError"] == nil || status["retryAt"] == nil || status["pending"] != int64(2) {
		t.Fatalf("status %v", status)
	}
	// The failure is reported in ez-code's words, where a header value or
	// the address would show if it leaked: the event, its log line and the
	// diagnostics status.
	h.mu.Lock()
	events, _ := json.Marshal(h.events)
	h.mu.Unlock()
	rendered, _ := json.Marshal(status)
	if !strings.Contains(logs.String(), `"event":"telemetry.export"`) || len(h.events) != 1 {
		t.Fatalf("the failure was not an event: %s %s", events, logs.String())
	}
	for _, text := range []string{logs.String(), string(events), string(rendered)} {
		if strings.Contains(text, "sk-down") || strings.Contains(text, "127.0.0.1") {
			t.Fatalf("a header value or the address leaked: %s", text)
		}
	}
}

func TestUsageRowsNameTheTurnTheyAnswer(t *testing.T) {
	assistant := func(id string) obj {
		return obj{"id": id, "type": "assistant", "time": obj{"created": 1.0, "completed": 2.0}, "tokens": obj{"input": 1.0, "output": 1.0}}
	}
	items := []obj{assistant("msg_a0"), {"id": "msg_u1", "type": "user"}, assistant("msg_a1"), assistant("msg_a2"), {"id": "msg_u2", "type": "user"}, assistant("msg_a3")}
	parents := []string{}
	for _, record := range nativeUsageRecords(items) {
		parents = append(parents, record.Message+"<"+record.Parent)
	}
	if strings.Join(parents, ",") != "msg_a0<,msg_a1<msg_u1,msg_a2<msg_u1,msg_a3<msg_u2" {
		t.Fatalf("parents %v", parents)
	}
	// A later read whose page starts after the user message keeps the turn.
	db, ledger := openUsageTestDB(t, filepath.Join(t.TempDir(), "r.sqlite"))
	defer db.Close()
	row := Session{Key: "p~ses", Provider: "p", Native: "ses", Project: "proj", Workspace: "ws"}
	if err := ledger.save(context.Background(), row, nil, nativeUsageRecords(items)); err != nil {
		t.Fatal(err)
	}
	if err := ledger.save(context.Background(), row, nil, nativeUsageRecords([]obj{assistant("msg_a1")})); err != nil {
		t.Fatal(err)
	}
	var parent string
	if err := db.QueryRow("SELECT parent_message FROM usage_ledger WHERE message_id='msg_a1'").Scan(&parent); err != nil || parent != "msg_u1" {
		t.Fatalf("parent %q %v", parent, err)
	}
}

func TestTelemetryDoesNotRepeatABatchItCouldNotRecord(t *testing.T) {
	h := newTelemetryHarness(t)
	rec, server := newReceiver(t, nil)
	since := int64(1_765_000_000_000)
	for i := range telemetryBatch {
		h.row("s1", fmt.Sprintf("msg_%03d", i), "msg_u", since+int64(i), since+int64(i)+1, 10, 10, 0, 0, 0)
	}
	h.enable(server.URL, nil, since)
	if _, err := h.db.Exec(`CREATE TRIGGER refuse_export BEFORE INSERT ON usage_export BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	// A full batch would normally go straight on to the next one.
	if wait := h.tel.round(context.Background()); wait != telemetryIdle {
		t.Fatalf("waited %v after a batch that was not recorded", wait)
	}
	if len(rec.requests) != 1 {
		t.Fatalf("%d requests", len(rec.requests))
	}
	status := h.tel.status(context.Background())
	if !strings.Contains(fmt.Sprint(status["lastError"]), "저장하지 못했습니다") {
		t.Fatalf("%v", status)
	}
	h.mu.Lock()
	events := slices.Clone(h.events)
	h.mu.Unlock()
	if len(events) != 1 || events[0].Level != "error" || strings.Contains(events[0].Message, "disk full") {
		t.Fatalf("%+v", events)
	}
	// The same failure again is not a new event.
	h.tel.round(context.Background())
	h.mu.Lock()
	again := len(h.events)
	h.mu.Unlock()
	if again != 1 {
		t.Fatalf("%d events for one reason", again)
	}
	// Once the record can be kept the batch is not sent a third time; the
	// turn they answer follows on its own.
	if _, err := h.db.Exec(`DROP TRIGGER refuse_export`); err != nil {
		t.Fatal(err)
	}
	h.tel.round(context.Background())
	h.tel.round(context.Background())
	h.tel.round(context.Background())
	if n := len(rec.requests); n != 4 || len(h.exported()) != telemetryBatch || len(rec.named("chat ")) != 3*telemetryBatch ||
		len(rec.named("invoke_agent")) != 1 {
		t.Fatalf("%d requests, %d recorded", n, len(h.exported()))
	}
}

// Values stored while no address is set stay while there is still none, and
// must be entered again once an address is given.
func TestTelemetryHeaderValuesWithoutAnAddress(t *testing.T) {
	h := newTelemetryHarness(t)
	mux := http.NewServeMux()
	h.tel.routes(mux)
	put := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("PUT", "/api/telemetry", strings.NewReader(body)))
		return w
	}
	if w := put(`{"enabled":false,"endpoint":"","headers":[{"name":"Authorization","value":"Bearer kept"}]}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := put(`{"enabled":false,"endpoint":"","headers":[{"name":"Authorization"}]}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	h.tel.mu.Lock()
	kept := h.tel.settings.Headers["Authorization"]
	h.tel.mu.Unlock()
	if kept != "Bearer kept" {
		t.Fatalf("kept %q", kept)
	}
	if w := put(`{"enabled":true,"endpoint":"http://127.0.0.1:4318","headers":[{"name":"Authorization"}]}`); w.Code != 400 || !strings.Contains(w.Body.String(), "다시 입력") {
		t.Fatalf("a value stored without an address went to one: %d %s", w.Code, w.Body)
	}
}

type telemetryTrip func(*http.Request) (*http.Response, error)

func (f telemetryTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A batch the collector took is recorded even when the Daemon starts
// stopping as the answer arrives, so the next start does not send it again.
func TestTelemetryRecordsWhatWasTakenWhileStopping(t *testing.T) {
	h := newTelemetryHarness(t)
	rec, server := newReceiver(t, nil)
	since := int64(1_765_000_000_000)
	h.row("s1", "msg_a", "msg_u", since+1, since+2, 10, 10, 0, 0, 0)
	h.enable(server.URL, nil, since)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	base := h.tel.client.Transport
	h.tel.client.Transport = telemetryTrip(func(r *http.Request) (*http.Response, error) {
		response, err := base.RoundTrip(r)
		cancel()
		return response, err
	})
	h.tel.round(ctx)
	if got := h.exported(); len(rec.requests) != 1 || len(got) != 1 || got[0] != "msg_a:1" {
		t.Fatalf("%d requests, recorded %v", len(rec.requests), got)
	}
}
