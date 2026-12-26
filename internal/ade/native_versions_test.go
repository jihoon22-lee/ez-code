package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"ez-code/internal/compat"
)

// A release in native_releases.json without a row in nativePins would run
// with every verified behaviour off and say nothing; a row without a release
// could never be reached.
func TestNativePinsMatchTheCatalog(t *testing.T) {
	var catalog, table []string
	for version := range distributionPins {
		catalog = append(catalog, version)
	}
	for version := range nativePins {
		table = append(table, version)
	}
	slices.Sort(catalog)
	slices.Sort(table)
	if !slices.Equal(catalog, table) {
		t.Fatalf("native_releases.json pins %v, nativePins has %v", catalog, table)
	}
	if _, ok := pinnedNative("2.5.0"); ok {
		t.Fatal("an unpinned version has a row")
	}
}

// Only the release whose managed profiles predate the version binding takes
// over a database that has none. Every other pin, an unpinned version and any
// external registration refuse it.
func TestOnlyTheLegacyPinAdoptsAnUnboundDatabase(t *testing.T) {
	for _, c := range []struct {
		version, management string
		adopts              bool
	}{
		{"2.2.5", "managed", false},
		{"2.4.3", "managed", true},
		{"2.5.1", "managed", false},
		{"2.6.0", "managed", false},
		{"2.4.3", "external", false},
		{"2.5.1", "external", false},
	} {
		profile := t.TempDir()
		for _, dir := range []string{"state", filepath.Join("data", "opencode")} {
			if err := os.MkdirAll(filepath.Join(profile, dir), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(profile, "data", "opencode", "opencode.db"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		err := bindNativeProfile(Config{ID: "fixture", Protocol: "v2", Version: c.version, Management: c.management, Profile: profile})
		if (err == nil) != c.adopts {
			t.Errorf("%s %s: err=%v, adopts want %v", c.version, c.management, err, c.adopts)
		}
	}
}

// schemaDocument is an OpenAPI document that reads back as the given summary.
func schemaDocument(schema nativeSchema) []byte {
	paths := map[string]map[string]any{}
	for _, name := range schema.Operations {
		method, path, _ := strings.Cut(name, " ")
		n := 0
		for strings.Contains(path, "{}") {
			n++
			path = strings.Replace(path, "{}", fmt.Sprintf("{p%d}", n), 1)
		}
		if paths[path] == nil {
			paths[path] = map[string]any{}
		}
		paths[path][strings.ToLower(method)] = map[string]any{}
	}
	if paths["/api/event"] == nil {
		paths["/api/event"] = map[string]any{}
	}
	paths["/api/event"]["get"] = map[string]any{"parameters": []any{map[string]any{"name": "types", "schema": map[string]any{"items": map[string]any{"enum": schema.Events}}}}}
	raw, _ := json.Marshal(map[string]any{"openapi": "3.1.0", "paths": paths})
	return raw
}

// schemaDouble is a Native that serves only its schema, and counts the asks.
func schemaDouble(t *testing.T, document []byte, status int) (*Provider, *atomic.Int32) {
	t.Helper()
	asked := new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != nativeSchemaPath {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		asked.Add(1)
		w.WriteHeader(status)
		_, _ = w.Write(document)
	}))
	t.Cleanup(srv.Close)
	p := &Provider{manageSessions: true, address: srv.URL, client: srv.Client(), exited: make(chan struct{}),
		jobSupport: new(atomic.Int32), catalog: new(atomic.Pointer[nativeCatalog]), requests: &uncontractedRequests{}}
	return p, asked
}

func TestPerFeatureOpenAPICompatibilityAndTreatAsCompat(t *testing.T) {
	full := loadSchemaSummary(t, "2.4.3")
	without := func(name string) nativeSchema {
		return nativeSchema{Operations: slices.DeleteFunc(slices.Clone(full.Operations), func(o string) bool { return o == name }), Events: full.Events}
	}
	for _, c := range []struct {
		name               string
		version, treatAs   string
		document           []byte
		status             int
		compaction, bg     bool
		jobs, contextUsage bool
		wantErr            bool
		compared           string
		missing            []string
		problem            bool
		wantApplied        string
		wantTier           string
	}{
		{"newer build with treatAs 2.4.3", "2.4.6", "2.4.3", schemaDocument(full), 200, true, true, true, false, false, "2.4.3", nil, false, "2.4.3", compat.TierVerifiedRange},
		{"rebuild of pinned 2.4.3", "2.4.3", "2.4.3", schemaDocument(full), 200, true, true, true, false, false, "2.4.3", nil, false, "2.4.3", compat.TierVerifiedRange},
		{"missing only compact leaves backgroundTools on", "2.4.6", "2.4.3", schemaDocument(without("POST /api/session/{}/compact")), 200, false, true, true, false, false, "2.4.3", []string{"POST /api/session/{}/compact"}, false, "", compat.TierVerifiedRange},
		{"2.2.5 schema still gets compaction/background without jobs", "2.2.9", "2.4.3", schemaDocument(loadSchemaSummary(t, "2.2.5")), 200, true, true, false, false, false, "2.4.3",
			[]string{
				"GET /api/experimental/automation",
				"POST /api/experimental/automation",
				"DELETE /api/experimental/automation/{}",
				"POST /api/experimental/automation/{}/pause",
				"POST /api/experimental/automation/{}/resume",
				"GET /api/experimental/job",
				"POST /api/experimental/job/{}/cancel",
				"event experimental.job.updated",
				"event session.step.first-token",
			}, false, "", compat.TierVerifiedRange},
		{"no schema", "2.4.6", "2.4.3", []byte("not found"), 404, false, false, false, false, false, "2.4.3", nil, true, "", compat.TierVerifiedRange},
		{"not a schema", "2.4.6", "2.4.3", []byte("<html></html>"), 200, false, false, false, false, false, "2.4.3", nil, true, "", compat.TierVerifiedRange},
		{"no treatAs: passing features auto-enable", "2.4.6", "", schemaDocument(full), 200, true, true, true, false, false, "2.4.3", nil, false, "", compat.TierVerifiedRange},
		{"newer compatible 2.9.0 path summary auto-enables contextUsage & jobs", "2.9.0", "", schemaDocument(loadSchemaSummary(t, "2.6.7")), 200, true, true, true, true, false, "2.6.7", []string{"OpenCode media schemas"}, false, "", compat.TierCompatibleNewer},
		{"older than floor 2.1.0 with valid core starts with outside_range", "2.1.0", "", schemaDocument(loadSchemaSummary(t, "2.2.5")), 200, true, true, false, false, false, "2.2.5", nil, false, "", compat.TierOutsideRange},
		{"outside range 3.0.0 without core refuses to start", "3.0.0", "", schemaDocument(without("POST /api/session/{}/prompt")), 200, false, false, false, false, true, "2.6.7", nil, false, "", compat.TierOutsideRange},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, asked := schemaDouble(t, c.document, c.status)
			p.contextUsage = new(atomic.Int32)
			p.Config = Config{ID: "fixture", Protocol: protocolOpenCodeV2, Version: c.version, Management: "external", TreatAs: c.treatAs}
			err := p.examineDistribution(context.Background())
			if asked.Load() != 1 {
				t.Fatalf("the schema was asked for %d times", asked.Load())
			}
			if (err != nil) != c.wantErr {
				t.Fatalf("examineDistribution err=%v, wantErr=%v", err, c.wantErr)
			}
			if c.wantErr {
				return
			}
			caps := p.nativeCapabilities()
			if caps.Compaction != c.compaction || caps.BackgroundTools != c.bg || caps.Jobs != c.jobs || caps.ContextUsage != c.contextUsage {
				t.Fatalf("caps={compaction:%v bg:%v jobs:%v contextUsage:%v}, want {%v %v %v %v}",
					caps.Compaction, caps.BackgroundTools, caps.Jobs, caps.ContextUsage, c.compaction, c.bg, c.jobs, c.contextUsage)
			}
			// Unpinned binaries never open read-only review without explicit security trust opt-in.
			if caps.ReadOnlyGitReview || caps.VerifiedDistribution || caps.Reasons["readOnlyGitReview"] == "" {
				t.Fatalf("read-only review %v, verified %v", caps.ReadOnlyGitReview, caps.VerifiedDistribution)
			}
			rep := p.compatibilityReport(false, 0, false)
			if rep.Tier != c.wantTier {
				t.Fatalf("tier=%q, want %q", rep.Tier, c.wantTier)
			}
			view := p.distributionView(c.treatAs)
			if view.Applied != c.wantApplied || view.distributionComparison == nil || view.Compared != c.compared || (view.Problem != "") != c.problem || view.Verified {
				t.Fatalf("view %+v", view)
			}
			if got := view.Missing; !slices.Equal(got, c.missing) && (len(got) > 0 || len(c.missing) > 0) {
				t.Fatalf("missing %v, want %v", got, c.missing)
			}
			if len(p.requests.list()) != 0 {
				t.Fatalf("asking for the schema was recorded as uncontracted: %v", p.requests.list())
			}
		})
	}
}

