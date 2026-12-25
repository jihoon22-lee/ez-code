package tasks

import (
	"cmp"
	"encoding/json"
	"slices"
	"sync"
)

// A document keeps the original fields apart. A word cannot span fields,
// and an excerpt always uses the original text. Fold only documents which
// actually need a case-insensitive comparison; the result is immutable.
type document struct {
	Hit
	updated int64
	texts   []string
	once    sync.Once
	lower   []string
}

func (d *document) fields(cased bool) []string {
	if !cased {
		return d.texts
	}
	d.once.Do(func() {
		d.lower = make([]string, len(d.texts))
		for i, s := range d.texts {
			d.lower[i] = fold(s)
		}
	})
	return d.lower
}

// eachDocument streams the same rows in a cold scan and an oversized one.
func (v view) eachDocument(notes bool, changed map[string]bool, add func(*document) error) error {
	condition := " WHERE place=?"
	args := []any{v.place}
	if changed != nil {
		raw, err := json.Marshal(changed)
		if err != nil {
			return err
		}
		condition = " WHERE " + selectedItems
		args = append(args, string(raw))
	}
	if notes {
		return v.each(func(scan func(...any) error) error {
			d := &document{Hit: Hit{Kind: "note", Place: v.place}}
			var body string
			if err := scan(&d.ID, &d.Title, &d.updated, &body); err != nil {
				return err
			}
			d.texts = []string{d.Title, body}
			return add(d)
		}, "SELECT id,title,updated,body FROM notes"+condition, args...)
	}
	return v.each(func(scan func(...any) error) error {
		d := &document{Hit: Hit{Kind: "task", Place: v.place}}
		var body, criteria, comments string
		if err := scan(&d.ID, &d.Number, &d.Title, &d.Status, &d.updated, &body, &criteria, &comments); err != nil {
			return err
		}
		list, err := readChecklist(criteria)
		if err != nil {
			return err
		}
		d.texts = make([]string, 0, len(list.Items)+3)
		d.texts = append(d.texts, d.Title, body, comments)
		for _, c := range list.Items {
			d.texts = append(d.texts, c.Text)
		}
		return add(d)
	}, `SELECT id,number,title,status,updated,body,criteria,
		coalesce((SELECT group_concat(detail->>'text',char(10)) FROM task_history WHERE item=tasks.id AND kind='comment'),'')
		FROM tasks`+condition, args...)
}

// A nil slice marks a place too large to keep. Still search every item,
// including the oldest comment. Cache hits scan newest first: once enough
// bodies match, only a title match could displace one of those results.
func (s *Store) documents(v view, ver version, kind string, visit func(*document) error) error {
	key := snapshotKey{v.place, kind}
	last, release, err := s.cache.acquire(v.ctx, key, ver)
	if err != nil {
		return err
	}
	docs, _ := last.value.([]*document)
	if release != nil {
		defer release()
		changes, err := v.changed(last.version, ver)
		if err != nil {
			return err
		}
		if docs == nil {
			changes = nil
		}
		prev := docs
		docs = make([]*document, 0, len(prev))
		size := 64
		keep := func(d *document) error {
			if docs != nil {
				size += 320 + len(d.ID) + len(d.Status) + 64*len(d.texts)
				for _, field := range d.texts {
					size += 2 * len(field)
				}
				if size <= snapshotBudget/2 {
					docs = append(docs, d)
					return nil
				}
				for _, kept := range docs {
					if err := visit(kept); err != nil {
						return err
					}
				}
				docs = nil
				size = 64
			}
			return visit(d)
		}
		if changes != nil {
			for _, d := range prev {
				if !changes[d.ID] {
					if err := keep(d); err != nil {
						return err
					}
				}
			}
		}
		if err := v.eachDocument(kind == "note", changes, keep); err != nil {
			return err
		}
		slices.SortFunc(docs, func(a, b *document) int {
			return cmp.Or(cmp.Compare(b.updated, a.updated), cmp.Compare(a.ID, b.ID))
		})
		s.cache.put(key, ver, docs, size)
		if docs == nil {
			return nil
		}
	}
	if docs == nil {
		return v.eachDocument(kind == "note", nil, visit)
	}
	for _, d := range docs {
		if err := visit(d); err != nil {
			return err
		}
	}
	return nil
}
