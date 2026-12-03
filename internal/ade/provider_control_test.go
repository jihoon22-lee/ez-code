package ade

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestStoppedSessionCacheRespectsProfileAndRegisteredWorkspace(t *testing.T) {
	s := newState()
	registry, projects, err := openProjects(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer registry.db.Close()
	s.registry = registry
	if err = s.openProviderCache(); err != nil {
		t.Fatal(err)
	}
	project := projects[0]
	s.projects[project.ID] = project
	p := inactiveProvider(Config{ID: "example", Profile: t.TempDir()})
	c := &providerControl{config: p.Config, lastSeen: 12345}
	s.controls = map[string]*providerControl{p.ID: c}
	s.providers[p.ID] = p
	active := Session{Native: "one", Key: "example~one", Provider: p.ID, Project: project.ID, Workspace: project.Workspaces[0].ID}
	removed := active
	removed.Native, removed.Key, removed.Workspace = "two", "example~two", "unregistered"
	s.sessions[active.Key], s.sessions[removed.Key] = active, removed
	if err = s.setStopped(p.Config, true); err != nil {
		t.Fatal(err)
	}
	if err = s.persistProvider(p.ID, true); err != nil {
		t.Fatal(err)
	}
	clear(s.sessions)
	test := &providerControl{}
	changed := inactiveProvider(Config{ID: p.ID, Profile: filepath.Join(p.Profile, "other")})
	if stopped, err := s.restoreProvider(changed, test); err != nil || stopped || test.lastSeen != 0 || len(s.sessions) != 0 {
		t.Fatalf("another profile inherited state: stopped=%v err=%v", stopped, err)
	}
	if stopped, err := s.restoreProvider(p, test); err != nil || !stopped || test.lastSeen != c.lastSeen || len(s.sessions) != 1 || s.sessions[active.Key] != active {
		t.Fatalf("incorrect offline restoration: stopped=%v seen=%d sessions=%v err=%v", stopped, test.lastSeen, s.sessions, err)
	}
}

func TestConfirmationMatchesCurrentImpact(t *testing.T) {
	now := time.Now()
	one := []impact{{Key: "p~one", Reason: "실행 중"}}
	for _, tc := range []struct {
		name, action, epoch string
		affected            []impact
		delay               time.Duration
		want                bool
	}{
		{"unchanged", "stop", "first", one, time.Second, true},
		{"expired", "stop", "first", one, 2 * time.Minute, false},
		{"different action", "restart", "first", one, 0, false},
		{"new process", "stop", "second", one, 0, false},
		{"new task", "stop", "first", []impact{one[0], {Key: "p~two", Reason: "질문"}}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &providerControl{}
			if c.confirmImpact("stop", "first", "", one, now) || c.confirm.token == "" {
				t.Fatal("first request must return a confirmation challenge")
			}
			if got := c.confirmImpact(tc.action, tc.epoch, c.confirm.token, tc.affected, now.Add(tc.delay)); got != tc.want {
				t.Fatalf("accepted = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNativeSelectionAndCatalogChanges(t *testing.T) {
	for _, protocol := range []string{"v1", "v2"} {
		t.Run(protocol, func(t *testing.T) {
			s := newState()
			p := &Provider{Config: Config{ID: "native", Protocol: protocol}, catalog: new(atomic.Pointer[nativeCatalog])}
			p.catalog.Store(&nativeCatalog{agents: []string{"build"}, models: []string{"custom/team/model"}})
			s.save(p, obj{"id": "one", "agent": "old"}, "idle", nil)
			ref := obj{"id": "team/model", "providerID": "custom"}
			if protocol == "v1" {
				s.nativeEvent(t.Context(), p, obj{"type": "session.updated", "properties": obj{"info": obj{"id": "one", "agent": "build", "model": ref}}})
			} else {
				s.nativeEvent(t.Context(), p, obj{"type": "session.agent.selected", "data": obj{"sessionID": "one", "agent": "build"}})
				s.nativeEvent(t.Context(), p, obj{"type": "session.model.selected", "data": obj{"sessionID": "one", "model": ref}})
			}
			row := s.sessions["native~one"]
			if row.Agent != "build" || row.Model != "custom/team/model" || !sessionChoicesAvailable(p, row) {
				t.Fatalf("unexpected session choices: %#v", row)
			}
			p.catalog.Store(&nativeCatalog{agents: []string{"build"}, models: []string{"custom/other"}})
			if sessionChoicesAvailable(p, row) || !sessionChoicesAvailable(p, Session{}) {
				t.Fatal("only absent choices may use native defaults")
			}
			p.catalog.Store(&nativeCatalog{agents: []string{"build"}})
			if sessionChoicesAvailable(p, Session{}) {
				t.Fatal("empty catalog must disable submission")
			}
		})
	}
}

func TestFailedCustomLaunchReportsAttemptedProfile(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	cfg := Config{ID: "local", Profile: filepath.Join(root, "profile"), Protocol: "v1", Executable: filepath.Join(root, "missing-executable")}
	if err := os.MkdirAll(filepath.Join(cfg.Profile, "config"), 0700); err != nil {
		t.Fatal(err)
	}
	c := &providerControl{config: cfg}
	s := newState()
	s.controls = map[string]*providerControl{cfg.ID: c}
	cfg.NativeConfig = filepath.Join(cfg.Profile, "config", "custom.json")
	data, err := json.Marshal([]Config{cfg})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "providers.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.launch(context.Background(), c, t.TempDir(), ""); err == nil {
		t.Fatal("missing config unexpectedly launched")
	}
	view := s.providerViews()[0]
	if view["lifecycle"] != "failed" || view["demoProfile"] != false || view["nativeConfigFile"] != "custom.json" ||
		view["configRegistry"] != filepath.Join(root, "providers.json") {
		t.Fatalf("incorrect setup diagnostics: %v", view)
	}
}
