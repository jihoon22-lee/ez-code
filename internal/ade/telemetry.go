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

// OpenTelemetry (experimental, off by default), over OTLP/HTTP JSON
// (OTLP 1.12.0) to the endpoint the user sets, following
// semantic-conventions-genai v0.1.0. Three kinds of span:
//
//   - invoke_agent (INTERNAL): one per user turn, the root of its trace. It is
//     sent once the turn has settled: every ledger row of the turn is
//     completed, or the Daemon knows its session has no run in flight (a
//     response Native will not finish), and none completed in the last
//     telemetrySettle.
//   - chat {model} (CLIENT): one per assistant message with usage, sent once
//     its usage is complete (stage 1), a child of its turn's span.
//   - execute_tool {tool} (INTERNAL): one per tool call the execution tracker
//     saw end, a child of the turn span, sent once its turn has been sent.
//
// Nothing of the conversation is sent: no prompt, answer, tool input or
// output, title or path. Only what completed after the export was turned on
// is sent, each span once (also across restarts).

const (
	telemetryFile     = "telemetry.json"
	telemetryBatch    = 200
	telemetryIdle     = 15 * time.Second
	telemetryMaxDelay = 5 * time.Minute
	telemetryHeaders  = 8
	// Tool calls waiting for their turn longer than this are dropped.
	telemetryToolKeep = 7 * 24 * time.Hour
	// At most this many queued tool calls are looked at in one round.
	telemetryToolScan = 5000
)

var telemetryTimeout = 10 * time.Second

// telemetrySettle is how long a turn must go without a newly completed
// response before its span is sent (a variable for tests).
var telemetrySettle = 30 * time.Second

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
	// idle, when set, reports which sessions the Daemon knows to have no run
	// in flight (State.knownIdle); nil knows none. It takes State.mu, so it is
	// called with no lock of the exporter held and no query open.
	idle func(sessions []string) map[string]bool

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
	// idleSince is when this process first saw, without a break, the session
	// of a turn with an open response idle (session and turn -> ms).
	idleSince map[[2]string]int64
}

func openTelemetry(root, version string, db *sql.DB, note func(level, code string, e diagEvent)) (*telemetry, error) {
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

// wants reports whether the export may send a response completed at
// completed (0 while it runs): the export is on and the response completes
// after it was turned on. Reads find the turn of such a response before
// storing it (see usageParents). A nil exporter wants none.
func (t *telemetry) wants(completed int64) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.settings.Enabled && t.settings.Endpoint != "" && (completed == 0 || completed >= t.settings.Since)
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
		if pending, err := t.owed(ctx, settings.Since); err == nil {
			view["pending"] = pending
		}
	}
	return view
}

// owed counts the spans still to be sent: completed responses (chat), turns
// whose responses have all completed or whose open ones no longer hold them
// (see released), including those still settling, and tool calls whose turn
// is sent or owed.
func (t *telemetry) owed(ctx context.Context, since int64) (int64, error) {
	var chats int64
	if err := t.db.QueryRowContext(ctx, `SELECT count(*) FROM usage_ledger l WHERE `+telemetryPendingSQL, since).Scan(&chats); err != nil {
		return 0, err
	}
	turns, err := t.turnsOwed(ctx, since)
	if err != nil {
		return 0, err
	}
	released := t.released(turns, time.Now(), false)
	complete := map[[2]string]bool{}
	for _, turn := range turns {
		key := [2]string{turn.Session, turn.Turn}
		if _, ok := released[key]; turn.complete || ok {
			complete[key] = true
		}
	}
	tools, err := t.toolsOwed(ctx, since)
	if err != nil {
		return 0, err
	}
	owed := chats + int64(len(complete))
	for _, tool := range tools {
		if tool.turnSent || complete[[2]string{tool.Session, tool.Turn}] {
			owed++
		}
	}
	return owed, nil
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
	FirstTokenAt, FirstTextAt, ToolMs          int64
	TimingSource                               string
	Input, Output, Reasoning, CacheRead, Write int64
}

