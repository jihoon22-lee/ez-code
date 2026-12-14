//go:build linux

package ade

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// nativeEnvRecord is testdata/native-env.json: the OPENCODE_ names in the
// official binary of each pinned version, as nativeEnvNames reads them.
type nativeEnvRecord struct {
	Note string              `json:"note"`
	Pins map[string][]string `json:"pins"`
}

const nativeEnvRecordFile = "native-env.json"

func loadNativeEnvRecord(t *testing.T) nativeEnvRecord {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", nativeEnvRecordFile))
	if err != nil {
		t.Fatal(err)
	}
	var record nativeEnvRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	return record
}

var nativeEnvRun = regexp.MustCompile(`OPENCODE_[A-Z0-9_]+`)

// nativeEnvNames lists the OPENCODE_ names in a binary: every run of
// OPENCODE_ and capitals, digits and underscores, split where a native string
// table glued two names together (OPENCODE_PTY_SOCKET_DIROPENCODE_PTY_…).
func nativeEnvNames(data []byte) []string {
	seen := map[string]bool{}
	for _, run := range nativeEnvRun.FindAll(data, -1) {
		name := string(run)
		for {
			next := strings.Index(name[1:], "OPENCODE_")
			if next < 0 {
				break
			}
			seen[name[:next+1]] = true
			name = name[next+1:]
		}
		seen[name] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

func TestNativeEnvNamesSplitsGluedNames(t *testing.T) {
	data := []byte("process.env.OPENCODE_CONFIG)\x00directoryOPENCODE_PTY_SOCKET_DIROPENCODE_PTY_SOCKET_DIR must be\"OPENCODE_CONFIG\"opencode_lower")
	if got := nativeEnvNames(data); !slices.Equal(got, []string{"OPENCODE_CONFIG", "OPENCODE_PTY_SOCKET_DIR"}) {
		t.Fatalf("names %v", got)
	}
}

// Every OPENCODE_ variable the Daemon hands a Provider is a name at least one
// pinned binary contains. A name none of them reads changes nothing, and a
// setting that changes nothing reads as a guarantee it does not give.
func TestProviderEnvironmentNamesArePinned(t *testing.T) {
	record := loadNativeEnvRecord(t)
	if got := slices.Sorted(maps.Keys(record.Pins)); !slices.Equal(got, pinnedVersions()) {
		t.Fatalf("%s records %v, the pins are %v", nativeEnvRecordFile, got, pinnedVersions())
	}
	known := map[string]bool{}
	for _, names := range record.Pins {
		for _, name := range names {
			known[name] = true
		}
	}
	off := false
	for _, scenario := range []struct {
		name   string
		config Config
		tool   bool
	}{
		{"the Daemon's own config without project config", Config{EnableProjectConfig: &off}, false},
		{"an external registration without project config", Config{Management: "external", Version: "2.4.3", EnableProjectConfig: &off}, false},
		{"with the Surface tool", Config{}, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			env := providerEnvironment(t, scenario.config, scenario.tool)
			var given []string
			for _, pair := range env {
				name, value, _ := strings.Cut(pair, "=")
				if !strings.HasPrefix(name, "OPENCODE_") {
					continue
				}
				given = append(given, name)
				if !known[name] {
					t.Errorf("the Daemon hands a Provider %s, which no pinned binary (%s) contains", name, strings.Join(pinnedVersions(), ", "))
				}
				if name == "OPENCODE_CONFIG" && scenario.config.NativeConfig == "" {
					// Sharing is turned off through the config the Daemon
					// writes; no pinned binary has an environment switch for it.
					raw, err := os.ReadFile(value)
					if err != nil {
						t.Fatal(err)
					}
					var config map[string]any
					if err := json.Unmarshal(raw, &config); err != nil || config["share"] != "disabled" {
						t.Errorf("the Daemon's config does not disable sharing: %s", raw)
					}
				}
			}
			if !slices.Contains(given, "OPENCODE_CONFIG") || !slices.Contains(given, "OPENCODE_PASSWORD") {
				t.Fatalf("the fixture saw %v", given)
			}
			if scenario.tool && !slices.Contains(given, "OPENCODE_CONFIG_CONTENT") {
				t.Fatalf("the Surface tool's config did not reach the fixture: %v", given)
			}
		})
	}
}

// providerEnvironment starts a fixture Provider the way the Daemon starts
// OpenCode and returns the environment the process was given.
func providerEnvironment(t *testing.T, c Config, tool bool) []string {
	t.Helper()
	dir := t.TempDir()
	profile := filepath.Join(dir, "profile")
	for _, name := range []string{"home", "config", "data", "cache", "state", "runtime", "tmp"} {
		if err := os.MkdirAll(filepath.Join(profile, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(binary, filepath.Join(dir, "fixture")); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(dir, "opencode")
	if err = os.WriteFile(launcher, []byte("#!/bin/sh\nexec ./fixture -test.run '^TestProviderEnvironmentFixture$' -- \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	c.ID, c.Protocol, c.Executable, c.Profile = "fixture", "v2", launcher, profile
	var bridge func(context.Context, *Provider) (string, string, error)
	if tool {
		bridge = func(context.Context, *Provider) (string, string, error) {
			return filepath.Join(dir, "tool.sock"), strings.Repeat("s", 40), nil
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	p, err := startProviderWithBridgeAndLogs(ctx, c, dir, "http://127.0.0.1:1", bridge, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		<-p.exited
	}()
	raw, err := os.ReadFile(filepath.Join(dir, "environment"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
}

// TestProviderEnvironmentFixture is the Provider providerEnvironment starts:
// it answers the version probe, keeps the environment it was started with and
// serves what a start waits for.
func TestProviderEnvironmentFixture(t *testing.T) {
	args := flag.Args()
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println("2.4.3")
		os.Exit(0)
	}
	if len(args) != 5 || args[0] != "serve" {
		t.Skip("provider environment fixture")
	}
	// The environment the process began with, before this binary's own
	// TestMain set anything.
	env, err := os.ReadFile("/proc/self/environ")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile("environment.tmp", env, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename("environment.tmp", "environment"); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/info", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":{"version":"2.4.3"}}`)
	})
	mux.HandleFunc("GET /api/session", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	t.Fatal(http.ListenAndServe(net.JoinHostPort("127.0.0.1", args[4]), mux))
}

// With EZ_NATIVE_BINARIES naming the official binaries of the pinned versions
// (separated by ":"; scripts/native-contract-test.py), the OPENCODE_ names
// each contains must be exactly those testdata/native-env.json records.
// EZ_NATIVE_ENV_WRITE=1 rewrites the record instead.
func TestPinnedBinariesKnowTheRecordedEnvironment(t *testing.T) {
	list := os.Getenv("EZ_NATIVE_BINARIES")
	if list == "" {
		t.Skip("run scripts/test-stack contract")
	}
	found := map[string][]string{}
	for _, path := range filepath.SplitList(list) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		version := ""
		for v, assets := range distributionPins {
			for _, asset := range assets {
				if asset.Executable == hex.EncodeToString(sum[:]) {
					version = v
				}
			}
		}
		if version == "" {
			t.Fatalf("%s is not the official file of a pinned version", path)
		}
		found[version] = nativeEnvNames(data)
	}
	if got := slices.Sorted(maps.Keys(found)); !slices.Equal(got, pinnedVersions()) {
		t.Fatalf("binaries of %v, the pins are %v", got, pinnedVersions())
	}
	name := filepath.Join("testdata", nativeEnvRecordFile)
	if os.Getenv("EZ_NATIVE_ENV_WRITE") == "1" {
		out, _ := json.MarshalIndent(nativeEnvRecord{Note: loadNativeEnvRecord(t).Note, Pins: found}, "", " ")
		if err := os.WriteFile(name, append(out, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	record := loadNativeEnvRecord(t)
	for _, version := range pinnedVersions() {
		if !slices.Equal(found[version], record.Pins[version]) {
			t.Errorf("%s: the binary's OPENCODE_ names differ from %s", version, name)
		}
	}
}
