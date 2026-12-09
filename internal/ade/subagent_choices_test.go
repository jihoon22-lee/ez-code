package ade

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
)

// A sub-agent session keeps its sub-agent mode (for example "general"), which
// Native lists but pickers do not offer.
func TestDiscoverChoicesListsSubAgentModesSeparately(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/model":
			_ = json.NewEncoder(w).Encode(obj{"data": []obj{{"id": "demo", "providerID": "demo", "enabled": true}}})
		case "/api/agent":
			_ = json.NewEncoder(w).Encode(obj{"data": []obj{
				{"id": "build", "mode": "primary"},
				{"id": "plan", "mode": "primary"},
				{"id": "general", "mode": "subagent"},
				{"id": "title", "mode": "primary", "hidden": true},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p := &Provider{Config: Config{ID: "v2", Protocol: "v2"}, address: srv.URL, client: srv.Client()}
	options, err := p.discoverChoices(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(options.agents, []string{"build", "plan"}) {
		t.Fatalf("pickers must offer only primary agents: %v", options.agents)
	}
	if !slices.Equal(options.listedAgents, []string{"build", "general", "plan", "title"}) {
		t.Fatalf("every listed agent must be known: %v", options.listedAgents)
	}
}

func TestSessionMayUseItsOwnListedSubAgentMode(t *testing.T) {
	p := &Provider{Config: Config{ID: "native", Protocol: "v2"}, catalog: new(atomic.Pointer[nativeCatalog])}
	p.catalog.Store(&nativeCatalog{agents: []string{"build"}, listedAgents: []string{"build", "general"}, models: []string{"demo/demo"}})
	if !sessionChoicesAvailable(p, Session{Agent: "general", Model: "demo/demo"}) {
		t.Fatal("a sub-agent session must be able to use its own listed agent")
	}
	if sessionChoicesAvailable(p, Session{Agent: "removed", Model: "demo/demo"}) {
		t.Fatal("an agent Native no longer lists must stay unavailable")
	}
	if _, err := p.createSession(t.Context(), "x", "general", "demo/demo", ""); err == nil {
		t.Fatal("new sessions must still require a primary agent")
	}
}

// A queued prompt whose session choices are gone must not wait forever.
func TestQueueBlocksItemWhoseChoicesAreUnavailable(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "queue.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := initQueue(db); err != nil {
		t.Fatal(err)
	}
	s := newState()
	s.generation = "gen"
	p := &Provider{Config: Config{ID: "native", Protocol: "v2"}, catalog: new(atomic.Pointer[nativeCatalog]), epoch: "ep"}
	s.providers[p.ID] = p
	s.health[p.ID] = Health{API: true, Stream: true}
	s.projects["proj"] = Project{ID: "proj", Directory: "/w", Workspaces: []Workspace{{ID: "ws", Directory: "/w"}}}
	row := Session{Key: "native~s1", Native: "s1", Provider: p.ID, Project: "proj", Workspace: "ws", Agent: "removed", Model: "demo/demo", Status: "idle", Attention: Attention{Known: true}}
	s.sessions[row.Key] = row
	insert := func(id string) queueItem {
		if _, err := db.Exec("INSERT INTO prompt_queue(id,session,project,workspace,epoch,generation,text,state,revision,position) VALUES(?,?,?,?,?,?,?,?,?,?)",
			id, row.Key, "proj", "ws", "ep", "gen", "next", "waiting", 1, 1); err != nil {
			t.Fatal(err)
		}
		return queueItem{ID: id, Session: row.Key, Project: "proj", Workspace: "ws", Epoch: "ep", Generation: "gen", Text: "next", State: "waiting", Revision: 1}
	}
	state := func(id string) string {
		var st string
		if err := db.QueryRow("SELECT state FROM prompt_queue WHERE id=?", id).Scan(&st); err != nil {
			t.Fatal(err)
		}
		return st
	}

	// Catalog still loading: keep waiting.
	s.drainQueueItem(t.Context(), db, insert("loading"))
	if got := state("loading"); got != "waiting" {
		t.Fatalf("an empty catalog must not block the item, got %s", got)
	}

	// Loaded catalog without the session's agent: blocked, not waiting forever.
	p.catalog.Store(&nativeCatalog{agents: []string{"build"}, listedAgents: []string{"build"}, models: []string{"demo/demo"}})
	s.drainQueueItem(t.Context(), db, insert("gone"))
	if got := state("gone"); got != "blocked" {
		t.Fatalf("an unavailable agent must block the item, got %s", got)
	}
}
