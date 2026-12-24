package ade

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// nativePin is what ez-code verified about one pinned OpenCode release, on
// the official binary whose hash native_releases.json records. Every branch
// on an OpenCode version reads this table; a pin without a row here does not
// build (see TestNativePinsMatchTheCatalog).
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

func (p *Provider) compareSchema(ctx context.Context, pin string) *schemaComparison {
	comparison := &schemaComparison{Pin: pin}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	r, err := p.request(ctx, http.MethodGet, nativeSchemaPath, nil)
	if err != nil {
		comparison.Problem = "Provider의 API 스키마를 읽지 못했습니다."
		return comparison
	}
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		comparison.Problem = "Provider의 API 스키마를 읽지 못했습니다."
		return comparison
	}
	schema, err := parseNativeSchema(raw)
	if err != nil {
		comparison.Problem = "Provider의 API 스키마를 해석하지 못했습니다."
		return comparison
	}
	comparison.Missing = nativeContract.missing(schema, pin)
	return comparison
}

// examineDistribution settles, once the server answers, which pinned version
// ez-code may treat this Provider as. The official file of a pinned version
// needs no comparison. Any other executable is compared with the pin the
// operator named (treatAs), or with the nearest pin so the Provider's row can
// say what differs.
func (p *Provider) examineDistribution(ctx context.Context) {
	if p.upstream {
		return
	}
	pin := p.TreatAs
	if _, ok := pinnedNative(pin); !ok {
		pin = nearestPin(p.Version)
	}
	p.comparison = p.compareSchema(ctx, pin)
	if p.TreatAs == pin && p.comparison.agrees() {
		p.treatedAs = pin
	}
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
	_, pinned := pinnedNative(p.Version)
	pins := nativePinVersions()
	if plainACP(p.Protocol) {
		pins = nonNilSlice(verifiedACP[p.Protocol])
		pinned = slices.Contains(pins, p.Version)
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

// versionWith appends the particle a version takes when its last digit is
// read aloud: "2.4.3과", "2.2.5와".
func versionWith(version string) string {
	if version != "" && strings.ContainsRune("2459", rune(version[len(version)-1])) {
		return version + "와"
	}
	return version + "과"
}