func TestSecurityBoundaryOptInAndRevocation(t *testing.T) {
	full := loadSchemaSummary(t, "2.6.7")
	p, _ := schemaDouble(t, schemaDocument(full), 200)
	p.contextUsage = new(atomic.Int32)
	p.Config = Config{
		ID: "fixture", Protocol: protocolOpenCodeV2, Version: "2.6.8", Management: "external",
		TrustSecurityBoundaries: true, TrustSecurityMajor: 2,
	}
	if err := p.examineDistribution(context.Background()); err != nil {
		t.Fatalf("2.6.8 examineDistribution: %v", err)
	}
	caps := p.nativeCapabilities()
	if !caps.ReadOnlyGitReview || !p.securityBoundaryTrusted() || p.trustRevoked {
		t.Fatalf("2.6.8 trusted caps=%+v revoked=%v", caps, p.trustRevoked)
	}

	// Next major (3.0.0) revokes trust automatically even when core passes.
	pNext, _ := schemaDouble(t, schemaDocument(full), 200)
	pNext.contextUsage = new(atomic.Int32)
	pNext.Config = Config{
		ID: "fixture", Protocol: protocolOpenCodeV2, Version: "3.0.0", Management: "external",
		TrustSecurityBoundaries: true, TrustSecurityMajor: 2,
	}
	if err := pNext.examineDistribution(context.Background()); err != nil {
		t.Fatalf("3.0.0 with valid core should start conservatively, got err=%v", err)
	}
	if pNext.securityBoundaryTrusted() || !pNext.trustRevoked || pNext.trustRevokedReason == "" {
		t.Fatalf("3.0.0 expected trust revoked, trusted=%v revoked=%v reason=%q", pNext.securityBoundaryTrusted(), pNext.trustRevoked, pNext.trustRevokedReason)
	}
	if caps := pNext.nativeCapabilities(); caps.ReadOnlyGitReview || !strings.Contains(caps.Reasons["readOnlyGitReview"], "자동 해제") {
		t.Fatalf("3.0.0 readOnlyGitReview caps=%+v", caps)
	}
}

