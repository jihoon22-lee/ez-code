import type { Provider } from "./types";

export interface BenchResult {
  run_id: string;
  finished_at: string;
  provider_id: string;
  harness: string;
  model: string;
  thinking: string | null;
  profile: string;
  benchmark_id: string;
  dataset_version: string | null;
  provider_version: string | null;
  harness_versions: string[];
  version_status: "match" | "mismatch" | "unknown";
  task_count: number;
  repeats: number;
  pin_single_model: boolean;
  timeout_policy: "task_default" | "multiplier" | "hard_cap";
  strict_metering: boolean;
  passed_trials: number;
  evaluated_trials: number;
  infra_error_trials: number;
  pass_rate: number | null;
  wilson_low: number | null;
  wilson_high: number | null;
  avg_ttft_ms: number | null;
  avg_tokens_per_sec: number | null;
  tokens_per_solved: number | null;
  avg_duration_sec: number | null;
  tool_error_rate: number | null;
  edit_error_rate: number | null;
  complete_trials: number;
  proxy_complete_trials: number;
  harness_complete_trials: number;
  termination_counts: Record<string, number>;
  warnings: string[];
}

export const benchStates = {
  configured: "조회 중",
  ok: "결과 있음",
  empty: "결과 없음",
  offline: "연결 실패",
  disabled: "연결 꺼짐",
  invalid_config: "설정 오류",
  unsupported: "미지원",
  incompatible: "결과 형식 불일치",
  catalog_unavailable: "목록 조회 실패",
  invalid_selection: "선택 확인 필요",
};

export interface BenchResponse {
  state: keyof typeof benchStates;
  enabled: boolean;
  port: number;
  cached: boolean;
  queriedAt: number | null;
  api_version: number;
  results: BenchResult[];
}

/** A completed v2 response may report the native default as a sentinel.
 * Only a listed variant is an explicit choice with that name. */
export function sessionBenchThinking(provider: Provider, model: string, variant = "") {
  return provider.protocol === "v2" && variant === "default" && !provider.variants?.[model]?.includes(variant) ? "" : variant;
}

export function benchQuery(provider: Provider, model: string, thinking: string): string {
  const harness = provider.protocol === "v2" ? "opencode" : provider.protocol === "pi-rpc" ? "pi" : provider.protocol === "omp-acp" ? "omp" : "";
  const unique = (items: string[], id: string) => items.indexOf(id) >= 0 && items.indexOf(id) === items.lastIndexOf(id);
  if (!harness || !model || !unique(provider.models, model) || (thinking && !unique(provider.variants?.[model] ?? [], thinking))) return "";
  const params = new URLSearchParams({ provider_id: provider.id, harness, model, profile: "stock" });
  if (thinking) params.set("thinking", thinking);
  return params.toString();
}

export function benchGroup(row: BenchResult): string {
  return JSON.stringify([row.benchmark_id, row.dataset_version, row.provider_version ?? [...new Set(row.harness_versions)].sort()]);
}

export function matchingRows(query: string, response: BenchResponse): BenchResult[] {
  if (!query || response.state !== "ok" || response.api_version !== 1 || !Array.isArray(response.results)) return [];
  const params = new URLSearchParams(query);
  const rows = response.results.filter((row) => row && row.provider_id === params.get("provider_id") &&
    row.harness === params.get("harness") && row.model === params.get("model") && row.thinking === params.get("thinking") &&
    row.profile === "stock" && /^[A-Za-z0-9_-]+$/.test(row.run_id) && Array.isArray(row.harness_versions) && Array.isArray(row.warnings));
  const seen = new Set<string>();
  const duplicates = new Set<string>();
  for (const row of rows) {
    const group = benchGroup(row);
    if (seen.has(group)) duplicates.add(group);
    seen.add(group);
  }
  return rows.filter((row) => !duplicates.has(benchGroup(row)));
}

// Browser navigation only. Use the other loopback name so a host-only cookie
// issued by this Gateway isn't carried to another port on the same hostname.
export function benchOrigin(location: Pick<Location, "protocol" | "hostname">, port: number): string | null {
  if (!Number.isInteger(port) || port < 1 || port > 65535) return null;
  const { protocol, hostname } = location;
  if (protocol === "http:" && (hostname === "localhost" || hostname === "127.0.0.1")) {
    return `http://${hostname === "localhost" ? "127.0.0.1" : "localhost"}:${port}`;
  }
  if (protocol === "https:" && /^[a-z0-9-]+\.[a-z0-9-]+\.ts\.net$/.test(hostname)) return `http://${hostname}:${port}`;
  return null;
}

export function newBenchLink(origin: string, provider: string, model: string, thinking: string) {
  const params = new URLSearchParams({ target: "ezcode:" + provider, model });
  if (thinking) params.set("thinking", thinking);
  return `${origin}/#/new?${params}`;
}
