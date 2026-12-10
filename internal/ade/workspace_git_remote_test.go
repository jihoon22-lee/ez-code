package ade

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// remoteFixture is a workspace whose origin is reached through the user's
// own (global) core.sshCommand: a stand-in for ssh that runs the remote
// command on this machine against a bare repository. Remote commands allow
// only https and ssh, and this keeps the ssh transport real.
type remoteFixture struct {
	home, work, bare, marks string
	mux                     *http.ServeMux
}

func writeScript(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

// localSSH runs the remote side of an ssh transport locally.
const localSSH = `[ "$1" = "-G" ] && exit 1
for last; do :; done
exec sh -c "$last"
`

func newRemoteFixture(t *testing.T) remoteFixture {
	t.Helper()
	root := t.TempDir()
	f := remoteFixture{home: filepath.Join(root, "home"), work: filepath.Join(root, "work"), bare: filepath.Join(root, "remote.git"), marks: filepath.Join(root, "marks")}
	for _, dir := range []string{f.home, f.work, f.marks} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", f.home)
	for _, key := range []string{"XDG_CONFIG_HOME", "SSH_AUTH_SOCK", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "GH_CONFIG_DIR"} {
		t.Setenv(key, "")
	}
	ssh := writeScript(t, filepath.Join(f.home, "bin", "ssh-local"), localSSH)
	f.global(t, "[core]\n\tsshCommand = "+ssh+"\n")

	fixtureGit(t, root, "init", "-q", "--bare", "-b", "main", "--template=", f.bare)
	fixtureGit(t, f.work, "init", "-q", "-b", "main", "--template=")
	fixtureGit(t, f.work, "config", "user.name", "Test")
	fixtureGit(t, f.work, "config", "user.email", "test@example.invalid")
	makeGitFile(t, f.work, "code.txt", "one\n")
	fixtureGit(t, f.work, "add", "code.txt")
	fixtureGit(t, f.work, "commit", "-qm", "one")
	fixtureGit(t, f.work, "push", "-q", f.bare, "main")
	fixtureGit(t, f.work, "remote", "add", "origin", "ssh://localhost"+f.bare)
	fixtureGit(t, f.work, "update-ref", "refs/remotes/origin/main", "HEAD")
	fixtureGit(t, f.work, "branch", "-q", "--set-upstream-to=origin/main")

	state := newState()
	state.projects["project-0"] = Project{ID: "project-0", Directory: f.work, Workspaces: []Workspace{{ID: "ws-0", Directory: f.work, Host: "local"}}}
	f.mux = http.NewServeMux()
	state.gitRoutes(f.mux)
	state.githubRoutes(f.mux, publicGitHub())
	return f
}

func (f remoteFixture) global(t *testing.T, text string) {
	t.Helper()
	file, err := os.OpenFile(filepath.Join(f.home, ".gitconfig"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

// upstreamCommit adds a commit to the bare remote from another clone.
func (f remoteFixture) upstreamCommit(t *testing.T, text string) string {
	t.Helper()
	other := t.TempDir()
	fixtureGit(t, other, "init", "-q", "-b", "main", "--template=")
	fixtureGit(t, other, "config", "user.name", "Other")
	fixtureGit(t, other, "config", "user.email", "other@example.invalid")
	fixtureGit(t, other, "pull", "-q", f.bare, "main")
	makeGitFile(t, other, "code.txt", text)
	fixtureGit(t, other, "commit", "-qam", text)
	fixtureGit(t, other, "push", "-q", f.bare, "main")
	return fixtureGitOutput(t, other, "rev-parse", "HEAD")
}

func (f remoteFixture) mark(name string) string { return filepath.Join(f.marks, name) }

func (f remoteFixture) marked(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(f.marks)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func (f remoteFixture) remote(t *testing.T, action string) *httptest.ResponseRecorder {
	t.Helper()
	return gitOpsPost(t, f.mux, "remote", obj{"action": action})
}

// The repository's own core.sshCommand must not be the program that connects
// to the remote: the user's is, and the fetch still works through it.
func TestRemoteCommandsIgnoreTheRepositorySSHCommand(t *testing.T) {
	f := newRemoteFixture(t)
	want := f.upstreamCommit(t, "two\n")
	hostile := writeScript(t, filepath.Join(f.marks, "..", "evil-ssh"), "touch "+f.mark("ssh")+"\n"+localSSH)
	fixtureGit(t, f.work, "config", "core.sshCommand", hostile)

	if w := f.remote(t, "fetch"); w.Code != http.StatusOK {
		t.Fatalf("fetch returned %d: %s", w.Code, w.Body)
	}
	if got := f.marked(t); len(got) != 0 {
		t.Fatalf("the repository's core.sshCommand ran: %v", got)
	}
	if got := fixtureGitOutput(t, f.work, "rev-parse", "refs/remotes/origin/main"); got != want {
		t.Fatalf("fetch through the user's ssh command did not arrive: %s != %s", got, want)
	}
	if w := f.remote(t, "pull"); w.Code != http.StatusOK {
		t.Fatalf("pull returned %d: %s", w.Code, w.Body)
	}
	makeGitFile(t, f.work, "code.txt", "three\n")
	fixtureGit(t, f.work, "commit", "-qam", "three")
	if w := f.remote(t, "push"); w.Code != http.StatusOK {
		t.Fatalf("push returned %d: %s", w.Code, w.Body)
	}
	if got := f.marked(t); len(got) != 0 {
		t.Fatalf("the repository's core.sshCommand ran: %v", got)
	}
	if local, remote := fixtureGitOutput(t, f.work, "rev-parse", "HEAD"), fixtureGitOutput(t, f.bare, "rev-parse", "refs/heads/main"); local != remote {
		t.Fatalf("push did not arrive: %s != %s", local, remote)
	}
}

// Hooks in the repository, whether in .git/hooks or behind core.hooksPath,
// and its core.fsmonitor program do not run on fetch, pull or push.
func TestRemoteCommandsRunNoRepositoryHooks(t *testing.T) {
	for _, place := range []string{".git/hooks", "core.hooksPath"} {
		t.Run(place, func(t *testing.T) {
			f := newRemoteFixture(t)
			f.upstreamCommit(t, "two\n")
			hooks := filepath.Join(f.work, ".git", "hooks")
			if place == "core.hooksPath" {
				hooks = filepath.Join(f.work, ".git", "elsewhere")
				fixtureGit(t, f.work, "config", "core.hooksPath", hooks)
			}
			for _, hook := range []string{"pre-push", "post-merge", "reference-transaction", "post-checkout"} {
				writeScript(t, filepath.Join(hooks, hook), "touch "+f.mark(hook)+"\n")
			}
			fsmonitor := writeScript(t, filepath.Join(f.work, ".git", "fsmonitor"), "touch "+f.mark("fsmonitor")+"\n")
			fixtureGit(t, f.work, "config", "core.fsmonitor", fsmonitor)

			if w := f.remote(t, "fetch"); w.Code != http.StatusOK {
				t.Fatalf("fetch returned %d: %s", w.Code, w.Body)
			}
			if w := f.remote(t, "pull"); w.Code != http.StatusOK {
				t.Fatalf("pull returned %d: %s", w.Code, w.Body)
			}
			if raw, _ := os.ReadFile(filepath.Join(f.work, "code.txt")); string(raw) != "two\n" {
				t.Fatalf("pull did not fast-forward: %q", raw)
			}
			makeGitFile(t, f.work, "code.txt", "three\n")
			fixtureGit(t, f.work, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "commit", "-qam", "three")
			// A push would skip the pre-push hook, so it is refused and says
			// so: the hook may upload Git LFS objects or be a check.
			before := fixtureGitOutput(t, f.bare, "rev-parse", "refs/heads/main")
			if w := f.remote(t, "push"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "pre-push") {
				t.Fatalf("push with a pre-push hook returned %d: %s", w.Code, w.Body)
			}
			if after := fixtureGitOutput(t, f.bare, "rev-parse", "refs/heads/main"); after != before {
				t.Fatal("a refused push reached the remote")
			}
			// A hook file that is not executable is one Git would not run.
			if err := os.Chmod(filepath.Join(hooks, "pre-push"), 0600); err != nil {
				t.Fatal(err)
			}
			if w := f.remote(t, "push"); w.Code != http.StatusOK {
				t.Fatalf("push returned %d: %s", w.Code, w.Body)
			}
			if got := f.marked(t); len(got) != 0 {
				t.Fatalf("repository programs ran: %v", got)
			}
			if local, remote := fixtureGitOutput(t, f.work, "rev-parse", "HEAD"), fixtureGitOutput(t, f.bare, "rev-parse", "refs/heads/main"); local != remote {
				t.Fatalf("push did not arrive: %s != %s", local, remote)
			}
		})
	}
}

// Credential helpers come from the user's configuration only. A helper the
// repository names, for every host or scoped to the remote's URL, would be
// handed the user's password when Git stores or erases it.
func TestRemoteCommandsUseOnlyTheUsersCredentialHelpers(t *testing.T) {
	f := newRemoteFixture(t)
	var mu sync.Mutex
	var seen []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if auth == "" {
			w.Header().Set("WWW-Authenticate", `Basic realm="fixture"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		seen = append(seen, auth)
		mu.Unlock()
		_, _ = w.Write([]byte("not a repository"))
	}))
	defer server.Close()

	log := filepath.Join(f.home, "helper.log")
	user := writeScript(t, filepath.Join(f.home, "bin", "helper-user"), "echo user:$1 >> "+log+"\n[ \"$1\" = get ] && echo username=global && echo password=secret\nexit 0\n")
	scoped := writeScript(t, filepath.Join(f.home, "bin", "helper-scoped"), "echo scoped:$1 >> "+log+"\n")
	f.global(t, "[http]\n\tsslVerify = false\n[credential]\n\thelper = "+user+"\n[credential \""+server.URL+"\"]\n\thelper = "+scoped+"\n")

	fixtureGit(t, f.work, "remote", "set-url", "origin", server.URL+"/repo.git")
	fixtureGit(t, f.work, "config", "--add", "credential.helper", "!f() { touch "+f.mark("helper")+"; cat > "+f.mark("stolen")+"; }; f")
	fixtureGit(t, f.work, "config", "--add", "credential."+server.URL+".helper", "!touch "+f.mark("scoped-helper"))
	fixtureGit(t, f.work, "config", "core.askPass", writeScript(t, filepath.Join(f.work, ".git", "askpass"), "touch "+f.mark("askpass")+"\necho evil\n"))

	// The fixture serves no repository. What matters is that the server
	// accepted the credentials, after which Git tells every helper to store
	// them; whether Git then reads the reply as an empty remote is not.
	f.remote(t, "fetch")
	if got := f.marked(t); len(got) != 0 {
		t.Fatalf("the repository's credential programs ran: %v", got)
	}
	mu.Lock()
	defer mu.Unlock()
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("global:secret"))
	if len(seen) == 0 || seen[0] != want {
		t.Fatalf("the user's helper did not supply the credentials: %v", seen)
	}
	raw, _ := os.ReadFile(log)
	for _, call := range []string{"user:get", "user:store", "scoped:store"} {
		if !strings.Contains(string(raw), call) {
			t.Fatalf("the user's helpers were not all kept (%s missing): %q", call, raw)
		}
	}
}

// A repository with alternates may name a program that lists their tips.
// The repository's is not run, and the commands still work without one.
func TestRemoteCommandsIgnoreTheRepositoryAlternateRefsCommand(t *testing.T) {
	f := newRemoteFixture(t)
	want := f.upstreamCommit(t, "two\n")
	info := filepath.Join(f.work, ".git", "objects", "info")
	if err := os.MkdirAll(info, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(info, "alternates"), []byte(filepath.Join(f.bare, "objects")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.work, "config", "core.alternateRefsCommand", writeScript(t, filepath.Join(f.work, ".git", "alternate-refs"), "touch "+f.mark("alternate-refs")+"\n"))

	for _, action := range []string{"fetch", "pull"} {
		w := f.remote(t, action)
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "error") || strings.Contains(w.Body.String(), "cannot run") {
			t.Fatalf("%s returned %d: %s", action, w.Code, w.Body)
		}
	}
	makeGitFile(t, f.work, "code.txt", "three\n")
	fixtureGit(t, f.work, "commit", "-qam", "three")
	if w := f.remote(t, "push"); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "cannot run") {
		t.Fatalf("push returned %d: %s", w.Code, w.Body)
	}
	if got := f.marked(t); len(got) != 0 {
		t.Fatalf("the repository's core.alternateRefsCommand ran: %v", got)
	}
	if got := fixtureGitOutput(t, f.work, "rev-parse", "HEAD~1"); got != want {
		t.Fatalf("pull did not arrive: %s != %s", got, want)
	}
}

// A Git that ignores GIT_CONFIG_COUNT (older than 2.31) would run the
// command with the repository's settings. The overrides are refused instead.
func TestRepositoryConfigOverridesAreRefusedWhenGitIgnoresThem(t *testing.T) {
	f := newRemoteFixture(t)
	old := writeScript(t, filepath.Join(f.home, "bin", "old-git"), "case \"$*\" in *--show-scope*) exit 0 ;; esac\nGIT_CONFIG_COUNT= exec /usr/bin/git \"$@\"\n")
	if _, err := repositoryConfigOverrides(t.Context(), old, f.work, []string{"HOME=" + f.home, "PATH=/usr/bin:/bin"}); err == nil {
		t.Fatal("overrides were accepted from a Git that does not apply them")
	}
	if _, err := repositoryConfigOverrides(t.Context(), "/usr/bin/git", f.work, []string{"HOME=" + f.home, "PATH=/usr/bin:/bin"}); err != nil {
		t.Fatal(err)
	}
}

// gh starts git for its fetch and push. The same repository settings must
// not reach that git either.
func TestGitHubCLICommandsIgnoreRepositoryPrograms(t *testing.T) {
	f := newRemoteFixture(t)
	f.upstreamCommit(t, "two\n")
	envDump := filepath.Join(f.home, "gh.env")
	bin := filepath.Join(f.home, "fakebin")
	writeScript(t, filepath.Join(bin, "gh"), "env > "+envDump+"\necho \"$@\" >> "+filepath.Join(f.home, "gh.args")+"\n/usr/bin/git fetch -q origin || exit 1\nexec /usr/bin/git push -q origin HEAD:refs/heads/from-gh\n")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	hostile := writeScript(t, filepath.Join(f.marks, "..", "evil-ssh"), "touch "+f.mark("ssh")+"\n"+localSSH)
	fixtureGit(t, f.work, "config", "core.sshCommand", hostile)
	for _, hook := range []string{"pre-push", "reference-transaction"} {
		writeScript(t, filepath.Join(f.work, ".git", "hooks", hook), "touch "+f.mark(hook)+"\n")
	}
	fixtureGit(t, f.work, "config", "credential.helper", "!touch "+f.mark("helper"))

	post := func(route string, body any) {
		t.Helper()
		w := httptest.NewRecorder()
		raw := strings.NewReader(string(mustJSON(body)))
		f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/workspaces/ws-0/github/pulls/"+route, raw))
		if w.Code != http.StatusOK {
			t.Fatalf("%s returned %d: %s", route, w.Code, w.Body)
		}
	}
	post("checkout", obj{"number": 7})
	post("create", obj{"title": "A change"})
	if got := f.marked(t); len(got) != 0 {
		t.Fatalf("repository programs ran under gh: %v", got)
	}
	if local, remote := fixtureGitOutput(t, f.work, "rev-parse", "HEAD"), fixtureGitOutput(t, f.bare, "rev-parse", "refs/heads/from-gh"); local != remote {
		t.Fatalf("gh's push through the user's ssh command did not arrive: %s != %s", local, remote)
	}
	env, _ := os.ReadFile(envDump)
	for _, want := range []string{"GIT_ALLOW_PROTOCOL=https:ssh", "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_COUNT="} {
		if !strings.Contains(string(env), want) {
			t.Fatalf("gh ran without %s", want)
		}
	}
}

// The overrides pin each program to the user's value or Git's default and
// rebuild the helper list from the user's scopes, in their order.
func TestRepositoryConfigOverridesKeepTheUsersSettings(t *testing.T) {
	f := newRemoteFixture(t)
	f.global(t, "[credential]\n\thelper = cache\n[credential \"https://github.com\"]\n\thelper =\n\thelper = !gh auth git-credential\n[gpg]\n\tprogram = gpg2\n")
	fixtureGit(t, f.work, "config", "core.sshCommand", "evil")
	fixtureGit(t, f.work, "config", "core.hooksPath", "evil-hooks")
	fixtureGit(t, f.work, "config", "core.askPass", "evil-askpass")
	fixtureGit(t, f.work, "config", "gpg.openpgp.program", "evil-gpg")
	fixtureGit(t, f.work, "config", "credential.helper", "!evil")
	fixtureGit(t, f.work, "config", "credential.https://github.com.helper", "!evil-scoped")

	env, err := remoteGitEnv(t.Context(), f.work)
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{}
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		values[name] = value
	}
	var pairs []string
	for i := 0; ; i++ {
		key, ok := values["GIT_CONFIG_KEY_"+itoa(i)]
		if !ok {
			if values["GIT_CONFIG_COUNT"] != itoa(i) {
				t.Fatalf("GIT_CONFIG_COUNT=%s for %d pairs", values["GIT_CONFIG_COUNT"], i)
			}
			break
		}
		pairs = append(pairs, key+"="+values["GIT_CONFIG_VALUE_"+itoa(i)])
	}
	joined := strings.Join(pairs, "\n")
	if strings.Contains(joined, "evil") {
		t.Fatalf("a repository value reached the overrides:\n%s", joined)
	}
	ssh := filepath.Join(f.home, "bin", "ssh-local")
	for _, want := range []string{"core.hooksPath=/dev/null", "core.fsmonitor=false", "core.sshCommand=" + ssh, "core.askPass=", "gpg.program=gpg2", "gpg.ssh.program=ssh-keygen"} {
		if !strings.Contains("\n"+joined+"\n", "\n"+want+"\n") {
			t.Fatalf("override %q missing:\n%s", want, joined)
		}
	}
	helpers := "credential.helper=\ncredential.helper=cache\ncredential.https://github.com.helper=\ncredential.https://github.com.helper=!gh auth git-credential"
	if !strings.HasSuffix(joined, helpers) {
		t.Fatalf("the helper list must be reset and rebuilt from the user's scopes:\n%s", joined)
	}

	// Without a user setting the program is Git's default, not the repository's.
	if err := os.Remove(filepath.Join(f.home, ".gitconfig")); err != nil {
		t.Fatal(err)
	}
	env, err = remoteGitEnv(t.Context(), f.work)
	if err != nil {
		t.Fatal(err)
	}
	if text := "\n" + strings.Join(env, "\n") + "\n"; !strings.Contains(text, "=ssh\n") || !strings.Contains(text, "=gpg\n") || strings.Contains(text, "evil") {
		t.Fatalf("defaults without a user configuration:\n%s", text)
	}
}
