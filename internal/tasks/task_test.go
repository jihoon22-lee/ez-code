package tasks

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

var everyStatus = []string{Proposed, Todo, Doing, Review, Done, Held}

func TestCreate(t *testing.T) {
	s := newStore(t)
	var got Task
	told := s.toldOf(func() {
		got = s.create(user, Draft{Title: "  로그인\t오류\n고치기 ", Body: "첫 줄\r\n둘째 줄", Priority: 1, Starts: "2026-12-01", Due: "2026-12-24",
			Criteria: []string{"로그인이 된다", "문서를\n고쳤다"}, Links: []Link{{Kind: "issue", Target: "owner/name#7", Label: "로그인 오류"}}})
	})
	equal(t, "told", told, []string{here})
	at := got.Created
	want := Task{
		Row: Row{ID: got.ID, Number: 1, Title: "로그인 오류 고치기", Status: Todo, Priority: 1, Starts: "2026-12-01", Due: "2026-12-24", HasBody: true,
			Total: 2, Author: User, Revision: 1, Created: at, Updated: at, Links: []Link{{Kind: "issue", Target: "owner/name#7", Label: "로그인 오류", Created: at}}},
		Body:     "첫 줄\n둘째 줄",
		Criteria: []Criterion{{ID: "c1", Text: "로그인이 된다"}, {ID: "c2", Text: "문서를 고쳤다"}},
		History:  []Entry{{ID: 1, At: at, Actor: User, Kind: "created"}},
	}
	equal(t, "created", got, want)
	equal(t, "read by its ID", s.reload(got), want)
	for _, ref := range []string{"1", "#1", " #1 "} {
		equal(t, "read as "+ref, must(s.Task(ctx, here, ref))(t), want)
	}
	if !strings.HasPrefix(got.ID, "tsk_") || len(got.ID) != 20 {
		t.Errorf("ID %s", got.ID)
	}
	for _, ref := range []string{"", "0", "2", "#", "##1", "-1", "1.0", "tsk_", got.ID + "x", "99999999999999999999"} {
		if _, err := s.Task(ctx, here, ref); !errors.Is(err, ErrNotFound) {
			t.Errorf("%q: %v", ref, err)
		}
	}
}

func TestCreateInAStatus(t *testing.T) {
	s := newStore(t)
	for _, status := range []string{Todo, Doing, Held} {
		if got := s.create(user, Draft{Title: "작업", Status: status}); got.Status != status || got.History[0].Kind != "created" {
			t.Errorf("%s: %+v", status, got)
		}
	}
	for _, status := range []string{Proposed, Review, Done, "later"} {
		s.unchanged(func() {
			_, err := s.Create(ctx, here, "ez-code", user, Draft{Title: "작업", Status: status})
			refused(t, err, Invalid, "Start a new task as todo, doing or held.")
		})
	}
	for _, by := range []Actor{app, {}, {Kind: "root"}} {
		s.unchanged(func() {
			_, err := s.Create(ctx, here, "ez-code", by, Draft{Title: "작업"})
			refused(t, err, Forbidden, "Only the user and agents create tasks.")
		})
	}
}

func TestPropose(t *testing.T) {
	s := newStore(t)
	for _, status := range []string{"", Todo, Done} { // whatever it asks for
		got := s.create(bot, Draft{Title: "제안", Status: status, Priority: -1, Criteria: []string{"된다"}})
		at := got.Created
		want := []Link{{Kind: "session", Target: "codex~s1", Label: "로그인 고치기", Created: at}}
		if got.Status != Proposed || got.Author != Agent || got.Priority != -1 || got.Total != 1 {
			t.Errorf("proposed as %+v", got)
		}
		equal(t, "links", got.Links, want)
		equal(t, "history", got.History, []Entry{{ID: got.History[0].ID, At: at, Actor: Agent, Session: "codex~s1", Label: "로그인 고치기", Kind: "proposed"}})
	}
	for _, in := range []Draft{{Title: "제안", Due: "2026-12-24"}, {Title: "제안", Starts: "2026-12-24"}, {Title: "제안", Links: []Link{{Kind: "pr", Target: "owner/name#8"}}}} {
		s.unchanged(func() {
			_, err := s.Create(ctx, here, "ez-code", bot, in)
			refused(t, err, Forbidden, "Leave out dates and links, the user sets them. Name a date in the text if it matters.")
		})
	}
	first := s.reload(Task{Row: Row{ID: "1"}})
	for range maxProposals - 3 {
		s.create(bot, Draft{Title: "제안"})
	}
	s.unchanged(func() {
		_, err := s.Create(ctx, here, "ez-code", bot, Draft{Title: "하나 더"})
		refused(t, err, Limit, "20 proposals wait for the user already. Do not add one: name the work in your answer to the user.")
	})
	s.create(user, Draft{Title: "사용자의 작업"}) // the user is not held up by them
	must(s.Create(ctx, there, "다른 프로젝트", bot, Draft{Title: "다른 곳의 제안"}))(t)
	s.update(first, user, Change{Status: ptr(Todo)})
	s.create(bot, Draft{Title: "자리가 났다"})
}

