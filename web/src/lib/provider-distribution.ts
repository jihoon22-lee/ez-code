import type { Provider, ProviderCompatibility, ProviderFeatureStatus } from "./types";

export interface DistributionNotice {
  tone: "ok" | "info" | "warn";
  /** One short status badge label for the Provider's card. */
  label: string;
  /** Compact feature count summary (e.g. "기능 9/10 · 1개 제한") when compatibility report is present. */
  summary?: string;
  /** What it means for the user, and what they can do. */
  detail: string;
}

export interface CompatibilityRange {
  minSupported: string;
  latestVerified: string;
  maxMajorExclusive: number;
}

export interface CompatibilityAnchor {
  version: string;
  role: string;
  verifiedInCI: boolean;
  note?: string;
}

export interface CompatibilityFeatureSpec {
  id: string;
  label: string;
  category: string;
  sinceVersion?: string;
  detection: string;
  required?: boolean;
  requiresContract?: string;
  description?: string;
}

export interface CompatibilityVersionChange {
  version: string;
  summary: string;
  added?: string[];
  changed?: string[];
  limits?: string[];
}

export interface CompatibilityProviderSpec {
  protocol: string;
  name: string;
  continuous: boolean;
  requireHashForAnchor?: boolean;
  range?: CompatibilityRange;
  securityBoundaryPolicy?: string;
  anchors: CompatibilityAnchor[];
  features: CompatibilityFeatureSpec[];
  timeline: CompatibilityVersionChange[];
}

export interface CompatibilityManifest {
  schemaVersion: number;
  note?: string;
  providers: CompatibilityProviderSpec[];
}

const SHOWN = 3;

const TIER_LABELS: Record<string, string> = {
  verified_anchor: "공식 검증됨",
  verified_range: "지원됨 · 검증 구간",
  compatible_newer: "호환 확인 · 최신",
  outside_range: "지원 범위 밖",
  dynamic: "동적 확인",
};

const STATE_LABELS: Record<string, string> = {
  enabled: "활성",
  unsupported: "미지원",
  opt_in_required: "신뢰 필요",
  probe_failed: "확인 실패",
  disabled: "꺼짐",
};

const SOURCE_LABELS: Record<string, string> = {
  official_hash: "공식 해시",
  openapi: "OpenAPI 계약",
  rpc_probe: "RPC 프로브",
  acp_probe: "ACP 프로브",
  catalog: "카탈로그",
  version_metadata: "버전 메타데이터",
  user_trust: "사용자 신뢰",
  policy: "정책",
};

const CATEGORY_LABELS: Record<string, string> = {
  core: "핵심",
  session: "세션",
  media: "미디어·자동화",
  observability: "관측·사용량",
  security: "보안 경계",
};

const ANCHOR_ROLE_LABELS: Record<string, string> = {
  floor: "최소 기준",
  milestone: "주요 분기",
  latest: "최신 검증",
};

/** A version with the particle its last digit takes when read aloud: "2.4.3과", "2.2.5와". */
export function versionWith(version: string): string {
  return version + ("2459".includes(version.slice(-1)) ? "와" : "과");
}

function listed(missing: string[]): string {
  const names = missing.slice(0, SHOWN).map((name) => name.replace(/^event /, "이벤트 "));
  const rest = missing.length - names.length;
  return names.join(", ") + (rest > 0 ? ` 외 ${rest}개` : "");
}

/** Parses major.minor.patch from a version string (ignoring leading v or suffixes). */
export function parseSemverParts(raw?: string): [number, number, number] | null {
  if (!raw) return null;
  const m = /^v?(\d+)\.(\d+)\.(\d+)/.exec(raw.trim());
  if (!m) return null;
  return [Number(m[1]), Number(m[2]), Number(m[3])];
}

/** Compares two semver strings (-1, 0, 1). Returns null when either cannot be parsed. */
export function compareSemver(a?: string, b?: string): number | null {
  const pa = parseSemverParts(a);
  const pb = parseSemverParts(b);
  if (!pa || !pb) return null;
  for (let i = 0; i < 3; i++) {
    if (pa[i] !== pb[i]) return pa[i] > pb[i] ? 1 : -1;
  }
  return 0;
}

export function compatTierLabel(tier: string): string {
  return TIER_LABELS[tier] ?? tier;
}

export function compatStateLabel(state: string): string {
  return STATE_LABELS[state] ?? state;
}

export function compatSourceLabel(source: string): string {
  return SOURCE_LABELS[source] ?? source;
}

export function compatCategoryLabel(category: string): string {
  return CATEGORY_LABELS[category] ?? category;
}

export function anchorRoleLabel(role: string): string {
  return ANCHOR_ROLE_LABELS[role] ?? role;
}

