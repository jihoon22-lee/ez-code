package tasks

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// found is what a search returns, by title.
func (s *testStore) found(query string) []string {
	s.t.Helper()
	out := []string{}
	for _, h := range must(s.Search(ctx, []string{here}, query, 0))(s.t) {
		out = append(out, h.Title)
	}
	return out
}

func TestSearch(t *testing.T) {
	s := newStore(t)
	login := s.create(user, Draft{Title: "로그인 오류", Body: "Safari에서 ΣΊΣΥΦΟΣ 계정이 안 된다.\n100% 재현, a_b 필드.", Criteria: []string{"Straße 주소로 로그인된다", `"인용"과 <태그>`}})
	s.update(login, bot, Change{Comment: "Ünïcode 문제였다\n둘째 \"줄\" & <끝>"})
	s.note(user, NoteDraft{Title: "Login 메모", Body: "토큰은 한 시간 뒤에 끝난다"})
	s.create(user, Draft{Title: "100 재현", Body: "axb"})
	for query, want := range map[string][]string{
		"로그인":           {"로그인 오류"},
		"오류 로그인":        {"로그인 오류"},
		"SAFARI":        {"로그인 오류"},
		"σίσυφος":       {"로그인 오류"}, // ς at the end, σ elsewhere: one letter
		"σίσυφοσ":       {"로그인 오류"},
		"STRAẞE":        {"로그인 오류"},
		"ünïCODE":       {"로그인 오류"},
		"safari straße": {"로그인 오류"}, // one in the text, one in a criterion
		"오류 둘째":         {"로그인 오류"}, // one in the title, one in a comment
		"login":         {"Login 메모"},
		"토큰은\n메모":       {"Login 메모"},
		"100%":          {"로그인 오류"},
		"%":             {"로그인 오류"},
		"a_b":           {"로그인 오류"},
		"100":           {"100 재현", "로그인 오류"},
		`"인용"과`:         {"로그인 오류"}, // as it was written, not as it is stored
		"<태그>":          {"로그인 오류"},
		`"줄" &`:         {"로그인 오류"},
		"<끝>":           {"로그인 오류"},
		"c1":            {}, // the ID of a criterion
		`"text"`:        {},
		"003c":          {},
		"로그인 없는말":       {},
		"문제였다둘째":        {},
		"":              {},
		" \n ":          {},
	} {
		equal(t, "search "+query, s.found(query), want)
	}
	for _, query := range []string{strings.Repeat("가", maxQuery), strings.Repeat("가 ", maxQuery/2)} {
		s.found(query)
	}
	_, err := s.Search(ctx, []string{here}, strings.Repeat("가", maxQuery+1), 0)
	refused(t, err, Invalid, "Search for fewer words: 200 characters at most.")

	hits := must(s.Search(ctx, []string{here}, "safari", 0))(t)
	equal(t, "hit", hits, []Hit{{Place: here, Kind: "task", ID: login.ID, Number: 1, Title: "로그인 오류", Status: Todo, Excerpt: "Safari에서 ΣΊΣΥΦΟΣ 계정이 안 된다. 100% 재현, a_b 필드."}})
	hits = must(s.Search(ctx, []string{here}, "login", 0))(t)
	if len(hits) != 1 || hits[0].Kind != "note" || hits[0].Number != 0 || hits[0].Status != "" || hits[0].Excerpt != "토큰은 한 시간 뒤에 끝난다" {
		t.Errorf("a note: %+v", hits)
	}
}

// A place can be a folder of the host, which is no business of a browser.
func TestPlacesStayHere(t *testing.T) {
	s := newStore(t)
	s.create(user, Draft{Title: "작업", Links: []Link{{Kind: LinkPR, Target: "owner/name#1"}}})
	hits, refs := must(s.Search(ctx, []string{here}, "작업", 0))(t), must(s.LinkedTo(ctx, LinkPR, "owner/name#1"))(t)
	if len(hits) != 1 || hits[0].Place != here || len(refs) != 1 || refs[0].Place != here {
		t.Fatalf("hits %+v, refs %+v", hits, refs)
	}
	raw, err := json.Marshal([]any{hits, refs, must(s.List(ctx, here))(t), must(s.Export(ctx, here))(t)})
	if err != nil || strings.Contains(string(raw), here) || strings.Contains(string(raw), "lace") {
		t.Errorf("%s, %v", raw, err)
	}
}

