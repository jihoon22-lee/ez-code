import { describe, expect, it } from "vitest";
import { findEntry, flattenEntries, type MenuNode } from "../../ui/menu-model";
import { buildFileMenu, absolutePath, parentPath, quoteText, terminalFolder, type FileMenuActions, type FileMenuState } from "./file-menus";
import { buildGitChangeMenu, type GitChangeMenuActions } from "./git-menus";
import { buildTerminalMenu, type TerminalMenuActions, type TerminalMenuState } from "./terminal-menus";
import { PANE_TERMS } from "../pane-terms";
import { shortcutLabel } from "../shortcuts";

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

  it("starts a terminal in the folder itself, or in the parent folder of a file", () => {
    // The folder goes to the Daemon as data (workspace-relative); it is never typed into a shell.
    expect(terminalFolder("src", "directory")).toBe("src");
    expect(terminalFolder("src/a.ts", "file")).toBe("src");
    expect(terminalFolder("a.ts", "file")).toBe("");
    expect(terminalFolder("x/$(id); `y`/'q'", "directory")).toBe("x/$(id); `y`/'q'");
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

  it("always offers a terminal for the row's folder, whatever the name holds", () => {
    const menu = buildFileMenu(fileState({ path: "src/a\nb", kind: "directory" }), fileActions);
    expect(entry(menu, "terminal").disabled).toBeFalsy();
    expect(entry(menu, "terminal").label).toBe("이 폴더에서 터미널 열기");
  });

  it("does not offer a terminal for a symbolic link", () => {
    const menu = buildFileMenu(fileState({ kind: "symlink", path: "link" }), fileActions);
    expect(entry(menu, "terminal").disabled).toBe(true);
    expect(entry(menu, "terminal").reason).toMatch(/심볼릭/);
  });

  it("disables what needs the workspace directory when it is unknown", () => {
    const menu = buildFileMenu(fileState({ workspaceDirectory: "" }), fileActions);
    expect(entry(menu, "copy-absolute").disabled).toBe(true);
    expect(entry(menu, "copy-relative").disabled).toBeFalsy();
  });

  it("marks delete as dangerous", () => {
    expect(entry(buildFileMenu(fileState(), fileActions), "delete").danger).toBe(true);
  });

  it("includes external editor launch when openExternal action is provided", () => {
    const menu = buildFileMenu(fileState({ externalEditorLabel: "Cursor" }), { ...fileActions, openExternal: noop });
    expect(entry(menu, "external-editor").label).toBe("Cursor에서 열기");
    expect(entry(menu, "external-editor").disabled).toBe(false);
    const noDir = buildFileMenu(fileState({ workspaceDirectory: "" }), { ...fileActions, openExternal: noop });
    expect(entry(noDir, "external-editor").disabled).toBe(true);
  });
});

const gitActions: GitChangeMenuActions = { showDiff: noop, toggleStage: noop, discard: noop, openFile: noop, quote: noop, copyRelative: noop, copyAbsolute: noop };
const change = { path: "a.ts", status: "modified", staged: false, workspaceDirectory: "/r/app", canQuote: true };

describe("buildGitChangeMenu", () => {
  it("offers diff, open, stage, quote and copies, and the destructive discard last", () => {
    const menu = buildGitChangeMenu(change, gitActions);
    expect(ids(menu)).toEqual(["diff", "open", "stage", "quote", "copy-relative", "copy-absolute", "discard"]);
    expect(menu[menu.length - 2]).toBe("separator");
    expect(entry(menu, "stage").label).toBe("스테이징");
    expect(entry(menu, "discard").disabled).toBe(false);
    expect(entry(menu, "discard").danger).toBe(true);
  });

  it("labels the Diff entry like the file menu", () => {
    expect(entry(buildGitChangeMenu(change, gitActions), "diff").label).toBe("Diff 보기");
    expect(entry(buildFileMenu(fileState(), fileActions), "diff").label).toBe("Diff 보기");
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

  it("shows the dock shortcut only where it does exactly that", () => {
    expect(entry(buildTerminalMenu(term(), termActions), "dock").shortcut).toBe(shortcutLabel("`"));
  });

  it("labels the dock by where the terminal is and hides it where there is no dock", () => {
    expect(entry(buildTerminalMenu(term({ dockedBottom: true }), termActions), "dock").label).toBe(PANE_TERMS.dockRight);
    expect(entry(buildTerminalMenu(term(), termActions), "dock").label).toBe(PANE_TERMS.dockBottom);
    expect(ids(buildTerminalMenu(term({ dockAvailable: false }), termActions))).not.toContain("dock");
  });

  it("disables quoting without a conversation", () => {
    expect(entry(buildTerminalMenu(term({ canQuote: false }), termActions), "quote-output").disabled).toBe(true);
  });
});
