import { describe, expect, it, vi } from "vitest";
import { findEntry, flattenEntries, isSubmenu, normalizeMenu, type MenuNode } from "../../ui/menu-model";
import {
  buildConversationEntries,
  buildTurnMenu,
  CONVERSATION_TERMS,
  conversationSubmenu,
  type ConversationExportActions,
} from "./conversation-menus";

const labels = (nodes: MenuNode[]) => normalizeMenu(nodes).map((n) => (n === "separator" ? "—" : isSubmenu(n) ? `${n.label} ▸` : "label" in n ? n.label : n.groupLabel));
const turnActions = () => ({
  copy: vi.fn(),
  copyWithQuestion: vi.fn(),
  copyFromHere: vi.fn(),
  select: vi.fn(),
  retry: vi.fn(),
  restore: vi.fn(),
  speech: vi.fn(),
  performance: vi.fn(),
});
const exportActions = (): ConversationExportActions => ({ copy: vi.fn(), copyWithTools: vi.fn(), saveMarkdown: vi.fn(), saveJson: vi.fn() });

describe("turn menu", () => {
  it("lists formats first (Markdown, then text), tool steps only with steps, then ranges", () => {
    const a = turnActions();
    const answer = buildTurnMenu({ kind: "assistant", hasSteps: true, ranges: true }, a);
    expect(labels(answer)).toEqual([
      CONVERSATION_TERMS.copyMarkdown,
      CONVERSATION_TERMS.copyText,
      CONVERSATION_TERMS.copyTools,
      "—",
      CONVERSATION_TERMS.copyWithQuestion,
      CONVERSATION_TERMS.copyFromHere,
      "메시지 선택…",
    ]);
    findEntry(answer, "copy-tools")!.onSelect();
    expect(a.copy).toHaveBeenCalledWith("tools");
    findEntry(answer, "copy-with-question")!.onSelect();
    expect(a.copyWithQuestion).toHaveBeenCalled();
    expect(labels(answer).join(" ")).not.toContain("턴");
  });

  it("a question has no 질문과 함께; without the turn list there are no ranges", () => {
    expect(findEntry(buildTurnMenu({ kind: "user", hasSteps: false, ranges: true }, turnActions()), "copy-with-question")).toBeUndefined();
    expect(labels(buildTurnMenu({ kind: "assistant", hasSteps: false, ranges: false }, turnActions()))).toEqual([
      CONVERSATION_TERMS.copyMarkdown,
      CONVERSATION_TERMS.copyText,
    ]);
  });

  it("ends with what else can be done with the turn: only what is offered, each with its action", () => {
    const a = turnActions();
    const answer = buildTurnMenu({ kind: "assistant", hasSteps: false, ranges: false, retry: true, speech: "idle", performance: { open: false } }, a);
    expect(labels(answer)).toEqual([
      CONVERSATION_TERMS.copyMarkdown,
      CONVERSATION_TERMS.copyText,
      "—",
      CONVERSATION_TERMS.retry,
      CONVERSATION_TERMS.speech,
      CONVERSATION_TERMS.performance,
    ]);
    for (const id of ["retry", "speech", "performance"] as const) {
      findEntry(answer, id)!.onSelect();
      expect(a[id]).toHaveBeenCalledTimes(1);
    }

    const mine = buildTurnMenu({ kind: "user", hasSteps: false, ranges: false, retry: true, restore: {} }, a);
    expect(labels(mine).slice(-2)).toEqual([CONVERSATION_TERMS.retry, CONVERSATION_TERMS.restore]);
    findEntry(mine, "restore")!.onSelect();
    expect(a.restore).toHaveBeenCalledTimes(1);
  });

  it("says why the files cannot be brought back, and what is being read aloud", () => {
    const of = (state: Partial<Parameters<typeof buildTurnMenu>[0]>) => buildTurnMenu({ kind: "user", hasSteps: false, ranges: false, ...state }, turnActions());
    expect(findEntry(of({ restore: { reason: "체크포인트 없음" } }), "restore")).toMatchObject({ disabled: true, reason: "체크포인트 없음" });
    expect(findEntry(of({ restore: {} }), "restore")).toMatchObject({ disabled: false });
    expect(findEntry(of({ speech: "loading" }), "speech")).toMatchObject({ label: CONVERSATION_TERMS.speech, disabled: true });
    expect(findEntry(of({ speech: "playing" }), "speech")).toMatchObject({ label: CONVERSATION_TERMS.speechStop });
    expect(findEntry(of({ performance: { open: true } }), "performance")).toMatchObject({ checked: true });
  });
});

describe("whole-conversation entries", () => {
  it("copy, copy with tools, then the two files; each runs its action", () => {
    const a = exportActions();
    const items = buildConversationEntries({ available: true, busy: false }, a);
    expect(labels(items)).toEqual([CONVERSATION_TERMS.copyWhole, CONVERSATION_TERMS.copyWholeTools, "—", CONVERSATION_TERMS.saveMarkdown, CONVERSATION_TERMS.saveJson]);
    expect(flattenEntries(items).every((e) => !e.disabled)).toBe(true);
    findEntry(items, "conversation-save-json")!.onSelect();
    expect(a.saveJson).toHaveBeenCalled();
  });

  it("unavailable or busy: every entry disabled with the reason", () => {
    const off = buildConversationEntries({ available: false, reason: "Provider가 오프라인이라 전체 기록을 읽을 수 없습니다.", busy: false }, exportActions());
    expect(flattenEntries(off).every((e) => e.disabled && e.reason?.includes("오프라인"))).toBe(true);
    const busy = buildConversationEntries({ available: true, busy: true }, exportActions());
    expect(flattenEntries(busy).every((e) => e.disabled && e.reason === CONVERSATION_TERMS.busy)).toBe(true);
  });

  it("as a submenu the reason is said once, on the submenu row", () => {
    const sub = conversationSubmenu({ available: false, reason: "Daemon을 업데이트하면 대화 전체를 복사하거나 내보낼 수 있습니다.", busy: false }, exportActions());
    expect(sub.label).toBe(CONVERSATION_TERMS.group);
    expect(sub.disabled).toBe(true);
    expect(sub.reason).toContain("Daemon을 업데이트");
    expect(flattenEntries(sub.items).every((e) => e.disabled && !e.reason)).toBe(true);
    expect(conversationSubmenu({ available: true, busy: false }, exportActions()).disabled).toBe(false);
  });
});
