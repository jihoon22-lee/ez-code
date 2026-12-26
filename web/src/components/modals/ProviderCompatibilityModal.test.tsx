// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, describe, expect, it } from "vitest";
import { componentFixture, provider } from "../../../tests/component-fixture";
import type { CompatibilityManifest } from "../../lib/provider-distribution";
import type { Provider, ProviderCompatibility } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { ProviderCompatibilityModal, resetCompatibilityManifestCache } from "./ProviderCompatibilityModal";
import { ProviderManagerView } from "./ProviderManagerView";

const sampleManifest: CompatibilityManifest = {
  schemaVersion: 1,
  providers: [
    {
      protocol: "v2",
      name: "OpenCode V2",
      continuous: true,
      requireHashForAnchor: true,
      range: { minSupported: "2.2.5", latestVerified: "2.6.7", maxMajorExclusive: 3 },
      securityBoundaryPolicy: "공식 해시 또는 명시적 신뢰 옵트인이 필요합니다.",
      anchors: [
        { version: "2.2.5", role: "floor", verifiedInCI: true, note: "최소 기준" },
        { version: "2.6.3", role: "milestone", verifiedInCI: true, note: "미디어·자동화" },
        { version: "2.6.7", role: "latest", verifiedInCI: true, note: "최신 검증" },
      ],
      features: [
        { id: "automations", label: "자동화 · 예약", category: "media", sinceVersion: "2.6.3", detection: "openapi" },
      ],
      timeline: [
        { version: "2.2.5", summary: "기본 세션과 대화 압축", added: ["핵심 API", "대화 압축"], limits: ["백그라운드 작업 없음"] },
        { version: "2.6.3", summary: "자동화·세션 자산·오디오 생성", added: ["automations", "세션 자산"], changed: ["OpenAPI 계약 확장"] },
        { version: "2.6.7", summary: "최신 패치 검증", changed: ["권한 API 유지"] },
      ],
    },
  ],
};

const unpinnedCompat: ProviderCompatibility = {
  protocol: "v2",
  version: "2.6.3",
  parsedVersion: "2.6.3",
  major: 2,
  tier: "verified_range",
  continuous: true,
  inSupportedRange: true,
  anchor: true,
  officialHash: false,
  minSupported: "2.2.5",
  latestVerified: "2.6.7",
  maxMajorExclusive: 3,
  anchors: ["2.2.5", "2.4.3", "2.5.1", "2.6.3", "2.6.7"],
  coreOk: true,
  partial: false,
  securityTrusted: false,
  securityTrustMode: "",
  trustRevoked: true,
  trustRevokedReason: "권한 API 계약이 일치하지 않아 보안 경계 신뢰가 자동 해제되었습니다.",
  enabledCount: 2,
  totalCount: 4,
  limitedCount: 2,
  features: [
    { id: "core", label: "핵심 API", category: "core", state: "enabled", source: "openapi", sinceVersion: "2.2.5", required: true },
    { id: "automations", label: "자동화 · 예약", category: "media", state: "enabled", source: "openapi", sinceVersion: "2.6.3" },
    { id: "readOnlyGitReview", label: "읽기 전용 Git 리뷰", category: "security", state: "opt_in_required", source: "policy", sinceVersion: "2.2.5", reason: "설정의 보안 경계 신뢰를 켜면 활성화됩니다." },
    { id: "jobs", label: "백그라운드 작업", category: "session", state: "probe_failed", source: "openapi", sinceVersion: "2.4.3", reason: "누락 항목 있음", missing: ["GET /api/experimental/job"] },
  ],
};

let manifestReply: () => unknown;
const { render, click, writes } = componentFixture(({ url }) => {
  if (url === "/api/compatibility") return manifestReply();
  if (url.startsWith("/api/providers")) return { lifecycle: "running" };
  return undefined;
});

beforeEach(() => {
  resetCompatibilityManifestCache();
  manifestReply = () => sampleManifest;
});

