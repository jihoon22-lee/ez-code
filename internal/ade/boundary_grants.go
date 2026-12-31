package ade

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Approvals at the Project boundary.
//
// A permission request OpenCode raises because of the Daemon's ask rules
// (external_directory inside a Workspace of another registered Project, or
// shell for a command whose text names one, see project_scope.go) is marked
// Boundary "project" with that Project's name.
// An active hook also supports the directed consent in project_grants.go.
// Otherwise it is answered once, for this session, or rejected. OpenCode's own
// "always" would save a grant for every session of the OpenCode project, so
// it is not offered for it and is refused (400). Every other request is
// left exactly as it was.
//
// "이 세션에서 허용" (decision "session") writes a row to boundary_grants for
// the session's root session, then writes the grant into the rules of the
// asking session and of its root, reads both back, and only then answers
// the request once. When a step fails nothing is answered, the row is taken
// back and the request stays pending. A grant holds for the root session and
// the sessions descending from it until it is revoked, which writes the
// rules again without it. For a shell request the grant is not OpenCode's
// pattern to save (that is the command's, "cat *"): it is one grant of
// shell commands, "*<folder>*", for each folder of another Project the
// command names.
//
// A grant keeps the permission it answers (Action), taken from the request,
// never from the look of its pattern: a shell grant comes only from a shell
// request, and an external_directory grant only opens the folder its pattern
// starts with, an absolute one, as OpenCode reads it (literalDirectory).

// boundaryGrantLimit is how many grants a root session may hold.
const boundaryGrantLimit = 64

// boundaryGrantStored is set by the package's tests to change the registry
// between the check of a new grant and its use. It is nil in a running
// Daemon.
var boundaryGrantStored func()

var (
	errBoundaryGrantLimit = errors.New("이 세션에서 허용한 경계가 너무 많습니다. 경계 허용 목록에서 필요 없는 항목을 취소한 뒤 다시 시도하세요.")
	errBoundaryGrant      = errors.New("이 세션에 허용을 적용하지 못해 요청에 답하지 않았습니다. 요청은 그대로 남아 있습니다.")
)

// boundaryGrant is one grant the user gave a session to reach into another
// Project: an OpenCode request pattern that the root session Session and
// the sessions descending from it may use without asking again.
type boundaryGrant struct {
	ID        string `json:"id"`
	Session   string `json:"session"`
	Origin    string `json:"origin"`
	Project   string `json:"project"`
	Workspace string `json:"workspace"`
	Target    string `json:"target"`
	// Action is the permission of the request the grant answered:
	// external_directory, whose Pattern is OpenCode's pattern for a folder
	// ("<folder>/*"), or shell, whose Pattern is "*<folder>*" for a
	// registered folder (shellGrantPattern).
	Action  string `json:"action"`
	Pattern string `json:"pattern"`
	Created int64  `json:"created"`
	// Invalid says why the grant no longer applies, after the registry
	// changed under it; such a grant stays in the ledger as 무효.
	Invalid string `json:"invalid,omitempty"`
}

// scopeGrant is a grant as the rules apply it: the permission and the
// pattern.
type scopeGrant struct{ action, pattern string }

// These session grants are checked per path in the hook only. A fallback
// to Native rules must never turn one into a wildcard allow of a subtree.
const (
	hookFiles = "scope-v2-files"
	hookShell = "scope-v2-shell"
)

func (g boundaryGrant) grant() scopeGrant { return scopeGrant{g.Action, g.Pattern} }