func TestCompatibilityRouteAndIPCFeature(t *testing.T) {
	if !slices.Contains(daemonFeatures, "provider-compatibility-v1") {
		t.Fatal("daemonFeatures missing provider-compatibility-v1")
	}
	if !slices.Contains(gatewayFeatures, "provider-compatibility-v1") {
		t.Fatal("gatewayFeatures missing provider-compatibility-v1")
	}
	s := newState()
	mux := http.NewServeMux()
	s.providerConfigRoutes(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/compatibility", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/compatibility = %d", w.Code)
	}
	var got compat.Manifest
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal compatibility manifest: %v", err)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("served manifest invalid: %v", err)
	}
}

// The official file of a pinned version is not asked for its schema, and a
// choice stored with it changes nothing.
func TestTheOfficialFileNeedsNoSchemaComparison(t *testing.T) {
	for _, version := range pinnedVersions() {
		p, asked := schemaDouble(t, nil, 500)
		p.Config = Config{ID: "fixture", Version: version, Management: "external", TreatAs: "2.2.5"}
		p.upstream = true
		p.examineDistribution(context.Background())
		caps := p.nativeCapabilities()
		if asked.Load() != 0 || !caps.Compaction || !caps.ReadOnlyGitReview || !caps.VerifiedDistribution {
			t.Fatalf("%s: asked %d times, capabilities %+v", version, asked.Load(), caps)
		}
		view := p.distributionView("2.2.5")
		if view.Applied != version || !view.Verified || !view.Pinned || view.distributionComparison != nil {
			t.Fatalf("%s: view %+v", version, view)
		}
	}
}

