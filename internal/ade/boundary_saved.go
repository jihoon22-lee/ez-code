package ade

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Saved grants at the Project boundary.
//
// OpenCode keeps the answer "always" as a saved grant of its project, and a
// saved grant turns an ask into an allow before the session's rules are
// consulted. One saved for external_directory whose pattern reaches a
// registered folder of another Project (or "*") opens the boundary for
// every session of the Workspace it was saved in. The Daemon reads them at
// every registered Workspace when a Provider starts, when Projects or
// Workspaces change and when Native reports an answered request; a prompt
// to a Provider with one still open has it tried again. On a Provider
// ez-code manages they are removed as they are found, and each removal is
// noted (boundary.saved.removed) and listed in Project settings until the
// Daemon restarts. On an external Provider they belong to the operator: they
// are listed with a revoke action and never removed by the Daemon. While one
// is open the Provider's projectScope reads "open"; prompts are not refused.

// savedGrant is one saved grant that opens the boundary.
type savedGrant struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	// Project and Workspace are where it was found: the sessions there are
	// the ones it opens the boundary for. Opens names the other Projects.
	Project   string   `json:"project"`
	Workspace string   `json:"workspace"`
	Action    string   `json:"action"`
	Resource  string   `json:"resource"`
	Opens     []string `json:"opens"`
	Found     int64    `json:"found"`
	Removed   int64    `json:"removed,omitempty"`
	directory string
}

const savedRemovalLimit = 64

type savedGrantState struct {
	mu sync.Mutex
	// live lists, by Provider, the grants found open at its last read.
	live map[string][]savedGrant
	// read lists the Providers whose last read succeeded.
	read map[string]bool
	// removed lists what the Daemon removed since it started, newest last.
	removed []savedGrant
	pending map[string]bool
	wake    chan struct{}
}

func newSavedGrantState() *savedGrantState {
	return &savedGrantState{live: map[string][]savedGrant{}, read: map[string]bool{}, pending: map[string]bool{}, wake: make(chan struct{}, 1)}
}

// queue asks for a read of the Providers' saved grants in the background.
func (sg *savedGrantState) queue(providers ...string) {
	if sg == nil || len(providers) == 0 {
		return
	}
	sg.mu.Lock()
	for _, id := range providers {
		sg.pending[id] = true
	}
	sg.mu.Unlock()
	select {
	case sg.wake <- struct{}{}:
	default:
	}
}

func (sg *savedGrantState) take() []string {
	sg.mu.Lock()
	defer sg.mu.Unlock()
	ids := make([]string, 0, len(sg.pending))
	for id := range sg.pending {
		ids = append(ids, id)
	}
	clear(sg.pending)
	slices.Sort(ids)
	return ids
}

// status is "open" while a grant found on provider is open, "unknown" until
// a read of it succeeded, "" otherwise.
func (sg *savedGrantState) status(provider string) string {
	if sg == nil {
		return "unknown"
	}
	sg.mu.Lock()
	defer sg.mu.Unlock()
	switch {
	case len(sg.live[provider]) != 0:
		return "open"
	case !sg.read[provider]:
		return "unknown"
	}
	return ""
}

func (sg *savedGrantState) forget(provider string) {
	sg.mu.Lock()
	delete(sg.live, provider)
	delete(sg.read, provider)
	sg.mu.Unlock()
}

// crossings names the other Projects whose registered folders pattern can
// reach although project may not use them (see crossingsLocked).
func (st *projectScopeState) crossings(pattern, project string) []string {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.crossingsLocked(pattern, project, nil)
}

