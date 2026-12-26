package compat

import (
	"fmt"
	"slices"
	"strings"
)

// Support tiers classifying a running Provider's version against the manifest.
const (
	TierVerifiedAnchor  = "verified_anchor"
	TierVerifiedRange   = "verified_range"
	TierCompatibleNewer = "compatible_newer"
	TierOutsideRange    = "outside_range"
	TierDynamic         = "dynamic"
)

// Per-feature runtime states.
const (
	StateEnabled       = "enabled"
	StateUnsupported   = "unsupported"
	StateOptInRequired = "opt_in_required"
	StateProbeFailed   = "probe_failed"
	StateDisabled      = "disabled"
)

// Sources explaining how a feature's state was decided.
const (
	SourceOfficialHash    = "official_hash"
	SourceOpenAPI         = "openapi"
	SourceRPCProbe        = "rpc_probe"
	SourceACPProbe        = "acp_probe"
	SourceCatalog         = "catalog"
	SourceVersionMetadata = "version_metadata"
	SourceUserTrust       = "user_trust"
	SourcePolicy          = "policy"
)

// VersionAssessment classifies a Provider's reported version against its manifest spec.
type VersionAssessment struct {
	Protocol            string   `json:"protocol"`
	Version             string   `json:"version"`
	ParsedVersion       string   `json:"parsedVersion,omitempty"`
	Major               int      `json:"major,omitempty"`
	Tier                string   `json:"tier"`
	Continuous          bool     `json:"continuous"`
	InSupportedRange    bool     `json:"inSupportedRange"`
	AboveLatestVerified bool     `json:"aboveLatestVerified,omitempty"`
	BelowMinSupported   bool     `json:"belowMinSupported,omitempty"`
	AboveMaxMajor       bool     `json:"aboveMaxMajor,omitempty"`
	Anchor              bool     `json:"anchor"`
	OfficialHash        bool     `json:"officialHash,omitempty"`
	MinSupported        string   `json:"minSupported,omitempty"`
	LatestVerified      string   `json:"latestVerified,omitempty"`
	MaxMajorExclusive   int      `json:"maxMajorExclusive,omitempty"`
	Anchors             []string `json:"anchors,omitempty"`
}

// EvaluateVersion classifies one Provider version against the manifest.
// officialHash is only meaningful for providers with RequireHashForAnchor (OpenCode V2).
func (m Manifest) EvaluateVersion(protocol, version string, officialHash bool) VersionAssessment {
	spec, ok := m.Provider(protocol)
	if !ok {
		return VersionAssessment{
			Protocol: protocol,
			Version:  version,
			Tier:     TierOutsideRange,
		}
	}
	out := VersionAssessment{
		Protocol:     spec.Protocol,
		Version:      version,
		Continuous:   spec.Continuous,
		OfficialHash: officialHash,
		Anchors:      spec.AnchorVersions(),
	}
	if spec.Range != nil {
		out.MinSupported = spec.Range.MinSupported
		out.LatestVerified = spec.Range.LatestVerified
		out.MaxMajorExclusive = spec.Range.MaxMajorExclusive
	}
	if spec.Range == nil && len(spec.Anchors) == 0 {
		out.Tier = TierDynamic
		out.InSupportedRange = true
		return out
	}
	v, parsed := ParseSemver(version)
	if !parsed {
		out.Tier = TierOutsideRange
		return out
	}
	out.ParsedVersion = v.String()
	out.Major = v.Major
	out.Anchor = slices.ContainsFunc(spec.Anchors, func(a Anchor) bool {
		av, ok := ParseSemver(a.Version)
		return ok && av.Compare(v) == 0
	})

	if !spec.Continuous {
		if out.Anchor && (!spec.RequireHashForAnchor || officialHash) {
			out.Tier = TierVerifiedAnchor
			out.InSupportedRange = true
			return out
		}
		out.Tier = TierOutsideRange
		return out
	}

	minV, _ := ParseSemver(spec.Range.MinSupported)
	latestV, _ := ParseSemver(spec.Range.LatestVerified)
	if v.Compare(minV) < 0 {
		out.BelowMinSupported = true
		out.Tier = TierOutsideRange
		return out
	}
	if v.Major >= spec.Range.MaxMajorExclusive {
		out.AboveMaxMajor = true
		out.Tier = TierOutsideRange
		return out
	}
	out.InSupportedRange = true
	if v.Compare(latestV) > 0 {
		out.AboveLatestVerified = true
		out.Tier = TierCompatibleNewer
		return out
	}
	if out.Anchor && (!spec.RequireHashForAnchor || officialHash) {
		out.Tier = TierVerifiedAnchor
		return out
	}
	out.Tier = TierVerifiedRange
	return out
}

