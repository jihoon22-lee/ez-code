package tasks

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func (s *testStore) note(by Actor, in NoteDraft) Note {
	s.t.Helper()
	return must(s.CreateNote(ctx, here, "ez-code", by, in))(s.t)
}

func TestCreateNote(t *testing.T) {
	s := newStore(t)
	var got Note
	equal(t, "told", s.toldOf(func() {
		got = s.note(user, NoteDraft{Title: " 실행\n방법 ", Body: "첫 줄\r\n\r\n둘째   줄", Pinned: true, Links: []Link{{Kind: "issue", Target: "owner/name#7"}}})
	}), []string{here})
	at := got.Created
	want := Note{
		NoteRow: NoteRow{ID: got.ID, Title: "실행 방법", Excerpt: "첫 줄 둘째 줄", Pinned: true, Author: User, Editor: User, Revision: 1, Created: at, Updated: at,
			Links: []Link{{Kind: "issue", Target: "owner/name#7", Created: at}}},
		Body:    "첫 줄\n\n둘째   줄",
		History: []Entry{{ID: 1, At: at, Actor: User, Kind: "created"}},
	}
	equal(t, "created", got, want)
	equal(t, "read", must(s.Note(ctx, here, got.ID))(t), want)
	if !strings.HasPrefix(got.ID, "nte_") || len(got.ID) != 20 {
		t.Errorf("ID %s", got.ID)
	}

	// Without a title the first line that says something is it.
	for body, title := range map[string]string{
		"\n\n## 배포 순서\n1. 빌드":             "배포 순서",
		"- [ ] 첫째\n- [ ] 둘째":              "[ ] 첫째",
		"---\n> **결정**: SQLite를 쓴다":       "결정**: SQLite를 쓴다",
		strings.Repeat("긴 제목 ", 100):      clip(strings.Repeat("긴 제목 ", 100), 80),
		"한 줄 " + strings.Repeat("x", 300): "한 줄 " + strings.Repeat("x", 75) + "…",
	} {
		if n := s.note(bot, NoteDraft{Body: body}); n.Title != title || n.Editor != Agent || n.Author != Agent {
			t.Errorf("%q is called %q by %s", body, n.Title, n.Editor)
		}
	}
	long := s.note(user, NoteDraft{Title: "긴 글", Body: strings.Repeat("가 \n", 1000)})
	if want := strings.Repeat("가 ", maxExcerpt/2-1) + "가…"; long.Excerpt != want {
		t.Errorf("excerpt %q, want %q", long.Excerpt, want)
	}

	s.unchanged(func() {
		create := func(by Actor, in NoteDraft) error {
			_, err := s.CreateNote(ctx, here, "ez-code", by, in)
			return err
		}
		refused(t, create(user, NoteDraft{}), Invalid, "Give a title.")
		refused(t, create(bot, NoteDraft{Body: "---\n***"}), Invalid, "Give a title.")
		refused(t, create(user, NoteDraft{Title: strings.Repeat("가", maxTitle+1)}), Invalid, "Shorten the title to 200 characters and put the rest into the text.")
		refused(t, create(user, NoteDraft{Title: "x", Body: strings.Repeat("a", maxBody+1)}), Invalid, "Shorten the text to 64 KiB.")
		refused(t, create(bot, NoteDraft{Title: "x", Pinned: true}), Forbidden, "Only the user pins notes. Leave it as it is.")
		refused(t, create(bot, NoteDraft{Title: "x", Links: []Link{{Kind: "pr", Target: "owner/name#8"}}}), Forbidden, "Leave out the links, only the user sets them.")
		refused(t, create(app, NoteDraft{Title: "x"}), Forbidden, "Only the user and agents create notes.")
	})
}

