package ade

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type ompToolMeta struct {
	Intent    string
	Locations []obj
}

type ompSessionState struct {
	ID            string
	ACPID         string
	Directory     string
	Title         string
	Model         string
	Agent         string
	Thinking      string
	CreatedMs     int64
	UpdatedMs     int64
	Loaded        bool
	options       acpChoices
	Active        bool
	ReadOnly      bool
	Metadata      obj
	Permissions   []any
	ContextUsed   int64
	ContextSize   int64
	ActiveMsgID   string
	activeEntry   string // its stored ID, known from its first tool call
	TurnID        string
	ActiveStepSet bool
	calls         map[string]ompCall // of the running turn
	plan          []any
	FilePath      string
	fileSought    bool
	ToolMeta      map[string]ompToolMeta
	toolKey       string // opens ez-code's tools for this session (toolBridge)
}

type ompACPAdapter struct {
	store    agentSessions
	cfg      Config
	agentDir string
	version  string
	proc     *gatedSubprocess
	hub      *providerSSEHub
	attn     *pendingAttentionStore
	logs     *nativeLogBuffer
	mux      *http.ServeMux

	media    agentMedia
	configMu sync.Mutex
	writeMu  sync.Mutex
	rpcMu    sync.Mutex
	nextID   atomic.Int64
	pending  map[int64]chan jsonRPCResponse

	mu           sync.Mutex
	models       []obj
	agents       []obj
	defaultModel string
	thinkingOpts []string
	sessions     map[string]*ompSessionState
	tools        *toolBridge // ez-code's tools, nil when the Provider gets none
}

type jsonRPCResponse struct {
	Result json.RawMessage
	Err    *jsonRPCError
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *jsonRPCError) Error() string {
	return fmt.Sprintf("ACP error %d: %s", e.Code, e.Message)
}

func startOMPACPProvider(ctx context.Context, c Config, workspace string, logs *nativeLogBuffer) (*Provider, error) {
	return startOMPACPProviderWithSurfaces(ctx, c, workspace, nil, logs)
}

