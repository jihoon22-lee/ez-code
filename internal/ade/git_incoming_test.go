package ade

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// remoteWithRepositoryFilter is a remote fixture whose repository, and not
// the user, defines the filter "theirs". Its program leaves a mark and would
// write what it reads upper-cased.
func remoteWithRepositoryFilter(t *testing.T) remoteFixture {
	t.Helper()
	f := newRemoteFixture(t)
	mark := writeScript(t, filepath.Join(f.home, "bin", "mark"), `: > "`+f.marks+`/$1"
exec tr a-z A-Z
`)
	fixtureGit(t, f.work, "config", "filter.theirs.smudge", mark+" theirs")
	return f
}

// upstreamFiles commits files on top of the remote's main from another
// clone and pushes the commit to ref of the remote.
func (f remoteFixture) upstreamFiles(t *testing.T, ref string, files map[string]string) {
	t.Helper()
	other := t.TempDir()
	fixtureGit(t, other, "init", "-q", "-b", "main", "--template=")
	fixtureGit(t, other, "config", "user.name", "Other")
	fixtureGit(t, other, "config", "user.email", "other@example.invalid")
	fixtureGit(t, other, "pull", "-q", f.bare, "main")
	for name, text := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(other, name)), 0700); err != nil {
			t.Fatal(err)
		}
		makeGitFile(t, other, name, text)
	}
	fixtureGit(t, other, "add", "-A")
	fixtureGit(t, other, "commit", "-qm", "upstream")
	fixtureGit(t, other, "push", "-q", f.bare, "HEAD:"+ref)
}

func absent(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return os.IsNotExist(err)
}

// written says what a file holds, for a failure message.
func written(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err.Error()
	}
	return strconv.Quote(string(raw))
}

// A pull writes the files of the commit it brings in. Git gives each the
// attributes that commit has, and where it has none for a folder, those of
// the working tree. A path either puts under a filter only the repository
// defines is refused before it is written: without the filter it would hold
// what the repository stores.
func TestPullIsRefusedWhereTheIncomingFilesUseAFilterOnlyTheRepositoryDefines(t *testing.T) {
	for name, c := range map[string]struct {
		incoming, local map[string]string
		refused         string
	}{
		"attributes of the incoming commit": {
			incoming: map[string]string{".gitattributes": "*.theirs filter=theirs\n", "b.theirs": "theirs\n"},
			refused:  "b.theirs",
		},
		"attributes of the working tree": {
			incoming: map[string]string{"new/b.theirs": "theirs\n"},
			local:    map[string]string{".gitattributes": "*.theirs filter=theirs\n"},
			refused:  "new/b.theirs",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := remoteWithRepositoryFilter(t)
			f.upstreamFiles(t, "refs/heads/main", c.incoming)
			for name, text := range c.local {
				makeGitFile(t, f.work, name, text)
			}
			head := fixtureGitOutput(t, f.work, "rev-parse", "HEAD")
			if w := f.remote(t, "pull"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), c.refused+" 경로는 Git 필터(theirs)") {
				t.Fatalf("pull = %d %s (%s: %s)", w.Code, w.Body, c.refused, written(filepath.Join(f.work, c.refused)))
			}
			if got := fixtureGitOutput(t, f.work, "rev-parse", "HEAD"); got != head {
				t.Fatalf("a refused pull moved HEAD to %s", got)
			}
			if !absent(t, filepath.Join(f.work, c.refused)) {
				t.Fatalf("a refused pull wrote %s", c.refused)
			}
			if got := f.marked(t); len(got) != 0 {
				t.Fatalf("programs ran: %v", got)
			}
			// Without the repository's filter the same pull goes through.
			fixtureGit(t, f.work, "config", "--unset", "filter.theirs.smudge")
			if w := f.remote(t, "pull"); w.Code != http.StatusOK {
				t.Fatalf("pull without the filter = %d %s", w.Code, w.Body)
			}
			if raw, err := os.ReadFile(filepath.Join(f.work, c.refused)); err != nil || string(raw) != "theirs\n" {
				t.Fatalf("%s = %q %v", c.refused, raw, err)
			}
		})
	}
}

