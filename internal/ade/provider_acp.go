package ade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ez-code/internal/acp"
	"ez-code/internal/compat"
)

// An acpAdapter presents an agent CLI that speaks the Agent Client Protocol as
// an OpenCode server. Its acpCLI says what this agent does its own way.
type acpAdapter struct {
	cli     *acpCLI
	cfg     Config
	home    string
	version string
	proc    *gatedSubprocess
	conn    *acp.Conn
	store   agentSessions
	history acpHistory
	hub     *providerSSEHub
	attn    *pendingAttentionStore
	logs    *nativeLogBuffer
	mux     *http.ServeMux

	media agentMedia
	can   acp.AgentCapabilities

	mu           sync.Mutex
	catalog      acpCatalog
	models       []obj
	agents       []obj
	defaultModel string
	commands     map[string][]acp.Command // by folder (keepCommands)
	sessions     map[string]*acpSession
	tools        *toolBridge // ez-code's tools, nil when the Provider gets none
	gone         bool        // the process has ended, so that nothing can start
	ended        string      // why ez-code ended it

	runs sync.WaitGroup // added to with mu held, while the process is there
}

// acpCLI describes an agent CLI. A function that is nil has nothing to do.
type acpCLI struct {
	name    string // in messages and logs, and in front of the message IDs made here
	args    []string
	vendor  string // whose models those without a provider are; empty for the Provider's own ID
	history func(*acpAdapter) acpHistory
	// models tells what the agent's own files say about its models.
	models func(home string) map[string]agentModelMeta
	// update reads what the agent reports in its own way, before anything
	// else does. An update it returns false for is dropped.
	update func(*acpAdapter, *acpSession, *acp.Update) bool
	// notified gets the notifications ACP does not have.
	notified func(a *acpAdapter, method string, params json.RawMessage)
	// usage reads the tokens the running turn has used so far.
	usage func(meta map[string]any) (acpUsage, bool)
	todo  bool // its agents have a tool to keep a to-do list with
	// routes adds what only this agent can be asked.
	routes func(*acpAdapter)
	// own tells a call of one of ez-code's tools, which the agent need not ask
	// for. Without it every request is shown to the user.
	own func(*acp.Update) bool
	// probe runs optional feature probes after initialize succeeds.
	probe func(context.Context, *acpAdapter) map[string]compat.Observation
}

// acpHistory is where the sessions of an agent and their messages are read.
type acpHistory interface {
	list(ctx context.Context, dir string) ([]agentSessionSummary, error)
	find(id string) (agentSessionSummary, bool)
	messages(context.Context, *acpSession) ([]obj, error)
	remove(context.Context, *acpSession) error
	// forget drops the session that was opened only to read the catalog.
	forget(ctx context.Context, id string)
	// opened tells of a new session, or of one forked from another.
	opened(s, from *acpSession)
	// replay tells that the agent is about to load the session. The returned
	// function takes the outcome.
	replay(id string) func(error)
	// begin records a prompt before it is sent, end the end of its turn and why
	// that was not a good one.
	begin(ctx context.Context, s *acpSession, id, text string, input obj) error
	end(*acpSession, *agentFailure)
	// entry finds the stored message an update of a running turn belongs to.
	entry(*acpSession, *acp.Update) storedMessage
}

type acpSession struct {
	ID            string
	ACPID         string
	Directory     string
	Title         string
	Model         string
	Agent         string
	Thinking      string
	CreatedMs     int64
	UpdatedMs     int64
	ForkOf        string
	Loaded        bool
	loading       *acpLoad
	configuring   chan struct{} // holds a value while its choices are made
	options       acpChoices
	Active        bool    // the prompt of its run is sent
	run           *acpRun // what it is busy with
	ReadOnly      bool
	Metadata      obj
	Permissions   []any
	ContextUsed   int64
	ContextSize   int64
	ActiveMsgID   string
	activeEntry   string // its stored ID, known from its first tool call
	activeName    string // what the agent calls it, if it began without a name
	nameless      bool   // it began without a name, which may still come
	TurnID        string
	ActiveStepSet bool
	calls         map[string]acpCall // of the running turn
	plan          []acp.PlanEntry
	planCall      string // the tool call that is the plan, not a tool to show
	FilePath      string // of an agent that keeps its sessions in files
	fileSought    bool
	ToolMeta      map[string]acpToolMeta
	toolKey       string    // opens ez-code's tools for this session (toolBridge)
	lastUsed      time.Time // last active timestamp for idle memory reaping
}

