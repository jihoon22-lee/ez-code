import { describe, expect, it, vi } from "vitest";
import { findEntry, flattenEntries, isSubmenu, type MenuNode } from "../../ui/menu-model";
import { EMPTY_LAYOUT, openTab } from "../pane-layout";
import { shortcutLabel } from "../shortcuts";
import type { AttentionItem, Provider, Session } from "../types";
import {
  buildChipMenu,
  buildSessionMenu,
  closeMoreTabs,
  manageBlock,
  openEntries,
  placementOf,
  pendingFormCount,
  sessionChangeBlock,
  tabEntries,
  titleEntries,
  titleTabEntries,
  type SessionMenuActions,
  type SessionMenuState,
  type TabActions,
  type TabPlace,
} from "./session-menus";

const session = (over: Partial<Session> = {}): Session => ({
  key: "p~s1",
  native: "s1",
  provider: "p",
  project: "proj",
  workspace: "ws",
  title: "작업",
  status: "idle",
  agent: "",
  updated: 1,
  attention: { known: true, permissions: 0, questions: 0 },
  ...over,
});

const provider = (over: Partial<Provider> & { manage?: boolean; review?: boolean } = {}): Provider =>
  ({
    id: "p",
    name: "OpenCode",
    lifecycle: "running",
    health: { api: true },
    capabilities: { manageSessions: over.manage ?? true, readOnlyGitReview: over.review ?? true, reasons: { manageSessions: "서버가 준비되면 활성화됩니다." } },
    ...over,
  }) as Provider;

const noop = () => {};
const actions = (): SessionMenuActions => ({
  togglePin: noop, rename: noop, fork: noop, collaborate: noop, toggleChildren: noop, reveal: noop, usage: noop, copyId: noop, setArchived: noop, remove: noop,
});
const opening = { open: noop, openBeside: noop, moveToOtherPane: noop, openParent: noop };

const state = (over: Partial<SessionMenuState> = {}): SessionMenuState => {
  const p = provider();
  return {
    session: session(),
    inList: true,
    provider: p,
    providers: [p],
    isChild: false,
    pinned: false,
    childCount: 0,
    childrenExpanded: false,
    subtreeRunning: false,
    placement: { openIn: null, split: false, tabsInPane: 0 },
    splitAvailable: true,
    ...over,
  };
};

/** The menu of a session's row in the sidebar. */
const listMenu = (s: SessionMenuState, a: SessionMenuActions) => buildSessionMenu(s, a, openEntries(s, opening));

const ids = (nodes: MenuNode[]) => flattenEntries(nodes).map((e) => e.id);
const entry = (nodes: MenuNode[], id: string) => findEntry(nodes, id)!;

it("says what the CLI of a session cannot do with it", () => {
  const cli = { ...provider(), capabilities: { ...provider().capabilities, sessionFork: false, sessionDelete: false } };
  const menu = listMenu(state({ provider: cli }), actions());
  expect(entry(menu, "fork")).toMatchObject({ disabled: true, reason: "이 CLI는 세션 분기를 지원하지 않습니다" });
  expect(entry(menu, "delete").reason).toContain("보관하거나 CLI에서 직접 삭제하세요");
  expect(entry(menu, "archive").disabled).toBe(false);
});

