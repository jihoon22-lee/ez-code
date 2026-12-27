package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestSearchV2ChunkedFullBodyAndFilters(t *testing.T) {
	s, p1 := searchFixture(t)
	p2 := &Provider{Config: Config{ID: "claude", Protocol: "claude", Profile: t.TempDir(), Name: "Claude"}, epoch: "e2"}
	s.providers[p2.ID] = p2
	s.health[p2.ID] = Health{API: true}

	wsA := Workspace{ID: "ws-a", Directory: t.TempDir()}
	wsB := Workspace{ID: "ws-b", Directory: t.TempDir()}
	s.projects["proj-a"] = Project{ID: "proj-a", Name: "Alpha", Workspaces: []Workspace{wsA}}
	s.projects["proj-b"] = Project{ID: "proj-b", Name: "Beta", Workspaces: []Workspace{wsB}}

	rowA := Session{Key: "oc~s1", Native: "s1", Provider: p1.ID, Workspace: wsA.ID, Project: "proj-a", Title: "Long discussion", Updated: 2000}
	rowB := Session{Key: "claude~s2", Native: "s2", Provider: p2.ID, Workspace: wsB.ID, Project: "proj-b", Title: "Recent check", Updated: 5000}
	s.sessions[rowA.Key] = rowA
	s.sessions[rowB.Key] = rowB

	// Put a unique needle past 10,000 characters in rowA (chunk 2) and another at 6,000 in rowB.
	longA := strings.Repeat("filler text ", 900) + "deep_needle_alpha_marker" + strings.Repeat(" end ", 20)
	longB := strings.Repeat("other text ", 600) + "deep_needle_shared_marker"
	if err := s.searchIndex.savePage(t.Context(), rowA, indexProgress{Owner: searchOwner(rowA, wsA.Directory, p1.storageKey()), Complete: true}, true, []historyMessage{
		{ID: "msg_short", Role: "user", Text: "initial question", Created: 1000, Completed: 1000},
		{ID: "msg_deep_a", Role: "assistant", Text: longA, Created: 2000, Completed: 2000},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.searchIndex.savePage(t.Context(), rowB, indexProgress{Owner: searchOwner(rowB, wsB.Directory, p2.storageKey()), Complete: true}, true, []historyMessage{
		{ID: "msg_deep_b", Role: "assistant", Text: longB, Created: 5000, Completed: 5000},
	}); err != nil {
		t.Fatal(err)
	}

	call := func(params url.Values) (int, struct {
		Items           []searchResult     `json:"items"`
		Messages        []messageSearchHit `json:"messages"`
		MessageCoverage struct {
			Complete   int  `json:"complete"`
			Sessions   int  `json:"sessions"`
			Characters int  `json:"characters"`
			MaxBytes   int  `json:"maxBytes"`
			Chunked    bool `json:"chunked"`
		} `json:"messageCoverage"`
	}) {
		t.Helper()
		w := httptest.NewRecorder()
		s.search(w, httptest.NewRequest("GET", "/api/search?"+params.Encode(), nil))
		var resp struct {
			Items           []searchResult     `json:"items"`
			Messages        []messageSearchHit `json:"messages"`
			MessageCoverage struct {
				Complete   int  `json:"complete"`
				Sessions   int  `json:"sessions"`
				Characters int  `json:"characters"`
				MaxBytes   int  `json:"maxBytes"`
				Chunked    bool `json:"chunked"`
			} `json:"messageCoverage"`
		}
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
		}
		return w.Code, resp
	}

	// Verify both FTS5 and substring fallback find deep chunk and return exact messageId.
	hasFTS := s.searchIndex.useFTS
	for _, fts := range []bool{hasFTS, false} {
		s.searchIndex.useFTS = fts
		code, resp := call(url.Values{"q": {"deep_needle_alpha"}})
		if code != http.StatusOK || len(resp.Messages) != 1 {
			t.Fatalf("fts=%v deep search failed: code=%d resp=%+v", fts, code, resp)
		}
		hit := resp.Messages[0]
		if hit.Session != rowA.Key || hit.MessageID != "msg_deep_a" || hit.Provider != p1.ID || !strings.Contains(hit.Snippet, "deep_needle_alpha_marker") {
			t.Fatalf("fts=%v unexpected hit: %+v", fts, hit)
		}
		if !resp.MessageCoverage.Chunked || resp.MessageCoverage.MaxBytes != searchMessageMaxBytes {
			t.Fatalf("unexpected coverage: %+v", resp.MessageCoverage)
		}
	}
	s.searchIndex.useFTS = hasFTS

	// Provider filter.
	code, resp := call(url.Values{"q": {"deep_needle"}, "provider": {"claude"}})
	if code != http.StatusOK || len(resp.Messages) != 1 || resp.Messages[0].Session != rowB.Key || resp.Messages[0].MessageID != "msg_deep_b" {
		t.Fatalf("provider filter failed: code=%d resp=%+v", code, resp)
	}

	// Project filter.
	code, resp = call(url.Values{"q": {"deep_needle"}, "project": {"proj-a"}})
	if code != http.StatusOK || len(resp.Messages) != 1 || resp.Messages[0].Session != rowA.Key {
		t.Fatalf("project filter failed: code=%d resp=%+v", code, resp)
	}

	// Date range (from/to) filter.
	code, resp = call(url.Values{"q": {"deep_needle"}, "from": {"3000"}, "to": {"6000"}})
	if code != http.StatusOK || len(resp.Messages) != 1 || resp.Messages[0].Session != rowB.Key {
		t.Fatalf("date range filter failed: code=%d resp=%+v", code, resp)
	}

	// Invalid range rejected with 400.
	if code, _ = call(url.Values{"q": {"deep"}, "from": {"5000"}, "to": {"1000"}}); code != http.StatusBadRequest {
		t.Fatalf("inverted range returned %d", code)
	}
	if code, _ = call(url.Values{"q": {"deep"}, "from": {"not-a-number"}}); code != http.StatusBadRequest {
		t.Fatalf("invalid from returned %d", code)
	}

	// Shrinking a previously long message prunes stale overflow chunks.
	if err := s.searchIndex.savePage(t.Context(), rowA, indexProgress{Owner: searchOwner(rowA, wsA.Directory, p1.storageKey()), Complete: true}, false, []historyMessage{
		{ID: "msg_deep_a", Role: "assistant", Text: "shortened body", Created: 2000, Completed: 2100},
	}); err != nil {
		t.Fatal(err)
	}
	code, resp = call(url.Values{"q": {"deep_needle_alpha"}})
	if code != http.StatusOK || len(resp.Messages) != 0 {
		t.Fatalf("stale overflow chunk survived shrink: %+v", resp.Messages)
	}
}
