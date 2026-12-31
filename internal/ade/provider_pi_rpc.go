package ade

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ez-code/internal/compat"
)

type piSessionState struct {
	ID          string
	Directory   string
	Title       string
	Model       string
	Agent       string
	Thinking    string
	CreatedMs   int64
	UpdatedMs   int64
	Active      bool
	ReadOnly    bool
	Metadata    obj
	Permissions []any
	FilePath    string
	filePending bool // Pi announces the path before it writes the first turn.
	ContextUsed int64
	ContextSize int64
}

type piRPCResponse struct {
	Success bool            `json:"success"`
	Error   string          `json:"error"`
	Data    json.RawMessage `json:"data"`
}

type piRPCWorker struct {
	sessionID string
	directory string
	readOnly  bool
	proc      *gatedSubprocess
	adapter   *piRPCAdapter

	writeMu sync.Mutex
	rpcMu   sync.Mutex
	nextID  atomic.Int64
	pending map[string]chan piRPCResponse

	stateMu     sync.Mutex
	activeMsgID string
	turnID      string
	queuedIDs   []string
	lastError   bool
	lastUsed    time.Time
}

type piRPCAdapter struct {
	store    agentSessions
	rootCtx  context.Context
	cfg      Config
	agentDir string
	version  string
	hub      *providerSSEHub
	attn     *pendingAttentionStore
	logs     *nativeLogBuffer
	mux      *http.ServeMux

	mu              sync.Mutex
	models          []obj
	media           map[string]agentMedia
	agents          []obj
	commands        []obj
	defaultModel    string
	todoTool        bool // the extension of ez-code, which has one, is loaded
	sessions        map[string]*piSessionState
	workers         map[string]*piRPCWorker
	extraArgs       []string    // optional extra CLI args (e.g. MCP/extension bridge in Phase 4)
	tools           *toolBridge // ez-code's tools, nil when the Provider gets none
	probeStateOK    bool
	probeModelsOK   bool
	probeCommandsOK bool
}

