package ade

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func searchFixture(t testing.TB) (*State, *Provider) {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	applyTestStoreSchema(t, db)
	s := newState()
	if s.searchIndex, err = initMessageSearchIndex(db); err != nil {
		t.Fatal(err)
	}
	p := &Provider{Config: Config{ID: "oc", Protocol: protocolOpenCodeV2, Profile: t.TempDir(), Name: "OpenCode"}, epoch: "epoch"}
	s.providers[p.ID] = p
	s.health[p.ID] = Health{API: true}
	return s, p
}

type searchResponse struct {
	Items           []searchResult
	Messages        []messageSearchHit
	MessageCoverage struct{ Complete, Sessions, Characters int }
}

func querySearch(t testing.TB, s *State, query string) searchResponse {
	t.Helper()
	w := httptest.NewRecorder()
	s.search(w, httptest.NewRequest("GET", "/api/search?q="+url.QueryEscape(query), nil))
	var got searchResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("search %q: %d", query, w.Code)
	}
	return got
}

func TestSearchMatchesOnlyTheRegisteredStoreAndVisibleWorkspaces(t *testing.T) {
	s, p := searchFixture(t)
	ws := Workspace{ID: "work", Directory: t.TempDir()}
	s.projects["project"] = Project{ID: "project", Workspaces: []Workspace{ws}}
	custom := filepath.Join(t.TempDir(), "custom.db")
	p.Env = map[string]string{"OPENCODE_DB": custom}
	p.storageScope = "new"
	for _, store := range []string{"", "new"} {
		for i := range 12 {
			id := fmt.Sprintf("n%02d", i)
			key := p.ID + "~" + id
			row := Session{Key: key, Native: id, Provider: p.ID, Workspace: ws.ID, Project: "project", Title: "session " + id, StorageScope: store, Updated: int64(i)}
			owner, word := custom, "본문검증"
			if store == "" {
				owner, word = p.Profile, "이전저장소"
			}
			progress := indexProgress{Owner: searchOwner(row, ws.Directory, owner), Complete: true}
			if err := s.searchIndex.savePage(t.Context(), row, progress, true, []historyMessage{{ID: "m", Role: "user", Text: word + id}}); err != nil {
				t.Fatal(err)
			}
			s.sessions[key] = row
		}
	}
	for i := range 12 {
		id := fmt.Sprintf("n%02d", i)
		got := querySearch(t, s, "본문검증"+id)
		if got.MessageCoverage.Sessions != 12 || got.MessageCoverage.Complete != 12 || len(got.Messages) != 1 || got.Messages[0].Session != "oc~"+id || got.Messages[0].Project != "project" {
			t.Fatalf("custom DB omitted or leaked a row: %+v", got)
		}
	}
	if hits := querySearch(t, s, "이전저장소").Messages; len(hits) != 0 {
		t.Fatalf("other store: %v", hits)
	}
	// Even if the visible ID and DB are the same, a provider or workspace
	// change must not surface a cached title, task or snippet.
	s.executionFor("oc~n01").tracker.restore([]ExecutionItem{{ID: "hidden", Kind: "tool", Title: "숨긴 도구", Source: "sse", Epoch: p.epoch}})
	s.imports.filters = map[string]importFilter{ws.ID: {p.storedKey(p.ID): {"n00": true}}}
	if v := querySearch(t, s, "숨긴"); len(v.Items) > 0 || v.MessageCoverage.Sessions != 1 {
		t.Fatal(v)
	}
	if v := querySearch(t, s, "본문검증"); len(v.Messages) != 1 || v.Messages[0].Session != "oc~n00" {
		t.Fatal(v)
	}
	delete(s.imports.filters, ws.ID)
	p.Env["OPENCODE_DB"] = filepath.Join(t.TempDir(), "different.db")
	if v := querySearch(t, s, "본문검증"); len(v.Messages) > 0 || v.MessageCoverage.Complete != 0 {
		t.Fatal(v)
	}
	p.Env["OPENCODE_DB"] = custom
	p.storageScope = "different"
	if v := querySearch(t, s, "session"); len(v.Items) > 0 || v.MessageCoverage.Sessions != 0 {
		t.Fatal(v)
	}
	p.storageScope = "new"
	if v := querySearch(t, s, "본문검증n03"); len(v.Messages) != 1 || v.MessageCoverage.Complete != 12 {
		t.Fatal("valid index was unnecessarily dropped")
	}
}