func TestSearchOrder(t *testing.T) {
	s := newStore(t)
	for _, in := range []struct{ title, body, status string }{
		{"done in the title: 찾는말", "", Done},
		{"done in the text", "찾는말", Done},
		{"in the text, old", "찾는말", Todo},
		{"in the title, old: 찾는말", "", Held},
		{"in the text, new", "찾는말", Doing},
		{"in the title, new: 찾는말", "찾는말", Todo},
		{"not at all", "", Todo},
	} {
		task := s.create(user, Draft{Title: in.title, Body: in.body})
		s.update(task, user, Change{Status: &in.status})
	}
	s.note(user, NoteDraft{Title: "a note: 찾는말"})
	s.note(user, NoteDraft{Title: "a note's text", Body: "찾는말"})
	want := []string{"a note: 찾는말", "in the title, new: 찾는말", "in the title, old: 찾는말", "a note's text", "in the text, new", "in the text, old", "done in the title: 찾는말", "done in the text"}
	equal(t, "order", s.found("찾는말"), want)
	first := []string{}
	for _, h := range must(s.Search(ctx, []string{here}, "찾는말", 3))(t) {
		first = append(first, h.Title)
	}
	equal(t, "the first", first, want[:3])

	must(s.Create(ctx, there, "다른 프로젝트", user, Draft{Title: "저기 찾는말"}))(t)
	for places, want := range map[*[]string]int{{}: 0, {there}: 1, {here}: 8, {here, there}: 9, {here, here, "none"}: 8} {
		if hits := must(s.Search(ctx, *places, "찾는말", 0))(t); len(hits) != want {
			t.Errorf("%d hits in %v", len(hits), *places)
		}
	}
	for i := range maxHits {
		s.note(user, NoteDraft{Title: fmt.Sprint("찾는말 ", i)})
	}
	for _, limit := range []int{-1, 0, maxHits, maxHits + 1} {
		if hits := must(s.Search(ctx, []string{here}, "찾는말", limit))(t); len(hits) != maxHits {
			t.Errorf("%d hits of at most %d", len(hits), limit)
		}
	}
}

func TestExcerptShowsTheMatch(t *testing.T) {
	s := newStore(t)
	for name, test := range map[string]struct{ body, want string }{
		"begin": {"바늘" + strings.Repeat(" 건초", 100), "바늘" + strings.Repeat(" 건초", 52) + "…"},
		"middle": {strings.Repeat("İ건초 ", 100) + "\n바늘\n\n" + strings.Repeat("건초 ", 100),
			"…" + strings.Repeat("İ건초 ", 9) + "İ건초 바늘" + strings.Repeat(" 건초", 38) + "…"},
		"end": {strings.Repeat("건초\n", 9000) + "바늘", "…" + strings.Repeat("건초 ", 13) + "바늘"},
	} {
		s.exec("DELETE FROM tasks")
		s.create(user, Draft{Title: "작업 X", Body: test.body})
		for _, query := range []string{"바늘", "바늘 x"} { // as it is, and folded
			hits := must(s.Search(ctx, []string{here}, query, 0))(t)
			if len(hits) != 1 {
				t.Fatalf("%s: %d hits", name, len(hits))
			}
			got := hits[0].Excerpt
			if at := strings.Index(got, "바늘"); at < 0 || len([]rune(got[:at])) > beforeMatch+1 || len([]rune(got)) > maxExcerpt || strings.Contains(got, "\n") {
				t.Errorf("%s: %s", name, got)
			}
			if name != "middle" {
				equal(t, name, got, test.want)
			}
		}
	}
}

// A word without letters that have a case is looked for in the text as it is.
// That is only right when no other character folds to one of its own.
func TestCaselessWordsNeedNoFolding(t *testing.T) {
	from := map[rune]rune{} // another character that folds to this one
	for r := range unicode.MaxRune + 1 {
		if to := []rune(fold(string(r))); len(to) != 1 {
			t.Fatalf("%U becomes %U", r, to)
		} else if utf8.ValidRune(r) && to[0] != r {
			from[to[0]] = r
		}
	}
	cased := 0
	for r := range unicode.MaxRune + 1 {
		if !utf8.ValidRune(r) {
			continue
		}
		q, err := newQuery(string(r))
		if err != nil {
			t.Fatal(err)
		}
		if q.cased {
			cased++
		} else if from[r] != 0 || fold(string(r)) != string(r) {
			t.Errorf("%U is taken for a character without a case, but %U folds to it", r, from[r])
		}
	}
	if cased < 2500 || cased > 3500 {
		t.Errorf("%d characters have a case", cased)
	}
}