func startPiRPCProviderWithSurfaces(ctx context.Context, c Config, workspace string, surfaces *surfaceBroker, logs *nativeLogBuffer) (*Provider, error) {
	if logs == nil {
		logs = newNativeLogBuffer()
	}
	agentDir := resolveAgentDir(c)
	if err := os.MkdirAll(agentDir, 0700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(sessionStorage(c), 0700); err != nil {
		return nil, err
	}
	if c.Management != "external" {
		if err := ensureProfileDirs(c.Profile); err != nil {
			return nil, err
		}
	}

	// Pi says its version nowhere in its protocol, and a file outside the
	// instance may have been replaced since it was registered.
	version := c.Version
	if version == "" || c.Management == "external" {
		version = cmp.Or(detectProviderVersion(ctx, protocolPiRPC, c.Executable), version)
	}

	adapter := &piRPCAdapter{
		rootCtx:  ctx,
		cfg:      c,
		agentDir: agentDir,
		version:  version,
		hub:      newProviderSSEHub(),
		attn:     newPendingAttentionStore(),
		logs:     logs,
		sessions: map[string]*piSessionState{},
		workers:  map[string]*piRPCWorker{},
	}
	if err := adapter.store.open(c, surfaces); err != nil {
		return nil, err
	}
	adapter.buildRoutes()

	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := adapter.discoverCatalog(probeCtx, workspace); err != nil {
		_, _ = logs.Write([]byte("[ez-code] pi rpc catalog probe error: " + err.Error() + "\n"))
		return nil, fmt.Errorf("pi rpc catalog probe: %w", err)
	}

	assess := compat.Default().EvaluateVersion(protocolPiRPC, version, false)
	if !assess.InSupportedRange && !adapter.probeStateOK {
		return nil, &coreContractError{name: "Pi", version: version, problem: "Pi RPC get_state 핸드셰이크를 확인하지 못했습니다."}
	}

	p := &Provider{
		agentFiles:      adapter.media,
		Config:          c,
		upstream:        assess.Tier == compat.TierVerifiedAnchor,
		manageSessions:  true,
		jobSupport:      new(atomic.Int32),
		contextUsage:    new(atomic.Int32),
		recovery:        make(chan struct{}, 1),
		refreshRequests: make(chan *Provider, 8),
		catalog:         new(atomic.Pointer[nativeCatalog]),
		workspace:       workspace,
		startDirectory:  workspace,
		address:         "http://inprocess.pi-rpc",
		password:        token(),
		epoch:           token()[:16],
		pid:             os.Getpid(),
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
	var ezToolsObs compat.Observation
	if c.PluginPolicy == "disabled" {
		ezToolsObs = compat.Observation{Observed: true, Disabled: true, Source: compat.SourceRPCProbe, Reason: "pluginPolicy가 disabled로 설정되어 있습니다."}
	} else if surfaces != nil {
		if bridge, err := surfaces.startMCPBridge(ctx, p); err == nil {
			adapter.mu.Lock()
			adapter.tools = bridge
			// The user's own profile is never written to: its Pi loads the
			// extension from the instance root.
			dir := filepath.Join(c.Profile, "runtime")
			if c.Management == "external" {
				dir = surfaces.toolDir
			}
			if extPath, extErr := installPiSurfaceExtension(dir); extErr == nil {
				adapter.extraArgs = append(adapter.extraArgs, "--extension", extPath)
				adapter.todoTool = true
				p.ezTools = true
				ezToolsObs = compat.Observation{Observed: true, OK: true, Source: compat.SourceRPCProbe}
			} else if dir != "" {
				_, _ = logs.Write([]byte("[ez-code] pi surface extension: " + extErr.Error() + "\n"))
				ezToolsObs = compat.Observation{Observed: true, OK: false, Source: compat.SourceRPCProbe, Reason: "ez-code 확장(--extension)을 준비하지 못했습니다."}
			}
			adapter.mu.Unlock()
		} else {
			ezToolsObs = compat.Observation{Observed: true, OK: false, Source: compat.SourceRPCProbe, Reason: "ez-code 도구 브리지를 시작하지 못했습니다."}
		}
	} else {
		ezToolsObs = compat.Observation{Observed: true, Disabled: true, Source: compat.SourceRPCProbe, Reason: "ez-code 도구 브리지가 비활성화되어 있습니다."}
	}
	p.compatObs = map[string]compat.Observation{
		"core":           {Observed: true, OK: adapter.probeStateOK, Source: compat.SourceRPCProbe, Reason: condReason(adapter.probeStateOK, "Pi RPC get_state 응답을 확인하지 못했습니다.")},
		"modelSelection": {Observed: true, OK: adapter.probeModelsOK, Source: compat.SourceRPCProbe, Reason: condReason(adapter.probeModelsOK, "Pi RPC 모델 목록(get_available_models)을 확인하지 못했습니다.")},
		"commands":       {Observed: true, OK: adapter.probeCommandsOK, Source: compat.SourceRPCProbe, Reason: condReason(adapter.probeCommandsOK, "Pi RPC 슬래시 명령(get_commands)을 확인하지 못했습니다.")},
		"ezTools":        ezToolsObs,
	}

	go func() {
		reaper := time.NewTicker(time.Minute)
		defer reaper.Stop()
		for {
			select {
			case <-ctx.Done():
				adapter.shutdownAllWorkers()
				adapter.attn.cancelAll()
				adapter.store.history.Store(nil)
				adapter.hub.close()
				close(p.exited)
				return
			case <-reaper.C:
				adapter.reapIdleWorkers(configuredWorkerIdle())
			}
		}
	}()
	return p, nil
}

// Pi 1.10 getSupportedThinkingLevels interprets thinkingLevelMap keys as
// CLI levels. Values are provider-specific wire names, never menu IDs.
// Only the selected model can use get_available_thinking_levels.
func piThinkingLevels(model obj, selected []any) []string {
	reasoning, known := model["reasoning"].(bool)
	if known && !reasoning {
		return nil
	}
	var levels []string
	explicit := rows(model["thinkingLevels"])
	if selected != nil {
		explicit = selected
	}
	if explicit != nil {
		for _, v := range explicit {
			if level := str(v); level != "" && !slices.Contains(levels, level) {
				levels = append(levels, level)
			}
		}
		return levels
	}
	if !reasoning {
		return nil
	}
	mapping := object(model["thinkingLevelMap"])
	if mapping == nil && model["thinkingLevelMap"] != nil {
		return nil
	}
	for _, level := range []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"} {
		// Null disables a level. Only xhigh and max require explicit opt-in.
		if value, present := mapping[level]; present {
			if str(value) == "" {
				continue
			}
		} else if level == "xhigh" || level == "max" {
			continue
		}
		levels = append(levels, level)
	}
	return levels
}

func (a *piRPCAdapter) discoverCatalog(ctx context.Context, workspace string) error {
	meta := readAgentModelMetadata(a.agentDir)
	env, err := buildAgentEnv(a.cfg)
	if err != nil {
		return err
	}
	cwd := workspace
	if cwd == "" {
		cwd = a.agentDir
	}
	args := []string{"--mode", "rpc", "--no-session", "--offline"}
	proc, err := startGatedSubprocess(ctx, a.cfg, args, cwd, env, a.logs)
	if err != nil {
		return err
	}
	w := &piRPCWorker{
		sessionID: "",
		proc:      proc,
		adapter:   a,
		pending:   map[string]chan piRPCResponse{},
		lastUsed:  time.Now(),
	}
	go w.readLoop(ctx)
	defer proc.stop()

	models := []obj{}
	media := map[string]agentMedia{}
	seenModels := map[string]bool{}
	var defaultModel string
	var thinking []any
	var commands []obj

	if st, err := w.call(ctx, obj{"type": "get_state"}); err == nil {
		a.probeStateOK = true
		if m := object(st["model"]); m != nil {
			if prov, id := str(m["provider"]), str(m["id"]); prov != "" && id != "" {
				defaultModel = prov + "/" + id
			}
		}
	}
	if defaultModel != "" {
		if res, err := w.call(ctx, obj{"type": "get_available_thinking_levels"}); err == nil {
			thinking = rows(res["levels"])
		}
	}
	if res, err := w.call(ctx, obj{"type": "get_available_models"}); err == nil {
		a.probeModelsOK = true
		for _, raw := range rows(res["models"]) {
			m := object(raw)
			prov, id := str(m["provider"]), str(m["id"])
			if prov == "" || id == "" {
				continue
			}
			full := prov + "/" + id
			if seenModels[full] {
				continue
			}
			seenModels[full] = true
			media[full] = agentMedia{Image: slices.Contains(rows(m["input"]), any("image"))}
			mObj := obj{"providerID": prov, "id": id, "enabled": true}
			if cw, ok := m["contextWindow"].(float64); ok && cw > 0 {
				mObj["limit"] = obj{"context": cw}
			} else if mm, ok := meta[full]; ok && mm.ContextWindow > 0 {
				mObj["limit"] = obj{"context": float64(mm.ContextWindow)}
			}
			var selected []any
			if full == defaultModel {
				selected = thinking
			}
			if levels := piThinkingLevels(m, selected); len(levels) > 0 {
				variants := make([]any, 0, len(levels))
				for _, level := range levels {
					variants = append(variants, obj{"id": level})
				}
				mObj["variants"] = variants
			}
			models = append(models, mObj)
		}
	}
	if res, err := w.call(ctx, obj{"type": "get_commands"}); err == nil {
		a.probeCommandsOK = true
		for _, raw := range rows(res["commands"]) {
			if cmd := object(raw); cmd != nil {
				if name := str(cmd["name"]); name != "" {
					commands = append(commands, obj{"name": name, "description": str(cmd["description"])})
				}
			}
		}
	}

	if !seenModels[defaultModel] {
		defaultModel = ""
	}

	// Pi RPC has no named ACP modes. These two local tool policies
	// are enforced by the worker's command line, not simulated models.
	agents := []obj{
		{"id": "build", "mode": "primary", "hidden": false},
		{"id": "review", "mode": "primary", "hidden": false},
	}

	a.mu.Lock()
	a.models = models
	a.media = media
	a.agents = agents
	a.commands = commands
	a.defaultModel = defaultModel
	a.mu.Unlock()
	return nil
}

func (a *piRPCAdapter) shutdownAllWorkers() {
	a.mu.Lock()
	workers := make([]*piRPCWorker, 0, len(a.workers))
	for id, w := range a.workers {
		workers = append(workers, w)
		delete(a.workers, id)
	}
	a.mu.Unlock()
	for _, w := range workers {
		w.proc.stop()
	}
}

func (a *piRPCAdapter) reapIdleWorkers(idle time.Duration) {
	cutoff := time.Now().Add(-idle)
	var victims []*piRPCWorker
	a.mu.Lock()
	for id, w := range a.workers {
		sess := a.sessions[id]
		if sess != nil && sess.Active {
			continue
		}
		w.stateMu.Lock()
		last := w.lastUsed
		w.stateMu.Unlock()
		if last.Before(cutoff) {
			victims = append(victims, w)
			delete(a.workers, id)
		}
	}
	a.mu.Unlock()
	for _, w := range victims {
		w.proc.stop()
	}
}

func (a *piRPCAdapter) getOrSpawnWorker(ctx context.Context, s *piSessionState) (*piRPCWorker, error) {
	a.mu.Lock()
	if existing := a.workers[s.ID]; existing != nil {
		select {
		case <-existing.proc.exited:
			delete(a.workers, s.ID)
		default:
			existing.stateMu.Lock()
			existing.lastUsed = time.Now()
			existing.stateMu.Unlock()
			a.mu.Unlock()
			return existing, nil
		}
	}
	extra := slices.Clone(a.extraArgs)
	tools := a.tools
	a.mu.Unlock()

	env, err := buildAgentEnv(a.cfg)
	if err != nil {
		return nil, err
	}
	var toolKey string
	if tools != nil {
		toolKey = tools.key(s.ID, s.Directory)
		env = append(env, "EZ_SURFACE_MCP_URL="+tools.url, "EZ_SURFACE_MCP_TOKEN="+toolKey)
	}
	args := []string{"--mode", "rpc"}
	if s.FilePath != "" {
		if _, err := os.Stat(s.FilePath); err == nil {
			args = append(args, "--session", s.FilePath)
		} else {
			args = append(args, "--session-dir", filepath.Dir(s.FilePath), "--session-id", s.ID)
		}
	} else {
		sessDir := sessionStorage(a.cfg)
		if a.cfg.Env[piSessions] == "" {
			sessDir = filepath.Join(sessDir, encodePiSessionDir(s.Directory))
		}
		_ = os.MkdirAll(sessDir, 0700)
		args = append(args, "--session-dir", sessDir, "--session-id", s.ID)
	}
	if prov, mid := splitModelID(s.Model); prov != "" && mid != "" {
		args = append(args, "--provider", prov, "--model", mid)
	}
	if s.Thinking != "" {
		args = append(args, "--thinking", s.Thinking)
	}
	if s.ReadOnly || s.Agent == "review" {
		allowed := "read,grep,find,ls"
		if tools != nil {
			// Reading what the work should do is part of a review. The Daemon
			// refuses any change that a review asks for.
			allowed += ",ez_tasks,ez_notes"
		}
		args = append(args, "--tools", allowed)
	}
	if !useProjectConfig(a.cfg) {
		args = append(args, "--no-approve")
	}
	args = append(args, extra...)

	cwd := s.Directory
	if cwd == "" {
		cwd = a.agentDir
	}
	proc, err := startGatedSubprocess(a.rootCtx, a.cfg, args, cwd, env, a.logs)
	if err != nil {
		tools.forget(toolKey)
		return nil, err
	}
	go func() {
		<-proc.exited
		tools.forget(toolKey)
	}()
	w := &piRPCWorker{
		sessionID: s.ID,
		directory: s.Directory,
		readOnly:  s.ReadOnly || s.Agent == "review",
		proc:      proc,
		adapter:   a,
		pending:   map[string]chan piRPCResponse{},
		lastUsed:  time.Now(),
	}
	go w.readLoop(a.rootCtx)

	// Never start a turn with a silently substituted model.
	st, err := w.confirm(ctx, s)
	if err != nil {
		proc.stop()
		return nil, err
	}
	if sf := str(st["sessionFile"]); sf != "" {
		a.mu.Lock()
		if live := a.sessions[s.ID]; live != nil {
			live.FilePath = sf
		}
		a.mu.Unlock()
	}

	a.mu.Lock()
	if existing := a.workers[s.ID]; existing != nil {
		select {
		case <-existing.proc.exited:
		default:
			existing.stateMu.Lock()
			existing.lastUsed = time.Now()
			existing.stateMu.Unlock()
			a.mu.Unlock()
			proc.stop()
			return existing, nil
		}
	}
	a.workers[s.ID] = w
	a.mu.Unlock()

	go func() {
		<-proc.exited
		a.attn.cancelSession(s.ID)
		a.mu.Lock()
		if a.workers[s.ID] != w {
			a.mu.Unlock()
			return
		}
		delete(a.workers, s.ID)
		wasActive := false
		if live := a.sessions[s.ID]; live != nil && live.Active {
			live.Active = false
			wasActive = true
		}
		a.mu.Unlock()
		if wasActive {
			a.hub.emit("session.execution.failed", s.ID, obj{"sessionID": s.ID, "error": obj{"message": "Pi 프로세스가 종료되었습니다."}})
		}
	}()
	return w, nil
}

func encodePiSessionDir(cwd string) string {
	clean := strings.TrimLeft(filepath.Clean(cwd), "/\\")
	replacer := strings.NewReplacer("/", "-", "\\", "-", ":", "-")
	return "--" + replacer.Replace(clean) + "--"
}

func (w *piRPCWorker) writeJSON(payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	_, err = w.proc.stdin.Write(raw)
	return err
}

func (w *piRPCWorker) call(ctx context.Context, cmd obj) (obj, error) {
	reqID := "ez-" + strconv.FormatInt(w.nextID.Add(1), 10)
	cmd["id"] = reqID
	ch := make(chan piRPCResponse, 1)
	w.rpcMu.Lock()
	w.pending[reqID] = ch
	w.rpcMu.Unlock()
	defer func() {
		w.rpcMu.Lock()
		delete(w.pending, reqID)
		w.rpcMu.Unlock()
	}()
	if err := w.writeJSON(cmd); err != nil {
		return nil, err
	}
	w.stateMu.Lock()
	w.lastUsed = time.Now()
	w.stateMu.Unlock()
	select {
	case resp, ok := <-ch:
		if !ok {
			return nil, errors.New("pi rpc process closed")
		}
		if !resp.Success {
			if resp.Error == "" {
				resp.Error = "pi rpc command failed"
			}
			return nil, errors.New(resp.Error)
		}
		var out obj
		if len(resp.Data) > 0 {
			_ = json.Unmarshal(resp.Data, &out)
		}
		return out, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-w.proc.exited:
		return nil, errors.New("pi rpc exited")
	}
}

func (w *piRPCWorker) readLoop(ctx context.Context) {
	defer func() {
		w.rpcMu.Lock()
		for id, ch := range w.pending {
			close(ch)
			delete(w.pending, id)
		}
		w.rpcMu.Unlock()
	}()
	reader := bufio.NewReaderSize(w.proc.stdout, 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(string(line))
			if trimmed != "" {
				w.handleRecord(ctx, trimmed)
			}
		}
		if err != nil {
			if err != io.EOF {
				_, _ = w.adapter.logs.Write([]byte("[ez-code] pi rpc stdout read error: " + err.Error() + "\n"))
			}
			return
		}
	}
}

