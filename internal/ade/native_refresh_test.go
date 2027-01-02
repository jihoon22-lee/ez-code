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
			p := (&Provider{Config: Config{ID: "v2", Protocol: "v2"}}).inWorkspace("project", ws)
			session := obj{"id": "ses_one", "title": "Before", "location": obj{"directory": dir}}
			s.save(p, session, "idle", nil)
			started, release := make(chan struct{}), make(chan struct{})
			native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/session":
					writeJSON(w, obj{"data": []obj{session}})
				case "/api/session/active":
					close(started)
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
					writeJSON(w, obj{"data": obj{}})
				case "/api/permission/request", "/api/form":
					writeJSON(w, obj{"data": []obj{}})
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
			go func() { done <- s.refreshScope(ctx, p) }()
			waitForRefresh(t, started)
			if remove {
				s.nativeEvent(ctx, p, obj{"type": "session.deleted", "data": obj{"info": session}})
			} else {
				s.nativeEvent(ctx, p, obj{"type": "session.execution.started", "data": obj{"sessionID": "ses_one"}})
				s.nativeEvent(ctx, p, obj{"type": "session.renamed", "location": obj{"directory": dir},
					"data": obj{"sessionID": "ses_one", "title": "After"}})
			}
			close(release)
			if err := waitForRefresh(t, done); err != nil {
				t.Fatal(err)
			}
			row, exists := s.sessions["v2~ses_one"]
			if remove && exists || !remove && (!exists || row.Status != "running" || row.Title != "After") {
				t.Fatalf("REST replaced newer Native events: %+v, present=%t", row, exists)
			}
		})
	}
}

// OpenCode tells the end of a run before it takes the session from its list of
// active ones. A list read in between must not begin the session again.
func TestAListThatStillNamesAnEndedRun(t *testing.T) {
	s, dir := newState(), t.TempDir()
	ws := Workspace{ID: "ws", Directory: dir}
	s.projects["project"] = Project{ID: "project", Directory: dir, Workspaces: []Workspace{ws}}
	session := obj{"id": "ses_one", "title": "One", "location": obj{"directory": dir}}
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session":
			writeJSON(w, obj{"data": []obj{session}})
		case "/api/session/active":
			writeJSON(w, obj{"data": obj{"ses_one": obj{"type": "running"}}})
		default:
			writeJSON(w, obj{"data": []obj{}})
		}
	}))
	defer native.Close()
	p := &Provider{Config: Config{ID: "v2", Protocol: "v2"}, address: native.URL, client: native.Client()}
	s.providers[p.ID], s.controls = p, map[string]*providerControl{p.ID: {config: p.Config, lifecycle: "running"}}
	bound := p.inWorkspace("project", ws)
	s.save(bound, session, "idle", nil)
	status := func() string { return s.sessions["v2~ses_one"].Status }
	for _, test := range []struct {
		what   string
		before func()
		want   string
	}{
		{"just after the end", func() {}, "succeeded"},
		{"long after the end", func() { s.progress["v2~ses_one"].over -= progressListLag }, "running"},
		{"after a gap in the stream", func() { s.streamConnected(p) }, "running"},
		{"when it was not listed for a while", func() { s.removeSession("v2~ses_one") }, "running"},
		{"in the next run", func() {
			s.nativeEvent(t.Context(), bound, obj{"type": "session.execution.started", "data": obj{"sessionID": "ses_one"}})
		}, "running"},
	} {
		for _, typ := range []string{"started", "succeeded"} {
			s.nativeEvent(t.Context(), bound, obj{"type": "session.execution." + typ, "data": obj{"sessionID": "ses_one"}})
		}
		if status() != "succeeded" {
			t.Fatalf("%s: the run did not end: %s", test.what, status())
		}
		test.before()
		if err := s.refreshScope(t.Context(), bound); err != nil {
			t.Fatalf("%s: %v", test.what, err)
		}
		if status() != test.want {
			t.Errorf("%s the session is %s, want %s", test.what, status(), test.want)
		}
	}
}

