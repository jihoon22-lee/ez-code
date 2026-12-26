package ade

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"ez-code/internal/compat"
)

// nativePin is what ez-code verified about one pinned OpenCode release, on
// the official binary whose hash native_releases.json records. Every pin in
// native_releases.json must match this table and internal/compat/manifest.json
// (see TestNativePinsMatchTheCatalog and TestCompatManifestMatchesNativeReleasesAndContract).
type nativePin struct {
	// The typed generation, automation and session-asset contracts are checked together.
	mediaContracts bool
	// features: retry and compaction state, shell follow, MCP change events
	// and the compact and background requests were observed on this release
	// (docs/roadmap/v0.8.0.md, v0.8.0 · Native 기능; testdata/native-features-v<version>.json).
	features bool
	// readOnlyReview: a session rule that denies every tool was observed to
	// hold on this release (scripts/read-only-review-test.py).
	readOnlyReview bool
	// adoptsUnboundDatabase: managed profiles of this release exist from
	// before ez-code bound a profile to a version, so a database without a
	// binding is taken over instead of refused.
	adoptsUnboundDatabase bool
}

var nativePins = map[string]nativePin{
	"2.2.5": {features: true, readOnlyReview: true},
	"2.4.3": {features: true, readOnlyReview: true, adoptsUnboundDatabase: true},
	"2.5.1": {features: true, readOnlyReview: true},
	"2.6.3": {features: true, readOnlyReview: true, mediaContracts: true},
	"2.6.7": {features: true, readOnlyReview: true, mediaContracts: true},
}

// pinnedNative returns the row of a pinned version. The zero row of any other
// version turns every verified behaviour off.
func pinnedNative(version string) (nativePin, bool) {
	pin, ok := nativePins[version]
	return pin, ok
}

// mcpDefaultProtocol is the binary's default for an unset MCP protocol. It
// follows the version family and not the pin table, because an unpinned
// external binary also has a default: the 2.2.5 schema documents "legacy",
// 2.4.3 and 2.5.1 document "auto".
func mcpDefaultProtocol(version string) string {
	var major, minor int
	if _, err := fmt.Sscanf(version, "%d.%d", &major, &minor); err == nil && major == 2 && minor < 4 {
		return "legacy"
	}
	return "auto"
}

// nativePinVersions lists the pinned versions, oldest first.
func nativePinVersions() []string {
	versions := make([]string, 0, len(nativePins))
	for version := range nativePins {
		versions = append(versions, version)
	}
	slices.SortFunc(versions, compareSemver)
	return versions
}

// nearestPin is the pinned version an unpinned one is compared with: the
// newest pin that is not newer than it, or the oldest pin.
func nearestPin(version string) string {
	pins := nativePinVersions()
	nearest := pins[0]
	for _, pin := range pins {
		if compareSemver(pin, version) <= 0 {
			nearest = pin
		}
	}
	return nearest
}

// nativeSchemaPath serves the Provider's OpenAPI document. The document does
// not list itself, so the contract cannot name it either.
const nativeSchemaPath = "/openapi.json"

// schemaComparison is what a Provider's own schema says about the contract of
// one pinned version. It is made once, when a Provider whose executable is
// not a pinned file has started.
type schemaComparison struct {
	Pin     string   // the pinned version compared with
	Missing []string // what its contract needs and the schema lacks
	Problem string   // why the schema could not be read
}

func (c *schemaComparison) agrees() bool {
	return c != nil && c.Problem == "" && len(c.Missing) == 0
}

// coreContractError refuses to start an outside-range OpenCode server whose
// core or permissions API contract is missing or unreadable.
type coreContractError struct {
	name    string
	version string
	problem string
	missing []string
}

