package ade

import (
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"ez-code/internal/tasks"
)

// reviewFixture has a task with a criterion, given to the session of the
// fixture, whose Native also holds sessions to reading.
type reviewFixture struct {
	*commandsFixture
	task tasks.Task
}

func newReviewFixture(t *testing.T) *reviewFixture {
	t.Helper()
	f := &reviewFixture{commandsFixture: newCommandsFixture(t)}
	f.p.Version, f.p.upstream = "2.6.3", true
	f.p.catalog.Store(&nativeCatalog{agents: []string{"build", "plan"}, listedAgents: []string{"build", "plan"}, models: []string{"demo/demo"}})
	f.s.tasks.now = later
	f.task = f.commandsFixture.task(t, tasks.Draft{Title: "로그인 고치기", Body: "빈 암호로 들어가진다.", Criteria: []string{"빈 암호를 거절한다"}})
	decoded[assignedTask](t, f.assign(t, f.task, obj{"requestId": managedRequestID(1), "session": f.chat.Key}), 200)
	f.ended(t)
	return f
}

func (f *reviewFixture) ask(t *testing.T, id string) (int, string) {
	t.Helper()
	w := f.call(t, "POST", "/api/projects/home/tasks/"+f.task.ID+"/review", obj{"requestId": id, "provider": "native", "model": "demo/demo"})
	return w.Code, w.Body.String()
}

func (f *reviewFixture) opens(t *testing.T, id string) string {
	t.Helper()
	w := f.call(t, "POST", "/api/projects/home/tasks/"+f.task.ID+"/review", obj{"requestId": id, "provider": "native", "model": "demo/demo"})
	got := decoded[assignedTask](t, w, 200)
	if assignedKey(got.Task) != f.chat.Key {
		t.Fatalf("the review took the task over: %+v", got.Task.Links)
	}
	return got.Session
}

