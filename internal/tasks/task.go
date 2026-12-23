package tasks

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"

	"ez-code/internal/redact"
)

// stored is a task with what only the store knows of it.
type stored struct {
	Task
	position int64
	decided  int64 // when the user or an agent last gave it its status
	list     checklist
}

const rowColumns = "id,number,title,status,priority,starts,due,octet_length(body)>0,author,revision,created,updated,closed,criteria"

// scanRow reads rowColumns, and more columns behind them.
func scanRow(scan func(...any) error, more ...any) (Row, checklist, error) {
	r, raw := Row{Links: []Link{}}, ""
	if err := scan(append([]any{&r.ID, &r.Number, &r.Title, &r.Status, &r.Priority, &r.Starts, &r.Due, &r.HasBody,
		&r.Author, &r.Revision, &r.Created, &r.Updated, &r.Closed, &raw}, more...)...); err != nil {
		return Row{}, checklist{}, err
	}
	list, err := readChecklist(raw)
	r.Total, r.Met = len(list.Items), list.met()
	return r, list, err
}

// taskKey is the column that holds what a task is called by, and its value: a
// number as in 12 or #12, else the ID.
func taskKey(ref string) (column string, key any) {
	ref = strings.TrimSpace(ref)
	if n, err := strconv.ParseUint(strings.TrimPrefix(ref, "#"), 10, 32); err == nil {
		return "number", int64(n)
	}
	return "id", ref
}

// task reads a task with its links and its history.
func (v view) task(ref string) (stored, error) {
	column, key := taskKey(ref)
	var t stored
	var err error
	row := v.q.QueryRowContext(v.ctx, "SELECT "+rowColumns+",body,position,decided FROM tasks WHERE place=? AND "+column+"=?", v.place, key)
	if t.Row, t.list, err = scanRow(row.Scan, &t.Body, &t.position, &t.decided); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = ErrNotFound
		}
		return stored{}, err
	}
	links, err := v.links(t.ID)
	if err != nil {
		return stored{}, err
	}
	history, err := v.history(t.ID)
	if err != nil {
		return stored{}, err
	}
	t.Criteria, t.Links, t.History = t.list.Items, orNone(links[t.ID]), orNone(history[t.ID])
	return t, nil
}

// Task reads one task. ref is its ID or its number, as in 12 or #12.
func (s *Store) Task(ctx context.Context, place, ref string) (Task, error) {
	var t stored
	err := s.read(ctx, place, func(v view) (err error) {
		t, err = v.task(ref)
		return err
	})
	return t.Task, err
}

// changeTask runs f on one task in a transaction and returns the task as it is
// then. f reports whether it changed anything.
func (s *Store) changeTask(ctx context.Context, place, ref string, by Actor, f func(*txn, *stored) (bool, error)) (Task, error) {
	var t stored
	err := s.write(ctx, place, by, func(w *txn) (changed bool, err error) {
		if t, err = w.task(ref); err != nil {
			return false, err
		}
		id := t.ID
		if changed, err = f(w, &t); err != nil || !changed {
			return false, err
		}
		t, err = w.task(id)
		return true, err
	})
	if err != nil {
		return Task{}, err
	}
	return t.Task, nil
}

// check cleans a draft and makes it what by may create.
func (in Draft) check(by Actor) (Draft, checklist, error) {
	fail := func(err error) (Draft, checklist, error) { return Draft{}, checklist{}, err }
	switch {
	case by.Kind == Agent && (in.Starts != "" || in.Due != "" || len(in.Links) > 0):
		return fail(refuse(Forbidden, "날짜와 연결은 사용자만 정할 수 있습니다.", "Leave out dates and links, the user sets them. Name a date in the text if it matters."))
	case by.Kind == Agent:
		in.Status = Proposed
		in.Criteria = slices.Clone(in.Criteria)
		by.fromAgent(&in.Title, &in.Body)
		for i := range in.Criteria {
			by.fromAgent(&in.Criteria[i])
		}
		if by.Session != "" {
			in.Links = []Link{{Kind: LinkSession, Target: by.Session, Label: by.Label}}
		}
	case by.Kind != User:
		return fail(refuse(Forbidden, "작업은 사용자와 에이전트만 만들 수 있습니다.", "Only the user and agents create tasks."))
	case in.Status == "":
		in.Status = Todo
	case in.Status != Todo && in.Status != Doing && in.Status != Held:
		return fail(refuse(Invalid, "새 작업은 할 일, 진행 중, 보류 가운데 하나로 시작해야 합니다.", "Start a new task as todo, doing or held."))
	}
	var err error
	if in.Title, err = checkTitle(in.Title); err != nil {
		return fail(err)
	}
	if in.Body, err = checkBody(in.Body); err != nil {
		return fail(err)
	}
	if err = checkPriority(in.Priority); err != nil {
		return fail(err)
	}
	if err = checkDates(in.Starts, in.Due); err != nil {
		return fail(err)
	}
	if in.Links, err = checkLinks(in.Links); err != nil {
		return fail(err)
	}
	list, err := newChecklist(in.Criteria)
	return in, list, err
}