func (e *coreContractError) Error() string {
	label := e.name
	if label == "" {
		label = "OpenCode"
	}
	if e.problem != "" {
		return fmt.Sprintf("%s %s은(는) 지원 범위 밖이며 핵심 계약을 확인할 수 없어 시작하지 않았습니다: %s", label, e.version, e.problem)
	}
	shown := e.missing
	suffix := ""
	if len(shown) > 3 {
		suffix = fmt.Sprintf(" 외 %d개", len(shown)-3)
		shown = shown[:3]
	}
	return fmt.Sprintf("%s %s은(는) 지원 범위 밖이며 핵심 API 계약(%s%s)이 없어 시작하지 않았습니다.", label, e.version, strings.Join(shown, ", "), suffix)
}

func (p *Provider) fetchNativeSchema(ctx context.Context) (nativeSchema, string) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	r, err := p.request(ctx, http.MethodGet, nativeSchemaPath, nil)
	if err != nil {
		return nativeSchema{}, "Provider의 API 스키마를 읽지 못했습니다."
	}
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		return nativeSchema{}, "Provider의 API 스키마를 읽지 못했습니다."
	}
	schema, err := parseNativeSchema(raw)
	if err != nil {
		return nativeSchema{}, "Provider의 API 스키마를 해석하지 못했습니다."
	}
	return schema, ""
}

// examineDistribution settles, once an OpenCode server answers, its per-feature
// compatibility and security boundary trust. Official pinned files need no
// schema fetch; any other binary is evaluated feature-by-feature against
// /openapi.json so every passing general feature activates automatically.
func (p *Provider) examineDistribution(ctx context.Context) error {
	m := compat.Default()
	if p.upstream {
		if spec, ok := m.Provider(protocolOpenCodeV2); ok {
			if f, ok := spec.Feature("jobs"); ok && p.jobSupport != nil {
				if compat.AtLeast(p.Version, f.SinceVersion) {
					p.jobSupport.CompareAndSwap(0, 1)
				} else {
					p.jobSupport.CompareAndSwap(0, -1)
				}
			}
			if f, ok := spec.Feature("contextUsage"); ok && p.contextUsage != nil {
				if compat.AtLeast(p.Version, f.SinceVersion) {
					p.contextUsage.CompareAndSwap(0, 1)
				} else {
					p.contextUsage.CompareAndSwap(0, -1)
				}
			}
		}
		return nil
	}

	pin := p.TreatAs
	if _, ok := pinnedNative(pin); !ok {
		pin = nearestPin(p.Version)
	}
	schema, problem := p.fetchNativeSchema(ctx)
	comparison := &schemaComparison{Pin: pin, Problem: problem}
	if problem == "" {
		comparison.Missing = nativeContract.missing(schema, pin)
		p.compatProblem = ""
		p.compatChecks = m.EvaluateOpenAPISchema(protocolOpenCodeV2, schema.Operations, schema.Events, schema.groupProblems)
		if p.jobSupport != nil {
			if p.compatChecks["jobs"].OK {
				p.jobSupport.CompareAndSwap(0, 1)
			} else {
				p.jobSupport.CompareAndSwap(0, -1)
			}
		}
		if p.contextUsage != nil {
			if p.compatChecks["contextUsage"].OK {
				p.contextUsage.CompareAndSwap(0, 1)
			} else {
				p.contextUsage.CompareAndSwap(0, -1)
			}
		}
	} else {
		p.compatProblem = problem
		p.compatChecks = nil
	}
	p.comparison = comparison
	if p.TreatAs == pin && p.comparison.agrees() {
		p.treatedAs = pin
	}

	rep := p.compatibilityReport(p.TrustSecurityBoundaries, p.TrustSecurityMajor, false)
	if rep.TrustRevoked {
		p.trustRevoked = true
		p.trustRevokedReason = rep.TrustRevokedReason
	}
	if !rep.InSupportedRange && !rep.CoreOK {
		var missing []string
		for _, f := range rep.Features {
			if f.Required && f.State != compat.StateEnabled {
				missing = append(missing, f.Missing...)
			}
		}
		return &coreContractError{name: "OpenCode", version: p.Version, problem: p.compatProblem, missing: missing}
	}
	return nil
}