func startOMPACPProviderWithSurfaces(ctx context.Context, c Config, workspace string, surfaces *surfaceBroker, logs *nativeLogBuffer) (*Provider, error) {
	if logs == nil {
		logs = newNativeLogBuffer()
	}
	agentDir := resolveAgentDir(c)
	if err := os.MkdirAll(agentDir, 0700); err != nil {
		return nil, err
	}
	if c.Management != "external" {
		if err := ensureProfileDirs(c.Profile); err != nil {
			return nil, err
		}
	}
	env, err := buildAgentEnv(c)
	if err != nil {
		return nil, err
	}
	cwd := workspace
	if cwd == "" {
		cwd = agentDir
	}
	proc, err := startGatedSubprocess(ctx, c, []string{"acp"}, cwd, env, logs)
	if err != nil {
		return nil, err
	}

	adapter := &ompACPAdapter{
		cfg:      c,
		agentDir: agentDir,
		version:  c.Version,
		proc:     proc,
		hub:      newProviderSSEHub(),
		attn:     newPendingAttentionStore(),
		logs:     logs,
		pending:  map[int64]chan jsonRPCResponse{},
		sessions: map[string]*ompSessionState{},
	}
	if err := adapter.store.open(c, surfaces); err != nil {
		proc.stop()
		return nil, err
	}
	adapter.buildRoutes()

	go adapter.readLoop(ctx)

	initCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	initRes, err := adapter.callRPC(initCtx, "initialize", obj{
		"protocolVersion": 1,
		"clientInfo":      obj{"name": "ez-code", "version": productVersion},
		"clientCapabilities": obj{
			"elicitation": obj{"form": obj{}},
		},
	})
	if err != nil {
		proc.stop()
		adapter.hub.close()
		return nil, fmt.Errorf("omp acp initialize: %w", err)
	}
	if info := object(initRes["agentInfo"]); info != nil {
		if v := strings.TrimSpace(str(info["version"])); v != "" {
			adapter.version = v
		}
	}
	caps := object(object(initRes["agentCapabilities"])["promptCapabilities"])
	adapter.media = agentMedia{Image: caps["image"] == true, Audio: caps["audio"] == true}
	if err := adapter.discoverCatalog(initCtx); err != nil {
		_, _ = logs.Write([]byte("[ez-code] omp acp catalog probe warning: " + err.Error() + "\n"))
	}

	files := map[string]agentMedia{}
	for _, m := range adapter.models {
		files[str(m["providerID"])+"/"+str(m["id"])] = adapter.media
	}
	p := &Provider{
		agentFiles:      files,
		Config:          c,
		upstream:        true,
		manageSessions:  true,
		jobSupport:      new(atomic.Int32),
		contextUsage:    new(atomic.Int32),
		recovery:        make(chan struct{}, 1),
		refreshRequests: make(chan *Provider, 8),
		catalog:         new(atomic.Pointer[nativeCatalog]),
		workspace:       workspace,
		startDirectory:  workspace,
		address:         "http://inprocess.omp-acp",
		password:        token(),
		epoch:           token()[:16],
		pid:             proc.pid,
		exited:          make(chan struct{}),
		logs:            logs,
		requests:        &uncontractedRequests{},
		client: &http.Client{
			Transport:     &inProcessTransport{handler: adapter.mux, hub: adapter.hub},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	if adapter.version != "" {
		p.Config.Version = adapter.version
	}
	if surfaces != nil && c.PluginPolicy != "disabled" {
		if bridge, err := surfaces.startMCPBridge(ctx, p); err == nil {
			adapter.mu.Lock()
			adapter.tools = bridge
			adapter.mu.Unlock()
			p.ezTools = true
		}
	}
	go func() {
		<-proc.exited
		adapter.attn.cancelAll()
		adapter.store.history.Store(nil)
		adapter.hub.close()
		close(p.exited)
	}()
	return p, nil
}

// sessionServers is what OMP opens a session in dir with, whether a new one, a
// stored one or a copy: ez-code's tools under a key of the session's own.
func (a *ompACPAdapter) sessionServers(dir, session string) (servers []obj, key string) {
	a.mu.Lock()
	tools := a.tools
	a.mu.Unlock()
	if tools == nil {
		return []obj{}, ""
	}
	key = tools.key(session, dir)
	return []obj{{
		"name": "ez-code-surface", "type": "http", "url": tools.url,
		"headers": []obj{{"name": "Authorization", "value": "Bearer " + key}},
	}}, key
}

func (a *ompACPAdapter) writeJSONLine(payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	_, err = a.proc.stdin.Write(raw)
	return err
}

func (a *ompACPAdapter) callRPC(ctx context.Context, method string, params obj) (obj, error) {
	id := a.nextID.Add(1)
	ch := make(chan jsonRPCResponse, 1)
	a.rpcMu.Lock()
	a.pending[id] = ch
	a.rpcMu.Unlock()
	defer func() {
		a.rpcMu.Lock()
		delete(a.pending, id)
		a.rpcMu.Unlock()
	}()
	if err := a.writeJSONLine(obj{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}); err != nil {
		return nil, err
	}
	select {
	case resp, ok := <-ch:
		if !ok {
			return nil, errors.New("omp acp process closed")
		}
		if resp.Err != nil {
			return nil, resp.Err
		}
		var out obj
		if len(resp.Result) > 0 {
			_ = json.Unmarshal(resp.Result, &out)
		}
		return out, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-a.proc.exited:
		return nil, errors.New("omp acp exited")
	}
}

func (a *ompACPAdapter) notifyRPC(method string, params obj) error {
	return a.writeJSONLine(obj{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

func (a *ompACPAdapter) readLoop(ctx context.Context) {
	defer func() {
		a.rpcMu.Lock()
		for id, ch := range a.pending {
			close(ch)
			delete(a.pending, id)
		}
		a.rpcMu.Unlock()
	}()
	reader := bufio.NewReaderSize(a.proc.stdout, 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(string(line))
			if trimmed != "" {
				a.handleLine(ctx, trimmed)
			}
		}
		if err != nil {
			if err != io.EOF {
				_, _ = a.logs.Write([]byte("[ez-code] omp acp stdout read error: " + err.Error() + "\n"))
			}
			return
		}
	}
}

func (a *ompACPAdapter) handleLine(ctx context.Context, line string) {
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Result json.RawMessage `json:"result"`
		Error  *jsonRPCError   `json:"error"`
	}
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		return
	}
	// Response to our RPC call
	if msg.Method == "" && len(msg.ID) > 0 {
		var id int64
		if json.Unmarshal(msg.ID, &id) == nil {
			a.rpcMu.Lock()
			ch := a.pending[id]
			a.rpcMu.Unlock()
			if ch != nil {
				select {
				case ch <- jsonRPCResponse{Result: msg.Result, Err: msg.Error}:
				default:
				}
			}
		}
		return
	}
	// Server-initiated RPC request (has both id and method)
	if msg.Method != "" && len(msg.ID) > 0 {
		var params obj
		_ = json.Unmarshal(msg.Params, &params)
		go a.handleServerRequest(ctx, msg.ID, msg.Method, params)
		return
	}
	// Server notification
	var params obj
	if json.Unmarshal(msg.Params, &params) != nil {
		return
	}
	switch msg.Method {
	case "session/update":
		a.handleSessionUpdate(params)
	case "_omp/retry/start":
		sid := a.publicSessionID(str(params["sessionId"]))
		if sid == "" {
			return
		}
		attempt, _ := params["attempt"].(float64)
		delayMs, _ := params["delayMs"].(float64)
		a.hub.emit("session.retry.scheduled", sid, obj{
			"sessionID": sid,
			"attempt":   attempt,
			"at":        float64(time.Now().UnixMilli() + int64(delayMs)),
			"error":     obj{"message": clippedText(str(params["errorMessage"]), 300)},
		})
	case "_omp/retry/end":
		sid := a.publicSessionID(str(params["sessionId"]))
		if sid == "" {
			return
		}
		if ok, _ := params["success"].(bool); ok {
			a.hub.emit("session.step.started", sid, obj{"sessionID": sid})
		} else if finalErr := strings.TrimSpace(str(params["finalError"])); finalErr != "" {
			a.hub.emit("session.step.failed", sid, obj{"sessionID": sid, "error": obj{"message": clippedText(finalErr, 512)}})
		}
	case "_omp/compaction/start":
		sid := a.publicSessionID(str(params["sessionId"]))
		if sid == "" {
			return
		}
		reason := str(params["reason"])
		if reason == "" {
			reason = str(params["action"])
		}
		a.hub.emit("session.compaction.started", sid, obj{"sessionID": sid, "reason": reason})
	case "_omp/compaction/end":
		sid := a.publicSessionID(str(params["sessionId"]))
		if sid == "" {
			return
		}
		reason := str(params["action"])
		aborted, _ := params["aborted"].(bool)
		errMsg := strings.TrimSpace(str(params["errorMessage"]))
		if aborted || errMsg != "" {
			if errMsg == "" {
				errMsg = "컴팩션이 중단되었습니다."
			}
			a.hub.emit("session.compaction.failed", sid, obj{
				"sessionID": sid,
				"reason":    reason,
				"error":     obj{"message": clippedText(errMsg, 300)},
			})
		} else {
			a.hub.emit("session.compaction.ended", sid, obj{"sessionID": sid, "reason": reason})
		}
	}
}

func (a *ompACPAdapter) handleServerRequest(ctx context.Context, rawID json.RawMessage, method string, params obj) {
	var idAny any
	_ = json.Unmarshal(rawID, &idAny)
	switch method {
	case "session/request_permission":
		a.handlePermissionRequest(ctx, idAny, params)
	case "elicitation/create":
		a.handleElicitationRequest(ctx, idAny, params)
	default:
		_ = a.writeJSONLine(obj{
			"jsonrpc": "2.0",
			"id":      idAny,
			"error":   obj{"code": -32601, "message": "method not supported: " + method},
		})
	}
}

func (a *ompACPAdapter) handlePermissionRequest(ctx context.Context, idAny any, params obj) {
	sid := a.publicSessionID(str(params["sessionId"]))
	toolCall := object(params["toolCall"])
	title := str(toolCall["title"])
	if title == "" {
		title = str(toolCall["name"])
	}
	if title == "" {
		title = "도구 실행 승인"
	}
	options := rows(params["options"])
	var allowOnceID, allowAlwaysID, rejectID string
	for _, rawOpt := range options {
		opt := object(rawOpt)
		oid := str(opt["optionId"])
		kind := str(opt["kind"])
		switch kind {
		case "allow_once":
			if allowOnceID == "" {
				allowOnceID = oid
			}
		case "allow_always":
			if allowAlwaysID == "" {
				allowAlwaysID = oid
			}
		case "reject_once", "reject_always":
			if rejectID == "" {
				rejectID = oid
			}
		}
	}
	if allowOnceID == "" && len(options) > 0 {
		allowOnceID = str(object(options[0])["optionId"])
	}
	resources := []string{}
	if rawInput := object(toolCall["rawInput"]); rawInput != nil {
		if b, err := json.Marshal(rawInput); err == nil && len(b) > 2 {
			resources = append(resources, clippedText(string(b), 512))
		}
	}
	if len(resources) == 0 {
		resources = []string{title}
	}
	a.mu.Lock()
	dir := ""
	if sess := a.sessions[sid]; sess != nil {
		dir = sess.Directory
	}
	a.mu.Unlock()
	reqID := "acp-perm-" + token()[:12]
	payload := obj{
		"id":        reqID,
		"sessionID": sid,
		"action":    title,
		"resources": resources,
	}
	if allowAlwaysID != "" {
		payload["save"] = resources
	}
	replyCh := a.attn.add(&pendingAttentionItem{
		ID:        reqID,
		SessionID: sid,
		Directory: dir,
		Kind:      "permission",
		Payload:   payload,
	})
	a.hub.emit("permission.asked", sid, payload)
	defer a.attn.remove(reqID)

	var ans pendingAttentionAnswer
	select {
	case ans = <-replyCh:
	case <-ctx.Done():
		ans = pendingAttentionAnswer{Action: "reject"}
	}
	a.hub.emit("permission.replied", sid, obj{"id": reqID, "sessionID": sid, "decision": ans.Action})

	var outcome obj
	switch ans.Action {
	case "once":
		if allowOnceID != "" {
			outcome = obj{"outcome": "selected", "optionId": allowOnceID}
		}
	case "always":
		if allowAlwaysID != "" {
			outcome = obj{"outcome": "selected", "optionId": allowAlwaysID}
		} else if allowOnceID != "" {
			outcome = obj{"outcome": "selected", "optionId": allowOnceID}
		}
	default:
		if rejectID != "" {
			outcome = obj{"outcome": "selected", "optionId": rejectID}
		}
	}
	if outcome == nil {
		outcome = obj{"outcome": "cancelled"}
	}
	_ = a.writeJSONLine(obj{
		"jsonrpc": "2.0",
		"id":      idAny,
		"result":  obj{"outcome": outcome},
	})
}

func (a *ompACPAdapter) handleElicitationRequest(ctx context.Context, idAny any, params obj) {
	sid := a.publicSessionID(str(params["sessionId"]))
	title := strings.TrimSpace(str(params["message"]))
	if title == "" {
		title = "입력 요청"
	}
	schema := object(params["requestedSchema"])
	props := object(schema["properties"])
	reqSet := map[string]bool{}
	for _, r := range rows(schema["required"]) {
		if k := str(r); k != "" {
			reqSet[k] = true
		}
	}
	propKeys := make([]string, 0, len(props))
	for k := range props {
		propKeys = append(propKeys, k)
	}
	slices.Sort(propKeys)

	propTypes := map[string]string{}
	fields := make([]obj, 0, len(propKeys))
	for _, key := range propKeys {
		prop := object(props[key])
		if prop == nil {
			continue
		}
		pType := str(prop["type"])
		if pType == "" {
			pType = "string"
		}
		propTypes[key] = pType
		fTitle := strings.TrimSpace(str(prop["title"]))
		if fTitle == "" {
			fTitle = key
		}
		field := obj{
			"key":         key,
			"type":        pType,
			"title":       fTitle,
			"description": str(prop["description"]),
			"required":    reqSet[key],
		}
		if def, ok := prop["default"]; ok && def != nil {
			field["default"] = def
		}
		var opts []obj
		for _, rawEnum := range rows(prop["enum"]) {
			if s := str(rawEnum); s != "" {
				opts = append(opts, obj{"value": s, "label": s})
			}
		}
		if len(opts) == 0 {
			for _, rawOne := range rows(prop["oneOf"]) {
				item := object(rawOne)
				if item == nil {
					continue
				}
				val := str(item["const"])
				if val == "" {
					continue
				}
				lbl := str(item["title"])
				if lbl == "" {
					lbl = val
				}
				opts = append(opts, obj{"value": val, "label": lbl})
			}
		}
		if len(opts) > 0 {
			field["options"] = opts
		}
		fields = append(fields, field)
	}
	if len(fields) == 0 {
		fields = []obj{{"key": "value", "type": "string", "title": title, "description": "", "required": false}}
		propTypes["value"] = "string"
	}

	a.mu.Lock()
	dir := ""
	if sess := a.sessions[sid]; sess != nil {
		dir = sess.Directory
	}
	a.mu.Unlock()

	reqID := "acp-form-" + token()[:12]
	payload := obj{
		"id":        reqID,
		"sessionID": sid,
		"title":     clippedText(title, 240),
		"fields":    fields,
	}
	replyCh := a.attn.add(&pendingAttentionItem{
		ID:        reqID,
		SessionID: sid,
		Directory: dir,
		Kind:      "form",
		Payload:   payload,
	})
	a.hub.emit("form.created", sid, payload)
	defer a.attn.remove(reqID)

	select {
	case ans := <-replyCh:
		if ans.Action == "reject" {
			a.hub.emit("form.cancelled", sid, obj{"id": reqID, "sessionID": sid})
			_ = a.writeJSONLine(obj{
				"jsonrpc": "2.0",
				"id":      idAny,
				"result":  obj{"action": "decline"},
			})
			return
		}
		content := obj{}
		for k, v := range ans.Answers {
			switch propTypes[k] {
			case "boolean":
				switch bv := v.(type) {
				case bool:
					content[k] = bv
				case string:
					content[k] = strings.EqualFold(strings.TrimSpace(bv), "true") || bv == "1" || strings.EqualFold(strings.TrimSpace(bv), "yes")
				default:
					content[k] = false
				}
			case "number", "integer":
				switch nv := v.(type) {
				case float64:
					content[k] = nv
				case string:
					if parsed, err := strconv.ParseFloat(strings.TrimSpace(nv), 64); err == nil {
						content[k] = parsed
					} else {
						content[k] = nv
					}
				default:
					content[k] = v
				}
			default:
				content[k] = v
			}
		}
		a.hub.emit("form.replied", sid, obj{"id": reqID, "sessionID": sid})
		_ = a.writeJSONLine(obj{
			"jsonrpc": "2.0",
			"id":      idAny,
			"result":  obj{"action": "accept", "content": content},
		})
	case <-ctx.Done():
		a.hub.emit("form.cancelled", sid, obj{"id": reqID, "sessionID": sid})
		_ = a.writeJSONLine(obj{
			"jsonrpc": "2.0",
			"id":      idAny,
			"result":  obj{"action": "cancel"},
		})
	}
}

func (a *ompACPAdapter) publicSessionID(id string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if session := a.sessions[id]; session != nil {
		return session.ID
	}
	return id
}

func (a *ompACPAdapter) handleSessionUpdate(params obj) {
	sid := str(params["sessionId"])
	update := object(params["update"])
	if sid == "" || update == nil {
		return
	}
	kind, callID := str(update["sessionUpdate"]), str(update["toolCallId"])
	var entry storedMessage
	if kind == "tool_call" {
		entry = a.storedCall(sid, callID)
	}

	a.mu.Lock()
	sess := a.sessions[sid]
	if sess == nil {
		a.mu.Unlock()
		return
	}
	sid = sess.ID
	if kind == "config_option_update" && sess.options != nil {
		sess.options = acpOptions(update)
	}
	// session/load replays old chunks and tools before the first prompt.
	// Preserve tool locations for history, but never stream them as a new turn.
	if !sess.Active {
		switch kind {
		case "user_message_chunk", "agent_thought_chunk", "agent_message_chunk", "tool_call", "tool_call_update":
			a.mu.Unlock()
			if kind == "tool_call" || kind == "tool_call_update" {
				a.recordACPToolMeta(sid, callID, update)
			}
			return
		}
	}
	var msgID, tool string
	emitStep, learned := false, false
	turn := sess.TurnID
	if sess.Active {
		sess.UpdatedMs = time.Now().UnixMilli()
		switch kind {
		case "agent_thought_chunk", "agent_message_chunk":
			// A user_message_chunk has an ID too: that of a note OMP put
			// into the conversation, not of the answer.
			if id := str(update["messageId"]); id != "" && id != sess.ActiveMsgID {
				sess.beginMessage(id)
			}
			msgID = sess.ActiveMsgID
		case "tool_call":
			tool = ompToolName(update)
			msgID, learned = sess.callMessage(entry)
			if sess.calls == nil {
				sess.calls = map[string]ompCall{}
			}
			sess.calls[callID] = ompCall{message: msgID, name: tool}
		case "tool_call_update":
			msgID = sess.ActiveMsgID
			if call, ok := sess.calls[callID]; ok {
				msgID, tool = call.message, call.name
			}
		}
		if kind != "tool_call_update" && msgID != "" && !sess.ActiveStepSet {
			sess.ActiveStepSet, emitStep = true, true
		}
	}
	a.mu.Unlock()

	if emitStep || learned {
		a.store.step(sid, turn, msgID, entry.id)
	}
	if emitStep {
		a.hub.emit("session.step.started", sid, obj{"sessionID": sid, "assistantMessageID": msgID})
	}

	switch kind {
	case "agent_thought_chunk":
		text := str(object(update["content"])["text"])
		if text != "" && msgID != "" {
			a.hub.emit("session.reasoning.delta", sid, obj{
				"sessionID":          sid,
				"assistantMessageID": msgID,
				"delta":              text,
			})
		}
	case "agent_message_chunk":
		text := str(object(update["content"])["text"])
		if text != "" && msgID != "" {
			a.hub.emit("session.text.delta", sid, obj{
				"sessionID":          sid,
				"assistantMessageID": msgID,
				"delta":              text,
			})
		}
	case "user_message_chunk":
		if text := strings.TrimSpace(str(object(update["content"])["text"])); text != "" {
			a.hub.emit("session.notice", sid, obj{"sessionID": sid, "level": "info", "message": text, "source": "omp"})
		}
	case "plan":
		entries := nonNilSlice(rows(update["entries"]))
		if ompReminder(sess.plan, entries) {
			return
		}
		sess.plan = entries // only the reader of OMP's output uses it
		a.hub.emit("session.plan.updated", sid, obj{"sessionID": sid, "entries": entries})
	case "tool_call":
		payload := obj{
			"sessionID":          sid,
			"assistantMessageID": msgID,
			"id":                 callID,
			"name":               tool,
			"input":              update["rawInput"],
		}
		if title := strings.TrimSpace(str(update["title"])); title != "" {
			payload["title"] = title
		}
		if meta := a.recordACPToolMeta(sid, callID, update); len(meta) > 0 {
			payload["metadata"] = meta
		}
		a.hub.emit("session.tool.called", sid, payload)
	case "tool_call_update":
		payload := obj{
			"sessionID":          sid,
			"assistantMessageID": msgID,
			"id":                 callID,
			"name":               tool,
		}
		if meta := a.recordACPToolMeta(sid, callID, update); len(meta) > 0 {
			payload["metadata"] = meta
		}
		text := extractACPContentText(update["content"])
		if agents := ompSubagents(update); len(agents) > 0 {
			a.hub.emit("session.subagent.updated", sid, obj{"sessionID": sid, "assistantMessageID": msgID, "id": callID, "agents": agents})
		}
		switch str(update["status"]) {
		case "completed":
			payload["output"] = text
			a.hub.emit("session.tool.success", sid, payload)
		case "failed":
			payload["error"] = text
			a.hub.emit("session.tool.failed", sid, payload)
		default:
			payload["output"] = text
			a.hub.emit("session.tool.progress", sid, payload)
		}
	case "usage_update":
		used, _ := update["used"].(float64)
		size, _ := update["size"].(float64)
		a.mu.Lock()
		if sess := a.sessions[sid]; sess != nil {
			sess.ContextUsed = int64(used)
			sess.ContextSize = int64(size)
		}
		a.mu.Unlock()
	case "session_info_update":
		title := strings.TrimSpace(str(update["title"]))
		a.mu.Lock()
		if sess := a.sessions[sid]; sess != nil {
			if title != "" {
				sess.Title = title
			}
			if ts := parseISOOrMs(update["updatedAt"]); ts > 0 {
				sess.UpdatedMs = ts
			}
		}
		a.mu.Unlock()
		if title != "" {
			a.hub.emit("session.updated", sid, obj{"sessionID": sid, "title": title})
		}
	}
}

// ompToolName is the tool's own name, which the stored message uses as well.
// Before 19.8 a call had only its kind and title.
func ompToolName(update obj) string {
	for _, key := range []string{"name", "kind"} {
		if name := strings.TrimSpace(str(update[key])); name != "" {
			return name
		}
	}
	if title := strings.TrimSpace(str(update["title"])); telemetryToolName.MatchString(title) {
		return title
	}
	return "tool"
}

func extractACPContentText(v any) string {
	var parts []string
	for _, item := range rows(v) {
		m := object(item)
		if inner := object(m["content"]); inner != nil {
			if t := str(inner["text"]); t != "" {
				parts = append(parts, t)
			}
		} else if t := str(m["text"]); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n")
}

func (a *ompACPAdapter) discoverCatalog(ctx context.Context) error {
	meta := readAgentModelMetadata(a.agentDir)
	probeDir, err := os.MkdirTemp("", "ez-omp-catalog-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(probeDir)

	var configOpts []any
	res, err := a.callRPC(ctx, "session/new", obj{
		"cwd":        probeDir,
		"mcpServers": []any{},
	})
	if err == nil {
		configOpts = rows(res["configOptions"])
		if sid := str(res["sessionId"]); sid != "" {
			_, _ = a.callRPC(ctx, "session/close", obj{"sessionId": sid})
			if f := findAgentSessionFile(sessionStorage(a.cfg), sid); f != "" {
				_ = os.Remove(f)
				_ = os.Remove(filepath.Join(filepath.Dir(f), "."+filepath.Base(f)+".lock.os"))
				_ = os.Remove(filepath.Dir(f))
			}
		}
	}

	agents := []obj{}
	var thinking []string
	models := []obj{}
	seenModels := map[string]bool{}
	var defaultModel string

	for _, rawOpt := range configOpts {
		opt := object(rawOpt)
		switch str(opt["id"]) {
		case "mode":
			for _, rawChoice := range rows(opt["options"]) {
				ch := object(rawChoice)
				if v := str(ch["value"]); v != "" {
					agents = append(agents, obj{"id": v, "mode": "primary", "hidden": false})
				}
			}
		case "thinking":
			for _, rawChoice := range rows(opt["options"]) {
				ch := object(rawChoice)
				if v := str(ch["value"]); v != "" {
					thinking = append(thinking, v)
				}
			}
		case "model":
			if cur := str(opt["currentValue"]); strings.Contains(cur, "/") {
				defaultModel = cur
			}
			for _, rawChoice := range rows(opt["options"]) {
				ch := object(rawChoice)
				val := str(ch["value"])
				prov, id := splitModelID(val)
				if prov == "" || id == "" || seenModels[val] {
					continue
				}
				seenModels[val] = true
				mObj := obj{"providerID": prov, "id": id, "enabled": true}
				if mm, ok := meta[val]; ok && mm.ContextWindow > 0 {
					mObj["limit"] = obj{"context": float64(mm.ContextWindow)}
				}
				models = append(models, mObj)
			}
		}
	}
	if !seenModels[defaultModel] {
		defaultModel = ""
	}
	variantObjs := make([]any, 0, len(thinking))
	for _, t := range thinking {
		variantObjs = append(variantObjs, obj{"id": t})
	}
	for _, m := range models {
		m["variants"] = variantObjs
	}

	a.mu.Lock()
	a.models = models
	a.agents = agents
	a.defaultModel = defaultModel
	a.thinkingOpts = thinking
	a.mu.Unlock()
	return err
}

func (a *ompACPAdapter) sessionObj(s *ompSessionState) obj {
	prov, mid := splitModelID(s.Model)
	out := obj{
		"id":       s.ID,
		"title":    a.store.name(s.ID, s.Title),
		"agent":    s.Agent,
		"location": obj{"directory": s.Directory},
		"time":     obj{"created": float64(s.CreatedMs), "updated": float64(s.UpdatedMs)},
	}
	if prov != "" && mid != "" {
		m := obj{"providerID": prov, "id": mid}
		if s.Thinking != "" {
			m["variant"] = s.Thinking
		}
		out["model"] = m
	}
	if s.Metadata != nil {
		out["metadata"] = s.Metadata
	}
	if s.Permissions != nil {
		out["permissions"] = s.Permissions
	}
	return out
}

func (a *ompACPAdapter) getOrLoadSessionState(sid string) *ompSessionState {
	a.mu.Lock()
	if s := a.sessions[sid]; s != nil {
		cp := *s
		a.mu.Unlock()
		return &cp
	}
	a.mu.Unlock()
	native := sid
	if v, ok := a.store.settings.Load(sid); ok {
		native = v.(agentSettings).native
	}
	file := findAgentSessionFile(sessionStorage(a.cfg), native)
	if file == "" {
		return nil
	}
	parsed, err := readJSONLFile(file, summaryOnly)
	if err != nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.sessions[sid]; s != nil {
		cp := *s
		return &cp
	}
	s := a.fromDisk(parsed.Summary)
	a.sessions[s.ID] = s
	a.sessions[s.acpSessionID()] = s
	cp := *s
	return &cp
}

func (s *ompSessionState) acpSessionID() string {
	if s.ACPID != "" {
		return s.ACPID
	}
	return s.ID
}

func nonNilSlice[T any](in []T) []T {
	if in == nil {
		return []T{}
	}
	return in
}

func (a *ompACPAdapter) buildRoutes() {
	mux := http.NewServeMux()
	a.mux = mux

	registerAdapterRoute(mux, "GET", "/api/info", func(w http.ResponseWriter, _ *http.Request) {
		writeWrappedJSON(w, obj{"version": a.version, "protocol": protocolOMPACP})
	})

	registerAdapterRoute(mux, "GET", "/api/model", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.Lock()
		models := slices.Clone(a.models)
		a.mu.Unlock()
		writeWrappedJSON(w, models)
	})

	registerAdapterRoute(mux, "GET", "/api/agent", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.Lock()
		agents := slices.Clone(a.agents)
		a.mu.Unlock()
		writeWrappedJSON(w, agents)
	})

	registerAdapterRoute(mux, "GET", "/api/config", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.Lock()
		def := a.defaultModel
		a.mu.Unlock()
		writeAdapterConfig(w, def, true) // OMP comes with a to-do tool
	})

	registerAdapterRoute(mux, "GET", "/api/session/active", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.Lock()
		active := obj{}
		for _, s := range a.sessions {
			if s.Active {
				active[s.ID] = obj{"type": "busy"}
			}
		}
		a.mu.Unlock()
		writeWrappedJSON(w, active)
	})

	registerAdapterRoute(mux, "GET", "/api/session", func(w http.ResponseWriter, r *http.Request) {
		dir := r.URL.Query().Get("directory")
		if dir == "" {
			dir = r.URL.Query().Get("location[directory]")
		}
		normDir := ""
		if dir != "" {
			normDir = resolveExistingPath(dir)
		}
		a.store.mutations.Lock()
		defer a.store.mutations.Unlock()
		disk, err := a.store.list(sessionStorage(a.cfg), dir)
		if err != nil {
			http.Error(w, "세션 저장소를 읽을 수 없습니다.", http.StatusBadGateway)
			return
		}
		byID := map[string]obj{}
		a.mu.Lock()
		for _, d := range disk {
			if live := a.sessions[d.ID]; live != nil {
				if live.Title == "" || live.Title == "새 세션" {
					live.Title = d.Title
				}
				if d.UpdatedMs > live.UpdatedMs {
					live.UpdatedMs = d.UpdatedMs
				}
				if d.Model != "" && live.Model == "" {
					live.Model = d.Model
				}
				live.FilePath = d.FilePath
				byID[live.ID] = a.sessionObj(live)
			} else {
				s := a.fromDisk(d)
				a.sessions[s.ID] = s
				a.sessions[d.ID] = s
				byID[s.ID] = a.sessionObj(s)
			}
		}
		for id, s := range a.sessions {
			if _, ok := byID[id]; ok || id != s.ID {
				continue
			}
			if normDir != "" && s.Directory != "" && resolveExistingPath(s.Directory) != normDir {
				continue
			}
			byID[id] = a.sessionObj(s)
		}
		a.mu.Unlock()
		list := make([]obj, 0, len(byID))
		for _, item := range byID {
			list = append(list, item)
		}
		writeWrappedJSON(w, list)
	})

	registerAdapterRoute(mux, "POST", "/api/session", func(w http.ResponseWriter, r *http.Request) {
		var body obj
		if err := decodeBodyJSON(r, &body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		dir := str(object(body["location"])["directory"])
		if dir == "" {
			dir = a.agentDir
		}
		title := strings.TrimSpace(str(body["title"]))
		if title == "" {
			title = "새 세션"
		}
		agent := str(body["agent"])

		modelRef := object(body["model"])
		modelFull := ""
		if pID, mID := str(modelRef["providerID"]), str(modelRef["id"]); pID != "" && mID != "" {
			modelFull = pID + "/" + mID
		}
		meta := object(body["metadata"])
		readOnly := meta != nil && meta["ezCodeReadOnlyReview"] == true
		if readOnly {
			agent = "plan"
		}

		servers, key := a.sessionServers(dir, "")
		kept := false
		defer func() {
			if !kept {
				a.tools.forget(key)
			}
		}()
		res, err := a.callRPC(r.Context(), "session/new", obj{"cwd": dir, "mcpServers": servers})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		sid := str(res["sessionId"])
		if !nativeID(sid) {
			http.Error(w, "omp acp did not return sessionId", http.StatusBadGateway)
			return
		}
		choices := acpOptions(res)
		if agent == "" {
			agent = choices["mode"].current
		}
		if modelFull == "" && modelRef == nil {
			modelFull = choices["model"].current
		}
		now := time.Now().UnixMilli()
		s := &ompSessionState{
			ID:          sid,
			ACPID:       sid,
			Directory:   dir,
			Title:       title,
			Model:       modelFull,
			Thinking:    str(modelRef["variant"]),
			Agent:       agent,
			CreatedMs:   now,
			UpdatedMs:   now,
			Loaded:      true,
			ReadOnly:    readOnly,
			Metadata:    meta,
			Permissions: rows(body["permissions"]),
			FilePath:    findAgentSessionFile(sessionStorage(a.cfg), sid),
			toolKey:     key,
		}
		// If caller supplied an explicit review ID, honor it for read-only review verification.
		if explicitID := str(body["id"]); explicitID != "" && readOnly {
			s.ID = explicitID
		}
		s.options, err = a.selectConfig(r.Context(), sid, choices, s.settings())
		if err == nil {
			err = a.store.saveSettings(r.Context(), s.settings())
		}
		if err != nil {
			a.closeUnconfirmed(sid)
			rejectAgentSelection(w)
			return
		}
		a.tools.bind(key, s.ID)
		kept = true
		a.mu.Lock()
		a.sessions[s.ID] = s
		if s.ID != sid {
			a.sessions[sid] = s
		}
		out := a.sessionObj(s)
		a.mu.Unlock()
		a.hub.emit("session.created", s.ID, obj{"info": out})
		writeWrappedJSON(w, out)
	})

	registerAdapterRoute(mux, "GET", "/api/session/{id}", func(w http.ResponseWriter, r *http.Request) {
		sid := r.PathValue("id")
		s := a.getOrLoadSessionState(sid)
		if s == nil {
			http.NotFound(w, r)
			return
		}
		writeWrappedJSON(w, a.sessionObj(s))
	})

	registerAdapterRoute(mux, "PATCH", "/api/session/{id}", func(w http.ResponseWriter, r *http.Request) {
		a.store.mutations.Lock()
		defer a.store.mutations.Unlock()
		sid := r.PathValue("id")
		s := a.getOrLoadSessionState(sid)
		if s == nil {
			http.NotFound(w, r)
			return
		}
		var body obj
		if err := decodeBodyJSON(r, &body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		title := strings.TrimSpace(str(body["title"]))
		if title != "" {
			if err := a.store.rename(r.Context(), sid, title); err != nil {
				http.Error(w, "세션 이름을 저장할 수 없습니다.", http.StatusInternalServerError)
				return
			}
		}
		a.mu.Lock()
		live := a.sessions[sid]
		if live == nil {
			live = s
			a.sessions[sid] = live
		}
		if title != "" {
			live.Title = title
		}
		if perms := rows(body["permissions"]); perms != nil {
			live.Permissions = perms
		}
		if meta := object(body["metadata"]); meta != nil {
			live.Metadata = meta
		}
		live.UpdatedMs = time.Now().UnixMilli()
		out := a.sessionObj(live)
		a.mu.Unlock()
		a.hub.emit("session.updated", sid, obj{"title": out["title"], "info": out})
		writeWrappedJSON(w, out)
	})

	registerAdapterRoute(mux, "DELETE", "/api/session/{id}", func(w http.ResponseWriter, r *http.Request) {
		a.store.mutations.Lock()
		defer a.store.mutations.Unlock()
		sid := r.PathValue("id")
		s := a.getOrLoadSessionState(sid)
		if s == nil {
			http.NotFound(w, r)
			return
		}
		if s.Active {
			http.Error(w, "작업 중인 세션입니다.", http.StatusConflict)
			return
		}
		native := s.acpSessionID()
		if s.Loaded {
			if _, err := a.callRPC(r.Context(), "session/close", obj{"sessionId": native}); err != nil {
				agentDeleteError(w)
				return
			}
			a.mu.Lock()
			if live := a.sessions[sid]; live != nil {
				live.Loaded = false
				a.tools.forget(live.toolKey)
				live.toolKey = ""
			}
			a.mu.Unlock()
		}
		if err := removeAgentHistory(sessionStorage(a.cfg), native, s.Directory, s.FilePath); err != nil {
			agentDeleteError(w)
			return
		}
		a.attn.cancelSession(sid)
		a.mu.Lock()
		delete(a.sessions, sid)
		delete(a.sessions, native)
		a.mu.Unlock()
		a.store.titles.Delete(sid)
		a.store.forgetSettings(sid)
		a.store.history.Store(nil)
		a.hub.emit("session.deleted", sid, obj{"sessionID": sid})
		w.WriteHeader(http.StatusNoContent)
	})

	registerAdapterRoute(mux, "POST", "/api/session/{id}/model", func(w http.ResponseWriter, r *http.Request) {
		sid := r.PathValue("id")
		s := a.getOrLoadSessionState(sid)
		if s == nil {
			http.NotFound(w, r)
			return
		}
		var body obj
		if err := decodeBodyJSON(r, &body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		modelRef := object(body["model"])
		prov, mid := str(modelRef["providerID"]), str(modelRef["id"])
		variant := str(modelRef["variant"])
		s.Model = prov + "/" + mid
		s.Thinking = variant
		if err := a.applyConfig(r.Context(), s, true); err != nil {
			rejectAgentSelection(w)
			return
		}
		a.hub.emit("session.model.selected", sid, obj{"sessionID": sid, "model": modelRef})
		w.WriteHeader(http.StatusNoContent)
	})

	registerAdapterRoute(mux, "POST", "/api/session/{id}/agent", func(w http.ResponseWriter, r *http.Request) {
		sid := r.PathValue("id")
		s := a.getOrLoadSessionState(sid)
		if s == nil {
			http.NotFound(w, r)
			return
		}
		var body obj
		if err := decodeBodyJSON(r, &body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		agent := str(body["agent"])
		s.Agent = agent
		if err := a.applyConfig(r.Context(), s, true); err != nil {
			rejectAgentSelection(w)
			return
		}
		a.hub.emit("session.agent.selected", sid, obj{"sessionID": sid, "agent": agent})
		w.WriteHeader(http.StatusNoContent)
	})

	registerAdapterRoute(mux, "POST", "/api/session/{id}/prompt", func(w http.ResponseWriter, r *http.Request) {
		a.handlePromptRequest(w, r, false)
	})

	registerAdapterRoute(mux, "POST", "/api/session/{id}/command", func(w http.ResponseWriter, r *http.Request) {
		a.handlePromptRequest(w, r, true)
	})

	registerAdapterRoute(mux, "POST", "/api/session/{id}/interrupt", func(w http.ResponseWriter, r *http.Request) {
		sid := r.PathValue("id")
		s := a.getOrLoadSessionState(sid)
		if s == nil {
			http.NotFound(w, r)
			return
		}
		a.attn.cancelSession(sid)
		_ = a.notifyRPC("session/cancel", obj{"sessionId": s.acpSessionID()})
		w.WriteHeader(http.StatusNoContent)
	})

	registerAdapterRoute(mux, "POST", "/api/session/{id}/fork", func(w http.ResponseWriter, r *http.Request) {
		sid := r.PathValue("id")
		s := a.getOrLoadSessionState(sid)
		if s == nil {
			http.NotFound(w, r)
			return
		}
		if err := a.ensureACPSessionLoaded(r.Context(), s); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		servers, key := a.sessionServers(s.Directory, "")
		kept := false
		defer func() {
			if !kept {
				a.tools.forget(key)
			}
		}()
		res, err := a.callRPC(r.Context(), "session/fork", obj{"sessionId": s.acpSessionID(), "cwd": s.Directory, "mcpServers": servers})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		newID := str(res["sessionId"])
		if !nativeID(newID) || newID == s.acpSessionID() {
			http.Error(w, "fork did not return sessionId", http.StatusBadGateway)
			return
		}
		now := time.Now().UnixMilli()
		forked := &ompSessionState{
			ID:        newID,
			Directory: s.Directory,
			Title:     s.Title + " (분기)",
			Model:     s.Model,
			Agent:     s.Agent,
			Thinking:  s.Thinking,
			CreatedMs: now,
			UpdatedMs: now,
			Loaded:    true,
			FilePath:  findAgentSessionFile(sessionStorage(a.cfg), newID),
			toolKey:   key,
		}
		forked.options, err = a.selectConfig(r.Context(), newID, acpOptions(res), forked.settings())
		if err == nil {
			err = a.store.saveSettings(r.Context(), forked.settings())
		}
		if err != nil {
			a.closeUnconfirmed(newID)
			rejectAgentSelection(w)
			return
		}
		a.tools.bind(key, newID)
		kept = true
		a.mu.Lock()
		a.sessions[newID] = forked
		out := a.sessionObj(forked)
		a.mu.Unlock()
		a.hub.emit("session.created", newID, obj{"info": out})
		writeWrappedJSON(w, out)
	})

	registerAdapterRoute(mux, "POST", "/api/session/{id}/compact", func(w http.ResponseWriter, r *http.Request) {
		sid := r.PathValue("id")
		s := a.getOrLoadSessionState(sid)
		if s == nil {
			http.NotFound(w, r)
			return
		}
		if err := a.ensureACPSessionLoaded(r.Context(), s); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		// Trigger OMP built-in /compact command via session/prompt.
		a.hub.emit("session.compaction.started", sid, obj{"reason": "manual"})
		go func() {
			bgCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			_, err := a.callRPC(bgCtx, "session/prompt", obj{
				"sessionId": s.acpSessionID(),
				"prompt":    []obj{{"type": "text", "text": "/compact"}},
			})
			if err != nil {
				a.hub.emit("session.compaction.failed", sid, obj{"reason": "manual", "error": obj{"message": err.Error()}})
			} else {
				a.hub.emit("session.compaction.ended", sid, obj{"reason": "manual"})
			}
		}()
		writeWrappedJSON(w, obj{"status": "started"})
	})

	history := func(w http.ResponseWriter, r *http.Request) {
		sid := r.PathValue("id")
		s := a.getOrLoadSessionState(sid)
		if s == nil {
			http.NotFound(w, r)
			return
		}
		msgs, err := a.store.readHistory(s.acpSessionID(), s.Directory, s.FilePath)
		if err == nil {
			err = a.store.resolveLinks(r.Context(), s.ID, msgs)
		}
		if err == nil {
			a.enrichMessagesWithToolMeta(sid, msgs)
		}
		serveAgentHistory(w, r, msgs, err)
	}
	registerAdapterRoute(mux, "GET", "/api/session/{id}/message", history)
	registerAdapterRoute(mux, "GET", "/api/session/{id}/message/{msgID}", history)

	registerAdapterRoute(mux, "GET", "/api/session/{id}/context", func(w http.ResponseWriter, r *http.Request) {
		sid := r.PathValue("id")
		a.mu.Lock()
		s := a.sessions[sid]
		var used, size int64
		if s != nil {
			used, size = s.ContextUsed, s.ContextSize
		}
		a.mu.Unlock()
		writeWrappedJSON(w, obj{"used": used, "limit": size})
	})

	registerAdapterRoute(mux, "GET", "/api/session/{id}/inbox", func(w http.ResponseWriter, _ *http.Request) {
		writeWrappedJSON(w, []any{})
	})

	// Attention (Permissions & Forms)
	registerAdapterRoute(mux, "GET", "/api/permission/request", func(w http.ResponseWriter, r *http.Request) {
		dir := r.URL.Query().Get("location[directory]")
		writeWrappedJSON(w, a.attn.list("permission", dir))
	})
	registerAdapterRoute(mux, "POST", "/api/session/{id}/permission/{aid}/reply", func(w http.ResponseWriter, r *http.Request) {
		var body obj
		_ = decodeBodyJSON(r, &body)
		if !a.attn.reply(r.PathValue("id"), r.PathValue("aid"), "permission", pendingAttentionAnswer{Action: str(body["decision"])}) {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	registerAdapterRoute(mux, "GET", "/api/form", func(w http.ResponseWriter, r *http.Request) {
		dir := r.URL.Query().Get("location[directory]")
		writeWrappedJSON(w, a.attn.list("form", dir))
	})
	registerAdapterRoute(mux, "POST", "/api/session/{id}/form/{aid}/reply", func(w http.ResponseWriter, r *http.Request) {
		var body obj
		_ = decodeBodyJSON(r, &body)
		if !a.attn.reply(r.PathValue("id"), r.PathValue("aid"), "form", pendingAttentionAnswer{Action: "submit", Answers: object(body["answer"])}) {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	registerAdapterRoute(mux, "DELETE", "/api/session/{id}/form/{aid}", func(w http.ResponseWriter, r *http.Request) {
		if !a.attn.reply(r.PathValue("id"), r.PathValue("aid"), "form", pendingAttentionAnswer{Action: "reject"}) {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	// OMP ACP extension RPCs (_omp/extensions, _omp/extensions/toggle, _omp/usage)
	registerAdapterRoute(mux, "GET", "/api/plugin", func(w http.ResponseWriter, r *http.Request) {
		params := obj{}
		if dir := r.URL.Query().Get("location[directory]"); dir != "" {
			params["cwd"] = dir
		} else if dir := r.URL.Query().Get("cwd"); dir != "" {
			params["cwd"] = dir
		}
		res, err := a.callRPC(r.Context(), "_omp/extensions", params)
		if err != nil {
			writeWrappedJSON(w, []any{})
			return
		}
		writeWrappedJSON(w, normalizeOMPExtensions(rows(res["extensions"])))
	})
	registerAdapterRoute(mux, "POST", "/api/plugin/toggle", func(w http.ResponseWriter, r *http.Request) {
		var body obj
		if err := decodeBodyJSON(r, &body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		providerID := strings.TrimSpace(str(body["providerId"]))
		if providerID == "" {
			http.Error(w, "providerId required", http.StatusBadRequest)
			return
		}
		enabled, _ := body["enabled"].(bool)
		res, err := a.callRPC(r.Context(), "_omp/extensions/toggle", obj{
			"providerId": providerID,
			"enabled":    enabled,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		writeWrappedJSON(w, res)
	})
	registerAdapterRoute(mux, "GET", "/api/usage/quota", func(w http.ResponseWriter, r *http.Request) {
		res, err := a.callRPC(r.Context(), "_omp/usage", obj{})
		if err != nil {
			writeWrappedJSON(w, obj{"reports": []any{}})
			return
		}
		reports := rows(res["reports"])
		if reports == nil {
			reports = []any{}
		}
		writeWrappedJSON(w, obj{"reports": reports})
	})

	registerAdapterRoute(mux, "POST", "/api/session/{id}/speed", func(w http.ResponseWriter, r *http.Request) {
		sid := r.PathValue("id")
		s := a.getOrLoadSessionState(sid)
		if s == nil {
			http.NotFound(w, r)
			return
		}
		var body obj
		if err := decodeBodyJSON(r, &body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		tier := strings.ToLower(strings.TrimSpace(str(body["tier"])))
		var cmd string
		switch tier {
		case "fast":
			cmd = "/fast"
		case "ultrafast":
			cmd = "/ultrafast"
		case "standard", "off", "normal":
			tier = "standard"
			cmd = "/fast off"
		default:
			http.Error(w, "tier must be standard, fast, or ultrafast", http.StatusBadRequest)
			return
		}
		if err := a.ensureACPSessionLoaded(r.Context(), s); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		res, err := a.callRPC(r.Context(), "session/prompt", obj{
			"sessionId": s.acpSessionID(),
			"prompt":    []obj{{"type": "text", "text": cmd}},
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		writeWrappedJSON(w, obj{
			"ok":     true,
			"tier":   tier,
			"result": res,
		})
	})

	// Benign empty-list endpoints for optional V2 subsystems.
	empty := func(w http.ResponseWriter, _ *http.Request) { writeWrappedJSON(w, []any{}) }
	registerAdapterRoute(mux, "GET", "/api/permission/saved", empty)
	registerAdapterRoute(mux, "GET", "/api/experimental/job", empty)
	registerAdapterRoute(mux, "GET", "/api/shell", empty)
	registerAdapterRoute(mux, "GET", "/api/project", empty)
	registerAdapterRoute(mux, "GET", "/api/command", empty)
	registerAdapterRoute(mux, "GET", "/api/skill", empty)
	registerAdapterRoute(mux, "GET", "/api/mcp", empty)
}

func (a *ompACPAdapter) recordACPToolMeta(sid, callID string, update obj) obj {
	if callID == "" {
		return nil
	}
	intent := strings.TrimSpace(str(object(update["_meta"])["intent"]))
	var locs []obj
	for _, rawLoc := range rows(update["locations"]) {
		loc := object(rawLoc)
		p := strings.TrimSpace(str(loc["path"]))
		if p == "" {
			continue
		}
		entry := obj{"path": p}
		if ln, ok := loc["line"].(float64); ok && ln > 0 {
			entry["line"] = ln
		}
		locs = append(locs, entry)
		if len(locs) >= 16 {
			break
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	sess := a.sessions[sid]
	var merged ompToolMeta
	if sess != nil {
		if sess.ToolMeta == nil {
			sess.ToolMeta = map[string]ompToolMeta{}
		}
		merged = sess.ToolMeta[callID]
		if intent != "" {
			merged.Intent = clippedText(intent, 240)
		}
		if len(locs) > 0 {
			merged.Locations = locs
		}
		if (merged.Intent != "" || len(merged.Locations) > 0) && len(sess.ToolMeta) < 256 {
			sess.ToolMeta[callID] = merged
		}
	} else {
		merged = ompToolMeta{Intent: clippedText(intent, 240), Locations: locs}
	}
	out := obj{}
	if merged.Intent != "" {
		out["intent"] = merged.Intent
	}
	if len(merged.Locations) > 0 {
		out["locations"] = merged.Locations
	}
	return out
}

func (a *ompACPAdapter) enrichMessagesWithToolMeta(sid string, msgs []obj) {
	a.mu.Lock()
	sess := a.sessions[sid]
	if sess == nil || len(sess.ToolMeta) == 0 {
		a.mu.Unlock()
		return
	}
	snapshot := make(map[string]ompToolMeta, len(sess.ToolMeta))
	for k, v := range sess.ToolMeta {
		snapshot[k] = v
	}
	a.mu.Unlock()
	for i, m := range msgs {
		var content []any
		for j, rawPart := range rows(m["content"]) {
			part := object(rawPart)
			if str(part["type"]) != "tool" {
				continue
			}
			tm, ok := snapshot[str(part["id"])]
			if !ok {
				continue
			}
			state := object(part["state"])
			if state == nil {
				continue
			}
			// History may be shared with a concurrent page, search or export.
			if content == nil {
				msgs[i] = maps.Clone(m)
				content = slices.Clone(rows(m["content"]))
				msgs[i]["content"] = content
			}
			part = maps.Clone(part)
			content[j] = part
			state = maps.Clone(state)
			part["state"] = state
			meta := maps.Clone(object(state["metadata"]))
			if meta == nil {
				meta = obj{}
			}
			state["metadata"] = meta
			if tm.Intent != "" && str(meta["intent"]) == "" {
				meta["intent"] = tm.Intent
			}
			if len(tm.Locations) > 0 && len(rows(meta["locations"])) == 0 {
				meta["locations"] = tm.Locations
			}
		}
	}
}

func normalizeOMPExtensions(raw []any) []obj {
	out := make([]obj, 0, len(raw))
	for _, item := range raw {
		e := object(item)
		if e == nil {
			continue
		}
		id := str(e["id"])
		if id == "" {
			id = str(e["providerId"])
		}
		if id == "" {
			id = str(e["name"])
		}
		if id == "" {
			continue
		}
		providerID := str(e["providerId"])
		if providerID == "" {
			providerID = id
		}
		name := str(e["name"])
		if name == "" {
			name = id
		}
		enabled := true
		if v, ok := e["enabled"].(bool); ok {
			enabled = v
		} else if v, ok := e["disabled"].(bool); ok {
			enabled = !v
		}
		out = append(out, obj{
			"id":          id,
			"providerId":  providerID,
			"name":        name,
			"enabled":     enabled,
			"source":      str(e["source"]),
			"description": str(e["description"]),
		})
	}
	return out
}

func (a *ompACPAdapter) handlePromptRequest(w http.ResponseWriter, r *http.Request, isCommand bool) {
	sid := r.PathValue("id")
	s := a.getOrLoadSessionState(sid)
	if s == nil {
		http.NotFound(w, r)
		return
	}
	var body obj
	if err := decodeBodyJSON(r, &body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if !s.settings().matches(body) {
		rejectAgentSelection(w)
		return
	}
	text, blocks, err := agentPrompt(body, isCommand, a.media, s.ReadOnly)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var promptBlocks []obj
	if text != "" {
		promptBlocks = append(promptBlocks, obj{"type": "text", "text": text})
	}
	promptBlocks = append(promptBlocks, blocks...)
	if err := a.ensureACPSessionLoaded(r.Context(), s); err != nil {
		rejectAgentSelection(w)
		return
	}

	id := str(body["id"])
	if err := a.store.beginTurn(r.Context(), sid, s.acpSessionID(), s.Directory, s.FilePath, id, text, body); err != nil {
		http.Error(w, "메시지 식별자를 기록하지 못했습니다.", http.StatusServiceUnavailable)
		return
	}
	a.mu.Lock()
	live := a.sessions[sid]
	if live != nil {
		live.TurnID = id
		live.Active = true
		live.beginMessage("")
		live.calls, live.fileSought = nil, false
		live.UpdatedMs = time.Now().UnixMilli()
	}
	a.mu.Unlock()

	a.hub.emit("session.execution.started", sid, obj{"sessionID": sid})

	go func() {
		// OMP answers when the whole run is over, however long that takes.
		// callRPC also returns when its process ends.
		res, err := a.callRPC(context.Background(), "session/prompt", obj{
			"sessionId": s.acpSessionID(),
			"prompt":    promptBlocks,
		})
		a.mu.Lock()
		if live := a.sessions[sid]; live != nil {
			live.Active = false
			live.TurnID = ""
			live.UpdatedMs = time.Now().UnixMilli()
			if live.FilePath == "" {
				live.FilePath = findAgentSessionFile(sessionStorage(a.cfg), live.acpSessionID())
			}
		}
		a.mu.Unlock()

		stopReason := str(res["stopReason"])
		switch {
		case err != nil:
			a.hub.emit("session.execution.failed", sid, obj{"sessionID": sid, "error": obj{"message": err.Error()}})
		case stopReason == "cancelled":
			a.hub.emit("session.execution.interrupted", sid, obj{"sessionID": sid})
		default:
			a.hub.emit("session.execution.succeeded", sid, obj{"sessionID": sid})
		}
		a.hub.emit("session.updated", sid, obj{"sessionID": sid})
	}()

	writeAgentAccepted(w, sid, body)
}