func (a *acpAdapter) reapIdleSessions(idle time.Duration) int {
	if idle <= 0 {
		return 0
	}
	cutoff := time.Now().Add(-idle)
	reaped := 0
	a.mu.Lock()
	for _, s := range a.sessions {
		if s.Active || s.run != nil || len(s.Permissions) > 0 {
			s.lastUsed = time.Now()
			continue
		}
		if s.lastUsed.IsZero() {
			s.lastUsed = time.Now()
			continue
		}
		if s.lastUsed.Before(cutoff) && (len(s.calls) > 0 || len(s.plan) > 0 || len(s.ToolMeta) > 0) {
			s.calls = nil
			s.plan = nil
			s.ToolMeta = nil
			reaped++
		}
	}
	a.mu.Unlock()
	if reaped > 0 {
		a.store.history.Store(nil)
	}
	return reaped
}

func newACPAdapter(cli *acpCLI, c Config) *acpAdapter {
	a := &acpAdapter{cli: cli, cfg: c, home: resolveAgentDir(c), version: c.Version, hub: newProviderSSEHub(), attn: newPendingAttentionStore(), sessions: map[string]*acpSession{}}
	a.history = cli.history(a)
	return a
}

// plain tells whether the agent is known only by what it says over ACP.
func (a *acpAdapter) plain() bool { return plainACP(a.cfg.Protocol) }