// An agent can be done before the list that names it for the first time has
// been taken in. OpenCode still names it as active then, and for a while after.
// It is listed at once, as one that is done, and another list is read.
func TestAnAgentThatEndsWhileItIsListedFirst(t *testing.T) {
	for _, test := range []struct {
		what, told, want string
		ago              int64 // when it ended, as the event says
		gap              bool  // in the stream, since
	}{
		{"done", "completed", "succeeded", 0, false},
		{"stopped", "cancelled", "interrupted", 0, false},
		{"failed", "error", "failed", 0, false},
		// Then only the list counts.
		{"long ago", "completed", "running", 2 * progressListLag, false},
		{"before a gap in the stream", "completed", "running", 0, true},
	} {
		t.Run(test.what, func(t *testing.T) {
			s, dir := newState(), t.TempDir()
			ws := Workspace{ID: "ws", Directory: dir}
			s.projects["project"] = Project{ID: "project", Directory: dir, Workspaces: []Workspace{ws}}
			place := obj{"directory": dir}
			rows := []obj{{"id": "ses_child", "title": "Look", "parentID": "ses_one", "location": place}, {"id": "ses_one", "title": "One", "location": place}}
			while := func() {}
			native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/session":
					writeJSON(w, obj{"data": rows})
				case "/api/session/active":
					while()
					writeJSON(w, obj{"data": obj{"ses_child": obj{"type": "running"}}})
				default:
					writeJSON(w, obj{"data": []obj{}})
				}
			}))
			defer native.Close()
			p := &Provider{Config: Config{ID: "v2", Protocol: "v2"}, address: native.URL, client: native.Client(), refreshRequests: make(chan *Provider, 8)}
			s.providers[p.ID], s.controls = p, map[string]*providerControl{p.ID: {config: p.Config, lifecycle: "running"}}
			bound := p.inWorkspace("project", ws)
			s.save(bound, rows[1], "idle", nil)
			job := func(status string) {
				s.nativeEvent(t.Context(), bound, obj{"type": "experimental.job.updated", "created": float64(time.Now().UnixMilli()),
					"data": obj{"info": obj{"id": "ses_child", "kind": "subagent", "sessionID": "ses_one", "childSessionID": "ses_child", "status": status,
						"time": obj{"completed": float64(time.Now().UnixMilli() - test.ago)}}}})
			}
			s.nativeEvent(t.Context(), bound, obj{"type": "session.execution.started", "data": obj{"sessionID": "ses_one"}})
			job("running")

			while = func() {
				if job(test.told); test.gap {
					s.streamConnected(p)
				}
			}
			for more, scope := 1, bound; more >= 0; more-- {
				if err := s.refreshScope(t.Context(), scope); err != nil {
					t.Fatal(err)
				}
				row := s.sessions["v2~ses_child"]
				if row.Status != test.want || row.ParentNative != "ses_one" || row.Attention.Known != (more == 0) || len(p.refreshRequests) != more {
					t.Errorf("listed as %+v, and %d more are asked for instead of %d", row, len(p.refreshRequests), more)
				}
				agents := s.summary(s.sessions["v2~ses_one"], s.progress["v2~ses_one"], time.Now().UnixMilli()).Agents
				if working := test.want == "running"; (agents.Running == 1) != working || agents.Running+agents.Done+agents.Failed > 1 {
					t.Errorf("its session counts %+v", agents)
				}
				if while = func() {}; more > 0 && len(p.refreshRequests) > 0 {
					scope = <-p.refreshRequests
				}
			}

			// It is known now and given more to do. What it tells of itself counts
			// more than what the one above knows.
			s.nativeEvent(t.Context(), bound, obj{"type": "session.execution.started", "data": obj{"sessionID": "ses_child"}})
			job("completed")
			if err := s.refreshScope(t.Context(), bound); err != nil {
				t.Fatal(err)
			}
			if row := s.sessions["v2~ses_child"]; row.Status != "running" {
				t.Errorf("at work again it is listed as %+v", row)
			}
		})
	}
}

