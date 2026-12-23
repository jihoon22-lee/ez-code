package ade

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// An experimental, read-only A2A (Agent2Agent protocol v1.0.1) endpoint per
// Project. It is off until the operator runs `scripts/dev a2a enable
// <project>`, which reaches the Daemon over its socket only; the browser API
// has no way to turn it on. Each enabled Project has one bearer token, kept
// only as its SHA-256 in a2a_tokens. The Gateway forwards /a2a/ with the
// Authorization header (and only that route) after its usual Host, tailnet
// identity and Origin checks.
//
// What a client sees is the Project's sessions as A2A Tasks: the session key,
// a state, the time that state was entered, the title and the Provider ID. No
// message text, prompt, file, path, history or artifact is ever returned, and
// nothing can be sent: SendMessage and the other writing operations answer
// UnsupportedOperationError. The JSON-RPC answers follow a2a.proto at v1.0.1.
//
// The token is never written to a log, a diagnostics event, the state the
// browser reads, an event stream or an error message.

const (
	a2aBodyLimit     = 64 << 10
	a2aFailureLimit  = 20  // failed attempts per Project path per minute
	a2aThrottleKeys  = 512 // Project paths tracked at once
	a2aKeyBytes      = 64  // bytes of a Project path used as a throttle key
	a2aTokenBytes    = 32
	a2aMaxTokenChars = 256
	a2aDefaultPage   = 50
	a2aMaxPage       = 100
	a2aRealm         = `Bearer realm="ez-code-a2a"`
	a2aProtocol      = "1.0"
)

// The hash compared against when a Project has no token, so that an unknown
// or disabled Project takes the same work as a wrong token.
var a2aAbsentHash = hex.EncodeToString(make([]byte, sha256.Size))

func initA2ATokens(db *sql.DB) error {
	// A Project unregistered by a release that does not know this table
	// (a rollback to v0.7.1) leaves its row behind.
	_, err := db.Exec(`DELETE FROM a2a_tokens WHERE project NOT IN (SELECT id FROM projects)`)
	return err
}

func a2aTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newA2AToken() string {
	var raw [a2aTokenBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(raw[:])
}

type a2aService struct {
	version  string
	throttle *a2aThrottle
}

func newA2AService() *a2aService {
	return &a2aService{version: "development", throttle: newA2AThrottle(time.Now)}
}

// a2aThrottle counts failed attempts per Project path in fixed one-minute
// windows. Past the limit a failed request is answered 429 until the minute
// ends, and one without a token is refused before anything is read. The
// right token always passes: it has 256 random bits, so slowing a guesser
// protects nothing, while refusing it would let anyone who reaches the path
// (a page in the owner's browser can, with a plain GET) shut the real client
// out. Unknown and disabled Projects are counted the same way, so a 429 says
// nothing about whether a Project exists. When too many paths are tracked,
// the ones from earlier minutes are dropped; if that is not enough, new paths
// share one bucket.
type a2aThrottle struct {
	mu      sync.Mutex
	now     func() time.Time
	windows map[string]a2aWindow
}

type a2aWindow struct {
	minute   int64
	failures int
}

const a2aOverflowKey = "overflow"

func newA2AThrottle(now func() time.Time) *a2aThrottle {
	return &a2aThrottle{now: now, windows: map[string]a2aWindow{}}
}

func a2aThrottleKey(project string) string {
	if len(project) > a2aKeyBytes {
		project = project[:a2aKeyBytes]
	}
	return "p:" + project
}

// slot is the bucket a path counts in. The caller holds mu.
func (t *a2aThrottle) slot(project string) string {
	key := a2aThrottleKey(project)
	if _, ok := t.windows[key]; ok || len(t.windows) < a2aThrottleKeys {
		return key
	}
	return a2aOverflowKey
}

// blocked reports how long a path is refused for, if it is.
func (t *a2aThrottle) blocked(project string) (time.Duration, bool) {
	now := t.now()
	minute := now.Unix() / 60
	t.mu.Lock()
	defer t.mu.Unlock()
	w := t.windows[t.slot(project)]
	if w.minute != minute || w.failures < a2aFailureLimit {
		return 0, false
	}
	return time.Unix((minute+1)*60, 0).Sub(now), true
}

func (t *a2aThrottle) fail(project string) {
	now := t.now()
	minute := now.Unix() / 60
	t.mu.Lock()
	defer t.mu.Unlock()
	key := a2aThrottleKey(project)
	if _, ok := t.windows[key]; !ok && len(t.windows) >= a2aThrottleKeys {
		for k, w := range t.windows {
			if w.minute != minute {
				delete(t.windows, k)
			}
		}
		key = t.slot(project)
	}
	w := t.windows[key]
	if w.minute != minute {
		w = a2aWindow{minute: minute}
	}
	w.failures++
	t.windows[key] = w
}

func (s *State) a2aRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /a2a/{project}/.well-known/agent-card.json", s.a2aCard)
	mux.HandleFunc("POST /a2a/{project}", s.a2aRPC)
	mux.HandleFunc("GET /ipc/a2a", s.a2aStatus)
	mux.HandleFunc("POST /ipc/a2a/{project}", s.a2aEnable)
	mux.HandleFunc("DELETE /ipc/a2a/{project}", s.a2aDisable)
}

