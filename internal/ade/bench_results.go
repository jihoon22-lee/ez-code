package ade

import (
	json "encoding/json/v2"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
)

var (
	benchDataset      = regexp.MustCompile(`^[\pL\pN][\pL\pN ._+-]{0,127}$`)
	benchRunID        = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	benchVersion      = regexp.MustCompile(`(?i)^(?:(?:opencode|pi|omp|oh-my-pi)[ -]+)?v?([0-9]+(?:\.[0-9]+){1,3}(?:[-+][0-9a-z.-]+(?:\+[0-9a-z.-]+)?)?)$`)
	benchWarnings     = []string{"verifier_invalid", "compile_error", "build_failed", "nonzero_exit", "input_required", "partial_metering", "partial_harness", "version_unknown", "version_mismatch", "small_sample"}
	benchTerminations = []string{"completed", "agent_timeout", "nonzero_exit", "cancelled", "runtime_error", "configuration_error", "unknown"}
)

func normalizeBenchVersion(v string) string {
	m := benchVersion.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil || len(m[1]) > 96 {
		return ""
	}
	return m[1]
}

// An observed difference wins over missing evidence. Never infer a match from
// the upstream's earlier view of the registration alone.
func benchVersionStatus(reported string, versions []string) string {
	known := ""
	for _, v := range versions {
		base, _, _ := strings.Cut(v, "-")
		base, _, _ = strings.Cut(base, "+")
		if strings.Trim(base, "0.") == "" {
			if reported != "mismatch" {
				reported = "unknown"
			}
		} else if known != "" && known != v {
			return "mismatch"
		} else {
			known = v
		}
	}
	return reported
}

func benchCount(v any) bool {
	n, ok := v.(float64)
	return ok && n >= 0 && n <= 1<<31-1 && math.Trunc(n) == n
}

// A benchmark can have multiple datasets and registered (or observed)
// versions. Missing dataset and version values are distinct from named ones.
type benchGroup struct {
	benchmark, dataset, provider, harness string
}

func resultGroup(row obj) benchGroup {
	dataset, _ := row["dataset_version"].(string)
	provider, _ := row["provider_version"].(string)
	group := benchGroup{benchmark: row["benchmark_id"].(string), dataset: dataset, provider: provider}
	if provider == "" {
		group.harness = strings.Join(row["harness_versions"].([]string), ",")
	}
	return group
}

func projectBenchResults(data []byte, key benchKey) ([]obj, string) {
	var envelope struct {
		Version int   `json:"api_version"`
		Rows    []obj `json:"results"`
	}
	rows := []obj{}
	if json.Unmarshal(data, &envelope) != nil || envelope.Rows == nil {
		return rows, "incompatible"
	}
	if envelope.Version != 1 {
		return rows, "unsupported"
	}
	seen := map[benchGroup]int{}
	for _, row := range envelope.Rows {
		result, ok := projectBenchRow(row, key)
		if !ok {
			continue
		}
		group := resultGroup(result)
		if index, duplicate := seen[group]; duplicate {
			// Don't choose silently between ambiguous latest runs.
			rows[index] = nil
			continue
		}
		seen[group] = len(rows)
		rows = append(rows, result)
	}
	rows = slices.DeleteFunc(rows, func(row obj) bool { return row == nil })
	if len(rows) > 0 {
		return rows, "ok"
	}
	if len(envelope.Rows) > 0 {
		return rows, "incompatible"
	}
	return rows, "empty"
}

