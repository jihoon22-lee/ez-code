package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
)

// Callers translate session keys for the active Provider store. Neither they
// nor concurrent readers may change another response or the cached rows.
func copyList(in List) List {
	in.Tasks = slices.Clone(in.Tasks)
	in.Notes = slices.Clone(in.Notes)
	n := 0
	for i := range in.Tasks {
		n += len(in.Tasks[i].Links)
	}
	for i := range in.Notes {
		n += len(in.Notes[i].Links)
	}
	links := make([]Link, n)
	take := func(src []Link) []Link {
		n := copy(links, src)
		dst := links[:n:n]
		links = links[n:]
		return dst
	}
	for i := range in.Tasks {
		in.Tasks[i].Links = take(in.Tasks[i].Links)
	}
	for i := range in.Notes {
		in.Notes[i].Links = take(in.Notes[i].Links)
	}
	return in
}

func listSize(l List) int {
	size := 256 + cap(l.Tasks)*256 + cap(l.Notes)*192
	links := func(ls []Link) {
		size += cap(ls) * 96
		for _, link := range ls {
			size += len(link.Target) + len(link.Label) + len(link.Kind) + len(link.Role)
		}
	}
	for _, r := range l.Tasks {
		size += len(r.ID) + len(r.Title) + len(r.Starts) + len(r.Due)
		links(r.Links)
	}
	for _, r := range l.Notes {
		size += len(r.ID) + len(r.Title) + len(r.Excerpt)
		links(r.Links)
	}
	return size
}

// List returns a copy of one snapshot of the rows of a place.
func (s *Store) List(ctx context.Context, place string) (out List, err error) {
	err = s.read(ctx, place, func(v view) error {
		ver, err := v.version()
		if err != nil {
			return err
		}
		key := snapshotKey{place, "list"}
		last, release, err := s.cache.acquire(ctx, key, ver)
		if err != nil {
			return err
		}
		list, _ := last.value.(List)
		if release == nil {
			out = copyList(list)
			return nil
		}
		defer release()
		changes, err := v.changed(last.version, ver)
		if err != nil {
			return err
		}
		if changes == nil {
			list, err = v.list()
		} else {
			list, err = v.refreshList(list, changes)
		}
		if err != nil {
			return err
		}
		s.cache.put(key, ver, list, listSize(list))
		out = copyList(list)
		return nil
	})
	return
}

// Only reread the long columns and links of changed or newly visible items.
// Read the order from SQLite so moves, note pins, and the window of recent
// completions obey the same rules as a fresh list.
func (v view) refreshList(was List, changes map[string]bool) (List, error) {
	var open, done, notes string
	var list List
	if err := v.q.QueryRowContext(v.ctx, `SELECT
		(SELECT json_group_array(id) FROM (SELECT id FROM tasks WHERE place=?1 AND `+openTasks+`)),
		(SELECT json_group_array(id) FROM (SELECT id FROM tasks WHERE place=?1 AND status='done' ORDER BY closed DESC LIMIT ?2)),
		(SELECT json_group_array(id) FROM (SELECT id FROM notes WHERE place=?1 ORDER BY pinned DESC, updated DESC, id)),
		(SELECT count(*) FROM tasks WHERE place=?1 AND status='done')`, v.place, recentDone).Scan(&open, &done, &notes, &list.Closed); err != nil {
		return List{}, err
	}
	var err error
	list.Tasks, err = reorder([]string{open, done}, was.Tasks, changes, func(r Row) string { return r.ID }, func(missing string) ([]Row, error) {
		return v.taskRows(selectedItems, missing)
	})
	if err != nil {
		return List{}, err
	}
	list.Notes, err = reorder([]string{notes}, was.Notes, changes, func(r NoteRow) string { return r.ID }, func(missing string) ([]NoteRow, error) {
		return v.noteRows(selectedItems, missing)
	})
	return list, err
}

func reorder[T any](groups []string, was []T, changes map[string]bool, key func(T) string, load func(string) ([]T, error)) ([]T, error) {
	old := make(map[string]int, len(was))
	for i, r := range was {
		old[key(r)] = i
	}
	out := make([]T, 0, len(was))
	missing := map[string]int{}
	var ids []string
	for _, raw := range groups {
		if err := json.Unmarshal([]byte(raw), &ids); err != nil {
			return nil, err
		}
		for _, id := range ids {
			if i, ok := old[id]; ok && !changes[id] {
				out = append(out, was[i])
			} else {
				missing[id] = len(out)
				var empty T
				out = append(out, empty)
			}
		}
	}
	if len(missing) == 0 {
		return out, nil
	}
	raw, err := json.Marshal(missing)
	if err != nil {
		return nil, err
	}
	loaded, err := load(string(raw))
	if err != nil {
		return nil, err
	}
	for _, r := range loaded {
		id := key(r)
		i, ok := missing[id]
		if !ok {
			return nil, errors.New("unexpected item in work snapshot")
		}
		out[i] = r
		delete(missing, id)
	}
	if len(missing) != 0 {
		return nil, errors.New("incomplete work snapshot")
	}
	return out, nil
}
