package ade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
	"unicode/utf16"
)

const instanceRootEnv = "EZ_CODE_INSTANCE_ROOT"

func defaultInstanceRoot() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local/share/ez-code-dev"), nil
}

// instanceRoot resolves the instance root. Only an unset variable selects the
// default root: a relative value is an operator mistake, and falling back
// would point a test or a second instance at the operating one.
func instanceRoot() (string, error) {
	dir := os.Getenv(instanceRootEnv)
	if dir == "" {
		return defaultInstanceRoot()
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("%s 값 %q 은(는) 절대 경로가 아닙니다. 절대 경로로 지정하거나 변수를 해제하세요.", instanceRootEnv, dir)
	}
	return dir, nil
}

// Root returns the instance root. Every role validates it with
// prepareInstanceRoot or instanceRoot before doing any work, so the panic is
// only a backstop against silently using another root.
func Root() string {
	dir, err := instanceRoot()
	if err != nil {
		panic(err)
	}
	return dir
}

// resolveExistingPath resolves symlinks in the longest existing prefix of an
// absolute path, so two spellings of one location compare equal even before
// the location exists.
func resolveExistingPath(path string) string {
	path = filepath.Clean(path)
	rest := ""
	for current := path; ; {
		if real, err := filepath.EvalSymlinks(current); err == nil {
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return path
		}
		rest = filepath.Join(filepath.Base(current), rest)
		current = parent
	}
}

// isolatedInstanceRoot reports whether this process runs on a dedicated root
// rather than the default operating one. Operators are told to export the
// default path, so the variable being set proves nothing by itself.
func isolatedInstanceRoot() bool {
	if os.Getenv(instanceRootEnv) == "" {
		return false
	}
	root, err := instanceRoot()
	if err != nil {
		return false
	}
	standard, err := defaultInstanceRoot()
	if err != nil {
		return false
	}
	return resolveExistingPath(root) != resolveExistingPath(standard)
}

// prepareInstanceRoot validates the root and keeps it owner-only. The Daemon
// runs with the user's umask, so the directory mode is what keeps its sockets,
// databases and profiles private.
func prepareInstanceRoot() error {
	root, err := instanceRoot()
	if err != nil {
		return err
	}
	info, err := os.Stat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("인스턴스 경로 %s 이(가) 폴더가 아닙니다.", root)
	}
	if info.Mode().Perm() == 0o700 {
		return nil
	}
	return os.Chmod(root, 0o700)
}

// userUmaskEnv carries the mask the operator's shell had (octal) from a
// launcher that tightened its own mask before starting a role.
const userUmaskEnv = "EZ_CODE_USER_UMASK"

// userUmask picks the mask for the user's working trees: the launcher's value
// when it is a valid octal mask, otherwise the mask this process inherited.
// Owner bits are never masked, because the Daemon must be able to use the
// state it creates.
func userUmask(launcher string, observed int) int {
	mask := observed
	if launcher != "" && strings.Trim(launcher, "01234567") == "" {
		if value, err := strconv.ParseUint(launcher, 8, 16); err == nil && value <= 0o777 {
			mask = int(value)
		}
	}
	return mask & 0o077
}

// ApplyRoleUmask sets the process umask for a role, once, before it creates
// anything or starts a thread that could spawn a child.
//
// The Daemon runs with the user's umask. Every child inherits it (Provider
// processes, terminal shells, git and gh), and so do the files the Daemon
// writes into a Workspace; otherwise an agent's files, a checkout or a
// checkpoint restore would turn the user's 0644 files into 0600. What the
// Daemon creates in the instance root is owner-only by explicit mode instead,
// inside a root that prepareInstanceRoot keeps at 0700. The helpers of a
// terminal and of a registered command are started by that Daemon and keep the
// mask for their shell. The Gateway and the one-shot commands only create
// instance state and stay at 077.
func ApplyRoleUmask(role string) {
	observed := syscall.Umask(0o077)
	launcher := os.Getenv(userUmaskEnv)
	os.Unsetenv(userUmaskEnv)
	if role == "daemon" || role == "terminal-helper" || role == ptyHostArg || role == commandHelperArg {
		syscall.Umask(userUmask(launcher, observed))
	}
}

func socket() string { return filepath.Join(Root(), "daemon.sock") }
func writeJSON(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}
func input(w http.ResponseWriter, r *http.Request, v any) bool {
	return inputLimit(w, r, v, 64<<10)
}
func inputLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	if !decodeInput(w, r, v, limit) {
		http.Error(w, "요청 형식을 확인하세요.", 400)
		return false
	}
	return true
}

// decodeInput reads the one JSON value of a request and reports whether it is
// what v holds. The caller answers when it is not.
func decodeInput(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	return dec.Decode(v) == nil && dec.Decode(&struct{}{}) == io.EOF
}

// A pre-workspace client may reopen a project that was merged into its Git
// parent. Preserve its original working directory when no workspace is supplied.
func (s *State) resolveProjectRef(id, workspace string) (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.projects[id]; ok {
		return id, workspace
	}
	for _, project := range s.projects {
		for _, work := range project.Workspaces {
			if work.PreviousProject != "" && work.PreviousProject == id {
				if workspace == "" {
					workspace = work.ID
				}
				return project.ID, workspace
			}
		}
	}
	return id, workspace
}
func Daemon(parent context.Context) error {
	return daemonWithModel(parent, demoModel)
}

