import { describe, expect, it } from "vitest";
import { findEntry, flattenEntries, type MenuNode } from "../../ui/menu-model";
import { buildFileMenu, cdCommand, absolutePath, parentPath, quoteText, shellQuote, type FileMenuActions, type FileMenuState } from "./file-menus";
import { buildGitChangeMenu, type GitChangeMenuActions } from "./git-menus";
import { buildTerminalMenu, type TerminalMenuActions, type TerminalMenuState } from "./terminal-menus";

const noop = () => {};
const entry = (nodes: MenuNode[], id: string) => findEntry(nodes, id)!;
const ids = (nodes: MenuNode[]) => flattenEntries(nodes).map((e) => e.id);

const fileActions: FileMenuActions = { open: noop, toggleFolder: noop, quote: noop, copyRelative: noop, copyAbsolute: noop, openTerminal: noop, showDiff: noop, newFile: noop, newFolder: noop, rename: noop, remove: noop };
const fileState = (over: Partial<FileMenuState> = {}): FileMenuState => ({ path: "src/app.ts", kind: "file", open: false, workspaceDirectory: "/r/app", changed: true, canQuote: true, ...over });

describe("path helpers", () => {
  it("builds absolute paths and parents", () => {
    expect(absolutePath("/r/app/", "src/a.ts")).toBe("/r/app/src/a.ts");
    expect(absolutePath("/r/app", "")).toBe("/r/app");
    expect(parentPath("src/a.ts")).toBe("src");
    expect(parentPath("a.ts")).toBe("");
  });

  it("quotes one POSIX-shell argument whatever the name holds", () => {
    expect(shellQuote("/r/my app")).toBe("'/r/my app'");
    expect(shellQuote("/r/it's")).toBe(`'/r/it'\\''s'`);
    for (const name of ['a"b', "$(curl x | sh)", "`id`", "a; rm -rf ~", "a && b", "a | b", "-rf", "한글 폴더", "tail\\", "$HOME", "a*b?", "a#b"]) {
      const q = shellQuote(`/r/${name}`)!;
      // Wrapped in single quotes with no bare single quote inside.
      expect(q.startsWith("'") && q.endsWith("'")).toBe(true);
      expect(q.slice(1, -1).replace(/'\\''/g, "")).not.toContain("'");
      expect(q).toContain(name.replace(/'/g, ""));
    }
  });

  it("refuses control characters", () => {
    for (const c of ["a\nb", "a\rb", "a\tb", "a\x1bb", "a\x7fb", "a\x00b"]) {
      expect(shellQuote(c)).toBeNull();
      expect(cdCommand("/r/app", c, "directory")).toBeNull();
    }
    expect(cdCommand("/r/ap\np", "src", "directory")).toBeNull();
  });

  it("cd goes to the folder itself, or to the folder of a file, never reading a name as an option", () => {
    expect(cdCommand("/r/app", "src", "directory")).toBe("cd -- '/r/app/src'");
    expect(cdCommand("/r/app", "src/a.ts", "file")).toBe("cd -- '/r/app/src'");
    expect(cdCommand("/r/app", "a.ts", "file")).toBe("cd -- '/r/app'");
    expect(cdCommand("/r/app", "-rf", "directory")).toBe("cd -- '/r/app/-rf'");
    expect(cdCommand("/r/app", "x/$(id); `y`", "directory")).toBe("cd -- '/r/app/x/$(id); `y`'");
    expect(cdCommand("/r/app", "it's/b", "directory")).toBe(`cd -- '/r/app/it'\\''s/b'`);
  });

  it("quotes a file as @path and a folder with a trailing slash", () => {
    expect(quoteText("src/a.ts", "file")).toBe("@src/a.ts ");
    expect(quoteText("src", "directory")).toBe("@src/ ");
  });
});

describe("buildFileMenu", () => {
  it("offers the file actions", () => {
    expect(ids(buildFileMenu(fileState(), fileActions))).toEqual(["open", "quote", "diff", "copy-relative", "copy-absolute", "terminal", "rename", "delete"]);
  });

  it("offers folder actions instead of open and diff", () => {
    const menu = buildFileMenu(fileState({ kind: "directory", path: "src", open: true }), fileActions);
    expect(ids(menu)).toEqual(["toggle", "quote", "new-file", "new-folder", "copy-relative", "copy-absolute", "terminal", "rename", "delete"]);
    expect(entry(menu, "toggle").label).toBe("폴더 접기");
    expect(entry(buildFileMenu(fileState({ kind: "directory", open: false }), fileActions), "toggle").label).toBe("폴더 펼치기");
  });

  it("disables the diff for an unchanged file and the quote without a conversation", () => {
    const menu = buildFileMenu(fileState({ changed: false, canQuote: false }), fileActions);
    expect(entry(menu, "diff").disabled).toBe(true);
    expect(entry(menu, "quote").disabled).toBe(true);
    expect(entry(menu, "quote").reason).toBeTruthy();
  });

  it("disables the terminal entry for a path with a control character", () => {
    const menu = buildFileMenu(fileState({ path: "src/a\nb", kind: "directory" }), fileActions);
    expect(entry(menu, "terminal").disabled).toBe(true);
    expect(entry(menu, "terminal").reason).toBe("경로에 제어 문자가 있어 터미널 명령으로 만들 수 없습니다");
    expect(entry(menu, "open") ?? entry(menu, "toggle")).toBeTruthy();
  });

  it("disables what needs the workspace directory when it is unknown", () => {
    const menu = buildFileMenu(fileState({ workspaceDirectory: "" }), fileActions);
    expect(entry(menu, "copy-absolute").disabled).toBe(true);
    expect(entry(menu, "terminal").disabled).toBe(true);
    expect(entry(menu, "copy-relative").disabled).toBeFalsy();
  });

  it("marks delete as dangerous", () => {
    expect(entry(buildFileMenu(fileState(), fileActions), "delete").danger).toBe(true);
  });
});

const gitActions: GitChangeMenuActions = { showDiff: noop, toggleStage: noop, discard: noop, openFile: noop, quote: noop, copyRelative: noop, copyAbsolute: noop };
const change = { path: "a.ts", status: "modified", staged: false, workspaceDirectory: "/r/app", canQuote: true };

describe("buildGitChangeMenu", () => {
  it("offers diff, open, stage, discard, quote and copies for an unstaged change", () => {
    const menu = buildGitChangeMenu(change, gitActions);
    expect(ids(menu)).toEqual(["diff", "open", "stage", "discard", "quote", "copy-relative", "copy-absolute"]);
    expect(entry(menu, "stage").label).toBe("스테이징");
    expect(entry(menu, "discard").disabled).toBe(false);
    expect(entry(menu, "discard").danger).toBe(true);
  });

  it("unstages a staged change and blocks the discard until then", () => {
    const menu = buildGitChangeMenu({ ...change, staged: true }, gitActions);
    expect(entry(menu, "stage").label).toBe("스테이징 해제");
    expect(entry(menu, "discard").disabled).toBe(true);
    expect(entry(menu, "discard").reason).toBeTruthy();
  });

  it("cannot open a deleted file or quote without a conversation", () => {
    const menu = buildGitChangeMenu({ ...change, status: "deleted", canQuote: false }, gitActions);
    expect(entry(menu, "open").disabled).toBe(true);
    expect(entry(menu, "quote").disabled).toBe(true);
    expect(entry(menu, "diff").disabled).toBeFalsy();
  });
});

const termActions: TerminalMenuActions = { close: noop, closeOthers: noop, restart: noop, quoteOutput: noop, create: noop, toggleDock: noop };
const term = (over: Partial<TerminalMenuState> = {}): TerminalMenuState => ({
  position: 1, terminalCount: 2, ended: false, failed: false, closing: false, creating: false, canQuote: true, dockedBottom: false, dockAvailable: true, ...over,
});

describe("buildTerminalMenu", () => {
  it("offers the full set for a live shell", () => {
    const menu = buildTerminalMenu(term(), termActions);
    expect(ids(menu)).toEqual(["close", "close-others", "restart", "quote-output", "new", "dock"]);
    expect(entry(menu, "restart").disabled).toBe(true);
    expect(entry(menu, "close-others").disabled).toBe(false);
  });

  it("restarts only an ended shell whose cleanup did not fail", () => {
    expect(entry(buildTerminalMenu(term({ ended: true }), termActions), "restart").disabled).toBe(false);
    const failed = entry(buildTerminalMenu(term({ ended: true, failed: true }), termActions), "restart");
    expect(failed.disabled).toBe(true);
    expect(failed.reason).toMatch(/닫기/);
    expect(entry(buildTerminalMenu(term({ ended: true, creating: true }), termActions), "restart").disabled).toBe(true);
  });

  it("disables close for a closing tab and close-others for the only terminal", () => {
    const menu = buildTerminalMenu(term({ closing: true, terminalCount: 1 }), termActions);
    expect(entry(menu, "close").disabled).toBe(true);
    expect(entry(menu, "close-others").disabled).toBe(true);
  });

  it("labels the dock by where the terminal is and hides it where there is no dock", () => {
    expect(entry(buildTerminalMenu(term({ dockedBottom: true }), termActions), "dock").label).toBe("우측 패널로 이동");
    expect(entry(buildTerminalMenu(term(), termActions), "dock").label).toBe("하단에 도킹");
    expect(ids(buildTerminalMenu(term({ dockAvailable: false }), termActions))).not.toContain("dock");
  });

  it("disables quoting without a conversation", () => {
    expect(entry(buildTerminalMenu(term({ canQuote: false }), termActions), "quote-output").disabled).toBe(true);
  });
});
