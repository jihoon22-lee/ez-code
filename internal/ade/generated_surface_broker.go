package ade

import (
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	surfaceWorkspacePending = 2
	surfaceProviderPending  = 4
	// Every Provider's share, for eight of them.
	surfacePendingLimit = 8 * surfaceProviderPending
	// Tool requests served at once besides the forms that wait: a form holds
	// its request open until it is answered.
	surfaceRequestRoom = 16

	surfaceSessionRetained = 24
	surfaceRetained        = 256
	surfaceMessageLimit    = 4
	surfaceLifetime        = 30 * 24 * time.Hour
	surfaceFormLifetime    = 30 * time.Minute
)

var (
	errSurfaceDuplicate = errors.New("generated surface call already registered")
	errSurfaceLimit     = errors.New("generated surface limit reached")
)

type surfaceOwner struct {
	StorageScope string
	Session      string
	Native       string
	Provider     string
	Project      string
	Workspace    string
	Directory    string
}

type generatedSurface struct {
	Call     string           `json:"call,omitempty"`
	ID       string           `json:"id"`
	Session  string           `json:"session"`
	Message  string           `json:"message"`
	Kind     string           `json:"kind"`
	Title    string           `json:"title"`
	Fallback string           `json:"fallback"`
	State    string           `json:"state" ts:"'pending' | 'ready' | 'retired'"`
	Created  int64            `json:"created"`
	Version  string           `json:"version,omitempty"`
	Document *surfaceDocument `json:"document,omitempty"`
	Messages []obj            `json:"messages"`
	// A form an agent put in a slot of its Workspace's or Project's panel,
	// listed in the writer's timeline while it waits (scoped_surface.go).
	Scope string `json:"scope,omitempty" ts:"'workspace' | 'project'"`
	Slot  string `json:"slot,omitempty"`
}

type pendingSurface struct {
	surface generatedSurface
	owner   surfaceOwner
	issuer  *Provider
	epoch   string
	doc     surfaceDocument
	ctx     context.Context
	answer  chan map[string]string
	// The slot of a form in a Workspace's or Project's panel, and why it
	// ended unanswered (replaced or removed); zero for a session's form.
	target surfaceTarget
	ended  chan string
}

type surfaceBroker struct {
	state   *State
	mu      sync.Mutex
	pending map[string]*pendingSurface
	native  chan struct{}
	// slots is held by one writer of the Workspace and Project panels at a
	// time, from its stored row to what is pending (scoped_surface.go).
	slots orderedMutex[surfaceSlotsLock]
	// writes counts what each Native message wrote to slots (guarded by mu).
	writes map[string]*messageWrites
	// socketTag names the tool socket folders of this instance root
	// (surface_sockets.go); "" in tests that start no Daemon.
	socketTag string
	// toolDir holds the files ez-code gives to a CLI that runs with the user's
	// own profile; "" in tests that start no Daemon.
	toolDir string
	// guide holds the runtime Rich UI Guide preference (global + per-session).
	guide *uiGuideStore
}

func newSurfaceBroker(state *State) *surfaceBroker {
	guide := newUIGuideStore()
	if state != nil {
		guide.owner = func(key string, req *http.Request) (string, bool) {
			scope, valid := requestedSessionStore(req)
			if !valid {
				return "", false
			}
			state.mu.Lock()
			row, ok := state.sessions[key]
			state.mu.Unlock()
			if scope != nil && (!ok || row.StorageScope != *scope) {
				return "", false
			}
			if !ok {
				return key, true
			}
			return row.storedKey(), true
		}
		guide.changed = func() {
			state.mu.Lock()
			state.emit("", "ui-guide", obj{})
			state.mu.Unlock()
		}
	}
	return &surfaceBroker{state: state, pending: map[string]*pendingSurface{}, native: make(chan struct{}, surfacePendingLimit+surfaceRequestRoom),
		writes: map[string]*messageWrites{}, guide: guide}
}

