package ade

import (
	"bufio"
	"bytes"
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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ez-code/internal/compat"
)

// The Codex Provider runs one `codex app-server` for every Workspace and shows
// its threads as sessions. The process reads the user's own profile; ez-code
// writes nothing there and changes settings only in the requests it sends.
//
// This file keeps the process and the threads. provider_codex_events.go follows
// what the server reports, provider_codex_items.go turns items into messages,
// and provider_codex_requests.go puts its questions to the user.

// codexVerified is the release whose traffic was recorded and tested.
const codexVerified = "0.180.0"

const codexSignIn = "Codex에 로그인되어 있지 않습니다. 터미널에서 codex login을 실행하세요."

// How long a thread nobody uses stays open. Another program, as the user's own
// terminal, can continue a conversation only after it was let go.
const codexIdle = 5 * time.Minute

type codexAdapter struct {
	store    agentSessions
	cfg      Config
	version  string
	proc     *gatedSubprocess
	hub      *providerSSEHub
	attn     *pendingAttentionStore
	logs     *nativeLogBuffer
	mux      *http.ServeMux
	upgraded func() // tells the Daemon that the sign-in state changed
	signIn   *atomic.Pointer[string]
	tools    *toolBridge

	writeMu sync.Mutex
	rpcMu   sync.Mutex
	nextID  int64
	pending map[int64]chan codexReply // nil once the process has gone

	mu        sync.Mutex
	threads   map[string]*codexThread
	cold      *codexThread // the one closed thread whose history is kept
	catalog   codexCatalog
	asked     map[string]codexQuestion // by the server's request ID
	limits    map[string]obj           // the account's limits by their ID
	folders   map[string]string        // listed ones, with the path without links
	indexed   bool                     // Codex's index is good enough for a list
	limitsAt  time.Time
	limitTold string // the limit Codex last reported on by itself
}

type codexReply struct {
	result json.RawMessage
	err    *codexError
}

type codexError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *codexError) Error() string { return "Codex: " + e.Message }

var errCodexGone = errors.New("Codex 프로세스가 종료되었습니다.")

