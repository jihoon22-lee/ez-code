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
)

type nativeHTTPError struct {
	method, path string
	status       int
	detail       string
}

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

type Config struct {
	ID, Name, Version, Protocol, Executable, Profile string
	ExecutableSHA256                                 string   `json:"executableSHA256,omitempty"`
	Management                                       string   `json:"management,omitempty"`
	PluginPolicy                                     string   `json:"pluginPolicy,omitempty"`
	StartupPolicy                                    string   `json:"startupPolicy,omitempty"`
	AllowEnv                                         []string `json:"allowEnv,omitempty"`
	NativeConfig                                     string   `json:"nativeConfig,omitempty"`
	InheritPath                                      *bool    `json:"inheritPath,omitempty"`
	EnableProjectConfig                              *bool    `json:"enableProjectConfig,omitempty"`
}
type Provider struct {
	upstream        bool
	manageSessions  bool
	workflowTools   bool
	jobSupport      *atomic.Int32
	recovery        chan struct{}
	refreshRequests chan *Provider
	Config
	workspace, address, password, epoch string
	projectID                           string
	workspaceID                         string
	pid                                 int
	exited                              chan struct{}
	catalog                             *atomic.Pointer[nativeCatalog]
	client                              *http.Client
	logs                                *nativeLogBuffer
}

