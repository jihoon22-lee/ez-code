package ade

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"net/http"
	"slices"
	"time"
)

// Durable consent belongs to a direction, one provider store and the target
// registration. A later Worktree or a path registered again has a new ID.
type projectGrant struct {
	ID         string `json:"id"`
	Project    string `json:"project"`
	Provider   string `json:"provider"`
	Target     string `json:"target"`
	TargetName string `json:"targetName"`
	Workspace  string `json:"workspace"`
	Directory  string `json:"directory"`
	Files      bool   `json:"files"`
	Shell      bool   `json:"shell"`
	Created    int64  `json:"created"`
}

// Status of the last verified rules per location. Reading settings never
// loads the location or activates plugins in an untrusted repository.
func (s *State) projectGrantChecksLocked(project Project) []obj {
	var checks []obj
	for _, id := range slices.Sorted(maps.Keys(s.providers)) {
		p := s.providers[id]
		if p.Protocol != protocolOpenCodeV2 || !s.health[id].API {
			continue
		}
		var active, basic int
		locations := make(map[string]string, len(project.Workspaces))
		for _, ws := range project.Workspaces {
			state := "pending"
			if p.scopeHook == nil {
				state = "basic"
			} else if checked, ok := p.scopeHook.active.Load(ws.ID); ok {
				if checked == true {
					state = "active"
				} else {
					state = "basic"
				}
			}
			locations[ws.ID] = state
			switch state {
			case "active":
				active++
			case "basic":
				basic++
			}
		}
		checks = append(checks, obj{"provider": id, "active": active, "basic": basic, "pending": len(project.Workspaces) - active - basic, "locations": locations})
	}
	return checks
}

func (s *State) projectGrantCovers(ctx context.Context, row Session, owner scopeOwner, action string) bool {
	if s.registry == nil || owner.workspace == "" || row.ReadOnlyReview {
		return false
	}
	var files, shell bool
	err := s.registry.db.QueryRowContext(ctx, `SELECT files,shell FROM project_boundary_grants
		WHERE project=? AND provider=? AND storage=? AND target=? AND workspace=? AND directory=?`,
		row.Project, row.Provider, row.StorageScope, owner.id, owner.workspace, owner.directory).Scan(&files, &shell)
	if err != nil {
		return false
	}
	switch action {
	case "shell":
		return shell
	case "external_directory", "read", "edit":
		return files
	}
	return false
}

func (s *State) validProjectTarget(p *Provider, req AttentionRequest) bool {
	t := req.BoundaryTarget
	if t == nil || t.Project == p.projectID || p.Protocol != protocolOpenCodeV2 || req.scopeMessage != scopeAsked || !p.hasScopeHook() || req.Unsure {
		return false
	}
	s.mu.Lock()
	row, ok := s.sessions[p.ID+"~"+req.Native]
	ws, registered := s.projects[t.Project].workspace(t.Workspace)
	s.mu.Unlock()
	if !ok || row.ReadOnlyReview || row.Project != p.projectID || row.Workspace != p.workspaceID || row.StorageScope != p.storageScope || !registered || ws.Directory != t.Directory {
		return false
	}
	fresh := resolveScopePaths(p.workspace, req.Title, req.Resources)
	if fresh.uncertain || fresh.pattern || !slices.Equal(req.scopePaths.paths, fresh.paths) {
		return false
	}
	owners := s.projectScope.scopeTargets(p.projectID, fresh)
	return len(owners) == 1 && owners[0].id == t.Project && owners[0].workspace == t.Workspace && owners[0].directory == t.Directory
}

// Save only after the one-time Native response has been acknowledged.
// The INSERT checks the registration in the same statement as the write,
// including when the other Project is concurrently being removed.
func (s *State) rememberProjectGrant(ctx context.Context, p *Provider, req AttentionRequest, reply AttentionReply) error {
	if !s.validProjectTarget(p, req) || validateAttentionReply(req, reply) != nil || reply.Action != "project" {
		return errBoundaryGrant
	}
	t := req.BoundaryTarget
	res, err := s.registry.db.ExecContext(ctx, `INSERT INTO project_boundary_grants(id,project,provider,storage,target,workspace,directory,files,shell,created)
	SELECT ?,?,?,?,project,id,directory,?,?,? FROM workspaces WHERE project=? AND id=? AND directory=?
	AND EXISTS(SELECT 1 FROM projects WHERE id=?)
	ON CONFLICT(project,provider,storage,target,workspace) DO UPDATE SET
	files=files OR excluded.files, shell=shell OR excluded.shell, created=excluded.created WHERE directory=excluded.directory`,
		"pg_"+token()[:24], p.projectID, p.ID, p.storageScope, reply.GrantFiles, reply.GrantShell, time.Now().UnixMilli(),
		t.Project, t.Workspace, t.Directory, p.projectID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errBoundaryGrant
	}
	s.projectGrantsChanged(p.projectID, p.ID)
	return nil
}

func (s *State) projectGrantsChanged(project, provider string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.projectScope.generation.Add(1)
	s.queueProjectScopeLocked(func(row Session) bool { return row.Project == project && row.Provider == provider })
	s.emit("", "boundary", obj{"project": project})
}

func (s *State) projectGrantRoutes(mux *http.ServeMux) {
	const path = "/api/projects/{project}/boundary/grants"
	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		project := r.PathValue("project")
		s.mu.Lock()
		pr, ok := s.projects[project]
		checks := s.projectGrantChecksLocked(pr)
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		rows, err := s.registry.db.QueryContext(r.Context(), `SELECT g.id,g.project,g.provider,g.target,p.name,g.workspace,g.directory,g.files,g.shell,g.created
			FROM project_boundary_grants g JOIN projects p ON g.target=p.id JOIN workspaces w ON g.workspace=w.id AND w.project=p.id AND w.directory=g.directory
			WHERE g.project=? ORDER BY g.created DESC,g.id`, project)
		const failed = "프로젝트 접근 권한을 읽지 못했습니다."
		if err != nil {
			http.Error(w, failed, 500)
			return
		}
		defer rows.Close()
		grants := []projectGrant{}
		for rows.Next() {
			var g projectGrant
			if err := rows.Scan(&g.ID, &g.Project, &g.Provider, &g.Target, &g.TargetName, &g.Workspace, &g.Directory, &g.Files, &g.Shell, &g.Created); err != nil {
				http.Error(w, failed, 500)
				return
			}
			grants = append(grants, g)
		}
		if rows.Err() != nil {
			http.Error(w, failed, 500)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, obj{"grants": grants, "checks": checks})
	})
	mux.HandleFunc("DELETE "+path+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		project := r.PathValue("project")
		var provider string
		err := s.registry.db.QueryRowContext(r.Context(), `DELETE FROM project_boundary_grants WHERE id=? AND project=? RETURNING provider`, r.PathValue("id"), project).Scan(&provider)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "프로젝트 접근 권한을 취소하지 못했습니다.", 500)
			return
		}
		s.projectGrantsChanged(project, provider)
		w.WriteHeader(http.StatusNoContent)
	})
}