// ContractCheck is the OpenAPI schema check result for one feature.
type ContractCheck struct {
	FeatureID string   `json:"featureId"`
	OK        bool     `json:"ok"`
	Missing   []string `json:"missing,omitempty"`
}

// EvaluateOpenAPISchema checks every OpenAPI-backed feature of protocol against
// the operations and subscribable events parsed from /openapi.json, plus any
// typed schema problems grouped by schemaGroup (e.g. "automations", "sessionAssets",
// "audioGeneration").
func (m Manifest) EvaluateOpenAPISchema(protocol string, operations, events []string, schemaProblems map[string][]string) map[string]ContractCheck {
	spec, ok := m.Provider(protocol)
	if !ok {
		return nil
	}
	opSet := make(map[string]bool, len(operations))
	for _, op := range operations {
		opSet[op] = true
	}
	evSet := make(map[string]bool, len(events))
	for _, ev := range events {
		evSet[ev] = true
	}
	results := make(map[string]ContractCheck)
	for _, f := range spec.Features {
		if f.Contract == nil {
			continue
		}
		var missing []string
		for _, op := range f.Contract.Operations {
			if !opSet[op.Name()] {
				missing = append(missing, op.Name())
			}
		}
		for _, ev := range f.Contract.Events {
			if !evSet[ev.Type] {
				missing = append(missing, "event "+ev.Type)
			}
		}
		if len(missing) == 0 && f.Contract.SchemaGroup != "" {
			if probs := schemaProblems[f.Contract.SchemaGroup]; len(probs) > 0 {
				missing = append(missing, probs...)
			}
		}
		results[f.ID] = ContractCheck{
			FeatureID: f.ID,
			OK:        len(missing) == 0,
			Missing:   missing,
		}
	}
	return results
}

// Observation supplies a runtime probe, OpenAPI check, or catalog result for one feature.
type Observation struct {
	Observed bool
	OK       bool
	Disabled bool
	Source   string
	Reason   string
	Missing  []string
}

// EvaluationInput feeds runtime observations and trust choices into EvaluateProvider.
type EvaluationInput struct {
	Protocol                string
	Version                 string
	OfficialHash            bool
	SchemaProblem           string
	OpenAPIChecks           map[string]ContractCheck
	Observations            map[string]Observation
	TrustSecurityBoundaries bool
	TrustSecurityMajor      int
}

// FeatureStatus is the evaluated status of one feature for a running Provider.
type FeatureStatus struct {
	ID           string   `json:"id"`
	Label        string   `json:"label"`
	Category     string   `json:"category"`
	State        string   `json:"state"`
	Source       string   `json:"source"`
	SinceVersion string   `json:"sinceVersion,omitempty"`
	Required     bool     `json:"required,omitempty"`
	Reason       string   `json:"reason,omitempty"`
	Missing      []string `json:"missing,omitempty"`
}

// Report is the complete evaluated compatibility report for one Provider instance.
type Report struct {
	VersionAssessment
	CoreOK             bool            `json:"coreOk"`
	Partial            bool            `json:"partial"`
	SecurityTrusted    bool            `json:"securityTrusted"`
	SecurityTrustMode  string          `json:"securityTrustMode,omitempty"` // "official_hash" | "user_trust" | ""
	TrustRevoked       bool            `json:"trustRevoked,omitempty"`
	TrustRevokedReason string          `json:"trustRevokedReason,omitempty"`
	SchemaProblem      string          `json:"schemaProblem,omitempty"`
	EnabledCount       int             `json:"enabledCount"`
	TotalCount         int             `json:"totalCount"`
	LimitedCount       int             `json:"limitedCount"`
	Features           []FeatureStatus `json:"features"`
}

// Feature returns the evaluated status for one feature ID.
func (r Report) Feature(id string) (FeatureStatus, bool) {
	for _, f := range r.Features {
		if f.ID == id {
			return f, true
		}
	}
	return FeatureStatus{}, false
}