func startCodexProvider(ctx context.Context, c Config, workspace string, surfaces *surfaceBroker, logs *nativeLogBuffer) (*Provider, error) {
	if logs == nil {
		logs = newNativeLogBuffer()
	}
	if err := os.MkdirAll(resolveAgentDir(c), 0700); err != nil {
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
	// ez-code's tools are on this machine. A proxy the user allows for the model
	// must not see their address and key.
	direct := "NO_PROXY=127.0.0.1"
	for _, v := range env {
		if hosts, ok := strings.CutPrefix(v, "NO_PROXY="); ok && hosts != "" {
			direct = v + ",127.0.0.1"
		}
	}
	env = append(env, direct)
	// The process serves every Workspace. Started in one of them, it would take
	// that folder's settings for its own. An external profile is the user's, so
	// the empty folder is ez-code's.
	neutral := filepath.Join(Root(), "profiles", c.ID, "codex-start")
	if err := os.MkdirAll(neutral, 0700); err != nil {
		return nil, err
	}
	// It is ended by goodbye, not at once when ctx is.
	proc, err := startGatedSubprocess(context.WithoutCancel(ctx), c, []string{"app-server",
		"-c", "tools.update_plan.enabled=true",
		"-c", "tools.experimental_request_user_input.enabled=true",
	}, neutral, env, logs)
	if err != nil {
		return nil, err
	}
	a := &codexAdapter{
		cfg: c, version: c.Version, proc: proc, hub: newProviderSSEHub(), attn: newPendingAttentionStore(), logs: logs,
		signIn: new(atomic.Pointer[string]), pending: map[int64]chan codexReply{}, threads: map[string]*codexThread{},
		asked: map[string]codexQuestion{}, limits: map[string]obj{}, folders: map[string]string{},
	}
	p := &Provider{
		Config:          c,
		signIn:          a.signIn,
		manageSessions:  true,
		jobSupport:      new(atomic.Int32),
		contextUsage:    new(atomic.Int32),
		recovery:        make(chan struct{}, 1),
		refreshRequests: make(chan *Provider, 8),
		catalog:         new(atomic.Pointer[nativeCatalog]),
		workspace:       workspace,
		startDirectory:  workspace,
		address:         "http://inprocess.codex",
		password:        token(),
		epoch:           token()[:16],
		pid:             proc.pid,
		exited:          make(chan struct{}),
		logs:            logs,
		requests:        &uncontractedRequests{},
	}
	p.contextUsage.Store(-1)
	go func() {
		<-proc.exited
		a.attn.cancelAll()
		a.hub.close()
		close(p.exited)
	}()
	fail := func(err error) (*Provider, error) {
		proc.stop()
		return nil, err
	}
	if err := a.store.open(c, surfaces); err != nil {
		return fail(err)
	}
	if err := a.loadBases(); err != nil {
		return fail(err)
	}
	a.routes()
	p.client = &http.Client{
		Transport:     &inProcessTransport{handler: a.mux, hub: a.hub},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	// The reader uses both of these.
	if surfaces != nil {
		if c.PluginPolicy != "disabled" {
			if a.tools, err = surfaces.startMCPBridge(ctx, p); err != nil {
				_, _ = logs.Write([]byte("[ez-code] codex tools are not available: " + err.Error() + "\n"))
			}
			p.ezTools = err == nil
		}
		if state := surfaces.state; state != nil {
			a.upgraded = func() {
				state.mu.Lock()
				defer state.mu.Unlock()
				state.emit("", "providers", state.providerViews())
			}
		}
	}
	go a.readLoop()

	ready, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	hello, err := a.call(ready, "initialize", obj{
		"clientInfo": obj{"name": "ez_code", "title": "ez-code", "version": productVersion},
		// Plans, questions and thread settings are only sent to a client that
		// asks for the experimental API.
		"capabilities": obj{"experimentalApi": true},
	})
	if err == nil {
		err = a.write(obj{"method": "initialized"})
	}
	if err != nil {
		return fail(fmt.Errorf("codex app-server initialize: %w", err))
	}
	// "ez_code/0.180.0 (…) …": the client's name with the server's version.
	if _, rest, ok := strings.Cut(str(hello["userAgent"]), "/"); ok {
		if v, _, _ := strings.Cut(rest, " "); v != "" {
			a.version = v
		}
	}
	if err := a.discover(ready); err != nil {
		return fail(fmt.Errorf("codex model catalog: %w", err))
	}
	a.checkSignIn(ready)

	assessment := compat.Default().EvaluateVersion(protocolCodex, a.version, false)
	p.Config.Version = a.version
	p.upstream = assessment.Tier == compat.TierVerifiedAnchor
	ezObs := compat.Observation{Observed: true, OK: p.ezTools, Source: compat.SourceRPCProbe}
	if c.PluginPolicy == "disabled" {
		ezObs = compat.Observation{Observed: true, Disabled: true, Source: compat.SourceRPCProbe, Reason: "pluginPolicy가 disabled로 설정되어 있습니다."}
	} else if !p.ezTools {
		ezObs.Reason = "ez-code MCP 브리지를 초기화하지 못했습니다."
	}
	hasModels := len(a.catalog.models) > 0
	hasExtraModes := len(a.catalog.modes) > 1
	p.compatObs = map[string]compat.Observation{
		"core":           {Observed: true, OK: true, Source: compat.SourceRPCProbe},
		"modelSelection": {Observed: true, OK: hasModels, Source: compat.SourceRPCProbe, Reason: condReason(hasModels, "Codex 모델 카탈로그가 비어 있습니다.")},
		"modeSelection":  {Observed: true, OK: hasExtraModes, Source: compat.SourceRPCProbe, Reason: condReason(hasExtraModes, "기본 모드 외 협업·샌드박스 모드를 확인하지 못했습니다.")},
		"ezTools":        ezObs,
	}
	p.agentFiles = map[string]agentMedia{}
	for _, m := range a.catalog.models {
		p.agentFiles[str(m["providerID"])+"/"+str(m["id"])] = agentMedia{Image: m["image"] == true}
	}
	// An index with nothing in it says nothing about the conversations.
	some, err := a.call(ready, "thread/list", obj{"limit": 1, "modelProviders": []any{}, "useStateDbOnly": true})
	a.indexed = err == nil && len(rows(some["data"])) > 0
	go a.index()
	go a.tend()
	go func() {
		select {
		case <-proc.exited:
			return
		case <-ctx.Done():
		}
		late := time.AfterFunc(codexGoodbye, proc.cancel)
		defer late.Stop()
		a.goodbye()
		proc.cancel()
	}()
	return p, nil
}

const codexNoReview = "Codex에서는 읽기 범위를 리뷰 자료로 제한할 수 없어 사용할 수 없습니다."

func (p *Provider) codexCapabilities(reasons map[string]string) providerCapabilities {
	clear(reasons)
	reasons["jobs"] = "Codex app-server는 백그라운드 Job을 제공하지 않습니다."
	reasons["jobCancellation"] = reasons["jobs"]
	reasons["backgroundTools"] = reasons["jobs"]
	reasons["contextUsage"] = contextUsageReason(p)
	reasons["modelSpeed"] = "Codex의 처리 속도는 Codex 설정을 따릅니다."
	reasons["readOnlyGitReview"] = codexNoReview
	return providerCapabilities{
		NativeInputs: true, ManageSessions: true, NativeFirstToken: true, Compaction: true, VerifiedDistribution: p.upstream,
		TodoTool: true, Steering: true, ModelSelection: true, ModeSelection: true, ThinkingSelection: true,
		SessionFork: true, SessionDelete: true, Reasons: reasons,
	}
}

// The protocol is JSON-RPC by line without the version field.
func (a *codexAdapter) write(message obj) error {
	raw, err := json.Marshal(message)
	if err != nil {
		return err
	}
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	_, err = a.proc.stdin.Write(append(raw, '\n'))
	return err
}

func (a *codexAdapter) call(ctx context.Context, method string, params obj) (obj, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	ch := make(chan codexReply, 1)
	a.rpcMu.Lock()
	if a.pending == nil {
		a.rpcMu.Unlock()
		return nil, errCodexGone
	}
	a.nextID++
	id := a.nextID
	a.pending[id] = ch
	a.rpcMu.Unlock()
	defer func() {
		a.rpcMu.Lock()
		delete(a.pending, id)
		a.rpcMu.Unlock()
	}()
	// A process that has stopped reading would hold a write for ever.
	broken := make(chan error, 1)
	go func() {
		if err := a.write(obj{"id": id, "method": method, "params": params}); err != nil {
			broken <- err
		}
	}()
	select {
	case reply, ok := <-ch:
		if !ok {
			return nil, errCodexGone
		}
		if reply.err != nil {
			return nil, reply.err
		}
		var out obj
		if err := json.Unmarshal(reply.result, &out); err != nil {
			return nil, fmt.Errorf("codex %s: %w", method, err)
		}
		return out, nil
	case err := <-broken:
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (a *codexAdapter) readLoop() {
	defer func() {
		a.rpcMu.Lock()
		for _, ch := range a.pending {
			close(ch)
		}
		a.pending = nil
		a.rpcMu.Unlock()
		// Without its output the process is of no use. The Daemon starts a new
		// one when it has ended.
		a.proc.stop()
	}()
	reader := bufio.NewReaderSize(a.proc.stdout, 256<<10)
	garbage := false
	for {
		line, err := reader.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 && !a.line(line) && !garbage {
			garbage = true
			_, _ = a.logs.Write([]byte("[ez-code] codex wrote a line that is not a message\n"))
		}
		if err != nil {
			if err != io.EOF && !errors.Is(err, os.ErrClosed) {
				_, _ = a.logs.Write([]byte("[ez-code] codex stdout: " + err.Error() + "\n"))
			}
			return
		}
	}
}

func (a *codexAdapter) line(line []byte) bool {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params obj             `json:"params"`
		Result json.RawMessage `json:"result"`
		Error  *codexError     `json:"error"`
	}
	if json.Unmarshal(line, &m) != nil {
		return false
	}
	switch {
	case m.Method != "" && len(m.ID) > 0:
		a.request(m.ID, m.Method, m.Params)
	case m.Method != "":
		a.notification(m.Method, m.Params)
	case len(m.ID) > 0:
		var id int64
		if json.Unmarshal(m.ID, &id) != nil {
			return false
		}
		a.rpcMu.Lock()
		ch := a.pending[id]
		delete(a.pending, id)
		a.rpcMu.Unlock()
		if ch != nil {
			ch <- codexReply{m.Result, m.Error}
		}
	default:
		return false
	}
	return true
}

// Modes. Besides the user's own settings they set the sandbox and the approvals
// of a turn; one without a sandbox is not offered.
const (
	codexDefault   = "default"
	codexPlan      = "plan"
	codexReadOnly  = "read-only"
	codexWorkspace = "workspace-write"
)

type codexCatalog struct {
	read         time.Time
	models       []obj
	defaultModel string
	provider     string
	modes        []string
}

func (a *codexAdapter) discover(ctx context.Context) error {
	read, err := a.call(ctx, "config/read", obj{"excludeOrigins": true})
	if err != nil {
		return err
	}
	config := object(read["config"])
	next := codexCatalog{read: time.Now(), models: []obj{}, provider: cmp.Or(str(config["model_provider"]), "openai"), modes: []string{codexDefault}}
	chosen, first := str(config["model"]), ""
	list, err := a.pages(ctx, "model/list", obj{"limit": 100})
	if err != nil {
		return err
	}
	known := false
	for _, v := range list {
		m := object(v)
		id := cmp.Or(str(m["model"]), str(m["id"]))
		if id == "" || m["hidden"] == true && id != chosen {
			continue
		}
		entry := obj{"providerID": next.provider, "id": id, "name": str(m["displayName"]), "enabled": true, "image": slices.Contains(rows(m["inputModalities"]), any("image"))}
		variants := []obj{}
		for _, e := range rows(m["supportedReasoningEfforts"]) {
			if effort := str(object(e)["reasoningEffort"]); effort != "" {
				variants = append(variants, obj{"id": effort})
			}
		}
		entry["variants"], entry["effort"] = variants, str(m["defaultReasoningEffort"])
		next.models = append(next.models, entry)
		known = known || id == chosen
		if first == "" || m["isDefault"] == true {
			first = id
		}
	}
	if chosen != "" && !known {
		// A model of the user's own provider that the catalog does not have.
		next.models = append(next.models, obj{"providerID": next.provider, "id": chosen, "enabled": true, "variants": []obj{}})
	}
	if chosen = cmp.Or(chosen, first); chosen != "" {
		next.defaultModel = next.provider + "/" + chosen
	}

	if modes, err := a.call(ctx, "collaborationMode/list", obj{}); err == nil {
		for _, v := range rows(modes["data"]) {
			if object(v)["mode"] == "plan" {
				next.modes = append(next.modes, codexPlan)
				break
			}
		}
	}
	// Without an answer nothing says that the user's organization allows them.
	if managed, err := a.call(ctx, "configRequirements/read", obj{}); err == nil {
		rules := object(managed["requirements"])
		allows := func(key, value string) bool {
			list, set := rules[key].([]any)
			return !set || slices.Contains(list, any(value))
		}
		asks := allows("allowedApprovalsReviewers", "user")
		if !asks {
			// Every mode of ez-code leaves approvals to the user.
			next.modes = []string{codexDefault}
		}
		for _, mode := range []string{codexReadOnly, codexWorkspace} {
			if asks && allows("allowedSandboxModes", mode) && allows("allowedApprovalPolicies", "on-request") {
				next.modes = append(next.modes, mode)
			}
		}
	}
	a.mu.Lock()
	a.catalog = next
	a.mu.Unlock()
	return nil
}

func (a *codexAdapter) pages(ctx context.Context, method string, params obj) ([]any, error) {
	var out []any
	for {
		page, err := a.call(ctx, method, params)
		if err != nil {
			return nil, err
		}
		out = append(out, rows(page["data"])...)
		next := str(page["nextCursor"])
		if next == "" || next == params["cursor"] {
			return out, nil
		}
		params["cursor"] = next
	}
}

// checkSignIn asks who is signed in and keeps only whether somebody has to.
func (a *codexAdapter) checkSignIn(ctx context.Context) {
	account, err := a.call(ctx, "account/read", obj{})
	if err != nil {
		return
	}
	problem := ""
	if account["requiresOpenaiAuth"] == true && account["account"] == nil {
		problem = codexSignIn
	}
	if old := a.signIn.Swap(&problem); (old == nil || *old == "") != (problem == "") && a.upgraded != nil {
		a.upgraded()
	}
}

// index has Codex go through its files once, which adds the conversations that
// are missing from its index. That takes seconds for some hundreds of them, so
// the lists themselves only ask the index.
func (a *codexAdapter) index() {
	missed := map[string][]obj{} // conversations not listed so far, by folder
	for _, archived := range []bool{false, true} {
		params := obj{"archived": archived, "limit": 100, "modelProviders": []any{}}
		for {
			page, err := a.call(context.Background(), "thread/list", params)
			if errors.Is(err, errCodexGone) {
				return
			}
			if err != nil {
				_, _ = a.logs.Write([]byte("[ez-code] codex index: " + err.Error() + "\n"))
				select {
				case <-a.proc.exited:
					return
				case <-time.After(time.Minute):
				}
				continue
			}
			a.mu.Lock()
			for _, v := range rows(page["data"]) {
				raw := object(v)
				if a.threads[str(raw["id"])] == nil {
					real := resolveExistingPath(str(raw["cwd"]))
					missed[real] = append(missed[real], raw)
				}
			}
			a.mu.Unlock()
			next := str(page["nextCursor"])
			if next == "" || next == params["cursor"] {
				break
			}
			params["cursor"] = next
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.indexed = true
	for dir, real := range a.folders {
		for _, raw := range missed[real] {
			if a.threads[str(raw["id"])] != nil {
				continue // listed since
			}
			// The Daemon lists the folder again for a session it does not
			// know: one is enough.
			if t := a.learn(raw, dir); t != nil {
				a.announce(t)
				break
			}
		}
	}
}

// tend closes threads nobody uses and notices a sign-in made in a terminal: the
// server sees the new file by itself but does not say so.
func (a *codexAdapter) tend() {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-a.proc.exited:
			return
		case <-tick.C:
		}
		if problem := a.signIn.Load(); problem != nil && *problem != "" {
			a.checkSignIn(context.Background())
		}
		a.release(time.Now().Add(-codexIdle))
	}
}

func (a *codexAdapter) release(before time.Time) {
	a.mu.Lock()
	var idle []*codexThread
	for _, t := range a.threads {
		if t.loaded && t.parent == "" && t.last.Before(before) && a.busy(t) == nil {
			idle = append(idle, t)
		}
	}
	a.mu.Unlock()
	for _, t := range idle {
		if !t.op.TryLock() {
			continue
		}
		a.mu.Lock()
		still := t.loaded && t.last.Before(before) && a.busy(t) == nil && !t.draft()
		a.mu.Unlock()
		if still {
			if _, err := a.call(context.Background(), "thread/unsubscribe", obj{"threadId": t.id}); err == nil {
				a.mu.Lock()
				t.unload()
				a.mu.Unlock()
			}
		}
		t.op.Unlock()
	}
}

// codexThread is a session. Fields are guarded by codexAdapter.mu.
type codexThread struct {
	id, dir       string
	parent        string // the thread a sub-agent works for
	forked        string
	name, preview string
	provider      string
	model, effort string // what the user chose; model with its provider
	mode          string
	created       int64
	updated       int64
	archived      bool
	metadata      obj
	permissions   []any

	op     sync.Mutex // held while a request changes the thread
	readMu sync.Mutex // held while its history is read
	read   bool       // told in full; a list leaves out what it was copied from
	loaded bool       // open in the server for this process
	last   time.Time

	log      *codexLog
	complete bool // the log has what was there before this process
	readAt   time.Time

	turn       string // the running one
	starting   bool   // a message is on its way
	stop       bool   // stopped before its turn had an ID
	compacting string // why
	policy     codexPolicy
	base       codexBase // what ez-code changed of it
	saved      string    // the same as it is stored
	wants      string    // the sandbox the last turn asked for
	asks       bool      // it also asked for approvals by the user

	used, window int64
	counted      obj // tokens of the whole thread at the last count
	spent        obj // tokens that have no message yet
	agents       map[string]*codexAgent
	children     int64  // `updated` when its sub-agents were listed
	secret       string // opens ez-code's tools for this thread
}

func (t *codexThread) draft() bool { return t.preview == "" && t.name == "" && len(t.log.turns) == 0 }

// commands are the ones still running that this process saw start. Of the
// other tools none outlives its turn, but Codex does not always say that a
// stopped one has ended.
func (t *codexThread) commands() (open []*codexItem) {
	for _, turn := range t.log.turns {
		for _, i := range turn.items {
			if i.command && !i.done {
				open = append(open, i)
			}
		}
	}
	return open
}

// busy says why a thread cannot be changed now: it or a helper runs, or one of
// them has left a command running. Called with a.mu held.
func (a *codexAdapter) busy(t *codexThread) error {
	family, left := a.family(t), ""
	for _, member := range family {
		if member.turn != "" || member.starting {
			return errCodexBusy
		}
		for _, i := range member.commands() {
			left = cmp.Or(str(object(object(i.part["state"])["input"])["command"]), "?")
		}
	}
	if left != "" {
		return fmt.Errorf("%w\n명령: %s", errCodexBackground, codexLine(clippedText(left, 120)))
	}
	return nil
}

func (t *codexThread) unload() {
	t.loaded, t.complete, t.log, t.counted, t.spent = false, false, newCodexLog(), nil, nil
}

func (t *codexThread) title() string {
	if t.name != "" {
		return t.name
	}
	first, _, _ := strings.Cut(strings.TrimSpace(t.preview), "\n")
	return cmp.Or(clippedText(strings.TrimSpace(first), 120), codexUntitled)
}

const codexUntitled = "새 세션"

func (t *codexThread) settings() agentSettings {
	return agentSettings{id: t.id, native: t.id, dir: t.dir, model: t.model, mode: t.mode, thinking: t.effort}
}

func (t *codexThread) view() obj {
	clock := obj{"created": float64(t.created), "updated": float64(t.updated)}
	if t.archived {
		clock["archived"] = float64(t.updated)
	}
	out := obj{"id": t.id, "title": t.title(), "agent": t.mode, "location": obj{"directory": t.dir}, "time": clock}
	if ref := codexModel(t.model, t.effort); ref != nil {
		out["model"] = ref
	}
	if t.parent != "" {
		out["parentID"] = t.parent
	}
	if t.forked != "" {
		out["fork"] = obj{"sessionID": t.forked}
	}
	if t.metadata != nil {
		out["metadata"] = t.metadata
	}
	if t.permissions != nil {
		out["permissions"] = t.permissions
	}
	return out
}

func codexModel(model, effort string) obj {
	provider, id := splitModelID(model)
	if provider == "" || id == "" {
		return nil
	}
	ref := obj{"providerID": provider, "id": id}
	if effort != "" {
		ref["variant"] = effort
	}
	return ref
}

func codexSeconds(v any) int64 {
	n, _ := v.(float64)
	return int64(n * 1000)
}

// learn takes over what the server says about a thread. dir is the folder the
// session is asked for by, which may reach the thread's own through a link.
// Called with a.mu held.
func (a *codexAdapter) learn(raw obj, dir string) *codexThread {
	id := str(raw["id"])
	if !historyMessageID(id) {
		return nil
	}
	t := a.thread(id)
	if cwd := str(raw["cwd"]); cwd != "" {
		if dir == "" || resolveExistingPath(cwd) != resolveExistingPath(dir) {
			dir = cwd
		}
		t.dir = dir
	}
	t.parent = cmp.Or(str(raw["parentThreadId"]), t.parent)
	t.forked = cmp.Or(str(raw["forkedFromId"]), t.forked)
	t.name, t.preview = str(raw["name"]), cmp.Or(str(raw["preview"]), t.preview)
	if t.parent != "" && t.name == "" {
		t.name = str(raw["agentNickname"])
	}
	t.provider = str(raw["modelProvider"])
	t.created, t.updated = codexSeconds(raw["createdAt"]), max(t.updated, codexSeconds(raw["updatedAt"]))
	v, _ := a.store.settings.Load(id)
	chosen, ok := v.(agentSettings)
	ok = ok && chosen.dir == t.dir
	if ok && t.mode == "" {
		// The user's choice in ez-code, for the turns started here.
		t.model, t.mode, t.effort = chosen.model, chosen.mode, chosen.thinking
	}
	t.mode = cmp.Or(t.mode, codexDefault)
	// Without a choice it is the thread's own, which can change elsewhere.
	if effort, told := raw["reasoningEffort"]; told && !ok {
		t.effort = str(effort)
	}
	if model := str(raw["model"]); model != "" && (!ok || t.model == "") {
		t.model = t.provider + "/" + model
	}
	return t
}

func (a *codexAdapter) thread(id string) *codexThread {
	t := a.threads[id]
	if t == nil {
		t = &codexThread{id: id, log: newCodexLog(), last: time.Now()}
		a.threads[id] = t
	}
	return t
}

// find is the session with this ID, asking the server for one not seen yet.
func (a *codexAdapter) find(ctx context.Context, id string) (*codexThread, error) {
	a.mu.Lock()
	t := a.threads[id]
	known := t != nil && t.dir != ""
	a.mu.Unlock()
	if known {
		return t, nil
	}
	return a.ask(ctx, id, "")
}

func (a *codexAdapter) ask(ctx context.Context, id, dir string) (*codexThread, error) {
	read, err := a.call(ctx, "thread/read", obj{"threadId": id})
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	t := a.learn(object(read["thread"]), dir)
	if t != nil {
		t.read = true
	}
	return t, nil
}

func (a *codexAdapter) list(ctx context.Context, dir string) ([]obj, error) {
	folders, real := []any{dir}, resolveExistingPath(dir)
	if real != dir {
		folders = append(folders, real)
	}
	a.mu.Lock()
	a.folders[dir] = real
	indexed := a.indexed
	a.mu.Unlock()
	seen := map[string]bool{}
	var out []*codexThread
	for _, archived := range []bool{false, true} {
		// Without the empty list Codex leaves out conversations of a model
		// provider the user has switched away from.
		found, err := a.pages(ctx, "thread/list", obj{"cwd": folders, "archived": archived, "limit": 100, "modelProviders": []any{}, "useStateDbOnly": indexed})
		if err != nil {
			return nil, err
		}
		a.mu.Lock()
		for _, v := range found {
			if t := a.learn(object(v), dir); t != nil && !seen[t.id] {
				seen[t.id], t.archived = true, archived
				out = append(out, t)
			}
		}
		a.mu.Unlock()
	}
	// A thread nobody has written to is not in the server's list.
	var drafts []string
	a.mu.Lock()
	for id, t := range a.threads {
		if t.dir == dir && t.parent == "" && !seen[id] {
			if t.loaded {
				seen[id] = true
				out = append(out, t)
			} else {
				drafts = append(drafts, id)
			}
		}
	}
	a.mu.Unlock()
	a.store.settings.Range(func(key, v any) bool {
		if s := v.(agentSettings); s.dir == dir && !seen[s.id] && !slices.Contains(drafts, s.id) {
			drafts = append(drafts, s.id)
		}
		return true
	})
	for _, id := range drafts {
		t, err := a.ask(ctx, id, dir)
		refused := (*codexError)(nil)
		switch {
		case err != nil && !errors.As(err, &refused):
			return nil, err
		case t != nil && t.parent == "" && t.dir == dir:
			out = append(out, t)
		case err == nil || codexNotFound(err):
			// Codex forgets an empty thread without a name when it ends.
			a.store.forgetSettings(id)
			if err != nil {
				a.mu.Lock()
				delete(a.threads, id)
				a.mu.Unlock()
			}
		}
	}
	out = append(out, a.subagents(ctx, out, indexed)...)
	a.mu.Lock()
	defer a.mu.Unlock()
	views := make([]obj, len(out))
	for i, t := range out {
		views[i] = t.view()
	}
	return views, nil
}

// subagents are the threads that work for these. The server tells them only for
// one parent at a time, so a parent is asked again after it has changed.
func (a *codexAdapter) subagents(ctx context.Context, parents []*codexThread, indexed bool) []*codexThread {
	var wait sync.WaitGroup
	slots := make(chan struct{}, 8)
	for _, parent := range parents {
		a.mu.Lock()
		stamp := parent.updated
		ask := parent.children != stamp && !parent.draft()
		a.mu.Unlock()
		if !ask {
			continue
		}
		wait.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wait.Done() }()
			found, err := a.pages(ctx, "thread/list", obj{"ancestorThreadId": parent.id, "limit": 100, "modelProviders": []any{}, "useStateDbOnly": indexed})
			if err != nil {
				return
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			parent.children = stamp
			for _, v := range found {
				if t := a.learn(object(v), parent.dir); t != nil && t.parent == "" {
					t.parent = parent.id
				}
			}
		}()
	}
	wait.Wait()
	roots := map[string]bool{}
	for _, t := range parents {
		roots[t.id] = true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []*codexThread
	for _, t := range a.threads {
		if t.dir == "" || roots[t.id] {
			continue
		}
		for up, depth := t, 0; up != nil && up.parent != "" && depth < 16; depth++ {
			if roots[up.parent] {
				out = append(out, t)
				break
			}
			up = a.threads[up.parent]
		}
	}
	return out
}

// options are the settings a thread is opened with: they hold for the thread
// and are not written anywhere. One that has run has its own approval setting,
// which any other would replace.
func (a *codexAdapter) options(ctx context.Context, dir, thread string, ran bool) (params obj, secret string, err error) {
	read, err := a.call(ctx, "config/read", obj{"cwd": dir, "excludeOrigins": true})
	if err != nil {
		return nil, "", err
	}
	config := obj{}
	params = obj{"cwd": dir, "config": config}
	user := object(read["config"])
	if codexWrites(user) && !codexTrusts(ctx, object(user["projects"]), dir) {
		// Opening a thread that may write in a folder the user has not decided
		// about, Codex notes in their config.toml that they trust it. The user
		// has not said so. A decision for this thread alone prevents the note;
		// without an approval setting it would also ask about every command.
		config["projects"] = obj{resolveExistingPath(dir): obj{"trust_level": "untrusted"}}
		if user["approval_policy"] == nil && !ran {
			params["approvalPolicy"] = "on-request"
		}
	}
	if a.tools != nil {
		var server obj
		server, secret = codexToolServer(a.tools, dir, thread)
		config["mcp_servers.ez-code-surface"] = server
	}
	return params, secret, nil
}

func codexWrites(config obj) bool {
	switch config["sandbox_mode"] {
	case codexReadOnly:
		return false
	case nil:
		profile := str(config["default_permissions"])
		return profile != "" && profile != ":read-only"
	}
	return true
}

// codexTrusts looks where Codex does: the folder itself, then the repository a
// worktree belongs to.
func codexTrusts(ctx context.Context, projects obj, dir string) bool {
	keys := []string{dir, resolveExistingPath(dir)}
	if out, err := readGit(ctx, dir, 16<<10, "rev-parse", "--path-format=absolute", "--git-common-dir"); err == nil {
		if common := strings.TrimSpace(string(out)); filepath.Base(common) == ".git" {
			root := filepath.Dir(common)
			keys = append(keys, root, resolveExistingPath(root))
		}
	}
	return slices.ContainsFunc(keys, func(key string) bool { return object(projects[key])["trust_level"] != nil })
}

// open makes the server ready to work on a thread. Called with t.op held.
func (a *codexAdapter) open(ctx context.Context, t *codexThread) error {
	a.mu.Lock()
	loaded, archived, dir, ran := t.loaded, t.archived, t.dir, t.preview != ""
	a.mu.Unlock()
	if loaded {
		return nil
	}
	if archived {
		if _, err := a.call(ctx, "thread/unarchive", obj{"threadId": t.id}); err != nil {
			return err
		}
	}
	params, secret, err := a.options(ctx, dir, t.id, ran)
	if err != nil {
		return err
	}
	params["threadId"], params["excludeTurns"] = t.id, true
	res, err := a.call(ctx, "thread/resume", params)
	if err != nil {
		a.tools.forget(secret)
		return err
	}
	a.mu.Lock()
	t.archived = false
	base := a.opened(t, res, secret, t.base)
	a.mu.Unlock()
	return a.saveBase(ctx, t, base)
}

// opened takes over what the server says about a thread it has opened, and
// returns what is left of ez-code's changes. Called with a.mu held.
func (a *codexAdapter) opened(t *codexThread, res obj, secret string, changed codexBase) codexBase {
	a.tools.forget(t.secret)
	t.secret, t.loaded, t.last = secret, true, time.Now()
	t.policy = codexPolicyOf(res, "sandbox")
	if a.cold == t {
		a.cold = nil
	}
	return changed.kept(t.policy)
}

// create opens a new thread, or a copy of source.
func (a *codexAdapter) create(ctx context.Context, dir string, want agentSettings, source *codexThread) (*codexThread, error) {
	params, secret, err := a.options(ctx, dir, "", source != nil)
	if err != nil {
		return nil, err
	}
	var changed codexBase
	method := "thread/start"
	provider, model := splitModelID(want.model)
	if model != "" {
		params["model"], params["modelProvider"] = model, provider
	}
	if source != nil {
		method = "thread/fork"
		params["threadId"], params["excludeTurns"] = source.id, true
		// Codex copies the sandbox of the last turn, but not who is asked.
		a.mu.Lock()
		changed = source.base
		for _, key := range []string{"approvalPolicy", "approvalsReviewer"} {
			if now := source.policy.now(key); now != nil {
				params[key] = now
			}
		}
		a.mu.Unlock()
	}
	res, err := a.call(ctx, method, params)
	id := str(object(res["thread"])["id"])
	if err == nil && (!historyMessageID(id) || source != nil && id == source.id) {
		err = errors.New("Codex가 새 대화의 ID를 알리지 않았습니다.")
	}
	if err != nil {
		a.tools.forget(secret)
		return nil, err
	}
	a.tools.bind(secret, id)
	a.mu.Lock()
	t := a.learn(object(res["thread"]), dir)
	base := a.opened(t, res, secret, changed)
	t.read = true
	t.mode, t.effort = want.mode, want.thinking
	t.model = cmp.Or(want.model, t.model)
	settings := t.settings()
	if source != nil {
		t.preview = cmp.Or(t.preview, source.preview)
	}
	a.mu.Unlock()
	if err := a.store.saveSettings(ctx, settings); err != nil {
		return nil, err
	}
	return t, a.saveBase(ctx, t, base)
}

func (a *codexAdapter) rename(ctx context.Context, t *codexThread, title string) error {
	if _, err := a.call(ctx, "thread/name/set", obj{"threadId": t.id, "name": title}); err != nil {
		return err
	}
	a.mu.Lock()
	t.name = title
	a.mu.Unlock()
	return nil
}

// forget removes what is kept of a deleted thread and its sub-agents. Called
// with a.mu held.
func (a *codexAdapter) forget(id string) {
	t := a.threads[id]
	if t == nil {
		return
	}
	delete(a.threads, id)
	a.tools.forget(t.secret)
	if a.cold == t {
		a.cold = nil
	}
	a.store.forgetSettings(id)
	a.attn.cancelSession(id)
	a.hub.emit("session.deleted", id, obj{"sessionID": id})
	for _, child := range a.threads {
		if child.parent == id {
			a.forget(child.id)
		}
	}
}

// history is the thread's conversation, oldest first.
func (a *codexAdapter) history(ctx context.Context, t *codexThread) ([]obj, error) {
	if err := a.readLog(ctx, t); err != nil {
		return nil, err
	}
	a.mu.Lock()
	items := t.log.messages()
	a.mu.Unlock()
	return items, a.store.resolveLinks(ctx, t.id, items)
}

// A thread that is not open here can be changed by another program. What was
// read of it is kept only for the pages of one reader.
const codexColdFor = 10 * time.Second

func (a *codexAdapter) readLog(ctx context.Context, t *codexThread) error {
	t.readMu.Lock()
	defer t.readMu.Unlock()
	a.mu.Lock()
	fresh := t.complete && (t.loaded || time.Since(t.readAt) < codexColdFor)
	empty, seen := t.preview == "" && len(t.log.turns) == 0, t.last
	a.mu.Unlock()
	if fresh {
		return nil
	}
	turns, err := a.pages(ctx, "thread/turns/list", obj{"threadId": t.id, "limit": 100, "sortDirection": "asc", "itemsView": "notLoaded"})
	if err != nil && !empty {
		return err
	}
	var entries []any
	whole := false
	if len(turns) > 0 {
		entries, err = a.pages(ctx, "thread/items/list", obj{"threadId": t.id, "limit": 100})
		if refused := (*codexError)(nil); errors.As(err, &refused) && refused.Code == -32601 {
			// A thread of an older Codex: its turns bring their items, with new
			// IDs, without times and without the commands.
			whole = true
			turns, err = a.pages(ctx, "thread/turns/list", obj{"threadId": t.id, "limit": 20, "sortDirection": "asc", "itemsView": "full"})
		}
		if err != nil {
			return err
		}
	}
	counts := a.store.codexUsage(ctx, t.id)

	a.mu.Lock()
	defer a.mu.Unlock()
	// A helper is never opened here, but what it does now is only in the log.
	atWork := func(t *codexThread) bool { return t.loaded || t.turn != "" || len(t.commands()) > 0 }
	if !atWork(t) && t.last.Equal(seen) {
		if a.cold != nil && a.cold != t && !atWork(a.cold) {
			a.cold.unload()
		}
		a.cold, t.log = t, newCodexLog()
	}
	log := t.log
	live := log.turns
	log.turns = nil
	for _, v := range turns {
		raw := object(v)
		id := str(raw["id"])
		if i := slices.IndexFunc(live, func(turn *codexTurn) bool { return turn.id == id }); i >= 0 {
			log.turns = append(log.turns, live[i])
			live = slices.Delete(live, i, i+1)
			if whole {
				continue // the items seen live have their real IDs
			}
		}
		turn := log.turn(id)
		if turn.status == "inProgress" && t.turn != id {
			turn.settle(raw)
			if turn.running() {
				turn.status = "interrupted" // its process ended first
			}
		}
		if whole {
			for i, item := range rows(raw["items"]) {
				log.put(id, object(item), t.dir, true, codexSeconds(raw["startedAt"])+int64(i), turn.ended)
			}
		}
	}
	log.turns = append(log.turns, live...)
	for _, v := range entries {
		entry := object(v)
		started, _ := entry["startedAtMs"].(float64)
		ended, _ := entry["completedAtMs"].(float64)
		log.put(str(entry["turnId"]), object(entry["item"]), t.dir, true, int64(started), int64(ended))
	}
	for id, use := range counts {
		if log.tokens[id] == nil {
			log.tokens[id] = use.tokens
		}
		if use.model != nil {
			log.models[id] = use.model
		}
	}
	t.complete, t.readAt = true, time.Now()
	return nil
}

func (t *codexTurn) settle(raw obj) {
	t.status, t.ended = cmp.Or(str(raw["status"]), "completed"), codexSeconds(raw["completedAt"])
	if t.ended == 0 {
		t.ended = time.Now().UnixMilli()
		if started := codexSeconds(raw["startedAt"]); started > 0 {
			t.ended = started
		}
	}
	if t.status == "failed" {
		t.failure = codexFailure(object(raw["error"]))
	}
}

type codexUse struct{ tokens, model obj }

// codexUsage is what the usage records have of a session. Codex counts tokens
// on the stream only; without them a message read after a restart would replace
// its own record with zeros.
func (a *agentSessions) codexUsage(ctx context.Context, sid string) map[string]codexUse {
	out := map[string]codexUse{}
	if a.db == nil {
		return out
	}
	found, err := a.db.QueryContext(ctx, `SELECT message_id,model,variant,input,output,reasoning,cache_read,cache_write FROM usage_ledger WHERE session=?`, a.cfg.storedKey(a.cfg.ID+"~"+sid))
	if err != nil {
		return out
	}
	defer found.Close()
	for found.Next() {
		var id, model, variant string
		var in, answer, thinking, read, write float64
		if found.Scan(&id, &model, &variant, &in, &answer, &thinking, &read, &write) != nil {
			return out
		}
		use := codexUse{model: codexModel(model, variant)}
		if total := in + answer + thinking + read + write; total > 0 {
			use.tokens = obj{"input": in, "output": answer, "reasoning": thinking, "total": total, "cache": obj{"read": read, "write": write}}
		}
		out[id] = use
	}
	return out
}
