package tasks

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"

	"ez-code/internal/redact"
)

// Run is what a session is doing now or did last.
type Run struct {
	Working bool
	Started int64  // of the run under way
	Ended   int64  // of the last run, when none is under way; 0 when there was none
	Outcome string // of the last run
	Text    string // what went wrong with it
}

// given is an open task with the sessions it was given to.
type given struct {
	place, id, status string
	decided           int64
	sessions          []givenTo
}

type givenTo struct {
	key, label string
	heard      int64 // up to when the task knows of the runs of the session
}

// given reads the open tasks that were given to a session: all of them, or
// the one with an ID. A session that got one task after another works on the
// last one.
func (v view) given(id string) ([]given, error) {
	var out []given
	err := v.each(func(scan func(...any) error) error {
		var g given
		var s givenTo
		if err := scan(&g.place, &g.id, &g.status, &g.decided, &s.key, &s.label, &s.heard); err != nil {
			return err
		}
		if len(out) == 0 || out[len(out)-1].id != g.id {
			out = append(out, g)
		}
		last := &out[len(out)-1]
		last.sessions = append(last.sessions, s)
		return nil
	}, `SELECT t.place,t.id,t.status,t.decided,l.target,l.label,l.heard FROM task_links l JOIN tasks t ON t.id=l.item
		WHERE l.kind='session' AND l.role='assigned' AND t.status IN ('todo','doing','review') AND ?1 IN ('',t.id)
		AND NOT EXISTS (SELECT 1 FROM task_links o WHERE o.kind='session' AND o.target=l.target AND o.role='assigned' AND o.created>l.created)
		ORDER BY t.id,l.created,l.target`, id)
	return out, err
}

// news is what the sessions of a task tell it: the runs it has not heard of
// that are over, in the order they ended, and the status that follows. What
// the user or an agent decided after a run began or ended stands.
func (g given) news(runs map[string]Run) (over []givenTo, status string) {
	status = g.status
	working, began, ended := false, int64(0), int64(0)
	for _, s := range g.sessions {
		switch run := runs[s.key]; {
		case run.Working:
			working, began = true, max(began, run.Started)
		case run.Ended > s.heard:
			over, ended = append(over, s), max(ended, run.Ended)
		}
	}
	slices.SortStableFunc(over, func(a, b givenTo) int { return cmp.Compare(runs[a.key].Ended, runs[b.key].Ended) })
	switch {
	case working && began > g.decided:
		status = Doing
	case !working && ended > g.decided:
		status = Review
	}
	return over, status
}