// Enabled reports whether a feature ID evaluated to StateEnabled.
func (r Report) Enabled(id string) bool {
	f, ok := r.Feature(id)
	return ok && f.State == StateEnabled
}

// EvaluateProvider produces the unified compatibility and feature status report.
func (m Manifest) EvaluateProvider(in EvaluationInput) Report {
	assessment := m.EvaluateVersion(in.Protocol, in.Version, in.OfficialHash)
	report := Report{
		VersionAssessment: assessment,
		CoreOK:            true,
		SchemaProblem:     in.SchemaProblem,
	}
	spec, ok := m.Provider(in.Protocol)
	if !ok {
		report.CoreOK = false
		return report
	}

	// Determine whether security boundary trust holds for providers that require hash verification.
	if spec.RequireHashForAnchor {
		permCheck, hasPerm := in.OpenAPIChecks["permissions"]
		permOK := (in.OfficialHash && assessment.Tier == TierVerifiedAnchor) || (in.SchemaProblem == "" && hasPerm && permCheck.OK)
		switch {
		case in.OfficialHash && assessment.Tier == TierVerifiedAnchor:
			report.SecurityTrusted = true
			report.SecurityTrustMode = SourceOfficialHash
		case in.TrustSecurityBoundaries:
			switch {
			case !assessment.InSupportedRange:
				report.TrustRevoked = true
				report.TrustRevokedReason = "지원 메이저 범위를 벗어나 보안 경계 신뢰가 자동 해제되었습니다. 다시 확인 후 허용하세요."
			case in.TrustSecurityMajor > 0 && assessment.Major != in.TrustSecurityMajor:
				report.TrustRevoked = true
				report.TrustRevokedReason = fmt.Sprintf("메이저 버전이 %d에서 %d로 변경되어 보안 경계 신뢰가 자동 해제되었습니다.", in.TrustSecurityMajor, assessment.Major)
			case !permOK:
				report.TrustRevoked = true
				report.TrustRevokedReason = "권한 API 계약이 일치하지 않아 보안 경계 신뢰가 자동 해제되었습니다."
			default:
				report.SecurityTrusted = true
				report.SecurityTrustMode = SourceUserTrust
			}
		}
	}

	report.Features = make([]FeatureStatus, 0, len(spec.Features))
	for _, f := range spec.Features {
		status := evaluateFeature(spec, assessment, f, in, report.SecurityTrusted, report.SecurityTrustMode, report.TrustRevokedReason)
		report.Features = append(report.Features, status)
		report.TotalCount++
		if status.State == StateEnabled {
			report.EnabledCount++
		} else {
			if f.Required {
				report.CoreOK = false
			}
			if status.State != StateDisabled {
				report.LimitedCount++
			}
		}
	}

	if report.CoreOK {
		for _, st := range report.Features {
			if st.Required || st.Category == "security" || st.State == StateEnabled || st.State == StateDisabled {
				continue
			}
			// Any optional non-security feature that is unsupported or failed probe marks the provider partial.
			report.Partial = true
			break
		}
	}
	return report
}

