package ade

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"ez-code/internal/compat"
)

type nativeHTTPError struct {
	provider     string
	method, path string
	status       int
	detail       string
	tag          string // OpenCode's name for the refusal, if it gave one
}

// nativeTransportError is a Native request that got no answer. It names the
// Provider and the path without its query, which can carry a directory.
type nativeTransportError struct {
	provider, method, path string
	err                    *url.Error
}

func (e *nativeTransportError) Error() string { return e.err.Error() }
func (e *nativeTransportError) Unwrap() error { return e.err }
func (e *nativeTransportError) timeout() bool { return e.err.Timeout() }

func (e *nativeHTTPError) Error() string {
	if e.detail != "" {
		return fmt.Sprintf("%s %s: HTTP %d (%s)", e.method, e.path, e.status, e.detail)
	}
	return fmt.Sprintf("%s %s: HTTP %d", e.method, e.path, e.status)
}
func nativeErrorDetail(err error) (int, string) {
	var response *nativeHTTPError
	if errors.As(err, &response) {
		return response.status, response.detail
	}
	return 0, ""
}
func nativeStatus(err error) int {
	var response *nativeHTTPError
	if errors.As(err, &response) {
		return response.status
	}
	return 0
}

// locationGone reports that an OpenCode has nothing of the folder it was asked
// about: the folder is not there, and was not read since the process started.
// A folder that was read before it was deleted is answered for as ever, with
// what goes on there.
func locationGone(err error) bool {
	var response *nativeHTTPError
	return errors.As(err, &response) && response.tag == "LocationNotFoundError"
}

type obj = map[string]any

func object(v any) obj { m, _ := v.(map[string]any); return m }
func str(v any) string { s, _ := v.(string); return s }
func rows(v any) []any { a, _ := v.([]any); return a }
func token() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// Config is a row of providers.json. A row that setup-dev-providers.py
// --external wrote before v0.9.1 also has executableSHA256; it is not read.
type Config struct {
	// Assigned from the registry. Never trust an ID supplied by a client.
	storageScope                                     string
	ID, Name, Version, Protocol, Executable, Profile string
	Management                                       string            `json:"management,omitempty"`
	PluginPolicy                                     string            `json:"pluginPolicy,omitempty"`
	BoundaryPlugin                                   bool              `json:"boundaryPlugin,omitempty"`
	StartupPolicy                                    string            `json:"startupPolicy,omitempty"`
	Env                                              map[string]string `json:"env,omitempty"`
	SessionPath                                      string            `json:"sessionPath,omitempty"`
	AllowEnv                                         []string          `json:"allowEnv,omitempty"`
	NativeConfig                                     string            `json:"nativeConfig,omitempty"`
	InheritPath                                      *bool             `json:"inheritPath,omitempty"`
	EnableProjectConfig                              *bool             `json:"enableProjectConfig,omitempty"`
	// TodoTool turns OpenCode's to-do tool on, whatever its config files say.
	// Off leaves the choice to them.
	TodoTool bool `json:"todoTool,omitempty"`
	// TreatAs names a pinned version whose verified features the operator
	// wants on an executable that is not that version's official file. Kept
	// for upgrade/rollback backward compatibility with older Gateways and
	// providers.json registrations.
	TreatAs string `json:"treatAs,omitempty"`
	// TrustSecurityBoundaries opts an unpinned OpenCode V2 binary into
	// read-only Git review and verified Project scope status while its
	// permission contract holds within TrustSecurityMajor.
	TrustSecurityBoundaries bool `json:"trustSecurityBoundaries,omitempty"`
	TrustSecurityMajor      int  `json:"trustSecurityMajor,omitempty"`
	// Args are the user's arguments for the executable of an "acp"
	// registration, one list entry each. No shell reads them.
	Args []string `json:"args,omitempty"`
}
type Provider struct {
	agentFiles         map[string]agentMedia
	acp                *acpAdapter // of a running agent that speaks ACP
	upstream           bool
	treatedAs          string
	comparison         *schemaComparison
	compatChecks       map[string]compat.ContractCheck
	compatObs          map[string]compat.Observation
	compatProblem      string
	trustRevoked       bool
	trustRevokedReason string
	manageSessions     bool
	jobSupport         *atomic.Int32
	contextUsage       *atomic.Int32 // 0 not yet known, 1 served, -1 not served by this process
	recovery           chan struct{}
	refreshRequests    chan *Provider
	Config
	workspace, address, password, epoch string
	projectID                           string
	workspaceID                         string
	pid                                 int
	exited                              chan struct{}
	catalog                             *atomic.Pointer[nativeCatalog]
	client                              *http.Client
	logs                                *nativeLogBuffer
	requests                            *uncontractedRequests
	signIn                              *atomic.Pointer[string] // what the user must do to sign in (Claude Code, Codex)
	// trust is the Daemon's set of accepted directories, and trustSaid the
	// user's word for one that is not registered yet (see configTrust).
	trust     *configTrust
	trustSaid bool
	// boundary says the Daemon keeps the Project boundary rules in this
	// Provider's sessions (see project_scope.go). Set, with trust, for every
	// Provider the Daemon starts.
	boundary  bool
	scopeHook *workspaceHooks
	calls     *callMemory // what the questions of its tools are about (tool_calls.go)
	// ezTools: its agents have ez-code's own tools, those for tasks among them.
	ezTools bool
	// startDirectory is the folder the process was started in, when it was
	// given one (an isolated test instance's demo folder; "" in an operating
	// instance, whose process starts in its own profile).
	startDirectory string
}

