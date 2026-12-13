package ade

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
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