describe("the one menu of a session", () => {
  const conversation = { available: true, busy: false };
  const all = (): SessionMenuActions => ({
    ...actions(), compact: noop, handOff: noop, schedule: noop,
    conversation: { copy: noop, copyWithTools: noop, saveMarkdown: noop, saveJson: noop },
    workspace: { newSession: noop, openTerminal: noop, openFiles: noop, copyPath: noop, copyBranch: noop },
    tasks: { open: noop, create: noop, link: noop },
  });
  const full = (over: Partial<SessionMenuState> = {}) => state({
    childCount: 2, conversation, compaction: { offered: true }, tasks: { own: [], others: [] },
    workspace: { id: "ws", host: "h", directory: "/work/ez-code-next", branch: "feat/list" }, ...over,
  });
  const body = [
    "pin", "rename", "fork", "collab-review", "collab-compare", "collab-handoff", "task-new", "hand-off", "schedule",
    "new-session", "terminal", "files", "copy-path", "copy-branch",
  ];
  const end = ["conversation-copy", "conversation-copy-tools", "conversation-save-markdown", "conversation-save-json", "compact", "usage", "copy-id", "archive", "delete"];

  it("is the same in the sidebar, at a tab and on the overview, but for what stands on top", () => {
    const list = listMenu(full(), all());
    const overview = listMenu(full({ inList: false }), all());
    const tab = buildSessionMenu(full({ inList: false }), all(), tabEntries(place(), tabActions()));
    expect(ids(list)).toEqual(["open", "open-beside", ...body, "toggle-children", ...end]);
    expect(ids(overview)).toEqual(["open", "open-beside", ...body, "reveal", ...end]);
    expect(ids(tab)).toEqual(["close", "close-others", "close-right", "close-all", "split", ...body, "reveal", ...end]);
    for (const menu of [list, overview, tab]) expect(flattenEntries(menu).filter((e) => e.disabled)).toEqual([]);
  });

  it("names the folder above what can be done in it, for a root session", () => {
    const folder = (menu: MenuNode[]) => menu.filter(isSubmenu).find((n) => n.id === "workspace");
    expect(folder(listMenu(full(), all()))).toMatchObject({ label: "작업 경로", items: [{ groupLabel: "/work/ez-code-next" }, { id: "new-session" }, "separator", {}, {}, "separator", {}, {}] });
    const [offline, detached] = [listMenu(full({ providers: [] }), all()), listMenu(full({ workspace: { id: "ws", host: "h", directory: "/work/x" } }), all())];
    expect(entry(offline, "new-session").disabled).toBe(true);
    expect(entry(detached, "copy-branch").disabled).toBe(true);
    expect(folder(listMenu(full({ isChild: true, parent: session({ key: "p~root" }) }), all()))).toBeUndefined();
    expect(folder(listMenu(full({ workspace: undefined }), all()))).toBeUndefined();
  });
});

