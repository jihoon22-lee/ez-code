package ade

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ez-code/internal/compat"
)

// The Claude Code Provider runs the user's own `claude`, signed in as in their
// terminal, through its documented stream-json mode. A chat that works has a
// process of its own, which continues the transcript Claude Code keeps. ez-code
// reads those transcripts, writes nothing into the user's profile and does not
// look at the sign-in.
//
// This file starts the Provider and knows what Claude Code offers.
// provider_claude_chats.go keeps the chats, provider_claude_runs.go their
// processes, provider_claude_queue.go brings them the user's messages,
// provider_claude_events.go follows what those report,
// provider_claude_items.go turns transcripts into messages, and
// provider_claude_requests.go puts questions to the user.

// claudeVerified is the release whose traffic was recorded and tested.
const claudeVerified = "2.1.357"

// Claude Code names no provider for its models. They come from wherever the
// user's own sign-in points.
const claudeProvider = "anthropic"

// The permission modes by the names a session shows. claudeDefault leaves the
// choice to the user's settings; claudeManual is what Claude Code calls
// "default": it asks before every change.
const (
	claudeDefault = "default"
	claudeManual  = "manual"
	claudePlan    = "plan"
)

type claudeAdapter struct {
	ctx      context.Context // ends with the Provider
	store    agentSessions
	cfg      Config
	version  string
	folder   string // Claude Code's own, with the transcripts in it
	home     string // the home folder it gets
	neutral  string
	hub      *providerSSEHub
	attn     *pendingAttentionStore
	logs     *nativeLogBuffer
	mux      *http.ServeMux
	upgraded func() // tells the Daemon that the sign-in state changed
	signIn   *atomic.Pointer[string]
	bridge   http.Handler // ez-code's tools for agents, when they are offered
	tools    *toolBridge  // whose key a call to them carries

	// spawn starts `claude` with these arguments in a folder, and run starts it
	// to its end and tells only whether it succeeded and what it printed.
	spawn func(args []string, dir string, stderr io.Writer) (*gatedSubprocess, error)
	run   func(ctx context.Context, args ...string) ([]byte, error)

	patience, startLimit, stopLimit, writeLimit time.Duration

	probing sync.Mutex // one probe at a time

	mu        sync.Mutex
	catalog   claudeCatalog
	commands  map[string]claudeCommands // by folder
	chats     map[string]*claudeChat
	files     map[string]claudeFile  // what is known of a transcript, by path
	drafts    map[string]claudeBlank // sessions Claude Code has no file of yet
	limits    map[string]obj         // the account's limits by their window
	limitTold string                 // the one it last reported on
	heard     map[string]bool        // messages this version does not know, noted once
	told      string                 // the version a change to was told of
}

type claudeCatalog struct {
	read     time.Time
	version  string
	models   []claudeModel
	standard string // the model the user's settings give, by its value
	mode     string // the mode the user's settings give, in Claude Code's words
	modes    []string
}

type claudeModel struct {
	value, resolved, name string
	efforts               []string
	window                int64
}

// claudeCommands are the commands and skills for a folder.
type claudeCommands struct {
	read time.Time
	all  []any // as Claude Code lists them
	list []obj // those ez-code offers
}

func claudeCommandsOf(hello obj) claudeCommands {
	return claudeCommands{time.Now(), rows(hello["commands"]), claudeCommandList(hello)}
}

func newClaudeAdapter(ctx context.Context, c Config, neutral string, logs *nativeLogBuffer) *claudeAdapter {
	a := &claudeAdapter{
		ctx: ctx, cfg: c, version: c.Version, folder: resolveAgentDir(c), neutral: neutral,
		hub: newProviderSSEHub(), attn: newPendingAttentionStore(), logs: logs, signIn: new(atomic.Pointer[string]),
		commands: map[string]claudeCommands{}, chats: map[string]*claudeChat{}, files: map[string]claudeFile{}, drafts: map[string]claudeBlank{}, limits: map[string]obj{},
		heard: map[string]bool{}, patience: claudePatience, startLimit: claudeStartLimit, stopLimit: claudeStopLimit, writeLimit: claudeWriteLimit,
	}
	a.routes()
	return a
}

func startClaudeProvider(ctx context.Context, c Config, surfaces *surfaceBroker, logs *nativeLogBuffer) (*Provider, error) {
	a, err := installedClaude(ctx, c, logs)
	if err != nil {
		return nil, err
	}
	return a.serve(surfaces)
}

