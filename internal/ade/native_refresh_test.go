package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func waitForRefresh[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for native refresh")
		var zero T
		return zero
	}
}

func TestWorkspaceRefreshKeepsNewerNativeEvents(t *testing.T) {
	for _, remove := range []bool{false, true} {
		t.Run(fmt.Sprintf("removed=%t", remove), func(t *testing.T) {
			dir := t.TempDir()
			s := newState()
			ws := Workspace{ID: "ws", Directory: dir}
			s.projects["project"] = Project{ID: "project", Directory: dir, Workspaces: []Workspace{ws}}
			p := (&Provider{Config: Config{ID: "v1"}}).inWorkspace("project", ws)
			session := obj{"id": "ses_one", "title": "Before", "directory": dir}
			s.save(p, session, "idle", nil)
			started, release := make(chan struct{}), make(chan struct{})
			native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/session":
					writeJSON(w, []obj{session})
				case "/session/status":
					close(started)
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
					writeJSON(w, obj{})
				case "/permission", "/question":
					writeJSON(w, []obj{})
				default:
					t.Errorf("unexpected Native request %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer native.Close()
			p.address, p.client = native.URL, native.Client()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- s.reconcileProject(ctx, p) }()
			waitForRefresh(t, started)
			if remove {
				s.nativeEvent(ctx, p, obj{"type": "session.deleted", "properties": obj{"info": session}})
			} else {
				s.nativeEvent(ctx, p, obj{"type": "session.status", "properties": obj{"sessionID": "ses_one", "status": obj{"type": "busy"}}})
				s.nativeEvent(ctx, p, obj{"type": "session.updated", "properties": obj{
					"info": obj{"id": "ses_one", "directory": dir, "title": "After"},
				}})
			}
			close(release)
			if err := waitForRefresh(t, done); err != nil {
				t.Fatal(err)
			}
			row, exists := s.sessions["v1~ses_one"]
			if remove && exists || !remove && (!exists || row.Status != "busy" || row.Title != "After") {
				t.Fatalf("REST replaced newer Native events: %+v, present=%t", row, exists)
			}
		})
	}
}

func TestProviderMonitorDeliversTextWhileTargetedRefreshWaits(t *testing.T) {
	s := newState()
	first := Workspace{ID: "first", Directory: t.TempDir()}
	second := Workspace{ID: "second", Directory: t.TempDir()}
	s.projects["first"] = Project{ID: "first", Directory: first.Directory, Workspaces: []Workspace{first}}
	s.projects["second"] = Project{ID: "second", Directory: second.Directory, Workspaces: []Workspace{second}}
	p := &Provider{Config: Config{ID: "v1"}}
	s.providers[p.ID] = p
	session := obj{"id": "ses_second", "title": "Second", "directory": second.Directory}
	s.save(p.inWorkspace("second", second), session, "busy", nil)

	stream := make(chan obj)
	listCalls := make(chan string, 8)
	block, release := make(chan struct{}), make(chan struct{})
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/global/event":
			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			flusher.Flush()
			for {
				select {
				case <-r.Context().Done():
					return
				case event := <-stream:
					raw, _ := json.Marshal(event)
					fmt.Fprintf(w, "data: %s\n\n", raw)
					flusher.Flush()
				}
			}
		case "/session":
			dir := r.URL.Query().Get("directory")
			listCalls <- dir
			select {
			case <-block:
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			default:
			}
			if dir == second.Directory {
				writeJSON(w, []obj{session})
			} else {
				writeJSON(w, []obj{})
			}
		case "/session/status":
			writeJSON(w, obj{"ses_second": obj{"type": "busy"}})
		case "/permission", "/question":
			writeJSON(w, []obj{})
		default:
			t.Errorf("unexpected Native request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer native.Close()
	p.address, p.client = native.URL, native.Client()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.monitor(ctx, p)

	waitForRefresh(t, listCalls)
	waitForRefresh(t, listCalls)
	waitEvent := func(kind string, predicate func(Event) bool) {
		t.Helper()
		deadline := time.NewTimer(3 * time.Second)
		defer deadline.Stop()
		for {
			s.mu.Lock()
			for _, event := range s.history {
				if event.Kind == kind && predicate(event) {
					s.mu.Unlock()
					return
				}
			}
			next := s.wake
			s.mu.Unlock()
			select {
			case <-next:
			case <-deadline.C:
				t.Fatalf("missing browser %s event", kind)
			}
		}
	}
	waitEvent("resync", func(Event) bool { return true })
	close(block)
	send := func(dir, kind string, data obj) {
		t.Helper()
		select {
		case stream <- obj{"directory": dir, "payload": obj{"type": kind, "properties": data}}:
		case <-time.After(3 * time.Second):
			t.Fatalf("native monitor did not read %s", kind)
		}
	}
	send(first.Directory, "session.created", obj{"info": obj{"id": "ses_first", "directory": first.Directory}})
	if dir := waitForRefresh(t, listCalls); dir != first.Directory {
		t.Fatalf("refreshed unrelated workspace %q", dir)
	}
	send(second.Directory, "message.part.updated", obj{"part": obj{"sessionID": "ses_second", "id": "part", "type": "text"}})
	send(second.Directory, "message.part.delta", obj{"sessionID": "ses_second", "messageID": "message", "partID": "part", "field": "text", "delta": "streaming"})
	waitEvent("text-delta", func(event Event) bool {
		return event.Key == "v1~ses_second" && strings.Contains(string(event.Data), "streaming")
	})
	close(release)
}

func TestUnregisterRejectsMalformedNativeSnapshots(t *testing.T) {
	for _, protocol := range []string{"v1", "v2"} {
		for _, tc := range []struct {
			name, endpoint string
			value          any
		}{
			{"list shape", "list", obj{}},
			{"missing session ID", "list", []obj{{"title": "Unidentified"}}},
			{"missing working directory", "list", []obj{{"id": "ses_unknown"}}},
			{"active shape", "status", []obj{}},
			{"unknown active status", "status", obj{"ses_unknown": obj{"type": "unexpected"}}},
			{"permission shape", "permission", obj{}},
			{"missing question session ID", "question", []obj{{"id": "question"}}},
		} {
			t.Run(protocol+"/"+tc.name, func(t *testing.T) {
				root := t.TempDir()
				directory := lifecycleDirectory(t, filepath.Join(root, "demo"))
				reg, projects, err := openProjects(root, directory)
				if err != nil {
					t.Fatal(err)
				}
				defer reg.db.Close()
				s := newState()
				s.registry = reg
				s.projects["demo"] = projects[0]
				native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var endpoint string
					var data any = []obj{}
					switch r.URL.Path {
					case "/session", "/api/session":
						endpoint = "list"
					case "/session/status", "/api/session/active":
						endpoint, data = "status", obj{}
					case "/permission", "/api/permission/request":
						endpoint = "permission"
					case "/question", "/api/form":
						endpoint = "question"
					default:
						t.Errorf("unexpected Native request %s", r.URL.Path)
						http.NotFound(w, r)
						return
					}
					if endpoint == tc.endpoint {
						data = tc.value
					}
					if protocol == "v2" {
						data = obj{"data": data}
					}
					writeJSON(w, data)
				}))
				defer native.Close()
				s.providers[protocol] = &Provider{Config: Config{ID: protocol, Protocol: protocol}, address: native.URL, client: native.Client()}
				mux := http.NewServeMux()
				mux.HandleFunc("DELETE /api/projects/{project}", s.unregister)
				response := httptest.NewRecorder()
				mux.ServeHTTP(response, httptest.NewRequest("DELETE", "/api/projects/demo", nil))
				if response.Code != http.StatusConflict || s.projects["demo"].ID != "demo" {
					t.Fatalf("unregister accepted malformed Native state: %d %s", response.Code, response.Body)
				}
			})
		}
	}
}