describe("ProviderCompatibilityModal & security trust switch", () => {
  it("opens compatibility modal from ProviderManagerView, retries timeline fetch, and links to security trust edit", async () => {
    const custom: Provider = {
      ...provider,
      id: "custom-263",
      name: "Custom OpenCode",
      protocol: "v2",
      version: "2.6.3",
      executable: "/opt/custom/opencode",
      compatibility: unpinnedCompat,
      trustSecurityBoundaries: false,
      distribution: { verified: false, pinned: true, pins: ["2.2.5", "2.6.3", "2.6.7"], treatAs: "", applied: "" },
    };
    const official: Provider = {
      ...provider,
      id: "official-267",
      name: "Official OpenCode",
      protocol: "v2",
      version: "2.6.7",
      compatibility: {
        ...unpinnedCompat,
        version: "2.6.7",
        parsedVersion: "2.6.7",
        tier: "verified_anchor",
        officialHash: true,
        securityTrusted: true,
        securityTrustMode: "official_hash",
        trustRevoked: false,
        trustRevokedReason: "",
        enabledCount: 4,
        limitedCount: 0,
        features: unpinnedCompat.features.map((f) => ({ ...f, state: "enabled", source: "official_hash", missing: undefined })),
      },
      distribution: { verified: true, pinned: true, pins: ["2.2.5", "2.6.3", "2.6.7"], treatAs: "", applied: "2.6.7" },
    };
    useAppStore.setState({ providers: [custom, official] });
    await render(<ProviderManagerView />);

    expect(document.body.textContent).toContain("일부 기능 제한");
    expect(document.body.textContent).toContain("공식 검증됨");
    expect(document.body.textContent).toContain("기능 2/4 · 2개 제한");

    // Open compatibility modal (lazy loaded; flush microtasks/promises).
    const detailBtn = document.querySelector<HTMLButtonElement>('button[aria-label="Custom OpenCode 호환성 상세 보기"]')!;
    await click(detailBtn);
    await act(async () => { await new Promise((r) => setTimeout(r, 20)); });

    const dlg = () => document.querySelector("[role=dialog]")!;
    expect(dlg().textContent).toContain("Custom OpenCode 호환성 상세");
    expect(dlg().textContent).toContain("지원 범위 >= 2.2.5, < 3.0.0");
    expect(dlg().textContent).toContain("권한 API 계약이 일치하지 않아 보안 경계 신뢰가 자동 해제되었습니다.");
    expect(dlg().textContent).toContain("GET /api/experimental/job");
    expect(dlg().textContent).toContain("신뢰 필요");
    expect(dlg().textContent).toContain("확인 실패");

    // Switch to timeline tab: first fail, then retry and succeed.
    manifestReply = () => new Response("일시 오류", { status: 503 });
    await click("버전별 변경 이력");
    await act(async () => { await new Promise((r) => setTimeout(r, 10)); });
    expect(dlg().querySelector("[role=tabpanel] [role=alert]")?.textContent).toContain("일시 오류");

    manifestReply = () => sampleManifest;
    await click("다시 시도");
    await act(async () => { await new Promise((r) => setTimeout(r, 10)); });
    expect(dlg().textContent).toContain("업그레이드 시 추가");
    expect(dlg().textContent).toContain("현재 버전");
    expect(dlg().textContent).toContain("현재 버전에 포함");
    expect(dlg().textContent).toContain("자동화·세션 자산·오디오 생성");

    // Clicking "설정에서 변경" opens ProviderForm with security trust switch and without treatAs.
    await click("설정에서 변경");
    expect(dlg().textContent).toContain("Custom OpenCode 설정 편집");
    expect(dlg().querySelector("#provider-treat-as")).toBeNull();
    const trustSwitch = Array.from(dlg().querySelectorAll("label"))
      .find((n) => n.textContent?.includes("보안 경계 기능 신뢰"))
      ?.querySelector<HTMLElement>("[role=switch]");
    expect(trustSwitch).not.toBeNull();
    expect(trustSwitch!.getAttribute("aria-checked")).toBe("false");
    await click(trustSwitch!);
    expect(trustSwitch!.getAttribute("aria-checked")).toBe("true");
    await click("저장");
    expect(writes().at(-1)).toMatchObject({
      method: "PATCH",
      url: "/api/providers/custom-263",
      body: { trustSecurityBoundaries: true },
    });

    // Official OpenCode does NOT show the security trust switch or treatAs.
    const editButtons = Array.from(document.querySelectorAll("button")).filter((b) => b.textContent?.trim() === "편집");
    await click(editButtons[1]!);
    expect(dlg().textContent).toContain("Official OpenCode 설정 편집");
    expect(dlg().querySelector("#provider-treat-as")).toBeNull();
    expect(dlg().textContent).not.toContain("보안 경계 기능 신뢰");
  });

  it("renders empty-feature and missing-protocol fallbacks gracefully", async () => {
    let closed = false;
    await render(
      <ProviderCompatibilityModal
        open
        provider={{
          ...provider,
          id: "unknown-proto",
          name: "Unknown CLI",
          protocol: "acp",
          version: "1.0.0",
          compatibility: {
            ...unpinnedCompat,
            protocol: "acp",
            tier: "dynamic",
            continuous: false,
            minSupported: "",
            maxMajorExclusive: 0,
            latestVerified: "",
            trustRevoked: false,
            schemaProblem: "스키마 미지원",
            features: [],
            totalCount: 0,
            enabledCount: 0,
            limitedCount: 0,
          },
        }}
        onClose={() => { closed = true; }}
      />,
    );
    expect(document.body.textContent).toContain("기능별 호환성 정보가 없습니다");
    expect(document.body.textContent).toContain("스키마 미지원");
    await click("버전별 변경 이력");
    await act(async () => { await new Promise((r) => setTimeout(r, 10)); });
    expect(document.body.textContent).toContain("버전 타임라인 정보가 없습니다");
    await click("닫기");
    expect(closed).toBe(true);
  });
});