// What an agent may do depends on whose words are in the note.
func TestWhoChangesANote(t *testing.T) {
	const (
		pinned = "The user pinned this note. Add to its end with append and without a title, or create a new note."
		theirs = "The user wrote this note. Add to its end with append and without a title, or create a new note."
	)
	s := newStore(t)
	ofUser := s.note(user, NoteDraft{Title: "사용자의 메모", Body: "사용자의 글"})
	ofAgent := s.note(bot, NoteDraft{Title: "에이전트의 메모", Body: "에이전트의 글"})
	edited := s.note(bot, NoteDraft{Title: "고친 메모", Body: "에이전트의 글"})
	edited = must(s.UpdateNote(ctx, here, edited.ID, user, 1, NoteChange{Body: ptr("사용자가 고친 글")}))(t)
	fixed := s.note(bot, NoteDraft{Title: "고정한 메모", Body: "에이전트의 글"})
	fixed = must(s.UpdateNote(ctx, here, fixed.ID, user, 1, NoteChange{Pinned: ptr(true)}))(t)
	if edited.Editor != User || edited.Author != Agent || fixed.Editor != Agent {
		t.Errorf("editors %s and %s", edited.Editor, fixed.Editor)
	}
	for _, test := range []struct {
		note  Note
		in    NoteChange
		says  string // "" when an agent may
		title string
		body  string
	}{
		{ofAgent, NoteChange{Body: ptr("새 글")}, "", "에이전트의 메모", "새 글"},
		{ofAgent, NoteChange{Title: ptr("새 제목")}, "", "새 제목", "새 글"},
		{ofAgent, NoteChange{Title: ptr("제목"), Append: "덧붙임"}, "", "제목", "새 글\n\n덧붙임"},
		{ofUser, NoteChange{Body: ptr("새 글")}, theirs, "", ""},
		{ofUser, NoteChange{Title: ptr("새 제목")}, theirs, "", ""},
		{ofUser, NoteChange{Title: ptr("새 제목"), Append: "덧붙임"}, theirs, "", ""},
		{ofUser, NoteChange{Append: "\n덧붙임\r\n둘째 줄\n"}, "", "사용자의 메모", "사용자의 글\n\n덧붙임\n둘째 줄"},
		{ofUser, NoteChange{Title: ptr("사용자의 메모"), Append: "끝"}, "", "사용자의 메모", "사용자의 글\n\n덧붙임\n둘째 줄\n\n끝"},
		{edited, NoteChange{Body: ptr("새 글")}, theirs, "", ""},
		{edited, NoteChange{Append: "덧붙임"}, "", "고친 메모", "사용자가 고친 글\n\n덧붙임"},
		{fixed, NoteChange{Body: ptr("새 글")}, pinned, "", ""},
		{fixed, NoteChange{Title: ptr("새 제목")}, pinned, "", ""},
		{fixed, NoteChange{Append: "덧붙임"}, "", "고정한 메모", "에이전트의 글\n\n덧붙임"},
		{ofAgent, NoteChange{Pinned: ptr(true)}, "Only the user pins notes. Leave it as it is.", "", ""},
		{fixed, NoteChange{Pinned: ptr(false)}, "Only the user pins notes. Leave it as it is.", "", ""},
		{fixed, NoteChange{Pinned: ptr(true), Append: "덧붙임"}, "Only the user pins notes. Leave it as it is.", "", ""},
	} {
		before := must(s.Note(ctx, here, test.note.ID))(t)
		if test.says != "" {
			s.unchanged(func() {
				_, err := s.UpdateNote(ctx, here, test.note.ID, bot, 0, test.in)
				refused(t, err, Forbidden, test.says)
			})
			continue
		}
		var got Note
		equal(t, "told", s.toldOf(func() { got = must(s.UpdateNote(ctx, here, test.note.ID, bot, 0, test.in))(t) }), []string{here})
		if got.Title != test.title || got.Body != test.body || got.Editor != before.Editor || got.Author != before.Author || got.Pinned != before.Pinned ||
			got.Revision != before.Revision+1 || got.Updated <= before.Updated {
			t.Errorf("after %+v:\n%+v\nbefore:\n%+v", test.in, got, before)
		}
	}
	s.unchanged(func() {
		_, err := s.UpdateNote(ctx, here, ofUser.ID, app, 0, NoteChange{Append: "x"})
		refused(t, err, Forbidden, "Only the user and agents change notes.")
		for _, by := range []Actor{bot, app} {
			refused(t, s.DeleteNote(ctx, here, ofAgent.ID, by), Forbidden, "Only the user deletes notes. Tell the user which one is out of date.")
		}
	})
}

