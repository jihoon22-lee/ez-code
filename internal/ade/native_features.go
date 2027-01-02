package ade

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// What the Native stream shows between REST reads and the Native session
// controls that act on it: the next retry of a failed model request, a
// conversation compaction, the output of a running shell tool, moving
// blocking tools to the background and MCP server changes. The session
// fields live in memory only (see persistProvider).

// SessionRetry is the Native's next attempt at a failed model request.
type SessionRetry struct {
	// Attempt is the attempt about to run (2 for the first retry).
	Attempt int `json:"attempt"`
	// At is when it runs, in ms since the epoch.
	At int64 `json:"at"`
	// HTTP status of the failure, e.g. 429.
	Status int `json:"status,omitempty"`
	// Native error type, e.g. "provider.rate-limit".
	Kind    string `json:"kind,omitempty"`
	Message string `json:"message,omitempty"`
}

// SessionCompaction is the latest conversation compaction the stream showed,
// kept until the next run starts.
type SessionCompaction struct {
	State string `json:"state" ts:"'running' | 'ended' | 'failed'"`
	// "manual" or "auto", or what Native says.
	Reason  string `json:"reason,omitempty"`
	Started int64  `json:"started,omitempty"`
	Ended   int64  `json:"ended,omitempty"`
	Message string `json:"message,omitempty"`
}

// nativeFeaturesVerified reports whether core OpenCode stream activity
// (retry, compaction events, shell follow, MCP change events) is backed by a
// verified official anchor or a passing /openapi.json core contract.
func (p *Provider) nativeFeaturesVerified() bool {
	if isAgentProtocol(p.Protocol) {
		return true
	}
	return p.openCodeFeatureOK("core")
}

func (p *Provider) supportsCompaction() bool {
	if !p.manageSessions {
		return false
	}
	if isAgentProtocol(p.Protocol) {
		return true
	}
	return p.openCodeFeatureOK("compaction")
}

func (p *Provider) supportsBackgroundTools() bool {
	if !p.manageSessions || isAgentProtocol(p.Protocol) {
		return false
	}
	return p.openCodeFeatureOK("backgroundTools")
}

func (p *Provider) supportsSessionControls() bool {
	return p.supportsCompaction() || p.supportsBackgroundTools()
}

// sessionActivity applies a stream event's retry and compaction to a session
// row and announces the change. Called under State.mu; returns the row.
func (s *State) sessionActivity(row Session, typ string, data, event obj) Session {
	next := row
	switch typ {
	case "session.retry.scheduled":
		failure := object(data["error"])
		attempt, _ := data["attempt"].(float64)
		at, _ := data["at"].(float64)
		status, _ := failure["status"].(float64)
		next.Retry = SessionRetry{Attempt: int(attempt), At: int64(at), Status: int(status),
			Kind: clippedText(str(failure["type"]), 80), Message: clippedText(str(failure["message"]), 300)}
	case "session.step.started", "session.step.first-token", "session.text.started", "session.text.delta",
		"session.reasoning.started", "session.reasoning.delta", "session.tool.input.started", "session.tool.called":
		// The attempt is under way.
		next.Retry = SessionRetry{}
		if typ == "session.step.started" {
			// A compaction has no model step of its own. One in the run of a
			// compaction the user asked for is a prompt sent meanwhile: the
			// compaction has been seen.
			if next.Compaction.Reason == "manual" && next.Compaction.State != "running" {
				next.Compaction = SessionCompaction{}
			}
		}
	case "session.execution.started":
		next.Retry = SessionRetry{}
		// A new run: the previous compaction's outcome has been seen.
		if next.Compaction.State != "running" {
			next.Compaction = SessionCompaction{}
		}
	case "session.execution.succeeded", "session.execution.failed", "session.execution.interrupted":
		next.Retry = SessionRetry{}
		// Its end was not seen: the outcome is unknown.
		if next.Compaction.State == "running" {
			next.Compaction = SessionCompaction{}
		}
	case "session.compaction.started":
		next.Compaction = SessionCompaction{State: "running", Reason: clippedText(str(data["reason"]), 40), Started: eventTime(event)}
	case "session.compaction.ended":
		next.Compaction = SessionCompaction{State: "ended", Reason: clippedText(str(data["reason"]), 40),
			Started: row.Compaction.Started, Ended: eventTime(event)}
		s.historyCache.invalidateSession(row.Key)
	case "session.compaction.failed":
		next.Compaction = SessionCompaction{State: "failed", Reason: clippedText(str(data["reason"]), 40),
			Started: row.Compaction.Started, Ended: eventTime(event),
			Message: clippedText(str(object(data["error"])["message"]), 300)}
	}
	if next != row {
		s.sessions[row.Key] = next
		s.emit("", "session", next)
	}
	return next
}

