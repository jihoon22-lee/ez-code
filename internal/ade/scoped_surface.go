package ade

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A scoped surface is what an agent shows in the panel of its session's
// Workspace or Project rather than in its own timeline: ez_surface with scope
// "workspace" or "project" and a slot name. A slot holds one surface. A later
// write to it, from any session of that Workspace or Project, replaces it
// (the last writer wins) as a new revision with a new version, so an answer,
// a button press or a removal made against an older one is refused (409).
// Where a surface goes is taken from the calling session alone (ownerLocked):
// a request cannot name a Project or a Workspace.
//
// A form in a slot waits in the writer's blocked call, as a session's form
// does, and stays in surfaceBroker.pending under the writer's owner. So the
// session route lists it in the writer's timeline (where a v0.9.0 web answers
// it), and every check that a form is pending (unregister, a session's
// delete, update readiness) counts it. Only its fallback is stored.
//
// An action is a button the agent put on its surface. Pressed, it queues a
// fixed prompt for the session that wrote the surface; when that session is
// gone it is refused (410).

const (
	// scopedSurfaceSlots bounds the slots of one Workspace, and of one Project.
	scopedSurfaceSlots = 12
	// scopedSurfaceWrites bounds the writes and removals one Native message
	// makes.
	scopedSurfaceWrites = 4
	// scopedSurfaceActions bounds the buttons of one surface.
	scopedSurfaceActions = 4
	// surfaceActionLimit bounds the body of a button press.
	surfaceActionLimit = 1 << 10
	// surfaceRemovalLimit bounds the body of an ez_surface_remove call.
	surfaceRemovalLimit = 4 << 10
	// messageWritesKept bounds the messages whose writes are counted.
	messageWritesKept = 1024
	// scopedColumns are the columns scanScopedRow reads, in order.
	scopedColumns = "id,scope,project,workspace,slot,provider,native,message,call_id,epoch,revision,version,created,updated,document,actions"
)