// installedClaude is an adapter for the program the user has.
func installedClaude(ctx context.Context, c Config, logs *nativeLogBuffer) (*claudeAdapter, error) {
	if logs == nil {
		logs = newNativeLogBuffer()
	}
	if c.Management != "external" {
		if err := ensureProfileDirs(c.Profile); err != nil {
			return nil, err
		}
	}
	env, err := claudeEnv(c)
	if err != nil {
		return nil, err
	}
	// Questions that are about no chat are asked in an empty folder of ez-code's.
	// In a Project's, Claude Code would run what the repository configures.
	neutral := filepath.Join(Root(), "profiles", c.ID, "claude-start")
	if err := os.MkdirAll(neutral, 0700); err != nil {
		return nil, err
	}
	a := newClaudeAdapter(ctx, c, neutral, logs)
	for _, v := range env {
		if home, ok := strings.CutPrefix(v, "HOME="); ok && filepath.IsAbs(home) {
			a.home = filepath.Clean(home)
		}
	}
	a.spawn = func(args []string, dir string, stderr io.Writer) (*gatedSubprocess, error) {
		return startGatedSubprocess(ctx, c, args, dir, env, stderr)
	}
	a.run = func(ctx context.Context, args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, c.Executable, args...)
		cmd.Env, cmd.Dir, cmd.WaitDelay = env, neutral, versionProbeWaitDelay
		return cmd.Output()
	}
	return a, nil
}

