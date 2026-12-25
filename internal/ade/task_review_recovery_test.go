package ade

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"ez-code/internal/commands"
)

func TestReviewDraftKeepsCriteriaAndCheckResultsAfterLongBody(t *testing.T) {
	f := newReviewFixture(t)
	task := f.task
	task.Body = strings.Repeat("글", reviewBody) + "tail"
	text := reviewPrompt(task, workspaceFlow{Base: strings.Repeat("a", 40), Checks: []flowCheck{
		{Name: "문서", Run: &commands.Run{State: commands.Passed}, Stale: true},
		{Name: "단위 시험", Run: &commands.Run{State: commands.Failed, Exit: 2}},
	}})
	if !utf8.ValidString(text) || strings.Contains(text, "tail") || len(text) > reviewBody+2048 {
		t.Fatalf("truncated task body (%d bytes)", len(text))
	}
	wants(t, text, "본문이 길어", task.Criteria[0].Text, "문서: 통과, 그 뒤 파일이 바뀜", "단위 시험: 실패 (종료 코드 2)")
}

func TestReviewRequiresTheSourceAndAValidStoreBeforeOpening(t *testing.T) {
	f := newReviewFixture(t)
	path := "/api/projects/home/tasks/" + f.task.ID + "/review"
	id := managedRequestID(2)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"requestId":"`+id+`","provider":"native","model":"demo/demo"}`))
	req.Header.Set("X-Ez-Session-Store", "unsupported")
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("unrecognized owner returned %d", w.Code)
	}
	answer := f.call(t, "POST", path, obj{"requestId": id, "provider": "not-registered", "model": "demo/demo"})
	refusedSaying(t, answer, 400, "리뷰할 Provider")
	f.insertFor(t, id, "waiting", f.chat.Key, f.chat.Project, f.chat.Workspace)
	if code, body := f.ask(t, id); code != 409 || !strings.Contains(body, "이미 시작한 리뷰") {
		t.Fatalf("an older queue entry was not recognized: %d, %s", code, body)
	}
	if len(f.opened()) != 0 || len(f.queueRows(t)) != 1 {
		t.Fatal("review delivered after refusal")
	}
}

// A failed link, review record or prompt must leave the original assignment
// intact. Retrying the identical request must then create exactly one review.
func TestReviewWriteStagesCanBeRetried(t *testing.T) {
	for _, table := range []string{"task_links", "task_reviews", "prompt_queue"} {
		t.Run(table, func(t *testing.T) {
			f := newReviewFixture(t)
			f.changes(t)
			if _, err := f.db.Exec("CREATE TRIGGER refuse_stage BEFORE INSERT ON " + table + " BEGIN SELECT RAISE(ABORT,'write failure'); END"); err != nil {
				t.Fatal(err)
			}
			id := managedRequestID(2)
			if code, _ := f.ask(t, id); code != 503 {
				t.Fatalf("write failure returned %d", code)
			}
			got := f.read(t, f.task)
			if len(f.deletedSessions()) != 1 || len(got.Links) != 1 || assignedKey(got) != f.chat.Key || len(f.queueRows(t)) != 0 {
				t.Fatal("partial review or missing cleanup")
			}
			pending, err := f.s.tasks.openReviews(t.Context())
			if err != nil || len(pending) != 0 {
				t.Fatal(pending, err)
			}
			if _, err = f.db.Exec("DROP TRIGGER refuse_stage"); err != nil {
				t.Fatal(err)
			}
			key := f.opens(t, id)
			again := f.opens(t, id)
			pending, err = f.s.tasks.openReviews(t.Context())
			if err != nil || len(pending) != 1 || len(f.queueRows(t)) != 1 || key != again || pending[0].session != key {
				t.Fatal("retry must reach one queue and one delivery", err)
			}
		})
	}
}

func TestReviewEvidenceIsRecheckedBeforeDelivery(t *testing.T) {
	f := newReviewFixture(t)
	f.changes(t)
	f.p.catalog.Store(&nativeCatalog{agents: []string{"build"}, listedAgents: []string{"build"}, models: []string{"demo/demo"}})
	key := f.opens(t, managedRequestID(2))
	f.s.mu.Lock()
	row := f.s.sessions[key]
	f.s.mu.Unlock()
	if row.Agent != "build" {
		t.Fatalf("unsupported mode %q", row.Agent)
	}
	p := f.p.inWorkspace(row.Project, f.home.Workspaces[0])
	if err := os.WriteFile(filepath.Join(f.repo, "later.txt"), []byte(strings.Repeat("늘어난 내용\n", reviewBudget/4)), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := f.s.reviewEvidence(t.Context(), p, row)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(file.Data)
	if err != nil || !utf8.Valid(raw) || !strings.HasSuffix(string(raw), "[Diff truncated]\n") {
		t.Fatalf("review omitted its truncation (%d): %v", len(raw), err)
	}
	lifecycleGit(t, "-C", f.repo, "switch", "-q", "main")
	if err := os.Remove(filepath.Join(f.repo, "later.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.reviewEvidence(t.Context(), p, row); !errors.Is(err, errNoReviewChanges) {
		t.Fatalf("reverted work: %v", err)
	}
	if _, err := f.db.Exec("UPDATE task_reviews SET base=?", strings.Repeat("f", 40)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.reviewEvidence(t.Context(), p, row); err == nil || !strings.Contains(err.Error(), "기준 커밋") {
		t.Fatalf("absent base: %v", err)
	}
	p.upstream = false
	if _, err := f.s.reviewEvidence(t.Context(), p, row); !errors.Is(err, errReadOnlyReview) {
		t.Fatalf("review no longer read-only: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.s.reviewEvidence(ctx, p, row); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled lookup: %v", err)
	}
}

func TestReviewRetriesCommentAndDeliveryIndependently(t *testing.T) {
	for _, stage := range []string{"INSERT ON task_history", "UPDATE ON task_reviews"} {
		t.Run(stage, func(t *testing.T) {
			f := newReviewFixture(t)
			f.changes(t)
			key := f.opens(t, managedRequestID(2))
			f.ended(t)
			if _, err := f.db.Exec("CREATE TRIGGER block_result BEFORE " + stage + " BEGIN SELECT RAISE(ABORT,'write failure'); END"); err != nil {
				t.Fatal(err)
			}
			f.runs(t, key, "검토 결과", "succeeded")
			if _, err := f.s.tasks.reviewed(t.Context(), later().UnixMilli()); err == nil {
				t.Fatal("acknowledged a failed write")
			}
			if _, err := f.db.Exec("DROP TRIGGER block_result"); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if _, err := f.s.tasks.reviewed(t.Context(), later().UnixMilli()); err != nil {
					t.Fatal(err)
				}
			}
			pending, err := f.s.tasks.openReviews(t.Context())
			if err != nil || len(pending) != 0 || len(opinions(f.read(t, f.task))) != 1 {
				t.Fatalf("expected one delivered comment, pending=%d err=%v", len(pending), err)
			}
		})
	}
}
