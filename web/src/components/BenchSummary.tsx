import { ChartColumn, ExternalLink, RefreshCw } from "lucide-react";
import { memo, useEffect, useState, type ReactElement } from "react";
import { api, ApiError } from "../lib/api";
import {
  benchGroup, benchOrigin, benchQuery, benchStates, matchingRows, newBenchLink,
  type BenchResponse, type BenchResult,
} from "../lib/bench";
import { formatLatencyMs, formatTokPerSec } from "../lib/performance";
import type { StreamView } from "../lib/stream-supervisor";
import type { Provider } from "../lib/types";
import { useAppStore } from "../store/app-store";
import { Modal } from "../ui/dialog";

const endpoint = "/api/integrations/bench/";
// The Gateway reads this setting once at start. A reconnect replaces the
// stream object. Never reuse a failed check or a result for a different model.
const disabledConnections = new WeakSet<StreamView>();
const warnings: Record<string, string> = {
  verifier_invalid: "검증 무효", compile_error: "제출 코드 컴파일 오류", build_failed: "빌드 실패 관측",
  nonzero_exit: "비정상 종료", input_required: "입력 필요", partial_metering: "일부 계측 누락",
  partial_harness: "실행 도구 계측 누락", small_sample: "표본 적음",
};
const versions = { match: "버전 일치", mismatch: "버전 불일치", unknown: "버전 미확인" };
const policies = { task_default: "과제 기본", multiplier: "배수", hard_cap: "상한" };
const linkClass = "inline-flex min-h-9 items-center gap-1 rounded-md px-2 text-[12px] font-medium text-accent hover:bg-accent/10";
const timeLabel = (value: number | string) => new Date(value).toLocaleString("ko-KR");
const percent = (rate: number | null) => rate == null ? "—" : `${+(100 * rate).toFixed(1)}%`;
const score = (row: BenchResult) => row.evaluated_trials > 0 && row.pass_rate != null ? percent(row.pass_rate) : "점수 없음";

function BenchCard({ row, origin }: { row: BenchResult; origin: string | null }) {
  const evaluated = row.evaluated_trials;
  const total = evaluated + row.infra_error_trials;
  const flags = row.warnings.filter((code) => Object.hasOwn(warnings, code));
  return (
    <article className="rounded-xl border border-border bg-bg p-3 text-[12px] leading-relaxed text-dim">
      <header className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0">
          <h3 className="text-[14px] font-semibold text-text">{row.benchmark_id} · {row.dataset_version ?? "데이터셋 미상"}</h3>
          <time dateTime={row.finished_at}>측정 {timeLabel(row.finished_at)}</time>
        </div>
        {origin && (
          <a data-bench-run={row.run_id} href={`${origin}/#/runs/${row.run_id}`} target="_blank" rel="noopener noreferrer" className={linkClass}>
            결과 상세 <ExternalLink size={12} />
          </a>
        )}
      </header>
      <div className="mt-2 flex flex-wrap items-baseline gap-x-3 gap-y-1 tabular-nums">
        <strong className="text-[19px] text-text">{score(row)}</strong>
        <span>통과 {row.passed_trials} / 평가 {evaluated}건</span>
        <span>인프라 오류 {row.infra_error_trials}건 제외</span>
      </div>
      {evaluated > 0 && row.wilson_low != null && row.wilson_high != null && (
        <p>Wilson 구간 {percent(row.wilson_low)} – {percent(row.wilson_high)}</p>
      )}
      <dl className="my-2 grid grid-cols-2 gap-2 rounded-lg bg-panel2/60 p-2.5 tabular-nums sm:grid-cols-4">
        {[
          ["첫 토큰", formatLatencyMs(row.avg_ttft_ms)],
          ["평균 생성 속도", row.avg_tokens_per_sec === 0 ? "0 tok/s" : formatTokPerSec(row.avg_tokens_per_sec)],
          ["평균 소요 시간", row.avg_duration_sec == null ? "—" : formatLatencyMs(row.avg_duration_sec * 1000)],
          ["해결당 토큰", row.tokens_per_solved?.toLocaleString("ko-KR") ?? "—"],
        ].map(([label, value]) => <div key={label}><dt>{label}</dt><dd className="font-semibold text-text">{value}</dd></div>)}
      </dl>
      <p>
        <span className={row.version_status === "match" ? "text-success" : "font-medium text-warning"}>{versions[row.version_status]}</span>
        {" · "}측정 당시 등록 {row.provider_version ?? "미상"} · 실행 {row.harness_versions.join(", ") || "미상"}
      </p>
      <p>과제 {row.task_count}개 × {row.repeats}회 · {row.pin_single_model ? "단일 모델 고정" : "모델 미고정"} · 시간 제한 {policies[row.timeout_policy]}</p>
      <p>계측 {row.complete_trials}/{evaluated} ({row.strict_metering ? "엄격" : "일반"}) · 프록시 {row.proxy_complete_trials}/{total} · 실행 도구 {row.harness_complete_trials}/{total}</p>
      {flags.length > 0 && <p className="mt-1 font-medium text-warning">{flags.map((code) => warnings[code]).join(" · ")}</p>}
    </article>
  );
}

/**
 * What the connected benchmarks say of a model. Nothing while there is no
 * connection, and nothing is asked while it is not `wanted`.
 */
