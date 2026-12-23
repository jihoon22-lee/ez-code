package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

const here, there = "/projects/here", "/projects/there"

var (
	user = Actor{Kind: User}
	bot  = Actor{Kind: Agent, Session: "codex~s1", Label: "로그인 고치기"}
	app  = Actor{Kind: App}
	ctx  = context.Background()
)

// dbFile is a new file for a database.
func dbFile(t testing.TB) string { return filepath.Join(t.TempDir(), "projects.sqlite") }

// openDB opens a file as ez-code opens its registry (sqliteDSN and
// configureSQLite in internal/ade), with several connections.
func openDB(t testing.TB, file string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+file+"?_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=5000&_foreign_keys=ON&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(8)
	if _, err := db.Exec(Schema); err != nil {
		t.Fatal(err)
	}
	return db
}

// clock goes on by a second with every look at it.
func clock() func() time.Time {
	var looks atomic.Int64
	start := time.Date(2026, 12, 24, 9, 0, 0, 0, time.Local)
	return func() time.Time { return start.Add(time.Duration(looks.Add(1)) * time.Second) }
}

// A testStore remembers what it told.
type testStore struct {
	*Store
	t    testing.TB
	file string
	told []string // the places that changed
}

func newStore(t testing.TB) *testStore {
	t.Helper()
	s := &testStore{t: t, file: dbFile(t)}
	s.Store = New(openDB(t, s.file), clock(), func(place string) { s.told = append(s.told, place) })
	return s
}

func must[T any](v T, err error) func(testing.TB) T {
	return func(t testing.TB) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func (s *testStore) create(by Actor, in Draft) Task {
	s.t.Helper()
	return must(s.Create(ctx, here, "ez-code", by, in))(s.t)
}

func (s *testStore) update(t Task, by Actor, in Change) Task {
	s.t.Helper()
	return must(s.Update(ctx, here, t.ID, by, 0, in))(s.t)
}

func (s *testStore) reload(t Task) Task {
	s.t.Helper()
	return must(s.Task(ctx, here, t.ID))(s.t)
}

// exec puts something into the file that would take too many calls.
func (s *testStore) exec(query string, args ...any) {
	s.t.Helper()
	if _, err := s.db.Exec(query, args...); err != nil {
		s.t.Fatal(err)
	}
}

// inStatus is a new task that has come to a status in the way it can.
func (s *testStore) inStatus(status string) Task {
	s.t.Helper()
	if status == Proposed {
		return s.create(bot, Draft{Title: "제안"})
	}
	return s.update(s.create(user, Draft{Title: "작업"}), user, Change{Status: &status})
}

// toldOf runs f and returns the places it told of a change.
func (s *testStore) toldOf(f func()) []string {
	before := len(s.told)
	f()
	return s.told[before:]
}

// unchanged runs f and fails when anything is stored or told.
func (s *testStore) unchanged(f func()) {
	s.t.Helper()
	before := s.dump()
	if told := s.toldOf(f); len(told) > 0 {
		s.t.Errorf("a change is told that is none: %v", told)
	}
	if after := s.dump(); after != before {
		s.t.Errorf("something is stored:\n%s\nbefore:\n%s", after, before)
	}
}

// dump is all that is stored.
func (s *testStore) dump() string {
	s.t.Helper()
	var out strings.Builder
	for _, table := range []string{"task_places", "tasks", "notes", "task_links", "task_history"} {
		rows, err := s.db.Query("SELECT * FROM " + table + " ORDER BY rowid")
		if err != nil {
			s.t.Fatal(err)
		}
		defer rows.Close()
		columns, _ := rows.Columns()
		for rows.Next() {
			values := make([]any, len(columns))
			into := make([]any, len(columns))
			for i := range values {
				into[i] = &values[i]
			}
			if err := rows.Scan(into...); err != nil {
				s.t.Fatal(err)
			}
			fmt.Fprintln(&out, table, values)
		}
		if err := rows.Err(); err != nil {
			s.t.Fatal(err)
		}
	}
	return out.String()
}

// refused checks a refusal and that both its texts have the right form.
func refused(t testing.TB, err error, kind, agent string) {
	t.Helper()
	var r *Refusal
	if !errors.As(err, &r) {
		t.Fatalf("not refused: %v", err)
	}
	if r.Kind != kind || r.Agent != agent {
		t.Errorf("refused as %s: %s\nwant %s: %s", r.Kind, r.Agent, kind, agent)
	}
	wellFormed(t, r)
}

// wellFormed checks that a person gets one polite Korean sentence, and a model
// what the way through OpenCode can carry.
func wellFormed(t testing.TB, r *Refusal) {
	t.Helper()
	if !strings.HasSuffix(r.Text, "니다.") || strings.Count(r.Text, ".") != 1 {
		t.Errorf("not one Korean sentence: %s", r.Text)
	}
	if len(r.Agent) > 240 || strings.ContainsFunc(r.Agent, func(c rune) bool { return c < ' ' || c > '~' }) || !strings.HasSuffix(r.Agent, ".") {
		t.Errorf("no line for a tool's failure (%d bytes): %s", len(r.Agent), r.Agent)
	}
	if r.Error() != r.Agent {
		t.Errorf("the model is told %q", r.Error())
	}
}

func ptr[T any](v T) *T { return &v }

func titles(rows []Row) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, r.Title)
	}
	return out
}

