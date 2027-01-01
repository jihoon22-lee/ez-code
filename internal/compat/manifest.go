// Package compat defines the single compatibility manifest for Provider version
// support ranges, verified CI anchors, feature contracts, and timelines, along
// with pure version/feature evaluators and Markdown documentation rendering.
package compat

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

//go:embed manifest.json
var manifestJSON []byte

// Manifest is the single source of truth describing Provider version support
// ranges, verified CI anchors, feature contracts, and version timelines.
type Manifest struct {
	SchemaVersion int            `json:"schemaVersion"`
	Note          string         `json:"note,omitempty"`
	Providers     []ProviderSpec `json:"providers"`
}

// ProviderSpec describes version support and features for one Provider protocol.
type ProviderSpec struct {
	Protocol               string          `json:"protocol"`
	Name                   string          `json:"name"`
	Continuous             bool            `json:"continuous"`
	RequireHashForAnchor   bool            `json:"requireHashForAnchor,omitempty"`
	Range                  *VersionRange   `json:"range,omitempty"`
	SecurityBoundaryPolicy string          `json:"securityBoundaryPolicy,omitempty"`
	Anchors                []Anchor        `json:"anchors"`
	Features               []FeatureSpec   `json:"features"`
	Timeline               []VersionChange `json:"timeline"`
}

// VersionRange bounds the continuous semver support band [MinSupported, MaxMajorExclusive.0.0)
// with LatestVerified marking the newest CI/anchor-verified version inside the band.
type VersionRange struct {
	MinSupported      string `json:"minSupported"`
	LatestVerified    string `json:"latestVerified"`
	MaxMajorExclusive int    `json:"maxMajorExclusive"`
}

// Anchor is a pinned release used as a verification anchor (floor, milestone, or latest).
type Anchor struct {
	Version      string `json:"version"`
	Role         string `json:"role"` // "floor" | "milestone" | "latest"
	VerifiedInCI bool   `json:"verifiedInCI"`
	Note         string `json:"note,omitempty"`
}

// FeatureSpec defines one user-visible or contract-checked ez-code capability.
type FeatureSpec struct {
	ID               string           `json:"id"`
	Label            string           `json:"label"`
	Category         string           `json:"category"` // "core" | "session" | "media" | "observability" | "security"
	SinceVersion     string           `json:"sinceVersion,omitempty"`
	Detection        string           `json:"detection"` // "openapi" | "rpc_probe" | "acp_probe" | "catalog" | "version_metadata" | "security_boundary"
	Required         bool             `json:"required,omitempty"`
	RequiresContract string           `json:"requiresContract,omitempty"`
	Description      string           `json:"description,omitempty"`
	Contract         *OpenAPIContract `json:"contract,omitempty"`
}

// OpenAPIContract declares the OpenCode HTTP operations, SSE events, and typed
// OpenAPI schema group required for a feature.
type OpenAPIContract struct {
	SchemaGroup string              `json:"schemaGroup,omitempty"`
	Operations  []ContractOperation `json:"operations,omitempty"`
	Events      []ContractEvent     `json:"events,omitempty"`
}

// ContractOperation is one OpenAPI HTTP operation. {} matches a single path segment.
type ContractOperation struct {
	Method       string `json:"method"`
	Path         string `json:"path"`
	SinceVersion string `json:"sinceVersion,omitempty"`
}

// Name returns the canonical "METHOD /path" key matching native_contract.json.
func (o ContractOperation) Name() string { return o.Method + " " + o.Path }

// ContractEvent is one subscribable SSE event type.
type ContractEvent struct {
	Type         string `json:"type"`
	SinceVersion string `json:"sinceVersion,omitempty"`
}

// VersionChange records what changed or was introduced at a notable version milestone.
type VersionChange struct {
	Version string   `json:"version"`
	Summary string   `json:"summary"`
	Added   []string `json:"added,omitempty"`
	Changed []string `json:"changed,omitempty"`
	Limits  []string `json:"limits,omitempty"`
}

var defaultManifest = func() Manifest {
	m, err := ParseManifest(manifestJSON)
	if err != nil {
		panic("invalid embedded compatibility manifest: " + err.Error())
	}
	return m
}()

// Default returns the embedded compatibility manifest. All callers share it, so
// none may change what it holds. Whenever the Daemon's state is read, it is asked
// for several times for each Provider, which is too often for a copy.
func Default() Manifest { return defaultManifest }

