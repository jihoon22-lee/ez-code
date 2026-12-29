//go:build linux

package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// The umask is process-wide: the tests below are never parallel, and restore
// the mask they found.
func processUmask(t *testing.T, mask int) {
	t.Helper()
	previous := syscall.Umask(mask)
	t.Cleanup(func() { syscall.Umask(previous) })
}

func currentUmask() int {
	mask := syscall.Umask(0)
	syscall.Umask(mask)
	return mask
}

func TestUserUmaskComesFromTheLauncherOrTheObservedMask(t *testing.T) {
	for _, tc := range []struct {
		value    string
		observed int
		want     int
	}{
		{"022", 0o077, 0o022},
		{"0002", 0o077, 0o002},
		{"27", 0o077, 0o027},
		{"0", 0o077, 0},
		{"", 0o022, 0o022},
		{"", 0o077, 0o077},
		{"22x", 0o027, 0o027},
		{"0o22", 0o027, 0o027},
		{"888", 0o027, 0o027},
		{"1777", 0o027, 0o027},
		{"-22", 0o027, 0o027},
		{" 22", 0o027, 0o027},
		// The Daemon must keep access to what it creates.
		{"777", 0o022, 0o077},
		{"", 0o377, 0o077},
	} {
		if got := userUmask(tc.value, tc.observed); got != tc.want {
			t.Errorf("userUmask(%q, %#o) = %#o, want %#o", tc.value, tc.observed, got, tc.want)
		}
	}
}

func TestRoleUmask(t *testing.T) {
	for _, tc := range []struct {
		role, launcher string
		inherited      int
		want           int
	}{
		// scripts/dev tightens its own mask and passes the user's along.
		{"daemon", "022", 0o077, 0o022},
		{"daemon", "002", 0o077, 0o002},
		// Started directly, the Daemon keeps the mask it inherited.
		{"daemon", "", 0o027, 0o027},
		{"daemon", "junk", 0o022, 0o022},
		// A helper re-enters main from a Daemon that already runs with the
		// user's mask; its shell must inherit that, not 077.
		{"terminal-helper", "", 0o022, 0o022},
		{"command-helper", "", 0o022, 0o022},
		// Everything the Gateway and the one-shot commands create is theirs.
		{"gateway", "022", 0o022, 0o077},
		{"check-ipc", "022", 0o022, 0o077},
		{"ipc-contract", "", 0o022, 0o077},
		{"", "022", 0o022, 0o077},
	} {
		processUmask(t, tc.inherited)
		t.Setenv(userUmaskEnv, tc.launcher)
		ApplyRoleUmask(tc.role)
		if got := currentUmask(); got != tc.want {
			t.Errorf("%s with launcher %q under %#o runs with %#o, want %#o", tc.role, tc.launcher, tc.inherited, got, tc.want)
		}
		if _, set := os.LookupEnv(userUmaskEnv); set {
			t.Errorf("%s left %s for its children", tc.role, userUmaskEnv)
		}
	}
}

func TestDaemonStateStaysOwnerOnlyUnderAPermissiveUmask(t *testing.T) {
	processUmask(t, 0)
	root := t.TempDir()
	if err := os.Chmod(root, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	t.Setenv("EZ_CODE_TEST_MODEL_CONTROL", "")
	client := runTestDaemon(t)

	// Register a Provider and save its config so the Daemon writes
	// providers.json, a profile and a Native config file itself.
	executable := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\necho 2.4.3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	send := func(method, path string, body any) {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		request, err := http.NewRequest(method, "http://daemon"+path, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s %s returned %d", method, path, response.StatusCode)
		}
	}
	send("POST", "/api/providers", obj{"id": "fixture", "executable": executable})
	const path = "/api/providers/fixture/config"
	response, err := client.Get("http://daemon" + path)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot struct{ Version string }
	err = json.NewDecoder(response.Body).Decode(&snapshot)
	response.Body.Close()
	if err != nil || snapshot.Version == "" {
		t.Fatalf("no config version: %v", err)
	}
	send("PUT", path, obj{"content": `{"model":"a/b"}`, "version": snapshot.Version})

	// The walk runs while the Daemon holds its database open, so the journal
	// files are checked rather than assumed.
	seen := map[string]bool{}
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		seen[rel] = true
		if info.Mode()&os.ModeSymlink == 0 && info.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s is %v under a permissive umask", rel, info.Mode())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		".", "daemon.lock", "daemon.sock", "providers.json",
		"projects.sqlite", "projects.sqlite-wal", "projects.sqlite-shm",
		"profiles", "profiles/fixture", "profiles/fixture/config", "profiles/fixture/config/opencode.json",
	} {
		if !seen[name] {
			t.Errorf("the walk never saw %s; the check proves nothing about it", name)
		}
	}
}

func TestDaemonChildrenCreateWorkspaceFilesWithTheUsersUmask(t *testing.T) {
	// The user works with 022. The repository below is what they left behind.
	processUmask(t, 0o022)
	workspace := t.TempDir()
	if err := os.Chmod(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("/usr/bin/git", append([]string{"-C", workspace, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	for _, name := range []string{"calc.py", "README.md"} {
		if err := os.WriteFile(filepath.Join(workspace, name), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "-q", "-m", "fixture")

	// scripts/dev tightens its own mask before it starts the Daemon.
	syscall.Umask(0o077)
	t.Setenv(userUmaskEnv, "022")
	ApplyRoleUmask("daemon")

	mode := func(name string) os.FileMode {
		t.Helper()
		info, err := os.Lstat(filepath.Join(workspace, name))
		if err != nil {
			t.Fatal(err)
		}
		return info.Mode().Perm()
	}

	// A Daemon-run checkout rewrites tracked files, as in the live report.
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	for _, name := range []string{"calc.py", "README.md"} {
		if err := os.Remove(filepath.Join(workspace, name)); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := gitCommand(ctx, workspace, 1<<20, nil, "checkout", "--", "calc.py", "README.md"); err != nil {
		t.Fatalf("checkout: %v\n%s", err, out)
	}
	for _, name := range []string{"calc.py", "README.md"} {
		if got := mode(name); got != 0o644 {
			t.Errorf("%s is %v after a Daemon checkout, want 0644", name, got)
		}
	}

	// A Provider process and what it starts write into the workspace too.
	profile := t.TempDir()
	if err := os.Mkdir(filepath.Join(profile, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(profile, "serve")
	script := "#!/bin/sh\ntouch agent-file\nmkdir agent-dir\nexec " + binary + " -test.run '^TestProviderProcessFixture$' -- \"$@\"\n"
	if err := os.WriteFile(launcher, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	p, err := startProvider(ctx, Config{ID: "fixture", Protocol: "v2", Executable: launcher, Profile: profile}, workspace, "http://127.0.0.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-p.exited:
		case <-time.After(5 * time.Second):
			t.Error("provider leader was not reaped")
		}
	})
	if got := mode("agent-file"); got != 0o644 {
		t.Errorf("a file the Provider created is %v, want 0644", got)
	}
	if got := mode("agent-dir"); got != 0o755 {
		t.Errorf("a directory the Provider created is %v, want 0755", got)
	}
	// worker.pid is written by a grandchild of the Provider.
	if got := mode("worker.pid"); got != 0o644 {
		t.Errorf("a file a Provider child created is %v, want 0644", got)
	}
	// What the Daemon writes into the Provider profile stays owner-only.
	info, err := os.Stat(filepath.Join(profile, "config", "ez-config.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the Daemon-written Native config is %v, %v", info, err)
	}
}