func TestIdlePollDistributesScopesAndKeepsHotAndTargetedWork(t *testing.T) {
	s := newState()
	p := &Provider{Config: Config{ID: "v2"}}
	ws := make([]Workspace, 40)
	for i := range ws {
		ws[i] = Workspace{ID: fmt.Sprint(i), Directory: t.TempDir()}
		s.scopeLocks[p.ID+"~"+ws[i].ID] = new(scopeRefresh)
	}
	s.projects["project"] = Project{ID: "project", Workspaces: ws}
	s.sessions["active"] = Session{Provider: p.ID, Workspace: "1", Status: "running", Attention: Attention{Known: true}}
	delete(s.scopeLocks, "v2~2")
	totals := map[string]int{}
	for tick := uint32(0); tick < idlePollTicks; tick++ {
		scopes := s.pollScopes(p, map[string]*Provider{"3": p.inWorkspace("project", ws[3])}, tick)
		for id := range scopes {
			totals[id]++
		}
	}
	for _, item := range ws {
		want := 1
		if item.ID == "1" || item.ID == "2" || item.ID == "3" {
			want = idlePollTicks
		}
		if totals[item.ID] != want {
			t.Errorf("workspace %s: %d refreshes, want %d", item.ID, totals[item.ID], want)
		}
	}
}

func TestBackgroundRefreshPreservesSessionsOfUnavailableWorkspace(t *testing.T) {
	for _, mode := range []string{"missing", "replaced-during-list", "present"} {
		t.Run(mode, func(t *testing.T) {
			parent := t.TempDir()
			dir := filepath.Join(parent, "project")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			s := newState()
			ws := Workspace{ID: "ws", Directory: dir}
			s.projects["project"] = Project{ID: "project", Directory: dir, Workspaces: []Workspace{ws}}
			p := (&Provider{Config: Config{ID: "v1"}}).inWorkspace("project", ws)
			s.save(p, obj{"id": "ses_one", "title": "Cached", "directory": dir}, "idle", nil)
			var calls atomic.Int32
			native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				switch r.URL.Path {
				case "/session":
					if mode == "replaced-during-list" {
						if err := os.Rename(dir, filepath.Join(parent, "moved")); err != nil {
							t.Error(err)
						}
						if err := os.Mkdir(dir, 0700); err != nil {
							t.Error(err)
						}
					}
					writeJSON(w, []obj{})
				case "/session/status":
					writeJSON(w, obj{})
				case "/permission", "/question":
					writeJSON(w, []obj{})
				default:
					http.NotFound(w, r)
				}
			}))
			defer native.Close()
			p.address, p.client = native.URL, native.Client()
			if mode == "missing" {
				if err := os.Rename(dir, filepath.Join(parent, "moved")); err != nil {
					t.Fatal(err)
				}
			}
			for _, scope := range s.pollScopes(p, nil, 0) {
				if err := s.reconcileProject(context.Background(), scope); err != nil {
					t.Fatal(err)
				}
			}
			_, cached := s.sessions["v1~ses_one"]
			if cached != (mode != "present") || mode == "missing" && calls.Load() != 0 {
				t.Fatalf("cached session present=%t Native GETs=%d", cached, calls.Load())
			}
		})
	}
}
