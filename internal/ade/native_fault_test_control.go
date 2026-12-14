package ade

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Native fault injection is only available with the test model. It sits
// between the Daemon and its Native serve processes so the integration
// harness can reproduce lost, replaced, rejected or slow Native answers
// against the real binaries. An operating instance never sets the pointer, so
// Provider clients keep the plain transport and no route is mounted.
var nativeFaults atomic.Pointer[nativeFaultControl]

const (
	nativeFaultReject  = "reject"
	nativeFaultReplace = "replace"
	nativeFaultLose    = "lose"
	nativeFaultDelay   = "delay"
)

type nativeFaultControl struct {
	mu    sync.Mutex
	rules []*nativeFaultRule
	// What each Native sent since the Daemon started, by event type. The
	// harness reads it to learn which events a pinned version really emits
	// and what they carry.
	samples map[string]map[string]*nativeEventSample
	// The event stream of each running Provider, for the harness to replay
	// an event into (see replay).
	streams map[string]*nativeReplayStream
}

// nativeReplayStream hands a replayed event to one Provider process's event
// loop; false means that loop has ended.
type nativeReplayStream struct {
	deliver func(obj) bool
}

// follow lets the harness replay events into Provider id's stream until the
// returned stop runs. A process started after this one replaces it, and the
// older stop leaves the newer stream in place.
func (c *nativeFaultControl) follow(id string, deliver func(obj) bool) (stop func()) {
	if c == nil {
		return func() {}
	}
	stream := &nativeReplayStream{deliver: deliver}
	c.mu.Lock()
	if c.streams == nil {
		c.streams = map[string]*nativeReplayStream{}
	}
	c.streams[id] = stream
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		if c.streams[id] == stream {
			delete(c.streams, id)
		}
		c.mu.Unlock()
	}
}

