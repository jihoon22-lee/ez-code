// The menu of a session. It is the same in the sidebar, at a tab, above the
// conversation and in the lists of 전체 프로젝트; only what stands on top depends
// on the place: opening the session, what its tab can do, or what can be done
// with the conversation. The chip of a sub-agent has a short one.
// Pure: state in, items out; the components supply the state and the actions.

import {
  AppWindow,
  Archive,
  ArchiveRestore,
  BarChart3,
  CalendarClock,
  ArrowLeftRight,
  CheckSquare,
  GitBranch,
  GitPullRequest,
  ListChecks,
  ListTodo,
  NotebookPen,
  Plus,
  Search,
  ShieldCheck,
  Columns2,
  CornerLeftUp,
  Copy,
  FolderGit2,
  GitFork,
  Locate,
  MessageSquare,
  Pencil,
  Pin,
  PinOff,
  SquareSplitHorizontal,
  Trash2,
  Users,
  Workflow,
  X,
  XSquare,
  PanelRightClose,
  ChevronsRight,
  CircleX,
  Shrink,
} from "lucide-react";
import type { MenuNode } from "../../ui/menu-model";
import type { PaneLayout } from "../pane-layout";
import { paneOf } from "../pane-layout";
import { SESSION_CONTROL_TERMS } from "../session-control-features";
import type { CompactionMenuState } from "../session-controls";
import { onlineProviders } from "../session-choice";
import type { Provider, Session, Workspace } from "../types";
import { isRunningStatus, pendingOf } from "../utils";
import { allowedSessionActions } from "../../store/session-actions";
import type { CollabAction } from "../../store/ui-store";
import type { ListedTask } from "../../store/work";
import type { AttentionItem } from "../types";
import { PANE_TERMS } from "../pane-terms";
import { clickShortcutLabel, shortcutLabel } from "../shortcuts";
import { conversationSubmenu, CONVERSATION_TERMS, type ConversationExportActions, type ConversationExportState } from "./conversation-menus";
import { buildWorkspaceMenu, type WorkspaceMenuActions } from "./project-menus";

const ICON = 13;

/** Why a session cannot be managed (renamed, branched, archived, deleted), if so. */
export function manageBlock(session: Session, provider: Provider | undefined): string | undefined {
  if (!provider) return "이 세션의 Provider를 찾을 수 없습니다";
  if (provider.capabilities?.manageSessions !== true) {
    return provider.capabilities?.reasons?.manageSessions ?? "이 Provider는 세션 관리를 지원하지 않습니다";
  }
  return undefined;
}

type ChangeAction = "change" | "fork" | "archive" | "delete";
const CHANGE_VERB: Record<ChangeAction, string> = {
  change: "바꿀",
  fork: "분기할",
  archive: "보관할",
  delete: "삭제할",
};

/**
 * Why a session cannot be branched, archived or deleted right now. Mirrors the
 * Daemon's `sessionIdleForChange`, which refuses these three while the session
 * executes, has requests waiting for an answer, or its request state cannot be
 * read. Renaming and restoring from the archive are not affected.
 * `subtreeRunning` adds sub-agents, which the Daemon does not check itself but
 * which archive and delete would cut off.
 */
export function sessionChangeBlock(
  session: Session,
  opts: { subtreeRunning?: boolean; subtree?: boolean; forms?: number; action?: ChangeAction } = {},
): string | undefined {
  if (isRunningStatus(session.status)) return `실행 중에는 ${CHANGE_VERB[opts.action ?? "change"]} 수 없습니다. 먼저 중단하세요`;
  if (opts.subtree && opts.subtreeRunning) return "서브에이전트가 실행 중입니다. 먼저 중단하세요";
  if (!session.attention.known) return "요청 상태를 확인할 수 없습니다";
  const waiting = pendingOf(session);
  if (waiting > 0) return `응답을 기다리는 요청이 ${waiting}건 있습니다. 먼저 응답하세요`;
  // The Daemon also refuses while an input form of the session waits for its answer.
  if ((opts.forms ?? 0) > 0) return `입력 양식 ${opts.forms}건이 응답을 기다립니다. 먼저 응답하세요`;
  return undefined;
}