// Who takes a task from where to where. What is not named here is refused.
func TestStatus(t *testing.T) {
	const (
		notDone     = "Only the user marks a task as done. Set the status to review when the work is finished."
		notAccepted = "The user has not accepted this proposal, so its status stays. Say in a comment what the user should know."
		notReopened = "The user marked this task as done, so its status stays. Say in a comment what is left, or propose a new task."
		notAgain    = "A task does not become a proposal again. Use the status held."
		unknown     = "Use the status todo, doing, review or held."
	)
	s := newStore(t)
	for _, from := range everyStatus {
		for _, to := range append(slices.Clone(everyStatus), "later", "") {
			for _, by := range []Actor{user, bot, app} {
				kind, agent, goes := "", "", from != to
				worked, working := []string{Todo, Doing, Review, Held}, []string{Todo, Doing, Review}
				switch {
				case by == app:
					goes = goes && slices.Contains(working, from) && (to == Doing || to == Review)
				case by == bot && to == Done:
					kind, agent = Forbidden, notDone
				case by == bot && from == Proposed:
					kind, agent = Forbidden, notAccepted
				case by == bot && from == Done:
					kind, agent = Forbidden, notReopened
				case to == Proposed && from != Proposed:
					kind, agent = Invalid, notAgain
				case to != Proposed && to != Done && !slices.Contains(worked, to):
					kind, agent = Invalid, unknown
				}
				t.Run(fmt.Sprintf("%s from %s to %s", by.Kind, from, to), func(t *testing.T) {
					s.t = t
					before := s.inStatus(from)
					change := func() (Task, error) {
						return s.Update(ctx, here, before.ID, by, before.Revision, Change{Status: &to})
					}
					if kind != "" {
						s.unchanged(func() { _, err := change(); refused(t, err, kind, agent) })
						return
					}
					if !goes {
						s.unchanged(func() { equal(t, "task", must(change())(t), before) })
						return
					}
					var after Task
					equal(t, "told", s.toldOf(func() { after = must(change())(t) }), []string{here})
					want := Entry{ID: after.History[len(after.History)-1].ID, At: after.Updated, Actor: by.Kind, Session: by.Session, Label: by.Label, Kind: "status", From: from, To: to}
					if from == Proposed {
						want.Kind = "accepted"
					}
					if after.Status != to || after.Revision != before.Revision+1 || after.Updated <= before.Updated || len(after.History) != len(before.History)+1 {
						t.Errorf("after: %+v\nbefore: %+v", after, before)
					}
					equal(t, "history", after.History[len(after.History)-1], want)
					if (after.Closed != 0) != (to == Done) {
						t.Errorf("closed at %d as %s", after.Closed, to)
					}
				})
			}
		}
	}
}

func TestWhoChangesWhat(t *testing.T) {
	const (
		content = "Only the user changes the title, text, priority, dates and criteria of a task. Say in a comment what should change."
		order   = "Only the user orders the tasks. Say in a comment what should come first."
		nobody  = "Only the user and agents change tasks."
	)
	s := newStore(t)
	task := s.create(user, Draft{Title: "작업", Criteria: []string{"된다"}})
	list := []Criterion{{ID: "c1", Text: "된다", Met: true}}
	marks := []Mark{{ID: "c1", Met: true, Note: "봤다"}}
	for _, test := range []struct {
		name       string
		in         Change
		agent, app string // what each is told, "" when it may
	}{
		{"title", Change{Title: ptr("x")}, content, nobody},
		{"no other title", Change{Title: ptr("작업")}, content, nobody},
		{"body", Change{Body: ptr("x")}, content, nobody},
		{"priority", Change{Priority: ptr(1)}, content, nobody},
		{"starts", Change{Starts: ptr("2026-12-24")}, content, nobody},
		{"due", Change{Due: ptr("")}, content, nobody},
		{"criteria", Change{Criteria: &list}, content, nobody},
		{"move", Change{Move: &Move{}}, order, nobody},
		{"move to done", Change{Move: &Move{Status: Done}}, order, nobody},
		{"status and title", Change{Status: ptr(Review), Title: ptr("x")}, content, nobody},
		{"mark", Change{Marks: marks}, "", nobody},
		{"comment", Change{Comment: "x"}, "", nobody},
	} {
		for _, by := range []struct {
			Actor
			says string
		}{{bot, test.agent}, {app, test.app}, {Actor{}, nobody}, {Actor{Kind: "root"}, nobody}} {
			t.Run(test.name+" by "+by.Kind, func(t *testing.T) {
				s.t = t
				if by.says == "" {
					equal(t, "told", s.toldOf(func() { s.update(task, by.Actor, test.in) }), []string{here})
					return
				}
				s.unchanged(func() {
					_, err := s.Update(ctx, here, task.ID, by.Actor, 0, test.in)
					refused(t, err, Forbidden, by.says)
				})
			})
		}
	}
	s.t = t
	for _, by := range []Actor{bot, app, {}} {
		s.unchanged(func() {
			refused(t, s.Delete(ctx, here, task.ID, by), Forbidden, "Only the user deletes tasks. Say in a comment why this one is not needed.")
		})
	}
	s.unchanged(func() {
		const links = "Only the user links tasks. Name the issue, pull request or session in a comment."
		_, err := s.Link(ctx, here, task.ID, bot, Link{Kind: "pr", Target: "owner/name#8"})
		refused(t, err, Forbidden, links)
		_, err = s.Unlink(ctx, here, task.ID, bot, "pr", "owner/name#8")
		refused(t, err, Forbidden, links)
	})
}

