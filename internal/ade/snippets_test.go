package ade

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestPromptSnippetsCRUDValidationAndLimits(t *testing.T) {
	f := newAssignFixture(t)
	f.s.snippetRoutes(f.mux)

	// Empty initially.
	if list := decoded[[]promptSnippet](t, f.call(t, "GET", "/api/snippets", nil), http.StatusOK); len(list) != 0 {
		t.Fatalf("expected empty snippets, got %+v", list)
	}

	// Reject bad inputs.
	for _, bad := range []obj{
		{"shortcut": "has space", "title": "Bad", "body": "text"},
		{"shortcut": "a/b", "title": "Bad", "body": "text"},
		{"shortcut": "ok", "title": "", "body": "text"},
		{"shortcut": "ok", "title": "Ok", "body": "   "},
		{"shortcut": "ok", "title": "Ok", "body": strings.Repeat("x", snippetBodyBytes+1)},
	} {
		if w := f.call(t, "POST", "/api/snippets", bad); w.Code != http.StatusBadRequest {
			t.Fatalf("bad snippet %+v returned %d", bad, w.Code)
		}
	}

	// Leading "/" is normalized away.
	one := decoded[promptSnippet](t, f.call(t, "POST", "/api/snippets", obj{
		"shortcut": "/review",
		"title":    "코드 리뷰 체크리스트",
		"body":     "1. 회귀 위험\n2. 테스트 누락",
	}), http.StatusOK)
	if one.Shortcut != "review" || one.Revision != 1 || !strings.HasPrefix(one.ID, "snp_") {
		t.Fatalf("unexpected created snippet: %+v", one)
	}

	// Case-insensitive duplicate shortcut rejected.
	if w := f.call(t, "POST", "/api/snippets", obj{
		"shortcut": "REVIEW",
		"title":    "중복",
		"body":     "body",
	}); w.Code != http.StatusConflict {
		t.Fatalf("duplicate shortcut returned %d", w.Code)
	}

	// Optimistic concurrency update.
	updated := decoded[promptSnippet](t, f.call(t, "PUT", "/api/snippets/"+one.ID, obj{
		"shortcut": "review",
		"title":    "수정된 체크리스트",
		"body":     "최신 본문",
		"revision": 1,
	}), http.StatusOK)
	if updated.Revision != 2 || updated.Title != "수정된 체크리스트" {
		t.Fatalf("unexpected updated snippet: %+v", updated)
	}
	if w := f.call(t, "PUT", "/api/snippets/"+one.ID, obj{
		"shortcut": "review",
		"title":    "충돌",
		"body":     "stale",
		"revision": 1,
	}); w.Code != http.StatusConflict {
		t.Fatalf("stale revision returned %d", w.Code)
	}

	// Delete & 404.
	if w := f.call(t, "DELETE", "/api/snippets/"+one.ID, nil); w.Code != http.StatusNoContent {
		t.Fatalf("delete returned %d", w.Code)
	}
	if w := f.call(t, "DELETE", "/api/snippets/"+one.ID, nil); w.Code != http.StatusNotFound {
		t.Fatalf("repeat delete returned %d", w.Code)
	}

	// Limit of 100 snippets enforced.
	for i := range snippetLimit {
		w := f.call(t, "POST", "/api/snippets", obj{
			"shortcut": fmt.Sprintf("s%03d", i),
			"title":    fmt.Sprintf("Snippet %d", i),
			"body":     "body",
		})
		if w.Code != http.StatusOK {
			t.Fatalf("create %d failed: %d %s", i, w.Code, w.Body.String())
		}
	}
	if w := f.call(t, "POST", "/api/snippets", obj{
		"shortcut": "overflow",
		"title":    "Too many",
		"body":     "body",
	}); w.Code != http.StatusConflict {
		t.Fatalf("101st snippet returned %d", w.Code)
	}

	// IPC feature tokens advertised and required.
	for _, token := range []string{"search-v2", "snippets-v1"} {
		if !slices.Contains(daemonFeatures, token) || !slices.Contains(gatewayFeatures, token) {
			t.Fatalf("feature token %s missing from IPC contract", token)
		}
	}
}