// The stream tells something of a new session while it is listed for the first
// time. Only a list makes it known, so it is taken from this one all the same,
// unless it is gone. What it asks is read again.
func TestASessionThatChangesWhileItIsListedFirst(t *testing.T) {
	for _, test := range []struct {
		told   []string
		listed bool
	}{
		{[]string{"session.created"}, true},
		{[]string{"permission.asked"}, true},
		{[]string{"permission.asked", "permission.replied"}, true},
		{[]string{"session.renamed"}, true},
		{[]string{"session.deleted"}, false},
		{[]string{"session.deleted", "permission.replied"}, false},
	} {
		t.Run(strings.Join(test.told, " "), func(t *testing.T) {
			s, dir := newState(), t.TempDir()
			ws := Workspace{ID: "ws", Directory: dir}
			s.projects["project"] = Project{ID: "project", Directory: dir, Workspaces: []Workspace{ws}}
			while, asks := func() {}, []obj{}
			native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/session":
					writeJSON(w, obj{"data": []obj{{"id": "ses_new", "title": "New", "parentID": "ses_above", "location": obj{"directory": dir}}}})
				case "/api/session/active":
					writeJSON(w, obj{"data": obj{"ses_new": obj{"type": "running"}}})
				case "/api/permission/request":
					writeJSON(w, obj{"data": asks})
					while()
				default:
					writeJSON(w, obj{"data": []obj{}})
				}
			}))
			defer native.Close()
			p := &Provider{Config: Config{ID: "v2", Protocol: "v2"}, address: native.URL, client: native.Client(), refreshRequests: make(chan *Provider, 8)}
			s.providers[p.ID], s.controls = p, map[string]*providerControl{p.ID: {config: p.Config, lifecycle: "running"}}
			bound := p.inWorkspace("project", ws)

			while = func() {
				for _, told := range test.told {
					if s.nativeEvent(t.Context(), bound, obj{"type": told, "location": obj{"directory": dir}, "data": obj{"sessionID": "ses_new"}}) == nil {
						t.Errorf("%s does not have the folder read again", told)
					}
				}
			}
			if err := s.refreshScope(t.Context(), bound); err != nil {
				t.Fatal(err)
			}
			row, listed := s.sessions["v2~ses_new"]
			if listed != test.listed || listed && (row.Status != "running" || row.ParentNative != "ses_above" || row.Attention.Known) {
				t.Fatalf("listed: %t, as %+v", listed, row)
			}
			if asked := len(p.refreshRequests) == 1; asked != test.listed {
				t.Errorf("%d more lists are asked for", len(p.refreshRequests))
			}
			if !test.listed {
				return
			}

			while, asks = func() {}, []obj{{"id": "per_one", "sessionID": "ses_new", "action": "bash", "resources": []string{"ls"}}}
			if err := s.refreshScope(t.Context(), bound); err != nil {
				t.Fatal(err)
			}
			if row = s.sessions["v2~ses_new"]; !row.Attention.Known || row.Attention.Permissions != 1 || len(s.inbox) != 1 {
				t.Errorf("then listed as %+v, with %d requests to answer", row, len(s.inbox))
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
	p := &Provider{Config: Config{ID: "v2", Protocol: "v2"}}
	s.providers[p.ID] = p
	session := obj{"id": "ses_second", "title": "Second", "location": obj{"directory": second.Directory}}
	s.save(p.inWorkspace("second", second), session, "running", nil)

	stream := make(chan obj)
	listCalls := make(chan string, 8)
	block, release := make(chan struct{}), make(chan struct{})
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/event":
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
		case "/api/session":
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
				writeJSON(w, obj{"data": []obj{session}})
			} else {
				writeJSON(w, obj{"data": []obj{}})
			}
		case "/api/session/active":
			writeJSON(w, obj{"data": obj{"ses_second": obj{"type": "running"}}})
		case "/api/permission/request", "/api/form":
			writeJSON(w, obj{"data": []obj{}})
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
			next := s.broker.nextSignal()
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
		case stream <- obj{"type": kind, "location": obj{"directory": dir}, "data": data}:
		case <-time.After(3 * time.Second):
			t.Fatalf("native monitor did not read %s", kind)
		}
	}
	send(first.Directory, "session.created", obj{"info": obj{"id": "ses_first", "location": obj{"directory": first.Directory}}})
	if dir := waitForRefresh(t, listCalls); dir != first.Directory {
		t.Fatalf("refreshed unrelated workspace %q", dir)
	}
	send(second.Directory, "session.text.delta", obj{"sessionID": "ses_second", "assistantMessageID": "message", "delta": "streaming"})
	waitEvent("text-delta", func(event Event) bool {
		return event.Key == "v2~ses_second" && strings.Contains(string(event.Data), "streaming")
	})
	close(release)
}