func equal(t testing.TB, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n%+v\nwant:\n%+v", what, got, want)
	}
}

func TestSchemaRunsOnEveryStart(t *testing.T) {
	s := newStore(t)
	s.create(user, Draft{Title: "남는 작업"})
	s.unchanged(func() {
		if _, err := s.db.Exec(Schema); err != nil {
			t.Fatal(err)
		}
	})
}

func TestAnotherStoreSeesEverything(t *testing.T) {
	s := newStore(t)
	task := s.create(user, Draft{Title: "작업", Body: "본문", Criteria: []string{"된다"}, Links: []Link{{Kind: "pr", Target: "owner/name#1"}}})
	s.update(task, bot, Change{Marks: []Mark{{ID: "c1", Met: true, Note: "시험이 통과했다"}}, Comment: "했다"})
	must(s.CreateNote(ctx, here, "ez-code", user, NoteDraft{Title: "메모", Body: "글"}))(t)
	want := must(s.Export(ctx, here))(t)
	got := must(New(openDB(t, s.file), clock(), nil).Export(ctx, here))(t)
	want.Exported, got.Exported = 0, 0
	equal(t, "export", got, want)
	if len(got.Tasks) != 1 || len(got.Notes) != 1 {
		t.Errorf("%d tasks and %d notes", len(got.Tasks), len(got.Notes))
	}
}

func TestPlacesAreApart(t *testing.T) {
	s := newStore(t)
	task := s.create(user, Draft{Title: "여기 작업", Links: []Link{{Kind: "pr", Target: "owner/name#1"}}})
	note := must(s.CreateNote(ctx, here, "ez-code", user, NoteDraft{Title: "여기 메모"}))(t)
	other := must(s.Create(ctx, there, "다른 프로젝트", user, Draft{Title: "저기 작업"}))(t)
	if other.Number != 1 {
		t.Errorf("the first task of a place has the number %d", other.Number)
	}
	for name, call := range map[string]func() error{
		"Task":    func() error { _, err := s.Task(ctx, there, task.ID); return err },
		"number":  func() error { _, err := s.Task(ctx, there, "2"); return err },
		"Update":  func() error { _, err := s.Update(ctx, there, task.ID, user, 0, Change{Title: ptr("x")}); return err },
		"Delete":  func() error { return s.Delete(ctx, there, task.ID, user) },
		"Comment": func() error { _, err := s.Comment(ctx, there, task.ID, user, "x"); return err },
		"Link": func() error {
			_, err := s.Link(ctx, there, task.ID, user, Link{Kind: "pr", Target: "owner/name#8"})
			return err
		},
		"Unlink": func() error { _, err := s.Unlink(ctx, there, task.ID, user, "pr", "owner/name#1"); return err },
		"Note":   func() error { _, err := s.Note(ctx, there, note.ID); return err },
		"UpdateNote": func() error {
			_, err := s.UpdateNote(ctx, there, note.ID, user, 0, NoteChange{Title: ptr("x")})
			return err
		},
		"DeleteNote":       func() error { return s.DeleteNote(ctx, there, note.ID, user) },
		"a note as a task": func() error { _, err := s.Task(ctx, here, note.ID); return err },
		"a task as a note": func() error { _, err := s.Note(ctx, here, task.ID); return err },
	} {
		s.unchanged(func() {
			if err := call(); !errors.Is(err, ErrNotFound) {
				t.Errorf("%s: %v", name, err)
			}
		})
	}
	s.unchanged(func() {
		_, err := s.Update(ctx, there, other.ID, user, 0, Change{Move: &Move{Before: task.ID}})
		refused(t, err, Invalid, "Read the tasks again: the one to put this in front of is not there any more.")
	})
	list := must(s.List(ctx, there))(t)
	equal(t, "tasks there", titles(list.Tasks), []string{"저기 작업"})
	if len(list.Notes) != 0 {
		t.Errorf("notes there: %+v", list.Notes)
	}
	if hits := must(s.Search(ctx, []string{there}, "여기", 0))(t); len(hits) != 0 {
		t.Errorf("found there: %+v", hits)
	}
	if a := must(s.Export(ctx, there))(t); a.Name != "다른 프로젝트" || len(a.Tasks) != 1 || len(a.Notes) != 0 {
		t.Errorf("exported there: %+v", a)
	}
}

