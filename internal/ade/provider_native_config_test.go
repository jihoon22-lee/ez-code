package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type nativeConfigFixture struct {
	t       *testing.T
	s       *State
	mux     *http.ServeMux
	root    string
	profile string
	// secret is a readable regular file outside every profile.
	secret string
}

func newNativeConfigFixture(t *testing.T, cfg Config) *nativeConfigFixture {
	t.Helper()
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	profile := filepath.Join(root, "profiles", "p1")
	if err := os.MkdirAll(filepath.Join(profile, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(secret, []byte("PRIVATE-KEY-SENTINEL\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.ID, cfg.Name, cfg.Protocol, cfg.Version, cfg.Profile = "p1", "P1", "v2", "2.4.3", profile
	f := &nativeConfigFixture{t: t, s: newState(), mux: http.NewServeMux(), root: root, profile: profile, secret: secret}
	f.s.controls = map[string]*providerControl{"p1": {config: cfg, lifecycle: "stopped", logs: newNativeLogBuffer()}}
	f.s.providers["p1"] = inactiveProvider(cfg)
	if err := writeProvidersJSON([]Config{cfg}); err != nil {
		t.Fatal(err)
	}
	f.s.providerCRUDRoutes(f.mux, context.Background(), "", "")
	return f
}

func (f *nativeConfigFixture) file(name, content string) string {
	f.t.Helper()
	path := filepath.Join(f.profile, "config", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		f.t.Fatal(err)
	}
	return path
}

func (f *nativeConfigFixture) call(method, path string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		data, err := json.Marshal(body)
		if err != nil {
			f.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(method, path, reader))
	return w
}

func (f *nativeConfigFixture) stored() string {
	f.t.Helper()
	configs, err := readProvidersJSON()
	if err != nil || len(configs) == 0 {
		f.t.Fatalf("providers.json: %v %v", configs, err)
	}
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if configs[0].NativeConfig != f.s.controls["p1"].config.NativeConfig {
		f.t.Fatalf("providers.json has %q, the Daemon holds %q", configs[0].NativeConfig, f.s.controls["p1"].config.NativeConfig)
	}
	return configs[0].NativeConfig
}

func TestProviderPatchRefusesANativeConfigThatIsNotAConfigFile(t *testing.T) {
	for _, management := range []string{"", "managed", "external"} {
		t.Run("management "+management, func(t *testing.T) {
			f := newNativeConfigFixture(t, Config{Management: management})
			f.file("opencode.json", `{"model":"a/b"}`)
			if err := os.Symlink(f.secret, filepath.Join(f.profile, "config", "link.json")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Dir(f.secret), filepath.Join(f.profile, "config", "linked")); err != nil {
				t.Fatal(err)
			}
			for _, value := range []string{
				f.secret,
				"/etc/hostname",
				"../../../" + filepath.Base(filepath.Dir(f.secret)) + "/id_ed25519",
				filepath.Join(f.profile, "config", "..", "..", "..", "providers.json"),
				"link.json",
				"linked/id_ed25519",
				filepath.Join(f.profile, "config", "linked", "id_ed25519"),
				"missing.json",
				".",
				filepath.Join(f.profile, "config"),
			} {
				w := f.call("PATCH", "/api/providers/p1", obj{"nativeConfig": value})
				if w.Code != http.StatusBadRequest {
					t.Errorf("PATCH nativeConfig %q returned %d: %s", value, w.Code, w.Body.String())
				}
				if got := f.stored(); got != "" {
					t.Fatalf("PATCH nativeConfig %q stored %q", value, got)
				}
				if got := f.call("GET", "/api/providers/p1/config", nil); strings.Contains(got.Body.String(), "PRIVATE-KEY-SENTINEL") {
					t.Fatalf("after PATCH nativeConfig %q the config route returned a file outside the profile", value)
				}
			}
		})
	}
}

func TestProviderPatchAcceptsANativeConfigInsideTheProfile(t *testing.T) {
	t.Run("a relative name for a managed Provider", func(t *testing.T) {
		f := newNativeConfigFixture(t, Config{Management: "managed", NativeConfig: "opencode.json"})
		f.file("opencode.json", `{"model":"a/b"}`)
		f.file("team/alt.json", `{"model":"c/d"}`)
		// The web form sends the stored value back with every edit.
		if w := f.call("PATCH", "/api/providers/p1", obj{"name": "Renamed", "nativeConfig": "opencode.json"}); w.Code != http.StatusOK {
			t.Fatalf("unchanged relative nativeConfig: %d %s", w.Code, w.Body.String())
		}
		if w := f.call("PATCH", "/api/providers/p1", obj{"nativeConfig": "team/alt.json"}); w.Code != http.StatusOK || f.stored() != "team/alt.json" {
			t.Fatalf("relative nativeConfig: %d %s, stored %q", w.Code, w.Body.String(), f.stored())
		}
		if w := f.call("GET", "/api/providers/p1/config", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `c/d`) {
			t.Fatalf("GET config after PATCH: %d %s", w.Code, w.Body.String())
		}
		if w := f.call("PATCH", "/api/providers/p1", obj{"nativeConfig": ""}); w.Code != http.StatusOK || f.stored() != "" {
			t.Fatalf("clearing nativeConfig: %d %s, stored %q", w.Code, w.Body.String(), f.stored())
		}
	})
	// An external Provider is started with an absolute config path, so a name
	// inside its profile is stored resolved.
	t.Run("a name or a path inside the profile of an external Provider", func(t *testing.T) {
		f := newNativeConfigFixture(t, Config{Management: "external"})
		inside := f.file("opencode.json", `{"model":"a/b"}`)
		for _, value := range []string{"opencode.json", inside} {
			if w := f.call("PATCH", "/api/providers/p1", obj{"nativeConfig": ""}); w.Code != http.StatusOK {
				t.Fatal(w.Code, w.Body.String())
			}
			if w := f.call("PATCH", "/api/providers/p1", obj{"nativeConfig": value}); w.Code != http.StatusOK || f.stored() != inside {
				t.Fatalf("nativeConfig %q: %d %s, stored %q", value, w.Code, w.Body.String(), f.stored())
			}
		}
	})
}

func TestStoredAbsoluteNativeConfigKeepsWorking(t *testing.T) {
	// scripts/setup-dev-providers.py --config registers an operator-owned
	// file outside the profile directly in providers.json.
	external := filepath.Join(t.TempDir(), "team", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(external), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(external, []byte(`{"model":"team/model"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newNativeConfigFixture(t, Config{Management: "external", NativeConfig: external})
	if w := f.call("GET", "/api/providers/p1/config", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "team/model") {
		t.Fatalf("GET stored absolute config: %d %s", w.Code, w.Body.String())
	}
	// Editing another field re-sends the stored path and must not be refused.
	if w := f.call("PATCH", "/api/providers/p1", obj{"name": "Team", "nativeConfig": external, "startupPolicy": "manual"}); w.Code != http.StatusOK {
		t.Fatalf("PATCH with the stored absolute nativeConfig: %d %s", w.Code, w.Body.String())
	}
	if got := f.stored(); got != external {
		t.Fatalf("stored nativeConfig became %q", got)
	}
	if w := f.call("PUT", "/api/providers/p1/config", obj{"version": testConfigVersion(t, f.mux, "/api/providers/p1/config"), "content": `{"model":"team/next"}`}); w.Code != http.StatusOK {
		t.Fatalf("PUT stored absolute config: %d %s", w.Code, w.Body.String())
	}
	if raw, err := os.ReadFile(external); err != nil || !strings.Contains(string(raw), "team/next") {
		t.Fatalf("the operator-owned config was not written: %s %v", raw, err)
	}
	// Moving it to a file that is no config is refused.
	if w := f.call("PATCH", "/api/providers/p1", obj{"nativeConfig": f.secret}); w.Code != http.StatusBadRequest || f.stored() != external {
		t.Fatalf("PATCH to another outside path: %d %s, stored %q", w.Code, w.Body.String(), f.stored())
	}
}

func TestProviderCreateRefusesANativeConfigThatIsNotAConfigFile(t *testing.T) {
	f := newNativeConfigFixture(t, Config{Management: "managed"})
	executable := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\necho 2.4.3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	created := func() []string {
		configs, err := readProvidersJSON()
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, cfg := range configs {
			ids = append(ids, cfg.ID+"="+cfg.NativeConfig)
		}
		return ids
	}
	for _, value := range []string{f.secret, "/etc/hostname", "../../p1/config/opencode.json", "missing.json"} {
		w := f.call("POST", "/api/providers", obj{"id": "p2", "executable": executable, "nativeConfig": value})
		if w.Code != http.StatusBadRequest {
			t.Errorf("POST nativeConfig %q returned %d: %s", value, w.Code, w.Body.String())
		}
		if got := created(); len(got) != 1 {
			t.Fatalf("POST nativeConfig %q registered %v", value, got)
		}
	}
	// A profile prepared beforehand may name a file in its own config folder.
	prepared := filepath.Join(f.root, "profiles", "p2", "config", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(prepared), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prepared, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := f.call("POST", "/api/providers", obj{"id": "p2", "executable": executable, "nativeConfig": "opencode.json"}); w.Code != http.StatusOK {
		t.Fatalf("POST with a config inside the profile: %d %s", w.Code, w.Body.String())
	}
	if got := created(); len(got) != 2 || got[1] != "p2="+prepared {
		t.Fatalf("registered %v, want p2 with %s", got, prepared)
	}
}

func TestProviderConfigRouteDoesNotFollowADirectorySwappedForALink(t *testing.T) {
	f := newNativeConfigFixture(t, Config{Management: "managed", NativeConfig: "team/opencode.json"})
	outside := filepath.Dir(f.secret)
	if err := os.WriteFile(filepath.Join(outside, "opencode.json"), []byte(`{"secret":"PRIVATE-KEY-SENTINEL"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// Whatever runs in the profile can replace a folder after registration.
	if err := os.Symlink(outside, filepath.Join(f.profile, "config", "team")); err != nil {
		t.Fatal(err)
	}
	if w := f.call("GET", "/api/providers/p1/config", nil); w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), "PRIVATE-KEY-SENTINEL") {
		t.Fatalf("GET through a linked folder: %d %s", w.Code, w.Body.String())
	}
	if w := f.call("PUT", "/api/providers/p1/config", obj{"content": `{"model":"x/y"}`}); w.Code != http.StatusBadRequest {
		t.Fatalf("PUT through a linked folder: %d %s", w.Code, w.Body.String())
	}
	if raw, _ := os.ReadFile(filepath.Join(outside, "opencode.json")); !strings.Contains(string(raw), "PRIVATE-KEY-SENTINEL") {
		t.Fatal("a file outside the profile was overwritten")
	}
}

func TestProviderAcceptsATeamConfigOutsideTheProfile(t *testing.T) {
	f := newNativeConfigFixture(t, Config{Management: "external"})
	team := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(team, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	config := write("opencode.json", `{"model":"team/model"}`)
	commented := write("opencode.JSONC", "{ /* team */ }")
	plain := write("notes.txt", "PRIVATE-KEY-SENTINEL")
	link := filepath.Join(team, "link.json")
	if err := os.Symlink(f.secret, link); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(team, "folder.json")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	// What is not a config file by name or kind is refused wherever it is.
	for _, value := range []string{plain, link, folder, filepath.Join(team, "missing.json"), team + "/./opencode.json", team + "//opencode.json", filepath.Join(team, "sub", "..", "opencode.json") + "/"} {
		if w := f.call("PATCH", "/api/providers/p1", obj{"nativeConfig": value}); w.Code != http.StatusBadRequest || f.stored() != "" {
			t.Fatalf("PATCH nativeConfig %q: %d %s, stored %q", value, w.Code, w.Body.String(), f.stored())
		}
		if got := f.call("GET", "/api/providers/p1/config", nil); strings.Contains(got.Body.String(), "PRIVATE-KEY-SENTINEL") {
			t.Fatalf("after PATCH nativeConfig %q the config route returned a file that is no config", value)
		}
	}
	for _, value := range []string{config, commented} {
		if w := f.call("PATCH", "/api/providers/p1", obj{"nativeConfig": value}); w.Code != http.StatusOK || f.stored() != value {
			t.Fatalf("PATCH nativeConfig %q: %d %s, stored %q", value, w.Code, w.Body.String(), f.stored())
		}
	}
	if w := f.call("PATCH", "/api/providers/p1", obj{"nativeConfig": config}); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := f.call("GET", "/api/providers/p1/config", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "team/model") {
		t.Fatalf("GET team config: %d %s", w.Code, w.Body.String())
	}
	// "+ Provider 추가" registers a new Provider with such a file.
	executable := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\necho 2.4.3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if w := f.call("POST", "/api/providers", obj{"id": "team", "version": "2.4.3", "executable": executable, "nativeConfig": config, "management": "external", "startupPolicy": "manual"}); w.Code != http.StatusOK {
		t.Fatalf("POST with a team config: %d %s", w.Code, w.Body.String())
	}
	configs, err := readProvidersJSON()
	if err != nil || len(configs) != 2 || configs[1].NativeConfig != config {
		t.Fatalf("registered %+v %v", configs, err)
	}
}

// A new provider must not share profile directories with another provider,
// the instance root or the user's own OpenCode setup. The check runs before
// anything is created and leaves the existing provider usable.
func TestProviderCreateRefusesAnOverlappingProfile(t *testing.T) {
	f := newNativeConfigFixture(t, Config{})
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg-config"))
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("CODEX_HOME", "")
	executable := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\necho 2.4.3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(f.profile, link); err != nil {
		t.Fatal(err)
	}
	for i, profile := range []string{
		f.profile,
		filepath.Join(f.profile, "nested"),
		filepath.Dir(f.profile),
		link,
		filepath.Join(link, "nested"),
		f.root,
		filepath.Join(f.root, "run"),
		home,
		filepath.Join(home, "xdg-config", "opencode"),
		filepath.Join(home, "xdg-config", "opencode", "nested"),
		filepath.Join(home, ".local", "share", "opencode"),
		filepath.Join(home, ".opencode"),
		filepath.Join(home, ".codex"),
		filepath.Join(home, ".claude", "nested"),
	} {
		w := f.call("POST", "/api/providers", obj{"id": "p2" + string(rune('a'+i)), "executable": executable, "profile": profile})
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "프로필") {
			t.Errorf("POST profile %s returned %d: %s", profile, w.Code, w.Body.String())
		}
		if _, err := os.Stat(filepath.Join(profile, "home")); err == nil {
			t.Errorf("POST profile %s prepared directories before refusing", profile)
		}
	}
	// Through a link, ".." leads to the parent of the link's target, which
	// the comparison of cleaned paths would not see.
	other := filepath.Join(home, "xdg-config", "other")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	detour := filepath.Join(t.TempDir(), "detour")
	if err := os.Symlink(other, detour); err != nil {
		t.Fatal(err)
	}
	for i, profile := range []string{detour + "/../opencode", detour + "/../../.codex", filepath.Dir(detour) + "/./x/../y"} {
		w := f.call("POST", "/api/providers", obj{"id": "p3" + string(rune('a'+i)), "executable": executable, "profile": profile})
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "프로필") {
			t.Errorf("POST profile %s returned %d: %s", profile, w.Code, w.Body.String())
		}
	}
	if _, err := os.Stat(filepath.Join(home, "xdg-config", "opencode", "home")); err == nil {
		t.Error("a profile reached through a link prepared directories in the user's OpenCode folder")
	}
	if configs, err := readProvidersJSON(); err != nil || len(configs) != 1 {
		t.Fatalf("a refused profile was registered: %v %v", configs, err)
	}
	if c := f.s.control("p1"); c == nil || c.invalid != "" {
		t.Fatal("the existing provider was marked invalid")
	}
	fresh := filepath.Join(t.TempDir(), "fresh")
	if w := f.call("POST", "/api/providers", obj{"id": "p2", "executable": executable, "profile": fresh}); w.Code != http.StatusOK {
		t.Fatalf("POST a fresh profile: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(fresh, "home")); err != nil {
		t.Fatal("the accepted profile was not prepared")
	}
}

// The CLIs of the user's own work in the user's own profile, one Provider in
// each. Another account of theirs is another profile.
func TestProviderCreateTakesTheUsersOwnProfile(t *testing.T) {
	f := newNativeConfigFixture(t, Config{})
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, cli := range []struct{ protocol, folder, variable, version string }{
		{protocolCodex, ".codex", codexHome, "codex-cli " + codexVerified},
		{protocolClaude, ".claude", claudeHome, claudeVerified + " (Claude Code)"},
	} {
		t.Setenv(cli.variable, "")
		executable := filepath.Join(t.TempDir(), "cli")
		if err := os.WriteFile(executable, []byte("#!/bin/sh\necho '"+cli.version+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		add := func(id string, env obj, want int) {
			t.Helper()
			w := f.call("POST", "/api/providers", obj{"id": id, "protocol": cli.protocol, "executable": executable, "management": "external", "startupPolicy": "manual", "env": env})
			if w.Code != want {
				t.Errorf("%s: %d %s", id, w.Code, w.Body.String())
			}
		}
		one, two := strings.Trim(cli.folder, "."), strings.Trim(cli.folder, ".")+"-work"
		work := filepath.Join(home, two)
		add(one, nil, http.StatusOK)
		add("again", nil, http.StatusConflict)
		add(two, obj{cli.variable: work}, http.StatusOK)
		add("again", obj{cli.variable: work}, http.StatusConflict)
		configs, err := readProvidersJSON()
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range configs {
			if want := map[string]string{one: filepath.Join(home, cli.folder), two: work}[c.ID]; want != "" && c.Profile != want {
				t.Errorf("%s works in %s", c.ID, c.Profile)
			}
		}
	}
}