func (w *piRPCWorker) handleRecord(ctx context.Context, line string) {
	var raw obj
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return
	}
	typ := str(raw["type"])
	if typ == "response" {
		id := str(raw["id"])
		if id == "" {
			return
		}
		w.rpcMu.Lock()
		ch := w.pending[id]
		w.rpcMu.Unlock()
		if ch != nil {
			var resp piRPCResponse
			resp.Success, _ = raw["success"].(bool)
			resp.Error = str(raw["error"])
			if dataVal, ok := raw["data"]; ok && dataVal != nil {
				if encoded, err := json.Marshal(dataVal); err == nil {
					resp.Data = encoded
				}
			}
			select {
			case ch <- resp:
			default:
			}
		}
		return
	}
	if w.sessionID == "" {
		return
	}
	sid := w.sessionID
	hub := w.adapter.hub

	switch typ {
	case "agent_start":
		w.stateMu.Lock()
		w.lastError = false
		w.lastUsed = time.Now()
		w.stateMu.Unlock()
		w.adapter.mu.Lock()
		if s := w.adapter.sessions[sid]; s != nil {
			s.Active = true
			s.UpdatedMs = time.Now().UnixMilli()
		}
		w.adapter.mu.Unlock()
		hub.emit("session.execution.started", sid, obj{"sessionID": sid})

	case "message_start":
		msg := object(raw["message"])
		if str(msg["role"]) == "user" {
			w.stateMu.Lock()
			if len(w.queuedIDs) > 0 {
				w.turnID = w.queuedIDs[0]
				w.queuedIDs = w.queuedIDs[1:]
			}
			w.stateMu.Unlock()
		}
		if str(msg["role"]) == "assistant" {
			mid := "pi-msg-" + token()[:12]
			w.stateMu.Lock()
			w.activeMsgID = mid
			turn := w.turnID
			w.stateMu.Unlock()
			w.adapter.store.step(sid, turn, mid, "")
			hub.emit("session.step.started", sid, obj{"sessionID": sid, "assistantMessageID": mid})
		}

	case "message_update":
		ev := object(raw["assistantMessageEvent"])
		if ev == nil {
			return
		}
		w.stateMu.Lock()
		mid := w.activeMsgID
		turn, first := w.turnID, mid == ""
		if mid == "" {
			mid = "pi-msg-" + token()[:12]
			w.activeMsgID = mid
		}
		w.lastUsed = time.Now()
		w.stateMu.Unlock()
		if first {
			w.adapter.store.step(sid, turn, mid, "")
		}

		switch str(ev["type"]) {
		case "thinking_delta":
			if delta := str(ev["delta"]); delta != "" {
				hub.emit("session.reasoning.delta", sid, obj{"sessionID": sid, "assistantMessageID": mid, "delta": delta})
			}
		case "text_delta":
			if delta := str(ev["delta"]); delta != "" {
				hub.emit("session.text.delta", sid, obj{"sessionID": sid, "assistantMessageID": mid, "delta": delta})
			}
		case "toolcall_start":
			hub.emit("session.tool.input.started", sid, obj{
				"sessionID":          sid,
				"assistantMessageID": mid,
				"id":                 str(ev["id"]),
				"name":               str(ev["toolName"]),
			})
		}
		if usage := object(raw["usage"]); usage != nil {
			if total, ok := usage["totalTokens"].(float64); ok && total > 0 {
				w.adapter.mu.Lock()
				if s := w.adapter.sessions[sid]; s != nil {
					s.ContextUsed = int64(total)
				}
				w.adapter.mu.Unlock()
			}
		}

	case "tool_execution_start":
		w.stateMu.Lock()
		mid := w.activeMsgID
		w.stateMu.Unlock()
		hub.emit("session.tool.called", sid, obj{
			"sessionID":          sid,
			"assistantMessageID": mid,
			"id":                 str(raw["toolCallId"]),
			"name":               str(raw["toolName"]),
			"input":              raw["args"],
		})

	case "tool_execution_update":
		w.stateMu.Lock()
		mid := w.activeMsgID
		w.stateMu.Unlock()
		out := ""
		if pr := object(raw["partialResult"]); pr != nil {
			out = extractPiToolResultText(pr)
		}
		hub.emit("session.tool.progress", sid, obj{
			"sessionID":          sid,
			"assistantMessageID": mid,
			"id":                 str(raw["toolCallId"]),
			"name":               str(raw["toolName"]),
			"output":             out,
		})

	case "tool_execution_end":
		w.stateMu.Lock()
		mid := w.activeMsgID
		w.stateMu.Unlock()
		out := ""
		fullOutErr := ""
		if res := object(raw["result"]); res != nil {
			out = extractPiToolResultText(res)
			if det := object(res["details"]); det != nil {
				fullOutErr = strings.TrimSpace(str(det["fullOutputError"]))
			}
			if fullOutErr == "" {
				fullOutErr = strings.TrimSpace(str(res["full_output_error"]))
			}
		}
		if fullOutErr != "" {
			if out != "" {
				out += "\n\n[출력 저장 실패: " + fullOutErr + "]"
			} else {
				out = "[출력 저장 실패: " + fullOutErr + "]"
			}
		}
		isErr, _ := raw["isError"].(bool)
		evType := "session.tool.success"
		payload := obj{
			"sessionID":          sid,
			"assistantMessageID": mid,
			"id":                 str(raw["toolCallId"]),
			"name":               str(raw["toolName"]),
			"output":             out,
		}
		if fullOutErr != "" {
			payload["metadata"] = obj{"fullOutputError": fullOutErr}
		}
		if isErr {
			evType = "session.tool.failed"
			payload["error"] = out
		}
		hub.emit(evType, sid, payload)

	case "message_end":
		msg := object(raw["message"])
		if str(msg["role"]) == "assistant" {
			if str(msg["stopReason"]) == "error" {
				w.stateMu.Lock()
				w.lastError = true
				w.stateMu.Unlock()
			}
		}

	case "compaction_start":
		hub.emit("session.compaction.started", sid, obj{"reason": str(raw["reason"])})
	case "compaction_end":
		if raw["result"] != nil {
			hub.emit("session.compaction.ended", sid, obj{"reason": str(raw["reason"])})
		} else {
			hub.emit("session.compaction.failed", sid, obj{"reason": str(raw["reason"]), "error": obj{"message": str(raw["errorMessage"])}})
		}

	case "auto_retry_start":
		attempt, _ := raw["attempt"].(float64)
		delayMs, _ := raw["delayMs"].(float64)
		hub.emit("session.retry.scheduled", sid, obj{
			"attempt": attempt,
			"at":      float64(time.Now().UnixMilli() + int64(delayMs)),
			"error":   obj{"message": str(raw["errorMessage"])},
		})

	case "session_info_changed":
		if name := strings.TrimSpace(str(raw["name"])); name != "" {
			w.adapter.mu.Lock()
			if s := w.adapter.sessions[sid]; s != nil {
				s.Title = name
			}
			w.adapter.mu.Unlock()
			hub.emit("session.updated", sid, obj{"sessionID": sid, "title": name})
		}

	case "agent_settled":
		aborted, _ := raw["aborted"].(bool)
		w.stateMu.Lock()
		hadErr := w.lastError
		w.activeMsgID = ""
		w.turnID = ""
		w.queuedIDs = nil
		w.lastUsed = time.Now()
		w.stateMu.Unlock()
		w.adapter.mu.Lock()
		if s := w.adapter.sessions[sid]; s != nil {
			s.Active = false
			s.filePending = false
			s.UpdatedMs = time.Now().UnixMilli()
		}
		w.adapter.mu.Unlock()
		switch {
		case aborted:
			hub.emit("session.execution.interrupted", sid, obj{"sessionID": sid})
		case hadErr:
			hub.emit("session.execution.failed", sid, obj{"sessionID": sid})
		default:
			hub.emit("session.execution.succeeded", sid, obj{"sessionID": sid})
		}
		hub.emit("session.updated", sid, obj{"sessionID": sid})

	case "extension_ui_request":
		// Its order matters: a later status replaces an earlier one.
		if !w.extensionSignal(raw) {
			go w.handleExtensionUIRequest(ctx, raw)
		}
	case "extension_error":
		w.notice("error", str(raw["error"]), filepath.Base(str(raw["extensionPath"])))
	}
}

