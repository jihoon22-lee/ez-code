package ade

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// What the user answered "always" to in a Project.
//
// OpenCode keeps those answers and asks nothing they cover. They are read from
// it when somebody looks at them and nowhere else kept, so what was taken back
// in its own interface is gone here too. The boundary's list
// (boundary_saved.go) is about the ones that open another Project; these are
// all of them. What a CLI other than OpenCode keeps by itself is not among
// them: nothing tells of it.

// savedAnswer is one answer "always" as the Provider keeps it.
type savedAnswer struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	// Action is what it allows, as its tool is called, and Resource the
	// pattern of the commands, files or addresses.
	Action   string `json:"action"`
	Resource string `json:"resource"`
	// Opens names the other Projects whose folders it reaches although they are not allowed.
	Opens     []string `json:"opens"`
	workspace Workspace
}

// savedAnswers is what the user answered "always" to in a Project.
type savedAnswers struct {
	Saved []savedAnswer `json:"saved"`
	// Removed are the ones the Daemon took away by itself since it started.
	Removed []savedGrant `json:"removed"`
	// Unread are the Providers that were not asked or did not answer.
	Unread []string `json:"unread"`
}

// savedPermissions is what Native keeps for the folder.
func savedPermissions(ctx context.Context, scoped *Provider, directory string) ([]obj, error) {
	raw, err := scoped.call(ctx, http.MethodGet, "/api/permission/saved?location%5Bdirectory%5D="+url.QueryEscape(directory), nil)
	if err != nil {
		return nil, err
	}
	var saved []obj
	for _, item := range rows(scoped.unwrap(raw)) {
		saved = append(saved, object(item))
	}
	return saved, nil
}

// savedAnswersAt lists what p keeps for project. ok is false when it could not
// be asked at one of its folders: nothing is asked before the user has accepted
// what the repository brings along, since asking has it read that.
func (s *State) savedAnswersAt(ctx context.Context, p *Provider, project Project) (found []savedAnswer, ok bool) {
	if s.onlineProvider(p.ID) == nil {
		return nil, false
	}
	seen := map[string]bool{}
	for _, ws := range project.Workspaces {
		scoped := p.inWorkspace(project.ID, ws)
		if scoped.configUntrusted() {
			return nil, false
		}
		saved, err := savedPermissions(ctx, scoped, ws.Directory)
		if err != nil {
			return nil, false
		}
		for _, g := range saved {
			a := savedAnswer{ID: str(g["id"]), Provider: p.ID, Action: str(g["action"]), Resource: str(g["resource"]), Opens: []string{}, workspace: ws}
			if a.ID == "" || seen[a.ID] {
				continue
			}
			seen[a.ID] = true
			if a.Action == "external_directory" {
				a.Opens = append(a.Opens, s.projectScope.crossings(a.Resource, project.ID)...)
			}
			found = append(found, a)
		}
	}
	return found, true
}

func (s *State) savedAnswers(ctx context.Context, project Project) savedAnswers {
	s.mu.Lock()
	var providers []*Provider
	for id, p := range s.providers {
		if s.controls[id] != nil && p.Protocol == "v2" {
			providers = append(providers, p)
		}
	}
	s.mu.Unlock()
	slices.SortFunc(providers, func(a, b *Provider) int { return strings.Compare(a.ID, b.ID) })
	answers, read := make([][]savedAnswer, len(providers)), make([]bool, len(providers))
	var wg sync.WaitGroup
	for i, p := range providers {
		wg.Go(func() { answers[i], read[i] = s.savedAnswersAt(ctx, p, project) })
	}
	wg.Wait()
	view := savedAnswers{Saved: []savedAnswer{}, Removed: []savedGrant{}, Unread: []string{}}
	for i, p := range providers {
		if !read[i] {
			view.Unread = append(view.Unread, p.ID)
		}
		view.Saved = append(view.Saved, answers[i]...)
	}
	s.savedGrants.mu.Lock()
	for _, g := range s.savedGrants.removed {
		if g.Project == project.ID {
			view.Removed = append(view.Removed, g)
		}
	}
	s.savedGrants.mu.Unlock()
	return view
}

func (s *State) savedAnswerRoutes(mux *http.ServeMux) {
	const path = "/api/projects/{project}/saved-answers"
	known := func(w http.ResponseWriter, r *http.Request) (Project, bool) {
		s.mu.Lock()
		project, ok := s.projects[r.PathValue("project")]
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
		}
		return project, ok
	}
	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		project, ok := known(w, r)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, s.savedAnswers(ctx, project))
	})
	mux.HandleFunc("DELETE "+path+"/{provider}/{id}", func(w http.ResponseWriter, r *http.Request) {
		project, ok := known(w, r)
		if !ok {
			return
		}
		p, release := s.admit(w, r.PathValue("provider"))
		if p == nil {
			return
		}
		defer release()
		// Only what this Project has: the ID alone would take back one of any.
		found, ok := s.savedAnswersAt(r.Context(), p, project)
		if !ok {
			http.Error(w, "저장된 ‘계속 허용’을 읽지 못했습니다.", http.StatusBadGateway)
			return
		}
		i := slices.IndexFunc(found, func(a savedAnswer) bool { return a.ID == r.PathValue("id") })
		if i < 0 {
			http.Error(w, "이미 취소되었거나 없는 허용입니다.", http.StatusNotFound)
			return
		}
		at := found[i].workspace
		if err := s.deleteSavedGrant(r.Context(), p.inWorkspace(project.ID, at), savedGrant{ID: found[i].ID, directory: at.Directory}); err != nil {
			nativeError(w, err)
			return
		}
		// The boundary's list is read anew, which tells the other devices too.
		s.savedGrants.queue(p.ID)
		w.WriteHeader(http.StatusNoContent)
	})
}
