package ade

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A Daemon that is killed cannot remove the folders of its tool sockets. The
// next Daemon of the same root removes them at once; another root's are
// removed once no Daemon listens on their socket and they have been left
// alone for a while. Nothing else in the folder they are made in is touched.
func TestAStartRemovesTheToolSocketFoldersKilledDaemonsLeft(t *testing.T) {
	// Short, as /tmp is: t.TempDir's name would not leave room for a socket.
	base, err := os.MkdirTemp("", "ez-sweep-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	tag := surfaceSocketTag("/srv/ez-code/instance")
	other := surfaceSocketTag("/srv/ez-code/other")
	if tag == other || len(tag) != 12 {
		t.Fatalf("root tags %q and %q", tag, other)
	}
	idle := time.Now().Add(-2 * surfaceSocketQuiet)
	folder := func(name string, socket string) string {
		t.Helper()
		dir := filepath.Join(base, name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if socket == "" {
			return dir
		}
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "tool.sock"), Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		if socket == "listening" {
			t.Cleanup(func() { l.Close() })
		} else {
			// As a killed Daemon leaves it: the socket stays, nobody listens.
			l.SetUnlinkOnClose(false)
			l.Close()
		}
		return dir
	}
	age := func(dir string) {
		t.Helper()
		if err := os.Chtimes(dir, idle, idle); err != nil {
			t.Fatal(err)
		}
	}
	// This root's, from a Daemon of this root that was killed: this one
	// holds the root's lock, so that Daemon is gone, however recent they are.
	folder("ez-surface-"+tag+"-1", "dead")
	folder("ez-surface-"+tag+"-2", "")
	// Another root's, or a release's before this one: removed when nobody
	// listens on the socket and nothing changed in the folder for a while.
	for _, name := range []string{"ez-surface-" + other + "-1", "ez-surface-1212421873", "ez-surface-" + other + "-empty"} {
		socket := "dead"
		if strings.HasSuffix(name, "-empty") {
			socket = ""
		}
		age(folder(name, socket))
	}
	// Kept: a Daemon listens on it; it is being made right now; it is no
	// folder of this user's tool sockets.
	age(folder("ez-surface-"+other+"-running", "listening"))
	age(folder("ez-surface-1725391921", "listening"))
	folder("ez-surface-"+other+"-new", "dead")
	folder("ez-surface-"+other+"-making", "")
	age(folder("ez-other-"+tag, "dead"))
	target := folder("elsewhere", "dead")
	age(target)
	if err := os.Symlink(target, filepath.Join(base, "ez-surface-"+tag+"-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "ez-surface-"+tag+"-file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if removed := sweepSurfaceSockets(base, tag, time.Now()); removed != 5 {
		t.Errorf("removed %d folders, want 5", removed)
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, entry := range entries {
		left = append(left, entry.Name())
	}
	want := []string{"elsewhere", "ez-other-" + tag, "ez-surface-1725391921", "ez-surface-" + other + "-making",
		"ez-surface-" + other + "-new", "ez-surface-" + other + "-running", "ez-surface-" + tag + "-file", "ez-surface-" + tag + "-link"}
	slices.Sort(want)
	if !slices.Equal(left, want) {
		t.Errorf("left %q\nwant %q", left, want)
	}
	if _, err := os.Stat(filepath.Join(target, "tool.sock")); err != nil {
		t.Errorf("the sweep followed a link: %v", err)
	}
	// No base, nothing to do.
	if removed := sweepSurfaceSockets(filepath.Join(base, "missing"), tag, time.Now()); removed != 0 {
		t.Errorf("removed %d in a missing folder", removed)
	}
}

// A Provider's tool socket is in a private folder named for the instance
// root, short enough for a unix socket's path whatever the root is.
func TestAToolSocketFolderIsNamedForItsRoot(t *testing.T) {
	state := newState()
	p := &Provider{Config: Config{ID: "provider", Protocol: "v2"}, epoch: "test-generation", pid: os.Getpid(), exited: make(chan struct{})}
	broker := newSurfaceBroker(state)
	broker.socketTag = surfaceSocketTag("/" + strings.Repeat("long-instance-root/", 12))
	ctx, cancel := context.WithCancel(context.Background())
	path, _, err := broker.startNative(ctx, p)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	dir := filepath.Dir(path)
	if !strings.HasPrefix(filepath.Base(dir), "ez-surface-"+broker.socketTag+"-") || filepath.Dir(dir) != surfaceSocketBase || len(path) >= 108 {
		t.Errorf("socket %q", path)
	}
	folder, err := os.Lstat(dir)
	if err != nil || folder.Mode() != os.ModeDir|0o700 {
		t.Errorf("folder %v %v", folder, err)
	}
	socket, err := os.Lstat(path)
	if err != nil || socket.Mode() != os.ModeSocket|0o600 {
		t.Errorf("socket %v %v", socket, err)
	}
	cancel()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Lstat(dir); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the folder outlived its Provider's start")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
