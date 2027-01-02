package ade

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Use real local repositories for registration. The test command substitutes
// git init for the transport and never accesses GitHub or a login profile.
func localCloneRegistry(t *testing.T) *projectRegistry {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GH_CONFIG_DIR", "")
	bin := t.TempDir()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf(`#!/bin/sh
set -eu
git=%q
for part in "$@"; do
  if [ "$part" = clone ]; then
    while [ "$1" != clone ]; do shift; done
    test "$2" = --no-recurse-submodules && test "$3" = -- || exit 5
    case "$4" in
      */fail.git) echo partial > "$5/partial"; exit 1;;
      */taken.git) mkdir "$5/../taken"; echo user > "$5/../taken/keep";;
      */offline.git|*/another.git|*/retry.git) ;;
      *) exit 2;;
    esac
    "$git" -C "$5" init -qb main
    "$git" -C "$5" remote add origin "$4"
    echo fixture > "$5/data"
    exit 0
  fi
done
exec "$git" "$@"
`, git)
	if err = os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	// A login is never invoked. The explicit CLI check may see this placeholder.
	if err = os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	r, _, err := openProjects(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.db.Close() })
	return r
}

func TestLocalCloneRetriesAndPreservesTheWorkingFolder(t *testing.T) {
	r := localCloneRegistry(t)
	clone := func(name string) Project {
		t.Helper()
		p, err := r.clone(t.Context(), name, false, registration{})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := clone("Team/Offline")
	want := filepath.Join(r.cloneRoot, "team", "offline")
	if first.Repository != "team/offline" || first.Directory != want || len(first.Workspaces) != 1 {
		t.Fatalf("unexpected registration %+v", first)
	}
	workspaceFixtureFile(t, want, "data", "my edit")
	if again := clone("https://github.com/team/offline.git/"); again.ID != first.ID || again.Workspaces[0].ID != first.Workspaces[0].ID {
		t.Fatal("duplicate registration")
	}
	if err := r.unlink(first.ID); err != nil {
		t.Fatal(err)
	}
	if again := clone("team/offline"); again.Directory != want {
		t.Fatal("wrong folder")
	}
	if got, err := os.ReadFile(filepath.Join(want, "data")); err != nil || string(got) != "my edit" {
		t.Fatal("repeat replaced local work")
	}
	if err := os.Rename(want, want+"-moved"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.clone(t.Context(), "team/offline", false, registration{}); err == nil {
		t.Fatal("a missing registered folder was cloned over")
	}
	if _, err := os.Lstat(want); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("folder came back: %v", err)
	}
}

func TestLocalCloneFailuresReleaseStagingAndKeepExistingFiles(t *testing.T) {
	r := localCloneRegistry(t)
	fail := func(ctx context.Context, input string) {
		t.Helper()
		if _, err := r.clone(ctx, input, false, registration{}); err == nil {
			t.Fatalf("clone %s succeeded", input)
		}
		if stages, err := filepath.Glob(filepath.Join(r.cloneRoot, "team", ".clone-*")); err != nil || len(stages) != 0 {
			t.Fatalf("staging folders %v, %v", stages, err)
		}
	}
	fail(t.Context(), "not a repository")
	fail(t.Context(), "team/fail")
	fail(t.Context(), "team/taken")
	fail(t.Context(), "team/taken")
	if got, err := os.ReadFile(filepath.Join(r.cloneRoot, "team", "taken", "keep")); err != nil || string(got) != "user\n" {
		t.Fatal("modified an existing destination")
	}
	cancelled, stop := context.WithCancel(t.Context())
	stop()
	fail(cancelled, "team/retry")
	if _, err := r.db.Exec("CREATE TRIGGER fail_registration BEFORE INSERT ON projects BEGIN SELECT RAISE(ABORT,'registry full'); END"); err != nil {
		t.Fatal(err)
	}
	fail(t.Context(), "team/retry")
	if _, err := os.Stat(filepath.Join(r.cloneRoot, "team", "retry")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed registration left a new destination")
	}
	if _, err := r.db.Exec("DROP TRIGGER fail_registration"); err != nil {
		t.Fatal(err)
	}
	p, err := r.clone(t.Context(), "team/retry", true, registration{trust: trusts{config: true}})
	if err != nil || !p.ConfigTrusted {
		t.Fatalf("retry: %v, trusted %v", err, p.ConfigTrusted)
	}
}

func TestLocalCloneRejectsUnavailableTarget(t *testing.T) {
	r := localCloneRegistry(t)
	if err := os.MkdirAll(r.cloneRoot, 0700); err != nil {
		t.Fatal(err)
	}
	workspaceFixtureFile(t, r.cloneRoot, "team", "keep")
	if _, err := r.clone(t.Context(), "team/offline", false, registration{}); err == nil {
		t.Fatal("cloned despite the parent file")
	}
	if err := os.MkdirAll(filepath.Join(r.cloneRoot, "local"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(r.cloneRoot, "local"), filepath.Join(r.cloneRoot, "alias")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.clone(t.Context(), "alias/another", false, registration{}); err == nil {
		t.Fatal("unexpected alias accepted")
	}
	home, _ := os.UserHomeDir()
	if got, err := registeredProjectDirectory("~/"); err != nil || got != home {
		t.Fatalf("home expansion: %s %v", got, err)
	}
	t.Setenv("HOME", "")
	if _, err := registeredProjectDirectory("~/"); err == nil {
		t.Fatal("resolved an unavailable home")
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := r.clone(t.Context(), "local/another", true, registration{}); err == nil || !strings.Contains(err.Error(), "GitHub CLI") {
		t.Fatalf("missing CLI: %v", err)
	}
}
