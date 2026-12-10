package ade

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// runTestDaemon starts the real Daemon startup path in this process against
// the instance root selected by the environment and returns a client for its
// socket. The Daemon is stopped, and its exit awaited, when the test ends.
func runTestDaemon(t *testing.T) *http.Client {
	t.Helper()
	root := Root()
	if _, err := os.Stat(filepath.Join(root, "providers.json")); errors.Is(err, os.ErrNotExist) {
		if err := os.WriteFile(filepath.Join(root, "providers.json"), []byte("[]\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Daemon(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Error("Daemon did not stop")
		}
	})
	sock := filepath.Join(root, "daemon.sock")
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			done <- err
			t.Fatalf("Daemon exited during startup: %v", err)
		default:
		}
		if res, err := client.Get("http://daemon/ipc"); err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return client
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("Daemon did not become ready")
	return nil
}

func TestRelativeInstanceRootIsAHardFailure(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("EZ_CODE_INSTANCE_ROOT", "relative/instance")
	if dir, err := instanceRoot(); err == nil || !strings.Contains(err.Error(), "EZ_CODE_INSTANCE_ROOT") {
		t.Fatalf("relative root resolved to %q, %v", dir, err)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("Root() fell back instead of refusing a relative root")
			}
		}()
		_ = Root()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	dist := t.TempDir()
	for name, role := range map[string]func() error{
		"daemon":    func() error { return Daemon(ctx) },
		"gateway":   func() error { return Gateway(ctx, dist) },
		"check-ipc": func() error { return CheckIPC(ctx) },
	} {
		if err := role(); err == nil || !strings.Contains(err.Error(), "EZ_CODE_INSTANCE_ROOT") {
			t.Errorf("%s with a relative root returned %v", name, err)
		}
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Fatalf("a relative root touched the default location: %v %v", entries, err)
	}
}

func TestInstanceRootDefaultsOnlyWhenUnset(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("EZ_CODE_INSTANCE_ROOT", "")
	if got, want := Root(), filepath.Join(home, ".local/share/ez-code-dev"); got != want {
		t.Fatalf("default root %q, want %q", got, want)
	}
	if isolatedInstanceRoot() {
		t.Fatal("the default root was treated as an isolated instance")
	}
	explicit := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", explicit)
	if Root() != explicit || !isolatedInstanceRoot() {
		t.Fatal("an explicit dedicated root was not used as an isolated instance")
	}
}

func TestExplicitDefaultRootIsNotAnIsolatedInstance(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	production := filepath.Join(home, ".local/share/ez-code-dev")
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(production, link); err != nil {
		t.Fatal(err)
	}
	spellings := []string{production, production + "/", home + "/.local/share/../share/ez-code-dev"}
	check := func(stage string) {
		for _, value := range spellings {
			t.Setenv("EZ_CODE_INSTANCE_ROOT", value)
			if isolatedInstanceRoot() {
				t.Errorf("%s: %q names the default root but was treated as isolated", stage, value)
			}
		}
	}
	check("before the default root exists")
	if err := os.MkdirAll(production, 0o700); err != nil {
		t.Fatal(err)
	}
	// A role only asks after it has found its root, so a symlink is compared
	// once its target exists.
	spellings = append(spellings, link)
	check("with the default root present")
}

func TestTestModelControlIsRefusedOnTheDefaultRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	production := filepath.Join(home, ".local/share/ez-code-dev")
	if err := os.MkdirAll(production, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(production, "providers.json"), []byte("[]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EZ_CODE_TEST_MODEL_CONTROL", "1")
	// README tells operators to export the default path, so "the variable is
	// set" is no proof of an isolated instance.
	for _, value := range []string{"", production} {
		t.Setenv("EZ_CODE_INSTANCE_ROOT", value)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		err := Daemon(ctx)
		cancel()
		if err == nil || !strings.Contains(err.Error(), "EZ_CODE_TEST_MODEL_CONTROL") {
			t.Fatalf("root %q: test-model mode on the default root returned %v", value, err)
		}
		entries, err := os.ReadDir(production)
		if err != nil || len(entries) != 1 || entries[0].Name() != "providers.json" {
			t.Fatalf("root %q: the refused Daemon changed the default root: %v %v", value, entries, err)
		}
	}
}

func TestDemoModeVariableDoesNotCreateADemoProject(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	t.Setenv("EZ_CODE_TEST_MODEL_CONTROL", "")
	t.Setenv("EZ_CODE_DEMO_MODE", "1")
	client := runTestDaemon(t)
	res, err := client.Get("http://daemon/api/state")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var state struct {
		Projects  []struct{ ID string }
		Providers []struct{ ID string }
	}
	if err := json.NewDecoder(res.Body).Decode(&state); err != nil {
		t.Fatal(err)
	}
	if len(state.Projects) != 0 || len(state.Providers) != 0 {
		t.Fatalf("EZ_CODE_DEMO_MODE registered demo state: %+v", state)
	}
}
