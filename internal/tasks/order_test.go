package tasks

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
)

// order is how the tasks of a status stand in a list.
func (s *testStore) order(status string) []string {
	s.t.Helper()
	out := []string{}
	for _, r := range must(s.List(ctx, here))(s.t).Tasks {
		if r.Status == status {
			out = append(out, r.Title)
		}
	}
	return out
}

// strict checks that no two tasks with one status have the same position.
func (s *testStore) strict() {
	s.t.Helper()
	var all, different int
	if err := s.db.QueryRow("SELECT count(*), count(DISTINCT status||' '||position) FROM tasks").Scan(&all, &different); err != nil {
		s.t.Fatal(err)
	}
	if all != different {
		s.t.Errorf("%d tasks in %d positions", all, different)
	}
}

func TestMove(t *testing.T) {
	s := newStore(t)
	task := map[string]Task{}
	for _, title := range []string{"a", "b", "c", "d"} {
		task[title] = s.create(user, Draft{Title: title})
	}
	doing := s.create(user, Draft{Title: "x", Status: Doing})
	move := func(title string, m Move) Task {
		t.Helper()
		if m.Before != "" && len(m.Before) == 1 {
			m.Before = task[m.Before].ID
		}
		return s.update(task[title], user, Change{Move: &m})
	}
	for _, test := range []struct {
		title, before string
		want          []string
	}{
		{"d", "a", []string{"d", "a", "b", "c"}},
		{"d", "c", []string{"a", "b", "d", "c"}},
		{"a", "", []string{"b", "d", "c", "a"}},
		{"c", "b", []string{"c", "b", "d", "a"}},
		{"c", "a", []string{"b", "d", "c", "a"}},
	} {
		before := s.reload(task[test.title])
		var got Task
		equal(t, "told", s.toldOf(func() { got = move(test.title, Move{Before: test.before}) }), []string{here})
		equal(t, test.title+" before "+test.before, s.order(Todo), test.want)
		equal(t, "the task itself", got, before) // a move is no edit
	}
	for title, before := range map[string]string{"b": "d", "a": "", "c": "c"} { // where they stand
		s.unchanged(func() { move(title, Move{Before: before}) })
	}
	s.unchanged(func() { move("d", Move{Before: "#3"}) }) // by its number

	// With another status the move is a change like any other.
	got := move("d", Move{Status: Doing, Before: doing.ID})
	equal(t, "doing", s.order(Doing), []string{"d", "x"})
	equal(t, "todo", s.order(Todo), []string{"b", "c", "a"})
	if got.Status != Doing || got.Revision != 2 || got.History[len(got.History)-1].Kind != "status" {
		t.Errorf("moved to doing: %+v", got)
	}
	got = move("d", Move{Status: Done})
	if got.Closed == 0 {
		t.Error("a move to done does not close the task")
	}
	move("d", Move{Status: Todo})
	equal(t, "todo", s.order(Todo), []string{"b", "c", "a", "d"})
	s.update(task["b"], user, Change{Status: ptr(Held)}) // without a place: at the end
	s.update(task["a"], user, Change{Status: ptr(Held)})
	s.update(task["b"], user, Change{Status: ptr(Todo)})
	equal(t, "todo", s.order(Todo), []string{"c", "d", "b"})

	const gone = "Read the tasks again: the one to put this in front of is not there any more."
	for _, m := range []Move{{Before: doing.ID}, {Before: "tsk_0"}, {Before: "99"}, {Status: Review, Before: task["c"].ID}} {
		s.unchanged(func() {
			_, err := s.Update(ctx, here, task["c"].ID, user, 0, Change{Move: &m})
			refused(t, err, Invalid, gone)
		})
	}
	s.unchanged(func() {
		_, err := s.Update(ctx, here, task["c"].ID, user, 0, Change{Move: &Move{Status: Proposed}})
		refused(t, err, Invalid, "A task does not become a proposal again. Use the status held.")
		_, err = s.Update(ctx, here, task["c"].ID, user, 0, Change{Status: ptr(Doing), Move: &Move{Status: Review}})
		refused(t, err, Invalid, "Give the same status twice or only once.")
	})
	got = s.update(task["c"], user, Change{Status: ptr(Doing), Move: &Move{Before: doing.ID}})
	equal(t, "status and place", s.order(Doing), []string{"c", "x"})
	s.strict()
}

// The room between two tasks halves with every move into it, and after some
// thirty it is used up.
func TestMovesToOneSpot(t *testing.T) {
	s := newStore(t)
	a := s.create(user, Draft{Title: "a"})
	pair := []Task{s.create(user, Draft{Title: "b"}), s.create(user, Draft{Title: "c"})}
	z := s.create(user, Draft{Title: "z"})
	other := s.create(user, Draft{Title: "o", Status: Doing})
	var where int64
	position := func(id string) (p int64) {
		if err := s.db.QueryRow("SELECT position FROM tasks WHERE id=?", id).Scan(&p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	where = position(other.ID)
	for i := range 3000 {
		// Always between the same two: the one that stands there steps back.
		s.update(pair[i%2], user, Change{Move: &Move{Before: pair[(i+1)%2].ID}})
		if i%500 < 40 || i == 2999 {
			equal(t, fmt.Sprint("after move ", i), s.order(Todo), []string{"a", pair[i%2].Title, pair[(i+1)%2].Title, "z"})
			s.strict()
		}
	}
	for range 200 { // to the very front, and to the very end
		s.update(z, user, Change{Move: &Move{Before: a.ID}})
		s.update(a, user, Change{Move: &Move{Before: z.ID}})
	}
	equal(t, "at the front", s.order(Todo)[:2], []string{"a", "z"})
	s.strict()
	if now := position(other.ID); now != where {
		t.Errorf("a task with another status moved from %d to %d", where, now)
	}
}

// Many moves by chance do to the store what they do to a list.
func TestMovesByChance(t *testing.T) {
	s := newStore(t)
	chance := rand.New(rand.NewPCG(1, 2))
	board := map[string][]Task{}
	for i := range 12 {
		task := s.create(user, Draft{Title: fmt.Sprint(i)})
		board[Todo] = append(board[Todo], task)
	}
	statuses := []string{Todo, Doing, Held}
	for i := range 1500 {
		from := statuses[chance.IntN(3)]
		if len(board[from]) == 0 {
			continue
		}
		at := chance.IntN(len(board[from]))
		task := board[from][at]
		board[from] = slices.Delete(board[from], at, at+1)
		to := statuses[chance.IntN(3)]
		at = chance.IntN(len(board[to]) + 1)
		m := Move{Status: to}
		if at < len(board[to]) {
			m.Before = board[to][at].ID
		}
		board[to] = slices.Insert(board[to], at, task)
		s.update(task, user, Change{Move: &m})
		if i%100 == 99 {
			for _, status := range statuses {
				want := []string{}
				for _, task := range board[status] {
					want = append(want, task.Title)
				}
				equal(t, fmt.Sprint(status, " after move ", i), s.order(status), want)
			}
			s.strict()
		}
	}
}
