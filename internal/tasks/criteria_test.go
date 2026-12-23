package tasks

import (
	"strings"
	"testing"
)

func marks(list []Criterion) string {
	var out strings.Builder
	for _, c := range list {
		state := "-"
		if c.Met {
			state = "+"
		}
		out.WriteString(c.ID + state + c.Text + "/" + c.By + "/" + c.Note + " ")
	}
	return strings.TrimSpace(out.String())
}

func TestMarks(t *testing.T) {
	const byUser = "The user marked criterion c2 and only the user changes that. Say in a comment what you found."
	s := newStore(t)
	task := s.create(user, Draft{Title: "작업", Criteria: []string{"하나", "둘", "셋"}})
	mark := func(by Actor, id string, met bool, note string) (Task, error) {
		return s.Update(ctx, here, task.ID, by, 0, Change{Marks: []Mark{{ID: id, Met: met, Note: note}}})
	}
	got := must(mark(bot, "c1", true, " 시험이\n통과했다 "))(t)
	equal(t, "marked", got.Criteria[0], Criterion{ID: "c1", Text: "하나", Met: true, By: Agent, Note: "시험이 통과했다", At: got.Updated})
	last := got.History[len(got.History)-1]
	equal(t, "history", last, Entry{ID: last.ID, At: got.Updated, Actor: Agent, Session: bot.Session, Label: bot.Label, Kind: "criterion", From: "하나", To: "met", Text: "시험이 통과했다"})
	if got.Revision != 2 || got.Met != 1 || got.Total != 3 {
		t.Errorf("row: %+v", got.Row)
	}
	s.unchanged(func() { must(mark(bot, "c1", true, "시험이 통과했다"))(t) })

	// It may find out more, or that it was wrong.
	got = must(mark(bot, "c1", true, "두 번 통과했다"))(t)
	got = must(mark(bot, "c1", false, "다시 실패한다"))(t)
	equal(t, "criteria", marks(got.Criteria), "c1-하나/agent/다시 실패한다 c2-둘// c3-셋//")
	if last := got.History[len(got.History)-1]; last.To != "open" {
		t.Errorf("history: %+v", last)
	}

	// What the user marked stays, met or not.
	got = must(mark(user, "c2", true, ""))(t)
	equal(t, "criteria", marks(got.Criteria), "c1-하나/agent/다시 실패한다 c2+둘/user/ c3-셋//")
	refuse := func(kind, says string, m Mark) {
		t.Helper()
		s.unchanged(func() {
			_, err := mark(bot, m.ID, m.Met, m.Note)
			refused(t, err, kind, says)
		})
	}
	refuse(Forbidden, byUser, Mark{"c2", false, "아니다"})
	refuse(Forbidden, byUser, Mark{"c2", true, "맞다"})
	must(mark(user, "c2", false, ""))(t)
	refuse(Forbidden, byUser, Mark{"c2", true, "이제 된다"})

	refuse(Invalid, "Say in the note of criterion c3 how you know whether it is met.", Mark{"c3", true, " \n"})
	refuse(Invalid, "Shorten the note of criterion c3 to 500 characters. A comment can hold more.", Mark{"c3", true, strings.Repeat("가", maxCriterion+1)})
	must(mark(bot, "c3", true, strings.Repeat("가", maxCriterion)))(t)
	const gone = " in this task. The user may have changed it: read the task again and use the IDs you find there."
	refuse(Invalid, `There is no criterion "c4"`+gone, Mark{"c4", true, "봤다"})
	refuse(Invalid, `There is no criterion ""`+gone, Mark{"", true, "봤다"})
	refuse(Invalid, `There is no criterion "`+strings.Repeat(`\uac00`, 9)+`\uac0..."`+gone, Mark{strings.Repeat("가", 500), true, "봤다"})
	s.unchanged(func() {
		_, err := s.Update(ctx, here, task.ID, bot, 0, Change{Marks: make([]Mark, maxCriteria+1)})
		refused(t, err, Invalid, "Give at most 30 criteria.")
	})
}

