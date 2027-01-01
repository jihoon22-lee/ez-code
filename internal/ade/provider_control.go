package ade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"ez-code/internal/redact"
)

type providerControl struct {
	config    Config
	op        orderedMutex[providerOpLock]          // serializes control requests for this provider
	admission orderedRWMutex[providerAdmissionLock] // session submissions and lifecycle transitions
	cancel    context.CancelFunc
	done      chan struct{}
	confirm   confirmation
	invalid   string
	logs      *nativeLogBuffer
	// unsavedIntent is the user's last stop or start when the store did not
	// take it (under State.mu). It decides until a later write succeeds.
	unsavedIntent *bool
	// lifecycle, problem and lastSeen are published under State.mu.
	catalogError       bool
	signedOut          bool // the last start failed for want of a sign-in, which only the user can do
	lifecycle, problem string
	lastSeen           int64
	// Automatic restarts after an unexpected end, also under State.mu.
	// autoRestart is set from the end until an attempt succeeds or the
	// Provider is left failed; restartGen changes when the user takes over.
	// bootAttempt is set during the start at boot when a failure of it will
	// be followed by automatic attempts (see bootLaunch).
	autoRestart  bool
	bootAttempt  bool
	restartGen   uint64
	restartTimes []time.Time
	nextRestart  time.Time
	restartStop  chan struct{}
	// streams counts the event stream connections of this Provider's
	// processes, the latest being streamed's; reconciled is the connection
	// under which a full reconcile last read Native without error. Equal (and
	// non-zero) while that stream stays up, they say the state is Native's
	// (see reconciledLocked). All under State.mu.
	streams, reconciled uint64
	streamed            *Provider
	connected           int64 // when the latest of them began, in Unix ms; a run can have begun unheard before
}
type confirmation struct {
	token, action, epoch, signature string
	until                           time.Time
}

// Changing the affected sessions invalidates a confirmation displayed in another tab.
func (c *providerControl) confirmImpact(action, epoch, submitted string, affected []impact, now time.Time) bool {
	signature, _ := json.Marshal(affected)
	offer := c.confirm
	if offer.epoch != epoch || offer.action != action || offer.signature != string(signature) || !now.Before(offer.until) {
		c.confirm = confirmation{token(), action, epoch, string(signature), now.Add(2 * time.Minute)}
		return false
	}
	return submitted != "" && submitted == offer.token
}

type impact struct {
	Project string `json:"project"`
	Title   string `json:"title"`
	Key     string `json:"key"`
	Reason  string `json:"reason"`
	// held: more than a run or a command is at stake (a pending approval or
	// question, or work that could not be checked). See attentionImpact.
	held bool
}

func inactiveProvider(c Config) *Provider {
	return &Provider{Config: c, epoch: token()[:16]}
}

func (s *State) control(id string) *providerControl {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.controls[id]
}

func (s *State) initProviders(ctx context.Context, configs []Config, workspace, model string) error {
	s.controls = make(map[string]*providerControl, len(configs))
	profiles := map[string]*providerControl{}
	var boot []*providerControl
	for _, config := range configs {
		if config.ID == "" || strings.ContainsAny(config.ID, "~/") || s.controls[config.ID] != nil {
			return errors.New("invalid or duplicate provider ID")
		}
		if err := s.bindStore(ctx, &config); err != nil {
			return err
		}
		c := &providerControl{config: config, lifecycle: "stopped", logs: newNativeLogBuffer()}
		if config.Protocol == "v1" {
			c.invalid = "OpenCode V1(1.19.6) 지원은 v0.4.0에서 종료되었습니다. OpenCode V2 Provider를 사용하세요."
			c.problem = c.invalid
			p := inactiveProvider(config)
			s.controls[config.ID] = c
			s.providers[config.ID] = p
			continue
		}
		path := resolveExistingPath(config.Profile)
		for old, other := range profiles {
			if pathsOverlap(path, old) && !sharedAgentProfile(config, other.config) {
				other.invalid = "두 Provider의 프로필 경로가 같습니다."
				c.invalid = other.invalid
			}
		}
		profiles[path] = c
		if err := validatePathEnv(config); err != nil {
			c.invalid = err.Error()
		}
		if conflict := storageConflict(config, configs); conflict != "" {
			c.problem = conflict
		}
		if !filepath.IsAbs(config.Profile) {
			c.invalid = "프로필에 절대 경로가 필요합니다."
		}
		p := inactiveProvider(config)
		s.controls[config.ID] = c
		s.providers[config.ID] = p
		stopped, err := s.restoreProvider(p, c)
		if err != nil {
			return err
		}
		if !stopped && config.StartupPolicy != "manual" {
			c.lifecycle = "starting"
			boot = append(boot, c)
		}
	}
	// All slots are visible before any native process becomes ready.
	for _, c := range boot {
		c.op.Lock()
		taken := c.op.handOver()
		s.background.Add(1)
		go func() {
			defer s.background.Done()
			taken()
			defer c.op.Unlock()
			c.admission.Lock()
			defer c.admission.Unlock()
			s.bootLaunch(ctx, c, workspace, model)
		}()
	}
	s.background.Add(1)
	go func() {
		defer s.background.Done()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.flushProviderCache(false)
			}
		}
	}()
	return nil
}

