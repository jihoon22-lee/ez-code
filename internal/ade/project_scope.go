package ade

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The Project boundary. OpenCode locations with our active permission hook
// use project_scope_hook.go instead of adding a wildcard rule block. Other
// locations and the adapters keep the original compatibility rules below.
//
// Agent work in a session stays inside the session's Project: before a tool
// reaches into a Workspace of another registered Project, the user is asked
// (AGENTS.md). OpenCode asks for the permission external_directory when a
// tool touches a folder outside the session's location and its OpenCode
// project. It evaluates the agent's rules first and the session's last, and
// the last rule that matches decides. So the Daemon keeps one block of its
// own at the end of the rules of every session but a read-only review:
//
//   - external_directory ask for each Workspace of every other registered
//     Project that the user has not let this one use (project_access.go);
//   - shell ask, resource "*<folder>*", for each of those Workspaces: a
//     command whose text names the folder asks (OpenCode does not ask
//     external_directory for the arguments of a command such as cat);
//   - external_directory allow for each Workspace of the session's own
//     Project, so a Worktree of the same Project never asks;
//   - external_directory allow for each grant of a folder the user gave the
//     session (its root session's boundary_grants, see boundary_grants.go).
//     A grant of shell commands removes the shell ask of its folder instead
//     of adding an allow: an allow would also let through a command that
//     names that folder and another Project's, and the user's own rules for
//     shell commands keep applying to the granted folder. Which of the two a
//     grant is, is the action stored with it.
//
// Each folder is named in two forms, cleaned and with links resolved; a form
// OpenCode would read as a pattern (with * or ?) is left out. The rules go
// from the shallowest folder to the deepest, a grant at the depth of the
// folder it names and after the rules of that depth, so where registered
// folders lie inside each other, or inside a granted folder, the deepest
// one decides: a Project registered inside a granted folder still asks.
// A Project the user lets this one use gets no rule at all, so nothing here
// opens what the user's own configuration closes. Inside of the folder of
// one that asks it is asked about by that rule, and so is the session's own
// folder there by the one for commands. The Daemon looks at such a request
// closer than a rule can and answers it (attention_auto.go).
// Folders outside every registered Workspace and MCP tools are left to the
// user's own configuration. A shell command reaches another Project without
// asking when its text does not name the folder: a relative path, a path
// built from variables or at run time. OpenCode applies a saved "always"
// for shell commands (its pattern is the command's, "cat *") before the
// session's rules, so a command such a grant covers does not ask either.
//
// metadata.ezCodeScope {v, digest, count} marks the block, so that rules
// other clients wrote around it are kept when the Daemon writes it again.
//
// Before a turn starts (a prompt, a command, a queued or scheduled prompt,
// a compaction) the Daemon reads the session. When its block is what the
// registry and the grants make it now, the turn goes on; otherwise the
// Daemon writes the block and reads the session again. A session it cannot
// verify is not sent to (errProjectScopeUnverified, 409 Ez-Error
// project-scope-unverified), and no receipt is written for the prompt. The
// same check runs after a session is created, forked or imported, when
// Projects or Workspaces change, and when Native reports rules the Daemon
// did not write (session.permissions).

const projectScopeVersion = 1

// errProjectScopeUnverified refuses a turn for a session whose boundary
// rules could not be written or read back.
var errProjectScopeUnverified = errors.New("이 세션에 Project 경계 규칙을 적용했는지 확인하지 못해 보내지 않았습니다. Provider 상태를 확인한 뒤 다시 시도하세요.")

// projectScopeEnforced reports whether the Daemon keeps the boundary rules
// in row: every session of a Provider the Daemon runs, except a read-only
// review, whose single rule denies every tool.
func projectScopeEnforced(p *Provider, row Session) bool {
	return p != nil && p.boundary && !row.ReadOnlyReview
}

// scopeRule is one permission rule as OpenCode holds it.
type scopeRule struct{ Action, Resource, Effect string }

func (r scopeRule) native() obj {
	return obj{"action": r.Action, "resource": r.Resource, "effect": r.Effect}
}

