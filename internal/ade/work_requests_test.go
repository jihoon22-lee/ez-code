package ade

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"ez-code/internal/tasks"
)

func TestRepeatedWorkCreation(t *testing.T) {
	f := newAssignFixture(t)
	for i, kind := range []string{"tasks", "notes"} {
		path := "/api/projects/home/" + kind
		request := managedRequestID(i + 1)
		create := func(title string) *httptest.ResponseRecorder {
			return f.call(t, "POST", path, obj{"title": title, "requestId": request})
		}
		first := decoded[obj](t, create("같은 글"), http.StatusOK)
		id := str(first["id"])
		if id == "" {
			t.Fatal("no ID")
		}
		same := decoded[obj](t, create("같은 글"), http.StatusOK)
		if same["id"] != id {
			t.Fatalf("created %s twice", kind)
		}
		if got := create("다른 글"); got.Code != http.StatusConflict {
			t.Fatalf("changed input %d", got.Code)
		}
		// A deliberate second creation has an ID of its own.
		another := decoded[obj](t, f.call(t, "POST", path, obj{"title": "같은 글", "requestId": managedRequestID(40 + i)}), 200)
		if another["id"] == id {
			t.Fatal("different requests collapsed")
		}
		if w := f.call(t, "DELETE", path+"/"+id, nil); w.Code != 204 {
			t.Fatal(w.Code)
		}
		if got := create("같은 글"); got.Code != http.StatusNotFound {
			t.Fatalf("recreated a deleted item: %d", got.Code)
		}
		if w := f.call(t, "POST", path, obj{"title": "작업", "requestId": "x"}); w.Code != 400 {
			t.Fatalf("invalid ID %d", w.Code)
		}
		decoded[obj](t, f.call(t, "POST", path, obj{"title": "작업"}), 200)
	}
}

func TestOneWorkCreationUnderContention(t *testing.T) {
	f := newAssignFixture(t)
	const count = 100
	const path = "/api/projects/home/tasks"
	answers := make(chan *httptest.ResponseRecorder, count)
	for range count {
		go func() { answers <- f.call(t, "POST", path, obj{"title": "작업", "requestId": managedRequestID(1)}) }()
	}
	var id string
	for range count {
		got := decoded[tasks.Task](t, <-answers, 200)
		if id == "" {
			id = got.ID
		}
		if got.ID != id || got.Number != 1 || len(got.History) != 1 {
			t.Fatal("duplicate", got.ID, got.Number, len(got.History))
		}
	}
	if n := f.task(t, tasks.Draft{Title: "다음"}).Number; n != 2 {
		t.Errorf("next task #%d", n)
	}
}

func (f *reviewFixture) fillLinks(t *testing.T, count int) {
	t.Helper()
	for i := len(f.read(t, f.task).Links); i < count; i++ {
		w := f.call(t, "POST", "/api/projects/home/tasks/"+f.task.ID+"/links", obj{"kind": "issue", "target": fmt.Sprintf("fixture/repo#%d", i+1)})
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
}

func TestWorkLinkLimitDoesNotStartAnything(t *testing.T) {
	f := newReviewFixture(t)
	f.changes(t)
	f.fillLinks(t, 50)
	queued := len(f.queueRows(t))
	for range 2 {
		if status, _ := f.ask(t, managedRequestID(2)); status != 409 {
			t.Errorf("review %d", status)
		}
		refusedSaying(t, f.call(t, "POST", "/api/sessions/"+f.chat.Key+"/handoff", obj{"requestId": managedRequestID(3)}), 409, "50개")
		refusedSaying(t, f.assign(t, f.task, newSession(managedRequestID(4), nil)), 409, "50개")
	}
	if got := len(f.queueRows(t)); got != queued || len(f.opened()) != 0 {
		t.Errorf("started %d, queue %d -> %d", len(f.opened()), queued, got)
	}
	for _, table := range []string{"task_reviews", "notes"} {
		var n int
		if err := f.db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s count %d: %v", table, n, err)
		}
	}
}

func TestWorkQueueFailureDoesNotLeaveLinks(t *testing.T) {
	f := newReviewFixture(t)
	f.changes(t)
	if _, err := f.db.Exec("CREATE TRIGGER no_queue BEFORE INSERT ON prompt_queue BEGIN SELECT RAISE(ABORT,'no queue'); END"); err != nil {
		t.Fatal(err)
	}
	if code, _ := f.ask(t, managedRequestID(2)); code != 503 {
		t.Errorf("review %d", code)
	}
	if w := f.call(t, "POST", "/api/sessions/"+f.chat.Key+"/handoff", obj{"requestId": managedRequestID(3)}); w.Code != 503 {
		t.Errorf("handoff %d", w.Code)
	}
	if got := f.read(t, f.task); len(got.Links) != 1 {
		t.Errorf("links %v", got.Links)
	}
	for _, table := range []string{"task_reviews", "notes"} {
		var n int
		if err := f.db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s count %d: %v", table, n, err)
		}
	}
	if deleted := f.deletedSessions(); len(deleted) != 1 {
		t.Errorf("discarded %v", deleted)
	}
}