func (s *State) publish(c *providerControl, p *Provider, phase, problem string, health Health) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// The process whose stream showed a retry, a compaction or a shell's
	// output ended, or a new one took its place.
	if old := s.providers[c.config.ID]; phase != "running" || old == nil || p == nil || old.epoch != p.epoch {
		s.dropStreamedActivity(c.config.ID)
	}
	s.providers[c.config.ID] = p
	s.health[c.config.ID] = health
	c.lifecycle = phase
	if phase == "running" {
		// Cleared here, before the new process can end and plan again.
		c.autoRestart = false
	}
	if phase == "failed" || phase == "stopped" {
		s.advanceExecutions(p)
	}
	c.problem = problem
	if health.API {
		c.lastSeen = time.Now().UnixMilli()
	}
	s.emit("", "providers", s.providerViews())
}

// Registry membership and profile identity are stable for the daemon lifetime.
// A new start can pick up an edited executable or native model config.
func (c *providerControl) readLaunchConfig(ctx context.Context) (Config, error) {
	var configs []Config
	b, err := os.ReadFile(filepath.Join(Root(), "providers.json"))
	if err != nil || json.Unmarshal(b, &configs) != nil {
		return c.config, errors.New("providers.json을 읽을 수 없습니다.")
	}
	count := 0
	next := c.config
	for _, v := range configs {
		if v.ID == c.config.ID {
			next = v
			count++
		}
	}
	if count != 1 {
		return c.config, errors.New("Provider 등록 변경은 Daemon을 다시 시작하면 적용됩니다.")
	}
	if !maps.Equal(next.Env, c.config.Env) || next.Profile != c.config.Profile || next.Protocol != c.config.Protocol || next.Management != c.config.Management {
		return c.config, errors.New("등록 방식, 프로필 경로, 환경 변수 또는 프로토콜 변경은 Daemon을 다시 시작하면 적용됩니다.")
	}
	if next.Version != c.config.Version && (!validProviderProtocol(c.config.Protocol) || compareSemver(next.Version, c.config.Version) < 0) {
		return c.config, errors.New("버전 다운그레이드 또는 비호환 변경은 Daemon을 다시 시작하면 적용됩니다.")
	}
	if !filepath.IsAbs(next.Executable) {
		return c.config, errors.New("실행 파일에 절대 경로가 필요합니다.")
	}
	path, err := discoverStorage(ctx, next)
	if err != nil {
		return c.config, err
	}
	if next.SessionPath != "" && next.SessionPath != path || c.config.SessionPath != "" && c.config.SessionPath != path {
		return c.config, errors.New("세션 저장 경로가 변경되었습니다. Provider 설정에서 경로를 확인하고 다시 저장하세요.")
	}
	next.SessionPath = path
	next.storageScope = c.config.storageScope
	if conflict := storageConflict(next, configs); conflict != "" {
		return c.config, errors.New(conflict)
	}
	// Older registrations have no stored path. Record non-standard stores so
	// subsequent registrations and restarts also see the executable's answer.
	if c.config.SessionPath == "" && path != defaultStorage(next) {
		for i := range configs {
			if configs[i].ID == next.ID {
				configs[i].SessionPath = path
			}
		}
		if err := writeProvidersJSON(configs); err != nil {
			return c.config, err
		}
	}
	return next, nil
}