// Create makes a task. One of the user is to be done; one of an agent is a
// proposal, linked to the agent's session. name is what the Project is called
// now, for the export.
func (s *Store) Create(ctx context.Context, place, name string, by Actor, in Draft) (Task, error) {
	in, list, err := in.check(by)
	if err != nil {
		return Task{}, err
	}
	var t stored
	err = s.write(ctx, place, by, func(w *txn) (bool, error) {
		if err := w.roomForTask(); err != nil {
			return false, err
		}
		if err := w.enter(name); err != nil {
			return false, err
		}
		number, err := w.number("UPDATE task_places SET next=next+1 WHERE place=? RETURNING next-1", w.place)
		if err != nil {
			return false, err
		}
		position, _, err := w.placeOf(stored{}, in.Status, "")
		if err != nil {
			return false, err
		}
		id := newID("tsk_")
		if err := w.exec(`INSERT INTO tasks(id,place,number,title,status,priority,starts,due,position,revision,author,created,updated,closed,decided,criteria,body)
			VALUES(?,?,?,?,?,?,?,?,?,1,?,?,?,0,?,?,?)`, id, w.place, number, in.Title, in.Status, in.Priority, in.Starts, in.Due, position,
			by.Kind, w.at, w.at, w.at, list.String(), in.Body); err != nil {
			return false, err
		}
		if err := w.setLinks(id, in.Links...); err != nil {
			return false, err
		}
		kind := "created"
		if in.Status == Proposed {
			kind = "proposed"
		}
		if err := w.record(id, Entry{Kind: kind}); err != nil {
			return false, err
		}
		t, err = w.task(id)
		return true, err
	})
	if err != nil {
		return Task{}, err
	}
	return t.Task, nil
}

// roomForTask refuses one task too many.
func (w *txn) roomForTask() error {
	if n, err := w.number("SELECT count(*) FROM tasks WHERE place=?", w.place); err != nil {
		return err
	} else if n >= maxTasks {
		return refuse(Limit, "한 프로젝트에 작업은 2,000개까지 둘 수 있습니다.",
			"This project has 2,000 tasks and takes no more. Tell the user, who can delete some.")
	}
	if w.by.Kind != Agent {
		return nil
	}
	if n, err := w.number("SELECT count(*) FROM tasks WHERE place=? AND status='proposed'", w.place); err != nil {
		return err
	} else if n >= maxProposals {
		return refuse(Limit, "사용자가 아직 정하지 않은 제안이 20개라서 더 제안할 수 없습니다.",
			"20 proposals wait for the user already. Do not add one: name the work in your answer to the user.")
	}
	return nil
}

// allowed refuses what by may not change of any task.
func (in Change) allowed(by Actor) error {
	edits := in.Title != nil || in.Body != nil || in.Priority != nil || in.Starts != nil || in.Due != nil || in.Criteria != nil
	switch {
	case by.Kind == User:
		return nil
	case by.Kind == Agent && edits:
		return refuse(Forbidden, "제목, 본문, 우선순위, 날짜와 완료 조건은 사용자만 바꿀 수 있습니다.",
			"Only the user changes the title, text, priority, dates and criteria of a task. Say in a comment what should change.")
	case by.Kind == Agent && in.Move != nil:
		return refuse(Forbidden, "작업의 순서는 사용자만 바꿀 수 있습니다.",
			"Only the user orders the tasks. Say in a comment what should come first.")
	case by.Kind == Agent, by.Kind == App && !edits && in.Move == nil && in.Marks == nil && in.Comment == "":
		return nil
	}
	return refuse(Forbidden, "작업은 사용자와 에이전트만 바꿀 수 있습니다.", "Only the user and agents change tasks.")
}