/** Input forms (Surface requests) of `sessionKey` that still wait for an answer. */
export function pendingFormCount(attention: readonly AttentionItem[], sessionKey: string): number {
  return attention.reduce((n, item) => (item.kind === "form" && item.session === sessionKey ? n + 1 : n), 0);
}

/** Where a session's root tab sits in the layout. */
export interface Placement {
  /** Pane that has the root open, or null. */
  openIn: "left" | "right" | null;
  split: boolean;
  /** Tabs in the pane that has it open. */
  tabsInPane: number;
}

export function placementOf(layout: PaneLayout, rootKey: string): Placement {
  const openIn = paneOf(layout, rootKey);
  const pane = openIn === "right" ? layout.right : openIn === "left" ? layout.left : null;
  return { openIn, split: Boolean(layout.right), tabsInPane: pane?.tabs.length ?? 0 };
}

export interface SessionMenuState {
  session: Session;
  /** The menu is that of the session's row in the sidebar. */
  inList: boolean;
  /** The folder it works in. */
  workspace?: Workspace;
  provider?: Provider;
  providers: Provider[];
  /** A sub-agent session (it has a parent in the tree). */
  isChild: boolean;
  parent?: Session;
  pinned: boolean;
  /** Sub-agents directly under the session. */
  childCount: number;
  childrenExpanded: boolean;
  /** Any sub-agent in the subtree is running. */
  subtreeRunning: boolean;
  /** Pane placement of the session's root tab. */
  placement: Placement;
  /** The viewport has room for two panes. */
  splitAvailable: boolean;
  /** Input forms of the session that wait for an answer. */
  forms?: number;
  /** Whole-conversation copy and export of this session (its own conversation for a sub-agent). */
  conversation?: ConversationExportState;
  /** "대화 압축" (absent, or not offered, without the Daemon's route). */
  compaction?: CompactionMenuState;
  /** The open tasks the session has to do with, and others of its Project it could be given. */
  tasks?: { own: readonly MenuTask[]; others: readonly MenuTask[] };
}

export type MenuTask = Pick<ListedTask, "id" | "project" | "number" | "title">;

/** What the lists do with a session besides its own menu. */
export interface OpenActions {
  open: () => void;
  openBeside: () => void;
  moveToOtherPane: () => void;
  openParent: () => void;
}

export interface SessionMenuActions {
  togglePin: () => void;
  rename: () => void;
  fork: () => void;
  collaborate: (action: CollabAction) => void;
  toggleChildren: () => void;
  /** Shows its row in the sidebar. */
  reveal: () => void;
  /** Shows what it used, with its sub-agents. */
  usage: () => void;
  copyId: () => void;
  setArchived: (archived: boolean) => void;
  remove: () => void;
  conversation?: ConversationExportActions;
  /** Asks to compact the conversation (the question comes first). */
  compact?: () => void;
  /** "인계 노트 만들기": only for root sessions. */
  handOff?: () => void;
  /** "예약 만들기": only on a Daemon with scheduled prompts, and only for root sessions. */
  schedule?: () => void;
  workspace?: WorkspaceMenuActions;
  tasks?: {
    open: (task: MenuTask) => void;
    /** A new task that this session works on. */
    create: () => void;
    /** Makes the session the one that works on a task there is. */
    link: (task: MenuTask) => void;
  };
}

/** The "대화 복사·내보내기" submenu when the caller supplied its state and actions. */
function conversationGroup(state: ConversationExportState | undefined, actions: ConversationExportActions | undefined): MenuNode[] {
  return state && actions ? [conversationSubmenu(state, actions)] : [];
}

/** "대화 압축" when the Daemon offers it; disabled with the reason when it cannot run now. */
function compactionGroup(state: CompactionMenuState | undefined, compact: (() => void) | undefined): MenuNode[] {
  if (!state?.offered || !compact) return [];
  return [
    {
      id: "compact",
      label: SESSION_CONTROL_TERMS.compact,
      icon: <Shrink size={ICON} />,
      disabled: Boolean(state.reason),
      reason: state.reason,
      onSelect: compact,
    },
  ];
}