// providerStartProblems are the events of a Provider that did not start, in
// ez-code's words: the published problem can end with the Provider's own
// last output line, which an event never carries.
var providerStartProblems = map[string]string{
	"provider.config":         "Provider 설정을 읽지 못해 시작하지 않았습니다.",
	"provider.start":          "Provider를 시작하지 못했습니다. Provider 관리 화면의 진단 로그를 확인하세요.",
	"provider.start.missing":  "실행 파일 또는 프로필 설정 파일을 찾을 수 없어 시작하지 못했습니다.",
	"provider.start.exited":   "Provider가 준비 중 종료되었습니다.",
	"provider.start.signin":   "CLI에 로그인되어 있지 않아 시작하지 않았습니다.",
	"provider.start.contract": "Provider가 핵심 API 계약을 만족하지 않아 시작하지 않았습니다.",
	"provider.catalog":        "Native 모델·Agent 목록을 조회하지 못해 시작을 마치지 못했습니다.",
}

// bootLaunch is a Provider's start when the Daemon starts. Nobody waits on
// it, so a failure is followed by automatic attempts as an unexpected end is
// (planRestart): a start that failed for a passing reason does not leave the
// Provider down until someone starts it, and one that keeps failing is left
// failed at the restart limit with the reason. Callers hold the control's op
// and admission locks.
func (s *State) bootLaunch(ctx context.Context, c *providerControl, workspace, model string) {
	s.mu.Lock()
	// A registration that is not valid stays failed as it always has; it
	// cannot change while this Daemon runs.
	retry := s.restartAllowed(ctx, c)
	c.bootAttempt = retry
	gen := c.restartGen
	s.mu.Unlock()
	err := s.launch(ctx, c, workspace, model)
	s.mu.Lock()
	c.bootAttempt = false
	cause := c.problem
	s.mu.Unlock()
	if err == nil || !retry || ctx.Err() != nil {
		return
	}
	s.planRestart(ctx, c, gen, cause, workspace, model)
}

