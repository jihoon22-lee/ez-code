import { describe, expect, it } from "vitest";
import {
  anchorRoleLabel,
  compareSemver,
  compatCategoryLabel,
  compatSourceLabel,
  compatStateLabel,
  compatTierLabel,
  distributionNotice,
  formatFeatureSummary,
  formatSupportRange,
  needsSecurityTrustOptIn,
  noticeToneClass,
  parseSemverParts,
  securityTrustSummary,
  versionWith,
} from "./provider-distribution";
import type { Provider, ProviderCompatibility, ProviderDistribution, ProviderFeatureStatus } from "./types";

const pins = ["2.2.5", "2.4.3", "2.5.1"];
function legacyProvider(version: string, d: Partial<ProviderDistribution> | null, lifecycle: Provider["lifecycle"] = "running") {
  return {
    version,
    lifecycle,
    distribution: d ? { verified: false, pinned: false, pins, treatAs: "", applied: "", ...d } : undefined,
    compatibility: undefined,
  };
}

function makeCompat(overrides: Partial<ProviderCompatibility> = {}): ProviderCompatibility {
  const features: ProviderFeatureStatus[] = overrides.features ?? [
    { id: "core", label: "핵심 API", category: "core", state: "enabled", source: "official_hash", sinceVersion: "2.2.5", required: true },
    { id: "compaction", label: "대화 압축", category: "session", state: "enabled", source: "official_hash", sinceVersion: "2.2.5" },
    { id: "readOnlyGitReview", label: "읽기 전용 Git 리뷰", category: "security", state: "enabled", source: "official_hash", sinceVersion: "2.2.5" },
  ];
  return {
    protocol: "v2",
    version: "2.6.7",
    parsedVersion: "2.6.7",
    major: 2,
    tier: "verified_anchor",
    continuous: true,
    inSupportedRange: true,
    anchor: true,
    officialHash: true,
    minSupported: "2.2.5",
    latestVerified: "2.6.7",
    maxMajorExclusive: 3,
    anchors: ["2.2.5", "2.4.3", "2.5.1", "2.6.3", "2.6.7"],
    coreOk: true,
    partial: false,
    securityTrusted: true,
    securityTrustMode: "official_hash",
    enabledCount: features.filter((f) => f.state === "enabled").length,
    totalCount: features.length,
    limitedCount: features.filter((f) => f.state !== "enabled" && f.state !== "disabled").length,
    features,
    ...overrides,
  };
}

