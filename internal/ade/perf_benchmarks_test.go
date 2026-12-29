package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Reproducible Go microbenchmark suite for v0.10.5 performance tracking.
// Run with: go test -tags sqlite_fts5 -run='^$' -bench='^BenchmarkCore' -benchmem ./internal/ade

func BenchmarkCoreSSEBrokerPublish(b *testing.B) {
	for _, nClients := range []int{1, 10, 50} {
		b.Run(fmt.Sprintf("clients=%d", nClients), func(b *testing.B) {
			br := newSSEBroker()
			clients := make([]*sseClient, nClients)
			for i := range nClients {
				c := newSSEClient(fmt.Sprintf("c%d", i), false, "", "", true, i%2 == 0, map[string]bool{"s1": true, "s2": true})
				br.subscribe(c)
				clients[i] = c
			}
			ev := Event{
				Seq:           1,
				Key:           "s1",
				Kind:          "text",
				ProviderEpoch: "ep1",
				Data:          json.RawMessage(`{"key":"s1","providerEpoch":"ep1","id":"m1","role":"assistant","text":"streaming payload with moderate length text for benchmark"}`),
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				br.publish(ev, "ep1")
				for _, c := range clients {
					select {
					case <-c.ch:
					default:
					}
				}
			}
		})
	}
}

func benchmarkJSONLHistory(b *testing.B) string {
	b.Helper()
	dir := b.TempDir()
	path := filepath.Join(dir, "session-1000.jsonl")
	var sb strings.Builder
	sb.WriteString(`{"type":"session","id":"sess-1","cwd":"/work/repo","timestamp":"2026-12-20T00:00:00Z"}` + "\n")
	parent := "sess-1"
	for i := 1; i <= 1000; i++ {
		id := fmt.Sprintf("e-%04d", i)
		role := "user"
		content := fmt.Sprintf(`"Prompt turn %d analyzing internal/ade/state.go"`, i)
		if i%2 == 0 {
			role = "assistant"
			content = fmt.Sprintf(`[{"type":"thinking","thinking":"step %d reasoning"},{"type":"toolCall","id":"tc-%d","name":"read_file","arguments":{"path":"internal/ade/state.go"}},{"type":"text","text":"Answer for step %d with code and markdown details."}]`, i, i, i)
		}
		fmt.Fprintf(&sb, `{"type":"message","id":"%s","parentId":"%s","timestamp":"2026-12-20T00:%02d:%02dZ","message":{"role":"%s","content":%s}}`+"\n",
			id, parent, (i/60)%60, i%60, role, content)
		parent = id
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		b.Fatal(err)
	}
	return path
}

func BenchmarkCoreParseJSONLFile(b *testing.B) {
	path := benchmarkJSONLHistory(b)
	b.ReportAllocs()
	for b.Loop() {
		parsed, err := parseJSONLFile(path)
		if err != nil || len(parsed.Entries) != 1000 || len(parsed.TreeNodes) != 1000 ||
			len(parsed.ActiveBranch) != 1000 || parsed.ActiveLeafID != "e-1000" ||
			parsed.TreeNodes[999].Preview != "Answer for step 1000 with code and markdown details." {
			b.Fatalf("parse failed: %v", err)
		}
	}
}

func BenchmarkCoreJSONLSummary(b *testing.B) {
	path := benchmarkJSONLHistory(b)
	b.ReportAllocs()
	for b.Loop() {
		got, err := readJSONLFile(path, summaryOnly)
		if err != nil || got.Summary.ID != "sess-1" || got.Summary.Title != "Prompt turn 1 analyzing internal/ade/state.go" ||
			len(got.Entries) != 0 || len(got.TreeNodes) != 0 {
			b.Fatalf("summary failed: %v", err)
		}
	}
}

func BenchmarkCoreSurfaceDocValidAndEnvelope(b *testing.B) {
	v50 := 50.0
	v10 := 10.0
	v80 := 80.0
	done := true
	doc := surfaceDocument{
		Kind:     "panel",
		Title:    "Benchmark Surface",
		Fallback: "Summary",
		Layout:   "grid",
		State:    map[string]any{"seats": 10.0, "price": 29.0},
		Blocks: []surfaceBlock{
			{Kind: "heading", Label: "Overview", Text: "Performance Audit"},
			{Kind: "metric", Label: "Total", Expr: "fmt($seats * $price)", Tone: "good"},
			{Kind: "slider", Label: "Seats", Bind: "seats", Min: &v10, Max: &v80},
			{Kind: "bar", Label: "Latency", Points: []surfacePoint{{Label: "TTFT", Value: &v50}, {Label: "Gen", Value: &v80}}},
			{Kind: "checklist", Label: "Checks", Items: []surfaceCheck{{Label: "Vet", Done: &done}, {Label: "Race", Done: &done}}},
			{Kind: "finding", Label: "Issue", Severity: "high", Path: "internal/ade/state.go", Line: 120, Text: "Lock hold during I/O", Fix: "Snapshot before I/O"},
			{Kind: "workflow", Label: "Steps", Steps: []surfaceWorkflowStep{{Title: "Measure", Status: "done"}, {Title: "Optimize", Status: "current"}}},
			{Kind: "mermaid", Label: "Flow", Text: "flowchart LR\nA-->B\nB-->C"},
		},
	}
	if !doc.valid() {
		b.Fatal("benchmark doc must be valid")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !doc.valid() {
			b.Fatal("invalid")
		}
		_ = generatedSurfaceMessages("surf-1", doc, false)
	}
}