func TestEdit(t *testing.T) {
	s := newStore(t)
	task := s.create(user, Draft{Title: "작업", Body: "본문", Due: "2026-12-24"})
	got := s.update(task, user, Change{Title: ptr(" 새  제목 "), Body: ptr("새\r본문"), Priority: ptr(-1), Starts: ptr("2026-12-01"), Due: ptr(""),
		Criteria: &[]Criterion{{Text: "된다", Met: true}}})
	if got.Title != "새 제목" || got.Body != "새\n본문" || got.Priority != -1 || got.Starts != "2026-12-01" || got.Due != "" || got.Revision != 2 {
		t.Errorf("edited: %+v", got)
	}
	equal(t, "history", kinds(got.History), []string{"created ", "edited title,body,priority,starts,due,criteria"})

	// What is as it was is no change, and only what differs is told.
	s.unchanged(func() {
		equal(t, "no change", s.update(got, user, Change{Title: ptr("새 제목"), Body: ptr("새\r\n본문"), Priority: ptr(-1), Starts: ptr("2026-12-01"), Due: ptr(""),
			Criteria: &got.Criteria, Status: ptr(Todo), Comment: " \n"}), got)
	})
	s.unchanged(func() {
		for says, in := range map[string]Change{"Give a title.": {Title: ptr(" ")}, "Shorten the text to 64 KiB.": {Body: ptr(strings.Repeat("a", maxBody+1))},
			"Use the priority low, normal or high.": {Priority: ptr(2)}} {
			_, err := s.Update(ctx, here, task.ID, user, 0, in)
			refused(t, err, Invalid, says)
		}
	})
	got = s.update(got, user, Change{Title: ptr("새 제목"), Body: ptr(" \n ")})
	if got.Body != "" || got.HasBody {
		t.Errorf("a text without a word stays: %q", got.Body)
	}
	equal(t, "history", kinds(got.History[2:]), []string{"edited body"})
}

// kinds shows a history as kind and text.
func kinds(history []Entry) []string {
	out := []string{}
	for _, e := range history {
		out = append(out, e.Kind+" "+e.Text)
	}
	return out
}

func TestOneCallIsAllOrNothing(t *testing.T) {
	s := newStore(t)
	task := s.create(user, Draft{Title: "작업", Criteria: []string{"하나", "둘"}})
	mark := Mark{ID: "c1", Met: true, Note: "봤다"}
	s.unchanged(func() {
		for _, in := range []Change{
			{Status: ptr(Doing), Marks: []Mark{mark, {ID: "c9", Met: true, Note: "봤다"}}, Comment: "했다"},
			{Status: ptr(Done), Marks: []Mark{mark}, Comment: "했다"},
			{Status: ptr(Review), Marks: []Mark{mark}, Comment: strings.Repeat("가", maxComment+1)},
		} {
			if _, err := s.Update(ctx, here, task.ID, bot, 0, in); err == nil {
				t.Errorf("%+v is taken", in)
			}
		}
		if _, err := s.Update(ctx, here, task.ID, user, 0, Change{Title: ptr("새 제목"), Due: ptr("2026-02-30")}); err == nil {
			t.Error("a wrong date is taken")
		}
	})
	var got Task
	equal(t, "told", s.toldOf(func() {
		got = s.update(task, bot, Change{Status: ptr(Review), Marks: []Mark{mark, {ID: "c2", Met: false, Note: "아직이다"}}, Comment: "하나 남았다"})
	}), []string{here})
	if got.Revision != 2 || got.Met != 1 || got.Status != Review {
		t.Errorf("after one call: %+v", got)
	}
	equal(t, "history", kinds(got.History), []string{"created ", "criterion 봤다", "criterion 아직이다", "status ", "comment 하나 남았다"})
	for _, e := range got.History[1:] {
		if e.At != got.Updated || e.Session != bot.Session || e.Label != bot.Label {
			t.Errorf("not of this call: %+v", e)
		}
	}
}

func TestConflict(t *testing.T) {
	s := newStore(t)
	old := s.create(user, Draft{Title: "작업", Criteria: []string{"된다"}})
	s.unchanged(func() { must(s.Update(ctx, here, old.ID, user, 1, Change{}))(t) })

	// What an edit cannot overwrite does not get in its way.
	must(s.Comment(ctx, here, old.ID, bot, "봤다"))(t)
	must(s.Link(ctx, here, old.ID, user, Link{Kind: "pr", Target: "owner/name#8"}))(t)
	s.ran(old, "끝났다")
	s.create(user, Draft{Title: "앞"})
	must(s.Update(ctx, here, old.ID, user, 1, Change{Move: &Move{}}))(t)

	now := s.update(old, bot, Change{Marks: []Mark{{ID: "c1", Met: true, Note: "봤다"}}})
	s.unchanged(func() {
		for _, revision := range []int64{old.Revision, now.Revision + 1, -1} {
			if _, err := s.Update(ctx, here, old.ID, user, revision, Change{Title: ptr("새 제목")}); !errors.Is(err, ErrConflict) {
				t.Errorf("no conflict with revision %d: %v", revision, err)
			}
		}
	})
	if got := must(s.Update(ctx, here, old.ID, user, now.Revision, Change{Title: ptr("새 제목")}))(t); got.Revision != now.Revision+1 {
		t.Errorf("revision %d", got.Revision)
	}
}

func TestDelete(t *testing.T) {
	s := newStore(t)
	kept := s.create(user, Draft{Title: "남는 작업"})
	task := s.create(user, Draft{Title: "작업", Links: []Link{{Kind: "pr", Target: "owner/name#8"}}})
	s.update(task, user, Change{Comment: "지운다"})
	equal(t, "told", s.toldOf(func() {
		if err := s.Delete(ctx, here, "#2", user); err != nil {
			t.Fatal(err)
		}
	}), []string{here})
	if left := s.dump(); strings.Contains(left, task.ID) {
		t.Errorf("something is left of the task:\n%s", left)
	}
	s.reload(kept)
	if next := s.create(user, Draft{Title: "다음 작업"}); next.Number != 3 {
		t.Errorf("the number %d is given again", next.Number)
	}
	s.unchanged(func() {
		if err := s.Delete(ctx, here, task.ID, user); !errors.Is(err, ErrNotFound) {
			t.Errorf("deleted twice: %v", err)
		}
	})
}