func (b *surfaceBroker) startNative(ctx context.Context, p *Provider) (string, string, error) {
	dir, err := os.MkdirTemp(surfaceSocketBase, surfaceSocketPattern(b.socketTag))
	if err != nil {
		return "", "", err
	}
	path := filepath.Join(dir, "tool.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		os.RemoveAll(dir)
		return "", "", err
	}
	// The folder is owner-only already; the socket does not take the user's
	// umask either.
	if err := os.Chmod(path, 0o600); err != nil {
		listener.Close()
		os.RemoveAll(dir)
		return "", "", err
	}
	secret := token()
	// A panic here would be recovered by net/http like any other and could
	// leave the state lock held, so it ends the Daemon as one in the main
	// server does.
	server := &http.Server{
		Handler: failFast(b.nativeHandler(p, secret)), ConnContext: surfaceConnContext, ReadHeaderTimeout: 3 * time.Second,
		IdleTimeout: 5 * time.Second, MaxHeaderBytes: 4 << 10,
	}
	done := make(chan struct{})
	go func() {
		_ = server.Serve(listener)
		close(done)
	}()
	go func() {
		select {
		case <-ctx.Done():
		case <-p.exited:
		case <-done:
		}
		// Close cancels requests waiting on answers. Waiting for active
		// handlers during Shutdown would keep undeliverable forms around.
		_ = server.Close()
		_ = listener.Close()
		_ = os.RemoveAll(dir)
	}()
	return path, secret, nil
}

type surfacePeerKey struct{}

func surfaceConnContext(ctx context.Context, socket net.Conn) context.Context {
	conn, ok := socket.(*net.UnixConn)
	if !ok {
		return ctx
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return ctx
	}
	var peer *unix.Ucred
	err = raw.Control(func(fd uintptr) {
		peer, _ = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	})
	if err != nil || peer == nil {
		return ctx
	}
	return context.WithValue(ctx, surfacePeerKey{}, *peer)
}

func (b *surfaceBroker) nativePeer(p *Provider, r *http.Request, secret, epoch string) bool {
	if len(r.Header.Values("Authorization")) != 1 ||
		subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+secret)) != 1 {
		return false
	}
	peer, ok := r.Context().Value(surfacePeerKey{}).(unix.Ucred)
	if !ok || peer.Uid != uint32(os.Geteuid()) {
		return false
	}
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	return b.currentProvider(p) && p.epoch == epoch && p.pid > 0 && int(peer.Pid) == p.pid
}

// Caller holds State.mu.
func (b *surfaceBroker) currentProvider(p *Provider) bool {
	if p == nil || b.state.providers[p.ID] != p || !b.state.health[p.ID].API {
		return false
	}
	select {
	case <-p.exited:
		return false
	default:
		return true
	}
}

// Caller holds State.mu. Reports belong to this registration even if the
// provider's process generation has changed or the provider is offline.
func (b *surfaceBroker) ownerLocked(key string) (surfaceOwner, *Provider, bool) {
	row, exists := b.state.sessions[key]
	workspace, registered := b.state.projects[row.Project].workspace(row.Workspace)
	if !exists || row.Key != key || key != row.Provider+"~"+row.Native ||
		!registered || workspace.ID != row.Workspace || !historyMessageID(row.Native) ||
		!b.state.importAllows(workspace.ID, row.Provider, row.Native) {
		return surfaceOwner{}, nil, false
	}
	owner := surfaceOwner{Session: key, StorageScope: row.StorageScope, Native: row.Native, Provider: row.Provider,
		Project: row.Project, Workspace: workspace.ID, Directory: workspace.Directory}
	return owner, b.state.providers[row.Provider], true
}

func (b *surfaceBroker) acquireOwner(key string) (surfaceOwner, *Provider, func(), bool) {
	b.state.mu.Lock()
	owner, _, ok := b.ownerLocked(key)
	b.state.mu.Unlock()
	if !ok {
		return surfaceOwner{}, nil, nil, false
	}
	lock := b.state.projectLock(owner.Project)
	if lock == nil {
		return surfaceOwner{}, nil, nil, false
	}
	lock.RLock()
	b.state.mu.Lock()
	current, p, ok := b.ownerLocked(key)
	b.state.mu.Unlock()
	if !ok || owner != current {
		lock.RUnlock()
		return surfaceOwner{}, nil, nil, false
	}
	return owner, p, lock.RUnlocker(), true
}