func BenchmarkCorePerformanceAggregate10k(b *testing.B) {
	rows := make([]ledgerRow, 10000)
	for i := range rows {
		base := int64(1_700_000_000_000 + i*5000)
		rows[i] = ledgerRow{
			Session:      fmt.Sprintf("s%d", i%50),
			Project:      "p1",
			Provider:     "oc",
			Model:        "anthropic/claude",
			Created:      base,
			Completed:    base + 3200,
			FirstTokenAt: base + 350,
			FirstTextAt:  base + 600,
			ToolMs:       800,
			TimingSource: timingSourceLive,
			Input:        2000,
			Output:       300,
			Reasoning:    120,
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var agg performanceAggregate
		for _, r := range rows {
			agg.addRow(r)
		}
		if agg.metrics() == nil {
			b.Fatal("nil metrics")
		}
	}
}

func BenchmarkCoreOTLPEncode50Spans(b *testing.B) {
	spans := make([]otlpSpan, 50)
	for i := range spans {
		spans[i] = otlpSpan{
			TraceID: otlpID(16, "trace", fmt.Sprintf("t%d", i)),
			SpanID:  otlpID(8, "span", fmt.Sprintf("s%d", i)),
			Name:    "chat",
			Kind:    3,
			Start:   "1700000000000000000",
			End:     "1700000002500000000",
			Attributes: []otlpAttribute{
				otlpString("gen_ai.operation.name", "chat"),
				otlpString("gen_ai.request.model", "claude-sonnet-4"),
				otlpInt("gen_ai.usage.input_tokens", 1234),
				otlpInt("gen_ai.usage.output_tokens", 567),
				otlpDouble("ez_code.performance.gen_tok_per_sec", 62.5),
			},
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := encodeTraces(productVersion, spans)
		if err != nil || len(raw) == 0 {
			b.Fatalf("encode failed: %v", err)
		}
	}
}

func BenchmarkCoreFTSWrite500(b *testing.B) {
	s, p := searchFixture(b)
	ws := Workspace{ID: "w1", Directory: b.TempDir()}
	s.projects["p1"] = Project{ID: "p1", Workspaces: []Workspace{ws}}
	msgs := make([]historyMessage, 500)
	for i := range msgs {
		msgs[i] = historyMessage{
			ID:   fmt.Sprintf("m-%04d", i),
			Role: "assistant",
			Text: fmt.Sprintf("Turn %d: Optimizing CPU rendering in web/src/components/ChatPane.tsx and 데이터베이스 성능최적화 점검 항목 %d", i, i),
		}
	}
	row := Session{Key: p.ID + "~s0", Native: "s0", Provider: p.ID, Workspace: ws.ID, Project: "p1", Title: "Perf Audit", Updated: 1000}
	progress := indexProgress{Owner: searchOwner(row, ws.Directory, p.Profile), Complete: true}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		row.Native = fmt.Sprintf("s-%d", i)
		row.Key = p.ID + "~" + row.Native
		progress.Owner = searchOwner(row, ws.Directory, p.Profile)
		if err := s.searchIndex.savePage(context.Background(), row, progress, true, msgs); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCoreSharedWriteDraft1000Rows(b *testing.B) {
	dir := b.TempDir()
	reg, _, err := openProjects(dir, "")
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = reg.db.Close() })
	payload := strings.Repeat("draft content line with unicode 한글 데이터 ", 200)
	for i := range 1000 {
		if _, _, err := reg.writeShared(context.Background(), sharedDrafts, fmt.Sprintf("oc~s%04d", i), payload, false); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := reg.writeShared(context.Background(), sharedDrafts, "oc~s0000", payload+fmt.Sprintf("%d", i), false); err != nil {
			b.Fatal(err)
		}
	}
}

// A directory with no regular files cannot reach the suggestions limit.
// The visit limit (including . and ..) still makes the result partial.
// Pages beyond it must not increase the cost of the lookup.
func BenchmarkCoreSparseFileSuggestions(b *testing.B) {
	for _, size := range []int{workspaceTreeScanLimit, workspaceTreeScanLimit * 2} {
		b.Run(fmt.Sprintf("entries=%d", size), func(b *testing.B) {
			dir := b.TempDir()
			for i := range size {
				if err := os.Symlink("missing", filepath.Join(dir, fmt.Sprintf("link-%05d", i))); err != nil {
					b.Fatal(err)
				}
			}
			mux := workspaceFileTestState(b, dir)
			b.ReportAllocs()
			for b.Loop() {
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/workspaces/ws-0/files?limit=25", nil))
				if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"entries":[],"truncated":true}` {
					b.Fatalf("%d: %.150s", w.Code, w.Body.String())
				}
			}
		})
	}
}

func BenchmarkCoreWorkspaceGitStatus(b *testing.B) {
	dir := b.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			b.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	run("init", "-q")
	run("config", "user.email", "bench@example.com")
	run("config", "user.name", "Bench")
	for i := range 100 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("file_%03d.go", i)), []byte("package main\nfunc f() {}\n"), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	run("add", ".")
	run("commit", "-q", "-m", "init")
	for _, name := range []string{"file_001.go", "file_002.go", "untracked.go"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("package main\nfunc f() { println(1) }\n"), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	run("add", "file_002.go")

	root, err := os.Open(dir)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = root.Close() })
	// Follow the handler: failing to discover HEAD would make all
	// tracked files look newly staged and skip the history reads.
	b.ReportAllocs()
	for b.Loop() {
		gw, available, err := discoverGit(b.Context(), root)
		if err != nil || !available || gw.head == "" {
			b.Fatalf("discovery: %v", err)
		}
		st, err := gw.status(b.Context())
		if err != nil || !st.Available || st.Truncated || st.Branch == "" || len(st.Changes) != 3 || len(st.Staged) != 1 || len(st.Unstaged) != 2 || len(st.Commits) != 1 {
			b.Fatalf("status failed: %v %+v", err, st)
		}
	}
}