/** Compact feature count summary for cards and diagnostics rows. */
export function formatFeatureSummary(c?: ProviderCompatibility | null): string {
  if (!c || !c.totalCount) return "";
  const base = `기능 ${c.enabledCount}/${c.totalCount}`;
  return c.limitedCount > 0 ? `${base} · ${c.limitedCount}개 제한` : base;
}

/** Formats a continuous support range such as ">= 2.2.5, < 3.0.0". */
export function formatSupportRange(
  range?: { minSupported?: string; maxMajorExclusive?: number; latestVerified?: string } | null,
): string {
  if (!range?.minSupported || !range?.maxMajorExclusive) return "";
  return `>= ${range.minSupported}, < ${range.maxMajorExclusive}.0.0`;
}

/** Human-readable explanation of the Provider's security boundary trust state. */
export function securityTrustSummary(c: ProviderCompatibility): { tone: "ok" | "info" | "warn"; text: string } {
  if (c.securityTrustMode === "official_hash") {
    return { tone: "ok", text: "공식 배포 파일로 보안 경계가 자동 신뢰됩니다." };
  }
  if (c.securityTrustMode === "user_trust") {
    return { tone: "info", text: "사용자 옵트인으로 신뢰 중입니다. 같은 지원 메이저 내 업데이트에서 유지됩니다." };
  }
  if (c.trustRevoked) {
    return {
      tone: "warn",
      text: c.trustRevokedReason || "메이저 버전 변경 또는 권한 계약 불일치로 보안 경계 신뢰가 자동 해제되었습니다.",
    };
  }
  return {
    tone: "info",
    text: "배포 파일의 공식 해시가 확인되지 않아 읽기 전용 리뷰는 꺼져 있습니다. 경계 플러그인 동작은 작업 경로별로 확인할 수 있습니다.",
  };
}

function isUnexpectedLimit(c: ProviderCompatibility, f: ProviderFeatureStatus): boolean {
  if (f.category === "security" || f.state === "enabled" || f.state === "disabled") return false;
  if (f.state === "probe_failed") return true;
  if (f.state === "unsupported") {
    if (!f.sinceVersion) return true;
    const cmp = compareSemver(c.parsedVersion || c.version, f.sinceVersion);
    return cmp !== null && cmp >= 0;
  }
  return false;
}

function hasUnexpectedFeatureLimits(c: ProviderCompatibility): boolean {
  if (!c.coreOk || Boolean(c.schemaProblem)) return true;
  return (c.features ?? []).some((f) => isUnexpectedLimit(c, f));
}

function compatibilityNotice(c: ProviderCompatibility): DistributionNotice {
  const summary = formatFeatureSummary(c);
  const rangeText = formatSupportRange(c);
  const limited = (c.features ?? []).filter((f) => f.state !== "enabled" && f.state !== "disabled");

  if (c.tier === "outside_range") {
    const parts = [
      rangeText ? `지원 범위(${rangeText}) 밖의 버전입니다.` : "지원 범위 밖의 버전입니다.",
      c.schemaProblem || (limited.length > 0 ? `제한된 기능 ${limited.length}개: ${limited.slice(0, SHOWN).map((f) => f.label).join(", ")}${limited.length > SHOWN ? ` 외 ${limited.length - SHOWN}개` : ""}.` : "보수 모드로 동작합니다."),
    ];
    return { tone: "warn", label: "지원 범위 밖", summary, detail: parts.join(" ") };
  }

  if (hasUnexpectedFeatureLimits(c)) {
    const broken = (c.features ?? []).filter((f) => isUnexpectedLimit(c, f));
    const detail = c.schemaProblem
      ? `${c.schemaProblem} 확인하지 못한 기능은 꺼 둡니다.`
      : broken.length > 0
        ? `이 버전에서 기대한 기능 ${broken.length}개를 확인하지 못해 제한했습니다: ${broken.slice(0, SHOWN).map((f) => f.label).join(", ")}${broken.length > SHOWN ? ` 외 ${broken.length - SHOWN}개` : ""}.`
        : "일부 기능을 확인하지 못해 제한 상태로 동작합니다.";
    return { tone: "warn", label: "일부 기능 제한", summary, detail };
  }

  if (c.tier === "verified_anchor") {
    const detail = c.officialHash
      ? `공식 검증된 ${c.parsedVersion || c.version} 배포 파일입니다.${c.limitedCount > 0 ? ` 새 버전에서 추가된 기능 ${c.limitedCount}개는 상위 버전에서 사용할 수 있습니다.` : ""}`
      : `CI에서 직접 검증된 기준 버전(${c.parsedVersion || c.version})입니다.`;
    return { tone: "ok", label: "공식 검증됨", summary, detail };
  }

  if (c.tier === "compatible_newer") {
    const latest = c.latestVerified ? `최신 검증 버전(${c.latestVerified})보다 높은 ` : "";
    const detail = `${latest}같은 메이저 버전이며 확인된 기능을 자동으로 켰습니다.${c.trustRevoked ? ` ${c.trustRevokedReason ?? ""}` : ""}`.trim();
    return { tone: "info", label: "호환 확인 · 최신", summary, detail };
  }

  if (c.tier === "verified_range") {
    const rangeNote = rangeText ? `지원 구간(${rangeText}) 안의 버전이며 ` : "";
    const detail = `${rangeNote}실제 계약·프로브로 확인된 기능을 자동으로 켰습니다.${c.trustRevoked ? ` ${c.trustRevokedReason ?? ""}` : ""}`.trim();
    return { tone: "info", label: "지원됨 · 검증 구간", summary, detail };
  }

  return {
    tone: "info",
    label: compatTierLabel(c.tier),
    summary,
    detail: "실행 시점에 CLI가 광고한 기능을 기준으로 동작합니다.",
  };
}

