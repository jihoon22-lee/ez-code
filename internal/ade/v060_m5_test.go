package ade

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestV060M5WorkspaceWatcherEmitsDebouncedWorkspaceChanged(t *testing.T) {
	dir := initTestGitRepo(t)
	s := newState()
	ws := Workspace{ID: "ws-watch", Directory: dir}
	proj := Project{ID: "proj-watch", Name: "watch", Directory: dir, Workspaces: []Workspace{ws}}
	s.projects[proj.ID] = proj

	ww, err := newWorkspaceWatcher(s)
	if err != nil {
		t.Fatalf("newWorkspaceWatcher failed: %v", err)
	}
	defer ww.close()
	s.watcher = ww
	ww.sync([]Project{proj})

	// Subscribe an SSE client to observe workspace-changed
	client := newSSEClient("test-watch", false, "", "", true, false, nil)
	s.broker.subscribe(client)
	defer s.broker.unsubscribe(client)

	if err := os.WriteFile(filepath.Join(dir, "live-edit.txt"), []byte("hello watcher\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-client.ch:
			if ev.kind == "workspace-changed" && strings.Contains(string(ev.data), `"ws-watch"`) {
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for workspace-changed event from fsnotify watcher")
		}
	}
}

func TestV060M5MessageSearchIndexAndGlobalSearch(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	applyTestStoreSchema(t, db)

	idx, err := initMessageSearchIndex(db)
	if err != nil {
		t.Fatalf("initMessageSearchIndex failed: %v", err)
	}
	s := newState()
	s.searchIndex = idx
	dir := t.TempDir()
	s.projects["proj-1"] = Project{ID: "proj-1", Name: "billing", Workspaces: []Workspace{{ID: "ws-1", Directory: dir}}}
	s.providers["prov"] = &Provider{Config: Config{ID: "prov"}}
	owners := map[string]string{}
	for i := range 2 {
		key := fmt.Sprintf("prov~sess-%d", i+1)
		row := Session{Key: key, Native: fmt.Sprintf("sess-%d", i+1), Project: "proj-1", Workspace: "ws-1", Provider: "prov", Title: "결제 모듈 리팩터링"}
		s.sessions[key] = row
		owners[key] = searchOwner(row, dir, "")
		var msgs []historyMessage
		for j := 0; j <= i*30; j++ {
			msgs = append(msgs, historyMessage{Message: Message{ID: fmt.Sprintf("msg_%03d", j), Role: "user", Text: "지수 백오프 exponential backoff"}})
		}
		if err = idx.savePage(context.Background(), row, indexProgress{Owner: owners[key], Complete: true}, true, msgs); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{"exponential", "지수 백오프"} {
		hits, _, err := idx.search(context.Background(), q, 5, owners)
		if err != nil || len(hits) != 2 {
			t.Fatalf("distinct sessions: %v %v", hits, err)
		}
	}
	row := s.sessions["prov~sess-2"]
	row.Archived = true
	s.sessions[row.Key] = row
	req := httptest.NewRequest("GET", "/api/search?q=exponential", nil)
	rec := httptest.NewRecorder()
	s.search(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET /api/search failed: %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Messages []messageSearchHit `json:"messages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Messages) != 1 || resp.Messages[0].Session != "prov~sess-1" {
		t.Fatalf("expected search messages hit, got %+v", resp.Messages)
	}
}

func TestV060M5GitStashPushListPop(t *testing.T) {
	dir := initTestGitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("dirty-for-stash\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	s := newState()
	ws := Workspace{ID: "ws-stash", Directory: dir}
	s.projects["proj-stash"] = Project{ID: "proj-stash", Name: "stash", Directory: dir, Workspaces: []Workspace{ws}}
	mux := http.NewServeMux()
	s.gitRoutes(mux)

	postStash := func(payload obj) *httptest.ResponseRecorder {
		body, _ := json.Marshal(payload)
		req := httptest.NewRequest("POST", "/api/workspaces/ws-stash/git/stash", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	if rec := postStash(obj{"action": "push", "message": "wip-m5"}); rec.Code != 200 {
		t.Fatalf("stash push failed: %d %s", rec.Code, rec.Body.String())
	}
	listRec := postStash(obj{"action": "list"})
	if listRec.Code != 200 || !strings.Contains(listRec.Body.String(), "wip-m5") {
		t.Fatalf("stash list unexpected: %d %s", listRec.Code, listRec.Body.String())
	}
	if rec := postStash(obj{"action": "pop", "oid": fixtureGitOutput(t, dir, "rev-parse", "stash@{0}"), "ref": "stash@{0}"}); rec.Code != 200 {
		t.Fatalf("stash pop failed: %d %s", rec.Code, rec.Body.String())
	}
	got, err := os.ReadFile(filepath.Join(dir, "keep.txt"))
	if err != nil || string(got) != "dirty-for-stash\n" {
		t.Fatalf("stash pop did not restore keep.txt: %q %v", string(got), err)
	}
}