func daemonWithModel(parent context.Context, startModel func(context.Context, *atomic.Uint64, *modelBarrier) (string, error)) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if err := prepareInstanceRoot(); err != nil {
		return err
	}
	// The test model starts an unauthenticated loopback model. Refuse it before touching the lock or the socket of an operating
	// instance.
	testModel := os.Getenv("EZ_CODE_TEST_MODEL_CONTROL") == "1"
	if testModel && !isolatedInstanceRoot() {
		return errors.New("EZ_CODE_TEST_MODEL_CONTROL은 기본 경로가 아닌 전용 EZ_CODE_INSTANCE_ROOT 테스트 인스턴스에서만 사용할 수 있습니다. 운영 인스턴스에서는 이 변수를 해제하세요.")
	}
	if testModel {
		if err := applyTestHangBusyLimit(); err != nil {
			return err
		}
	}
	lock, err := os.OpenFile(filepath.Join(Root(), "daemon.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("daemon already running")
	}
	crashed := startCrashRecord()
	// Before anything is started: a Daemon that was killed may have left its
	// Providers running on the profiles this one is about to use.
	ctx = withNativeRecords(ctx, openNativeRecords(Root()))
	// And the folders of its Providers' tool sockets (surface_sockets.go).
	sockets := surfaceSocketTag(Root())
	sweepSurfaceSockets(surfaceSocketBase, sockets, time.Now())
	os.Remove(socket())
	l, err := net.Listen("unix", socket())
	if err != nil {
		return err
	}
	defer l.Close()
	if err = os.Chmod(socket(), 0600); err != nil {
		return err
	}
	s := newState()
	s.surfaces.socketTag = sockets
	s.surfaces.toolDir = filepath.Join(Root(), "agent-tools")
	s.lifetime = ctx
	s.startedAt = time.Now().UnixMilli()
	runningDaemon.Store(s)
	defer runningDaemon.CompareAndSwap(s, nil)
	if crashed {
		kind := "런타임 오류"
		if record, ok := readCrashRecord(filepath.Join(Root(), "daemon-crash.log.1"), "daemon"); ok {
			switch record.Kind {
			case "handler-panic":
				kind = "요청 처리 중 panic"
			case "lock-stall":
				kind = "상태 잠금 정체"
			}
		}
		s.note("error", "daemon.crashed", diagEvent{Message: "이전 Daemon이 비정상 종료됐습니다 (" + kind + "). 기록: daemon-crash.log.1"})
	}
	s.terminals.enableDetached(Root())
	defer s.terminals.shutdownForExit()
	// SQLite would create the registry 0644 under the user's umask.
	if err := preparePrivateSQLite(filepath.Join(Root(), "projects.sqlite")); err != nil {
		return err
	}
	registry, projects, demoDir, err := openDaemonRegistry(Root(), testModel)
	if err != nil {
		return err
	}
	defer registry.db.Close()
	s.registry = registry
	if err := s.loadReadOnlyReviews(); err != nil {
		return err
	}
	if err := s.loadArchives(); err != nil {
		return err
	}
	searchIdx, err := initMessageSearchIndex(registry.db)
	if err != nil {
		return err
	}
	s.searchIndex = searchIdx
	if s.usage, err = initUsageLedger(registry.db); err != nil {
		return err
	}
	if s.usage != nil {
		s.usage.ctx = ctx
	}
	if s.telemetry, err = openTelemetry(Root(), releaseVersion(), registry.db, s.note); err != nil {
		return err
	}
	s.usage.onSave = s.telemetry.poke
	// An open response stops holding its turn once the Daemon knows the
	// session has no run in flight.
	s.telemetry.idle = s.knownIdle
	if s.push, err = openPush(Root(), registry.db, s.note, testModel); err != nil {
		return err
	}
	s.usage.onUnreadable = func(stored string) {
		_, key := splitStoredKey(stored)
		s.note("warn", "usage.unreadable", diagEvent{Session: key, Message: fmt.Sprintf("세션의 사용량을 %d번 연속 읽지 못했습니다. 간격을 늘려 계속 다시 시도합니다.", usageUnreadableAfter)})
	}
	if ww, err := newWorkspaceWatcher(s); err == nil {
		s.watcher = ww
		defer ww.close()
	}
	admission, err := openReleaseAdmission(registry.db)
	if err != nil {
		return err
	}
	s.admission = admission
	admission.changed = func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.emit("", "update-mode", obj{})
	}
	s.terminals.adoptDetached(Root(), projects)
	admission.refused = s.store.writeRefused
	admission.unsaved = func(error) {
		s.note("warn", "store.unsaved", diagEvent{Message: "저장소에 기록하지 못한 채 멈춤 요청을 받았습니다."})
	}
	s.schedules = newScheduler(s, registry.db, admission)
	s.tasks = newTaskService(s, registry.db, admission)
	s.commands = newCommandService(s, registry.db, admission)
	s.pulls = newPullService(s, admission)
	// Beside the Providers, which end first: a command may take a moment too.
	defer s.commands.loop.Wait()
	for _, project := range projects {
		s.projects[project.ID] = project
	}
	s.projectsChanged()
	if err := s.recoverCheckpointRefs(ctx); err != nil {
		return err
	}
	if err := s.commands.recover(ctx); err != nil {
		return err
	}
	s.managedTrees.recoverReservations(ctx)
	if s.watcher != nil {
		s.watcher.sync(projects)
	}
	if err = s.initImports(); err != nil {
		return err
	}
	if err = s.loadScopeState(ctx); err != nil {
		return err
	}
	var barrier *modelBarrier
	var faults *nativeFaultControl
	var storeWrites *storeWriteTestControl
	if testModel {
		barrier = &modelBarrier{}
		storeWrites = &storeWriteTestControl{db: registry.db}
		if dedicatedNativeEventTestEnabled() {
			s.nativeEventTest = &nativeEventTestControl{providers: make(map[string]*nativeEventTestProbe)}
		}
		defer barrier.release()
		faults = &nativeFaultControl{}
		nativeFaults.Store(faults)
		defer nativeFaults.CompareAndSwap(faults, nil)
	}
	var model string
	if testModel {
		model, err = startModel(ctx, &s.requests, barrier)
		if err != nil {
			return err
		}
	}
	b, err := os.ReadFile(filepath.Join(Root(), "providers.json"))
	if err != nil {
		return err
	}
	var configs []Config
	if err = json.Unmarshal(b, &configs); err != nil {
		return err
	}
	if err := s.backupLegacyStores(ctx); err != nil {
		return err
	}
	s.keepCarriersNoting(configs)
	if err = s.initProviders(ctx, configs, demoDir, model); err != nil {
		return err
	}
	defer func() { cancel(); s.closeProviders() }()
	mux := http.NewServeMux()
	if s.nativeEventTest != nil {
		mux.HandleFunc("GET /ipc/test-model/native-events", s.nativeEventTestStatus)
		mux.HandleFunc("POST /ipc/test-model/native-events", s.nativeEventTestStatus)
	}
	if barrier != nil {
		mux.HandleFunc("POST /ipc/test-model/hold", func(w http.ResponseWriter, r *http.Request) { barrier.hold(); w.WriteHeader(204) })
		mux.HandleFunc("POST /ipc/test-model/release", func(w http.ResponseWriter, r *http.Request) { barrier.release(); w.WriteHeader(204) })
		mux.HandleFunc("POST /ipc/test-model/fail", barrier.failRoute)
		mux.HandleFunc("GET /ipc/test-model/fail", barrier.failRoute)
		mux.HandleFunc("DELETE /ipc/test-model/fail", barrier.failRoute)
		// A step of work that never ends, so the harness can see what the
		// supervisor does with a Daemon whose work stopped (see workWatch).
		mux.HandleFunc("POST /ipc/test-model/stall-work", func(w http.ResponseWriter, r *http.Request) {
			s.work.begin("test stall", time.Second)
			w.WriteHeader(204)
		})
		faults.routes(mux, func(id string) bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.providers[id] != nil
		})
	}
	mux.HandleFunc("POST /api/providers/{id}/{action}", s.providerAction(ctx, demoDir, model))
	s.providerCRUDRoutes(mux, ctx, demoDir, model)
	s.contextInspectorRoutes(mux)
	s.projectRoutes(mux, ctx)
	s.importRoutes(mux)
	mux.HandleFunc("DELETE /api/projects/{project}/workspaces/{workspace}", s.unregister)
	s.executionRoutes(mux)
	s.progressRoutes(mux)
	s.historyRoutes(mux)
	s.exportRoutes(mux)
	mux.HandleFunc("GET /ipc/update/admission", admission.status)
	mux.HandleFunc("POST /ipc/update/admission", admission.change)
	s.managedTrees.routes(mux)
	s.surfaces.routes(mux)
	s.insightRoutes(mux)
	s.usageRoutes(mux)
	s.pricingBudgetRoutes(mux)
	s.onboardingRoutes(mux)
	s.updaterRoutes(mux)
	s.diagnosticsRoutes(mux)
	s.storeRoutes(mux)
	s.sharedRoutes(mux)
	s.telemetry.routes(mux)
	s.push.routes(mux)
	s.schedules.routes(mux)
	s.tasks.routes(mux)
	s.commands.routes(mux)
	s.flowRoutes(mux)
	s.pulls.routes(mux)
	s.presetRoutes(mux)
	s.snippetRoutes(mux)
	s.a2a.version = releaseVersion()
	s.a2aRoutes(mux)
	s.terminalRoutes(mux)
	mux.HandleFunc("GET /ipc/update-readiness", s.updateReadiness)
	mux.HandleFunc("GET /ipc/update/drain", s.updateReadiness)
	mux.HandleFunc("POST /ipc/update/drain", admission.drainChange)
	s.fileRoutes(mux)
	s.gitRoutes(mux)
	s.checkpointRoutes(mux)
	s.githubRoutes(mux, publicGitHub())
	mux.HandleFunc("GET /api/search", s.search)
	s.attentionRoutes(mux, ctx)
	s.boundaryRoutes(mux)
	s.transferRoutes(mux)
	s.savedGrantRoutes(mux)
	s.savedAnswerRoutes(mux)
	mux.HandleFunc("DELETE /api/projects/{project}", s.unregister)
	mux.HandleFunc("GET /ipc/health", s.ipcHealth)
	mux.HandleFunc("GET /ipc/liveness", s.ipcLiveness)
	mux.HandleFunc("GET /ipc/native-contract", s.nativeContractStatus)
	mux.HandleFunc("GET /ipc", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, obj{"version": ipcVersion, "features": daemonFeatures, "epoch": s.generation, "pid": os.Getpid(), "modelRequests": s.requests.Load()})
	})
	mux.HandleFunc("POST /ipc/check", func(w http.ResponseWriter, r *http.Request) {
		if err := s.checkNative(ctx); err != nil {
			if errors.Is(err, errNoProvider) {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			nativeError(w, err)
			return
		}
		writeJSON(w, obj{"crud": true, "isolated": true})
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		snapshot := s.snapshot()
		s.mu.Unlock()
		writeJSON(w, snapshot)
	})
	mux.HandleFunc("GET /api/events", s.events)
	mux.HandleFunc("PUT /api/events/subscription", s.updateEventSubscription)
	mux.HandleFunc("POST /api/sessions", s.createSessionRoute(ctx))
	lookup := s.sessionLookup
	s.queueRoutes(mux, lookup)
	s.composerRoutes(mux, lookup)
	s.managementRoutes(mux, lookup)
	s.sessionControlRoutes(ctx, mux, lookup)
	mux.HandleFunc("GET /api/sessions/{key}", func(w http.ResponseWriter, r *http.Request) {
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		s.mu.Lock()
		cur := s.providers[p.ID]
		current := cur != nil && cur.epoch == p.epoch
		online := s.health[p.ID].API
		s.mu.Unlock()
		if !current {
			http.Error(w, "Provider 상태가 변경되었습니다.", http.StatusConflict)
			return
		}
		if !online {
			writeJSON(w, obj{"messages": []Message{}, "session": row, "offline": true})
			return
		}
		msgs, err := p.messages(r.Context(), row.Native)
		s.mu.Lock()
		cur = s.providers[p.ID]
		current = cur != nil && cur.epoch == p.epoch
		preview := s.live[row.Key]
		var live Message
		if preview != nil {
			live = preview.message()
		}
		rev := s.revision
		s.mu.Unlock()
		if !current {
			http.Error(w, "Provider 상태가 변경되었습니다.", http.StatusConflict)
			return
		}
		if err != nil {
			nativeError(w, err)
			return
		}
		if preview != nil {
			found := false
			for i, m := range msgs {
				if m.ID == live.ID {
					found = true
					if len(live.Text) > len(m.Text) && strings.HasPrefix(live.Text, m.Text) {
						msgs[i] = live
					}
					break
				}
			}
			if !found {
				msgs = append(msgs, live)
			}
		}
		writeJSON(w, obj{"messages": msgs, "session": row, "revision": rev})
	})
	mux.HandleFunc("POST /api/sessions/{key}/prompt-receipts/{id}/abandon", s.abandonPromptReceiptRoute(lookup))
	mux.HandleFunc("GET /api/sessions/{key}/prompt-receipts/{id}", s.promptReceiptRoute(lookup))
	mux.HandleFunc("GET /api/sessions/{key}/native-choices", s.nativeComposerCatalog)
	mux.HandleFunc("POST /api/sessions/{key}/prompt", s.promptRoute(ctx, lookup))
	s.stopRoutes(ctx, mux, lookup)
	s.background.Go(func() { s.drainQueue(ctx) })
	s.background.Go(func() { s.sweepProjectScope(ctx) })
	s.background.Go(func() { s.sweepSavedGrants(ctx) })
	s.background.Go(func() { s.backfillMessages(ctx) })
	s.background.Go(func() { s.backfillUsage(ctx) })
	s.background.Go(func() { s.telemetry.run(ctx) })
	s.background.Go(func() { s.push.run(ctx) })
	s.background.Go(func() { s.schedules.run(ctx) })
	s.background.Go(func() { s.schedules.watch(ctx) })
	s.background.Go(func() { s.tasks.run(ctx) })
	s.commands.run(ctx)
	s.background.Go(func() { s.pulls.run(ctx) })
	s.background.Go(func() { KeepRoleLogSmall(ctx, "daemon") })
	s.background.Go(func() { s.keepStore(ctx) })
	// A handler or goroutine stuck holding the state lock ends the Daemon
	// rather than leaving it answering only GET /ipc (see watchLock).
	watchdog := make(chan struct{})
	go func() { defer close(watchdog); watchLock(ctx, &s.mu.Mutex, "state lock") }()
	defer func() { cancel(); <-watchdog }()
	// Work stuck anywhere else is told by GET /ipc/liveness (see workWatch).
	workWatched := make(chan struct{})
	go func() { defer close(workWatched); s.watchWork(ctx) }()
	defer func() { cancel(); <-workWatched }()
	srv := &http.Server{Handler: storeWrites.outside(daemonHandler(admission, mux)), ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() { <-ctx.Done(); srv.Close() }()
	log.Print("daemon ready")
	// srv.Close does not wait for handlers; end any tool probe still running.
	defer killMCPProbes()
	err = srv.Serve(l)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// defaultSessionTitle is the title of a session opened without a first prompt.
const defaultSessionTitle = "새 세션"

// firstPromptHistoryLimit bounds the history read that decides whether a
// prompt is the first one of its session.
const firstPromptHistoryLimit = 20

// firstPromptTitle derives a session title from a prompt with the rule the web
// client applies when it creates a session together with its first prompt:
// the first 60 UTF-16 code units of the trimmed text. A surrogate pair is
// never split, and control characters such as line breaks become spaces so
// the result is a title the rename action itself accepts.
func firstPromptTitle(prompt string) string {
	var title strings.Builder
	units := 0
	for _, r := range strings.TrimSpace(prompt) {
		width := utf16.RuneLen(r)
		if width < 1 {
			width = 1
		}
		if units+width > 60 {
			break
		}
		units += width
		if unicode.IsControl(r) {
			r = ' '
		}
		title.WriteRune(r)
	}
	return strings.TrimSpace(title.String())
}

// awaitsFirstPromptTitle reports, before a prompt is dispatched, whether the
// session still has the default title and Native holds no user message for
// it. The title is the main signal; the short history read keeps a session
// the user deliberately left as "새 세션" from being renamed later on.
func (s *State) awaitsFirstPromptTitle(ctx context.Context, p *Provider, row Session, prompt string) bool {
	if row.Title != defaultSessionTitle || row.ReadOnlyReview || row.ParentNative != "" || !p.manageSessions || firstPromptTitle(prompt) == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	value, err := p.call(ctx, "GET", p.sessionPath(row.Native)+"/message?limit="+strconv.Itoa(firstPromptHistoryLimit)+"&order=desc", nil)
	if err != nil {
		return false
	}
	items, ok := p.unwrap(value).([]any)
	if !ok || len(items) >= firstPromptHistoryLimit {
		return false
	}
	for _, item := range items {
		if object(item)["type"] == "user" {
			return false
		}
	}
	return true
}

// nameSessionFromFirstPrompt renames a session after its first prompt was
// accepted, through the Native call the rename action uses. The caller holds
// the project's read lock, which the rename action takes exclusively, and the
// Native title is read again first, so a name the user chose is never
// replaced. A failure is only logged: the prompt has already been accepted.
func (s *State) nameSessionFromFirstPrompt(ctx context.Context, p *Provider, row Session, prompt string) {
	title := firstPromptTitle(prompt)
	if title == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	path := p.sessionPath(row.Native)
	read := func() (obj, error) {
		raw, err := p.call(ctx, "GET", path, nil)
		if err != nil {
			return nil, err
		}
		m := object(p.unwrap(raw))
		if str(m["id"]) != row.Native || p.sessionDirectory(m) != p.workspace {
			return nil, errors.New("Native session scope changed")
		}
		return m, nil
	}
	m, err := read()
	if err == nil && str(m["title"]) != defaultSessionTitle {
		return
	}
	if err == nil {
		if _, err = p.call(ctx, "PATCH", path, obj{"title": title}); err == nil {
			m, err = read()
		}
	}
	if err != nil {
		log.Printf("first prompt title: %v", err)
		return
	}
	s.save(p, m, "", nil)
}

// sessionLookup resolves the session a request names to its row and to its
// Provider scoped to the session's workspace. It answers 404 itself.
func (s *State) sessionLookup(w http.ResponseWriter, r *http.Request) (Session, *Provider) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.sessions[r.PathValue("key")]
	if !ok {
		http.NotFound(w, r)
		return row, nil
	}
	if !acceptSessionStore(w, r, row.StorageScope) {
		return row, nil
	}
	ws, ok := s.projects[row.Project].workspace(row.Workspace)
	if !ok {
		http.NotFound(w, r)
		return row, nil
	}
	prov := s.providers[row.Provider]
	if prov == nil || prov.storageScope != row.StorageScope {
		http.NotFound(w, r)
		return row, nil
	}
	scoped := prov.inWorkspace(row.Project, ws)
	// A session can be older than the question about its Project. What a
	// route would have the Provider do there is refused here with the
	// reason: a prompt that was taken first and refused at delivery would
	// leave a receipt nobody can settle. Reads go on; each is refused where
	// it would name the folder.
	if err := scoped.untrusted(); r.Method != http.MethodGet && err != nil {
		nativeError(w, err)
		return row, nil
	}
	return row, scoped
}

// sessionTitleBytes is how long the name of a session may be.
const sessionTitleBytes = 240

// sessionRequest is what POST /api/sessions accepts, and what a schedule
// asks for when it opens a session of its own.
type sessionRequest struct {
	RequestID                                                                string `json:"requestId,omitempty"`
	Provider, Title, Agent, Model, Variant, Project, Workspace, ReviewSource string
	ReviewSourceStore                                                        *string
	// The preset (presets.go) whose instructions the session gets.
	Preset string
	// Worktree asks for one that is made for this session, and Text is the
	// first prompt (see openAsked). Both need a RequestID.
	Worktree *newWorktree `json:",omitempty"`
	Text     string       `json:",omitempty"`
	role     *role
}

// sessionRequestLimit has room for the longest prompt that the queue takes,
// even when it takes two bytes for each of its own.
const sessionRequestLimit = 2*queueTextLimit + 16<<10

var errSessionStoreChanged = refuse(http.StatusConflict, scheduleNoticeMessages[goneStorage])

// requestError is a refusal with the status and the text a route answers
// with. An error that is not one came from Native (see nativeError).
type requestError struct {
	status  int
	message string
}

func (e *requestError) Error() string { return e.message }

func refuse(status int, message string) *requestError { return &requestError{status, message} }

// createSessionRoute is POST /api/sessions. ctx is the Daemon's lifetime.
func (s *State) createSessionRoute(ctx context.Context) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in sessionRequest
		if !inputLimit(w, r, &in, sessionRequestLimit) {
			return
		}
		owner, valid := requestedSessionStore(r)
		if !valid {
			refuseStoreChange(w)
			return
		}
		opened, err := s.openOnce(ctx, r.Context(), owner, in)
		if errors.Is(err, errSessionStoreChanged) {
			refuseStoreChange(w)
			return
		}
		var refusal *requestError
		if errors.As(err, &refusal) {
			http.Error(w, refusal.message, refusal.status)
			return
		}
		if err != nil {
			nativeError(w, err)
			return
		}
		created := obj{"key": opened.key, "workspace": opened.workspace, "queued": opened.queued, "readOnlyReview": opened.review}
		if owner != nil {
			created["storageScope"] = *owner
		}
		writeJSON(w, created)
	}
}

