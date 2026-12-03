package ade

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGlobalSearchRetainsSessionAndProjectIdentity(t *testing.T) {
	s := newState()
	p := &Provider{Config: Config{ID: "native", Name: "OpenCode"}, epoch: "one"}
	s.providers[p.ID] = p
	s.health[p.ID] = Health{API: true}
	for _, name := range []string{"alpha", "beta"} {
		ws := Workspace{ID: "ws-" + name, Directory: "/sample/" + name}
		s.projects[name] = Project{ID: name, Name: "프로젝트 " + name, Workspaces: []Workspace{ws}}
		row := Session{Key: "native~" + name, Native: name, Project: name, Provider: "native", Workspace: ws.ID, Title: "검토", Status: "running"}
		s.sessions[row.Key] = row
		s.executionFor(row.Key).tracker.restore([]ExecutionItem{{ID: "task", Kind: "tool", Status: "failed", Title: "자료 확인", Source: "sse", Epoch: p.epoch, Observed: 1}})
	}
	query := func(q string) []searchResult {
		w := httptest.NewRecorder()
		s.search(w, httptest.NewRequest("GET", "/api/search?q="+q, nil))
		var result struct{ Items []searchResult }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatalf("search %s: %d", q, w.Code)
		}
		return result.Items
	}
	if got := query("beta+도구+실패"); len(got) != 1 || got[0].Session != "native~beta" || got[0].Workspace != "ws-beta" || got[0].Epoch != "one" {
		t.Fatalf("incorrect task search %+v", got)
	}
	items := query("검토")
	owners := map[string]bool{}
	for _, item := range items {
		if item.Kind == "session" {
			owners[item.Project] = true
		}
	}
	if len(owners) != 2 {
		t.Fatalf("same-title sessions collided: %+v", items)
	}
	if got := query("프로젝트+alpha"); len(got) == 0 || got[0].Kind != "project" || got[0].Project != "alpha" {
		t.Fatalf("incorrect project %+v", got)
	}
}

func TestDetailSubscriberIsBoundToSessionAndProviderGeneration(t *testing.T) {
	s := newState()
	p := &Provider{Config: Config{ID: "p"}, epoch: "old"}
	s.providers["p"] = p
	s.sessions["p~s"] = Session{Key: "p~s", Provider: "p"}
	s.emit("p~s", "text", Message{Text: "old generation"})
	p.epoch = "current"
	s.emit("", "projects", obj{"label": "unrelated global data"})
	s.emit("p~other", "text", Message{Text: "other session"})
	s.emit("p~s", "detail", obj{"messageID": "right-message"})
	request := func(cursor, epoch string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/events?session=p~s&detailOnly=1&epoch="+epoch, nil)
		if cursor != "" {
			r.Header.Set("Last-Event-ID", cursor)
		}
		ctx, cancel := context.WithCancel(r.Context())
		cancel()
		w := httptest.NewRecorder()
		s.events(w, r.WithContext(ctx))
		return w
	}
	w := request(s.generation+":0", "current")
	if !strings.Contains(w.Body.String(), "right-message") || strings.Contains(w.Body.String(), "old generation") || strings.Contains(w.Body.String(), "unrelated global") || strings.Contains(w.Body.String(), "other session") {
		t.Fatal(w.Body.String())
	}
	if w = request("", "old"); w.Code != 409 {
		t.Fatal("accepted stale epoch")
	}
	w = request("", "current")
	if !strings.Contains(w.Body.String(), "event: resync") || strings.Contains(w.Body.String(), "\"projects\"") {
		t.Fatal("detail reset included the full registry", w.Body.String())
	}
}

func TestMultiplexedSnapshotReplayAndScope(t *testing.T) {
	s := newState()
	p := &Provider{Config: Config{ID: "p"}, epoch: "one"}
	s.providers[p.ID] = p
	s.health[p.ID] = Health{Process: true, API: true}
	for _, key := range []string{"p~a", "p~b", "p~other"} {
		s.sessions[key] = Session{Key: key, Provider: "p"}
		msg := Message{ID: "message", Role: "assistant", Text: "partial-" + key}
		s.live[key] = msg
		s.emit(key, "text", msg)
	}
	s.emit("", "resync", nil)
	read := func(cursor, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/events?multiplex=1&"+path, nil)
		if cursor != "" {
			r.Header.Set("Last-Event-ID", cursor)
		}
		ctx, cancel := context.WithCancel(r.Context())
		cancel()
		w := httptest.NewRecorder()
		s.events(w, r.WithContext(ctx))
		return w
	}
	for _, cursor := range []string{"", s.generation + ":0"} {
		w := read(cursor, "session=p~a&session=p~b")
		body := w.Body.String()
		if w.Code != 200 || !strings.Contains(body, "partial-p~a") || !strings.Contains(body, "partial-p~b") || strings.Contains(body, "partial-p~other") || !strings.Contains(body, "\"providerEpoch\":\"one\"") {
			t.Fatalf("incorrect scoped text: %s", body)
		}
		if cursor == "" && !strings.Contains(body, "event: snapshot") {
			t.Fatal("missing registry snapshot")
		}
		if cursor != "" && !strings.Contains(body, "event: resync") {
			t.Fatal("missing global event replay")
		}
	}
	if w := read("", "session=a&session=b&session=c"); w.Code != 400 {
		t.Fatalf("unbounded detail subscription: %d", w.Code)
	}
}