// telemetryTurn is a user turn of a session: the ledger rows answering one
// user message (or a row whose user message is unknown, alone).
type telemetryTurn struct {
	Session, Turn, Native, Agent string
	Created, Completed           int64 // earliest created, latest completed
	complete                     bool  // every row of the turn is completed
}

// telemetryTool is a tool call that ended while the export was on.
type telemetryTool struct {
	Session, Call, Turn, Name, Status string
	Started, Ended                    int64
	turnSent                          bool // its turn's span was sent
}

// telemetryWork is one batch: at most telemetryBatch spans in all.
type telemetryWork struct {
	chats []telemetryRow
	turns []telemetryTurn
	tools []telemetryTool
	full  bool // more was waiting than fit
}

func (w telemetryWork) size() int { return len(w.chats) + len(w.turns) + len(w.tools) }

func (w telemetryWork) spans() []otlpSpan {
	spans := make([]otlpSpan, 0, w.size())
	for _, turn := range w.turns {
		spans = append(spans, turnSpan(turn))
	}
	for _, row := range w.chats {
		spans = append(spans, usageSpan(row))
	}
	for _, tool := range w.tools {
		spans = append(spans, toolSpan(tool))
	}
	return spans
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
	work, next, err := t.collect(ctx, settings.Since, time.Now())
	if err != nil {
		return telemetryIdle
	}
	if work.size() == 0 {
		return next
	}
	body, err := encodeTraces(t.version, work.spans())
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
			t.settle(record, work, outcome)
			cancel()
		}
		return 0
	}
	if !t.settle(ctx, work, outcome) {
		// Sending again at once would repeat the same batch.
		return telemetryIdle
	}
	if outcome.retry {
		t.mu.Lock()
		wait := time.Until(t.retryAt)
		t.mu.Unlock()
		return max(wait, 0)
	}
	if work.full {
		return 0
	}
	return next
}

// collect gathers the next batch: completed responses first, then settled
// turns, then the tool calls of turns that are sent or in this batch. next
// is how long until a turn that is still settling may be sent (at most
// telemetryIdle).
func (t *telemetry) collect(ctx context.Context, since int64, now time.Time) (telemetryWork, time.Duration, error) {
	var work telemetryWork
	next := telemetryIdle
	chats, err := t.pending(ctx, since)
	if err != nil {
		return work, next, err
	}
	work.chats = chats
	work.full = len(chats) == telemetryBatch
	room := telemetryBatch - len(chats)
	turns, err := t.turnsOwed(ctx, since)
	if err != nil {
		return work, next, err
	}
	released := t.released(turns, now, true)
	cutoff := now.Add(-telemetrySettle).UnixMilli()
	batched := map[[2]string]bool{}
	for _, turn := range turns {
		settled := turn.Completed
		if !turn.complete {
			idle, ok := released[[2]string{turn.Session, turn.Turn}]
			if !ok {
				continue
			}
			settled = max(settled, idle)
		}
		if settled > cutoff {
			// A millisecond past the boundary, so that the turn has settled
			// when the wait ends.
			next = min(next, time.Duration(settled-cutoff+1)*time.Millisecond)
			continue
		}
		if room == 0 {
			work.full = true
			continue
		}
		work.turns = append(work.turns, turn)
		batched[[2]string{turn.Session, turn.Turn}] = true
		room--
	}
	tools, err := t.toolsOwed(ctx, since)
	if err != nil {
		return work, next, err
	}
	for _, tool := range tools {
		if !tool.turnSent && !batched[[2]string{tool.Session, tool.Turn}] {
			continue
		}
		if room == 0 {
			work.full = true
			break
		}
		work.tools = append(work.tools, tool)
		room--
	}
	return work, next, nil
}

// telemetryTurnOf is the turn a ledger row (alias a) belongs to: the user
// message it answers, or the row itself when that is not known. usageSpan
// derives the trace the same way.
func telemetryTurnOf(a string) string {
	return "CASE WHEN " + a + ".parent_message<>'' THEN " + a + ".parent_message ELSE " + a + ".message_id END"
}

