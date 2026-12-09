// Menu builders for sessions: sidebar rows (root and sub-agent), pane tabs,
// sub-agent chips and dashboard cards. Pure: state in, items out; the
// components supply the state and the actions.

import {
  Archive,
  ArchiveRestore,
  ArrowLeftRight,
  Columns2,
  CornerLeftUp,
  Copy,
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
  Eraser,
} from "lucide-react";
import type { MenuNode } from "../../ui/menu-model";
import type { PaneLayout } from "../pane-layout";
import { paneOf } from "../pane-layout";
import { isLiveRunning } from "../session-forest";
import type { Provider, Session } from "../types";
import { allowedSessionActions } from "../../store/session-actions";
import type { CollabAction } from "../../store/ui-store";

const ICON = 13;

/** Why a session cannot be managed (renamed, branched, archived, deleted), if so. */
export function manageBlock(session: Session, provider: Provider | undefined): string | undefined {
  if (!provider) return "이 세션의 Provider를 찾을 수 없습니다";
  if (provider.capabilities?.manageSessions !== true) {
    return provider.capabilities?.reasons?.manageSessions ?? "이 Provider는 세션 관리를 지원하지 않습니다";
  }
  if (session.offline) return "Provider가 오프라인입니다";
  return undefined;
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
}

export interface SessionMenuActions {
  open: () => void;
  openBeside: () => void;
  moveToOtherPane: () => void;
  openParent: () => void;
  togglePin: () => void;
  rename: () => void;
  fork: () => void;
  collaborate: (action: CollabAction) => void;
  toggleChildren: () => void;
  copyId: () => void;
  setArchived: (archived: boolean) => void;
  remove: () => void;
}

/** "열기" and where to open it beside: the pane entries shared by every session menu. */
function paneEntries(s: SessionMenuState, a: Pick<SessionMenuActions, "open" | "openBeside" | "moveToOtherPane">): MenuNode[] {
  const out: MenuNode[] = [{ id: "open", label: "열기", icon: <MessageSquare size={ICON} />, onSelect: a.open }];
  if (!s.splitAvailable) return out;
  const { openIn, split, tabsInPane } = s.placement;
  // A sub-agent lives inside its root's tab: it can open beside only while
  // the root is not open yet.
  if (s.isChild && openIn !== null) return out;
  if (openIn === null) {
    out.push({ id: "open-beside", label: "옆 분할에서 열기", icon: <Columns2 size={ICON} />, shortcut: "⌘클릭", onSelect: a.openBeside });
  } else if (split) {
    out.push({ id: "move-pane", label: "반대 패널로 이동", icon: <ArrowLeftRight size={ICON} />, onSelect: a.moveToOtherPane });
  } else {
    out.push({
      id: "move-pane",
      label: "옆 분할로 이동",
      icon: <Columns2 size={ICON} />,
      disabled: tabsInPane < 2,
      reason: "열려 있는 탭이 하나뿐입니다",
      onSelect: a.moveToOtherPane,
    });
  }
  return out;
}