// observeNativeRequest is set by the package's tests, which fail when a
// request they drove is not in the contract. It is nil in a running Daemon.
var observeNativeRequest func(p *Provider, method, endpoint string)

func (p *Provider) call(ctx context.Context, method, path string, body any) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(data)
	}
	r, err := p.request(ctx, method, path, reader)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	if r.StatusCode == 204 {
		return nil, nil
	}
	var result any
	err = json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&result)
	return result, err
}
func (p *Provider) request(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	if p.client == nil {
		return nil, errors.New("provider offline")
	}
	select {
	case <-p.exited:
		return nil, errors.New("provider process exited")
	default:
	}
	var sent []byte
	if body != nil {
		// Read here so the gate sees the folders a body names.
		var err error
		if sent, err = io.ReadAll(body); err != nil {
			return nil, err
		}
		body = bytes.NewReader(sent)
	}
	// On record before the gate looks at it (configTrust.fly).
	flight := p.fly(path, sent)
	if err := p.refusal(method, path, sent); err != nil {
		flight.land()
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, p.address+path, body)
	if err != nil {
		flight.land()
		return nil, err
	}
	req.SetBasicAuth("opencode", p.password)
	req.Header.Set("Content-Type", "application/json")
	endpoint, _, _ := strings.Cut(path, "?")
	if method == http.MethodGet && endpoint == "/api/event" {
		// The local Native stream carries small latency-sensitive frames.
		// Let each one through without waiting for a gzip flush.
		req.Header.Set("Accept-Encoding", "identity")
	}
	p.requests.note(method, endpoint)
	if observeNativeRequest != nil {
		observeNativeRequest(p, method, endpoint)
	}
	r, err := p.client.Do(req)
	if err != nil {
		flight.land()
		var transport *url.Error
		if errors.As(err, &transport) {
			// The request query can carry a registered directory or a cursor.
			return nil, &nativeTransportError{p.ID, method, endpoint, &url.Error{Op: transport.Op, URL: endpoint, Err: transport.Err}}
		}
		return nil, err
	}
	if r.StatusCode < 200 || r.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		r.Body.Close()
		flight.land()
		var named struct {
			Tag string `json:"_tag"`
		}
		_ = json.Unmarshal(raw, &named)
		return nil, &nativeHTTPError{p.ID, method, endpoint, r.StatusCode, extractNativeErrorDetail(raw), named.Tag}
	}
	r.Body = flight.landWith(ctx, r.Body)
	return r, nil
}
func (p *Provider) unwrap(v any) any {
	return object(v)["data"]
}
func (p *Provider) configure(base string) obj {
	if base == "" {
		return obj{
			"update": "disable", "share": "disabled", "automations": false,
		}
	}
	modelProvider := obj{
		"name": "Local Demo", "package": "@opencode/ai/providers/openai-compatible",
		"settings": obj{"baseURL": base}, "models": obj{"demo": obj{}},
	}
	return obj{
		"update": "disable", "model": "demo/demo", "share": "disabled", "automations": false,
		"providers": obj{"demo": modelProvider},
	}
}
func startProvider(ctx context.Context, c Config, workspace, base string, surfaces *surfaceBroker) (*Provider, error) {
	return startProviderWithLogs(ctx, c, workspace, base, surfaces, nil)
}
func startProviderWithLogs(ctx context.Context, c Config, workspace, base string, surfaces *surfaceBroker, logs *nativeLogBuffer) (*Provider, error) {
	if cli := acpCLIs[c.Protocol]; cli != nil {
		return startACPProvider(ctx, cli, c, workspace, surfaces, logs)
	}
	switch c.Protocol {
	case protocolPiRPC:
		return startPiRPCProviderWithSurfaces(ctx, c, workspace, surfaces, logs)
	case protocolClaude:
		return startClaudeProvider(ctx, c, surfaces, logs)
	case protocolCodex:
		return startCodexProvider(ctx, c, workspace, surfaces, logs)
	}
	if surfaces == nil {
		return startProviderWithBridgeAndLogs(ctx, c, workspace, base, nil, logs)
	}
	return startProviderWithBridgeAndLogs(ctx, c, workspace, base, surfaces.startNative, logs)
}
func startProviderWithBridgeAndLogs(ctx context.Context, c Config, workspace, base string, bridge func(context.Context, *Provider) (string, string, error), logs *nativeLogBuffer) (*Provider, error) {
	if logs == nil {
		logs = newNativeLogBuffer()
	}
	p := &Provider{
		Config: c, jobSupport: new(atomic.Int32), contextUsage: new(atomic.Int32), recovery: make(chan struct{}, 1), refreshRequests: make(chan *Provider, 8), catalog: new(atomic.Pointer[nativeCatalog]), workspace: workspace, startDirectory: workspace, password: token(), epoch: token()[:16], exited: make(chan struct{}),
		logs: logs, requests: &uncontractedRequests{}, calls: &callMemory{},
		client: &http.Client{
			Transport:     nativeTransport(c.ID),
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	switch c.Protocol {
	case protocolOpenCodeV2, "":
	default:
		return nil, errors.New("지원하지 않는 Provider 프로토콜입니다")
	}
	allowedEnv, err := externalEnvironment(c)
	if err != nil {
		return nil, err
	}
	verified, err := verifiedExecutable(c)
	if err != nil {
		return nil, err
	}
	if c.Management == "managed" && !verified {
		return nil, errors.New("managed executable checksum differs from its pinned distribution")
	}
	if c.Management != "" || verified {
		if err := validateNativeDirectories(c); err != nil {
			return nil, err
		}
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := fmt.Sprint(l.Addr().(*net.TCPAddr).Port)
	l.Close()
	p.address = "http://127.0.0.1:" + port
	cfgpath := filepath.Join(c.Profile, "config", "ez-config.json")
	if c.NativeConfig == "" {
		cfg, err := json.Marshal(p.configure(base))
		if err != nil {
			return nil, err
		}
		if err = os.WriteFile(cfgpath, cfg, 0600); err != nil {
			return nil, err
		}
	} else if c.Management == "external" {
		cfgpath = c.NativeConfig
		if !filepath.IsAbs(cfgpath) {
			cfgpath = filepath.Join(c.Profile, "config", cfgpath)
		}
		if info, err := os.Stat(cfgpath); err != nil || !info.Mode().IsRegular() {
			return nil, errors.New("external Native config file is unavailable")
		}
	} else {
		dir, err := filepath.EvalSymlinks(filepath.Join(c.Profile, "config"))
		if err != nil {
			return nil, err
		}
		candidate := c.NativeConfig
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(dir, candidate)
		}
		path, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, errors.New("nativeConfig must be inside the dedicated config directory")
		}
		cfgpath = path
	}
	// The server's command line, run by the process's gate (see nativeGateArg).
	server := exec.Command(c.Executable, "serve", "--hostname", "127.0.0.1", "--port", port)
	if server.Err != nil {
		return nil, server.Err
	}
	cmd := exec.CommandContext(ctx, nativeGateExecutable, append([]string{nativeGateArg, server.Path}, server.Args...)...)
	cmdDir := workspace
	if cmdDir == "" {
		cmdDir = filepath.Join(c.Profile, "home")
	} else if info, statErr := os.Stat(cmdDir); statErr != nil || !info.IsDir() {
		cmdDir = filepath.Join(c.Profile, "home")
	}
	cmd.Dir = cmdDir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	var ownership sync.Mutex
	group := 0
	cmd.Cancel = func() error {
		ownership.Lock()
		defer ownership.Unlock()
		if group == 0 {
			return os.ErrProcessDone
		}
		err := unix.Kill(-group, unix.SIGTERM)
		if errors.Is(err, unix.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 3 * time.Second
	cmd.Stdout = p.logs
	cmd.Stderr = p.logs
	// Only names a pinned binary reads (testdata/native-env.json). Sharing
	// has no switch here: the config the Daemon writes sets share to
	// "disabled", and an operator's own config keeps its own setting.
	cmd.Env = []string{
		"PATH=" + buildProviderPATH(c),
		"LANG=C.UTF-8",
		"GIT_CONFIG_NOSYSTEM=1",
		"OPENCODE_CONFIG=" + cfgpath,
		"OPENCODE_DISABLE_AUTOUPDATE=1",
		"OPENCODE_DISABLE_FILEWATCHER=1",
		"OPENCODE_PASSWORD=" + p.password,
	}
	if !useProjectConfig(c) {
		cmd.Env = append(cmd.Env,
			"OPENCODE_DISABLE_MODELS_FETCH=1",
			"OPENCODE_DISABLE_PROJECT_CONFIG=1",
			"OPENCODE_DISABLE_CLAUDE_CODE=1",
		)
	}
	cmd.Env = append(cmd.Env, allowedEnv...)
	if bridge != nil && (c.PluginPolicy != "disabled" || c.BoundaryPlugin) {
		socketPath, secret, err := bridge(ctx, p)
		if err != nil {
			return nil, err
		}
		env, err := prepareNativeSurfaceTool(c, socketPath, secret)
		if err != nil {
			return nil, err
		}
		cmd.Env = append(cmd.Env, env...)
		p.ezTools = c.PluginPolicy != "disabled"
		p.scopeHook = &workspaceHooks{}
	} else if c.TodoTool {
		cmd.Env = append(cmd.Env, nativeOverlay(todoOverlay(c)))
	}
	cmd.Env = appendProviderPaths(cmd.Env, c)
	if c.Management == "external" {
		raw, err := probeVersion(ctx, nativeVersionProbeTimeout, c.Executable, cmd.Env, cmdDir)
		reported := strings.TrimSpace(string(raw))
		reported = strings.TrimPrefix(reported, "opencode v")
		reported = strings.TrimPrefix(reported, "v")
		if err != nil || reported == "" {
			return nil, errors.New("external CLI version could not be probed")
		}
		if c.Version != "" && compareSemver(reported, c.Version) < 0 {
			return nil, errors.New("external CLI version is older than registered version")
		}
		// Allow forward in-place V2 upgrades (e.g. 2.4.3 -> 2.5.0)
		replaced := reported != c.Version
		c.Version = reported
		p.Config.Version = reported
		if replaced && !verified {
			// The file was hashed against the pins of the registered
			// version. It may be the official file of the one it reports.
			if verified, err = verifiedExecutable(c); err != nil {
				return nil, err
			}
		}
	}
	if verified || c.Management == "external" {
		if err := bindNativeProfile(c); err != nil {
			return nil, err
		}
	}
	records := nativeRecordsOf(ctx)
	gate, err := newNativeGate(cmd)
	if err != nil {
		return nil, err
	}
	// Linux delivers Pdeathsig when the spawning *thread* exits. Keep that
	// thread alive through Wait even when Go retires other worker threads.
	started := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		ownership.Lock()
		err := cmd.Start()
		if err == nil {
			group = cmd.Process.Pid
		}
		ownership.Unlock()
		var recorded string
		if err == nil {
			gate.started()
			pid := cmd.Process.Pid
			nativeStep("started", pid)
			// Written down while it is still the gate, so a Daemon killed
			// from here on leaves the next one a way to end it, and one
			// killed before has started nothing that runs.
			if recorded, err = records.started(c.ID, c.Profile, pid); err == nil {
				nativeStep("recorded", pid)
				err = gate.open(server.Path)
				nativeStep("released", pid)
			}
		}
		gate.close()
		started <- err
		if cmd.Process != nil {
			// Observe exit without reaping so the leader's PID still identifies
			// our process group while we terminate any remaining children.
			var info unix.Siginfo
			for {
				err = unix.Waitid(unix.P_PID, cmd.Process.Pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
				if !errors.Is(err, unix.EINTR) {
					break
				}
			}
			ownership.Lock()
			pid, killed := group, err == nil
			if killed {
				_ = unix.Kill(-group, unix.SIGKILL)
			}
			group = 0
			ownership.Unlock()
			_ = cmd.Wait()
			if killed {
				// The whole group was killed while the leader's PID still
				// named it: nothing of it is left to find.
				records.reaped(pid, recorded)
			}
		}
		close(p.exited)
		p.client.CloseIdleConnections()
	}()
	if err = <-started; err != nil {
		if cmd.Process != nil {
			// Not let through, or the server could not be executed: the gate
			// ends by itself.
			<-p.exited
		}
		return nil, err
	}
	p.pid = cmd.Process.Pid
	probe, finish := context.WithTimeout(ctx, 30*time.Second)
	defer finish()
	for {
		var health any
		if health, err = p.health(probe); err == nil {
			p.upstream = verified
			reported := p.verifyNativeVersion(health)
			if c.Management != "" && reported != "" && c.Version != "" && compareSemver(reported, c.Version) < 0 {
				err = errors.New("Native server reported an older version than registered")
			} else if c.Management == "external" {
				err = p.verifyExternalAuthentication(probe)
			}
			if err == nil && reported != "" {
				p.Config.Version = reported
			}
			if err != nil {
				_ = cmd.Process.Kill()
				<-p.exited
				return nil, err
			}
			if err := p.examineDistribution(probe); err != nil {
				_ = cmd.Process.Kill()
				<-p.exited
				return nil, err
			}
			return p, nil
		}
		select {
		case <-p.exited:
			return nil, errors.New("native server exited before readiness")
		case <-probe.Done():
			_ = cmd.Process.Kill()
			<-p.exited
			return nil, probe.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}
func (p *Provider) health(ctx context.Context) (any, error) {
	return p.call(ctx, "GET", "/api/info", nil)
}

type nativeModelSpeed struct {
	Base   string `json:"base"`
	ID     string `json:"id"`
	Faster bool   `json:"faster"`
}

type agentText struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type nativeCatalog struct {
	speeds         map[string]nativeModelSpeed
	variants       map[string][]string
	contexts       map[string]int64 // context window per model, from limit.context
	models, agents []string
	// listedAgents holds every agent Native lists, in any mode. Pickers offer
	// only primary agents; an existing session may keep using its own stored
	// agent (for example a sub-agent session in "general") while Native lists it.
	listedAgents []string
	// agentTexts is what a CLI calls its modes, where that is not their ID.
	agentTexts   map[string]agentText
	defaultModel string
	// todo says that the agents have a tool to keep a to-do list with.
	todo bool
}

func (p *Provider) choices() nativeCatalog {
	if p.catalog != nil {
		if current := p.catalog.Load(); current != nil {
			return *current
		}
	}
	return nativeCatalog{models: []string{}, agents: []string{}}
}

func (p *Provider) discoverChoices(ctx context.Context) (*nativeCatalog, error) {
	v, err := p.call(ctx, "GET", "/api/model", nil)
	if err != nil {
		return nil, err
	}
	if rows(p.unwrap(v)) == nil {
		return nil, errors.New("invalid native model catalog")
	}
	options := &nativeCatalog{models: p.modelChoices(v), agents: []string{}}
	docs, _ := nativeConfigDocs(ctx, p)
	options.defaultModel = p.configuredDefaultModel(docs)
	options.todo = configuredTodo(docs)
	if options.defaultModel != "" {
		options.models = prioritizeModels(options.models, options.defaultModel)
	} else {
		options.models = prioritizeModels(options.models, "")
	}
	options.variants = map[string][]string{}
	options.contexts = map[string]int64{}
	for _, raw := range rows(p.unwrap(v)) {
		m := object(raw)
		key := str(m["providerID"]) + "/" + str(m["id"])
		if limit, ok := object(m["limit"])["context"].(float64); ok && limit > 0 {
			options.contexts[key] = int64(limit)
		}
		if !slices.Contains(options.models, key) {
			continue
		}
		if speed := object(object(m["experimental"])["speed"]); speed != nil {
			base, id := str(speed["base"]), str(speed["id"])
			if faster, ok := speed["faster"].(bool); ok && base != "" && id != "" {
				if options.speeds == nil {
					options.speeds = map[string]nativeModelSpeed{}
				}
				options.speeds[key] = nativeModelSpeed{base, id, faster}
			}
		}
		for _, raw := range rows(m["variants"]) {
			if id := str(object(raw)["id"]); id != "" {
				options.variants[key] = append(options.variants[key], id)
			}
		}
	}
	v, err = p.call(ctx, "GET", "/api/agent", nil)
	if err != nil {
		return nil, err
	}
	agents := rows(p.unwrap(v))
	if agents == nil {
		return nil, errors.New("invalid native agent catalog")
	}
	for _, x := range agents {
		m := object(x)
		id := str(m["id"])
		if id == "" {
			continue
		}
		// Hidden agents are Native's own (title, summary, compaction): never
		// usable for a prompt. Sub-agent modes are, for their own sessions.
		if m["hidden"] == true {
			continue
		}
		options.listedAgents = append(options.listedAgents, id)
		if m["mode"] == "subagent" {
			continue
		}
		options.agents = append(options.agents, id)
		if name := clippedText(str(m["name"]), 60); name != "" && !strings.EqualFold(name, id) {
			if options.agentTexts == nil {
				options.agentTexts = map[string]agentText{}
			}
			options.agentTexts[id] = agentText{name, clippedText(str(m["description"]), 400)}
		}
	}
	slices.Sort(options.agents)
	slices.Sort(options.listedAgents)
	if i := slices.Index(options.agents, claudeDefault); p.Protocol == protocolClaude && i > 0 {
		// The screens start with the first one. That has to be the mode the user
		// has set in Claude Code, not one that accepts edits without asking.
		options.agents = slices.Insert(slices.Delete(options.agents, i, i+1), 0, claudeDefault)
	}
	return options, nil
}

func (p *Provider) modelChoices(v any) []string {
	ids := []string{}
	add := func(provider, model string) {
		if provider == "" || model == "" {
			return
		}
		id := provider + "/" + model
		if p.NativeConfig != "" || os.Getenv("EZ_CODE_TEST_MODEL_CONTROL") != "1" || id == "demo/demo" {
			ids = append(ids, id)
		}
	}
	for _, x := range rows(p.unwrap(v)) {
		m := object(x)
		if m["enabled"] == true {
			add(str(m["providerID"]), str(m["id"]))
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// configuredTodo says whether the config a Provider runs with gives its agents
// the to-do tool, which every pinned OpenCode leaves out unless asked for.
func configuredTodo(docs []nativeConfigDoc) bool {
	for _, doc := range slices.Backward(docs) {
		if on, set := object(doc.info["experimental"])["todo"].(bool); set {
			return on
		}
	}
	return false
}

func (p *Provider) configuredDefaultModel(docs []nativeConfigDoc) string {
	// 1) The config the Provider runs with
	for _, doc := range slices.Backward(docs) {
		if m := str(doc.info["model"]); strings.Contains(m, "/") {
			return m
		}
		// Here OpenCode names the model "model", not "id" as elsewhere.
		ref := object(doc.info["model"])
		if provider, model := str(ref["providerID"]), str(ref["model"]); provider != "" && model != "" {
			return provider + "/" + model
		}
	}
	// 2) Fallback: read configured NativeConfig JSON if available
	cfgPath := p.NativeConfig
	if cfgPath != "" && !filepath.IsAbs(cfgPath) && p.Profile != "" {
		cfgPath = filepath.Join(p.Profile, "config", cfgPath)
	}
	if cfgPath != "" {
		if raw, err := os.ReadFile(cfgPath); err == nil {
			var cfg map[string]any
			if json.Unmarshal(raw, &cfg) == nil {
				if m := str(cfg["model"]); strings.Contains(m, "/") {
					return m
				}
			}
		}
	}
	return ""
}

// prioritizeModels places the provider's configured default model first,
// followed by non-bundled custom provider models, then built-in free models.
func prioritizeModels(models []string, defaultModel string) []string {
	if len(models) <= 1 {
		return models
	}
	out := slices.Clone(models)
	rank := func(id string) int {
		if defaultModel != "" && id == defaultModel {
			return 0
		}
		if strings.HasPrefix(id, "opencode/") && strings.HasSuffix(id, "-free") {
			return 2
		}
		return 1
	}
	slices.SortStableFunc(out, func(a, b string) int {
		ra, rb := rank(a), rank(b)
		if ra != rb {
			return ra - rb
		}
		return strings.Compare(a, b)
	})
	return out
}
func nativeModel(m obj) string {
	ref := object(m["model"])
	provider, id := str(ref["providerID"]), str(ref["id"])
	if provider == "" || id == "" {
		return ""
	}
	return provider + "/" + id
}

// Keep one native connection and credential per provider; scope directory per request.
func (p *Provider) inWorkspace(projectID string, w Workspace) *Provider {
	scoped := *p
	scoped.workspace = w.Directory
	scoped.projectID = projectID
	scoped.workspaceID = w.ID
	return &scoped
}
func (p *Provider) list(ctx context.Context) ([]any, error) {
	directory := url.QueryEscape(p.workspace)
	path := "/api/session?directory=" + directory + "&limit=100"
	var all []any
	cursors := map[string]bool{}
	for {
		v, err := p.call(ctx, "GET", path, nil)
		if err != nil {
			return nil, err
		}
		items, ok := p.unwrap(v).([]any)
		if !ok {
			return nil, errors.New("invalid native session list")
		}
		for _, item := range items {
			if !nativeID(object(item)["id"]) {
				return nil, errors.New("native session list is missing an ID")
			}
			if p.sessionDirectory(object(item)) == "" {
				return nil, errors.New("native session list is missing a workspace")
			}
		}
		all = append(all, items...)
		cursor := object(v)["cursor"]
		if cursor == nil {
			break
		}
		fields, ok := cursor.(obj)
		if !ok {
			return nil, errors.New("invalid native session cursor")
		}
		value := fields["next"]
		next, ok := value.(string)
		if value != nil && !ok || cursors[next] {
			return nil, errors.New("invalid native session continuation")
		}
		if next == "" {
			break
		}
		cursors[next] = true
		path = "/api/session?cursor=" + url.QueryEscape(next)
	}
	return all, nil
}
func nativeID(value any) bool {
	id := str(value)
	return id != "" && strings.TrimSpace(id) == id
}
func (p *Provider) activity(ctx context.Context) (map[string]string, error) {
	raw, err := p.call(ctx, "GET", "/api/session/active", nil)
	if err != nil {
		return nil, err
	}
	data, ok := p.unwrap(raw).(obj)
	if !ok {
		return nil, errors.New("invalid native session status map")
	}
	statuses := make(map[string]string, len(data))
	for id, value := range data {
		status := str(object(value)["type"])
		if !nativeID(id) || status != "idle" && !executing(status) {
			return nil, errors.New("invalid native session status")
		}
		statuses[id] = status
	}
	return statuses, nil
}
func (p *Provider) sessionDirectory(m obj) string {
	return str(object(m["location"])["directory"])
}
func (p *Provider) sessionPath(id string) string {
	return "/api/session/" + url.PathEscape(id)
}
func (p *Provider) create(ctx context.Context, title, agent, model string) (obj, error) {
	return p.createSession(ctx, title, agent, model, "", nil)
}

// createSession opens a Native session. A read-only review (reviewID) gets
// its single deny rule; another session gets block, the Project boundary
// rules, when the Daemon keeps them (see project_scope.go).
func (p *Provider) createSession(ctx context.Context, title, agent, model string, reviewID string, block []scopeRule) (obj, error) {
	choices := p.choices()
	if !slices.Contains(choices.agents, agent) || !slices.Contains(choices.models, model) {
		return nil, errors.New("unsupported model or agent")
	}
	provider, id, _ := strings.Cut(model, "/")
	body := obj{
		"title":    title,
		"agent":    agent,
		"model":    obj{"id": id, "providerID": provider},
		"location": obj{"directory": p.workspace},
	}
	if reviewID != "" {
		body["id"] = reviewID
		if !p.supportsReadOnlyReview() {
			return nil, errReadOnlyReview
		}
		body["metadata"] = obj{"ezCodeReadOnlyReview": true}
		body["permissions"] = []obj{{"action": "*", "resource": "*", "effect": "deny"}}
	} else if block != nil {
		rules := make([]obj, len(block))
		for i, rule := range block {
			rules[i] = rule.native()
		}
		body["permissions"] = rules
		body["metadata"] = obj{"ezCodeScope": markerOf(block).native()}
	}
	v, err := p.call(ctx, "POST", "/api/session", body)
	m := object(p.unwrap(v))
	if err == nil && reviewID != "" && (m["id"] != reviewID || !readOnlyPolicy(m) || p.sessionDirectory(m) != p.workspace) {
		return nil, errReadOnlyReview
	}
	return m, err
}
func (p *Provider) prompt(ctx context.Context, id, text, agent, model string) error {
	_, err := p.sendPrompt(ctx, id, text, agent, model, "")
	return err
}

func (p *Provider) sendPrompt(ctx context.Context, id, text, agent, model, messageID string, files ...promptAttachment) (any, error) {
	return p.dispatchPrompt(ctx, id, text, agent, model, "", messageID, files...)
}

func (p *Provider) dispatchPrompt(ctx context.Context, id, text, agent, model, variant, messageID string, files ...promptAttachment) (any, error) {
	return p.dispatchNativeInput(ctx, id, text, agent, model, variant, messageID, obj{}, "", files...)
}

func (p *Provider) dispatchNativeInput(ctx context.Context, id, text, agent, model, variant, messageID string, body obj, command string, files ...promptAttachment) (any, error) {
	body["text"] = text
	if isAgentProtocol(p.Protocol) {
		body["selection"] = obj{"agent": agent, "model": model, "variant": variant}
	}
	if len(files) > 0 {
		body["files"] = promptFiles(rows(body["files"]), files)
	}
	if command != "" {
		body["name"] = command
		return p.call(ctx, "POST", p.sessionPath(id)+"/command", body)
	}
	if messageID != "" {
		body["id"] = messageID
	}
	return p.call(ctx, "POST", p.sessionPath(id)+"/prompt", body)
}

type Message struct {
	ID         string `json:"id"`
	Role       string `json:"role" ts:"'user' | 'assistant' | 'event'"`
	Text       string `json:"text"`
	Truncated  bool   `json:"truncated,omitempty"`
	Unverified bool   `json:"unverified,omitempty"`
}

func (p *Provider) messages(ctx context.Context, id string) ([]Message, error) {
	v, err := p.call(ctx, "GET", p.sessionPath(id)+"/message?limit=100&order=desc", nil)
	if err != nil {
		return nil, err
	}
	items := rows(p.unwrap(v))
	slices.Reverse(items)
	result := []Message{}
	for _, item := range items {
		if message, visible := p.messageProjection(object(item)); visible {
			result = append(result, message)
		}
	}
	return result, nil
}

func (p *Provider) messageProjection(item obj) (Message, bool) {
	message := Message{ID: str(item["id"]), Role: str(item["type"])}
	if message.Role != "user" && message.Role != "assistant" {
		return Message{}, false
	}
	message.Text = projectMessageText(item)
	return message, true
}

func projectMessageText(item obj) string {
	parts := rows(item["content"])
	var text strings.Builder
	text.WriteString(str(item["text"]))
	for _, value := range parts {
		part := object(value)
		if part["type"] == "text" {
			text.WriteString(str(part["text"]))
		}
	}
	return text.String()
}

func (p *Provider) nativeMessage(ctx context.Context, session, id string) (obj, error) {
	value, err := p.call(ctx, http.MethodGet, p.sessionPath(session)+"/message/"+url.PathEscape(id), nil)
	if err != nil {
		return nil, err
	}
	item := object(p.unwrap(value))
	if public := p.historyItemID(item, session); public != id && !(isAgentProtocol(p.Protocol) && historyMessageID(public) && str(item["nativeID"]) == id) {
		return nil, errors.New("invalid native message ownership")
	}
	return item, nil
}

// subscribe reads the Provider's event stream until it ends. Each frame
// whose data is a JSON object goes to onEvent; a frame with data that is not
// one (no JSON, null, an array) to onUnparsable, when given. A frame without
// data, such as a comment, is neither.
func (p *Provider) subscribe(ctx context.Context, onConnect func(), onEvent func(obj), onUnparsable func()) error {
	r, err := p.request(ctx, "GET", "/api/event", nil)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	onConnect()
	scan := bufio.NewScanner(r.Body)
	scan.Buffer(make([]byte, 4096), 4<<20)
	var lines []string
	for scan.Scan() {
		line := scan.Text()
		if line == "" {
			var e obj
			if len(lines) > 0 {
				if json.Unmarshal([]byte(strings.Join(lines, "\n")), &e) == nil && e != nil {
					onEvent(e)
				} else if onUnparsable != nil {
					onUnparsable()
				}
			}
			lines = nil
		} else if strings.HasPrefix(line, "data:") {
			lines = append(lines, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	return scan.Err()
}