// openCodeFeatureOK reports whether one OpenCode V2 feature passed its
// contract (or is confirmed on a verified official anchor).
func (p *Provider) openCodeFeatureOK(featureID string) bool {
	if p == nil || (p.Protocol != "" && p.Protocol != protocolOpenCodeV2) {
		return false
	}
	if p.upstream {
		if _, pinned := pinnedNative(p.Version); !pinned {
			return false
		}
		spec, ok := compat.Default().Provider(protocolOpenCodeV2)
		if !ok {
			return false
		}
		f, ok := spec.Feature(featureID)
		return ok && compat.AtLeast(p.Version, f.SinceVersion)
	}
	if p.compatProblem != "" {
		return false
	}
	if p.compatChecks != nil {
		check, ok := p.compatChecks[featureID]
		return ok && check.OK
	}
	// Fallback for synthetic unit tests that configure treatedAs without
	// invoking examineDistribution.
	pin := p.verifiedPin()
	switch featureID {
	case "automations", "sessionAssets", "audioGeneration":
		return pin.mediaContracts
	case "jobs":
		return p.jobSupport != nil && p.jobSupport.Load() == 1
	case "contextUsage":
		return p.contextUsage != nil && p.contextUsage.Load() == 1
	default:
		return pin.features
	}
}

// securityBoundaryTrusted reports whether OpenCode's security boundaries
// (read-only Git review and verified Project scope) are trusted for p:
// automatically for official SHA-256 anchors, or when the operator explicitly
// opted in and the permission contract holds within the trusted major.
func (p *Provider) securityBoundaryTrusted() bool {
	if p == nil {
		return false
	}
	if keepsSessionFiles(p.Protocol) {
		return compat.Default().EvaluateVersion(p.Protocol, p.Version, false).InSupportedRange
	}
	if p.Protocol != "" && p.Protocol != protocolOpenCodeV2 {
		return p.upstream
	}
	if p.upstream {
		return p.verifiedPin().readOnlyReview
	}
	if !p.TrustSecurityBoundaries || p.trustRevoked {
		return false
	}
	rep := p.compatibilityReport(p.TrustSecurityBoundaries, p.TrustSecurityMajor, false)
	return rep.SecurityTrusted
}