// The user sends the whole list, as the browser shows it or as they changed it.
func TestReplaceCriteria(t *testing.T) {
	const before = "c1+하나/agent/봤다 c2+둘/user/ c3-셋/agent/아직 c4-넷//"
	for _, test := range []struct {
		name, want string
		send       []Criterion
		marks      int  // rows in the history
		edited     bool // the list is another one
	}{
		{"as it is", before, []Criterion{{ID: "c1", Text: "하나", Met: true}, {ID: "c2", Text: "둘", Met: true}, {ID: "c3", Text: "셋"}, {ID: "c4", Text: "넷"}}, 0, false},
		{"another order", "c4-넷// c1+하나/agent/봤다 c2+둘/user/ c3-셋/agent/아직",
			[]Criterion{{ID: "c4", Text: "넷"}, {ID: "c1", Text: "하나", Met: true}, {ID: "c2", Text: "둘", Met: true}, {ID: "c3", Text: "셋"}}, 0, true},
		{"the user marks", "c1-하나/user/ c2-둘/user/ c3+셋/user/ c4+넷/user/",
			[]Criterion{{ID: "c1", Text: "하나"}, {ID: "c2", Text: "둘"}, {ID: "c3", Text: "셋", Met: true}, {ID: "c4", Text: "넷", Met: true}}, 4, false},
		{"who marked is not up to the sender", before, []Criterion{{ID: "c1", Text: "하나", Met: true, By: User, Note: "x", At: 5}, {ID: "c2", Text: "둘", Met: true, By: Agent},
			{ID: "c3", Text: "셋", By: User}, {ID: "c4", Text: "넷", By: User, Note: "x"}}, 0, false},
		{"another text drops an agent's mark, not the user's", "c5-하나!// c6+둘!/user/ c7-셋!// c8+넷!/user/",
			[]Criterion{{ID: "c1", Text: "하나!", Met: true}, {ID: "c2", Text: "둘!", Met: true}, {ID: "c3", Text: "셋!"}, {ID: "c4", Text: "넷!", Met: true}}, 0, true},
		{"spaces are no other text", before, []Criterion{{ID: "c1", Text: " 하나\n", Met: true}, {ID: "c2", Text: "둘", Met: true}, {ID: "c3", Text: "셋"}, {ID: "c4", Text: "넷"}}, 0, false},
		{"a new one between, one gone", "c1+하나/agent/봤다 c5-새로// c4-넷//", []Criterion{{ID: "c1", Text: "하나", Met: true}, {Text: "새로"}, {ID: "c4", Text: "넷"}}, 0, true},
		{"IDs nobody gave", "c5-하나// c6-둘// c7+셋/user/", []Criterion{{ID: "c9", Text: "하나"}, {ID: "x", Text: "둘"}, {ID: "c0", Text: "셋", Met: true}}, 0, true},
		{"one ID twice", "c1+하나/agent/봤다 c5-하나//", []Criterion{{ID: "c1", Text: "하나", Met: true}, {ID: "c1", Text: "하나"}}, 0, true},
		{"none", "", []Criterion{}, 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := newStore(t)
			task := s.create(user, Draft{Title: "작업", Criteria: []string{"하나", "둘", "셋", "넷"}})
			s.update(task, bot, Change{Marks: []Mark{{"c1", true, "봤다"}, {"c3", false, "아직"}}})
			task = s.update(task, user, Change{Marks: []Mark{{ID: "c2", Met: true}}})
			equal(t, "before", marks(task.Criteria), before)
			got := s.update(task, user, Change{Criteria: &test.send})
			equal(t, "criteria", marks(got.Criteria), test.want)
			want := make([]string, 0)
			if test.edited {
				want = append(want, "edited criteria")
			}
			for range test.marks {
				want = append(want, "criterion ")
			}
			equal(t, "history", kinds(got.History[len(task.History):]), want)
		})
	}
}

// An agent reads a criterion, the user writes another text in its place, and
// the agent marks what it has read.
func TestMarkOfAnOldText(t *testing.T) {
	s := newStore(t)
	read := s.create(user, Draft{Title: "작업", Criteria: []string{"로그인이 된다", "로그아웃이 된다"}})
	late := func(id, says string) {
		t.Helper()
		s.unchanged(func() {
			_, err := s.Update(ctx, here, read.ID, bot, 0, Change{Marks: []Mark{{ID: id, Met: true, Note: "봤다"}}})
			refused(t, err, Invalid, `There is no criterion "`+id+`" in this task. The user may have changed it: read the task again and use the IDs you find there.`)
		})
	}
	list := []Criterion{{ID: "c1", Text: "로그인이 1초 안에 된다"}, {ID: "c2", Text: "로그아웃이 된다"}}
	got := s.update(read, user, Change{Criteria: &list})
	equal(t, "criteria", marks(got.Criteria), "c3-로그인이 1초 안에 된다// c2-로그아웃이 된다//")
	late("c1", "")

	// Not even the highest ID comes back when its criterion is gone, nor any
	// when the user writes the old text again.
	list = []Criterion{{ID: "c2", Text: "로그아웃이 된다"}}
	s.update(read, user, Change{Criteria: &list})
	list = append(list, Criterion{Text: "로그인이 된다"})
	got = s.update(read, user, Change{Criteria: &list})
	equal(t, "criteria", marks(got.Criteria), "c2-로그아웃이 된다// c4-로그인이 된다//")
	late("c3", "")
	list = nil
	s.update(read, user, Change{Criteria: &list})
	list = []Criterion{{Text: "로그인이 된다"}}
	got = s.update(read, user, Change{Criteria: &list})
	equal(t, "criteria", marks(got.Criteria), "c5-로그인이 된다//")
}

func TestCriteriaRefusals(t *testing.T) {
	s := newStore(t)
	task := s.create(user, Draft{Title: "작업", Criteria: []string{"된다"}})
	many := make([]Criterion, maxCriteria+1)
	for i := range many {
		many[i].Text = "된다"
	}
	for says, list := range map[string][]Criterion{
		"Give at most 30 criteria.":                            many,
		"Leave out the empty criterion or say what must hold.": {{ID: "c1", Text: "\n"}},
		"Shorten each criterion to 500 characters.":            {{Text: strings.Repeat("가", maxCriterion+1)}},
	} {
		s.unchanged(func() {
			_, err := s.Update(ctx, here, task.ID, user, 0, Change{Criteria: &list})
			refused(t, err, Invalid, says)
		})
	}
}
