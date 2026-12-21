package ade

import "testing"

func TestSurfaceBlocksExtendedValidation(t *testing.T) {
	p50 := 50.0
	validBlocks := []surfaceBlock{
		{Kind: "finding", Label: "Retry drops payload", Severity: "high", Tone: "bad", Path: "internal/ade/queue.go", Line: 88, Text: "requeue only forwards id", Fix: "Pass full payload"},
		{Kind: "workflow", Label: "Release pipeline", Steps: []surfaceWorkflowStep{{Title: "Build", Status: "done"}, {Title: "Verify", Detail: "CI", Status: "running"}}},
		{Kind: "mermaid", Label: "Architecture", Text: "flowchart LR\n  A[Client] --> B[Daemon]"},
		{Kind: "code", Label: "Snippet", Path: "cmd/ez-code/main.go", Line: 12, Language: "go", Code: "func main() {}"},
		{Kind: "diff", Label: "Patch", Code: "--- a/x.go\n+++ b/x.go\n@@ -1 +1 @@\n-old\n+new"},
		{Kind: "tabs", Label: "Views", Tabs: []surfaceTab{
			{Label: "Metrics", Blocks: []surfaceBlock{{Kind: "metric", Label: "P95", Text: "18ms", Tone: "good"}}},
			{Label: "Progress", Blocks: []surfaceBlock{{Kind: "progress", Label: "Coverage", Value: &p50, Tone: "info"}}},
		}},
		{Kind: "details", Label: "More info", Open: true, Blocks: []surfaceBlock{{Kind: "markdown", Label: "Notes", Text: "**bold** text"}}},
		{Kind: "grid", Label: "KPIs", Columns: 3, Blocks: []surfaceBlock{{Kind: "metric", Label: "Pass", Text: "100%", Tone: "good"}}},
	}
	doc := surfaceDocument{
		Kind:     "panel",
		Layout:   "grid",
		Title:    "Extended A2UI Panel",
		Fallback: "Summary",
		Blocks:   validBlocks,
	}
	if !doc.valid() {
		t.Fatalf("expected extended panel document to be valid")
	}

	invalidCases := []struct {
		name  string
		block surfaceBlock
	}{
		{"invalid tone", surfaceBlock{Kind: "card", Label: "X", Text: "ok", Tone: "rainbow"}},
		{"invalid severity", surfaceBlock{Kind: "finding", Label: "X", Text: "ok", Severity: "extreme"}},
		{"severity on non-finding", surfaceBlock{Kind: "card", Label: "X", Text: "ok", Severity: "high"}},
		{"finding bad path", surfaceBlock{Kind: "finding", Label: "X", Text: "ok", Path: "../secret"}},
		{"empty mermaid", surfaceBlock{Kind: "mermaid", Label: "Diag", Text: "   "}},
		{"code with neither path nor code", surfaceBlock{Kind: "code", Label: "Empty"}},
		{"workflow invalid status", surfaceBlock{Kind: "workflow", Label: "Flow", Steps: []surfaceWorkflowStep{{Title: "A", Status: "flying"}}}},
		{"tabs empty", surfaceBlock{Kind: "tabs", Label: "Tabs"}},
		{"grid invalid columns", surfaceBlock{Kind: "grid", Label: "Grid", Columns: 9, Blocks: []surfaceBlock{{Kind: "text", Label: "A", Text: "B"}}}},
		{"excessive nesting depth", surfaceBlock{
			Kind:  "details",
			Label: "L0",
			Blocks: []surfaceBlock{{
				Kind:  "details",
				Label: "L1",
				Blocks: []surfaceBlock{{
					Kind:   "details",
					Label:  "L2",
					Blocks: []surfaceBlock{{Kind: "text", Label: "L3", Text: "too deep"}},
				}},
			}},
		}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.block.valid() {
				t.Fatalf("expected block %q to be invalid", tc.name)
			}
		})
	}
}
