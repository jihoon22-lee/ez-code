package ade

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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
	matches, partial, err := workspaceNameMatches(context.Background(), root, "RESULT", workspaceSearchMaxMatches)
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
	matches, _, err := workspaceTextSearch(t.Context(), dir, root, "needle", workspaceSearchMaxMatches)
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
	if accented, _, err := workspaceTextSearch(t.Context(), dir, root, "CAFÉ", workspaceSearchMaxMatches); err != nil || len(accented) != 1 || accented[0].Path != "accent.txt" {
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
	matches, partial, err := workspaceTextSearch(t.Context(), dir, root, "needle", workspaceSearchMaxMatches)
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
	if magic, _, err := workspaceTextSearch(t.Context(), dir, root, ":(exclude)needle", workspaceSearchMaxMatches); err != nil || len(magic) != 1 || magic[0].Path != "src/untracked.txt" {
		t.Fatalf("matches for a query that looks like a pathspec = %+v, %v", magic, err)
	}
}

func TestWorkspaceSearchAppliesTheRequestedLimitAcrossBackends(t *testing.T) {
	for _, backend := range []string{"go", "git", "rg"} {
		t.Run(backend, func(t *testing.T) {
			dir := t.TempDir()
			if backend != "rg" {
				t.Setenv("PATH", t.TempDir())
			}
			if backend == "git" {
				fixtureGit(t, dir, "init", "-q")
			}
			for i := range 10 {
				makeGitFile(t, dir, fmt.Sprintf("code-%03d.go", i), strings.Repeat("검색어 MATCH\n", 10))
			}
			for i := range 180 {
				makeGitFile(t, dir, fmt.Sprintf("file-%03d.txt", i), "extra marker\n")
			}
			makeGitFile(t, dir, "big.dat", strings.Repeat("x", workspaceSearchMaxFileSz)+"검색어 MATCH")
			makeGitFile(t, dir, "binary.dat", "\x00invalid\xff\n")
			if err := os.Mkdir(filepath.Join(dir, "node_modules"), 0700); err != nil {
				t.Fatal(err)
			}
			makeGitFile(t, dir, "node_modules/skipped.go", "검색어 MATCH")
			mux := workspaceFileTestState(t, dir)
			for _, tc := range []struct {
				mode, needle string
				limit, count int
				partial      bool
			}{
				{"text", "검색어 match", 0, 100, false},
				{"text", "검색어 match", 100, 100, false},
				{"text", "검색어 match", 12, 12, true},
				{"name", "code-", 10, 10, false},
				{"name", "file-", 12, 12, true},
				{"name", "FILE-", 300, 150, true},
				{"text", "extra marker", 150, 150, true},
				{"text", "extra marker", 9999, 150, true},
				{"text", "not-a-match", 1, 0, false},
			} {
				q := url.Values{"q": {tc.needle}, "mode": {tc.mode}}
				if tc.limit > 0 {
					q.Set("limit", strconv.Itoa(tc.limit))
				}
				var r struct {
					Matches   []reviewMatch
					Truncated bool
				}
				workspaceFileTestRequest(t, mux, "ws-0", "search", q, 200, &r)
				if len(r.Matches) != tc.count || r.Truncated != tc.partial {
					t.Fatalf("%v: got %d matches with partial=%v", tc, len(r.Matches), r.Truncated)
				}
				seen := map[string]bool{}
				for _, m := range r.Matches {
					key := fmt.Sprintf("%s:%d", m.Path, m.Line)
					if seen[key] || inSkippedSearchDir(m.Path) {
						t.Fatalf("unexpected row %s", key)
					}
					seen[key] = true
				}
				if tc.count == 100 {
					for file := range 10 {
						for line := 1; line <= 10; line++ {
							if !seen[fmt.Sprintf("code-%03d.go:%d", file, line)] {
								t.Fatalf("missing file %d, line %d", file, line)
							}
						}
					}
				}
			}
		})
	}
}

func TestWorkspaceSearchDoesNotPassPerFileLimitToRipgrep(t *testing.T) {
	// Exercise the streaming parser on CI even when rg is not installed.
	bin, dir := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin)
	const script = `#!/bin/sh
set -eu
case "$*" in *--max-count*|*"-m "*) exit 2 ;; esac
i=1
while test "$i" -le 10; do
 printf '{"type":"match","data":{"path":{"text":"./sample.go"},"line_number":%s,"lines":{"text":"match"}}}\n' "$i"
 i=$((i+1))
done
`
	if err := os.WriteFile(filepath.Join(bin, "rg"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, limit := range []int{6, 10, 11} {
		got, partial, err := workspaceTextSearch(t.Context(), dir, root, "match", limit)
		if err != nil || len(got) != min(limit, 10) || partial != (limit < 10) || got[len(got)-1].Line != min(limit, 10) {
			t.Fatalf("limit=%d, got=%v partial=%v err=%v", limit, got, partial, err)
		}
	}
}

func TestWorkspaceSearchRejectsInvalidQueriesAndPartialReads(t *testing.T) {
	dir := t.TempDir()
	mux := workspaceFileTestState(t, dir)
	for _, raw := range []string{"mode=text", "mode=bogus&q=text", "mode=name&q=a&limit=0", "mode=name&q=a&limit=-1", "mode=name&q=abc&limit=err", "mode=text&q=bad%0Aquery", "mode=name&q=" + strings.Repeat("x", 161)} {
		q, err := url.ParseQuery(raw)
		if err != nil {
			t.Fatal(err)
		}
		workspaceFileTestRequest(t, mux, "ws-0", "search", q, 400, nil)
	}
	workspaceFileTestRequest(t, mux, "missing", "search", url.Values{"q": {"a"}, "mode": {"name"}}, 404, nil)
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	c, cancel := context.WithCancel(t.Context())
	cancel()
	t.Setenv("PATH", t.TempDir())
	if _, _, err := workspaceNameMatches(c, root, "name", 1); err == nil {
		t.Fatal("ignored context cancellation")
	}
	if _, partial, err := workspaceTextSearch(c, dir, root, "text", 1); err != nil || !partial {
		t.Fatal("cancelled walk reported as complete")
	}
}