func (s *State) launch(ctx context.Context, c *providerControl, workspace, model string) error {
	runCtx, cancel := context.WithCancel(ctx)
	cfg := c.config
	fail := func(p *Provider, code, msg string) error {
		// Ended from outside (the Daemon stopping): the start was given up,
		// the Provider did not fail. Read before cancel, which ends runCtx.
		stopping := ctx.Err() != nil
		cancel()
		if p != nil {
			<-p.exited
		}
		// An automatic attempt, the start at boot included, stays
		// "restarting" until planRestart decides whether another one
		// follows, so clients never see it settle between.
		phase := "failed"
		s.mu.Lock()
		if c.autoRestart || c.bootAttempt {
			phase = "restarting"
		}
		s.mu.Unlock()
		s.publish(c, inactiveProvider(cfg), phase, msg, Health{})
		if code != "" && !stopping {
			s.note("error", code, diagEvent{Provider: cfg.ID, Message: providerStartProblems[code]})
			// The event says what kind of start failed. The reason itself,
			// which may end with the Provider's own last line, is the
			// published problem until an attempt works; the role's log
			// keeps it after that.
			log.Printf("provider %s did not start: %s", cfg.ID, msg)
		}
		return errors.New(msg)
	}
	s.mu.Lock()
	c.signedOut = false
	s.mu.Unlock()
	if c.invalid != "" {
		return fail(nil, "provider.config", c.invalid)
	}
	var err error
	s.providerFileMu.Lock()
	cfg, err = c.readLaunchConfig(runCtx)
	s.providerFileMu.Unlock()
	if err != nil {
		return fail(nil, "provider.config", err.Error())
	}
	// Older configurations may have no recorded path. If the executable
	// confirms a non-default location, do not reuse the guessed store.
	if storageIdentity(cfg) != storageIdentity(c.config) {
		if err := s.bindStore(runCtx, &cfg); err != nil {
			return fail(nil, "provider.config", "세션 저장소를 확인할 수 없습니다.")
		}
		s.mu.Lock()
		s.detachProviderStore(cfg.ID)
		c.lastSeen = 0
		c.config.SessionPath, c.config.storageScope = cfg.SessionPath, cfg.storageScope
		s.mu.Unlock()
	}
	if c.logs == nil {
		c.logs = newNativeLogBuffer()
	}
	p, err := startProviderWithLogs(runCtx, cfg, workspace, model, s.surfaces, c.logs)
	if err != nil {
		_, _ = c.logs.Write([]byte("[ez-code] provider start error: " + redact.Secrets(err.Error()) + "\n"))
		msg, code := "Provider를 시작할 수 없습니다. 실행 파일, 프로필 설정과 버전을 확인하세요.", "provider.start"
		var signIn *signInError
		var contractErr *coreContractError
		if errors.As(err, &signIn) {
			msg, code = err.Error(), "provider.start.signin"
			s.mu.Lock()
			c.signedOut = true
			s.mu.Unlock()
		} else if errors.As(err, &contractErr) {
			msg, code = contractErr.Error(), "provider.start.contract"
		} else if errors.Is(err, os.ErrNotExist) {
			msg, code = "실행 파일 또는 프로필 설정 파일을 찾을 수 없습니다.", "provider.start.missing"
		} else if detail := c.logs.LastLine(); detail != "" {
			msg = msg + " (" + detail + ")"
		}
		return fail(nil, code, msg)
	}
	if cfg.TrustSecurityBoundaries && p.trustRevoked {
		s.providerFileMu.Lock()
		if configs, readErr := readProvidersJSON(); readErr == nil {
			for i := range configs {
				if configs[i].ID == cfg.ID {
					configs[i].TrustSecurityBoundaries = false
					configs[i].TrustSecurityMajor = 0
				}
			}
			_ = writeProvidersJSON(configs)
		}
		s.providerFileMu.Unlock()
		s.mu.Lock()
		c.config.TrustSecurityBoundaries = false
		c.config.TrustSecurityMajor = 0
		s.mu.Unlock()
	}
	// Before the first request: every scoped copy of p carries them.
	s.trust.guard(p)
	p.boundary = true
	ready, finish := context.WithTimeout(runCtx, 40*time.Second)
	// V2 may report an empty catalog before applying the profile. Custom
	// profiles can also deliberately expose no models, e.g. before login.
	emptyDeadline := time.Now().Add(3 * time.Second)
	for {
		options, err := p.discoverChoices(ready)
		if err == nil && ((len(options.models) > 0 && len(options.agents) > 0) || ((cfg.NativeConfig != "" || isAgentProtocol(cfg.Protocol)) && len(options.agents) > 0 && time.Now().After(emptyDeadline))) {
			p.catalog.Store(options)
			break
		}
		select {
		case <-ready.Done():
			finish()
			return fail(p, "provider.catalog", "Native 모델·Agent 목록을 조회하지 못했습니다.")
		case <-p.exited:
			finish()
			return fail(p, "provider.start.exited", "Provider가 준비 중 종료되었습니다.")
		case <-time.After(200 * time.Millisecond):
		}
	}
	finish()
	s.mu.Lock()
	s.providers[p.ID] = p
	c.catalogError = false
	s.mu.Unlock()
	// Rehydrate persisted summaries before advertising readiness. An inaccessible
	// workspace can be reconciled later without taking healthy workspaces down.
	_ = s.reconcile(runCtx, p, nil)
	if runCtx.Err() != nil {
		return fail(p, "", "Provider 시작이 중단되었습니다.")
	}
	c.cancel = cancel
	c.done = make(chan struct{})
	done := c.done
	// The new process's saved grants are unknown until they are read
	// (boundary_saved.go).
	s.savedGrants.forget(p.ID)
	s.publish(c, p, "running", "", Health{Process: true, API: true})
	s.savedGrants.queue(p.ID)
	go func() {
		cause, code := "Provider가 예기치 않게 종료되었습니다.", "provider.ended"
		if s.monitor(runCtx, p) {
			cause, code = "Provider가 응답하지 않아 종료했습니다.", "provider.hung"
		}
		s.mu.Lock()
		// A stop or restart by the user cancels runCtx, or has already
		// published another lifecycle, before the process ends.
		unexpected := runCtx.Err() == nil && s.providers[p.ID] == p && c.lifecycle == "running"
		gen := c.restartGen
		if unexpected {
			s.note("warn", code, diagEvent{Provider: p.ID, Message: cause})
			// "restarting" right away, so that nothing (an update check
			// included) sees this Provider settled while it is down.
			c.lifecycle, c.problem = "failed", cause
			if s.restartAllowed(ctx, c) {
				c.lifecycle, c.autoRestart = "restarting", true
			}
			s.providers[p.ID] = inactiveProvider(p.Config)
			s.advanceExecutions(s.providers[p.ID])
			s.health[p.ID] = Health{}
			s.forgetLive(p.ID)
			s.emit("", "providers", s.providerViews())
		}
		s.mu.Unlock()
		if unexpected {
			// Ends a process that stopped answering: TERM to its group, then
			// KILL after the command's WaitDelay. A new process must not
			// share the profile with it.
			cancel()
			<-p.exited
			if err := s.persistProvider(p.ID, true); err != nil {
				log.Printf("could not save offline provider summaries: %v", err)
			}
			s.planRestart(ctx, c, gen, cause, workspace, model)
		}
		close(done)
	}()
	return nil
}
func (s *State) halt(c *providerControl, p *Provider) {
	if c.cancel != nil {
		c.cancel()
		<-c.done
		if p.exited != nil {
			<-p.exited
		}
		c.cancel = nil
		c.done = nil
	}
	s.mu.Lock()
	s.forgetLive(c.config.ID)
	s.mu.Unlock()
}

