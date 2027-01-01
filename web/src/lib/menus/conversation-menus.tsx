// Menu builders for conversations: everything one transcript turn offers (its
// "…" button and its right-click / long-press / Shift+F10 menu), and copying
// and exporting the whole conversation (the pane's context bar, and a "대화 복사·내보내기"
// submenu in the sidebar session, pane tab, sub-agent and dashboard menus).
// Pure: state in, items out; lib/conversation-actions.ts supplies the actions.

import { ArrowDownToLine, ClipboardCopy, Copy, FileCode2, FileDown, FileJson, Gauge, History, ListChecks, MessagesSquare, RotateCcw, Square, Volume2, Wrench } from "lucide-react";
import type { ReactNode } from "react";
import type { MenuNode, MenuSubmenu } from "../../ui/menu-model";

const ICON = 13;

/** The one name of each conversation action, wherever it appears. */
export const CONVERSATION_TERMS = {
  group: "대화 복사·내보내기",
  copyMarkdown: "Markdown으로 복사 (제목·코드 서식 유지)",
  copyText: "텍스트로 복사 (서식 없이)",
  copyTools: "도구 단계 포함해 복사",
  copyWithQuestion: "질문과 함께 복사",
  copyFromHere: "여기부터 끝까지 복사 (Markdown)",
  selectMode: "메시지 선택",
  retry: "다시 시도",
  retryHint: "질문을 입력창에 다시 불러오기",
  restore: "이전으로 복원",
  restoreHint: "파일을 이 메시지를 보내기 전으로 되돌리기",
  speech: "음성으로 듣기",
  speechStop: "음성 재생 정지",
  performance: "응답 성능 상세",
  copyWhole: "대화 전체 복사 (Markdown)",
  copyWholeTools: "도구 단계 포함해 전체 복사",
  saveMarkdown: "Markdown 파일로 내보내기",
  saveJson: "JSON 파일로 내보내기 (도구 단계 포함)",
  busy: "대화를 불러오는 중입니다",
} as const;

export type CopyFormat = "text" | "markdown" | "tools";

export interface TurnMenuState {
  kind: "user" | "assistant";
  /** The turn has tool calls or other steps. */
  hasSteps: boolean;
  /** Range actions are offered (absent where the turn list is not at hand). */
  ranges: boolean;
  retry?: boolean;
  /** `reason`: why the files of that time cannot be brought back. */
  restore?: { reason?: string };
  speech?: "idle" | "loading" | "playing";
  performance?: { open: boolean };
}

export interface TurnMenuActions {
  copy: (format: CopyFormat) => void;
  copyWithQuestion: () => void;
  copyFromHere: () => void;
  select: () => void;
  retry: () => void;
  restore: () => void;
  speech: () => void;
  performance: () => void;
}