/** On top in a list: opening the session, in which pane, and that of the one that sent a sub-agent. */
export function openEntries(s: SessionMenuState, a: OpenActions): MenuNode[] {
  const out = [...paneEntries(s, a)];
  if (s.isChild && s.parent) {
    out.push({ id: "open-parent", label: "부모 세션으로 이동", icon: <CornerLeftUp size={ICON} />, onSelect: a.openParent });
  }
  return out;
}

function paneEntries(s: SessionMenuState, a: OpenActions): MenuNode[] {
  const out: MenuNode[] = [{ id: "open", label: "열기", icon: <MessageSquare size={ICON} />, onSelect: a.open }];
  if (!s.splitAvailable) return out;
  const { openIn, split, tabsInPane } = s.placement;
  // A sub-agent lives inside its root's tab: it can open beside only while
  // the root is not open yet.
  if (s.isChild && openIn !== null) return out;
  if (openIn === null) {
    out.push({ id: "open-beside", label: PANE_TERMS.openBeside, icon: <Columns2 size={ICON} />, shortcut: clickShortcutLabel(), onSelect: a.openBeside });
  } else if (split) {
    out.push({ id: "move-pane", label: PANE_TERMS.moveToOtherPane, icon: <ArrowLeftRight size={ICON} />, onSelect: a.moveToOtherPane });
  } else {
    out.push({
      id: "move-pane",
      label: PANE_TERMS.splitBeside,
      icon: <Columns2 size={ICON} />,
      disabled: tabsInPane < 2,
      reason: "열려 있는 탭이 하나뿐입니다",
      onSelect: a.moveToOtherPane,
    });
  }
  return out;
}

function collabMenu(s: SessionMenuState, a: SessionMenuActions): MenuNode {
  const online = onlineProviders(s.providers);
  const base = s.session.readOnlyReview
    ? "읽기 전용 리뷰 세션에서는 시작할 수 없습니다"
    : s.session.archived
      ? "보관된 세션은 먼저 복원하세요"
      : undefined;
  const none = online.length === 0 ? "실행 중인 Provider가 없습니다" : undefined;
  const reviewable = online.some((p) => p.capabilities?.readOnlyGitReview);
  const item = (id: CollabAction, label: string, blocked?: string): MenuNode => ({
    id: `collab-${id}`,
    label,
    disabled: Boolean(base || blocked),
    // A disabled group says why once, on its own row.
    reason: base ? undefined : blocked,
    onSelect: () => a.collaborate(id),
  });
  return {
    id: "collab",
    label: "협업",
    icon: <Users size={ICON} />,
    disabled: Boolean(base),
    reason: base,
    items: [
      item("review", "Git 변경 리뷰", none ?? (reviewable ? undefined : "읽기 전용 Git 리뷰를 지원하는 Provider가 없습니다")),
      item("compare", "같은 질문 비교", none),
      item("handoff", "세션 이어가기", none),
    ],
  };
}

function pinEntry(s: SessionMenuState, a: SessionMenuActions): MenuNode {
  return {
    id: "pin",
    label: s.pinned ? "고정 해제" : "상단 고정",
    icon: s.pinned ? <PinOff size={ICON} /> : <Pin size={ICON} />,
    disabled: Boolean(s.session.archived),
    reason: "보관된 세션은 고정할 수 없습니다",
    onSelect: a.togglePin,
  };
}