// turnsOwed lists the turns with a response owed or sent since the export was
// turned on (the stage-1 predicate) whose span was not sent, oldest last
// completion first. Times, session and agent are those of the completed rows
// (all of them once the turn is complete); an open row only makes the turn
// incomplete.
func (t *telemetry) turnsOwed(ctx context.Context, since int64) ([]telemetryTurn, error) {
	done := func(column string) string { return "CASE WHEN r.completed>0 THEN r." + column + " END" }
	result, err := t.db.QueryContext(ctx, `WITH owed AS (
		SELECT DISTINCT l.session AS session, `+telemetryTurnOf("l")+` AS turn FROM usage_ledger l
		WHERE l.completed >= ? AND l.completed > 0 AND (l.input+l.output+l.reasoning+l.cache_read+l.cache_write>0 OR l.cost>0)
		AND NOT EXISTS (SELECT 1 FROM usage_turn_export x WHERE x.session=l.session AND x.turn=`+telemetryTurnOf("l")+`))
	SELECT o.session, o.turn, coalesce(max(`+done("native")+`), ''),
		CASE WHEN min(`+done("agent")+`)=max(`+done("agent")+`) THEN min(`+done("agent")+`) ELSE '' END,
		min(`+done("created")+`), max(r.completed), min(r.completed)
	FROM owed o JOIN usage_ledger r ON r.session=o.session AND `+telemetryTurnOf("r")+`=o.turn
	GROUP BY o.session, o.turn ORDER BY max(r.completed), o.session, o.turn`, since)
	if err != nil {
		return nil, err
	}
	defer result.Close()
	turns := []telemetryTurn{}
	for result.Next() {
		var turn telemetryTurn
		var earliest int64
		if err := result.Scan(&turn.Session, &turn.Turn, &turn.Native, &turn.Agent, &turn.Created, &turn.Completed, &earliest); err != nil {
			return nil, err
		}
		turn.complete = earliest > 0
		turns = append(turns, turn)
	}
	return turns, result.Err()
}

// released lists the turns whose open responses no longer hold them back,
// with when their settling may start. A response Native never finishes (its
// process ended mid-answer) stays open in the ledger; once the Daemon knows
// the session has no run in flight, the turn settles from the later of its
// last completed response and when this process first saw the session idle,
// so that a response the ledger has yet to read as completed is not cut off.
// A session the Daemon no longer has (deleted, its Project unregistered) is
// known once its Provider is reconciled without it or removed. Without that
// knowledge (Provider down or not reconciled since it or the Daemon started,
// a run in flight) the turn waits. remember keeps the first sightings
// (collect); owed only looks.
func (t *telemetry) released(turns []telemetryTurn, now time.Time, remember bool) map[[2]string]int64 {
	open := map[[2]string]bool{}
	asked := map[string]bool{}
	var sessions []string
	for _, turn := range turns {
		if turn.complete {
			continue
		}
		if !asked[turn.Session] {
			asked[turn.Session] = true
			sessions = append(sessions, turn.Session)
		}
		open[[2]string{turn.Session, turn.Turn}] = true
	}
	idle := map[string]bool{}
	if len(sessions) > 0 && t.idle != nil {
		// No lock of the exporter is held: this takes State.mu.
		idle = t.idle(sessions)
	}
	released := map[[2]string]int64{}
	t.mu.Lock()
	defer t.mu.Unlock()
	seen := map[[2]string]int64{}
	for key := range open {
		if !idle[key[0]] {
			continue
		}
		at := t.idleSince[key]
		if at == 0 {
			at = now.UnixMilli()
		}
		released[key], seen[key] = at, at
	}
	if remember {
		// A turn seen not idle, or no longer open, starts over.
		t.idleSince = seen
	}
	return released
}

