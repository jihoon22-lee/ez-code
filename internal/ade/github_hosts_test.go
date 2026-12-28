package ade

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"ez-code/internal/tasks"
)

func TestGitHubHostsRegistryAndProjectConsent(t *testing.T) {
	if !slices.Contains(daemonFeatures, "github-hosts-v1") || slices.Contains(gatewayFeatures, "github-hosts-v1") {
		t.Fatal("only offer domain registration when the Daemon supports it")
	}
	f := newTaskFixture(t)
	f.s.projectManagementRoutes(f.mux)
	f.s.githubRoutes(f.mux, publicGitHub())
	dir := f.home.Directory
	lifecycleGit(t, "-C", dir, "init", "-q")
	lifecycleGit(t, "-C", dir, "remote", "add", "origin", "https://example-user@code.example/org/team.git")
	ws := "/api/workspaces/" + f.home.Workspaces[0].ID + "/github/"
	const at = "/api/github/hosts"
	const repo = "code.example/org/team"
	home := "/api/projects/home"
	bin := t.TempDir()
	t.Setenv("HOME", bin)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("GH_CONFIG_DIR", filepath.Join(bin, "empty"))
	t.Setenv("GH_HOST", "elsewhere.example")
	t.Setenv("GH_TOKEN", "test-env-only")
	t.Setenv("GH_ENTERPRISE_TOKEN", "test-env-only")
	writeScript(t, filepath.Join(bin, "gh"), `
echo "$@" >>"$HOME/calls"
test "$GH_HOST" = "code.example" && test -z "$GH_TOKEN$GH_ENTERPRISE_TOKEN" || exit 1
case "$*" in
  "api --hostname code.example --method GET --silent user") echo should-not-appear >&2; exit 1 ;;
  "pr checkout 9 --repo code.example/org/team") exit 0 ;;
  *) exit 2 ;;
esac`)
	login := obj{"githubLogin": true, "githubHost": "code.example"}
	legacy := answer[Project](f, "PATCH", home, obj{"githubLogin": true})
	if legacy.githubConnected(repo) || !legacy.githubConnected("org/team") {
		t.Fatal("the old login was transferred")
	}
	if w := f.ask("PATCH", home, login); w.Code == 200 {
		t.Fatal("saved an unregistered account")
	}
	list := func() []string {
		return answer[struct{ Hosts []string }](f, "GET", at, nil).Hosts
	}
	if len(list()) != 1 || f.ask("DELETE", at+"/github.com", nil).Code != 400 || f.ask("POST", at, obj{"host": "https://user@other.example/path"}).Code != 400 {
		t.Fatal("invalid host edit")
	}
	if c := answer[obj](f, "GET", ws+"connection", nil); c["registered"] != false || c["repository"] != repo || c["login"] != false {
		t.Fatal(c)
	}
	for path, body := range map[string]obj{
		ws + "issues":              {"repository": repo, "useGitHubLogin": true},
		ws + "pulls/checkout":      {"number": 9, "repository": repo},
		at + "/code.example/check": {},
		"/api/github/repositories": {"githubHost": "code.example", "useGitHubLogin": true},
	} {
		if w := f.ask("POST", path, body); w.Code != http.StatusForbidden {
			t.Errorf("%s was not refused: %d %s", path, w.Code, w.Body)
		}
	}
	for _, host := range []string{"https://CODE.example/", "code.example", "github.com"} {
		answer[obj](f, "POST", at, obj{"host": host})
	}
	if !slices.Equal(list(), []string{"github.com", "code.example"}) {
		t.Fatal(list())
	}
	if c := answer[obj](f, "GET", ws+"connection", nil); c["registered"] != true || c["login"] != false {
		t.Fatal(c)
	}
	if w := f.ask("POST", ws+"pulls/checkout", obj{"number": 9, "repository": "org/team"}); w.Code != http.StatusConflict {
		t.Fatal("a stale public tab operated on an enterprise pull")
	}
	if !absent(t, filepath.Join(bin, "calls")) {
		t.Fatal("registration or refused requests ran gh")
	}
	if w := f.ask("POST", at+"/code.example/check", obj{}); w.Code != 502 || strings.Contains(w.Body.String(), "should-not-appear") {
		t.Fatal(w.Code, w.Body)
	}
	answer[obj](f, "POST", ws+"pulls/checkout", obj{"number": 9, "repository": repo})
	saved := answer[Project](f, "PATCH", home, login)
	if saved.githubConnected("org/team") || !saved.githubConnected(repo) {
		t.Fatal("wrong host bound")
	}
	answer[obj](f, "DELETE", at+"/code.example", nil)
	answer[obj](f, "POST", at, obj{"host": "code.example"})
	p, err := getProject(f.s.registry.db, "home")
	if err != nil || p.GitHubLogin || p.GitHubLoginHost != "" || f.s.projects["home"].GitHubLogin {
		t.Fatalf("re-registration restored a login: %+v %v", p, err)
	}
}

