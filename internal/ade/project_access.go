package ade

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

// What the user allowed the sessions of a Project to do with others.
//
// A consent goes one way: from the Project whose sessions work to the one
// whose folders they use. It holds for every Workspace of that Project, also
// one that is added later, and for every session, subagent, scheduled run and
// Provider of the first. A Project that is registered inside of a folder of the
// other one is a Project of its own and is asked about.
//
// The user gives a consent by answering a question, and takes it back in the
// settings of the Project. Nothing an agent, a Surface, a repository or a
// Provider sends can do either. It says who may be reached, not what may be
// done: whether a command runs at all is still asked where it was before.
//
// Unregistering one of the two Projects removes it. A Daemon before v0.15.0
// does not know the table and leaves its rows, which the schema step removes
// the next time (store_schema.go).
const (
	accessUse     = "use"     // files and commands, and all that accessSend is for
	accessSend    = "send"    // contents the user attaches to a prompt
	accessUnknown = "unknown" // commands whose folders nobody can tell, without a target
)

var (
	errProjectAccess = errors.New("허락을 저장하지 못했습니다. 두 프로젝트가 등록돼 있는지 확인하세요.")
	// errAccessUnsaved is for an answer that Native has by then.
	errAccessUnsaved = errors.New("이번 요청만 허용했습니다. 허락을 저장하지 못해 다음에 다시 묻습니다.")
)

// projectAccess is one consent of a Project.
type projectAccess struct{ target, kind string }

// allowed reports whether the user gave project a consent for target.
func (st *projectScopeState) allowed(project, target, kind string) bool {
	if st == nil {
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.allowedLocked(project, target, kind)
}

func (st *projectScopeState) allowedLocked(project, target, kind string) bool {
	_, ok := st.access[project][projectAccess{target, kind}]
	if !ok && kind == accessSend {
		_, ok = st.access[project][projectAccess{target, accessUse}]
	}
	return ok
}

// usable are the Projects whose folders the sessions of project may use.
func (st *projectScopeState) usable(project string) map[string]bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	use := map[string]bool{}
	for given := range st.access[project] {
		if given.kind == accessUse {
			use[given.target] = true
		}
	}
	return use
}

func (s *State) loadProjectAccess(ctx context.Context) error {
	rows, err := s.registry.db.QueryContext(ctx, "SELECT project,target,kind,created FROM project_access")
	if err != nil {
		return err
	}
	defer rows.Close()
	access := map[string]map[projectAccess]int64{}
	for rows.Next() {
		var project string
		var given projectAccess
		var created int64
		if err := rows.Scan(&project, &given.target, &given.kind, &created); err != nil {
			return err
		}
		if access[project] == nil {
			access[project] = map[projectAccess]int64{}
		}
		access[project][given] = created
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.projectScope.mu.Lock()
	s.projectScope.access = access
	s.projectScope.mu.Unlock()
	s.projectScope.generation.Add(1)
	return nil
}

// allowAccess keeps a consent for each of the targets, or for none of them.
// kind accessUnknown has the one target "".
func (s *State) allowAccess(ctx context.Context, project, kind string, targets ...string) error {
	if len(targets) == 0 || slices.Contains(targets, project) || (kind == accessUnknown) != slices.Equal(targets, []string{""}) {
		return errProjectAccess
	}
	tx, err := s.registry.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	if err := saveAccess(ctx, tx, now, project, kind, targets...); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.keepAccess(project, kind, now, targets...)
	return nil
}

// saveAccess writes a consent for each of the targets.
func saveAccess(ctx context.Context, tx *sql.Tx, now int64, project, kind string, targets ...string) error {
	for _, target := range targets {
		// The registration is checked by the statement that writes, since the
		// other Project can be on its way out at the same time.
		result, err := tx.ExecContext(ctx, `INSERT INTO project_access(project,target,kind,created)
			SELECT ?,?,?,? WHERE EXISTS(SELECT 1 FROM projects WHERE id=?) AND (?='' OR EXISTS(SELECT 1 FROM projects WHERE id=?))
			ON CONFLICT(project,target,kind) DO UPDATE SET created=created`, project, target, kind, now, project, target, target)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errProjectAccess
		}
		if kind == accessUse {
			// It is for this as well: one line in the list, and one to take back.
			if _, err := tx.ExecContext(ctx, "DELETE FROM project_access WHERE project=? AND target=? AND kind=?", project, target, accessSend); err != nil {
				return err
			}
		}
	}
	return nil
}