// toolsOwed lists queued tool calls that ended since the export was turned
// on, whose response is in the ledger (which names their turn) and whose
// turn is sent or has completed with a response owed. Tool calls of a turn
// that is still running wait.
func (t *telemetry) toolsOwed(ctx context.Context, since int64) ([]telemetryTool, error) {
	turn := telemetryTurnOf("l")
	result, err := t.db.QueryContext(ctx, `SELECT q.session, q.call_id, `+turn+`, q.name, q.status, q.started, q.ended,
		EXISTS (SELECT 1 FROM usage_turn_export x WHERE x.session=q.session AND x.turn=`+turn+`)
	FROM usage_tool_export q JOIN usage_ledger l ON l.session=q.session AND l.message_id=q.message_id
	WHERE q.exported=0 AND q.ended >= ?
	ORDER BY q.ended, q.session, q.call_id LIMIT ?`, since, telemetryToolScan)
	if err != nil {
		return nil, err
	}
	defer result.Close()
	tools := []telemetryTool{}
	for result.Next() {
		var tool telemetryTool
		if err := result.Scan(&tool.Session, &tool.Call, &tool.Turn, &tool.Name, &tool.Status, &tool.Started, &tool.Ended, &tool.turnSent); err != nil {
			return nil, err
		}
		tools = append(tools, tool)
	}
	return tools, result.Err()
}