// Applying a stash writes the files it changed and the untracked files it
// holds. Git gives them the attributes the stash brings, tracked or
// untracked, or those of the working tree. A path any of these puts under a
// filter is refused, not written as the repository stores it.
func TestStashIsNotAppliedWhereItBringsAPathUnderAFilter(t *testing.T) {
	for _, c := range []struct {
		name string
		// committed before the filter is defined; changed is written after
		// it, and stashed with the untracked files.
		committed, changed map[string]string
		refused, kept      string
	}{
		{"untracked attributes and file", nil,
			map[string]string{".gitattributes": "*.up filter=up\n", "x.up": "hello\n"}, "x.up", ""},
		{"tracked attributes, untracked file", map[string]string{".gitattributes": "*.bin binary\n"},
			map[string]string{".gitattributes": "*.bin binary\n*.up filter=up\n", "x.up": "hello\n"}, "x.up", ""},
		{"untracked attributes, tracked file", map[string]string{"t.up": "hello\n"},
			map[string]string{".gitattributes": "*.up filter=up\n", "t.up": "changed\n"}, "t.up", "hello\n"},
		{"tracked attributes and file", map[string]string{".gitattributes": "*.bin binary\n", "t.up": "hello\n"},
			map[string]string{".gitattributes": "*.bin binary\n*.up filter=up\n", "t.up": "changed\n"}, "t.up", "hello\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", "")
			dir := checkoutFixture(t)
			for name, text := range c.committed {
				makeGitFile(t, dir, name, text)
			}
			if len(c.committed) > 0 {
				fixtureGit(t, dir, "add", "-A")
				fixtureGit(t, dir, "commit", "-qm", "before the filter")
			}
			// The repository's own filter, which the user's Git runs.
			fixtureGit(t, dir, "config", "filter.up.clean", "tr a-z A-Z")
			fixtureGit(t, dir, "config", "filter.up.smudge", "tr A-Z a-z")
			for name, text := range c.changed {
				makeGitFile(t, dir, name, text)
			}
			fixtureGit(t, dir, "stash", "push", "-q", "--include-untracked")
			stash := fixtureGitOutput(t, dir, "rev-parse", "stash@{0}")
			mux := gitOpsTestRoutes(t, dir)
			for _, action := range []string{"apply", "pop"} {
				if w := gitOpsPost(t, mux, "stash", obj{"action": action, "oid": fixtureGitOutput(t, dir, "rev-parse", "stash@{0}")}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), c.refused+" 경로는 Git 필터(up)") {
					t.Fatalf("stash %s = %d %s (%s: %s)", action, w.Code, w.Body, c.refused, written(filepath.Join(dir, c.refused)))
				}
			}
			path := filepath.Join(dir, c.refused)
			if c.kept == "" && !absent(t, path) {
				t.Fatalf("a refused stash wrote %s", c.refused)
			}
			if raw, err := os.ReadFile(path); c.kept != "" && (err != nil || string(raw) != c.kept) {
				t.Fatalf("a refused stash left %s as %q %v", c.refused, raw, err)
			}
			if got := fixtureGitOutput(t, dir, "rev-parse", "stash@{0}"); got != stash {
				t.Fatalf("the stash is %s, was %s", got, stash)
			}
		})
	}

	// A stash that brings no path under the filter is applied and dropped.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	dir := checkoutFixture(t)
	makeGitFile(t, dir, ".gitattributes", "*.up filter=up\n")
	fixtureGit(t, dir, "add", "-A")
	fixtureGit(t, dir, "commit", "-qm", "attributes")
	fixtureGit(t, dir, "config", "filter.up.clean", "tr a-z A-Z")
	fixtureGit(t, dir, "config", "filter.up.smudge", "tr A-Z a-z")
	makeGitFile(t, dir, "calc.py", "print(2)\n")
	makeGitFile(t, dir, "new.py", "print(3)\n")
	fixtureGit(t, dir, "stash", "push", "-q", "--include-untracked")
	mux := gitOpsTestRoutes(t, dir)
	if w := gitOpsPost(t, mux, "stash", obj{"action": "pop", "oid": fixtureGitOutput(t, dir, "rev-parse", "stash@{0}")}); w.Code != http.StatusOK {
		t.Fatalf("stash pop = %d %s", w.Code, w.Body)
	}
	for name, want := range map[string]string{"calc.py": "print(2)\n", "new.py": "print(3)\n"} {
		if raw, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(raw) != want {
			t.Fatalf("%s = %q %v", name, raw, err)
		}
	}
	if list := fixtureGitOutput(t, dir, "stash", "list"); list != "" {
		t.Fatalf("a popped stash is still listed: %q", list)
	}
}

