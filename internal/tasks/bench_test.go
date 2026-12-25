package tasks

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// filled is a place with as much in it as it can hold: tasks of 2 KiB with
// three criteria and two comments, and notes of 8 KiB.
func filled(b *testing.B, open int) *Store {
	b.Helper()
	db := openDB(b, dbFile(b))
	prose := func(size int) string {
		const unit = "세션이 끝나면 Actions 로그를 읽고 결과를 적는다. The Token expires after an hour.\n"
		return strings.ToValidUTF8(strings.Repeat(unit, size/len(unit)+1)[:size], "")
	}
	task, note := prose(2<<10), prose(8<<10)
	tx, err := db.Begin()
	if err != nil {
		b.Fatal(err)
	}
	defer tx.Rollback()
	exec := func(query string, args ...any) {
		if _, err := tx.Exec(query, args...); err != nil {
			b.Fatal(err)
		}
	}
	list := checklist{Last: 3, Items: []Criterion{{ID: "c1", Text: "로그인이 된다", Met: true, By: Agent, Note: "시험으로 확인했다", At: 1}, {ID: "c2", Text: "로그아웃이 된다"}, {ID: "c3", Text: "문서를 고쳤다"}}}
	for i := range maxTasks {
		status, closed := []string{Todo, Doing, Review, Held}[i%4], 0
		if i >= open {
			status, closed = Done, i+1
		}
		id := fmt.Sprintf("tsk_%016x", i)
		exec(`INSERT INTO tasks(id,place,number,title,status,priority,starts,due,position,revision,author,created,updated,closed,decided,retry,criteria,body)
			VALUES(?,?,?,?,?,0,'','',?,1,'user',1,?,?,1,0,?,?)`, id, "/place", i+1, fmt.Sprintf("작업 %d의 제목", i+1), status, int64(i)*gap, i, closed, list.String(), task)
		for range 2 {
			exec("INSERT INTO task_history(item,at,actor,session,kind,detail) VALUES(?,1,'agent','codex~1','comment',?)", id, `{"text":"시험을 돌렸고 모두 통과했다. See the log for details."}`)
		}
		exec("INSERT INTO task_links(item,kind,target,label,role,created,heard) VALUES(?,'session',?,'세션 제목','assigned',1,1)", id, fmt.Sprint("codex~", i))
	}
	for i := range maxNotes {
		exec("INSERT INTO notes(id,place,title,pinned,revision,author,editor,created,updated,body) VALUES(?,?,?,0,1,'user','user',1,?,?)",
			fmt.Sprintf("nte_%016x", i), "/place", fmt.Sprintf("메모 %d", i), i, note)
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		b.Fatal(err)
	}
	return New(db, clock(), nil)
}

func BenchmarkList(b *testing.B) {
	for _, open := range []int{maxTasks, 100} {
		b.Run(fmt.Sprintf("%d open of %d", open, maxTasks), func(b *testing.B) {
			s := filled(b, open)
			for b.Loop() {
				l, err := s.List(context.Background(), "/place")
				if err != nil || len(l.Notes) != maxNotes || len(l.Tasks) < open {
					b.Fatal(len(l.Tasks), len(l.Notes), err)
				}
			}
		})
	}
}

func BenchmarkSearch(b *testing.B) {
	s := filled(b, maxTasks)
	for _, tc := range []struct {
		name, query string
		want        int
	}{{"every task", "token 로그인이", 50}, {"one task", "1234의", 1}, {"none", "없는말", 0}} {
		b.Run(tc.name, func(b *testing.B) {
			for b.Loop() {
				hits, err := s.Search(context.Background(), []string{"/place"}, tc.query, 50)
				if err != nil || len(hits) != tc.want {
					b.Fatalf("got %d hits, want %d: %v", len(hits), tc.want, err)
				}
			}
		})
	}
}

func BenchmarkWorkOverview(b *testing.B) {
	s := filled(b, maxTasks)
	sessions := make([]string, 200)
	for i := range sessions {
		sessions[i] = fmt.Sprint("codex~", i)
	}
	for b.Loop() {
		brief, err := s.Overview(b.Context(), "/place", "2026-12-25", sessions)
		if err != nil || len(brief.Tasks) < 200 || len(brief.Tasks) > 213 || len(brief.Notes) != 0 {
			b.Fatal(len(brief.Tasks), err)
		}
	}
}

// Also measure the first read after moving one of the inputs. A fast
// repeated query must not hide a full reload after every edit.
func BenchmarkWorkAfterEdit(b *testing.B) {
	s := filled(b, maxTasks)
	places := []string{"/place"}
	look := func() {
		if _, err := s.List(b.Context(), places[0]); err != nil {
			b.Fatal(err)
		}
		if _, err := s.Search(b.Context(), places, "release", 50); err != nil {
			b.Fatal(err)
		}
	}
	look()
	i := 0
	for b.Loop() {
		title := fmt.Sprintf("release-%d", i)
		if _, err := s.Update(b.Context(), places[0], "1", user, 0, Change{Title: &title}); err != nil {
			b.Fatal(err)
		}
		look()
		i++
	}
}