func startACPProvider(ctx context.Context, cli *acpCLI, c Config, workspace string, surfaces *surfaceBroker, logs *nativeLogBuffer) (*Provider, error) {
	if logs == nil {
		logs = newNativeLogBuffer()
	}
	a := newACPAdapter(cli, c)
	a.logs = logs
	if err := os.MkdirAll(a.home, 0700); err != nil {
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
	if cwd == "" || a.plain() {
		cwd = a.home
	}
	if a.proc, err = startGatedSubprocess(ctx, c, append(slices.Clone(cli.args), c.Args...), cwd, env, logs); err != nil {
		return nil, err
	}
	if err := a.store.open(c, surfaces); err != nil {
		a.proc.stop()
		return nil, err
	}
	a.buildRoutes()
	a.conn = acp.Connect(ctx, a.proc.stdout, a.proc.stdin, a, a.log)

	if err := a.initialize(ctx); err != nil {
		a.proc.stop()
		a.hub.close()
		return nil, err
	}

	files := map[string]agentMedia{}
	for _, m := range a.models {
		files[str(m["providerID"])+"/"+str(m["id"])] = a.media
	}
	assess := compat.Default().EvaluateVersion(c.Protocol, a.version, false)
	p := &Provider{
		agentFiles:      files,
		Config:          c,
		upstream:        assess.Tier == compat.TierVerifiedAnchor,
		acp:             a,
		manageSessions:  true,
		jobSupport:      new(atomic.Int32),
		contextUsage:    new(atomic.Int32),
		recovery:        make(chan struct{}, 1),
		refreshRequests: make(chan *Provider, 8),
		catalog:         new(atomic.Pointer[nativeCatalog]),
		workspace:       workspace,
		startDirectory:  workspace,
		address:         "http://inprocess." + c.Protocol,
		password:        token(),
		epoch:           token()[:16],
		pid:             a.proc.pid,
		exited:          make(chan struct{}),
		logs:            logs,
		requests:        &uncontractedRequests{},
		client: &http.Client{
			Transport:     &inProcessTransport{handler: a.mux, hub: a.hub},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	if a.version != "" {
		p.Config.Version = a.version
	}
	var ezToolsObs compat.Observation
	if c.PluginPolicy == "disabled" {
		ezToolsObs = compat.Observation{Observed: true, Disabled: true, Source: compat.SourceACPProbe, Reason: "pluginPolicy가 disabled로 설정되어 있습니다."}
	} else if surfaces != nil && (!a.plain() || a.can.MCP.HTTP) {
		if bridge, err := surfaces.startMCPBridge(ctx, p); err == nil {
			a.mu.Lock()
			a.tools = bridge
			a.mu.Unlock()
			p.ezTools = true
			ezToolsObs = compat.Observation{Observed: true, OK: true, Source: compat.SourceACPProbe}
		} else {
			ezToolsObs = compat.Observation{Observed: true, OK: false, Source: compat.SourceACPProbe, Reason: "ez-code MCP 브리지를 시작하지 못했습니다."}
		}
	} else {
		ezToolsObs = compat.Observation{Observed: true, Disabled: true, Source: compat.SourceACPProbe, Reason: "ez-code 도구 브리지가 비활성화되어 있습니다."}
	}
	obs := map[string]compat.Observation{
		"core": {Observed: true, OK: true, Source: compat.SourceACPProbe},
	}
	if c.Protocol == protocolOMPACP {
		hasModels := len(a.models) > 0
		hasPlan := slices.ContainsFunc(a.agents, func(ag obj) bool { return str(ag["id"]) == "plan" })
		obs["modelSelection"] = compat.Observation{Observed: true, OK: hasModels, Source: compat.SourceACPProbe, Reason: condReason(hasModels, "OMP 카탈로그에서 사용 가능한 모델을 확인하지 못했습니다.")}
		obs["todoTool"] = compat.Observation{Observed: true, OK: a.cli.todo, Source: compat.SourceACPProbe}
		obs["readOnlyGitReview"] = compat.Observation{Observed: true, OK: hasPlan, Source: compat.SourceACPProbe, Reason: condReason(hasPlan, "OMP 카탈로그에서 plan 모드를 확인하지 못했습니다.")}
		obs["ezTools"] = ezToolsObs
	}
	if cli.probe != nil {
		for k, v := range cli.probe(ctx, a) {
			obs[k] = v
		}
	}
	p.compatObs = obs
	go func() {
		<-a.conn.Done()
		select {
		case <-a.proc.exited: // its output ends a moment before
		case <-ctx.Done():
		case <-time.After(time.Second):
			a.end("CLI가 출력을 닫아 더 통신할 수 없으므로 프로세스를 종료했습니다.")
		}
	}()
	go func() {
		reaper := time.NewTicker(time.Minute)
		defer reaper.Stop()
		for {
			select {
			case <-a.proc.exited:
				return
			case <-ctx.Done():
				return
			case <-reaper.C:
				a.reapIdleSessions(configuredWorkerIdle())
			}
		}
	}()
	go func() {
		<-a.proc.exited
		a.conn.Close()
		a.mu.Lock()
		a.gone = true
		a.mu.Unlock()
		a.attn.cancelAll()
		a.awaitRuns()
		a.store.history.Store(nil)
		a.hub.close()
		close(p.exited)
	}()
	return p, nil
}

func (a *acpAdapter) initialize(ctx context.Context) error {
	startup := 20 * time.Second
	if a.plain() {
		startup = time.Minute // it may be a package runner that has to download it
	}
	initCtx, cancel := context.WithTimeout(ctx, startup)
	defer cancel()
	var agent acp.InitializeResult
	if err := a.call(initCtx, "initialize", acp.InitializeParams{ProtocolVersion: 1, ClientInfo: acp.Implementation{Name: "ez-code", Version: productVersion}}, &agent); err != nil {
		return fmt.Errorf("%s acp initialize: %w", a.cli.name, err)
	}
	if v := agent.ProtocolVersion; v > 1 {
		// The agent answers with another version if it does not speak ours.
		return fmt.Errorf("이 CLI는 ACP 버전 %d로 통신합니다. ez-code는 버전 1만 지원합니다.", v)
	}
	if v := strings.TrimSpace(agent.AgentInfo.Version); v != "" {
		a.version = v
	}
	a.can, a.media = agent.AgentCapabilities, agentMedia(agent.AgentCapabilities.Prompt)
	if a.plain() {
		return a.discoverCatalog(initCtx)
	}

	// OMP opens its first session to report the models. A slow process
	// start must not consume that session's entire time budget.
	probe, finish := context.WithTimeout(ctx, 20*time.Second)
	defer finish()
	if err := a.discoverCatalog(probe); err != nil {
		// A timed-out probe cannot populate the adapter later. Let the
		// supervisor recover instead of polling an empty catalog.
		if probe.Err() != nil {
			return fmt.Errorf("%s acp catalog: %w", a.cli.name, probe.Err())
		}
		a.log("catalog probe warning: " + err.Error())
	}
	return nil
}

// awaitRuns lets the runs tell that they are over before their events have
// nowhere to go. They end by themselves once the process has.
func (a *acpAdapter) awaitRuns() {
	over := make(chan struct{})
	go func() {
		a.runs.Wait()
		close(over)
	}()
	select {
	case <-over:
	case <-time.After(5 * time.Second):
		a.log("a run did not end with the process")
	}
}

func (a *acpAdapter) log(text string) {
	_, _ = a.logs.Write([]byte("[ez-code] " + a.cli.name + " acp " + text + "\n"))
}

func (a *acpAdapter) call(ctx context.Context, method string, params, result any) error {
	err := a.conn.Call(ctx, method, params, result)
	if errors.Is(err, acp.ErrClosed) {
		return fmt.Errorf("%s acp exited", a.cli.name)
	}
	return err
}

// sessionServers is what the agent opens a session in dir with, whether a new
// one, a stored one or a copy: ez-code's tools under a key of the session's own.
func (a *acpAdapter) sessionServers(dir, session string) (servers []acp.MCPServer, key string) {
	a.mu.Lock()
	tools := a.tools
	a.mu.Unlock()
	if tools == nil {
		return []acp.MCPServer{}, ""
	}
	key = tools.key(session, dir)
	return []acp.MCPServer{{Name: "ez-code-surface", Type: "http", URL: tools.url, Headers: []acp.Header{{Name: "Authorization", Value: "Bearer " + key}}}}, key
}

// close lets go of a session. Not every agent can.
func (a *acpAdapter) close(ctx context.Context, id string) error {
	if a.plain() && a.can.Session.Close == nil {
		return nil
	}
	return a.call(ctx, "session/close", acp.SessionID{SessionID: id}, nil)
}

// discoverCatalog opens a session to see what can be chosen in one.
func (a *acpAdapter) discoverCatalog(ctx context.Context) error {
	dir := a.home
	if !a.plain() {
		var err error
		if dir, err = os.MkdirTemp("", "ez-"+a.cli.name+"-catalog-"); err != nil {
			return err
		}
		defer os.RemoveAll(dir)
	}
	var probe acp.Session
	err := a.call(ctx, "session/new", acp.SessionParams{Cwd: dir, MCPServers: []acp.MCPServer{}}, &probe)
	if err == nil && probe.SessionID != "" {
		_ = a.close(ctx, probe.SessionID)
		a.history.forget(ctx, probe.SessionID)
	}
	if a.plain() {
		if probe, err = a.keepCatalog(probe, err); err != nil {
			return err
		}
	}
	var meta map[string]agentModelMeta
	if a.cli.models != nil {
		meta = a.cli.models(a.home)
	}
	choices := a.choices(probe)

	agents, models, variants := []obj{}, []obj{}, []any{}
	for _, mode := range choices["mode"].options {
		agents = append(agents, obj{"id": mode, "mode": "primary", "hidden": false})
	}
	for _, level := range choices["thinking"].options {
		variants = append(variants, obj{"id": level})
	}
	var defaultModel string
	for _, value := range choices["model"].options {
		prov, id := splitModelID(value)
		if prov == "" || id == "" {
			continue
		}
		model := obj{"providerID": prov, "id": id, "enabled": true, "variants": variants}
		if limit := meta[value].ContextWindow; limit > 0 {
			model["limit"] = obj{"context": float64(limit)}
		}
		models = append(models, model)
		if value == choices["model"].current {
			defaultModel = value
		}
	}

	a.mu.Lock()
	a.models = models
	a.agents = agents
	a.defaultModel = defaultModel
	a.mu.Unlock()
	return err
}

func (a *acpAdapter) sessionObj(s *acpSession) obj {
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
	if s.ForkOf != "" {
		out["fork"] = obj{"sessionID": s.ForkOf}
	}
	if s.Metadata != nil {
		out["metadata"] = s.Metadata
	}
	if s.Permissions != nil {
		out["permissions"] = s.Permissions
	}
	return out
}

func (a *acpAdapter) getOrLoadSessionState(sid string) *acpSession {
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
	stored, ok := a.history.find(native)
	if !ok {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.sessions[sid]; s != nil {
		cp := *s
		return &cp
	}
	s := a.fromStored(stored)
	a.sessions[s.ID] = s
	a.sessions[s.nativeID()] = s
	cp := *s
	return &cp
}

func (s *acpSession) nativeID() string {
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

func (a *acpAdapter) buildRoutes() {
	mux := http.NewServeMux()
	a.mux = mux

	registerAdapterRoute(mux, "GET", "/api/info", func(w http.ResponseWriter, _ *http.Request) {
		writeWrappedJSON(w, obj{"version": a.version, "protocol": a.cfg.Protocol})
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
		writeAdapterConfig(w, def, a.cli.todo)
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
		disk, err := a.history.list(r.Context(), dir)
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
				s := a.fromStored(d)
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
			dir = a.home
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
		var opened acp.Session
		if err := a.call(r.Context(), "session/new", acp.SessionParams{Cwd: dir, MCPServers: servers}, &opened); err != nil {
			if signIn := a.signInProblem(err); signIn != err {
				http.Error(w, signIn.Error(), http.StatusUnauthorized)
				return
			}
			a.log("session/new failed: " + agentWords(err))
			http.Error(w, agentWords(err), http.StatusBadGateway)
			return
		}
		sid := opened.SessionID
		if !nativeID(sid) {
			http.Error(w, a.cli.name+" acp did not return sessionId", http.StatusBadGateway)
			return
		}
		choices := a.choices(opened)
		if agent == "" {
			agent = choices["mode"].current
		}
		if modelFull == "" && modelRef == nil {
			modelFull = choices["model"].current
		}
		now := time.Now().UnixMilli()
		s := &acpSession{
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
			toolKey:     key,
		}
		// If caller supplied an explicit review ID, honor it for read-only review verification.
		if explicitID := str(body["id"]); explicitID != "" && readOnly {
			s.ID = explicitID
		}
		var err error
		s.options, err = a.selectConfig(r.Context(), sid, choices, s.settings())
		if a.plain() {
			s.Thinking = s.options["thinking"].current
		}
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
		a.history.opened(s, nil)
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
		if title != "" { // what else comes here are notes of the Daemon's own
			live.UpdatedMs = time.Now().UnixMilli()
		}
		out := a.sessionObj(live)
		a.mu.Unlock()
		a.remember(live)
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
		if s.run != nil {
			http.Error(w, "실행 중인 세션입니다.", http.StatusConflict)
			return
		}
		native := s.nativeID()
		if s.Loaded {
			if err := a.close(r.Context(), native); err != nil {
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
		if err := a.history.remove(r.Context(), s); err != nil {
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
		a.stop(s)
		w.WriteHeader(http.StatusNoContent)
	})

	registerAdapterRoute(mux, "POST", "/api/session/{id}/fork", func(w http.ResponseWriter, r *http.Request) {
		sid := r.PathValue("id")
		s := a.getOrLoadSessionState(sid)
		if s == nil {
			http.NotFound(w, r)
			return
		}
		if err := a.ensureLoaded(r.Context(), s); err != nil {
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
		var opened acp.Session
		if err := a.call(r.Context(), "session/fork", acp.SessionParams{SessionID: s.nativeID(), Cwd: s.Directory, MCPServers: servers}, &opened); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		newID := opened.SessionID
		if !nativeID(newID) || newID == s.nativeID() {
			http.Error(w, "fork did not return sessionId", http.StatusBadGateway)
			return
		}
		now := time.Now().UnixMilli()
		forked := &acpSession{
			ID:        newID,
			Directory: s.Directory,
			Title:     s.Title + " (분기)",
			Model:     s.Model,
			Agent:     s.Agent,
			Thinking:  s.Thinking,
			CreatedMs: now,
			UpdatedMs: now,
			ForkOf:    s.ID,
			Loaded:    true,
			toolKey:   key,
		}
		var err error
		forked.options, err = a.selectConfig(r.Context(), newID, a.choices(opened), forked.settings())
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
		a.history.opened(forked, s)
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
		release, ok := a.claim(w, s)
		if !ok {
			return
		}
		defer release()
		if err := a.ensureLoaded(r.Context(), s); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		// It is a turn of the conversation, though not one of the user's.
		if err := a.history.begin(r.Context(), s, "", "/compact", nil); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		a.start(s, "", []acp.Block{acp.Text("/compact")}, true)
		writeWrappedJSON(w, obj{"status": "started"})
	})

	history := func(w http.ResponseWriter, r *http.Request) {
		sid := r.PathValue("id")
		s := a.getOrLoadSessionState(sid)
		if s == nil {
			http.NotFound(w, r)
			return
		}
		if indexed, ok := a.history.(interface {
			serveIndexed(http.ResponseWriter, *http.Request, *acpSession, func([]obj)) (bool, error)
		}); ok {
			if handled, err := indexed.serveIndexed(w, r, s, func(msgs []obj) {
				a.enrichMessagesWithToolMeta(sid, msgs)
			}); handled {
				return
			} else if err != nil {
				serveAgentHistory(w, r, nil, err)
				return
			}
		}
		msgs, err := a.history.messages(r.Context(), s)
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

	// Benign empty-list endpoints for optional V2 subsystems.
	empty := func(w http.ResponseWriter, _ *http.Request) { writeWrappedJSON(w, []any{}) }
	registerAdapterRoute(mux, "GET", "/api/permission/saved", empty)
	registerAdapterRoute(mux, "GET", "/api/experimental/job", empty)
	registerAdapterRoute(mux, "GET", "/api/shell", empty)
	registerAdapterRoute(mux, "GET", "/api/project", empty)
	registerAdapterRoute(mux, "GET", "/api/command", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		commands, known := a.commands[r.URL.Query().Get("location[directory]")]
		if !known {
			commands = a.commands[""]
		}
		a.mu.Unlock()
		writeWrappedJSON(w, nonNilSlice(commands))
	})
	registerAdapterRoute(mux, "GET", "/api/skill", empty)
	registerAdapterRoute(mux, "GET", "/api/mcp", empty)

	if a.cli.routes != nil {
		a.cli.routes(a)
	}
}

func (a *acpAdapter) handlePromptRequest(w http.ResponseWriter, r *http.Request, isCommand bool) {
	s := a.getOrLoadSessionState(r.PathValue("id"))
	if s == nil {
		http.NotFound(w, r)
		return
	}
	var body obj
	if err := decodeBodyJSON(r, &body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	release, ok := a.claim(w, s)
	if !ok {
		return
	}
	defer release()
	if a.plain() {
		s = a.adopt(s, object(body["selection"]))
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
	var prompt []acp.Block
	if text != "" {
		prompt = append(prompt, acp.Text(text))
	}
	for _, file := range blocks {
		prompt = append(prompt, acp.Block{Type: str(file["type"]), MimeType: str(file["mimeType"]), Data: str(file["data"])})
	}
	if err := a.ensureLoaded(r.Context(), s); err != nil {
		rejectAgentSelection(w)
		return
	}
	id := str(body["id"])
	if err := a.history.begin(r.Context(), s, id, text, body); err != nil {
		http.Error(w, "메시지 식별자를 기록하지 못했습니다.", http.StatusServiceUnavailable)
		return
	}
	a.start(s, id, prompt, false)
	writeAgentAccepted(w, s.ID, body)
}