func TestUpdateNote(t *testing.T) {
	s := newStore(t)
	n := s.note(user, NoteDraft{Title: "메모", Body: "글"})
	s.unchanged(func() {
		equal(t, "no change", must(s.UpdateNote(ctx, here, n.ID, user, 1, NoteChange{Title: ptr(" 메모"), Body: ptr("글"), Pinned: ptr(false), Append: " \n"}))(t), n)
		_, err := s.UpdateNote(ctx, here, n.ID, user, 1, NoteChange{Title: ptr("\n")})
		refused(t, err, Invalid, "Give a title.")
		_, err = s.UpdateNote(ctx, here, n.ID, user, 1, NoteChange{Body: ptr("새 글"), Append: "덧붙임"})
		refused(t, err, Invalid, "Either replace the text or add to it.")
		_, err = s.UpdateNote(ctx, here, n.ID, user, 1, NoteChange{Body: ptr(strings.Repeat("a", maxBody+1))})
		refused(t, err, Invalid, "Shorten the text to 64 KiB.")
		_, err = s.UpdateNote(ctx, here, n.ID, bot, 0, NoteChange{Append: strings.Repeat("a", maxBody)})
		refused(t, err, Invalid, "This note is full. Create a new one for the rest.")
	})
	got := must(s.UpdateNote(ctx, here, n.ID, user, 1, NoteChange{Title: ptr("새 제목"), Body: ptr("새 글"), Pinned: ptr(true)}))(t)
	equal(t, "history", kinds(got.History), []string{"created ", "edited title,body,pinned"})
	s.unchanged(func() {
		if _, err := s.UpdateNote(ctx, here, n.ID, user, 1, NoteChange{Body: ptr("늦은 글")}); !errors.Is(err, ErrConflict) {
			t.Errorf("no conflict: %v", err)
		}
	})
	n = must(s.UpdateNote(ctx, here, n.ID, user, got.Revision, NoteChange{Body: ptr("새 글 2")}))(t)
	if n.Revision != got.Revision+1 {
		t.Errorf("revision %d", n.Revision)
	}

	// Whatever a text ends with, what is added is a paragraph of its own.
	for body, want := range map[string]string{"": "끝", "글": "글\n\n끝", "글\n": "글\n\n끝", "글\n\n": "글\n\n끝", "글\n\n\n": "글\n\n\n끝"} {
		n := s.note(user, NoteDraft{Title: "메모", Body: body})
		if n = must(s.UpdateNote(ctx, here, n.ID, bot, 0, NoteChange{Append: "끝"}))(t); n.Body != want || n.Editor != User {
			t.Errorf("%q becomes %q of %s", body, n.Body, n.Editor)
		}
	}
}

func TestDeleteNote(t *testing.T) {
	s := newStore(t)
	n := s.note(user, NoteDraft{Title: "메모", Links: []Link{{Kind: "pr", Target: "owner/name#8"}}})
	task := s.create(user, Draft{Title: "작업", Links: []Link{{Kind: "note", Target: n.ID}, {Kind: "schedule", Target: n.ID}}})
	equal(t, "told", s.toldOf(func() {
		if err := s.DeleteNote(ctx, here, n.ID, user); err != nil {
			t.Fatal(err)
		}
	}), []string{here})
	if got := s.reload(task).Links; len(got) != 1 || got[0].Kind != "schedule" { // of the same name, but not the note
		t.Errorf("links to the note: %+v", got)
	}
	s.exec("DELETE FROM task_links")
	if left := s.dump(); strings.Contains(left, n.ID) {
		t.Errorf("something is left of the note:\n%s", left)
	}
	s.unchanged(func() {
		if err := s.DeleteNote(ctx, here, n.ID, user); !errors.Is(err, ErrNotFound) {
			t.Errorf("deleted twice: %v", err)
		}
	})
}

