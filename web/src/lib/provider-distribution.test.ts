import { describe, expect, it } from "vitest";
import { distributionNotice, treatAsChoices, versionWith } from "./provider-distribution";
import type { Provider, ProviderDistribution } from "./types";

const pins = ["2.2.5", "2.4.3", "2.5.1"];
function provider(version: string, d: Partial<ProviderDistribution> | null, lifecycle: Provider["lifecycle"] = "running") {
  return { version, lifecycle, distribution: d ? { verified: false, pinned: false, pins, treatAs: "", applied: "", ...d } : undefined };
}

describe("distributionNotice", () => {
  it("says nothing for a Daemon that does not report it", () => {
    expect(distributionNotice(provider("2.4.3", null))).toBeNull();
  });

  it("names the official file of a pinned version", () => {
    expect(distributionNotice(provider("2.5.1", { verified: true, pinned: true, applied: "2.5.1" }))).toMatchObject({ tone: "ok", label: "공식 2.5.1" });
  });

  it("tells an unofficial build of a pinned version from an unpinned version", () => {
    const rebuilt = distributionNotice(provider("2.4.3", { pinned: true, compared: "2.4.3", missing: [], problem: "" }));
    expect(rebuilt).toMatchObject({ tone: "info", label: "공식 파일 아님" });
    expect(rebuilt?.detail).toContain("'2.4.3과 같게 취급'");
    const newer = distributionNotice(provider("2.6.0", { compared: "2.5.1", missing: [], problem: "" }));
    expect(newer).toMatchObject({ tone: "info", label: "확인하지 않은 버전" });
    expect(newer?.detail).toContain("확인한 버전: 2.2.5, 2.4.3, 2.5.1");
    expect(newer?.detail).toContain("'2.5.1과 같게 취급'");
  });

  it("warns when the nearest pinned version needs something the API lacks, and does not offer the choice", () => {
    const notice = distributionNotice(provider("2.6.0", { compared: "2.5.1", missing: ["POST /api/session/{}/compact", "event session.status"], problem: "" }));
    expect(notice?.tone).toBe("warn");
    expect(notice?.detail).toContain("2개");
    expect(notice?.detail).toContain("POST /api/session/{}/compact, 이벤트 session.status");
    expect(notice?.detail).not.toContain("같게 취급");
  });

  it("reports a named version that is applied", () => {
    const notice = distributionNotice(provider("2.4.6", { treatAs: "2.4.3", applied: "2.4.3", compared: "2.4.3", missing: [], problem: "" }));
    expect(notice).toMatchObject({ tone: "info", label: "2.4.3과 같게 취급" });
    expect(notice?.detail).toContain("읽기 전용 리뷰는 공식 파일에서만");
  });

  it("reports a named version that was refused, with what is missing", () => {
    const missing = ["GET /api/experimental/job", "POST /api/experimental/job/{}/cancel", "event experimental.job.updated", "event session.step.first-token"];
    const notice = distributionNotice(provider("2.2.5", { pinned: true, treatAs: "2.4.3", compared: "2.4.3", missing, problem: "" }));
    expect(notice).toMatchObject({ tone: "warn", label: "2.4.3과 달라 취급하지 않음" });
    expect(notice?.detail).toContain("4개");
    expect(notice?.detail).toContain("외 1개");
  });

  it("reports a named version that could not be compared", () => {
    const notice = distributionNotice(provider("2.4.6", { treatAs: "2.4.3", compared: "2.4.3", missing: [], problem: "Provider의 API 스키마를 읽지 못했습니다." }));
    expect(notice).toMatchObject({ tone: "warn", label: "API 비교 실패" });
  });

  it("says a choice that is stored but not yet compared waits for a restart", () => {
    // Saved while running with another choice, or the Provider is stopped.
    expect(distributionNotice(provider("2.4.6", { treatAs: "2.4.3", compared: "2.5.1", missing: [], problem: "" }))?.label).toBe("2.4.3과 같게 취급 예정");
    expect(distributionNotice(provider("2.4.6", { treatAs: "2.4.3" }, "stopped"))?.label).toBe("2.4.3과 같게 취급 예정");
  });

  it("says a stopped Provider that is not a pinned file has its features off", () => {
    expect(distributionNotice(provider("2.6.0", {}, "stopped"))).toMatchObject({ tone: "info", label: "확인하지 않은 버전" });
  });
});

describe("versionWith", () => {
  it("picks the particle from how the last digit is read", () => {
    expect(["2.2.5", "2.4.3", "2.5.1", "2.4.2", "2.4.4", "2.4.9", "2.5.0", "2.4.6", "2.6.7"].map(versionWith)).toEqual([
      "2.2.5와", "2.4.3과", "2.5.1과", "2.4.2와", "2.4.4와", "2.4.9와", "2.5.0과", "2.4.6과", "2.6.7과",
    ]);
    expect(distributionNotice(provider("2.2.9", { treatAs: "2.2.5", applied: "2.2.5", compared: "2.2.5", missing: [], problem: "" }))?.label).toBe("2.2.5와 같게 취급");
  });
});

describe("treatAsChoices", () => {
  const official = provider("2.4.3", { verified: true, pinned: true, applied: "2.4.3" });
  const other = provider("2.4.6", {});
  it("offers nothing for an official file, where the choice has no effect", () => {
    expect(treatAsChoices(official, [official, other])).toEqual([]);
  });
  it("offers the pinned versions for any other Provider and for a new one", () => {
    expect(treatAsChoices(other, [official, other])).toEqual(pins);
    expect(treatAsChoices(null, [official])).toEqual(pins);
    expect(treatAsChoices(null, [provider("2.4.3", null)])).toEqual([]);
  });
});