func a2aWrite(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// bearerToken is the token of the one Authorization header, or "".
func bearerToken(r *http.Request) string {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return ""
	}
	scheme, token, ok := strings.Cut(strings.TrimSpace(values[0]), " ")
	token = strings.TrimSpace(token)
	if !ok || !strings.EqualFold(scheme, "Bearer") || len(token) > a2aMaxTokenChars {
		return ""
	}
	return token
}

// a2aAuthorize answers 429 or 401 itself and returns false, or returns true
// when the request carries the token of this registered Project. Every
// refusal looks the same whatever the reason.
func (s *State) a2aAuthorize(w http.ResponseWriter, r *http.Request) (string, bool) {
	project := r.PathValue("project")
	wait, blocked := s.a2a.throttle.blocked(project)
	refuse := func() {
		if blocked {
			w.Header().Set("Retry-After", strconv.Itoa(max(1, int((wait+time.Second-1)/time.Second))))
			a2aWrite(w, http.StatusTooManyRequests, obj{"error": "too many failed attempts"})
			return
		}
		s.a2a.throttle.fail(project)
		w.Header().Set("WWW-Authenticate", a2aRealm)
		a2aWrite(w, http.StatusUnauthorized, obj{"error": "unauthorized"})
	}
	presented := bearerToken(r)
	if blocked && presented == "" {
		refuse()
		return "", false
	}
	got := a2aTokenHash(presented)
	stored := ""
	if s.registry != nil && len(project) <= 256 {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		err := s.registry.db.QueryRowContext(ctx, `SELECT token_hash FROM a2a_tokens WHERE project=?`, project).Scan(&stored)
		cancel()
		if err != nil {
			stored = ""
		}
	}
	s.mu.Lock()
	_, registered := s.projects[project]
	s.mu.Unlock()
	want := stored
	if want == "" {
		want = a2aAbsentHash
	}
	match := subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
	if !match || stored == "" || presented == "" || !registered {
		refuse()
		return "", false
	}
	return project, true
}

// a2aEndpoint is the absolute address of a Project's JSON-RPC interface, as
// the client reached the Gateway. The Gateway has checked the Host and sets
// the forwarded headers itself.
func a2aEndpoint(r *http.Request, project string) string {
	scheme := r.Header.Get("X-Forwarded-Proto")
	if scheme != "https" {
		scheme = "http"
	}
	host := r.Header.Get("X-Forwarded-Host")
	if host == "" || strings.ContainsAny(host, "/\\?#@ \t") {
		host = r.Host
	}
	u := url.URL{Scheme: scheme, Host: host, Path: "/a2a/" + project, RawPath: "/a2a/" + url.PathEscape(project)}
	return u.String()
}

