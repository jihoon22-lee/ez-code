package ade

import "fmt"

// nativePin is what ez-code verified about one pinned OpenCode release, on
// the official binary whose hash native_releases.json records. Every branch
// on an OpenCode version reads this table; a pin without a row here does not
// build (see TestNativePinsMatchTheCatalog).
type nativePin struct {
	// features: retry and compaction state, shell follow, MCP change events
	// and the compact and background requests were observed on this release
	// (ROADMAP, v0.8.0 · Native 기능; testdata/native-features-v<version>.json).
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