func TestReviewRetryAfterRestart(t *testing.T) {
	f := newReviewFixture(t)
	f.changes(t)
	f.fillLinks(t, 49)
	req := managedRequestID(2)
	key := f.opens(t, req)
	f.s.tasks.assigned = nil
	if got := f.opens(t, req); got != key || len(f.opened()) != 1 {
		t.Errorf("second review: %s", got)
	}
	if w := f.assign(t, f.task, obj{"requestId": req, "session": f.chat.Key}); w.Code != 409 {
		t.Errorf("same ID for different action: %d", w.Code)
	}
}

func TestAssignmentIsBoundToTheRequest(t *testing.T) {
	f := newAssignFixture(t)
	first, second := f.task(t, tasks.Draft{Title: "하나"}), f.task(t, tasks.Draft{Title: "둘"})
	in := obj{"requestId": managedRequestID(1), "session": f.chat.Key}
	decoded[assignedTask](t, f.assign(t, first, in), 200)
	for range 2 {
		if w := f.assign(t, second, in); w.Code != 409 {
			t.Errorf("same ID, other task: %d", w.Code)
		}
		if w := f.assign(t, first, obj{"requestId": in["requestId"], "session": f.chat.Key, "text": "extra"}); w.Code != 409 {
			t.Errorf("same ID, other text: %d", w.Code)
		}
		f.s.tasks.assigned = nil
	}
}

