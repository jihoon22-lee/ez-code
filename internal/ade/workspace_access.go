package ade

import "net/http"

// Hold the registration while resolving a workspace-scoped request. Filesystem
// paths come from the registry even if another project is selected in the UI.
func (s *State) acquireWorkspace(w http.ResponseWriter, r *http.Request) (Project, Workspace, func(), bool) {
	return s.lockWorkspace(w, r, false)
}

func (s *State) lockWorkspace(w http.ResponseWriter, r *http.Request, exclusive bool) (Project, Workspace, func(), bool) {
	id := r.PathValue("workspace")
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
	if owner != "" {
		if lock := s.projectLock(owner); lock != nil {
			var release func()
			if exclusive {
				lock.Lock()
				release = lock.Unlocker()
			} else {
				lock.RLock()
				release = lock.RUnlocker()
			}
			s.mu.Lock()
			project, ok := s.projects[owner]
			workspace, registered := project.workspace(id)
			s.mu.Unlock()
			if ok && registered {
				return project, workspace, release, true
			}
			release()
		}
	}
	http.NotFound(w, r)
	return Project{}, Workspace{}, nil, false
}