describe("distributionNotice (v0.13.0 compatibility reports)", () => {
  it("labels an official verified anchor as 공식 검증됨 even when older versions lack newer features", () => {
    const compat = makeCompat({
      version: "2.2.5",
      parsedVersion: "2.2.5",
      partial: true,
      features: [
        { id: "core", label: "핵심 API", category: "core", state: "enabled", source: "official_hash", sinceVersion: "2.2.5", required: true },
        { id: "jobs", label: "백그라운드 작업", category: "session", state: "unsupported", source: "official_hash", sinceVersion: "2.4.3", reason: "2.4.3 이상에서 지원" },
      ],
    });
    const notice = distributionNotice({ version: "2.2.5", lifecycle: "running", compatibility: compat });
    expect(notice).toMatchObject({ tone: "ok", label: "공식 검증됨", summary: "기능 1/2 · 1개 제한" });
    expect(notice?.detail).toContain("공식 검증된 2.2.5");
    expect(notice?.detail).toContain("상위 버전");
  });

  it("labels a CI-verified non-hash anchor (Pi/OMP) as 공식 검증됨", () => {
    const compat = makeCompat({
      protocol: "pi-rpc",
      version: "1.11.0",
      parsedVersion: "1.11.0",
      officialHash: false,
      securityTrustMode: "",
      minSupported: "1.10.0",
      latestVerified: "1.11.0",
      maxMajorExclusive: 2,
    });
    const notice = distributionNotice({ version: "1.11.0", lifecycle: "running", compatibility: compat });
    expect(notice).toMatchObject({ tone: "ok", label: "공식 검증됨", summary: "기능 3/3" });
    expect(notice?.detail).toContain("CI에서 직접 검증된 기준 버전");
  });

  it("labels an in-range intermediate/custom build as 지원됨 · 검증 구간", () => {
    const compat = makeCompat({
      version: "2.4.6",
      parsedVersion: "2.4.6",
      tier: "verified_range",
      anchor: false,
      officialHash: false,
      securityTrusted: false,
      securityTrustMode: "",
      partial: true,
      features: [
        { id: "core", label: "핵심 API", category: "core", state: "enabled", source: "openapi", sinceVersion: "2.2.5", required: true },
        { id: "jobs", label: "백그라운드 작업", category: "session", state: "enabled", source: "openapi", sinceVersion: "2.4.3" },
        { id: "automations", label: "자동화", category: "media", state: "unsupported", source: "openapi", sinceVersion: "2.6.3" },
        { id: "readOnlyGitReview", label: "읽기 전용 Git 리뷰", category: "security", state: "opt_in_required", source: "policy", sinceVersion: "2.2.5" },
      ],
    });
    const notice = distributionNotice({ version: "2.4.6", lifecycle: "running", compatibility: compat });
    expect(notice).toMatchObject({ tone: "info", label: "지원됨 · 검증 구간", summary: "기능 2/4 · 2개 제한" });
    expect(notice?.detail).toContain(">= 2.2.5, < 3.0.0");
  });

  it("labels a newer same-major build as 호환 확인 · 최신", () => {
    const compat = makeCompat({
      version: "2.9.0",
      parsedVersion: "2.9.0",
      tier: "compatible_newer",
      aboveLatestVerified: true,
      anchor: false,
      officialHash: false,
      securityTrusted: false,
      securityTrustMode: "",
    });
    const notice = distributionNotice({ version: "2.9.0", lifecycle: "running", compatibility: compat });
    expect(notice).toMatchObject({ tone: "info", label: "호환 확인 · 최신", summary: "기능 3/3" });
    expect(notice?.detail).toContain("2.6.7");
  });

  it("labels unexpected feature failures or schema problems as 일부 기능 제한", () => {
    const missing = makeCompat({
      version: "2.6.7",
      parsedVersion: "2.6.7",
      tier: "verified_range",
      officialHash: false,
      partial: true,
      features: [
        { id: "core", label: "핵심 API", category: "core", state: "enabled", source: "openapi", sinceVersion: "2.2.5", required: true },
        { id: "compaction", label: "대화 압축", category: "session", state: "unsupported", source: "openapi", sinceVersion: "2.2.5" },
        { id: "jobs", label: "백그라운드 작업", category: "session", state: "probe_failed", source: "openapi", sinceVersion: "2.4.3" },
        { id: "a", label: "기능 A", category: "session", state: "probe_failed", source: "openapi" },
        { id: "b", label: "기능 B", category: "session", state: "probe_failed", source: "openapi" },
      ],
    });
    const notice = distributionNotice({ version: "2.6.7", lifecycle: "running", compatibility: missing });
    expect(notice).toMatchObject({ tone: "warn", label: "일부 기능 제한" });
    expect(notice?.detail).toContain("4개");
    expect(notice?.detail).toContain("외 1개");

    const schemaErr = makeCompat({ tier: "verified_range", officialHash: false, schemaProblem: "스키마 응답 없음" });
    const schemaNotice = distributionNotice({ version: "2.6.7", lifecycle: "running", compatibility: schemaErr });
    expect(schemaNotice).toMatchObject({ tone: "warn", label: "일부 기능 제한" });
    expect(schemaNotice?.detail).toContain("스키마 응답 없음");

    const coreBroken = makeCompat({ tier: "verified_range", officialHash: false, coreOk: false });
    expect(distributionNotice({ version: "2.6.7", lifecycle: "running", compatibility: coreBroken })?.label).toBe("일부 기능 제한");
  });

  it("labels versions outside the supported range as 지원 범위 밖", () => {
    const compat = makeCompat({
      version: "3.0.0",
      parsedVersion: "3.0.0",
      major: 3,
      tier: "outside_range",
      inSupportedRange: false,
      aboveMaxMajor: true,
      anchor: false,
      officialHash: false,
      features: [
        { id: "core", label: "핵심 API", category: "core", state: "enabled", source: "openapi", required: true },
        { id: "a", label: "기능 1", category: "session", state: "unsupported", source: "openapi" },
        { id: "b", label: "기능 2", category: "session", state: "unsupported", source: "openapi" },
        { id: "c", label: "기능 3", category: "session", state: "unsupported", source: "openapi" },
        { id: "d", label: "기능 4", category: "session", state: "unsupported", source: "openapi" },
      ],
    });
    const notice = distributionNotice({ version: "3.0.0", lifecycle: "running", compatibility: compat });
    expect(notice).toMatchObject({ tone: "warn", label: "지원 범위 밖", summary: "기능 1/5 · 4개 제한" });
    expect(notice?.detail).toContain(">= 2.2.5, < 3.0.0");
    expect(notice?.detail).toContain("외 1개");

    const noRange = makeCompat({ tier: "outside_range", inSupportedRange: false, minSupported: "", maxMajorExclusive: 0 });
    expect(distributionNotice({ version: "0.1.0", lifecycle: "running", compatibility: noRange })?.detail).toContain("보수 모드");
  });

  it("labels dynamic ACP providers cleanly", () => {
    const compat = makeCompat({ protocol: "acp", tier: "dynamic", continuous: false, minSupported: "", maxMajorExclusive: 0, latestVerified: "" });
    const notice = distributionNotice({ version: "1.0.0", lifecycle: "running", compatibility: compat });
    expect(notice).toMatchObject({ tone: "info", label: "동적 확인", summary: "기능 3/3" });
  });
});