// applied lists the grants of the root session root that apply, oldest
// first.
func (st *projectScopeState) applied(root string) []scopeGrant {
	if st == nil {
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	var out []scopeGrant
	for _, grant := range st.grants[root] {
		if grant.Invalid == "" {
			out = append(out, grant.grant())
		}
	}
	return out
}

// dropGrants forgets the grants of a root session whose rows were purged.
func (st *projectScopeState) dropGrants(root string) {
	st.mu.Lock()
	delete(st.grants, root)
	st.mu.Unlock()
	st.generation.Add(1)
}

func (st *projectScopeState) grantsOf(root string) []boundaryGrant {
	st.mu.Lock()
	defer st.mu.Unlock()
	return slices.Clone(st.grants[root])
}

// loadBoundaryGrants reads the ledger when the Daemon starts.
func (s *State) loadBoundaryGrants(ctx context.Context) error {
	rows, err := s.registry.db.QueryContext(ctx, "SELECT id,session,origin,project,workspace,target,action,pattern,created FROM boundary_grants ORDER BY created,id")
	if err != nil {
		return err
	}
	defer rows.Close()
	grants := map[string][]boundaryGrant{}
	for rows.Next() {
		var g boundaryGrant
		if err := rows.Scan(&g.ID, &g.Session, &g.Origin, &g.Project, &g.Workspace, &g.Target, &g.Action, &g.Pattern, &g.Created); err != nil {
			return err
		}
		grants[g.Session] = append(grants[g.Session], g)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.projectScope.mu.Lock()
	s.projectScope.grants = grants
	s.projectScope.mu.Unlock()
	s.projectScope.revalidate()
	return nil
}

// scopeOwner is the registered Project a folder form belongs to.
type scopeOwner struct{ id, name, workspace, directory string }

// index records which Project each form of each registered folder belongs
// to, for the classification of requests. Called after the registry changed.
func (st *projectScopeState) index(registry []scopeProject) {
	index := map[string]scopeOwner{}
	for _, entry := range registry {
		name := entry.name
		if name == "" {
			name = entry.id
		}
		for _, directory := range entry.directories {
			owner := scopeOwner{entry.id, name, entry.workspaces[directory], directory}
			// An unusual but literal folder name still owns its files. A
			// wildcard in its name must not hand them to the parent.
			if filepath.IsAbs(directory) && directory != "/" {
				index[filepath.Clean(directory)] = owner
			}
			for _, form := range scopeForms(directory) {
				index[form] = owner
			}
		}
	}
	st.mu.Lock()
	st.owners = index
	st.pruneAccessLocked(registry)
	st.revalidateLocked()
	st.mu.Unlock()
	st.generation.Add(1)
}

// ownerOf is the Project of the nearest registered folder at or above
// directory, in either of the folder's forms.
func (st *projectScopeState) ownerOf(directory string) (scopeOwner, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.ownerOfLocked(directory)
}

func (st *projectScopeState) ownerOfLocked(directory string) (scopeOwner, bool) {
	for at := filepath.Clean(directory); ; at = filepath.Dir(at) {
		if owner, ok := st.owners[at]; ok {
			return owner, true
		}
		if at == filepath.Dir(at) {
			return scopeOwner{}, false
		}
	}
}

// shellGrantPattern is the shell rule, and the grant of shell commands, for
// a registered folder form: any command whose text names it.
func shellGrantPattern(form string) string { return "*" + form + "*" }

// folder is the folder g names, by its action: for external_directory the
// folder its pattern starts with, as OpenCode reads it (literalDirectory);
// for shell the folder between the stars of "*<folder>*". It reports false
// when there is none: an external_directory pattern that does not start
// with an absolute folder ("*", "*<folder>*", "~/…"), a shell pattern of
// another shape, or another action.
func (g scopeGrant) folder() (string, bool) {
	switch g.action {
	case hookFiles:
		dir, ok := strings.CutSuffix(g.pattern, "/*")
		return dir, ok && literalScopeDirectory(dir)
	case "external_directory":
		if !filepath.IsAbs(g.pattern) {
			return "", false
		}
		return literalDirectory(g.pattern), true
	case "shell", hookShell:
		inner, prefixed := strings.CutPrefix(g.pattern, "*")
		folder, suffixed := strings.CutSuffix(inner, "*")
		if !prefixed || !suffixed || !literalScopeDirectory(folder) {
			return "", false
		}
		return folder, true
	}
	return "", false
}

// commandFormsLocked lists the folder forms of other Projects (not project)
// that the text of a shell request names, in order.
func (st *projectScopeState) commandFormsLocked(commands []string, project string) []string {
	var forms []string
	for _, form := range slices.Sorted(maps.Keys(st.owners)) {
		if st.owners[form].id != project && slices.ContainsFunc(commands, func(c string) bool { return strings.Contains(c, form) }) {
			forms = append(forms, form)
		}
	}
	return forms
}

// grantsFor are the grants "이 세션에서 허용" gives for request, of the
// request's own permission: for external_directory its patterns to save,
// for shell a grant of shell commands for each folder of another Project
// the command names, and none for any other.
func (st *projectScopeState) grantsFor(request AttentionRequest, project string) []scopeGrant {
	if request.BoundaryTarget != nil {
		return []scopeGrant{request.sessionGrant()}
	}
	var grants []scopeGrant
	switch request.Title {
	case "external_directory":
		for _, pattern := range request.SaveResources {
			grants = append(grants, scopeGrant{"external_directory", pattern})
		}
	case "shell":
		st.mu.Lock()
		defer st.mu.Unlock()
		for _, form := range st.commandFormsLocked(request.Resources, project) {
			grants = append(grants, scopeGrant{"shell", shellGrantPattern(form)})
		}
	}
	return grants
}

// literalDirectory is the folder an OpenCode request pattern names before
// its first wildcard: "<dir>/*" names dir. A pattern without an absolute
// folder before its first wildcard ("*", the resource of a command OpenCode
// could not read) names the root: it can reach every folder.
func literalDirectory(pattern string) string {
	literal := pattern
	if cut := strings.IndexAny(pattern, "*?"); cut >= 0 {
		literal = pattern[:cut]
		if !strings.HasSuffix(literal, "/") {
			literal = filepath.Dir(literal)
		}
	}
	if !filepath.IsAbs(literal) {
		return string(filepath.Separator)
	}
	return filepath.Clean(literal)
}

// below reports whether form lies inside directory.
func below(form, directory string) bool {
	if directory == string(filepath.Separator) {
		return form != directory
	}
	return strings.HasPrefix(form, directory+string(filepath.Separator))
}

// crossingsLocked adds to names the other Projects whose registered folders
// pattern can reach although the user has not let project use them: the
// Project of the nearest registered folder at or above the folder it names,
// and every Project with a registered folder below it.
func (st *projectScopeState) crossingsLocked(pattern, project string, names []string) []string {
	directory := literalDirectory(pattern)
	add := func(owner scopeOwner) {
		if owner.id != project && !st.allowedLocked(project, owner.id, accessUse) && !slices.Contains(names, owner.name) {
			names = append(names, owner.name)
		}
	}
	if owner, found := st.ownerOfLocked(directory); found {
		add(owner)
	}
	for _, form := range slices.Sorted(maps.Keys(st.owners)) {
		if below(form, directory) {
			add(st.owners[form])
		}
	}
	return names
}

// classify marks request, of a session of project, when a pattern it would
// allow (its resources) or save reaches a registered folder of another
// Project (see the top of this file). Such a request is never offered
// "always"; "session" only when every pattern to save is grantable.
func (st *projectScopeState) classify(request *AttentionRequest, project string) {
	if st == nil || request.Kind != "permission" || request.Title != "external_directory" && request.Title != "shell" {
		return
	}
	grants := st.grantsFor(*request, project)
	st.mu.Lock()
	var names []string
	if request.Title == "shell" {
		// The command's text, as the shell rules match it.
		for _, form := range st.commandFormsLocked(request.Resources, project) {
			if name := st.owners[form].name; !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	} else {
		for _, pattern := range slices.Concat(request.Resources, request.SaveResources) {
			names = st.crossingsLocked(pattern, project, names)
		}
	}
	grantable := len(grants) != 0 && !slices.ContainsFunc(grants, func(g scopeGrant) bool {
		return st.grantProblemLocked(g, project, "") != ""
	})
	st.mu.Unlock()
	if len(names) == 0 {
		return
	}
	if len(names) > 3 {
		names = append(names[:3], fmt.Sprintf("외 %d개", len(names)-3))
	}
	request.Boundary, request.BoundaryProject = "project", strings.Join(names, ", ")
	switch {
	case !slices.Contains(request.Decisions, "once"):
		request.Decisions = []string{"reject"} // "session" is answered as once
	case grantable:
		request.Decisions = []string{"once", "session", "reject"}
	default:
		request.Decisions = []string{"once", "reject"}
	}
}

// grantable reports whether "이 세션에서 허용" may give g to a session of
// project (see grantProblemLocked).
func (st *projectScopeState) grantable(g scopeGrant, project string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.grantProblemLocked(g, project, "") == ""
}

// grantProblemLocked says why g may not be, or no longer is, granted to a
// session of project: it must name a folder (scopeGrant.folder) whose
// nearest registered folder belongs to another Project (target, when
// given), and no Workspace of a third Project may lie inside that folder
// (the grant would open it too). "" when it may.
func (st *projectScopeState) grantProblemLocked(g scopeGrant, project, target string) string {
	directory, named := g.folder()
	if !named {
		return "허용한 경로가 폴더 하나를 가리키지 않습니다."
	}
	owner, found := st.ownerOfLocked(directory)
	if !found || owner.id == project || target != "" && owner.id != target {
		return "허용한 경로가 더 이상 그 Project의 Workspace가 아닙니다."
	}
	if g.action == hookShell || g.action == hookFiles {
		// The hook checks the deepest owner on every use. A nested third
		// project is neither covered by nor a reason to invalidate this grant.
		return ""
	}
	for _, form := range slices.Sorted(maps.Keys(st.owners)) {
		if other := st.owners[form]; below(form, directory) && other.id != owner.id && other.id != project {
			return "허용한 경로 안에 다른 Project ‘" + other.name + "’의 Workspace가 등록되었습니다."
		}
	}
	return ""
}

// revalidate decides again, after the registry changed or the ledger was
// read, which grants still apply: a grant stops applying, and shows as 무효
// with the reason, once its folder no longer belongs to the Project it was
// given for or another Project's Workspace lies inside it.
func (st *projectScopeState) revalidate() {
	st.mu.Lock()
	st.revalidateLocked()
	st.mu.Unlock()
	st.generation.Add(1)
}

func (st *projectScopeState) revalidateLocked() {
	for _, grants := range st.grants {
		for i := range grants {
			grants[i].Invalid = st.grantProblemLocked(grants[i].grant(), grants[i].Project, grants[i].Target)
		}
	}
}

// grantBoundary answers "이 세션에서 허용" for request, asked by the session
// key in p's workspace, up to the reply: ledger, rules of the asking session
// and of its root, read back. It returns errBoundaryGrantLimit or
// errBoundaryGrant, after taking back whatever it wrote.
func (s *State) grantBoundary(ctx context.Context, p *Provider, key string, request AttentionRequest) error {
	s.mu.Lock()
	row, ok := s.sessions[key]
	root := s.rootSessionLocked(row)
	owner := storedKey(row.StorageScope, root)
	s.mu.Unlock()
	if !ok {
		return errBoundaryGrant
	}
	st := s.projectScope
	grants := st.grantsFor(request, row.Project)
	if len(st.grantsOf(owner))+len(grants) > boundaryGrantLimit {
		return errBoundaryGrantLimit
	}
	now := time.Now().UnixMilli()
	var added []boundaryGrant
	for _, g := range grants {
		if !st.grantable(g, row.Project) {
			return errBoundaryGrant
		}
		folder, _ := g.folder()
		target, _ := st.ownerOf(folder)
		if t := request.BoundaryTarget; t != nil && (t.Project != target.id || t.Workspace != target.workspace) {
			return errBoundaryGrant
		}
		added = append(added, boundaryGrant{ID: "bg_" + token()[:24], Session: owner, Origin: key, Project: row.Project,
			Workspace: row.Workspace, Target: target.id, Action: g.action, Pattern: g.pattern, Created: now})
	}
	if err := s.storeBoundaryGrants(ctx, added); err != nil {
		return errBoundaryGrant
	}
	if boundaryGrantStored != nil {
		boundaryGrantStored()
	}
	// Decided again under the lock that applies the grants, against the
	// registry as it is now: it may have changed since the check above, and
	// a change made after this sees them (revalidate).
	st.mu.Lock()
	void := false
	for i := range added {
		added[i].Invalid = st.grantProblemLocked(added[i].grant(), added[i].Project, added[i].Target)
		void = void || added[i].Invalid != ""
	}
	if !void {
		st.grants[owner] = append(st.grants[owner], added...)
	}
	st.mu.Unlock()
	if void {
		_ = s.dropBoundaryGrants(context.WithoutCancel(ctx), owner, added)
		return errBoundaryGrant
	}
	st.generation.Add(1)
	err := s.ensureProjectScope(ctx, p, row, nil)
	if err == nil && request.BoundaryTarget != nil && !s.validProjectTarget(p, request) {
		err = errBoundaryGrant
	}
	rootScoped, rootRow := s.projectScopeTarget(root)
	if err == nil && root != key {
		if rootScoped == nil {
			err = errBoundaryGrant
		} else {
			err = s.ensureProjectScope(ctx, rootScoped, rootRow, nil)
		}
	}
	if err == nil {
		s.boundaryChanged(root)
		return nil
	}
	// Take the grant back out of the ledger and of whichever session
	// already holds it; what cannot be written now is checked again in the
	// background and before the next turn.
	_ = s.dropBoundaryGrants(context.WithoutCancel(ctx), owner, added)
	_ = s.ensureProjectScope(context.WithoutCancel(ctx), p, row, nil)
	if root != key && rootScoped != nil {
		_ = s.ensureProjectScope(context.WithoutCancel(ctx), rootScoped, rootRow, nil)
	}
	st.queue(nil, key, root)
	return errBoundaryGrant
}

func (s *State) storeBoundaryGrants(ctx context.Context, grants []boundaryGrant) error {
	tx, err := s.registry.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, g := range grants {
		if _, err := tx.ExecContext(ctx, "INSERT INTO boundary_grants(id,session,origin,project,workspace,target,action,pattern,created) VALUES(?,?,?,?,?,?,?,?,?)",
			g.ID, g.Session, g.Origin, g.Project, g.Workspace, g.Target, g.Action, g.Pattern, g.Created); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// dropBoundaryGrants removes grants of root from the ledger and the rules
// the Daemon computes; the sessions are written again by the caller.
func (s *State) dropBoundaryGrants(ctx context.Context, root string, grants []boundaryGrant) error {
	var ids []string
	for _, g := range grants {
		if _, err := s.registry.db.ExecContext(ctx, "DELETE FROM boundary_grants WHERE id=? AND session=?", g.ID, root); err != nil {
			return err
		}
		ids = append(ids, g.ID)
	}
	st := s.projectScope
	st.mu.Lock()
	st.grants[root] = slices.DeleteFunc(st.grants[root], func(g boundaryGrant) bool { return slices.Contains(ids, g.ID) })
	if len(st.grants[root]) == 0 {
		delete(st.grants, root)
	}
	st.mu.Unlock()
	st.generation.Add(1)
	return nil
}

// revokeBoundary takes the grant id back from the root session of key and
// writes the rules of the root and of every session the Daemon knows to
// descend from it. It reports false when the root holds no such grant.
func (s *State) revokeBoundary(ctx context.Context, key, id string) (bool, error) {
	s.mu.Lock()
	row, ok := s.sessions[key]
	root := s.rootSessionLocked(row)
	owner := storedKey(row.StorageScope, root)
	s.mu.Unlock()
	if !ok {
		return false, nil
	}
	var grant []boundaryGrant
	for _, g := range s.projectScope.grantsOf(owner) {
		if g.ID == id {
			grant = append(grant, g)
		}
	}
	if len(grant) == 0 {
		return false, nil
	}
	if err := s.dropBoundaryGrants(ctx, owner, grant); err != nil {
		return true, err
	}
	s.boundaryChanged(root)
	s.mu.Lock()
	var family []string
	for k, r := range s.sessions {
		if k == root || s.rootSessionLocked(r) == root {
			family = append(family, k)
		}
	}
	s.mu.Unlock()
	slices.Sort(family)
	var failed error
	for _, k := range family {
		scoped, r := s.projectScopeTarget(k)
		if scoped == nil {
			if k == root {
				failed = errProjectScopeUnverified
			}
			continue
		}
		if err := s.ensureProjectScope(ctx, scoped, r, nil); err != nil {
			s.projectScope.queue(nil, k)
			if k == root {
				failed = err
			}
		}
	}
	return true, failed
}

// boundaryChanged tells the browsers that the grants of root changed.
func (s *State) boundaryChanged(root string) {
	s.mu.Lock()
	s.emit("", "boundary", obj{"session": root})
	s.mu.Unlock()
}

// boundaryGrantView is a grant as the header chip lists it.
type boundaryGrantView struct {
	boundaryGrant
	TargetName  string `json:"targetName"`
	OriginTitle string `json:"originTitle"`
}

func (s *State) boundaryRoutes(mux *http.ServeMux) {
	s.projectGrantRoutes(mux)
	s.projectAccessRoutes(mux)
	mux.HandleFunc("GET /api/sessions/{key}/boundary/grants", func(w http.ResponseWriter, r *http.Request) {
		row, p := s.sessionLookup(w, r)
		if p == nil {
			return
		}
		s.mu.Lock()
		root := s.rootSessionLocked(row)
		owner := storedKey(row.StorageScope, root)
		grants := s.projectScope.grantsOf(owner)
		out := make([]boundaryGrantView, 0, len(grants))
		for _, g := range grants {
			g.Session = root
			view := boundaryGrantView{boundaryGrant: g, TargetName: s.projects[g.Target].Name, OriginTitle: s.sessions[g.Origin].Title}
			out = append(out, view)
		}
		s.mu.Unlock()
		writeJSON(w, obj{"session": root, "limit": boundaryGrantLimit, "grants": out})
	})
	mux.HandleFunc("DELETE /api/sessions/{key}/boundary/grants/{id}", func(w http.ResponseWriter, r *http.Request) {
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
		row, p := s.sessionLookup(w, r)
		if p == nil {
			return
		}
		current, release := s.admit(w, p.ID)
		if current == nil {
			return
		}
		defer release()
		found, err := s.revokeBoundary(r.Context(), row.Key, r.PathValue("id"))
		switch {
		case !found:
			http.Error(w, "이미 취소되었거나 없는 허용입니다.", http.StatusNotFound)
		case errors.Is(err, errProjectScopeUnverified):
			// The grant is gone from the ledger; the session is not sent to
			// until its rules are verified without it.
			refuseWithCode(w, codeProjectScopeUnverified, errProjectScopeUnverified.Error(), http.StatusConflict)
		case err != nil:
			http.Error(w, "허용을 취소하지 못했습니다. 다시 시도하세요.", http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
}