var surfaceSlotName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,47}$`)

// errSurfaceReadOnly refuses a read-only review session anything but its own
// timeline: what it shows must not reach where other sessions write.
var errSurfaceReadOnly = errors.New("a read-only review session shows surfaces only in its own timeline")

// surfaceTarget names a slot: of a Workspace's panel (Workspace set) or of a
// Project's (Workspace "").
type surfaceTarget struct {
	Scope, Project, Workspace, Slot string
}

func targetOf(owner surfaceOwner, scope, slot string) surfaceTarget {
	t := surfaceTarget{Scope: scope, Project: owner.Project, Slot: slot}
	if scope == "workspace" {
		t.Workspace = owner.Workspace
	}
	return t
}

// place is how the agent's text names the panel.
func (t surfaceTarget) place() string {
	if t.Scope == "project" {
		return "Project"
	}
	return "Workspace"
}

func validSurfaceActions(actions []surfaceAction) bool {
	if len(actions) > scopedSurfaceActions {
		return false
	}
	seen := map[string]bool{}
	for _, action := range actions {
		canonical := strings.ToLower(action.ID)
		if !surfaceFieldID.MatchString(action.ID) || seen[canonical] ||
			strings.TrimSpace(action.Label) == "" || !surfaceText(action.Label, 120, false) {
			return false
		}
		seen[canonical] = true
	}
	return true
}

func hasWorkspaceOnlyBlock(blocks []surfaceBlock) bool {
	for _, b := range blocks {
		if b.Kind == "file" || b.Kind == "diff" || b.Kind == "code" {
			return true
		}
		if len(b.Blocks) > 0 && hasWorkspaceOnlyBlock(b.Blocks) {
			return true
		}
		for _, tab := range b.Tabs {
			if hasWorkspaceOnlyBlock(tab.Blocks) {
				return true
			}
		}
	}
	return false
}

// scopedSurfaceProblem says, in a sentence for the agent, what is wrong with
// where a request puts its surface, or "" when nothing is.
func scopedSurfaceProblem(r nativeSurfaceRequest) string {
	switch r.Scope {
	case "", "session":
		if r.Slot != "" || len(r.Actions) > 0 {
			return "a slot and actions belong to a workspace or project surface"
		}
		return ""
	case "workspace", "project":
	default:
		return "scope must be session, workspace or project"
	}
	if !surfaceSlotName.MatchString(r.Slot) {
		return "a workspace or project surface needs a slot of at most 48 letters, digits, '.', '_' or '-'"
	}
	if !validSurfaceActions(r.Actions) {
		return "at most 4 actions, each with its own id (a letter, then letters, digits, '_' or '-') and a label of at most 120 characters"
	}
	if len(r.Actions) > 0 && r.Document.Kind == "form" {
		return "a form has no actions: its answer is returned to the call"
	}
	if r.Scope == "project" && hasWorkspaceOnlyBlock(r.Document.Blocks) {
		return "a project surface has no file, diff or code blocks: there is no workspace to open them in"
	}
	return ""
}

func validSurfaceRemoval(r nativeSurfaceRemoval) bool {
	return historyMessageID(r.Session) && historyMessageID(r.Message) &&
		surfaceText(r.Call, 240, false) && (r.Call == "" || surfaceLabel(r.Call)) &&
		surfaceText(r.Directory, 4095, false) && (r.Scope == "workspace" || r.Scope == "project") &&
		surfaceSlotName.MatchString(r.Slot)
}

// Caller holds State.mu.
func (b *surfaceBroker) readOnlyLocked(owner surfaceOwner) bool {
	row := b.state.sessions[owner.Session]
	return row.ReadOnlyReview || b.state.reviews[archiveKey{owner.Project, owner.Workspace, storedKey(owner.StorageScope, owner.Session)}]
}

// messageWrites counts what one Native message wrote to slots, and the calls
// that did it.
type messageWrites struct {
	epoch string
	count int
	calls map[string]bool
}

// reserveWriteLocked counts one write or removal by a call of a Native
// message: a call writes once, a message at most scopedSurfaceWrites times.
// The count is kept in memory, since a call that may write is running in the
// current process of its Provider, and a new process is a new epoch. The
// returned function takes the write back when it did not happen. Caller holds
// State.mu and surfaceBroker.mu.
func (b *surfaceBroker) reserveWriteLocked(owner surfaceOwner, epoch, message, call string) (func(), error) {
	key := storedKey(owner.StorageScope, owner.Provider) + "\x00" + owner.Native + "\x00" + message
	entry := b.writes[key]
	if entry == nil || entry.epoch != epoch {
		if len(b.writes) >= messageWritesKept {
			for k, e := range b.writes {
				stored, _, _ := strings.Cut(k, "\x00")
				scope, provider := splitStoredKey(stored)
				if p := b.state.providers[provider]; p == nil || p.storageScope != scope || p.epoch != e.epoch {
					delete(b.writes, k)
				}
			}
			if len(b.writes) >= messageWritesKept {
				// Only messages of running Providers are left. Forgetting
				// them lets each write up to the bound again, once.
				clear(b.writes)
			}
		}
		entry = &messageWrites{epoch: epoch, calls: map[string]bool{}}
		b.writes[key] = entry
	}
	if entry.calls[call] {
		return nil, errSurfaceDuplicate
	}
	if entry.count >= scopedSurfaceWrites {
		return nil, errSurfaceLimit
	}
	entry.count++
	entry.calls[call] = true
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.writes[key] == entry {
			entry.count--
			delete(entry.calls, call)
		}
	}, nil
}

// scopedRow is a slot as stored.
type scopedRow struct {
	target                                              surfaceTarget
	id, provider, native, message, call, epoch, version string
	revision, created, updated                          int64
	document                                            surfaceDocument
	actions                                             []surfaceAction
}

func (row scopedRow) writer() string {
	_, provider := splitStoredKey(row.provider)
	return provider + "~" + row.native
}

func scanScopedRow(rows interface{ Scan(...any) error }) (scopedRow, error) {
	var row scopedRow
	var document, actions string
	err := rows.Scan(&row.id, &row.target.Scope, &row.target.Project, &row.target.Workspace, &row.target.Slot,
		&row.provider, &row.native, &row.message, &row.call, &row.epoch, &row.revision, &row.version,
		&row.created, &row.updated, &document, &actions)
	if err != nil {
		return row, err
	}
	if json.Unmarshal([]byte(document), &row.document) != nil || json.Unmarshal([]byte(actions), &row.actions) != nil {
		return row, errSurfaceDocument
	}
	doc := row.document
	if doc.Kind == "form" {
		// Stored without its fields, as a session's form is.
		if !doc.validHeader() || doc.Layout != "" || doc.Blocks != nil || doc.Columns != nil || doc.Rows != nil ||
			doc.Sections != nil || doc.Fields != nil || len(row.actions) > 0 {
			return row, errSurfaceDocument
		}
	} else if !doc.valid() {
		return row, errSurfaceDocument
	}
	if !surfaceSlotName.MatchString(row.target.Slot) || !validSurfaceActions(row.actions) {
		return row, errSurfaceDocument
	}
	return row, nil
}

// readScoped reads one slot by its surface ID.
func (b *surfaceBroker) readScoped(ctx context.Context, id string) (scopedRow, error) {
	return scanScopedRow(b.state.registry.db.QueryRowContext(ctx, "SELECT "+scopedColumns+" FROM scoped_surfaces WHERE id=?", id))
}

// scopedWrite is what writing a slot made of it.
type scopedWrite struct {
	id, version                string
	revision, created, updated int64
}

// writeScoped stores a surface in its slot, as the slot's next revision or
// as a new slot. Caller holds surfaceBroker.slots, and not State.mu.
func (b *surfaceBroker) writeScoped(t surfaceTarget, owner surfaceOwner, epoch, message, call string, doc surfaceDocument, actions []surfaceAction) (scopedWrite, error) {
	if doc.Kind == "form" {
		// As for a session's form: the fields and the answer never enter
		// the registry, only the fallback outlives the call.
		doc.Fields = nil
	}
	if actions == nil {
		actions = []surfaceAction{}
	}
	document, err := json.Marshal(doc)
	if err != nil {
		return scopedWrite{}, err
	}
	buttons, err := json.Marshal(actions)
	if err != nil {
		return scopedWrite{}, err
	}
	now := time.Now().UnixMilli()
	tx, err := b.state.registry.db.Begin()
	if err != nil {
		return scopedWrite{}, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("DELETE FROM scoped_surfaces WHERE updated < ?", now-surfaceLifetime.Milliseconds()); err != nil {
		return scopedWrite{}, err
	}
	written := scopedWrite{version: token()[:32], updated: now}
	err = tx.QueryRow("SELECT id,revision,created FROM scoped_surfaces WHERE project=? AND workspace=? AND slot=?",
		t.Project, t.Workspace, t.Slot).Scan(&written.id, &written.revision, &written.created)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		var slots int
		if err = tx.QueryRow("SELECT count(*) FROM scoped_surfaces WHERE project=? AND workspace=?", t.Project, t.Workspace).Scan(&slots); err != nil {
			return scopedWrite{}, err
		}
		if slots >= scopedSurfaceSlots {
			return scopedWrite{}, errSurfaceLimit
		}
		written.id, written.revision, written.created = "surface-"+token()[:24], 1, now
		_, err = tx.Exec("INSERT INTO scoped_surfaces("+scopedColumns+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			written.id, t.Scope, t.Project, t.Workspace, t.Slot, storedKey(owner.StorageScope, owner.Provider), owner.Native, message, call, epoch,
			written.revision, written.version, written.created, written.updated, string(document), string(buttons))
	case err != nil:
		return scopedWrite{}, err
	default:
		written.revision++
		_, err = tx.Exec(`UPDATE scoped_surfaces SET provider=?,native=?,message=?,call_id=?,epoch=?,revision=?,version=?,updated=?,document=?,actions=?
