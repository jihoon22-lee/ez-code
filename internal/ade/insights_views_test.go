package ade

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

// Verify the actual Surface envelopes. An HTTP success alone cannot say
// whether an update leaves a browser with a component bound to missing rows.
type insightView struct {
	ID, Title, Fallback, CatalogView string
	Empty                            bool
	Messages                         []obj
}

func readInsight(t *testing.T, mux http.Handler, path string, status int) insightView {
	t.Helper()
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	if w.Code != status {
		t.Fatalf("%s: got %d, want %d: %s", path, w.Code, status, w.Body.String())
	}
	var view insightView
	if status == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || view.Title == "" || view.ID == "" {
			t.Fatalf("%s: invalid insight: %v", path, err)
		}
		for _, message := range view.Messages {
			for _, op := range []string{"createSurface", "updateComponents", "updateDataModel"} {
				if item := object(message[op]); item != nil && item["surfaceId"] != view.ID {
					t.Errorf("%s: wrong scope: %+v", op, item)
				}
			}
		}
	}
	return view
}

func TestWorkspaceInsightsKeepStableRowsAndRedrawGitGroups(t *testing.T) {
	s, mux := historyTestState(t, "v2", http.NotFound)
	s.insightRoutes(mux)
	dir := t.TempDir()
	p := s.projects["one"]
	p.Workspaces[0].Directory = dir
	s.projects["one"] = p
	const at = "/api/workspaces/ws-one/insights/"
	readInsight(t, mux, "/api/workspaces/gone/insights/git", 404)
	readInsight(t, mux, at+"unsupported", 404)
	if v := readInsight(t, mux, at+"git?presentation=panel", 200); !v.Empty || !strings.Contains(v.Fallback, "Git 저장소가 없습니다") || len(v.Messages) != 0 {
		t.Errorf("unregistered repository: %+v", v)
	}
	performance := readInsight(t, mux, at+"performance", 200)
	if performance.ID != "insight-performance-ws-one" || !strings.Contains(performance.Fallback, "Goroutine") || !strings.Contains(performance.Fallback, "전체 세션 · 2") {
		t.Errorf("performance: %+v", performance)
	}
	full := readInsight(t, mux, at+"performance?presentation=panel", 200)
	delta := readInsight(t, mux, at+"performance?presentation=panel&delta=1", 200)
	if len(delta.Messages) == 0 || len(full.Messages) != len(delta.Messages)+2 || delta.CatalogView != "panel" || delta.ID != full.ID || full.Messages[0]["createSurface"] == nil || delta.Messages[0]["updateDataModel"] == nil {
		t.Errorf("full/delta: %+v / %+v", full, delta)
	}
	fixtureGit(t, dir, "init", "-q")
	makeGitFile(t, dir, "staged.txt", "one")
	fixtureGit(t, dir, "add", "staged.txt")
	makeGitFile(t, dir, "untracked.txt", "two")
	view := readInsight(t, mux, at+"git", 200)
	if view.Empty || !strings.Contains(view.Fallback, "스테이징됨 · added · 1") || !strings.Contains(view.Fallback, "작업 트리 · untracked · 1") {
		t.Errorf("unexpected groups: %+v", view)
	}
	// A group disappeared. The new chart must replace the old components.
	fixtureGit(t, dir, "add", "untracked.txt")
	group := readInsight(t, mux, at+"git?presentation=panel&delta=1", 200)
	if group.Empty || len(group.Messages) < 3 || group.Messages[0]["createSurface"] == nil || group.Messages[1]["updateComponents"] == nil {
		t.Errorf("git delta: %+v", group)
	}
}

func TestUsageInsightKeepsOnlyReportedNumbers(t *testing.T) {
	const url = "/api/sessions/provider~ses_one/insights/usage"
	for _, test := range []struct {
		name          string
		manage        bool
		first, second string
		status        int
	}{
		{"not managed", false, "", "", 409},
		{"native unavailable", true, "", "", 502},
		{"different session", true, `{"id":"ses_other"}`, "", 409},
		{"context unavailable", true, `{"id":"ses_one"}`, "", 502},
		{"empty", true, `{"id":"ses_one"}`, `{}`, 200},
		{"reported", true, `{"id":"ses_one","tokens":{"input":23,"reasoning":0,"output":"?","total":35},"cost":0.5}`, `[{},{}]`, 200},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, mux := historyTestState(t, "v2", func(w http.ResponseWriter, r *http.Request) {
				var value string
				switch r.URL.Path {
				case "/api/session/ses_one":
					value = test.first
				case "/api/session/ses_one/context":
					value = test.second
				default:
					t.Errorf("unexpected path: %s", r.URL.Path)
				}
				if r.Method != "GET" || value == "" {
					http.Error(w, "not available", http.StatusBadGateway)
					return
				}
				fmt.Fprintf(w, `{"data":%s}`, value)
			})
			s.providers["provider"].manageSessions = test.manage
			s.insightRoutes(mux)
			got := readInsight(t, mux, url, test.status)
			if test.name == "reported" && got.Fallback != "input · 23 tokens\nreasoning · 0 tokens\ntotal · 35 tokens\nNative 비용 · 0.5\n현재 컨텍스트 항목 · 2" {
				t.Error(got.Fallback)
			}
			if test.name == "empty" && !got.Empty {
				t.Error("invented usage")
			}
		})
	}
}

func TestSessionInsightsKeepToolAndJobLimitsSeparate(t *testing.T) {
	s, mux := historyTestState(t, "v2", http.NotFound)
	s.insightRoutes(mux)
	const at = "/api/sessions/provider~ses_one/insights/"
	const key = "provider~ses_one"
	record := &sessionExecution{}
	s.executions[key] = record
	for i := range 50 {
		for _, kind := range []string{"tool", "job"} {
			item := ExecutionItem{Kind: kind, Status: "running", Title: fmt.Sprintf("%s-%d", kind, i), Source: "native", Observed: int64(i)}
			record.tracker.rows = append(record.tracker.rows, executionEntry{ExecutionItem: item})
		}
	}
	record.tracker.rows = append(record.tracker.rows, executionEntry{ExecutionItem: ExecutionItem{Kind: "subagent", Title: strings.Repeat("글", 401), Observed: 51}})
	for _, kind := range []string{"tasks", "tools"} {
		v := readInsight(t, mux, at+kind+"?delta=1", 200)
		if v.Empty || len(v.Messages) != 1 {
			t.Fatalf("missing %s", kind)
		}
		delta := object(v.Messages[0]["updateDataModel"])
		lines := rows(delta["value"])
		if delta["path"] != "/table/rows" || len(lines) != 48 {
			t.Fatalf("wrong %s rows: %d", kind, len(lines))
		}
		row := rows(lines[0])
		if kind == "tasks" && (row[0] != "subagent" || utf8.RuneCountInString(str(row[1])) != 400 || !strings.HasSuffix(str(row[1]), "…")) {
			t.Errorf("truncation: %v", row)
		}
		if kind == "tools" && (row[0] != "tool-49" || row[2] != "native") {
			t.Error(row)
		}
		if other := readInsight(t, mux, strings.Replace(at, "ses_one", "ses_other", 1)+kind, 200); !other.Empty {
			t.Error("foreign activity")
		}
	}
	readInsight(t, mux, at+"unknown", 404)
	if v := readInsight(t, mux, at+"collaboration", 200); !v.Empty {
		t.Error("invented collaboration")
	}
}
