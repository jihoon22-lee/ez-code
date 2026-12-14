package ade

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Approvals at the Project boundary.
//
// A permission request OpenCode raises because of the Daemon's ask rules
// (external_directory inside a Workspace of another registered Project, see
// project_scope.go) is marked Boundary "project" with that Project's name.
// It is answered once, for this session, or rejected; OpenCode's own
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
// rules again without it.

// boundaryGrantLimit is how many grants a root session may hold.
const boundaryGrantLimit = 64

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
	Pattern   string `json:"pattern"`
	Created   int64  `json:"created"`
}

// patterns lists the grants of the root session root, oldest first.
func (st *projectScopeState) patterns(root string) []string {
	if st == nil {
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	var out []string
	for _, grant := range st.grants[root] {
		out = append(out, grant.Pattern)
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
	rows, err := s.registry.db.QueryContext(ctx, "SELECT id,session,origin,project,workspace,target,pattern,created FROM boundary_grants ORDER BY created,id")
	if err != nil {
		return err
	}
	defer rows.Close()
	grants := map[string][]boundaryGrant{}
	for rows.Next() {
		var g boundaryGrant
		if err := rows.Scan(&g.ID, &g.Session, &g.Origin, &g.Project, &g.Workspace, &g.Target, &g.Pattern, &g.Created); err != nil {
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
	return nil
}

// scopeOwner is the registered Project a folder form belongs to.
type scopeOwner struct{ id, name string }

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
			for _, form := range scopeForms(directory) {
				index[form] = scopeOwner{entry.id, name}
			}
		}
	}
	st.mu.Lock()
	st.owners = index
	st.mu.Unlock()
}

// ownerOf is the Project of the nearest registered folder at or above
// directory, in either of the folder's forms.
func (st *projectScopeState) ownerOf(directory string) (scopeOwner, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for at := filepath.Clean(directory); ; at = filepath.Dir(at) {
		if owner, ok := st.owners[at]; ok {
			return owner, true
		}
		if at == filepath.Dir(at) {
			return scopeOwner{}, false
		}
	}
}

// literalDirectory is the folder an OpenCode request pattern names before
// its first wildcard: "<dir>/*" names dir. "*" names none.
func literalDirectory(pattern string) (string, bool) {
	literal := pattern
	if cut := strings.IndexAny(pattern, "*?"); cut >= 0 {
		literal = pattern[:cut]
		if !strings.HasSuffix(literal, "/") {
			literal = filepath.Dir(literal)
		}
	}
	if !filepath.IsAbs(literal) {
		return "", false
	}
	return filepath.Clean(literal), true
}

// classify marks request, of a session of project, when it reaches into a
// Workspace of another registered Project (see the top of this file).
func (st *projectScopeState) classify(request *AttentionRequest, project string) {
	if st == nil || request.Kind != "permission" || request.Title != "external_directory" {
		return
	}
	var names []string
	for _, resource := range request.Resources {
		directory, ok := literalDirectory(resource)
		if !ok {
			continue
		}
		if owner, found := st.ownerOf(directory); found && owner.id != project && !slices.Contains(names, owner.name) {
			names = append(names, owner.name)
		}
	}
	if len(names) == 0 {
		return
	}
	request.Boundary, request.BoundaryProject = "project", strings.Join(names, ", ")
	request.Decisions = []string{"once", "reject"}
	if len(request.SaveResources) != 0 && !slices.ContainsFunc(request.SaveResources, func(pattern string) bool { return !st.grantable(pattern, project) }) {
		request.Decisions = []string{"once", "session", "reject"}
	}
}

// grantable reports whether "이 세션에서 허용" may grant pattern to a session
// of project: it names a folder inside another Project's Workspace, and no
// Workspace of a third Project lies inside that folder (the grant would
// open it too).
func (st *projectScopeState) grantable(pattern, project string) bool {
	directory, ok := literalDirectory(pattern)
	if !ok {
		return false
	}
	owner, found := st.ownerOf(directory)
	if !found || owner.id == project {
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	for form, other := range st.owners {
		if strings.HasPrefix(form, directory+"/") && other.id != owner.id && other.id != project {
			return false
		}
	}
	return true
}

// grantBoundary answers "이 세션에서 허용" for request, asked by the session
// key in p's workspace, up to the reply: ledger, rules of the asking session
// and of its root, read back. It returns errBoundaryGrantLimit or
// errBoundaryGrant, after taking back whatever it wrote.
func (s *State) grantBoundary(ctx context.Context, p *Provider, key string, request AttentionRequest) error {
	s.mu.Lock()
	row, ok := s.sessions[key]
	root := s.rootSessionLocked(row)
	s.mu.Unlock()
	if !ok {
		return errBoundaryGrant
	}
	st := s.projectScope
	if len(st.grantsOf(root))+len(request.SaveResources) > boundaryGrantLimit {
		return errBoundaryGrantLimit
	}
	now := time.Now().UnixMilli()
	var added []boundaryGrant
	for _, pattern := range request.SaveResources {
		directory, _ := literalDirectory(pattern)
		owner, _ := st.ownerOf(directory)
		added = append(added, boundaryGrant{ID: "bg_" + token()[:24], Session: root, Origin: key, Project: row.Project,
			Workspace: row.Workspace, Target: owner.id, Pattern: pattern, Created: now})
	}
	if err := s.storeBoundaryGrants(ctx, added); err != nil {
		return errBoundaryGrant
	}
	st.mu.Lock()
	st.grants[root] = append(st.grants[root], added...)
	st.mu.Unlock()
	st.generation.Add(1)
	err := s.ensureProjectScope(ctx, p, row, nil)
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
	_ = s.dropBoundaryGrants(context.WithoutCancel(ctx), root, added)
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
		if _, err := tx.ExecContext(ctx, "INSERT INTO boundary_grants(id,session,origin,project,workspace,target,pattern,created) VALUES(?,?,?,?,?,?,?,?)",
			g.ID, g.Session, g.Origin, g.Project, g.Workspace, g.Target, g.Pattern, g.Created); err != nil {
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
	s.mu.Unlock()
	if !ok {
		return false, nil
	}
	var grant []boundaryGrant
	for _, g := range s.projectScope.grantsOf(root) {
		if g.ID == id {
			grant = append(grant, g)
		}
	}
	if len(grant) == 0 {
		return false, nil
	}
	if err := s.dropBoundaryGrants(ctx, root, grant); err != nil {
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
	mux.HandleFunc("GET /api/sessions/{key}/boundary/grants", func(w http.ResponseWriter, r *http.Request) {
		row, p := s.sessionLookup(w, r)
		if p == nil {
			return
		}
		s.mu.Lock()
		root := s.rootSessionLocked(row)
		grants := s.projectScope.grantsOf(root)
		out := make([]boundaryGrantView, 0, len(grants))
		for _, g := range grants {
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
