package ade

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type exportFixture struct {
	WorkspaceDir string           `json:"workspaceDir"`
	Messages     []historyMessage `json:"messages"`
	Surfaces     []struct {
		Message, Title, Kind string
	} `json:"surfaces"`
	Meta struct {
		Title, Project, Workspace, Provider, Model string
		ExportedAt                                 int64
	} `json:"meta"`
}

func renderFixture(t *testing.T, tools bool) (string, string) {
	t.Helper()
	raw, err := os.ReadFile("../../web/src/lib/export-fixture/conversation.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture exportFixture
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	e := &markdownExport{w: &out, loc: time.UTC, tools: tools, dir: fixture.WorkspaceDir}
	for _, s := range fixture.Surfaces {
		e.surfaces = append(e.surfaces, surfaceSummary{s.Message, s.Title, s.Kind})
	}
	m := fixture.Meta
	meta := exportMeta{Title: m.Title, Project: m.Project, Workspace: m.Workspace, Provider: m.Provider, Model: m.Model,
		ExportedAt: time.UnixMilli(m.ExportedAt)}
	if err = e.header(meta, 0); err != nil {
		t.Fatal(err)
	}
	for _, msg := range fixture.Messages {
		if err = e.message(msg); err != nil {
			t.Fatal(err)
		}
	}
	if err = e.finish(false); err != nil {
		t.Fatal(err)
	}
	name := "expected.md"
	if tools {
		name = "expected-tools.md"
	}
	want, err := os.ReadFile("../../web/src/lib/export-fixture/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return out.String(), string(want)
}

// The web serializer renders the same fixture to the same bytes.
func TestExportMarkdownMatchesSharedFixture(t *testing.T) {
	for _, tools := range []bool{false, true} {
		got, want := renderFixture(t, tools)
		if got != want {
			t.Fatalf("tools=%v export differs from the shared fixture:\n--- got\n%s\n--- want\n%s", tools, got, want)
		}
	}
}

// exportNative serves a V2 session whose messages are numbered msg_0001…
// in chronological order, paged newest first like OpenCode V2.
type exportNative struct {
	t        *testing.T
	messages []obj
	mu       sync.Mutex
	reads    map[string]int
	hook     func(cursor string, read int) bool // false = fail the request
}

func newExportNative(t *testing.T, count int) *exportNative {
	n := &exportNative{t: t, reads: map[string]int{}}
	for i := 1; i <= count; i++ {
		id := fmt.Sprintf("msg_%04d", i)
		created := float64(1765260000000 + int64(i)*1000)
		if i%2 == 1 {
			n.messages = append(n.messages, obj{"id": id, "type": "user", "text": "질문 " + strconv.Itoa(i), "time": obj{"created": created}})
		} else {
			n.messages = append(n.messages, obj{"id": id, "type": "assistant", "time": obj{"created": created},
				"model": obj{"id": "demo", "providerID": "demo"}, "content": []any{
					obj{"type": "tool", "id": "prt_tool_" + id, "name": "bash",
						"state": obj{"status": "completed", "input": obj{"command": "echo " + id}, "output": "out " + id}},
					obj{"type": "reasoning", "text": "private thought"},
					obj{"type": "text", "text": "답변 " + strconv.Itoa(i)},
				}})
		}
	}
	return n
}

func (n *exportNative) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/api/session/ses_") || !strings.HasSuffix(r.URL.Path, "/message") {
		http.NotFound(w, r)
		return
	}
	query := r.URL.Query()
	limit, _ := strconv.Atoi(query.Get("limit"))
	cursor := query.Get("cursor")
	n.mu.Lock()
	n.reads[cursor]++
	read := n.reads[cursor]
	hook := n.hook
	n.mu.Unlock()
	if hook != nil && !hook(cursor, read) {
		http.Error(w, "native failure", http.StatusInternalServerError)
		return
	}
	offset := 0
	if cursor != "" {
		offset, _ = strconv.Atoi(strings.TrimPrefix(cursor, "off-"))
	}
	end := len(n.messages) - offset
	start := max(0, end-limit)
	page := slices.Clone(n.messages[start:end])
	slices.Reverse(page)
	next := any(nil)
	if start > 0 {
		next = "off-" + strconv.Itoa(offset+len(page))
	}
	json.NewEncoder(w).Encode(obj{"data": page, "cursor": obj{"next": next}})
}

