import { describe, expect, it } from "vitest";
import { navigationResultKey, sessionTabName } from "./SessionNavigation";
import {
  activeSession,
  closeSessionTab,
  focusSessionPane,
  paneSizes,
  placeSession,
  pruneSessionLayout,
  readSessionLayout,
  toggleSessionSplit,
} from "./session-layout";
import type { Project, Provider, Session } from "./state";

const base = () => readSessionLayout(null);
const one = "provider-v1~one";
const two = "provider-v2~two";
const three = "provider-v1~three";
const four = "provider-v2~four";

function openFour() {
  return [one, two, three, four].reduce(
    (model, key) => placeSession(model, key),
    base(),
  );
}

describe("session layout", () => {
  it("opens unique session tabs across projects and leaves background tabs alone", () => {
    let layout = openFour();
    layout = placeSession(layout, two);
    expect(layout.tabs).toEqual([one, two, three, four]);
    layout = closeSessionTab(layout, four);
    expect(activeSession(layout)).toBe(two);
    expect(layout.tabs).toEqual([one, two, three]);
    layout = closeSessionTab(layout, two);
    expect(activeSession(layout)).toBe(three);
    expect(layout.tabs).toEqual([one, three]);
  });

  it("keeps both pane assignments on mobile focus changes", () => {
    let layout = placeSession(base(), one);
    layout = toggleSessionSplit(layout);
    layout = focusSessionPane(layout, "secondary");
    expect(activeSession(layout)).toBe(one);
    layout = placeSession(layout, two);
    expect(activeSession(layout)).toBe(two);
    layout = focusSessionPane(layout, "primary");
    expect(activeSession(layout)).toBe(one);
    expect(layout.tabs).toEqual([one, two]);
    expect(layout.secondary).toBe(two);
    layout = placeSession(layout, two);
    expect(layout.focused).toBe("secondary");
    expect(layout.primary).toBe(one);
  });

  it("closes and reopens split while keeping the focused conversation and peer tab", () => {
    let layout = placeSession(
      toggleSessionSplit(placeSession(base(), one)),
      two,
      "secondary",
    );
    layout = toggleSessionSplit(layout);
    expect(layout.primary).toBe(two);
    expect(layout.secondary).toBe(one);
    expect(activeSession(layout)).toBe(two);
    layout = toggleSessionSplit(layout);
    expect(layout.secondary).toBe(one);
    expect(layout.tabs).toEqual([one, two]);
  });

  it("prunes revoked sessions and repairs their slot without duplicating the other pane", () => {
    let layout = placeSession(openFour(), one, "primary");
    layout = placeSession(layout, three, "secondary");
    layout = pruneSessionLayout(layout, new Set([one, four]));
    expect(layout.tabs).toEqual([one, four]);
    expect(layout.primary).toBe(one);
    expect(layout.secondary).toBe(four);
    expect(activeSession(layout)).toBe(four);
    layout = closeSessionTab(layout, four);
    expect(layout.primary).toBe(one);
    expect(layout.secondary).toBe("");
    expect(activeSession(layout)).toBe(one);
  });

  it("restores persisted split and percentages with a legacy migration fallback", () => {
    let source = toggleSessionSplit(placeSession(openFour(), two));
    source = focusSessionPane(source, "secondary");
    source = { ...source, sizes: paneSizes(650, 350) };
    const restored = readSessionLayout(JSON.stringify(source), "stale");
    expect(restored).toEqual(source);
    expect(restored.sizes).toEqual([65, 35]);
    expect(readSessionLayout(null, one).tabs).toEqual([one]);
    expect(readSessionLayout("invalid", two).primary).toBe(two);
    expect(
      readSessionLayout(JSON.stringify({ ...source, sizes: [99, 1] })).sizes,
    ).toEqual([75, 25]);
    expect(paneSizes(1e308, 1e308)).toEqual([50, 50]);
  });
});

it("gives same-titled searches and tabs distinct provider-scoped identities", () => {
  const projects: Project[] = [
    { id: "project", name: "Project", directory: "/project", workspaces: [] },
  ];
  const providers = [
    { id: "provider-v1", name: "OpenCode" },
    { id: "provider-v2", name: "OpenCode" },
  ] as Provider[];
  const session = {
    title: "Same title",
    project: "project",
    provider: "provider-v1",
  } as Session;
  expect(sessionTabName(session, projects, providers)).toContain("provider-v1");
  expect(
    sessionTabName(
      { ...session, provider: "provider-v2" },
      projects,
      providers,
    ),
  ).toContain("provider-v2");
  const task = {
    kind: "task" as const,
    title: "Same title",
    id: "shared",
    project: "project",
  };
  expect(
    navigationResultKey({ ...task, session: one, provider: session.provider }),
  ).not.toBe(
    navigationResultKey({ ...task, session: two, provider: "provider-v2" }),
  );
});
