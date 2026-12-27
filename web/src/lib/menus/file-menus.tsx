// Menu builders for the file tree (and file search results).

import {
  ChevronDown,
  ChevronRight,
  Copy,
  ExternalLink,
  FileDiff,
  FileCode2,
  FilePlus2,
  FolderPlus,
  MessageSquareQuote,
  Pencil,
  Terminal,
  Trash2,
} from "lucide-react";
import type { MenuNode } from "../../ui/menu-model";

const ICON = 13;

export interface FileMenuState {
  path: string;
  kind: "directory" | "file" | "symlink";
  /** A directory that is unfolded in the tree. */
  open: boolean;
  /** Absolute directory of the workspace ("" when unknown). */
  workspaceDirectory: string;
  /** Git reports changes for the path. */
  changed: boolean;
  /** A session of this workspace is focused, so there is a conversation to quote into. */
  canQuote: boolean;
  /** Optional display name of the configured external editor (e.g. "VS Code"). */
  externalEditorLabel?: string;
}

export interface FileMenuActions {
  open: () => void;
  toggleFolder: () => void;
  quote: () => void;
  copyRelative: () => void;
  copyAbsolute: () => void;
  openTerminal: () => void;
  openExternal?: () => void;
  showDiff: () => void;
  newFile: () => void;
  newFolder: () => void;
  rename: () => void;
  remove: () => void;
}

export function parentPath(path: string): string {
  const at = path.lastIndexOf("/");
  return at < 0 ? "" : path.slice(0, at);
}

/** Absolute path of a workspace-relative one. */
export function absolutePath(workspaceDirectory: string, path: string): string {
  const root = workspaceDirectory.replace(/\/+$/, "");
  return path ? `${root}/${path}` : root;
}

/** The text that references a path in the composer. */
export function quoteText(path: string, kind: FileMenuState["kind"]): string {
  return `@${path}${kind === "directory" ? "/" : ""} `;
}

/** The workspace-relative folder a "terminal here" opens in: the row itself for a folder, its parent for a file. */
export function terminalFolder(path: string, kind: FileMenuState["kind"]): string {
  return kind === "directory" ? path : parentPath(path);
}

export function buildFileMenu(s: FileMenuState, a: FileMenuActions): MenuNode[] {
  const dir = s.kind === "directory";
  const noQuote = "대화에 넣으려면 이 작업 경로의 세션을 먼저 여세요";
  const noRoot = "작업 경로를 확인할 수 없습니다";
  const items: MenuNode[] = [
    dir
      ? { id: "toggle", label: s.open ? "폴더 접기" : "폴더 펼치기", icon: s.open ? <ChevronDown size={ICON} /> : <ChevronRight size={ICON} />, onSelect: a.toggleFolder }
      : { id: "open", label: "열기", icon: <FileCode2 size={ICON} />, onSelect: a.open },
    { id: "quote", label: "대화에 인용", icon: <MessageSquareQuote size={ICON} />, disabled: !s.canQuote, reason: noQuote, onSelect: a.quote },
  ];
  if (!dir) {
    items.push({ id: "diff", label: "Diff 보기", icon: <FileDiff size={ICON} />, disabled: !s.changed, reason: "변경된 파일이 아닙니다", onSelect: a.showDiff });
  }
  if (dir) {
    items.push(
      "separator",
      { id: "new-file", label: "여기에 새 파일", icon: <FilePlus2 size={ICON} />, onSelect: a.newFile },
      { id: "new-folder", label: "여기에 새 폴더", icon: <FolderPlus size={ICON} />, onSelect: a.newFolder },
    );
  }
  items.push(
    "separator",
    { id: "copy-relative", label: "상대 경로 복사", icon: <Copy size={ICON} />, onSelect: a.copyRelative },
    { id: "copy-absolute", label: "절대 경로 복사", icon: <Copy size={ICON} />, disabled: !s.workspaceDirectory, reason: noRoot, onSelect: a.copyAbsolute },
    // Always a new terminal that starts in the folder; no path is ever typed into a shell.
    {
      id: "terminal",
      label: "이 폴더에서 터미널 열기",
      icon: <Terminal size={ICON} />,
      // The Daemon never starts a shell through a symbolic link, like the file tools.
      disabled: s.kind === "symlink",
      reason: "심볼릭 링크는 터미널을 열 폴더로 쓸 수 없습니다",
      onSelect: a.openTerminal,
    },
    ...(a.openExternal
      ? [
          {
            id: "external-editor",
            label: `${s.externalEditorLabel || "외부 에디터"}에서 열기`,
            icon: <ExternalLink size={ICON} />,
            disabled: !s.workspaceDirectory,
            reason: noRoot,
            onSelect: a.openExternal,
          },
        ]
      : []),
    "separator",
    { id: "rename", label: "이름 변경", icon: <Pencil size={ICON} />, onSelect: a.rename },
    { id: "delete", label: "삭제", icon: <Trash2 size={ICON} />, danger: true, onSelect: a.remove },
  );
  return items;
}