func TestSearchWordsSpanMetadataButNotFieldBoundaries(t *testing.T) {
	s, p := searchFixture(t)
	ws := Workspace{ID: "work", Directory: "/Code/Workspace"}
	s.projects["ProjectID"] = Project{ID: "ProjectID", Name: "봄 프로젝트", Workspaces: []Workspace{ws}}
	row := Session{Key: "oc~Native", Native: "Native", Provider: p.ID, Workspace: ws.ID, Project: "ProjectID", Title: "Résumé 설계", Status: "busy"}
	s.sessions[row.Key] = row
	for _, query := range []string{"RÉSUMÉ 설계", "프로젝트\tWORKSPACE  실행", "oc~native OpenCODE 설계", "세션\u3000PROJECTID busy"} {
		got := querySearch(t, s, query)
		if len(got.Items) != 1 || got.Items[0].Session != row.Key || got.Items[0].Title != row.Title {
			t.Fatalf("metadata %q: %+v", query, got.Items)
		}
	}
	for _, query := range []string{"설계oc", "프로젝트/code", "OpenCodeNative", "실행 없음"} {
		if items := querySearch(t, s, query).Items; len(items) != 0 {
			t.Fatalf("joined unrelated fields for %q: %+v", query, items)
		}
	}
}

func TestSearchCompleteAndPartialHistoriesShareVisibility(t *testing.T) {
	s, _ := searchFixture(t)
	idx := s.searchIndex
	owners := map[string]string{"full": "A", "part": "B", "hidden": "different"}
	for _, row := range []struct{ session, owner, text string }{
		{"full", "A", "초봄 기록"}, {"part", "B", "이른초봄 기록"}, {"hidden", "C", "초봄 기록"},
	} {
		p := indexProgress{Owner: row.owner, Complete: row.session != "part"}
		msg := historyMessage{ID: "id", Role: "user", Text: row.text}
		if err := idx.savePage(t.Context(), Session{Key: row.session}, p, true, []historyMessage{msg}); err != nil {
			t.Fatal(err)
		}
	}
	for _, fts := range []bool{idx.useFTS, false} {
		idx.useFTS = fts
		hits, complete, err := idx.search(t.Context(), "초봄", 10, owners)
		if err != nil || complete != 1 || len(hits) != 2 || hits[0].Session == hits[1].Session ||
			hits[0].Session == "hidden" || hits[1].Session == "hidden" || (fts && hits[0].Session != "full") {
			t.Fatalf("fts=%t complete=%d hits=%+v err=%v", fts, complete, hits, err)
		}
		// Keep the same keys and change only the owners.
		owners["full"], owners["hidden"] = "other", "C"
		hits, complete, err = idx.search(t.Context(), "초봄", 10, owners)
		if err != nil || complete != 1 || len(hits) != 2 || hits[0].Session == "full" || hits[1].Session == "full" {
			t.Fatalf("stale owners: complete=%d hits=%+v err=%v", complete, hits, err)
		}
		owners["full"], owners["hidden"] = "A", "different"
	}
}

func TestSearchFiltersBeforeRankingAndKeepsDistinctSessions(t *testing.T) {
	s, _ := searchFixture(t)
	idx := s.searchIndex
	owners := map[string]string{}
	for i := range 32 {
		row := Session{Key: fmt.Sprintf("session-%02d", i), Title: "Test", Project: "project"}
		var messages []historyMessage
		for n := range 24 {
			messages = append(messages, historyMessage{ID: fmt.Sprintf("entry%02d", n), Role: "user", Text: fmt.Sprintf("한글단어 indexed phrase %02d %%_!", n)})
		}
		if err := idx.savePage(t.Context(), row, indexProgress{Owner: "owner", Complete: true}, true, messages); err != nil {
			t.Fatal(err)
		}
		if i < 15 {
			owners[row.Key] = "owner"
		} else if i%2 == 0 {
			owners[row.Key] = "old"
		}
	}
	// Equal timestamps exercise the stable session / message tie-break.
	if _, err := idx.db.Exec("UPDATE session_messages_index SET updated=1"); err != nil {
		t.Fatal(err)
	}
	hasFTS := idx.useFTS
	for _, fts := range []bool{hasFTS, false} {
		idx.useFTS = fts
		for _, q := range []string{"indexed", "indexed phrase", "한글단어", "글단어", "%_!"} {
			hits, complete, err := idx.search(t.Context(), q, 10, owners)
			if err != nil || len(hits) != 10 || complete != 15 {
				t.Fatalf("fts=%v, query %q, hits=%d, complete=%d: %v", fts, q, len(hits), complete, err)
			}
			for i, h := range hits {
				if h.Session != fmt.Sprintf("session-%02d", i) || !strings.Contains(h.Snippet, "phrase 00") {
					t.Fatalf("wrong rank: %d %+v", i, h)
				}
			}
		}
		for _, scope := range []map[string]string{nil, {}, {"session-00": "stale"}} {
			got, complete, err := idx.search(t.Context(), "indexed", 10, scope)
			if err != nil || len(got) > 0 || complete != 0 {
				t.Fatalf("visibility: %v complete=%d %v", got, complete, err)
			}
		}
	}
	if hasFTS {
		idx.useFTS = true
		for _, q := range []string{"inde phr", `"indexed"`} {
			hits, _, err := idx.search(t.Context(), q, 4, owners)
			if err != nil || len(hits) != 4 {
				t.Fatalf("prefix match %q: %v %v", q, hits, err)
			}
		}
	}
}