// scopeRuleOf reads one rule of a session's permissions. Other fields a
// later OpenCode may add are not compared.
func scopeRuleOf(v any) scopeRule {
	m := object(v)
	return scopeRule{str(m["action"]), str(m["resource"]), str(m["effect"])}
}

func scopeDigest(rules []scopeRule) string {
	sum := sha256.New()
	for _, r := range rules {
		fmt.Fprintf(sum, "%q %q %q\n", r.Action, r.Resource, r.Effect)
	}
	return hex.EncodeToString(sum.Sum(nil))[:32]
}

// scopeMarker is metadata.ezCodeScope: the digest and the length of the
// block the Daemon last wrote at the end of a session's rules.
type scopeMarker struct {
	Digest string
	Count  int
}

func (m scopeMarker) native() obj {
	return obj{"v": projectScopeVersion, "digest": m.Digest, "count": m.Count}
}

func markerOf(rules []scopeRule) scopeMarker {
	return scopeMarker{scopeDigest(rules), len(rules)}
}

// scopeMarkerOf reads the marker of a session's metadata.
func scopeMarkerOf(metadata any) (scopeMarker, bool) {
	m := object(object(metadata)["ezCodeScope"])
	version, _ := m["v"].(float64)
	count, _ := m["count"].(float64)
	digest := str(m["digest"])
	if version != projectScopeVersion || digest == "" || count < 0 || count != float64(int(count)) {
		return scopeMarker{}, false
	}
	return scopeMarker{digest, int(count)}, true
}

// scopeProject is what the rules need of one registered Project.
type scopeProject struct {
	id          string
	name        string
	directories []string
	workspaces  map[string]string
}

// scopeRegistryLocked copies what the rules are made from. Called with s.mu
// held; the folders are resolved later, without it.
func (s *State) scopeRegistryLocked() []scopeProject {
	registry := make([]scopeProject, 0, len(s.projects))
	for _, project := range s.projects {
		entry := scopeProject{id: project.ID, name: project.Name, workspaces: make(map[string]string)}
		for _, w := range project.Workspaces {
			entry.directories = append(entry.directories, w.Directory)
			entry.workspaces[w.Directory] = w.ID
		}
		registry = append(registry, entry)
	}
	return registry
}

// scopeForms are the forms of a registered folder the rules name: cleaned,
// and with links resolved. A form OpenCode's matcher would not take
// literally (* and ? are its wildcards, and it turns \ into /) is left out.
func scopeForms(directory string) []string {
	forms := []string{}
	resolved, err := filepath.EvalSymlinks(directory)
	if err != nil {
		resolved = ""
	}
	for _, form := range []string{filepath.Clean(directory), resolved} {
		if !literalScopeDirectory(form) || slices.Contains(forms, form) {
			continue
		}
		forms = append(forms, form)
	}
	return forms
}