// replay hands the Daemon an event as if the Provider's process had sent it
// next. The harness sends the real event of a pinned version with what it
// names changed, to see what the Daemon does with an event the binary does
// not send at will, such as session.deleted for a session that still exists.
// The event's ID is dropped: the stream handles an ID once.
func (c *nativeFaultControl) replay(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Provider string `json:"provider"`
		Event    obj    `json:"event"`
	}
	if !input(w, r, &in) {
		return
	}
	if str(in.Event["type"]) == "" {
		http.Error(w, "event type is required", http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	stream := c.streams[in.Provider]
	c.mu.Unlock()
	if stream == nil {
		http.Error(w, "no running provider with that ID", http.StatusNotFound)
		return
	}
	delete(in.Event, "id")
	if !stream.deliver(in.Event) {
		http.Error(w, "the provider's event loop ended", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type nativeEventSample struct {
	Count int `json:"count"`
	Last  obj `json:"last,omitempty"`
}

// maxNativeEventSample bounds the copy kept of one event.
const maxNativeEventSample = 64 << 10

func (c *nativeFaultControl) sample(provider string, e obj) {
	if c == nil {
		return
	}
	kind := str(e["type"])
	if kind == "" {
		return
	}
	raw, err := json.Marshal(e)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.samples == nil {
		c.samples = map[string]map[string]*nativeEventSample{}
	}
	seen := c.samples[provider]
	if seen == nil {
		seen = map[string]*nativeEventSample{}
		c.samples[provider] = seen
	}
	item := seen[kind]
	if item == nil {
		item = &nativeEventSample{}
		seen[kind] = item
	}
	item.Count++
	if err == nil && len(raw) <= maxNativeEventSample {
		var copied obj
		if json.Unmarshal(raw, &copied) == nil {
			item.Last = copied
		}
	}
}

func (c *nativeFaultControl) eventSamples(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	raw, err := json.Marshal(obj{"types": c.samples[r.URL.Query().Get("provider")]})
	c.mu.Unlock()
	if err != nil {
		http.Error(w, "samples unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(raw)
}

type nativeFaultRule struct {
	provider, method, path, mode string
	pattern                      *regexp.Regexp
	status                       int
	body                         string // replaces the fixed answer of reject and replace
	delay                        time.Duration
	remaining, hits              int
}

type nativeFaultTransport struct {
	control  *nativeFaultControl
	provider string
	base     http.RoundTripper
}

// nativeTransport is the transport a new Provider client uses.
func nativeTransport(provider string) http.RoundTripper {
	base := &http.Transport{MaxIdleConnsPerHost: 8}
	if c := nativeFaults.Load(); c != nil {
		return &nativeFaultTransport{control: c, provider: provider, base: base}
	}
	return base
}

// take consumes one armed use of the first matching rule and returns a copy
// of what the transport needs, or nil when the request passes through.
func (c *nativeFaultControl) take(provider, method, path string) *nativeFaultRule {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, rule := range c.rules {
		if rule.remaining > 0 && rule.provider == provider && rule.method == method && rule.pattern.MatchString(path) {
			rule.remaining--
			rule.hits++
			hit := *rule
			return &hit
		}
	}
	return nil
}

func (t *nativeFaultTransport) CloseIdleConnections() {
	if idle, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		idle.CloseIdleConnections()
	}
}

func (t *nativeFaultTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rule := t.control.take(t.provider, req.Method, req.URL.Path)
	if rule == nil {
		return t.base.RoundTrip(req)
	}
	switch rule.mode {
	case nativeFaultReject:
		if req.Body != nil {
			req.Body.Close()
		}
		return nativeFaultResponse(req, rule.status, rule.body), nil
	case nativeFaultDelay:
		timer := time.NewTimer(rule.delay)
		defer timer.Stop()
		select {
		case <-req.Context().Done():
			if req.Body != nil {
				req.Body.Close()
			}
			return nil, req.Context().Err()
		case <-timer.C:
		}
		return t.base.RoundTrip(req)
	}
	// replace and lose: Native processes the request, the Daemon never sees
	// its answer.
	response, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if rule.mode == nativeFaultReplace {
		return nativeFaultResponse(req, rule.status, rule.body), nil
	}
	return nil, errors.New("fixture fault: connection lost after Native answered")
}

func nativeFaultResponse(req *http.Request, status int, body string) *http.Response {
	if body == "" {
		body = `{"error":"fixture fault"}`
	}
	return &http.Response{
		Status: fmt.Sprintf("%d %s", status, http.StatusText(status)), StatusCode: status,
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header:        http.Header{"Content-Type": {"application/json"}},
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}
}

// arm validates one rule from the harness; known reports registered Provider IDs.
func (c *nativeFaultControl) arm(w http.ResponseWriter, r *http.Request, known func(string) bool) {
	var in struct {
		Provider string `json:"provider"`
		Method   string `json:"method"`
		Path     string `json:"path"`
		Mode     string `json:"mode"`
		Count    int    `json:"count"`
		Status   int    `json:"status"`
		DelayMs  int    `json:"delayMs"`
		Body     string `json:"body"`
	}
	if !input(w, r, &in) {
		return
	}
	invalid := func(reason string) { http.Error(w, reason, http.StatusBadRequest) }
	if in.Provider == "" || !known(in.Provider) {
		invalid("unknown provider")
		return
	}
	method := strings.ToUpper(strings.TrimSpace(in.Method))
	if method == "" || strings.ContainsAny(method, " \t/") {
		invalid("invalid method")
		return
	}
	if in.Path == "" {
		invalid("path is required")
		return
	}
	pattern, err := regexp.Compile(in.Path)
	if err != nil {
		invalid("invalid path pattern")
		return
	}
	if in.Count == 0 {
		in.Count = 1
	}
	if in.Count < 1 || in.Count > 20 {
		invalid("count must be 1-20")
		return
	}
	rule := &nativeFaultRule{provider: in.Provider, method: method, path: in.Path, mode: in.Mode, pattern: pattern, remaining: in.Count}
	switch in.Mode {
	case nativeFaultReject, nativeFaultReplace:
		if in.Status == 0 {
			in.Status = http.StatusServiceUnavailable
		}
		if in.Status < 400 || in.Status > 599 {
			invalid("status must be 400-599")
			return
		}
		if in.DelayMs != 0 {
			invalid("delayMs applies only to delay")
			return
		}
		if len(in.Body) > 4096 {
			invalid("body is limited to 4096 bytes")
			return
		}
		rule.status, rule.body = in.Status, in.Body
	case nativeFaultLose, nativeFaultDelay:
		if in.Body != "" {
			invalid("body applies only to reject and replace")
			return
		}
		if in.Status != 0 {
			invalid("status applies only to reject and replace")
			return
		}
		if in.Mode == nativeFaultLose && in.DelayMs != 0 {
			invalid("delayMs applies only to delay")
			return
		}
		if in.Mode == nativeFaultDelay {
			if in.DelayMs < 1 || in.DelayMs > 120000 {
				invalid("delayMs must be 1-120000")
				return
			}
			rule.delay = time.Duration(in.DelayMs) * time.Millisecond
		}
	default:
		invalid("unknown mode")
		return
	}
	c.mu.Lock()
	c.rules = append(c.rules, rule)
	c.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (c *nativeFaultControl) list(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	rules := make([]obj, 0, len(c.rules))
	for _, rule := range c.rules {
		rules = append(rules, obj{"provider": rule.provider, "method": rule.method, "path": rule.path, "mode": rule.mode, "remaining": rule.remaining, "hits": rule.hits})
	}
	c.mu.Unlock()
	writeJSON(w, obj{"rules": rules})
}

func (c *nativeFaultControl) clear(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	c.rules = nil
	c.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (c *nativeFaultControl) routes(mux *http.ServeMux, known func(string) bool) {
	mux.HandleFunc("POST /ipc/test-model/native-faults", func(w http.ResponseWriter, r *http.Request) { c.arm(w, r, known) })
	mux.HandleFunc("GET /ipc/test-model/native-faults", c.list)
	mux.HandleFunc("DELETE /ipc/test-model/native-faults", c.clear)
	mux.HandleFunc("GET /ipc/test-model/native-event-samples", c.eventSamples)
	mux.HandleFunc("POST /ipc/test-model/native-event-replay", c.replay)
}
