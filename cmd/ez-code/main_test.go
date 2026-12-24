//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// The test binary doubles as the ez-code executable, so the role start in
// main() and the helpers the Daemon re-executes are the real ones.
// The role is recognised by its argument, not by the environment: the Daemon
// starts its helpers with an allowlisted environment, and one that fell
// through to the tests would start Daemons of its own.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && (os.Args[1] == "daemon" || os.Args[1] == "terminal-helper") || len(os.Args) > 1 && (os.Args[1] == "native-gate" || os.Args[1] == "command-helper") {
		main()
		return
	}
	os.Exit(m.Run())
}

type testDaemon struct {
	t      *testing.T
	root   string
	client *http.Client
}

// startDaemon runs `ez-code daemon` the way scripts/dev does: from a process
// whose own mask is 077, optionally telling the Daemon the user's mask.
func startDaemon(t *testing.T, shellUmask, launcherUmask string) *testDaemon {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "providers.json"), []byte("[]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A permissive root must be tightened by the Daemon itself.
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "daemon.log")
	logFile, err := os.Create(log)
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	output := func() string {
		data, _ := os.ReadFile(log)
		return string(data)
	}
	cmd := exec.Command("/bin/sh", "-c", `umask "$1"; shift; exec "$@"`, "sh", shellUmask, self, "daemon")
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"LANG=C.UTF-8",
		"EZ_TERMINAL_CLEAN_SHELL=1",
		"EZ_CODE_INSTANCE_ROOT=" + root,
	}
	if launcherUmask != "" {
		cmd.Env = append(cmd.Env, "EZ_CODE_USER_UMASK="+launcherUmask)
	}
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(20 * time.Second):
			_ = cmd.Process.Kill()
			<-exited
			t.Error("the Daemon did not stop on SIGTERM")
		}
		if t.Failed() {
			t.Logf("daemon output:\n%s", output())
		}
	})
	sock := filepath.Join(root, "daemon.sock")
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}
	t.Cleanup(transport.CloseIdleConnections)
	d := &testDaemon{t: t, root: root, client: &http.Client{Transport: transport, Timeout: 10 * time.Second}}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		select {
		case <-exited:
			t.Fatalf("the Daemon exited during startup:\n%s", output())
		default:
		}
		if res, err := d.client.Get("http://daemon/ipc"); err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return d
			}
		}
	}
	t.Fatalf("the Daemon did not become ready:\n%s", output())
	return nil
}

func (d *testDaemon) post(path string, body, result any, want int) {
	d.t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		d.t.Fatal(err)
	}
	res, err := d.client.Post("http://daemon"+path, "application/json", bytes.NewReader(data))
	if err != nil {
		d.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		d.t.Fatalf("POST %s returned %d: %s", path, res.StatusCode, raw)
	}
	if result != nil {
		if err := json.Unmarshal(raw, result); err != nil {
			d.t.Fatalf("POST %s: %v: %s", path, err, raw)
		}
	}
}

// workspaceModes has the Daemon create files in a registered Workspace three
// ways (its own file API, a terminal shell, and the checkout a shell runs) and
// returns the permission bits each one ended up with.
func (d *testDaemon) workspaceModes() map[string]os.FileMode {
	t := d.t
	t.Helper()
	workspace := t.TempDir()
	if err := os.Chmod(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	var project struct {
		Workspaces []struct{ ID string }
	}
	d.post("/api/projects", map[string]string{"directory": workspace}, &project, http.StatusOK)
	if len(project.Workspaces) != 1 {
		t.Fatalf("registered project has workspaces %+v", project.Workspaces)
	}
	scope := "/api/workspaces/" + project.Workspaces[0].ID
	d.post(scope+"/file", map[string]string{"path": "api-dir/api-file.txt", "kind": "file", "content": "x\n"}, nil, http.StatusCreated)

	var terminal struct{ ID, Epoch string }
	d.post(scope+"/terminals", map[string]any{}, &terminal, http.StatusCreated)
	script := "mkdir shell-dir && touch shell-file && touch shell-done\n"
	d.post(scope+"/terminals/"+terminal.ID+"/input", map[string]string{
		"epoch": terminal.Epoch, "data": base64.StdEncoding.EncodeToString([]byte(script)),
	}, nil, http.StatusNoContent)
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(workspace, "shell-done")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the terminal shell never ran the command")
		}
	}
	modes := map[string]os.FileMode{}
	for _, name := range []string{"api-dir", "api-dir/api-file.txt", "shell-dir", "shell-file"} {
		info, err := os.Lstat(filepath.Join(workspace, name))
		if err != nil {
			t.Fatal(err)
		}
		modes[name] = info.Mode().Perm()
	}
	return modes
}

func (d *testDaemon) assertRootIsPrivate() {
	t := d.t
	t.Helper()
	seen := map[string]bool{}
	err := filepath.WalkDir(d.root, func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(d.root, path)
		seen[rel] = true
		if info.Mode()&os.ModeSymlink == 0 && info.Mode().Perm()&0o077 != 0 {
			t.Errorf("instance root entry %s is %v", rel, info.Mode())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".", "daemon.lock", "daemon.sock", "projects.sqlite", "projects.sqlite-wal", "projects.sqlite-shm"} {
		if !seen[name] {
			t.Errorf("the walk never saw %s", name)
		}
	}
}

func TestDaemonGivesWorkspacesTheUsersUmaskAndKeepsItsRootPrivate(t *testing.T) {
	for _, tc := range []struct {
		name, shell, launcher string
		file, dir             os.FileMode
	}{
		// scripts/dev: its own mask is 077, the user's mask travels in the variable.
		{"launcher passes 022", "077", "022", 0o644, 0o755},
		{"launcher passes 027", "077", "027", 0o640, 0o750},
		// Started without the launcher, the mask the Daemon inherited is the user's.
		{"inherited 022", "022", "", 0o644, 0o755},
		{"invalid value falls back to the inherited mask", "022", "rw-r--r--", 0o644, 0o755},
		// A user who works with 077 keeps private files.
		{"user mask 077", "077", "", 0o600, 0o700},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := startDaemon(t, tc.shell, tc.launcher)
			for name, got := range d.workspaceModes() {
				want := tc.file
				if name == "api-dir" || name == "shell-dir" {
					want = tc.dir
				}
				if got != want {
					t.Errorf("%s is %v, want %v", name, got, want)
				}
			}
			d.assertRootIsPrivate()
		})
	}
}

// The launcher is Python; running its check here keeps it in `go test ./...`.
func TestLauncherRoleEnvironment(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed")
	}
	cmd := exec.Command(python, filepath.Join("..", "..", "scripts", "launcher-env-test.py"))
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"EZ_CODE_INSTANCE_ROOT=" + t.TempDir(),
		"PYTHONDONTWRITEBYTECODE=1",
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("scripts/launcher-env-test.py: %v\n%s", err, out)
	}
}