/** One transcript turn: what copies it, what takes more than it, then what else can be done with it. */
export function buildTurnMenu(s: TurnMenuState, a: TurnMenuActions): MenuNode[] {
  const items: MenuNode[] = [
    { id: "copy-markdown", label: CONVERSATION_TERMS.copyMarkdown, icon: <FileCode2 size={ICON} />, onSelect: () => a.copy("markdown") },
    { id: "copy-text", label: CONVERSATION_TERMS.copyText, icon: <Copy size={ICON} />, onSelect: () => a.copy("text") },
  ];
  if (s.hasSteps) items.push({ id: "copy-tools", label: CONVERSATION_TERMS.copyTools, icon: <Wrench size={ICON} />, onSelect: () => a.copy("tools") });
  if (s.ranges) {
    items.push("separator");
    if (s.kind === "assistant") {
      items.push({ id: "copy-with-question", label: CONVERSATION_TERMS.copyWithQuestion, icon: <MessagesSquare size={ICON} />, onSelect: a.copyWithQuestion });
    }
    items.push(
      { id: "copy-from-here", label: CONVERSATION_TERMS.copyFromHere, icon: <ArrowDownToLine size={ICON} />, onSelect: a.copyFromHere },
      { id: "select", label: `${CONVERSATION_TERMS.selectMode}…`, icon: <ListChecks size={ICON} />, onSelect: a.select },
    );
  }
  items.push("separator");
  if (s.retry) items.push({ id: "retry", label: CONVERSATION_TERMS.retry, detail: CONVERSATION_TERMS.retryHint, icon: <RotateCcw size={ICON} />, onSelect: a.retry });
  if (s.restore) {
    items.push({
      id: "restore",
      label: CONVERSATION_TERMS.restore,
      detail: s.restore.reason ? undefined : CONVERSATION_TERMS.restoreHint,
      icon: <History size={ICON} />,
      disabled: Boolean(s.restore.reason),
      reason: s.restore.reason,
      onSelect: a.restore,
    });
  }
  if (s.speech) {
    items.push(
      s.speech === "playing"
        ? { id: "speech", label: CONVERSATION_TERMS.speechStop, icon: <Square size={ICON} />, onSelect: a.speech }
        : { id: "speech", label: CONVERSATION_TERMS.speech, icon: <Volume2 size={ICON} />, disabled: s.speech === "loading", reason: s.speech === "loading" ? "음성을 준비하고 있습니다" : undefined, onSelect: a.speech },
    );
  }
  if (s.performance) {
    items.push({ id: "performance", label: CONVERSATION_TERMS.performance, icon: <Gauge size={ICON} />, checked: s.performance.open, onSelect: a.performance });
  }
  return items;
}

export interface ConversationExportState {
  /** The Daemon can assemble the whole conversation now. */
  available: boolean;
  /** Why it cannot (old Daemon, Provider offline). */
  reason?: string;
  /** A whole-conversation copy or export of this session is in flight. */
  busy: boolean;
}

export interface ConversationExportActions {
  copy: () => void;
  copyWithTools: () => void;
  saveMarkdown: () => void;
  saveJson: () => void;
}

function blockOf(s: ConversationExportState): string | undefined {
  if (!s.available) return s.reason ?? "지금은 대화를 내보낼 수 없습니다";
  return s.busy ? CONVERSATION_TERMS.busy : undefined;
}

/** Whole-conversation entries, as the pane's context bar lists them. */
export function buildConversationEntries(s: ConversationExportState, a: ConversationExportActions, opts: { reasonOnEach?: boolean } = {}): MenuNode[] {
  const block = blockOf(s);
  // In a submenu the reason is said once, on the submenu row.
  const reason = opts.reasonOnEach === false ? undefined : block;
  const entry = (id: string, label: string, icon: ReactNode, onSelect: () => void): MenuNode => ({
    id,
    label,
    icon,
    disabled: Boolean(block),
    reason,
    onSelect,
  });
  return [
    entry("conversation-copy", CONVERSATION_TERMS.copyWhole, <ClipboardCopy size={ICON} />, a.copy),
    entry("conversation-copy-tools", CONVERSATION_TERMS.copyWholeTools, <Wrench size={ICON} />, a.copyWithTools),
    "separator",
    entry("conversation-save-markdown", CONVERSATION_TERMS.saveMarkdown, <FileDown size={ICON} />, a.saveMarkdown),
    entry("conversation-save-json", CONVERSATION_TERMS.saveJson, <FileJson size={ICON} />, a.saveJson),
  ];
}

/** The same entries as one submenu, for menus that are already long. */
export function conversationSubmenu(s: ConversationExportState, a: ConversationExportActions): MenuSubmenu {
  const block = blockOf(s);
  return {
    id: "conversation",
    label: CONVERSATION_TERMS.group,
    icon: <ClipboardCopy size={ICON} />,
    disabled: Boolean(block),
    reason: block,
    items: buildConversationEntries(s, a, { reasonOnEach: false }),
  };
}