// goes reports whether by takes a task from one status to another. ez-code
// follows a run and must not get in the way of what the user decided, so that
// what it may not do is no failure.
func goes(by Actor, from, to string) (bool, error) {
	running := from == Todo || from == Doing || from == Review
	switch {
	case by.Kind == App:
		return from != to && running && (to == Doing || to == Review), nil
	case by.Kind == Agent && to == Done:
		return false, refuse(Forbidden, "완료 처리는 사용자만 할 수 있습니다.",
			"Only the user marks a task as done. Set the status to review when the work is finished.")
	case by.Kind == Agent && from == Proposed:
		return false, refuse(Forbidden, "제안을 받아들이는 것은 사용자만 할 수 있습니다.",
			"The user has not accepted this proposal, so its status stays. Say in a comment what the user should know.")
	case by.Kind == Agent && from == Done:
		return false, refuse(Forbidden, "완료된 작업을 다시 여는 것은 사용자만 할 수 있습니다.",
			"The user marked this task as done, so its status stays. Say in a comment what is left, or propose a new task.")
	case to != Proposed && to != Todo && to != Doing && to != Review && to != Done && to != Held:
		return false, refuse(Invalid, "작업의 상태가 올바르지 않습니다.", "Use the status todo, doing, review or held.")
	case to == Proposed && from != Proposed:
		return false, refuse(Invalid, "작업을 다시 제안으로 되돌릴 수 없습니다.", "A task does not become a proposal again. Use the status held.")
	}
	return from != to, nil
}

// Update changes a task. revision is the one the change was made from; when
// the task has another one by now, the error is ErrConflict. 0 takes the task
// as it is. Agents and ez-code itself change less than the user: what they may
// not is a *Refusal, but a status ez-code may not set is quietly left. A task
// an agent changes is linked to the agent's session.
func (s *Store) Update(ctx context.Context, place, ref string, by Actor, revision int64, in Change) (Task, error) {
	if err := in.allowed(by); err != nil {
		return Task{}, err
	}
	in.Marks = slices.Clone(in.Marks)
	by.fromAgent(&in.Comment)
	for i := range in.Marks {
		by.fromAgent(&in.Marks[i].Note)
	}
	return s.changeTask(ctx, place, ref, by, func(w *txn, t *stored) (bool, error) {
		if revision != 0 && revision != t.Revision {
			return false, ErrConflict
		}
		return w.update(t, in)
	})
}

func (w *txn) update(t *stored, in Change) (bool, error) {
	log, err := w.edit(t, in)
	if err != nil {
		return false, err
	}
	if len(in.Marks) > maxCriteria {
		return false, tooManyCriteria()
	}
	for _, m := range in.Marks {
		e, err := t.list.mark(w.by, m, w.at)
		if err != nil {
			return false, err
		}
		if e != nil {
			log = append(log, *e)
		}
	}
	moved, entered, err := w.move(t, in)
	if err != nil {
		return false, err
	}
	if entered != nil {
		log = append(log, *entered)
		if w.by.Kind != App {
			t.decided = w.at
		}
	}
	if len(log) > 0 {
		t.Revision++
	}
	if strings.TrimSpace(in.Comment) != "" {
		text, err := checkComment(in.Comment)
		if err != nil {
			return false, err
		}
		log = append(log, Entry{Kind: "comment", Text: text})
	}
	if len(log) == 0 && !moved {
		return false, nil
	}
	if len(log) > 0 {
		t.Updated = w.at
	}
	if err := w.exec(`UPDATE tasks SET title=?,body=?,criteria=?,status=?,priority=?,starts=?,due=?,position=?,revision=?,updated=?,closed=?,decided=?
		WHERE place=? AND id=?`, t.Title, t.Body, t.list.String(), t.Status, t.Priority, t.Starts, t.Due, t.position, t.Revision, t.Updated, t.Closed,
		t.decided, w.place, t.ID); err != nil {
		return false, err
	}
	if err := w.linkSession(t); err != nil {
		return false, err
	}
	return true, w.record(t.ID, log...)
}