// ParseManifest unmarshals and validates a compatibility manifest JSON document.
func ParseManifest(raw []byte) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Manifest{}, err
	}
	if err := m.Validate(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// Provider looks up one protocol spec by ID.
func (m Manifest) Provider(protocol string) (ProviderSpec, bool) {
	if protocol == "" {
		protocol = "v2"
	}
	for _, p := range m.Providers {
		if p.Protocol == protocol {
			return p, true
		}
	}
	return ProviderSpec{}, false
}

// AnchorVersions returns the provider's anchors sorted oldest-first by semver.
func (p ProviderSpec) AnchorVersions() []string {
	out := make([]string, 0, len(p.Anchors))
	for _, a := range p.Anchors {
		out = append(out, a.Version)
	}
	slices.SortFunc(out, CompareSemver)
	return out
}

// Feature looks up a feature spec by ID.
func (p ProviderSpec) Feature(id string) (FeatureSpec, bool) {
	for _, f := range p.Features {
		if f.ID == id {
			return f, true
		}
	}
	return FeatureSpec{}, false
}

// Validate enforces structural and semver invariants on a manifest.
func (m Manifest) Validate() error {
	if m.SchemaVersion != 1 {
		return fmt.Errorf("unsupported schemaVersion %d", m.SchemaVersion)
	}
	if len(m.Providers) == 0 {
		return errors.New("manifest has no providers")
	}
	seenProtocols := map[string]bool{}
	validRoles := map[string]bool{"floor": true, "milestone": true, "latest": true}
	validCategories := map[string]bool{"core": true, "session": true, "media": true, "observability": true, "security": true}
	validDetections := map[string]bool{
		"openapi": true, "rpc_probe": true, "acp_probe": true,
		"catalog": true, "version_metadata": true, "security_boundary": true,
	}
	for _, p := range m.Providers {
		if strings.TrimSpace(p.Protocol) == "" || strings.TrimSpace(p.Name) == "" {
			return errors.New("provider requires protocol and name")
		}
		if seenProtocols[p.Protocol] {
			return fmt.Errorf("duplicate provider protocol %q", p.Protocol)
		}
		seenProtocols[p.Protocol] = true

		var minV, latestV Semver
		if p.Range != nil {
			var ok bool
			if minV, ok = ParseSemver(p.Range.MinSupported); !ok {
				return fmt.Errorf("%s: invalid minSupported %q", p.Protocol, p.Range.MinSupported)
			}
			if latestV, ok = ParseSemver(p.Range.LatestVerified); !ok {
				return fmt.Errorf("%s: invalid latestVerified %q", p.Protocol, p.Range.LatestVerified)
			}
			if minV.Compare(latestV) > 0 {
				return fmt.Errorf("%s: minSupported %s > latestVerified %s", p.Protocol, p.Range.MinSupported, p.Range.LatestVerified)
			}
			if p.Range.MaxMajorExclusive <= latestV.Major {
				return fmt.Errorf("%s: maxMajorExclusive %d must exceed latestVerified major %d", p.Protocol, p.Range.MaxMajorExclusive, latestV.Major)
			}
		} else if p.Continuous {
			return fmt.Errorf("%s: continuous provider requires range", p.Protocol)
		}

		seenAnchors := map[string]bool{}
		for i, a := range p.Anchors {
			v, ok := ParseSemver(a.Version)
			if !ok {
				return fmt.Errorf("%s: invalid anchor version %q", p.Protocol, a.Version)
			}
			if !validRoles[a.Role] {
				return fmt.Errorf("%s: invalid anchor role %q", p.Protocol, a.Role)
			}
			if seenAnchors[a.Version] {
				return fmt.Errorf("%s: duplicate anchor %q", p.Protocol, a.Version)
			}
			seenAnchors[a.Version] = true
			if i > 0 {
				prev, _ := ParseSemver(p.Anchors[i-1].Version)
				if prev.Compare(v) >= 0 {
					return fmt.Errorf("%s: anchors must be strictly ascending (%s >= %s)", p.Protocol, p.Anchors[i-1].Version, a.Version)
				}
			}
			if p.Range != nil && (v.Compare(minV) < 0 || v.Compare(latestV) > 0) {
				return fmt.Errorf("%s: anchor %s outside [%s, %s]", p.Protocol, a.Version, p.Range.MinSupported, p.Range.LatestVerified)
			}
		}
		if p.Range != nil && len(p.Anchors) > 0 {
			if !seenAnchors[p.Range.MinSupported] {
				return fmt.Errorf("%s: minSupported %s must be listed as an anchor", p.Protocol, p.Range.MinSupported)
			}
			if !seenAnchors[p.Range.LatestVerified] {
				return fmt.Errorf("%s: latestVerified %s must be listed as an anchor", p.Protocol, p.Range.LatestVerified)
			}
		}

		seenFeatures := map[string]bool{}
		seenOps := map[string]string{}
		seenEvents := map[string]string{}
		for _, f := range p.Features {
			if strings.TrimSpace(f.ID) == "" || strings.TrimSpace(f.Label) == "" {
				return fmt.Errorf("%s: feature requires id and label", p.Protocol)
			}
			if seenFeatures[f.ID] {
				return fmt.Errorf("%s: duplicate feature %q", p.Protocol, f.ID)
			}
			seenFeatures[f.ID] = true
			if !validCategories[f.Category] {
				return fmt.Errorf("%s/%s: invalid category %q", p.Protocol, f.ID, f.Category)
			}
			if !validDetections[f.Detection] {
				return fmt.Errorf("%s/%s: invalid detection %q", p.Protocol, f.ID, f.Detection)
			}
			if f.SinceVersion != "" {
				if _, ok := ParseSemver(f.SinceVersion); !ok {
					return fmt.Errorf("%s/%s: invalid sinceVersion %q", p.Protocol, f.ID, f.SinceVersion)
				}
			}
			if f.Detection == "openapi" && f.Contract == nil {
				return fmt.Errorf("%s/%s: openapi detection requires contract", p.Protocol, f.ID)
			}
			if f.Contract != nil {
				for _, op := range f.Contract.Operations {
					if op.Method == "" || !strings.HasPrefix(op.Path, "/") {
						return fmt.Errorf("%s/%s: invalid contract operation %q %q", p.Protocol, f.ID, op.Method, op.Path)
					}
					if op.SinceVersion != "" {
						if _, ok := ParseSemver(op.SinceVersion); !ok {
							return fmt.Errorf("%s/%s: invalid op sinceVersion %q", p.Protocol, f.ID, op.SinceVersion)
						}
					}
					if prev, dup := seenOps[op.Name()]; dup {
						return fmt.Errorf("%s: operation %q declared in both %s and %s", p.Protocol, op.Name(), prev, f.ID)
					}
					seenOps[op.Name()] = f.ID
				}
				for _, ev := range f.Contract.Events {
					if ev.Type == "" {
						return fmt.Errorf("%s/%s: empty event type", p.Protocol, f.ID)
					}
					if ev.SinceVersion != "" {
						if _, ok := ParseSemver(ev.SinceVersion); !ok {
							return fmt.Errorf("%s/%s: invalid event sinceVersion %q", p.Protocol, f.ID, ev.SinceVersion)
						}
					}
					if prev, dup := seenEvents[ev.Type]; dup {
						return fmt.Errorf("%s: event %q declared in both %s and %s", p.Protocol, ev.Type, prev, f.ID)
					}
					seenEvents[ev.Type] = f.ID
				}
			}
		}
		for _, f := range p.Features {
			if f.RequiresContract != "" && !seenFeatures[f.RequiresContract] {
				return fmt.Errorf("%s/%s: unknown requiresContract %q", p.Protocol, f.ID, f.RequiresContract)
			}
		}
		for i, tc := range p.Timeline {
			v, ok := ParseSemver(tc.Version)
			if !ok {
				return fmt.Errorf("%s: invalid timeline version %q", p.Protocol, tc.Version)
			}
			if strings.TrimSpace(tc.Summary) == "" {
				return fmt.Errorf("%s: timeline %s missing summary", p.Protocol, tc.Version)
			}
			if i > 0 {
				prev, _ := ParseSemver(p.Timeline[i-1].Version)
				if prev.Compare(v) >= 0 {
					return fmt.Errorf("%s: timeline must be strictly ascending (%s >= %s)", p.Protocol, p.Timeline[i-1].Version, tc.Version)
				}
			}
			for _, id := range tc.Added {
				if !seenFeatures[id] {
					return fmt.Errorf("%s: timeline %s references unknown feature %q", p.Protocol, tc.Version, id)
				}
			}
		}
	}
	return nil
}