// keepAccess has the consents that were saved hold from now on.
func (s *State) keepAccess(project, kind string, now int64, targets ...string) {
	st := s.projectScope
	st.mu.Lock()
	if st.access[project] == nil {
		st.access[project] = map[projectAccess]int64{}
	}
	for _, target := range targets {
		if _, before := st.access[project][projectAccess{target, kind}]; !before {
			st.access[project][projectAccess{target, kind}] = now
		}
		if kind == accessUse {
			delete(st.access[project], projectAccess{target, accessSend})
		}
	}
	st.mu.Unlock()
	s.accessChanged(project)
}

// revokeAccess takes a consent back. It holds from the next access on: what
// runs is not stopped. It reports false when there is none.
func (s *State) revokeAccess(ctx context.Context, project, target, kind string) (bool, error) {
	result, err := s.registry.db.ExecContext(ctx, "DELETE FROM project_access WHERE project=? AND target=? AND kind=?", project, target, kind)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	st := s.projectScope
	st.mu.Lock()
	delete(st.access[project], projectAccess{target, kind})
	st.mu.Unlock()
	s.accessChanged(project)
	return n > 0, nil
}

// accessChanged has the rules of the Project's sessions written again and the
// grants that a Provider saved read again, looks again at the questions the
// sessions wait with, and tells the browsers.
func (s *State) accessChanged(project string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.askAgainLocked(project)
	s.queueProjectScopeLocked(func(row Session) bool { return row.Project == project })
	s.queueSavedGrantsLocked()
	s.emit("", "boundary", obj{"project": project})
}

// askAgainLocked looks again at the questions that the sessions of a Project wait
// with. No answer goes out any more that was decided before (answerOnce).
func (s *State) askAgainLocked(project string) {
	if s.projectScope == nil {
		return
	}
	s.projectScope.generation.Add(1)
	asked := map[*Provider]map[string]bool{}
	for _, item := range s.inbox {
		p := s.providers[item.Provider]
		if item.Project != project || item.Kind != "permission" || item.Status != "pending" || p == nil || asked[p][item.Workspace] {
			continue
		}
		if ws, ok := s.projects[project].workspace(item.Workspace); ok {
			if asked[p] == nil {
				asked[p] = map[string]bool{}
			}
			asked[p][item.Workspace] = true
			select {
			case p.refreshRequests <- p.inWorkspace(project, ws):
			default:
			}
		}
	}
}

// pruneAccessLocked forgets the consents of Projects that are not registered.
func (st *projectScopeState) pruneAccessLocked(registry []scopeProject) {
	registered := map[string]bool{"": true}
	for _, project := range registry {
		registered[project.id] = true
	}
	maps.DeleteFunc(st.access, func(project string, given map[projectAccess]int64) bool {
		maps.DeleteFunc(given, func(access projectAccess, _ int64) bool { return !registered[access.target] })
		return !registered[project]
	})
}

// projectAccessItem is a consent as the settings list it.
type projectAccessItem struct {
	Target  string `json:"target"`
	Name    string `json:"name"`
	Kind    string `json:"kind" ts:"'use' | 'send'"`
	Created int64  `json:"created"`
}

// projectAccessView is what the sessions of a Project may do with others
// without a question.
type projectAccessView struct {
	Access []projectAccessItem `json:"access"`
	// Unknown is when the user allowed the commands whose folders nobody can
	// tell, in ms, and 0 when they did not.
	Unknown int64 `json:"unknown"`
	// Earlier are the grants of before v0.15.0, each with its own narrower scope.
	Earlier struct {
		Sessions []boundaryGrantView `json:"sessions"`
		Projects []projectGrant      `json:"projects"`
	} `json:"earlier"`
	// Checks is how each running OpenCode looks at the folders of a request.
	Checks []boundaryCheck `json:"checks"`
}

