package ade

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// repositoryHooks are the Git hooks in the repository of the Project "home".
type repositoryHooks struct {
	f         *commandsFixture
	at        string // the routes of its Workspace
	marks     string
	workspace string
}

func newRepositoryHooks(t *testing.T, f *commandsFixture) repositoryHooks {
	t.Helper()
	f.s.admission = f.gate
	f.s.hooks.patience = 20 * time.Millisecond
	f.s.gitRoutes(f.mux)
	t.Cleanup(f.s.hooks.loop.Wait)
	workspace := f.home.Workspaces[0].ID
	return repositoryHooks{f, "/api/workspaces/" + workspace, lifecycleDirectory(t, filepath.Join(t.TempDir(), "marks")), workspace}
}

func (h repositoryHooks) allow(t *testing.T, on bool) {
	t.Helper()
	if _, err := h.f.s.registry.updateProject("home", projectPatch{GitHooks: projectEdit[bool]{value: on, set: true}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.f.s.updatedProject("home"); err != nil {
		t.Fatal(err)
	}
}

func (h repositoryHooks) hook(t *testing.T, name, body string) {
	t.Helper()
	writeScript(t, filepath.Join(h.f.repo, ".git", "hooks", name), body)
}

// ran is a hook that counts its runs.
func (h repositoryHooks) ran(name string) string { return "echo " + name + " >> " + h.marks + "/ran\n" }

func (h repositoryHooks) count(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(h.marks, "ran"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Fields(string(raw))
}

// waits is a hook that writes down its process and goes on once goOn is called.
func (h repositoryHooks) waits() string {
	return "echo $$ > " + h.marks + "/pid\nwhile [ ! -e " + h.marks + "/go ]; do sleep 0.02; done\n"
}

func (h repositoryHooks) goOn(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.marks, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (h repositoryHooks) change(t *testing.T, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.f.repo, "code.txt"), []byte(text+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// through follows the run of an answer until it is over.
func (h repositoryHooks) through(t *testing.T, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	run := decoded[hookAnswer](t, w, http.StatusAccepted).Run
	return throughHooks(t, func() *httptest.ResponseRecorder {
		return h.f.call(t, "GET", h.at+"/git/hook-runs/"+run.ID, nil)
	})
}

// From a change to a pull request by way of the hooks. Without the switch
// nothing is done before the user has said what becomes of the hook.
func TestAPullRequestRunsTheHooksOfTheRepository(t *testing.T) {
	f := newPullsFixture(t)
	change := fixtureGitHub(t, f, "github.com")
	h := newRepositoryHooks(t, f)
	h.hook(t, "pre-commit", h.ran("commit")+"echo looks at the commit\n")
	h.hook(t, "pre-push", h.ran("push")+"echo looks at the push\n")
	lifecycleGit(t, "-C", f.repo, "checkout", "-qb", "work")
	base := fixtureGitOutput(t, f.repo, "rev-parse", "HEAD")
	h.change(t, "one")
	draft := pullDraft{Title: "코드 고치기", Base: "main", Commit: "fix: 코드", Follow: true}

	refusedAs(t, f.call(t, "POST", h.at+"/pull", draft), codePushHook, "건너뛰고 푸시할지")
	if got := fixtureGitOutput(t, f.repo, "rev-parse", "HEAD"); got != base {
		t.Fatal("it committed before the user had decided about the push")
	}

	h.allow(t, true)
	made := decoded[pullUpdate](t, h.through(t, f.call(t, "POST", h.at+"/pull", draft)), 200)
	head := fixtureGitOutput(t, f.repo, "rev-parse", "HEAD")
	if len(made.Pulls) != 1 || made.Pulls[0].Pull == nil || made.Pulls[0].Pull.Head != head || head == base {
		t.Fatalf("%+v", made)
	}
	if ran := h.count(t); !slices.Equal(ran, []string{"commit", "push"}) {
		t.Errorf("ran %q", ran)
	}
	if project := f.s.projects["home"]; !project.githubConnected("ez-code-fixture/app") {
		t.Error("GitHub is not turned on for the Project")
	}
	known := decoded[gitHookView](t, f.call(t, "GET", h.at+"/git/hooks", nil), 200)
	if known.Run != nil || !known.Enabled {
		t.Errorf("%+v", known)
	}

	// A hook that refuses the push leaves the commit, and there is no second
	// pull request or a changed one.
	h.hook(t, "pre-push", h.ran("push")+"echo too late for that\nexit 1\n")
	h.change(t, "two")
	w := h.through(t, f.call(t, "POST", h.at+"/pull", draft))
	refusedAs(t, w, codeHookFailed, "푸시하지 못했습니다.")
	if said := decoded[hookAnswer](t, w, http.StatusConflict).Run; said.Kind != "pull" || said.Step != "push" || !strings.Contains(said.Output, "too late for that") {
		t.Errorf("%+v", said)
	}
	kept := fixtureGitOutput(t, f.repo, "rev-parse", "HEAD")
	change(`assert g.oid("app", "refs/heads/work") == "` + head + `", "it was pushed"`)

	// The user goes without the hooks: of this request, whatever the switch says.
	again := draft
	again.Commit, again.SkipHooks = "", true
	made = decoded[pullUpdate](t, f.call(t, "POST", h.at+"/pull", again), 200)
	if made.Pulls[0].Pull == nil || made.Pulls[0].Pull.Head != kept || kept == head {
		t.Errorf("%+v", made)
	}
	if ran := h.count(t); !slices.Equal(ran, []string{"commit", "push", "commit", "push"}) {
		t.Errorf("ran %q", ran)
	}

	// The commit has its hooks also where the push has none.
	if err := os.Remove(filepath.Join(f.repo, ".git", "hooks", "pre-push")); err != nil {
		t.Fatal(err)
	}
	h.change(t, "three")
	decoded[pullUpdate](t, h.through(t, f.call(t, "POST", h.at+"/pull", draft)), 200)
	if ran := h.count(t); len(ran) != 5 || ran[4] != "commit" {
		t.Errorf("ran %q", ran)
	}
}

// Hooks are programs: when they are through, the branch and the way to GitHub
// may be others than the user saw.
func TestAPullRequestLooksAgainAfterTheHooks(t *testing.T) {
	f := newPullsFixture(t)
	change := fixtureGitHub(t, f, "github.com")
	h := newRepositoryHooks(t, f)
	h.allow(t, true)
	lifecycleGit(t, "-C", f.repo, "checkout", "-qb", "work")
	for _, test := range []struct{ does, says string }{
		{"git checkout -qb other", "체크아웃한 브랜치가 바뀌어 푸시하지 않았습니다."},
		{"git config url.ssh://elsewhere.invalid/.insteadOf git@github.com:", "원격 연결을 바꾸는 항목"},
	} {
		h.hook(t, "post-commit", test.does+"\n")
		h.change(t, test.does)
		w := h.through(t, f.call(t, "POST", h.at+"/pull", pullDraft{Title: "코드 고치기", Base: "main", Commit: "fix: 코드", Follow: true}))
		refusedSaying(t, w, http.StatusConflict, test.says)
		change(`assert not g.oid("app", "refs/heads/work") and not g.oid("app", "refs/heads/other"), "it was pushed"`)
		lifecycleGit(t, "-C", f.repo, "checkout", "-q", "work")
	}
}

// What is on GitHub already needs no push, and so no answer about its hook.
func TestAPullRequestOfAPushedBranchAsksNothing(t *testing.T) {
	f := newPullsFixture(t)
	change := fixtureGitHub(t, f, "github.com")
	h := newRepositoryHooks(t, f)
	lifecycleGit(t, "-C", f.repo, "checkout", "-qb", "work")
	h.change(t, "one")
	lifecycleGit(t, "-C", f.repo, "commit", "-qam", "one")
	change(`g.git(sys.argv[3], "push", "-q", str(g.bare("app")), "work")`)
	h.hook(t, "pre-push", h.ran("push"))
	draft := pullDraft{Title: "코드 고치기", Base: "main"}
	for _, on := range []bool{false, true} {
		h.allow(t, on)
		draft.Follow = on
		w := f.call(t, "POST", h.at+"/pull", draft)
		if on {
			w = h.through(t, w)
		}
		made := decoded[pullUpdate](t, w, 200)
		if made.Pulls[0].Pull == nil || made.Pulls[0].Pull.Number != 1 || len(h.count(t)) != 0 {
			t.Fatalf("%v: %+v %q", on, made, h.count(t))
		}
	}
	if got := fixtureGitOutput(t, f.repo, "rev-parse", "--abbrev-ref", "work@{upstream}"); got != "origin/work" {
		t.Errorf("where the branch goes is not noted: %s", got)
	}
	h.allow(t, false)
	h.change(t, "two")
	lifecycleGit(t, "-C", f.repo, "commit", "-qam", "two")
	refusedAs(t, f.call(t, "POST", h.at+"/pull", draft), codePushHook, "건너뛰고 푸시할지")
}

// An update does not begin while hooks run. One that looks meanwhile is waited
// for, and after one that holds ez-code nothing more is written.
func TestAnUpdateAndAPullRequestWithHooks(t *testing.T) {
	f := newPullsFixture(t)
	fixtureGitHub(t, f, "github.com")
	h := newRepositoryHooks(t, f)
	h.allow(t, true)
	h.hook(t, "pre-push", h.waits())
	lifecycleGit(t, "-C", f.repo, "checkout", "-qb", "work")
	h.change(t, "one")
	draft := pullDraft{Title: "코드 고치기", Base: "main", Commit: "fix: 코드", Follow: true}

	first := f.call(t, "POST", h.at+"/pull", draft)
	writtenPID(t, filepath.Join(h.marks, "pid"))
	if blockers := readinessBlockers(t, f.s); !slices.Contains(blockers, "명령 실행 중 · PR을 만드는 커밋과 푸시의 Git Hook") {
		t.Errorf("an update may begin: %q", blockers)
	}
	f.s.hooks.admission = 300 * time.Millisecond
	f.gate.gate.Lock()
	f.gate.holder = strings.Repeat("ab", 32)
	f.gate.gate.Unlock()
	h.goOn(t)
	w := h.through(t, first)
	if refusedSaying(t, w, http.StatusServiceUnavailable, "푸시했습니다. 앱을 업데이트하고 있어 PR은 만들지 못했습니다."); w.Header().Get(errorCodeHeader) != codeUpdateHeld {
		t.Error(w.Header())
	}
	if project := f.s.projects["home"]; project.githubConnected("ez-code-fixture/app") {
		t.Error("it was written down during the update")
	}

	// The update is over, and another one only looks.
	f.gate.gate.Lock()
	f.gate.holder = ""
	f.s.hooks.admission = time.Minute
	draft.Commit = ""
	h.change(t, "two")
	lifecycleGit(t, "-C", f.repo, "commit", "-qam", "two")
	second := f.call(t, "POST", h.at+"/pull", draft)
	f.until(t, "push", func() bool {
		return !slices.ContainsFunc(f.s.hooks.runs, (*hookRun).working)
	})
	if w := f.call(t, "GET", h.at+"/git/hooks", nil); decoded[gitHookView](t, w, 200).Run.Step != "github" {
		t.Error(w.Body)
	}
	if blockers := readinessBlockers(t, f.s); !slices.Contains(blockers, "명령 실행 중 · PR을 만드는 커밋과 푸시의 Git Hook") {
		t.Errorf("an update may begin before the pull request is written down: %q", blockers)
	}
	if w := f.call(t, "POST", h.at+"/git/stage-all", obj{"action": "stage"}); w.Code != http.StatusNoContent {
		t.Error("the working tree is held although Git is through", w.Code, w.Body)
	}
	f.gate.gate.Unlock()
	if made := decoded[pullUpdate](t, h.through(t, second), 200); made.Pulls[0].Pull == nil {
		t.Errorf("%+v", made)
	}
	if blockers := readinessBlockers(t, f.s); slices.ContainsFunc(blockers, func(s string) bool { return strings.Contains(s, "Git Hook") }) {
		t.Errorf("%q", blockers)
	}
}

// A Workspace that is taken off while its hooks run gets no pull request.
func TestAPullRequestOfAWorkspaceThatLeft(t *testing.T) {
	f := newPullsFixture(t)
	change := fixtureGitHub(t, f, "github.com")
	h := newRepositoryHooks(t, f)
	h.allow(t, true)
	h.hook(t, "pre-push", h.waits())
	lifecycleGit(t, "-C", f.repo, "checkout", "-qb", "work")
	h.change(t, "one")
	f.call(t, "POST", h.at+"/pull", pullDraft{Title: "코드 고치기", Base: "main", Commit: "fix: 코드", Follow: true})
	writtenPID(t, filepath.Join(h.marks, "pid"))
	run := f.s.hooks.runs[0]
	lock := f.s.projectLock("home")
	lock.Lock()
	h.goOn(t)
	<-run.left
	f.s.mu.Lock()
	delete(f.s.projects, "home")
	f.s.mu.Unlock()
	lock.Unlock()
	<-run.done
	refusedSaying(t, run.answer, http.StatusConflict, "등록이 해제되어 PR은 만들지 않았습니다.")
	change(`assert g.oid("app", "refs/heads/work"), "it was not pushed"`)
}

// Unregistering shows the hooks that run and ends them. Nothing may come of
// the commit afterwards.
func TestARemovalEndsHooks(t *testing.T) {
	f := newRemovalFixture(t)
	h := newRepositoryHooks(t, f.commandsFixture)
	h.allow(t, true)
	h.hook(t, "pre-commit", h.waits())
	h.change(t, "one")
	lifecycleGit(t, "-C", f.repo, "add", "code.txt")
	base := fixtureGitOutput(t, f.repo, "rev-parse", "HEAD")
	run := decoded[hookAnswer](t, f.call(t, "POST", h.at+"/git/commit", obj{"message": "one", "follow": true}), http.StatusAccepted).Run
	pid := writtenPID(t, filepath.Join(h.marks, "pid"))

	if !f.s.managedTrees.workspaceBusy("home", h.workspace) || f.s.managedTrees.workspaceBusy("home", f.linked.ID) {
		t.Error("the Workspace counts as free, or another one as busy")
	}
	seen := f.look(t, "")
	if want := (removalClear{ID: "run:" + run.ID, Kind: "run", Title: "커밋의 Git Hook", Workspace: h.workspace}); len(seen.Blocks) != 0 || !slices.Equal(seen.Clears, []removalClear{want}) {
		t.Fatalf("%+v", seen)
	}
	if only := f.look(t, f.linked.ID); len(only.Clears) != 0 {
		t.Errorf("%+v", only)
	}
	refusedAs(t, f.confirm(t, "", projectRemoval{}), codeRemovalChanged, "그사이 달라진 것이 있어")
	if processGone(pid) {
		t.Fatal("it was ended before the user had seen it")
	}
	if w := f.confirm(t, "", seen); w.Code != http.StatusNoContent {
		t.Fatal(w.Code, w.Body)
	}
	if !processGone(pid) {
		t.Error("the hook goes on")
	}
	if got := fixtureGitOutput(t, f.repo, "rev-parse", "HEAD"); got != base {
		t.Error("it committed all the same")
	}
	if _, err := os.Stat(filepath.Join(f.repo, ".git", "index.lock")); !os.IsNotExist(err) {
		t.Error("the repository stays locked", err)
	}
}

// A restore puts files back, which a commit that runs hooks counts on.
func TestARestoreWaitsForHooks(t *testing.T) {
	f := newGitHookFixture(t)
	f.state.checkpointRoutes(f.mux)
	f.state.mu.Lock()
	f.state.sessions["native~ses_a"] = Session{Key: "native~ses_a", Native: "ses_a", Provider: "native", Project: "project-0", Workspace: "ws-0", Status: "idle"}
	f.state.mu.Unlock()
	f.hook(t, "pre-commit", f.waits("restore"))
	f.stage(t, "two\n")
	run := f.begins(t, "commit", obj{"message": "two"}, "restore")
	refusedAs(t, f.call("POST", "/api/sessions/native~ses_a/checkpoints/one/restore", "{}"), codeGitBusy, "먼저 중지하세요")
	f.goOn(t)
	decoded[hookAnswer](t, f.through(t, run.ID), http.StatusOK)
}
