package tasks

import (
	"context"
	"encoding/json"
)

const (
	recentDone = 50  // done tasks a list ends with
	maxPage    = 200 // done tasks one call of Closed returns
)

// The open tasks in their order. Naming the statuses lets the index find them
// among many done ones.
const openOrder = `CASE status
	WHEN 'review' THEN 0 WHEN 'doing' THEN 1 WHEN 'todo' THEN 2 WHEN 'held' THEN 3 ELSE 4 END, position`
const openTasks = `status IN ('review','doing','todo','held','proposed') ORDER BY ` + openOrder

// rows reads the tasks of the place a condition holds for, with their links.
func (v view) rows(condition string, args ...any) ([]Row, error) {
	return v.taskRows("place=? AND "+condition, args...)
}

// The + keeps SQLite from choosing the place index and reading every long
// body to look up a few IDs. The place check still applies to every result.
const selectedItems = "+place=? AND id IN (SELECT key FROM json_each(?))"

func (v view) taskRows(condition string, args ...any) ([]Row, error) {
	out := []Row{}
	err := v.each(func(scan func(...any) error) error {
		r, _, err := scanRow(scan)
		out = append(out, r)
		return err
	}, "SELECT "+rowColumns+" FROM tasks WHERE "+condition, append([]any{v.place}, args...)...)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(out))
	for i, r := range out {
		ids[i] = r.ID
	}
	links, err := v.links(ids...)
	for i, r := range out {
		out[i].Links = orNone(links[r.ID])
	}
	return out, err
}

func (v view) notes() ([]NoteRow, error) {
	return v.noteRows("place=? ORDER BY pinned DESC, updated DESC, id")
}

func (v view) noteRows(condition string, args ...any) ([]NoteRow, error) {
	out := []NoteRow{}
	err := v.each(func(scan func(...any) error) error {
		n, err := scanNote(scan)
		out = append(out, n)
		return err
	}, "SELECT "+noteColumns+" FROM notes WHERE "+condition, append([]any{v.place}, args...)...)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(out))
	for i, n := range out {
		ids[i] = n.ID
	}
	links, err := v.links(ids...)
	for i, n := range out {
		out[i].Links = orNone(links[n.ID])
	}
	return out, err
}

func (v view) closed(before int64, limit int) ([]Row, error) {
	if before <= 0 {
		return v.rows("status='done' ORDER BY closed DESC LIMIT ?", limit)
	}
	return v.rows("status='done' AND closed<? ORDER BY closed DESC LIMIT ?", before, limit)
}

// List reads what a place holds: its open tasks, by status in the order
// review, doing, todo, held, proposed and in each as the user ordered them,
// then the last ones done, and its notes.
func (v view) list() (List, error) {
	open, err := v.rows(openTasks)
	if err != nil {
		return List{}, err
	}
	done, err := v.closed(0, recentDone)
	if err != nil {
		return List{}, err
	}
	closed, err := v.number("SELECT count(*) FROM tasks WHERE place=? AND status='done'", v.place)
	if err != nil {
		return List{}, err
	}
	notes, err := v.notes()
	return List{Tasks: append(open, done...), Closed: int(closed), Notes: notes}, err
}

// Closed reads tasks that were done before a time, newest first: the closed of
// the last one a list shows. 0 begins with the newest.
func (s *Store) Closed(ctx context.Context, place string, before int64, limit int) ([]Row, error) {
	if limit <= 0 || limit > maxPage {
		limit = maxPage
	}
	out := []Row{}
	err := s.read(ctx, place, func(v view) (err error) {
		out, err = v.closed(before, limit)
		return err
	})
	return out, err
}

// LinkedTo finds the tasks of all places that are linked to something.
func (s *Store) LinkedTo(ctx context.Context, kind, target string) ([]Ref, error) {
	out := []Ref{}
	err := view{ctx: ctx, q: s.db}.each(func(scan func(...any) error) error {
		var r Ref
		err := scan(&r.Place, &r.ID, &r.Number, &r.Title, &r.Status, &r.Role)
		out = append(out, r)
		return err
	}, `SELECT t.place,t.id,t.number,t.title,t.status,l.role FROM task_links l JOIN tasks t ON t.id=l.item
		WHERE l.kind=? AND l.target=? ORDER BY t.place,t.number`, kind, target)
	return out, err
}

// Five rows per section and eight recent choices in the widest session
// menu. Include every open task linked to a listed session, so hiding a
// session's own tasks never hides the next available choice too.
const overviewTasks = `+place=?1 AND id IN (
	WITH linked AS MATERIALIZED (
		SELECT item FROM task_links WHERE kind='session' AND target IN (SELECT value FROM json_each(?2))
	), remaining AS MATERIALIZED (
		SELECT id, status, priority, position, due, updated FROM tasks
		WHERE place=?1 AND status IN ('todo','doing','review','proposed') AND id NOT IN linked
	)
	SELECT item FROM linked
	UNION ALL SELECT id FROM (SELECT id FROM remaining WHERE status='review' ORDER BY position LIMIT 5)
	UNION ALL SELECT id FROM (SELECT id FROM remaining WHERE status='proposed' ORDER BY position LIMIT 5)
	UNION ALL SELECT id FROM (SELECT id FROM remaining WHERE status IN ('todo','doing') AND due<>'' AND due<=?3
		ORDER BY due,priority DESC,` + openOrder + ` LIMIT 5)
	UNION ALL SELECT id FROM (SELECT id FROM remaining WHERE status IN ('todo','doing','review')
		ORDER BY updated DESC,` + openOrder + ` LIMIT 8)
) AND status<>'done' ORDER BY ` + openOrder

// Overview reads only the rows used before opening a tool. Dates are
// calendar days in the reader's time zone. Counts and rows share a snapshot.
func (s *Store) Overview(ctx context.Context, place, today string, sessions []string) (List, error) {
	known, err := json.Marshal(sessions)
	if err != nil {
		return List{}, err
	}
	list := List{Notes: []NoteRow{}}
	err = s.read(ctx, place, func(v view) error {
		if err := v.q.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE status IN ('review','proposed')),
			count(*) FILTER (WHERE status IN ('todo','doing') AND due<>'' AND due<=?),
			count(*) FILTER (WHERE status='done') FROM tasks WHERE place=?`, today, place).
			Scan(&list.OmittedReview, &list.OmittedDue, &list.Closed); err != nil {
			return err
		}
		live, err := v.taskRows(overviewTasks, string(known), today)
		if err != nil {
			return err
		}
		list.Tasks = live
		for _, row := range live {
			switch row.Status {
			case Review, Proposed:
				list.OmittedReview--
			case Doing, Todo:
				if row.Due != "" && row.Due <= today {
					list.OmittedDue--
				}
			}
		}
		return nil
	})
	return list, err
}