describe("buildSessionMenu (sidebar root)", () => {
  it("offers the full set for an idle root session", () => {
    const menu = listMenu(state(), actions());
    expect(ids(menu)).toEqual([
      "open", "open-beside", "pin", "rename", "fork",
      "collab-review", "collab-compare", "collab-handoff",
      "usage", "copy-id", "archive", "delete",
    ]);
    expect(flattenEntries(menu).every((e) => !e.disabled)).toBe(true);
  });

  it("labels pin, expand and archive by the current state", () => {
    const menu = listMenu(state({ pinned: true, childCount: 2, childrenExpanded: true, session: session({ archived: true }) }), actions());
    expect(entry(menu, "pin").label).toBe("고정 해제");
    expect(entry(menu, "toggle-children").label).toBe("서브에이전트 접기");
    expect(entry(menu, "archive").label).toBe("보관 해제");
    expect(findEntry(listMenu(state({ childCount: 1 }), actions()), "toggle-children")?.label).toBe("서브에이전트 펼치기");
    expect(findEntry(listMenu(state(), actions()), "toggle-children")).toBeUndefined();
  });

  it("has the session's tasks, a new one and others to connect, with the reason where none can be given", () => {
    const [own, other] = [{ id: "a", project: "proj", number: 3, title: "로그인" }, { id: "b", project: "proj", number: 4, title: "문서" }];
    const tasks = { open: vi.fn(), create: vi.fn(), link: vi.fn() };
    const menu = (s: Partial<Session>, mine = [own]) => listMenu(state({ session: session(s), tasks: { own: mine, others: [other] } }), { ...actions(), tasks });
    const idle = menu({});
    expect(ids(idle).filter((id) => id?.startsWith("task"))).toEqual(["task-3", "task-new", "task-link-4"]);
    expect(entry(idle, "task-3").label).toBe("#3 로그인");
    entry(idle, "task-3").onSelect();
    entry(idle, "task-new").onSelect();
    entry(idle, "task-link-4").onSelect();
    expect([tasks.open.mock.lastCall, tasks.create.mock.calls.length, tasks.link.mock.lastCall]).toEqual([[own], 1, [other]]);

    const review = menu({ readOnlyReview: true });
    expect(ids(review).filter((id) => id?.startsWith("task"))).toEqual(["task-3", "task-new"]);
    expect(entry(review, "task-3").disabled).toBeFalsy();
    expect(entry(review, "task-new")).toMatchObject({ disabled: true, reason: "읽기 전용 리뷰 세션에는 작업을 맡길 수 없습니다" });
    // Without a task of its own there is nothing to look at: the submenu says why, once.
    const none = menu({ archived: true }, []).find((n) => isSubmenu(n) && n.id === "tasks");
    expect(none).toMatchObject({ disabled: true, reason: "보관된 세션은 먼저 복원하세요" });
    expect(entry(menu({ archived: true }, []), "task-new").reason).toBeUndefined();
  });

  it("hides the split entries without room for two panes", () => {
    const menu = listMenu(state({ splitAvailable: false }), actions());
    expect(ids(menu)).not.toContain("open-beside");
    expect(ids(menu)).toContain("open");
  });

  it("offers moving instead of opening beside when the session is already open", () => {
    const split = listMenu(state({ placement: { openIn: "left", split: true, tabsInPane: 2 } }), actions());
    expect(entry(split, "move-pane").label).toBe("반대 패널로 이동");
    expect(ids(split)).not.toContain("open-beside");
    const single = listMenu(state({ placement: { openIn: "left", split: false, tabsInPane: 1 } }), actions());
    expect(entry(single, "move-pane").disabled).toBe(true);
    expect(entry(single, "move-pane").reason).toBeTruthy();
    const two = listMenu(state({ placement: { openIn: "left", split: false, tabsInPane: 2 } }), actions());
    expect(entry(two, "move-pane").disabled).toBe(false);
  });

  it("disables management with the provider's reason when it cannot manage sessions", () => {
    const p = provider({ manage: false });
    const menu = listMenu(state({ provider: p, providers: [p] }), actions());
    for (const id of ["rename", "fork", "archive", "delete"]) {
      expect(entry(menu, id).disabled).toBe(true);
      expect(entry(menu, id).reason).toBe("서버가 준비되면 활성화됩니다.");
    }
    expect(entry(menu, "open").disabled).toBeFalsy();
    expect(entry(menu, "copy-id").disabled).toBeFalsy();
    expect(entry(menu, "pin").disabled).toBeFalsy();
  });

  it("disables management for an unknown provider", () => {
    expect(manageBlock(session(), undefined)).toMatch(/Provider/);
    expect(manageBlock(session(), provider())).toBeUndefined();
  });

  it("blocks branch, archive and delete, not rename, while the session runs", () => {
    const menu = listMenu(state({ session: session({ status: "running" }) }), actions());
    for (const id of ["fork", "archive", "delete"]) {
      expect(entry(menu, id).disabled).toBe(true);
      expect(entry(menu, id).reason).toMatch(/실행 중/);
    }
    expect(entry(menu, "rename").disabled).toBe(false);
  });

  it("blocks archive and delete, not rename or branch, while only a sub-agent runs", () => {
    const menu = listMenu(state({ subtreeRunning: true }), actions());
    expect(entry(menu, "archive").disabled).toBe(true);
    expect(entry(menu, "delete").disabled).toBe(true);
    expect(entry(menu, "rename").disabled).toBeFalsy();
    expect(entry(menu, "fork").disabled).toBeFalsy();
  });

  it("blocks the three while requests wait for an answer or their state is unknown", () => {
    const pending = listMenu(state({ session: session({ attention: { known: true, permissions: 1, questions: 2 } }) }), actions());
    const unknown = listMenu(state({ session: session({ attention: { known: false, permissions: 0, questions: 0 } }) }), actions());
    for (const id of ["fork", "archive", "delete"]) {
      expect(entry(pending, id).disabled).toBe(true);
      expect(entry(pending, id).reason).toMatch(/3건/);
      expect(entry(unknown, id).disabled).toBe(true);
      expect(entry(unknown, id).reason).toMatch(/확인할 수 없습니다/);
    }
    for (const id of ["open", "rename", "usage", "copy-id"]) for (const menu of [pending, unknown]) expect(entry(menu, id).disabled).toBeFalsy();
  });

  it("blocks the three while an input form of the session waits, and says why", () => {
    const menu = listMenu(state({ forms: 2 }), actions());
    for (const id of ["fork", "archive", "delete"]) {
      expect(entry(menu, id).disabled).toBe(true);
      expect(entry(menu, id).reason).toMatch(/입력 양식 2건/);
    }
    for (const id of ["open", "rename"]) expect(entry(menu, id).disabled).toBeFalsy();
  });

  it("names the action in the running reason", () => {
    const menu = listMenu(state({ session: session({ status: "running" }) }), actions());
    expect(entry(menu, "fork").reason).toMatch(/분기할 수 없습니다/);
    expect(entry(menu, "archive").reason).toMatch(/보관할 수 없습니다/);
    expect(entry(menu, "delete").reason).toMatch(/삭제할 수 없습니다/);
  });

  it("counts only this session's pending forms", () => {
    const item = (kind: "form" | "question", sessionKey: string) => ({ kind, session: sessionKey }) as AttentionItem;
    expect(pendingFormCount([item("form", "a~1"), item("form", "a~1"), item("question", "a~1"), item("form", "a~2")], "a~1")).toBe(2);
  });

  it("lets an archived session be restored even while requests are pending", () => {
    const menu = listMenu(state({ session: session({ archived: true, attention: { known: true, permissions: 1, questions: 0 } }) }), actions());
    expect(entry(menu, "archive").disabled).toBeFalsy();
  });

  it("mirrors the Daemon's idle rule in one place", () => {
    expect(sessionChangeBlock(session())).toBeUndefined();
    expect(sessionChangeBlock(session({ status: "running" }))).toMatch(/실행 중/);
    expect(sessionChangeBlock(session({ attention: { known: true, permissions: 0, questions: 1 } }))).toMatch(/1건/);
    expect(sessionChangeBlock(session({ attention: { known: false, permissions: 0, questions: 0 } }))).toMatch(/확인할 수 없습니다/);
    expect(sessionChangeBlock(session(), { subtreeRunning: true })).toBeUndefined();
    expect(sessionChangeBlock(session(), { subtreeRunning: true, subtree: true })).toMatch(/서브에이전트/);
  });

  it("allows restoring an archived session but not pinning, branching or collaborating", () => {
    const menu = listMenu(state({ session: session({ archived: true }) }), actions());
    expect(entry(menu, "archive").disabled).toBeFalsy();
    expect(entry(menu, "pin").disabled).toBe(true);
    expect(entry(menu, "fork").disabled).toBe(true);
    expect(entry(menu, "collab-review").disabled).toBe(true);
  });

  it("does not branch or collaborate from a read-only review session", () => {
    const menu = listMenu(state({ session: session({ readOnlyReview: true }) }), actions());
    expect(entry(menu, "fork").disabled).toBe(true);
    expect(entry(menu, "collab-compare").disabled).toBe(true);
    expect(entry(menu, "rename").disabled).toBeFalsy();
  });

  it("gates the review on a provider with read-only Git review", () => {
    const p = provider({ review: false });
    const menu = listMenu(state({ provider: p, providers: [p] }), actions());
    expect(entry(menu, "collab-review").disabled).toBe(true);
    expect(entry(menu, "collab-review").reason).toMatch(/리뷰/);
    expect(entry(menu, "collab-compare").disabled).toBeFalsy();
    const none = listMenu(state({ providers: [] }), actions());
    expect(entry(none, "collab-compare").disabled).toBe(true);
    const stopped = provider();
    stopped.lifecycle = "stopped";
    expect(entry(listMenu(state({ providers: [stopped] }), actions()), "collab-handoff").disabled).toBe(true);
  });

  it("passes the chosen collaboration to the action", () => {
    const seen: string[] = [];
    const menu = listMenu(state(), { ...actions(), collaborate: (a) => seen.push(a) });
    entry(menu, "collab-handoff").onSelect();
    entry(menu, "collab-review").onSelect();
    expect(seen).toEqual(["handoff", "review"]);
  });
});

