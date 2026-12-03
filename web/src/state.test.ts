import { describe, expect, it } from "vitest";
import {
  findProject,
  hasWorkspaceRegistry,
  upsert,
  type Project,
  type Session,
} from "./state";

describe("프로젝트 선택", () => {
  const project: Project = {
    id: "primary",
    name: "main",
    directory: "/tmp/main",
    workspaces: [
      { id: "main", directory: "/tmp/main", host: "local" },
      {
        id: "linked",
        directory: "/tmp/linked",
        host: "local",
        previousProject: "old",
      },
    ],
  };

  it("병합된 작업 경로의 이전 프로젝트를 현재 프로젝트에서 연다", () => {
    expect(findProject([project], "old")).toBe(project);
    expect(findProject([project], "primary")).toBe(project);
    expect(findProject([project], "")).toBeUndefined();
    expect(findProject([project], "removed")).toBeUndefined();
  });

  it("작업 경로가 포함된 목록과 이전 버전 목록을 구분한다", () => {
    expect(hasWorkspaceRegistry([project])).toBe(true);
    expect(hasWorkspaceRegistry([])).toBe(true);
    expect(
      hasWorkspaceRegistry([{ id: "old", directory: "/tmp/linked" }]),
    ).toBe(false);
    expect(hasWorkspaceRegistry(undefined)).toBe(false);
  });
});

describe("통합 세션 목록", () => {
  it("두 Provider가 같은 Native ID를 쓸 때 각각 유지하고 재생한 갱신은 한 번 반영한다", () => {
    const first: Session = {
      key: "one~id",
      project: "demo",
      workspace: "ws-demo",
      attention: { known: true, permissions: 0, questions: 0 },
      native: "id",
      provider: "one",
      title: "데모",
      status: "busy",
      updated: 1,
      agent: "build",
    };
    const second = { ...first, key: "two~id", provider: "two" };
    const next = { ...first, status: "idle", updated: 2 };
    expect(upsert(upsert([first, second], next), next)).toEqual([next, second]);
  });
});