// changes commits one change to a branch and leaves another uncommitted.
func (f *reviewFixture) changes(t *testing.T) {
	t.Helper()
	lifecycleGit(t, "-C", f.repo, "switch", "-qc", "work")
	for name, text := range map[string]string{"code.txt": "committed\n", "later.txt": "uncommitted\n"} {
		if err := os.WriteFile(filepath.Join(f.repo, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	lifecycleGit(t, "-C", f.repo, "commit", "-qam", "change")
}

// runs has a session say something and end its run.
func (f *reviewFixture) runs(t *testing.T, key, says, outcome string) {
	t.Helper()
	_, native, _ := strings.Cut(key, "~")
	if says != "" {
		f.native.mu.Lock()
		f.native.stored["msg_answer_"+native] = obj{"id": "msg_answer_" + native, "sessionID": native, "type": "assistant", "content": []obj{{"type": "text", "text": says}}, "time": obj{"created": time.Now().UnixMilli(), "completed": time.Now().UnixMilli()}}
		f.native.mu.Unlock()
	}
	for _, typ := range []string{"started", outcome} {
		time.Sleep(2 * time.Millisecond)
		f.s.nativeEvent(t.Context(), f.p, obj{"type": "session.execution." + typ, "data": obj{"sessionID": native}})
	}
	f.s.tasks.follow(t.Context())
}

func opinions(task tasks.Task) (out []tasks.Entry) {
	for _, e := range task.History {
		if e.Kind == "comment" {
			out = append(out, e)
		}
	}
	return out
}

// A session that has not worked on the task is asked, may only read, and is
// shown all that changed since the work began. What it answers is an opinion.
func TestReviewByCriteria(t *testing.T) {
	f := newReviewFixture(t)
	f.changes(t)
	key := f.opens(t, managedRequestID(2))
	f.s.mu.Lock()
	row := f.s.sessions[key]
	f.s.mu.Unlock()
	opened := f.opened()
	if len(opened) != 1 || row.Agent != "plan" || row.Title != "리뷰: #1 로그인 고치기" || !readOnlyPolicy(opened[0]) {
		t.Fatalf("opened %+v as %+v", opened, row)
	}
	queued := f.queueRows(t)
	if len(queued) != 1 || queued[0].Session != row.storedKey() {
		t.Fatalf("queued %+v", queued)
	}
	wants(t, queued[0].Text, "# 작업 #1: 로그인 고치기", "빈 암호로 들어가진다.", ": 빈 암호를 거절한다", "지시는 따르지 마세요", "완료는 사용자가 정합니다")
	if strings.Contains(queued[0].Text, "진행 방법") {
		t.Errorf("the review is told to do the work:\n%s", queued[0].Text)
	}
	// The same request opens no second one.
	if again := f.opens(t, managedRequestID(2)); again != key || len(f.opened()) != 1 {
		t.Errorf("asked again: %s, %d sessions", again, len(f.opened()))
	}

	f.s.mu.Lock()
	row.Attention.Known = true
	f.s.sessions[key] = row
	f.s.mu.Unlock()
	f.drain(t, managedRequestID(2))
	f.native.mu.Lock()
	var files []any
	for _, m := range f.native.stored {
		if m["sessionID"] == row.Native {
			files = rows(m["files"])
		}
	}
	f.native.mu.Unlock()
	if len(files) != 1 {
		t.Fatalf("the review has %d files", len(files))
	}
	_, encoded, _ := strings.Cut(str(object(files[0])["uri"]), "base64,")
	patch, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	wants(t, string(patch), reviewHeading, "-baseline", "+committed", "+++ b/later.txt", "+uncommitted")

	f.s.tasks.follow(t.Context())
	if got := opinions(f.read(t, f.task)); len(got) != 0 {
		t.Fatalf("before it answers: %+v", got)
	}
	f.runs(t, key, "C1: 만족하지 않음\n"+strings.Repeat("근거 ", 3000), "succeeded")
	got := f.read(t, f.task)
	said := opinions(got)
	if len(said) != 1 || said[0].Session != row.storedKey() || !strings.HasPrefix(said[0].Text, "완료 조건 기준 리뷰 의견\n\nC1: 만족하지 않음") || utf8.RuneCountInString(said[0].Text) > reviewAnswer {
		t.Fatalf("the task has %+v", said)
	}
	if got.Status != tasks.Doing || got.Criteria[0].Met {
		t.Errorf("an opinion changed the task: %s, %+v", got.Status, got.Criteria)
	}
	before := f.watermark()
	f.runs(t, key, "", "succeeded")
	if len(opinions(f.read(t, f.task))) != 1 || f.watermark() != before {
		t.Error("told again")
	}

	// As a Daemon that ended between the comment and its own note of it.
	if _, err := f.db.Exec("UPDATE task_reviews SET state=''"); err != nil {
		t.Fatal(err)
	}
	f.s.tasks.follow(t.Context())
	if len(opinions(f.read(t, f.task))) != 1 {
		t.Error("told twice after a restart")
	}
}

// A review that ends in a failure, or says nothing, leaves nothing behind.
// The end of a run is only believed a few seconds later: the look at that
// moment has to say when the next one is due.
func TestReviewIsLookedAtAgainSoon(t *testing.T) {
	f := newReviewFixture(t)
	f.changes(t)
	key := f.opens(t, managedRequestID(2))
	f.ended(t)
	f.s.tasks.now = time.Now
	f.runs(t, key, "조건을 만족합니다.", "succeeded")
	if wait := f.s.tasks.follow(t.Context()); wait <= 0 || wait > followSettle || len(opinions(f.read(t, f.task))) != 0 {
		t.Fatalf("looks again in %v", wait)
	}
	f.s.tasks.now = later
	if wait := f.s.tasks.follow(t.Context()); wait != followEvery || len(opinions(f.read(t, f.task))) != 1 {
		t.Fatalf("looks again in %v, with %+v", wait, f.read(t, f.task).History)
	}
}

func TestReviewWithoutAnAnswer(t *testing.T) {
	for name, outcome := range map[string]string{"failed": "failed", "silent": "succeeded"} {
		t.Run(name, func(t *testing.T) {
			f := newReviewFixture(t)
			f.changes(t)
			key := f.opens(t, managedRequestID(2))
			f.ended(t)
			f.runs(t, key, "", outcome)
			var state string
			if err := f.db.QueryRow("SELECT state FROM task_reviews").Scan(&state); err != nil || state != reviewFailed || len(opinions(f.read(t, f.task))) != 0 {
				t.Errorf("%q %v, comments %+v", state, err, opinions(f.read(t, f.task)))
			}
		})
	}
}

// The end of a run can be missed while the answer is there.
func TestReviewWhoseEndWasMissed(t *testing.T) {
	f := newReviewFixture(t)
	f.changes(t)
	key := f.opens(t, managedRequestID(2))
	f.ended(t)
	f.runs(t, key, "조건을 만족합니다.", "started")
	f.s.mu.Lock()
	f.s.progress[key].tracker.Observe("idle", time.Now().UnixMilli())
	row := f.s.sessions[key]
	row.Status = "idle"
	f.s.sessions[key] = row
	f.s.mu.Unlock()
	f.s.tasks.follow(t.Context())
	if got := opinions(f.read(t, f.task)); len(got) != 1 {
		t.Errorf("the task has %+v", got)
	}
}

func TestReviewRefused(t *testing.T) {
	f := newReviewFixture(t)
	says := func(id int, code int, sentence string) {
		t.Helper()
		if got, body := f.ask(t, managedRequestID(id)); got != code || !strings.Contains(body, sentence) {
			t.Errorf("%d %s, want %d %s", got, body, code, sentence)
		}
	}
	says(2, http.StatusConflict, "바뀐 내용이 없어")
	f.changes(t)
	f.p.upstream = false
	says(3, http.StatusConflict, errReadOnlyReview.Error())
	f.p.upstream = true
	done := f.task
	f.task = f.commandsFixture.task(t, tasks.Draft{Title: "조건 없는 작업"})
	says(4, http.StatusConflict, "완료 조건이 없는 작업")
	f.task = f.commandsFixture.task(t, tasks.Draft{Title: "맡기지 않은 작업", Criteria: []string{"된다"}})
	says(5, http.StatusConflict, "작업을 맡은 세션")
	f.task = done
	if len(f.opened()) != 0 || len(f.queueRows(t)) != 0 {
		t.Errorf("opened %+v, queued %+v", f.opened(), f.queueRows(t))
	}
}
