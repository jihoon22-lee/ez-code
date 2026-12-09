// Menu builders for changed files in the Git panel.

import { Check, Copy, FileCode2, FileDiff, MessageSquareQuote, Minus, RotateCcw } from "lucide-react";
import type { MenuNode } from "../../ui/menu-model";

const ICON = 13;

export interface GitChangeMenuState {
  path: string;
  /** Git's word for the change: modified, added, deleted, untracked, ... */
  status: string;
  staged: boolean;
  workspaceDirectory: string;
  canQuote: boolean;
}

export interface GitChangeMenuActions {
  showDiff: () => void;
  toggleStage: () => void;
  discard: () => void;
  openFile: () => void;
  quote: () => void;
  copyRelative: () => void;
  copyAbsolute: () => void;
}

export function buildGitChangeMenu(s: GitChangeMenuState, a: GitChangeMenuActions): MenuNode[] {
  const deleted = s.status === "deleted";
  return [
    { id: "diff", label: "Diff 열기", icon: <FileDiff size={ICON} />, onSelect: a.showDiff },
    { id: "open", label: "파일 열기", icon: <FileCode2 size={ICON} />, disabled: deleted, reason: "삭제된 파일입니다", onSelect: a.openFile },
    "separator",
    {
      id: "stage",
      label: s.staged ? "스테이징 해제" : "스테이징",
      icon: s.staged ? <Minus size={ICON} /> : <Check size={ICON} />,
      onSelect: a.toggleStage,
    },
    {
      id: "discard",
      label: "변경 되돌리기",
      icon: <RotateCcw size={ICON} />,
      danger: true,
      disabled: s.staged,
      reason: "스테이징된 변경입니다. 먼저 스테이징을 해제하세요",
      onSelect: a.discard,
    },
    "separator",
    { id: "quote", label: "대화에 인용", icon: <MessageSquareQuote size={ICON} />, disabled: !s.canQuote, reason: "대화에 넣으려면 이 작업 경로의 세션을 먼저 여세요", onSelect: a.quote },
    {
      id: "copy-path",
      label: "경로 복사",
      icon: <Copy size={ICON} />,
      items: [
        { id: "copy-relative", label: "상대 경로", onSelect: a.copyRelative },
        { id: "copy-absolute", label: "절대 경로", disabled: !s.workspaceDirectory, reason: "작업 경로를 확인할 수 없습니다", onSelect: a.copyAbsolute },
      ],
    },
  ];
}