func eventTime(event obj) int64 {
	if created, ok := event["created"].(float64); ok && created > 0 {
		return int64(created)
	}
	return time.Now().UnixMilli()
}

// Streamed shell output (variables for tests).
var (
	shellFollowEvery = time.Second
	shellFollowLimit = 30 * time.Minute
)

const (
	shellFollowMax  = 8        // per Provider
	shellTailRunes  = 2048     // shown
	shellReadBytes  = 64 << 10 // per read
	shellFollowErrs = 5        // failed reads in a row
)

// shellFollow reads a running shell tool's output while its call runs.
type shellFollow struct {
	provider, epoch, directory string
	key, call, message, shell  string
	name                       string // the tool's name, as its call began
	command                    string // guarded by State.mu
	tail                       string // the output shown so far; guarded by State.mu
	closed                     bool   // guarded by State.mu
	done                       chan struct{}
}

// toolNameLimit bounds the tool names kept between a call's start and its
// progress (State.toolNames).
const toolNameLimit = 512

func toolNameID(key, call string) string { return key + "\x00" + call }

// noteToolName keeps the name a tool call began with: the progress event that
// starts a follow does not carry it. Called under State.mu.
func (s *State) noteToolName(key string, data obj) {
	name, call := str(data["name"]), str(data["id"])
	if name == "" || call == "" {
		return
	}
	if s.toolNames == nil {
		s.toolNames = map[string]string{}
	}
	if len(s.toolNames) < toolNameLimit {
		s.toolNames[toolNameID(key, call)] = clippedText(name, 120)
	}
}

// forgetToolNames drops the names of a session's calls (call "" for all).
// Called under State.mu.
func (s *State) forgetToolNames(key, call string) {
	if call != "" {
		delete(s.toolNames, toolNameID(key, call))
		return
	}
	for id := range s.toolNames {
		if strings.HasPrefix(id, key+"\x00") {
			delete(s.toolNames, id)
		}
	}
}

// dropStreamedActivity clears what a Provider's stream was showing when that
// stream or the process behind it ended: a retry it will not report and a
// compaction whose outcome it may not report, and its shell follows.
// Called under State.mu.
func (s *State) dropStreamedActivity(provider string) {
	s.stopShellFollows(provider, "", "")
	for key, row := range s.sessions {
		if row.Provider != provider {
			continue
		}
		next := row
		next.Retry = SessionRetry{}
		if next.Compaction.State == "running" {
			next.Compaction = SessionCompaction{}
		}
		if next != row {
			s.sessions[key] = next
			s.emit("", "session", next)
		}
		s.forgetToolNames(key, "")
	}
}

func shellFollowID(provider, shell string) string { return provider + "\x00" + shell }

// startShellFollow begins reading the output of the shell a tool call
// started. Called under State.mu; the reads happen outside it.
func (s *State) startShellFollow(ctx context.Context, p *Provider, row Session, data, event obj) {
	shell := str(object(data["metadata"])["shellID"])
	call := str(data["id"])
	if shell == "" || call == "" || ctx.Err() != nil || s.providersClosing {
		// Once the Daemon stops its Providers it waits for the background
		// work: nothing may join it then.
		return
	}
	if s.shellFollows == nil {
		s.shellFollows = map[string]*shellFollow{}
	}
	id := shellFollowID(p.ID, shell)
	if f := s.shellFollows[id]; f != nil && f.epoch == p.epoch {
		return
	}
	n := 0
	for _, f := range s.shellFollows {
		switch {
		case f.provider != p.ID:
		case f.epoch != p.epoch:
			// Its process ended.
			s.forgetShellFollow(f)
		case !f.closed:
			n++
		}
	}
	if n >= shellFollowMax {
		return
	}
	directory := str(object(event["location"])["directory"])
	if directory == "" {
		if ws, ok := s.projects[row.Project].workspace(row.Workspace); ok {
			directory = ws.Directory
		}
	}
	name := s.toolNames[toolNameID(row.Key, call)]
	if name == "" {
		name = "shell"
	}
	f := &shellFollow{provider: p.ID, epoch: p.epoch, directory: directory, key: row.Key, call: call,
		message: str(data["assistantMessageID"]), shell: shell, name: name, done: make(chan struct{})}
	s.shellFollows[id] = f
	s.background.Go(func() { s.followShell(ctx, p, f) })
}