describe("buildSessionMenu (sub-agent row)", () => {
  const parent = session({ key: "p~root", native: "root" });
  const child = session({ key: "p~kid", native: "kid", parentNative: "root" });

  it("has no pin or archive, and goes to the parent", () => {
    const menu = listMenu(state({ session: child, isChild: true, parent }), actions());
    expect(ids(menu)).toEqual(["open", "open-beside", "open-parent", "rename", "fork", "collab-review", "collab-compare", "collab-handoff", "usage", "copy-id", "delete"]);
  });

  it("opens beside only while its root is not open", () => {
    const menu = listMenu(state({ session: child, isChild: true, parent, placement: { openIn: "left", split: true, tabsInPane: 2 } }), actions());
    expect(ids(menu)).not.toContain("open-beside");
    expect(ids(menu)).not.toContain("move-pane");
  });
});

describe("titleEntries", () => {
  const at = { planOpen: false, left: 0, selecting: false, tree: false, grants: 0 };

  it("says what each does now, and has the tree and older consents only where there are any", () => {
    const does = { search: vi.fn(), plan: vi.fn(), select: vi.fn(), tree: vi.fn(), grants: vi.fn() };
    const names = (over = {}) => flattenEntries(titleEntries({ ...at, ...over }, does)).map((e) => e.label);
    expect(names()).toEqual(["대화 내 검색", "계획 보기", "메시지 선택…"]);
    expect(names({ left: 3, tree: true, grants: 2 })).toEqual(["대화 내 검색", "계획 보기 (3개 남음)", "메시지 선택…", "세션 분기 트리", "이전 방식의 허용 2개"]);
    expect(names({ planOpen: true, left: 3, selecting: true })).toEqual(["대화 내 검색", "계획 접기", "메시지 선택 끝내기"]);
    const all = titleEntries({ ...at, tree: true, grants: 1 }, does);
    for (const [id, run] of Object.entries(does)) {
      entry(all, id).onSelect();
      expect(run, id).toHaveBeenCalledOnce();
    }
  });
});