func (s *State) projectAccessRoutes(mux *http.ServeMux) {
	const path = "/api/projects/{project}/access"
	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("project")
		view := projectAccessView{Access: []projectAccessItem{}}
		earlier, err := s.projectGrantsOf(r.Context(), id)
		if err != nil {
			http.Error(w, "허락 목록을 읽지 못했습니다.", http.StatusInternalServerError)
			return
		}
		s.mu.Lock()
		project, ok := s.projects[id]
		if !ok {
			s.mu.Unlock()
			http.NotFound(w, r)
			return
		}
		view.Checks, view.Earlier.Projects, view.Earlier.Sessions = s.projectGrantChecksLocked(project), earlier, []boundaryGrantView{}
		for _, root := range slices.Sorted(maps.Keys(s.sessions)) {
			row := s.sessions[root]
			if row.Project != id || s.rootSessionLocked(row) != root {
				continue
			}
			for _, g := range s.projectScope.grantsOf(storedKey(row.StorageScope, root)) {
				g.Session = root
				view.Earlier.Sessions = append(view.Earlier.Sessions, boundaryGrantView{boundaryGrant: g, TargetName: s.projects[g.Target].Name, OriginTitle: s.sessions[g.Origin].Title})
			}
		}
		s.projectScope.mu.Lock()
		for given, created := range s.projectScope.access[id] {
			if given.kind == accessUnknown {
				view.Unknown = created
			} else if target, ok := s.projects[given.target]; ok {
				view.Access = append(view.Access, projectAccessItem{given.target, target.Name, given.kind, created})
			}
		}
		s.projectScope.mu.Unlock()
		s.mu.Unlock()
		slices.SortFunc(view.Access, func(a, b projectAccessItem) int {
			if n := strings.Compare(a.Name, b.Name); n != 0 {
				return n
			}
			return strings.Compare(a.Target+a.Kind, b.Target+b.Kind)
		})
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, view)
	})
	mux.HandleFunc("DELETE "+path+"/{kind}/{target}", func(w http.ResponseWriter, r *http.Request) {
		kind, target := r.PathValue("kind"), r.PathValue("target")
		if kind == accessUnknown && target == "-" {
			target = ""
		}
		found, err := s.revokeAccess(r.Context(), r.PathValue("project"), target, kind)
		switch {
		case err != nil:
			http.Error(w, "허락을 취소하지 못했습니다.", http.StatusInternalServerError)
		case !found:
			http.Error(w, "이미 취소되었거나 없는 허락입니다.", http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
}

// projectGrantsOf are the lasting consents of before v0.15.0. They keep their
// narrower scope: one Provider, one Workspace, files or commands.
func (s *State) projectGrantsOf(ctx context.Context, project string) ([]projectGrant, error) {
	rows, err := s.registry.db.QueryContext(ctx, `SELECT g.id,g.project,g.provider,g.target,p.name,g.workspace,g.directory,g.files,g.shell,g.created
		FROM project_boundary_grants g JOIN projects p ON g.target=p.id JOIN workspaces w ON g.workspace=w.id AND w.project=p.id AND w.directory=g.directory
		WHERE g.project=? ORDER BY g.created DESC,g.id`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	grants := []projectGrant{}
	for rows.Next() {
		var g projectGrant
		if err := rows.Scan(&g.ID, &g.Project, &g.Provider, &g.Target, &g.TargetName, &g.Workspace, &g.Directory, &g.Files, &g.Shell, &g.Created); err != nil {
			return nil, err
		}
		grants = append(grants, g)
	}
	return grants, rows.Err()
}

// accessCount is how many consents go away with a Project.
func (s *State) accessCount(ctx context.Context, project string) (n int, err error) {
	err = s.registry.db.QueryRowContext(ctx, "SELECT count(*) FROM project_access WHERE project=? OR target=?", project, project).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return n, err
}