/**
 * What a Provider's card says about its version support and binary verification.
 * Prefers the v0.13.0 unified `compatibility` report and falls back cleanly to
 * legacy `distribution` data from older Daemons.
 */
export function distributionNotice(
  p: Pick<Provider, "version" | "lifecycle" | "distribution" | "compatibility">,
): DistributionNotice | null {
  if (p.compatibility) {
    return compatibilityNotice(p.compatibility);
  }
  const d = p.distribution;
  if (!d) return null;
  if (d.verified) {
    return { tone: "ok", label: `공식 ${p.version}`, detail: "확인한 버전의 공식 배포 파일입니다." };
  }
  const pins = d.pins.join(", ");
  const running = p.lifecycle === "running";
  if (d.treatAs && running && d.applied === d.treatAs) {
    return {
      tone: "info",
      label: `${versionWith(d.applied)} 같게 취급`,
      detail: `공식 배포 파일이 아니지만 API가 ${d.applied}에서 쓰는 것을 모두 갖추고 있어 대화 압축과 백그라운드 전환을 켰습니다. 읽기 전용 리뷰는 공식 파일에서만 켜집니다.`,
    };
  }
  if (d.treatAs && (!running || d.compared !== d.treatAs)) {
    return {
      tone: "info",
      label: `${versionWith(d.treatAs)} 같게 취급 예정`,
      detail: "Provider를 다시 시작하면 API를 비교해 적용합니다.",
    };
  }
  if (d.problem) {
    return { tone: "warn", label: "API 비교 실패", detail: `${d.problem} 확인한 버전의 기능은 꺼 둡니다.` };
  }
  const missing = d.missing ?? [];
  if (d.treatAs) {
    return {
      tone: "warn",
      label: `${versionWith(d.treatAs)} 달라 취급하지 않음`,
      detail: `이 Provider의 API에 ${d.treatAs}에서 쓰는 것 ${missing.length}개가 없습니다: ${listed(missing)}.`,
    };
  }
  const what = d.pinned ? "공식 배포 파일이 아닙니다" : `확인하지 않은 버전입니다(확인한 버전: ${pins})`;
  if (!d.compared) {
    return { tone: "info", label: d.pinned ? "공식 파일 아님" : "확인하지 않은 버전", detail: `${what}. 대화 압축, 백그라운드 전환, 읽기 전용 리뷰는 꺼 둡니다.` };
  }
  if (missing.length > 0) {
    return {
      tone: "warn",
      label: d.pinned ? "공식 파일 아님" : "확인하지 않은 버전",
      detail: `${what}. ${d.compared}에서 쓰는 것 ${missing.length}개가 이 Provider의 API에 없습니다: ${listed(missing)}.`,
    };
  }
  return {
    tone: "info",
    label: d.pinned ? "공식 파일 아님" : "확인하지 않은 버전",
    detail: `${what}. API는 ${d.compared}에서 쓰는 것을 모두 갖추고 있습니다. 설정에서 '${versionWith(d.compared)} 같게 취급'을 고르면 대화 압축과 백그라운드 전환을 켤 수 있습니다.`,
  };
}

/** Whether a Provider needs the explicit security-boundary opt-in switch in ProviderForm. */
export function needsSecurityTrustOptIn(
  protocol: string,
  target: Pick<Provider, "distribution" | "compatibility"> | null,
): boolean {
  if (protocol !== "v2") return false;
  if (target?.compatibility?.securityTrustMode === "official_hash") return false;
  if (target?.distribution?.verified) return false;
  return true;
}

/** Tone CSS classes for compatibility badges shared across Provider cards, Diagnostics, and Modal. */
export function noticeToneClass(tone: DistributionNotice["tone"]): string {
  if (tone === "ok") return "text-success bg-success/12 border-success/35";
  if (tone === "warn") return "text-warning bg-warning/12 border-warning/35";
  return "text-accent bg-accent/10 border-accent/30";
}