func (w *piRPCWorker) notice(level, message, source string) {
	if message = terminalText(message); message == "" {
		return
	}
	w.adapter.hub.emit("session.notice", w.sessionID, obj{"sessionID": w.sessionID, "level": level, "message": message, "source": source})
}

// extensionSignal passes on the UI calls of an extension that Pi expects no
// answer to. It reports whether the request was one of them.
func (w *piRPCWorker) extensionSignal(raw obj) bool {
	var key, text string
	switch str(raw["method"]) {
	case "notify":
		level := str(raw["notifyType"])
		if level != "warning" && level != "error" {
			level = "info"
		}
		w.notice(level, str(raw["message"]), "pi")
		return true
	case "setStatus":
		key, text = "status:"+str(raw["statusKey"]), str(raw["statusText"])
	case "setWidget":
		var lines []string
		for _, line := range rows(raw["widgetLines"]) {
			lines = append(lines, str(line))
		}
		key, text = "widget:"+str(raw["widgetKey"]), strings.Join(lines, "\n")
	case "setTitle":
		key, text = "title", str(raw["title"])
	case "set_editor_text":
		key, text = "editor", str(raw["text"])
	default:
		return false
	}
	w.adapter.hub.emit("session.extension.updated", w.sessionID, obj{"sessionID": w.sessionID, "key": key, "text": terminalText(text)})
	return true
}