func literalScopeDirectory(dir string) bool {
	return filepath.IsAbs(dir) && dir != "/" && filepath.Clean(dir) == dir && !strings.ContainsAny(dir, `*?\`)
}

// scopeAccess is what the user allowed a session.
type scopeAccess struct {
	use    map[string]bool // the other Projects its own may use (project_access.go)
	grants []scopeGrant    // the grants that apply to it
	// named has the block name the folders the session may use as well, for an
	// adapter that tells by itself what a path belongs to.
	named bool
}

// scopeUsable is the action of such a rule. OpenCode never gets one.
const scopeUsable = "project"

// scopeRules is the block for a session of project, in order.
func scopeRules(registry []scopeProject, project string, access scopeAccess) []scopeRule {
	type entry struct {
		depth int
		grant bool
		path  string // the folder the rule names
		rule  scopeRule
	}
	var entries []entry
	seen := map[scopeRule]bool{}
	add := func(path string, grant bool, rule scopeRule) {
		if !seen[rule] {
			seen[rule] = true
			entries = append(entries, entry{scopeDepth(path), grant, path, rule})
		}
	}
	for _, e := range registry {
		own, usable := e.id == project, e.id == project || access.use[e.id]
		for _, directory := range e.directories {
			for _, form := range scopeForms(directory) {
				if usable && access.named {
					add(form, false, scopeRule{scopeUsable, form + "/*", "allow"})
				}
				if own {
					add(form, false, scopeRule{"external_directory", form + "/*", "allow"})
				}
				if usable {
					continue
				}
				add(form, false, scopeRule{"external_directory", form + "/*", "ask"})
				if !slices.Contains(access.grants, scopeGrant{"shell", shellGrantPattern(form)}) {
					add(form, false, scopeRule{"shell", shellGrantPattern(form), "ask"})
				}
			}
		}
	}
	for _, g := range access.grants {
		if g.action == "external_directory" {
			add(literalDirectory(g.pattern), true, scopeRule{"external_directory", g.pattern, "allow"})
		}
	}
	// Shallowest first: the last rule that matches decides, so the deepest
	// folder does. A grant comes after the registered folders of its depth,
	// and on one folder named twice ask comes last.
	slices.SortFunc(entries, func(a, b entry) int {
		grant := func(e entry) int {
			if e.grant {
				return 1
			}
			return 0
		}
		return cmp.Or(cmp.Compare(a.depth, b.depth), cmp.Compare(grant(a), grant(b)), strings.Compare(a.path, b.path),
			strings.Compare(a.rule.Effect, b.rule.Effect), strings.Compare(a.rule.Resource, b.rule.Resource), strings.Compare(a.rule.Action, b.rule.Action))
	})
	rules := make([]scopeRule, 0, len(entries))
	for _, e := range entries {
		rules = append(rules, e.rule)
	}
	return rules
}

// scopeDepth is the number of names in an absolute folder ("/" has none).
func scopeDepth(path string) int {
	path = strings.Trim(filepath.Clean(path), "/")
	if path == "" {
		return 0
	}
	return strings.Count(path, "/") + 1
}

// projectScopeState is what the Daemon knows of the boundary rules of its
// sessions. Its lock guards it alone and is taken last.
type projectScopeState struct {
	mu sync.Mutex
	// failed lists the sessions whose last check failed, by key, with their
	// Provider; the Provider's projectScope capability reads it.
	failed map[string]string
	// expected is the digest of the whole rule list the Daemon last wrote to
	// a session, so the session.permissions event of that write is told
	// from one of another client.
	expected map[string]string
	// pending lists the sessions to check in the background, with the marker
	// of the block they may hold without their own (a fork's source).
	pending map[string]*scopeMarker
	wake    chan struct{}
	// generation changes with every change of the registry or of a grant;
	// a check that saw it change looks whether its rules are still right.
	generation atomic.Uint64
	// changed is called, without State.mu, when a Provider's status may have
	// changed.
	changed func(provider string)
	// grants lists each root session's grants, as boundary_grants holds them.
	grants map[string][]boundaryGrant
	// owners maps each form of each registered folder to its Project.
	owners map[string]scopeOwner
	// access has what the user allowed each Project, and since when
	// (project_access.go).
	access map[string]map[projectAccess]int64
}

func newProjectScopeState() *projectScopeState {
	return &projectScopeState{failed: map[string]string{}, expected: map[string]string{},
		pending: map[string]*scopeMarker{}, wake: make(chan struct{}, 1), grants: map[string][]boundaryGrant{},
		access: map[string]map[projectAccess]int64{}}
}

// record keeps the result of one check of session key of provider.
func (st *projectScopeState) record(key, provider string, err error) {
	st.mu.Lock()
	_, before := st.failed[key]
	if err != nil {
		st.failed[key] = provider
	} else {
		delete(st.failed, key)
	}
	changed := before != (err != nil) && st.changed != nil
	st.mu.Unlock()
	if changed {
		st.changed(provider)
	}
}

// failing reports whether the last check of any session of provider failed.
func (st *projectScopeState) failing(provider string) bool {
	if st == nil { // a State built by hand in a test
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, owner := range st.failed {
		if owner == provider {
			return true
		}
	}
	return false
}

func (st *projectScopeState) sessionFailed(key string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	_, failed := st.failed[key]
	return failed
}

// queue asks for a background check of the sessions.
func (st *projectScopeState) queue(hint *scopeMarker, keys ...string) {
	if st == nil || len(keys) == 0 {
		return
	}
	st.mu.Lock()
	for _, key := range keys {
		if current, ok := st.pending[key]; !ok || current == nil {
			st.pending[key] = hint
		}
	}
	st.mu.Unlock()
	select {
	case st.wake <- struct{}{}:
	default:
	}
}

// take removes up to n sessions from the background list.
func (st *projectScopeState) take(n int) map[string]*scopeMarker {
	st.mu.Lock()
	defer st.mu.Unlock()
	batch := map[string]*scopeMarker{}
	for _, key := range slices.Sorted(maps.Keys(st.pending)) {
		if len(batch) == n {
			break
		}
		batch[key] = st.pending[key]
		delete(st.pending, key)
	}
	return batch
}

func (st *projectScopeState) expect(key, digest string) {
	st.mu.Lock()
	st.expected[key] = digest
	st.mu.Unlock()
}

// caused reports whether rules are what the Daemon itself last wrote to key.
func (st *projectScopeState) caused(key string, rules []scopeRule) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.expected[key] == scopeDigest(rules)
}

func (st *projectScopeState) forget(key string) {
	if st == nil {
		return
	}
	st.mu.Lock()
	delete(st.failed, key)
	delete(st.expected, key)
	delete(st.pending, key)
	st.mu.Unlock()
}

// scopeSession is what a check read of a Native session.
type scopeSession struct {
	rules    []any // as Native holds them, written back as they are
	view     []scopeRule
	metadata obj
	marker   scopeMarker
	marked   bool
	updated  int64 // when it last changed, for Native
}

func readScopeSession(m obj) scopeSession {
	rules := rows(m["permissions"])
	view := make([]scopeRule, len(rules))
	for i, rule := range rules {
		view[i] = scopeRuleOf(rule)
	}
	marker, marked := scopeMarkerOf(m["metadata"])
	updated, _ := object(m["time"])["updated"].(float64)
	return scopeSession{rules: rules, view: view, metadata: object(m["metadata"]), marker: marker, marked: marked, updated: int64(updated)}
}

// holds reports whether the session's rules end with the block want, and its
// marker names that block.
func (c scopeSession) holds(want scopeMarker) bool {
	n := len(c.view)
	return c.marked && c.marker == want && want.Count <= n && scopeDigest(c.view[n-want.Count:]) == want.Digest
}

// foreign is the session's rules without the Daemon's block: the block its
// marker names, wherever another client has moved it, or else the block of
// the session it was forked from (hint). Without either, rules equal to one
// of the new block are dropped so that they are not kept twice.
func (c scopeSession) foreign(hint *scopeMarker, block []scopeRule) []any {
	var markers []scopeMarker
	if c.marked {
		markers = append(markers, c.marker)
	}
	if hint != nil {
		markers = append(markers, *hint)
	}
	for _, m := range markers {
		if m.Count == 0 || m.Count > len(c.view) {
			continue
		}
		for i := len(c.view) - m.Count; i >= 0; i-- {
			if scopeDigest(c.view[i:i+m.Count]) == m.Digest {
				return slices.Concat(c.rules[:i], c.rules[i+m.Count:])
			}
		}
	}
	ours := map[scopeRule]bool{}
	for _, rule := range block {
		ours[rule] = true
	}
	kept := []any{}
	for i, rule := range c.rules {
		if !ours[c.view[i]] {
			kept = append(kept, rule)
		}
	}
	return kept
}

// projectScopeRules is the block that row, a session of p, should hold now.
func (s *State) projectScopeRules(p *Provider, row Session) []scopeRule {
	s.mu.Lock()
	registry := s.scopeRegistryLocked()
	root := s.rootSessionLocked(row)
	s.mu.Unlock()
	st := s.projectScope
	return scopeRules(registry, row.Project, scopeAccess{use: st.usable(row.Project), grants: st.applied(storedKey(row.StorageScope, root)), named: p.Protocol == protocolClaude})
}

// rootSessionLocked is the key of the session row descends from (row's own
// when it has no parent the Daemon knows). Called with s.mu held.
func (s *State) rootSessionLocked(row Session) string {
	key := row.Key
	for range 16 {
		if row.ParentNative == "" {
			break
		}
		parent, ok := s.sessions[row.Provider+"~"+row.ParentNative]
		if !ok {
			break
		}
		row, key = parent, parent.Key
	}
	return key
}

// ensureProjectScope checks the boundary rules of row (see the top of this
// file) and writes them when they are not what they should be now. p is
// scoped to row's workspace. hint is the marker of a block row may hold
// without its own (the source of a fork). The result is recorded for the
// Provider's projectScope capability and the queue's blocked reason.
func (s *State) ensureProjectScope(ctx context.Context, p *Provider, row Session, hint *scopeMarker) error {
	if !projectScopeEnforced(p, row) {
		return nil
	}
	if p.Management != "external" && s.savedGrants.status(p.ID) == "open" {
		s.savedGrants.queue(p.ID) // removed before the turn where it can be
	}
	err := s.applyProjectScope(ctx, p, row, hint)
	s.projectScope.record(row.Key, p.ID, err)
	if err != nil {
		log.Printf("project scope of %s: %v", row.Key, err)
		return fmt.Errorf("%w (%v)", errProjectScopeUnverified, err)
	}
	return nil
}

func (s *State) applyProjectScope(ctx context.Context, p *Provider, row Session, hint *scopeMarker) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	read := func() (scopeSession, error) {
		raw, err := p.call(ctx, "GET", p.sessionPath(row.Native), nil)
		if err != nil {
			return scopeSession{}, err
		}
		m := object(p.unwrap(raw))
		if str(m["id"]) != row.Native || p.sessionDirectory(m) != p.workspace {
			return scopeSession{}, errors.New("the Native session is not the one of this workspace")
		}
		return readScopeSession(m), nil
	}
	for ctx.Err() == nil {
		generation := s.projectScope.generation.Load()
		active := p.verifyScopeHook(ctx)
		// The block that the session has to hold at this moment.
		wanted := func() []scopeRule {
			if active {
				return []scopeRule{}
			}
			return s.projectScopeRules(p, row)
		}
		block := wanted()
		want := markerOf(block)
		current, err := read()
		if err != nil {
			return err
		}
		if !current.holds(want) {
			// A hook replaces the last wildcard block with no Native rules.
			// PATCH null leaves it in place on some OpenCode versions.
			next := nonNilSlice(current.foreign(hint, block))
			for _, rule := range block {
				next = append(next, rule.native())
			}
			metadata := maps.Clone(current.metadata)
			if metadata == nil {
				metadata = obj{}
			}
			metadata["ezCodeScope"] = want.native()
			written := make([]scopeRule, len(next))
			for i, rule := range next {
				written[i] = scopeRuleOf(rule)
			}
			s.projectScope.expect(row.Key, scopeDigest(written))
			if err := s.ownWrite(ctx, row.storedKey(), current.updated, func() (int64, error) {
				// Native replaces both lists whole (2.2.5, 2.4.3 and 2.5.1).
				if _, err := p.call(ctx, "PATCH", p.sessionPath(row.Native), obj{"permissions": next, "metadata": metadata}); err != nil {
					return 0, err
				}
				current, err = read()
				return current.updated, err
			}); err != nil {
				return err
			}
			if !current.holds(want) || !slices.Equal(current.view, written) {
				return errors.New("Native did not keep the rules it was sent")
			}
		}
		// Most of what changes meanwhile is about other Projects, and with the
		// hook none of it is in the rules. The check starts over only when the
		// session has to hold something else by now.
		if s.projectScope.generation.Load() == generation || markerOf(wanted()) == want {
			if p.scopeHook != nil {
				old, known := p.scopeHook.active.Swap(p.workspaceID, active)
				if !known || old != active {
					s.mu.Lock()
					s.emit("", "boundary", obj{"project": row.Project})
					s.mu.Unlock()
				}
			}
			return nil
		}
	}
	return errors.New("the registry or the grants kept changing")
}

// loadScopeState reads what was stored about the boundary when the Daemon
// starts: the grants, the consents, and the times of its own writes.
func (s *State) loadScopeState(ctx context.Context) error {
	for _, load := range []func(context.Context) error{s.loadBoundaryGrants, s.loadProjectAccess, s.loadOwnWrites} {
		if err := load(ctx); err != nil {
			return err
		}
	}
	return nil
}

// projectScopeCreate is the block and its marker for the body of a new
// session of project, or nil when the Daemon keeps none there.
func (s *State) projectScopeCreate(p *Provider, project string) []scopeRule {
	if !projectScopeEnforced(p, Session{}) {
		return nil
	}
	if p.hasScopeHook() {
		return []scopeRule{}
	}
	return s.projectScopeRules(p, Session{Project: project})
}

// projectScopeCreated records a session created with block in its body:
// verified when Native shows it as sent, otherwise checked again in the
// background (its first prompt checks it in any case).
func (s *State) projectScopeCreated(p *Provider, key string, m obj, block []scopeRule) {
	if block == nil {
		return
	}
	if readScopeSession(m).holds(markerOf(block)) {
		s.projectScope.record(key, p.ID, nil)
		return
	}
	s.projectScope.queue(nil, key)
}

// projectScopeChangedLocked is called with s.mu held after the registry
// changed: every session the Daemon keeps rules in is checked again.
func (s *State) projectScopeChangedLocked() {
	if s.projectScope == nil {
		return
	}
	s.projectScope.generation.Add(1)
	s.projectScope.index(s.scopeRegistryLocked())
	s.queueProjectScopeLocked(func(Session) bool { return true })
	s.queueSavedGrantsLocked()
}

// queueProjectScopeLocked queues a background check of the sessions that
// match. Called with s.mu held.
func (s *State) queueProjectScopeLocked(match func(Session) bool) {
	var keys []string
	for key, row := range s.sessions {
		if p := s.providers[row.Provider]; p != nil && projectScopeEnforced(p, row) && !row.Archived && match(row) {
			keys = append(keys, key)
		}
	}
	s.projectScope.queue(nil, keys...)
}

// projectScopeEvent handles session.permissions: rules the Daemon did not
// write are checked again.
func (s *State) projectScopeEvent(p *Provider, id string, permissions []any) {
	if !p.boundary || id == "" {
		return
	}
	key := p.ID + "~" + id
	view := make([]scopeRule, len(permissions))
	for i, rule := range permissions {
		view[i] = scopeRuleOf(rule)
	}
	if s.projectScope.caused(key, view) {
		return
	}
	s.mu.Lock()
	_, known := s.sessions[key]
	s.mu.Unlock()
	if known {
		s.projectScope.queue(nil, key)
	}
}

// sweepProjectScope checks the queued sessions in the background, a few at a
// time, until ctx ends.
func (s *State) sweepProjectScope(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.projectScope.wake:
		}
		for ctx.Err() == nil {
			batch := s.projectScope.take(4)
			if len(batch) == 0 {
				break
			}
			var wg sync.WaitGroup
			for key, hint := range batch {
				wg.Go(func() { s.recheckProjectScope(ctx, key, hint) })
			}
			wg.Wait()
		}
	}
}

// recheckProjectScope checks one session in the background.
func (s *State) recheckProjectScope(ctx context.Context, key string, hint *scopeMarker) {
	if scoped, row := s.projectScopeTarget(key); scoped != nil {
		_ = s.ensureProjectScope(ctx, scoped, row, hint)
	}
}

// checkProjectScope checks the session key now (a scheduled run, before it
// is queued). A session whose Provider is not running is left to the check
// before its turn.
func (s *State) checkProjectScope(ctx context.Context, key string) error {
	if scoped, row := s.projectScopeTarget(key); scoped != nil {
		return s.ensureProjectScope(ctx, scoped, row, nil)
	}
	return nil
}

// projectScopeTarget is the session key and its Provider scoped to its
// workspace, or nil when the Provider is not running or may not be asked
// about the workspace.
func (s *State) projectScopeTarget(key string) (*Provider, Session) {
	s.mu.Lock()
	row, ok := s.sessions[key]
	var scoped *Provider
	if ok {
		ws, found := s.projects[row.Project].workspace(row.Workspace)
		p := s.providers[row.Provider]
		c := s.controls[row.Provider]
		if found && p != nil && c != nil && c.lifecycle == "running" && s.health[row.Provider].API {
			scoped = p.inWorkspace(row.Project, ws)
		}
	}
	s.mu.Unlock()
	if scoped == nil || scoped.configUntrusted() {
		return nil, row
	}
	return scoped, row
}

// projectScopeStatus is the Provider's projectScope capability: "applied"
// when its binary is an official pinned one, whose behaviour the scope suite
// verified, its saved grants were read and open no other Project, and no
// check of its sessions failed; "open" while a saved grant opens another
// Project (boundary_saved.go); "unverified" otherwise. With the reason.
func (s *State) projectScopeStatus(p *Provider) (string, string) {
	switch {
	case !p.boundary:
		return "unverified", "Provider가 실행 중일 때 확인합니다."
	case plainACP(p.Protocol):
		return "unverified", "이 CLI에는 Project 경계 규칙을 전달할 방법이 없습니다. CLI의 실행 모드와 권한 요청으로 확인하세요."
	case !p.upstream && p.Protocol == protocolClaude:
		return "unverified", "Claude Code " + claudeVerified + "에서만 적용을 확인했습니다."
	case p.Protocol == protocolCodex:
		return "unverified", "Codex에는 Project 경계 규칙을 적용할 수 없습니다. 선택한 모드의 샌드박스와 승인이 접근 범위를 정합니다."
	case !p.securityBoundaryTrusted() && keepsSessionFiles(p.Protocol):
		return "unverified", "지원 범위 밖의 버전에서는 Project 경계 규칙 적용을 확인하지 못했습니다."
	case !p.securityBoundaryTrusted():
		if p.trustRevokedReason != "" {
			return "unverified", p.trustRevokedReason
		}
		if p.scopeHook != nil {
			return "unverified", "이 OpenCode 배포판은 자동 검증 대상이 아닙니다. 경로별 검사 상태는 프로젝트 설정에서 확인하세요."
		}
		return "unverified", "공식 배포 파일로 확인한 OpenCode에서만 자동 확인됩니다. 비고정 바이너리는 Provider 설정에서 보안 경계 적용 신뢰를 켜면 활성화됩니다."
	case s.savedGrants.status(p.ID) == "open":
		return "open", "저장된 ‘계속 허용’이 다른 Project의 경로를 열어 두었습니다. Project 설정에서 취소할 수 있습니다."
	case s.savedGrants.status(p.ID) == "unknown":
		return "unverified", "저장된 ‘계속 허용’을 아직 확인하지 못했습니다."
	case s.projectScope.failing(p.ID):
		return "unverified", "일부 세션에 Project 경계 규칙을 적용하지 못했습니다. 그 세션에는 프롬프트를 보내지 않습니다."
	}
	return "applied", ""
}

// providerCapabilities is p's capabilities with the ones the Daemon decides
// beside Native. Called with s.mu held.
func (s *State) providerCapabilities(p *Provider) providerCapabilities {
	capabilities := p.nativeCapabilities()
	status, reason := s.projectScopeStatus(p)
	capabilities.ProjectScope = status
	if reason != "" {
		capabilities.Reasons["projectScope"] = reason
	}
	return capabilities
}