// prepareSession checks what a new session asks for and fills in the Project's
// defaults. Until release is called the Project stays registered and the
// Provider runs on.
func (s *State) prepareSession(owner *string, in *sessionRequest) (_ *Provider, _ Project, _ Workspace, release func(), err error) {
	var held []func()
	release = func() {
		for _, let := range slices.Backward(held) {
			let()
		}
	}
	fail := func(err error) (*Provider, Project, Workspace, func(), error) {
		release()
		return nil, Project{}, Workspace{}, nil, err
	}
	if strings.TrimSpace(in.Title) == "" {
		in.Title = defaultSessionTitle
	}
	if in.Project == "" {
		in.Project = "demo"
	}
	in.Project, in.Workspace = s.resolveProjectRef(in.Project, in.Workspace)
	lock := s.projectLock(in.Project)
	if lock == nil {
		return fail(refuse(400, "등록된 프로젝트를 선택하세요."))
	}
	lock.RLock()
	held = append(held, lock.RUnlocker())
	s.mu.Lock()
	project, ok := s.projects[in.Project]
	s.mu.Unlock()
	if !ok {
		return fail(refuse(400, "등록된 프로젝트를 선택하세요."))
	}
	if in.Provider == "" {
		in.Provider = project.DefaultProvider
	}
	defaults := in.Provider != "" && in.Provider == project.DefaultProvider
	if defaults {
		if in.Model == "" {
			in.Model = project.DefaultModel
		}
		if in.Agent == "" {
			in.Agent = project.DefaultAgent
		}
	}
	p, admitted, refusal := s.admitProvider(in.Provider)
	if refusal != nil {
		return fail(refusal)
	}
	held = append(held, admitted)
	if owner != nil && *owner != p.storageScope {
		return fail(errSessionStoreChanged)
	}
	if in.role, err = s.presetRole(s.lifetime, in.Preset); err != nil {
		return fail(err)
	}
	choices := p.choices()
	if !slices.Contains(choices.agents, in.Agent) || !slices.Contains(choices.models, in.Model) {
		return fail(refuse(400, "사용 가능한 모델과 Agent 모드를 다시 선택하세요."))
	}
	if in.Variant != "" && !slices.Contains(choices.variants[in.Model], in.Variant) {
		return fail(refuse(400, "선택한 모델에서 쓸 수 있는 Variant를 다시 선택하세요."))
	}
	if len(in.Title) > sessionTitleBytes {
		return fail(refuse(400, "세션 이름을 줄여 주세요."))
	}
	workspace, ok := project.workspace(in.Workspace)
	if !ok {
		return fail(refuse(400, "프로젝트에 속한 작업 경로를 선택하세요."))
	}
	if _, err := os.Stat(workspace.Directory); err != nil {
		return fail(refuse(409, "프로젝트 폴더를 찾을 수 없습니다."))
	}
	p = p.inWorkspace(project.ID, workspace)
	if err := p.untrusted(); err != nil {
		return fail(err)
	}
	return p, project, workspace, release, nil
}