func TestLinks(t *testing.T) {
	s := newStore(t)
	task := s.create(user, Draft{Title: "작업", Status: Doing})
	targetOf := func(kind string) string {
		if kind == LinkIssue || kind == LinkPR {
			return "owner/name.go#7"
		}
		return "대상 " + kind
	}
	for i, kind := range linkKinds {
		by := []Actor{user, app}[i%2]
		task = must(s.Link(ctx, here, task.ID, by, Link{Kind: kind, Target: targetOf(kind), Label: " 이름\n" + kind}))(t)
	}
	want := []Link{}
	for i, kind := range linkKinds {
		want = append(want, Link{Kind: kind, Target: targetOf(kind), Label: "이름 " + kind, Created: task.Created + int64(i+1)*1000})
	}
	equal(t, "links", task.Links, want)
	equal(t, "history", kinds(task.History), []string{"created ", "linked 이름 session", "linked 이름 workspace", "linked 이름 issue", "linked 이름 pr", "linked 이름 schedule", "linked 이름 note"})
	if task.Revision != 1 || task.Updated == task.Created {
		t.Errorf("revision %d, updated %d", task.Revision, task.Updated)
	}

	// Again: the new label and role count, and it is the same link, of the time
	// the session was given the task.
	link := Link{Kind: "session", Target: "대상 session", Label: "새 이름", Role: "assigned"}
	var again Task
	equal(t, "told", s.toldOf(func() { again = must(s.Link(ctx, here, task.ID, app, link))(t) }), []string{here})
	link.Created = task.Updated + 1000
	equal(t, "linked again", again.Links[len(again.Links)-1], link)
	if len(again.Links) != len(task.Links) || len(again.History) != len(task.History) {
		t.Errorf("%d links, history %v", len(again.Links), kinds(again.History))
	}
	s.unchanged(func() { must(s.Link(ctx, here, task.ID, app, link))(t) })

	refs := must(s.LinkedTo(ctx, "session", "대상 session"))(t)
	equal(t, "linked to the session", refs, []Ref{{Place: here, ID: task.ID, Number: 1, Title: "작업", Status: Doing, Role: "assigned"}})
	must(s.Create(ctx, there, "다른 프로젝트", user, Draft{Title: "저기", Links: []Link{{Kind: "session", Target: "대상 session"}}}))(t)
	must(s.CreateNote(ctx, here, "ez-code", user, NoteDraft{Title: "메모", Links: []Link{{Kind: "session", Target: "대상 session"}}}))(t)
	if refs = must(s.LinkedTo(ctx, "session", "대상 session"))(t); len(refs) != 2 || refs[0].Place != here || refs[1].Place != there {
		t.Errorf("linked in all places: %+v", refs)
	}
	if refs = must(s.LinkedTo(ctx, "issue", "대상 session"))(t); len(refs) != 0 {
		t.Errorf("another kind: %+v", refs)
	}

	gone := must(s.Unlink(ctx, here, task.ID, user, "session", "대상 session"))(t)
	equal(t, "unlinked", gone.History[len(gone.History)-1], Entry{ID: gone.History[len(gone.History)-1].ID, At: gone.Updated, Actor: User, Kind: "unlinked", To: "session", Text: "새 이름"})
	if len(gone.Links) != len(task.Links)-1 {
		t.Errorf("links left: %+v", gone.Links)
	}
	s.unchanged(func() { must(s.Unlink(ctx, here, task.ID, user, "session", "대상 session"))(t) })
}