func validNativeSurface(r nativeSurfaceRequest) bool {
	return historyMessageID(r.Session) && historyMessageID(r.Message) &&
		surfaceText(r.Call, 240, false) && (r.Call == "" || surfaceLabel(r.Call)) &&
		surfaceText(r.Directory, 4095, false) && r.Document.valid()
}

// verifySurfaceCall confirms that the request comes from a running call of
// the named tool in the message, and returns the call's ID. A removal is
// confirmed only against a running ez_surface_remove call, a write only
// against a running ez_surface call.
func (p *Provider) verifySurfaceCall(ctx context.Context, owner surfaceOwner, messageID, callID, tool string) (string, error) {
	p = p.inWorkspace(owner.Project, Workspace{ID: owner.Workspace, Directory: owner.Directory})
	value, err := p.call(ctx, http.MethodGet, p.sessionPath(owner.Native), nil)
	if err != nil {
		return "", err
	}
	session := object(p.unwrap(value))
	if session["id"] != owner.Native || p.sessionDirectory(session) != owner.Directory {
		return "", errors.New("native surface session ownership changed")
	}
	message, err := p.nativeMessage(ctx, owner.Native, messageID)
	if err != nil {
		return "", err
	}
	role, parts := message["type"], rows(message["content"])
	if role != "assistant" {
		return "", errors.New("native surface message is not an assistant message")
	}
	verified := ""
	for _, raw := range parts {
		part := object(raw)
		if part["type"] == "tool" && part["name"] == tool &&
			object(part["state"])["status"] == "running" {
			call := str(part["id"])
			if call == "" || (callID != "" && callID != call) {
				continue
			}
			if verified != "" && verified != call {
				return "", errors.New("native surface tool call is ambiguous")
			}
			verified = call
		}
	}
	if verified == "" {
		return "", errors.New("native surface tool call is not running")
	}
	return verified, nil
}

// nativeHandler serves one Provider process's tool calls: ez_surface on
// /native/surfaces, ez_surface_remove on /native/surfaces/remove, and those for
// tasks and notes on /native/tools. A Provider with tools disabled can
// still opt into the read-only /native/project-scope check. All are
// admitted only from that process (nativePeer) and share its request slots.
func (b *surfaceBroker) nativeHandler(p *Provider, secret string) http.Handler {
	providerSlots := make(chan struct{}, 12)
	epoch := p.epoch
	admit := func(serve func(http.ResponseWriter, *http.Request, *Provider, string)) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !b.nativePeer(p, r, secret, epoch) {
				http.Error(w, "unauthorized surface request", http.StatusUnauthorized)
				return
			}
			select {
			case providerSlots <- struct{}{}:
				defer func() { <-providerSlots }()
			default:
				http.Error(w, "surface request limit reached", http.StatusTooManyRequests)
				return
			}
			select {
			case b.native <- struct{}{}:
				defer func() { <-b.native }()
			default:
				http.Error(w, "surface request limit reached", http.StatusTooManyRequests)
				return
			}
			serve(w, r, p, epoch)
		})
	}
	mux := http.NewServeMux()
	mux.Handle("POST /native/project-scope", admit(b.nativeProjectScope))
	if p.PluginPolicy == "disabled" {
		return mux
	}
	mux.Handle("POST /native/surfaces", admit(b.nativeWrite))
	mux.Handle("POST /native/surfaces/remove", admit(b.nativeRemove))
	mux.Handle("POST /native/tools", admit(b.nativeProjectTool))
	return mux
}

// nativeOwner finds the session a tool request names, in the Provider that
// sent it and in the folder it runs in, and holds its Project's lock.
func (b *surfaceBroker) nativeOwner(w http.ResponseWriter, r *http.Request, p *Provider, session, directory string) (surfaceOwner, func(), bool) {
	owner, current, release, ok := b.acquireOwner(p.ID + "~" + session)
	if !ok {
		http.NotFound(w, r)
		return surfaceOwner{}, nil, false
	}
	if current != p || (directory != "" && directory != owner.Directory) {
		release()
		http.NotFound(w, r)
		return surfaceOwner{}, nil, false
	}
	return owner, release, true
}