describe("placementOf", () => {
  it("reads the pane and tab count from the layout", () => {
    let l = openTab(openTab(EMPTY_LAYOUT, "a"), "b");
    expect(placementOf(l, "a")).toEqual({ openIn: "left", split: false, tabsInPane: 2 });
    expect(placementOf(l, "zz")).toEqual({ openIn: null, split: false, tabsInPane: 0 });
    l = openTab(l, "c", { target: "other" });
    expect(placementOf(l, "c")).toEqual({ openIn: "right", split: true, tabsInPane: 1 });
  });
});

const place = (over: Partial<TabPlace> = {}): TabPlace => ({
  key: "p~s1", tabKeys: ["p~a", "p~s1", "p~c"], split: false, splitAvailable: true, canSplitCandidate: true, ...over,
});
const tabActions = (): TabActions => ({ close: noop, closeOthers: noop, closeRight: noop, closeAll: noop, moveToOtherPane: noop, splitBeside: noop, closePane: noop });

describe("tabEntries", () => {
  it("disables closing others and to the right when there is nothing to close", () => {
    const single = tabEntries(place({ tabKeys: ["p~s1"] }), tabActions());
    expect(entry(single, "close-others").disabled).toBe(true);
    expect(entry(single, "close-right").disabled).toBe(true);
    const last = tabEntries(place({ tabKeys: ["p~a", "p~s1"] }), tabActions());
    expect(entry(last, "close-right").disabled).toBe(true);
    expect(entry(last, "close-others").disabled).toBe(false);
    expect(entry(tabEntries(place(), tabActions()), "close-right").disabled).toBe(false);
  });

  it("moves to the other pane in a split and says closing the pane keeps the tabs", () => {
    const menu = tabEntries(place({ split: true }), tabActions());
    expect(ids(menu)).toContain("move-pane");
    expect(ids(menu)).toContain("close-pane");
    expect(ids(menu)).not.toContain("split");
    expect(entry(menu, "close-pane").label).toBe("분할 해제 (탭 유지)");
    expect(entry(menu, "close-pane").shortcut).toBeUndefined();
    expect(entry(menu, "close-all").label).toBe("이 패널의 탭 모두 닫기");
    expect(entry(tabEntries(place(), tabActions()), "close-all").label).toBe("모두 닫기");
  });

  it("shows the split shortcut only where it does exactly that", () => {
    // ⌘\ opens the split candidate; with several tabs the entry moves this tab instead.
    expect(entry(tabEntries(place({ tabKeys: ["p~s1"] }), tabActions()), "split").shortcut).toBe(shortcutLabel("\\"));
    expect(entry(tabEntries(place(), tabActions()), "split").shortcut).toBeUndefined();
    expect(entry(tabEntries(place(), tabActions()), "split").label).toBe("옆으로 분할");
  });

  it("splits a single tab only when there is a session to put beside it", () => {
    const calls: string[] = [];
    const run = { ...tabActions(), splitBeside: () => calls.push("beside"), moveToOtherPane: () => calls.push("move") };
    expect(entry(tabEntries(place({ tabKeys: ["p~s1"], canSplitCandidate: false }), run), "split").disabled).toBe(true);
    entry(tabEntries(place({ tabKeys: ["p~s1"] }), run), "split").onSelect();
    entry(tabEntries(place(), run), "split").onSelect();
    expect(calls).toEqual(["beside", "move"]);
  });

  it("has no split entries on mobile", () => {
    expect(ids(tabEntries(place({ splitAvailable: false }), tabActions()))).toEqual(["close", "close-others", "close-right", "close-all"]);
  });

  it("is one entry with all of them in the menu above the conversation; a phone closes the tab there and the others where it lists them", () => {
    const [wide, ...more] = titleTabEntries(place(), tabActions());
    expect(more).toEqual([]);
    expect(wide).toMatchObject({ id: "tab", label: "탭" });
    expect(ids((wide as { items: MenuNode[] }).items)).toEqual(ids(tabEntries(place(), tabActions())));
    const phone = place({ splitAvailable: false });
    expect(ids(titleTabEntries(phone, tabActions()))).toEqual(["close"]);
    expect(ids(closeMoreTabs(phone, tabActions()))).toEqual(["close-others", "close-all"]);
  });
});

