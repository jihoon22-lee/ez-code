package ade

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

var benchFixtureQuery = benchQuery{provider: "lab-pi", harness: "pi", model: "lab/테스트 모델/A +#", thinking: "high"}

func benchFixture(t *testing.T) obj {
	t.Helper()
	data, err := os.ReadFile("testdata/bench-latest-v1.json")
	var envelope struct{ Results []obj }
	if err != nil || json.Unmarshal(data, &envelope) != nil {
		t.Fatal("invalid fixture")
	}
	return envelope.Results[0]
}

func benchPayload(rows ...obj) []byte {
	data, err := json.Marshal(obj{"api_version": 1, "results": rows})
	if err != nil {
		panic(err)
	}
	return data
}

func TestBenchResultProjectionAndGrouping(t *testing.T) {
	base := benchFixture(t)
	base["new_field"] = "private"
	base["warnings"] = []string{"private", "build_failed", "compile_error", "verifier_invalid"}
	base["termination_counts"] = obj{"completed": 3, "private": 42}
	second, third, other := maps.Clone(base), maps.Clone(base), maps.Clone(base)
	second["dataset_version"], second["run_id"] = "2.0", "run-next"
	third["benchmark_id"], third["run_id"] = "aider-polyglot", "run-another"
	other["provider_version"] = "v2.0.0"
	key := benchKey{benchFixtureQuery, "Pi v1.10.0"}
	rows, state := projectBenchResults(benchPayload(base, second, third, other), key)
	if state != "ok" || len(rows) != 4 || strings.Contains(string(benchPayload(rows...)), "private") {
		t.Fatal("leaked unknown metadata or lost a result")
	}
	if rows[0]["version_status"] != "unknown" || rows[3]["version_status"] != "mismatch" ||
		!slices.Equal(rows[3]["warnings"].([]string), []string{"build_failed", "compile_error", "verifier_invalid", "version_mismatch"}) {
		t.Fatal("warnings or version precedence")
	}
	rows, state = projectBenchResults(benchPayload(base, base, second), key)
	if state != "ok" || len(rows) != 1 || rows[0]["dataset_version"] != "2.0" {
		t.Fatal("ambiguous benchmark")
	}
	base["provider_version"], second["provider_version"] = nil, nil
	base["dataset_version"], second["dataset_version"] = nil, nil
	second["harness_versions"] = []string{"1.1", "v1.0"}
	rows, state = projectBenchResults(benchPayload(base, second), key)
	if state != "ok" || len(rows) != 2 || rows[1]["version_status"] != "mismatch" {
		t.Fatal("observed versions")
	}
	second["harness_versions"] = []string{"v0.0.0"}
	if _, state = projectBenchResults(benchPayload(base, second), key); state != "incompatible" {
		t.Fatal("duplicate version after normalization")
	}
}

func TestBenchInvalidAndDefaultResults(t *testing.T) {
	row := benchFixture(t)
	for name, value := range (obj{"thinking": nil, "provider_version": "1.10.0", "harness_versions": []string{"v1.10.0"}, "version_status": "match", "passed_trials": 0, "evaluated_trials": 0, "complete_trials": 0, "infra_error_trials": 1, "proxy_complete_trials": 1, "harness_complete_trials": 1, "avg_ttft_ms": nil, "termination_counts": obj{"unknown": 1}, "warnings": []string{"build_failed", "verifier_invalid", "small_sample"}}) {
		row[name] = value
	}
	q := benchFixtureQuery
	q.thinking = ""
	key := benchKey{q, "pi v1.10.0"}
	rows, state := projectBenchResults(benchPayload(row), key)
	if state != "ok" || len(rows) != 1 || rows[0]["version_status"] != "match" {
		t.Fatal("valid zero-evaluation result dropped")
	}
	for _, name := range []string{"pass_rate", "wilson_low", "wilson_high", "avg_ttft_ms", "thinking"} {
		if v, ok := rows[0][name]; !ok || v != nil {
			t.Error(name)
		}
	}
	for _, version := range []string{"0.0.0", ""} {
		key.version = version
		rows, _ = projectBenchResults(benchPayload(row), key)
		if rows[0]["version_status"] != "unknown" {
			t.Error(version)
		}
	}
	row["harness_versions"] = []string{}
	rows, _ = projectBenchResults(benchPayload(row), benchKey{q, "1.10.0"})
	if rows[0]["version_status"] != "unknown" {
		t.Error("missing evidence")
	}
}

func TestBenchRejectsInexactOrMalformedResults(t *testing.T) {
	q := benchFixtureQuery
	q.benchmark = "ez-sanity"
	key := benchKey{q, "1.10.0"}
	base := benchFixture(t)
	for name := range base {
		row := maps.Clone(base)
		delete(row, name)
		if rows, _ := projectBenchResults(benchPayload(row), key); len(rows) != 0 {
			t.Errorf("accepted missing %s", name)
		}
	}
	bad := obj{"provider_id": nil, "harness": "omp", "model": "other", "thinking": nil, "profile": "custom", "benchmark_id": "another", "dataset_version": "https://example.invalid/x", "pass_rate": 1.1, "tool_error_rate": -1, "evaluated_trials": 1, "warnings": "raw", "timeout_policy": "custom", "strict_metering": nil, "run_id": "a/b", "finished_at": "yesterday", "termination_counts": obj{"unknown": -1}}
	for name, value := range bad {
		row := maps.Clone(base)
		row[name] = value
		if rows, _ := projectBenchResults(benchPayload(row), key); len(rows) != 0 {
			t.Errorf("accepted %s", name)
		}
	}
	for _, body := range []string{`{}`, `{"api_version":1,"results":null}`, `{"api_version":1,"results":[],"results":[]}`, `{"api_version":1,"results":[]}{}`} {
		if _, state := projectBenchResults([]byte(body), key); state != "incompatible" {
			t.Fatal("invalid envelope")
		}
	}
}