// refuseNativeSurface answers a write or removal that could not be made, in
// a line the tool passes on to the agent.
func refuseNativeSurface(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errSurfaceDuplicate):
		http.Error(w, "surface call already settled", http.StatusConflict)
	case errors.Is(err, errSurfaceLimit):
		http.Error(w, "surface request limit reached", http.StatusTooManyRequests)
	case errors.Is(err, errSurfaceReadOnly):
		http.Error(w, err.Error(), http.StatusForbidden)
	default:
		http.Error(w, "surface could not be registered", http.StatusServiceUnavailable)
	}
}

func (b *surfaceBroker) nativeWrite(w http.ResponseWriter, r *http.Request, p *Provider, epoch string) {
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(4 * time.Second))
	var request nativeSurfaceRequest
	err := readSurfaceJSON(w, r, surfaceNativeLimit, &request)
	_ = controller.SetReadDeadline(time.Time{})
	if err != nil || !validNativeSurface(request) || (request.Document.Kind == "form" && request.Call == "") {
		surfaceValidationError(w, err)
		return
	}
	if problem := scopedSurfaceProblem(request); problem != "" {
		http.Error(w, problem, http.StatusBadRequest)
		return
	}
	scoped := request.Scope == "workspace" || request.Scope == "project"
	owner, release, ok := b.nativeOwner(w, r, p, request.Session, request.Directory)
	if !ok {
		return
	}
	if scoped {
		b.state.mu.Lock()
		readOnly := b.readOnlyLocked(owner)
		b.state.mu.Unlock()
		if readOnly {
			release()
			refuseNativeSurface(w, errSurfaceReadOnly)
			return
		}
	}
	verification, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	request.Call, err = p.verifySurfaceCall(verification, owner, request.Message, request.Call, "ez_surface")
	cancel()
	if err != nil {
		release()
		http.Error(w, "surface ownership could not be confirmed", http.StatusConflict)
		return
	}
	var outcome generatedSurface
	var pending *pendingSurface
	var text string
	if scoped {
		outcome, pending, text, err = b.admitScoped(r.Context(), p, epoch, owner, request)
	} else {
		outcome, pending, err = b.admit(r.Context(), p, epoch, owner, request)
		text = outcome.Fallback
	}
	release()
	if err != nil {
		refuseNativeSurface(w, err)
		return
	}
	if pending == nil {
		writeJSON(w, obj{"text": text})
		return
	}
	defer b.clearPending(outcome.ID, pending)
	timer := time.NewTimer(surfaceFormLifetime)
	defer timer.Stop()
	select {
	case values := <-pending.answer:
		if r.Context().Err() != nil {
			return
		}
		_ = controller.SetWriteDeadline(time.Now().Add(3 * time.Second))
		text, _ := json.Marshal(obj{"answers": values})
		writeJSON(w, obj{"text": string(text)})
	case why := <-pending.ended:
		if r.Context().Err() != nil {
			return
		}
		_ = controller.SetWriteDeadline(time.Now().Add(3 * time.Second))
		writeJSON(w, obj{"text": why})
	case <-r.Context().Done():
	case <-timer.C:
		http.Error(w, "surface form expired", http.StatusGone)
	}
}

func (b *surfaceBroker) nativeRemove(w http.ResponseWriter, r *http.Request, p *Provider, epoch string) {
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(4 * time.Second))
	var request nativeSurfaceRemoval
	err := readSurfaceJSON(w, r, surfaceRemovalLimit, &request)
	_ = controller.SetReadDeadline(time.Time{})
	if err != nil || !validSurfaceRemoval(request) {
		surfaceValidationError(w, err)
		return
	}
	owner, release, ok := b.nativeOwner(w, r, p, request.Session, request.Directory)
	if !ok {
		return
	}
	b.state.mu.Lock()
	readOnly := b.readOnlyLocked(owner)
	b.state.mu.Unlock()
	if readOnly {
		release()
		refuseNativeSurface(w, errSurfaceReadOnly)
		return
	}
	verification, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	request.Call, err = p.verifySurfaceCall(verification, owner, request.Message, request.Call, "ez_surface_remove")
	cancel()
	if err != nil {
		release()
		http.Error(w, "surface ownership could not be confirmed", http.StatusConflict)
		return
	}
	text, err := b.removeNative(r.Context(), p, epoch, owner, request)
	release()
	if err != nil {
		refuseNativeSurface(w, err)
		return
	}
	writeJSON(w, obj{"text": text})
}