// closeShellFollow stops reading a shell. The follow stays until its call
// ends (Native reports the shell's exit before the call's result). Called
// under State.mu.
func (s *State) closeShellFollow(f *shellFollow) {
	if !f.closed {
		f.closed = true
		close(f.done)
	}
}

// forgetShellFollow stops reading a shell and drops its follow. Called under
// State.mu.
func (s *State) forgetShellFollow(f *shellFollow) {
	s.closeShellFollow(f)
	if id := shellFollowID(f.provider, f.shell); s.shellFollows[id] == f {
		delete(s.shellFollows, id)
	}
}

// finishShellCall ends the follow of a tool call that finished and shows its
// outcome until history has it. Called under State.mu; reports whether the
// call had a follow (its update is then sent).
func (s *State) finishShellCall(provider, key, typ string, data obj) bool {
	call := str(data["id"])
	s.forgetToolNames(key, call)
	for _, f := range s.shellFollows {
		if f.provider != provider || f.key != key || f.call != call {
			continue
		}
		s.forgetShellFollow(f)
		update := obj{"key": f.key, "messageID": f.message, "call": f.call, "name": f.name, "summary": clippedText(f.command, 240)}
		if typ == "session.tool.success" {
			update["status"] = "completed"
			var text strings.Builder
			for _, part := range rows(data["content"]) {
				if item := object(part); item["type"] == "text" {
					text.WriteString(str(item["text"]))
				}
			}
			if out := shellTail(text.String()); out != "" {
				update["output"] = out
			}
		} else {
			update["status"] = "error"
			if message := str(object(data["error"])["message"]); message != "" {
				update["error"] = clippedText(message, 1024)
			}
		}
		s.emit(f.key, "tool-update", update)
		return true
	}
	return false
}

// stopShellFollows drops the follows of a session (key) or of a whole
// Provider (key ""), or stops reading one shell that exited. Called under
// State.mu.
func (s *State) stopShellFollows(provider, key, shell string) {
	for _, f := range s.shellFollows {
		switch {
		case f.provider != provider:
		case shell != "":
			if f.shell == shell {
				s.closeShellFollow(f)
			}
		case key == "" || f.key == key:
			s.forgetShellFollow(f)
		}
	}
}

func (s *State) followShell(ctx context.Context, p *Provider, f *shellFollow) {
	defer func() {
		s.mu.Lock()
		if current := s.providers[f.provider]; current == nil || current.epoch != f.epoch {
			s.forgetShellFollow(f)
		} else {
			// Kept for the call's result.
			s.closeShellFollow(f)
		}
		s.mu.Unlock()
	}()
	deadline := time.Now().Add(shellFollowLimit)
	info, err := p.shellInfo(ctx, f.directory, f.shell)
	if err != nil || str(info["status"]) != "running" {
		return
	}
	// The call is running: show it, and its command, before any output.
	if !s.emitShellOutput(f, str(info["command"]), "") {
		return
	}
	tick := time.NewTicker(shellFollowEvery)
	defer tick.Stop()
	cursor, failures := 0, 0
	tail := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-f.done:
			return
		case <-tick.C:
		}
		if time.Now().After(deadline) {
			return
		}
		read, err := p.shellOutput(ctx, f.directory, f.shell, cursor)
		if err != nil {
			var status *nativeHTTPError
			if failures++; failures >= shellFollowErrs || errors.As(err, &status) && status.status == http.StatusNotFound {
				return
			}
			continue
		}
		failures = 0
		if read.cursor < cursor {
			// The file started over: show what it holds now.
			tail = ""
		}
		cursor = read.cursor
		if read.size > cursor+shellReadBytes {
			// Far behind: only the end is shown, so skip to it and read it
			// now. A command that keeps printing this fast would otherwise
			// be far behind again at every look and never show anything.
			cursor, tail = read.size-4*shellTailRunes, ""
			if read, err = p.shellOutput(ctx, f.directory, f.shell, cursor); err != nil {
				continue
			}
			cursor = read.cursor
		}
		if read.output == "" {
			continue
		}
		next := shellTail(tail + read.output)
		if next == tail {
			continue
		}
		tail = next
		if !s.emitShellOutput(f, "", tail) {
			return
		}
	}
}

