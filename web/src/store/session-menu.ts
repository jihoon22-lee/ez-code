// What a session's menu is made of, read from the stores when the menu opens.
// A row hands over only the key of its session, so it does not draw again
// because something changed that only its menu tells.
import { copyText } from "../lib/clipboard";
import { conversationExportActions, conversationExportState } from "../lib/conversation-actions";
import {
  buildSessionMenu,
  openEntries,
  pendingFormCount,
  placementOf,
  type OpenActions,
  type SessionMenuActions,
  type SessionMenuState,
} from "../lib/menus/session-menus";
import { askCompaction, compactionMenuState } from "../lib/session-controls";
import { getSessionForest } from "../lib/session-forest";
import { isRunningStatus } from "../lib/utils";
import { isOpen } from "../lib/work";
import type { MenuNode } from "../ui/menu-model";
import { useAppStore } from "./app-store";
import { workspaceMenuActions } from "./project-menu";
import { forkSession, setSessionArchived } from "./session-actions";
import type { MenuPlace } from "./ui/dialogs";
import { useUI } from "./ui-store";
import { useWorkStore } from "./work";
import { giveSessionTask } from "./work-actions";

/** Tasks a menu lists to connect a session with, those changed last. On a phone the list stands in the menu itself. */
const TASKS = { wide: 8, narrow: 3 };

/** The menu of a session in a list; empty when the session is gone. */
export function sessionMenu(key: string, place: "list" | "overview", splitAvailable: boolean): MenuNode[] {
  const state = sessionMenuState(key, place, splitAvailable);
  if (!state) return [];
  const actions = sessionMenuActions(key, place);
  return buildSessionMenu(state, actions, openEntries(state, actions));
}

/** Nothing when the session is gone. `splitAvailable`: the viewport has room for two panes. */
export function sessionMenuState(key: string, place: MenuPlace, splitAvailable: boolean): SessionMenuState | undefined {
  const { sessionsByKey, listed, projects, providers, attention } = useAppStore.getState();
  const { pinnedSessions, expandedSessions, layout } = useUI.getState();
  const session = sessionsByKey[key];
  if (!session) return undefined;
  const forest = getSessionForest(listed);
  const parentKey = forest.parentOf.get(key);
  return {
    session,
    inList: place === "list",
    workspace: projects.find((p) => p.id === session.project)?.workspaces.find((w) => w.id === session.workspace),
    provider: providers.find((p) => p.id === session.provider),
    providers,
    isChild: parentKey !== undefined,
    parent: parentKey === undefined ? undefined : sessionsByKey[parentKey],
    pinned: Boolean(pinnedSessions[key]),
    childCount: (forest.children.get(key) ?? []).length,
    childrenExpanded: Boolean(expandedSessions[key]),
    subtreeRunning: forest.descendants(key).some((d) => isRunningStatus(sessionsByKey[d.session.key]?.status)),
    placement: placementOf(layout, forest.rootOf(key)),
    splitAvailable,
    forms: pendingFormCount(attention, key),
    conversation: conversationExportState(key),
    compaction: compactionMenuState(key),
    tasks: sessionTasks(key, session.project, splitAvailable ? TASKS.wide : TASKS.narrow),
  };
}

function sessionTasks(key: string, project: string, most: number): SessionMenuState["tasks"] {
  const { bySession, projects } = useWorkStore.getState();
  const own = (bySession[key] ?? []).filter(isOpen);
  const others = (projects[project]?.tasks ?? []).filter((t) => (t.status === "todo" || t.status === "doing" || t.status === "review") && !own.some((o) => o.id === t.id));
  // Under the session's own Project, also where another registration of the repository lists them.
  return { own, others: others.sort((a, b) => b.updated - a.updated).slice(0, most).map((t) => ({ ...t, project })) };
}

/** What the entries do. Renaming and deleting go on in a dialog, which gives the focus back to the session's row at `place`. */
export function sessionMenuActions(key: string, place: MenuPlace): SessionMenuActions & OpenActions {
  const ui = useUI.getState();
  const { sessionsByKey, listed, projects } = useAppStore.getState();
  const session = sessionsByKey[key];
  const workspace = projects.find((p) => p.id === session.project)?.workspaces.find((w) => w.id === session.workspace);
  const forest = getSessionForest(listed);
  const parentKey = forest.parentOf.get(key);
  return {
    open: () => ui.openSession(key),
    openBeside: () => ui.openSession(key, "other"),
    moveToOtherPane: () => ui.moveTabToOtherPane(forest.rootOf(key)),
    openParent: () => parentKey !== undefined && ui.openSession(parentKey),
    togglePin: () => ui.togglePinSession(key),
    rename: () => ui.setSessionDialog({ kind: "rename", session: key, from: place }),
    remove: () => ui.setSessionDialog({ kind: "delete", session: key, from: place }),
    fork: () => void forkSession(session),
    collaborate: (action) => ui.setCollaborateSessionKey(key, action),
    toggleChildren: () => ui.toggleSessionExpanded(key),
    reveal: () => ui.revealInSidebar(key),
    usage: () => ui.openUsage({ session: key }),
    copyId: () => void copyText(session.native, "세션 ID를"),
    setArchived: (archived) => void setSessionArchived(session, archived),
    conversation: conversationExportActions(key, session.storageScope ?? ""),
    compact: () => askCompaction(key),
    handOff: () => ui.setWorkDialog({ kind: "handoff", session: key }),
    schedule: () => ui.openSchedules(key),
    workspace: workspace && workspaceMenuActions(session.project, workspace),
    tasks: {
      open: ({ project, id }) => ui.openWork(undefined, { kind: "task", project, id }),
      create: () =>
        ui.setWorkDialog({
          kind: "new",
          project: session.project,
          draft: { title: session.title, links: [{ kind: "session", target: key, label: session.title, role: "assigned" }] },
        }),
      link: (task) => void giveSessionTask(task, session),
    },
  };
}
