package compat

import (
	"fmt"
	"strconv"
	"strings"
)

// Semver is a parsed semantic version (major.minor.patch with optional prerelease).
type Semver struct {
	Major      int
	Minor      int
	Patch      int
	Prerelease string
}

// String formats v as "major.minor.patch[-prerelease]".
func (v Semver) String() string {
	base := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Prerelease != "" {
		return base + "-" + v.Prerelease
	}
	return base
}

// ParseSemver extracts a semantic version from common CLI version strings
// (e.g. "2.6.7", "v2.6.7", "opencode v2.6.7", "omp/19.8.11", "pi v1.11.0",
// "2.1.357 (Claude Code)", "codex-cli 0.180.0").
func ParseSemver(raw string) (Semver, bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return Semver{}, false
	}
	for _, prefix := range []string{"opencode v", "opencode ", "omp/", "omp v", "omp ", "pi/", "pi v", "pi ", "codex-cli "} {
		if strings.HasPrefix(v, prefix) {
			v = strings.TrimSpace(strings.TrimPrefix(v, prefix))
			break
		}
	}
	v = strings.TrimSuffix(v, " (Claude Code)")
	v = strings.TrimPrefix(v, "v")
	if plus := strings.IndexByte(v, '+'); plus >= 0 {
		v = v[:plus]
	}
	var prerelease string
	if dash := strings.IndexByte(v, '-'); dash >= 0 {
		prerelease = v[dash+1:]
		v = v[:dash]
	}
	parts := strings.Split(v, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return Semver{}, false
	}
	var nums [3]int
	for i, part := range parts {
		if part == "" {
			return Semver{}, false
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return Semver{}, false
		}
		nums[i] = n
	}
	return Semver{Major: nums[0], Minor: nums[1], Patch: nums[2], Prerelease: prerelease}, true
}

// Compare orders v against other according to SemVer 2.0.0 precedence.
func (v Semver) Compare(other Semver) int {
	if v.Major != other.Major {
		if v.Major > other.Major {
			return 1
		}
		return -1
	}
	if v.Minor != other.Minor {
		if v.Minor > other.Minor {
			return 1
		}
		return -1
	}
	if v.Patch != other.Patch {
		if v.Patch > other.Patch {
			return 1
		}
		return -1
	}
	switch {
	case v.Prerelease == other.Prerelease:
		return 0
	case v.Prerelease == "":
		return 1 // release > prerelease
	case other.Prerelease == "":
		return -1
	}
	return comparePrerelease(v.Prerelease, other.Prerelease)
}

func comparePrerelease(a, b string) int {
	ap, bp := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(ap) && i < len(bp); i++ {
		if ap[i] == bp[i] {
			continue
		}
		ai, aNum := strconv.Atoi(ap[i])
		bi, bNum := strconv.Atoi(bp[i])
		switch {
		case aNum == nil && bNum == nil:
			if ai > bi {
				return 1
			}
			return -1
		case aNum == nil:
			return -1 // numeric identifiers have lower precedence than non-numeric
		case bNum == nil:
			return 1
		default:
			if ap[i] > bp[i] {
				return 1
			}
			return -1
		}
	}
	if len(ap) == len(bp) {
		return 0
	}
	if len(ap) > len(bp) {
		return 1
	}
	return -1
}

// CompareSemver compares two version strings, falling back to lexicographical
// ordering when either side is not valid semver.
func CompareSemver(a, b string) int {
	va, okA := ParseSemver(a)
	vb, okB := ParseSemver(b)
	if !okA || !okB {
		return strings.Compare(a, b)
	}
	return va.Compare(vb)
}

// AtLeast reports whether version >= minVersion using semver comparison.
// Returns false when either input cannot be parsed as semver.
func AtLeast(version, minVersion string) bool {
	if minVersion == "" {
		return true
	}
	v, okV := ParseSemver(version)
	m, okM := ParseSemver(minVersion)
	return okV && okM && v.Compare(m) >= 0
}