// createSessionInStore opens a Native session in a registered workspace and returns
// its key, with the checks and the messages of POST /api/sessions. ctx is
// the Daemon's lifetime: the session and its review reservation outlive the
// request that asked for them. The project stays read-locked throughout, as
// for every other change in the project.
func (s *State) createSessionInStore(ctx context.Context, owner *string, in sessionRequest) (string, bool, error) {
	p, project, workspace, release, err := s.prepareSession(owner, &in)
	if err != nil {
		return "", false, err
	}
	defer release()
	reviewID := ""
	if in.ReviewSource != "" {
		s.mu.Lock()
		source, ok := s.sessions[in.ReviewSource]
		s.mu.Unlock()
		if !ok || source.Project != project.ID || source.Workspace != workspace.ID {
			return "", false, refuse(409, "원본 리뷰 세션의 작업 경로가 다릅니다.")
		}
		if in.ReviewSourceStore != nil && *in.ReviewSourceStore != source.StorageScope {
			return "", false, errSessionStoreChanged
		}
		if !p.supportsReadOnlyReview() {
			return "", false, refuse(409, errReadOnlyReview.Error())
		}
		if commonGitDirectory(workspace.Directory) == "" {
			return "", false, refuse(http.StatusConflict, "Git 리뷰를 시작할 Git 작업 경로를 선택하세요.")
		}
	}
	in.Project, in.Workspace = project.ID, workspace.ID
	claim, existing, err := s.claimOpening(ctx, p, in)
	if err != nil {
		return "", false, err
	}
	if existing != "" {
		return existing, in.ReviewSource != "", nil
	}
	if in.ReviewSource != "" {
		reviewID = "ses_" + token()[:26]
		if err := s.reserveReview(ctx, archiveKey{project.ID, workspace.ID, p.storedKey(p.ID + "~" + reviewID)}); err != nil {
			return "", false, refuse(503, "리뷰 권한을 기록할 수 없습니다.")
		}
	}
	var block []scopeRule
	if reviewID == "" {
		block = s.projectScopeCreate(p, project.ID)
	}
	m, err := p.createSession(ctx, in.Title, in.Agent, in.Model, reviewID, block)
	if errors.Is(err, errReadOnlyReview) {
		return "", false, refuse(409, err.Error())
	}
	if err != nil {
		if nativeStatus(err) != 0 {
			s.releaseOpening(ctx, claim.id, "")
		}
		return "", false, err
	}
	if str(m["id"]) == "" {
		return "", false, errors.New("missing native session id")
	}
	if str(m["agent"]) == "" {
		m["agent"] = in.Agent
	}
	if nativeModel(m) == "" {
		m["model"] = modelRef(in.Model, "")
	}
	if in.Variant != "" {
		// Native opens a session with the model's usual variant.
		if err = s.chooseVariant(ctx, p, workspace.ID, str(m["id"]), modelRef(in.Model, in.Variant)); err != nil {
			s.releaseOpening(ctx, claim.id, "")
			return "", false, err
		}
		m["model"] = modelRef(in.Model, in.Variant)
	}
	if err = s.giveRole(ctx, p.storedKey(p.ID+"~"+str(m["id"])), in.role); err != nil {
		return "", false, refuse(500, "Native 세션은 생성됐지만 역할 프리셋의 지침을 저장하지 못했습니다. 가져오기에서 세션을 선택하세요.")
	}
	if err = s.allowCreatedSession(workspace.ID, p.ID, str(m["id"])); err != nil {
		return "", false, refuse(500, "Native 세션은 생성됐지만 연결을 저장하지 못했습니다. 가져오기에서 세션을 선택하세요.")
	}
	s.save(p, m, "", nil)
	key := p.ID + "~" + str(m["id"])
	s.projectScopeCreated(p, key, m, block)
	if err := s.finishOpening(ctx, claim, p.storedKey(key)); err != nil {
		return "", false, err
	}
	return key, reviewID != "", nil
}

