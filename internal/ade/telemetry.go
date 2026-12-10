package ade

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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
	"time"
)

// OpenTelemetry, stage 1 (experimental, off by default). Once an assistant
// message's usage is complete, it is sent as one GenAI inference span
// (semantic-conventions-genai v0.1.0) over OTLP/HTTP JSON (OTLP 1.12.0) to the
// endpoint the user sets. Nothing of the conversation is sent: no prompt,
// answer, tool input, title or path. Only messages completed after the
// export was turned on are sent, each once.

const (
	telemetryFile     = "telemetry.json"
	telemetryBatch    = 200
	telemetryIdle     = 15 * time.Second
	telemetryMaxDelay = 5 * time.Minute
	telemetryHeaders  = 8
)

var telemetryTimeout = 10 * time.Second

type telemetrySettings struct {
	Enabled  bool              `json:"enabled"`
	Endpoint string            `json:"endpoint"`
	Headers  map[string]string `json:"headers,omitempty"`
	// Since is when the export was last turned on (ms). Usage completed
	// before it is not sent.
	Since int64 `json:"since"`
}

type telemetry struct {
	root, version string
	db            *sql.DB
	client        *http.Client
	note          func(level, code string, e diagEvent)
	wake          chan struct{}

	saving     sync.Mutex // one settings change at a time
	mu         sync.Mutex
	settings   telemetrySettings
	exported   int64 // spans the receiver took since this Daemon started
	rejected   int64 // spans it refused or that were dropped
	lastExport int64
	lastError  string
	errorAt    int64
	retryAt    time.Time
	delay      time.Duration
}