func TestOpeningRecoveryOnlyDiscardsOwnedUnusedSessions(t *testing.T) {
	f := newAssignFixture(t)
	service := f.s.tasks
	var opened []Session
	for i := range 5 {
		key, _, err := f.s.createSessionInStore(t.Context(), nil, sessionRequest{Provider: "native", Agent: "build", Model: "demo/demo", Project: "home", Title: fmt.Sprintf("작업 %d", i)})
		if err != nil {
			t.Fatal(err)
		}
		row := f.s.sessions[key]
		opened = append(opened, row)
		if err := service.markOpening(t.Context(), row, workRequest{id: managedRequestID(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if service.recoverOpenings(t.Context()) || len(f.deletedSessions()) != 0 {
		t.Fatal("live request")
	}
	if _, err := f.db.Exec("UPDATE work_openings SET generation='earlier'"); err != nil {
		t.Fatal(err)
	}
	// Only the first session is eligible. The next three have acquired
	// a draft, a message, and a task. The last has since been renamed.
	if _, err := f.db.Exec("INSERT INTO shared_values(kind,session,value,revision,updated) VALUES('draft',?,'unsent',1,1)", opened[1].storedKey()); err != nil {
		t.Fatal(err)
	}
	f.native.mu.Lock()
	f.native.stored["first"] = obj{"sessionID": opened[2].Native, "text": "user"}
	f.native.mu.Unlock()
	f.task(t, tasks.Draft{Title: "남길 작업", Links: []tasks.Link{{Kind: tasks.LinkSession, Target: opened[3].Key}}})
	renamed := opened[4]
	renamed.Title = "사용자 제목"
	f.s.sessions[renamed.Key] = renamed
	for i := range 2 {
		if pending := service.recoverOpenings(t.Context()); pending != (i == 0) {
			t.Fatalf("pass %d pending %v", i, pending)
		}
		if removed := f.deletedSessions(); len(removed) != 1 || removed[0] != opened[0].Native {
			t.Fatalf("deleted %v", removed)
		}
	}
}

func TestWorkReceiptFailureRollsEverythingBack(t *testing.T) {
	f := newReviewFixture(t)
	f.changes(t)
	if _, err := f.db.Exec("CREATE TRIGGER no_receipt BEFORE INSERT ON work_requests BEGIN SELECT RAISE(ABORT,'disk full'); END"); err != nil {
		t.Fatal(err)
	}
	q := len(f.queueRows(t))
	if code, _ := f.ask(t, managedRequestID(2)); code != 503 {
		t.Errorf("review %d", code)
	}
	if w := f.assign(t, f.task, newSession(managedRequestID(3), nil)); w.Code != 503 {
		t.Errorf("assignment %d", w.Code)
	}
	if w := f.call(t, "POST", "/api/projects/home/tasks", obj{"title": "새 작업", "requestId": managedRequestID(4)}); w.Code != 503 {
		t.Errorf("task %d", w.Code)
	}
	if len(f.deletedSessions()) != 2 || len(f.queueRows(t)) != q || len(f.read(t, f.task).Links) != 1 {
		t.Errorf("partial state %d %d", len(f.deletedSessions()), len(f.queueRows(t)))
	}
	for table, want := range map[string]int{"work_openings": 0, "task_reviews": 0, "tasks": 1, "work_requests": 1} {
		var n int
		if err := f.db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != want {
			t.Errorf("%s: got %d want %d (%v)", table, n, want, err)
		}
	}
}

func TestWorkSimultaneousAssignmentsKeepTheirResult(t *testing.T) {
	f := newAssignFixture(t)
	task := f.task(t, tasks.Draft{Title: "맡길 작업"})
	arrived, release := f.holdOpening()
	const count = 100
	answers := make(chan *httptest.ResponseRecorder, count)
	input := newSession(managedRequestID(1), nil)
	go func() { answers <- f.assign(t, task, input) }()
	<-arrived
	// A burst of other requests used to clear the whole map, including
	// the one that was still waiting for Native.
	for i := range 70 {
		if w := f.assign(t, task, obj{"requestId": managedRequestID(10 + i), "session": "not-here"}); w.Code != 400 {
			t.Errorf("status %d", w.Code)
		}
	}
	if w := f.assign(t, task, newSession(managedRequestID(1), obj{"text": "다른 글"})); w.Code != 409 {
		t.Errorf("in-flight conflict %d", w.Code)
	}
	for range count - 1 {
		go func() { answers <- f.assign(t, task, input) }()
	}
	release()
	for range count {
		if first := decoded[assignedTask](t, <-answers, 200); first.Session != "native~ses_new1" {
			t.Fatalf("%s", first.Session)
		}
	}
	if len(f.opened()) != 1 || len(f.queueRows(t)) != 1 || len(f.s.tasks.assigned) != 0 {
		t.Fatal("more than one assignment, or a leaked entry")
	}
	decoded[assignedTask](t, f.assign(t, task, obj{"requestId": managedRequestID(2), "session": f.chat.Key}), 200)
	if got := decoded[assignedTask](t, f.assign(t, task, input), 200); got.Session != "native~ses_new1" {
		t.Fatalf("got last instead of first assignment %s", got.Session)
	}
}

func TestReviewDoesNotQueueStaleCriteria(t *testing.T) {
	f := newReviewFixture(t)
	f.changes(t)
	arrived, release := f.holdOpening()
	result := make(chan int, 1)
	go func() { code, _ := f.ask(t, managedRequestID(2)); result <- code }()
	<-arrived
	current := f.read(t, f.task)
	w := f.call(t, "PATCH", "/api/projects/home/tasks/"+f.task.ID, obj{"revision": current.Revision, "title": "수정한 제목"})
	release()
	if code := <-result; code != 409 || w.Code != 200 || len(f.deletedSessions()) != 1 || len(f.queueRows(t)) != 0 {
		t.Errorf("review %d, change %d, discarded %d, queued %d", code, w.Code, len(f.deletedSessions()), len(f.queueRows(t)))
	}
}

func TestWorkAssignmentChecksExistingSessionStore(t *testing.T) {
	f := newAssignFixture(t)
	task := f.task(t, tasks.Draft{Title: "맡길 작업"})
	raw, err := json.Marshal(obj{"session": f.chat.Key, "requestId": managedRequestID(7)})
	if err != nil {
		t.Fatal(err)
	}
	assign := func(scope string) int {
		r := httptest.NewRequest("POST", "/api/projects/home/tasks/"+task.ID+"/assign", bytes.NewReader(raw))
		r.Header.Set("X-Ez-Session-Store", "v1:"+scope)
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, r)
		return w.Code
	}
	if got := assign("other"); got != 409 || len(f.queueRows(t)) != 0 {
		t.Fatalf("store change: status %d", got)
	}
	if got := assign(""); got != 200 {
		t.Fatal(got)
	}
	if got := assign("other"); got != 409 || len(f.queueRows(t)) != 1 {
		t.Fatalf("changed binding: status %d", got)
	}
}

func TestWorkDoesNotReuseUnrelatedLegacyPrompts(t *testing.T) {
	f := newCommandsFixture(t)
	task := f.task(t, tasks.Draft{Title: "기존 작업"})
	req := managedRequestID(9)
	f.insertFor(t, req, "waiting", f.chat.Key, f.chat.Project, f.chat.Workspace)
	if w := f.assign(t, task, newSession(req, nil)); w.Code != 409 {
		t.Errorf("assignment %d", w.Code)
	}
	path := "/api/sessions/" + f.chat.Key + "/handoff"
	if w := f.call(t, "POST", path, obj{"requestId": req}); w.Code != 409 {
		t.Errorf("handoff %d", w.Code)
	}
	var n int
	if err := f.db.QueryRow("SELECT count(*) FROM notes").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	id := managedRequestID(10)
	one := decoded[handoffAnswer](t, f.call(t, "POST", path, obj{"requestId": id}), 200)
	if _, err := f.db.Exec("DELETE FROM work_requests WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	again := decoded[handoffAnswer](t, f.call(t, "POST", path, obj{"requestId": id}), 200)
	if one.Note.ID != again.Note.ID || len(f.queueRows(t)) != 2 || len(f.opened()) != 0 {
		t.Fatal("a legacy handoff was duplicated")
	}
}