// gh pr checkout writes the files of the pull request's head, which is not
// here before gh fetches it. The head is fetched first and judged as an
// incoming commit of a pull is: where it puts a path under a filter only the
// repository defines, gh is not started. A head without one is checked out.
func TestPullRequestCheckoutIsRefusedWhereItsHeadUsesAFilterOnlyTheRepositoryDefines(t *testing.T) {
	f := remoteWithRepositoryFilter(t)
	f.upstreamFiles(t, "refs/pull/7/head", map[string]string{".gitattributes": "*.theirs filter=theirs\n", "b.theirs": "theirs\n"})
	f.upstreamFiles(t, "refs/pull/8/head", map[string]string{"plain.txt": "plain\n"})
	calls := filepath.Join(f.home, "gh.calls")
	bin := filepath.Join(f.home, "fakebin")
	// What gh does for a pull request from a fork: fetch its head, check it out.
	writeScript(t, filepath.Join(bin, "gh"), `echo "$@" >> `+calls+`
/usr/bin/git fetch -q origin "refs/pull/$3/head" && exec /usr/bin/git checkout -q --detach FETCH_HEAD
`)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	// The repository's ssh command is not what fetches the head.
	hostile := writeScript(t, filepath.Join(f.marks, "..", "evil-ssh"), "touch "+f.mark("ssh")+"\n"+localSSH)
	fixtureGit(t, f.work, "config", "core.sshCommand", hostile)
	checkout := func(number int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/workspaces/ws-0/github/pulls/checkout", strings.NewReader(`{"number":`+strconv.Itoa(number)+`}`)))
		return w
	}

	if w := checkout(7); w.Code != http.StatusConflict || !absent(t, calls) {
		t.Fatalf("gh must not choose a repository without a GitHub origin: %d %s", w.Code, w.Body)
	}
	f.githubOrigin(t)
	if w := checkout(7); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "b.theirs 경로는 Git 필터(theirs)") {
		t.Fatalf("checkout of #7 = %d %s (b.theirs: %s)", w.Code, w.Body, written(filepath.Join(f.work, "b.theirs")))
	}
	if !absent(t, calls) {
		t.Fatal("gh was started for a refused checkout")
	}
	if !absent(t, filepath.Join(f.work, "b.theirs")) {
		t.Fatal("a refused checkout wrote b.theirs")
	}
	if w := checkout(8); w.Code != http.StatusOK {
		t.Fatalf("checkout of #8 = %d %s", w.Code, w.Body)
	}
	if raw, err := os.ReadFile(filepath.Join(f.work, "plain.txt")); err != nil || string(raw) != "plain\n" {
		t.Fatalf("plain.txt = %q %v", raw, err)
	}
	// Where origin is a GitHub repository, whose pull requests are the ones
	// listed, gh is told to use it: the head judged is fetched from there.
	f.global(t, "[url \"ssh://localhost"+f.bare+"\"]\n\tinsteadOf = https://github.com/owner/repo.git\n")
	fixtureGit(t, f.work, "remote", "set-url", "origin", "https://github.com/owner/repo.git")
	if w := checkout(7); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "b.theirs 경로는 Git 필터(theirs)") {
		t.Fatalf("checkout of #7 from a GitHub origin = %d %s", w.Code, w.Body)
	}
	if w := checkout(8); w.Code != http.StatusOK {
		t.Fatalf("checkout of #8 from a GitHub origin = %d %s", w.Code, w.Body)
	}
	if raw, err := os.ReadFile(calls); err != nil || !strings.HasSuffix(string(raw), "pr checkout 8 --repo owner/repo\n") {
		t.Fatalf("gh was called with %q %v", raw, err)
	}
	if got := f.marked(t); len(got) != 0 {
		t.Fatalf("programs ran: %v", got)
	}
}