func TestTooManyNotes(t *testing.T) {
	s := newStore(t)
	s.exec(`INSERT INTO notes WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<?)
		SELECT i,?,'',0,1,'user','user',0,i,'' FROM n`, maxNotes, here)
	s.unchanged(func() {
		for _, by := range []Actor{user, bot} {
			_, err := s.CreateNote(ctx, here, "ez-code", by, NoteDraft{Title: "하나 더"})
			refused(t, err, Limit, "This project has 500 notes and takes no more. Add to one that fits, or tell the user, who can delete some.")
		}
	})
	must(s.CreateNote(ctx, there, "다른 프로젝트", user, NoteDraft{Title: "다른 곳"}))(t)
}

func TestList(t *testing.T) {
	s := newStore(t)
	for i, status := range []string{Todo, Held, Doing, Review, Todo, Doing} {
		s.update(s.create(user, Draft{Title: fmt.Sprint(status, i)}), user, Change{Status: &status})
	}
	s.create(bot, Draft{Title: "proposed6"})
	var last Task
	for i := range recentDone + 3 {
		last = s.update(s.create(user, Draft{Title: fmt.Sprint("done", i), Body: "글", Criteria: []string{"하나", "둘"}}), user, Change{Status: ptr(Done), Marks: []Mark{{ID: "c1", Met: true}}})
	}
	list := must(s.List(ctx, here))(t)
	equal(t, "open tasks", titles(list.Tasks[:7]), []string{"review3", "doing2", "doing5", "todo0", "todo4", "held1", "proposed6"})
	done := list.Tasks[7:]
	if len(done) != recentDone || list.Closed != recentDone+3 || done[0].Title != "done52" || done[len(done)-1].Title != "done3" {
		t.Errorf("%d of %d done tasks: %v", len(done), list.Closed, titles(done))
	}
	equal(t, "a row", done[0], last.Row)
	if !done[0].HasBody || done[0].Total != 2 || done[0].Met != 1 || list.Tasks[0].HasBody {
		t.Errorf("rows: %+v, %+v", done[0], list.Tasks[0])
	}

	old := must(s.Closed(ctx, here, done[len(done)-1].Closed, 0))(t)
	equal(t, "older ones", titles(old), []string{"done2", "done1", "done0"})
	equal(t, "one of them", titles(must(s.Closed(ctx, here, done[len(done)-1].Closed, 1))(t)), []string{"done2"})
	equal(t, "none older", titles(must(s.Closed(ctx, here, old[2].Closed, 0))(t)), []string{})
	if all := must(s.Closed(ctx, here, 0, 1000))(t); len(all) != recentDone+3 {
		t.Errorf("%d closed ones", len(all))
	}

	a, b := s.note(user, NoteDraft{Title: "a", Body: "글"}), s.note(user, NoteDraft{Title: "b"})
	c := s.note(bot, NoteDraft{Title: "c"})
	must(s.UpdateNote(ctx, here, a.ID, user, 0, NoteChange{Append: "끝"}))(t)
	must(s.UpdateNote(ctx, here, b.ID, user, 0, NoteChange{Pinned: ptr(true)}))(t)
	must(s.UpdateNote(ctx, here, c.ID, user, 0, NoteChange{Pinned: ptr(true)}))(t)
	s.note(user, NoteDraft{Title: "d"})
	got := []string{}
	for _, n := range must(s.List(ctx, here))(t).Notes {
		got = append(got, n.Title+n.Excerpt)
	}
	equal(t, "notes", got, []string{"c", "b", "d", "a글 끝"})
}

// Tasks that are done in the same moment still have an order, and a page that
// ends among them leaves none out.
func TestClosedAtOnce(t *testing.T) {
	s := newStore(t)
	moment := s.now()
	s.now = func() time.Time { return moment }
	for i := range 5 {
		s.update(s.create(user, Draft{Title: fmt.Sprint(i)}), user, Change{Status: ptr(Done)})
	}
	got, before := []string{}, int64(0)
	for {
		page := must(s.Closed(ctx, here, before, 2))(t)
		if len(page) == 0 {
			break
		}
		got, before = append(got, titles(page)...), page[len(page)-1].Closed
	}
	equal(t, "pages", got, []string{"4", "3", "2", "1", "0"})
}
