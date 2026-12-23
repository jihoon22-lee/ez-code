package tasks

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxHits     = 100
	beforeMatch = 40 // runes of an excerpt in front of what was found
)

// fold brings a text to one case. It does so rune by rune, so that a place in
// the result is the same place in the text. SQLite only knows the case of
// ASCII letters, which is why the texts are read and searched here.
func fold(s string) string {
	return strings.Map(func(r rune) rune {
		if r < utf8.RuneSelf {
			if 'A' <= r && r <= 'Z' {
				r += 'a' - 'A'
			}
			return r
		}
		// By way of the upper case, because some letters share one: σ and ς.
		return unicode.ToLower(unicode.ToUpper(r))
	}, s)
}

// A query is what a search looks for: every one of its words, folded.
type query struct {
	words []string
	// cased says that a word has a letter with two cases. Without one, as in
	// 한글, the words stand in a text as they are, and it need not be folded.
	cased bool
}

func newQuery(text string) (query, error) {
	if utf8.RuneCountInString(text) > maxQuery {
		return query{}, refuse(Invalid, "검색어는 200자까지 쓸 수 있습니다.", "Search for fewer words: 200 characters at most.")
	}
	q := query{words: strings.Fields(fold(text))}
	slices.Sort(q.words)
	q.words = slices.Compact(q.words)
	q.cased = strings.ContainsFunc(text, func(r rune) bool {
		return unicode.ToUpper(r) != unicode.ToLower(r) || unicode.SimpleFold(r) != r // the second for ß
	})
	return q, nil
}

// find looks for all words in the texts, the first of which is the title. The
// first word that is not in the title stands in texts[in], behind at runes. in
// is 0 when the title has them all.
func (q query) find(texts []string) (in, at int, ok bool) {
	words := slices.Clone(q.words)
	for i, text := range texts {
		if q.cased {
			text = fold(text)
		}
		first := -1
		words = slices.DeleteFunc(words, func(word string) bool {
			found := strings.Index(text, word)
			if found >= 0 && (first < 0 || found < first) {
				first = found
			}
			return found >= 0
		})
		if in == 0 && i > 0 && first >= 0 {
			in, at = i, utf8.RuneCountInString(text[:first])
		}
		if len(words) == 0 {
			return in, at, true
		}
	}
	return 0, 0, false
}

// around is one line of a text with what stands behind at runes of it.
func around(text string, at int) string {
	from, end, count := 0, len(text), 0
	for i := range text {
		if count == at-beforeMatch {
			from = i
		}
		if count == at+2*maxExcerpt {
			end = i
			break
		}
		count++
	}
	line := oneLine(text[from:end])
	if from > 0 {
		line = "…" + line
	}
	return clip(line, maxExcerpt)
}

// Search finds the tasks and notes of some places that hold every word of a
// query, in any of their texts and in any case. Done tasks come last; in both
// halves those with all words in the title come first, then the newest.
func (s *Store) Search(ctx context.Context, places []string, query string, limit int) ([]Hit, error) {
	return s.search(ctx, places, "", "", query, limit)
}

// search is Search among one kind of item and, of tasks, one status. "" is any.
func (s *Store) search(ctx context.Context, places []string, kind, status, text string, limit int) ([]Hit, error) {
	q, err := newQuery(text)
	if err != nil || len(q.words) == 0 {
		return []Hit{}, err
	}
	names, err := json.Marshal(places)
	if err != nil {
		return nil, err
	}
	type found struct {
		Hit
		rank    int
		updated int64
		text    string // the excerpt is made from
		at      int
	}
	var all []found
	add := func(h Hit, updated int64, texts ...string) {
		in, at, ok := q.find(texts)
		if !ok {
			return
		}
		rank := min(in, 1)
		if h.Status == Done {
			rank += 2
		}
		all = append(all, found{h, rank, updated, texts[max(in, 1)], at})
	}
	tasks := func(v view) error {
		return v.each(func(scan func(...any) error) error {
			h := Hit{Kind: "task"}
			var updated int64
			var body, criteria, comments string
			if err := scan(&h.Place, &h.ID, &h.Number, &h.Title, &h.Status, &updated, &body, &criteria, &comments); err != nil {
				return err
			}
			list, err := readChecklist(criteria)
			if err != nil {
				return err
			}
			texts := []string{h.Title, body, comments}
			for _, c := range list.Items {
				texts = append(texts, c.Text)
			}
			add(h, updated, texts...)
			return nil
		}, `SELECT place,id,number,title,status,updated,body,criteria,
			coalesce((SELECT group_concat(detail->>'text', char(10)) FROM task_history WHERE item=tasks.id AND kind='comment'),'')
			FROM tasks WHERE place IN (SELECT value FROM json_each(?1)) AND (?2='' OR status=?2)`, string(names), status)
	}
	notes := func(v view) error {
		return v.each(func(scan func(...any) error) error {
			h := Hit{Kind: "note"}
			var updated int64
			var body string
			if err := scan(&h.Place, &h.ID, &h.Title, &updated, &body); err != nil {
				return err
			}
			add(h, updated, h.Title, body)
			return nil
		}, "SELECT place,id,title,updated,body FROM notes WHERE place IN (SELECT value FROM json_each(?))", string(names))
	}
	err = s.read(ctx, "", func(v view) error {
		if kind != "note" {
			if err := tasks(v); err != nil {
				return err
			}
		}
		if kind != "task" {
			return notes(v)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(all, func(a, b found) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(b.updated, a.updated), cmp.Compare(a.ID, b.ID))
	})
	if limit <= 0 || limit > maxHits {
		limit = maxHits
	}
	hits := make([]Hit, min(limit, len(all)))
	for i := range hits {
		hits[i] = all[i].Hit
		hits[i].Excerpt = around(all[i].text, all[i].at)
	}
	return hits, nil
}