func evaluateFeature(
	spec ProviderSpec,
	assessment VersionAssessment,
	f FeatureSpec,
	in EvaluationInput,
	securityTrusted bool,
	trustMode string,
	trustRevokedReason string,
) FeatureStatus {
	st := FeatureStatus{
		ID:           f.ID,
		Label:        f.Label,
		Category:     f.Category,
		SinceVersion: f.SinceVersion,
		Required:     f.Required,
	}

	switch f.Detection {
	case "openapi":
		st.Source = SourceOpenAPI
		if in.OfficialHash && assessment.Tier == TierVerifiedAnchor && in.OpenAPIChecks == nil {
			// Official SHA-256 anchor without an explicit schema fetch uses its verified pin knowledge.
			st.Source = SourceOfficialHash
			if AtLeast(assessment.ParsedVersion, f.SinceVersion) {
				st.State = StateEnabled
				return st
			}
			st.State = StateUnsupported
			st.Reason = fmt.Sprintf("%s %s 이상에서 지원합니다.", spec.Name, f.SinceVersion)
			return st
		}
		if in.SchemaProblem != "" {
			st.State = StateProbeFailed
			st.Reason = in.SchemaProblem
			return st
		}
		check, found := in.OpenAPIChecks[f.ID]
		if !found {
			st.State = StateProbeFailed
			st.Reason = "Provider의 API 스키마를 아직 확인하지 못했습니다."
			return st
		}
		if check.OK {
			st.State = StateEnabled
			if in.OfficialHash && assessment.Tier == TierVerifiedAnchor {
				st.Source = SourceOfficialHash
			}
			return st
		}
		st.State = StateUnsupported
		st.Missing = slices.Clone(check.Missing)
		if f.SinceVersion != "" && assessment.ParsedVersion != "" && !AtLeast(assessment.ParsedVersion, f.SinceVersion) {
			st.Reason = fmt.Sprintf("%s %s 이상에서 지원합니다.", spec.Name, f.SinceVersion)
		} else {
			st.Reason = "이 Provider의 API 스키마에 필요한 항목이 없습니다."
		}
		return st

	case "security_boundary":
		if obs, ok := in.Observations[f.ID]; ok && obs.Observed {
			st.Source = nonEmpty(obs.Source, SourcePolicy)
			if obs.OK {
				st.State = StateEnabled
			} else if obs.Disabled {
				st.State = StateDisabled
			} else {
				st.State = StateOptInRequired
			}
			st.Reason = obs.Reason
			st.Missing = slices.Clone(obs.Missing)
			return st
		}
		if f.RequiresContract != "" {
			if in.SchemaProblem != "" {
				st.Source = SourceOpenAPI
				st.State = StateProbeFailed
				st.Reason = in.SchemaProblem
				return st
			}
			if check, found := in.OpenAPIChecks[f.RequiresContract]; found && !check.OK {
				st.Source = SourceOpenAPI
				st.State = StateUnsupported
				st.Missing = slices.Clone(check.Missing)
				st.Reason = "권한 API 계약이 일치하지 않아 보안 경계를 확인할 수 없습니다."
				return st
			}
		}
		if securityTrusted {
			st.State = StateEnabled
			st.Source = trustMode
			return st
		}
		st.State = StateOptInRequired
		st.Source = SourcePolicy
		if trustRevokedReason != "" {
			st.Reason = trustRevokedReason
		} else {
			st.Reason = "공식 고정 바이너리가 아닙니다. Provider 설정에서 '보안 경계 적용 신뢰'를 켜면 활성화됩니다."
		}
		return st

	case "rpc_probe", "acp_probe", "catalog":
		defaultSource := f.Detection
		if obs, ok := in.Observations[f.ID]; ok && obs.Observed {
			st.Source = nonEmpty(obs.Source, defaultSource)
			switch {
			case obs.OK:
				st.State = StateEnabled
			case obs.Disabled:
				st.State = StateDisabled
				st.Reason = obs.Reason
			default:
				st.State = StateUnsupported
				st.Reason = nonEmpty(obs.Reason, "시작 프로브에서 이 기능을 확인하지 못했습니다.")
				st.Missing = slices.Clone(obs.Missing)
			}
			return st
		}
		st.Source = defaultSource
		st.State = StateProbeFailed
		st.Reason = "Provider가 실행되면 시작 프로브로 확인합니다."
		return st

	case "version_metadata":
		if obs, ok := in.Observations[f.ID]; ok && obs.Observed {
			st.Source = nonEmpty(obs.Source, SourceVersionMetadata)
			if obs.OK {
				st.State = StateEnabled
			} else if obs.Disabled {
				st.State = StateDisabled
			} else {
				st.State = StateUnsupported
			}
			st.Reason = obs.Reason
			return st
		}
		st.Source = SourceVersionMetadata
		if assessment.ParsedVersion == "" {
			st.State = StateProbeFailed
			st.Reason = "CLI 버전을 확인하지 못했습니다."
			return st
		}
		if assessment.AboveMaxMajor {
			st.State = StateUnsupported
			st.Reason = fmt.Sprintf("지원 메이저 범위(< %d.0.0) 밖의 버전입니다.", assessment.MaxMajorExclusive)
			return st
		}
		if f.SinceVersion == "" || AtLeast(assessment.ParsedVersion, f.SinceVersion) {
			st.State = StateEnabled
			return st
		}
		st.State = StateUnsupported
		st.Reason = fmt.Sprintf("%s %s 이상에서 지원합니다.", spec.Name, f.SinceVersion)
		return st
	}

	st.Source = SourcePolicy
	st.State = StateUnsupported
	st.Reason = "알 수 없는 기능 판별 방식입니다."
	return st
}

func nonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
