package ade

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeProvidersAt writes the providers.json of the instance root.
func writeProvidersAt(t *testing.T, root string, configs ...Config) {
	t.Helper()
	raw, err := json.Marshal(configs)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "providers.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// recordedCarriers lists the Providers the registry records as carriers.
func recordedCarriers(t *testing.T, f *trustFixture) []string {
	t.Helper()
	rows, err := f.s.registry.db.Query("SELECT provider FROM config_trust_carriers ORDER BY provider")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	found := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		found = append(found, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return found
}

// carriedProject is the one Project of the fixture, which an earlier release
// trusted.
func carriedProject(t *testing.T, f *trustFixture) Project {
	t.Helper()
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	for _, project := range f.s.projects {
		if !project.ConfigTrustCarried {
			t.Fatalf("the Project an earlier release trusted: %+v", project)
		}
		return project
	}
	t.Fatal("no Project")
	return Project{}
}

// askedThrough sends a request about the Project's folder through p and
// returns what the gate said; Native heard it only when it was let through.
func askedThrough(t *testing.T, f *trustFixture, p *Provider, project Project) error {
	t.Helper()
	f.native.forget()
	dir := project.Workspaces[0].Directory
	_, err := p.inWorkspace(project.ID, project.Workspaces[0]).call(context.Background(), "GET", "/api/skill?location%5Bdirectory%5D="+url.QueryEscape(dir), nil)
	if sent := len(f.native.about(dir)) != 0; sent != (err == nil) {
		t.Fatalf("%s: sent %v with %v", p.ID, sent, err)
	}
	return err
}

// onFixtureNative is a Provider called id that talks to the fixture's Native.
func onFixtureNative(t *testing.T, f *trustFixture, id string) *Provider {
	return &Provider{Config: Config{ID: id, Protocol: "v2", Profile: t.TempDir()}, epoch: "gen",
		address: f.reads.address, client: f.reads.client, exited: make(chan struct{}), trust: f.s.trust}
}

// The Providers a trust from before the question covers are taken from
// providers.json when this release first opens the registry. A Provider
// registered after that is not one of them, even when it is registered
// before anything else looked at the carriers.
func TestAProviderRegisteredAfterTheUpgradeIsNotACarrier(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	earlierRegistry(t, root, map[string]bool{"old": true})
	off := false
	writeProvidersAt(t, root,
		Config{ID: "reads", Name: "reads", Protocol: "v2", Version: "2.4.3", Profile: filepath.Join(root, "profiles", "reads")},
		Config{ID: "plain", Name: "plain", Protocol: "v2", Version: "2.4.3", Profile: filepath.Join(root, "profiles", "plain"), EnableProjectConfig: &off})
	f := newTrustFixtureOn(t, root)
	// The Provider routes include the extension routes the fixture has.
	providers := http.NewServeMux()
	f.s.providerCRUDRoutes(providers, context.Background(), "", "")
	project := carriedProject(t, f)
	executable := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\necho 2.4.3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	providers.ServeHTTP(rec, httptest.NewRequest("POST", "/api/providers", strings.NewReader(jsonText(obj{"id": "late", "version": "2.4.3",
		"executable": executable, "enableProjectConfig": true, "startupPolicy": "manual"}))))
	if rec.Code != 200 {
		t.Fatalf("registering a Provider: %d %s", rec.Code, rec.Body)
	}
	if got := recordedCarriers(t, f); !slices.Equal(got, []string{"reads"}) {
		t.Fatalf("the registry records the carriers %v, want [reads]", got)
	}
	if f.s.trust.carrier("late") || !f.s.trust.carrier("reads") {
		t.Fatalf("carriers: late %v, reads %v", f.s.trust.carrier("late"), f.s.trust.carrier("reads"))
	}
	if err := askedThrough(t, f, onFixtureNative(t, f, "late"), project); !errors.Is(err, errConfigCarried) {
		t.Fatalf("the Provider registered after the upgrade: %v", err)
	}
	if err := askedThrough(t, f, f.reads, project); err != nil {
		t.Fatalf("a Provider of providers.json when the registry was first opened: %v", err)
	}
}

// Providers that cannot be read when this release first opens the registry
// leave a trust from before the question covering none: the take is not put
// off to a later, different list.
func TestCarriedTrustCoversNoProviderWhenTheListCannotBeRead(t *testing.T) {
	root := t.TempDir()
	earlierRegistry(t, root, map[string]bool{"old": true})
	if err := os.WriteFile(filepath.Join(root, "providers.json"), []byte(`[{"id":`), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newTrustFixtureOn(t, root)
	project := carriedProject(t, f)
	// The list reads again by the time the Daemon starts its Providers.
	writeProvidersAt(t, root, f.reads.Config, f.plain.Config)
	if err := f.s.keepCarriers([]Config{f.reads.Config, f.plain.Config}); err != nil {
		t.Fatal(err)
	}
	if got := recordedCarriers(t, f); len(got) != 0 || f.s.trust.carrier("reads") {
		t.Fatalf("carriers after a list that could not be read: recorded %v, reads %v", got, f.s.trust.carrier("reads"))
	}
	if err := askedThrough(t, f, f.reads, project); !errors.Is(err, errConfigCarried) {
		t.Fatalf("a Provider of a list that could not be read: %v", err)
	}
}