describe("buildChipMenu", () => {
  const chipActions = { open: noop, rename: noop, copyId: noop };
  it("offers open, rename and copy for a sub-agent", () => {
    const menu = buildChipMenu({ session: session(), provider: provider(), isMain: false, selected: false }, chipActions);
    expect(ids(menu)).toEqual(["open", "rename", "copy-id"]);
    expect(entry(menu, "open").disabled).toBeFalsy();
  });

  it("marks the shown chip, and the main chip has no rename", () => {
    const menu = buildChipMenu({ session: session(), provider: provider(), isMain: true, selected: true }, chipActions);
    expect(ids(menu)).toEqual(["open", "copy-id"]);
    expect(entry(menu, "open").current).toBe(true);
    expect(entry(menu, "open").shortcut).toBe("보는 중");
    expect(entry(menu, "open").disabled).toBeFalsy();
  });

  it("renames a sub-agent while it runs", () => {
    const menu = buildChipMenu({ session: session({ status: "running" }), provider: provider(), isMain: false, selected: false }, chipActions);
    expect(entry(menu, "rename").disabled).toBe(false);
  });

  it("blocks rename when the provider cannot manage sessions", () => {
    const menu = buildChipMenu({ session: session(), provider: provider({ manage: false }), isMain: false, selected: false }, chipActions);
    expect(entry(menu, "rename").disabled).toBe(true);
  });
});

describe("대화 복사·내보내기 in the session menus", () => {
  const conversation = { available: true, busy: false };
  const exportActions = () => ({ copy: vi.fn(), copyWithTools: vi.fn(), saveMarkdown: vi.fn(), saveJson: vi.fn() });
  const sub = (nodes: MenuNode[]) => nodes.filter(isSubmenu).find((n) => n.id === "conversation");
  const conversationIds = ["conversation-copy", "conversation-copy-tools", "conversation-save-markdown", "conversation-save-json"];

  it("sidebar root and sub-agent rows: one submenu before 세션 ID 복사; delete stays last", () => {
    for (const isChild of [false, true]) {
      const a = { ...actions(), conversation: exportActions() };
      const menu = listMenu(state({ isChild, parent: isChild ? session({ key: "p~root" }) : undefined, conversation }), a);
      const all = ids(menu);
      expect(all.indexOf("conversation-copy")).toBeLessThan(all.indexOf("copy-id"));
      expect(flattenEntries(sub(menu)!.items).map((e) => e.id)).toEqual(conversationIds);
      if (!isChild) expect(all[all.length - 1]).toBe("delete");
      findEntry(menu, "conversation-save-markdown")!.onSelect();
      expect(a.conversation.saveMarkdown).toHaveBeenCalled();
    }
  });

  it("a chip has the same submenu; it is absent without state", () => {
    const chip = buildChipMenu({ session: session(), provider: provider(), isMain: false, selected: false, conversation }, { open: () => {}, rename: () => {}, copyId: () => {}, conversation: exportActions() });
    expect(flattenEntries(sub(chip)!.items).map((e) => e.id)).toEqual(conversationIds);
    expect(sub(listMenu(state(), actions()))).toBeUndefined();
  });

  it("an offline Provider disables the submenu with its reason", () => {
    const menu = listMenu(state({ conversation: { available: false, reason: "Provider가 오프라인이라 전체 기록을 읽을 수 없습니다.", busy: false } }), { ...actions(), conversation: exportActions() });
    expect(sub(menu)).toMatchObject({ disabled: true, reason: "Provider가 오프라인이라 전체 기록을 읽을 수 없습니다." });
  });
});

