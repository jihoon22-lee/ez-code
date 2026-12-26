package ade

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ez-code/internal/compat"
)

func formatCanarySummaryMarkdown(version string, report compat.Report) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("## OpenCode Upstream Canary (`%s`)\n\n", version))
	b.WriteString(fmt.Sprintf("- **Support Tier:** `%s`\n", report.Tier))
	if report.MinSupported != "" && report.MaxMajorExclusive > 0 {
		b.WriteString(fmt.Sprintf("- **Support Range:** `>= %s, < %d.0.0` (latest verified `%s`)\n",
			report.MinSupported, report.MaxMajorExclusive, report.LatestVerified))
	}
	b.WriteString(fmt.Sprintf("- **Core Contract OK:** `%t` · **Enabled:** `%d/%d` (limited: `%d`)\n\n",
		report.CoreOK, report.EnabledCount, report.TotalCount, report.LimitedCount))
	if report.SchemaProblem != "" {
		b.WriteString(fmt.Sprintf("> Schema problem: %s\n\n", report.SchemaProblem))
	}
	b.WriteString("| Feature | State | Source | Since | Note |\n")
	b.WriteString("|---|---|---|---|---|\n")
	for _, f := range report.Features {
		note := f.Reason
		if len(f.Missing) > 0 {
			note = strings.TrimSpace(note + " Missing: " + strings.Join(f.Missing, ", "))
		}
		note = strings.ReplaceAll(strings.ReplaceAll(note, "\n", " "), "|", "\\|")
		b.WriteString(fmt.Sprintf("| `%s` (%s) | `%s` | `%s` | `%s` | %s |\n",
			f.ID, f.Label, f.State, f.Source, f.SinceVersion, note))
	}
	return b.String()
}

func TestCanaryOpenCodeSummaryHelper(t *testing.T) {
	m := compat.Default()
	report := m.EvaluateProvider(compat.EvaluationInput{
		Protocol:      "v2",
		Version:       "2.9.0",
		SchemaProblem: "temporary fetch error",
	})
	md := formatCanarySummaryMarkdown("2.9.0", report)
	for _, want := range []string{"OpenCode Upstream Canary (`2.9.0`)", "`compatible_newer`", "temporary fetch error", "| Feature | State |"} {
		if !strings.Contains(md, want) {
			t.Fatalf("canary summary missing %q:\n%s", want, md)
		}
	}
}

// TestCanaryOpenCodeBinary starts an isolated OpenCode binary pointed to by
// EZ_CANARY_OPENCODE_BIN with an offline mock configuration (no model calls,
// no user credentials), evaluates its live /openapi.json contract against
// internal/compat, and writes a Markdown summary when EZ_CANARY_SUMMARY_FILE is set.
func TestCanaryOpenCodeBinary(t *testing.T) {
	bin := strings.TrimSpace(os.Getenv("EZ_CANARY_OPENCODE_BIN"))
	if bin == "" {
		t.Skip("set EZ_CANARY_OPENCODE_BIN to run upstream OpenCode canary verification")
	}
	dir := t.TempDir()
	profile := filepath.Join(dir, "profile")
	work := filepath.Join(dir, "work")
	for _, sub := range []string{"home", "config", "data", "cache", "state", "runtime", "tmp"} {
		if err := os.MkdirAll(filepath.Join(profile, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(profile, "config", "offline.json")
	cfgJSON := `{"update":"disable","share":"disabled","model":"local/fixture","providers":{"local":{"name":"Offline","package":"@opencode/ai/providers/openai-compatible","settings":{"baseURL":"http://127.0.0.1:1"},"models":{"fixture":{}}}}}`
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	p, err := startProvider(ctx, Config{
		ID:           "canary-opencode",
		Name:         "OpenCode Canary",
		Protocol:     "v2",
		Management:   "external",
		PluginPolicy: "disabled",
		Executable:   bin,
		Profile:      profile,
		NativeConfig: cfgPath,
	}, work, "", nil)
	if err != nil {
		t.Fatalf("start canary OpenCode %s: %v", bin, err)
	}
	defer func() {
		cancel()
		<-p.exited
	}()

	report := p.compatibilityReport(false, 0, false)
	// Even when the latest upstream release matches our newest official anchor
	// (skipping startup schema fetch), fetch and verify its live /openapi.json.
	if p.compatChecks == nil {
		schema, problem := p.fetchNativeSchema(ctx)
		if problem != "" {
			t.Fatalf("fetch live /openapi.json from canary OpenCode %s: %s", p.Version, problem)
		}
		checks := compat.Default().EvaluateOpenAPISchema(protocolOpenCodeV2, schema.Operations, schema.Events, schema.groupProblems)
		report = compat.Default().EvaluateProvider(compat.EvaluationInput{
			Protocol:      protocolOpenCodeV2,
			Version:       p.Version,
			OfficialHash:  p.upstream,
			OpenAPIChecks: checks,
		})
	}
	md := formatCanarySummaryMarkdown(p.Version, report)
	t.Log("\n" + md)
	if summaryFile := strings.TrimSpace(os.Getenv("EZ_CANARY_SUMMARY_FILE")); summaryFile != "" {
		f, err := os.OpenFile(summaryFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatalf("open summary file: %v", err)
		}
		_, writeErr := f.WriteString(md + "\n")
		closeErr := f.Close()
		if writeErr != nil || closeErr != nil {
			t.Fatalf("write summary file: write=%v close=%v", writeErr, closeErr)
		}
	}
	if !report.CoreOK {
		t.Fatalf("upstream OpenCode %s failed core/permissions contract (tier=%s, schemaProblem=%q)", p.Version, report.Tier, report.SchemaProblem)
	}
}