func TestAPlaceWithoutAName(t *testing.T) {
	s := newStore(t)
	s.unchanged(func() {
		if _, err := s.Create(ctx, "", "", user, Draft{Title: "작업"}); err == nil {
			t.Error("a task is created nowhere")
		}
		if _, err := s.CreateNote(ctx, "", "", user, NoteDraft{Title: "메모"}); err == nil {
			t.Error("a note is created nowhere")
		}
	})
}

// The web loops over every list.
func TestNoListIsNull(t *testing.T) {
	s := newStore(t)
	task := s.create(user, Draft{Title: "작업"})
	note := must(s.CreateNote(ctx, here, "ez-code", user, NoteDraft{Title: "메모"}))(t)
	for name, v := range map[string]any{
		"empty list": must(s.List(ctx, there))(t), "list": must(s.List(ctx, here))(t),
		"task": task, "reloaded task": s.reload(task), "note": note, "reloaded note": must(s.Note(ctx, here, note.ID))(t),
		"empty export": must(s.Export(ctx, there))(t), "export": must(s.Export(ctx, here))(t),
		"closed": must(s.Closed(ctx, there, 0, 0))(t), "refs": must(s.LinkedTo(ctx, "pr", "none"))(t),
		"no hits": must(s.Search(ctx, nil, "x", 0))(t), "no query": must(s.Search(ctx, []string{here}, " ", 0))(t),
	} {
		if raw, _ := json.Marshal(v); strings.Contains(string(raw), "null") {
			t.Errorf("%s: %s", name, raw)
		}
	}
}