func (s *State) a2aCard(w http.ResponseWriter, r *http.Request) {
	project, ok := s.a2aAuthorize(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	name := s.projects[project].Name
	s.mu.Unlock()
	a2aWrite(w, http.StatusOK, a2aAgentCard(name, s.a2a.version, a2aEndpoint(r, project)))
}

func a2aAgentCard(name, version, endpoint string) obj {
	return obj{
		"name":        "ez-code · " + name,
		"description": "Read-only and experimental: lists this ez-code project's sessions as tasks with their state, the time they entered it, title and provider. It accepts no messages.",
		"version":     version,
		"supportedInterfaces": []obj{{
			"url": endpoint, "protocolBinding": "JSONRPC", "protocolVersion": a2aProtocol,
		}},
		"capabilities":       obj{"streaming": false, "pushNotifications": false, "extendedAgentCard": false},
		"defaultInputModes":  []string{"application/json"},
		"defaultOutputModes": []string{"application/json"},
		"skills": []obj{{
			"id":          "session-status",
			"name":        "Session status",
			"description": "Use ListTasks and GetTask to see each session of this project as a task: working, input required, completed, failed or canceled, with the time it entered that state, its title and provider. Message text, files and history are never returned.",
			"tags":        []string{"sessions", "status", "read-only"},
		}},
		"securitySchemes": obj{"bearer": obj{"httpAuthSecurityScheme": obj{"scheme": "Bearer", "bearerFormat": "opaque"}}},
		"securityRequirements": []obj{{
			"schemes": obj{"bearer": obj{"list": []string{}}},
		}},
	}
}

// ---- JSON-RPC ----

const (
	a2aParseError         = -32700
	a2aInvalidRequest     = -32600
	a2aMethodNotFound     = -32601
	a2aInvalidParams      = -32602
	a2aTaskNotFound       = -32001
	a2aPushNotSupported   = -32003
	a2aUnsupported        = -32004
	a2aVersionUnsupported = -32009
)

var a2aMessages = map[int]string{
	a2aParseError:         "Invalid JSON payload",
	a2aInvalidRequest:     "Invalid Request",
	a2aMethodNotFound:     "Method not found",
	a2aInvalidParams:      "Invalid parameters",
	a2aTaskNotFound:       "Task not found",
	a2aPushNotSupported:   "Push Notification is not supported",
	a2aUnsupported:        "This operation is not supported",
	a2aVersionUnsupported: "Version not supported",
}

type a2aError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    []obj  `json:"data,omitempty"`
}

type a2aResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *a2aError       `json:"error,omitempty"`
}

var a2aNullID = json.RawMessage("null")

func a2aFail(w http.ResponseWriter, id json.RawMessage, code int, data ...obj) {
	if id == nil {
		id = a2aNullID
	}
	// JSON-RPC errors travel in a 200 response, as the JSON-RPC binding of
	// the spec shows them; only the HTTP-level refusals use other statuses.
	a2aWrite(w, http.StatusOK, a2aResponse{JSONRPC: "2.0", ID: id, Error: &a2aError{Code: code, Message: a2aMessages[code], Data: data}})
}

func a2aMethodError(method string) int {
	switch method {
	case "SendMessage", "CancelTask", "SendStreamingMessage", "SubscribeToTask", "GetExtendedAgentCard":
		return a2aUnsupported
	case "CreateTaskPushNotificationConfig", "GetTaskPushNotificationConfig",
		"ListTaskPushNotificationConfigs", "DeleteTaskPushNotificationConfig":
		return a2aPushNotSupported
	}
	return a2aMethodNotFound
}