func surfaceValidationError(w http.ResponseWriter, err error) {
	var oversized *http.MaxBytesError
	if errors.As(err, &oversized) {
		http.Error(w, "surface request is too large", http.StatusRequestEntityTooLarge)
	} else {
		http.Error(w, "surface request schema is invalid", http.StatusBadRequest)
	}
}

func (b *surfaceBroker) canPend(owner surfaceOwner) bool {
	if len(b.pending) >= surfacePendingLimit {
		return false
	}
	provider, workspace := 0, 0
	for _, entry := range b.pending {
		if entry.owner == owner {
			return false
		}
		if entry.owner.Provider == owner.Provider {
			provider++
		}
		if entry.owner.Workspace == owner.Workspace && entry.owner.Project == owner.Project {
			workspace++
		}
	}
	return provider < surfaceProviderPending && workspace < surfaceWorkspacePending
}

func (b *surfaceBroker) hasPending(project, workspace string) bool {
	return len(b.waiting(project, workspace)) > 0
}

// waiting lists the sessions of a Project and a Workspace, "" being any, with a
// form nobody has answered yet.
func (b *surfaceBroker) waiting(project, workspace string) (sessions []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, entry := range b.pending {
		if (project == "" || project == entry.owner.Project) && (workspace == "" || workspace == entry.owner.Workspace) {
			sessions = append(sessions, entry.owner.Session)
		}
	}
	return sessions
}