// Two stores on one file stand for whatever else writes to it: they do not
// share the turn.
func TestCreatingAtOnce(t *testing.T) {
	const all, workers = 200, 8
	file := dbFile(t)
	var told atomic.Int64
	stores := []*Store{
		New(openDB(t, file), clock(), func(string) { told.Add(1) }),
		New(openDB(t, file), clock(), func(string) { told.Add(1) }),
	}
	numbers := make(chan int, all)
	var wait sync.WaitGroup
	for worker := range workers {
		s := stores[worker%len(stores)]
		wait.Go(func() {
			for i := range all / workers {
				task, err := s.Create(ctx, here, "ez-code", user, Draft{Title: fmt.Sprintf("작업 %d-%d", worker, i)})
				if err != nil {
					t.Error(err)
					return
				}
				numbers <- task.Number
				if _, err := s.List(ctx, here); err != nil {
					t.Error(err)
				}
				if _, err := s.Comment(ctx, here, task.ID, bot, "봤다"); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wait.Wait()
	close(numbers)
	got := slices.Sorted(func(yield func(int) bool) {
		for n := range numbers {
			if !yield(n) {
				return
			}
		}
	})
	want := make([]int, all)
	for i := range want {
		want[i] = i + 1
	}
	equal(t, "numbers", got, want)
	if told.Load() != 2*all {
		t.Errorf("%d changes told of %d", told.Load(), 2*all)
	}
	ids := map[string]bool{}
	for _, task := range must(stores[0].Export(ctx, here))(t).Tasks {
		ids[task.ID] = true
	}
	if len(ids) != all {
		t.Errorf("%d different IDs", len(ids))
	}
}

// The one who is told of a change reads the place again, and may write.
func TestTellingHoldsNoLock(t *testing.T) {
	for _, connections := range []int{1, 8} {
		db := openDB(t, dbFile(t))
		db.SetMaxOpenConns(connections)
		var s *Store
		calls := 0
		s = New(db, clock(), func(place string) {
			if calls++; calls > 1 {
				return
			}
			list, err := s.List(ctx, place)
			if err != nil || len(list.Tasks) != 1 {
				t.Errorf("the change is not there when it is told: %+v, %v", list, err)
				return
			}
			if _, err := s.Comment(ctx, place, list.Tasks[0].ID, user, "봤다"); err != nil {
				t.Error(err)
			}
		})
		done := make(chan struct{})
		go func() {
			defer close(done)
			if _, err := s.Create(ctx, here, "ez-code", user, Draft{Title: "작업"}); err != nil {
				t.Error(err)
			}
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("stuck with %d connections", connections)
		}
		if calls != 2 {
			t.Errorf("told %d times", calls)
		}
	}
}

// When the file fails in the middle of a change, nothing of it stays and
// nobody is told.
func TestAFailureStoresNothing(t *testing.T) {
	s := newStore(t)
	task := s.create(user, Draft{Title: "작업", Criteria: []string{"된다"}, Links: []Link{{Kind: LinkPR, Target: "owner/name#8"}}})
	other := s.create(user, Draft{Title: "다른 작업"})
	note := must(s.CreateNote(ctx, here, "ez-code", user, NoteDraft{Title: "메모", Body: "글", Links: []Link{{Kind: LinkPR, Target: "owner/name#8"}}}))(t)
	task = s.create(user, Draft{Title: "작업", Links: []Link{{Kind: LinkPR, Target: "owner/name#8"}}})
	s.assigned(user, Draft{Title: "맡긴 작업"}, "a")
	writes := []struct { // in an order in which each works
		name string
		call func() error
	}{
		{"Create", func() error {
			_, err := s.Create(ctx, here, "새 이름", user, Draft{Title: "x", Links: []Link{{Kind: LinkPR, Target: "owner/name#8"}}})
			return err
		}},
		{"propose", func() error { _, err := s.Create(ctx, here, "새 이름", bot, Draft{Title: "x"}); return err }},
		{"Update", func() error {
			_, err := s.Update(ctx, here, task.ID, user, 0, Change{Title: ptr("x"), Comment: "x"})
			return err
		}},
		{"move", func() error {
			_, err := s.Update(ctx, here, task.ID, user, 0, Change{Move: &Move{Before: other.ID}})
			return err
		}},
		{"report", func() error { _, err := s.Update(ctx, here, task.ID, bot, 0, Change{Status: ptr(Doing)}); return err }},
		{"Comment", func() error { _, err := s.Comment(ctx, here, task.ID, user, "x"); return err }},
		{"Follow", func() error {
			ended := func(string) (Run, bool) { return Run{Ended: at(500), Outcome: "failed", Text: "x"}, true }
			return s.Follow(ctx, ended, func() (func(), error) { return func() {}, nil })
		}},
		{"Link", func() error {
			_, err := s.Link(ctx, here, task.ID, user, Link{Kind: LinkPR, Target: "owner/name#9"})
			return err
		}},
		{"Unlink", func() error { _, err := s.Unlink(ctx, here, task.ID, user, LinkPR, "owner/name#8"); return err }},
		{"CreateNote", func() error {
			_, err := s.CreateNote(ctx, here, "새 이름", user, NoteDraft{Title: "x", Links: []Link{{Kind: LinkPR, Target: "owner/name#8"}}})
			return err
		}},
		{"UpdateNote", func() error {
			_, err := s.UpdateNote(ctx, here, note.ID, user, 0, NoteChange{Body: ptr("x")})
			return err
		}},
		{"finish", func() error { _, err := s.Update(ctx, here, task.ID, user, 0, Change{Status: ptr(Done)}); return err }},
		{"Delete", func() error { return s.Delete(ctx, here, task.ID, user) }},
		{"DeleteNote", func() error { return s.DeleteNote(ctx, here, note.ID, user) }},
	}
	reads := map[string]func() error{
		"Task":     func() error { _, err := s.Task(ctx, here, task.ID); return err },
		"Note":     func() error { _, err := s.Note(ctx, here, note.ID); return err },
		"List":     func() error { _, err := s.List(ctx, here); return err },
		"Closed":   func() error { _, err := s.Closed(ctx, here, 0, 0); return err },
		"LinkedTo": func() error { _, err := s.LinkedTo(ctx, LinkPR, "owner/name#8"); return err },
		"Search":   func() error { _, err := s.Search(ctx, []string{here}, "x", 0); return err },
		"Export":   func() error { _, err := s.Export(ctx, here); return err },
		"ez_tasks": func() error { _, err := s.Call(ctx, here, "", bot, "ez_tasks", nil); return err },
		"ez_notes": func() error { _, err := s.Call(ctx, here, "", bot, "ez_notes", nil); return err },
	}
	// The calls that can do without a table.
	without := map[string]string{
		"task_places":  "Update report finish move Delete Comment Follow Link Unlink UpdateNote DeleteNote Task Note List Closed LinkedTo Search ez_tasks ez_notes",
		"tasks":        "CreateNote UpdateNote DeleteNote Note ez_notes",
		"notes":        "Create propose Update report finish move Delete Comment Follow Link Unlink Task Closed LinkedTo ez_tasks",
		"task_links":   "Search",
		"task_history": "List Closed LinkedTo ez_tasks ez_notes",
	}
	for table, fine := range without {
		for _, write := range writes {
			if slices.Contains(strings.Fields(fine), write.name) {
				continue
			}
			s.unchanged(func() {
				s.exec("ALTER TABLE " + table + " RENAME TO gone")
				err := write.call()
				s.exec("ALTER TABLE gone RENAME TO " + table)
				var r *Refusal
				if err == nil || errors.As(err, &r) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrConflict) {
					t.Errorf("%s without %s: %v", write.name, table, err)
				}
			})
		}
		s.exec("ALTER TABLE " + table + " RENAME TO gone")
		for name, call := range reads {
			if err := call(); (err == nil) != slices.Contains(strings.Fields(fine), name) {
				t.Errorf("%s without %s: %v", name, table, err)
			}
		}
		s.exec("ALTER TABLE gone RENAME TO " + table)
	}
	for _, write := range writes { // and with all tables they work
		if err := write.call(); err != nil {
			t.Errorf("%s: %v", write.name, err)
		}
	}
}

// A request that is given up must not cost ez-code the connection, nor leave
// the turn taken.
func TestGivingUp(t *testing.T) {
	db := openDB(t, dbFile(t))
	db.SetMaxOpenConns(1)
	s := New(db, clock(), nil)
	gone, cancel := context.WithCancel(ctx)
	first := true
	s.now = func() time.Time { // in the middle of a change
		if first {
			first = false
			cancel()
		}
		return time.Now()
	}
	if _, err := s.Create(gone, here, "ez-code", user, Draft{Title: "작업"}); err == nil {
		t.Error("a change that was given up is stored")
	}
	if _, err := s.List(gone, here); err == nil {
		t.Error("a list that was given up is read")
	}
	gone, cancel = context.WithCancel(ctx)
	if err := s.read(gone, here, func(v view) error { cancel(); _, err := v.notes(); return err }); err == nil {
		t.Error("a list that was given up on the way is read")
	}
	task := must(s.Create(ctx, here, "ez-code", user, Draft{Title: "작업"}))(t)
	if task.Number != 1 {
		t.Errorf("the change that was given up took the number before %d", task.Number)
	}
	must(s.List(ctx, here))(t)

	s.turn <- struct{}{}
	gone, cancel = context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if _, err := s.Create(gone, here, "ez-code", user, Draft{Title: "작업"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiting for the turn ends with %v", err)
	}
	<-s.turn
}
