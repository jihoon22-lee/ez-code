// Menu builders for copying and exporting conversations: one transcript turn
// (its "…" button and its right-click / long-press / Shift+F10 menu), and the
// whole conversation (the pane's context bar, and a "대화 복사·내보내기"
// submenu in the sidebar session, pane tab, sub-agent and dashboard menus).
// Pure: state in, items out; lib/conversation-actions.ts supplies the actions.

import { ArrowDownToLine, ClipboardCopy, Copy, FileCode2, FileDown, FileJson, ListChecks, MessagesSquare, Wrench } from "lucide-react";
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
}

export interface TurnMenuActions {
  copy: (format: CopyFormat) => void;
  copyWithQuestion: () => void;
  copyFromHere: () => void;
  select: () => void;
}

/** One transcript turn: formats first (the button beside the menu copies Markdown), then ranges. */
export function buildTurnMenu(s: TurnMenuState, a: TurnMenuActions): MenuNode[] {
  const items: MenuNode[] = [
    { id: "copy-markdown", label: CONVERSATION_TERMS.copyMarkdown, icon: <FileCode2 size={ICON} />, onSelect: () => a.copy("markdown") },
    { id: "copy-text", label: CONVERSATION_TERMS.copyText, icon: <Copy size={ICON} />, onSelect: () => a.copy("text") },
  ];
  if (s.hasSteps) items.push({ id: "copy-tools", label: CONVERSATION_TERMS.copyTools, icon: <Wrench size={ICON} />, onSelect: () => a.copy("tools") });
  if (!s.ranges) return items;
  items.push("separator");
  if (s.kind === "assistant") {
    items.push({ id: "copy-with-question", label: CONVERSATION_TERMS.copyWithQuestion, icon: <MessagesSquare size={ICON} />, onSelect: a.copyWithQuestion });
  }
  items.push(
    { id: "copy-from-here", label: CONVERSATION_TERMS.copyFromHere, icon: <ArrowDownToLine size={ICON} />, onSelect: a.copyFromHere },
    { id: "select", label: `${CONVERSATION_TERMS.selectMode}…`, icon: <ListChecks size={ICON} />, onSelect: a.select },
  );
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