WHERE id=?`, storedKey(owner.StorageScope, owner.Provider), owner.Native, message, call, epoch, written.revision, written.version, written.updated,
			string(document), string(buttons), written.id)
	}
	if err != nil {
		return scopedWrite{}, err
	}
	return written, tx.Commit()
}

// admitScoped writes an agent's surface to the slot its session's Workspace
// or Project has under the name, and registers a form as pending. It returns
// what the agent is told when the surface is no form.
func (b *surfaceBroker) admitScoped(ctx context.Context, p *Provider, epoch string, owner surfaceOwner, request nativeSurfaceRequest) (generatedSurface, *pendingSurface, string, error) {
	doc := request.Document
	t := targetOf(owner, request.Scope, request.Slot)
	b.state.mu.Lock()
	current, issuer, ok := b.ownerLocked(owner.Session)
	valid := ok && current == owner && issuer == p && b.currentProvider(p) && p.epoch == epoch && ctx.Err() == nil && b.state.registry != nil
	var undo func()
	var err error
	switch {
	case !valid:
		err = errors.New("generated surface scope changed")
	case b.readOnlyLocked(owner):
		err = errSurfaceReadOnly
	default:
		b.mu.Lock()
		if doc.Kind == "form" && !b.canPend(owner) {
			err = errSurfaceLimit
		} else {
			undo, err = b.reserveWriteLocked(owner, epoch, request.Message, request.Call)
		}
		b.mu.Unlock()
	}
	b.state.mu.Unlock()
	if err != nil {
		return generatedSurface{}, nil, "", err
	}
	// One writer at a time, from the stored row to what is pending: two
	// writes of a slot that crossed would leave the panel showing one and
	// the pending set holding the other.
	b.slots.Lock()
	defer b.slots.Unlock()
	written, err := b.writeScoped(t, owner, epoch, request.Message, request.Call, doc, request.Actions)
	if err != nil {
		undo()
		return generatedSurface{}, nil, "", err
	}
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	b.mu.Lock()
	defer b.mu.Unlock()
	// What the slot showed before is gone; a form waiting in it is answered
	// by nobody now.
	b.retireLocked(written.id, fmt.Sprintf("The surface in the %s slot %s was replaced before the user answered.", strings.ToLower(t.place()), t.Slot))
	surface := generatedSurface{ID: written.id, Session: owner.Session, Message: request.Message, Call: request.Call,
		Kind: doc.Kind, Title: doc.Title, Fallback: doc.Fallback, State: "ready", Created: written.updated,
		Scope: t.Scope, Slot: t.Slot}
	text := fmt.Sprintf("Shown in the %s as %s, revision %d.", t.place(), t.Slot, written.revision)
	current, issuer, ok = b.ownerLocked(owner.Session)
	if !ok || current != owner || issuer != p || !b.currentProvider(p) || p.epoch != epoch || ctx.Err() != nil {
		// Stored, but the call that wrote it cannot wait for an answer.
		b.notifyScoped(t, written.id)
		return generatedSurface{}, nil, "", errors.New("generated surface scope changed")
	}
	var pending *pendingSurface
	if doc.Kind == "form" && b.canPend(owner) {
		surface.State, surface.Version = "pending", written.version
		pending = &pendingSurface{surface: surface, owner: owner, issuer: p, epoch: epoch, doc: doc, ctx: ctx,
			answer: make(chan map[string]string, 1), target: t, ended: make(chan string, 1)}
		b.pending[written.id] = pending
		b.notify(owner.Session, written.id)
		b.formsChanged(owner.Session)
	} else if doc.Kind == "form" {
		b.notifyScoped(t, written.id)
		return generatedSurface{}, nil, "", errSurfaceLimit
	}
	b.notifyScoped(t, written.id)
	return surface, pending, text, nil
}

// retireLocked ends a form waiting in a slot without an answer, and tells the
// waiting call why. Caller holds State.mu and surfaceBroker.mu.
func (b *surfaceBroker) retireLocked(id, why string) {
	pending := b.pending[id]
	if pending == nil || pending.target.Scope == "" {
		return
	}
	delete(b.pending, id)
	select {
	case pending.ended <- why:
	default:
	}
	b.notify(pending.owner.Session, id)
	b.formsChanged(pending.owner.Session)
}

// notifyScoped tells the browsers that a slot changed; they read the
// Project's panels again. Caller holds State.mu.
func (b *surfaceBroker) notifyScoped(t surfaceTarget, id string) {
	b.state.emit("", "scoped-surface", obj{"id": id, "scope": t.Scope, "project": t.Project, "workspace": t.Workspace})
}

// removeScoped deletes a slot, by its name (an agent's ez_surface_remove) or
// by its surface ID and version (the user). It reports whether there was one.
// Caller holds surfaceBroker.slots, and not State.mu.
func (b *surfaceBroker) removeScoped(ctx context.Context, where string, args []any, why string) (scopedRow, bool, error) {
	tx, err := b.state.registry.db.BeginTx(ctx, nil)
	if err != nil {
		return scopedRow{}, false, err
	}
	defer tx.Rollback()
	row, err := scanScopedRow(tx.QueryRow("SELECT "+scopedColumns+" FROM scoped_surfaces WHERE "+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return scopedRow{}, false, nil
	}
	if err != nil && !errors.Is(err, errSurfaceDocument) {
		return scopedRow{}, false, err
	}
	if _, err = tx.Exec("DELETE FROM scoped_surfaces WHERE id=?", row.id); err != nil {
		return scopedRow{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return scopedRow{}, false, err
	}
	b.state.mu.Lock()
	b.mu.Lock()
	b.retireLocked(row.id, why)
	b.mu.Unlock()
	b.notifyScoped(row.target, row.id)
	b.state.mu.Unlock()
	return row, true, nil
}

// removeNative removes a slot for an agent's ez_surface_remove call. The slot
// is looked for where the calling session writes: its Workspace's panel or
// its Project's.
func (b *surfaceBroker) removeNative(ctx context.Context, p *Provider, epoch string, owner surfaceOwner, request nativeSurfaceRemoval) (string, error) {
	t := targetOf(owner, request.Scope, request.Slot)
	b.state.mu.Lock()
	current, issuer, ok := b.ownerLocked(owner.Session)
	valid := ok && current == owner && issuer == p && b.currentProvider(p) && p.epoch == epoch && ctx.Err() == nil && b.state.registry != nil
	var undo func()
	var err error
	switch {
	case !valid:
		err = errors.New("generated surface scope changed")
	case b.readOnlyLocked(owner):
		err = errSurfaceReadOnly
	default:
		b.mu.Lock()
		undo, err = b.reserveWriteLocked(owner, epoch, request.Message, request.Call)
		b.mu.Unlock()
	}
	b.state.mu.Unlock()
	if err != nil {
		return "", err
	}
	b.slots.Lock()
	defer b.slots.Unlock()
	_, found, err := b.removeScoped(ctx, "project=? AND workspace=? AND slot=?", []any{t.Project, t.Workspace, t.Slot},
		fmt.Sprintf("The surface in the %s slot %s was removed before the user answered.", strings.ToLower(t.place()), t.Slot))
	if err != nil {
		undo()
		return "", err
	}
	if !found {
		return fmt.Sprintf("The %s has no surface in the slot %s.", t.place(), t.Slot), nil
	}
	return fmt.Sprintf("Removed the surface in the slot %s from the %s.", t.Slot, t.place()), nil
}

// scopedSurfaceView is a slot as the browser reads it.
type scopedSurfaceView struct {
	ID        string `json:"id"`
	Scope     string `json:"scope"`
	Slot      string `json:"slot"`
	Project   string `json:"project"`
	Workspace string `json:"workspace,omitempty"`
	// Session wrote the surface, and its buttons send their prompt to it.
	// SessionGone says it is no longer registered: the buttons are refused.
	Session      string           `json:"session"`
	SessionTitle string           `json:"sessionTitle,omitempty"`
	SessionGone  bool             `json:"sessionGone,omitempty"`
	Message      string           `json:"message"`
	Call         string           `json:"call,omitempty"`
	Kind         string           `json:"kind"`
	Title        string           `json:"title"`
	Fallback     string           `json:"fallback"`
	State        string           `json:"state"`
	Revision     int64            `json:"revision"`
	Version      string           `json:"version"`
	Created      int64            `json:"created"`
	Updated      int64            `json:"updated"`
	Document     *surfaceDocument `json:"document"`
	Actions      []surfaceAction  `json:"actions"`
	Messages     []obj            `json:"messages"`
}

// scopedViews reads the Project's panel and, of its Workspaces', the one
// named (all when workspace is ""). Caller holds the Project's lock.
func (b *surfaceBroker) scopedViews(ctx context.Context, project Project, workspace string) ([]scopedSurfaceView, error) {
	rows, err := b.state.registry.db.QueryContext(ctx, "SELECT "+scopedColumns+" FROM scoped_surfaces WHERE project=? AND updated>=? ORDER BY created,id",
		project.ID, time.Now().Add(-surfaceLifetime).UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var stored []scopedRow
	for rows.Next() {
		row, err := scanScopedRow(rows)
		if errors.Is(err, errSurfaceDocument) {
			// Written by a release that shows more than this one does (a
			// rollback keeps the store): the other panels are still shown.
			// The slot's next write or removal replaces it.
			continue
		}
		if err != nil {
			return nil, err
		}
		if row.target.Scope == "workspace" {
			// A Workspace detached by a release that does not know the
			// table; the next open prunes it.
			if _, registered := project.workspace(row.target.Workspace); !registered || workspace != "" && row.target.Workspace != workspace {
				continue
			}
		}
		stored = append(stored, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	views := make([]scopedSurfaceView, 0, len(stored))
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, row := range stored {
		doc := row.document
		view := scopedSurfaceView{ID: row.id, Scope: row.target.Scope, Slot: row.target.Slot, Project: row.target.Project,
			Workspace: row.target.Workspace, Session: row.writer(), Message: row.message, Call: row.call, Kind: doc.Kind,
			Title: doc.Title, Fallback: doc.Fallback, State: "ready", Revision: row.revision, Version: row.version,
			Created: row.created, Updated: row.updated, Actions: row.actions}
		if session, ok := b.state.sessions[view.Session]; ok && storedKey(session.StorageScope, session.Provider) == row.provider && session.Project == row.target.Project &&
			(row.target.Scope == "project" || session.Workspace == row.target.Workspace) {
			view.SessionTitle = session.Title
		} else {
			view.SessionGone = true
		}
		pending := false
		if doc.Kind == "form" {
			view.State = "retired"
			if active := b.pending[row.id]; active != nil && active.target.Scope != "" && active.surface.Version == row.version &&
				b.currentProvider(active.issuer) && active.epoch == active.issuer.epoch && active.ctx.Err() == nil {
				view.State, doc, pending = "pending", active.doc, true
			}
		}
		view.Document = &doc
		view.Messages = generatedSurfaceMessages(row.id, doc, pending, row.actions...)
		views = append(views, view)
	}
	// The Project's panel first, then the Workspaces'; slots in the order
	// they were first written.
	slices.SortStableFunc(views, func(a, b scopedSurfaceView) int {
		return cmp.Compare(a.Scope, b.Scope)
	})
	return views, nil
}

// surfaceActionPrompt is the prompt a pressed button queues. The agent wrote
// the label and the title it repeats; the user chose only which button.
func surfaceActionPrompt(row scopedRow, action surfaceAction) string {
	return fmt.Sprintf("[ez-code surface action] The user pressed %q (action %s) on the %s surface %q in the slot %s, revision %d.",
		action.Label, action.ID, strings.ToLower(row.target.place()), row.document.Title, row.target.Slot, row.revision)
}

// queueSurfaceAction queues a button's prompt for the session that wrote the
// surface, as the prompt queue's own add does: the request ID is the row's, a
// repeated request is answered as the first, and the queue's bounds hold. It
// returns the HTTP status to answer with.
func (s *State) queueSurfaceAction(ctx context.Context, owner surfaceOwner, p *Provider, request, text string) int {
	db := s.registry.db
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return http.StatusServiceUnavailable
	}
	defer tx.Rollback()
	q, err := scanQueue(tx.QueryRow("SELECT "+queueColumns+" FROM prompt_queue WHERE id=?", request))
	switch {
	case err == nil && q.Session == storedKey(owner.StorageScope, owner.Session) && q.Text == text:
		return http.StatusOK
	case err == nil:
		return http.StatusConflict
	case !errors.Is(err, sql.ErrNoRows):
		return http.StatusServiceUnavailable
	}
	// The worker may already have sent it and removed its row.
	var binding, hash string
	err = tx.QueryRow("SELECT binding,body_hash FROM prompt_receipts WHERE request_id=?", request).Scan(&binding, &hash)
	if err == nil {
		scoped := p.inWorkspace(owner.Project, Workspace{ID: owner.Workspace, Directory: owner.Directory})
		if current, bindErr := promptBinding(scoped, owner.Native); bindErr != nil || current != binding || handoffDigest(text) != hash {
			return http.StatusConflict
		}
		return http.StatusOK
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return http.StatusServiceUnavailable
	}
	var count, total int
	if err = tx.QueryRow("SELECT count(*),(SELECT count(*) FROM prompt_queue) FROM prompt_queue WHERE session=?", storedKey(owner.StorageScope, owner.Session)).Scan(&count, &total); err != nil {
		return http.StatusServiceUnavailable
	}
	if count >= 32 || total >= 512 {
		return http.StatusTooManyRequests
	}
	// The generation is set when the State is made and never changes.
	if _, err = tx.Exec("INSERT INTO prompt_queue("+queueColumns+",position) VALUES(?,?,?,?,?,?,?,'waiting',1,(SELECT coalesce(max(position),0)+1 FROM prompt_queue WHERE session=?))",
		request, storedKey(owner.StorageScope, owner.Session), owner.Project, owner.Workspace, p.epoch, s.generation, text, storedKey(owner.StorageScope, owner.Session)); err != nil {
		return http.StatusServiceUnavailable
	}
	if err = tx.Commit(); err != nil {
		return http.StatusServiceUnavailable
	}
	s.notifyQueue()
	return http.StatusOK
}

// pruneScopedSurfaces removes the panels of Projects and Workspaces that are
// no longer registered. A release before v0.9.1 does not know the table, so
// it leaves them when it unregisters one.
func pruneScopedSurfaces(db *sql.DB) error {
	_, err := db.Exec(`DELETE FROM scoped_surfaces WHERE project NOT IN (SELECT id FROM projects)
		OR scope='workspace' AND NOT EXISTS (SELECT 1 FROM workspaces w WHERE w.id=scoped_surfaces.workspace AND w.project=scoped_surfaces.project)`)
	return err
}

func (b *surfaceBroker) scopedRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/projects/{project}/surfaces", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("project")
		lock := b.state.projectLock(id)
		if lock == nil {
			http.NotFound(w, r)
			return
		}
		lock.RLock()
		defer lock.RUnlock()
		b.state.mu.Lock()
		project, ok := b.state.projects[id]
		b.state.mu.Unlock()
		workspace := r.URL.Query().Get("workspace")
		if _, found := project.workspace(workspace); !ok || workspace != "" && !found {
			http.NotFound(w, r)
			return
		}
		views, err := b.scopedViews(r.Context(), project, workspace)
		if err != nil {
			http.Error(w, "표시할 화면을 확인할 수 없습니다.", http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, obj{"surfaces": views})
	})
	mux.HandleFunc("POST /api/surfaces/{id}/answer", func(w http.ResponseWriter, r *http.Request) {
		var answer surfaceAnswer
		if err := readSurfaceJSON(w, r, surfaceAnswerLimit, &answer); err != nil || answer.Action != "submit" || answer.Version == "" {
			surfaceValidationError(w, err)
			return
		}
		id := r.PathValue("id")
		b.mu.Lock()
		writer := ""
		if pending := b.pending[id]; pending != nil && pending.target.Scope != "" {
			writer = pending.owner.Session
		}
		b.mu.Unlock()
		if writer == "" {
			b.refuseSettled(w, r, id)
			return
		}
		owner, p, release, ok := b.acquireOwner(writer)
		if !ok {
			http.Error(w, "이미 처리되었거나 만료된 양식입니다.", http.StatusConflict)
			return
		}
		defer release()
		switch status := b.submit(owner, p, id, answer); status {
		case http.StatusNoContent:
			w.WriteHeader(status)
		case http.StatusBadRequest:
			http.Error(w, "제출할 입력값을 확인하세요.", status)
		case http.StatusNotFound:
			b.refuseSettled(w, r, id)
		default:
			http.Error(w, "이미 처리되었거나 만료된 양식입니다.", status)
		}
	})
	mux.HandleFunc("POST /api/surfaces/{id}/action", func(w http.ResponseWriter, r *http.Request) {
		var press struct {
			Action  string `json:"action"`
			Version string `json:"version"`
			Request string `json:"request"`
		}
		if err := readSurfaceJSON(w, r, surfaceActionLimit, &press); err != nil || !surfaceFieldID.MatchString(press.Action) ||
			press.Version == "" || !validPromptID(press.Request) {
			surfaceValidationError(w, err)
			return
		}
		row, lock, ok := b.lockScoped(w, r, r.PathValue("id"))
		if !ok {
			return
		}
		defer lock.RUnlock()
		defer b.slots.Unlock()
		if row.version != press.Version {
			http.Error(w, "화면이 새로 바뀌었습니다. 다시 확인하세요.", http.StatusConflict)
			return
		}
		i := slices.IndexFunc(row.actions, func(a surfaceAction) bool { return a.ID == press.Action })
		if i < 0 {
			http.Error(w, "이 화면에 없는 동작입니다.", http.StatusBadRequest)
			return
		}
		b.state.mu.Lock()
		owner, p, registered := b.ownerLocked(row.writer())
		registered = registered && storedKey(owner.StorageScope, owner.Provider) == row.provider
		gone := !registered || p == nil || owner.Project != row.target.Project ||
			row.target.Scope == "workspace" && owner.Workspace != row.target.Workspace
		b.state.mu.Unlock()
		if gone {
			http.Error(w, "이 화면을 쓴 세션이 없어 동작을 보낼 수 없습니다.", http.StatusGone)
			return
		}
		switch status := b.state.queueSurfaceAction(r.Context(), owner, p, press.Request, surfaceActionPrompt(row, row.actions[i])); status {
		case http.StatusOK:
			writeJSON(w, obj{"session": owner.Session, "id": press.Request})
		case http.StatusConflict:
			http.Error(w, "사용 중인 요청 ID입니다.", status)
		case http.StatusTooManyRequests:
			http.Error(w, "대기열 한도에 도달했습니다.", status)
		default:
			http.Error(w, "대기열 저장 실패", status)
		}
	})
	mux.HandleFunc("DELETE /api/surfaces/{id}", func(w http.ResponseWriter, r *http.Request) {
		version := r.URL.Query().Get("version")
		if version == "" {
			http.Error(w, "화면 버전을 확인하세요.", http.StatusBadRequest)
			return
		}
		row, lock, ok := b.lockScoped(w, r, r.PathValue("id"))
		if !ok {
			return
		}
		defer lock.RUnlock()
		defer b.slots.Unlock()
		if row.version != version {
			http.Error(w, "화면이 새로 바뀌었습니다. 다시 확인하세요.", http.StatusConflict)
			return
		}
		if _, _, err := b.removeScoped(r.Context(), "id=? AND version=?", []any{row.id, version},
			"The user removed the surface before answering."); err != nil {
			http.Error(w, "화면을 지우지 못했습니다.", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/surfaces/status", b.statusRoute)
	b.guide.routes(mux)
}

// lockScoped finds a slot by its surface ID and holds its Project's lock and
// the slots' lock; the row is read again under them. When it answers false it
// has refused the request and holds nothing.
func (b *surfaceBroker) lockScoped(w http.ResponseWriter, r *http.Request, id string) (scopedRow, *orderedRWMutex[projectLifeLock], bool) {
	row, err := b.readScoped(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return scopedRow{}, nil, false
	}
	if err != nil {
		http.Error(w, "표시할 화면을 확인할 수 없습니다.", http.StatusServiceUnavailable)
		return scopedRow{}, nil, false
	}
	lock := b.state.projectLock(row.target.Project)
	if lock == nil {
		http.NotFound(w, r)
		return scopedRow{}, nil, false
	}
	lock.RLock()
	b.slots.Lock()
	row, err = b.readScoped(r.Context(), id)
	if err != nil || row.target.Project == "" {
		b.slots.Unlock()
		lock.RUnlock()
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
		} else {
			http.Error(w, "표시할 화면을 확인할 수 없습니다.", http.StatusServiceUnavailable)
		}
		return scopedRow{}, nil, false
	}
	return row, lock, true
}

// refuseSettled answers an answer to a form that is not waiting: 409 when its
// slot is still there (answered, or no longer answerable), 404 when it is not.
func (b *surfaceBroker) refuseSettled(w http.ResponseWriter, r *http.Request, id string) {
	if _, err := b.readScoped(r.Context(), id); errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	http.Error(w, "이미 처리되었거나 만료된 양식입니다.", http.StatusConflict)
}