func TestUnregisterRejectsMalformedNativeSnapshots(t *testing.T) {
	for _, protocol := range []string{"v2"} {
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
			p := (&Provider{Config: Config{ID: "v2", Protocol: "v2"}}).inWorkspace("project", ws)
			s.save(p, obj{"id": "ses_one", "title": "Cached", "location": obj{"directory": dir}}, "idle", nil)
			native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/session":
					if mode == "replaced-during-list" {
						if err := os.Rename(dir, filepath.Join(parent, "moved")); err != nil {
							t.Error(err)
						}
						if err := os.Mkdir(dir, 0700); err != nil {
							t.Error(err)
						}
					}
					writeJSON(w, obj{"data": []obj{}})
				case "/api/session/active":
					writeJSON(w, obj{"data": obj{}})
				case "/api/permission/request", "/api/form":
					writeJSON(w, obj{"data": []obj{}})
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
				if err := s.refreshScope(context.Background(), scope); err != nil {
					t.Fatal(err)
				}
			}
			if _, cached := s.sessions["v2~ses_one"]; cached != (mode != "present") {
				t.Fatalf("cached session present=%t", cached)
			}
		})
	}
}

// The user can delete the folder an agent works in, and so can the agent. Its
// session goes on, asks and ends like any other.
func TestASessionOutlivesItsFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "project")
	s := newState()
	ws := Workspace{ID: "ws", Directory: dir}
	s.projects["project"] = Project{ID: "project", Directory: dir, Workspaces: []Workspace{ws}}
	said := &saidNative{answers: map[string]any{}}
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { said.answer(w, r) }))
	defer native.Close()
	p := (&Provider{Config: Config{ID: "v2", Protocol: "v2"}, address: native.URL, client: native.Client()}).inWorkspace("project", ws)
	session := saidSession("ses_one", "폴더 정리", dir)
	s.save(p, session, "running", nil)
	expect := func(when, status string, attention Attention) {
		t.Helper()
		if err := s.refreshScope(t.Context(), p); err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if got := s.sessions["v2~ses_one"]; got.Status != status || got.Attention != attention {
			t.Errorf("%s: %q %+v, want %q %+v", when, got.Status, got.Attention, status, attention)
		}
	}

	said.sessions(session)
	said.say("/api/session/active", obj{"ses_one": obj{"type": "running"}})
	said.say("/api/permission/request", []obj{{"id": "per_0000000000000000000000001", "sessionID": "ses_one", "action": "shell", "resources": []string{"git status"}}})
	expect("while it waits for the user", "running", Attention{Permissions: 1, Known: true})

	// The Provider was started again: it does not know the folder any more.
	gone := saidRefusal{http.StatusNotFound, obj{"_tag": "LocationNotFoundError", "message": "Location not found: " + dir}}
	said.say("/api/permission/request", gone)
	said.say("/api/form", gone)
	said.say("/api/session/active", obj{})
	expect("after a restart", "idle", Attention{Known: true})
}

