package ade

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ez-code/internal/progress"
)

type Session struct {
	storageProfile string
	StorageScope   string `json:"storageScope,omitempty"`
	ReadOnlyReview bool   `json:"readOnlyReview,omitempty"`
	Archived       bool   `json:"archived,omitempty"`
	Variant        string `json:"variant,omitempty"`
	// Native ID of the parent session when this is a sub-agent session.
	ParentNative string    `json:"parentNative,omitempty"`
	Model        string    `json:"model,omitempty"`
	Workspace    string    `json:"workspace"`
	Attention    Attention `json:"attention"`
	Key          string    `json:"key"`
	Project      string    `json:"project"`
	Native       string    `json:"native"`
	Provider     string    `json:"provider"`
	Title        string    `json:"title"`
	Agent        string    `json:"agent"`
	Status       string    `json:"status"`
	Updated      int64     `json:"updated"`
	// Cut says why an idle session reads "interrupted" when nobody stopped
	// it: its last run ended with the Provider process it ran in (a Daemon
	// or Provider restart), so its answer may stop in the middle. Absent from
	// Daemons before v0.9.0.
	Cut bool `json:"cut,omitempty"`
	// Shown by the Native stream, in memory only (see native_features.go).
	// Absent unless the Native waits to retry a failed model request.
	Retry SessionRetry `json:"retry,omitzero"`
	// Absent until a compaction was seen, and again once the next run starts.
	Compaction SessionCompaction `json:"compaction,omitzero"`
}
type Health struct {
	Process bool `json:"process"`
	API     bool `json:"api"`
	// The Daemon's subscription to the Provider's event stream is live.
	Stream bool `json:"stream"`
}
type Event struct {
	Seq                      uint64
	Key, Kind, ProviderEpoch string
	Data                     json.RawMessage
	preview                  *textPreview
	end                      int
	truncated, unverified    bool
}
type scopeRefresh struct {
	sync.Mutex
	// changed are the sessions that the stream told about while a REST refresh is
	// in flight, and gone are those of them that were deleted. Guarded by State.mu.
	changed, gone map[string]bool
	odd           bool // the last refresh could not read every request
	// judged are the requests the user has to answer (answerForUser).
	judged map[attentionKey]judgedRequest
}
type State struct {
	// trust is the set of directories a config-reading Provider may be
	// scoped to (see configTrust). It has its own lock, which is taken
	// after mu or alone.
	trust *configTrust
	// projectScope is what the Daemon knows of the Project boundary rules of
	// its sessions (see project_scope.go). It has its own lock, taken last.
	projectScope *projectScopeState
	// ownWrites tells the Daemon's own changes of a session from its use
	// (own_writes.go).
	ownWrites *ownWrites
	// transfers are the approvals of references from another Project
	// (boundary_transfers.go), savedGrants what the Daemon found of saved
	// grants that open the boundary (boundary_saved.go). Each has its own
	// lock, taken last.
	transfers   transferStore
	savedGrants *savedGrantState

	// Queue item ID -> when its session's model or agent was first seen
	// missing from the catalog (see drainQueueItem).
	queueUnavailable sync.Map

	checkpointMu    orderedMutex[checkpointsLock]
	archives        map[archiveKey]bool
	reviews         map[archiveKey]bool
	nativeEventTest *nativeEventTestControl
	managedTrees    *worktreeService
	openings        joinedCalls[openedSession]
	surfaces        *surfaceBroker
	terminals       *terminalRegistry
	watcher         *workspaceWatcher
	treeCache       *workspaceTreeCache
	historyCache    *historyPageCache
	admission       *releaseAdmission
	searchIndex     *messageSearchIndex
	usage           *usageLedger
	wakeQueue       chan struct{}
	imports         importState
	attentionSecret []byte
	inbox           map[attentionKey]*inboxEntry
	deliveries      map[attentionKey]string
	executions      map[string]*sessionExecution
	dirtyExecutions map[string]bool
	controls        map[string]*providerControl
	providerFileMu  sync.Mutex
	carryMu         sync.Mutex // one change of the carriers at a time (keepCarriers)
	extensions      extensionRuntime
	background      sync.WaitGroup
	cacheDirty      map[string]bool
	cacheWrite      orderedMutex[cacheWriteLock]
	scopeLocks      map[string]*scopeRefresh
	projectLife     map[string]*orderedRWMutex[projectLifeLock]
	submitting      map[string]bool
	store           *storeHealth
	// submitTurns names the dispatch that set each mark; dispatches lists the
	// requests this process is sending or still following (see openDispatch).
	submitTurns       map[string]uint64
	submitTurn        uint64
	dispatches        map[string]*openDispatch
	receiptAnswered   receiptPace
	receiptUnanswered receiptPace
	receiptIdle       time.Duration
	receiptSweepGap   time.Duration
	// holdLimit is how long a dispatch may hold its session while Native
	// does not show the session at work (see dispatchHoldLimit).
	holdLimit        time.Duration
	resyncRetryDelay time.Duration
	// work follows the steps of the Daemon's own loops (see workWatch).
	work *workWatch
	// lifetime ends when the Daemon stops; work that outlives a request uses it.
	lifetime      context.Context
	mu            orderedMutex[stateLock]
	generation    string
	projects      map[string]Project
	registry      *projectRegistry
	providers     map[string]*Provider
	health        map[string]Health
	live          map[string]*textPreview
	liveReasoning map[string]*textPreview
	// liveGap marks runs that may have streamed text while the stream was down.
	liveGap map[string]bool
	// timings tracks per-message live stream timestamps (TTFT, TTFA, tool calls)
	// until they are persisted into usage_ledger.
	timings     liveTimingTracker
	sessions    map[string]Session
	revision    uint64
	history     []Event
	replayBytes int
	replayFloor uint64
	broker      *sseBroker
	requests    atomic.Uint64

	// providersClosing is set under mu once the Daemon stops its Providers.
	providersClosing bool

	// diag holds the latest diagnostics events (see note). It has its own lock.
	diag diagEvents
	// telemetry sends usage as OpenTelemetry spans when the user turns it on.
	telemetry *telemetry
	// push sends browser notifications to the browsers that asked for them.
	push *pushService
	// schedules queues scheduled prompts when they are due.
	schedules *scheduler
	// tasks has the tasks and notes that are kept for the Projects.
	tasks *taskService
	// commands runs what the user registered for the Projects.
	commands *commandService
	// pulls watches the pull requests of the branches that are worked on.
	pulls       *pullService
	flowNumbers flowCache
	// pushArmed holds the sessions whose run started on the live stream of
	// a Provider process (its epoch); the end of that work is announced once
	// (announceEnd).
	pushArmed map[string]string
	// shellFollows read the output of running shell tools (provider and
	// shell ID -> follow); see native_features.go.
	shellFollows map[string]*shellFollow
	// toolNames keeps the name of a tool call from its start to its progress
	// (session key and call -> name).
	toolNames map[string]string
	// startedAt is when this Daemon process began serving, in ms.
	startedAt int64
	// a2a serves the experimental read-only A2A endpoint (see a2a.go).
	a2a *a2aService
	// eventCounts counts each Provider's Native events by type since the
	// Daemon started, for the diagnostics (native_event_counts.go).
	eventCounts nativeEventCounts
	// a2aMarks holds when each session's A2A task state last changed (see
	// a2aMark); a2aDirty names the marks the Provider cache has yet to store.
	a2aMarks map[string]a2aMark
	a2aDirty map[string]bool
	// progress is what each session's agent is doing (see progress.go);
	// progressDirty names those the Provider cache has yet to store, queued
	// counts the prompts that wait in the queue, by stored key.
	progress      map[string]*sessionProgress
	progressDirty map[string]bool
	queued        map[string]int
	// checking has the sessions whose work the checks of a task look at
	// (check_rounds.go), by stored key.
	checking   map[string]*progress.Hold
	rounds     map[string]roundMark // of the sessions with such a task
	resumes    map[string]int64     // when sessions go on after a usage limit, by stored key
	queueSight queueSight
}