func (b *surfaceBroker) admit(ctx context.Context, p *Provider, epoch string, owner surfaceOwner, request nativeSurfaceRequest) (generatedSurface, *pendingSurface, error) {
	b.state.mu.Lock()
	current, issuer, ok := b.ownerLocked(owner.Session)
	valid := ok && current == owner && issuer == p && b.currentProvider(p) && p.epoch == epoch && ctx.Err() == nil && b.state.registry != nil
	b.state.mu.Unlock()
	if !valid {
		return generatedSurface{}, nil, errors.New("generated surface scope changed")
	}
	doc := request.Document
	surface := generatedSurface{ID: "surface-" + token()[:24], Session: owner.Session, Message: request.Message, Call: request.Call,
		Kind: doc.Kind, Title: doc.Title, Fallback: doc.Fallback, State: "ready", Created: time.Now().UnixMilli()}
	if doc.Kind == "form" {
		b.mu.Lock()
		allowed := b.canPend(owner)
		b.mu.Unlock()
		if !allowed {
			return generatedSurface{}, nil, errSurfaceLimit
		}
	}
	// Run SQLite write transaction outside State.mu and surfaceBroker.mu.
	if err := b.writeSurface(owner, epoch, request.Call, surface, doc); err != nil {
		return generatedSurface{}, nil, err
	}
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	current, issuer, ok = b.ownerLocked(owner.Session)
	if !ok || current != owner || issuer != p || !b.currentProvider(p) || p.epoch != epoch || ctx.Err() != nil {
		return generatedSurface{}, nil, errors.New("generated surface scope changed")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var pending *pendingSurface
	if doc.Kind == "form" {
		if !b.canPend(owner) {
			return generatedSurface{}, nil, errSurfaceLimit
		}
		surface.State, surface.Version = "pending", token()[:32]
		pending = &pendingSurface{surface: surface, owner: owner, issuer: p, epoch: epoch, doc: doc, ctx: ctx,
			answer: make(chan map[string]string, 1)}
		b.waitLocked(pending)
	}
	b.notify(owner.Session, surface.ID)
	return surface, pending, nil
}

// waitLocked registers a form that waits for the user and says so: to the
// browsers, and to the devices that asked for a push. An agent's form belongs
// to the session the user knows, as in its progress. Caller holds State.mu
// and surfaceBroker.mu.
func (b *surfaceBroker) waitLocked(pending *pendingSurface) {
	b.pending[pending.surface.ID] = pending
	b.formsChanged(pending.owner.Session)
	row := b.state.sessions[pending.owner.Session]
	for parent := range b.state.above(row) {
		row = parent
	}
	b.state.push.post(formPush(row, pending.surface.Title))
}

// Caller holds State.mu.
func (b *surfaceBroker) notify(key string, id string) {
	b.state.emit(key, "surface", obj{"session": key, "id": id})
}

// formsChanged tells every browser that a form of the session started or
// stopped waiting, for the app's status surface, which counts them: the
// session's own event reaches only the browsers that show the session.
// Caller holds State.mu.
func (b *surfaceBroker) formsChanged(session string) {
	b.state.emit("", "surface-forms", obj{"session": session})
}

// settledLocked tells the browsers that a form no longer waits: the writer's
// timeline, the panel of a form in a slot, and the status surface. Caller
// holds State.mu.
func (b *surfaceBroker) settledLocked(id string, pending *pendingSurface) {
	b.notify(pending.owner.Session, id)
	if pending.target.Scope != "" {
		b.notifyScoped(pending.target, id)
	}
	b.formsChanged(pending.owner.Session)
}

func (b *surfaceBroker) clearPending(id string, pending *pendingSurface) {
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pending[id] == pending {
		delete(b.pending, id)
		b.settledLocked(id, pending)
	}
}

func (b *surfaceBroker) writeSurface(owner surfaceOwner, epoch, call string, surface generatedSurface, doc surfaceDocument) error {
	// An actionless fallback is the only part of a form that survives the
	// call. Field definitions and submitted values never enter the registry.
	if doc.Kind == "form" {
		doc.Fields = nil
	}
	stored, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	tx, err := b.state.registry.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM generated_surfaces WHERE created < ?", surface.Created-surfaceLifetime.Milliseconds()); err != nil {
		return err
	}
	var count int
	err = tx.QueryRow(`SELECT count(*) FROM generated_surfaces
WHERE project=? AND workspace=? AND provider=? AND native=? AND message=?`,
		owner.Project, owner.Workspace, storedKey(owner.StorageScope, owner.Provider), owner.Native, surface.Message).Scan(&count)
	if err != nil {
		return err
	}
	if count >= surfaceMessageLimit {
		return errSurfaceLimit
	}
	result, err := tx.Exec(`INSERT OR IGNORE INTO generated_surfaces
(id,project,workspace,provider,native,epoch,message,call_id,created,document)
VALUES(?,?,?,?,?,?,?,?,?,?)`,
		surface.ID, owner.Project, owner.Workspace, storedKey(owner.StorageScope, owner.Provider), owner.Native, epoch, surface.Message, call, surface.Created, string(stored))
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errSurfaceDuplicate
	}
	if _, err := tx.Exec(`DELETE FROM generated_surfaces WHERE id IN (
 SELECT id FROM generated_surfaces WHERE project=? AND workspace=? AND provider=? AND native=? ORDER BY rowid DESC LIMIT -1 OFFSET ?
)`, owner.Project, owner.Workspace, storedKey(owner.StorageScope, owner.Provider), owner.Native, surfaceSessionRetained); err != nil {
		return err
	}
	// The larger bound is per Project. Counted over the whole instance, a
	// busy Project would discard the surfaces other Projects still show.
	if _, err := tx.Exec(`DELETE FROM generated_surfaces WHERE id IN (
 SELECT id FROM generated_surfaces WHERE project=? ORDER BY rowid DESC LIMIT -1 OFFSET ?
)`, owner.Project, surfaceRetained); err != nil {
		return err
	}
	return tx.Commit()
}