/** `head`: what stands on top where the menu is shown (openEntries, tabEntries, titleEntries). */
export function buildSessionMenu(s: SessionMenuState, a: SessionMenuActions, head: MenuNode[]): MenuNode[] {
  const { session } = s;
  const allowed = new Set(allowedSessionActions(s.isChild));
  const block = manageBlock(session, s.provider);
  const items: MenuNode[] = [...head];

  items.push("separator");
  if (allowed.has("pin")) items.push(pinEntry(s, a));
  if (allowed.has("rename")) items.push(renameEntry(s, a.rename));
  if (allowed.has("fork")) {
    const forkBlock =
      block ??
      (s.provider?.capabilities.sessionFork === false ? "이 CLI는 세션 분기를 지원하지 않습니다" : undefined) ??
      (session.readOnlyReview ? "읽기 전용 리뷰 세션은 분기할 수 없습니다" : session.archived ? "보관된 세션은 먼저 복원하세요" : sessionChangeBlock(session, { forms: s.forms, action: "fork" }));
    items.push({ id: "fork", label: "세션 분기", icon: <GitFork size={ICON} />, disabled: Boolean(forkBlock), reason: forkBlock, onSelect: a.fork });
  }
  items.push(collabMenu(s, a));
  if (!s.isChild && s.tasks && a.tasks) items.push(taskMenu(session, s.tasks, a.tasks));
  if (!s.isChild && a.handOff) items.push(handOffEntry(session, a.handOff));
  if (!s.isChild && a.schedule) items.push(scheduleEntry(session, a.schedule));
  if (!s.isChild && s.workspace && a.workspace) items.push(workspaceMenu(s.workspace, s.providers, a.workspace));
  items.push("separator");
  if (!s.inList) items.push({ id: "reveal", label: "사이드바에서 보기", icon: <Locate size={ICON} />, onSelect: a.reveal });
  else if (s.childCount > 0) {
    items.push({
      id: "toggle-children",
      label: s.childrenExpanded ? "서브에이전트 접기" : "서브에이전트 펼치기",
      icon: <Workflow size={ICON} />,
      onSelect: a.toggleChildren,
    });
  }
  items.push(...conversationGroup(s.conversation, a.conversation));
  items.push(...compactionGroup(s.compaction, a.compact));
  items.push(
    { id: "usage", label: "사용량", icon: <BarChart3 size={ICON} />, onSelect: a.usage },
    { id: "copy-id", label: "세션 ID 복사", icon: <Copy size={ICON} />, onSelect: a.copyId },
  );
  if (allowed.has("archive")) items.push(archiveEntry(s, a, block));
  if (allowed.has("delete")) {
    const deleteBlock =
      block ??
      (s.provider?.capabilities.sessionDelete === false
        ? s.provider.capabilities.reasons.sessionDelete || "이 CLI는 세션 삭제를 지원하지 않습니다. 보관하거나 CLI에서 직접 삭제하세요"
        : undefined) ??
      sessionChangeBlock(session, { subtreeRunning: s.subtreeRunning, subtree: true, forms: s.forms, action: "delete" });
    items.push("separator", {
      id: "delete",
      label: "세션 영구 삭제",
      icon: <Trash2 size={ICON} />,
      danger: true,
      disabled: Boolean(deleteBlock),
      reason: deleteBlock,
      onSelect: a.remove,
    });
  }
  return items;
}

/** What can be done in the folder of the session, which the first line names. */
function workspaceMenu(workspace: Workspace, providers: Provider[], a: WorkspaceMenuActions): MenuNode {
  return {
    id: "workspace",
    label: "작업 경로",
    icon: <FolderGit2 size={ICON} />,
    items: [{ groupLabel: workspace.directory }, ...buildWorkspaceMenu({ workspace, canStartSession: onlineProviders(providers).length > 0 }, a)],
  };
}

const taskEntry = (id: string, task: MenuTask, run: (task: MenuTask) => void): MenuNode => ({
  id: `${id}-${task.number}`,
  label: `#${task.number} ${task.title}`,
  onSelect: () => run(task),
});

function taskMenu(session: Session, tasks: NonNullable<SessionMenuState["tasks"]>, a: NonNullable<SessionMenuActions["tasks"]>): MenuNode {
  const reason = notGivable(session, "읽기 전용 리뷰 세션에는 작업을 맡길 수 없습니다");
  const own = tasks.own.map((t) => taskEntry("task", t, a.open));
  return {
    id: "tasks",
    label: "작업",
    icon: <ListTodo size={ICON} />,
    // What the session has can be looked at all the same.
    disabled: Boolean(reason) && own.length === 0,
    reason: own.length ? undefined : reason,
    items: [
      ...own,
      "separator",
      { id: "task-new", label: "이 대화로 작업 만들기…", icon: <Plus size={ICON} />, disabled: Boolean(reason), reason: own.length ? reason : undefined, onSelect: a.create },
      ...(reason ? [] : [{ groupLabel: "이 대화가 하는 작업으로 연결" }, ...tasks.others.map((t) => taskEntry("task-link", t, a.link))]),
    ],
  };
}