function collabMenu(s: SessionMenuState, a: SessionMenuActions): MenuNode {
  const online = s.providers.filter((p) => p.lifecycle === "running" && p.health?.api);
  const base = s.session.readOnlyReview
    ? "읽기 전용 리뷰 세션에서는 시작할 수 없습니다"
    : s.session.archived
      ? "보관된 세션은 먼저 복원하세요"
      : s.session.offline
        ? "Provider가 오프라인입니다"
        : undefined;
  const none = online.length === 0 ? "실행 중인 Provider가 없습니다" : undefined;
  const reviewable = online.some((p) => p.capabilities?.readOnlyGitReview);
  const item = (id: CollabAction, label: string, blocked?: string): MenuNode => ({
    id: `collab-${id}`,
    label,
    disabled: Boolean(base || blocked),
    reason: base ?? blocked,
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

function pinEntry(s: SessionMenuState, a: Pick<SessionMenuActions, "togglePin">): MenuNode {
  return {
    id: "pin",
    label: s.pinned ? "고정 해제" : "상단 고정",
    icon: s.pinned ? <PinOff size={ICON} /> : <Pin size={ICON} />,
    disabled: Boolean(s.session.archived),
    reason: "보관된 세션은 고정할 수 없습니다",
    onSelect: a.togglePin,
  };
}

/** Dashboard session card and "응답 필요" row: open, beside, pin, archive. */
export function buildDashboardSessionMenu(
  s: SessionMenuState,
  a: Pick<SessionMenuActions, "open" | "openBeside" | "moveToOtherPane" | "openParent" | "togglePin" | "setArchived">,
): MenuNode[] {
  const running = isLiveRunning(s.session) || s.subtreeRunning;
  const items: MenuNode[] = paneEntries(s, a);
  if (s.isChild && s.parent) {
    items.push({ id: "open-parent", label: "부모 세션으로 이동", icon: <CornerLeftUp size={ICON} />, onSelect: a.openParent });
  }
  items.push("separator");
  // A sub-agent is pinned and archived with its parent, not on its own.
  if (!s.isChild) items.push(pinEntry(s, a), archiveEntry(s, a, manageBlock(s.session, s.provider), running));
  return items;
}

/** Sidebar session row, root or sub-agent. */
export function buildSessionMenu(s: SessionMenuState, a: SessionMenuActions): MenuNode[] {
  const { session } = s;
  const allowed = new Set(allowedSessionActions(s.isChild));
  const block = manageBlock(session, s.provider);
  const running = isLiveRunning(session) || s.subtreeRunning;
  const items: MenuNode[] = paneEntries(s, a);
  if (s.isChild && s.parent) {
    items.push({ id: "open-parent", label: "부모 세션으로 이동", icon: <CornerLeftUp size={ICON} />, onSelect: a.openParent });
  }

  items.push("separator");
  if (allowed.has("pin")) items.push(pinEntry(s, a));
  if (allowed.has("rename")) {
    items.push({ id: "rename", label: "이름 변경", icon: <Pencil size={ICON} />, disabled: Boolean(block), reason: block, onSelect: a.rename });
  }
  if (allowed.has("fork")) {
    const forkBlock = block ?? (session.readOnlyReview ? "읽기 전용 리뷰 세션은 분기할 수 없습니다" : session.archived ? "보관된 세션은 먼저 복원하세요" : undefined);
    items.push({ id: "fork", label: "세션 분기", icon: <GitFork size={ICON} />, disabled: Boolean(forkBlock), reason: forkBlock, onSelect: a.fork });
  }
  if (!s.isChild) items.push(collabMenu(s, a));
  items.push("separator");
  if (s.childCount > 0) {
    items.push({
      id: "toggle-children",
      label: s.childrenExpanded ? "서브에이전트 접기" : "서브에이전트 펼치기",
      icon: <Workflow size={ICON} />,
      onSelect: a.toggleChildren,
    });
  }
  items.push({ id: "copy-id", label: "세션 ID 복사", icon: <Copy size={ICON} />, onSelect: a.copyId });
  if (allowed.has("archive")) items.push("separator", archiveEntry(s, a, block, running));
  if (allowed.has("delete")) {
    const deleteBlock = block ?? (running ? "실행 중에는 삭제할 수 없습니다. 먼저 중단하세요" : undefined);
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

function archiveEntry(s: SessionMenuState, a: Pick<SessionMenuActions, "setArchived">, block: string | undefined, running: boolean): MenuNode {
  const archived = Boolean(s.session.archived);
  const reason = block ?? (!archived && running ? "실행 중에는 보관할 수 없습니다. 먼저 중단하세요" : undefined);
  return {
    id: "archive",
    label: archived ? "보관 해제" : "보관함으로 이동",
    icon: archived ? <ArchiveRestore size={ICON} /> : <Archive size={ICON} />,
    disabled: Boolean(reason),
    reason,
    onSelect: () => a.setArchived(!archived),
  };
}

export interface TabMenuState {
  session: Session;
  provider?: Provider;
  pinned: boolean;
  /** Tab keys of the strip in order (both panes on mobile). */
  tabKeys: string[];
  split: boolean;
  /** Mobile has no split. */
  splitAvailable: boolean;
  /** A session could open beside this single tab. */
  canSplitCandidate: boolean;
}

export interface TabMenuActions {
  close: () => void;
  closeOthers: () => void;
  closeRight: () => void;
  closeAll: () => void;
  moveToOtherPane: () => void;
  splitBeside: () => void;
  closePane: () => void;
  togglePin: () => void;
  rename: () => void;
  reveal: () => void;
}

export function buildTabMenu(t: TabMenuState, a: TabMenuActions): MenuNode[] {
  const at = t.tabKeys.indexOf(t.session.key);
  const block = manageBlock(t.session, t.provider);
  const items: MenuNode[] = [
    { id: "close", label: "탭 닫기", icon: <X size={ICON} />, onSelect: a.close },
    { id: "close-others", label: "다른 탭 닫기", icon: <XSquare size={ICON} />, disabled: t.tabKeys.length < 2, reason: "열려 있는 탭이 하나뿐입니다", onSelect: a.closeOthers },
    { id: "close-right", label: "오른쪽 탭 닫기", icon: <ChevronsRight size={ICON} />, disabled: at < 0 || at >= t.tabKeys.length - 1, reason: "오른쪽에 탭이 없습니다", onSelect: a.closeRight },
    { id: "close-all", label: "모두 닫기", icon: <Eraser size={ICON} />, onSelect: a.closeAll },
  ];
  if (t.splitAvailable) {
    items.push("separator");
    if (t.split) {
      items.push(
        { id: "move-pane", label: "반대 패널로 이동", icon: <ArrowLeftRight size={ICON} />, onSelect: a.moveToOtherPane },
        { id: "close-pane", label: "패널 닫기", icon: <PanelRightClose size={ICON} />, shortcut: "⌘\\", onSelect: a.closePane },
      );
    } else {
      const only = t.tabKeys.length < 2;
      items.push({
        id: "split",
        label: "옆으로 분할",
        icon: <SquareSplitHorizontal size={ICON} />,
        shortcut: "⌘\\",
        disabled: only && !t.canSplitCandidate,
        reason: "옆에 열 다른 세션이 없습니다",
        onSelect: only ? a.splitBeside : a.moveToOtherPane,
      });
    }
  }
  items.push(
    "separator",
    { id: "pin", label: t.pinned ? "고정 해제" : "상단 고정", icon: t.pinned ? <PinOff size={ICON} /> : <Pin size={ICON} />, disabled: Boolean(t.session.archived), reason: "보관된 세션은 고정할 수 없습니다", onSelect: a.togglePin },
    { id: "rename", label: "이름 변경", icon: <Pencil size={ICON} />, disabled: Boolean(block), reason: block, onSelect: a.rename },
    { id: "reveal", label: "사이드바에서 보기", icon: <Locate size={ICON} />, onSelect: a.reveal },
  );
  return items;
}

export interface ChipMenuState {
  /** The sub-agent session, or the root for the "메인" chip. */
  session: Session;
  provider?: Provider;
  isMain: boolean;
  selected: boolean;
}

export interface ChipMenuActions {
  open: () => void;
  rename: () => void;
  copyId: () => void;
}

/** Sub-agent chip in a pane. It cannot open beside: the root already is in a pane. */
export function buildChipMenu(c: ChipMenuState, a: ChipMenuActions): MenuNode[] {
  const block = manageBlock(c.session, c.provider);
  return [
    { id: "open", label: c.isMain ? "메인 대화 열기" : "열기", icon: <MessageSquare size={ICON} />, current: c.selected, shortcut: c.selected ? "보는 중" : undefined, disabled: c.selected, reason: "이미 보고 있는 대화입니다", onSelect: a.open },
    ...(c.isMain ? [] : [{ id: "rename", label: "이름 변경", icon: <Pencil size={ICON} />, disabled: Boolean(block), reason: block, onSelect: a.rename }]),
    "separator" as const,
    { id: "copy-id", label: "세션 ID 복사", icon: <Copy size={ICON} />, onSelect: a.copyId },
  ];
}