func openTelemetry(root, version string, db *sql.DB, note func(level, code string, e diagEvent)) (*telemetry, error) {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS usage_export(
		session TEXT NOT NULL, message_id TEXT NOT NULL, exported INTEGER NOT NULL,
		accepted INTEGER NOT NULL DEFAULT 1, PRIMARY KEY(session, message_id))`); err != nil {
		return nil, err
	}
	t := &telemetry{
		root: root, version: version, db: db, note: note, wake: make(chan struct{}, 1),
		client: &http.Client{
			Timeout: telemetryTimeout,
			// A redirect could carry the headers to another place.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport:     &http.Transport{Proxy: http.ProxyFromEnvironment, MaxIdleConnsPerHost: 1, IdleConnTimeout: time.Minute},
		},
	}
	raw, err := os.ReadFile(filepath.Join(root, telemetryFile))
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		var settings telemetrySettings
		if err := json.Unmarshal(raw, &settings); err != nil {
			// Left off rather than refusing to start the Daemon.
			note("warn", "telemetry.settings", diagEvent{Message: "사용량 내보내기 설정을 읽지 못해 꺼 둡니다."})
		} else if _, err := normalizeTelemetry(settings); err == nil {
			t.settings = settings
		}
	}
	return t, nil
}

func (t *telemetry) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/telemetry", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, t.view()) })
	mux.HandleFunc("PUT /api/telemetry", t.update)
}

// view is what the settings screen shows. Header values never leave the
// Daemon; only their names do.
func (t *telemetry) view() obj {
	t.mu.Lock()
	defer t.mu.Unlock()
	names := []string{}
	for name := range t.settings.Headers {
		names = append(names, name)
	}
	slices.Sort(names)
	return obj{"enabled": t.settings.Enabled, "endpoint": t.settings.Endpoint, "headers": names, "since": t.settings.Since, "experimental": true}
}

type telemetryHeaderInput struct {
	Name  string  `json:"name"`
	Value *string `json:"value"` // absent: keep the stored value
}

func (t *telemetry) update(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled  bool                   `json:"enabled"`
		Endpoint string                 `json:"endpoint"`
		Headers  []telemetryHeaderInput `json:"headers"`
	}
	if !input(w, r, &in) {
		return
	}
	t.saving.Lock()
	defer t.saving.Unlock()
	t.mu.Lock()
	previous := t.settings
	t.mu.Unlock()
	next, err := normalizeTelemetry(telemetrySettings{Enabled: in.Enabled, Endpoint: strings.TrimSpace(in.Endpoint), Since: previous.Since})
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	// A stored value was entered for one collector. Sending it to another
	// host would hand that host the credential, so a changed origin needs
	// every value entered again.
	sameCollector := previous.Endpoint == next.Endpoint ||
		previous.Endpoint != "" && next.Endpoint != "" && urlOrigin(previous.Endpoint) == urlOrigin(next.Endpoint)
	next.Headers = map[string]string{}
	if len(in.Headers) > telemetryHeaders {
		http.Error(w, fmt.Sprintf("헤더는 %d개까지 지정할 수 있습니다.", telemetryHeaders), 400)
		return
	}
	for _, header := range in.Headers {
		name := http.CanonicalHeaderKey(strings.TrimSpace(header.Name))
		if _, dup := next.Headers[name]; dup {
			http.Error(w, "같은 헤더를 두 번 지정했습니다.", 400)
			return
		}
		switch {
		case header.Value != nil:
			next.Headers[name] = *header.Value
		case previous.Headers[name] != "" && sameCollector:
			next.Headers[name] = previous.Headers[name]
		case previous.Headers[name] != "":
			http.Error(w, "보낼 주소가 바뀌었습니다. 저장된 "+name+" 헤더의 값을 다시 입력하세요.", 400)
			return
		default:
			http.Error(w, name+" 헤더의 값을 입력하세요.", 400)
			return
		}
	}
	if next.Enabled && !previous.Enabled {
		next.Since = time.Now().UnixMilli()
	}
	normalized, err := normalizeTelemetry(next)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	raw, _ := json.Marshal(normalized)
	if err := writeDurable(filepath.Join(t.root, telemetryFile), raw); err != nil {
		http.Error(w, "설정을 저장하지 못했습니다.", 500)
		return
	}
	t.mu.Lock()
	t.settings = normalized
	t.retryAt, t.delay = time.Time{}, 0
	t.lastError, t.errorAt = "", 0
	t.mu.Unlock()
	t.poke()
	writeJSON(w, t.view())
}

var telemetryHeaderName = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]{1,64}$")

// Headers the Daemon sets itself or that would change how the request is sent.
var telemetryReservedHeaders = map[string]bool{
	"Host": true, "Content-Type": true, "Content-Length": true, "Content-Encoding": true, "Connection": true,
	"Transfer-Encoding": true, "Te": true, "Trailer": true, "Upgrade": true, "Keep-Alive": true,
	"Proxy-Connection": true, "Expect": true, "User-Agent": true,
}

// normalizeTelemetry checks settings and fills in the default path. The
// endpoint may not hold credentials or a query: the settings screen shows it
// (diagnostics do not), while header values are shown nowhere.
func normalizeTelemetry(settings telemetrySettings) (telemetrySettings, error) {
	if settings.Endpoint == "" {
		if settings.Enabled {
			return settings, errors.New("보낼 주소를 입력하세요.")
		}
	} else {
		if len(settings.Endpoint) > 2048 || strings.ContainsAny(settings.Endpoint, "?#") {
			return settings, errors.New("주소에는 쿼리나 # 부분을 넣을 수 없습니다. 인증 값은 헤더로 지정하세요.")
		}
		u, err := url.Parse(settings.Endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Opaque != "" {
			return settings, errors.New("http:// 또는 https://로 시작하는 주소를 입력하세요.")
		}
		if u.User != nil {
			return settings, errors.New("주소에 사용자 이름이나 비밀번호를 넣을 수 없습니다. 인증 값은 헤더로 지정하세요.")
		}
		if u.Path == "" || u.Path == "/" {
			u.Path = "/v1/traces"
		}
		settings.Endpoint = u.String()
	}
	for name, value := range settings.Headers {
		if !telemetryHeaderName.MatchString(name) {
			return settings, errors.New("헤더 이름에 쓸 수 없는 문자가 있습니다.")
		}
		if telemetryReservedHeaders[http.CanonicalHeaderKey(name)] {
			return settings, fmt.Errorf("%s 헤더는 지정할 수 없습니다.", name)
		}
		if value == "" || len(value) > 4096 || strings.IndexFunc(value, func(r rune) bool { return r < 0x20 && r != '\t' || r == 0x7f }) >= 0 {
			return settings, fmt.Errorf("%s 헤더의 값이 올바르지 않습니다.", name)
		}
	}
	return settings, nil
}

func (t *telemetry) poke() {
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

// status is the export's part of GET /api/diagnostics. It says whether an
// address and headers are set but not what they are: collector hosts and
// paths often name a tenant or an account, and diagnostics are shared.
// GET /api/telemetry is where the settings themselves are read.
func (t *telemetry) status(ctx context.Context) obj {
	t.mu.Lock()
	settings := t.settings
	view := obj{
		"enabled": settings.Enabled, "configured": settings.Endpoint != "", "headerCount": len(settings.Headers),
		"since": settings.Since, "experimental": true, "exported": t.exported, "rejected": t.rejected,
	}
	if t.lastExport > 0 {
		view["lastExportAt"] = t.lastExport
	}
	if t.lastError != "" {
		view["lastError"], view["lastErrorAt"] = t.lastError, t.errorAt
	}
	if !t.retryAt.IsZero() {
		view["retryAt"] = t.retryAt.UnixMilli()
	}
	t.mu.Unlock()
	if settings.Enabled {
		var pending int64
		if t.db.QueryRowContext(ctx, `SELECT count(*) FROM usage_ledger l WHERE `+telemetryPendingSQL, settings.Since).Scan(&pending) == nil {
			view["pending"] = pending
		}
	}
	return view
}

// Completed rows with usage, completed since the export was turned on and
// not sent yet.
const telemetryPendingSQL = `l.completed >= ? AND l.completed > 0
	AND (l.input+l.output+l.reasoning+l.cache_read+l.cache_write>0 OR l.cost>0)
	AND NOT EXISTS (SELECT 1 FROM usage_export e WHERE e.session=l.session AND e.message_id=l.message_id)`

// run sends what is pending until ctx ends. It holds no lock of the State.
func (t *telemetry) run(ctx context.Context) {
	for ctx.Err() == nil {
		wait := t.round(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.wake:
		case <-time.After(wait):
		}
	}
}

type telemetryRow struct {
	Session, Message, Parent, Native, Model    string
	Created, Completed                         int64
	Input, Output, Reasoning, CacheRead, Write int64
}

// round sends one batch and says how long to wait before the next.
func (t *telemetry) round(ctx context.Context) time.Duration {
	t.mu.Lock()
	settings, retryAt := t.settings, t.retryAt
	t.mu.Unlock()
	if !settings.Enabled || settings.Endpoint == "" {
		return time.Hour
	}
	if wait := time.Until(retryAt); wait > 0 {
		return wait
	}
	rows, err := t.pending(ctx, settings.Since)
	if err != nil || len(rows) == 0 {
		return telemetryIdle
	}
	spans := make([]otlpSpan, 0, len(rows))
	for _, row := range rows {
		spans = append(spans, usageSpan(row))
	}
	body, err := encodeTraces(t.version, spans)
	if err != nil {
		return telemetryIdle
	}
	outcome := t.send(ctx, settings, body)
	if ctx.Err() != nil {
		// The Daemon is stopping. What the collector already took, or
		// refused for good, is still recorded, so that it is not sent again
		// after the next start.
		if !outcome.retry {
			record, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			t.settle(record, rows, outcome)
			cancel()
		}
		return 0
	}
	if !t.settle(ctx, rows, outcome) {
		// Sending again at once would repeat the same batch.
		return telemetryIdle
	}
	if outcome.retry {
		t.mu.Lock()
		wait := t.retryAt.Sub(time.Now())
		t.mu.Unlock()
		return max(wait, 0)
	}
	if len(rows) == telemetryBatch {
		return 0
	}
	return telemetryIdle
}

func (t *telemetry) pending(ctx context.Context, since int64) ([]telemetryRow, error) {
	result, err := t.db.QueryContext(ctx, `SELECT l.session, l.message_id, l.parent_message, l.native, l.model, l.created, l.completed,
		l.input, l.output, l.reasoning, l.cache_read, l.cache_write FROM usage_ledger l WHERE `+telemetryPendingSQL+`
		ORDER BY l.completed, l.session, l.message_id LIMIT ?`, since, telemetryBatch)
	if err != nil {
		return nil, err
	}
	defer result.Close()
	rows := []telemetryRow{}
	for result.Next() {
		var row telemetryRow
		if err := result.Scan(&row.Session, &row.Message, &row.Parent, &row.Native, &row.Model, &row.Created, &row.Completed,
			&row.Input, &row.Output, &row.Reasoning, &row.CacheRead, &row.Write); err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, result.Err()
}

type telemetryOutcome struct {
	delivered bool  // the receiver answered 2xx
	rejected  int64 // spans it refused in a partial success
	retry     bool
	retryIn   time.Duration // from Retry-After, when given
	status    int
	problem   string // ez-code's words, never the receiver's
}

func (t *telemetry) send(ctx context.Context, settings telemetrySettings, body []byte) telemetryOutcome {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, settings.Endpoint, bytes.NewReader(body))
	if err != nil {
		return telemetryOutcome{problem: "보낼 주소가 올바르지 않습니다."}
	}
	for name, value := range settings.Headers {
		request.Header.Set(name, value)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "ez-code/"+t.version)
	response, err := t.client.Do(request)
	if err != nil {
		var timeout interface{ Timeout() bool }
		if errors.As(err, &timeout) && timeout.Timeout() {
			return telemetryOutcome{retry: true, problem: "수신기가 제한 시간 안에 답하지 않았습니다."}
		}
		return telemetryOutcome{retry: true, problem: "수신기에 연결하지 못했습니다."}
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	outcome := telemetryOutcome{status: response.StatusCode}
	switch code := response.StatusCode; {
	case code >= 200 && code < 300:
		outcome.delivered = true
		var answer otlpTraceResponse
		if json.Unmarshal(raw, &answer) == nil && answer.PartialSuccess != nil && answer.PartialSuccess.RejectedSpans > 0 {
			outcome.rejected = int64(answer.PartialSuccess.RejectedSpans)
			outcome.problem = fmt.Sprintf("수신기가 span %d개를 받지 않았습니다.", outcome.rejected)
		}
	case code == 408 || code == 429 || code == 502 || code == 503 || code == 504:
		outcome.retry = true
		outcome.retryIn = retryAfter(response.Header.Get("Retry-After"))
		outcome.problem = fmt.Sprintf("수신기가 잠시 받을 수 없다고 답했습니다 (HTTP %d).", code)
	case code >= 300 && code < 400:
		outcome.problem = fmt.Sprintf("수신기가 다른 주소로 보냈습니다 (HTTP %d). 리디렉션은 따르지 않습니다.", code)
	default:
		outcome.problem = fmt.Sprintf("수신기가 거절했습니다 (HTTP %d).", code)
	}
	return outcome
}

// retryAfter reads a Retry-After of seconds or an HTTP date.
func retryAfter(value string) time.Duration {
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && seconds >= 0 {
		return min(time.Duration(seconds)*time.Second, telemetryMaxDelay)
	}
	if at, err := http.ParseTime(value); err == nil {
		return min(max(time.Until(at), 0), telemetryMaxDelay)
	}
	return 0
}

// settle records the outcome of a batch. A batch the receiver took, or
// refused for good, is not sent again; one that may succeed later is. It
// reports false when that record could not be kept.
func (t *telemetry) settle(ctx context.Context, rows []telemetryRow, outcome telemetryOutcome) bool {
	now := time.Now()
	recorded := true
	if !outcome.retry {
		if err := t.markExported(ctx, rows, now.UnixMilli(), outcome.delivered); err != nil {
			recorded = false
			outcome.problem = "보낸 기록을 저장하지 못했습니다. 같은 span을 다시 보낼 수 있습니다."
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	previous := t.lastError
	switch {
	case outcome.delivered:
		t.exported += int64(len(rows)) - outcome.rejected
		t.rejected += outcome.rejected
		t.lastExport = now.UnixMilli()
		t.retryAt, t.delay = time.Time{}, 0
	case outcome.retry:
		t.delay = min(max(2*t.delay, time.Second), telemetryMaxDelay)
		t.retryAt = now.Add(max(t.delay, outcome.retryIn))
	default:
		t.rejected += int64(len(rows))
		t.retryAt, t.delay = time.Time{}, 0
	}
	if outcome.problem == "" {
		t.lastError, t.errorAt = "", 0
		return recorded
	}
	t.lastError, t.errorAt = outcome.problem, now.UnixMilli()
	// One event when the export starts failing or the reason changes, not
	// one a retry.
	if outcome.problem != previous {
		level := "warn"
		if !recorded || !outcome.retry && !outcome.delivered {
			level = "error"
		}
		t.note(level, "telemetry.export", diagEvent{Status: outcome.status, Message: "사용량 내보내기: " + outcome.problem})
	}
	return recorded
}

func (t *telemetry) markExported(ctx context.Context, rows []telemetryRow, at int64, delivered bool) error {
	accepted := 0
	if delivered {
		accepted = 1
	}
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, row := range rows {
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO usage_export(session, message_id, exported, accepted) VALUES(?,?,?,?)",
			row.Session, row.Message, at, accepted); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// usageSpan is the inference span of one assistant message. Its IDs are
// derived from the session and messages, so a span sent again carries the
// same IDs. The trace is the user's turn: every response to the same user
// message shares it, and a span for the whole turn can join it later.
func usageSpan(row telemetryRow) otlpSpan {
	providerID, model := splitModel(row.Model)
	turn := row.Parent
	if turn == "" {
		turn = row.Message
	}
	name := "chat"
	if model != "" {
		name += " " + model
	}
	attributes := []otlpAttribute{
		otlpString("gen_ai.operation.name", "chat"),
		otlpString("gen_ai.provider.name", genAIProvider(providerID)),
		// Conditionally required when streaming. Native asks the model for a
		// stream on every session response; the pinned binaries' fixture
		// model reports usage on that path only.
		otlpBool("gen_ai.request.stream", true),
	}
	if model != "" {
		attributes = append(attributes, otlpString("gen_ai.request.model", model))
	}
	if row.Native != "" {
		attributes = append(attributes, otlpString("gen_ai.conversation.id", row.Native))
	}
	input, output := genAITokens(row)
	attributes = append(attributes, otlpInt("gen_ai.usage.input_tokens", input), otlpInt("gen_ai.usage.output_tokens", output))
	if row.Reasoning > 0 {
		attributes = append(attributes, otlpInt("gen_ai.usage.reasoning.output_tokens", row.Reasoning))
	}
	if row.CacheRead > 0 {
		attributes = append(attributes, otlpInt("gen_ai.usage.cache_read.input_tokens", row.CacheRead))
	}
	if row.Write > 0 {
		attributes = append(attributes, otlpInt("gen_ai.usage.cache_write.input_tokens", row.Write))
	}
	return otlpSpan{
		TraceID: otlpID(16, "trace", row.Session, turn),
		SpanID:  otlpID(8, "span", row.Session, row.Message),
		Name:    name, Kind: otlpSpanKindClient,
		Start:      strconv.FormatInt(row.Created*int64(time.Millisecond), 10),
		End:        strconv.FormatInt(max(row.Completed, row.Created)*int64(time.Millisecond), 10),
		Attributes: attributes,
	}
}

// genAITokens converts Native's counts to the conventions' totals: input
// tokens include those read from or written to a cache, output tokens
// include reasoning. Native reports the five counts apart (ez-code's total
// is their sum).
func genAITokens(row telemetryRow) (input, output int64) {
	return row.Input + row.CacheRead + row.Write, row.Output + row.Reasoning
}