func (w *piRPCWorker) handleExtensionUIRequest(ctx context.Context, raw obj) {
	reqID := str(raw["id"])
	method := str(raw["method"])
	if reqID == "" {
		return
	}
	switch method {
	case "confirm", "select", "input", "editor":
	default:
		return
	}
	sid := w.sessionID
	title := str(raw["title"])
	if title == "" {
		title = "Pi 확장 확인 요청"
	}
	blockedKind := strings.ToLower(strings.TrimSpace(str(raw["blockedKind"])))

	if method == "confirm" || (method == "select" && blockedKind == "permission") {
		msg := str(raw["message"])
		resources := []string{title}
		if msg != "" {
			resources = []string{clippedText(msg, 512)}
		}
		selectOpts := []string{}
		if method == "select" {
			for _, o := range rows(raw["options"]) {
				if s := str(o); s != "" {
					selectOpts = append(selectOpts, s)
				}
			}
			if len(selectOpts) > 0 && msg == "" {
				resources = []string{clippedText(strings.Join(selectOpts, " / "), 512)}
			}
		}
		payload := obj{
			"id":        reqID,
			"sessionID": sid,
			"action":    title,
			"resources": resources,
			"reach":     attentionReach{Directory: w.directory, Texts: append([]string{title, msg}, selectOpts...)},
		}
		if blockedKind != "" {
			payload["blockedKind"] = blockedKind
		}
		replyCh := w.adapter.attn.add(&pendingAttentionItem{
			ID:        reqID,
			SessionID: sid,
			Directory: w.directory,
			Kind:      "permission",
			Payload:   payload,
		})
		w.adapter.hub.emit("permission.asked", sid, payload)
		defer w.adapter.attn.remove(reqID)
		select {
		case ans := <-replyCh:
			confirmed := ans.Action == "once" || ans.Action == "always"
			if method == "confirm" {
				_ = w.writeJSON(obj{"type": "extension_ui_response", "id": reqID, "confirmed": confirmed})
			} else if confirmed && len(selectOpts) > 0 {
				chosen := pickPermissionSelectOption(selectOpts, true)
				_ = w.writeJSON(obj{"type": "extension_ui_response", "id": reqID, "value": chosen})
			} else if !confirmed {
				if denyOpt := pickPermissionSelectOption(selectOpts, false); denyOpt != "" {
					_ = w.writeJSON(obj{"type": "extension_ui_response", "id": reqID, "value": denyOpt})
				} else {
					_ = w.writeJSON(obj{"type": "extension_ui_response", "id": reqID, "cancelled": true})
				}
			} else {
				_ = w.writeJSON(obj{"type": "extension_ui_response", "id": reqID, "cancelled": true})
			}
			w.adapter.hub.emit("permission.replied", sid, obj{"id": reqID, "sessionID": sid, "decision": ans.Action})
		case <-ctx.Done():
			_ = w.writeJSON(obj{"type": "extension_ui_response", "id": reqID, "cancelled": true})
		case <-w.proc.exited:
		}
		return
	}

	// select / input / editor map cleanly to V2 form attention items.
	field := obj{"key": "value", "type": "string", "title": title, "description": "", "required": true}
	switch method {
	case "select":
		var opts []obj
		for _, o := range rows(raw["options"]) {
			if s := str(o); s != "" {
				opts = append(opts, obj{"value": s, "label": s})
			}
		}
		field["options"] = opts
	default:
		if pre := str(raw["prefill"]); pre != "" {
			field["default"] = pre
		}
	}
	payload := obj{
		"id":        reqID,
		"sessionID": sid,
		"title":     title,
		"fields":    []obj{field},
	}
	if blockedKind != "" {
		payload["blockedKind"] = blockedKind
	}
	replyCh := w.adapter.attn.add(&pendingAttentionItem{
		ID:        reqID,
		SessionID: sid,
		Directory: w.directory,
		Kind:      "form",
		Payload:   payload,
	})
	w.adapter.hub.emit("form.created", sid, payload)
	defer w.adapter.attn.remove(reqID)

	select {
	case ans := <-replyCh:
		if ans.Action == "reject" {
			_ = w.writeJSON(obj{"type": "extension_ui_response", "id": reqID, "cancelled": true})
			w.adapter.hub.emit("form.cancelled", sid, obj{"id": reqID, "sessionID": sid})
			return
		}
		val := str(ans.Answers["value"])
		_ = w.writeJSON(obj{"type": "extension_ui_response", "id": reqID, "value": val})
		w.adapter.hub.emit("form.replied", sid, obj{"id": reqID, "sessionID": sid})
	case <-ctx.Done():
		_ = w.writeJSON(obj{"type": "extension_ui_response", "id": reqID, "cancelled": true})
	case <-w.proc.exited:
	}
}

