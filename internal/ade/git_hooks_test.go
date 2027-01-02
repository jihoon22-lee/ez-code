package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTheHooksSwitchOfAProjectIsKept(t *testing.T) {
	f := newScopeFixture(t)
	f.inDatabase()
	expect := func(when string, on bool) {
		t.Helper()
		f.s.mu.Lock()
		mine, other := f.s.projects["a"], f.s.projects["b"]
		f.s.mu.Unlock()
		if mine.GitHooks != on || other.GitHooks || len(mine.Workspaces) != 2 {
			t.Fatalf("%s: %+v, and another Project %v", when, mine, other.GitHooks)
		}
		// As the Daemon reads it when it starts.
		stored, err := listProjects(f.s.registry.db, "a")
		if err != nil || len(stored) != 1 || stored[0].GitHooks != on {
			t.Fatal(when, stored, err)
		}
	}
	expect("registered", false)
	for _, step := range []struct {
		body      string
		taken, on bool
	}{
		{`{"gitHooks":null}`, false, false},
		{`{"gitHooks":"true"}`, false, false},
		{`{"gitHooks":true}`, true, true},
		{`{"name":"새 이름"}`, true, true},
		{`{"gitHooks":false}`, true, false},
		{`{"gitHooks":true}`, true, true},
	} {
		w := f.set("a", step.body)
		var project Project
		if step.taken && (w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &project) != nil || project.GitHooks != step.on) || !step.taken && w.Code != http.StatusBadRequest {
			t.Fatal(step.body, w.Code, w.Body)
		}
		expect(step.body, step.on)
	}
	// It goes with the registration.
	if err := f.s.registry.unlink("a"); err != nil {
		t.Fatal(err)
	}
	if project, err := f.s.registry.register("anew", f.w1, ""); err != nil || project.GitHooks {
		t.Fatalf("registered anew: %+v, %v", project, err)
	}
}

// huskyRunners are the beginnings of .husky/_/h in all husky 9 there is, up to
// where it leaves when the repository has no such hook.
var huskyRunners = map[string]string{
	"9.0.1": "#!/usr/bin/env sh\n[ \"$HUSKY\" = \"2\" ] && set -x\nh=\"${0##*/}\"\ns=\"${0%/*/*}/$h\"\n\n[ ! -f \"$s\" ] && exit 0\n",
	"9.0.6": "#!/usr/bin/env sh\nH=\"$HUSKY\"\n[ \"$H\" = \"2\" ] && set -x\nh=\"${0##*/}\"\ns=\"${0%/*/*}/$h\"\n\n[ ! -f \"$s\" ] && exit 0\n",
	"9.1.0": "#!/usr/bin/env sh\n# shellcheck disable=SC1090\n[ \"$HUSKY\" = \"2\" ] && set -x\nn=$(basename \"$0\")\ns=$(dirname \"$(dirname \"$0\")\")/$n\n\n[ ! -f \"$s\" ] && exit 0\n",
	"9.1.7": "#!/usr/bin/env sh\n[ \"$HUSKY\" = \"2\" ] && set -x\nn=$(basename \"$0\")\ns=$(dirname \"$(dirname \"$0\")\")/$n\n\n[ ! -f \"$s\" ] && exit 0\n",
}

