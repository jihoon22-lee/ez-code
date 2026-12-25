package ade

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Switch the storage of a stopped, isolated Provider through the public
// route. No executable or existing profile is needed for a Pi session path.
func TestProviderStoreRoundTripAndWriteFailure(t *testing.T) {
	f := newNativeConfigFixture(t, Config{})
	s := f.s
	registry, projects, err := openProjects(f.root, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { registry.db.Close() })
	s.registry = registry
	project := projects[0]
	s.projects[project.ID] = project
	first, second := t.TempDir(), t.TempDir()
	cfg := Config{ID: "p1", Name: "Pi", Protocol: protocolPiRPC, Version: "1.11.0", Profile: f.profile, SessionPath: first, Env: map[string]string{piSessions: first}}
	if err := s.bindStore(t.Context(), &cfg); err != nil {
		t.Fatal(err)
	}
	if err := writeProvidersJSON([]Config{cfg}); err != nil {
		t.Fatal(err)
	}
	c := s.controls[cfg.ID]
	c.config = cfg
	c.lastSeen = 42
	s.providers[cfg.ID] = inactiveProvider(cfg)
	row := Session{Provider: cfg.ID, Key: "p1~one", Native: "one", Project: project.ID, Workspace: project.Workspaces[0].ID, Title: "first record", Status: "idle"}
	s.sessions[row.Key] = row
	s.cacheDirty[cfg.ID] = true
	key := attentionKey{row.Key, "question", "q1"}
	s.deliveries[key] = "pending"
	s.a2aMarks[row.Key] = a2aMark{State: "working", Since: 123}
	s.a2aDirty[row.Key] = true
	s.a2aMarks["other~kept"] = a2aMark{State: "idle", Since: 999}
	path := "/api/providers/" + cfg.ID
	change := func(next string, status int) {
		t.Helper()
		w := f.call("PATCH", path, obj{"env": obj{piSessions: next}})
		if w.Code != status {
			t.Fatalf("status %d expected %d: %s", w.Code, status, w.Body)
		}
		stored, err := readProvidersJSON()
		if err != nil || len(stored) != 1 || stored[0].SessionPath != c.config.SessionPath || s.providers["p1"].SessionPath != c.config.SessionPath {
			t.Fatal("live and stored choices diverged", err)
		}
	}
	c.lifecycle = "running"
	change(second, 409)
	c.lifecycle = "stopped"
	if _, err := registry.db.Exec("CREATE TRIGGER refuse_cache BEFORE INSERT ON provider_summary BEGIN SELECT RAISE(ABORT,'unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	change(second, 503)
	if s.sessions[row.Key].Title != row.Title || !s.cacheDirty["p1"] || !s.a2aDirty[row.Key] || c.config.SessionPath != first {
		t.Fatal("a failed save dropped the old state")
	}
	if _, err := registry.db.Exec("DROP TRIGGER refuse_cache"); err != nil {
		t.Fatal(err)
	}
	change(second, 200)
	if c.config.storageScope == "" || c.lastSeen != 0 || s.sessions[row.Key].Title != "" || s.deliveries[key] != "" || s.a2aMarks[row.Key].Since != 0 || s.a2aMarks["other~kept"].Since != 999 {
		t.Fatal("the new store inherited transient state or detached another provider")
	}
	scope := c.config.storageScope
	row.Title = "second record"
	row.StorageScope = scope
	s.sessions[row.Key] = row
	s.cacheDirty["p1"] = true
	change(first, 200)
	if got := s.sessions[row.Key]; got.Title != "first record" || got.StorageScope != "" || c.lastSeen != 42 || s.a2aMarks[row.Key].Since != 123 {
		t.Fatalf("first store restore: title %q, last seen %d", got.Title, c.lastSeen)
	}
	change(second, 200)
	if got := s.sessions[row.Key]; got.Title != "second record" || got.StorageScope != scope {
		t.Fatalf("second store restore: title %q", got.Title)
	}
	if w := f.call("DELETE", path, nil); w.Code != http.StatusNoContent {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	if s.providers["p1"] != nil || s.controls["p1"] != nil || s.sessions[row.Key].Native != "" {
		t.Fatal("visible after removal")
	}
	var n int
	if err := registry.db.QueryRow("SELECT count(*) FROM provider_summary WHERE id='p1'").Scan(&n); err != nil || n != 2 {
		t.Fatalf("removed history %d, %v", n, err)
	}
}

func TestProviderRegistryFailureDoesNotPublishChanges(t *testing.T) {
	f := newNativeConfigFixture(t, Config{})
	id := "/api/providers/p1"
	add := obj{"id": "new", "profile": t.TempDir(), "executable": "/bin/true", "version": "2.6.7", "management": "managed"}
	check := func(method, path string, in obj, want int) {
		t.Helper()
		w := f.call(method, path, in)
		if w.Code != want {
			t.Fatalf("%s %s = %d, want %d: %.160s", method, path, w.Code, want, w.Body.String())
		}
	}
	check("GET", "/api/providers/removed/logs", nil, 404)
	check("PATCH", "/api/providers/removed", obj{"name": "other"}, 404)
	check("DELETE", "/api/providers/removed", nil, 404)
	check("PATCH", id, obj{"executable": "relative"}, 400)
	for key, value := range (obj{"id": " ", "profile": "relative", "protocol": "unused", "executable": filepath.Join(f.root, "missing")}) {
		before := add[key]
		add[key] = value
		check("POST", "/api/providers", add, 400)
		if before == nil {
			delete(add, key)
		} else {
			add[key] = before
		}
	}
	add["id"] = "p1"
	check("POST", "/api/providers", add, 409)
	add["id"] = "new"
	ctrl := f.s.controls["p1"]
	ctrl.op.Lock()
	check("PATCH", id, obj{"name": "other"}, 409)
	check("DELETE", id, nil, 409)
	ctrl.op.Unlock()
	ctrl.lifecycle = "running"
	check("DELETE", id, nil, 409)
	ctrl.lifecycle = "stopped"
	if err := os.WriteFile(filepath.Join(f.root, "providers.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	check("PATCH", id, obj{"name": "other"}, 500)
	check("DELETE", id, nil, 500)
	check("POST", "/api/providers", add, 500)
	if f.s.controls["p1"] != ctrl || ctrl.config.Name != "P1" || len(f.s.providers) != 1 {
		t.Fatal("failed update was made visible")
	}
	data, err := os.ReadFile(filepath.Join(f.root, "providers.json"))
	if err != nil || strings.TrimSpace(string(data)) != "{" {
		t.Fatal("overwrote unreadable registration", err)
	}
}