describe("대화 압축 in the session menus", () => {
  const offered = { offered: true };

  it("is absent without the Daemon's route or the action", () => {
    expect(ids(listMenu(state(), actions()))).not.toContain("compact");
    expect(ids(listMenu(state({ compaction: { offered: false } }), { ...actions(), compact: vi.fn() }))).not.toContain("compact");
    expect(ids(listMenu(state({ compaction: offered }), actions()))).not.toContain("compact");
  });

  it("sidebar rows: after the conversation submenu, before 세션 ID 복사; selecting it asks", () => {
    for (const isChild of [false, true]) {
      const compact = vi.fn();
      const menu = listMenu(
        state({ isChild, parent: isChild ? session({ key: "p~root" }) : undefined, conversation: { available: true, busy: false }, compaction: offered }),
        { ...actions(), conversation: { copy: noop, copyWithTools: noop, saveMarkdown: noop, saveJson: noop }, compact },
      );
      const all = ids(menu);
      expect(all.indexOf("conversation-save-json")).toBeLessThan(all.indexOf("compact"));
      expect(all.indexOf("compact")).toBeLessThan(all.indexOf("copy-id"));
      expect(entry(menu, "compact")).toMatchObject({ label: "대화 압축", disabled: false });
      entry(menu, "compact").onSelect();
      expect(compact).toHaveBeenCalledTimes(1);
    }
  });

  it("is disabled with the reason it cannot run now", () => {
    for (const reason of ["실행 중에는 압축할 수 없습니다.", "압축하는 중입니다.", "이 OpenCode 버전에서는 확인되지 않았습니다."]) {
      expect(entry(listMenu(state({ compaction: { offered: true, reason } }), { ...actions(), compact: noop }), "compact")).toMatchObject({ disabled: true, reason });
    }
  });
});

describe("예약 만들기", () => {
  it("is in a root session's menu only when the screen offers schedules", () => {
    expect(ids(listMenu(state(), actions()))).not.toContain("schedule");
    const calls: string[] = [];
    const menu = listMenu(state(), { ...actions(), schedule: () => calls.push("schedule") });
    const item = entry(menu, "schedule");
    expect(item.label).toBe("예약 만들기");
    expect(item.disabled).toBe(false);
    item.onSelect?.();
    expect(calls).toEqual(["schedule"]);
    // Right after 협업.
    const all = ids(menu);
    expect(all.indexOf("schedule")).toBe(all.indexOf("collab-handoff") + 1);
  });

  it("is not in a sub-agent's menu, whose entries stay as they were", () => {
    const menu = listMenu(state({ isChild: true, parent: session({ key: "p~root" }) }), { ...actions(), schedule: noop });
    expect(ids(menu)).not.toContain("schedule");
  });

  it("offers a note to go on with for a root session that works, and says why another has none", () => {
    const handOff = (over = {}) => listMenu(state(over), { ...actions(), handOff: noop });
    expect(entry(handOff(), "hand-off")).toMatchObject({ label: "인계 노트 만들기…", disabled: false });
    expect(entry(handOff({ session: session({ readOnlyReview: true }) }), "hand-off")).toMatchObject({ disabled: true, reason: "읽기 전용 리뷰 세션에는 인계할 일이 없습니다" });
    expect(entry(handOff({ session: session({ archived: true }) }), "hand-off").disabled).toBe(true);
    expect(ids(handOff({ isChild: true, parent: session({ key: "p~root" }) }))).not.toContain("hand-off");
  });

  it("says why an archived or read-only review session cannot be scheduled", () => {
    const archived = entry(listMenu(state({ session: session({ archived: true }) }), { ...actions(), schedule: noop }), "schedule");
    expect(archived.disabled).toBe(true);
    expect(archived.reason).toBe("보관된 세션은 먼저 복원하세요");
    const review = entry(listMenu(state({ session: session({ readOnlyReview: true }) }), { ...actions(), schedule: noop }), "schedule");
    expect(review.disabled).toBe(true);
    expect(review.reason).toBe("읽기 전용 리뷰 세션에는 예약할 수 없습니다");
  });
});
