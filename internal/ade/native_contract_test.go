package ade

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// Every request a test of this package sends to a Native double goes through
// Provider.request. One that the contract does not name fails the run: a new
// Native path needs an entry in native_contract.json, where the pinned
// schemas are checked for it.
var (
	uncontractedInTests   = map[string]bool{}
	uncontractedInTestsMu sync.Mutex
	// Only the sweep registers counters, keyed by its own HTTP clients.
	// Never swap the global hook while another request is still returning.
	observedNativeClients sync.Map // *http.Client -> *atomic.Int64
)

func runObservingNativeRequests(m *testing.M) int {
	observeNativeRequest = func(p *Provider, method, endpoint string) {
		if count, ok := observedNativeClients.Load(p.client); ok {
			count.(*atomic.Int64).Add(1)
		}
		if contractedRequest(method, endpoint) || strings.HasPrefix(endpoint, "/fixture/") {
			return
		}
		uncontractedInTestsMu.Lock()
		uncontractedInTests[method+" "+endpoint] = true
		uncontractedInTestsMu.Unlock()
	}
	code := m.Run()
	uncontractedInTestsMu.Lock()
	defer uncontractedInTestsMu.Unlock()
	if code == 0 && len(uncontractedInTests) > 0 {
		names := make([]string, 0, len(uncontractedInTests))
		for name := range uncontractedInTests {
			names = append(names, name)
		}
		sort.Strings(names)
		fmt.Fprintf(os.Stderr, "Native requests that native_contract.json does not name:\n  %s\n", strings.Join(names, "\n  "))
		return 1
	}
	return code
}

func pinnedVersions() []string {
	versions := make([]string, 0, len(nativePins))
	for version := range nativePins {
		versions = append(versions, version)
	}
	slices.Sort(versions)
	return versions
}

