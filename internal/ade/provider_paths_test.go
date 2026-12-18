package ade

import (
	"context"
	"encoding/json"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestProviderStorageRegistration(t *testing.T) {
	f := newNativeConfigFixture(t, Config{})
	dir := t.TempDir()
	exe := filepath.Join(dir, "cli")
	other := filepath.Join(dir, "second")
	for _, bin := range []string{exe, other} {
		if err := os.WriteFile(bin, []byte(`#!/bin/sh
if [ "$1" = "--version" ]; then echo 2.6.3; exit; fi
[ "$*" = "debug paths db" ] || exit 1
echo "${OPENCODE_DB:-$XDG_DATA_HOME/opencode/opencode.db}"
`), 0700); err != nil {
			t.Fatal(err)
		}
	}
	shared := filepath.Join(dir, "shared.json")
	if err := os.WriteFile(shared, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	a := filepath.Join(dir, "one")
	link := filepath.Join(dir, "alias")
	if err := os.MkdirAll(a, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(a, link); err != nil {
		t.Fatal(err)
	}
	call := func(method, route string, body obj, want int) string {
		t.Helper()
		w := f.call(method, route, body)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, route, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	path := "/api/providers"
	data := func(root string) obj { return obj{"XDG_DATA_HOME": root, "XDG_CONFIG_HOME": dir} }
	body := obj{"id": "blue", "name": "Blue", "nativeConfig": shared, "executable": exe, "env": data(a)}
	preview := call("POST", path+"/preview", body, 200)
	if !strings.Contains(preview, filepath.Join(a, "opencode", "opencode.db")) {
		t.Fatal(preview)
	}
	if rows, _ := readProvidersJSON(); len(rows) != 1 {
		t.Fatal("preview persisted a provider")
	}
	call("POST", path, body, 200)
	body["id"] = "green"
	body["env"] = data(filepath.Join(dir, "two"))
	call("POST", path, body, 200)
	body["id"] = "third"
	body["executable"] = other
	body["env"] = data(link)
	if !strings.Contains(call("POST", path, body, 409), "Blue") {
		t.Fatal("missing conflicting provider")
	}
	call("PATCH", path+"/green", obj{"env": data(link)}, 409)
	call("PATCH", path+"/blue", obj{"executable": other}, 200)
	c := f.s.controls["blue"]
	if next, err := c.readLaunchConfig(context.Background()); err != nil || next.Executable != other || next.SessionPath != filepath.Join(a, "opencode", "opencode.db") {
		t.Fatalf("binary replacement: %v %v", next, err)
	}
	rows, _ := readProvidersJSON()
	rows[2].Env = rows[1].Env
	rows[2].SessionPath = ""
	if err := writeProvidersJSON(rows); err != nil {
		t.Fatal(err)
	}
	if _, err := c.readLaunchConfig(context.Background()); err == nil {
		t.Fatal("restart allowed a duplicate")
	}
}

func TestProviderAgentStorage(t *testing.T) {
	f := newNativeConfigFixture(t, Config{})
	home := t.TempDir()
	t.Setenv("HOME", home)
	registered := func(id, protocol string, env obj, want int) {
		t.Helper()
		w := f.call("POST", "/api/providers", obj{"id": id, "executable": "/bin/true", "version": "1", "protocol": protocol, "env": env})
		if w.Code != want {
			t.Fatalf("%s: %d %s", id, w.Code, w.Body.String())
		}
	}
	shared := filepath.Join(home, "common")
	registered("a", protocolPiRPC, obj{agentHome: shared}, 200)
	registered("b", protocolPiRPC, obj{agentHome: shared, piSessions: filepath.Join(home, "other")}, 200)
	registered("c", protocolOMPACP, obj{agentHome: shared}, 409)
	registered("d", protocolOMPACP, obj{piSessions: shared}, 400)
	registered("e", protocolPiRPC, obj{piSessions: filepath.Join(shared, "sessions", "nested")}, 409)
	c := f.s.controls["b"].config
	env, err := buildAgentEnv(c)
	if err != nil || !slices.Contains(env, agentHome+"="+shared) || !slices.Contains(env, piSessions+"="+sessionStorage(c)) {
		t.Fatalf("worker env: %v %v", env, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".pi")); !os.IsNotExist(err) {
		t.Fatal("created default profile despite override")
	}
	t.Setenv("USER", "wrong")
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"$USER", "${USER}"} {
		c.Env[agentHome] = filepath.Join(home, token, "agent")
		if got := resolveAgentDir(c); got != filepath.Join(home, u.Username, "agent") {
			t.Fatal(got)
		}
	}
	for k, v := range map[string]string{"PATH": home, "OPENCODE_PASSWORD": home, "HOME": "relative", agentHome: "/tmp/../etc", piSessions: "/tmp/$(id)"} {
		c.Env = map[string]string{k: v}
		if _, err := buildAgentEnv(c); err == nil {
			t.Fatalf("accepted %s", k)
		}
	}
	xdg := filepath.Join(home, "data")
	omp := Config{Protocol: protocolOMPACP, Management: "external", Profile: defaultAgentProfile(protocolOMPACP), Env: map[string]string{"XDG_DATA_HOME": xdg}}
	if sessionStorage(omp) != filepath.Join(home, ".omp/agent/sessions") {
		t.Fatal("uninitialized XDG")
	}
	if err := os.MkdirAll(filepath.Join(xdg, "omp"), 0700); err != nil {
		t.Fatal(err)
	}
	if sessionStorage(omp) != filepath.Join(xdg, "omp/sessions") {
		t.Fatal("initialized XDG")
	}
	omp.Env[agentHome] = shared
	if sessionStorage(omp) != filepath.Join(shared, "sessions") {
		t.Fatal("custom agent")
	}
}

func TestProviderExternalDBBinding(t *testing.T) {
	f := newNativeConfigFixture(t, Config{Management: "external"})
	c := f.s.controls["p1"].config
	c.SessionPath = filepath.Join(t.TempDir(), "existing.db")
	if err := os.WriteFile(c.SessionPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if bindNativeProfile(c) == nil {
		t.Fatal("implicitly adopted external DB")
	}
	c.Env = map[string]string{"OPENCODE_DB": c.SessionPath}
	if err := bindNativeProfile(c); err != nil {
		t.Fatal(err)
	}
	c.Version = "2.6.3"
	if err := bindNativeProfile(c); err != nil {
		t.Fatal(err)
	}
	c.Version = "2.4.3"
	if bindNativeProfile(c) == nil {
		t.Fatal("downgraded an external DB")
	}
	c.ID = "different"
	c.Profile = t.TempDir()
	if bindNativeProfile(c) == nil {
		t.Fatal("rebound an external DB")
	}
}

func TestProviderPreviewUsesExecutableDB(t *testing.T) {
	f := newNativeConfigFixture(t, Config{})
	exe := filepath.Join(t.TempDir(), "custom")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\necho \"$XDG_DATA_HOME/channel.db\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	w := f.call("POST", "/api/providers/preview", obj{"id": "custom", "executable": exe, "env": obj{"XDG_DATA_HOME": dir}})
	var result struct {
		SessionPath string `json:"sessionPath"`
	}
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.SessionPath != filepath.Join(dir, "channel.db") {
		t.Fatalf("preview: %s", w.Body.String())
	}
}
