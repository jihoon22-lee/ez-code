import { describe, expect, it } from "vitest";
import { EMPTY_LAYOUT, openTab } from "../lib/pane-layout";
import { addressOf, parseRoute, routeOf, type Route, type Screen } from "./route";

const screen = (over: Partial<Screen> = {}): Screen => ({
  mainView: "overview",
  collection: "running",
  layout: EMPTY_LAYOUT,
  draftProjectId: "",
  draftWorkspaceId: "",
  workTab: "list",
  workItem: null,
  usageOf: { projects: [] },
  providerShown: { id: "" },
  settingsPart: "",
  projectShown: { id: "", part: "" },
  ...over,
});
const open = (key: string) => openTab(EMPTY_LAYOUT, key);

// The screen, its address, and what that says again.
const SCREENS: [string, Partial<Screen>, string][] = [
  ["전체 프로젝트", {}, "/?view=overview"],
  ["a collection", { mainView: "collection", collection: "attention" }, "/?view=attention"],
  ["a session", { mainView: "session", layout: open("oc 2~ses/1?&") }, "/?session=oc%202~ses%2F1%3F%26"],
  ["a new session", { mainView: "draft" }, "/?view=new"],
  ["a new session in a folder", { mainView: "draft", draftProjectId: "p", draftWorkspaceId: "w" }, "/?view=new&project=p&workspace=w"],
  ["the work", { mainView: "work" }, "/?view=work"],
  ["a board", { mainView: "work", workTab: "board" }, "/?view=work&tab=board"],
  ["a task", { mainView: "work", workTab: "calendar", workItem: { kind: "task", project: "p", id: "3" } }, "/?view=work&tab=calendar&project=p&task=3"],
  ["a note", { mainView: "work", workTab: "notes", workItem: { kind: "note", project: "p", id: "n" } }, "/?view=work&tab=notes&project=p&note=n"],
  ["a note that is being written", { mainView: "work", workTab: "notes", workItem: { kind: "note", project: "p", id: "" } }, "/?view=work&tab=notes&project=p&note=new"],
  ["the schedules", { mainView: "schedules" }, "/?view=schedules"],
  ["the usage", { mainView: "usage" }, "/?view=usage"],
  ["the usage of a session", { mainView: "usage", usageOf: { session: "oc~a", projects: [] } }, "/?view=usage&of=oc~a"],
  ["the usage of two Projects, about the budget", { mainView: "usage", usageOf: { projects: ["p", "q"], budget: true } }, "/?view=usage&project=p&project=q&budget=1"],
  ["the diagnostics", { mainView: "diagnostics" }, "/?view=diagnostics"],
  ["the Providers", { mainView: "providers" }, "/?view=providers"],
  ["a Provider", { mainView: "providers", providerShown: { id: "oc 2" } }, "/?view=providers&provider=oc%202"],
  ["the settings", { mainView: "settings" }, "/?view=settings"],
  ["a part of the settings", { mainView: "settings", settingsPart: "notify" }, "/?view=settings&part=notify"],
  ["the settings of a Project", { mainView: "project", projectShown: { id: "p", part: "" } }, "/?view=project&project=p"],
  ["a part of those", { mainView: "project", projectShown: { id: "p", part: "access" } }, "/?view=project&project=p&part=access"],
];

describe("the address of a screen", () => {
  it.each(SCREENS)("%s", (_, shown, address) => {
    const route = routeOf(screen(shown))!;
    expect(addressOf(route)).toBe(address);
    expect(addressOf(parseRoute(`http://localhost:5173${address}`)!)).toBe(address);
  });

  it("is that of the sub-agent that shows in its tab", () => {
    const layout = openTab(EMPTY_LAYOUT, "oc~a", { child: "oc~a-sub" });
    expect(routeOf(screen({ mainView: "session", layout }))).toEqual({ view: "session", session: "oc~a-sub" });
  });

  it("is none for a session view that has no session yet", () => {
    expect(routeOf(screen({ mainView: "session" }))).toBeNull();
  });

  it("holds IDs only: no filter of the work, which is the user's own", () => {
    expect(addressOf(routeOf(screen({ mainView: "work", workTab: "board" }))!)).not.toContain("project");
  });
});

describe("an address from elsewhere", () => {
  const parse = (query: string) => parseRoute(`http://localhost:5173/${query}`);

  it.each<[string, Route | null]>([
    ["", null],
    ["?x=1", null],
    ["?view=", null],
    // A later version may have written it.
    ["?view=later", null],
    ["?session=", null],
    ["?session=%20oc~a%20", { view: "session", session: "oc~a" }],
    ["?y=2&session=oc~a#top", { view: "session", session: "oc~a" }],
    ["?view=work&tab=later", { view: "work", tab: "list", item: undefined }],
    ["?view=work&task=3", { view: "work", tab: "list", item: undefined }],
    ["?view=work&project=p", { view: "work", tab: "list", item: undefined }],
    ["?view=new&workspace=w", { view: "new", project: undefined, workspace: "w" }],
    // A session is counted whatever its Project is.
    ["?view=usage&project=p&of=oc~a", { view: "usage", session: "oc~a", projects: [] }],
    ["?view=usage&project=&project=%20p&budget=yes", { view: "usage", projects: ["p"] }],
    ["?view=settings&part=later", { view: "settings", part: undefined }],
    // Each kind of settings has parts of its own.
    ["?view=project&project=p&part=display", { view: "project", project: "p", part: undefined }],
    ["?view=project&part=access", null],
  ])("%s", (query, route) => {
    expect(parse(query)).toEqual(route);
  });

  it("with an ID longer than any is as without it", () => {
    expect(parse(`?session=${"a".repeat(257)}`)).toBeNull();
    expect(parse(`?session=${"a".repeat(256)}`)).not.toBeNull();
    expect(parse(`?view=new&project=${"a".repeat(300)}`)).toEqual({ view: "new", project: undefined, workspace: undefined });
  });

  it("that is none at all", () => {
    expect(parseRoute("http://")).toBeNull();
  });
});
