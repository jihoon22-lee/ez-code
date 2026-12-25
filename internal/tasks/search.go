package tasks

import (
	"cmp"
	"context"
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
	var small [8]string
	words := append(small[:0], q.words...)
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

type found struct {
	Hit
	rank    int
	updated int64
}

func compareHits(a, b found) int {
	return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(b.updated, a.updated), cmp.Compare(a.ID, b.ID))
}

// search is Search among one kind of item and, of tasks, one status. "" is any.
func (s *Store) search(ctx context.Context, places []string, kind, status, text string, limit int) ([]Hit, error) {
	q, err := newQuery(text)
	if err != nil || len(q.words) == 0 || len(places) == 0 {
		return []Hit{}, err
	}
	if limit <= 0 || limit > maxHits {
		limit = maxHits
	}
	best := make([]found, 0, limit)
	cased := q.cased
	q.cased = false // fields are folded once, on demand
	visit := func(d *document) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if status != "" && d.Kind == "task" && d.Status != status {
			return nil
		}
		candidate := found{Hit: d.Hit, updated: d.updated}
		if d.Status == Done {
			candidate.rank = 2
		}
		var in, at int
		if len(best) == limit {
			worst := best[limit-1]
			if compareHits(candidate, worst) >= 0 {
				return nil
			}
			body := candidate
			body.rank++
			if compareHits(body, worst) >= 0 {
				title := d.Title
				if cased {
					title = fold(title)
				}
				if _, _, ok := q.find([]string{title}); !ok {
					return nil
				}
				in = -1
			}
		}
		if in == 0 {
			var ok bool
			in, at, ok = q.find(d.fields(cased))
			if !ok {
				return nil
			}
			if in > 0 {
				candidate.rank++
			}
		}
		slot, _ := slices.BinarySearchFunc(best, candidate, compareHits)
		if slot == limit {
			return nil
		}
		candidate.Excerpt = strings.Clone(around(d.texts[max(in, 1)], at))
		if len(best) == limit {
			best = best[:limit-1]
		}
		best = slices.Insert(best, slot, candidate)
		return nil
	}
	err = s.read(ctx, "", func(v view) error {
		seen := make(map[string]bool, len(places))
		for _, place := range places {
			if seen[place] {
				continue
			}
			seen[place] = true
			v.place = place
			ver, err := v.version()
			if err != nil {
				return err
			}
			if kind != "note" {
				if err := s.documents(v, ver, "task", visit); err != nil {
					return err
				}
			}
			if kind != "task" {
				if err := s.documents(v, ver, "note", visit); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]Hit, len(best))
	for i := range out {
		out[i] = best[i].Hit
	}
	return out, nil
}
