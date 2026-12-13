// A session's context window usage (`GET /api/sessions/{key}/context-usage`),
// kept apart from the panel so the rules are tested without a DOM.

/** The Daemon feature token of the route. */
export const CONTEXT_USAGE_FEATURE = "session-context-usage-v1";

export interface ContextUsageTokens {
  input: number;
  cacheRead: number;
  cacheWrite: number;
}

export interface ContextUsageBucket {
  id: string;
  tokens: number;
  count: number;
}

/** What the Daemon answers: sizes and counts only, never prompt text. */
export interface ContextUsage {
  session: string;
  provider: string;
  compacted: boolean;
  compactionCount: number;
  estimatedTotal: number;
  window: {
    measured: number;
    limit: number;
    compactionTrigger?: number;
    reserve?: number;
    model?: { id: string; providerID: string; variant?: string };
  };
  cache: { last: ContextUsageTokens; session: ContextUsageTokens; misses: number };
  buckets: ContextUsageBucket[];
}

export const CONTEXT_USAGE_TERMS = {
  title: "컨텍스트 사용량",
  unavailable: "확인할 수 없음",
  noLimit: "한도 알 수 없음",
  loading: "불러오는 중…",
  trigger: "자동 압축 지점",
  compactions: "압축",
  parts: "구성",
  estimated: "추정",
} as const;

const BUCKET_LABELS: Record<string, string> = {
  chat: "대화",
  baseline: "기본 프롬프트",
  files: "파일",
  shell: "셸",
  agents: "에이전트",
  agents_global: "전역 지침",
  agents_local: "프로젝트 지침",
  media: "미디어",
  compaction: "압축 요약",
  notices: "알림",
  skills: "스킬",
  mcp: "MCP",
  codemode: "코드 모드",
  cm_catalog: "코드 모드 목록",
  reasoning: "추론",
};

export function bucketLabel(id: string): string {
  return BUCKET_LABELS[id] ?? id;
}

/** A share as a percentage: "<1%" rather than "0%" for a small non-zero part. */
export function percentLabel(ratio: number): string {
  if (!Number.isFinite(ratio) || ratio <= 0) return "0%";
  if (ratio < 0.01) return "<1%";
  return `${Math.round(ratio * 100)}%`;
}

export interface ContextBar {
  /** measured / limit, unclamped; absent when the limit is unknown (0). */
  ratio?: number;
  /** Where the automatic compaction starts, as a share of the limit. */
  trigger?: number;
  /** More measured than the limit allows. */
  over: boolean;
}

export function contextBar(usage: ContextUsage): ContextBar {
  const { measured, limit, compactionTrigger } = usage.window;
  if (!(limit > 0)) return { over: false };
  const trigger = compactionTrigger !== undefined && compactionTrigger > 0 && compactionTrigger <= limit ? compactionTrigger / limit : undefined;
  return { ratio: measured / limit, trigger, over: measured > limit };
}

export interface BucketShare extends ContextUsageBucket {
  label: string;
  /** Of all bucket tokens. */
  share: number;
}

/** The largest buckets with tokens, largest first. */
export function topBuckets(usage: ContextUsage, n = 4): BucketShare[] {
  const nonEmpty = usage.buckets.filter((b) => b.tokens > 0);
  const total = nonEmpty.reduce((sum, b) => sum + b.tokens, 0);
  return [...nonEmpty]
    .sort((a, b) => b.tokens - a.tokens || a.id.localeCompare(b.id))
    .slice(0, n)
    .map((b) => ({ ...b, label: bucketLabel(b.id), share: total > 0 ? b.tokens / total : 0 }));
}

/**
 * Whether to ask the Daemon. The capability is learnt from the first call,
 * so a Provider not yet known is asked once; a refusal (409) is remembered
 * per Provider process (`refused` holds `${id}:${epoch}`).
 */
export function shouldAskContextUsage(features: readonly string[], provider: { id: string; epoch: string } | undefined, refused: ReadonlySet<string>): boolean {
  return features.includes(CONTEXT_USAGE_FEATURE) && provider !== undefined && !refused.has(`${provider.id}:${provider.epoch}`);
}

/** Shown only where the Provider serves it: a true capability or an answer in hand. */
export function contextUsageVisible(capability: boolean | undefined, hasData: boolean): boolean {
  return capability === true || hasData;
}

/** A run ended: the session went from running to anything else. */
export function runEnded(previous: string | undefined, current: string | undefined, isRunning: (s?: string) => boolean): boolean {
  return isRunning(previous) && !isRunning(current);
}