// compatibilityReport builds the evaluated compat.Report for p.
// trustBoundaries/trustMajor reflect the stored registration choice (so a
// pending change in providers.json is visible when evaluating views).
func (p *Provider) compatibilityReport(trustBoundaries bool, trustMajor int, includeCatalog bool) compat.Report {
	proto := p.Protocol
	if proto == "" {
		proto = protocolOpenCodeV2
	}
	m := compat.Default()
	if proto != protocolOpenCodeV2 {
		obs := maps.Clone(p.compatObs)
		if proto == protocolOMPACP && includeCatalog && p.catalog != nil && p.catalog.Load() != nil {
			if obs == nil {
				obs = map[string]compat.Observation{}
			}
			hasPlan := slices.Contains(p.choices().agents, "plan")
			obs["readOnlyGitReview"] = compat.Observation{
				Observed: true,
				OK:       hasPlan,
				Source:   compat.SourceACPProbe,
				Reason:   "OMP 카탈로그에서 plan 모드를 확인하지 못했습니다.",
			}
			if hasPlan {
				entry := obs["readOnlyGitReview"]
				entry.Reason = ""
				obs["readOnlyGitReview"] = entry
			}
		}
		return m.EvaluateProvider(compat.EvaluationInput{
			Protocol:     proto,
			Version:      p.Version,
			OfficialHash: p.upstream,
			Observations: obs,
		})
	}

	var checks map[string]compat.ContractCheck
	if p.compatChecks != nil {
		checks = maps.Clone(p.compatChecks)
		if p.jobSupport != nil && p.jobSupport.Load() < 0 {
			c := checks["jobs"]
			c.OK = false
			checks["jobs"] = c
		}
		if p.contextUsage != nil && p.contextUsage.Load() < 0 {
			c := checks["contextUsage"]
			c.OK = false
			checks["contextUsage"] = c
		}
	}
	obs := map[string]compat.Observation{}
	if includeCatalog && p.catalog != nil && p.catalog.Load() != nil {
		on := p.choices().todo
		obs["todoTool"] = compat.Observation{
			Observed: true,
			OK:       on,
			Disabled: !on,
			Source:   compat.SourceCatalog,
			Reason:   p.todoToolReason(p.TodoTool),
		}
	}
	if p.upstream {
		if p.jobSupport != nil && p.jobSupport.Load() < 0 {
			obs["jobs"] = compat.Observation{Observed: true, OK: false, Source: compat.SourceOpenAPI}
		}
		if p.contextUsage != nil && p.contextUsage.Load() < 0 {
			obs["contextUsage"] = compat.Observation{Observed: true, OK: false, Source: compat.SourceOpenAPI}
		}
	}

	effectiveTrust := trustBoundaries && !p.trustRevoked
	rep := m.EvaluateProvider(compat.EvaluationInput{
		Protocol:                protocolOpenCodeV2,
		Version:                 p.Version,
		OfficialHash:            p.upstream,
		SchemaProblem:           p.compatProblem,
		OpenAPIChecks:           checks,
		Observations:            obs,
		TrustSecurityBoundaries: effectiveTrust,
		TrustSecurityMajor:      trustMajor,
	})
	if p.trustRevoked && !rep.SecurityTrusted {
		rep.TrustRevoked = true
		rep.TrustRevokedReason = p.trustRevokedReason
		for i := range rep.Features {
			if rep.Features[i].Category == "security" && rep.Features[i].State == compat.StateOptInRequired && p.trustRevokedReason != "" {
				rep.Features[i].Reason = p.trustRevokedReason
			}
		}
	}
	return rep
}

// verifiedPin is the row whose observed behaviour applies to this Provider:
// its own, for the official file of a pinned version, or the one the operator
// named, when the Provider's schema has everything that version's contract
// needs. A declared version never gets read-only review: that a rule denying
// every tool holds was observed on the official files only.
func (p *Provider) verifiedPin() nativePin {
	if p.upstream {
		pin, _ := pinnedNative(p.Version)
		return pin
	}
	pin, _ := pinnedNative(p.treatedAs)
	pin.readOnlyReview = false
	return pin
}

// distributionView is what the Provider's row says about its binary.
func (p *Provider) distributionView(treatAs string) providerDistribution {
	proto := p.Protocol
	if proto == "" {
		proto = protocolOpenCodeV2
	}
	pins := nativePinVersions()
	pinned := false
	if spec, ok := compat.Default().Provider(proto); ok {
		pins = nonNilSlice(spec.AnchorVersions())
		pinned = slices.Contains(pins, p.Version)
	} else if own, ok := verifiedCLIs[proto]; ok {
		pins, pinned = nonNilSlice(own), slices.Contains(own, p.Version)
	} else {
		_, pinned = pinnedNative(p.Version)
	}
	view := providerDistribution{
		Verified: p.upstream,
		Pinned:   pinned,
		Pins:     pins,
		TreatAs:  treatAs,
		Applied:  p.treatedAs,
	}
	if p.upstream {
		view.Applied = p.Version
	}
	if c := p.comparison; c != nil {
		view.distributionComparison = &distributionComparison{Compared: c.Pin, Missing: append([]string{}, c.Missing...), Problem: c.Problem}
	}
	return view
}

func condReason(ok bool, reason string) string {
	if ok {
		return ""
	}
	return reason
}