// The summaries are what parseNativeSchema reads of each pinned binary's
// /openapi.json. scripts/native-contract-test.py compares them with the real
// binaries, so a summary cannot drift from the release it names.
func loadSchemaSummary(t *testing.T, version string) nativeSchema {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "native-schema-v"+version+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var summary struct {
		Version string `json:"version"`
		nativeSchema
	}
	if err := json.Unmarshal(raw, &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Version != version || len(summary.Operations) == 0 || len(summary.Events) == 0 {
		t.Fatalf("summary %s: version %q, %d operations, %d events", version, summary.Version, len(summary.Operations), len(summary.Events))
	}
	return summary.nativeSchema
}

func TestContractHoldsOnEveryPinnedSchema(t *testing.T) {
	for _, version := range pinnedVersions() {
		if missing := nativeContract.missing(loadSchemaSummary(t, version), version); len(missing) > 0 {
			t.Errorf("%s lacks %v", version, missing)
		}
	}
}

// Removing any one operation or event the contract names from a pinned
// schema is reported, by name.
func TestContractReportsWhatASchemaLacks(t *testing.T) {
	for _, version := range pinnedVersions() {
		full := loadSchemaSummary(t, version)
		for _, o := range nativeContract.Operations {
			if !contractHolds(o.Pins, version) {
				continue
			}
			cut := nativeSchema{Operations: slices.DeleteFunc(slices.Clone(full.Operations), func(name string) bool { return name == o.name() }), Events: full.Events}
			if missing := nativeContract.missing(cut, version); !slices.Equal(missing, []string{o.name()}) {
				t.Fatalf("%s without %s: %v", version, o.name(), missing)
			}
		}
		for _, e := range nativeContract.Events {
			if !contractHolds(e.Pins, version) {
				continue
			}
			cut := nativeSchema{Operations: full.Operations, Events: slices.DeleteFunc(slices.Clone(full.Events), func(name string) bool { return name == e.Type })}
			if missing := nativeContract.missing(cut, version); !slices.Equal(missing, []string{"event " + e.Type}) {
				t.Fatalf("%s without %s: %v", version, e.Type, missing)
			}
		}
	}
}

// A pins list says the other pinned versions do not have the entry. One that
// they do have is a stale restriction.
func TestContractRestrictionsMatchTheSchemas(t *testing.T) {
	for _, version := range pinnedVersions() {
		schema := loadSchemaSummary(t, version)
		for _, o := range nativeContract.Operations {
			if !contractHolds(o.Pins, version) && slices.Contains(schema.Operations, o.name()) {
				t.Errorf("%s has %s, which the contract says it lacks", version, o.name())
			}
		}
		for _, e := range nativeContract.Events {
			if !contractHolds(e.Pins, version) && slices.Contains(schema.Events, e.Type) {
				t.Errorf("%s declares %s, which the contract says it lacks", version, e.Type)
			}
		}
	}
	for _, o := range nativeContract.Operations {
		for _, pin := range o.Pins {
			if _, ok := pinnedNative(pin); !ok {
				t.Errorf("%s names %s, which is not pinned", o.name(), pin)
			}
		}
	}
	for _, e := range nativeContract.Events {
		for _, pin := range e.Pins {
			if _, ok := pinnedNative(pin); !ok {
				t.Errorf("%s names %s, which is not pinned", e.Type, pin)
			}
		}
	}
}

func TestParseNativeSchemaReadsOperationsAndSubscribableEvents(t *testing.T) {
	schema, err := parseNativeSchema([]byte(`{"paths":{
		"/api/session/{sessionID}/message/{messageID}":{"get":{},"parameters":[]},
		"/api/session":{"get":{},"post":{}},
		"/api/event":{"get":{"parameters":[{"name":"types","schema":{"type":"array","items":{"anyOf":[{"enum":["session.status","plain"]},{"type":"string","enum":["session.status","form.created"]}]}}}]}}
	},"components":{"schemas":{"Other":{"enum":["not.subscribable"]}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := nativeSchema{
		Operations: []string{"GET /api/event", "GET /api/session", "GET /api/session/{}/message/{}", "POST /api/session"},
		Events:     []string{"form.created", "session.status"},
	}
	if !slices.Equal(schema.Operations, want.Operations) || !slices.Equal(schema.Events, want.Events) {
		t.Fatalf("got %+v", schema)
	}
	for _, bad := range []string{``, `[]`, `{"paths":{}}`, `<html>`} {
		if _, err := parseNativeSchema([]byte(bad)); err == nil {
			t.Errorf("%q was read as a schema", bad)
		}
	}
}

func TestContractedRequestMatchesWholeSegments(t *testing.T) {
	for endpoint, want := range map[string]bool{
		"GET /api/session":                           true,
		"GET /api/session/ses_1":                     true,
		"GET /api/session/active":                    true,
		"GET /api/session/ses_1/message/msg_1":       true,
		"POST /api/session/ses_1/permission/p/reply": true,
		"GET /api/session/":                          false,
		"GET /api/session/ses_1/message/msg_1/x":     false,
		"PUT /api/session/ses_1":                     false,
		"POST /api/session/ses_1/permission":         false,
		"GET /api/experimental/blob/b1":              false,
		"GET /openapi.json":                          true,
	} {
		method, path, _ := strings.Cut(endpoint, " ")
		if got := contractedRequest(method, path); got != want {
			t.Errorf("%s: %v, want %v", endpoint, got, want)
		}
	}
	var seen uncontractedRequests
	seen.note("GET", "/api/session/ses_1")
	seen.note("GET", "/api/unknown")
	seen.note("GET", "/api/unknown")
	if got := seen.list(); !slices.Equal(got, []string{"GET /api/unknown"}) {
		t.Fatalf("recorded %v", got)
	}
	var none *uncontractedRequests
	none.note("GET", "/api/unknown")
	if none.list() != nil {
		t.Fatal("a nil record listed something")
	}
}

// With EZ_NATIVE_SCHEMAS naming a directory of openapi-<version>.json files
// taken from the real pinned binaries (scripts/native-contract-test.py), each
// must read exactly as its recorded summary. EZ_NATIVE_SCHEMAS_WRITE=1
// rewrites the summaries instead.
func TestPinnedBinariesPublishTheRecordedSchema(t *testing.T) {
	dir := os.Getenv("EZ_NATIVE_SCHEMAS")
	if dir == "" {
		t.Skip("run scripts/test-stack contract")
	}
	for _, version := range pinnedVersions() {
		raw, err := os.ReadFile(filepath.Join(dir, "openapi-"+version+".json"))
		if err != nil {
			t.Fatal(err)
		}
		schema, err := parseNativeSchema(raw)
		if err != nil {
			t.Fatalf("%s: %v", version, err)
		}
		if pin, _ := pinnedNative(version); pin.mediaContracts {
			checkMediaContractDrift(t, raw)
		}
		name := filepath.Join("testdata", "native-schema-v"+version+".json")
		if os.Getenv("EZ_NATIVE_SCHEMAS_WRITE") == "1" {
			out, _ := json.MarshalIndent(struct {
				Version string `json:"version"`
				nativeSchema
			}{version, schema}, "", " ")
			if err := os.WriteFile(name, append(out, '\n'), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		recorded := loadSchemaSummary(t, version)
		if !slices.Equal(schema.Operations, recorded.Operations) || !slices.Equal(schema.Events, recorded.Events) {
			t.Errorf("%s: the binary's schema differs from %s", version, name)
		}
		if missing := nativeContract.missing(schema, version); len(missing) > 0 {
			t.Errorf("%s lacks %v", version, missing)
		}
	}
}