// What ez-code says of the hooks of a repository is what the user's own Git
// does in a terminal: each case is committed and pushed there as well.
func TestGitHooksAreThoseTheUsersGitRuns(t *testing.T) {
	type repository struct {
		*testing.T
		f     remoteFixture
		hooks string // where Git looks without core.hooksPath
	}
	// hook leaves a mark when Git runs it.
	hook := func(r repository, path string, lines ...string) {
		writeScript(r.T, path, strings.Join(lines, "\n")+"\ntouch \""+r.f.marks+"/$(basename \"$0\")\"\n")
	}
	husky := func(r repository, version, shim string, own ...string) {
		folder := filepath.Join(r.f.work, ".husky")
		fixtureGit(r.T, r.f.work, "config", "core.hooksPath", ".husky/_")
		if err := os.MkdirAll(filepath.Join(folder, "_"), 0700); err != nil {
			r.Fatal(err)
		}
		for name, text := range map[string]string{"h": huskyRunners[version] + "sh -e \"$s\" \"$@\"\n"} {
			if err := os.WriteFile(filepath.Join(folder, "_", name), []byte(text), 0600); err != nil {
				r.Fatal(err)
			}
		}
		for _, name := range slices.Concat(commitHooks, pushHooks, []string{"post-checkout"}) {
			if err := os.WriteFile(filepath.Join(folder, "_", name), []byte(shim), 0755); err != nil {
				r.Fatal(err)
			}
		}
		for _, name := range own {
			// husky runs them with sh, executable or not.
			if err := os.WriteFile(filepath.Join(folder, name), []byte("touch \""+r.f.marks+"/"+name+"\"\n"), 0600); err != nil {
				r.Fatal(err)
			}
		}
	}
	cases := map[string]struct {
		set func(r repository)
		in  string // a folder of the repository
	}{
		"none": {set: func(repository) {}},
		"all": {set: func(r repository) {
			for _, name := range slices.Concat(commitHooks, pushHooks) {
				hook(r, filepath.Join(r.hooks, name))
			}
		}},
		"samples and files that may not run": {set: func(r repository) {
			hook(r, filepath.Join(r.hooks, "pre-commit.sample"))
			for _, name := range []string{"commit-msg", "pre-push"} {
				hook(r, filepath.Join(r.hooks, name))
				if err := os.Chmod(filepath.Join(r.hooks, name), 0600); err != nil {
					r.Fatal(err)
				}
			}
			if err := os.MkdirAll(filepath.Join(r.hooks, "post-commit"), 0700); err != nil {
				r.Fatal(err)
			}
		}},
		"a link": {set: func(r repository) {
			hook(r, filepath.Join(r.f.home, "shared-hook"))
			if err := os.MkdirAll(r.hooks, 0700); err != nil {
				r.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(r.f.home, "shared-hook"), filepath.Join(r.hooks, "pre-commit")); err != nil {
				r.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(r.f.home, "nothing"), filepath.Join(r.hooks, "pre-push")); err != nil {
				r.Fatal(err)
			}
		}},
		"a folder of the repository": {in: "web/src", set: func(r repository) {
			fixtureGit(r.T, r.f.work, "config", "core.hooksPath", ".githooks")
			hook(r, filepath.Join(r.f.work, ".githooks", "pre-commit"))
			hook(r, filepath.Join(r.f.work, ".githooks", "pre-push"))
			// Git looks from the top, not from where it is called.
			hook(r, filepath.Join(r.f.work, "web", "src", ".githooks", "commit-msg"))
			// And no longer here.
			hook(r, filepath.Join(r.hooks, "post-commit"))
		}},
		"the user's folder for all": {set: func(r repository) {
			r.f.global(r.T, "[core]\n\thooksPath = ~/hooks\n")
			hook(r, filepath.Join(r.f.home, "hooks", "commit-msg"))
			hook(r, filepath.Join(r.hooks, "pre-push"))
		}},
		"switched off": {set: func(r repository) {
			fixtureGit(r.T, r.f.work, "config", "core.hooksPath", "/dev/null")
			hook(r, filepath.Join(r.hooks, "pre-push"))
		}},
		"a linked Worktree": {in: "../linked", set: func(r repository) {
			fixtureGit(r.T, r.f.work, "worktree", "add", "-q", "-b", "other", "../linked")
			hook(r, filepath.Join(r.hooks, "pre-commit"))
			hook(r, filepath.Join(r.hooks, "pre-push"))
		}},
		"a link to a folder of the repository": {in: "../shortcut", set: func(r repository) {
			fixtureGit(r.T, r.f.work, "config", "core.hooksPath", ".githooks")
			hook(r, filepath.Join(r.f.work, ".githooks", "pre-commit"))
			if err := os.MkdirAll(filepath.Join(r.f.work, "web", "src"), 0700); err != nil {
				r.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(r.f.work, "web", "src"), filepath.Join(r.f.work, "..", "shortcut")); err != nil {
				r.Fatal(err)
			}
		}},
		"an empty path": {set: func(r repository) {
			fixtureGit(r.T, r.f.work, "config", "core.hooksPath", "")
			hook(r, filepath.Join(r.hooks, "pre-push"))
		}},
		"husky without a hook":              {set: func(r repository) { husky(r, "9.1.7", huskyHooks[1]) }},
		"husky 9.1.7":                       {set: func(r repository) { husky(r, "9.1.7", huskyHooks[1], "pre-commit", "pre-push") }},
		"husky 9.1.0":                       {set: func(r repository) { husky(r, "9.1.0", huskyHooks[0], "pre-commit") }},
		"husky 9.0.6":                       {set: func(r repository) { husky(r, "9.0.6", huskyHooks[0], "commit-msg") }},
		"husky 9.0.1":                       {set: func(r repository) { husky(r, "9.0.1", huskyHooks[0], "post-commit") }},
		"husky in a folder of the monorepo": {in: "web/src", set: func(r repository) { husky(r, "9.1.7", huskyHooks[1], "pre-push") }},
		"husky and a folder of that name": {set: func(r repository) {
			husky(r, "9.1.7", huskyHooks[1], "pre-commit")
			if err := os.Mkdir(filepath.Join(r.f.work, ".husky", "pre-push"), 0700); err != nil {
				r.Fatal(err)
			}
		}},
		"husky's runner changed": {set: func(r repository) {
			husky(r, "9.1.7", huskyHooks[1])
			runner := "touch \"" + r.f.marks + "/$(basename \"$0\")\"\n" + huskyRunners["9.1.7"]
			if err := os.WriteFile(filepath.Join(r.f.work, ".husky", "_", "h"), []byte(runner), 0600); err != nil {
				r.Fatal(err)
			}
		}},
		"husky's line changed": {set: func(r repository) {
			husky(r, "9.1.7", huskyHooks[1])
			hook(r, filepath.Join(r.f.work, ".husky", "_", "pre-push"), `. "$(dirname "$0")/other"`)
			hook(r, filepath.Join(r.f.work, ".husky", "_", "other"))
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HUSKY", "")
			r := repository{t, newRemoteFixture(t), ""}
			r.hooks = filepath.Join(r.f.work, ".git", "hooks")
			dir := filepath.Join(r.f.work, c.in)
			if !strings.HasPrefix(c.in, "..") {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			c.set(r)
			said, err := gitHooks(t.Context(), dir, slices.Concat(commitHooks, pushHooks)...)
			if err != nil {
				t.Fatal(err)
			}
			if push := hasPrePushHook(t.Context(), dir); push != slices.Contains(said, "pre-push") {
				t.Fatalf("a push has a hook: %v, of %v", push, said)
			}
			if marks := r.f.marked(t); len(marks) != 0 {
				t.Fatalf("looking ran %v", marks)
			}
			userGit(t, r.f.home, dir, "commit", "-q", "--allow-empty", "-m", "two")
			userGit(t, r.f.home, dir, "push", "-q", r.f.bare, "HEAD:refs/heads/new")
			ran := r.f.marked(t)
			slices.Sort(said)
			if !slices.Equal(said, ran) {
				t.Fatalf("ez-code says %v, and the user's Git ran %v", said, ran)
			}
		})
	}
	// What cannot be found out is not left out without a word.
	t.Run("a configuration nobody can read", func(t *testing.T) {
		f := newRemoteFixture(t)
		if err := os.WriteFile(filepath.Join(f.work, ".git", "config"), []byte("[core\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if found, err := gitHooks(t.Context(), f.work, "pre-push"); err == nil || !hasPrePushHook(t.Context(), f.work) {
			t.Fatal(found, err)
		}
	})
}

func TestAWorkspaceSaysWhichHooksItHas(t *testing.T) {
	f := newRemoteFixture(t)
	for _, name := range []string{"pre-commit", "commit-msg", "pre-push", "post-checkout"} {
		writeScript(t, filepath.Join(f.work, ".git", "hooks", name), "touch "+f.mark(name)+"\n")
	}
	read := func() string {
		t.Helper()
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/workspaces/ws-0/git/hooks", nil))
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Code, w.Body)
		}
		return strings.TrimSpace(w.Body.String())
	}
	if got := read(); got != `{"enabled":false,"commit":["pre-commit","commit-msg"],"push":["pre-push"]}` {
		t.Fatal(got)
	}
	f.state.mu.Lock()
	project := f.state.projects["project-0"]
	project.GitHooks = true
	f.state.projects["project-0"] = project
	f.state.mu.Unlock()
	if err := os.RemoveAll(filepath.Join(f.work, ".git", "hooks")); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != `{"enabled":true,"commit":[],"push":[]}` {
		t.Fatal(got)
	}
	if marks := f.marked(t); len(marks) != 0 {
		t.Fatal(marks)
	}
}