// Same ten thousand messages, ten projects, two distributions. This times
// the handler including ownership checks and JSON, without the Gateway.
func BenchmarkSearchDistribution(b *testing.B) {
	for _, n := range []int{100, 1000} {
		b.Run(fmt.Sprintf("%d", n), func(b *testing.B) {
			s, p := searchFixture(b)
			for i := range n {
				pr := fmt.Sprintf("project-%02d", i%10)
				ws := Workspace{ID: "work-" + pr, Directory: "/test/" + pr}
				s.projects[pr] = Project{ID: pr, Name: pr, Workspaces: []Workspace{ws}}
				id := fmt.Sprintf("ses_%032d", i)
				row := Session{Key: p.ID + "~" + id, Native: id, Project: pr, Workspace: ws.ID, Provider: p.ID, Title: "conversation " + id}
				s.sessions[row.Key] = row
				msgs := make([]historyMessage, 10000/n)
				for j := range msgs {
					body := fmt.Sprintf("indexed %05d abc hello 한글 항목 %04d world 테스트", j, i)
					if j == 0 {
						body += fmt.Sprintf(" 한글검증x%04d", i)
					}
					msgs[j] = historyMessage{ID: fmt.Sprintf("msg%06d", j), Role: "user", Text: body}
				}
				if err := s.searchIndex.savePage(b.Context(), row, indexProgress{Owner: searchOwner(row, ws.Directory, p.storageKey()), Complete: true}, true, msgs); err != nil {
					b.Fatal(err)
				}
			}
			for _, q := range []string{"indexed", "한글검증x0001"} {
				b.Run(q, func(b *testing.B) {
					want := 10
					if q != "indexed" {
						want = 1
					}
					start := querySearch(b, s, q)
					if len(start.Messages) != want || start.MessageCoverage.Complete != n {
						b.Fatalf("incomplete search: %d", len(start.Messages))
					}
					b.ReportAllocs()
					for b.Loop() {
						if got := querySearch(b, s, q); !slices.Equal(got.Messages, start.Messages) {
							b.Fatal("unstable rank")
						}
					}
				})
			}
		})
	}
}

func TestSearchUsesTheSameOrderOnEitherSideOfTheProbe(t *testing.T) {
	s, _ := searchFixture(t)
	idx := s.searchIndex
	owners := map[string]string{"a": "mine", "b": "mine", "c": "mine", "hidden": "old"}
	save := func(name string, updated int64, text string, n int) {
		t.Helper()
		row := Session{Key: name, Project: "work", Title: "제목", Updated: updated}
		var msgs []historyMessage
		for i := n - 1; i >= 0; i-- {
			msgs = append(msgs, historyMessage{ID: fmt.Sprintf("%04d", i), Role: "assistant", Text: fmt.Sprintf("%s part%04d", text, i)})
		}
		if err := idx.savePage(t.Context(), row, indexProgress{Owner: "mine", Complete: true}, true, msgs); err != nil {
			t.Fatal(err)
		}
	}
	save("a", 9, "token 한글", 1)
	// FTS5's tokenization splits a hyphen, so use a compound with no
	// separator to exercise the substring path.
	save("c", 20, "otherTokenSuffix 바른한글", 1)
	save("hidden", 100, "token 한글", 1)
	for _, n := range []int{1, 30, 31, 150} {
		save("b", 9, "token 한글", n)
		for _, q := range []string{"token", "한글", "TOKEN 글"} {
			hits, complete, err := idx.search(t.Context(), q, 3, owners)
			if err != nil || complete != 3 || len(hits) != 3 {
				t.Fatalf("%d %q: %v, complete %d: %v", n, q, hits, complete, err)
			}
			order := []string{"c", "a", "b"}
			if idx.useFTS && q != "TOKEN 글" {
				order = []string{"a", "b", "c"}
			}
			for i, hit := range hits {
				if hit.Session != order[i] || !strings.Contains(hit.Snippet, "part0000") {
					t.Fatalf("%d %q: %+v", n, q, hits)
				}
			}
		}
	}
}

