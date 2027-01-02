// The address of every screen: a query on "/", as in `/?session=<key>` or
// `/?view=work&tab=board`. Not a path: after a rollback the older Gateway would
// answer 404 for one, while it opens the app for any query, and knows
// `?session=` itself.
//
// An address holds IDs and nothing else. It goes into the browser's history,
// which may be shared between devices: no title, folder or search text.
import { focusedView } from "../lib/pane-layout";
import { PROJECT_PARTS, SETTINGS_PARTS, type ProjectPart, type SettingsPart } from "../lib/settings-parts";
import type { UsageScope } from "./ui/screen";
import type { UIState } from "./ui/state";
import type { WorkItem, WorkTab } from "./ui/work";

export type Route =
  | { view: "overview" | "running" | "attention" | "review" | "schedules" | "diagnostics" }
  | { view: "session"; session: string }
  | { view: "new"; project?: string; workspace?: string }
  | { view: "work"; tab: WorkTab; item?: WorkItem }
  | ({ view: "usage" } & UsageScope)
  | { view: "providers"; provider?: string }
  | { view: "settings"; part?: SettingsPart }
  | { view: "project"; project: string; part?: ProjectPart };

/** What of the UI state says which screen it is. */
export type Screen = Pick<UIState, "mainView" | "collection" | "layout" | "draftProjectId" | "draftWorkspaceId" | "workTab" | "workItem" | "usageOf" | "providerShown" | "settingsPart" | "projectShown">;

/** A note that is being written has no ID yet. */
const NEW_NOTE = "new";
/** No ID is longer. What is, was not written here. */
const LONGEST = 256;

/** The screen that is shown; null while there is none to speak of (the session view before its tabs are known). */
export function routeOf(ui: Screen): Route | null {
  switch (ui.mainView) {
    case "session": {
      const session = focusedView(ui.layout);
      return session ? { view: "session", session } : null;
    }
    case "draft":
      return { view: "new", project: ui.draftProjectId, workspace: ui.draftWorkspaceId };
    case "collection":
      return { view: ui.collection };
    case "work":
      return { view: "work", tab: ui.workTab, item: ui.workItem ?? undefined };
    case "usage":
      return { view: "usage", ...ui.usageOf };
    case "providers":
      return { view: "providers", provider: ui.providerShown.id || undefined };
    case "settings":
      return { view: "settings", part: ui.settingsPart || undefined };
    case "project":
      return { view: "project", project: ui.projectShown.id, part: ui.projectShown.part || undefined };
    default:
      return { view: ui.mainView };
  }
}

/** Always in the same order, so that two addresses of one screen are equal. */
export function addressOf(route: Route): string {
  const parts: string[] = [];
  const add = (name: string, value: string | undefined) => value && parts.push(`${name}=${encodeURIComponent(value)}`);
  if (route.view !== "session") add("view", route.view);
  switch (route.view) {
    case "session":
      add("session", route.session);
      break;
    case "new":
      add("project", route.project);
      add("workspace", route.workspace);
      break;
    case "work":
      add("tab", route.tab === "list" ? "" : route.tab);
      add("project", route.item?.project);
      if (route.item) add(route.item.kind, route.item.id || NEW_NOTE);
      break;
    case "usage":
      // Not "session", which an older version would open.
      add("of", route.session);
      if (!route.session) route.projects.forEach((project) => add("project", project));
      if (route.budget) add("budget", "1");
      break;
    case "providers":
      add("provider", route.provider);
      break;
    case "settings":
      add("part", route.part);
      break;
    case "project":
      add("project", route.project);
      add("part", route.part);
  }
  return `/?${parts.join("&")}`;
}

/** The screen an address asks for; null when it names none, or one that this version does not know. */
export function parseRoute(href: string): Route | null {
  let query: URLSearchParams;
  try {
    query = new URL(href, "http://localhost").searchParams;
  } catch {
    return null;
  }
  const ids = (name: string) => query.getAll(name).map((value) => value.trim()).filter((value) => value && value.length <= LONGEST);
  const id = (name: string): string | undefined => ids(name)[0];
  const view = query.get("view");
  const session = id("session");
  if (!view) return session ? { view: "session", session } : null;
  switch (view) {
    case "overview":
    case "running":
    case "attention":
    case "review":
    case "schedules":
    case "diagnostics":
      return { view };
    case "new":
      return { view, project: id("project"), workspace: id("workspace") };
    case "work":
      return { view, tab: TABS.find((tab) => tab === query.get("tab")) ?? "list", item: workItem(id("project"), id("task"), id("note")) };
    case "usage": {
      const of = id("of");
      return { view, session: of, projects: of ? [] : ids("project"), budget: query.get("budget") === "1" || undefined };
    }
    case "providers":
      return { view, provider: id("provider") };
    case "settings":
      return { view, part: SETTINGS_PARTS.find((part) => part === query.get("part")) };
    case "project": {
      const project = id("project");
      return project ? { view, project, part: PROJECT_PARTS.find((part) => part === query.get("part")) } : null;
    }
    default:
      return null;
  }
}

const TABS: WorkTab[] = ["list", "board", "calendar", "notes"];

function workItem(project: string | undefined, task: string | undefined, note: string | undefined): WorkItem | undefined {
  if (!project) return undefined;
  if (task) return { kind: "task", project, id: task };
  return note ? { kind: "note", project, id: note === NEW_NOTE ? "" : note } : undefined;
}
