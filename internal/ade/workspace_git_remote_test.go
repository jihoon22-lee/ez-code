package ade

import (
	"encoding/base64"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// remoteFixture is a workspace whose origin is reached through the user's
// own (global) core.sshCommand: a stand-in for ssh that runs the remote
// command on this machine against a bare repository. Remote commands allow
// only https and ssh, and this keeps the ssh transport real.
type remoteFixture struct {
	home, work, bare, marks string
	mux                     *http.ServeMux
	state                   *State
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
	f.mux, f.state = http.NewServeMux(), state
	state.gitRoutes(f.mux)
	state.githubRoutes(f.mux, publicGitHub())
	return f
}

// Keep the transport local while requiring gh to select a named origin.
func (f remoteFixture) githubOrigin(t *testing.T) {
	t.Helper()
	f.global(t, "[url \"ssh://localhost"+f.bare+"\"]\n\tinsteadOf = git@github.com:owner/repo.git\n")
	fixtureGit(t, f.work, "remote", "set-url", "origin", "git@github.com:owner/repo.git")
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

// A branch that the remote does not have yet goes there, and is followed from
// then on: nobody has to name it in a terminal first.
func TestPushTakesANewBranchToTheRemote(t *testing.T) {
	f := newRemoteFixture(t)
	fixtureGit(t, f.work, "switch", "-qc", "feat/new")
	makeGitFile(t, f.work, "code.txt", "two\n")
	fixtureGit(t, f.work, "commit", "-qam", "two")
	f.pushed(t, "feat/new", f.remote(t, "push"))
}

// pushed checks that a push brought a branch to the remote, which it follows.
func (f remoteFixture) pushed(t *testing.T, branch string, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("push = %d %s", w.Code, w.Body)
	}
	if there, here := fixtureGitOutput(t, f.bare, "rev-parse", branch), fixtureGitOutput(t, f.work, "rev-parse", "HEAD"); there != here {
		t.Errorf("%s is at %s on the remote, want %s", branch, there, here)
	}
	if got := fixtureGitOutput(t, f.work, "rev-parse", "--abbrev-ref", "@{upstream}"); got != "origin/"+branch {
		t.Errorf("%s follows %s", branch, got)
	}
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
	f.githubOrigin(t)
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

	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/workspaces/ws-0/github/pulls/checkout", strings.NewReader(`{"number":7}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("checkout returned %d: %s", w.Code, w.Body)
	}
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

// The decision behind the refusals, by scope and spelling as Git lists them:
// the repository's own files and the worktree's refuse, the user's do not.
func TestRemoteConfigRefusalNamesTheRepositorysConnectionSettings(t *testing.T) {
	refused := []string{
		"url.ssh://example.com/x.insteadof", "url.git@example.com:.pushinsteadof", "url.a.b.c.insteadof",
		"http.proxy", "http.proxyauthmethod", "http.proxysslcert", "http.sslverify", "http.sslcainfo", "http.sslcert",
		"http.sslkey", "http.extraheader", "http.cookiefile", "http.savecookies", "http.curloptresolve", "http.emptyauth",
		"http.proactiveauth", "http.followredirects", "http.delegation", "http.useragent", "http.settingofalatergit",
		"http.https://example.com/.sslverify", "http.https://example.com.proxy", "http.https://user@example.com/x.extraheader",
		"remote.origin.proxy", "remote.my.mirror.proxyauthmethod",
		"remote.origin.uploadpack", "remote.my.mirror.receivepack",
		"url.https://user:secret@example.com/.insteadof", "url.https://secret@example.com/x.pushinsteadof",
		"url.user:secret@example.com:.insteadof", "http.https://user:secret@example.com/.sslverify",
	}
	// A URL's user name and password, which may be a token, are masked; the
	// rest of the key still says which setting it is.
	shown := map[string]string{
		"url.git@example.com:.pushinsteadof":              "url.***@example.com:.pushinsteadof",
		"http.https://user@example.com/x.extraheader":     "http.https://***@example.com/x.extraheader",
		"url.https://user:secret@example.com/.insteadof":  "url.https://***@example.com/.insteadof",
		"url.https://secret@example.com/x.pushinsteadof":  "url.https://***@example.com/x.pushinsteadof",
		"url.user:secret@example.com:.insteadof":          "url.***@example.com:.insteadof",
		"http.https://user:secret@example.com/.sslverify": "http.https://***@example.com/.sslverify",
	}
	allowed := []string{
		"http.postbuffer", "http.lowspeedlimit", "http.lowspeedtime", "http.version", "http.maxretries",
		"http.https://example.com/.postbuffer", "http.https://example.com.keepaliveidle",
		"remote.origin.url", "remote.origin.pushurl", "remote.origin.fetch", "remote.pushdefault", "remote.proxy",
		"fetch.bundleuri", "fetch.prune", "core.sshcommand", "credential.helper", "urls.x", "httpx.proxy", "branch.main.remote",
	}
	entry := func(scope, key string) []gitConfigEntry {
		return []gitConfigEntry{{scope: scope, key: key, value: "x"}}
	}
	for _, key := range refused {
		name := key
		if masked, ok := shown[key]; ok {
			name = masked
		}
		for _, scope := range []string{"local", "worktree", "command"} {
			reason := remoteConfigRefusal(entry(scope, key))
			if !strings.Contains(reason, "("+name+")") || !strings.Contains(reason, "터미널") || strings.Contains(reason, "secret") || strings.Contains(reason, "user:") || strings.Contains(reason, "user@") {
				t.Errorf("%s in the %s scope: refusal %q", key, scope, reason)
			}
		}
		for _, scope := range []string{"global", "system"} {
			if reason := remoteConfigRefusal(entry(scope, key)); reason != "" {
				t.Errorf("the user's own %s (%s) is refused: %q", key, scope, reason)
			}
		}
	}
	for _, key := range allowed {
		if reason := remoteConfigRefusal(entry("local", key)); reason != "" {
			t.Errorf("%s in the repository is refused: %q", key, reason)
		}
	}
}

// markConnections makes the user's ssh program leave the mark "connected"
// each time a command reaches the remote.
func (f remoteFixture) markConnections(t *testing.T) {
	t.Helper()
	ssh := writeScript(t, filepath.Join(f.home, "bin", "ssh-mark"), ": > "+f.mark("connected")+"\n"+localSSH)
	f.global(t, "[core]\n\tsshCommand = "+ssh+"\n")
}

// remoteConnectionSettings change where a network command connects, what it
// trusts or what it sends: one setting of each kind, with a value of its form.
var remoteConnectionSettings = [][2]string{
	{"url.ssh://localhost/elsewhere.git.insteadOf", "ssh://localhost/"},
	{"url.ssh://localhost/elsewhere.git.pushInsteadOf", "ssh://localhost/"},
	{"http.proxy", "http://127.0.0.1:9"},
	{"http.proxyAuthMethod", "basic"},
	{"http.proxySSLCert", "/nonexistent/proxy.pem"},
	{"http.sslVerify", "false"},
	{"http.sslCAInfo", "/nonexistent/ca.pem"},
	{"http.sslCAPath", "/nonexistent"},
	{"http.sslCert", "/nonexistent/cert.pem"},
	{"http.sslKey", "/nonexistent/key.pem"},
	{"http.sslBackend", "openssl"},
	{"http.pinnedPubkey", "sha256//AAAA"},
	{"http.extraHeader", "X-Fixture: 1"},
	{"http.cookieFile", "/nonexistent/cookies"},
	{"http.saveCookies", "true"},
	{"http.curloptResolve", "localhost:443:127.0.0.1"},
	{"http.emptyAuth", "true"},
	{"http.proactiveAuth", "basic"},
	{"http.followRedirects", "true"},
	{"http.delegation", "always"},
	{"http.userAgent", "fixture"},
	{"http.https://localhost/.sslVerify", "false"},
	{"http.https://localhost/.proxy", "http://127.0.0.1:9"},
	// A setting of a later Git, which nobody has looked at yet.
	{"http.settingOfALaterGit", "x"},
	{"remote.origin.proxy", "http://127.0.0.1:9"},
	{"remote.origin.proxyAuthMethod", "basic"},
}

// A setting of the repository's own files that changes where a fetch, pull
// or push connects, what it trusts or what it sends refuses the command
// before it connects, whether the repository's config file holds it or a
// file that one includes.
func TestRemoteCommandsAreRefusedWhereTheRepositoryChangesTheConnection(t *testing.T) {
	f := newRemoteFixture(t)
	f.markConnections(t)
	// The harness sees a connection: without such a setting there is one.
	if w := f.remote(t, "fetch"); w.Code != http.StatusOK || !slices.Contains(f.marked(t), "connected") {
		t.Fatalf("fetch = %d %s, marks %v", w.Code, w.Body, f.marked(t))
	}
	if err := os.Remove(f.mark("connected")); err != nil {
		t.Fatal(err)
	}
	makeGitFile(t, f.work, "code.txt", "local\n")
	fixtureGit(t, f.work, "commit", "-qam", "local")
	before := fixtureGitOutput(t, f.bare, "rev-parse", "refs/heads/main")
	included := filepath.Join(t.TempDir(), "included")
	for _, setting := range remoteConnectionSettings {
		key := setting[0]
		for _, place := range []string{"config", "include"} {
			if place == "config" {
				fixtureGit(t, f.work, "config", key, setting[1])
			} else {
				fixtureGit(t, f.work, "config", "--file", included, key, setting[1])
				fixtureGit(t, f.work, "config", "include.path", included)
			}
			for _, action := range []string{"fetch", "pull", "push"} {
				w := f.remote(t, action)
				if w.Code != http.StatusConflict || !strings.Contains(strings.ToLower(w.Body.String()), strings.ToLower(key)) || !strings.Contains(w.Body.String(), "터미널") {
					t.Errorf("%s with %s in the repository's %s = %d %s", action, key, place, w.Code, w.Body)
				}
			}
			if place == "config" {
				fixtureGit(t, f.work, "config", "--unset-all", key)
			} else {
				fixtureGit(t, f.work, "config", "--unset-all", "include.path")
				if err := os.Remove(included); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if got := f.marked(t); len(got) != 0 {
		t.Fatalf("a refused command reached the remote: %v", got)
	}
	if after := fixtureGitOutput(t, f.bare, "rev-parse", "refs/heads/main"); after != before {
		t.Fatal("a refused push reached the remote")
	}

	// Settings that only tune a transfer stay with the repository.
	fixtureGit(t, f.work, "config", "http.postBuffer", "524288000")
	fixtureGit(t, f.work, "config", "http.https://localhost/.lowSpeedTime", "30")
	fixtureGit(t, f.work, "config", "http.version", "HTTP/1.1")
	for _, action := range []string{"fetch", "pull", "push"} {
		if w := f.remote(t, action); w.Code != http.StatusOK {
			t.Fatalf("%s with transfer tuning = %d %s", action, w.Code, w.Body)
		}
	}
	if local, remote := fixtureGitOutput(t, f.work, "rev-parse", "HEAD"), fixtureGitOutput(t, f.bare, "rev-parse", "refs/heads/main"); local != remote {
		t.Fatalf("push did not arrive: %s != %s", local, remote)
	}
}

// The same kinds of settings in the user's own configuration are the user's
// choice: the commands run with them, and the user's rewrite is followed.
func TestRemoteCommandsUseTheUsersOwnConnectionSettings(t *testing.T) {
	f := newRemoteFixture(t)
	want := f.upstreamCommit(t, "two\n")
	f.markConnections(t)
	pushed := filepath.Join(t.TempDir(), "pushed.git")
	fixtureGit(t, f.work, "init", "-q", "--bare", "-b", "main", "--template=", pushed)
	f.global(t, "[url \"ssh://localhost"+f.bare+"\"]\n\tinsteadOf = fixture-remote:\n"+
		"[url \"ssh://localhost"+pushed+"\"]\n\tpushInsteadOf = fixture-remote:\n"+
		"[http]\n\tproxy = http://127.0.0.1:9\n\tsslVerify = false\n\textraHeader = X-Fixture: 1\n"+
		"[http \"https://localhost/\"]\n\tsslVerify = false\n"+
		"[remote \"origin\"]\n\tproxy = http://127.0.0.1:9\n")
	fixtureGit(t, f.work, "remote", "set-url", "origin", "fixture-remote:")
	for _, action := range []string{"fetch", "pull"} {
		if w := f.remote(t, action); w.Code != http.StatusOK {
			t.Fatalf("%s = %d %s", action, w.Code, w.Body)
		}
	}
	if got := fixtureGitOutput(t, f.work, "rev-parse", "HEAD"); got != want {
		t.Fatalf("pull through the user's rewrite did not arrive: %s != %s", got, want)
	}
	makeGitFile(t, f.work, "code.txt", "three\n")
	fixtureGit(t, f.work, "commit", "-qam", "three")
	if w := f.remote(t, "push"); w.Code != http.StatusOK {
		t.Fatalf("push = %d %s", w.Code, w.Body)
	}
	if local, remote := fixtureGitOutput(t, f.work, "rev-parse", "HEAD"), fixtureGitOutput(t, pushed, "rev-parse", "refs/heads/main"); local != remote {
		t.Fatalf("push through the user's push rewrite did not arrive: %s != %s", local, remote)
	}
	if !slices.Contains(f.marked(t), "connected") {
		t.Fatal("the commands did not reach the remote")
	}
}

// The command an ssh remote is asked to run is Git's own, or the user's. One
// the repository's files name would run on the remote host with the user's
// login, so a fetch, pull or push is refused before it connects.
func TestRemoteCommandsAreRefusedWhereTheRepositoryNamesTheCommandTheRemoteRuns(t *testing.T) {
	f := newRemoteFixture(t)
	want := f.upstreamCommit(t, "two\n")
	before := fixtureGitOutput(t, f.bare, "rev-parse", "refs/heads/main")
	for _, setting := range [][2]string{
		{"remote.origin.uploadpack", "touch " + f.mark("uploadpack") + "; git-upload-pack"},
		{"remote.origin.receivepack", "touch " + f.mark("receivepack") + "; git-receive-pack"},
	} {
		fixtureGit(t, f.work, "config", setting[0], setting[1])
		for _, action := range []string{"fetch", "pull", "push"} {
			if w := f.remote(t, action); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), setting[0]) {
				t.Errorf("%s with %s in the repository = %d %s", action, setting[0], w.Code, w.Body)
			}
		}
		fixtureGit(t, f.work, "config", "--unset-all", setting[0])
	}
	if got := f.marked(t); len(got) != 0 {
		t.Fatalf("the remote ran the repository's command: %v", got)
	}
	if after := fixtureGitOutput(t, f.bare, "rev-parse", "refs/heads/main"); after != before {
		t.Fatal("a refused command reached the remote")
	}
	// The user's own setting is followed.
	f.global(t, "[remote \"origin\"]\n\tuploadpack = git-upload-pack\n\treceivepack = git-receive-pack\n")
	for _, action := range []string{"fetch", "pull"} {
		if w := f.remote(t, action); w.Code != http.StatusOK {
			t.Fatalf("%s with the user's own commands = %d %s", action, w.Code, w.Body)
		}
	}
	if got := fixtureGitOutput(t, f.work, "rev-parse", "HEAD"); got != want {
		t.Fatalf("pull did not arrive: %s != %s", got, want)
	}
	makeGitFile(t, f.work, "code.txt", "three\n")
	fixtureGit(t, f.work, "commit", "-qam", "three")
	if w := f.remote(t, "push"); w.Code != http.StatusOK {
		t.Fatalf("push with the user's own command = %d %s", w.Code, w.Body)
	}
	if local, remote := fixtureGitOutput(t, f.work, "rev-parse", "HEAD"), fixtureGitOutput(t, f.bare, "rev-parse", "refs/heads/main"); local != remote {
		t.Fatalf("push did not arrive: %s != %s", local, remote)
	}
}

// plainGit runs Git in dir as remoteGitEnv sets it up but without the
// overrides: what the repository's configuration makes Git do.
func plainGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	env, err := remoteGitEnv(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/usr/bin/git", args...)
	cmd.Dir = dir
	cmd.Env = append(slices.DeleteFunc(env, func(entry string) bool { return strings.HasPrefix(entry, "GIT_CONFIG_") }), gitIdentity...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

// A pull is a fast-forward or nothing: pull.rebase gives way to --ff-only,
// so no rebase starts and neither editor the repository names runs.
func TestPullOpensNoEditorTheRepositoryNames(t *testing.T) {
	f := newRemoteFixture(t)
	f.upstreamCommit(t, "two\n")
	fixtureGit(t, f.work, "config", "pull.rebase", "interactive")
	fixtureGit(t, f.work, "config", "sequence.editor", writeScript(t, filepath.Join(f.home, "bin", "sequence-editor"), ": > "+f.mark("sequence-editor")+"\n"))
	fixtureGit(t, f.work, "config", "core.editor", writeScript(t, filepath.Join(f.home, "bin", "core-editor"), ": > "+f.mark("core-editor")+"\n"))
	makeGitFile(t, f.work, "local.txt", "local\n")
	fixtureGit(t, f.work, "add", "local.txt")
	fixtureGit(t, f.work, "commit", "-qm", "local")
	head := fixtureGitOutput(t, f.work, "rev-parse", "HEAD")
	if w := f.remote(t, "pull"); w.Code != http.StatusConflict {
		t.Fatalf("pull of diverged histories = %d %s", w.Code, w.Body)
	}
	if got := fixtureGitOutput(t, f.work, "rev-parse", "HEAD"); got != head || len(f.marked(t)) != 0 {
		t.Fatalf("pull of diverged histories moved HEAD to %s or ran an editor: %v", got, f.marked(t))
	}
	// Left to the configuration, the same pull starts the rebase and its
	// editor: the harness can see one run.
	plainGit(t, f.work, "pull")
	if got := f.marked(t); !slices.Contains(got, "sequence-editor") {
		t.Fatalf("plain Git did not run the repository's sequence editor (ran: %v)", got)
	}
	for _, name := range f.marked(t) {
		if err := os.Remove(f.mark(name)); err != nil {
			t.Fatal(err)
		}
	}
	want := f.upstreamCommit(t, "three\n")
	fixtureGit(t, f.work, "reset", "-q", "--hard", "HEAD~1")
	if w := f.remote(t, "pull"); w.Code != http.StatusOK {
		t.Fatalf("fast-forward pull = %d %s", w.Code, w.Body)
	}
	if got := fixtureGitOutput(t, f.work, "rev-parse", "HEAD"); got != want || len(f.marked(t)) != 0 {
		t.Fatalf("fast-forward pull reached %s, editors ran: %v", got, f.marked(t))
	}
}

// A push does not enter a submodule, whatever the repository asks: there it
// would follow the submodule's own remote settings, which nothing here
// refuses, and pass over its pre-push hook without a word.
func TestPushDoesNotEnterASubmoduleWhateverTheRepositoryAsks(t *testing.T) {
	f := newRemoteFixture(t)
	source, subBare := t.TempDir(), filepath.Join(t.TempDir(), "sub.git")
	fixtureGit(t, source, "init", "-q", "-b", "main", "--template=")
	makeGitFile(t, source, "s.txt", "one\n")
	fixtureGit(t, source, "add", "s.txt")
	fixtureGit(t, source, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "one")
	fixtureGit(t, source, "init", "-q", "--bare", "-b", "main", "--template=", subBare)
	fixtureGit(t, source, "push", "-q", subBare, "main")
	fixtureGit(t, f.work, "-c", "protocol.file.allow=always", "submodule", "add", "-q", subBare, "sub")
	sub := filepath.Join(f.work, "sub")
	fixtureGit(t, sub, "remote", "set-url", "origin", "ssh://localhost"+subBare)
	fixtureGit(t, f.work, "commit", "-qm", "sub")
	if w := f.remote(t, "push"); w.Code != http.StatusOK {
		t.Fatalf("push = %d %s", w.Code, w.Body)
	}
	makeGitFile(t, sub, "s.txt", "two\n")
	fixtureGit(t, sub, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qam", "two")
	fixtureGit(t, f.work, "commit", "-qam", "sub two")
	fixtureGit(t, f.work, "config", "push.recurseSubmodules", "on-demand")
	fixtureGit(t, sub, "config", "remote.origin.receivepack", "touch "+f.mark("submodule-receivepack")+"; git-receive-pack")
	before := fixtureGitOutput(t, subBare, "rev-parse", "refs/heads/main")
	if w := f.remote(t, "push"); w.Code != http.StatusOK {
		t.Fatalf("push = %d %s", w.Code, w.Body)
	}
	if got := f.marked(t); len(got) != 0 || fixtureGitOutput(t, subBare, "rev-parse", "refs/heads/main") != before {
		t.Fatalf("the push entered the submodule (ran: %v)", got)
	}
	if local, remote := fixtureGitOutput(t, f.work, "rev-parse", "HEAD"), fixtureGitOutput(t, f.bare, "rev-parse", "refs/heads/main"); local != remote {
		t.Fatalf("push did not arrive: %s != %s", local, remote)
	}
	// Left to the configuration, Git pushes the submodule first, for commits
	// it has not pushed yet.
	makeGitFile(t, sub, "s.txt", "three\n")
	fixtureGit(t, sub, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qam", "three")
	fixtureGit(t, f.work, "commit", "-qam", "sub three")
	plainGit(t, f.work, "push")
	if got := f.marked(t); !slices.Contains(got, "submodule-receivepack") {
		t.Fatalf("plain Git did not push the submodule (ran: %v)", got)
	}
}

// A fetch downloads bundles from fetch.bundleURI before it asks the remote.
// The repository's address is not asked, and the fetch arrives all the same:
// the setting is the user's, or none.
func TestFetchDownloadsNoBundleFromWhereTheRepositorySays(t *testing.T) {
	f := newRemoteFixture(t)
	want := f.upstreamCommit(t, "two\n")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var asked atomic.Int32
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			asked.Add(1)
			conn.Close()
		}
	}()
	fixtureGit(t, f.work, "config", "fetch.bundleURI", "https://"+listener.Addr().String()+"/bundle")
	for _, action := range []string{"fetch", "pull"} {
		if w := f.remote(t, action); w.Code != http.StatusOK {
			t.Fatalf("%s = %d %s", action, w.Code, w.Body)
		}
	}
	if got := fixtureGitOutput(t, f.work, "rev-parse", "HEAD"); got != want {
		t.Fatalf("pull did not arrive: %s != %s", got, want)
	}
	if n := asked.Load(); n != 0 {
		t.Fatalf("the repository's bundle address was asked %d times", n)
	}
	f.global(t, "[fetch]\n\tbundleURI = https://bundles.invalid/mine\n")
	env, err := remoteGitEnv(t.Context(), f.work)
	if err != nil {
		t.Fatal(err)
	}
	if pairs := overridePairs(env); !slices.Contains(pairs, "fetch.bundleURI=https://bundles.invalid/mine") {
		t.Fatalf("the user's bundle address is not the one a fetch is given:\n%s", strings.Join(pairs, "\n"))
	}
}

// overridePairs returns the "key=value" overrides env carries in
// GIT_CONFIG_COUNT, in their order.
func overridePairs(env []string) []string {
	values := map[string]string{}
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		values[name] = value
	}
	var pairs []string
	for i := 0; ; i++ {
		key, ok := values["GIT_CONFIG_KEY_"+itoa(i)]
		if !ok {
			return pairs
		}
		pairs = append(pairs, key+"="+values["GIT_CONFIG_VALUE_"+itoa(i)])
	}
}

// gh starts git for its fetch and push. A setting that refuses Pull and Push
// refuses the checkout of a pull request before gh runs; the user's own does
// not. (Its creation pushes with ez-code's own Git: see pull_routes.go.)
func TestGitHubCLICommandsAreRefusedWhereTheRepositoryChangesTheConnection(t *testing.T) {
	f := newRemoteFixture(t)
	f.githubOrigin(t)
	called := filepath.Join(f.home, "gh.called")
	bin := filepath.Join(f.home, "fakebin")
	writeScript(t, filepath.Join(bin, "gh"), ": > "+called+"\n")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	checkout := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/workspaces/ws-0/github/pulls/checkout", strings.NewReader(`{"number":7}`)))
		return w
	}
	for _, setting := range [][2]string{{"url.ssh://localhost/elsewhere.git.insteadOf", "ssh://localhost/"}, {"http.proxy", "http://127.0.0.1:9"}, {"remote.origin.proxy", "http://127.0.0.1:9"}} {
		fixtureGit(t, f.work, "config", setting[0], setting[1])
		if w := checkout(); w.Code != http.StatusConflict || !strings.Contains(strings.ToLower(w.Body.String()), strings.ToLower(setting[0])) {
			t.Errorf("with %s in the repository = %d %s", setting[0], w.Code, w.Body)
		}
		fixtureGit(t, f.work, "config", "--unset-all", setting[0])
	}
	if _, err := os.Stat(called); !os.IsNotExist(err) {
		t.Fatalf("gh was started for a refused command: %v", err)
	}
	f.global(t, "[http]\n\tproxy = http://127.0.0.1:9\n")
	if w := checkout(); w.Code != http.StatusOK {
		t.Fatalf("with the user's own proxy = %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(called); err != nil {
		t.Fatalf("gh did not run with the user's own setting: %v", err)
	}
}

// A refused setting is named with what may be a URL's user name and password
// masked, so a token written into the repository's URL rewrite stays out of
// the response the Gateway passes on, the diagnostics events and the log.
func TestRefusedRemoteCommandsShowNoUserinfoOfTheSetting(t *testing.T) {
	var logs logSink
	log.SetOutput(&logs)
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { log.SetOutput(os.Stderr); slog.SetDefault(previous) })
	f := newRemoteFixture(t)
	f.githubOrigin(t)
	called := filepath.Join(f.home, "gh.called")
	bin := filepath.Join(f.home, "fakebin")
	writeScript(t, filepath.Join(bin, "gh"), ": > "+called+"\n")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	daemon := httptest.NewServer(f.mux)
	t.Cleanup(daemon.Close)
	target, err := url.Parse(daemon.URL)
	if err != nil {
		t.Fatal(err)
	}
	api, _ := daemonProxies(http.DefaultTransport, target)
	gateway := httptest.NewServer(api)
	t.Cleanup(gateway.Close)
	leaked := func(text string) bool {
		return strings.Contains(text, "secret") || strings.Contains(text, "user:")
	}
	requests := [][2]string{
		{"git/remote", `{"action":"fetch"}`},
		{"git/remote", `{"action":"pull"}`},
		{"git/remote", `{"action":"push"}`},
		{"github/pulls/checkout", `{"number":7}`},
	}
	for _, setting := range [][3]string{
		{"url.https://user:secret@example.invalid/.insteadOf", "ssh://localhost/", "url.https://***@example.invalid/.insteadof"},
		{"http.https://user:secret@example.invalid/.sslVerify", "false", "http.https://***@example.invalid/.sslverify"},
	} {
		fixtureGit(t, f.work, "config", setting[0], setting[1])
		for _, request := range requests {
			res, err := http.Post(gateway.URL+"/api/workspaces/ws-0/"+request[0], "application/json", strings.NewReader(request[1]))
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != http.StatusConflict || leaked(string(body)) || !strings.Contains(string(body), "("+setting[2]+")") {
				t.Errorf("%s %s with %s in the repository = %d %s", request[0], request[1], setting[0], res.StatusCode, body)
			}
		}
		fixtureGit(t, f.work, "config", "--unset-all", setting[0])
	}
	if _, err := os.Stat(called); !os.IsNotExist(err) {
		t.Fatalf("gh was started for a refused command: %v", err)
	}
	for _, event := range f.state.diag.recent(diagEventLimit) {
		if text := mustJSON(event); leaked(text) {
			t.Errorf("diagnostics event: %s", text)
		}
	}
	if leaked(logs.String()) {
		t.Errorf("log: %s", logs.String())
	}
}

// A pull fetches before it judges the files it brings in, and where the
// repository defines a filter, the checkout of a pull request fetches the
// head before gh starts. A setting of the repository's own files that
// changes the connection refuses both, with the setting named, before that
// fetch connects.
func TestPullAndThePullRequestPreFetchAreRefusedWhereTheRepositoryChangesTheConnection(t *testing.T) {
	f := remoteWithRepositoryFilter(t)
	f.githubOrigin(t)
	f.upstreamFiles(t, "refs/pull/7/head", map[string]string{"plain.txt": "plain\n"})
	f.markConnections(t)
	called := filepath.Join(f.home, "gh.called")
	bin := filepath.Join(f.home, "fakebin")
	writeScript(t, filepath.Join(bin, "gh"), ": > "+called+"\n")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	checkout := func() *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/workspaces/ws-0/github/pulls/checkout", strings.NewReader(`{"number":7}`)))
		return w
	}
	for _, setting := range [][2]string{{"url.ssh://localhost/elsewhere.git.insteadOf", "ssh://localhost/"}, {"http.proxy", "http://127.0.0.1:9"}} {
		fixtureGit(t, f.work, "config", setting[0], setting[1])
		if w := f.remote(t, "pull"); w.Code != http.StatusConflict || !strings.Contains(strings.ToLower(w.Body.String()), strings.ToLower(setting[0])) {
			t.Errorf("pull with %s in the repository = %d %s", setting[0], w.Code, w.Body)
		}
		if w := checkout(); w.Code != http.StatusConflict || !strings.Contains(strings.ToLower(w.Body.String()), strings.ToLower(setting[0])) {
			t.Errorf("checkout with %s in the repository = %d %s", setting[0], w.Code, w.Body)
		}
		fixtureGit(t, f.work, "config", "--unset-all", setting[0])
	}
	if got := f.marked(t); len(got) != 0 {
		t.Fatalf("a refused command connected or ran a program: %v", got)
	}
	if !absent(t, called) {
		t.Fatal("gh was started for a refused checkout")
	}
	// Without such a setting the head is fetched before gh starts.
	if w := checkout(); w.Code != http.StatusOK || !slices.Contains(f.marked(t), "connected") || absent(t, called) {
		t.Fatalf("checkout = %d %s, marks %v", w.Code, w.Body, f.marked(t))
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