// A task that an agent works on is found from its session.
func TestAgentsAreLinked(t *testing.T) {
	s := newStore(t)
	here := Link{Kind: LinkSession, Target: bot.Session, Label: bot.Label}
	links := func(task Task) []Link { // without when they were made
		out := []Link{}
		for _, l := range task.Links {
			l.Created = 0
			out = append(out, l)
		}
		return out
	}
	for name, in := range map[string]Change{
		"status": {Status: ptr(Doing)}, "comment": {Comment: "봤다"}, "mark": {Marks: []Mark{{ID: "c1", Met: true, Note: "봤다"}}},
	} {
		got := s.update(s.create(user, Draft{Title: "작업", Criteria: []string{"된다"}}), bot, in)
		equal(t, name, links(got), []Link{here})
		if len(got.History) != 2 || got.History[1].Kind == "linked" || got.History[1].Session != bot.Session || got.Links[0].Created != got.Updated {
			t.Errorf("%s: %+v", name, got)
		}
		equal(t, "changed again", links(s.update(got, bot, Change{Comment: "또 봤다"})), []Link{here})
	}
	task := s.create(user, Draft{Title: "작업"})
	equal(t, "commented", links(must(s.Comment(ctx, "/projects/here", task.ID, bot, "봤다"))(t)), []Link{here})
	if refs := must(s.LinkedTo(ctx, LinkSession, bot.Session))(t); len(refs) != 4 || refs[3].ID != task.ID || refs[3].Role != "" {
		t.Errorf("linked to the session: %+v", refs)
	}

	// The link that is there says what somebody else has said of it.
	given := Link{Kind: LinkSession, Target: bot.Session, Label: "처음 제목", Role: Assigned}
	task = s.create(user, Draft{Title: "맡긴 작업", Links: []Link{given}})
	equal(t, "a given task", links(s.update(task, bot, Change{Status: ptr(Doing), Comment: "시작한다"})), []Link{given})

	// A second session is a second link.
	other := Actor{Kind: Agent, Session: "pi~s2", Label: "검토"}
	equal(t, "two sessions", links(s.update(task, other, Change{Comment: "검토했다"})), []Link{given, {Kind: LinkSession, Target: "pi~s2", Label: "검토"}})

	// Nothing is linked for the others, for a session nobody knows, and where nothing changes.
	task = s.create(user, Draft{Title: "작업"})
	for _, by := range []Actor{user, app, {Kind: Agent}, {Kind: User, Session: "codex~s1"}} {
		to := Doing
		if s.reload(task).Status == Doing {
			to = Review
		}
		equal(t, "by "+by.Kind, links(s.update(task, by, Change{Status: &to})), []Link{})
	}
	s.unchanged(func() {
		s.update(task, bot, Change{Status: ptr(s.reload(task).Status)})
		if _, err := s.Update(ctx, "/projects/here", task.ID, bot, 0, Change{Status: ptr(Done), Comment: "했다"}); err == nil {
			t.Error("an agent finishes a task")
		}
	})

	// A task without room for the link is reported on all the same.
	var full []Link
	for i := range maxLinks {
		full = append(full, Link{Kind: LinkPR, Target: fmt.Sprint("owner/name#", i+1)})
	}
	task = s.create(user, Draft{Title: "작업", Links: full})
	if got := s.update(task, bot, Change{Status: ptr(Review)}); got.Status != Review || got.link(LinkSession, bot.Session) >= 0 || len(got.Links) != maxLinks {
		t.Errorf("with %d links: %s", len(got.Links), got.Status)
	}
	long := Actor{Kind: Agent, Session: strings.Repeat("x", maxTarget+1)}
	if got := s.update(s.create(user, Draft{Title: "작업"}), long, Change{Comment: "봤다"}); len(got.Links) != 0 {
		t.Errorf("links: %+v", got.Links)
	}
}

func TestGitHubTaskTargetsKeepTheHost(t *testing.T) {
	s := newStore(t)
	task := s.create(user, Draft{Title: "작업"})
	for _, target := range []string{"owner/name#1", "git.example/owner/name#1", "more.example/owner/name#1"} {
		task = must(s.Link(ctx, here, task.ID, user, Link{Kind: LinkPR, Target: target}))(t)
	}
	if len(task.Links) != 3 {
		t.Fatal(task.Links)
	}
}

func TestLinkRefusals(t *testing.T) {
	s := newStore(t)
	task := s.create(user, Draft{Title: "작업"})
	const kind, target = "Link a session, workspace, issue, pr, schedule or note.", "Name the target of the link in 1 to 1,024 bytes."
	const item = "Write an issue or a pull request as [host/]owner/name#12."
	for _, test := range []struct {
		link Link
		says string
	}{
		{Link{Target: "x"}, kind},
		{Link{Kind: "file", Target: "x"}, kind},
		{Link{Kind: "session", Target: "x", Role: "owner"}, kind},
		{Link{Kind: "pr"}, target},
		{Link{Kind: "pr", Target: strings.Repeat("x", maxTarget+1)}, target},
		{Link{Kind: "pr", Target: "a\x00b"}, target},
		{Link{Kind: "pr", Target: "\xff"}, target},
		{Link{Kind: "pr", Target: "12"}, item},
		{Link{Kind: "issue", Target: "owner/name"}, item},
		{Link{Kind: "issue", Target: "owner/name#0"}, item},
		{Link{Kind: "issue", Target: "owner/name#1\n"}, item},
		{Link{Kind: "issue", Target: "owner/name/x#1"}, item},
		{Link{Kind: "pr", Target: "../name#1"}, item},
		{Link{Kind: "pr", Target: "a@b.example/owner/name#1"}, item},
		{Link{Kind: "pr", Target: "example.org/owner/..#1"}, item},
		{Link{Kind: "pr", Target: "-option.example/owner/name#1"}, item},
		{Link{Kind: "pr", Target: "owner/..#1"}, item},
		{Link{Kind: "pr", Target: "https://github.com/owner/name/pull/1"}, item},
	} {
		s.unchanged(func() {
			_, err := s.Link(ctx, here, task.ID, user, test.link)
			refused(t, err, Invalid, test.says)
			_, err = s.Create(ctx, here, "ez-code", user, Draft{Title: "작업", Links: []Link{test.link}})
			refused(t, err, Invalid, test.says)
			_, err = s.CreateNote(ctx, here, "ez-code", user, NoteDraft{Title: "메모", Links: []Link{test.link}})
			refused(t, err, Invalid, test.says)
		})
	}
	var links []Link
	for i := range maxLinks + 1 {
		links = append(links, Link{Kind: "schedule", Target: fmt.Sprint(strings.Repeat("x", maxTarget-3), i), Label: strings.Repeat("이름", maxLabel)})
	}
	full := s.create(user, Draft{Title: "작업", Links: links[:maxLinks]})
	if label := full.Links[0].Label; label != strings.Repeat("이름", maxLabel)[:3*(maxLabel-1)]+"…" {
		t.Errorf("a long label becomes %q", label)
	}
	s.unchanged(func() {
		const says = "Take away a link first: there can be 50."
		_, err := s.Link(ctx, here, full.ID, user, links[maxLinks])
		refused(t, err, Limit, says)
		_, err = s.Create(ctx, here, "ez-code", user, Draft{Title: "작업", Links: links})
		refused(t, err, Limit, says)
	})
	must(s.Link(ctx, here, full.ID, user, Link{Kind: "schedule", Target: links[3].Target, Label: "다른 이름"}))(t) // no new one
}

