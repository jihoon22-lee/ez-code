package tasks

import "context"

const (
	recentDone = 50  // done tasks a list ends with
	maxPage    = 200 // done tasks one call of Closed returns
)

// The open tasks in their order. Naming the statuses lets the index find them
// among many done ones.
const openTasks = `status IN ('review','doing','todo','held','proposed') ORDER BY CASE status
	WHEN 'review' THEN 0 WHEN 'doing' THEN 1 WHEN 'todo' THEN 2 WHEN 'held' THEN 3 ELSE 4 END, position`

// rows reads the tasks of the place a condition holds for, with their links.
func (v view) rows(condition string, args ...any) ([]Row, error) {
	out := []Row{}
	err := v.each(func(scan func(...any) error) error {
		r, _, err := scanRow(scan)
		out = append(out, r)
		return err
	}, "SELECT "+rowColumns+" FROM tasks WHERE place=? AND "+condition, append([]any{v.place}, args...)...)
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
	out := []NoteRow{}
	err := v.each(func(scan func(...any) error) error {
		n, err := scanNote(scan)
		out = append(out, n)
		return err
	}, "SELECT "+noteColumns+" FROM notes WHERE place=? ORDER BY pinned DESC, updated DESC, id", v.place)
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
func (s *Store) List(ctx context.Context, place string) (List, error) {
	l := List{Tasks: []Row{}, Notes: []NoteRow{}}
	err := s.read(ctx, place, func(v view) error {
		open, err := v.rows(openTasks)
		if err != nil {
			return err
		}
		done, err := v.closed(0, recentDone)
		if err != nil {
			return err
		}
		closed, err := v.number("SELECT count(*) FROM tasks WHERE place=? AND status='done'", place)
		if err != nil {
			return err
		}
		l.Tasks, l.Closed = append(open, done...), int(closed)
		l.Notes, err = v.notes()
		return err
	})
	return l, err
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