// Browsers take "resync" to mean the state is canonical again and stop
// waiting. A resync whose reconcile failed is not announced; a later health
// tick that finds the Provider online tries it again, and the success is
// announced, once.
func TestFailedResyncIsRetriedBeforeItIsAnnounced(t *testing.T) {
	s := newState()
	s.resyncRetryDelay = time.Millisecond
	ws := Workspace{ID: "ws", Directory: t.TempDir()}
	s.projects["proj"] = Project{ID: "proj", Directory: ws.Directory, Workspaces: []Workspace{ws}}
	var failing atomic.Bool
	failing.Store(true)
	lists := make(chan struct{}, 16)
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/info":
			writeJSON(w, obj{"data": obj{}})
		case "/api/session":
			defer func() { lists <- struct{}{} }()
			if failing.Load() {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			writeJSON(w, obj{"data": []obj{}})
		case "/api/session/active":
			writeJSON(w, obj{"data": obj{}})
		case "/api/permission/request", "/api/form":
			writeJSON(w, obj{"data": []obj{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer native.Close()
	p := &Provider{Config: Config{ID: "v2", Protocol: "v2"}, address: native.URL, client: native.Client()}
	s.providers[p.ID] = p
	queue := &refreshQueue{wake: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.refreshNative(ctx, p, queue) }()
	defer func() { cancel(); <-done }()

	resyncs := func(wait time.Duration) int {
		deadline := time.Now().Add(wait)
		for {
			s.mu.Lock()
			n := 0
			for _, event := range s.history {
				if event.Kind == "resync" {
					n++
				}
			}
			s.mu.Unlock()
			if n > 0 || time.Now().After(deadline) {
				return n
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	s.mu.Lock()
	s.sessions["v2~s"] = Session{Key: "v2~s", Native: "s", Provider: "v2", Project: "proj", Workspace: "ws"}
	s.mu.Unlock()
	queue.add(nil, false, true)
	waitForRefresh(t, lists)
	if n := resyncs(300 * time.Millisecond); n != 0 {
		t.Fatalf("a failed reconcile was announced as a resync (%d)", n)
	}
	// Execution recovery reads histories on its own; it does not wait for
	// the session list.
	s.mu.Lock()
	recovering := s.executions["v2~s"] != nil && s.executions["v2~s"].pending
	s.mu.Unlock()
	if !recovering {
		t.Fatal("execution recovery was not queued by a resync whose reconcile failed")
	}
	// Still failing: the health tick retries, and still announces nothing.
	queue.add(nil, true, false)
	waitForRefresh(t, lists)
	if n := resyncs(300 * time.Millisecond); n != 0 {
		t.Fatalf("a failed retry was announced as a resync (%d)", n)
	}
	failing.Store(false)
	queue.add(nil, true, false)
	waitForRefresh(t, lists)
	if n := resyncs(3 * time.Second); n != 1 {
		t.Fatalf("the reconcile that succeeded was announced %d times", n)
	}
	// The retry is settled: a later tick of a healthy Provider is a plain poll.
	queue.add(nil, true, false)
	select {
	case <-lists:
	case <-time.After(300 * time.Millisecond):
	}
	if n := resyncs(300 * time.Millisecond); n != 1 {
		t.Fatalf("resync announced again after it was settled (%d)", n)
	}
}

// One workspace that Native cannot list must not hold back the rest for
// good: after resyncRetries failed tries the resync is announced as it is,
// once, and the ticks go back to plain polls.
func TestResyncThatKeepsFailingIsAnnouncedAfterItsRetries(t *testing.T) {
	s := newState()
	s.resyncRetryDelay = time.Millisecond
	ws := Workspace{ID: "ws", Directory: t.TempDir()}
	s.projects["proj"] = Project{ID: "proj", Directory: ws.Directory, Workspaces: []Workspace{ws}}
	lists := make(chan struct{}, 64)
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/info":
			writeJSON(w, obj{"data": obj{}})
		case "/api/session":
			defer func() { lists <- struct{}{} }()
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		default:
			writeJSON(w, obj{"data": obj{}})
		}
	}))
	defer native.Close()
	p := &Provider{Config: Config{ID: "v2", Protocol: "v2"}, address: native.URL, client: native.Client()}
	s.providers[p.ID] = p
	queue := &refreshQueue{wake: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.refreshNative(ctx, p, queue) }()
	defer func() { cancel(); <-done }()
	resyncs := func() int {
		s.mu.Lock()
		defer s.mu.Unlock()
		n := 0
		for _, event := range s.history {
			if event.Kind == "resync" {
				n++
			}
		}
		return n
	}
	queue.add(nil, false, true)
	waitForRefresh(t, lists)
	for try := 1; try <= resyncRetries; try++ {
		time.Sleep(50 * time.Millisecond) // past the retry delay; the reconcile of the last try has ended
		if n := resyncs(); n != 0 {
			t.Fatalf("announced before retry %d of %d", try, resyncRetries)
		}
		queue.add(nil, true, false)
		waitForRefresh(t, lists)
	}
	deadline := time.Now().Add(3 * time.Second)
	for resyncs() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	for range 3 {
		queue.add(nil, true, false)
		time.Sleep(50 * time.Millisecond)
	}
	if n := resyncs(); n != 1 {
		t.Fatalf("a resync that kept failing was announced %d times, want once", n)
	}
}
