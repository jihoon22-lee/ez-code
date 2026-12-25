package tasks

import (
	"context"
	"fmt"
	"testing"
)

func TestOverviewIncludesVisibleSessionChoicesAndExactCounts(t *testing.T) {
	s := newStore(t)
	s.note(user, NoteDraft{Title: "not listed", Body: "a long note"})
	for j := range 60 {
		status := []string{Todo, Doing, Review, Held, Done}[j%5]
		in := Draft{Title: fmt.Sprintf("item-%02d", j), Due: "2026-12-25"}
		if j >= 35 || j == 2 {
			in.Links = []Link{{Kind: LinkSession, Target: "visible"}}
		}
		item := s.create(user, in)
		if status != Todo {
			s.update(item, user, Change{Status: &status})
		}
	}
	for j := range 7 {
		s.create(bot, Draft{Title: fmt.Sprintf("proposal-%d", j)})
	}
	for _, day := range []string{"2026-12-24", "2026-12-25", "2026-12-26"} {
		got := must(s.Overview(ctx, here, day, []string{"visible"}))(t)
		if len(got.Notes) != 0 || got.Closed != 12 {
			t.Fatalf("notes %d, closed %d", len(got.Notes), got.Closed)
		}
		var answered, due, linked, recent int
		for _, r := range got.Tasks {
			if r.Status == Done {
				t.Fatal("closed included")
			}
			if r.Status == Review || r.Status == Proposed {
				answered++
			}
			if (r.Status == Doing || r.Status == Todo) && r.Due != "" && r.Due <= day {
				due++
			}
			if len(r.Links) > 0 && r.Links[0].Target == "visible" {
				linked++
			} else if r.Status == Todo || r.Status == Doing || r.Status == Review {
				recent++
			}
		}
		wantDue := 0
		if day >= "2026-12-25" {
			wantDue = 24
		}
		if answered+got.OmittedReview != 19 || due+got.OmittedDue != wantDue || linked != 21 || recent < 8 || answered < 5 || due < min(wantDue, 5) {
			t.Errorf("got %d/%d answered, %d/%d due, %d linked, %d recent", answered, got.OmittedReview, due, got.OmittedDue, linked, recent)
		}
	}
	nothing := must(s.Overview(ctx, there, "2026-12-25", nil))(t)
	if nothing.Tasks == nil || nothing.Notes == nil || len(nothing.Tasks) != 0 || nothing.OmittedReview+nothing.OmittedDue != 0 {
		t.Fatal(nothing)
	}
}