// emitShellOutput sends a running update of a follow; false once the follow
// or its Provider process ended.
func (s *State) emitShellOutput(f *shellFollow, command, output string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.providers[f.provider]
	if f.closed || current == nil || current.epoch != f.epoch {
		return false
	}
	if command != "" {
		f.command = command
	}
	update := obj{"key": f.key, "messageID": f.message, "call": f.call, "name": f.name, "status": "running", "summary": clippedText(f.command, 240)}
	if output != "" {
		f.tail = output
		update["output"] = output
		s.heardProgress(f.key)
	}
	s.emit(f.key, "tool-update", update)
	return true
}

// shellOutputSoFar adds to a conversation being read what its running shell
// calls have printed: Native's history has no output until a call ends, and
// the next update comes only when the command prints again.
func (s *State) shellOutputSoFar(key string, messages []historyMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.shellFollows {
		if f.key != key || f.tail == "" {
			continue
		}
		for i := range messages {
			for j := range messages[i].Parts {
				if part := &messages[i].Parts[j]; part.Call == f.call && part.Status == "running" && part.Output == "" {
					part.Output = f.tail
				}
			}
		}
	}
}

// shellTail is the end of a shell's output: at most shellTailRunes
// characters, from a line start when one is near, without a broken character.
func shellTail(text string) string {
	text = strings.ToValidUTF8(text, "�")
	if n := utf8.RuneCountInString(text); n > shellTailRunes {
		cut := 0
		for skip := n - shellTailRunes; skip > 0; skip-- {
			_, size := utf8.DecodeRuneInString(text[cut:])
			cut += size
		}
		text = text[cut:]
		if i := strings.IndexByte(text, '\n'); i >= 0 && i < len(text)-1 && i < 256 {
			text = text[i+1:]
		}
	}
	return strings.TrimLeft(text, "�")
}

type shellRead struct {
	output       string
	cursor, size int
}

