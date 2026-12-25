package tasks

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/mattn/go-sqlite3"
)

func TestWriteWithVerifiesAssignmentBeforePublishingTheNote(t *testing.T) {
	s := newStore(t)
	task := s.assigned(user, Draft{Title: "검토"}, "a")
	before := task.Row
	s.second(task)
	task = s.reload(task)

	// Recheck the task after composing the note. A stale task, the
	// wrong session or a new assignee must also roll back the note.
	work := func(row Row, key string, latest bool) error {
		return s.WriteWith(ctx, here, user, func(a *Writer, _ *sql.Tx) (bool, error) {
			n, err := a.CreateNote("작업", NoteDraft{Body: "아직 연결하지 않은 인계"})
			if err != nil {
				return false, err
			}
			if err := a.CheckAssignment(row, key, latest); err != nil {
				return false, err
			}
			return true, a.Link(row.ID, Link{Kind: LinkNote, Target: n.ID, Label: n.Title})
		})
	}
	base := must(s.List(ctx, here))(t)
	for _, test := range []struct {
		row Row
		key string
		err error
	}{
		{before, "a", ErrConflict}, {task.Row, "unassigned", ErrConflict}, {task.Row, "a", ErrConflict}, {Row{ID: "gone"}, "b", ErrNotFound},
	} {
		s.unchanged(func() {
			if err := work(test.row, test.key, true); !errors.Is(err, test.err) {
				t.Errorf("check for %s: %v", test.key, err)
			}
		})
	}
	if !reflect.DeepEqual(base, must(s.List(ctx, here))(t)) {
		t.Fatal("uncommitted note entered the list")
	}
	// Earlier assignees may hand off, but only the latest may review.
	if err := work(task.Row, "a", false); err != nil {
		t.Fatal(err)
	}
	if err := work(s.reload(task).Row, "b", true); err != nil {
		t.Fatal(err)
	}
	after := s.reload(task)
	if len(after.Links) != len(task.Links)+2 {
		t.Fatalf("links: %+v", after.Links)
	}
	for _, link := range after.Links[len(task.Links):] {
		if _, err := s.Note(ctx, here, link.Target); err != nil {
			t.Fatal("missing note:", err)
		}
	}
}

func TestLegacyHandoffFindsOnlyItsSessionsNote(t *testing.T) {
	s := newStore(t)
	keep := func(request, session string, queued bool) (Note, error) {
		var out Note
		err := s.WriteWith(ctx, here, user, func(a *Writer, _ *sql.Tx) (bool, error) {
			var err error
			out, err = a.KeepNote("작업", request, NoteDraft{Body: "기록", Links: []Link{{Kind: LinkSession, Target: session, Label: "세션"}}}, queued)
			return !queued, err
		})
		return out, err
	}
	first := must(keep("req", "a", false))(t)
	s.unchanged(func() {
		if again := must(keep("req", "a", true))(t); !reflect.DeepEqual(first, again) {
			t.Error("retry changed the note")
		}
		for _, keys := range [][2]string{{"req", "b"}, {"other", "a"}} {
			if _, err := keep(keys[0], keys[1], true); !errors.Is(err, ErrConflict) {
				t.Error(keys, err)
			}
		}
		err := s.WriteWith(ctx, here, user, func(a *Writer, _ *sql.Tx) (bool, error) {
			return true, a.Link("gone", Link{Kind: LinkNote, Target: first.ID})
		})
		if !errors.Is(err, ErrNotFound) {
			t.Error(err)
		}
	})
}

func TestRetryHistoryStopsAtDeletionAndRespectsItsPlace(t *testing.T) {
	s := newStore(t)
	task := s.assigned(user, Draft{Title: "다시 실행"}, "a")
	task = s.update(task, user, Change{Retry: ptr(true)})
	retry := must(s.Retried(ctx))(t)[0]
	for n, outcome := range []string{"stopped", "sent"} {
		if err := s.Tried(ctx, retry, n, outcome, "검사\n실패"); err != nil {
			t.Fatal(err)
		}
	}
	h := s.reload(task).History
	for i, entry := range h[len(h)-2:] {
		want := []string{"", "1"}[i]
		if entry.Kind != "retry" || entry.Actor != App || entry.From != want || entry.To != []string{"stopped", "sent"}[i] || entry.Text != "검사 실패" {
			t.Errorf("history: %+v", entry)
		}
	}
	wrong := retry
	wrong.Place = there
	s.unchanged(func() {
		if err := s.Tried(ctx, wrong, 2, "sent", ""); err != nil {
			t.Fatal(err)
		}
	})
	if err := s.Delete(ctx, here, task.ID, user); err != nil {
		t.Fatal(err)
	}
	s.unchanged(func() {
		if err := s.Tried(ctx, retry, 2, "sent", ""); err != nil {
			t.Fatal(err)
		}
	})
}

func TestTaskAndNoteWritesResumeAfterSQLiteRefusesSpaceOrTheWriterLock(t *testing.T) {
	for _, limit := range []sqlite3.ErrNo{sqlite3.ErrBusy, sqlite3.ErrFull} {
		t.Run(limit.Error(), func(t *testing.T) {
			s := newStore(t)
			s.db.SetMaxOpenConns(1)
			task := s.create(user, Draft{Title: "원래 작업"})
			note := must(s.CreateNote(ctx, here, "작업", user, NoteDraft{Body: "원래 메모"}))(t)
			before := must(s.List(ctx, here))(t)
			large := strings.Repeat("x", maxBody)
			writes := []func() error{
				func() error {
					_, err := s.Create(ctx, here, "변경", user, Draft{Title: "다음 작업", Body: large})
					return err
				},
				func() error {
					_, err := s.Update(ctx, here, task.ID, user, task.Revision, Change{Body: &large})
					return err
				},
				func() error {
					_, err := s.CreateNote(ctx, here, "변경", user, NoteDraft{Title: "큰 메모", Body: large})
					return err
				},
				func() error {
					_, err := s.UpdateNote(ctx, here, note.ID, user, note.Revision, NoteChange{Body: &large})
					return err
				},
			}
			var release func()
			switch limit {
			case sqlite3.ErrBusy:
				s.exec("PRAGMA busy_timeout=5")
				lock := must(openDB(t, s.file).BeginTx(ctx, nil))(t)
				release = func() {
					if err := lock.Rollback(); err != nil {
						t.Fatal(err)
					}
				}
			case sqlite3.ErrFull:
				var pages, original int64
				if err := s.db.QueryRow("PRAGMA page_count").Scan(&pages); err != nil {
					t.Fatal(err)
				}
				if err := s.db.QueryRow("PRAGMA max_page_count").Scan(&original); err != nil {
					t.Fatal(err)
				}
				s.exec(fmt.Sprintf("PRAGMA max_page_count=%d", pages))
				release = func() { s.exec(fmt.Sprintf("PRAGMA max_page_count=%d", original)) }
			}
			for i, write := range writes {
				s.unchanged(func() {
					var dbErr sqlite3.Error
					if err := write(); !errors.As(err, &dbErr) || dbErr.Code != limit {
						t.Fatalf("write %d: %v, expected %v", i, err, limit)
					}
				})
			}
			release()
			equal(t, "no partial snapshot", must(s.List(ctx, here))(t), before)
			for i, write := range writes {
				if err := write(); err != nil {
					t.Fatalf("retry %d: %v", i, err)
				}
			}
			if s.reload(task).Body != large || must(s.Note(ctx, here, note.ID))(t).Body != large {
				t.Fatal("lost successful writes")
			}
		})
	}
}