func (s *State) a2aRPC(w http.ResponseWriter, r *http.Request) {
	project, ok := s.a2aAuthorize(w, r)
	if !ok {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, a2aBodyLimit))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			a2aWrite(w, http.StatusRequestEntityTooLarge, obj{"error": "request too large"})
			return
		}
		a2aWrite(w, http.StatusBadRequest, obj{"error": "request body could not be read"})
		return
	}
	if !json.Valid(body) {
		a2aFail(w, nil, a2aParseError)
		return
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		// A batch, or a value that is not a request object.
		a2aFail(w, nil, a2aInvalidRequest)
		return
	}
	var request map[string]json.RawMessage
	if json.Unmarshal(trimmed, &request) != nil {
		a2aFail(w, nil, a2aInvalidRequest)
		return
	}
	id, hasID := request["id"]
	if hasID && !a2aValidID(id) {
		a2aFail(w, nil, a2aInvalidRequest)
		return
	}
	var version, method string
	if json.Unmarshal(request["jsonrpc"], &version) != nil || version != "2.0" ||
		json.Unmarshal(request["method"], &method) != nil || method == "" {
		a2aFail(w, id, a2aInvalidRequest)
		return
	}
	params, hasParams := request["params"]
	if hasParams {
		if p := bytes.TrimSpace(params); len(p) == 0 || p[0] != '{' && p[0] != '[' && !bytes.Equal(p, []byte("null")) {
			a2aFail(w, id, a2aInvalidRequest)
			return
		}
	}
	if !hasID {
		// A notification: no answer, and nothing to do for a read-only agent.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if strings.TrimSpace(r.Header.Get("A2A-Version")) != a2aProtocol {
		// An absent header means 0.3, which this endpoint does not speak.
		a2aFail(w, id, a2aVersionUnsupported)
		return
	}
	switch method {
	case "ListTasks":
		s.a2aListTasks(w, id, project, params)
	case "GetTask":
		s.a2aGetTask(w, id, project, params)
	default:
		a2aFail(w, id, a2aMethodError(method))
	}
}

func a2aValidID(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return false
	}
	switch raw[0] {
	case '"', 'n', '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return true
	}
	return false
}

// a2aParams reads by-name params; absent or null params are empty.
func a2aParams(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return map[string]json.RawMessage{}, true
	}
	var params map[string]json.RawMessage
	if raw[0] != '{' || json.Unmarshal(raw, &params) != nil {
		return nil, false
	}
	return params, true
}

func a2aAbsent(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) == 0 || bytes.Equal(raw, []byte("null"))
}