export function useBench(provider: Provider, model: string, thinking: string, wanted = true) {
  const [retry, setRetry] = useState(0);
  const [config, setConfig] = useState<{ attempt: number; data: BenchResponse }>();
  const status = config?.data;
  const [answer, setAnswer] = useState<{ key: string; data: BenchResponse }>();
  const query = benchQuery(provider, model, thinking);
  const key = JSON.stringify([query, provider.version, provider.epoch, retry]);
  useEffect(() => {
    const { stream } = useAppStore.getState();
    if (!wanted || (!retry && disabledConnections.has(stream))) return;
    const controller = new AbortController();
    void api<BenchResponse>(endpoint + "status", { signal: controller.signal, timeoutMs: 3000 }).then((data) => {
      if (controller.signal.aborted) return;
      if (stream.status === "open" && data.state === "disabled" && !data.enabled) disabledConnections.add(stream);
      setConfig({ attempt: retry, data });
    }).catch((err) => {
      // A Gateway predating this integration does not provide status.
      if (controller.signal.aborted) return;
      if (err instanceof ApiError && [404, 405].includes(err.status)) {
        setConfig(undefined);
        return;
      }
      setConfig({ attempt: retry, data: { state: "offline", enabled: false, port: 0, api_version: 1, results: [], cached: false, queriedAt: null } });
    });
    return () => controller.abort();
  }, [retry, wanted]);

  useEffect(() => {
    if (!wanted || config?.attempt !== retry || !status?.enabled || !query) return;
    const controller = new AbortController();
    void api<BenchResponse>(endpoint + "results?" + query, { signal: controller.signal, timeoutMs: 3500 }).then((data) => {
      if (!controller.signal.aborted) setAnswer({ key, data });
    }).catch((err) => {
      if (!controller.signal.aborted) {
        const state = err instanceof ApiError && [404, 405].includes(err.status) ? "unsupported" : "offline";
        setAnswer({ key, data: { ...status, state } });
      }
    });
    return () => controller.abort();
  }, [key, query, status, config?.attempt, retry, wanted]);

  const data = answer?.key === key ? answer.data : status;
  if (!wanted || !data || data.state === "disabled") return null;
  const rows = matchingRows(query, data);
  const state = data.enabled && !query ? "invalid_selection" : data.state === "ok" && !rows.length ? "incompatible" : data.state;
  const origin = data.enabled && (state === "ok" || state === "empty") ? benchOrigin(window.location, data.port) : null;
  const summary = rows.length > 1 ? `${rows.length}개` : rows.length === 1 ? score(rows[0]) : benchStates[state];
  const again = () => setRetry((n) => n + 1);
  return {
    state, summary, rows, origin, data, again,
    /** On the way to the results: older ones are asked for again. */
    freshen: () => { if (data.queriedAt && Date.now() - data.queriedAt >= 30_000) again(); },
  };
}

type Bench = NonNullable<ReturnType<typeof useBench>>;

export function BenchDialog({ bench, provider, model, thinking, trigger, open, onOpenChange }: {
  bench: Bench;
  provider: Provider;
  model: string;
  thinking: string;
  trigger?: ReactElement;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { state, rows, origin, data, again } = bench;
  return (
    <Modal trigger={trigger} open={open} onOpenChange={onOpenChange} title="벤치마크 결과" className="max-w-xl">
      <div className="space-y-3 wrap-anywhere text-[12px] text-dim">
        <div>
          <p className="text-[14px] font-semibold text-text">{provider.name || provider.id} · {model}</p>
          <p>{provider.id} · 현재 등록 {provider.version || "미상"} · {thinking || "기본 강도"} · stock</p>
        </div>
        <div className="flex flex-wrap items-center justify-between gap-x-2">
          {origin && <a data-bench-new href={newBenchLink(origin, provider.id, model, thinking)} target="_blank" rel="noopener noreferrer" className={linkClass}>
            이 설정으로 벤치마크 <ExternalLink size={12} />
          </a>}
          <button type="button" className={linkClass + " cursor-pointer"} onClick={again}>
            <RefreshCw size={12} /> 다시 조회
          </button>
        </div>
        {data.queriedAt != null && <p>{data.cached ? "캐시 · " : ""}조회 {timeLabel(data.queriedAt)}</p>}
        {state !== "ok" && <p role="status" className="rounded-lg bg-panel2 p-3">{benchStates[state]}</p>}
        {rows.map((row) => <BenchCard key={benchGroup(row)} row={row} origin={origin} />)}
        {rows.length > 0 && <p>조건별 최신 결과입니다. — 표시는 측정값이 없는 항목입니다.</p>}
      </div>
    </Modal>
  );
}

/** For a session that is not there yet. An open one has this in the menu of its model (composer/ModelMenu.tsx). */
export const BenchSummary = memo(function BenchSummary({ provider, model, thinking = "" }: {
  provider: Provider;
  model: string;
  thinking?: string;
}) {
  const [open, setOpen] = useState(false);
  const bench = useBench(provider, model, thinking);
  if (!bench) return null;
  const { state, summary, freshen } = bench;
  const trigger = (
    <button type="button" data-bench-summary={state} aria-label="벤치마크 요약" aria-description={summary}
      title={`벤치마크 · ${summary}`}
      className="inline-flex h-8 max-w-full cursor-pointer items-center gap-1.5 rounded-md border border-accent/25 bg-accent/10 px-2 text-[12px] font-medium text-accent hover:bg-accent/15">
      <ChartColumn size={13} /> 벤치 · {summary}
    </button>
  );
  return (
    <BenchDialog bench={bench} provider={provider} model={model} thinking={thinking} trigger={trigger} open={open}
      onOpenChange={(next) => {
        if (next) freshen();
        setOpen(next);
      }}
    />
  );
});
