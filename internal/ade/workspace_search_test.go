package ade

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestWorkspaceNameSearchStaysInsideWorkspace(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"src", ".git"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, sub, "result.ts"), []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "result-link")); err != nil {
		t.Fatal(err)
	}
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	matches, partial, err := workspaceNameMatches(context.Background(), root, "RESULT")
	if err != nil || partial || len(matches) != 1 || matches[0].Path != "src/result.ts" {
		t.Fatalf("unexpected search: %v %v %v", matches, partial, err)
	}
}

// writeProbe writes an executable script that creates marker when run.
func writeProbe(t *testing.T, dir, name, marker string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\ntouch '"+marker+"'\ncat \"$1\" 2>/dev/null\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// The text search runs `git grep` through the shared wrapper: its fixed Git,
// and none of the programs the repository's configuration can name.
func TestWorkspaceGitGrepRunsNoRepositoryProgram(t *testing.T) {
	probes, dir := t.TempDir(), t.TempDir()
	marker := filepath.Join(probes, "ran")
	fixtureGit(t, dir, "init", "-q", "--template=")
	makeGitFile(t, dir, "tracked.txt", "needle tracked\n")
	makeGitFile(t, dir, ".gitignore", "ignored.txt\n")
	makeGitFile(t, dir, ".gitattributes", "*.txt diff=probe\n")
	fixtureGit(t, dir, "add", "-A")
	fixtureGit(t, dir, "-c", "user.name=T", "-c", "user.email=t@local", "commit", "-qm", "base")
	makeGitFile(t, dir, "untracked.txt", "needle untracked\n")
	makeGitFile(t, dir, "accent.txt", "un café\n")
	makeGitFile(t, dir, "ignored.txt", "needle ignored\n")
	if err := os.Mkdir(filepath.Join(dir, "node_modules"), 0o700); err != nil {
		t.Fatal(err)
	}
	makeGitFile(t, dir, "node_modules/skipped.txt", "needle skipped\n")
	for key, value := range map[string]string{
		"core.fsmonitor":      writeProbe(t, probes, "fsmonitor", marker),
		"core.hooksPath":      probes,
		"diff.probe.textconv": writeProbe(t, probes, "textconv", marker),
		"core.pager":          writeProbe(t, probes, "pager", marker),
	} {
		fixtureGit(t, dir, "config", key, value)
	}
	for _, hook := range []string{"post-index-change", "reference-transaction"} {
		writeProbe(t, probes, hook, marker)
	}
	// No rg, so the search takes the `git grep` branch. A "git" first on
	// PATH is not the wrapper's fixed /usr/bin/git and must not be run.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\ntouch '"+marker+"'\nexec /usr/bin/git \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	matches, _, err := workspaceTextSearch(t.Context(), dir, root, "needle")
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, m := range matches {
		paths = append(paths, m.Path)
	}
	slices.Sort(paths)
	// Without the ignored file: `git grep` answered, not the fallback walker;
	// without node_modules, which the search skips.
	if !slices.Equal(paths, []string{"tracked.txt", "untracked.txt"}) {
		t.Fatalf("matches = %v", paths)
	}
	// Case folds beyond ASCII.
	if accented, _, err := workspaceTextSearch(t.Context(), dir, root, "CAFÉ"); err != nil || len(accented) != 1 || accented[0].Path != "accent.txt" {
		t.Fatalf("matches for CAFÉ = %+v, %v", accented, err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the text search ran a program other than the wrapper's Git: one on PATH or one the repository's configuration names")
	}
	// The probes are live: a plain `git status` runs the fsmonitor.
	fixtureGit(t, dir, "status", "--porcelain")
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the probe did not run from git status either: %v", err)
	}
}

// Git leaves the skipped directories out of the search itself. When they
// were only dropped from its output, a committed bundle listed before the
// sources filled the output limit and the search answered with nothing.
func TestWorkspaceGitGrepDoesNotSpendItsOutputOnSkippedDirectories(t *testing.T) {
	dir := t.TempDir()
	fixtureGit(t, dir, "init", "-q", "--template=")
	for _, sub := range []string{"dist", "src", "lib/vendor"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// More matching output than the limit, in a path that sorts first.
	line := "needle " + strings.Repeat("x", 120) + "\n"
	makeGitFile(t, dir, "dist/bundle.js", strings.Repeat(line, workspaceGrepOutputLimit/len(line)+1024))
	makeGitFile(t, dir, "lib/vendor/copy.js", "needle vendored\n")
	makeGitFile(t, dir, "src/main.go", "needle in the sources\n")
	fixtureGit(t, dir, "add", "-A")
	fixtureGit(t, dir, "-c", "user.name=T", "-c", "user.email=t@local", "commit", "-qm", "base")
	// A name that only looks like pathspec magic is still searched as text.
	makeGitFile(t, dir, "src/untracked.txt", ":(exclude)needle\n")
	// No rg, so the search takes the `git grep` branch.
	t.Setenv("PATH", t.TempDir())
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	matches, partial, err := workspaceTextSearch(t.Context(), dir, root, "needle")
	if err != nil || partial {
		t.Fatalf("partial = %v, err = %v", partial, err)
	}
	var paths []string
	for _, m := range matches {
		paths = append(paths, m.Path)
	}
	slices.Sort(paths)
	if !slices.Equal(paths, []string{"src/main.go", "src/untracked.txt"}) {
		t.Fatalf("matches = %v", paths)
	}
	// The query is text, whatever it looks like.
	if magic, _, err := workspaceTextSearch(t.Context(), dir, root, ":(exclude)needle"); err != nil || len(magic) != 1 || magic[0].Path != "src/untracked.txt" {
		t.Fatalf("matches for a query that looks like a pathspec = %+v, %v", magic, err)
	}
}