// serve finds out what this Claude Code offers and makes the Provider of it.
func (a *claudeAdapter) serve(surfaces *surfaceBroker) (*Provider, error) {
	c := a.cfg
	if err := a.store.open(c, surfaces); err != nil {
		return nil, err
	}
	var err error
	if a.drafts, err = a.store.drafts(); err != nil {
		return nil, err
	}
	ready, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	a.checkSignIn(ready)
	if err := a.discover(ready); err != nil {
		if problem := a.signedOut(); problem != "" {
			err = claudeRefusal(problem) // the likely reason
		}
		return nil, fmt.Errorf("claude: %w", err)
	}
	a.version = a.catalog.version

	files := map[string]agentMedia{}
	for _, m := range a.catalog.models {
		files[claudeProvider+"/"+m.value] = agentMedia{Image: true}
	}
	assessment := compat.Default().EvaluateVersion(protocolClaude, a.version, false)
	p := &Provider{
		agentFiles:      files,
		Config:          c,
		upstream:        assessment.Tier == compat.TierVerifiedAnchor,
		signIn:          a.signIn,
		manageSessions:  true,
		jobSupport:      new(atomic.Int32),
		contextUsage:    new(atomic.Int32),
		recovery:        make(chan struct{}, 1),
		refreshRequests: make(chan *Provider, 8),
		catalog:         new(atomic.Pointer[nativeCatalog]),
		// No workspace: nothing was started in one. A process gets there only
		// through a request that names it, and each of those has to pass the
		// question whether its repository is trusted (configTrust).
		address:  "http://inprocess.claude-code",
		password: token(),
		epoch:    token()[:16],
		pid:      os.Getpid(),
		exited:   make(chan struct{}),
		logs:     a.logs,
		requests: &uncontractedRequests{},
		client: &http.Client{
			Transport:     &inProcessTransport{handler: a.mux, hub: a.hub},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	p.Config.Version = a.version
	p.jobSupport.Store(1)
	if surfaces != nil {
		if c.PluginPolicy != "disabled" {
			a.tools = &toolBridge{keys: map[[sha256.Size]byte]toolBinding{}}
			a.bridge, p.ezTools = surfaces.mcpBridgeHandler(p, p.epoch, a.tools), true
		}
		if state := surfaces.state; state != nil {
			a.upgraded = func() {
				state.mu.Lock()
				defer state.mu.Unlock()
				state.emit("", "providers", state.providerViews())
			}
		}
	}
	ezObs := compat.Observation{Observed: true, OK: p.ezTools, Source: compat.SourceRPCProbe}
	if c.PluginPolicy == "disabled" {
		ezObs = compat.Observation{Observed: true, Disabled: true, Source: compat.SourceRPCProbe, Reason: "pluginPolicy가 disabled로 설정되어 있습니다."}
	} else if !p.ezTools {
		ezObs.Reason = "ez-code MCP 브리지를 초기화하지 못했습니다."
	}
	hasModels := len(a.catalog.models) > 0 && len(a.catalog.modes) > 1
	scopeObs := compat.Observation{
		Observed: true,
		OK:       p.upstream,
		Source:   compat.SourcePolicy,
		Reason:   condReason(p.upstream, "Claude Code "+claudeVerified+"에서만 적용을 확인했습니다."),
	}
	p.compatObs = map[string]compat.Observation{
		"core":           {Observed: true, OK: true, Source: compat.SourceRPCProbe},
		"modelSelection": {Observed: true, OK: hasModels, Source: compat.SourceRPCProbe, Reason: condReason(hasModels, "Claude Code 모델 또는 권한 모드 목록을 확인하지 못했습니다.")},
		"contextUsage":   {Observed: true, OK: true, Source: compat.SourceRPCProbe},
		"commands":       {Observed: true, OK: true, Source: compat.SourceRPCProbe},
		"ezTools":        ezObs,
		"projectScope":   scopeObs,
	}
	go func() {
		a.tend()
		a.stop()
		a.attn.cancelAll()
		a.hub.close()
		close(p.exited)
	}()
	return p, nil
}

// claudeEnv is the allow list every agent gets, with what turns the documented
// extras of the protocol on.
func claudeEnv(c Config) ([]string, error) {
	env, err := buildAgentEnv(c)
	if err != nil {
		return nil, err
	}
	return append(env,
		"CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS=1", // when a run starts and ends
		"CLAUDE_CODE_ENABLE_TODO_TOOLS=1",         // the task list, off with -p
		"DISABLE_AUTOUPDATER=1",                   // which version runs is the user's to decide
	), nil
}

// claudeQuiet starts a process that answers questions and takes nothing of a
// repository: no settings of a Project, no MCP server, no hook, no transcript.
var claudeQuiet = []string{"--setting-sources=user", "--strict-mcp-config", "--settings", `{"disableAllHooks":true,"crossSessionInbound":"refuse"}`, "--no-session-persistence"}

// claudeNeeds are parts of the answer to initialize the adapter cannot do
// without. A Claude Code that lacks one is another protocol.
var claudeNeeds = []string{"models", "commands", "current_permission_mode", "session_state", "claude_code_version"}

// claudeAsks are the requests a chat makes later. A process with nothing to do
// takes them without an effect. What it has against one of these is no matter,
// as long as it knows the request.
var claudeAsks = []obj{{"subtype": "apply_flag_settings", "settings": obj{}}, {"subtype": "interrupt", "cancel_queued": true}, {"subtype": "stop_task", "task_id": "none"}}

// claudeUnknown begins the answer to one it does not know.
const claudeUnknown = "Unsupported control request"

// discover asks a process of its own what Claude Code offers this user.
func (a *claudeAdapter) discover(ctx context.Context) error {
	p, err := a.start(ctx, a.neutral, claudeQuiet, nil)
	if err != nil {
		return err
	}
	defer p.sub.stop()
	for _, key := range claudeNeeds {
		if p.hello[key] == nil {
			return fmt.Errorf("이 Claude Code는 ez-code에 필요한 %q 정보를 제공하지 않습니다. Claude Code %s에서 확인했습니다.", key, claudeVerified)
		}
	}
	for _, request := range claudeAsks {
		if _, err := p.ask(ctx, request); err != nil && strings.Contains(err.Error(), claudeUnknown) {
			return fmt.Errorf("이 Claude Code는 ez-code에 필요한 %q 요청을 지원하지 않습니다. Claude Code %s에서 확인했습니다.", request["subtype"], claudeVerified)
		}
	}
	next := claudeCatalog{read: time.Now(), version: str(p.hello["claude_code_version"]), mode: str(p.hello["current_permission_mode"]), modes: []string{claudeDefault}}
	usage, err := p.ask(ctx, obj{"subtype": "get_context_usage", "detail": "summary"})
	if err != nil {
		return fmt.Errorf("이 Claude Code는 컨텍스트 사용량 조회를 지원하지 않습니다: %w", err)
	}
	current := str(usage["model"])
	for _, v := range rows(p.hello["models"]) {
		m := object(v)
		model := claudeModel{value: str(m["value"]), resolved: str(m["resolvedModel"]), name: str(m["displayName"])}
		if model.value == "" {
			continue
		}
		for _, effort := range rows(m["supportedEffortLevels"]) {
			model.efforts = append(model.efforts, str(effort))
		}
		next.models = append(next.models, model)
	}
	next.standard = next.valueOf(current)
	if next.standard == "" && current != "" {
		// The user's settings name a model that is not in the list.
		next.models = append(next.models, claudeModel{value: current, resolved: current, name: current})
		next.standard = current
	}
	for i, m := range next.models {
		if _, err := p.ask(ctx, obj{"subtype": "set_model", "model": m.value}); err != nil {
			return fmt.Errorf("이 Claude Code는 모델 변경을 지원하지 않습니다: %w", err)
		}
		usage, err := p.ask(ctx, obj{"subtype": "get_context_usage", "detail": "summary"})
		if err != nil {
			return err
		}
		window, _ := usage["maxTokens"].(float64)
		next.models[i].window = int64(window)
	}
	// What the user's plan or organization does not allow is refused here. The
	// mode that skips every question is not asked for: it is the user's to set in
	// Claude Code, and then comes with their default.
	for _, mode := range []string{claudeManual, "acceptEdits", claudePlan, "auto", "dontAsk"} {
		if _, err := p.ask(ctx, obj{"subtype": "set_permission_mode", "mode": claudeMode(mode)}); err == nil {
			next.modes = append(next.modes, mode)
		}
	}
	if !slices.Contains(next.modes, claudeManual) {
		return errors.New("이 Claude Code는 권한 모드 변경을 지원하지 않습니다.")
	}
	a.mu.Lock()
	a.catalog = next
	a.commands[a.neutral] = claudeCommandsOf(p.hello)
	a.mu.Unlock()
	return nil
}

// claudeMode is the mode in the words of the protocol, or nothing for the one
// the user's settings decide.
func claudeMode(mode string) string {
	switch mode {
	case claudeDefault:
		return ""
	case claudeManual:
		return "default"
	}
	return mode
}

// claudeModeName is the other way round. standard is the mode the user's
// settings decided on.
func claudeModeName(mode, standard string) string {
	switch mode {
	case standard:
		return claudeDefault
	case "default":
		return claudeManual
	}
	return mode
}

// valueOf is the entry for a model by its full name. Two entries can stand for
// one model: the recommendation, and the model by its own name.
func (c *claudeCatalog) valueOf(name string) string {
	found := ""
	for _, m := range c.models {
		if m.value == name {
			return m.value
		}
		if m.resolved == name && found == "" {
			found = m.value
		}
	}
	return found
}

func (c *claudeCatalog) model(value string) *claudeModel {
	for i := range c.models {
		if c.models[i].value == value {
			return &c.models[i]
		}
	}
	return nil
}

// window is the size of the context of a model, by either name.
func (c *claudeCatalog) window(name string) int64 {
	if m := c.model(c.valueOf(name)); m != nil {
		return m.window
	}
	return 0
}

// views lists the models as OpenCode does. The full names that answers carry
// are only there for the size of their context.
func (c *claudeCatalog) views() []obj {
	out := []obj{}
	for _, m := range c.models {
		variants := []obj{}
		for _, effort := range m.efforts {
			variants = append(variants, obj{"id": effort})
		}
		out = append(out, obj{"providerID": claudeProvider, "id": m.value, "name": cmp.Or(m.name, m.value), "enabled": true,
			"limit": obj{"context": m.window}, "variants": variants})
	}
	listed := map[string]bool{"": true}
	for _, m := range c.models {
		if name := m.resolved; !listed[name] && c.model(name) == nil {
			listed[name] = true
			out = append(out, obj{"providerID": claudeProvider, "id": name, "name": name, "enabled": false, "limit": obj{"context": m.window}, "variants": []obj{}})
		}
	}
	return out
}

// Commands of the terminal program: they change the user's settings, account or
// screen, or what ez-code itself keeps track of.
var claudeHidden = []string{"clear", "login", "logout", "model", "effort", "fast", "config", "output-style", "color", "focus", "heapdump",
	"mcp", "agents", "auto-mode-setup", "autocompact", "rename", "reload-plugins", "reload-skills", "doctor", "workflow-launch-exec",
	"resume", "exit", "quit", "permissions", "hooks", "plugin", "theme", "vim", "terminal-setup", "upgrade", claudeLoop}

// What repeats is planned in ez-code. A process would forget its own plans when
// it is closed, and nobody would see them.
const claudeLoop = "loop"

var claudePlanners = []string{"CronCreate", "CronDelete", "CronList", "ScheduleWakeup"}

func claudeCommandList(hello obj) []obj {
	out := []obj{}
	for _, v := range rows(hello["commands"]) {
		command := object(v)
		name := str(command["name"])
		if name == "" || strings.HasPrefix(name, "_") || slices.Contains(claudeHidden, name) {
			continue
		}
		out = append(out, obj{"name": name, "description": clippedText(str(command["description"]), 500)})
	}
	return out
}

// How long a list is good for. Every one costs a process, and the Daemon asks
// for the models each minute.
const (
	claudeCatalogFor  = 10 * time.Minute
	claudeCommandsFor = 5 * time.Minute
)

// refresh asks again after a while: the user can change plan and settings at
// any time, or update Claude Code.
func (a *claudeAdapter) refresh(ctx context.Context) {
	a.probing.Lock()
	defer a.probing.Unlock()
	a.mu.Lock()
	old := time.Since(a.catalog.read) > claudeCatalogFor
	a.mu.Unlock()
	if !old {
		return
	}
	if err := a.discover(ctx); err != nil {
		a.log("catalog: %v", err)
		a.mu.Lock()
		a.catalog.read = time.Now().Add(time.Minute - claudeCatalogFor) // not again at once
		a.mu.Unlock()
	}
}

// commandsIn lists the commands for a folder, those of its repository included.
// The question whether that is trusted was answered before a request got here.
func (a *claudeAdapter) commandsIn(ctx context.Context, dir string) []obj {
	if dir == "" {
		dir = a.neutral
	}
	a.probing.Lock()
	defer a.probing.Unlock()
	a.mu.Lock()
	known, ok := a.commands[dir]
	a.mu.Unlock()
	if ok && time.Since(known.read) < claudeCommandsFor {
		return known.list
	}
	args := slices.Clone(claudeQuiet)
	if useProjectConfig(a.cfg) && dir != a.neutral {
		args = args[1:]
	}
	p, err := a.start(ctx, dir, args, nil)
	if err != nil {
		a.log("commands: %v", err)
		return append([]obj{}, known.list...)
	}
	p.sub.stop()
	known = claudeCommandsOf(p.hello)
	a.mu.Lock()
	a.commands[dir] = known
	a.mu.Unlock()
	return known.list
}

// signInText says how to sign in where the processes of this Provider look for
// it (see appendProviderPaths).
func (a *claudeAdapter) signInText() string {
	command := "claude"
	switch home, _ := os.UserHomeDir(); {
	case a.folder == defaultAgentProfile(protocolClaude):
	case a.folder != filepath.Join(a.home, ".claude"):
		command = claudeHome + "=" + a.folder + " claude"
	case a.home != home:
		command = "HOME=" + a.home + " claude"
	}
	return "Claude Code에 로그인되어 있지 않습니다. 터미널에서 " + command + "를 실행해 로그인하세요."
}

// checkSignIn asks Claude Code whether somebody is signed in. It would also say
// who; that is not even read.
func (a *claudeAdapter) checkSignIn(ctx context.Context) {
	_, err := a.run(ctx, "auth", "status")
	exit := (*exec.ExitError)(nil)
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return // no answer is not a sign-out
	}
	a.signedIn(err == nil)
}

func (a *claudeAdapter) signedIn(yes bool) {
	problem := ""
	if !yes {
		problem = a.signInText()
	}
	if old := a.signIn.Swap(&problem); (old == nil || *old == "") == yes {
		return
	}
	a.mu.Lock()
	a.catalog.read = time.Time{} // models and modes depend on the account
	a.mu.Unlock()
	if a.upgraded != nil {
		a.upgraded()
	}
}

func (a *claudeAdapter) signedOut() string {
	if problem := a.signIn.Load(); problem != nil {
		return *problem
	}
	return ""
}

func (p *Provider) claudeCapabilities(reasons map[string]string) providerCapabilities {
	clear(reasons)
	reasons["backgroundTools"] = "Claude Code는 실행 중인 도구를 백그라운드로 옮기는 기능을 제공하지 않습니다."
	reasons["modelSpeed"] = "Claude Code의 처리 속도는 Claude Code 설정을 따릅니다."
	reasons["readOnlyGitReview"] = claudeNoReview.Error()
	reasons["sessionDelete"] = claudeNoDelete.Error()
	return providerCapabilities{
		NativeInputs: true, ManageSessions: true, NativeFirstToken: true, Compaction: true, Jobs: true, JobCancellation: true,
		ContextUsage: true, VerifiedDistribution: p.upstream, TodoTool: true, Steering: true,
		ModelSelection: true, ModeSelection: true, ThinkingSelection: true, SessionFork: true, Reasons: reasons,
	}
}

func (a *claudeAdapter) log(format string, args ...any) {
	_, _ = fmt.Fprintf(a.logs, "[ez-code] claude "+format+"\n", args...)
}