describe("distributionNotice (legacy fallback without compatibility)", () => {
  it("says nothing for a Daemon that reports neither compatibility nor distribution", () => {
    expect(distributionNotice(legacyProvider("2.4.3", null))).toBeNull();
  });

  it("handles legacy distribution states for older Daemon snapshots", () => {
    expect(distributionNotice(legacyProvider("2.5.1", { verified: true, pinned: true, applied: "2.5.1" }))).toMatchObject({ tone: "ok", label: "공식 2.5.1" });
    expect(distributionNotice(legacyProvider("2.4.6", { treatAs: "2.4.3", applied: "2.4.3", compared: "2.4.3", missing: [], problem: "" }))).toMatchObject({ tone: "info", label: "2.4.3과 같게 취급" });
    expect(distributionNotice(legacyProvider("2.4.6", { treatAs: "2.4.3" }, "stopped"))?.label).toBe("2.4.3과 같게 취급 예정");
    expect(distributionNotice(legacyProvider("2.4.6", { problem: "스키마 오류" }))).toMatchObject({ tone: "warn", label: "API 비교 실패" });
    const refused = distributionNotice(legacyProvider("2.2.5", { pinned: true, treatAs: "2.4.3", compared: "2.4.3", missing: ["a", "b", "c", "event d"], problem: "" }));
    expect(refused).toMatchObject({ tone: "warn", label: "2.4.3과 달라 취급하지 않음" });
    expect(refused?.detail).toContain("외 1개");
    expect(distributionNotice(legacyProvider("2.6.0", {}, "stopped"))).toMatchObject({ tone: "info", label: "확인하지 않은 버전" });
    expect(distributionNotice(legacyProvider("2.6.0", { compared: "2.5.1", missing: ["POST /x", "event y"], problem: "" }))?.tone).toBe("warn");
    expect(distributionNotice(legacyProvider("2.4.3", { pinned: true, compared: "2.4.3", missing: [], problem: "" }))).toMatchObject({ tone: "info", label: "공식 파일 아님" });
  });
});