func TestSearchRebuildsOnlyCommittedFinalRows(t *testing.T) {
	s, _ := searchFixture(t)
	idx := s.searchIndex
	row := Session{Key: "one", Project: "p", Updated: 500}
	page := indexProgress{Owner: "owner", Complete: true}
	owners := map[string]string{row.Key: page.Owner}
	check := func(q string, count int) {
		t.Helper()
		got, complete, err := idx.search(t.Context(), q, 10, owners)
		if err != nil || complete != 1 || len(got) != count {
			t.Errorf("%q returned %d hits, %d indexed: %v", q, len(got), complete, err)
		}
	}
	save := func(reset bool, msgs ...historyMessage) error {
		return idx.savePage(t.Context(), row, page, reset, msgs)
	}
	full := strings.Repeat("한", searchMessageLimit-2) + "끝글잘림"
	oversized := strings.Repeat("a", searchMessageMaxBytes-4) + "경계초과잘림"
	if err := save(true, historyMessage{ID: "", Text: "missingid"}, historyMessage{ID: "m", Text: "oldword"}, historyMessage{ID: "m", Text: "newword"}, historyMessage{ID: "long", Text: full}, historyMessage{ID: "huge", Text: oversized}); err != nil {
		t.Fatal(err)
	}
	check("missingid", 0)
	check("oldword", 0)
	check("newword", 1)
	check("끝글", 1)
	// Overflow chunks index up to 128 KiB, including phrases crossing 4,000 runes,
	// while text beyond searchMessageMaxBytes is capped.
	check("잘림", 1)
	check("초과잘림", 0)
	// The last write of a page fails. Both the terms and the source rows
	// must still describe the previously committed page.
	if _, err := idx.db.Exec(`CREATE TRIGGER refuse_progress BEFORE INSERT ON message_index_progress BEGIN SELECT RAISE(ABORT,'fixture'); END`); err != nil {
		t.Fatal(err)
	}
	if err := save(true, historyMessage{ID: "n", Text: "rejected"}); err == nil {
		t.Fatal("ignored progress error")
	}
	check("rejected", 0)
	check("newword", 1)
	if _, err := idx.db.Exec("DROP TRIGGER refuse_progress"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := save(false, historyMessage{ID: "m", Text: "edited", Completed: 600}); err != nil {
			t.Fatal(err)
		}
	}
	check("edited", 1)
	check("newword", 0)
	if err := save(true); err != nil {
		t.Fatal(err)
	}
	check("edited", 0)
	check("끝글", 0)
}

func TestSearchLiteralPrefilterDoesNotChangeSubstringMatches(t *testing.T) {
	s, _ := searchFixture(t)
	idx := s.searchIndex
	row := Session{Key: "one", Project: "p", Title: "첫제목DB42X끝", Updated: 50}
	err := idx.savePage(t.Context(), row, indexProgress{Owner: "mine"}, true, []historyMessage{
		{ID: "m", Text: "앞한글검증X0001뒤 경로a_B%Z지점 one12345TWO nextA7last b확인C"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Exercise substrings independently of the FTS tokenizer. The fixed
	// part may be a prefix, a suffix or between two ASCII letters.
	idx.useFTS = false
	for _, test := range []struct {
		query string
		want  bool
	}{
		{"한글검증x0001", true}, {"한글검증X0002", false},
		{"한글검증x0001 제목db42x", true}, {"한글검증x0001 제목XX", false},
		{"a_B%z", true}, {"aXb%z", false}, {"e12345t", true}, {"tA7L", true},
		{"목DB42", true}, {"b확인c", true}, {"b확인D", false}, {"확인", true},
	} {
		got, complete, err := idx.search(t.Context(), test.query, 10, map[string]string{"one": "mine"})
		if err != nil || complete != 0 || (len(got) == 1) != test.want {
			t.Errorf("%q: %v, complete=%d, err=%v", test.query, got, complete, err)
		}
	}
}