func TestSnapshotCopiesAndRollbacks(t *testing.T) {
	s := newStore(t)
	item := s.create(user, Draft{Title: "첫 작업", Body: "일이 남았다", Links: []Link{{Kind: LinkSession, Target: "source"}}})
	note := s.note(user, NoteDraft{Title: "첫 메모", Body: "원본", Links: []Link{{Kind: LinkSession, Target: "note"}}})
	list := must(s.List(ctx, here))(t)
	list.Tasks[0].Title = "외부 편집"
	list.Tasks[0].Links[0].Target = "elsewhere"
	list.Notes[0].Links[0].Label = "stale"
	fresh := must(s.List(ctx, here))(t)
	if fresh.Tasks[0].Title != item.Title || fresh.Tasks[0].Links[0].Target != "source" || fresh.Notes[0].Links[0].Label == "stale" {
		t.Fatal(fresh)
	}
	equal(t, "warm", s.found("일이"), []string{item.Title})
	tx := must(s.db.Begin())(t)
	if _, err := tx.Exec("UPDATE tasks SET body='rollback' WHERE id=?", item.ID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	equal(t, "rollback", s.found("일이"), []string{item.Title})
	s.exec("UPDATE tasks SET body='다른 내용' WHERE id=?", item.ID)
	equal(t, "change", s.found("일이"), []string{})
	equal(t, "body", s.found("다른"), []string{item.Title})
	s.exec("DELETE FROM task_links WHERE item=?", item.ID)
	if len(must(s.List(ctx, here))(t).Tasks[0].Links) != 0 {
		t.Fatal("deleted link still in cache")
	}
	s.exec("UPDATE notes SET title='고친 메모' WHERE id=?", note.ID)
	equal(t, "note changed", s.found("고친"), []string{"고친 메모"})
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.Search(gone, []string{here}, "고친", 5); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestSnapshotsRefreshTheSameRowsAsColdReads(t *testing.T) {
	s := newStore(t)
	for i := range 54 {
		row := s.create(user, Draft{Title: fmt.Sprintf("대상 %d", i)})
		state := Done
		s.update(row, user, Change{Status: &state})
	}
	first := s.create(user, Draft{Title: "첫째 대상", Body: "수정할 본문 SEARCH"})
	next := s.create(user, Draft{Title: "둘째", Body: "다른 본문"})
	note := s.note(user, NoteDraft{Title: "검토", Body: "다른 메모"})
	compare := func() {
		t.Helper()
		other := New(s.db, clock(), nil)
		equal(t, "list", must(s.List(ctx, here))(t), must(other.List(ctx, here))(t))
		for _, q := range []string{"대상", "다른", "검색", "search", "한글 search", "삭제", "바뀐 글"} {
			equal(t, q, must(s.Search(ctx, []string{here, here}, q, 13))(t), must(other.Search(ctx, []string{here}, q, 13))(t))
		}
	}
	compare()
	s.update(next, user, Change{Move: &Move{Before: first.ID}})
	compare()
	s.update(first, user, Change{Title: ptr("바뀐 글"), Comment: "한글 검색"})
	compare()
	must(s.Link(ctx, here, first.ID, user, Link{Kind: LinkPR, Target: "owner/repo#1"}))(t)
	compare()
	must(s.UpdateNote(ctx, here, note.ID, user, 0, NoteChange{Body: ptr("검색 결과"), Pinned: ptr(true)}))(t)
	compare()
	// Changes through another store and direct removal during a purge.
	s.exec("DELETE FROM task_history WHERE kind='comment'")
	compare()
	s.exec("DELETE FROM task_links WHERE item=?", first.ID)
	compare()
	cold := New(s.db, clock(), nil)
	closed := must(cold.List(ctx, here))(t).Tasks[2]
	must(cold.Update(ctx, here, closed.ID, user, 0, Change{Status: ptr(Todo)}))(t)
	compare()
	if err := cold.DeleteNote(ctx, here, note.ID, user); err != nil {
		t.Fatal(err)
	}
	compare()
	if err := cold.Delete(ctx, here, first.ID, user); err != nil {
		t.Fatal(err)
	}
	compare()
	// A reader that has missed more than the journal holds must rebuild.
	s.exec("UPDATE tasks SET title='삭제 전' WHERE id=?", next.ID)
	for range 70 {
		s.exec("UPDATE tasks SET updated=updated+1 WHERE id=?", closed.ID)
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM task_revisions WHERE place=?", here).Scan(&n); err != nil || n != 64 {
		t.Fatal(n, err)
	}
	compare()
}

func TestSnapshotLimitsAndWaitingReaders(t *testing.T) {
	var c snapshots
	ver := version{1, 1}
	a, b := snapshotKey{"A", "task"}, snapshotKey{"B", "task"}
	_, end, err := c.acquire(ctx, a, ver)
	if err != nil || end == nil {
		t.Fatal("missing loader")
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := c.acquire(gone, a, ver); err != context.Canceled {
		t.Fatal(err)
	}
	c.put(a, ver, 1, snapshotBudget)
	end()
	old, end, err := c.acquire(ctx, a, ver)
	if err != nil || end != nil || old.value != 1 {
		t.Fatal("failed cache read")
	}
	c.put(b, ver, 2, 10)
	if len(c.entries) != 1 || c.used != 10 {
		t.Fatal("did not evict older snapshot")
	}
	c.put(a, ver, 3, snapshotBudget+1)
	c.put(b, version{1, 0}, 3, 1)
	if c.used != 10 || c.entries[b].value != 2 {
		t.Fatal("older or oversized snapshot displaced a hit")
	}
	for i := range snapshotLimit + 10 {
		c.put(snapshotKey{fmt.Sprint(i), "list"}, ver, i, 100)
	}
	if len(c.entries) != snapshotLimit || c.used != snapshotLimit*100 {
		t.Fatal("entry count limit")
	}
}

func TestSnapshotReadersShareUnmodifiedDocuments(t *testing.T) {
	s := newStore(t)
	a := s.create(user, Draft{Title: "첫째", Body: "unique case"})
	s.create(user, Draft{Title: "둘째", Body: "unique case"})
	for change := range 4 {
		if change != 0 {
			s.update(a, user, Change{Comment: fmt.Sprint("변경 ", change)})
		}
		errs := make(chan error, 24)
		for i := range cap(errs) {
			go func() {
				if i%2 == 0 {
					hits, err := s.Search(ctx, []string{here}, "UNIQUE", 2)
					if err == nil && len(hits) != 2 {
						err = fmt.Errorf("%d hits", len(hits))
					}
					errs <- err
				} else {
					rows, err := s.List(ctx, here)
					if err == nil {
						if len(rows.Tasks) != 2 {
							err = fmt.Errorf("%d tasks", len(rows.Tasks))
						} else {
							rows.Tasks[0].Title = "caller"
						}
					}
					errs <- err
				}
			}()
		}
		for range cap(errs) {
			if err := <-errs; err != nil {
				t.Error(err)
			}
		}
	}
	if len(s.cache.loading) > 0 {
		t.Fatal("a failed cache miss held other readers")
	}
}

func TestSnapshotSeesMovesOfLinksAndItems(t *testing.T) {
	s := newStore(t)
	a := s.create(user, Draft{Title: "첫째", Links: []Link{{Kind: LinkPR, Target: "owner/repo#1"}}})
	b := s.create(user, Draft{Title: "둘째"})
	must(s.List(ctx, here))(t)
	s.exec("UPDATE task_links SET item=? WHERE item=?", b.ID, a.ID)
	list := must(s.List(ctx, here))(t)
	if len(list.Tasks[0].Links) != 0 || len(list.Tasks[1].Links) != 1 {
		t.Fatal("stale link after move")
	}
	must(s.Search(ctx, []string{here, there}, "둘째", 50))(t)
	s.exec("UPDATE tasks SET place=? WHERE id=?", there, b.ID)
	if got := must(s.Search(ctx, []string{here, there}, "둘째", 50))(t); len(got) != 1 || got[0].Place != there {
		t.Fatal("stale owner after move", got)
	}
}

func TestSearchStreamsPastTheMemoryLimit(t *testing.T) {
	s := newStore(t)
	s.exec(`WITH RECURSIVE ids(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM ids WHERE n<205)
		INSERT INTO notes(id,place,title,pinned,revision,author,editor,created,updated,body)
		SELECT printf('nte_%016x',n),?,printf('검색 %d',n),0,1,'user','user',n,n,
			printf('%065500d',n)||CASE WHEN n IN (2,204) THEN '바늘' ELSE '' END FROM ids`, here)
	for range 2 {
		hits := must(s.Search(ctx, []string{here}, "바늘", 50))(t)
		if len(hits) != 2 || hits[0].Title != "검색 204" || hits[1].Title != "검색 2" {
			t.Fatal("incomplete scan", hits)
		}
	}
	if s.cache.used > 1024 {
		t.Fatal("oversized index retained", s.cache.used)
	}
}

func TestInvalidSnapshotOrderFailsClosed(t *testing.T) {
	load := func(string) ([]string, error) { return nil, nil }
	id := func(s string) string { return s }
	for _, data := range []string{"invalid", `["a"]`} {
		if _, err := reorder([]string{data}, nil, nil, id, load); err == nil {
			t.Fatal("accepted incomplete rows")
		}
	}
	if _, err := reorder([]string{`["a"]`}, nil, nil, id, func(string) ([]string, error) { return []string{"b"}, nil }); err == nil {
		t.Fatal("accepted another item")
	}
}

func TestOlderReadCannotPublishOverASubsequentEdit(t *testing.T) {
	s := newStore(t)
	item := s.create(user, Draft{Title: "처음"})
	err := s.read(ctx, here, func(v view) error {
		// Begin a WAL read, then commit through another connection before
		// this reader gets to the documents.
		ver, err := v.version()
		if err != nil {
			return err
		}
		s.exec("UPDATE tasks SET title='다음' WHERE id=?", item.ID)
		equal(t, "later reader", s.found("다음"), []string{"다음"})
		var names []string
		if err := s.documents(v, ver, "task", func(d *document) error {
			names = append(names, d.Title)
			return nil
		}); err != nil {
			return err
		}
		equal(t, "older reader", names, []string{"처음"})
		if s.cache.entries[snapshotKey{here, "task"}].revision <= ver.revision {
			t.Fatal("older read replaced current snapshot")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "after both reads", s.found("처음"), []string{})
}

func TestSnapshotReadErrorCannotReturnOrPublishStaleRows(t *testing.T) {
	s := newStore(t)
	item := s.create(user, Draft{Title: "원본"})
	must(s.List(ctx, here))(t)
	equal(t, "warm", s.found("원본"), []string{"원본"})
	var criteria string
	if err := s.db.QueryRow("SELECT criteria FROM tasks WHERE id=?", item.ID).Scan(&criteria); err != nil {
		t.Fatal(err)
	}
	refuse := func() {
		t.Helper()
		if _, err := s.List(ctx, here); err == nil {
			t.Fatal("list hid read failure")
		}
		if _, err := s.Search(ctx, []string{here}, "원본", 5); err == nil {
			t.Fatal("search hid read failure")
		}
		if len(s.cache.loading) != 0 {
			t.Fatal("read failure left subsequent requests waiting")
		}
	}
	s.exec("UPDATE tasks SET criteria='{' WHERE id=?", item.ID)
	refuse()
	if _, err := s.Overview(ctx, here, "2026-12-25", nil); err == nil {
		t.Fatal("overview hid read failure")
	}
	s.exec("UPDATE tasks SET criteria=?, title='복구' WHERE id=?", criteria, item.ID)
	if l := must(s.List(ctx, here))(t); len(l.Tasks) != 1 || l.Tasks[0].Title != "복구" {
		t.Fatal(l)
	}
	equal(t, "recovered", s.found("복구"), []string{"복구"})
	s.exec("DROP TABLE task_revisions")
	refuse()
}