func exportTestState(t *testing.T, native http.Handler) (*State, *http.ServeMux) {
	t.Helper()
	s, mux := historyTestState(t, "v2", native.ServeHTTP)
	s.exportRoutes(mux)
	s.mu.Lock()
	p := s.projects["one"]
	p.Name = "데모"
	p.Workspaces[0].Branch = "main"
	s.projects["one"] = p
	s.providers["provider"].Name = "OpenCode"
	row := s.sessions["provider~ses_one"]
	row.Title = "설치: 정리/요약"
	row.Model = "demo/demo"
	s.sessions["provider~ses_one"] = row
	s.mu.Unlock()
	return s, mux
}

func exportGET(mux *http.ServeMux, key, query string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/sessions/"+key+"/export"+query, nil))
	return response
}

type exportJSONDoc struct {
	Format       string
	Session      map[string]string
	OmittedOlder int
	Tools        bool
	Truncated    bool
	Messages     []historyMessage
}

func exportReadJSON(t *testing.T, response *httptest.ResponseRecorder) exportJSONDoc {
	t.Helper()
	var doc exportJSONDoc
	if response.Code != http.StatusOK {
		t.Fatalf("export = %d: %s", response.Code, response.Body)
	}
	if err := json.Unmarshal(response.Body.Bytes(), &doc); err != nil {
		t.Fatalf("invalid JSON export: %v\n%s", err, response.Body)
	}
	return doc
}

func exportIDs(doc exportJSONDoc) []string {
	ids := make([]string, len(doc.Messages))
	for i, m := range doc.Messages {
		ids[i] = m.ID
	}
	return ids
}

func wantIDs(from, to int) []string {
	var ids []string
	for i := from; i <= to; i++ {
		ids = append(ids, fmt.Sprintf("msg_%04d", i))
	}
	return ids
}

func TestExportWalksEveryPageInOrder(t *testing.T) {
	native := newExportNative(t, 250)
	_, mux := exportTestState(t, native)

	doc := exportReadJSON(t, exportGET(mux, "provider~ses_one", "?format=json"))
	if !slices.Equal(exportIDs(doc), wantIDs(1, 250)) || doc.OmittedOlder != 0 || doc.Truncated || doc.Format != "ez-code.conversation/1" {
		t.Fatalf("JSON export = %v (omitted %d)", exportIDs(doc), doc.OmittedOlder)
	}
	for _, m := range doc.Messages {
		for _, part := range m.Parts {
			if part.Kind == "tool" || part.Kind == "reasoning" {
				t.Fatalf("tools=0 JSON kept a %s part", part.Kind)
			}
		}
	}
	if doc.Session["title"] != "설치: 정리/요약" || doc.Session["project"] != "데모" || doc.Session["workspace"] != "main" {
		t.Fatalf("session facts = %v", doc.Session)
	}

	response := exportGET(mux, "provider~ses_one", "")
	body := response.Body.String()
	if response.Code != http.StatusOK || !strings.HasPrefix(response.Header().Get("Content-Type"), "text/markdown") {
		t.Fatalf("markdown export = %d %s", response.Code, response.Header())
	}
	if got := strings.Count(body, "\n## 사용자"); got != 125 {
		t.Fatalf("user headings = %d", got)
	}
	if !strings.HasPrefix(body, "# 설치: 정리/요약\n\n- 프로젝트: 데모 · 워크스페이스: main · Provider: OpenCode · 모델: demo/demo\n") {
		t.Fatalf("header = %q", body[:min(len(body), 200)])
	}
	if first, last := strings.Index(body, "질문 1\n"), strings.Index(body, "답변 250\n"); first < 0 || last < first {
		t.Fatalf("order wrong: first=%d last=%d", first, last)
	}
	if strings.Contains(body, "**도구**") || strings.Contains(body, "private thought") || strings.Contains(body, "/tmp/one") {
		t.Fatal("tools=0 markdown leaked steps, reasoning or the workspace path")
	}
	// Two page walks: cursors once, middle pages once more, head and tail reused.
	native.mu.Lock()
	reads := map[string]int{}
	for k, v := range native.reads {
		reads[k] = v
	}
	native.mu.Unlock()
	if reads[""] != 2 || reads["off-100"] != 4 || reads["off-200"] != 2 {
		t.Fatalf("native reads = %v", reads)
	}
}

