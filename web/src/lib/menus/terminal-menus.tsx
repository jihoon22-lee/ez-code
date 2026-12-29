// Menu builder for terminal tabs.

import { MessageSquareQuote, PanelBottom, PanelRight, Plus, RotateCcw, X, XSquare } from "lucide-react";
import type { MenuNode } from "../../ui/menu-model";
import { dockTerm } from "../pane-terms";
import { shortcutLabel } from "../shortcuts";

const ICON = 13;

export interface TerminalMenuState {
  /** 1-based position, as in the tab's name. */
  position: number;
  terminalCount: number;
  /** The shell has ended (exit, crash) and can be started again. */
  ended: boolean;
  /** Cleanup of an ended shell failed: only closing is offered. */
  failed: boolean;
  /** Being closed right now. */
  closing: boolean;
  creating: boolean;
  /** A session is focused to quote the output into. */
  canQuote: boolean;
  dockedBottom: boolean;
  /** The bottom dock exists only on wide screens. */
  dockAvailable: boolean;
}

export interface TerminalMenuActions {
  close: () => void;
  closeOthers: () => void;
  restart: () => void;
  quoteOutput: () => void;
  create: () => void;
  toggleDock: () => void;
}

export function buildTerminalMenu(s: TerminalMenuState, a: TerminalMenuActions): MenuNode[] {
  const restartReason = s.failed ? "정리에 실패했습니다. 닫기를 눌러 다시 시도하세요" : "종료된 터미널만 다시 시작할 수 있습니다";
  const items: MenuNode[] = [
    { id: "close", label: "닫기", icon: <X size={ICON} />, disabled: s.closing, reason: "이미 닫는 중입니다", onSelect: a.close },
    { id: "close-others", label: "다른 터미널 닫기", detail: "닫은 탭의 출력 기록도 사라집니다", icon: <XSquare size={ICON} />, disabled: s.terminalCount < 2, reason: "열려 있는 터미널이 하나뿐입니다", onSelect: a.closeOthers },
    { id: "restart", label: "다시 시작", icon: <RotateCcw size={ICON} />, disabled: !s.ended || s.failed || s.creating, reason: s.creating ? "터미널을 만드는 중입니다" : restartReason, onSelect: a.restart },
    "separator",
    { id: "quote-output", label: "출력을 대화에 인용", detail: "최근 최대 35줄을 입력창에 붙입니다", icon: <MessageSquareQuote size={ICON} />, disabled: !s.canQuote, reason: "대화에 넣으려면 세션을 먼저 여세요", onSelect: a.quoteOutput },
    "separator",
    { id: "new", label: "새 터미널", icon: <Plus size={ICON} />, disabled: s.creating, reason: "터미널을 만드는 중입니다", onSelect: a.create },
  ];
  if (s.dockAvailable) {
    items.push({
      id: "dock",
      label: dockTerm(s.dockedBottom),
      icon: s.dockedBottom ? <PanelRight size={ICON} /> : <PanelBottom size={ICON} />,
      shortcut: shortcutLabel("`"),
      onSelect: a.toggleDock,
    });
  }
  return items;
}