// chooseVariant sets the model of a session that Native has just opened in a
// workspace, and takes the session back when that fails: nobody knows of it yet.
func (s *State) chooseVariant(ctx context.Context, p *Provider, workspace, native string, model obj) error {
	key, path := p.ID+"~"+native, p.sessionPath(native)
	// It has no row to say where it is, and the gate lets no request pass
	// about a session whose folder it does not know (Provider.refusal).
	s.mu.Lock()
	s.trust.place(key, workspace)
	s.mu.Unlock()
	_, err := p.call(ctx, http.MethodPost, path+"/model", obj{"model": model})
	if err == nil {
		return nil
	}
	undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_, _ = p.call(undo, http.MethodDelete, path, nil)
	s.mu.Lock()
	if _, listed := s.sessions[key]; !listed {
		s.trust.place(key, "")
	}
	s.mu.Unlock()
	return err
}

// openDaemonRegistry opens the registry of an instance root. A fresh root
// lists no Project until one is registered, the test model's included. A
// test-model Daemon still starts its Native serve processes in
// test-workspaces/demo, which the harness creates (serveDir); an operating
// Daemon starts them in each profile's home (serveDir is empty).
func openDaemonRegistry(root string, testModel bool) (registry *projectRegistry, projects []Project, serveDir string, err error) {
	if testModel {
		serveDir = filepath.Join(root, "test-workspaces/demo")
	}
	registry, projects, err = openProjects(root, "")
	return registry, projects, serveDir, err
}