// forgetLive drops what the sessions of an ended process were streaming or
// sending, so none is left shown as in progress. Callers hold State.mu.
func (s *State) forgetLive(provider string) {
	now := time.Now().UnixMilli()
	for key, row := range s.sessions {
		if row.Provider == provider {
			delete(s.live, key)
			delete(s.liveReasoning, key)
			delete(s.submitting, key)
			s.a2aObserveLocked(key, now)
		}
	}
}
func (s *State) closeProviders() {
	// No automatic restart is planned from here on, and a waiting one ends
	// now rather than when its back-off would have.
	s.mu.Lock()
	s.providersClosing = true
	for _, c := range s.controls {
		if c.restartStop != nil {
			close(c.restartStop)
			c.restartStop = nil
		}
	}
	s.mu.Unlock()
	s.background.Wait()
	s.mu.Lock()
	controls := make(map[string]*providerControl, len(s.controls))
	for id, c := range s.controls {
		controls[id] = c
	}
	s.mu.Unlock()
	for id, c := range controls {
		c.op.Lock()
		c.admission.Lock()
		s.mu.Lock()
		p := s.providers[id]
		s.mu.Unlock()
		s.halt(c, p)
		c.admission.Unlock()
		c.op.Unlock()
	}
	s.flushProviderCache(true)
}

func (s *State) providerList() []*Provider {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := make([]*Provider, 0, len(s.providers))
	for _, p := range s.providers {
		list = append(list, p)
	}
	return list
}

// Read locks only the selected provider while a submit is being accepted.
func (s *State) admit(w http.ResponseWriter, id string) (*Provider, func()) {
	p, release, refusal := s.admitProvider(id)
	if refusal != nil {
		if refusal.status == http.StatusConflict && strings.Contains(refusal.message, "오프라인") {
			refuseWithCodeParams(w, codeProviderOffline, refusal.message, refusal.status, map[string]string{"provider": id})
			return nil, nil
		}
		http.Error(w, refusal.message, refusal.status)
		return nil, nil
	}
	return p, release
}