func (p *Provider) v2() bool { return p.Protocol == "v2" }
func (p *Provider) path(one, two string) string {
	if p.v2() {
		return two
	}
	return one
}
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
	req, err := http.NewRequestWithContext(ctx, method, p.address+path, body)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth("opencode", p.password)
	req.Header.Set("Content-Type", "application/json")
	if !p.v2() {
		req.Header.Set("x-opencode-directory", url.PathEscape(p.workspace))
	}
	endpoint, _, _ := strings.Cut(path, "?")
	r, err := p.client.Do(req)
	if err != nil {
		var transport *url.Error
		if errors.As(err, &transport) {
			// The request query can carry a registered directory or a cursor.
			return nil, &url.Error{Op: transport.Op, URL: endpoint, Err: transport.Err}
		}
		return nil, err
	}
	if r.StatusCode < 200 || r.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		r.Body.Close()
		return nil, &nativeHTTPError{method, endpoint, r.StatusCode, extractNativeErrorDetail(raw)}
	}
	return r, nil
}
func (p *Provider) unwrap(v any) any {
	if p.v2() {
		return object(v)["data"]
	}
	return v
}
func (p *Provider) configure(base string) obj {
	if p.v2() {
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
	modelProvider := obj{
		"id": "demo", "name": "Local Demo", "npm": "@ai-sdk/openai-compatible", "env": []string{},
		"options": obj{"apiKey": "local-demo", "baseURL": base},
		"models":  obj{"demo": obj{"id": "demo", "name": "Local Demo", "limit": obj{"context": 100000, "output": 4096}}},
	}
	return obj{
		"model": "demo/demo", "small_model": "demo/demo", "autoupdate": false,
		"enabled_providers": []string{"demo"}, "permission": "deny", "formatter": false, "lsp": false,
		"provider": obj{"demo": modelProvider},
	}
}
func startProvider(ctx context.Context, c Config, workspace, base string, surfaces *surfaceBroker) (*Provider, error) {
	return startProviderWithLogs(ctx, c, workspace, base, surfaces, nil)
}
func startProviderWithLogs(ctx context.Context, c Config, workspace, base string, surfaces *surfaceBroker, logs *nativeLogBuffer) (*Provider, error) {
	if surfaces == nil {
		return startProviderWithBridgeAndLogs(ctx, c, workspace, base, nil, logs)
	}
	return startProviderWithBridgeAndLogs(ctx, c, workspace, base, surfaces.startNative, logs)
}
func startProviderWithBridge(ctx context.Context, c Config, workspace, base string, bridge func(context.Context, *Provider) (string, string, error)) (*Provider, error) {
	return startProviderWithBridgeAndLogs(ctx, c, workspace, base, bridge, nil)
}
func startProviderWithBridgeAndLogs(ctx context.Context, c Config, workspace, base string, bridge func(context.Context, *Provider) (string, string, error), logs *nativeLogBuffer) (*Provider, error) {
	if logs == nil {
		logs = newNativeLogBuffer()
	}
	p := &Provider{
		Config: c, jobSupport: new(atomic.Int32), recovery: make(chan struct{}, 1), refreshRequests: make(chan *Provider, 8), catalog: new(atomic.Pointer[nativeCatalog]), workspace: workspace, password: token(), epoch: token()[:16], exited: make(chan struct{}),
		logs: logs,
		client: &http.Client{
			Transport:     &http.Transport{MaxIdleConnsPerHost: 8},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	if c.Protocol != "v2" {
		return nil, errors.New("OpenCode V2 프로토콜만 지원합니다")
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
	cmd := exec.CommandContext(ctx, c.Executable, "serve", "--hostname", "127.0.0.1", "--port", port)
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
	cmd.Env = []string{
		"PATH=" + buildProviderPATH(c),
		"LANG=C.UTF-8",
		"GIT_CONFIG_NOSYSTEM=1",
		"OPENCODE_CONFIG=" + cfgpath,
		"OPENCODE_DISABLE_AUTOUPDATE=1",
		"OPENCODE_DISABLE_SHARE=1",
		"OPENCODE_DISABLE_FILEWATCHER=1",
		"OPENCODE_PASSWORD=" + p.password,
	}
	if !useProjectConfig(c) {
		cmd.Env = append(cmd.Env,
			"OPENCODE_DISABLE_MODELS_FETCH=1",
			"OPENCODE_DISABLE_PROJECT_CONFIG=1",
			"OPENCODE_DISABLE_CLAUDE_CODE=1",
			"OPENCODE_DISABLE_DEFAULT_PLUGINS=1",
			"OPENCODE_DISABLE_LSP_DOWNLOAD=1",
		)
	}
	cmd.Env = append(cmd.Env, allowedEnv...)
	if bridge != nil && c.PluginPolicy != "disabled" {
		socketPath, secret, err := bridge(ctx, p)
		if err != nil {
			return nil, err
		}
		env, err := prepareNativeSurfaceTool(c, socketPath, secret)
		if err != nil {
			return nil, err
		}
		cmd.Env = append(cmd.Env, env...)
	}
	for key, folder := range map[string]string{"HOME": "home", "XDG_CONFIG_HOME": "config", "XDG_DATA_HOME": "data", "XDG_CACHE_HOME": "cache", "XDG_STATE_HOME": "state", "TMPDIR": "tmp", "XDG_RUNTIME_DIR": "runtime"} {
		cmd.Env = append(cmd.Env, key+"="+filepath.Join(c.Profile, folder))
	}
	if c.Management == "external" {
		probe, finish := context.WithTimeout(ctx, 10*time.Second)
		check := exec.CommandContext(probe, c.Executable, "--version")
		check.Env = cmd.Env
		check.Dir = cmdDir
		raw, err := check.Output()
		finish()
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
		c.Version = reported
		p.Config.Version = reported
	}
	if verified || c.Management == "external" {
		if err := bindNativeProfile(c); err != nil {
			return nil, err
		}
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
		started <- err
		if err == nil {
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
			if err == nil {
				_ = unix.Kill(-group, unix.SIGKILL)
			}
			group = 0
			ownership.Unlock()
			_ = cmd.Wait()
		}
		close(p.exited)
		p.client.CloseIdleConnections()
	}()
	if err = <-started; err != nil {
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
	return p.call(ctx, "GET", p.path("/global/health", "/api/info"), nil)
}

type nativeModelSpeed struct {
	Base   string `json:"base"`
	ID     string `json:"id"`
	Faster bool   `json:"faster"`
}

type nativeCatalog struct {
	speeds         map[string]nativeModelSpeed
	variants       map[string][]string
	models, agents []string
	defaultModel   string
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
	v, err := p.call(ctx, "GET", p.path("/provider", "/api/model"), nil)
	if err != nil {
		return nil, err
	}
	if p.v2() && rows(p.unwrap(v)) == nil || !p.v2() && (rows(object(v)["all"]) == nil || rows(object(v)["connected"]) == nil) {
		return nil, errors.New("invalid native model catalog")
	}
	options := &nativeCatalog{models: p.modelChoices(v), agents: []string{}}
	options.defaultModel = p.configuredDefaultModel(ctx)
	if options.defaultModel != "" {
		options.models = prioritizeModels(options.models, options.defaultModel)
	} else {
		options.models = prioritizeModels(options.models, "")
	}
	options.variants = map[string][]string{}
	if p.v2() {
		for _, raw := range rows(p.unwrap(v)) {
			m := object(raw)
			key := str(m["providerID"]) + "/" + str(m["id"])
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
	} else {
		for _, raw := range rows(object(v)["all"]) {
			m := object(raw)
			for id, entry := range object(m["models"]) {
				key := str(m["id"]) + "/" + id
				if !slices.Contains(options.models, key) {
					continue
				}
				for variant, raw := range object(object(entry)["variants"]) {
					if object(raw)["disabled"] != true {
						options.variants[key] = append(options.variants[key], variant)
					}
				}
				slices.Sort(options.variants[key])
			}
		}
	}
	v, err = p.call(ctx, "GET", p.path("/agent", "/api/agent"), nil)
	if err != nil {
		return nil, err
	}
	agents := rows(p.unwrap(v))
	if agents == nil {
		return nil, errors.New("invalid native agent catalog")
	}
	for _, x := range agents {
		m := object(x)
		if m["hidden"] == true || m["mode"] == "subagent" {
			continue
		}
		if id := str(m[p.path("name", "id")]); id != "" {
			options.agents = append(options.agents, id)
		}
	}
	slices.Sort(options.agents)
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
	if p.v2() {
		for _, x := range rows(p.unwrap(v)) {
			m := object(x)
			if m["enabled"] == true {
				add(str(m["providerID"]), str(m["id"]))
			}
		}
	} else {
		connected := map[string]bool{}
		for _, id := range rows(object(v)["connected"]) {
			connected[str(id)] = true
		}
		for _, x := range rows(object(v)["all"]) {
			m := object(x)
			id := str(m["id"])
			if connected[id] {
				for key := range object(m["models"]) {
					add(id, key)
				}
			}
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

func (p *Provider) configuredDefaultModel(ctx context.Context) string {
	// 1) Try live OpenCode V2 /api/config
	if p.v2() {
		if raw, err := p.call(ctx, "GET", "/api/config", nil); err == nil {
			cfg := object(p.unwrap(raw))
			if m := str(cfg["model"]); strings.Contains(m, "/") {
				return m
			}
			if ref := nativeModel(cfg); ref != "" {
				return ref
			}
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
	path := p.path("/session?directory="+directory, "/api/session?directory="+directory+"&limit=100")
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
		}
		all = append(all, items...)
		if !p.v2() {
			break
		}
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
	raw, err := p.call(ctx, "GET", p.path("/session/status", "/api/session/active"), nil)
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
	if p.v2() {
		return str(object(m["location"])["directory"])
	}
	return str(m["directory"])
}
func (p *Provider) sessionPath(id string) string {
	return p.path("/session/", "/api/session/") + url.PathEscape(id)
}
func (p *Provider) create(ctx context.Context, title, agent, model string) (obj, error) {
	choices := p.choices()
	if !slices.Contains(choices.agents, agent) || !slices.Contains(choices.models, model) {
		return nil, errors.New("unsupported model or agent")
	}
	provider, id, _ := strings.Cut(model, "/")
	body := obj{"title": title, "agent": agent, "model": obj{"id": id, "providerID": provider}}
	if p.v2() {
		body["location"] = obj{"directory": p.workspace}
	}
	v, err := p.call(ctx, "POST", p.path("/session", "/api/session"), body)
	return object(p.unwrap(v)), err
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
	if !p.v2() {
		body = obj{"parts": []obj{{"type": "text", "text": text}}}
		if variant != "" {
			body["variant"] = variant
		}
		if agent != "" {
			body["agent"] = agent
		}
		if provider, id, ok := strings.Cut(model, "/"); ok {
			body["model"] = obj{"providerID": provider, "modelID": id}
		}
	}
	for _, file := range files {
		uri := "data:" + file.Mime + ";base64," + file.Data
		if p.v2() {
			attachments := rows(body["files"])
			body["files"] = append(attachments, obj{"name": file.Name, "uri": uri})
		} else {
			body["parts"] = append(body["parts"].([]obj), obj{"type": "file", "filename": file.Name, "mime": file.Mime, "url": uri})
		}
	}
	if command != "" {
		body["name"] = command
		return p.call(ctx, "POST", p.sessionPath(id)+"/command", body)
	}
	if messageID != "" {
		body[p.path("messageID", "id")] = messageID
	}
	return p.call(ctx, "POST", p.sessionPath(id)+p.path("/prompt_async", "/prompt"), body)
}

type Message struct {
	ID         string `json:"id"`
	Role       string `json:"role"`
	Text       string `json:"text"`
	Truncated  bool   `json:"truncated,omitempty"`
	Unverified bool   `json:"unverified,omitempty"`
}

func (p *Provider) messages(ctx context.Context, id string) ([]Message, error) {
	v, err := p.call(ctx, "GET", p.sessionPath(id)+p.path("/message?limit=100", "/message?limit=100&order=desc"), nil)
	if err != nil {
		return nil, err
	}
	items := rows(p.unwrap(v))
	if p.v2() {
		slices.Reverse(items)
	}
	result := []Message{}
	for _, item := range items {
		if message, visible := p.messageProjection(object(item)); visible {
			result = append(result, message)
		}
	}
	return result, nil
}

func (p *Provider) messageProjection(item obj) (Message, bool) {
	info := object(item["info"])
	parts := rows(item["parts"])
	message := Message{ID: str(info["id"]), Role: str(info["role"])}
	if p.v2() {
		message = Message{ID: str(item["id"]), Role: str(item["type"]), Text: str(item["text"])}
		parts = rows(item["content"])
	}
	if message.Role != "user" && message.Role != "assistant" {
		return Message{}, false
	}
	var text strings.Builder
	text.WriteString(message.Text)
	for _, value := range parts {
		part := object(value)
		if part["type"] == "text" {
			text.WriteString(str(part["text"]))
		}
	}
	message.Text = text.String()
	return message, true
}

func (p *Provider) nativeMessage(ctx context.Context, session, id string) (obj, error) {
	value, err := p.call(ctx, http.MethodGet, p.sessionPath(session)+"/message/"+url.PathEscape(id), nil)
	if err != nil {
		return nil, err
	}
	item := object(p.unwrap(value))
	if p.historyItemID(item, session) != id {
		return nil, errors.New("invalid native message ownership")
	}
	return item, nil
}

func (p *Provider) subscribe(ctx context.Context, onConnect func(), onEvent func(obj)) error {
	r, err := p.request(ctx, "GET", p.path("/global/event", "/api/event"), nil)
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
			if len(lines) > 0 && json.Unmarshal([]byte(strings.Join(lines, "\n")), &e) == nil {
				if !p.v2() {
					directory, payload := e["directory"], object(e["payload"])
					if payload != nil {
						payload["directory"] = directory
					}
					e = payload
				}
				if e != nil {
					onEvent(e)
				}
			}
			lines = nil
		} else if strings.HasPrefix(line, "data:") {
			lines = append(lines, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	return scan.Err()
}