/** Why nothing can be sent to a session later on, if so. */
function notGivable(session: Session, review: string): string | undefined {
  return session.readOnlyReview ? review : session.archived ? "보관된 세션은 먼저 복원하세요" : undefined;
}

/** Writes down where its work stands, for another session to go on with. */
function handOffEntry(session: Session, onSelect: () => void): MenuNode {
  const reason = notGivable(session, "읽기 전용 리뷰 세션에는 인계할 일이 없습니다");
  return { id: "hand-off", label: "인계 노트 만들기…", icon: <NotebookPen size={ICON} />, disabled: Boolean(reason), reason, onSelect };
}

/** Opens the schedules screen with a new schedule for this session. */
export function scheduleEntry(session: Session, onSelect: () => void): MenuNode {
  const reason = notGivable(session, "읽기 전용 리뷰 세션에는 예약할 수 없습니다");
  return { id: "schedule", label: "예약 만들기", icon: <CalendarClock size={ICON} />, disabled: Boolean(reason), reason, onSelect };
}

/** A name takes nothing from a run or from a request that waits, so it can change at any time. */
function renameEntry(s: { session: Session; provider?: Provider }, onSelect: () => void): MenuNode {
  const reason = manageBlock(s.session, s.provider);
  return { id: "rename", label: "이름 변경", icon: <Pencil size={ICON} />, disabled: Boolean(reason), reason, onSelect };
}

function archiveEntry(s: SessionMenuState, a: Pick<SessionMenuActions, "setArchived">, block: string | undefined): MenuNode {
  const archived = Boolean(s.session.archived);
  // Restoring is allowed while busy; archiving is not.
  const reason = block ?? (archived ? undefined : sessionChangeBlock(s.session, { subtreeRunning: s.subtreeRunning, subtree: true, forms: s.forms, action: "archive" }));
  return {
    id: "archive",
    label: archived ? "보관 해제" : "보관함으로 이동",
    icon: archived ? <ArchiveRestore size={ICON} /> : <Archive size={ICON} />,
    disabled: Boolean(reason),
    reason,
    onSelect: () => a.setArchived(!archived),
  };
}

/** Where a tab stands. */
export interface TabPlace {
  key: string;
  /** Tab keys of the strip in order (both panes on mobile). */
  tabKeys: string[];
  split: boolean;
  /** Mobile has no split. */
  splitAvailable: boolean;
  /** A session could open beside this single tab. */
  canSplitCandidate: boolean;
}

export interface TabActions {
  close: () => void;
  closeOthers: () => void;
  closeRight: () => void;
  closeAll: () => void;
  moveToOtherPane: () => void;
  splitBeside: () => void;
  closePane: () => void;
}

const closeTab = (a: TabActions): MenuNode => ({ id: "close", label: "탭 닫기", icon: <X size={ICON} />, onSelect: a.close });

/** Closing more than this tab. On a phone they stand below the list of the tabs. */
export function closeMoreTabs(t: TabPlace, a: TabActions): MenuNode[] {
  return [
    { id: "close-others", label: "다른 탭 닫기", icon: <XSquare size={ICON} />, disabled: t.tabKeys.length < 2, reason: "열려 있는 탭이 하나뿐입니다", onSelect: a.closeOthers },
    { id: "close-all", label: t.split ? PANE_TERMS.closePaneTabs : PANE_TERMS.closeAllTabs, icon: <CircleX size={ICON} />, onSelect: a.closeAll },
  ];
}

/** On top at a tab: closing it and others, and the split. */
export function tabEntries(t: TabPlace, a: TabActions): MenuNode[] {
  const at = t.tabKeys.indexOf(t.key);
  const [others, all] = closeMoreTabs(t, a);
  const items: MenuNode[] = [
    closeTab(a),
    others,
    { id: "close-right", label: "오른쪽 탭 닫기", icon: <ChevronsRight size={ICON} />, disabled: at < 0 || at >= t.tabKeys.length - 1, reason: "오른쪽에 탭이 없습니다", onSelect: a.closeRight },
    all,
  ];
  if (t.splitAvailable) {
    items.push("separator");
    if (t.split) {
      items.push(
        { id: "move-pane", label: PANE_TERMS.moveToOtherPane, icon: <ArrowLeftRight size={ICON} />, onSelect: a.moveToOtherPane },
        { id: "close-pane", label: PANE_TERMS.closeSplit, icon: <PanelRightClose size={ICON} />, onSelect: a.closePane },
      );
    } else {
      const only = t.tabKeys.length < 2;
      items.push({
        id: "split",
        label: PANE_TERMS.splitBeside,
        icon: <SquareSplitHorizontal size={ICON} />,
        // ⌘\ opens the split candidate, which is what this does with a single tab.
        shortcut: only ? shortcutLabel("\\") : undefined,
        disabled: only && !t.canSplitCandidate,
        reason: "옆에 열 다른 세션이 없습니다",
        onSelect: only ? a.splitBeside : a.moveToOtherPane,
      });
    }
  }
  return items;
}