func TestTexts(t *testing.T) {
	s := newStore(t)
	long := func(n int) string { return strings.Repeat("가", n) }
	body := strings.Repeat("a", maxBody)
	many := make([]string, maxCriteria+1)
	for i := range many {
		many[i] = "된다"
	}
	for _, test := range []struct {
		name string
		in   Draft
		kind string
		says string // "" when it is taken
	}{
		{"longest", Draft{Title: long(maxTitle), Body: body, Criteria: append(slices.Clone(many[:maxCriteria-1]), long(maxCriterion))}, "", ""},
		{"no title", Draft{}, Invalid, "Give a title."},
		{"title of spaces", Draft{Title: " \n\t\x07\u3000"}, Invalid, "Give a title."},
		{"long title", Draft{Title: long(maxTitle + 1)}, Invalid, "Shorten the title to 200 characters and put the rest into the text."},
		{"long body", Draft{Title: "작업", Body: body + "a"}, Invalid, "Shorten the text to 64 KiB."},
		{"many criteria", Draft{Title: "작업", Criteria: many}, Invalid, "Give at most 30 criteria."},
		{"empty criterion", Draft{Title: "작업", Criteria: []string{"된다", " "}}, Invalid, "Leave out the empty criterion or say what must hold."},
		{"long criterion", Draft{Title: "작업", Criteria: []string{long(maxCriterion + 1)}}, Invalid, "Shorten each criterion to 500 characters."},
		{"priority", Draft{Title: "작업", Priority: 2}, Invalid, "Use the priority low, normal or high."},
		{"lower priority", Draft{Title: "작업", Priority: -2}, Invalid, "Use the priority low, normal or high."},
	} {
		t.Run(test.name, func(t *testing.T) {
			s.t = t
			if test.says == "" {
				task := s.create(user, test.in)
				s.update(task, user, Change{Comment: long(maxComment)})
				return
			}
			s.unchanged(func() {
				_, err := s.Create(ctx, here, "ez-code", user, test.in)
				refused(t, err, test.kind, test.says)
			})
		})
	}
	s.t = t
	task := s.create(user, Draft{Title: "\u200b제어\x1b문자\u0085와\u2028줄", Body: "\x00널\xff 문자\r\n\r끝"})
	if task.Title != "\u200b제어 문자 와 줄" || task.Body != "널\uFFFD 문자\n\n끝" {
		t.Errorf("cleaned: %q, %q", task.Title, task.Body)
	}
	s.unchanged(func() {
		for text, says := range map[string]string{"": "Say something in the comment or leave it out.", " \n": "Say something in the comment or leave it out.",
			long(maxComment + 1): "Shorten the comment to 4,000 characters."} {
			_, err := s.Comment(ctx, here, task.ID, user, text)
			refused(t, err, Invalid, says)
		}
	})
	got := must(s.Comment(ctx, here, task.ID, user, "\n\n    코드\r\n둘째 줄\n \n"))(t)
	equal(t, "comment", got.History[1].Text, "    코드\n둘째 줄")
}

func TestDates(t *testing.T) {
	s := newStore(t)
	const day, order = "Write a date as YYYY-MM-DD and take a day that exists.", "Take a start date that is not after the due date."
	for _, test := range []struct{ starts, due, says string }{
		{"", "", ""},
		{"2028-02-29", "2028-02-29", ""},
		{"2000-02-29", "", ""},
		{"", "2026-12-31", ""},
		{"2026-02-29", "", day},
		{"", "2100-02-29", day},
		{"", "2026-04-31", day},
		{"", "2026-13-01", day},
		{"", "2026-00-10", day},
		{"2026-1-2", "", day},
		{"2026-01-02 ", "", day},
		{"2026/01/02", "", day},
		{"2026-01-02T00:00:00Z", "", day},
		{"내일", "", day},
		{"2026-12-25", "2026-12-24", order},
		{"9999-12-31", "0001-01-01", order},
	} {
		in := Draft{Title: "작업", Starts: test.starts, Due: test.due}
		if test.says == "" {
			if got := s.create(user, in); got.Starts != test.starts || got.Due != test.due {
				t.Errorf("%+v: %+v", test, got)
			}
			continue
		}
		s.unchanged(func() {
			_, err := s.Create(ctx, here, "ez-code", user, in)
			refused(t, err, Invalid, test.says)
		})
	}
	// Each is also checked against the one that is there already.
	task := s.create(user, Draft{Title: "작업", Starts: "2026-12-10", Due: "2026-12-20"})
	s.unchanged(func() {
		for _, in := range []Change{{Starts: ptr("2026-12-21")}, {Due: ptr("2026-12-09")}} {
			_, err := s.Update(ctx, here, task.ID, user, 0, in)
			refused(t, err, Invalid, order)
		}
	})
	if got := s.update(task, user, Change{Starts: ptr("2026-12-21"), Due: ptr("")}); got.Starts != "2026-12-21" || got.Due != "" {
		t.Errorf("both at once: %+v", got)
	}
}