func shellQuery(directory string, extra url.Values) string {
	q := url.Values{}
	if directory != "" {
		q.Set("location[directory]", directory)
	}
	for k, v := range extra {
		q[k] = v
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

func (p *Provider) shellInfo(ctx context.Context, directory, id string) (obj, error) {
	v, err := p.call(ctx, "GET", "/api/shell/"+url.PathEscape(id)+shellQuery(directory, nil), nil)
	if err != nil {
		return nil, err
	}
	info := object(p.unwrap(v))
	if info == nil || str(info["id"]) != id {
		return nil, errors.New("invalid native shell")
	}
	return info, nil
}

func (p *Provider) shellOutput(ctx context.Context, directory, id string, cursor int) (shellRead, error) {
	v, err := p.call(ctx, "GET", "/api/shell/"+url.PathEscape(id)+"/output"+shellQuery(directory, url.Values{
		"cursor": {strconv.Itoa(cursor)}, "limit": {strconv.Itoa(shellReadBytes)}}), nil)
	if err != nil {
		return shellRead{}, err
	}
	data := object(p.unwrap(v))
	output, ok1 := data["output"].(string)
	next, ok2 := data["cursor"].(float64)
	size, ok3 := data["size"].(float64)
	if !ok1 || !ok2 || !ok3 || next < 0 || size < 0 {
		return shellRead{}, errors.New("invalid native shell output")
	}
	return shellRead{output: output, cursor: int(next), size: int(size)}, nil
}

// runningShells lists the shell commands running in this workspace: a tool
// moved to the background keeps running after its session's run ended.
func (p *Provider) runningShells(ctx context.Context) ([]obj, error) {
	v, err := p.call(ctx, "GET", "/api/shell"+shellQuery(p.workspace, nil), nil)
	if locationGone(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	items, ok := p.unwrap(v).([]any)
	if !ok {
		return nil, errors.New("invalid native shell list")
	}
	var running []obj
	for _, raw := range items {
		if item := object(raw); str(item["status"]) == "running" {
			running = append(running, item)
		}
	}
	return running, nil
}

// shellSession is the Native session a shell belongs to, when it has one.
func shellSession(info obj) string {
	return str(object(info["metadata"])["sessionID"])
}

// mcpChanged tells the browsers that a Provider's MCP server changed, so an
// open extension list reads it again.
func (s *State) mcpChanged(p *Provider, server string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !p.nativeFeaturesVerified() {
		return
	}
	if current := s.providers[p.ID]; current == nil || current.epoch != p.epoch {
		return
	}
	s.emit("", "mcp", obj{"provider": p.ID, "server": clippedText(server, 200)})
}

// sessionControlRoutes are the Native session controls: a manual compaction
// and moving blocking tools to the background.
func (s *State) sessionControlRoutes(ctx context.Context, mux *http.ServeMux, lookup func(http.ResponseWriter, *http.Request) (Session, *Provider)) {
	mux.HandleFunc("POST /api/sessions/{key}/compact", func(w http.ResponseWriter, r *http.Request) {
		row, p, current, release := s.sessionControl(w, r, lookup, func(c *Provider) bool { return c.supportsCompaction() }, "이 Provider에서는 대화 압축을 쓸 수 없습니다.")
		if current == nil {
			return
		}
		defer release()
		// A compaction is a run of its own agent: checked like a prompt.
		if err := s.ensureProjectScope(ctx, p, row, nil); err != nil {
			refuseWithCode(w, codeProjectScopeUnverified, errProjectScopeUnverified.Error(), http.StatusConflict)
			return
		}
		s.mu.Lock()
		latest := s.sessions[row.Key]
		switch {
		case latest.Compaction.State == "running":
			s.mu.Unlock()
			http.Error(w, "이미 대화를 압축하고 있습니다.", http.StatusConflict)
			return
		case s.submitting[row.Key] || executing(latest.Status):
			s.mu.Unlock()
			http.Error(w, "실행 중에는 대화를 압축할 수 없습니다. 끝난 뒤 다시 시도하세요.", http.StatusConflict)
			return
		}
		// A compaction is a run. Like a prompt it is in flight from here
		// until Native reports the run, so a second request, a queued
		// prompt and unregistering the Project all see the session as busy.
		turn := s.markSubmittingLocked(row.Key)
		s.mu.Unlock()
		value, err := p.call(ctx, "POST", p.sessionPath(row.Native)+"/compact", obj{})
		if err != nil {
			if status := nativeStatus(err); status >= 400 && status < 500 {
				s.endSubmitting(row.Key, turn)
			} else {
				followed := *p
				go s.endSubmittingAfterWindow(&followed, row, turn, status != 0)
			}
			nativeError(w, err)
			return
		}
		followed := *p
		go s.endSubmittingOnceIdle(&followed, row, "", turn, time.Now())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(obj{"id": str(object(p.unwrap(value))["id"])})
	})
	mux.HandleFunc("POST /api/sessions/{key}/background", func(w http.ResponseWriter, r *http.Request) {
		row, p, current, release := s.sessionControl(w, r, lookup, func(c *Provider) bool { return c.supportsBackgroundTools() }, "이 Provider에서는 도구를 백그라운드로 옮길 수 없습니다.")
		if current == nil {
			return
		}
		defer release()
		// Native does nothing when no tool is blocking the run.
		if _, err := p.call(ctx, "POST", p.sessionPath(row.Native)+"/background", nil); err != nil {
			nativeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// sessionControl admits a session control request: its session, the
// Provider's admission, the state the browser saw and whether this process
// supports the requested session control.
func (s *State) sessionControl(w http.ResponseWriter, r *http.Request, lookup func(http.ResponseWriter, *http.Request) (Session, *Provider), supported func(*Provider) bool, refusal string) (Session, *Provider, *Provider, func()) {
	// Held like a prompt's: unregistering the Project waits for the request
	// and then sees the run it started.
	s.mu.Lock()
	projectID := s.sessions[r.PathValue("key")].Project
	s.mu.Unlock()
	lock := s.projectLock(projectID)
	if lock == nil {
		http.NotFound(w, r)
		return Session{}, nil, nil, nil
	}
	lock.RLock()
	row, p := lookup(w, r)
	if p == nil {
		lock.RUnlock()
		return row, nil, nil, nil
	}
	var in struct{ Epoch, Generation string }
	if r.ContentLength != 0 && !input(w, r, &in) {
		lock.RUnlock()
		return row, nil, nil, nil
	}
	current, release := s.admit(w, p.ID)
	if current == nil {
		lock.RUnlock()
		return row, nil, nil, nil
	}
	done := func() {
		release()
		lock.RUnlock()
	}
	if current.epoch != p.epoch || in.Epoch != "" && in.Epoch != current.epoch || in.Generation != "" && in.Generation != s.generation {
		done()
		http.Error(w, "Provider 상태가 변경되었습니다.", http.StatusConflict)
		return row, nil, nil, nil
	}
	if !supported(current) {
		done()
		http.Error(w, refusal, http.StatusConflict)
		return row, nil, nil, nil
	}
	return row, p, current, done
}
