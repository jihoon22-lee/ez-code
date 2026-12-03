import { describe, expect, it } from "vitest";
import {
  findProject,
  hasWorkspaceRegistry,
  providerOnline,
  sessionConnection,
  sessionOptionsAvailable,
  sessionStatus,
  upsert,
  type Project,
  type Provider,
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

describe("Provider 연결", () => {
  const provider: Provider = {
    id: "one",
    name: "Provider 1",
    version: "1.0.0",
    agents: ["build"],
    models: ["demo/demo"],
    health: { process: true, api: true, stream: true },
    lifecycle: "running",
    epoch: "first",
  };
  const session: Session = {
    key: "one~same-id",
    project: "demo",
    workspace: "ws-demo",
    attention: { known: true, permissions: 0, questions: 0 },
    native: "same-id",
    provider: provider.id,
    title: "데모",
    status: "busy",
    updated: 1,
    agent: "build",
  };

  it("수명 주기 전환이 시작되면 잔여 API 상태와 무관하게 기존 세션을 오프라인으로 표시한다", () => {
    const stopping = { ...provider, lifecycle: "stopping" } as const;
    expect(providerOnline(provider)).toBe(true);
    expect(providerOnline(stopping)).toBe(false);
    expect(sessionStatus(session, [stopping])).toBe("offline");
    expect(sessionStatus(session, [provider])).toBe("running");
  });

  it("세션과 실행 세대를 구분하고 정지된 Provider의 대화 범위를 비운다", () => {
    const state = {
      sessions: [session],
      providers: [provider],
      generation: "daemon",
    };
    const original = sessionConnection(state, session.key);
    expect(original).toBeTruthy();
    expect(sessionConnection(state, "two~same-id")).toBe("");
    const restarting = { ...provider, lifecycle: "restarting" } as const;
    expect(
      sessionConnection({ ...state, providers: [restarting] }, session.key),
    ).toBe("");
    const restarted = { ...provider, epoch: "second" };
    expect(
      sessionConnection({ ...state, providers: [restarted] }, session.key),
    ).not.toBe(original);
    expect(
      sessionConnection({ ...state, generation: "new-daemon" }, session.key),
    ).not.toBe(original);
  });

  it("저장된 모델이나 모드가 빠지면 이전 세션에서 새 요청을 막는다", () => {
    expect(sessionOptionsAvailable(session, provider)).toBe(true);
    expect(
      sessionOptionsAvailable({ ...session, agent: "plan" }, provider),
    ).toBe(false);
    expect(
      sessionOptionsAvailable({ ...session, model: "demo/old" }, provider),
    ).toBe(false);
    expect(sessionOptionsAvailable({ ...session, agent: "" }, provider)).toBe(
      true,
    );
    expect(sessionOptionsAvailable(session, { ...provider, models: [] })).toBe(
      false,
    );
    expect(
      sessionOptionsAvailable(session, { ...provider, agents: null }),
    ).toBe(false);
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