// a2aInt reads an int32 the way ProtoJSON writes one: a number or a string.
func a2aInt(raw json.RawMessage) (int64, bool) {
	raw = bytes.TrimSpace(raw)
	text := string(raw)
	if len(raw) > 0 && raw[0] == '"' {
		if json.Unmarshal(raw, &text) != nil {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(text, 10, 32)
	return n, err == nil
}

func a2aString(raw json.RawMessage) (string, bool) {
	if a2aAbsent(raw) {
		return "", true
	}
	var value string
	return value, json.Unmarshal(raw, &value) == nil
}

// TaskState names in enum order, as a2a.proto at v1.0.1 numbers them.
var a2aTaskStates = []string{
	"TASK_STATE_UNSPECIFIED", "TASK_STATE_SUBMITTED", "TASK_STATE_WORKING", "TASK_STATE_COMPLETED",
	"TASK_STATE_FAILED", "TASK_STATE_CANCELED", "TASK_STATE_INPUT_REQUIRED", "TASK_STATE_REJECTED", "TASK_STATE_AUTH_REQUIRED",
}

// a2aStateFilter reads a TaskState given by name or number; "" means no filter.
func a2aStateFilter(raw json.RawMessage) (string, bool) {
	if a2aAbsent(raw) {
		return "", true
	}
	raw = bytes.TrimSpace(raw)
	var name string
	if raw[0] == '"' {
		if json.Unmarshal(raw, &name) != nil || !slices.Contains(a2aTaskStates, name) {
			return "", false
		}
	} else {
		n, err := strconv.Atoi(string(raw))
		if err != nil || n < 0 || n >= len(a2aTaskStates) {
			return "", false
		}
		name = a2aTaskStates[n]
	}
	if name == "TASK_STATE_UNSPECIFIED" {
		return "", true
	}
	return name, true
}

type a2aTask struct {
	ID        string        `json:"id"`
	ContextID string        `json:"contextId"`
	Status    a2aTaskStatus `json:"status"`
	Metadata  a2aTaskMeta   `json:"metadata"`
	since     int64         // when the task entered its state (a2aMark)
}

type a2aTaskStatus struct {
	State     string `json:"state"`
	Timestamp string `json:"timestamp,omitempty"`
}

type a2aTaskMeta struct {
	Title    string `json:"title"`
	Provider string `json:"provider"`
}

func a2aTime(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

// a2aTaskState maps the session state the app shows to a TaskState. Input
// the session waits for comes first: a pending permission or question, or a
// generated form (forms) it put up; the session is still running while it
// waits. A run that ended is told by the session status when Native reported
// its outcome, otherwise by the last run the execution history saw.
func a2aTaskState(row Session, submitting bool, forms int, lastRun string) string {
	if row.Attention.Known && row.Attention.Permissions+row.Attention.Questions > 0 || forms > 0 {
		return "TASK_STATE_INPUT_REQUIRED"
	}
	if executing(row.Status) || submitting {
		return "TASK_STATE_WORKING"
	}
	outcome := row.Status
	if outcome != "failed" && outcome != "error" && outcome != "interrupted" && outcome != "succeeded" {
		outcome = lastRun
	}
	switch outcome {
	case "failed", "error":
		return "TASK_STATE_FAILED"
	case "interrupted":
		return "TASK_STATE_CANCELED"
	}
	return "TASK_STATE_COMPLETED"
}

// a2aLastRun is the outcome of the latest run of a session's execution
// history, or "". A run is placed by its start when that is known; a run seen
// only by polling has none and is placed by when it was observed. Its start
// would otherwise read as 0, and an older run seen on the stream would win.
func a2aLastRun(record *sessionExecution) string {
	if record == nil {
		return ""
	}
	var last *executionEntry
	for i := range record.tracker.rows {
		row := &record.tracker.rows[i]
		if row.Kind != "run" {
			continue
		}
		if last == nil || cmp.Or(cmp.Compare(cmp.Or(row.Started, row.Observed), cmp.Or(last.Started, last.Observed)),
			cmp.Compare(row.Observed, last.Observed)) > 0 {
			last = row
		}
	}
	if last == nil {
		return ""
	}
	return last.Status
}

// a2aFormsWaitingLocked counts the generated forms waiting for an answer
// that the session put up, whatever they are shown with: a form is the
// session's input request because its writer waits on it. The caller holds
// State.mu, which is enough to read the broker's pending set: every change
// to it holds State.mu as well as the broker's own lock (admit, clearPending,
// submit). The broker's lock is not taken here, as the broker announces a
// change (emit, which observes the task) while it holds it.
func (s *State) a2aFormsWaitingLocked(session string) int {
	if s.surfaces == nil {
		return 0
	}
	n := 0
	for _, form := range s.surfaces.pending {
		if form.owner.Session == session && (form.ctx == nil || form.ctx.Err() == nil) {
			n++
		}
	}
	return n
}

// a2aMark is a session's A2A task state and when the session entered it, as
// far as the Daemon saw: the first time it found the session in that state
// after another one. That time is the task's status.timestamp and what
// statusTimestampAfter compares, so a change of title or of anything else
// the task does not show leaves it.
//
// It is recorded, not derived: what put a session into its state (an input
// request answered, a prompt sent) leaves no time behind, and a derived time
// could fall before the one a client already saw. Marks are stored with the
// Provider cache (a2a_task_state, every two seconds and when the Daemon
// stops) and read back with it, so after a Daemon restart a task whose state
// is the same keeps its time. A state that changed while no Daemon watched,
// or in the moments before a crash the store did not take, is stamped when
// the Daemon next sees it. A session met with no mark at all (a new one, or
// any after an upgrade from a release that kept none) takes its last change
// time, as earlier releases showed: the state began no later than that.
// Only the purge of a deleted session removes its mark: a session that
// drops out of a list or a Project comes back with it.
type a2aMark struct {
	State string
	Since int64 // Unix milliseconds; 0 when the session never said when it changed
}

// a2aObserveLocked records the session's task state now, stamping now when
// it differs from the last one recorded, and returns the mark. A session
// not in the state keeps the mark it had. The caller holds State.mu.
func (s *State) a2aObserveLocked(key string, now int64) a2aMark {
	row, ok := s.sessions[key]
	if !ok {
		return a2aMark{}
	}
	state := a2aTaskState(row, s.submitting[key] || s.agentsAtWork(key), s.a2aFormsWaitingLocked(key), a2aLastRun(s.executions[key]))
	mark, known := s.a2aMarks[key]
	if known && mark.State == state {
		return mark
	}
	if s.a2aMarks == nil {
		s.a2aMarks, s.a2aDirty = map[string]a2aMark{}, map[string]bool{}
	}
	if known {
		// Never before the change it follows, whatever the clock did meanwhile.
		mark = a2aMark{State: state, Since: max(now, mark.Since)}
	} else {
		mark = a2aMark{State: state, Since: max(min(row.Updated, now), 0)}
	}
	s.a2aMarks[key] = mark
	s.a2aDirty[key] = true
	if s.cacheDirty != nil {
		s.cacheDirty[row.Provider] = true
	}
	return mark
}

// a2aObserveEvent records the task state of the session an event names,
// for the kinds of event that follow a change of what the state reads from:
// the session row (status, requests), the execution history, its input
// requests and generated forms. The caller holds State.mu (see emit).
func (s *State) a2aObserveEvent(key, kind string, data any) {
	switch kind {
	case "session":
		if row, ok := data.(Session); ok {
			key = row.Key
		}
	case "execution", "attention":
		if item, ok := data.(obj); ok {
			key = str(item["session"])
		}
	case "surface":
	default:
		return
	}
	if key != "" {
		s.a2aObserveLocked(key, time.Now().UnixMilli())
	}
}

// a2aTasks lists the Project's sessions as Tasks, the latest to enter its
// state first and by key under a tie: the sessions the app shows for the
// Project in any of its registered Workspaces, archived sessions left out.
// Each is observed here too, so a change no event announced is stamped no
// later than when a client first reads it.
func (s *State) a2aTasks(project string) []a2aTask {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.projects[project]
	if !ok {
		return []a2aTask{}
	}
	now := time.Now().UnixMilli()
	tasks := []a2aTask{}
	for key, row := range s.sessions {
		if row.Project != project || row.Archived || row.Workspace == "" {
			continue
		}
		if _, ok := p.workspace(row.Workspace); !ok {
			continue
		}
		if prov := s.providers[row.Provider]; prov != nil && row.StorageScope != prov.storageScope {
			continue
		}
		if !s.importAllows(row.Workspace, row.Provider, row.Native) {
			continue
		}
		mark := s.a2aObserveLocked(key, now)
		task := a2aTask{ID: key, ContextID: key, since: mark.Since,
			Status:   a2aTaskStatus{State: mark.State},
			Metadata: a2aTaskMeta{Title: row.Title, Provider: row.Provider}}
		if mark.Since > 0 {
			task.Status.Timestamp = a2aTime(mark.Since)
		}
		tasks = append(tasks, task)
	}
	slices.SortFunc(tasks, func(a, b a2aTask) int {
		return cmp.Or(cmp.Compare(b.since, a.since), strings.Compare(a.ID, b.ID))
	})
	return tasks
}

// A page token is the state time and key of the last task of the previous
// page; the next page starts after it in the list's order.
func a2aPageToken(task a2aTask) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(task.since, 10) + ":" + task.ID))
}

