package ade

import (
	"bytes"
	"database/sql"
	"encoding/json"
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

	idx, err := initMessageSearchIndex(db)
	if err != nil {
		t.Fatalf("initMessageSearchIndex failed: %v", err)
	}
	idx.indexMessages("prov~sess-1", "proj-1", "결제 모듈 리팩터링", []Message{
		{ID: "m1", Role: "user", Text: "Stripe webhook retry 정책을 지수 백오프로 바꿔줘"},
		{ID: "m2", Role: "assistant", Text: "지수 백오프(exponential backoff)와 멱등키 검증을 적용했습니다."},
	})

	// English search
	hitsEn := idx.search("exponential", 5)
	if len(hitsEn) != 1 || hitsEn[0].Session != "prov~sess-1" {
		t.Fatalf("expected 1 English hit, got %+v", hitsEn)
	}
	// Korean search
	hitsKo := idx.search("지수 백오프", 5)
	if len(hitsKo) != 1 || !strings.Contains(hitsKo[0].Snippet, "지수 백오프") {
		t.Fatalf("expected 1 Korean hit, got %+v", hitsKo)
	}

	// Verify GET /api/search returns messages array
	s := newState()
	s.searchIndex = idx
	s.projects["proj-1"] = Project{ID: "proj-1", Name: "billing", Workspaces: []Workspace{{ID: "ws-1", Directory: t.TempDir()}}}
	s.sessions["prov~sess-1"] = Session{Key: "prov~sess-1", Project: "proj-1", Workspace: "ws-1", Provider: "prov", Title: "결제 모듈 리팩터링"}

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
	if rec := postStash(obj{"action": "pop", "ref": "stash@{0}"}); rec.Code != 200 {
		t.Fatalf("stash pop failed: %d %s", rec.Code, rec.Body.String())
	}
	got, err := os.ReadFile(filepath.Join(dir, "keep.txt"))
	if err != nil || string(got) != "dirty-for-stash\n" {
		t.Fatalf("stash pop did not restore keep.txt: %q %v", string(got), err)
	}
}