func TestTooManyTasks(t *testing.T) {
	s := newStore(t)
	s.exec(`INSERT INTO tasks WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<?)
		SELECT i,?,i,'','done',0,'','',i,1,'user',0,0,i,0,0,'{}','' FROM n`, maxTasks, here)
	s.unchanged(func() {
		for _, by := range []Actor{user, bot} {
			_, err := s.Create(ctx, here, "ez-code", by, Draft{Title: "하나 더"})
			refused(t, err, Limit, "This project has 2,000 tasks and takes no more. Tell the user, who can delete some.")
		}
	})
	must(s.Create(ctx, there, "다른 프로젝트", user, Draft{Title: "다른 곳"}))(t)
}

// What each side writes pushes out only what counts for as much or for less.
func TestFullHistory(t *testing.T) {
	s := newStore(t)
	task := s.create(user, Draft{Title: "작업"})
	s.update(task, user, Change{Status: ptr(Doing), Comment: "사용자의 댓글"})
	check := func(what string, want map[string]int, next string) {
		t.Helper()
		history, sides := s.reload(task).History, map[string]int{}
		for _, e := range history {
			sides[e.Actor]++
		}
		equal(t, what, sides, want)
		equal(t, what, kinds(history[:4]), []string{"created ", "status ", "comment 사용자의 댓글", next})
	}
	run := func(text string) { t.Helper(); s.ran(task, text) }
	for i := range maxHistory {
		run(fmt.Sprint(i))
	}
	check("300 runs", map[string]int{User: 3, App: 297}, "run 3")
	for i := range 296 {
		must(s.Comment(ctx, here, task.ID, bot, fmt.Sprint(i)))(t)
	}
	check("with an agent", map[string]int{User: 3, Agent: 296, App: 1}, "run 299")
	s.update(task, bot, Change{Status: ptr(Review), Comment: "끝났다"}) // two at once: the last run and the oldest of an agent
	check("no more runs", map[string]int{User: 3, Agent: 297}, "comment 1")

	// ez-code finds nothing of its own to push out. What it does still happens.
	before := s.reload(task)
	run("새 실행")
	if got := s.update(task, app, Change{Status: ptr(Doing)}); got.Status != Doing || got.Updated == before.Updated {
		t.Errorf("after ez-code: %+v", got.Row)
	}
	equal(t, "the history after ez-code", s.reload(task).History, before.History)
	s.update(task, user, Change{Title: ptr("새 제목")})
	check("the user", map[string]int{User: 4, Agent: 296}, "comment 2")

	// Where only the user's entries are left an agent is refused.
	s.exec("UPDATE task_history SET actor='user', session='', kind='edited' WHERE actor='agent'")
	s.unchanged(func() {
		_, err := s.Update(ctx, here, task.ID, bot, 0, Change{Status: ptr(Review), Comment: "끝났다"})
		refused(t, err, Limit, "The history of this item is full of what the user did, which an agent cannot push out. Say it in your answer to the user instead.")
	})
	run("새 실행")
	check("only the user", map[string]int{User: 300}, "edited 2")
	s.exec("INSERT INTO task_history(item,at,actor,session,kind,detail) VALUES(?,0,'user','','edited','{}')", task.ID)
	run("새 실행") // also where more is stored than fits, as after a version with another limit
	check("more than fits", map[string]int{User: 301}, "edited 2")

	// The user pushes out their own at last, the comments after all else.
	s.update(task, user, Change{Status: ptr(Todo)})
	history := kinds(s.reload(task).History)
	equal(t, "the oldest two go", history[:3], []string{"created ", "comment 사용자의 댓글", "edited 3"})
	s.exec("UPDATE task_history SET kind='comment' WHERE kind='edited'")
	s.update(task, user, Change{Status: ptr(Held)}) // in place of the status before it
	s.update(task, user, Change{Comment: "마지막 댓글"}) // in place of this one
	s.update(task, user, Change{Comment: "정말 마지막"})
	history = kinds(s.reload(task).History)
	equal(t, "the oldest comment goes", slices.Concat(history[:2], history[298:]), []string{"created ", "comment 3", "comment 마지막 댓글", "comment 정말 마지막"})

	// A proposal stays one, whoever writes.
	task = s.create(bot, Draft{Title: "제안"})
	s.exec(`INSERT INTO task_history(item,at,actor,session,kind,detail) WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<?)
		SELECT ?,0,CASE WHEN i<3 THEN 'app' ELSE 'agent' END,'','run','{}' FROM n`, maxHistory-1, task.ID)
	run("실행")
	for range 3 { // the runs go, and then the agent's own
		must(s.Comment(ctx, here, task.ID, bot, "댓글"))(t)
	}
	must(s.Comment(ctx, here, task.ID, user, "댓글"))(t)
	if got := s.reload(task).History; len(got) != maxHistory || got[0].Kind != Proposed {
		t.Errorf("%d entries, the first %+v", len(got), got[0])
	}

	// A note has the same rules.
	n := s.note(user, NoteDraft{Title: "메모", Body: "글"})
	s.exec(`INSERT INTO task_history(item,at,actor,session,kind,detail) WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<?)
		SELECT ?,0,'user','','edited','{}' FROM n`, maxHistory-1, n.ID)
	s.unchanged(func() {
		if _, err := s.UpdateNote(ctx, here, n.ID, bot, 0, NoteChange{Append: "끝"}); err == nil {
			t.Error("an agent pushes out what the user did with a note")
		}
	})
	must(s.UpdateNote(ctx, here, n.ID, user, 0, NoteChange{Append: "끝"}))(t)
}

// The keys here are made up, and put together so that no scanner takes them
// for real ones.
var madeUp = "sk-" + strings.Repeat("Zz09", 8)

