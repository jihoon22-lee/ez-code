// Static render tests of the Project boundary's pieces. The web suite has no
// DOM (see ProjectTrust.test.tsx): what is shown is read from the markup.
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// A static render reads a zustand store's initial state; read the current one instead.
vi.mock("../store/app-store", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../store/app-store")>();
  type State = ReturnType<typeof actual.useAppStore.getState>;
  const useAppStore = Object.assign(<T,>(selector: (s: State) => T) => selector(actual.useAppStore.getState()), actual.useAppStore);
  return { ...actual, useAppStore };
});

import { PROJECT_SCOPE_FEATURE } from "../lib/project-boundary";
import type { AttentionItem, Provider } from "../lib/types";
import { useAppStore } from "../store/app-store";
import { AttentionCard } from "./AttentionCard";
import { ProjectBoundarySection } from "./ProjectBoundary";
import { baseCapabilities, baseProvider } from "../lib/wire-fixtures";

function request(patch: Partial<AttentionItem> = {}): AttentionItem {
  return {
    id: "per_1",
    native: "s1",
    kind: "permission",
    session: "pv~s1",
    project: "a",
    workspace: "w1",
    provider: "pv",
    epoch: "e1",
    version: "v1",
    status: "pending",
    since: 1,
    title: "external_directory",
    resources: ["/home/u/b/*"],
    saveResources: ["/home/u/b/*"],
    decisions: ["once", "always", "reject"],
    fields: [],
    ...patch,
  };
}

function provider(patch: Partial<Provider> = {}): Provider {
  return {
    ...baseProvider,
    id: "pv",
    name: "OpenCode",
    version: "2.4.3",
    protocol: "v2",
    lifecycle: "running",
    epoch: "e1",
    models: [],
    agents: [],
    health: { process: true, api: true, stream: false },
    ...patch,
  };
}

let initial: ReturnType<typeof useAppStore.getState>;
beforeEach(() => {
  initial = useAppStore.getState();
});
afterEach(() => {
  useAppStore.setState(initial, true);
});

describe("a request into another Project", () => {
  const boundary = request({ boundary: "project", boundaryProject: "B", decisions: ["once", "session", "reject"] });

  it("shows the badge, names the Project and offers once, this session and reject with Y, S and N", () => {
    const html = renderToStaticMarkup(<AttentionCard item={boundary} inline hotkeyEnabled />);
    expect(html).toContain('data-boundary="project"');
    expect(html).toContain("Project 경계");
    expect(html).toContain("다른 Project ‘B’의 경로에 접근하려고 합니다. 허용하면 그 내용이 이 세션의 모델로 전달됩니다.");
    expect(html).toContain("이번만 허용");
    expect(html).toContain("이 세션에서 허용");
    expect(html).toContain("[S]");
    expect(html).toContain("거절");
    expect(html).not.toContain("항상 허용");
  });

  it("says why this session is not offered for a pattern that reaches everywhere", () => {
    const html = renderToStaticMarkup(
      <AttentionCard item={{ ...boundary, resources: ["*"], saveResources: ["*"], decisions: ["once", "reject"] }} inline />,
    );
    expect(html).toContain("요청한 범위가 모든 경로를 포함합니다.");
    expect(html).toContain("이 세션 전체에는 허용할 수 없습니다");
    expect(html).not.toContain("이 세션에서 허용");
  });

  it("leaves every other request as it was", () => {
    const html = renderToStaticMarkup(<AttentionCard item={request()} inline hotkeyEnabled />);
    expect(html).not.toContain("Project 경계");
    expect(html).not.toContain("이 세션에서 허용");
    expect(html).toContain("항상 허용");
  });
});

describe("the Project settings' boundary section", () => {
  it("shows each running Provider's state with its reason when it is not applied", () => {
    useAppStore.setState({
      features: [PROJECT_SCOPE_FEATURE],
      providers: [
        provider({ id: "one", name: "관리형", capabilities: { ...baseCapabilities, projectScope: "applied" } }),
        provider({
          id: "two",
          name: "외부",
          capabilities: { ...baseCapabilities, projectScope: "open", reasons: { projectScope: "저장된 ‘항상 허용’이 다른 Project의 경로를 열어 두었습니다." } },
        }),
        provider({ id: "off", name: "정지", lifecycle: "stopped", capabilities: { ...baseCapabilities, projectScope: "unverified" } }),
      ],
    });
    const html = renderToStaticMarkup(<ProjectBoundarySection project={{ id: "a" }} />);
    expect(html).toContain('data-boundary="settings"');
    expect(html).toContain('data-scope="applied"');
    expect(html).toContain("적용");
    expect(html).toContain('data-scope="open"');
    expect(html).toContain("저장된 허용으로 열림");
    expect(html).toContain("저장된 ‘항상 허용’이 다른 Project의 경로를 열어 두었습니다.");
    expect(html).not.toContain("정지");
  });

  it("is absent from a Daemon without the token", () => {
    useAppStore.setState({ features: [], providers: [provider({ capabilities: { ...baseCapabilities, projectScope: "applied" } })] });
    expect(renderToStaticMarkup(<ProjectBoundarySection project={{ id: "a" }} />)).toBe("");
  });
});
