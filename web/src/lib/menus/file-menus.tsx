// Menu builders for the file tree (and file search results).

import {
  ChevronDown,
  ChevronRight,
  Copy,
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
}

export interface FileMenuActions {
  open: () => void;
  toggleFolder: () => void;
  quote: () => void;
  copyRelative: () => void;
  copyAbsolute: () => void;
  openTerminal: () => void;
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

/** Any control character (newline, tab, escape, DEL, ...) would end or alter a typed command. */
const CONTROL = /[\x00-\x1f\x7f]/;

/**
 * Single-quotes a value as one POSIX-shell argument: the only character that
 * cannot sit inside single quotes is the quote itself, written as '\''.
 * Returns null when the value has a control character; such a value is never
 * turned into terminal input.
 */
export function shellQuote(value: string): string | null {
  if (CONTROL.test(value)) return null;
  return `'${value.replace(/'/g, `'\\''`)}'`;
}

/** The text that references a path in the composer. */
export function quoteText(path: string, kind: FileMenuState["kind"]): string {
  return `@${path}${kind === "directory" ? "/" : ""} `;
}

/**
 * The `cd` that puts a terminal into the folder a row belongs to (the parent
 * folder for a file). `--` keeps a name that starts with "-" from being read
 * as an option. Null when a path has a control character.
 */
export function cdCommand(workspaceDirectory: string, path: string, kind: FileMenuState["kind"]): string | null {
  const quoted = shellQuote(absolutePath(workspaceDirectory, kind === "directory" ? path : parentPath(path)));
  return quoted === null ? null : `cd -- ${quoted}`;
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
    {
      id: "copy-path",
      label: "경로 복사",
      icon: <Copy size={ICON} />,
      items: [
        { id: "copy-relative", label: "상대 경로", onSelect: a.copyRelative },
        { id: "copy-absolute", label: "절대 경로", disabled: !s.workspaceDirectory, reason: noRoot, onSelect: a.copyAbsolute },
      ],
    },
    { id: "terminal", label: "이 폴더에서 터미널 열기", icon: <Terminal size={ICON} />, disabled: !s.workspaceDirectory || cdCommand(s.workspaceDirectory, s.path, s.kind) === null, reason: s.workspaceDirectory ? "경로에 제어 문자가 있어 터미널 명령으로 만들 수 없습니다" : noRoot, onSelect: a.openTerminal },
    "separator",
    { id: "rename", label: "이름 변경", icon: <Pencil size={ICON} />, onSelect: a.rename },
    { id: "delete", label: "삭제", icon: <Trash2 size={ICON} />, danger: true, onSelect: a.remove },
  );
  return items;
}