func a2aReadPageToken(token string) (int64, string, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return 0, "", false
	}
	at, key, ok := strings.Cut(string(raw), ":")
	updated, err := strconv.ParseInt(at, 10, 64)
	return updated, key, ok && err == nil && key != ""
}

func (s *State) a2aListTasks(w http.ResponseWriter, id json.RawMessage, project string, raw json.RawMessage) {
	params, ok := a2aParams(raw)
	if !ok {
		a2aFail(w, id, a2aInvalidParams)
		return
	}
	contextID, ok1 := a2aString(params["contextId"])
	state, ok2 := a2aStateFilter(params["status"])
	pageToken, ok3 := a2aString(params["pageToken"])
	_, ok4 := a2aString(params["tenant"])
	if !ok1 || !ok2 || !ok3 || !ok4 {
		a2aFail(w, id, a2aInvalidParams)
		return
	}
	size := int64(a2aDefaultPage)
	if !a2aAbsent(params["pageSize"]) {
		var valid bool
		if size, valid = a2aInt(params["pageSize"]); !valid || size < 1 || size > a2aMaxPage {
			a2aFail(w, id, a2aInvalidParams)
			return
		}
	}
	if !a2aAbsent(params["historyLength"]) {
		if n, valid := a2aInt(params["historyLength"]); !valid || n < 0 {
			a2aFail(w, id, a2aInvalidParams)
			return
		}
	}
	if !a2aAbsent(params["includeArtifacts"]) {
		var include bool
		if json.Unmarshal(params["includeArtifacts"], &include) != nil {
			a2aFail(w, id, a2aInvalidParams)
			return
		}
	}
	after := int64(-1)
	if text, valid := a2aString(params["statusTimestampAfter"]); !valid {
		a2aFail(w, id, a2aInvalidParams)
		return
	} else if text != "" {
		at, err := time.Parse(time.RFC3339Nano, text)
		if err != nil {
			a2aFail(w, id, a2aInvalidParams)
			return
		}
		after = at.UnixMilli()
	}
	var cursorAt int64
	var cursorKey string
	if pageToken != "" {
		var valid bool
		if cursorAt, cursorKey, valid = a2aReadPageToken(pageToken); !valid {
			a2aFail(w, id, a2aInvalidParams)
			return
		}
	}
	matching := []a2aTask{}
	for _, task := range s.a2aTasks(project) {
		if contextID != "" && task.ContextID != contextID || state != "" && task.Status.State != state ||
			after >= 0 && (task.since <= 0 || task.since < after) {
			continue
		}
		matching = append(matching, task)
	}
	start := 0
	if pageToken != "" {
		start = len(matching)
		for i, task := range matching {
			if task.since < cursorAt || task.since == cursorAt && task.ID > cursorKey {
				start = i
				break
			}
		}
	}
	end := min(start+int(size), len(matching))
	page := matching[start:end]
	next := ""
	if end < len(matching) {
		next = a2aPageToken(page[len(page)-1])
	}
	a2aWrite(w, http.StatusOK, a2aResponse{JSONRPC: "2.0", ID: id, Result: obj{
		"tasks": page, "nextPageToken": next, "pageSize": size, "totalSize": len(matching),
	}})
}

