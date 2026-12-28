package forge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// answering is a client whose gh prints answer and ends with exit. It records
// its arguments and its input in the returned folder.
func answering(t *testing.T, answer string, exit int) (Client, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "answer"), []byte(answer), 0o600); err != nil {
		t.Fatal(err)
	}
	return Client{Command: func(ctx context.Context, args ...string) (*exec.Cmd, error) {
		script := fmt.Sprintf(`printf '%%s\n' "$@" > args; cat > input; cat answer; exit %d`, exit)
		cmd := exec.CommandContext(ctx, "/bin/sh", append([]string{"-c", script, "gh"}, args...)...)
		cmd.Dir = dir
		return cmd, nil
	}}, dir
}

func recorded(t *testing.T, dir, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

const ok = "HTTP/2.0 200 OK\nX-Ratelimit-Remaining: 4900\r\n\r\n"

func TestReadPicksTheRightPull(t *testing.T) {
	node := func(number int, state, extra string) string {
		return fmt.Sprintf(`{"id":"PR_%d","number":%d,"title":"One\u202e\nline","url":"https://github.com/o/r/pull/%d","state":%q,"isDraft":false,
			"createdAt":"2026-12-24T01:00:00Z","updatedAt":"2026-12-24T02:00:00Z","headRefName":"work","headRefOid":"abc","baseRefName":"main","isCrossRepository":false,
			"mergeable":"MERGEABLE","mergeStateStatus":"BLOCKED","author":{"login":"a"}%s}`, number, number, number, state, extra)
	}
	checks := `,"reviewDecision":"REVIEW_REQUIRED","commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE","contexts":{"totalCount":103,"nodes":[
		{"__typename":"CheckRun","databaseId":77,"name":"test","status":"COMPLETED","conclusion":"TIMED_OUT","detailsUrl":"https://github.com/o/r/actions/runs/1/job/77","startedAt":"2026-12-24T01:00:00Z","completedAt":"2026-12-24T01:10:00Z","checkSuite":{"app":{"slug":"github-actions"},"workflowRun":{"workflow":{"name":"CI"}}}},
		{"__typename":"CheckRun","databaseId":78,"name":"deploy","status":"QUEUED","detailsUrl":"javascript:alert(1)","checkSuite":{"app":{"slug":"other"}}},
		{"__typename":"StatusContext","context":"cov","state":"PENDING","targetUrl":"https://example.com/x","description":"wait"}]}}}}]}`
	answer := ok + `{"data":{"rateLimit":{"cost":1},"repository":{"nameWithOwner":"o/r","viewerPermission":"WRITE","squashMergeAllowed":true,"mergeCommitAllowed":false,"rebaseMergeAllowed":true,"deleteBranchOnMerge":true,"defaultBranchRef":{"name":"main"},
		"b0":{"nodes":[` + strings.ReplaceAll(node(9, "OPEN", ""), `"isCrossRepository":false`, `"isCrossRepository":true`) + "," + node(8, "MERGED", `,"mergedAt":"2026-12-24T03:00:00Z","mergeCommit":{"oid":"def"}`) + "," + node(7, "OPEN", checks) + `]},
		"b1":{"nodes":[]}}},"errors":[{"type":"FORBIDDEN","message":"no access to checks"}]}`
	c, dir := answering(t, answer, 1) // gh fails for the errors beside the data
	repo, pulls, err := c.Read(t.Context(), "o/r", []string{"work", "other"})
	if err != nil {
		t.Fatal(err)
	}
	if !repo.Writes || !repo.Deletes || repo.Default != "main" || !slices.Equal(repo.Methods, []string{"squash", "rebase"}) {
		t.Errorf("%+v", repo)
	}
	p := pulls["work"]
	if len(pulls) != 1 || p.Number != 7 || p.Title != "One line" || p.State != "open" || p.Merge != "blocked" || p.Review != "required" || p.Checks != "failed" || p.More != 100 || p.ID != "PR_7" {
		t.Fatalf("%+v", pulls)
	}
	if len(p.Runs) != 3 || p.Runs[0] != (Check{Name: "test", Workflow: "CI", State: "failed", Job: 77, URL: "https://github.com/o/r/actions/runs/1/job/77", Started: 1798074000000, Ended: 1798074600000}) ||
		p.Runs[1].State != "waiting" || p.Runs[1].Job != 0 || p.Runs[1].URL != "" || p.Runs[2].State != "running" || p.Runs[2].Note != "wait" {
		t.Errorf("%+v", p.Runs)
	}
	if input := recorded(t, dir, "input"); !strings.Contains(input, `"b1":"other"`) || strings.Contains(recorded(t, dir, "args"), "other") {
		t.Errorf("sent %s", input)
	}
}

func TestProblems(t *testing.T) {
	reset := time.Now().Add(time.Hour).Unix()
	for name, test := range map[string]struct {
		answer string
		exit   int
		want   Problem
		text   string
	}{
		"signed out":      {"", 4, SignedOut, ""},
		"bad credentials": {"HTTP/2.0 401 Unauthorized\n\n{\"message\":\"Bad credentials\"}", 1, SignedOut, "Bad credentials"},
		"no network":      {"", 1, Unreachable, ""},
		"no JSON":         {ok + "<html>", 0, Unreachable, "the answer"},
		"GitHub is down":  {"HTTP/2.0 502 Bad Gateway\n\n<html>", 1, Unreachable, ""},
		"not there":       {"HTTP/2.0 404 Not Found\n\n{\"message\":\"Not Found\"}", 1, NotFound, "Not Found"},
		"limited":         {fmt.Sprintf("HTTP/2.0 403 Forbidden\nX-Ratelimit-Remaining: 0\r\nX-Ratelimit-Reset: %d\r\n\r\n{}", reset), 1, Limited, ""},
		"forbidden":       {"HTTP/2.0 403 Forbidden\nX-Ratelimit-Remaining: 12\n\n{\"message\":\"Resource not accessible\"}", 1, Refused, "Resource not accessible"},
		"there is one":    {"HTTP/2.0 422 Unprocessable Entity\n\n{\"message\":\"Validation Failed\",\"errors\":[{\"message\":\"A pull request already exists for o:work.\"}]}", 1, Refused, "Validation Failed: A pull request already exists for o:work."},
	} {
		c, _ := answering(t, test.answer, test.exit)
		_, err := c.Create(t.Context(), "o/r", Draft{Title: "t", Head: "work", Base: "main"})
		var e *Error
		if !errors.As(err, &e) || e.Problem != test.want || !strings.HasPrefix(e.Message, test.text) {
			t.Errorf("%s: %v", name, err)
		} else if test.want == Limited && e.Until.Unix() != reset {
			t.Errorf("until %v", e.Until)
		}
	}
	none := Client{Command: func(ctx context.Context, args ...string) (*exec.Cmd, error) {
		return exec.CommandContext(ctx, "ez-no-such-gh"), nil
	}}
	if _, _, err := none.Read(t.Context(), "o/r", nil); !Missing.Is(err) {
		t.Errorf("without gh: %v", err)
	}
	c, _ := answering(t, ok+`{"data":{"repository":null},"errors":[{"type":"NOT_FOUND","message":"no such"}]}`, 1)
	if _, _, err := c.Read(t.Context(), "o/r", nil); !NotFound.Is(err) {
		t.Errorf("no repository: %v", err)
	}
}

func TestChanges(t *testing.T) {
	c, dir := answering(t, "HTTP/2.0 201 Created\n\n{\"number\":12}", 0)
	if number, err := c.Create(t.Context(), "o/r", Draft{Title: "-t @me", Body: "b", Head: "work", Base: "main", Draft: true}); err != nil || number != 12 {
		t.Fatal(number, err)
	}
	if args, input := recorded(t, dir, "args"), recorded(t, dir, "input"); !strings.HasSuffix(args, "\n/repos/o/r/pulls\n") || !strings.Contains(input, `"title":"-t @me"`) || !strings.Contains(input, `"draft":true`) {
		t.Errorf("%s %s", args, input)
	}
	c, dir = answering(t, ok+`{"sha":"abc","merged":true}`, 0)
	if commit, err := c.Merge(t.Context(), "o/r", 12, Merge{Head: "def", Method: "squash"}); err != nil || commit != "abc" {
		t.Fatal(commit, err)
	}
	if input := recorded(t, dir, "input"); input != `{"sha":"def","merge_method":"squash"}` {
		t.Error(input)
	}
	c, dir = answering(t, "HTTP/2.0 204 No Content\n\n", 0)
	if err := c.DeleteBranch(t.Context(), "o/r", "fix/한 #1"); err != nil {
		t.Fatal(err)
	}
	if args := recorded(t, dir, "args"); !strings.HasSuffix(args, "/git/refs/heads/fix/%ED%95%9C%20%231\n") {
		t.Error(args)
	}
	c, _ = answering(t, "HTTP/2.0 422 Unprocessable Entity\n\n{\"message\":\"Reference does not exist\"}", 1)
	if err := c.DeleteBranch(t.Context(), "o/r", "gone"); err != nil {
		t.Error(err)
	}
}

func TestJobLog(t *testing.T) {
	stamp := "2026-12-24T01:02:03.1234567Z "
	var log strings.Builder
	say := func(format string, args ...any) { fmt.Fprintf(&log, stamp+format+"\r\n", args...) }
	for i := range 3000 {
		say("setup %d", i)
	}
	say("\x1b[31mFAIL\x1b[0m queue_test.go:12: got 3, want 4")
	say("##[error]Process completed with exit code 1.")
	say("Post job cleanup.")
	c, dir := answering(t, ok+log.String(), 0)
	text, cut, err := c.JobLog(t.Context(), "o/r", 77, 1000)
	if err != nil || !cut || len(text) > 1000 || !strings.HasSuffix(text, "setup 2999\nFAIL queue_test.go:12: got 3, want 4\n##[error]Process completed with exit code 1.") {
		t.Fatalf("%v %v %q", err, cut, text)
	}
	if args := recorded(t, dir, "args"); !strings.HasSuffix(args, "\n/repos/o/r/actions/jobs/77/logs\n") {
		t.Error(args)
	}
	// The first error and the last lines both stay.
	log.Reset()
	say("##[error]first")
	for i := range 500 {
		say("later %d", i)
	}
	say("##[error]last")
	c, _ = answering(t, ok+log.String(), 0)
	if text, _, err = c.JobLog(t.Context(), "o/r", 77, 600); err != nil || len(text) > 600 || !strings.HasPrefix(text, "##[error]first\n…\nlater") || !strings.HasSuffix(text, "\n##[error]last") {
		t.Errorf("%v %q", err, text)
	}
	c, _ = answering(t, ok+stamp+"only\n"+stamp+"this\n", 0)
	if text, cut, err = c.JobLog(t.Context(), "o/r", 77, 600); err != nil || cut || text != "only\nthis" {
		t.Errorf("%v %v %q", err, cut, text)
	}
}