// What an agent writes loses the secrets in it and nothing else.
func TestKeys(t *testing.T) {
	for _, test := range []struct{ text, want string }{
		{"키는 " + madeUp + " 이다", "키는 <REDACTED> 이다"},
		{"DB는 postgres://app:hunter2@db/app 이다", "DB는 postgres://<REDACTED>@db/app 이다"},
		{"Authorization: Bearer hunter2hunter2, Basic dXNlcjpwYXNz", "Authorization: Bearer <REDACTED>, Basic <REDACTED>"},
		{"https://example.com/a?key=hunter2&sig=hunter2&page=2", "https://example.com/a?key=<REDACTED>&sig=<REDACTED>&page=2"},
		{"`DB_PASSWORD=hunter2 make`", "`DB_PASSWORD=<REDACTED> make`"},
	} {
		text := test.text
		bot.fromAgent(&text)
		if text != test.want {
			t.Errorf("%q becomes %q, want %q", test.text, text, test.want)
		}
		text = test.text
		user.fromAgent(&text)
		if text != test.text {
			t.Errorf("the text of the user becomes %q", text)
		}
	}
	for _, text := range []string{
		"token: see the wiki. The password is asked for by basic authentication, the secret stays in the vault.",
		"API_KEY=... 를 .env 에서 읽는다. Authorization: Bearer 헤더를 쓴다.",
		"커밋 210e6e7a3b1c9d8e7f6a5b4c3d2e1f0a9b8c7d6e, 파일 internal/tasks/store_test.go",
	} {
		got := text
		if bot.fromAgent(&got); got != text {
			t.Errorf("%q becomes %q", text, got)
		}
	}
}

// A character nobody sees does not get a key past that, whichever field it is in.
func TestKeysInDisguise(t *testing.T) {
	s := newStore(t)
	if task := s.create(user, Draft{Title: "작업 " + madeUp}); !strings.Contains(task.Title, madeUp) {
		t.Errorf("the user's title becomes %q", task.Title)
	}
	s.exec("DELETE FROM tasks")
	disguises := []string{"", "\x00", "\x07", "\u200b", "\u200d", "\ufe0f", "\u034f", "\U000e0041"}
	for i, c := range disguises { // behind a digit, where a variation selector could stay
		text := "열쇠 " + madeUp[:7] + c + madeUp[7:]
		task := s.create(bot, Draft{Title: text, Body: text, Criteria: []string{text}})
		s.update(task, bot, Change{Marks: []Mark{{ID: "c1", Note: text}}, Comment: text})
		must(s.Comment(ctx, here, task.ID, bot, text))(t)
		n := s.note(bot, NoteDraft{Title: text, Body: text})
		must(s.UpdateNote(ctx, here, n.ID, bot, 0, NoteChange{Title: ptr(text + " 2"), Body: ptr("새 글 " + text)}))(t)
		must(s.UpdateNote(ctx, here, n.ID, bot, 0, NoteChange{Append: text}))(t)
		all := s.dump()
		if strings.Contains(all, madeUp[7:]) || strings.Contains(all, madeUp[:7]) {
			t.Fatalf("with %q a key is stored:\n%s", c, all)
		}
		// Title, text, criterion and its note, twice more in the history, two comments, and three in the note.
		if got := strings.Count(all, "REDACTED"); got != 11*(i+1) {
			t.Errorf("with %q %d places are marked", c, got-11*i)
		}
	}
}

func TestVisible(t *testing.T) {
	for _, text := range []string{
		"가나다 \u1112\u1161\u11ab\u1100\u1173\u11af ㄱㅏㅎ \uffa1 한글\t탭\n둘째 줄",
		"👍🏽 🇰🇷 👩\u200d💻 👨\u200d👩\u200d👧\u200d👦 👁\ufe0f\u200d🗨\ufe0f 🏳\ufe0f\u200d🌈 ❤\ufe0f\u200d🔥 1\ufe0f\u20e3 #\ufe0f\u20e3 ☎\ufe0e ℹ\ufe0f ‼\ufe0f",
		"می\u200cخواهم PDF\u200cها क\u094d\u200dष",
	} {
		if got := visible(text); got != text {
			t.Errorf("%+q becomes %+q", text, got)
		}
	}
	for _, r := range "\x00\x07\r\x1b\x7f\u0085\u00ad\u034f\u061c\u115f\u1160\u17b4\u180b\u180c\u180d\u180e\u180f\u200b\u200c\u200d\u200e\u202e\u2060\u2066\u3164" +
		"\ufe00\ufe0e\ufe0f\ufeff\uffa0\U000e0001\U000e0041\U000e007f\U000e0100\U000e01ef" {
		for _, text := range []string{"글", "a", "1", " "} {
			if got := visible(string(r) + text + string(r) + text + string(r)); got != text+text {
				t.Errorf("%U stays in %+q", r, got)
			}
		}
	}
	for text, want := range map[string]string{
		"❤\ufe0f\ufe0f\ufe0e":     "❤\ufe0f",
		"👩\u200d\u200d💻":          "👩\u200d💻",
		"👩\u200d\u200b💻":          "👩💻",
		"👩\u200d 💻\u200d\n":       "👩 💻\n",
		"\u200d👩\U000e0100\u200d": "👩",
		"비밀\u200d번호":              "비밀번호",
		"\U0001f3f4\U000e0067\U000e0062\U000e0065\U000e006e\U000e0067\U000e007f": "\U0001f3f4", // the flag of England: its letters could be any text
	} {
		got := visible(text)
		if got != want {
			t.Errorf("%+q becomes %+q, want %+q", text, got, want)
		}
	}
}
