package ade

import "net/http"

// Hold the registration while resolving a workspace-scoped request. Filesystem
// paths come from the registry even if another project is selected in the UI.
func (s *State) acquireWorkspace(w http.ResponseWriter, r *http.Request) (Project, Workspace, func(), bool) {
	return s.lockWorkspace(w, r, false)
}

func (s *State) lockWorkspace(w http.ResponseWriter, r *http.Request, exclusive bool) (Project, Workspace, func(), bool) {
	project, workspace, release, ok := s.holdWorkspace(r.PathValue("workspace"), exclusive)
	if !ok {
		http.NotFound(w, r)
	}
	return project, workspace, release, ok
}

// holdWorkspace locks the Project a registered workspace belongs to. The
// workspace stays registered until release is called.
func (s *State) holdWorkspace(id string, exclusive bool) (_ Project, _ Workspace, release func(), ok bool) {
	s.mu.Lock()
	var owner string
	if id != "" {
		for _, project := range s.projects {
			if _, ok := project.workspace(id); ok {
				owner = project.ID
				break
			}
		}
	}
	s.mu.Unlock()
	lock := s.projectLock(owner)
	if owner == "" || lock == nil {
		return Project{}, Workspace{}, nil, false
	}
	if exclusive {
		lock.Lock()
		release = lock.Unlocker()
	} else {
		lock.RLock()
		release = lock.RUnlocker()
	}
	s.mu.Lock()
	project, listed := s.projects[owner]
	workspace, registered := project.workspace(id)
	s.mu.Unlock()
	if !listed || !registered {
		release()
		return Project{}, Workspace{}, nil, false
	}
	return project, workspace, release, true
}
