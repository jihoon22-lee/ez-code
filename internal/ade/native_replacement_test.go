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
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// An executable registered with setup-dev-providers.py --external and then
// replaced in place starts again the way one registered through the API does:
// the version it reports, whether it is that version's official file and what
// its own schema has are worked out at every start. The rows are the ones the
// v0.9.0 script wrote, which also recorded the executable's SHA-256.
func TestCLIRegistrationSurvivesAnInPlaceReplacement(t *testing.T) {
	dir := t.TempDir()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(binary, filepath.Join(dir, "fixture")); err != nil {
		t.Fatal(err)
	}
	schemas := map[string]string{}
	for _, version := range []string{"2.4.3", "2.5.1"} {
		schemas[version] = filepath.Join(dir, "schema-"+version+".json")
		if err = os.WriteFile(schemas[version], schemaDocument(loadSchemaSummary(t, version)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A build of OpenCode that reports 2.5.1 and publishes the schema of
	// the version given; mark tells two builds with the same schema apart.
	executable := filepath.Join(dir, "opencode")
	install := func(schema, mark string) {
		t.Helper()
		next := executable + ".next"
		launcher := fmt.Sprintf("#!/bin/sh\n# %s\nexec ./fixture -test.run '^TestProviderReplacementFixture$' -- 2.5.1 %s \"$@\"\n", mark, schemas[schema])
		if err := os.WriteFile(next, []byte(launcher), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(next, executable); err != nil {
			t.Fatal(err)
		}
	}
	install("2.5.1", "the build that was registered")
	raw, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	operator := filepath.Join(dir, "operator.json")
	if err = os.WriteFile(operator, []byte(`{"share":"disabled"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	row := func(id, treatAs string) string {
		profile := filepath.Join(dir, "profiles", id)
		for _, name := range []string{"home", "config", "data", "cache", "state", "runtime", "tmp"} {
			if err := os.MkdirAll(filepath.Join(profile, name), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		fields := map[string]any{"id": id, "name": id, "protocol": "v2", "version": "2.5.1", "executable": executable,
			"executableSHA256": hex.EncodeToString(sum[:]), "profile": profile, "management": "external",
			"nativeConfig": operator, "startupPolicy": "auto", "allowEnv": []string{}, "pluginPolicy": "disabled"}
		if treatAs != "" {
			fields["treatAs"] = treatAs
		}
		out, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	var rows []Config
	if err = json.Unmarshal([]byte("["+row("plain", "")+","+row("treated", "2.5.1")+"]"), &rows); err != nil {
		t.Fatal(err)
	}
	lacking := nativeContract.missing(loadSchemaSummary(t, "2.4.3"), "2.5.1")
	if len(lacking) == 0 {
		t.Fatal("the 2.4.3 schema has everything 2.5.1 needs")
	}
	type facts struct {
		features, contextUsage, review, verified bool
		applied                                  any
		missing                                  []string
	}
	start := func(c Config) facts {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		p, err := startProviderWithBridgeAndLogs(ctx, c, dir, "http://127.0.0.1:1", nil, nil)
		if err != nil {
			t.Fatalf("%s did not start: %v", c.ID, err)
		}
		defer func() {
			cancel()
			<-p.exited
		}()
		if p.Version != "2.5.1" {
			t.Fatalf("%s runs as %s", c.ID, p.Version)
		}
		caps, view := p.nativeCapabilities(), p.distributionView(c.TreatAs)
		var missing []string
		if view.distributionComparison != nil {
			missing = view.Missing
		}
		return facts{features: caps.Compaction && caps.BackgroundTools, contextUsage: caps.ContextUsage,
			review: caps.ReadOnlyGitReview, verified: caps.VerifiedDistribution || view.Verified,
			applied: view.Applied, missing: missing}
	}
	expect := func(step string, c Config, want facts) {
		t.Helper()
		got := start(c)
		if got.features != want.features || got.contextUsage != want.contextUsage || got.review || got.verified || got.applied != want.applied || !slices.Equal(got.missing, want.missing) {
			t.Errorf("%s, %s: %+v, want %+v", step, c.ID, got, want)
		}
	}
	plain, treated := rows[0], rows[1]
	// Neither build is an official file: every feature whose contract passes in
	// /openapi.json activates automatically (with or without treatAs), while
	// read-only review stays off until explicitly trusted.
	expect("as registered", plain, facts{features: true, contextUsage: true, applied: ""})
	expect("as registered", treated, facts{features: true, contextUsage: true, applied: "2.5.1"})
	install("2.4.3", "a build without what 2.5.1 needs")
	expect("replaced by a build that lacks 2.5.1 contextUsage", plain, facts{features: true, contextUsage: false, applied: "", missing: lacking})
	expect("replaced by a build that lacks 2.5.1 contextUsage", treated, facts{features: true, contextUsage: false, applied: "", missing: lacking})
	install("2.5.1", "a later build with everything 2.5.1 needs")
	expect("replaced again", plain, facts{features: true, contextUsage: true, applied: ""})
	expect("replaced again", treated, facts{features: true, contextUsage: true, applied: "2.5.1"})
}

// TestProviderReplacementFixture is the build the test above installs: it
// reports the version it is given and publishes the schema in the file named.
func TestProviderReplacementFixture(t *testing.T) {
	args := flag.Args()
	if len(args) == 3 && args[2] == "--version" {
		fmt.Println(args[0])
		os.Exit(0)
	}
	if len(args) != 7 || args[2] != "serve" {
		t.Skip("provider replacement fixture")
	}
	version, schema := args[0], args[1]
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/info", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"data":{"version":%q}}`, version)
	})
	mux.HandleFunc("GET /api/session", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("GET "+nativeSchemaPath, func(w http.ResponseWriter, _ *http.Request) {
		file, err := os.Open(schema)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		defer file.Close()
		_, _ = io.Copy(w, file)
	})
	t.Fatal(http.ListenAndServe(net.JoinHostPort("127.0.0.1", args[6]), mux))
}