func TestExportToolsRangeAndCap(t *testing.T) {
	_, mux := exportTestState(t, newExportNative(t, 250))
	tools := exportGET(mux, "provider~ses_one", "?tools=1").Body.String()
	if !strings.Contains(tools, "> **도구** `bash` · 완료\n> 입력: `echo msg_0002`") || strings.Contains(tools, "private thought") {
		t.Fatalf("tools=1 markdown missing the step or leaked reasoning:\n%s", tools[:min(len(tools), 900)])
	}
	toolsJSON := exportReadJSON(t, exportGET(mux, "provider~ses_one", "?format=json&tools=1"))
	if !slices.ContainsFunc(toolsJSON.Messages[1].Parts, func(p conversationPart) bool { return p.Kind == "tool" }) {
		t.Fatalf("tools=1 JSON dropped the tool part: %+v", toolsJSON.Messages[1].Parts)
	}

	ranged := exportReadJSON(t, exportGET(mux, "provider~ses_one", "?format=json&from=msg_0099&to=msg_0102"))
	if !slices.Equal(exportIDs(ranged), wantIDs(99, 102)) {
		t.Fatalf("from/to across a page boundary = %v", exportIDs(ranged))
	}
	fromOnly := exportReadJSON(t, exportGET(mux, "provider~ses_one", "?format=json&from=msg_0240"))
	if !slices.Equal(exportIDs(fromOnly), wantIDs(240, 250)) {
		t.Fatalf("from only = %v", exportIDs(fromOnly))
	}
	toOnly := exportReadJSON(t, exportGET(mux, "provider~ses_one", "?format=json&to=msg_0003"))
	if !slices.Equal(exportIDs(toOnly), wantIDs(1, 3)) {
		t.Fatalf("to only = %v", exportIDs(toOnly))
	}
	for _, query := range []string{"?from=msg_0300", "?to=msg_9999", "?from=msg_0010&to=msg_0005"} {
		if got := exportGET(mux, "provider~ses_one", query); got.Code != http.StatusNotFound {
			t.Fatalf("%s = %d", query, got.Code)
		}
	}

	previous := exportMessageCap
	exportMessageCap = 120
	t.Cleanup(func() { exportMessageCap = previous })
	capped := exportReadJSON(t, exportGET(mux, "provider~ses_one", "?format=json"))
	if capped.OmittedOlder != 120 || !slices.Equal(exportIDs(capped), wantIDs(131, 250)) {
		t.Fatalf("capped export = %d messages from %v (omitted %d)", len(capped.Messages), capped.Messages[0].ID, capped.OmittedOlder)
	}
	notice := exportGET(mux, "provider~ses_one", "").Body.String()
	if !strings.Contains(notice, "> 최근 메시지 120개만 포함했습니다. 이전 기록은 생략되었습니다.") || strings.Contains(notice, "질문 129\n") {
		t.Fatal("capped markdown lacks the notice or kept an older message")
	}
}

func TestExportByteCapEndsWithNotice(t *testing.T) {
	_, mux := exportTestState(t, newExportNative(t, 250))
	previous := exportByteCap
	exportByteCap = 4 << 10
	t.Cleanup(func() { exportByteCap = previous })
	body := exportGET(mux, "provider~ses_one", "").Body.String()
	if !strings.HasSuffix(body, "> 문서 크기 한도에 도달해 이후 메시지를 생략했습니다.\n") || len(body) > 8<<10 || strings.Contains(body, "답변 250") {
		t.Fatalf("byte cap: %d bytes, tail %q", len(body), body[max(0, len(body)-120):])
	}
	doc := exportReadJSON(t, exportGET(mux, "provider~ses_one", "?format=json"))
	if !doc.Truncated || len(doc.Messages) == 0 || len(doc.Messages) >= 250 {
		t.Fatalf("JSON byte cap: truncated=%v messages=%d", doc.Truncated, len(doc.Messages))
	}
}

func TestExportOwnershipOfflineAndInputs(t *testing.T) {
	s, mux := exportTestState(t, newExportNative(t, 3))
	if got := exportGET(mux, "provider~ses_missing", ""); got.Code != http.StatusNotFound {
		t.Fatalf("unknown session = %d", got.Code)
	}
	for _, query := range []string{"?format=html", "?tools=yes", "?from=a/b", "?format=json&format=json", "?directory=/etc", "?limit=5"} {
		if got := exportGET(mux, "provider~ses_one", query); got.Code != http.StatusBadRequest {
			t.Fatalf("bad query %s = %d", query, got.Code)
		}
	}

	// A sub-agent session is exported on its own key and names its parent.
	s.mu.Lock()
	child := s.sessions["provider~ses_one"]
	child.Key, child.Native, child.ParentNative, child.Title = "provider~ses_child", "ses_child", "ses_one", "하위 작업"
	s.sessions[child.Key] = child
	s.mu.Unlock()
	childDoc := exportGET(mux, child.Key, "")
	if childDoc.Code != http.StatusOK || !strings.HasPrefix(childDoc.Body.String(), "# 하위 작업\n") ||
		!strings.Contains(childDoc.Body.String(), "\n- 상위 세션: 설치: 정리/요약\n") {
		t.Fatalf("child export = %d %q", childDoc.Code, childDoc.Body.String()[:min(childDoc.Body.Len(), 300)])
	}

	s.mu.Lock()
	s.health["provider"] = Health{}
	s.mu.Unlock()
	offline := exportGET(mux, "provider~ses_one", "")
	if offline.Code != http.StatusServiceUnavailable || !strings.Contains(offline.Body.String(), "오프라인") {
		t.Fatalf("offline export = %d %s", offline.Code, offline.Body)
	}

	s.mu.Lock()
	s.health["provider"] = Health{API: true}
	delete(s.projects, "one")
	s.mu.Unlock()
	if got := exportGET(mux, "provider~ses_one", ""); got.Code != http.StatusNotFound {
		t.Fatalf("unregistered workspace export = %d", got.Code)
	}
}