func TestNearestPinAndTreatAsValidation(t *testing.T) {
	if got := nativePinVersions(); !slices.Equal(got, []string{"2.2.5", "2.4.3", "2.5.1", "2.6.3", "2.6.7"}) {
		t.Fatalf("pins %v", got)
	}
	for version, want := range map[string]string{"2.0.0": "2.2.5", "2.2.5": "2.2.5", "2.3.9": "2.2.5", "2.4.3": "2.4.3", "2.4.6": "2.4.3", "2.5.1": "2.5.1", "2.6.3": "2.6.3", "2.6.6": "2.6.3", "2.6.7": "2.6.7", "2.10.0": "2.6.7", "3.0.0": "2.6.7", "": "2.2.5"} {
		if got := nearestPin(version); got != want {
			t.Errorf("nearestPin(%q) = %s, want %s", version, got, want)
		}
	}
	for value, want := range map[string]bool{"": true, "2.4.3": true, "2.5.1": true, "2.6.3": true, "2.6.7": true, "2.4.6": false, "latest": false, "2.4": false} {
		w := httptest.NewRecorder()
		if got := validTreatAs(w, value); got != want || (w.Code == 400) == want {
			t.Errorf("validTreatAs(%q) = %v, status %d", value, got, w.Code)
		}
	}
}

// Keep internal/compat/manifest.json strictly synchronized with native_releases.json,
// native_contract.json, recorded OpenCode schema summaries, and verifiedCLIs.
func TestCompatManifestMatchesNativeReleasesAndContract(t *testing.T) {
	m := compat.Default()
	oc, ok := m.Provider(protocolOpenCodeV2)
	if !ok {
		t.Fatal("compat manifest missing OpenCode v2")
	}
	pins := nativePinVersions()
	if got := oc.AnchorVersions(); !slices.Equal(got, pins) {
		t.Fatalf("compat OpenCode anchors %v != native_releases pins %v", got, pins)
	}

	compatOps := map[string]string{}
	compatEvents := map[string]string{}
	for _, f := range oc.Features {
		if f.Contract == nil {
			continue
		}
		for _, op := range f.Contract.Operations {
			compatOps[op.Name()] = op.SinceVersion
		}
		for _, ev := range f.Contract.Events {
			compatEvents[ev.Type] = ev.SinceVersion
		}
	}

	if len(compatOps) != len(nativeContract.Operations) {
		t.Fatalf("compat OpenCode ops count %d != native_contract ops count %d", len(compatOps), len(nativeContract.Operations))
	}
	for _, o := range nativeContract.Operations {
		since, exists := compatOps[o.name()]
		if !exists {
			t.Errorf("native_contract op %q missing from compat manifest", o.name())
			continue
		}
		for _, pin := range pins {
			want := contractHolds(o.Pins, pin)
			got := compat.AtLeast(pin, since)
			if got != want {
				t.Errorf("op %s on %s: compat sinceVersion=%q gives %v, native_contract pins=%v gives %v", o.name(), pin, since, got, o.Pins, want)
			}
		}
	}

	if len(compatEvents) != len(nativeContract.Events) {
		t.Fatalf("compat OpenCode events count %d != native_contract events count %d", len(compatEvents), len(nativeContract.Events))
	}
	for _, e := range nativeContract.Events {
		since, exists := compatEvents[e.Type]
		if !exists {
			t.Errorf("native_contract event %q missing from compat manifest", e.Type)
			continue
		}
		for _, pin := range pins {
			want := contractHolds(e.Pins, pin)
			got := compat.AtLeast(pin, since)
			if got != want {
				t.Errorf("event %s on %s: compat sinceVersion=%q gives %v, native_contract pins=%v gives %v", e.Type, pin, since, got, e.Pins, want)
			}
		}
	}

	// Verify per-feature OpenAPI evaluation against every recorded pinned schema summary.
	for _, version := range pins {
		schema := loadSchemaSummary(t, version)
		checks := m.EvaluateOpenAPISchema(protocolOpenCodeV2, schema.Operations, schema.Events, nil)
		for _, f := range oc.Features {
			if f.Contract == nil {
				continue
			}
			want := compat.AtLeast(version, f.SinceVersion)
			if got := checks[f.ID].OK; got != want {
				t.Errorf("OpenCode %s feature %s: EvaluateOpenAPISchema OK=%v (missing=%v), want %v (since %s)",
					version, f.ID, got, checks[f.ID].Missing, want, f.SinceVersion)
			}
		}
	}

	// Single-anchor CLIs stay aligned with verifiedCLIs.
	for proto, versions := range verifiedCLIs {
		spec, ok := m.Provider(proto)
		if !ok {
			t.Errorf("compat manifest missing verifiedCLI protocol %q", proto)
			continue
		}
		if got := spec.AnchorVersions(); !slices.Equal(got, nonNilSlice(versions)) {
			t.Errorf("%s anchors %v != verifiedCLIs %v", proto, got, versions)
		}
	}
}