func (s *State) a2aGetTask(w http.ResponseWriter, id json.RawMessage, project string, raw json.RawMessage) {
	params, ok := a2aParams(raw)
	if !ok {
		a2aFail(w, id, a2aInvalidParams)
		return
	}
	taskID, ok := a2aString(params["id"])
	_, tenantOK := a2aString(params["tenant"])
	if !ok || !tenantOK || taskID == "" {
		a2aFail(w, id, a2aInvalidParams)
		return
	}
	if !a2aAbsent(params["historyLength"]) {
		if n, valid := a2aInt(params["historyLength"]); !valid || n < 0 {
			a2aFail(w, id, a2aInvalidParams)
			return
		}
	}
	for _, task := range s.a2aTasks(project) {
		if task.ID == taskID {
			a2aWrite(w, http.StatusOK, a2aResponse{JSONRPC: "2.0", ID: id, Result: task})
			return
		}
	}
	// The same answer for a key that does not exist and for a session of
	// another Project.
	a2aFail(w, id, a2aTaskNotFound, obj{
		"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": "TASK_NOT_FOUND", "domain": "a2a-protocol.org",
		"metadata": obj{"taskId": taskID, "timestamp": a2aTime(time.Now().UnixMilli())},
	})
}

// ---- control (daemon.sock only; the Gateway never forwards /ipc/) ----