var (
	// A tool name or call ID as Native gives it: printable ASCII, no spaces.
	telemetryToolName = regexp.MustCompile(`^[!-~]{1,128}$`)
	telemetryToolCall = regexp.MustCompile(`^[!-~]{1,256}$`)
	// An agent name low in cardinality: a short identifier.
	telemetryAgentName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// queueTools records the tool calls of changed execution trackers that ended
// while the export is on, so they are sent once their turn is: a tracker
// keeps only its newest items and is not kept as history. A call ended
// before the export was turned on, still running, or without a name or call
// ID is not queued. Only names, IDs, outcome and times are kept.
func (t *telemetry) queueTools(ctx context.Context, changes map[string][]ExecutionItem) {
	if t == nil || len(changes) == 0 {
		return
	}
	t.mu.Lock()
	settings := t.settings
	t.mu.Unlock()
	if !settings.Enabled || settings.Endpoint == "" {
		return
	}
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer tx.Rollback()
	queued := false
	for session, items := range changes {
		for _, item := range items {
			if item.Kind != "tool" || !executionTerminal(item.Status) || item.Observed < settings.Since || item.Observed <= 0 ||
				!telemetryToolName.MatchString(item.Title) || !telemetryToolCall.MatchString(item.Part) ||
				item.Message == "" || item.ID != "tool:"+item.Message+":"+item.Part {
				continue
			}
			started := item.Started
			if started <= 0 || started > item.Observed {
				started = item.Observed
			}
			// A call still queued takes the latest outcome; a sent one is left.
			result, err := tx.ExecContext(ctx, `INSERT INTO usage_tool_export(session,call_id,message_id,name,status,started,ended)
				VALUES(?,?,?,?,?,?,?) ON CONFLICT(session,call_id) DO UPDATE SET message_id=excluded.message_id,name=excluded.name,
				status=excluded.status,started=excluded.started,ended=excluded.ended
				WHERE usage_tool_export.exported=0 AND (usage_tool_export.status<>excluded.status OR usage_tool_export.name<>excluded.name
				OR usage_tool_export.started<>excluded.started OR usage_tool_export.ended<>excluded.ended OR usage_tool_export.message_id<>excluded.message_id)`,
				session, item.Part, item.Message, item.Title, item.Status, started, item.Observed)
			if err != nil {
				return
			}
			if n, _ := result.RowsAffected(); n > 0 {
				queued = true
			}
		}
	}
	// Calls whose response never reached the ledger are not kept for ever.
	if _, err := tx.ExecContext(ctx, "DELETE FROM usage_tool_export WHERE exported=0 AND ended < ?", time.Now().Add(-telemetryToolKeep).UnixMilli()); err != nil {
		return
	}
	if tx.Commit() == nil && queued {
		t.poke()
	}
}

func (t *telemetry) pending(ctx context.Context, since int64) ([]telemetryRow, error) {
	result, err := t.db.QueryContext(ctx, `SELECT l.session, l.message_id, l.parent_message, l.native, l.model, l.created, l.completed,
		l.first_token_at, l.first_text_at, l.tool_ms, l.timing_source,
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
			&row.FirstTokenAt, &row.FirstTextAt, &row.ToolMs, &row.TimingSource,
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
func (t *telemetry) settle(ctx context.Context, work telemetryWork, outcome telemetryOutcome) bool {
	now := time.Now()
	recorded := true
	if !outcome.retry {
		if err := t.markExported(ctx, work, now.UnixMilli(), outcome.delivered); err != nil {
			recorded = false
			outcome.problem = "보낸 기록을 저장하지 못했습니다. 같은 span을 다시 보낼 수 있습니다."
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	previous := t.lastError
	switch {
	case outcome.delivered:
		t.exported += int64(work.size()) - outcome.rejected
		t.rejected += outcome.rejected
		t.lastExport = now.UnixMilli()
		t.retryAt, t.delay = time.Time{}, 0
	case outcome.retry:
		t.delay = min(max(2*t.delay, time.Second), telemetryMaxDelay)
		t.retryAt = now.Add(max(t.delay, outcome.retryIn))
	default:
		t.rejected += int64(work.size())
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

func (t *telemetry) markExported(ctx context.Context, work telemetryWork, at int64, delivered bool) error {
	accepted := 0
	if delivered {
		accepted = 1
	}
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, row := range work.chats {
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO usage_export(session, message_id, exported, accepted) VALUES(?,?,?,?)",
			row.Session, row.Message, at, accepted); err != nil {
			return err
		}
	}
	for _, turn := range work.turns {
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO usage_turn_export(session, turn, exported, accepted) VALUES(?,?,?,?)",
			turn.Session, turn.Turn, at, accepted); err != nil {
			return err
		}
	}
	for _, tool := range work.tools {
		if _, err := tx.ExecContext(ctx, "UPDATE usage_tool_export SET exported=?, accepted=? WHERE session=? AND call_id=? AND exported=0",
			at, accepted, tool.Session, tool.Call); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// The IDs of a turn's spans are derived from the session and the user
// message, so a span sent again (after a rollback restores the registry)
// carries the same IDs and a receiver can tell it is the same one.
func turnTraceID(session, turn string) string { return otlpID(16, "trace", session, turn) }
func turnSpanID(session, turn string) string  { return otlpID(8, "turn", session, turn) }

// usageSpan is the inference span of one assistant message. Its trace is the
// user's turn: every response to the same user message shares it, as a
// child of the turn's invoke_agent span.
func usageSpan(row telemetryRow) otlpSpan {
	providerID, model := splitModel(row.Model)
	turn := row.Parent
	if turn == "" {
		turn = row.Message
	}
	name := semconvGenAiOperationNameChat
	if model != "" {
		name += " " + model
	}
	attributes := []otlpAttribute{
		otlpString(semconvGenAiOperationName, semconvGenAiOperationNameChat),
		otlpString(semconvGenAiProviderName, genAIProvider(providerID)),
		// Conditionally required when streaming. Native asks the model for a
		// stream on every session response; the pinned binaries' fixture
		// model reports usage on that path only.
		otlpBool(semconvGenAiRequestStream, true),
	}
	if model != "" {
		attributes = append(attributes, otlpString(semconvGenAiRequestModel, model))
	}
	if row.Native != "" {
		attributes = append(attributes, otlpString(semconvGenAiConversationId, row.Native))
	}
	input, output := genAITokens(row)
	attributes = append(attributes, otlpInt(semconvGenAiUsageInputTokens, input), otlpInt(semconvGenAiUsageOutputTokens, output))
	if row.Reasoning > 0 {
		attributes = append(attributes, otlpInt(semconvGenAiUsageReasoningOutputTokens, row.Reasoning))
	}
	if row.CacheRead > 0 {
		attributes = append(attributes, otlpInt(semconvGenAiUsageCacheReadInputTokens, row.CacheRead))
	}
	if row.Write > 0 {
		attributes = append(attributes, otlpInt(semconvGenAiUsageCacheWriteInputTokens, row.Write))
	}
	if timing := computeStepTiming(row.Created, row.Completed, row.FirstTokenAt, row.FirstTextAt, row.ToolMs, row.TimingSource, row.Output, row.Reasoning); timing != nil {
		if timing.TtftMs != nil {
			attributes = append(attributes, otlpDouble(semconvGenAiServerTimeToFirstToken, float64(*timing.TtftMs)/1000.0))
		}
		if timing.TtfaMs != nil {
			attributes = append(attributes, otlpDouble(semconvEzCodePerformanceTtfaSeconds, float64(*timing.TtfaMs)/1000.0))
		}
		if timing.TokPerSec != nil {
			attributes = append(attributes, otlpDouble(semconvEzCodePerformanceTokensPerSecond, *timing.TokPerSec))
		}
		if timing.Source != "" && (timing.TtftMs != nil || timing.TokPerSec != nil) {
			attributes = append(attributes, otlpString(semconvEzCodePerformanceTimingSource, timing.Source))
		}
		if timing.ToolMs > 0 {
			attributes = append(attributes, otlpInt(semconvEzCodePerformanceToolDurationMs, timing.ToolMs))
		}
	}
	return otlpSpan{
		TraceID:      turnTraceID(row.Session, turn),
		SpanID:       otlpID(8, "span", row.Session, row.Message),
		ParentSpanID: turnSpanID(row.Session, turn),
		Name:         name, Kind: otlpSpanKindClient,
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

// turnSpan is the span of one user turn (gen_ai.invoke_agent.internal): from
// the first response's start to the last one's end. The agent is named when
// every response of the turn names the same one, as Native reports it on
// each assistant message.
func turnSpan(turn telemetryTurn) otlpSpan {
	name := semconvGenAiOperationNameInvokeAgent
	attributes := []otlpAttribute{otlpString(semconvGenAiOperationName, semconvGenAiOperationNameInvokeAgent)}
	if turn.Native != "" {
		attributes = append(attributes, otlpString(semconvGenAiConversationId, turn.Native))
	}
	if telemetryAgentName.MatchString(turn.Agent) {
		name += " " + turn.Agent
		attributes = append(attributes, otlpString(semconvGenAiAgentName, turn.Agent))
	}
	return otlpSpan{
		TraceID: turnTraceID(turn.Session, turn.Turn),
		SpanID:  turnSpanID(turn.Session, turn.Turn),
		Name:    name, Kind: otlpSpanKindInternal,
		Start:      strconv.FormatInt(turn.Created*int64(time.Millisecond), 10),
		End:        strconv.FormatInt(max(turn.Completed, turn.Created)*int64(time.Millisecond), 10),
		Attributes: attributes,
	}
}

// toolSpan is the span of one tool call (gen_ai.execute_tool), from when the
// Daemon first saw the call to when it saw it end, a child of its turn. A
// failed call has status ERROR and error.type "tool_error"; its message,
// arguments and result are never sent. The call ID is the one Native reports
// for the call, which is the model's. gen_ai.tool.type is left out: Native
// does not say whether a tool is a function, an extension or a datastore.
func toolSpan(tool telemetryTool) otlpSpan {
	attributes := []otlpAttribute{
		otlpString(semconvGenAiOperationName, semconvGenAiOperationNameExecuteTool),
		otlpString(semconvGenAiToolName, tool.Name),
		otlpString(semconvGenAiToolCallId, tool.Call),
	}
	var status *otlpStatus
	if tool.Status == "failed" {
		attributes = append(attributes, otlpString(semconvErrorType, "tool_error"))
		status = &otlpStatus{Code: otlpStatusCodeError}
	}
	started := tool.Started
	if started <= 0 || started > tool.Ended {
		started = tool.Ended
	}
	return otlpSpan{
		TraceID:      turnTraceID(tool.Session, tool.Turn),
		SpanID:       otlpID(8, "tool", tool.Session, tool.Call),
		ParentSpanID: turnSpanID(tool.Session, tool.Turn),
		Name:         semconvGenAiOperationNameExecuteTool + " " + tool.Name, Kind: otlpSpanKindInternal,
		Start:      strconv.FormatInt(started*int64(time.Millisecond), 10),
		End:        strconv.FormatInt(tool.Ended*int64(time.Millisecond), 10),
		Attributes: attributes,
		Status:     status,
	}
}