func newState() *State {
	s := &State{store: &storeHealth{}, archives: map[archiveKey]bool{}, reviews: map[archiveKey]bool{}, attentionSecret: []byte(token()), inbox: map[attentionKey]*inboxEntry{}, deliveries: map[attentionKey]string{}, dirtyExecutions: map[string]bool{}, executions: map[string]*sessionExecution{}, cacheDirty: map[string]bool{}, projectLife: map[string]*orderedRWMutex[projectLifeLock]{}, scopeLocks: map[string]*scopeRefresh{}, submitting: map[string]bool{}, pushArmed: map[string]string{}, projects: map[string]Project{}, live: map[string]*textPreview{}, liveReasoning: map[string]*textPreview{}, generation: token()[:16], providers: map[string]*Provider{}, health: map[string]Health{}, sessions: map[string]Session{}, broker: newSSEBroker(), wakeQueue: make(chan struct{}, 1)}
	s.lifetime = context.Background()
	s.trust = &configTrust{}
	s.treeCache = newWorkspaceTreeCache(workspaceTreeCacheMaxEntries)
	s.historyCache = newHistoryPageCache(historyPageCacheMaxBytes)
	s.projectScope = newProjectScopeState()
	s.ownWrites = newOwnWrites()
	s.savedGrants = newSavedGrantState()
	s.projectScope.changed = func(string) {
		s.mu.Lock()
		s.emit("", "providers", s.providerViews())
		s.mu.Unlock()
	}
	s.receiptAnswered, s.receiptUnanswered = receiptAnsweredPace, receiptUnansweredPace
	s.receiptIdle, s.receiptSweepGap = 3*time.Second, 5*time.Second
	s.holdLimit = dispatchHoldLimit
	s.resyncRetryDelay = 5 * time.Second
	s.work = newWorkWatch()
	s.surfaces = newSurfaceBroker(s)
	s.managedTrees = &worktreeService{state: s}
	s.terminals = newTerminalRegistry(s.generation, startWorkspacePTY)
	s.a2a = newA2AService()
	s.a2aMarks, s.a2aDirty = map[string]a2aMark{}, map[string]bool{}
	return s
}
func (s *State) projectLock(id string) *orderedRWMutex[projectLifeLock] {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.projects[id]; !ok {
		return nil
	}
	if s.projectLife[id] == nil {
		s.projectLife[id] = new(orderedRWMutex[projectLifeLock])
	}
	return s.projectLife[id]
}
func (s *State) emit(key, kind string, data any) {
	if kind == "projects" && s.watcher != nil {
		select {
		case s.watcher.updates <- struct{}{}:
		default:
		}
	}
	switch kind {
	case "remove", "projects", "providers":
		// A schedule's target may be gone, or back.
		s.schedules.lookAgain()
	}
	if s.controls != nil {
		switch kind {
		case "session":
			row := data.(Session)
			s.cacheDirty[row.Provider] = true
		case "remove":
			if k, ok := data.(string); ok {
				id, _, _ := strings.Cut(k, "~")
				s.cacheDirty[id] = true
			}
		}
	}
	s.revision++
	entry := Event{Seq: s.revision, Key: key, Kind: kind}
	if key != "" {
		if p := s.providers[s.sessions[key].Provider]; p != nil {
			entry.ProviderEpoch = p.epoch
		}
		switch item := data.(type) {
		case Message:
			if kind == "text" {
				data = scopedText{item, key, entry.ProviderEpoch}
			}
		case textDelta:
			item.Key = key
			item.ProviderEpoch = entry.ProviderEpoch
			if kind == "text-delta" && s.live[key] != nil {
				entry.preview = s.live[key]
				entry.end = entry.preview.body.Len()
				entry.truncated, entry.unverified = item.Truncated, item.Unverified
			}
			data = item
		case obj:
			if kind == "detail" || kind == "tool-update" {
				item["key"] = key
				item["providerEpoch"] = entry.ProviderEpoch
			}
		}
	}
	entry.Data, _ = json.Marshal(data)
	s.retainEvent(entry)
	if s.broker != nil {
		currentEpoch := ""
		if key != "" {
			if row, ok := s.sessions[key]; ok {
				if p := s.providers[row.Provider]; p != nil {
					currentEpoch = p.epoch
				}
			}
		}
		s.broker.publish(entry, currentEpoch)
	}
	s.a2aObserveEvent(key, kind, data)
	s.observeProgressChange(key, kind, data)
}