func TestGitHubCloneHostSeparationAndRestart(t *testing.T) {
	r := localCloneRegistry(t)
	how := registration{githubHost: "git.example"}
	if _, err := r.clone(t.Context(), "team/offline", true, how); err != errGitHubUnregistered {
		t.Fatal(err)
	}
	if _, err := r.db.Exec("INSERT INTO github_hosts(host) VALUES('git.example')"); err != nil {
		t.Fatal(err)
	}
	a, err := r.clone(t.Context(), "team/offline", false, registration{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.clone(t.Context(), "https://git.example/team/offline.git", true, how)
	if err != nil {
		t.Fatal(err)
	}
	if b.ID == a.ID || b.Repository != "git.example/team/offline" || b.Directory != filepath.Join(r.cloneRoot, "git.example", "team", "offline") || b.GitHubLogin {
		t.Fatal(a, b)
	}
	if _, err := r.clone(t.Context(), "https://github.com/team/offline", true, how); err == nil {
		t.Fatal("used another account")
	}
	lifecycleGit(t, "-C", b.Directory, "remote", "set-url", "origin", "https://else.example/team/offline.git")
	if _, err := r.clone(t.Context(), "team/offline", true, how); err == nil {
		t.Fatal("silently reused a changed origin")
	}
	lifecycleGit(t, "-C", b.Directory, "remote", "set-url", "origin", "https://git.example/team/offline.git")
	if _, err := r.updateProject(b.ID, projectPatch{GitHubLogin: projectEdit[bool]{true, true}, GitHubHost: projectEdit[string]{"git.example", true}}, nil); err != nil {
		t.Fatal(err)
	}
	var legacyLogin bool
	if err := r.db.QueryRow("SELECT github_login FROM projects WHERE id=?", b.ID).Scan(&legacyLogin); err != nil || legacyLogin {
		t.Fatal("a rolled-back Daemon would use an Enterprise grant on github.com", err)
	}
	var seq int
	var dbName, file string
	if err := r.db.QueryRow("PRAGMA database_list").Scan(&seq, &dbName, &file); err != nil {
		t.Fatal(err)
	}
	if err := r.db.Close(); err != nil {
		t.Fatal(err)
	}
	again, _, err := openProjects(filepath.Dir(file), "")
	if err != nil {
		t.Fatal(err)
	}
	defer again.db.Close()
	p, err := getProject(again.db, b.ID)
	if err != nil || !again.githubRegistered(t.Context(), "git.example") || !p.githubConnected(b.Repository) || p.githubConnected(a.Repository) {
		t.Fatalf("restart lost consent: %+v %v", p, err)
	}
}

func TestGitHubEnterpriseReadsAndPartialPages(t *testing.T) {
	f := newTaskFixture(t)
	dir := f.home.Directory
	lifecycleGit(t, "-C", dir, "init", "-q")
	lifecycleGit(t, "-C", dir, "remote", "add", "origin", "git@github.example:team/project.git")
	const repo = "github.example/team/project"
	viewer := publicGitHub()
	viewer.client.Transport = mediaTransport(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "github.example" || r.URL.Scheme != "https" || r.Header.Get("Authorization") != "" || r.Header.Get("X-GitHub-Api-Version") != "" || !strings.HasPrefix(r.URL.Path, "/api/v3/repos/team/project/") {
			t.Fatalf("unexpected public request %s", r.URL)
		}
		switch strings.TrimPrefix(r.URL.Path, "/api/v3/repos/team/project/") {
		case "issues":
			if r.URL.Query().Get("page") == "1" {
				rows := make([]obj, 30)
				for i := range rows {
					rows[i] = obj{"number": i + 1, "pull_request": obj{}}
				}
				writeJSON(w, rows)
			} else {
				writeJSON(w, []obj{{"number": 31, "title": "first issue"}})
			}
		case "pulls/1":
			writeJSON(w, obj{"number": 1, "head": obj{"sha": strings.Repeat("a", 40)}})
		case "issues/1/comments":
			writeJSON(w, make([]obj, 21))
		case "pulls/2":
			http.Redirect(w, r, "https://else.example/repos/team/project/pulls/2", http.StatusFound)
		case "issues/31":
			writeJSON(w, obj{"number": 31})
		default:
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		}
	})
	f.s.githubRoutes(f.mux, viewer)
	answer[obj](f, "POST", "/api/github/hosts", obj{"host": "github.example"})
	ws := "/api/workspaces/" + f.home.Workspaces[0].ID + "/github/"
	type page struct {
		Items    []obj
		NextPage int
		Item     obj
	}
	first := answer[page](f, "POST", ws+"issues", obj{"repository": repo})
	if len(first.Items) != 0 || first.NextPage != 2 {
		t.Fatal(first)
	}
	next := answer[page](f, "POST", ws+"issues", obj{"repository": repo, "page": first.NextPage})
	if len(next.Items) != 1 || next.Items[0]["url"] != "https://github.example/team/project/issues/31" || next.NextPage != 0 {
		t.Fatal(next)
	}
	item := answer[page](f, "POST", ws+"pulls", obj{"repository": repo, "number": 1}).Item
	if item["moreComments"] != true || len(item["comments"].([]any)) != 20 || item["checksUnavailable"] != true {
		t.Fatal(item)
	}
	if w := f.ask("POST", ws+"pulls", obj{"repository": repo, "number": 2}); w.Code != 502 {
		t.Fatal(w.Code)
	}
	if item := answer[page](f, "POST", ws+"issues", obj{"repository": repo, "number": 31}).Item; item["commentsUnavailable"] != true {
		t.Fatal(item)
	}
}

func TestGitHubEnterprisePullLifecycle(t *testing.T) {
	const host = "code.example"
	const repo = "code.example/ez-code-fixture/app"
	f := newPullsFixture(t)
	change := fixtureGitHub(t, f, host)
	f.s.githubRoutes(f.mux, publicGitHub())
	ws := "/api/workspaces/" + f.home.Workspaces[0].ID
	at := ws + "/pull"
	target := "?repository=" + url.QueryEscape(repo)
	flow := func() workspaceFlow { return decoded[workspaceFlow](t, f.call(t, "GET", ws+"/flow", nil), 200) }
	f.githubLogin(t)
	if now := flow(); now.Login || now.Repository != "" {
		t.Fatal(now)
	}
	decoded[obj](t, f.call(t, "POST", "/api/github/hosts", obj{"host": host}), 200)
	decoded[obj](t, f.call(t, "POST", "/api/github/hosts/"+host+"/check", obj{}), 200)
	if now := flow(); now.Login || now.Repository != repo {
		t.Fatal(now)
	}
	for _, q := range []string{"", "app"} {
		found := decoded[struct{ Repositories []repositoryMatch }](t, f.call(t, "POST", "/api/github/repositories", obj{"githubHost": host, "query": q, "useGitHubLogin": true}), 200)
		if len(found.Repositories) != 1 || found.Repositories[0].Name != "ez-code-fixture/app" {
			t.Fatal(found)
		}
	}
	lifecycleGit(t, "-C", f.repo, "checkout", "-qb", "work")
	if len(f.s.pulls.located(t.Context())) != 0 {
		t.Fatal("public account enabled a private watch")
	}
	task := f.task(t, tasks.Draft{Title: "작업", Links: []tasks.Link{{Kind: tasks.LinkWorkspace, Target: f.repo}}})
	if err := os.WriteFile(filepath.Join(f.repo, "code.txt"), []byte("broken\n"), 0600); err != nil {
		t.Fatal(err)
	}
	draft := pullDraft{Title: "작업", Base: "main", Draft: true, Commit: "fix"}
	refusedSaying(t, f.call(t, "POST", at, draft), 409, "저장소가 변경")
	refusedSaying(t, f.call(t, "POST", at+"?repository=ez-code-fixture/app", draft), 409, "저장소가 변경")
	pull := decoded[pullUpdate](t, f.call(t, "POST", at+target, draft), 200).Pulls[0].Pull
	if pull == nil || pull.Repository != repo || pull.URL != "https://"+repo+"/pull/1" || len(pull.Runs) != 1 || !flow().Login {
		t.Fatalf("unexpected pull %+v", pull)
	}
	if links := f.read(t, task).Links; len(links) != 2 || links[1].Target != repo+"#1" {
		t.Fatal(links)
	}
	failure := decoded[checkFailure](t, f.call(t, "GET", at+"/failure"+target+"&number=1&job="+strconv.FormatInt(pull.Runs[0].Job, 10), nil), 200)
	if !failure.Log || !strings.Contains(failure.Text, repo) {
		t.Fatal(failure.Text)
	}
	decoded[pullUpdate](t, f.call(t, "POST", at+"/ready"+target, obj{"number": 1}), 200)
	if err := os.WriteFile(filepath.Join(f.repo, "code.txt"), []byte("fixed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	pull = decoded[pullUpdate](t, f.call(t, "POST", at+target, draft), 200).Pulls[0].Pull
	merge := pullMerge{Number: 1, Head: pull.Head, Method: "squash", DeleteBranch: true}
	refusedSaying(t, f.call(t, "POST", at+"/merge?repository=ez-code-fixture/app", merge), 409, "저장소가 변경")
	done := decoded[pullUpdate](t, f.call(t, "POST", at+"/merge"+target, merge), 200).Pulls[0].Pull
	if done.State != "merged" {
		t.Fatal(done)
	}
	change(`assert not g.oid("app","refs/heads/work")`)
	decoded[obj](t, f.call(t, "DELETE", "/api/github/hosts/"+host, nil), 200)
	if len(f.s.pulls.updates()) != 0 || flow().Login {
		t.Fatal("removal left an active watch or cached PR")
	}
}
