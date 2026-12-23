// Static renders of where scoped surfaces show outside the tools tab: a chip
// on the message that wrote a panel, the scope of a panel form waiting in
// the writer's timeline, and the tools tab itself, which a Daemon without the
// feature token does not get.
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// The sidebar marks unsaved editors through a store a static render cannot read.
vi.mock("../store/editor-buffers", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../store/editor-buffers")>()),
  useDirtyEditors: () => [],
}));

vi.mock("../store/app-store", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../store/app-store")>();
  type State = ReturnType<typeof actual.useAppStore.getState>;
  const useAppStore = Object.assign(<T,>(selector: (s: State) => T) => selector(actual.useAppStore.getState()), actual.useAppStore);
  return { ...actual, useAppStore };
});

import { SCOPED_SURFACES_FEATURE } from "../lib/scoped-surfaces";
import { panel } from "../lib/scoped-surfaces-fixture";
import { groupMessagesIntoTurns } from "../lib/turn-grouping";
import type { GeneratedSurfaceEntry, Message, Project } from "../lib/types";
import { useAppStore } from "../store/app-store";
import { useUI } from "../store/ui-store";
import { MessageTurn } from "./MessageTurn";
import { RichCard } from "./RichCard";
import { RightSidebar } from "./RightSidebar";

const answer: Message[] = [
  {
    id: "msg_1",
    role: "assistant",
    text: "패널을 갱신했습니다",
    parts: [
      { id: "p1", kind: "tool", name: "ez_surface", status: "completed", call: "call_1" },
      { id: "p2", kind: "tool", name: "bash", status: "completed", input: { command: "make test" }, call: "call_2" },
    ],
  } as Message,
];

describe("a turn that wrote a panel", () => {
  it("shows a chip at the call that wrote the revision shown, and one with no call at its end", () => {
    const turn = groupMessagesIntoTurns(answer)[0]!;
    const html = renderToStaticMarkup(
      <MessageTurn
        turn={turn}
        assistantLabel="어시스턴트"
        workspaceId="w1"
        surfaces={[]}
        panels={[panel({ id: "at-call", call: "call_1" }), panel({ id: "no-call", call: undefined, scope: "project", slot: "release" })]}
        attentionItems={[]}
        onSurfaceUpdated={() => {}}
      />,
    );
    const chips = [...html.matchAll(/data-surface-chip="([^"]+)"/g)].map((m) => m[1]);
    expect(chips).toEqual(["at-call", "no-call"]);
    expect(html).toContain("작업 경로 화면 · checks");
    expect(html).toContain("프로젝트 화면 · release");
    // Between the call that wrote it and the next step.
    const steps = [...html.matchAll(/data-tool-status="/g)].map((m) => m.index!);
    const chip = html.indexOf('data-surface-chip="at-call"');
    expect(steps).toHaveLength(2);
    expect(steps[0]).toBeLessThan(chip);
    expect(chip).toBeLessThan(steps[1]);
  });

  it("shows no chip when it wrote none", () => {
    const turn = groupMessagesIntoTurns(answer)[0]!;
    const html = renderToStaticMarkup(
      <MessageTurn turn={turn} assistantLabel="어시스턴트" workspaceId="w1" surfaces={[]} attentionItems={[]} onSurfaceUpdated={() => {}} />,
    );
    expect(html).not.toContain("data-surface-chip");
  });
});

describe("a panel form waiting in the writer's timeline", () => {
  const form: GeneratedSurfaceEntry = {
    id: "surface-1",
    session: "oc~ses_a",
    message: "msg_1",
    kind: "form",
    title: "Approve",
    fallback: "Reply in text.",
    state: "pending",
    created: 1,
    version: "v1",
    scope: "project",
    slot: "approve",
    document: { kind: "form", title: "Approve", fallback: "Reply in text.", fields: [{ id: "choice", label: "Your choice" }] },
  };

  it("says which panel it is in", () => {
    const html = renderToStaticMarkup(<RichCard entry={form} workspaceId="w1" />);
    expect(html).toContain('data-surface-scope="project"');
    // Answered where a v0.9.0 web answers it too.
    expect(html).toContain('data-answer-route="session"');
    expect(html).toContain("프로젝트 · approve");
  });

  it("needs no such mark in the panel itself, nor on a session's own surface", () => {
    expect(renderToStaticMarkup(<RichCard entry={form} workspaceId="w1" answerRoute="panel" />)).not.toContain("data-surface-scope");
    const own = { ...form, scope: undefined, slot: undefined };
    expect(renderToStaticMarkup(<RichCard entry={own} workspaceId="w1" />)).not.toContain("data-surface-scope");
  });
});

describe("the tools tab", () => {
  const project: Project = { id: "p1", name: "app", directory: "/w/app", workspaces: [{ id: "w1", host: "h", directory: "/w/app" }], order: 0, favorite: false };
  let initial: ReturnType<typeof useAppStore.getState>;
  beforeEach(() => {
    initial = useAppStore.getState();
    useUI.setState({ toolsScope: { projectId: "p1", workspaceId: "w1", forKey: "" } as never });
  });
  afterEach(() => {
    useAppStore.setState(initial, true);
  });

  it("offers Surface when the Daemon announces it, on desktop and in the mobile sheet", () => {
    useAppStore.setState({ features: [SCOPED_SURFACES_FEATURE], projects: [project] });
    for (const mobile of [false, true]) {
      const html = renderToStaticMarkup(<RightSidebar mobile={mobile} />);
      expect(html).toContain('aria-label="Surface"');
    }
    expect(renderToStaticMarkup(<RightSidebar mobile />)).toContain("grid-cols-4");
  });

  it("does not offer it to a Daemon without the token", () => {
    useAppStore.setState({ features: [], projects: [project] });
    const html = renderToStaticMarkup(<RightSidebar mobile />);
    expect(html).not.toContain('aria-label="Surface"');
    expect(html).toContain("grid-cols-3");
  });
});