// promptRoute accepts a prompt for a session and hands it to Native.
func (s *State) promptRoute(ctx context.Context, lookup func(http.ResponseWriter, *http.Request) (Session, *Provider)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		projectID := s.sessions[r.PathValue("key")].Project
		s.mu.Unlock()
		lock := s.projectLock(projectID)
		if lock == nil {
			http.NotFound(w, r)
			return
		}
		lock.RLock()
		defer lock.RUnlock()
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		var in struct {
			Text, Epoch, Generation, RequestID, Project, Workspace string
			Queued                                                 bool
			// ClearDraft asks that the session's shared draft be emptied once
			// the prompt is taken (shared-state-v2): the composer sent it.
			ClearDraft  bool
			Attachments []promptAttachment
			Native      nativePromptOptions
		}
		if !inputLimit(w, r, &in, 16<<20) {
			return
		}
		if row.ReadOnlyReview && in.RequestID == "" {
			http.Error(w, "읽기 전용 리뷰는 전송 ID를 포함해야 합니다.", http.StatusBadRequest)
			return
		}
		structured := len(in.Native.References) > 0 || in.Native.Delivery != ""
		if structured && (in.RequestID == "" || in.Project == "" || in.Workspace == "" || in.Epoch == "" || in.Generation == "" || in.Queued) {
			http.Error(w, errNativeInput.Error(), 400)
			return
		}
		if problem := promptProblem(in.Text, len(in.Native.References), in.Attachments); problem != "" {
			http.Error(w, problem, http.StatusBadRequest)
			return
		}
		if len(in.Attachments) > 0 && in.RequestID == "" {
			http.Error(w, "첨부 파일을 보내려면 전송 ID가 필요합니다.", http.StatusBadRequest)
			return
		}
		current, release := s.admit(w, p.ID)
		if current == nil {
			return
		}
		defer release()
		if current.epoch != p.epoch || in.Epoch != "" && in.Epoch != current.epoch || in.Generation != "" && in.Generation != s.generation {
			http.Error(w, "Provider 상태가 변경되었습니다.", http.StatusConflict)
			return
		}
		if in.RequestID != "" && !validPromptID(in.RequestID) {
			http.Error(w, "전송 ID를 확인하세요.", 400)
			return
		}
		if strings.TrimSpace(in.Text) == "" && len(in.Attachments) == 0 {
			http.Error(w, "메시지를 입력하세요.", 400)
			return
		}
		// A prompt with a request ID is checked in submitNativePrompt,
		// before its receipt; one without is checked here, before the
		// session is marked as sending.
		if in.RequestID == "" {
			if err := s.ensureProjectScope(ctx, p, row, nil); err != nil {
				refuseWithCode(w, codeProjectScopeUnverified, errProjectScopeUnverified.Error(), http.StatusConflict)
				return
			}
		}
		if in.Native.Delivery != "steer" && s.commands.hold(row.Workspace) != nil {
			refuseWithCode(w, codeWorkspacePreparing, "작업 경로의 준비 명령이 끝나지 않아 보내지 않았습니다. 대기열에 넣거나 준비를 건너뛰세요.", http.StatusConflict)
			return
		}
		s.mu.Lock()
		row, ok := s.sessions[row.Key]
		if !ok {
			s.mu.Unlock()
			http.NotFound(w, r)
			return
		}
		if in.Queued && (executing(row.Status) || s.submitting[row.Key] || !row.Attention.Known || row.Attention.Permissions+row.Attention.Questions != 0) {
			s.mu.Unlock()
			http.Error(w, "세션 실행 상태가 바뀌었습니다.", http.StatusConflict)
			return
		}
		// The check and submitNativePrompt's reservation leave a run that
		// starts in between; that prompt lands as it always did.
		running := in.Native.Delivery != "steer" && executing(row.Status)
		if !sessionChoicesAvailable(p, row) {
			s.mu.Unlock()
			http.Error(w, "저장된 모델 또는 Agent 모드를 사용할 수 없습니다. 설정을 확인하거나 새 세션을 만드세요.", http.StatusConflict)
			return
		}
		if in.RequestID != "" {
			s.mu.Unlock()
			// Earlier receipt-aware clients supplied only the session key.
			// New clients also pin their visible owner during admission.
			explicitOwner := in.Project != "" || in.Workspace != ""
			if (explicitOwner && (in.Project != row.Project || in.Workspace != row.Workspace)) ||
				p.projectID != row.Project || p.workspaceID != row.Workspace {
				http.Error(w, "세션의 작업 경로가 변경되었습니다. 원래 대화를 확인하세요.", http.StatusConflict)
				return
			}
			// A repeat of a prompt that already has a receipt is answered
			// from it: the run in the way may be that prompt's own.
			if running && !s.promptSeen(ctx, p, row, in.RequestID) {
				refuseWithCode(w, codeSessionRunning, p.errRunning().Error(), 409)
				return
			}
			untitled := s.awaitsFirstPromptTitle(ctx, p, row, in.Text)
			rec, err := s.submitNativePrompt(ctx, p, row, in.RequestID, in.Text, in.Native, in.Attachments...)
			if errors.Is(err, errProjectScopeUnverified) {
				refuseWithCode(w, codeProjectScopeUnverified, errProjectScopeUnverified.Error(), http.StatusConflict)
				return
			}
			if refuseBoundary(w, err) {
				return
			}
			if errors.Is(err, errReadOnlyReview) || errors.Is(err, errNoReviewChanges) {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			if errors.Is(err, errAgentSelection) {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			if errors.Is(err, errAgentFile) {
				http.Error(w, err.Error(), http.StatusUnsupportedMediaType)
				return
			}
			if errors.Is(err, errNativeInput) {
				http.Error(w, err.Error(), 400)
				return
			}
			if errors.Is(err, errDispatchInFlight) {
				refuseWithCode(w, codePromptInFlight, err.Error(), 409)
				return
			}
			if errors.Is(err, errNoSteering) {
				refuseWithCode(w, codeSessionRunning, err.Error(), 409)
				return
			}
			if errors.Is(err, errPromptConflict) || errors.Is(err, errSteerIdle) {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			if err != nil {
				http.Error(w, "전송 상태를 저장하거나 확인할 수 없습니다.", http.StatusServiceUnavailable)
				return
			}
			if untitled && rec.Status == "accepted" {
				s.nameSessionFromFirstPrompt(ctx, p, row, in.Text)
			}
			answer := struct {
				promptReceipt
				DraftRevision int64 `json:"draftRevision,omitempty"`
			}{promptReceipt: s.described(rec)}
			// Only the request that stored the receipt clears: a replay of it
			// may come after the user typed the next draft.
			if in.ClearDraft && rec.fresh && rec.Status != "rejected" {
				answer.DraftRevision = s.clearDraftForPrompt(ctx, row.storedKey())
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			writeJSON(w, answer)
			return
		}
		// A client older than receipts sends no request ID and so cannot
		// steer (a delivery needs one): during a run its prompt is refused
		// like any plain prompt, rather than folded into the running turn.
		if running {
			s.mu.Unlock()
			refuseWithCode(w, codeSessionRunning, p.errRunning().Error(), 409)
			return
		}
		turn := s.markSubmittingLocked(row.Key)
		s.mu.Unlock()
		untitled := s.awaitsFirstPromptTitle(ctx, p, row, in.Text)
		if err := p.prompt(ctx, row.Native, in.Text, row.Agent, row.Model); err != nil {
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
		if untitled {
			s.nameSessionFromFirstPrompt(ctx, p, row, in.Text)
		}
		w.WriteHeader(202)
	}
}

func nativeError(w http.ResponseWriter, err error) {
	if errors.Is(err, errConfigUntrusted) {
		// Refused by the Daemon; Native was not asked.
		refuseWithCode(w, codeProjectUntrusted, trustSentence(err), http.StatusConflict)
		return
	}
	log.Printf("native API: %v", err)
	noteNativeFailure(err)
	status, detail := nativeErrorDetail(err)
	if detail != "" {
		code := http.StatusBadGateway
		switch status {
		case http.StatusBadRequest, http.StatusUnauthorized, http.StatusPaymentRequired,
			http.StatusForbidden, http.StatusNotFound, http.StatusConflict,
			http.StatusUnprocessableEntity, http.StatusTooManyRequests, http.StatusServiceUnavailable:
			code = status
		}
		http.Error(w, "Provider 오류: "+detail, code)
		return
	}
	http.Error(w, "Provider 요청에 실패했습니다.", http.StatusBadGateway)
}

// sessionChoicesAvailable reports whether a session can be sent to with its
// stored choices. The session's own agent only has to be listed by Native in
// any mode: a sub-agent session keeps its sub-agent mode, while new sessions
// and agent switches still require a primary agent.
func sessionChoicesAvailable(p *Provider, row Session) bool {
	return catalogAllows(p.choices(), row)
}

// catalogAllows reports whether a loaded catalog offers the session's model
// and agent; a session may keep its own sub-agent mode when Native lists it.
func catalogAllows(choices nativeCatalog, row Session) bool {
	return catalogLoaded(choices) &&
		(row.Agent == "" || slices.Contains(choices.agents, row.Agent) || slices.Contains(choices.listedAgents, row.Agent)) &&
		(row.Model == "" || slices.Contains(choices.models, row.Model))
}

func catalogLoaded(choices nativeCatalog) bool {
	return len(choices.agents) > 0 && len(choices.models) > 0
}