// Follow brings the open tasks up to date with the sessions they were given
// to: one of them at work is doing, and when the last of them is through, the
// task is for the user to check. run says what a session does; false is for
// one nobody knows, which tells nothing. let is asked before a change and may
// refuse it, which ends this look at the tasks; what it returns is called when
// the change is made. Both are asked while nothing is locked.
//
// It goes by what is so and not by what happens, so that it finds after a
// restart what it missed.
func (s *Store) Follow(ctx context.Context, run func(session string) (Run, bool), let func() (func(), error)) error {
	open, err := view{ctx: ctx, q: s.db}.given("")
	if err != nil {
		return err
	}
	for _, g := range open {
		runs := map[string]Run{}
		for _, to := range g.sessions {
			if r, ok := run(to.key); ok {
				runs[to.key] = r
			}
		}
		if over, status := g.news(runs); len(over) == 0 && status == g.status {
			continue
		}
		done, err := let()
		if err != nil {
			return err
		}
		err = s.follow(ctx, g, runs)
		done()
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) follow(ctx context.Context, g given, runs map[string]Run) error {
	return s.write(ctx, g.place, Actor{Kind: App}, func(w *txn) (bool, error) {
		// The user may have changed the task since.
		now, err := w.given(g.id)
		if err != nil || len(now) == 0 {
			return false, err
		}
		over, status := now[0].news(runs)
		for _, to := range over {
			run := runs[to.key]
			if err := w.exec("UPDATE task_links SET heard=? WHERE item=? AND kind=? AND target=?", run.Ended, g.id, LinkSession, to.key); err != nil {
				return false, err
			}
			w.by.Session, w.by.Label = to.key, to.label
			// What went wrong comes from a program, and agents read it too.
			text := clip(redact.Secrets(oneLine(visible(run.Text))), maxRun)
			if err := w.say(g.id, Entry{Kind: "run", To: run.Outcome, Text: text}); err != nil {
				return false, err
			}
		}
		w.by.Session, w.by.Label = "", ""
		if status == now[0].status {
			return len(over) > 0, nil
		}
		t, err := w.task(g.id)
		if err != nil {
			return false, err
		}
		return w.update(&t, Change{Status: &status})
	})
}

// Retried is an open task whose failed checks go back to the session it was
// given to.
type Retried struct {
	Place, Task, Session string
	Since                int64 // when the session was given the task
}

// Retried lists those the user turned that on for, each with the session that
// has it now: the last one it was given to. As in Follow, a session works on
// the last task it was given.
func (s *Store) Retried(ctx context.Context) ([]Retried, error) {
	var out []Retried
	err := view{ctx: ctx, q: s.db}.each(func(scan func(...any) error) error {
		var r Retried
		err := scan(&r.Place, &r.Task, &r.Session, &r.Since)
		out = append(out, r)
		return err
	}, `SELECT t.place,t.id,l.target,l.created FROM task_links l JOIN tasks t ON t.id=l.item
		WHERE t.retry AND l.kind='session' AND l.role='assigned' AND t.status IN ('todo','doing','review')
		AND NOT EXISTS (SELECT 1 FROM task_links o WHERE o.kind='session' AND o.role='assigned' AND o.created>l.created AND (o.target=l.target OR o.item=l.item))
		ORDER BY t.id,l.target`)
	return out, err
}

// Tried adds to a task what became of its failed checks. time is the how
// manieth time they went back to the session, 0 for none.
func (s *Store) Tried(ctx context.Context, r Retried, time int, outcome, text string) error {
	return s.write(ctx, r.Place, Actor{Kind: App}, func(w *txn) (bool, error) {
		if _, err := w.task(r.Task); errors.Is(err, ErrNotFound) {
			return false, nil // deleted meanwhile
		} else if err != nil {
			return false, err
		}
		from := ""
		if time > 0 {
			from = strconv.Itoa(time)
		}
		return true, w.say(r.Task, Entry{Kind: "retry", From: from, To: outcome, Text: clip(oneLine(text), maxRun)})
	})
}

// Work is the folder of a Workspace with what goes on in it.
type Work struct {
	Directory string
	Sessions  []string // stored keys of those that work in the folder
}

// Checked is how a check of the user's went.
type Checked struct {
	Run, Name, Outcome string
}

// Check adds the outcome of a check to the tasks that are worked on where it
// ran.
func (s *Store) Check(ctx context.Context, place string, work Work, c Checked, let func() (func(), error)) error {
	return s.workedOn(ctx, place, work, let, func(w *txn, id string) (bool, error) {
		return true, w.say(id, Entry{Kind: "check", From: c.Run, To: c.Outcome, Text: clip(oneLine(c.Name), maxLabel)})
	})
}

// LinkWork ties what came out of the work in a folder, a pull request, to the
// tasks that are worked on there. One that has all the links it can have goes
// without.
func (s *Store) LinkWork(ctx context.Context, place string, work Work, link Link, let func() (func(), error)) error {
	link, err := link.check()
	if err != nil {
		return err
	}
	return s.workedOn(ctx, place, work, let, func(w *txn, id string) (bool, error) {
		t, err := w.task(id)
		if err != nil || t.link(link.Kind, link.Target) >= 0 || len(t.Links) >= maxLinks {
			return false, err
		}
		if err := w.setLinks(id, link); err != nil {
			return false, err
		}
		return true, w.say(id, Entry{Kind: "linked", To: link.Kind, Text: link.name()})
	})
}

// workedOn has add write to the open tasks that the work in a folder is about:
// those tied to the folder, and those whose sessions work in it. let is as in
// Follow, and is asked only when there is such a task.
func (s *Store) workedOn(ctx context.Context, place string, work Work, let func() (func(), error), add func(*txn, string) (bool, error)) error {
	sessions, err := json.Marshal(orNone(work.Sessions))
	if err != nil {
		return err
	}
	about := func(v view) (ids []string, err error) {
		err = v.each(func(scan func(...any) error) error {
			var id string
			err := scan(&id)
			ids = append(ids, id)
			return err
		}, `SELECT t.id FROM tasks t WHERE t.place=?1 AND t.status IN ('todo','doing','review') AND EXISTS (
			SELECT 1 FROM task_links l WHERE l.item=t.id AND (l.kind='workspace' AND l.target=?2
				OR t.status<>'todo' AND l.kind='session' AND l.role='assigned' AND l.target IN (SELECT value FROM json_each(?3))
				AND NOT EXISTS (SELECT 1 FROM task_links o WHERE o.kind='session' AND o.target=l.target AND o.role='assigned' AND o.created>l.created)))
			ORDER BY t.number`, place, work.Directory, string(sessions))
		return ids, err
	}
	if ids, err := about(view{ctx, s.db, place}); err != nil || len(ids) == 0 {
		return err
	}
	done, err := let()
	if err != nil {
		return err
	}
	defer done()
	return s.write(ctx, place, Actor{Kind: App}, func(w *txn) (bool, error) {
		ids, err := about(w.view)
		if err != nil {
			return false, err
		}
		some := false
		for _, id := range ids {
			added, err := add(w, id)
			if err != nil {
				return false, err
			}
			some = some || added
		}
		return some, nil
	})
}

// Named is a task by its number and title.
type Named struct {
	ID     string `json:"id"`
	Number int    `json:"number"`
	Title  string `json:"title"`
	Status string `json:"status" ts:"TaskRow['status']"`
}

// Linked finds the tasks that are tied to things of one kind: by target the
// one that was tied to it last, a closed one too.
func (s *Store) Linked(ctx context.Context, place, kind string, targets []string) (map[string]Named, error) {
	wanted, err := json.Marshal(orNone(targets))
	if err != nil {
		return nil, err
	}
	found := map[string]Named{}
	v := view{ctx, s.db, place}
	return found, v.each(func(scan func(...any) error) error {
		var target string
		var t Named
		err := scan(&target, &t.ID, &t.Number, &t.Title, &t.Status)
		found[target] = t
		return err
	}, `SELECT l.target,t.id,t.number,t.title,t.status FROM task_links l JOIN tasks t ON t.id=l.item
		WHERE t.place=? AND l.kind=? AND l.target IN (SELECT value FROM json_each(?)) ORDER BY l.created,t.number`, place, kind, string(wanted))
}

// Assignable refuses a task that nobody can be given.
func (t Task) Assignable() error {
	if t.Status == Done {
		return refuse(Limit, "완료한 작업은 다시 연 뒤에 맡길 수 있습니다.", "The user marked this task as done. Open it again first.")
	}
	return nil
}

// Assign gives a task to a session in the caller's transaction, which also
// holds what sends the work: there is no task that says it was given away and
// no work without its task. links are the session's, and those of what was
// made for it. A user's click and a schedule the user set both decide where
// the task stands. When the transaction is through, the caller says so.
func (s *Store) Assign(ctx context.Context, tx *sql.Tx, place, id string, by Actor, session Link, links ...Link) (Task, error) {
	session.Kind, session.Role = LinkSession, Assigned
	links, err := checkLinks(append([]Link{session}, links...))
	if err != nil {
		return Task{}, err
	}
	w := &txn{view: view{ctx, tx, place}, tx: tx, by: by, at: s.now().UnixMilli()}
	t, err := w.task(id)
	if err != nil {
		return Task{}, err
	}
	if err := t.Assignable(); err != nil {
		return Task{}, err
	}
	if err := w.makeRoom(t, links); err != nil {
		return Task{}, err
	}
	if err := w.setLinks(t.ID, links...); err != nil {
		return Task{}, err
	}
	// Of the tasks a session was given, it works on the latest.
	if err := w.exec("UPDATE task_links SET created=? WHERE item=? AND kind=? AND target=?", w.at, t.ID, LinkSession, links[0].Target); err != nil {
		return Task{}, err
	}
	var log []Entry
	if t.Status != Doing {
		log = append(log, *entered(t.Status, Doing))
		if err := w.become(&t, Doing, ""); err != nil {
			return Task{}, err
		}
		t.Revision++
	}
	log = append(log, Entry{Kind: "assigned", Text: links[0].Label})
	if err := w.exec("UPDATE tasks SET status=?,position=?,revision=?,updated=?,decided=? WHERE place=? AND id=?",
		t.Status, t.position, t.Revision, w.at, w.at, w.place, t.ID); err != nil {
		return Task{}, err
	}
	return t.Task, w.record(t.ID, log...)
}

// makeRoom sees to it that a task can have the links of an assignment too. A
// schedule brings a session with every run, and maybe a Worktree: there the
// oldest ones go.
func (w *txn) makeRoom(t stored, links []Link) error {
	over := len(t.Links) - maxLinks
	for _, l := range links {
		if t.link(l.Kind, l.Target) < 0 {
			over++
		}
	}
	if over <= 0 {
		return nil
	}
	var old []Link // the oldest first, as t has them
	for _, l := range t.Links {
		if (l.Kind == LinkSession || l.Kind == LinkWorkspace) && !slices.ContainsFunc(links, func(n Link) bool { return n.Kind == l.Kind && n.Target == l.Target }) {
			old = append(old, l)
		}
	}
	if w.by.Kind != App || len(old) < over {
		return tooManyLinks()
	}
	for _, l := range old[:over] {
		if err := w.exec("DELETE FROM task_links WHERE item=? AND kind=? AND target=?", t.ID, l.Kind, l.Target); err != nil {
			return err
		}
	}
	return nil
}