/** The tab of the conversation in the menu above it. A phone has the rest where it lists the tabs. */
export function titleTabEntries(t: TabPlace, a: TabActions): MenuNode[] {
  return t.splitAvailable ? [{ id: "tab", label: "탭", icon: <AppWindow size={ICON} />, items: tabEntries(t, a) }] : [closeTab(a)];
}

/** What the conversation on screen is at. */
export interface TitleState {
  planOpen: boolean;
  /** What is still to do, on the user's own list and in the agent's plan. */
  left: number;
  selecting: boolean;
  /** The Provider keeps the conversation as a tree. */
  tree: boolean;
  /** What was allowed for this session alone, as older versions did. */
  grants: number;
  /** How far the work in its folder is, where the line has no room for that. */
  step?: { label: string; detail: string };
}

export interface TitleActions {
  search: () => void;
  /** Shows the plan, or puts it away. */
  plan: () => void;
  /** Begins to select messages, or ends it. */
  select: () => void;
  tree: () => void;
  grants: () => void;
  step?: () => void;
}

/** On top above the conversation: what is done with it here. */
export function titleEntries(t: TitleState, a: TitleActions): MenuNode[] {
  const { selectMode } = CONVERSATION_TERMS;
  const items: MenuNode[] = [
    ...(t.step && a.step ? [{ id: "step", label: t.step.label, detail: t.step.detail, icon: <GitPullRequest size={ICON} />, onSelect: a.step }, "separator" as const] : []),
    { id: "search", label: "대화 내 검색", icon: <Search size={ICON} />, shortcut: shortcutLabel("F"), onSelect: a.search },
    { id: "plan", label: t.planOpen ? "계획 접기" : t.left ? `계획 보기 (${t.left}개 남음)` : "계획 보기", icon: <CheckSquare size={ICON} />, onSelect: a.plan },
    { id: "select", label: t.selecting ? `${selectMode} 끝내기` : `${selectMode}…`, icon: <ListChecks size={ICON} />, onSelect: a.select },
  ];
  if (t.tree) items.push({ id: "tree", label: "세션 분기 트리", icon: <GitBranch size={ICON} />, onSelect: a.tree });
  if (t.grants) items.push({ id: "grants", label: `이전 방식의 허용 ${t.grants}개`, icon: <ShieldCheck size={ICON} />, onSelect: a.grants });
  return items;
}

export interface ChipMenuState {
  /** The sub-agent session, or the root for the "메인" chip. */
  session: Session;
  provider?: Provider;
  isMain: boolean;
  selected: boolean;
  conversation?: ConversationExportState;
}

export interface ChipMenuActions {
  open: () => void;
  rename: () => void;
  copyId: () => void;
  conversation?: ConversationExportActions;
}

/** Sub-agent chip in a pane. It cannot open beside: the root already is in a pane. */
export function buildChipMenu(c: ChipMenuState, a: ChipMenuActions): MenuNode[] {
  return [
    // The open conversation keeps its entry enabled; the hint says where you are.
    { id: "open", label: c.isMain ? "메인 대화 열기" : "열기", icon: <MessageSquare size={ICON} />, current: c.selected, shortcut: c.selected ? "보는 중" : undefined, onSelect: a.open },
    ...(c.isMain ? [] : [renameEntry(c, a.rename)]),
    "separator" as const,
    ...conversationGroup(c.conversation, a.conversation),
    { id: "copy-id", label: "세션 ID 복사", icon: <Copy size={ICON} />, onSelect: a.copyId },
  ];
}