func TestExportStaleScopeBeforeStreaming(t *testing.T) {
	var s *State
	native := newExportNative(t, 250)
	native.hook = func(cursor string, read int) bool {
		if cursor == "off-100" && read == 1 {
			s.mu.Lock()
			delete(s.projects, "one")
			s.mu.Unlock()
		}
		return true
	}
	s, mux := exportTestState(t, native)
	if got := exportGET(mux, "provider~ses_one", ""); got.Code != http.StatusConflict || strings.Contains(got.Body.String(), "질문") {
		t.Fatalf("stale export = %d %s", got.Code, got.Body)
	}
}

// The document reaches the client while later pages are still being read,
// and a failure after the headers aborts instead of ending like a whole file.
func TestExportStreamsAndAbortsOnLateFailure(t *testing.T) {
	native := newExportNative(t, 250)
	release := make(chan struct{})
	var fail atomic.Bool
	native.hook = func(cursor string, read int) bool {
		if cursor == "off-100" && read == 2 {
			<-release
			return !fail.Load()
		}
		return true
	}
	_, mux := exportTestState(t, native)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	for _, failing := range []bool{false, true} {
		fail.Store(failing)
		native.mu.Lock()
		native.reads = map[string]int{}
		native.mu.Unlock()
		response, err := http.Get(server.URL + "/api/sessions/provider~ses_one/export")
		if err != nil {
			t.Fatal(err)
		}
		if disposition := response.Header.Get("Content-Disposition"); !strings.Contains(disposition, `filename="conversation-`) ||
			!strings.Contains(disposition, "filename*=UTF-8''%EC%84%A4%EC%B9%98%20%EC%A0%95%EB%A6%AC%20%EC%9A%94%EC%95%BD-") {
			t.Fatalf("Content-Disposition = %q", disposition)
		}
		reader := bufio.NewReader(response.Body)
		first, err := reader.ReadString('\n')
		if err != nil || first != "# 설치: 정리/요약\n" {
			t.Fatalf("first line before the last page = %q, %v", first, err)
		}
		close(release)
		rest, err := io.ReadAll(reader)
		response.Body.Close()
		if failing {
			if err == nil {
				t.Fatalf("late failure ended cleanly with %d bytes", len(rest))
			}
		} else if err != nil || !strings.HasSuffix(string(rest), "답변 250\n") {
			t.Fatalf("stream end = %v %q", err, string(rest[max(0, len(rest)-40):]))
		}
		release = make(chan struct{})
	}
}

func TestExportFilename(t *testing.T) {
	at := time.Date(2026, 12, 9, 14, 3, 0, 0, time.Local)
	cases := map[string]string{
		"설치 절차 정리":               "설치 절차 정리-20261209-1403.md",
		"../a/b:c*?\x07 \"d\"":   "a b c d-20261209-1403.md",
		"   ":                    "대화-20261209-1403.md",
		strings.Repeat("가", 200): strings.Repeat("가", 80) + "-20261209-1403.md",
		"line\nbreak\ttab":       "line break tab-20261209-1403.md",
		"..hidden..":             "hidden-20261209-1403.md",
	}
	for title, want := range cases {
		if got := exportFilename(title, at, "md"); got != want {
			t.Errorf("exportFilename(%q) = %q, want %q", title, got, want)
		}
	}
	if got := exportDisposition("a b.md", at, "md"); got != `attachment; filename="conversation-20261209-1403.md"; filename*=UTF-8''a%20b.md` {
		t.Fatalf("disposition = %q", got)
	}
}

func TestExportFeatureDeclared(t *testing.T) {
	if !slices.Contains(daemonFeatures, "conversation-export") {
		t.Fatal("conversation-export missing from daemonFeatures")
	}
	if slices.Contains(gatewayFeatures, "conversation-export") {
		t.Fatal("the Gateway must keep working with a Daemon without conversation-export")
	}
}