func (s *State) a2aStatus(w http.ResponseWriter, r *http.Request) {
	rows, err := s.registry.db.QueryContext(r.Context(), `SELECT project, created FROM a2a_tokens ORDER BY created, project`)
	if err != nil {
		http.Error(w, "A2A 설정을 읽지 못했습니다.", http.StatusInternalServerError)
		return
	}
	type enabled struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Created int64  `json:"created"`
	}
	var found []enabled
	for rows.Next() {
		var item enabled
		if rows.Scan(&item.ID, &item.Created) == nil {
			found = append(found, item)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		http.Error(w, "A2A 설정을 읽지 못했습니다.", http.StatusInternalServerError)
		return
	}
	list := []enabled{}
	s.mu.Lock()
	for _, item := range found {
		// A row whose Project is no longer registered counts for nothing.
		if project, ok := s.projects[item.ID]; ok {
			item.Name = project.Name
			list = append(list, item)
		}
	}
	s.mu.Unlock()
	writeJSON(w, obj{"projects": list})
}

func (s *State) a2aEnable(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("project")
	// Held against an unregistration of the same Project, which removes the row.
	lock := s.projectLock(id)
	if lock == nil {
		http.Error(w, "등록된 프로젝트를 찾을 수 없습니다.", http.StatusNotFound)
		return
	}
	lock.RLock()
	defer lock.RUnlock()
	s.mu.Lock()
	project, ok := s.projects[id]
	s.mu.Unlock()
	if !ok {
		http.Error(w, "등록된 프로젝트를 찾을 수 없습니다.", http.StatusNotFound)
		return
	}
	token := newA2AToken()
	created := time.Now().UnixMilli()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	tx, err := s.registry.db.BeginTx(ctx, nil)
	if err != nil {
		http.Error(w, "A2A 설정을 저장하지 못했습니다.", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback()
	var before int
	err = tx.QueryRow(`SELECT count(*) FROM a2a_tokens WHERE project=?`, id).Scan(&before)
	if err == nil {
		_, err = tx.Exec(`INSERT INTO a2a_tokens(project, token_hash, created) VALUES(?,?,?)
ON CONFLICT(project) DO UPDATE SET token_hash=excluded.token_hash, created=excluded.created`, id, a2aTokenHash(token), created)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		http.Error(w, "A2A 설정을 저장하지 못했습니다.", http.StatusInternalServerError)
		return
	}
	message := "Project " + id + "의 A2A 읽기 전용 조회를 켰습니다."
	if before > 0 {
		message = "Project " + id + "의 A2A 토큰을 새로 발급했습니다. 이전 토큰은 더 이상 쓸 수 없습니다."
	}
	s.note("info", "a2a.enabled", diagEvent{Message: message})
	writeJSON(w, obj{"project": id, "name": project.Name, "created": created, "path": "/a2a/" + url.PathEscape(id), "token": token})
}

func (s *State) a2aDisable(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("project")
	result, err := s.registry.db.ExecContext(r.Context(), `DELETE FROM a2a_tokens WHERE project=?`, id)
	if err != nil {
		http.Error(w, "A2A 설정을 저장하지 못했습니다.", http.StatusInternalServerError)
		return
	}
	removed, _ := result.RowsAffected()
	s.mu.Lock()
	_, registered := s.projects[id]
	s.mu.Unlock()
	if removed == 0 && !registered {
		http.Error(w, "등록된 프로젝트를 찾을 수 없습니다.", http.StatusNotFound)
		return
	}
	if removed > 0 {
		s.note("info", "a2a.disabled", diagEvent{Message: "Project " + id + "의 A2A 읽기 전용 조회를 껐습니다."})
	}
	w.WriteHeader(http.StatusNoContent)
}