// Construct a fresh object. Never pass upstream text, unknown keys, nested
// objects or raw diagnostics through to a paired browser.
func projectBenchRow(row obj, key benchKey) (obj, bool) {
	thinking, present := row["thinking"]
	if !present || (key.thinking == "" && thinking != nil) || (key.thinking != "" && thinking != key.thinking) ||
		row["provider_id"] != key.provider || row["model"] != key.model || row["harness"] != key.harness || row["profile"] != "stock" {
		return nil, false
	}
	id, _ := row["benchmark_id"].(string)
	run, _ := row["run_id"].(string)
	finished, _ := row["finished_at"].(string)
	if _, err := time.Parse(time.RFC3339Nano, finished); err != nil || !benchRunID.MatchString(run) || !benchID.MatchString(id) || key.benchmark != "" && id != key.benchmark {
		return nil, false
	}
	policy, _ := row["timeout_policy"].(string)
	if !slices.Contains([]string{"task_default", "multiplier", "hard_cap"}, policy) {
		return nil, false
	}
	dataset, ok := row["dataset_version"]
	if !ok {
		return nil, false
	}
	if dataset != nil {
		v, ok := dataset.(string)
		if !ok || !benchDataset.MatchString(v) || strings.Contains(v, "..") {
			return nil, false
		}
	}
	out := obj{"provider_id": key.provider, "harness": key.harness, "model": key.model, "thinking": thinking, "profile": "stock",
		"benchmark_id": id, "run_id": run, "finished_at": finished, "timeout_policy": policy, "dataset_version": dataset}
	for _, name := range []string{"pin_single_model", "strict_metering"} {
		value, ok := row[name].(bool)
		if !ok {
			return nil, false
		}
		out[name] = value
	}
	for _, name := range []string{"task_count", "repeats", "passed_trials", "evaluated_trials", "infra_error_trials", "complete_trials", "proxy_complete_trials", "harness_complete_trials"} {
		if !benchCount(row[name]) {
			return nil, false
		}
		out[name] = row[name]
	}
	evaluated := out["evaluated_trials"].(float64)
	total := evaluated + out["infra_error_trials"].(float64)
	if out["passed_trials"].(float64) > evaluated || out["complete_trials"].(float64) > evaluated ||
		out["proxy_complete_trials"].(float64) > total || out["harness_complete_trials"].(float64) > total {
		return nil, false
	}
	for _, name := range []string{"pass_rate", "wilson_low", "wilson_high", "avg_ttft_ms", "avg_tokens_per_sec", "tokens_per_solved", "avg_duration_sec", "tool_error_rate", "edit_error_rate"} {
		value, present := row[name]
		n, ok := value.(float64)
		ratio := strings.HasSuffix(name, "_rate") || strings.HasPrefix(name, "wilson_")
		if !present || value != nil && (!ok || n < 0 || ratio && n > 1) {
			return nil, false
		}
		if evaluated == 0 && (name == "pass_rate" || strings.HasPrefix(name, "wilson_")) {
			value = nil
		}
		out[name] = value
	}
	counts, ok := row["termination_counts"].(obj)
	if !ok {
		return nil, false
	}
	safeCounts := obj{}
	for _, name := range benchTerminations {
		if v, ok := counts[name]; ok {
			if !benchCount(v) {
				return nil, false
			}
			safeCounts[name] = v
		}
	}
	out["termination_counts"] = safeCounts
	return projectBenchVersions(row, out, key.version)
}

func projectBenchVersions(row, out obj, registered string) (obj, bool) {
	reported, _ := row["version_status"].(string)
	harness, hOK := row["harness_versions"].([]any)
	warnings, wOK := row["warnings"].([]any)
	provider, pOK := row["provider_version"]
	if !pOK || !hOK || !wOK || !slices.Contains([]string{"match", "mismatch", "unknown"}, reported) {
		return nil, false
	}
	version := ""
	if provider != nil {
		raw, _ := provider.(string)
		version = normalizeBenchVersion(raw)
		if version == "" {
			return nil, false
		}
		provider = version
	}
	versions := []string{}
	for _, v := range harness {
		raw, _ := v.(string)
		normalized := normalizeBenchVersion(raw)
		if normalized == "" {
			return nil, false
		}
		versions = append(versions, normalized)
	}
	slices.Sort(versions)
	versions = slices.Compact(versions)
	evidence := []string{normalizeBenchVersion(registered), version}
	if len(versions) == 0 {
		evidence = append(evidence, "")
	}
	status := benchVersionStatus(reported, append(evidence, versions...))
	safe := []string{}
	for _, v := range warnings {
		code, _ := v.(string)
		if slices.Contains(benchWarnings, code) && !strings.HasPrefix(code, "version_") && !slices.Contains(safe, code) {
			safe = append(safe, code)
		}
	}
	if status != "match" {
		safe = append(safe, "version_"+status)
	}
	out["provider_version"], out["harness_versions"], out["version_status"], out["warnings"] = provider, versions, status, safe
	return out, true
}