describe("compatibility helpers", () => {
  it("picks Korean particles, parses and compares semver, and formats labels", () => {
    expect(["2.2.5", "2.4.3", "2.5.1", "2.6.7"].map(versionWith)).toEqual(["2.2.5와", "2.4.3과", "2.5.1과", "2.6.7과"]);
    expect(parseSemverParts("v2.6.7-rc.1")).toEqual([2, 6, 7]);
    expect(parseSemverParts("invalid")).toBeNull();
    expect(compareSemver("2.4.3", "2.4.3")).toBe(0);
    expect(compareSemver("2.6.3", "2.4.3")).toBe(1);
    expect(compareSemver("2.2.5", "2.4.3")).toBe(-1);
    expect(compareSemver("2.2.5", "unknown")).toBeNull();

    expect(compatTierLabel("compatible_newer")).toBe("호환 확인 · 최신");
    expect(compatTierLabel("custom")).toBe("custom");
    expect(compatStateLabel("opt_in_required")).toBe("신뢰 필요");
    expect(compatStateLabel("other")).toBe("other");
    expect(compatSourceLabel("openapi")).toBe("OpenAPI 계약");
    expect(compatSourceLabel("other")).toBe("other");
    expect(compatCategoryLabel("security")).toBe("보안 경계");
    expect(compatCategoryLabel("other")).toBe("other");
    expect(anchorRoleLabel("floor")).toBe("최소 기준");
    expect(anchorRoleLabel("other")).toBe("other");

    expect(formatFeatureSummary(null)).toBe("");
    expect(formatFeatureSummary(makeCompat({ totalCount: 0 }))).toBe("");
    expect(formatSupportRange({ minSupported: "2.2.5", maxMajorExclusive: 3 })).toBe(">= 2.2.5, < 3.0.0");
    expect(formatSupportRange(null)).toBe("");

    expect(noticeToneClass("ok")).toContain("text-success");
    expect(noticeToneClass("warn")).toContain("text-warning");
    expect(noticeToneClass("info")).toContain("text-accent");
  });

  it("summarizes security trust modes and detects when opt-in switch should appear", () => {
    expect(securityTrustSummary(makeCompat({ securityTrustMode: "official_hash" }))).toMatchObject({ tone: "ok" });
    expect(securityTrustSummary(makeCompat({ securityTrustMode: "user_trust" }))).toMatchObject({ tone: "info" });
    expect(securityTrustSummary(makeCompat({ securityTrustMode: "", securityTrusted: false, trustRevoked: true, trustRevokedReason: "메이저 변경" }))).toEqual({
      tone: "warn",
      text: "메이저 변경",
    });
    expect(securityTrustSummary(makeCompat({ securityTrustMode: "", securityTrusted: false, trustRevoked: true, trustRevokedReason: "" })).tone).toBe("warn");
    expect(securityTrustSummary(makeCompat({ securityTrustMode: "", securityTrusted: false }))).toMatchObject({ tone: "info" });

    expect(needsSecurityTrustOptIn("pi-rpc", null)).toBe(false);
    expect(needsSecurityTrustOptIn("v2", null)).toBe(true);
    expect(needsSecurityTrustOptIn("v2", { compatibility: makeCompat({ securityTrustMode: "official_hash" }) })).toBe(false);
    expect(needsSecurityTrustOptIn("v2", { distribution: { verified: true, pinned: true, pins, treatAs: "", applied: "2.6.7" } })).toBe(false);
    expect(needsSecurityTrustOptIn("v2", { compatibility: makeCompat({ securityTrustMode: "", officialHash: false, securityTrusted: false }) })).toBe(true);
  });
});
