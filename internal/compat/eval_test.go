package compat

import (
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

var updateCompatDoc = flag.Bool("update-compat-doc", false, "write docs/compatibility.md from internal/compat/manifest.json")

func TestParseAndCompareSemver(t *testing.T) {
	for raw, want := range map[string]string{
		"2.6.7":                 "2.6.7",
		"v2.6.7":                "2.6.7",
		"opencode v2.4.3":       "2.4.3",
		"omp/19.8.11":           "19.8.11",
		"omp v19.8.0":           "19.8.0",
		"pi/1.11.0":             "1.11.0",
		"pi v1.10.0":            "1.10.0",
		"codex-cli 0.180.0":     "0.180.0",
		"2.1.357 (Claude Code)": "2.1.357",
		"2.7.0-rc.1+build.42":   "2.7.0-rc.1",
		"2.4":                   "2.4.0",
		"  v19.8.12-beta.2  ":   "19.8.12-beta.2",
	} {
		got, ok := ParseSemver(raw)
		if !ok || got.String() != want {
			t.Errorf("ParseSemver(%q) = (%v, %v), want %q", raw, got, ok, want)
		}
	}
	for _, bad := range []string{"", "latest", "2", "2.6.7.1", "2.-1.0", "2.x.0", "2..3"} {
		if _, ok := ParseSemver(bad); ok {
			t.Errorf("ParseSemver(%q) unexpectedly succeeded", bad)
		}
	}

	ordered := []string{"2.2.5", "2.4.3", "2.5.1", "2.6.3-alpha.1", "2.6.3-alpha.2", "2.6.3-beta.1", "2.6.3-rc.1", "2.6.3", "2.6.7", "2.10.0", "3.0.0"}
	for i := range ordered {
		for j := range ordered {
			got := CompareSemver(ordered[i], ordered[j])
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got != want {
				t.Errorf("CompareSemver(%q, %q) = %d, want %d", ordered[i], ordered[j], got, want)
			}
		}
	}
	if !AtLeast("2.6.7", "2.6.3") || AtLeast("2.6.3-rc.1", "2.6.3") || AtLeast("bad", "2.2.5") || !AtLeast("anything", "") {
		t.Fatal("AtLeast check failed")
	}
}

func TestDefaultManifestValidates(t *testing.T) {
	m := Default()
	if err := m.Validate(); err != nil {
		t.Fatalf("Default().Validate() = %v", err)
	}
	for _, proto := range []string{"v2", "pi-rpc", "omp-acp", "codex-app-server", "claude-code", "antigravity-acp", "acp"} {
		if _, ok := m.Provider(proto); !ok {
			t.Errorf("missing provider %q", proto)
		}
	}
	// Empty protocol aliases to OpenCode V2.
	if p, ok := m.Provider(""); !ok || p.Protocol != "v2" {
		t.Fatalf("empty protocol lookup = (%q, %v)", p.Protocol, ok)
	}
}

// Each answer about the state asks for the manifest several times for each
// Provider, while nothing else of the Daemon goes on (State.mu).
func TestTheManifestIsNotCopiedForEveryReader(t *testing.T) {
	if n := testing.AllocsPerRun(100, func() { _ = Default() }); n != 0 {
		t.Errorf("asking for the manifest takes %v allocations", n)
	}
	// All share it, so what evaluates and renders it must leave it alone.
	for _, spec := range Default().Providers {
		for _, version := range append(spec.AnchorVersions(), "", "0.0.1", "99.0.0") {
			Default().EvaluateProvider(EvaluationInput{Protocol: spec.Protocol, Version: version, OfficialHash: true, TrustSecurityBoundaries: true})
			Default().EvaluateProvider(EvaluationInput{Protocol: spec.Protocol, Version: version,
				OpenAPIChecks: Default().EvaluateOpenAPISchema(spec.Protocol, []string{"GET /api/session"}, nil, map[string][]string{"automations": {"x"}})})
		}
	}
	RenderMarkdown(Default())
	if fresh := parsedManifest(t); !reflect.DeepEqual(Default(), fresh) {
		t.Error("a reader changed the manifest that all share")
	}
}

// parsedManifest is one that a test may change.
func parsedManifest(t *testing.T) Manifest {
	t.Helper()
	m, err := ParseManifest(manifestJSON)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestManifestValidationRejectsBrokenSpecs(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Manifest)
	}{
		{"wrong schemaVersion", func(m *Manifest) { m.SchemaVersion = 2 }},
		{"no providers", func(m *Manifest) { m.Providers = nil }},
		{"duplicate protocol", func(m *Manifest) { m.Providers = append(m.Providers, m.Providers[0]) }},
		{"min above latest", func(m *Manifest) { m.Providers[0].Range.MinSupported = "2.9.0" }},
		{"maxMajor too small", func(m *Manifest) { m.Providers[0].Range.MaxMajorExclusive = 2 }},
		{"continuous without range", func(m *Manifest) { m.Providers[0].Range = nil }},
		{"non-ascending anchors", func(m *Manifest) {
			m.Providers[0].Anchors[0], m.Providers[0].Anchors[1] = m.Providers[0].Anchors[1], m.Providers[0].Anchors[0]
		}},
		{"missing latest anchor", func(m *Manifest) { m.Providers[0].Anchors = m.Providers[0].Anchors[:len(m.Providers[0].Anchors)-1] }},
		{"openapi without contract", func(m *Manifest) { m.Providers[0].Features[0].Contract = nil }},
		{"duplicate operation", func(m *Manifest) {
			op := m.Providers[0].Features[0].Contract.Operations[0]
			m.Providers[0].Features[1].Contract.Operations = append(m.Providers[0].Features[1].Contract.Operations, op)
		}},
		{"duplicate event", func(m *Manifest) {
			ev := m.Providers[0].Features[0].Contract.Events[0]
			m.Providers[0].Features[1].Contract.Events = append(m.Providers[0].Features[1].Contract.Events, ev)
		}},
		{"unknown requiresContract", func(m *Manifest) { m.Providers[0].Features[0].RequiresContract = "nope" }},
		{"unknown timeline added feature", func(m *Manifest) {
			m.Providers[0].Timeline[0].Added = append(m.Providers[0].Timeline[0].Added, "ghost")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := parsedManifest(t)
			tc.mutate(&m)
			if err := m.Validate(); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestEvaluateVersionBoundaries(t *testing.T) {
	m := Default()
	cases := []struct {
		protocol string
		version  string
		official bool
		wantTier string
		inRange  bool
	}{
		// OpenCode V2 (continuous, requireHashForAnchor=true)
		{"v2", "2.1.9", false, TierOutsideRange, false},
		{"v2", "2.2.5", true, TierVerifiedAnchor, true},
		{"v2", "2.2.5", false, TierVerifiedRange, true},
		{"v2", "2.6.5", false, TierVerifiedRange, true},
		{"v2", "2.6.7", true, TierVerifiedAnchor, true},
		{"v2", "2.6.7", false, TierVerifiedRange, true},
		{"v2", "2.6.8", false, TierCompatibleNewer, true},
		{"v2", "2.9.0", false, TierCompatibleNewer, true},
		{"v2", "3.0.0", false, TierOutsideRange, false},
		{"v2", "", false, TierOutsideRange, false},

		// Pi (continuous, requireHashForAnchor=false)
		{"pi-rpc", "1.9.9", false, TierOutsideRange, false},
		{"pi-rpc", "1.10.0", false, TierVerifiedAnchor, true},
		{"pi-rpc", "1.10.4", false, TierVerifiedRange, true},
		{"pi-rpc", "1.11.0", false, TierVerifiedRange, true},
		{"pi-rpc", "1.12.0", false, TierVerifiedAnchor, true},
		{"pi-rpc", "1.13.0", false, TierCompatibleNewer, true},
		{"pi-rpc", "2.0.0", false, TierOutsideRange, false},

		// OMP (continuous, requireHashForAnchor=false)
		{"omp-acp", "19.7.9", false, TierOutsideRange, false},
		{"omp-acp", "19.8.0", false, TierVerifiedAnchor, true},
		{"omp-acp", "19.8.5", false, TierVerifiedRange, true},
		{"omp-acp", "19.8.11", false, TierVerifiedAnchor, true},
		{"omp-acp", "19.8.12", false, TierVerifiedRange, true},
		{"omp-acp", "19.8.14", false, TierVerifiedAnchor, true},
		{"omp-acp", "19.9.0", false, TierCompatibleNewer, true},
		{"omp-acp", "20.0.0", false, TierOutsideRange, false},

		// Codex (continuous, requireHashForAnchor=false)
		{"codex-app-server", "0.179.9", false, TierOutsideRange, false},
		{"codex-app-server", "0.180.0", false, TierVerifiedAnchor, true},
		{"codex-app-server", "0.181.0", false, TierCompatibleNewer, true},
		{"codex-app-server", "1.0.0", false, TierOutsideRange, false},

		// Claude Code (continuous, requireHashForAnchor=false)
		{"claude-code", "2.1.356", false, TierOutsideRange, false},
		{"claude-code", "2.1.357", false, TierVerifiedAnchor, true},
		{"claude-code", "2.1.358", false, TierCompatibleNewer, true},
		{"claude-code", "2.2.0", false, TierCompatibleNewer, true},
		{"claude-code", "3.0.0", false, TierOutsideRange, false},

		// Single-anchor provider (continuous=false)
		{"antigravity-acp", "1.6.3", false, TierVerifiedAnchor, true},
		{"antigravity-acp", "1.6.4", false, TierOutsideRange, false},

		// Generic ACP
		{"acp", "0.1.0", false, TierDynamic, true},
		{"acp", "", false, TierDynamic, true},
	}
	for _, tc := range cases {
		got := m.EvaluateVersion(tc.protocol, tc.version, tc.official)
		if got.Tier != tc.wantTier || got.InSupportedRange != tc.inRange {
			t.Errorf("EvaluateVersion(%q, %q, %v) = (tier=%q, inRange=%v), want (tier=%q, inRange=%v)",
				tc.protocol, tc.version, tc.official, got.Tier, got.InSupportedRange, tc.wantTier, tc.inRange)
		}
	}
}

func allOpenCodeOpsAndEvents(t *testing.T, m Manifest) ([]string, []string) {
	t.Helper()
	spec, ok := m.Provider("v2")
	if !ok {
		t.Fatal("missing v2")
	}
	var ops, evs []string
	for _, f := range spec.Features {
		if f.Contract == nil {
			continue
		}
		for _, o := range f.Contract.Operations {
			ops = append(ops, o.Name())
		}
		for _, e := range f.Contract.Events {
			evs = append(evs, e.Type)
		}
	}
	return ops, evs
}

func TestEvaluateOpenAPISchemaSeparatesFeatures(t *testing.T) {
	m := Default()
	ops, evs := allOpenCodeOpsAndEvents(t, m)

	// Missing only audioGeneration schema + automations PATCH should leave sessionAssets and everything else OK.
	opsWithoutPatch := slices.DeleteFunc(slices.Clone(ops), func(s string) bool {
		return s == "PATCH /api/experimental/automation/{}"
	})
	checks := m.EvaluateOpenAPISchema("v2", opsWithoutPatch, evs, map[string][]string{
		"audioGeneration": {"schema POST /api/experimental/generate/speech request"},
	})
	for _, id := range []string{"core", "permissions", "compaction", "backgroundTools", "jobs", "firstToken", "contextUsage", "sessionAssets"} {
		if !checks[id].OK {
			t.Errorf("expected %s OK, missing=%v", id, checks[id].Missing)
		}
	}
	if checks["automations"].OK || !slices.Equal(checks["automations"].Missing, []string{"PATCH /api/experimental/automation/{}"}) {
		t.Fatalf("automations check = %+v", checks["automations"])
	}
	if checks["audioGeneration"].OK || len(checks["audioGeneration"].Missing) != 1 {
		t.Fatalf("audioGeneration check = %+v", checks["audioGeneration"])
	}
}

func TestEvaluateProviderOpenCodeSecurityTrustPolicy(t *testing.T) {
	m := Default()
	ops, evs := allOpenCodeOpsAndEvents(t, m)
	fullChecks := m.EvaluateOpenAPISchema("v2", ops, evs, nil)

	// 1. Official anchor 2.6.7: security boundaries trusted automatically.
	official := m.EvaluateProvider(EvaluationInput{
		Protocol:      "v2",
		Version:       "2.6.7",
		OfficialHash:  true,
		OpenAPIChecks: fullChecks,
		Observations:  map[string]Observation{"todoTool": {Observed: true, OK: true, Source: SourceCatalog}},
	})
	if official.Tier != TierVerifiedAnchor || !official.CoreOK || official.Partial || !official.SecurityTrusted || official.SecurityTrustMode != SourceOfficialHash {
		t.Fatalf("official report = %+v", official)
	}
	if !official.Enabled("readOnlyGitReview") || !official.Enabled("projectScope") || !official.Enabled("automations") {
		t.Fatalf("official expected all features enabled: %+v", official.Features)
	}

	// 2. Unpinned newer 2.6.8 without opt-in: general features enabled, security opt_in_required.
	newer := m.EvaluateProvider(EvaluationInput{
		Protocol:      "v2",
		Version:       "2.6.8",
		OpenAPIChecks: fullChecks,
		Observations:  map[string]Observation{"todoTool": {Observed: true, OK: true, Source: SourceCatalog}},
	})
	if newer.Tier != TierCompatibleNewer || !newer.CoreOK || newer.Partial || newer.SecurityTrusted {
		t.Fatalf("newer report = %+v", newer)
	}
	if !newer.Enabled("compaction") || !newer.Enabled("audioGeneration") || !newer.Enabled("sessionAssets") {
		t.Fatal("general OpenCode features should auto-enable when OpenAPI contract passes")
	}
	if ro, _ := newer.Feature("readOnlyGitReview"); ro.State != StateOptInRequired {
		t.Fatalf("readOnlyGitReview = %+v, want opt_in_required", ro)
	}

	// 3. In-place upgrade 2.6.8 -> 2.6.9 with opt-in on major 2: trust retained.
	trusted := m.EvaluateProvider(EvaluationInput{
		Protocol:                "v2",
		Version:                 "2.6.9",
		OpenAPIChecks:           fullChecks,
		Observations:            map[string]Observation{"todoTool": {Observed: true, OK: true, Source: SourceCatalog}},
		TrustSecurityBoundaries: true,
		TrustSecurityMajor:      2,
	})
	if !trusted.SecurityTrusted || trusted.SecurityTrustMode != SourceUserTrust || trusted.TrustRevoked {
		t.Fatalf("trusted 2.6.9 report = %+v", trusted)
	}
	if !trusted.Enabled("readOnlyGitReview") || !trusted.Enabled("projectScope") {
		t.Fatal("expected security boundaries enabled under user_trust")
	}

	// 4. Major upgrade 2.6.9 -> 3.0.0: trust automatically revoked.
	nextMajor := m.EvaluateProvider(EvaluationInput{
		Protocol:                "v2",
		Version:                 "3.0.0",
		OpenAPIChecks:           fullChecks,
		Observations:            map[string]Observation{"todoTool": {Observed: true, OK: true, Source: SourceCatalog}},
		TrustSecurityBoundaries: true,
		TrustSecurityMajor:      2,
	})
	if nextMajor.Tier != TierOutsideRange || nextMajor.SecurityTrusted || !nextMajor.TrustRevoked {
		t.Fatalf("nextMajor report = %+v", nextMajor)
	}
	if ro, _ := nextMajor.Feature("readOnlyGitReview"); ro.State != StateOptInRequired || ro.Reason == "" {
		t.Fatalf("readOnlyGitReview after major upgrade = %+v", ro)
	}

	// 5. Permission contract broken on 2.6.9: trust revoked and coreOk=false.
	opsNoPerm := slices.DeleteFunc(slices.Clone(ops), func(s string) bool {
		return s == "GET /api/permission/request"
	})
	brokenPerm := m.EvaluateProvider(EvaluationInput{
		Protocol:                "v2",
		Version:                 "2.6.9",
		OpenAPIChecks:           m.EvaluateOpenAPISchema("v2", opsNoPerm, evs, nil),
		Observations:            map[string]Observation{"todoTool": {Observed: true, OK: true, Source: SourceCatalog}},
		TrustSecurityBoundaries: true,
		TrustSecurityMajor:      2,
	})
	if brokenPerm.CoreOK || brokenPerm.SecurityTrusted || !brokenPerm.TrustRevoked {
		t.Fatalf("brokenPerm report = %+v", brokenPerm)
	}
}

func TestEvaluateProviderPiAndOMPMixedProbeAndMetadata(t *testing.T) {
	m := Default()

	omp1980 := m.EvaluateProvider(EvaluationInput{
		Protocol: "omp-acp",
		Version:  "19.8.0",
		Observations: map[string]Observation{
			"core":              {Observed: true, OK: true, Source: SourceACPProbe},
			"modelSelection":    {Observed: true, OK: true, Source: SourceACPProbe},
			"agentExtensions":   {Observed: true, OK: true, Source: SourceACPProbe},
			"quota":             {Observed: true, OK: true, Source: SourceACPProbe},
			"todoTool":          {Observed: true, OK: true, Source: SourceACPProbe},
			"ezTools":           {Observed: true, OK: true, Source: SourceACPProbe},
			"readOnlyGitReview": {Observed: true, OK: true, Source: SourceACPProbe},
		},
	})
	if omp1980.Tier != TierVerifiedAnchor || !omp1980.CoreOK || !omp1980.Partial {
		t.Fatalf("omp 19.8.0 = %+v", omp1980)
	}
	if notice, _ := omp1980.Feature("subagentCompletionNotice"); notice.State != StateUnsupported || notice.Source != SourceVersionMetadata || !strings.Contains(notice.Reason, "19.8.11") {
		t.Fatalf("omp 19.8.0 subagentCompletionNotice = %+v", notice)
	}

	omp1990 := m.EvaluateProvider(EvaluationInput{
		Protocol: "omp-acp",
		Version:  "19.9.0",
		Observations: map[string]Observation{
			"core":              {Observed: true, OK: true, Source: SourceACPProbe},
			"modelSelection":    {Observed: true, OK: true, Source: SourceACPProbe},
			"agentExtensions":   {Observed: true, OK: true, Source: SourceACPProbe},
			"quota":             {Observed: true, OK: true, Source: SourceACPProbe},
			"todoTool":          {Observed: true, OK: true, Source: SourceACPProbe},
			"ezTools":           {Observed: true, OK: true, Source: SourceACPProbe},
			"readOnlyGitReview": {Observed: true, OK: true, Source: SourceACPProbe},
		},
	})
	if omp1990.Tier != TierCompatibleNewer || !omp1990.CoreOK || omp1990.Partial || !omp1990.Enabled("subagentCompletionNotice") {
		t.Fatalf("omp 19.9.0 = %+v", omp1990)
	}

	pi113 := m.EvaluateProvider(EvaluationInput{
		Protocol: "pi-rpc",
		Version:  "1.13.0",
		Observations: map[string]Observation{
			"core":           {Observed: true, OK: true, Source: SourceRPCProbe},
			"modelSelection": {Observed: true, OK: true, Source: SourceRPCProbe},
			"commands":       {Observed: true, OK: true, Source: SourceRPCProbe},
			"ezTools":        {Observed: true, Disabled: true, Reason: "pluginPolicy가 disabled입니다.", Source: SourceRPCProbe},
		},
	})
	if pi113.Tier != TierCompatibleNewer || !pi113.CoreOK || pi113.Partial || !pi113.Enabled("steering") {
		t.Fatalf("pi 1.13.0 = %+v", pi113)
	}
	if ez, _ := pi113.Feature("ezTools"); ez.State != StateDisabled {
		t.Fatalf("pi ezTools = %+v, want disabled", ez)
	}

	codex0181 := m.EvaluateProvider(EvaluationInput{
		Protocol: "codex-app-server",
		Version:  "0.181.0",
		Observations: map[string]Observation{
			"core":           {Observed: true, OK: true, Source: SourceRPCProbe},
			"modelSelection": {Observed: true, OK: true, Source: SourceRPCProbe},
			"modeSelection":  {Observed: true, OK: false, Source: SourceRPCProbe, Reason: "모드 제한"},
			"ezTools":        {Observed: true, Disabled: true, Source: SourceRPCProbe},
		},
	})
	if codex0181.Tier != TierCompatibleNewer || !codex0181.CoreOK || !codex0181.Partial || !codex0181.Enabled("quota") {
		t.Fatalf("codex 0.181.0 = %+v", codex0181)
	}
	if ms, _ := codex0181.Feature("modeSelection"); ms.State != StateUnsupported {
		t.Fatalf("codex modeSelection = %+v, want unsupported", ms)
	}

	claude220 := m.EvaluateProvider(EvaluationInput{
		Protocol: "claude-code",
		Version:  "2.2.0",
		Observations: map[string]Observation{
			"core":           {Observed: true, OK: true, Source: SourceRPCProbe},
			"modelSelection": {Observed: true, OK: true, Source: SourceRPCProbe},
			"contextUsage":   {Observed: true, OK: true, Source: SourceRPCProbe},
			"commands":       {Observed: true, OK: true, Source: SourceRPCProbe},
			"ezTools":        {Observed: true, OK: true, Source: SourceRPCProbe},
			"projectScope":   {Observed: true, OK: false, Source: SourcePolicy, Reason: "Claude Code 2.1.357에서만 적용을 확인했습니다."},
		},
	})
	if claude220.Tier != TierCompatibleNewer || !claude220.CoreOK || claude220.Partial || !claude220.Enabled("contextUsage") {
		t.Fatalf("claude 2.2.0 = %+v", claude220)
	}
	if ps, _ := claude220.Feature("projectScope"); ps.State != StateOptInRequired {
		t.Fatalf("claude 2.2.0 projectScope = %+v, want opt_in_required", ps)
	}
}

func TestEvaluateFeatureEdgeBranches(t *testing.T) {
	m := Default()
	if _, err := ParseManifest([]byte("{bad")); err == nil {
		t.Fatal("expected JSON parse error")
	}
	if _, ok := m.Provider("unknown"); ok {
		t.Fatal("expected unknown provider lookup false")
	}
	oc, _ := m.Provider("v2")
	if f, ok := oc.Feature("compaction"); !ok || f.ID != "compaction" {
		t.Fatalf("Feature(compaction) = (%+v, %v)", f, ok)
	}
	if _, ok := oc.Feature("nope"); ok {
		t.Fatal("expected unknown feature false")
	}

	// Official SHA-256 anchor 2.2.5 with nil OpenAPIChecks uses pin knowledge.
	pin225 := m.EvaluateProvider(EvaluationInput{
		Protocol:     "v2",
		Version:      "2.2.5",
		OfficialHash: true,
	})
	if !pin225.Enabled("core") || !pin225.Enabled("compaction") || !pin225.Enabled("readOnlyGitReview") {
		t.Fatalf("2.2.5 official expected core/compaction/readOnly enabled: %+v", pin225.Features)
	}
	if jobs, _ := pin225.Feature("jobs"); jobs.State != StateUnsupported || !strings.Contains(jobs.Reason, "2.4.3") {
		t.Fatalf("2.2.5 jobs = %+v", jobs)
	}
	if todo, _ := pin225.Feature("todoTool"); todo.State != StateProbeFailed {
		t.Fatalf("unobserved todoTool = %+v, want probe_failed", todo)
	}

	// Schema fetch failure marks OpenAPI & security features as probe_failed.
	schemaErr := m.EvaluateProvider(EvaluationInput{
		Protocol:      "v2",
		Version:       "2.6.8",
		SchemaProblem: "Provider의 API 스키마를 읽지 못했습니다.",
	})
	if schemaErr.CoreOK {
		t.Fatal("schema failure should fail core")
	}
	if ro, _ := schemaErr.Feature("readOnlyGitReview"); ro.State != StateProbeFailed {
		t.Fatalf("readOnlyGitReview with schema problem = %+v", ro)
	}

	// Unprobed OpenAPI checks (nil map, non-official) -> probe_failed.
	unprobed := m.EvaluateProvider(EvaluationInput{Protocol: "v2", Version: "2.6.8"})
	if unprobed.CoreOK {
		t.Fatal("unprobed OpenCode should have CoreOK=false")
	}

	// OMP above max major marks version_metadata features unsupported; empty version marks probe_failed.
	ompNextMajor := m.EvaluateProvider(EvaluationInput{Protocol: "omp-acp", Version: "20.0.0"})
	if sub, _ := ompNextMajor.Feature("subagentProgress"); sub.State != StateUnsupported || !strings.Contains(sub.Reason, "20.0.0") {
		t.Fatalf("omp 20.0.0 subagentProgress = %+v", sub)
	}
	ompNoVer := m.EvaluateProvider(EvaluationInput{Protocol: "omp-acp", Version: ""})
	if sub, _ := ompNoVer.Feature("subagentProgress"); sub.State != StateProbeFailed {
		t.Fatalf("omp empty version subagentProgress = %+v", sub)
	}

	// Security boundary direct observation override (ok / disabled / failed).
	obsReport := m.EvaluateProvider(EvaluationInput{
		Protocol: "v2",
		Version:  "2.6.8",
		Observations: map[string]Observation{
			"readOnlyGitReview": {Observed: true, OK: true, Source: SourceUserTrust},
			"projectScope":      {Observed: true, Disabled: true, Reason: "disabled"},
		},
	})
	if !obsReport.Enabled("readOnlyGitReview") {
		t.Fatal("expected observed readOnlyGitReview enabled")
	}
	if ps, _ := obsReport.Feature("projectScope"); ps.State != StateDisabled {
		t.Fatalf("observed projectScope = %+v", ps)
	}
	if _, ok := obsReport.Feature("missing"); ok {
		t.Fatal("expected unknown report feature false")
	}

	// Unknown protocol falls back cleanly.
	unk := m.EvaluateProvider(EvaluationInput{Protocol: "unknown-proto", Version: "1.0.0"})
	if unk.CoreOK || unk.Tier != TierOutsideRange {
		t.Fatalf("unknown protocol report = %+v", unk)
	}
}

func TestRenderMarkdownDeterministicAndComplete(t *testing.T) {
	m := Default()
	first := RenderMarkdown(m)
	second := RenderMarkdown(m)
	if first != second {
		t.Fatal("RenderMarkdown is not deterministic")
	}
	for _, needle := range []string{
		UpdateCompatDocCommand,
		"OpenCode V2",
		"Pi",
		"OMP",
		">= 2.2.5, < 3.0.0",
		">= 1.10.0, < 2.0.0",
		">= 19.8.0, < 20.0.0",
		"버전별 변화 타임라인",
		"기능 × 버전 매트릭스",
		"subagentCompletionNotice",
		"audioGeneration",
	} {
		if !strings.Contains(first, needle) {
			t.Errorf("rendered markdown missing %q", needle)
		}
	}
}

func TestCompatibilityDocUpToDate(t *testing.T) {
	docPath := filepath.Join("..", "..", "docs", "compatibility.md")
	want := RenderMarkdown(Default())
	if *updateCompatDoc {
		if err := os.WriteFile(docPath, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("read docs/compatibility.md (run %s): %v", UpdateCompatDocCommand, err)
	}
	if string(got) != want {
		t.Fatalf("docs/compatibility.md is out of date; run:\n  %s", UpdateCompatDocCommand)
	}
}
