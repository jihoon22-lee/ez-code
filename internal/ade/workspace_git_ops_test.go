package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitOpsTestRoutes serves the Git routes for one registered workspace, ws-0.
func gitOpsTestRoutes(t *testing.T, dir string) *http.ServeMux {
	t.Helper()
	state := newState()
	state.projects["project-0"] = Project{ID: "project-0", Directory: dir, Workspaces: []Workspace{{ID: "ws-0", Directory: dir, Host: "local"}}}
	mux := http.NewServeMux()
	state.gitRoutes(mux)
	return mux
}

func gitOpsPost(t *testing.T, mux *http.ServeMux, route string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/workspaces/ws-0/git/"+route, strings.NewReader(string(raw))))
	return w
}

func fixtureGitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("/usr/bin/git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "LANG=C"}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("Git fixture %v failed: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func checkoutFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	fixtureGit(t, dir, "init", "-q", "-b", "main", "--template=")
	fixtureGit(t, dir, "config", "user.name", "Test")
	fixtureGit(t, dir, "config", "user.email", "test@example.invalid")
	makeGitFile(t, dir, "calc.py", "print(1)\n")
	fixtureGit(t, dir, "add", "calc.py")
	fixtureGit(t, dir, "commit", "-qm", "base")
	fixtureGit(t, dir, "branch", "feature/next")
	fixtureGit(t, dir, "tag", "v1")
	return dir
}

// `git checkout <name>` restores a path when no branch has that name. The
// branch switch must never do that to an uncommitted edit.
func TestBranchSwitchNeverTreatsANameAsAPath(t *testing.T) {
	dir := checkoutFixture(t)
	mux := gitOpsTestRoutes(t, dir)
	makeGitFile(t, dir, "calc.py", "print(2)  # uncommitted\n")
	edit := func() string {
		raw, err := os.ReadFile(filepath.Join(dir, "calc.py"))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	// A path, a tag and a full ref name are not local branches.
	for _, name := range []string{"calc.py", "v1", "missing", "refs/heads/main"} {
		w := gitOpsPost(t, mux, "checkout", obj{"branch": name, "create": false})
		if w.Code != http.StatusNotFound {
			t.Fatalf("switching to %q, which is not a local branch, returned %d: %s", name, w.Code, w.Body)
		}
		if !strings.Contains(w.Body.String(), "브랜치를 찾을 수 없습니다") {
			t.Fatalf("switching to %q must say the branch does not exist: %s", name, w.Body)
		}
		if got := edit(); got != "print(2)  # uncommitted\n" {
			t.Fatalf("switching to %q discarded the uncommitted edit: %q", name, got)
		}
		if head := fixtureGitOutput(t, dir, "symbolic-ref", "--short", "HEAD"); head != "main" {
			t.Fatalf("switching to %q moved HEAD to %s", name, head)
		}
	}

	// A listed local branch still switches and carries the edit along.
	if w := gitOpsPost(t, mux, "checkout", obj{"branch": "feature/next"}); w.Code != http.StatusOK {
		t.Fatalf("switching to a local branch returned %d: %s", w.Code, w.Body)
	}
	if head := fixtureGitOutput(t, dir, "symbolic-ref", "--short", "HEAD"); head != "feature/next" {
		t.Fatalf("HEAD is on %s", head)
	}
	if got := edit(); got != "print(2)  # uncommitted\n" {
		t.Fatalf("the branch switch lost the edit: %q", got)
	}

	// A branch that shares its name with a file is a branch.
	if w := gitOpsPost(t, mux, "checkout", obj{"branch": "calc.py", "create": true}); w.Code != http.StatusOK {
		t.Fatalf("creating a branch named like a file returned %d: %s", w.Code, w.Body)
	}
	if w := gitOpsPost(t, mux, "checkout", obj{"branch": "main"}); w.Code != http.StatusOK {
		t.Fatalf("switching back returned %d: %s", w.Code, w.Body)
	}
	if w := gitOpsPost(t, mux, "checkout", obj{"branch": "calc.py"}); w.Code != http.StatusOK {
		t.Fatalf("switching to a branch named like a file returned %d: %s", w.Code, w.Body)
	}
	if head := fixtureGitOutput(t, dir, "symbolic-ref", "--short", "HEAD"); head != "calc.py" {
		t.Fatalf("HEAD is on %s", head)
	}
	if got := edit(); got != "print(2)  # uncommitted\n" {
		t.Fatalf("switching to a branch named like a file discarded the edit: %q", got)
	}

	// Creating a branch that already exists is refused, not a switch.
	if w := gitOpsPost(t, mux, "checkout", obj{"branch": "main", "create": true}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "이미 있는 브랜치") {
		t.Fatalf("creating an existing branch returned %d: %s", w.Code, w.Body)
	}
	if head := fixtureGitOutput(t, dir, "symbolic-ref", "--short", "HEAD"); head != "calc.py" {
		t.Fatalf("a refused create moved HEAD to %s", head)
	}
}

// Every name the Git panel lists comes from refs/heads, so the switch needs
// no remote-tracking guess: a remote-only name is not offered and not found.
func TestBranchSwitchAcceptsExactlyTheListedBranches(t *testing.T) {
	dir := checkoutFixture(t)
	fixtureGit(t, dir, "update-ref", "refs/remotes/origin/remote-only", "HEAD")
	mux := gitOpsTestRoutes(t, dir)
	listed := gitFixtureWorkspace(t, dir).branches(t.Context())
	if len(listed) != 2 {
		t.Fatalf("listed branches: %v", listed)
	}
	for _, name := range listed {
		if w := gitOpsPost(t, mux, "checkout", obj{"branch": name}); w.Code != http.StatusOK {
			t.Fatalf("switching to listed branch %q returned %d: %s", name, w.Code, w.Body)
		}
		if head := fixtureGitOutput(t, dir, "symbolic-ref", "--short", "HEAD"); head != name {
			t.Fatalf("HEAD is on %s, want %s", head, name)
		}
	}
	if w := gitOpsPost(t, mux, "checkout", obj{"branch": "remote-only"}); w.Code != http.StatusNotFound {
		t.Fatalf("a remote-only name returned %d: %s", w.Code, w.Body)
	}
	if out := fixtureGitOutput(t, dir, "for-each-ref", "--format=%(refname)", "refs/heads"); strings.Contains(out, "remote-only") {
		t.Fatalf("a branch was created for an unlisted name: %s", out)
	}
}

// The author lookup reads the user's global identity, so it runs Git outside
// the hardened wrapper. Reading configuration runs nothing it names.
func TestGitAuthorIdentityRunsNoRepositoryProgram(t *testing.T) {
	probes := t.TempDir()
	marker := filepath.Join(probes, "ran")
	dir := checkoutFixture(t)
	fixtureGit(t, dir, "config", "core.fsmonitor", writeProbe(t, probes, "fsmonitor", marker))
	fixtureGit(t, dir, "config", "core.hooksPath", probes)
	writeProbe(t, probes, "reference-transaction", marker)
	if name, email := gitAuthorIdentity(t.Context(), dir); name != "Test" || email != "test@example.invalid" {
		t.Fatalf("identity = %q <%s>", name, email)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the author lookup ran a program the repository's configuration names")
	}
}
