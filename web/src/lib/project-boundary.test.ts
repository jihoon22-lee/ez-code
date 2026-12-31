import { describe, expect, it } from "vitest";
import { ApiError } from "./api";
import {
  activeGrants,
  transferParts,
  hasProjectScope,
  isProjectBoundary,
  offersCrossReferences,
  PROJECT_SCOPE_FEATURE,
  projectScopeView,
  savedGrantLine,
  savedGrantPath,
  transferApprovalOf,
  transferTitle,
} from "./project-boundary";
import { translate } from "./i18n";
import type { BoundaryGrant } from "./types";
import { baseCapabilities } from "./wire-fixtures";

describe("the Project boundary's words", () => {
  it("marks only permission requests the Daemon classified as project", () => {
    expect(isProjectBoundary({ kind: "permission", boundary: "project" })).toBe(true);
    expect(isProjectBoundary({ kind: "permission" })).toBe(false);
    expect(isProjectBoundary({ kind: "permission", boundary: "outside" })).toBe(false);
    expect(isProjectBoundary({ kind: "question", boundary: "project" })).toBe(false);
  });

  it("counts what a message takes along and names each Project once", () => {
    const part = (kind: "file" | "session", targetName: string) => ({ kind, targetName, value: "x", sourceWorkspace: "w", target: targetName });
    const title = (...parts: ReturnType<typeof part>[]) => {
      const { key, ...values } = transferTitle(parts);
      return translate("ko", key, values);
    };
    expect(title(part("file", "문서 포털"), part("file", "문서 포털"))).toBe("문서 포털의 파일 2개를 이 세션에 보냅니다");
    expect(title(part("session", "결제 서비스"))).toBe("결제 서비스의 세션 결과 1개를 이 세션에 보냅니다");
    expect(title(part("file", "문서 포털"), part("session", "결제 서비스"), part("file", "결제 서비스")))
      .toBe("문서 포털, 결제 서비스의 파일 2개와 세션 결과 1개를 이 세션에 보냅니다");
    // Before the question has been read, nothing is known of it.
    expect(title()).toBe("다른 프로젝트의 내용을 이 세션에 보냅니다");
  });
});

describe("the token", () => {
  it("is what turns the boundary's pieces on", () => {
    expect(hasProjectScope([PROJECT_SCOPE_FEATURE])).toBe(true);
    expect(hasProjectScope(["project-trust-v1"])).toBe(false);
  });

  it("is needed, with a managed Provider outside a review, for references to other Workspaces", () => {
    const managed = { capabilities: { ...baseCapabilities, manageSessions: true } };
    expect(offersCrossReferences([PROJECT_SCOPE_FEATURE], managed, {})).toBe(true);
    expect(offersCrossReferences([], managed, {})).toBe(false);
    expect(offersCrossReferences([PROJECT_SCOPE_FEATURE], { capabilities: baseCapabilities }, {})).toBe(false);
    expect(offersCrossReferences([PROJECT_SCOPE_FEATURE], undefined, {})).toBe(false);
    expect(offersCrossReferences([PROJECT_SCOPE_FEATURE], managed, { readOnlyReview: true })).toBe(false);
  });
});

describe("a Provider's projectScope", () => {
  it("reads 적용, 확인 안 됨 or open by a saved grant, with the reason", () => {
    expect(projectScopeView({ capabilities: { ...baseCapabilities, projectScope: "applied" } })).toEqual({ state: "applied", label: "적용", reason: undefined });
    expect(projectScopeView({ capabilities: { ...baseCapabilities, projectScope: "unverified", reasons: { projectScope: "왜" } } })).toEqual({
      state: "unverified",
      label: "확인 안 됨",
      reason: "왜",
    });
    expect(projectScopeView({ capabilities: { ...baseCapabilities, projectScope: "open" } })?.label).toBe("저장된 허용으로 열림");
  });

  it("is left out from an older Daemon and for a state this page does not know", () => {
    expect(projectScopeView({ capabilities: baseCapabilities })).toBeNull();
    expect(projectScopeView({ capabilities: { ...baseCapabilities, projectScope: "later" as never } })).toBeNull();
  });
});

describe("transfer approvals", () => {
  it("come from a project-boundary refusal's header only", () => {
    expect(transferApprovalOf(new ApiError(409, "허락", undefined, "project-boundary", "bt_1"))).toBe("bt_1");
    expect(transferApprovalOf(new ApiError(409, "실행 중", undefined, "session-running", "bt_1"))).toBe("");
    expect(transferApprovalOf(new Error("x"))).toBe("");
  });

  it("shows all the materials on a batch and the original single-item card", () => {
    const first = { kind: "file", value: "a", sourceWorkspace: "b", target: "p", targetName: "B" } as const;
    const one = { ...first, id: "id", created: "", status: "pending", session: "s" } as const;
    expect(transferParts(one)).toEqual([one]);
    const items = [first, { ...first, value: "b" }];
    expect(transferParts({ ...one, items })).toEqual(items);
  });
});

describe("grants and saved grants", () => {
  it("counts only grants that still apply", () => {
    const g = (id: string, invalid?: string) => ({ id, invalid }) as BoundaryGrant;
    expect(activeGrants([g("a"), g("b", "허용한 경로가 더 이상 그 Project의 Workspace가 아닙니다.")]).map((x) => x.id)).toEqual(["a"]);
  });

  it("says which Projects a saved grant opens and where it is revoked", () => {
    expect(savedGrantLine({ opens: ["B", "C"] })).toBe("다른 Project ‘B’, ‘C’을(를) 묻지 않고 엽니다.");
    expect(savedGrantLine({ opens: [] })).toBe("");
    expect(savedGrantPath({ provider: "one", id: "psv_1" })).toBe("/api/boundary/saved/one/psv_1");
  });
});