// linkSession links a task to the session of the agent that changes it, so
// that it is found from there. A link they have already stays as it is, and
// without room for one the task does without: the history names the session
// in any case, which is also why it does not tell of the link.
func (w *txn) linkSession(t *stored) error {
	if w.by.Kind != Agent || w.by.Session == "" || len(t.Links) >= maxLinks || t.link(LinkSession, w.by.Session) >= 0 {
		return nil
	}
	link, err := Link{Kind: LinkSession, Target: w.by.Session, Label: w.by.Label}.check()
	if err != nil {
		return nil // no refusal of a change that is right itself
	}
	return w.setLinks(t.ID, link)
}

// edit does the part of a change only the user makes: what the task says.
func (w *txn) edit(t *stored, in Change) ([]Entry, error) {
	var log []Entry
	var fields []string
	note := func(field string, changed bool) {
		if changed {
			fields = append(fields, field)
		}
	}
	old := t.Row
	if in.Title != nil {
		title, err := checkTitle(*in.Title)
		if err != nil {
			return nil, err
		}
		t.Title = title
		note("title", title != old.Title)
	}
	if in.Body != nil {
		body, err := checkBody(*in.Body)
		if err != nil {
			return nil, err
		}
		note("body", body != t.Body)
		t.Body = body
	}
	if in.Priority != nil {
		if err := checkPriority(*in.Priority); err != nil {
			return nil, err
		}
		t.Priority = *in.Priority
		note("priority", t.Priority != old.Priority)
	}
	if in.Starts != nil || in.Due != nil {
		if in.Starts != nil {
			t.Starts = *in.Starts
		}
		if in.Due != nil {
			t.Due = *in.Due
		}
		if err := checkDates(t.Starts, t.Due); err != nil {
			return nil, err
		}
		note("starts", t.Starts != old.Starts)
		note("due", t.Due != old.Due)
	}
	if in.Criteria != nil {
		list, marks, changed, err := t.list.replace(*in.Criteria, w.at)
		if err != nil {
			return nil, err
		}
		t.list, log = list, marks
		note("criteria", changed)
	}
	if len(fields) > 0 {
		log = append([]Entry{{Kind: "edited", Text: strings.Join(fields, ",")}}, log...)
	}
	return log, nil
}

// move gives the task the status and the place a change asks for. It returns
// what the history tells of a new status, nil when there is none.
func (w *txn) move(t *stored, in Change) (moved bool, log *Entry, err error) {
	from, to, before := t.Status, t.Status, ""
	if in.Status != nil {
		to = *in.Status
	}
	if in.Move != nil {
		if before = in.Move.Before; in.Move.Status != "" {
			to = in.Move.Status
		}
		if in.Status != nil && *in.Status != to {
			return false, nil, refuse(Invalid, "작업을 옮길 자리와 상태가 서로 다릅니다.", "Give the same status twice or only once.")
		}
	}
	if in.Status != nil || to != from {
		goes, err := goes(w.by, from, to)
		if err != nil {
			return false, nil, err
		}
		if goes {
			return true, entered(from, to), w.become(t, to, before)
		}
	}
	if in.Move == nil {
		return false, nil, nil
	}
	t.position, moved, err = w.placeOf(*t, to, before)
	return moved, nil, err
}

// entered is what the history tells of a new status.
func entered(from, to string) *Entry {
	if from == Proposed {
		return &Entry{Kind: "accepted", From: from, To: to}
	}
	return &Entry{Kind: "status", From: from, To: to}
}

// become gives a task another status and its place among those that have it.
func (w *txn) become(t *stored, status, before string) (err error) {
	if t.position, _, err = w.placeOf(*t, status, before); err != nil {
		return err
	}
	t.Status, t.Closed = status, 0
	if status == Done {
		t.Closed, err = w.closing()
	}
	return err
}

// closing is when a task that is done now was done. No two of a place have the
// same time: a page of done tasks ends with one, and the next page goes on
// before it.
func (w *txn) closing() (int64, error) {
	at := w.at
	err := w.each(func(scan func(...any) error) error {
		var taken int64
		err := scan(&taken)
		if taken == at {
			at++
		}
		return err
	}, "SELECT closed FROM tasks WHERE place=? AND status='done' AND closed>=? ORDER BY closed", w.place, w.at)
	return at, err
}