var nativeErrorName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.]{0,63}$`)

// nativeFailureKind reads the kind of error a failed run reports: Native's
// error class name and an HTTP status, never its message, which can repeat
// the prompt or a path.
func nativeFailureKind(data obj) (string, int) {
	failure := object(data["error"])
	name := str(failure["name"])
	if name == "" {
		name = str(failure["type"])
	}
	if !nativeErrorName.MatchString(name) {
		name = ""
	}
	code := 0
	for _, value := range []any{object(failure["data"])["statusCode"], failure["statusCode"]} {
		if n, ok := value.(float64); ok && n >= 100 && n <= 599 && n == float64(int(n)) {
			code = int(n)
			break
		}
	}
	return name, code
}

func (s *State) summaries() []Session {
	all := make([]Session, 0, len(s.sessions))
	for _, session := range s.sessions {
		all = append(all, session)
	}
	slices.SortFunc(all, func(a, b Session) int {
		if n := cmp.Compare(b.Updated, a.Updated); n != 0 {
			return n
		}
		return strings.Compare(a.Key, b.Key)
	})
	return all
}

// Caller holds State.mu. Both views use the stored settings and the running catalog.
func (s *State) providerViewConfig(k string, p *Provider) Config {
	cfg := p.Config
	if c := s.controls[k]; c != nil {
		if c.config.Name != "" {
			cfg.Name = c.config.Name
		}
		if c.config.NativeConfig != "" {
			cfg.NativeConfig = c.config.NativeConfig
		}
		if c.config.StartupPolicy != "" {
			cfg.StartupPolicy = c.config.StartupPolicy
		}
		if c.config.PluginPolicy != "" {
			cfg.PluginPolicy = c.config.PluginPolicy
		}
		if c.config.AllowEnv != nil {
			cfg.AllowEnv = c.config.AllowEnv
		}
		if c.config.InheritPath != nil {
			cfg.InheritPath = c.config.InheritPath
		}
		if c.config.EnableProjectConfig != nil {
			cfg.EnableProjectConfig = c.config.EnableProjectConfig
		}
		// The stored choice; the running Provider keeps the one it
		// started with until it is started again.
		cfg.TreatAs = c.config.TreatAs
		cfg.TrustSecurityBoundaries = c.config.TrustSecurityBoundaries
		cfg.TrustSecurityMajor = c.config.TrustSecurityMajor
		cfg.TodoTool = c.config.TodoTool
		cfg.BoundaryPlugin = c.config.BoundaryPlugin
		cfg.Env = c.config.Env
		cfg.Executable = c.config.Executable
		cfg.Args = c.config.Args
		if c.config.SessionPath != "" {
			cfg.SessionPath = c.config.SessionPath
		}
	}
	return cfg
}

func (c *providerControl) catalogState(choices nativeCatalog) string {
	switch {
	case c.lifecycle == "starting":
		return "initializing"
	case c.lifecycle != "running":
		return "unavailable"
	case c.catalogError:
		return "error"
	case len(choices.models) == 0 || len(choices.agents) == 0:
		return "empty"
	default:
		return "ready"
	}
}

func (s *State) providerViews() []providerView {
	result := []providerView{}
	for k, p := range s.providers {
		choices := p.choices()
		cfg := s.providerViewConfig(k, p)
		compatReport := p.compatibilityReport(p.TrustSecurityBoundaries, p.TrustSecurityMajor, true)
		v := providerView{
			StorageScope:            cfg.storageScope,
			ID:                      k,
			Management:              cfg.Management,
			Protocol:                cfg.Protocol,
			Executable:              cfg.Executable,
			Profile:                 cfg.Profile,
			Env:                     cfg.Env,
			SessionPath:             sessionStorage(cfg),
			NativeConfig:            cfg.NativeConfig,
			StartupPolicy:           cfg.StartupPolicy,
			PluginPolicy:            cfg.PluginPolicy,
			BoundaryPlugin:          cfg.BoundaryPlugin,
			AllowEnv:                cfg.AllowEnv,
			InheritPath:             cfg.InheritPath == nil || *cfg.InheritPath,
			EnableProjectConfig:     useProjectConfig(cfg),
			TodoTool:                cfg.TodoTool,
			TrustSecurityBoundaries: cfg.TrustSecurityBoundaries,
			ConfigTrustCarrier:      useProjectConfig(cfg) && s.trust.carrier(k),
			DemoProfile:             cfg.NativeConfig == "",
			DefaultModel:            choices.defaultModel,
			ModelSpeeds:             choices.speeds,
			Capabilities:            s.providerCapabilities(p),
			Distribution:            p.distributionView(cfg.TreatAs),
			Compatibility:           &compatReport,
			Name:                    cfg.Name,
			Version:                 p.Version,
			Agents:                  choices.agents,
			AgentTexts:              choices.agentTexts,
			AskingAgents:            askingAgents(cfg.Protocol, choices.agents),
			Variants:                choices.variants,
			AgentFiles:              p.agentFiles,
			Models:                  choices.models,
			Health:                  s.health[k],
			PID:                     p.pid,
			Epoch:                   p.epoch,
		}
		if cfg.Protocol == protocolACP {
			v.Args = nonNilSlice(cfg.Args)
		}
		if cfg.Profile != "" {
			directory := filepath.Join(cfg.Profile, "config")
			v.ConfigDirectory = directory
			v.ConfigRegistry = filepath.Join(Root(), "providers.json")
			name := cfg.NativeConfig
			if filepath.IsAbs(name) {
				name, _ = filepath.Rel(directory, name)
			}
			if filepath.IsLocal(name) {
				v.NativeConfigFile = filepath.Clean(name)
			}
		}
		if c := s.controls[k]; c != nil {
			v.providerManagement = &providerManagement{CatalogState: c.catalogState(choices), Lifecycle: c.lifecycle, Error: c.problem, LastSeen: c.lastSeen}
			if p.signIn != nil && c.problem == "" {
				if text := p.signIn.Load(); text != nil && *text != "" {
					v.Error, v.SignInRequired = *text, true
				}
			}
			v.Restarts = c.recentRestarts(time.Now())
			if !c.nextRestart.IsZero() {
				v.NextRestartAt = c.nextRestart.UnixMilli()
			}
			if reason := p.todoToolReason(cfg.TodoTool); reason != "" && c.lifecycle == "running" {
				v.Capabilities.Reasons["todoTool"] = reason
			}
			if c.signedOut {
				v.SignInRequired = true
			}
		}
		result = append(result, v)
	}
	slices.SortFunc(result, func(a, b providerView) int { return strings.Compare(a.ID, b.ID) })
	return result
}
func (s *State) snapshot() obj {
	return obj{"epoch": s.generation, "revision": s.revision, "workspace": "demo", "projects": s.projectList(), "cloneRoot": s.cloneDirectory(), "features": daemonFeatures, "providers": s.providerViews(), "sessions": s.summaries(), "progress": s.progressViews(), "now": time.Now().UnixMilli()}
}
func (s *State) setHealth(p *Provider, change func(*Health)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.controls[p.ID]; c != nil && (s.providers[p.ID] != p || c.lifecycle != "running") {
		return
	}
	h := s.health[p.ID]
	change(&h)
	if s.health[p.ID].Stream && !h.Stream {
		for key, preview := range s.live {
			if s.sessions[key].Provider == p.ID && !preview.unverified {
				preview.unverified = true
				s.emit(key, "text-delta", textDelta{ID: preview.id, Offset: preview.body.Len(), Unverified: true, Truncated: preview.truncated})
			}
		}
		// A run in progress may stream text that never arrives, and a run
		// may start unseen. Its next preview lacks its start; it is marked
		// until a run is seen starting on the connected stream, or ends.
		if s.liveGap == nil {
			s.liveGap = map[string]bool{}
		}
		for key, row := range s.sessions {
			if row.Provider == p.ID {
				s.liveGap[key] = true
			}
		}
		// What the stream was showing may end unseen; history shows the outcome.
		s.dropStreamedActivity(p.ID)
	}
	if h != s.health[p.ID] {
		s.health[p.ID] = h
		s.emit("", "providers", s.providerViews())
	}
}
func (s *State) save(p *Provider, m obj, status string, observation *Attention) {
	id := str(m["id"])
	if id == "" {
		return
	}
	key := p.ID + "~" + id
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.importAllows(p.workspaceID, p.ID, id) {
		return
	}
	if s.registry != nil {
		if _, ok := s.projects[p.projectID]; !ok {
			return
		}
	}
	s.markNativeChange(p.ID, p.workspaceID, id)
	s.saveSession(p, key, m, status, observation)
}
func (s *State) markNativeChange(provider, workspace, id string) {
	if refresh := s.scopeLocks[provider+"~"+workspace]; refresh != nil && refresh.changed != nil {
		refresh.changed[id] = true
	}
}

// markNativeGone is markNativeChange for a session that was deleted: a list from
// before does not bring it back.
func (s *State) markNativeGone(provider, workspace, id string) {
	if refresh := s.scopeLocks[provider+"~"+workspace]; refresh != nil && refresh.changed != nil {
		refresh.changed[id], refresh.gone[id] = true, true
	}
}
func (s *State) saveSession(p *Provider, key string, m obj, status string, observation *Attention) {
	old := s.sessions[key]
	if status == "" {
		status = old.Status
	}
	if status == "" {
		status = "idle"
	}
	ms, _ := object(m["time"])["updated"].(float64)
	agent := str(m["agent"])
	if agent == "" {
		agent = old.Agent
	}
	next := Session{Key: key, Native: str(m["id"]), Provider: p.ID, Project: p.projectID, Title: str(m["title"]), Agent: agent, Status: status}
	next.Variant = str(object(m["model"])["variant"])
	if m["model"] == nil {
		next.Variant = old.Variant
	}
	next.Model = nativeModel(m)
	if next.Model == "" {
		next.Model = old.Model
	}
	next.StorageScope = p.storageScope
	next.storageProfile = p.storageKey()
	next.Updated = s.ownWrites.shown(next.storedKey(), int64(ms))
	next.ReadOnlyReview = old.ReadOnlyReview || s.reviews[archiveKey{p.projectID, p.workspaceID, next.storedKey()}] || object(m["metadata"])["ezCodeReadOnlyReview"] == true
	next.Workspace = p.workspaceID
	next.Archived = s.archives[archiveKey{next.Project, next.Workspace, next.storedKey()}]
	if p.Protocol == protocolCodex && object(m["time"])["archived"] != nil {
		next.Archived = true // archived in Codex itself
	}
	next.ParentNative = str(m["parentID"])
	if next.ParentNative == "" {
		next.ParentNative = old.ParentNative
	}
	next.Attention = old.Attention
	if observation != nil {
		next.Attention = *observation
	}
	if record := s.executions[key]; status == "interrupted" && record != nil {
		next.Cut = record.tracker.cut()
	}
	// The queue sends only once a session's requests are known; a session
	// just opened (by a schedule, say) becomes known on its first refresh.
	if next.Attention.Known && !old.Attention.Known {
		s.notifyQueue()
	}
	// Only a run in progress has a retry ahead. A compaction still running
	// when a read finds the session settled ended unseen.
	if executing(status) {
		next.Retry, next.Compaction = old.Retry, old.Compaction
	} else if old.Compaction.State != "running" {
		next.Compaction = old.Compaction
	}
	if executing(status) {
		delete(s.submitting, key)
	} else if executing(old.Status) {
		// A missed Native completion can arrive through REST before its SSE
		// notice. Subsequent subscribers should read the canonical history.
		s.usage.markDirty(p.storedKey(key))
		delete(s.live, key)
		delete(s.liveReasoning, key)
		delete(s.liveGap, key)
		s.stopShellFollows(p.ID, key, "")
		s.forgetToolNames(key, "")
		s.notifyQueue()
	}
	s.observeProgressRow(next)
	if old != next {
		s.sessions[key] = next
		s.emit("", "session", next)
	} else {
		s.showProgress(key)
	}
	s.trust.place(key, next.Workspace)
	s.observeExecutionSummary(p, next)
}
func (s *State) cloneDirectory() string {
	if s.registry == nil {
		return ""
	}
	return s.registry.cloneRoot
}

// reconcile reads every registered workspace from Native. step is the
// refresh it is part of, if any (see workStep.moved); it moves on after each
// workspace.
func (s *State) reconcile(ctx context.Context, p *Provider, step *workStep) error {
	s.mu.Lock()
	projects := s.projectList()
	s.mu.Unlock()
	var firstError error
	for _, project := range projects {
		for _, workspace := range project.Workspaces {
			if err := s.reconcileProject(ctx, p.inWorkspace(project.ID, workspace)); err != nil && firstError == nil {
				firstError = err
			}
			step.moved()
		}
	}
	return firstError
}
func (s *State) reconcileProject(ctx context.Context, p *Provider) error {
	return s.refreshScope(ctx, p, false)
}
func (s *State) refreshScope(ctx context.Context, p *Provider, strict bool) error {
	// Nothing of an untrusted Project is at this Provider, and nothing is
	// asked of it there (see configTrust).
	if p.configUntrusted() {
		return nil
	}
	scope := p.ID + "~" + p.workspaceID
	s.mu.Lock()
	if s.registry != nil {
		if _, ok := s.projects[p.projectID].workspace(p.workspaceID); !ok {
			s.mu.Unlock()
			return nil
		}
	}
	lock := s.scopeLocks[scope]
	if lock == nil {
		lock = new(scopeRefresh)
		s.scopeLocks[scope] = lock
	}
	s.mu.Unlock()
	lock.Lock()
	defer lock.Unlock()
	var directory os.FileInfo
	if !strict {
		var err error
		directory, err = os.Stat(p.workspace)
		if err != nil || !directory.IsDir() {
			return nil
		}
	}
	s.mu.Lock()
	if s.scopeLocks[scope] != lock {
		s.mu.Unlock()
		return nil
	}
	lock.changed, lock.gone = map[string]bool{}, map[string]bool{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		lock.changed, lock.gone = nil, nil
		s.mu.Unlock()
	}()
	list, err := p.list(ctx)
	if err != nil {
		s.syncWaiting(ctx, p, lock)
		return err
	}
	for _, item := range list {
		if p.sessionDirectory(object(item)) == "" {
			return fmt.Errorf("native session list is missing a workspace")
		}
	}
	asked := time.Now().UnixMilli()
	active, err := p.activity(ctx)
	if err != nil {
		s.syncWaiting(ctx, p, lock)
		return err
	}
	requests, requestsErr := p.attentionRequests(ctx)
	generation := s.projectScope.current()
	var running []string
	for _, v := range list {
		m := object(v)
		if id := str(m["id"]); executing(active[id]) && p.sessionDirectory(m) == p.workspace {
			running = append(running, id)
		}
	}
	s.mu.Lock()
	shown := slices.DeleteFunc(slices.Clone(running), func(id string) bool { return !s.importAllows(p.workspaceID, p.ID, id) })
	s.placeGlobalRequests(p, requests, shown, len(running)-len(shown))
	s.mu.Unlock()
	open := requests
	if !strict {
		asking := s.lateSessions(ctx, p, requests, list)
		askers := s.classifyAttention(ctx, p, requests, asking)
		open = s.answerForUser(ctx, p, lock, requests, askers, asking, generation)
	}
	pending, known := attentionCounts(open), requestsErr == nil
	if !strict && errors.Is(requestsErr, errAttentionItems) {
		known = true // the others can be answered
		if !lock.odd {
			s.note("warn", "attention.unreadable", diagEvent{Provider: p.ID, Message: "Provider가 보낸 요청 중 읽을 수 없는 것이 있어 표시하지 못했습니다."})
		}
	}
	lock.odd = requestsErr != nil
	if strict {
		if !known {
			return fmt.Errorf("%s 대기 요청을 확인할 수 없습니다", p.ID)
		}
		// The active list can span projects; native session lists can be paginated.
		// Resolve any active/pending ID missing from the list before unregistering.
		indexed := map[string]bool{}
		for _, v := range list {
			indexed[str(object(v)["id"])] = true
		}
		work := map[string]bool{}
		for id, status := range active {
			if executing(status) {
				work[id] = true
			}
		}
		for id := range pending {
			if id == globalSession {
				return errors.New("어느 세션의 것인지 알 수 없는 입력 요청이 남아 있습니다.")
			}
			work[id] = true
		}
		for id := range work {
			if indexed[id] {
				continue
			}
			v, err := p.call(ctx, "GET", p.sessionPath(id), nil)
			if err != nil {
				return fmt.Errorf("진행 중인 세션 %s 확인 필요: %w", id, err)
			}
			m := object(p.unwrap(v))
			if str(m["id"]) != id || p.sessionDirectory(m) == "" {
				return fmt.Errorf("진행 중인 세션 %s의 작업 경로 확인 필요", id)
			}
			list = append(list, m)
		}
		s.classifyAttention(ctx, p, requests, list)
	}
	// An empty Native list for a path that moved while the request was in
	// flight does not describe the registered workspace.
	if directory != nil {
		current, err := os.Stat(p.workspace)
		if err != nil || !os.SameFile(directory, current) {
			return nil
		}
	}
	s.mu.Lock()
	if s.scopeLocks[scope] != lock {
		s.mu.Unlock()
		return nil
	}
	if c := s.controls[p.ID]; c != nil {
		if current := s.providers[p.ID]; current == nil || current.epoch != p.epoch {
			s.mu.Unlock()
			return errors.New("Provider 실행 세대가 변경되었습니다.")
		}
		c.lastSeen = time.Now().UnixMilli()
	}
	if strict && len(lock.changed) != 0 {
		s.mu.Unlock()
		return fmt.Errorf("작업 상태가 변경되어 다시 확인해야 합니다")
	}
	seen, missed := map[string]bool{}, false
	for _, v := range list {
		m := object(v)
		if p.sessionDirectory(m) != p.workspace {
			continue
		}
		id := str(m["id"])
		key := p.ID + "~" + id
		if !s.importAllows(p.workspaceID, p.ID, id) {
			if strict && (executing(active[id]) || pending[id].Permissions+pending[id].Questions > 0) {
				s.mu.Unlock()
				return errors.New("연결하지 않은 Native 세션의 작업이 진행 중입니다.")
			}
			continue
		}
		seen[key] = true
		if lock.changed[id] {
			// What the stream told is newer. But only a list makes a session known,
			// and the stream can tell something during each of them: a subagent asks,
			// gets its answer and is done. So a new one is taken from this list, and
			// another is read at once.
			if s.sessions[key].Key != "" || lock.gone[id] {
				continue
			}
			missed = true
		}
		status := "idle"
		if out := str(m["outcome"]); out != "" {
			status = out
		}
		if observed := active[id]; observed != "" {
			status = observed
			if ended := s.endedAs(p, m, asked); ended != "" && !strict {
				status = ended
			}
		} else if record := s.executions[key]; record != nil && record.tracker.cut() {
			// Native's outcome is that of the last run it finished. The run
			// after it was cut with its Provider process and has none, so
			// the row would read as completed with its last answer missing.
			status = "interrupted"
		}
		a := pending[id]
		a.Known = known && !lock.changed[id]
		s.saveSession(p, key, m, status, &a)
	}
	for key, row := range s.sessions {
		if row.Provider == p.ID && row.Workspace == p.workspaceID && !seen[key] && !lock.changed[row.Native] {
			s.removeSession(key)
		}
	}
	staleReceipts, fresh := s.syncAttentionLocked(p, requests, known, lock.changed)
	s.mu.Unlock()
	s.reclassifyAfter(p, requests, generation)
	for _, msg := range fresh {
		s.push.post(msg)
	}
	// Clear settled attention receipts in SQLite synchronously outside State.mu.
	for _, key := range staleReceipts {
		_ = s.clearReceipt(p, key)
	}
	if missed {
		select {
		case p.refreshRequests <- p:
		default:
		}
	}
	return nil
}

// syncWaiting shows what the known sessions ask although the sessions could not
// be read: a run waits for the answer until then.
func (s *State) syncWaiting(ctx context.Context, p *Provider, lock *scopeRefresh) {
	requests, err := p.attentionRequests(ctx)
	if err != nil && !errors.Is(err, errAttentionItems) {
		return
	}
	generation := s.projectScope.current()
	s.mu.Lock()
	s.placeGlobalRequests(p, requests, nil, 1) // which sessions run is not known
	s.mu.Unlock()
	list := s.lateSessions(ctx, p, requests, nil)
	askers := s.classifyAttention(ctx, p, requests, list)
	open := s.answerForUser(ctx, p, lock, requests, askers, list, generation)
	s.mu.Lock()
	if current := s.providers[p.ID]; s.scopeLocks[p.ID+"~"+p.workspaceID] != lock || current == nil || current.epoch != p.epoch {
		s.mu.Unlock()
		return
	}
	counts := attentionCounts(open)
	for key, row := range s.sessions {
		if row.Provider != p.ID || row.Workspace != p.workspaceID || lock.changed[row.Native] {
			continue
		}
		next := row
		next.Attention = counts[row.Native]
		next.Attention.Known = true
		if next != row {
			s.sessions[key] = next
			s.emit("", "session", next)
			if !row.Attention.Known {
				s.notifyQueue()
			}
		}
	}
	stale, fresh := s.syncAttentionLocked(p, requests, true, lock.changed)
	s.mu.Unlock()
	s.reclassifyAfter(p, requests, generation)
	for _, msg := range fresh {
		s.push.post(msg)
	}
	for _, key := range stale {
		_ = s.clearReceipt(p, key)
	}
}

// removeSession forgets a session in memory. Most callers only stop showing a
// session that still exists in its Native (absent from a list, Project
// unregistered, provider removed), so the stored rows stay; a proven deletion
// calls purgeSession as well.
func (s *State) removeSession(key string) {
	s.detachSession(key)
	s.emit("", "remove", key)
}

// A storage switch unloads the row without telling browsers to delete
// their own unsent drafts and pending queue entries.
func (s *State) detachSession(key string) {
	for _, affected := range s.transfers.forget(key, "", "") {
		s.transferChangedLocked(affected)
	}
	s.progressGone(key)
	s.removeAttention(key)
	delete(s.executions, key)
	s.dirtyExecutions[key] = true
	s.timings.forgetSession(s.sessions[key].storedKey())
	delete(s.sessions, key)
	s.trust.place(key, "")
	delete(s.live, key)
	delete(s.liveReasoning, key)
	delete(s.liveGap, key)
	delete(s.submitting, key)
	delete(s.submitTurns, key)
	delete(s.pushArmed, key)
	s.projectScope.forget(key)
}

type refreshBatch struct {
	scopes map[string]*Provider
	health bool
	resync bool
}
type refreshQueue struct {
	mu      sync.Mutex
	pending refreshBatch
	wake    chan struct{}
	// hung tells monitor that the process stopped answering; nil disables it.
	hung chan struct{}
	// heard is when the last event arrived from the process's stream, in
	// Unix nanoseconds: 0 before the first one.
	heard atomic.Int64
}

func (q *refreshQueue) add(scope *Provider, health, resync bool) {
	q.mu.Lock()
	if scope != nil {
		if q.pending.scopes == nil {
			q.pending.scopes = map[string]*Provider{}
		}
		q.pending.scopes[scope.workspaceID] = scope
	}
	q.pending.health = q.pending.health || health
	q.pending.resync = q.pending.resync || resync
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// Empty custom profiles can become usable after native initialization or login.
func (s *State) refreshCatalog(ctx context.Context, p *Provider) time.Duration {
	options, err := p.discoverChoices(ctx)
	s.mu.Lock()
	c := s.controls[p.ID]
	current := s.providers[p.ID] == p
	statusChanged := false
	if current && c != nil {
		statusChanged = c.catalogError != (err != nil)
		c.catalogError = err != nil
	}
	if err != nil {
		if statusChanged {
			s.emit("", "providers", s.providerViews())
		}
		s.mu.Unlock()
		return 5 * time.Second
	}
	old := p.choices()
	if current && (statusChanged || !slices.Equal(old.agents, options.agents) || !slices.Equal(old.listedAgents, options.listedAgents) || !maps.Equal(old.agentTexts, options.agentTexts) || !slices.Equal(old.models, options.models) || !maps.Equal(old.speeds, options.speeds) || !maps.EqualFunc(old.variants, options.variants, slices.Equal[[]string])) {
		p.catalog.Store(options)
		s.emit("", "providers", s.providerViews())
	}
	s.mu.Unlock()
	if len(options.models) == 0 || len(options.agents) == 0 {
		return 5 * time.Second
	}
	return time.Minute
}

// Healthy Native streams report activity immediately. Spread idle scopes over
// twelve five-second ticks, and refresh active or newly registered scopes now.
const idlePollTicks = 12

func (s *State) pollScopes(p *Provider, scopes map[string]*Provider, tick uint32) map[string]*Provider {
	s.mu.Lock()
	defer s.mu.Unlock()
	if scopes == nil {
		scopes = make(map[string]*Provider)
	}
	active := make(map[string]bool)
	for key, row := range s.sessions {
		if row.Provider == p.ID && (executing(row.Status) || s.submitting[key] || !row.Attention.Known || row.Attention.Permissions+row.Attention.Questions > 0) {
			active[row.Workspace] = true
		}
	}
	for _, project := range s.projects {
		for _, ws := range project.Workspaces {
			if active[ws.ID] || s.scopeLocks[p.ID+"~"+ws.ID] == nil || crc32.ChecksumIEEE([]byte(ws.ID))%idlePollTicks == tick {
				scopes[ws.ID] = p.inWorkspace(project.ID, ws)
			}
		}
	}
	return scopes
}

func (s *State) refreshNative(ctx context.Context, p *Provider, queue *refreshQueue) {
	var nextDiscovery time.Time
	var tick uint32
	// Once per Native process, after its sessions are known.
	receiptsSwept := false
	// Browsers take "resync" as "the state is canonical again" and refetch.
	// A resync whose reconcile failed is owed instead of announced: it is
	// tried again on later health ticks, further apart each time. When it
	// keeps failing (one workspace that Native cannot list is enough), it is
	// announced after resyncRetries tries, so that the rest of the state is
	// not held back by the part that cannot be read.
	owed := 0
	var retryAt time.Time
	// A hang is told apart from a slow answer by both a run of failed
	// checks and the time since the process last answered a check or sent
	// an event (see providerHangAfter).
	failed, answered := 0, time.Now()
	var stalls providerStalls
	// Each batch is a step of the Daemon's work (see workWatch); waiting
	// for the next one is not.
	var step *workStep
	defer func() { step.done() }()
	for {
		step.done()
		select {
		case <-ctx.Done():
			return
		case <-queue.wake:
		}
		step = s.work.begin("provider "+p.ID+" refresh", providerRefreshLimit)
		queue.mu.Lock()
		batch := queue.pending
		queue.pending = refreshBatch{}
		queue.mu.Unlock()
		online := true
		s.mu.Lock()
		healthBefore := s.health[p.ID]
		s.mu.Unlock()
		if batch.health {
			check, done := context.WithTimeout(ctx, providerHealthTimeout)
			_, err := p.health(check)
			done()
			if ctx.Err() != nil {
				return
			}
			online = err == nil
			s.setHealth(p, func(h *Health) { h.API = online; h.Process = true })
			if online {
				failed, answered = 0, time.Now()
				stalls = providerStalls{}
			} else {
				failed++
				if queue.hung != nil && failed >= providerHangChecks {
					heard := queue.heard.Load()
					silent := time.Since(answered)
					if heard != 0 {
						silent = min(silent, time.Since(time.Unix(0, heard)))
					}
					after := providerHangAfter
					if after < providerHangBusyAfter && silent >= after && s.responding(p) {
						after = stalls.busyLimit(heard, silent, readHostStalls)
					}
					// A new event may have arrived while we checked the host or
					// waited for the Provider and State locks.
					if silent >= after && s.settledRunning(p) && queue.heard.Load() == heard {
						log.Printf("provider %s: no answer for %s, ending the process", p.ID, silent.Round(time.Second))
						queue.hung <- struct{}{}
						return
					}
				}
			}
		}
		if batch.resync || batch.health && online {
			if p.NativeConfig != "" && (batch.resync || time.Now().After(nextDiscovery)) {
				nextDiscovery = time.Now().Add(s.refreshCatalog(ctx, p))
			}
		}
		retry := owed > 0 && batch.health && online && !time.Now().Before(retryAt)
		resync := batch.resync || retry
		if resync || batch.health && online && (!healthBefore.Stream || !healthBefore.API) {
			connection := s.reconcileConnection(p)
			err := s.reconcile(ctx, p, step)
			if ctx.Err() != nil {
				return
			}
			if err == nil {
				s.markReconciled(p, connection)
			}
			announce := false
			switch {
			case err == nil && (resync || owed > 0):
				// A reconcile for another reason settles what is owed too.
				owed, announce = 0, true
				if resync {
					s.nativeEventTest.reconciled(p)
				}
			case !resync:
			case owed >= resyncRetries:
				log.Printf("provider %s: state announced as resynced although part of it could not be read: %v", p.ID, err)
				s.note("warn", "provider.resync", diagEvent{Provider: p.ID, Message: "이벤트 연결이 끊긴 뒤 상태를 다시 읽었지만 일부를 읽지 못했습니다."})
				owed, announce = 0, true
			default:
				retryAt = time.Now().Add(s.resyncRetryDelay << owed)
				owed++
			}
			if batch.resync || announce {
				// Execution recovery reads histories and retries on its
				// own, so it starts even if the reconcile failed.
				s.mu.Lock()
				s.queueExecutionRecovery(p)
				if announce {
					s.emit("", "resync", nil)
				}
				s.mu.Unlock()
			}
			if !receiptsSwept && (err == nil || announce) {
				receiptsSwept = true
				go s.settleStaleReceipts(p)
			}
		} else {
			if batch.health && online {
				batch.scopes = s.pollScopes(p, batch.scopes, tick)
				tick = (tick + 1) % idlePollTicks
			}
			for _, scope := range batch.scopes {
				s.reconcileProject(ctx, scope)
				step.moved()
			}
		}
	}
}

// How often a failed resync is tried again before it is announced anyway.
const resyncRetries = 3

// streamConnected counts a new event stream connection of the current process.
func (s *State) streamConnected(p *Provider) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.controls[p.ID]; c != nil && s.providers[p.ID] == p {
		c.streams++
		c.streamed, c.connected = p, time.Now().UnixMilli()
	}
}

// reconcileConnection is the stream connection a reconcile starting now
// reads under, or 0 when the stream is down: what Native did before the
// stream came back could be missing from that read.
func (s *State) reconcileConnection(p *Provider) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.controls[p.ID]; c != nil && s.providers[p.ID] == p && s.health[p.ID].Stream {
		return c.streams
	}
	return 0
}

// markReconciled records a reconcile that read every workspace without error,
// when the stream it began under is still the current one.
func (s *State) markReconciled(p *Provider, connection uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.controls[p.ID]; c != nil && connection != 0 && s.providers[p.ID] == p && c.streams == connection {
		c.reconciled = connection
	}
}

// reconciledLocked reports that the Provider's state is Native's: it runs,
// answers, streams, and was reconciled since its stream last connected (so
// also since it or the Daemon started). The caller holds s.mu.
func (s *State) reconciledLocked(id string) bool {
	c, p, h := s.controls[id], s.providers[id], s.health[id]
	return c != nil && p != nil && c.streamed == p && c.lifecycle == "running" && h.Process && h.API && h.Stream &&
		c.streams != 0 && c.reconciled == c.streams
}

// knownIdle reports which of the sessions the Daemon knows to have no run in
// flight, for the exporter (telemetry.idle). Anything it cannot vouch for is
// left out: a Provider not running, unhealthy or not reconciled yet, a
// session running, sending, or with requests pending or not known, and one
// whose usage the ledger still owes a read.
//
// A session that is not in the state (deleted, its Project unregistered or
// its Provider removed) runs nothing the Daemon will see, which is known once
// its Provider is no longer configured or is reconciled without it: the
// Daemon then follows every session of the Provider's registered Workspaces
// (a Project is not unregistered while one of its sessions runs). Until then
// it may still be listed. Takes s.mu, then the ledger's lock.
func (s *State) knownIdle(keys []string) map[string]bool {
	idle := map[string]bool{}
	s.mu.Lock()
	sending := map[string]bool{}
	for _, d := range s.dispatches {
		sending[d.session] = true
	}
	for _, stored := range keys {
		key, active := s.activeKey(stored)
		if !active {
			continue
		}
		provider, _, ok := splitSessionKey(key)
		if !ok {
			continue
		}
		row, found := s.sessions[key]
		if !found {
			if _, configured := s.controls[provider]; (!configured || s.reconciledLocked(provider)) && !s.submitting[key] && !sending[key] {
				idle[stored] = true
			}
			continue
		}
		if !s.reconciledLocked(provider) || executing(row.Status) || s.submitting[key] || sending[key] ||
			!row.Attention.Known || row.Attention.Permissions+row.Attention.Questions > 0 || row.Compaction.State == "running" {
			continue
		}
		idle[stored] = true
	}
	s.mu.Unlock()
	for key := range idle {
		if !s.usage.caughtUp(key) {
			delete(idle, key)
		}
	}
	return idle
}

// monitor follows one Native process until it exits or ctx ends. It reports
// hung when the process is still there but stopped answering, so the caller
// ends it.
func (s *State) monitor(ctx context.Context, p *Provider) (hung bool) {
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() { cancel(); workers.Wait() }()
	queue := &refreshQueue{wake: make(chan struct{}, 1), hung: make(chan struct{}, 1)}
	workers.Go(func() { s.refreshNative(ctx, p, queue) })
	if p.recovery != nil {
		workers.Go(func() { s.recoverExecutions(ctx, p) })
	}
	ch := make(chan obj, 256)
	// With the test model, the harness can replay an event into this loop.
	defer nativeFaults.Load().follow(p.ID, func(e obj) bool {
		select {
		case ch <- e:
			return true
		case <-ctx.Done():
			return false
		}
	})()
	workers.Go(func() {
		for ctx.Err() == nil {
			s.nativeEventTest.subscribe(ctx, p, func() {
				// Counted before the stream shows healthy, so that a
				// reconcile begun on an earlier connection does not count.
				s.streamConnected(p)
				s.setHealth(p, func(h *Health) { h.Stream = true })
				queue.add(nil, false, true)
			}, func(e obj) {
				now := time.Now()
				queue.heard.Store(now.UnixNano())
				s.eventCounts.note(p.ID, e, now)
				nativeFaults.Load().sample(p.ID, e)
				select {
				case ch <- e:
				case <-ctx.Done():
				}
			}, func() { s.eventCounts.noteUnparsable(p.ID) })
			s.setHealth(p, func(h *Health) { h.Stream = false })
			select {
			case <-p.exited:
				return
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	})
	tick := time.NewTicker(providerHealthEvery)
	defer tick.Stop()
	seen := map[string]bool{}
	var ids []string
	for {
		select {
		case <-ctx.Done():
			return false
		case <-p.exited:
			s.setHealth(p, func(h *Health) { *h = Health{} })
			return false
		case <-queue.hung:
			return true
		case scope := <-p.refreshRequests:
			queue.add(scope, false, false)
		case <-tick.C:
			queue.add(nil, true, false)
		case e := <-ch:
			eventID := str(e["id"])
			if eventID != "" {
				if seen[eventID] {
					continue
				}
				seen[eventID] = true
				ids = append(ids, eventID)
				if len(ids) > 512 {
					delete(seen, ids[0])
					ids = ids[1:]
				}
			}
			switch str(e["type"]) {
			case "model.updated", "agent.updated", "provider.updated", "credential.updated", "credential.switched":
				if p.NativeConfig != "" {
					queue.add(nil, false, true)
				}
			}
			// The health ticks above are taken here too: an event that is
			// never done with stops them, and the refresh loop then waits.
			step := s.work.begin("provider "+p.ID+" events", providerEventLimit)
			scope := s.nativeEvent(ctx, p, e)
			step.done()
			if scope != nil {
				queue.add(scope, false, false)
			}
		}
	}
}
func (s *State) nativeEvent(ctx context.Context, p *Provider, e obj) *Provider {
	typ := str(e["type"])
	data := object(e["data"])
	id := str(data["sessionID"])
	for _, field := range []string{"info", "part", "session", "form", "request"} {
		if id == "" {
			id = str(object(data[field])["sessionID"])
		}
	}
	lifecycle := typ == "session.created" || typ == "session.deleted" || typ == "session.renamed" || typ == "session.agent.selected" || typ == "session.model.selected"
	// A question the agent asks arrives as a form (form.*); the question.*
	// events of OpenCode 1.x are declared by no pinned schema.
	attention := strings.HasPrefix(typ, "permission.") || strings.HasPrefix(typ, "form.")
	if id == "" && typ == "experimental.job.updated" {
		id = str(object(data["info"])["sessionID"])
	}
	if lifecycle && id == "" {
		id = str(object(data["info"])["id"])
	}
	switch typ {
	case "mcp.status.changed", "mcp.resources.changed":
		s.mcpChanged(p, str(data["server"]))
		return nil
	case "session.permissions":
		s.projectScopeEvent(p, id, rows(data["permissions"]))
		return nil
	case "permission.replied":
		// Another client may have answered "always" (boundary_saved.go).
		if p.boundary {
			s.savedGrants.queue(p.ID)
		}
	case "shell.exited":
		s.mu.Lock()
		if current := s.providers[p.ID]; current == nil || current.epoch == p.epoch {
			s.stopShellFollows(p.ID, "", str(data["id"]))
		}
		s.mu.Unlock()
		return nil
	}
	if id == "" {
		return nil
	}
	key := p.ID + "~" + id
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.sessions[key]
	if current := s.providers[p.ID]; current != nil && current.epoch != p.epoch {
		return nil
	}
	if ok && (typ == "session.asset.added" || typ == "session.asset.updated" || typ == "session.asset.removed") {
		s.emit(key, "session-asset", obj{"key": key, "type": typ, "data": data})
		return nil
	}
	if ok {
		s.observeExecutionEvent(p, row, typ, data, e)
		if s.observeProgressEvent(ctx, p, row, typ, data, e) {
			defer s.showProgress(key)
		}
	}
	if lifecycle || attention {
		mark := s.markNativeChange
		if typ == "session.deleted" {
			mark = s.markNativeGone
		}
		scope := s.eventScope(p, e, data, row)
		if scope != nil {
			mark(p.ID, scope.workspaceID, id)
		}
		if !ok {
			return scope
		}
		mark(p.ID, row.Workspace, id)
		if typ == "session.deleted" {
			s.removeSession(key)
			s.purgeDeletedSession(ctx, p, row)
			return nil
		}
		next := row
		if attention {
			next.Attention.Known = false
		}
		info := object(data["info"])
		selection := info
		if typ == "session.agent.selected" || typ == "session.model.selected" {
			selection = data
		}
		if agent := str(selection["agent"]); agent != "" {
			next.Agent = agent
		}
		if model := nativeModel(selection); model != "" {
			next.Model = model
		}
		title := str(data["title"])
		if title == "" {
			title = str(info["title"])
		}
		if title != "" {
			next.Title = title
		}
		if updated, ok := object(info["time"])["updated"].(float64); ok {
			next.Updated = s.ownWrites.shown(row.storedKey(), int64(updated))
		}
		if next != row {
			s.sessions[key] = next
			s.emit("", "session", next)
		}
		// A session already indexed in this workspace received its metadata inline.
		if lifecycle && scope != nil && scope.workspaceID == row.Workspace {
			return nil
		}
		return scope
	}
	if !ok || agentSignal(typ) {
		return nil
	}
	if p.nativeFeaturesVerified() {
		row = s.sessionActivity(row, typ, data, e)
	}
	eventAt := eventTimestampMs(e, time.Now().UnixMilli())
	shellCallDone := false
	started := ""
	switch typ {
	case "session.step.started":
		if mid := eventMessageID(data); mid != "" {
			at := eventAt
			// An adapter hears of an answer with its first word, and says since
			// when the agent has been at it.
			if asked, ok := data["asked"].(float64); ok && asked > 0 {
				at = min(at, int64(asked))
			}
			s.timings.noteStepStarted(row.storedKey(), mid, at)
		}
	case "session.tool.input.started":
		s.noteToolName(key, data)
		if mid := eventMessageID(data); mid != "" {
			s.timings.noteDelta(row.storedKey(), mid, eventAt, false, s.liveGap[key])
		}
	case "session.reasoning.started":
		if mid := eventMessageID(data); mid != "" {
			s.timings.noteDelta(row.storedKey(), mid, eventAt, false, s.liveGap[key])
		}
	case "session.tool.called":
		if mid, cid := eventMessageID(data), str(data["id"]); mid != "" && cid != "" {
			s.timings.noteToolStart(row.storedKey(), mid, cid, eventAt)
		}
	case "session.tool.progress":
		if p.nativeFeaturesVerified() {
			s.startShellFollow(ctx, p, row, data, e)
		}
	case "session.tool.success", "session.tool.failed":
		// The call's result does not name it; its start did.
		started = s.toolNames[toolNameID(key, str(data["id"]))]
		if mid, cid := eventMessageID(data), str(data["id"]); mid != "" && cid != "" {
			s.timings.noteToolEnd(row.storedKey(), mid, cid, eventAt)
		}
		shellCallDone = s.finishShellCall(p.ID, key, typ, data)
	case "session.execution.succeeded", "session.execution.failed", "session.execution.interrupted":
		s.stopShellFollows(p.ID, key, "")
		s.forgetToolNames(key, "")
	}
	if typ == "session.reasoning.delta" {
		mid := str(data["assistantMessageID"])
		if mid == "" {
			mid = str(data["messageID"])
		}
		if mid != "" {
			s.appendLiveReasoningAt(key, mid, str(data["delta"]), eventAt)
		}
		return nil
	}
	// A followed shell call's result was sent with its name and command.
	if !shellCallDone && typ == "session.tool.failed" {
		s.emitToolUpdate(key, data, started)
	}
	if typ == "session.text.delta" {
		mid := str(data["assistantMessageID"])
		if mid == "" {
			return nil
		}
		s.appendLiveTextAt(key, mid, str(data["delta"]), eventAt)
		return nil
	}
	status := ""
	switch typ {
	case "session.execution.started":
		status = "running"
		// This run began on the connected stream; its text is whole.
		delete(s.liveGap, key)
		s.timings.noteRunStarted(row.storedKey(), eventAt)
		s.pushArmed[key] = p.epoch
	case "session.execution.succeeded":
		status = "succeeded"
	case "session.execution.failed":
		status = "failed"
	case "session.execution.interrupted":
		status = "interrupted"
		delete(s.pushArmed, key)
	case "session.status":
		status = str(object(data["status"])["type"])
	}
	if status != "" {
		s.markNativeChange(p.ID, row.Workspace, id)
		delete(s.submitting, key)
	}
	if status == "idle" || status == "succeeded" || status == "interrupted" || status == "failed" {
		delete(s.live, key)
		delete(s.liveReasoning, key)
		delete(s.liveGap, key)
		s.notifyQueue()
	}
	if status != "" && status != row.Status {
		if status == "failed" {
			name, code := nativeFailureKind(data)
			message := "세션 실행이 실패했습니다."
			switch {
			case name != "" && code != 0:
				message = fmt.Sprintf("세션 실행이 실패했습니다 (%s, HTTP %d).", name, code)
			case name != "":
				message = fmt.Sprintf("세션 실행이 실패했습니다 (%s).", name)
			}
			s.note("warn", "session.failed", diagEvent{Provider: p.ID, Session: key, Status: code, Message: message})
		}
		if executing(row.Status) && !executing(status) {
			s.usage.markDirty(p.storedKey(key))
		}
		row.Status = status
		// The mark of a run cut with its Provider belongs to the status a
		// list read gave the row; the stream has now said something newer.
		row.Cut = false
		s.sessions[key] = row
		s.emit("", "session", row)
		s.observeChild(p, row, "sse."+typ, time.Now().UnixMilli())
	} else if status != "" {
		// The status stays, but a prompt that was being sent no longer is.
		s.a2aObserveLocked(key, time.Now().UnixMilli())
	}
	// Send only selected session detail notices; canonical history comes from native REST.
	if strings.HasPrefix(typ, "message.") || strings.HasPrefix(typ, "session.") {
		notice := obj{"key": key}
		if mid := eventMessageID(data); mid != "" {
			notice["messageID"] = mid
		}
		s.emit(key, "detail", notice)
	}
	return nil
}

// eventMessageID is the Native message a session event is about.
func eventMessageID(data obj) string {
	for _, value := range []any{data["assistantMessageID"], data["messageID"], object(data["part"])["messageID"]} {
		if id := str(value); id != "" {
			return id
		}
	}
	return ""
}
func (s *State) eventScope(p *Provider, event, data obj, row Session) *Provider {
	directory := str(object(event["location"])["directory"])
	if directory == "" {
		directory = p.sessionDirectory(object(data["info"]))
	}
	if ws, ok := s.projects[row.Project].workspace(row.Workspace); ok && (directory == "" || directory == ws.Directory) {
		return p.inWorkspace(row.Project, ws)
	}
	if directory != "" {
		for _, project := range s.projects {
			for _, ws := range project.Workspaces {
				if ws.Directory == directory {
					return p.inWorkspace(project.ID, ws)
				}
			}
		}
	}
	return nil
}

type scopedText struct {
	Message
	Key           string `json:"key"`
	ProviderEpoch string `json:"providerEpoch"`
}

// sseHeartbeat paces the stream heartbeat event (a variable for tests).
var sseHeartbeat = 12 * time.Second

func (s *State) events(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	key := query.Get("session")
	detailOnly := query.Get("detailOnly") == "1"
	multi := query.Get("multiplex") == "1"
	deltas := query.Get("textDelta") == "1"
	selected := map[string]bool{}
	if multi {
		for _, id := range query["session"] {
			if id != "" {
				selected[id] = true
			}
		}
		if len(selected) > 2 || detailOnly {
			http.Error(w, "표시할 세션을 최대 두 개 선택하세요.", 400)
			return
		}
	}
	detailEpoch := ""
	if detailOnly {
		s.mu.Lock()
		row, ok := s.sessions[key]
		if p := s.providers[row.Provider]; p != nil {
			detailEpoch = p.epoch
		}
		s.mu.Unlock()
		if want := r.URL.Query().Get("epoch"); want != "" && want != detailEpoch {
			http.Error(w, "Provider 세대가 변경되었습니다.", http.StatusConflict)
			return
		}
		if key == "" || !ok {
			http.NotFound(w, r)
			return
		}
	}
	cursor := r.Header.Get("Last-Event-ID")
	if cursor == "" {
		cursor = r.URL.Query().Get("after")
	}
	var epoch string
	var seq uint64
	if cut := strings.IndexByte(cursor, ':'); cut >= 0 {
		epoch = cursor[:cut]
		fmt.Sscan(cursor[cut+1:], &seq)
	}
	clientID := query.Get("clientId")
	if len(clientID) > 128 {
		clientID = ""
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	writer := http.NewResponseController(w)
	send := func(n uint64, kind string, b []byte) error {
		_, err := fmt.Fprintf(w, "id: %s:%d\nevent: %s\ndata: %s\n\n", s.generation, n, kind, b)
		return err
	}

	client := newSSEClient(clientID, detailOnly, key, detailEpoch, multi, deltas, selected)
	if s.broker != nil {
		s.broker.subscribe(client)
		defer s.broker.unsubscribe(client)
	}

	// Capture initial snapshot or replay window under s.mu, then marshal OUTSIDE s.mu.
	captureState := func(wantSeq uint64, wantEpoch string, isFirst bool) (rev uint64, reset bool, resetKind string, snapObj any, pending []wireEvent, liveMsgs []scopedText, closed bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if detailOnly {
			row, ok := s.sessions[key]
			p := s.providers[row.Provider]
			if !ok || p == nil || p.epoch != detailEpoch {
				return 0, false, "", nil, nil, nil, true
			}
		}
		rev = s.revision
		reset = wantEpoch != s.generation || wantSeq > rev || wantSeq < s.replayFloor
		resetKind = "snapshot"
		if reset {
			if detailOnly {
				resetKind = "resync"
				snapObj = obj{"key": key, "revision": rev}
			} else {
				snapObj = s.snapshot()
			}
		} else {
			for _, event := range s.history {
				if event.Seq <= wantSeq {
					continue
				}
				currentEpoch := ""
				if event.Key != "" {
					if row, ok := s.sessions[event.Key]; ok {
						if provider := s.providers[row.Provider]; provider != nil {
							currentEpoch = provider.epoch
						}
					}
				}
				if client.accepts(event, currentEpoch) {
					pending = append(pending, event.forClient(deltas))
				}
			}
		}
		if multi && (isFirst || reset) {
			client.mu.RLock()
			for id := range client.selected {
				msg, ok := s.live[id]
				row, exists := s.sessions[id]
				provider := s.providers[row.Provider]
				if ok && exists && provider != nil && s.health[row.Provider].API {
					liveMsgs = append(liveMsgs, scopedText{msg.message(), id, provider.epoch})
				}
			}
			client.mu.RUnlock()
		}
		return rev, reset, resetKind, snapObj, pending, liveMsgs, false
	}

	sendCaptured := func(isFirst bool) bool {
		rev, reset, resetKind, snapObj, pending, liveMsgs, closed := captureState(seq, epoch, isFirst)
		if closed {
			return false
		}
		_ = writer.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if reset {
			raw, _ := json.Marshal(snapObj)
			if send(rev, resetKind, raw) != nil {
				return false
			}
			epoch = s.generation
		} else {
			for _, e := range pending {
				if send(e.seq, e.kind, e.payload()) != nil {
					return false
				}
			}
		}
		for _, msg := range liveMsgs {
			raw, _ := json.Marshal(msg)
			if send(rev, "text", raw) != nil {
				return false
			}
		}
		seq = rev
		return writer.Flush() == nil
	}

	if !sendCaptured(true) {
		return
	}
	heartbeat := time.NewTicker(sseHeartbeat)
	defer heartbeat.Stop()

	for {
		if client.overflow.Swap(false) {
			// Drain queued events and resync cleanly from snapshot.
			for len(client.ch) > 0 {
				<-client.ch
			}
			epoch = ""
			if !sendCaptured(false) {
				return
			}
			continue
		}
		select {
		case <-r.Context().Done():
			return
		case <-client.wake:
			continue
		case ev := <-client.ch:
			if detailOnly {
				s.mu.Lock()
				row, ok := s.sessions[key]
				p := s.providers[row.Provider]
				valid := ok && p != nil && p.epoch == detailEpoch
				s.mu.Unlock()
				if !valid {
					return
				}
			}
			_ = writer.SetWriteDeadline(time.Now().Add(30 * time.Second))
			if ev.seq > seq || ev.kind == "text" {
				if send(ev.seq, ev.kind, ev.payload()) != nil {
					return
				}
				if ev.seq > seq {
					seq = ev.seq
				}
			}
			// Batch-drain any immediately ready events before flushing once.
			for drained := 0; drained < 64; drained++ {
				select {
				case next := <-client.ch:
					if next.seq > seq || next.kind == "text" {
						if send(next.seq, next.kind, next.payload()) != nil {
							return
						}
						if next.seq > seq {
							seq = next.seq
						}
					}
				default:
					drained = 64
				}
			}
			if writer.Flush() != nil {
				return
			}
		case <-heartbeat.C:
			if detailOnly {
				s.mu.Lock()
				row, ok := s.sessions[key]
				p := s.providers[row.Provider]
				valid := ok && p != nil && p.epoch == detailEpoch
				s.mu.Unlock()
				if !valid {
					return
				}
			}
			_ = writer.SetWriteDeadline(time.Now().Add(30 * time.Second))
			// A named event (no id) so browsers can observe liveness.
			if _, err := fmt.Fprint(w, "event: heartbeat\ndata: {}\n\n"); err != nil {
				return
			}
			if writer.Flush() != nil {
				return
			}
		}
	}
}