func pickPermissionSelectOption(options []string, allow bool) string {
	if len(options) == 0 {
		return ""
	}
	if allow {
		for _, opt := range options {
			low := strings.ToLower(opt)
			if strings.Contains(low, "allow") || strings.Contains(low, "approve") || strings.Contains(low, "yes") || strings.Contains(low, "허용") || strings.Contains(low, "승인") {
				return opt
			}
		}
		return options[0]
	}
	for _, opt := range options {
		low := strings.ToLower(opt)
		if strings.Contains(low, "deny") || strings.Contains(low, "reject") || strings.Contains(low, "block") || strings.Contains(low, "cancel") || strings.Contains(low, "no") || strings.Contains(low, "거부") {
			return opt
		}
	}
	return ""
}

func (a *piRPCAdapter) sessionObj(s *piSessionState) obj {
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

func (a *piRPCAdapter) getOrLoadSessionState(sid string) *piSessionState {
	a.mu.Lock()
	if s := a.sessions[sid]; s != nil {
		cp := *s
		a.mu.Unlock()
		return &cp
	}
	a.mu.Unlock()
	file := findAgentSessionFile(sessionStorage(a.cfg), sid)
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
	cp := *s
	return &cp
}

func (a *piRPCAdapter) buildRoutes() {
	mux := http.NewServeMux()
	a.mux = mux

	registerAdapterRoute(mux, "GET", "/api/info", func(w http.ResponseWriter, _ *http.Request) {
		writeWrappedJSON(w, obj{"version": a.version, "protocol": protocolPiRPC})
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
		def, todo := a.defaultModel, a.todoTool
		a.mu.Unlock()
		writeAdapterConfig(w, def, todo)
	})
	registerAdapterRoute(mux, "GET", "/api/command", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.Lock()
		cmds := slices.Clone(a.commands)
		a.mu.Unlock()
		writeWrappedJSON(w, nonNilSlice(cmds))
	})

	registerAdapterRoute(mux, "GET", "/api/session/active", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.Lock()
		active := obj{}
		for id, s := range a.sessions {
			if s.Active {
				active[id] = obj{"type": "busy"}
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
				live.filePending = false
				byID[d.ID] = a.sessionObj(live)
			} else {
				s := a.fromDisk(d)
				a.sessions[s.ID] = s
				byID[d.ID] = a.sessionObj(s)
			}
		}
		for id, s := range a.sessions {
			if _, ok := byID[id]; ok {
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
		if agent == "" {
			agent = "build"
		}
		modelRef := object(body["model"])
		modelFull := ""
		if pID, mID := str(modelRef["providerID"]), str(modelRef["id"]); pID != "" && mID != "" {
			modelFull = pID + "/" + mID
		}
		meta := object(body["metadata"])
		readOnly := meta != nil && meta["ezCodeReadOnlyReview"] == true
		if readOnly {
			agent = "review"
		}
		sid := str(body["id"])
		if sid == "" {
			sid = "pi-" + token()[:16]
		}
		now := time.Now().UnixMilli()
		s := &piSessionState{
			ID:          sid,
			Directory:   dir,
			Title:       title,
			Model:       modelFull,
			Thinking:    str(modelRef["variant"]),
			filePending: true,
			Agent:       agent,
			CreatedMs:   now,
			UpdatedMs:   now,
			ReadOnly:    readOnly,
			Metadata:    meta,
			Permissions: rows(body["permissions"]),
		}
		if s.Model == "" && modelRef == nil {
			s.Model = a.defaultModel
		}
		if !a.permits(s) {
			rejectAgentSelection(w)
			return
		}
		if err := a.store.saveSettings(r.Context(), s.settings()); err != nil {
			http.Error(w, "세션 설정을 저장하지 못했습니다.", http.StatusServiceUnavailable)
			return
		}
		a.mu.Lock()
		a.sessions[sid] = s
		out := a.sessionObj(s)
		a.mu.Unlock()
		a.hub.emit("session.created", sid, obj{"info": out})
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
		worker := a.workers[sid]
		out := a.sessionObj(live)
		a.mu.Unlock()
		if title != "" && worker != nil {
			_, _ = worker.call(r.Context(), obj{"type": "set_session_name", "name": title})
		}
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
		a.mu.Lock()
		worker := a.workers[sid]
		delete(a.workers, sid)
		a.mu.Unlock()
		if worker != nil {
			worker.proc.stop()
		}
		if err := removeAgentHistory(sessionStorage(a.cfg), sid, s.Directory, s.FilePath); err != nil {
			agentDeleteError(w)
			return
		}
		a.attn.cancelSession(sid)
		a.mu.Lock()
		delete(a.sessions, sid)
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
		if err := a.changeConfig(r.Context(), s, true); err != nil {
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
		if err := a.changeConfig(r.Context(), s, false); err != nil {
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
		a.attn.cancelSession(sid)
		a.mu.Lock()
		worker := a.workers[sid]
		a.mu.Unlock()
		if worker != nil {
			_, _ = worker.call(r.Context(), obj{"type": "abort"})
		}
		w.WriteHeader(http.StatusNoContent)
	})

	registerAdapterRoute(mux, "POST", "/api/session/{id}/compact", func(w http.ResponseWriter, r *http.Request) {
		sid := r.PathValue("id")
		s := a.getOrLoadSessionState(sid)
		if s == nil {
			http.NotFound(w, r)
			return
		}
		worker, err := a.getOrSpawnWorker(r.Context(), s)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		go func() {
			bgCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			_, _ = worker.call(bgCtx, obj{"type": "compact"})
		}()
		writeWrappedJSON(w, obj{"status": "started"})
	})

	registerAdapterRoute(mux, "POST", "/api/session/{id}/fork", func(w http.ResponseWriter, r *http.Request) {
		sid := r.PathValue("id")
		s := a.getOrLoadSessionState(sid)
		if s == nil {
			http.NotFound(w, r)
			return
		}
		worker, err := a.getOrSpawnWorker(r.Context(), s)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		result, err := worker.call(r.Context(), obj{"type": "clone"})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		if result["cancelled"] == true {
			http.Error(w, "세션 분기가 취소되었습니다.", http.StatusConflict)
			return
		}
		// clone retargets Pi's process. Its stream and exit handler still
		// belong to the parent, so never retag a running worker in place.
		a.mu.Lock()
		if a.workers[sid] == worker {
			delete(a.workers, sid)
		}
		a.mu.Unlock()
		defer worker.proc.stop()
		st, err := worker.call(r.Context(), obj{"type": "get_state"})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		newID := str(st["sessionId"])
		newFile := str(st["sessionFile"])
		if !nativeID(newID) || newID == sid {
			http.Error(w, "pi clone did not return sessionId", http.StatusBadGateway)
			return
		}
		now := time.Now().UnixMilli()
		forked := &piSessionState{
			ID:        newID,
			Directory: s.Directory,
			Title:     s.Title + " (분기)",
			Model:     s.Model,
			Agent:     s.Agent,
			Thinking:  s.Thinking,
			CreatedMs: now,
			UpdatedMs: now,
			FilePath:  newFile,
		}
		if err := a.store.saveSettings(r.Context(), forked.settings()); err != nil {
			rejectAgentSelection(w)
			return
		}
		a.mu.Lock()
		a.sessions[newID] = forked
		out := a.sessionObj(forked)
		a.mu.Unlock()
		a.hub.emit("session.created", newID, obj{"info": out})
		writeWrappedJSON(w, out)
	})

	history := func(w http.ResponseWriter, r *http.Request) {
		sid := r.PathValue("id")
		s := a.getOrLoadSessionState(sid)
		if s == nil {
			http.NotFound(w, r)
			return
		}
		if !s.filePending {
			if handled, err := a.store.serveIndexedHistory(w, r, s.ID, s.ID, s.Directory, s.FilePath, nil); handled {
				return
			} else if err != nil {
				serveAgentHistory(w, r, nil, err)
				return
			}
		}
		msgs, err := a.store.readHistory(s.ID, s.Directory, s.FilePath)
		if s.filePending && s.FilePath != "" {
			// Only a new session may have a reserved path without a file.
			// Once observed, a missing transcript must stay a read error.
			if errors.Is(err, os.ErrNotExist) {
				err = nil
			} else {
				a.mu.Lock()
				if live := a.sessions[sid]; live != nil && live.FilePath == s.FilePath {
					live.filePending = false
				}
				a.mu.Unlock()
			}
		}
		if err == nil {
			err = a.store.resolveLinks(r.Context(), s.ID, msgs)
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

	// Attention endpoints (confirm -> permission; select/input/editor -> form)
	registerAdapterRoute(mux, "GET", "/api/permission/request", func(w http.ResponseWriter, r *http.Request) {
		writeWrappedJSON(w, a.attn.list("permission", r.URL.Query().Get("location[directory]")))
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
		writeWrappedJSON(w, a.attn.list("form", r.URL.Query().Get("location[directory]")))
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

	empty := func(w http.ResponseWriter, _ *http.Request) { writeWrappedJSON(w, []any{}) }
	registerAdapterRoute(mux, "GET", "/api/permission/saved", empty)
	registerAdapterRoute(mux, "GET", "/api/experimental/job", empty)
	registerAdapterRoute(mux, "GET", "/api/shell", empty)
	registerAdapterRoute(mux, "GET", "/api/project", empty)
	registerAdapterRoute(mux, "GET", "/api/skill", empty)
	registerAdapterRoute(mux, "GET", "/api/mcp", empty)
}

func (a *piRPCAdapter) handlePromptRequest(w http.ResponseWriter, r *http.Request, isCommand bool) {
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
	if s.Model == "" {
		s.Model = a.defaultModel
	}
	if !s.settings().matches(body) {
		rejectAgentSelection(w)
		return
	}
	text, images, err := agentPrompt(body, isCommand, a.media[s.Model], s.ReadOnly)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	worker, err := a.getOrSpawnWorker(r.Context(), s)
	if err != nil {
		rejectAgentSelection(w)
		return
	}
	if _, err := worker.confirm(r.Context(), s); err != nil {
		rejectAgentSelection(w)
		return
	}
	cmd := obj{
		"type":    "prompt",
		"message": text,
	}
	if len(images) > 0 {
		cmd["images"] = images
	}
	a.mu.Lock()
	if live := a.sessions[sid]; live != nil && live.Active {
		cmd["streamingBehavior"] = "steer"
	}
	a.mu.Unlock()

	id := str(body["id"])
	if err := a.store.beginTurn(r.Context(), sid, s.ID, s.Directory, s.FilePath, id, text, body); err != nil {
		http.Error(w, "메시지 식별자를 기록하지 못했습니다.", http.StatusServiceUnavailable)
		return
	}
	worker.stateMu.Lock()
	if cmd["streamingBehavior"] == "steer" {
		worker.queuedIDs = append(worker.queuedIDs, id)
	} else {
		worker.turnID = id
		worker.queuedIDs = nil
	}
	worker.stateMu.Unlock()
	if _, err := worker.call(r.Context(), cmd); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeAgentAccepted(w, sid, body)
}