// admitProvider is admit for callers without a response to write to (a
// schedule opening a session); the refusal carries admit's status and text.
func (s *State) admitProvider(id string) (*Provider, func(), *requestError) {
	c := s.control(id)
	if c == nil {
		return nil, nil, refuse(400, "등록된 Provider를 선택하세요.")
	}
	if !c.admission.TryRLock() {
		return nil, nil, refuse(409, "Provider 상태가 변경 중입니다.")
	}
	s.mu.Lock()
	p := s.providers[id]
	ok := c.lifecycle == "running" && s.health[id].API
	s.mu.Unlock()
	if !ok {
		c.admission.RUnlock()
		return nil, nil, refuse(409, "Provider가 오프라인입니다. 설정에서 시작하세요.")
	}
	return p, c.admission.RUnlocker(), nil
}
func (s *State) impact(ctx context.Context, p *Provider) []impact {
	s.mu.Lock()
	projects := s.projectList()
	s.mu.Unlock()
	return s.impactIn(ctx, p, projects)
}

func (s *State) impactIn(ctx context.Context, p *Provider, projects []Project) []impact {
	active := map[string]bool{}
	wait := map[string]Attention{}
	// Native session -> shell commands running for it; a tool moved to the
	// background runs on after its session's run.
	commands := map[string]int{}
	var loose []obj
	seenShells := map[string]bool{}
	unknown := false
	if len(projects) == 0 {
		projects = []Project{{Workspaces: []Workspace{{Directory: p.workspace}}}}
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for _, project := range projects {
		for _, ws := range project.Workspaces {
			scope := p.inWorkspace(project.ID, ws)
			if err := scope.untrusted(); err != nil {
				// Nothing of this Provider runs there (see configTrust),
				// unless the Project had the answer before one above it
				// was registered without it.
				unknown = unknown || heldAbove(err)
				continue
			}
			status, err := scope.activity(ctx)
			if err != nil {
				unknown = true
			} else {
				for id, st := range status {
					if executing(st) {
						active[id] = true
					}
				}
			}
			pending, ok := scope.pending(ctx)
			if !ok {
				unknown = true
			} else {
				for id, item := range pending {
					wait[id] = item
				}
			}
			if !p.supportsSessionControls() {
				continue
			}
			shells, err := scope.runningShells(ctx)
			if err != nil {
				unknown = true
				continue
			}
			for _, info := range shells {
				if id := str(info["id"]); seenShells[id] {
					continue
				} else {
					seenShells[id] = true
				}
				if session := shellSession(info); session != "" {
					commands[session]++
				} else {
					loose = append(loose, info)
				}
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	found := map[string]impact{}
	for key, row := range s.sessions {
		if row.Provider != p.ID {
			continue
		}
		a := wait[row.Native]
		why := []string{}
		if s.submitting[key] || active[row.Native] || executing(row.Status) {
			why = append(why, "실행 중")
		}
		if unknown && row.Attention.Known {
			a.Permissions = max(a.Permissions, row.Attention.Permissions)
			a.Questions = max(a.Questions, row.Attention.Questions)
		}
		held := a.Permissions+a.Questions > 0
		if held {
			why = append(why, fmt.Sprintf("승인 %d · 질문 %d", a.Permissions, a.Questions))
		}
		if n := commands[row.Native]; n > 0 {
			why = append(why, fmt.Sprintf("명령 %d개 실행 중", n))
		}
		if len(why) > 0 {
			found[row.Native] = impact{s.projects[row.Project].Name, row.Title, key, strings.Join(why, " · "), held}
		}
	}
	// A global Native activity feed can contain a session not yet listed locally.
	for id := range active {
		if _, ok := found[id]; !ok {
			found[id] = impact{Title: id, Key: p.ID + "~" + id, Reason: "실행 중"}
		}
	}
	for id, a := range wait {
		if _, ok := found[id]; !ok {
			found[id] = impact{Title: id, Key: p.ID + "~" + id, Reason: fmt.Sprintf("승인 %d · 질문 %d", a.Permissions, a.Questions), held: true}
		}
	}
	for id, n := range commands {
		if _, ok := found[id]; !ok {
			found[id] = impact{Title: id, Key: p.ID + "~" + id, Reason: fmt.Sprintf("명령 %d개 실행 중", n)}
		}
	}
	result := make([]impact, 0, len(found)+len(loose)+1)
	for _, item := range found {
		result = append(result, item)
	}
	for _, info := range loose {
		result = append(result, impact{Title: clippedText(str(info["command"]), 60), Reason: "명령 실행 중"})
	}
	if unknown {
		result = append(result, impact{Title: p.Name, Reason: "실행 상태 확인 불가", held: true})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Key < result[j].Key })
	return result
}
func (s *State) providerAction(rootCtx context.Context, workspace, model string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, action := r.PathValue("id"), r.PathValue("action")
		c := s.control(id)
		if c == nil || !slices.Contains([]string{"start", "stop", "restart"}, action) {
			http.NotFound(w, r)
			return
		}
		var req struct{ Epoch, Confirmation string }
		if !input(w, r, &req) {
			return
		}
		if !c.op.TryLock() {
			http.Error(w, "다른 Provider 작업이 진행 중입니다.", http.StatusConflict)
			return
		}
		defer c.op.Unlock()
		c.admission.Lock()
		defer c.admission.Unlock()
		if rootCtx.Err() != nil {
			http.Error(w, "Daemon이 종료 중입니다.", http.StatusServiceUnavailable)
			return
		}
		s.mu.Lock()
		p, phase := s.providers[id], c.lifecycle
		s.mu.Unlock()
		if req.Epoch == "" || req.Epoch != p.epoch {
			http.Error(w, "Provider 상태가 변경되었습니다. 다시 확인하세요.", http.StatusConflict)
			return
		}
		if action == "start" && phase == "running" || action == "stop" && phase == "stopped" {
			writeJSON(w, obj{"lifecycle": phase})
			return
		}
		if action == "restart" && phase != "running" {
			http.Error(w, "실행 중인 Provider만 재시작할 수 있습니다.", http.StatusConflict)
			return
		}
		if phase == "running" && action != "start" {
			affected := s.impact(r.Context(), p)
			if len(affected) > 0 && !c.confirmImpact(action, req.Epoch, req.Confirmation, affected, time.Now()) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(409)
				writeJSON(w, obj{"message": "영향을 받는 세션을 확인하세요.", "confirmation": c.confirm.token, "affected": affected})
				return
			}
		}
		c.confirm = confirmation{}
		if r.Context().Err() != nil {
			return
		}
		// A stop goes ahead when the store refuses either write: the
		// summary stays marked for the next flush, the decision is held in
		// memory, and the answer says so. Starting needs both saved.
		unsaved := false
		if err := s.persistProvider(id, true); err != nil {
			if action != "stop" {
				http.Error(w, "세션 요약을 저장하지 못했습니다.", 500)
				return
			}
			unsaved = true
		}
		if err := s.recordIntent(c, action == "stop"); err != nil {
			if action != "stop" {
				http.Error(w, "Provider 설정을 저장하지 못했습니다.", 500)
				return
			}
			unsaved = true
		}
		// Once before halt, so a waiting restart ends now, and once after it:
		// a process that ended just before this action may have planned one
		// while halt waited for it.
		s.mu.Lock()
		c.cancelRestart()
		s.mu.Unlock()
		halt := func() {
			s.halt(c, p)
			s.mu.Lock()
			c.cancelRestart()
			s.mu.Unlock()
		}
		switch action {
		case "stop":
			s.publish(c, p, "stopping", "", Health{Process: p.pid != 0})
			halt()
			s.publish(c, inactiveProvider(p.Config), "stopped", "", Health{})
			if err := s.persistProvider(id, true); err != nil {
				unsaved = true
			}
			if unsaved {
				message := "Provider를 종료했지만 저장소에 기록하지 못했습니다. 기록되기 전에 Daemon이 다시 시작되면 이 Provider도 다시 시작될 수 있습니다."
				s.note("warn", "store.unsaved", diagEvent{Provider: id, Message: message})
				writeJSON(w, obj{"lifecycle": "stopped", "unsaved": true, "message": message})
				return
			}
			writeJSON(w, obj{"lifecycle": "stopped"})
		case "start", "restart":
			next := "starting"
			if action == "restart" {
				next = "restarting"
			}
			s.publish(c, p, next, "", Health{Process: p.pid != 0})
			halt()
			if err := s.launch(rootCtx, c, workspace, model); err != nil {
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			}
			writeJSON(w, obj{"lifecycle": "running"})
		}
	}
}