// Delete removes a task with its links and its history. Its number is not
// given again.
func (s *Store) Delete(ctx context.Context, place, ref string, by Actor) error {
	if by.Kind != User {
		return refuse(Forbidden, "작업은 사용자만 지울 수 있습니다.", "Only the user deletes tasks. Say in a comment why this one is not needed.")
	}
	return s.write(ctx, place, by, func(w *txn) (bool, error) {
		t, err := w.task(ref)
		if err != nil {
			return false, err
		}
		return true, w.remove("tasks", t.ID)
	})
}

// Comment adds a comment to a task.
func (s *Store) Comment(ctx context.Context, place, ref string, by Actor, text string) (Task, error) {
	by.fromAgent(&text)
	if _, err := checkComment(text); err != nil {
		return Task{}, err
	}
	return s.Update(ctx, place, ref, by, 0, Change{Comment: text})
}

// Record writes into a task's history what ez-code did with it: that it was
// assigned to a session, whose title is the text, or how a run went.
func (s *Store) Record(ctx context.Context, place, ref string, by Actor, kind, text string) error {
	switch {
	case by.Kind != App:
		return refuse(Forbidden, "이 기록은 ez-code만 남길 수 있습니다.", "Only ez-code writes this. Add a comment.")
	case kind == "run":
		// How a run went can be the text of an error.
		text = clip(redact.Secrets(oneLine(text)), maxRun)
	case kind == "assigned":
		text = clip(oneLine(text), maxLabel)
	default:
		return refuse(Invalid, "작업에 남길 수 없는 기록입니다.", "Record assigned or run.")
	}
	_, err := s.changeTask(ctx, place, ref, by, func(w *txn, t *stored) (bool, error) {
		return true, w.say(t.ID, Entry{Kind: kind, Text: text})
	})
	return err
}

// say adds to the history of a task that did not itself change.
func (w *txn) say(id string, e Entry) error {
	if err := w.exec("UPDATE tasks SET updated=? WHERE place=? AND id=?", w.at, w.place, id); err != nil {
		return err
	}
	return w.record(id, e)
}

// Link ties a task to something. A link it has already gets the new label and
// role, of which the history says nothing.
func (s *Store) Link(ctx context.Context, place, ref string, by Actor, link Link) (Task, error) {
	if err := mayLink(by); err != nil {
		return Task{}, err
	}
	link, err := link.check()
	if err != nil {
		return Task{}, err
	}
	return s.changeTask(ctx, place, ref, by, func(w *txn, t *stored) (bool, error) {
		if i := t.link(link.Kind, link.Target); i >= 0 {
			if t.Links[i].Label == link.Label && t.Links[i].Role == link.Role {
				return false, nil
			}
			return true, w.setLinks(t.ID, link)
		}
		if len(t.Links) >= maxLinks {
			return false, tooManyLinks()
		}
		if err := w.setLinks(t.ID, link); err != nil {
			return false, err
		}
		return true, w.say(t.ID, Entry{Kind: "linked", To: link.Kind, Text: link.name()})
	})
}

// Unlink takes a link away. A task that does not have it stays as it is.
func (s *Store) Unlink(ctx context.Context, place, ref string, by Actor, kind, target string) (Task, error) {
	if err := mayLink(by); err != nil {
		return Task{}, err
	}
	return s.changeTask(ctx, place, ref, by, func(w *txn, t *stored) (bool, error) {
		i := t.link(kind, target)
		if i < 0 {
			return false, nil
		}
		if err := w.exec("DELETE FROM task_links WHERE item=? AND kind=? AND target=?", t.ID, kind, target); err != nil {
			return false, err
		}
		return true, w.say(t.ID, Entry{Kind: "unlinked", To: kind, Text: t.Links[i].name()})
	})
}

func mayLink(by Actor) error {
	if by.Kind == User || by.Kind == App {
		return nil
	}
	return refuse(Forbidden, "작업의 연결은 사용자만 바꿀 수 있습니다.", "Only the user links tasks. Name the issue, pull request or session in a comment.")
}

func (r Row) link(kind, target string) int {
	return slices.IndexFunc(r.Links, func(l Link) bool { return l.Kind == kind && l.Target == target })
}

// name is what the history calls a link once it is gone. The key of a session
// says nothing to anybody.
func (l Link) name() string {
	if l.Label == "" && l.Kind != LinkSession {
		return clip(oneLine(l.Target), maxLabel)
	}
	return l.Label
}