// readSavedGrants reads p's saved grants at every registered Workspace p may
// be asked about, keeps the ones that open the boundary, and removes them
// when ez-code manages p. A read that fails leaves the Provider's status
// unverified.
func (s *State) readSavedGrants(ctx context.Context, p *Provider) error {
	type place struct {
		project string
		ws      Workspace
	}
	s.mu.Lock()
	var places []place
	for _, project := range s.projects {
		for _, ws := range project.Workspaces {
			places = append(places, place{project.ID, ws})
		}
	}
	s.mu.Unlock()
	slices.SortFunc(places, func(a, b place) int { return strings.Compare(a.ws.Directory, b.ws.Directory) })
	now := time.Now().UnixMilli()
	var open []savedGrant
	seen := map[string]int{}
	for _, at := range places {
		scoped := p.inWorkspace(at.project, at.ws)
		if scoped.configUntrusted() {
			continue // not asked about until the user accepts its config
		}
		raw, err := scoped.call(ctx, http.MethodGet, "/api/permission/saved?location%5Bdirectory%5D="+url.QueryEscape(at.ws.Directory), nil)
		if err != nil {
			s.savedGrants.mu.Lock()
			delete(s.savedGrants.read, p.ID)
			s.savedGrants.mu.Unlock()
			return err
		}
		for _, item := range rows(scoped.unwrap(raw)) {
			g := object(item)
			id, action, resource := str(g["id"]), str(g["action"]), str(g["resource"])
			if id == "" || action != "external_directory" {
				continue
			}
			opens := s.projectScope.crossings(resource, at.project)
			if len(opens) == 0 {
				continue
			}
			if i, ok := seen[id]; ok {
				for _, name := range opens {
					if !slices.Contains(open[i].Opens, name) {
						open[i].Opens = append(open[i].Opens, name)
					}
				}
				continue
			}
			seen[id] = len(open)
			open = append(open, savedGrant{ID: id, Provider: p.ID, Project: at.project, Workspace: at.ws.ID, Action: action,
				Resource: resource, Opens: opens, Found: now, directory: at.ws.Directory})
		}
	}
	if p.Management != "external" {
		kept := open[:0]
		for _, g := range open {
			if err := s.deleteSavedGrant(ctx, p, g); err != nil {
				kept = append(kept, g)
				continue
			}
			g.Removed = time.Now().UnixMilli()
			s.savedGrants.mu.Lock()
			// A read beside this one (a revoke) can have removed it too.
			again := slices.ContainsFunc(s.savedGrants.removed, func(r savedGrant) bool { return r.Provider == g.Provider && r.ID == g.ID })
			if !again {
				s.savedGrants.removed = append(s.savedGrants.removed, g)
				if len(s.savedGrants.removed) > savedRemovalLimit {
					s.savedGrants.removed = slices.Delete(s.savedGrants.removed, 0, len(s.savedGrants.removed)-savedRemovalLimit)
				}
			}
			s.savedGrants.mu.Unlock()
			if again {
				continue
			}
			// The event names identifiers only; the path and the Project
			// names stay in the list Project settings shows.
			s.note("warn", "boundary.saved.removed", diagEvent{Provider: p.ID,
				Message: "Project " + g.Project + "에 저장된 ‘항상 허용’(" + g.ID + ")이 다른 Project의 경로를 열어 두어 지웠습니다."})
		}
		open = kept
	}
	s.savedGrants.mu.Lock()
	s.savedGrants.live[p.ID] = open
	s.savedGrants.read[p.ID] = true
	s.savedGrants.mu.Unlock()
	s.mu.Lock()
	s.emit("", "providers", s.providerViews())
	s.emit("", "boundary", obj{"provider": p.ID})
	s.mu.Unlock()
	return nil
}

func (s *State) deleteSavedGrant(ctx context.Context, p *Provider, g savedGrant) error {
	_, err := p.call(ctx, http.MethodDelete, "/api/permission/saved/"+url.PathEscape(g.ID)+"?location%5Bdirectory%5D="+url.QueryEscape(g.directory), nil)
	if nativeStatus(err) == http.StatusNotFound {
		return nil // gone already
	}
	return err
}

// sweepSavedGrants reads the queued Providers' saved grants in the
// background until ctx ends.
func (s *State) sweepSavedGrants(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.savedGrants.wake:
		}
		for _, id := range s.savedGrants.take() {
			if p := s.onlineProvider(id); p != nil && p.boundary {
				read, cancel := context.WithTimeout(ctx, time.Minute)
				_ = s.readSavedGrants(read, p)
				cancel()
			}
		}
	}
}

// queueSavedGrantsLocked asks for a read of every running Provider's saved
// grants. Called with s.mu held.
func (s *State) queueSavedGrantsLocked() {
	var ids []string
	for id, p := range s.providers {
		if p.boundary {
			ids = append(ids, id)
		}
	}
	s.savedGrants.queue(ids...)
}

func (s *State) savedGrantRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/boundary/saved", func(w http.ResponseWriter, r *http.Request) {
		sg := s.savedGrants
		sg.mu.Lock()
		open := []savedGrant{}
		for _, id := range slices.Sorted(maps.Keys(sg.live)) {
			open = append(open, sg.live[id]...)
		}
		removed := slices.Clone(sg.removed)
		sg.mu.Unlock()
		if removed == nil {
			removed = []savedGrant{}
		}
		writeJSON(w, obj{"open": open, "removed": removed})
	})
	mux.HandleFunc("DELETE /api/boundary/saved/{provider}/{id}", func(w http.ResponseWriter, r *http.Request) {
		p, release := s.admit(w, r.PathValue("provider"))
		if p == nil {
			return
		}
		defer release()
		s.savedGrants.mu.Lock()
		var target *savedGrant
		for _, g := range s.savedGrants.live[p.ID] {
			if g.ID == r.PathValue("id") {
				target = &g
				break
			}
		}
		s.savedGrants.mu.Unlock()
		if target == nil {
			http.Error(w, "이미 취소되었거나 없는 허용입니다.", http.StatusNotFound)
			return
		}
		s.mu.Lock()
		ws, ok := s.projects[target.Project].workspace(target.Workspace)
		s.mu.Unlock()
		if !ok {
			http.Error(w, "허용이 저장된 작업 경로를 찾을 수 없습니다.", http.StatusConflict)
			return
		}
		scoped := p.inWorkspace(target.Project, ws)
		if err := s.deleteSavedGrant(r.Context(), scoped, *target); err != nil {
			nativeError(w, err)
			return
		}
		if err := s.readSavedGrants(r.Context(), p); err != nil {
			nativeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