func (b *surfaceBroker) listSurfaces(owner surfaceOwner, p *Provider) ([]generatedSurface, error) {
	rows, err := b.state.registry.db.Query(`SELECT id,message,call_id,created,document FROM generated_surfaces
WHERE project=? AND workspace=? AND provider=? AND native=? AND created>=? ORDER BY created,id`,
		owner.Project, owner.Workspace, storedKey(owner.StorageScope, owner.Provider), owner.Native, time.Now().Add(-surfaceLifetime).UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	surfaces := []generatedSurface{}
	indices := map[string]int{}
	for rows.Next() {
		var item generatedSurface
		var stored string
		if err := rows.Scan(&item.ID, &item.Message, &item.Call, &item.Created, &stored); err != nil {
			return nil, err
		}
		var doc surfaceDocument
		if err := json.Unmarshal([]byte(stored), &doc); err != nil {
			return nil, errSurfaceDocument
		}
		item.State = "ready"
		if doc.Kind == "form" {
			if !doc.validHeader() || doc.Layout != "" || doc.Blocks != nil || doc.Columns != nil || doc.Rows != nil || doc.Sections != nil || doc.Fields != nil {
				return nil, errSurfaceDocument
			}
			item.State = "retired"
		} else if !doc.valid() {
			return nil, errSurfaceDocument
		}
		docCopy := doc
		item.Session, item.Kind, item.Title, item.Fallback = owner.Session, doc.Kind, doc.Title, doc.Fallback
		item.Document = &docCopy
		item.Messages = generatedSurfaceMessages(item.ID, doc, false)
		indices[item.ID] = len(surfaces)
		surfaces = append(surfaces, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	b.state.mu.Lock()
	available := b.currentProvider(p)
	b.mu.Lock()
	if available {
		for id, active := range b.pending {
			if active.owner != owner || active.issuer != p || active.epoch != p.epoch || active.ctx.Err() != nil {
				continue
			}
			item := active.surface
			docCopy := active.doc
			item.Document = &docCopy
			item.Messages = generatedSurfaceMessages(item.ID, active.doc, true)
			if index, ok := indices[id]; ok {
				surfaces[index] = item
			} else {
				surfaces = append(surfaces, item)
			}
		}
	}
	b.mu.Unlock()
	b.state.mu.Unlock()
	slices.SortFunc(surfaces, func(a, b generatedSurface) int {
		if n := cmp.Compare(a.Created, b.Created); n != 0 {
			return n
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return surfaces, nil
}

func (b *surfaceBroker) routes(mux *http.ServeMux) {
	b.scopedRoutes(mux)
	mux.HandleFunc("GET /api/sessions/{key}/surfaces", func(w http.ResponseWriter, r *http.Request) {
		owner, p, release, ok := b.acquireOwner(r.PathValue("key"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		defer release()
		if !acceptSessionStore(w, r, owner.StorageScope) {
			return
		}
		surfaces, err := b.listSurfaces(owner, p)
		if err != nil {
			http.Error(w, "표시할 응답을 확인할 수 없습니다.", http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, obj{"surfaces": surfaces})
	})
	mux.HandleFunc("POST /api/sessions/{key}/surfaces/{id}/answer", func(w http.ResponseWriter, r *http.Request) {
		var answer surfaceAnswer
		if err := readSurfaceJSON(w, r, surfaceAnswerLimit, &answer); err != nil || answer.Action != "submit" || answer.Version == "" {
			surfaceValidationError(w, err)
			return
		}
		owner, p, release, ok := b.acquireOwner(r.PathValue("key"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		defer release()
		if !acceptSessionStore(w, r, owner.StorageScope) {
			return
		}
		status := b.submit(owner, p, r.PathValue("id"), answer)
		switch status {
		case http.StatusNoContent:
			w.WriteHeader(status)
		case http.StatusBadRequest:
			http.Error(w, "제출할 입력값을 확인하세요.", status)
		case http.StatusNotFound:
			http.NotFound(w, r)
		default:
			http.Error(w, "이미 처리되었거나 만료된 양식입니다.", status)
		}
	})
}

func (b *surfaceBroker) submit(owner surfaceOwner, p *Provider, id string, answer surfaceAnswer) int {
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	b.mu.Lock()
	defer b.mu.Unlock()
	pending := b.pending[id]
	current, _, registered := b.ownerLocked(owner.Session)
	if !registered || current != owner || pending != nil && pending.owner != owner {
		return http.StatusNotFound
	}
	if pending == nil || pending.issuer != p || pending.surface.Version != answer.Version ||
		!b.currentProvider(p) || pending.epoch != p.epoch || pending.ctx.Err() != nil {
		return http.StatusConflict
	}
	if !pending.doc.validAnswer(answer.Values) {
		return http.StatusBadRequest
	}
	delete(b.pending, id)
	pending.answer <- answer.Values
	b.settledLocked(id, pending)
	return http.StatusNoContent
}
