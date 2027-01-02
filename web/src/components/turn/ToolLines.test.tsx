// @vitest-environment happy-dom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { buildDisplayMessages, EMPTY_OVERLAY, overlayWithReasoning, overlayWithTool } from "../../lib/conversation-state";
import { StepChoices } from "../../lib/step-choices";
import { groupMessagesIntoTurns } from "../../lib/turn-grouping";
import type { AttentionItem, ConversationPart, Message } from "../../lib/types";
import { useUI } from "../../store/ui-store";
import { MessageTurn } from "../MessageTurn";

(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let el: HTMLDivElement;
let root: ReturnType<typeof createRoot>;
let choices: StepChoices;
let jumps: unknown[][];
const jumpToFile = useUI.getState().jumpToFile;

beforeEach(() => {
  el = document.body.appendChild(document.createElement("div"));
  root = createRoot(el);
  choices = new StepChoices();
  jumps = [];
  useUI.setState({ jumpToFile: (...to: unknown[]) => void jumps.push(to) });
});
afterEach(() => {
  act(() => root.unmount());
  el.remove();
  useUI.setState({ jumpToFile });
});

interface Given {
  text?: string;
  streaming?: boolean;
  asks?: AttentionItem[];
  background?: { pending: boolean; run: () => void };
}

function show(parts: ConversationPart[], given: Given = {}) {
  draw({ id: "a1", role: "assistant", text: given.text ?? "", parts }, given);
}

function draw(message: Message, { streaming = false, asks = [], background }: Given = {}) {
  act(() =>
    root.render(
      <MessageTurn
        turn={groupMessagesIntoTurns([message])[0]!}
        assistantLabel="어시스턴트"
        workspaceId="ws1"
        workspaceDir="/repo"
        surfaces={[]}
        attentionItems={asks}
        streaming={streaming}
        background={background}
        choices={choices}
        onSurfaceUpdated={() => {}}
      />,
    ),
  );
}

const all = (selector: string, within: ParentNode = el) => [...within.querySelectorAll<HTMLElement>(selector)];
const one = (selector: string, within: ParentNode = el) => within.querySelector<HTMLElement>(selector);
const line = (call: string) => one(`[data-tool-call="${call}"]`)!;
const head = (within: Element) => one("button[aria-expanded]", within);
const click = (button: HTMLElement | null) => act(() => button!.click());
const button = (name: string, within: ParentNode = el) => all("button", within).find((b) => b.textContent === name) ?? null;

const tool = (id: string, name: string, over: Partial<ConversationPart> = {}): ConversationPart => ({ id, call: id, kind: "tool", name, status: "completed", ...over });
const shell = (id: string, over: Partial<ConversationPart> = {}) => tool(id, "bash", { input: { command: `run ${id}` }, ...over });
const edited = (id: string, path: string, over: Partial<ConversationPart> = {}) =>
  tool(id, "edit", { path, files: [{ path, what: "change", added: 2, deleted: 1 }], diff: `--- ${path}\n+++ ${path}\n@@ -1 +1,2 @@\n-old\n+new\n+more`, ...over });

describe("steps that are over", () => {
  const parts: ConversationPart[] = [
    { id: "r1", kind: "reasoning", detail: "먼저 관련 파일을 읽는다", status: "completed" },
    tool("t1", "read_file", { path: "/repo/src/main.go", output: "package main", durationMs: 40 }),
    edited("t2", "/repo/src/main.go", { durationMs: 1200 }),
    { id: "txt", kind: "text", start: 0, end: 13 },
  ];

  it("are one sentence, which opens to its lines, and each of them to what is known of it", () => {
    show(parts, { text: "코드 검토를 마쳤습니다.", streaming: true });
    const group = one("[data-tool-cluster]")!;
    expect(group.dataset.toolClusterCount).toBe("3");
    expect(group.textContent).toBe("파일 1개를 확인하고 1개를 고쳤습니다+2 −1");
    expect(head(group)!.title).toBe("3단계 · 1.2s");

    click(head(group));
    // In sight without a mouse, too, once it is opened.
    expect(head(group)!.textContent).toBe("파일 1개를 확인하고 1개를 고쳤습니다+2 −1· 1.2s");
    const inside = one("[data-tool-cluster-items]")!;
    expect(all("[data-line]", inside)).toHaveLength(3);
    // A closed line tells its time only to who points at it.
    expect(head(line("t2"))!.textContent).toBe("src/main.go수정+2 −1");
    expect(head(line("t2"))!.title).toContain("1.2s");
    expect(inside.textContent).not.toContain("package main");

    click(head(line("t2")));
    expect(head(line("t2"))!.textContent).toBe("src/main.go수정+2 −1· 1.2s");
    expect(line("t2").textContent).toContain("+more");
    // One file: the line above says which, and the diff does not say it again.
    expect(line("t2").textContent).not.toContain("+++");
    expect(line("t1").textContent).not.toContain("package main");
  });

  it("are as the reader left them when the row is drawn again", () => {
    show(parts);
    click(head(one("[data-tool-cluster]")!));
    click(head(line("t2")));
    act(() => root.render(null));
    expect(el.textContent).toBe("");
    show(parts);
    expect(line("t2").textContent).toContain("+more");
    expect(head(line("t1"))!.getAttribute("aria-expanded")).toBe("false");
  });

  it("have no button where there is nothing to open", () => {
    show([tool("t1", "read", { path: "/repo/a.ts" })]);
    expect(head(line("t1"))).toBeNull();
    expect(line("t1").textContent).toContain("a.ts확인");
  });

  it("join what was thought before a call to its line", () => {
    show([{ id: "r1", kind: "reasoning", detail: "**먼저** 읽는다\n그리고 고친다", status: "completed" }, tool("t1", "read", { path: "/repo/a.ts" })]);
    expect(one("[data-tool-cluster]")).toBeNull();
    expect(one("[data-reasoning-card]")).toBeNull();
    click(head(line("t1")));
    const thought = one("[data-reasoning-card]", line("t1"))!;
    expect(thought.textContent).toBe("생각먼저 읽는다 그리고 고친다");
    click(head(thought));
    expect(thought.textContent).toBe("생각**먼저** 읽는다\n그리고 고친다");
  });
});

it("stays as the reader left it when the page reads it from the history", () => {
  const meta = { seq: 2, run: 1 };
  const call = { key: "s", messageID: "a1", call: "c1", name: "bash", status: "running", summary: "make", output: "1" };
  const asked: Message = { id: "u1", role: "user", text: "고쳐 줘" };
  const seen = (history: Message[], live = EMPTY_OVERLAY) => buildDisplayMessages([asked, ...history], live, [], new Map())[1]!;
  const live = overlayWithTool(overlayWithReasoning(EMPTY_OVERLAY, "a1", "먼저 읽는다", meta), call, meta);
  const open = () => all("[data-line] [aria-expanded]").map((b) => b.getAttribute("aria-expanded"));

  draw(seen([], live), { streaming: true });
  expect(open()).toEqual(["false", "true"]);
  click(head(one("[data-reasoning-card]")!));
  click(head(line("c1")));
  expect(open()).toEqual(["true", "false"]);

  const parts: ConversationPart[] = [
    { id: "prt_1", kind: "reasoning", detail: "먼저 읽는다", status: "running" },
    { id: "c1", kind: "tool", call: "c1", name: "bash", status: "running", input: { command: "make" }, output: "1" },
  ];
  draw(seen([{ id: "a1", role: "assistant", text: "", parts }]), { streaming: true });
  expect(open()).toEqual(["true", "false"]);
});

describe("what an open line shows", () => {
  it("is what the line does not say: other inputs, and not the command as its own output", () => {
    show([shell("t1", { input: { command: "make", workdir: "/repo/web", timeout: 5 }, detail: "make" })]);
    click(head(line("t1")));
    expect(one("[data-tool-input]")!.textContent).toBe("workdir: /repo/web");
    expect(all("pre", line("t1"))).toHaveLength(1);
  });

  it("is a command that does not fit its line, whole", () => {
    const command = "cat <<'E' > a.txt\nhello\nE";
    show([shell("t1", { input: { command }, output: "done" })]);
    expect(head(line("t1"))!.textContent).toContain("실행");
    click(head(line("t1")));
    expect(all("pre", line("t1")).map((pre) => pre.textContent)).toEqual([command, "done"]);
  });

  it("has the text that was written only where no diff shows it", () => {
    const input = { path: "/repo/a.txt", content: "hello" };
    show([tool("t1", "write", { path: "/repo/a.txt", input })]);
    click(head(line("t1")));
    expect(one("[data-tool-input]")!.textContent).toBe("content: hello");
    act(() => root.render(null));
    show([tool("t2", "write", { path: "/repo/a.txt", input, files: [{ path: "/repo/a.txt", what: "add", added: 1, deleted: 0 }], diff: "--- /dev/null\n+++ /repo/a.txt\n@@ -0,0 +1,1 @@\n+hello" })]);
    click(head(line("t2")));
    expect(one("[data-tool-input]")).toBeNull();
    expect(line("t2").textContent).toContain("+hello");
  });

  it("is every file of a call that changed several, each with its name and its lines", () => {
    const files = [
      { path: "/repo/a.go", what: "change" as const, added: 1, deleted: 1 },
      { path: "/repo/b.go", what: "add" as const, added: 1, deleted: 0 },
    ];
    show([tool("t1", "apply_patch", { files, diff: "--- a.go\n+++ a.go\n@@ -1 +1 @@\n-x\n+y\n--- /dev/null\n+++ b.go\n@@ -0,0 +1 @@\n+z" })]);
    expect(line("t1").textContent).toBe("파일 1개를 고치고 1개를 추가했습니다+2 −1");
    click(head(line("t1")));
    const links = all("[data-tool-locations] button");
    expect(links.map((b) => b.textContent)).toEqual(["a.go+1 −1", "b.go+1"]);
    click(links[1]);
    expect(jumps).toEqual([["ws1", "b.go", { line: undefined, diff: true }]]);
  });
});

it("says once what a call is for", () => {
  show([shell("t1", { intent: "간격 시험", output: "ok" })]);
  expect(line("t1").textContent).toBe("run t1실행· 간격 시험");
  click(head(line("t1")));
  expect(line("t1").textContent).toBe("run t1실행간격 시험ok");
});

describe("a file named in a line", () => {
  it("opens where the call was, or as its diff", () => {
    show([tool("t1", "read", { locations: [{ path: "/repo/src/a.go", line: 12 }] }), { id: "x", kind: "text", end: 1 }, edited("t2", "/repo/src/b.go")], { text: "." });
    click(button("파일 열기", line("t1")));
    click(button("Diff 열기", line("t2")));
    expect(jumps).toEqual([
      ["ws1", "src/a.go", { line: 12, diff: false }],
      ["ws1", "src/b.go", { line: undefined, diff: true }],
    ]);
  });

  it("is offered only for a file: not for a folder, a search or a command", () => {
    show([tool("t1", "ls", { path: "/repo/src" }), tool("t2", "grep", { path: "/repo/src", input: { pattern: "x" } }), shell("t3", { path: "/repo" })]);
    click(head(one("[data-tool-cluster]")!));
    expect(all("button").filter((b) => /열기/.test(b.textContent ?? ""))).toEqual([]);
  });
});

describe("a command that runs", () => {
  const offer = { pending: false, run: () => {} };

  it("is a line until it prints, and shows what it prints until the next step begins", () => {
    const before = [tool("t1", "read", { path: "/repo/a.ts" }), tool("t2", "read", { path: "/repo/b.ts" })];
    show([...before, shell("t3", { status: "running" })], { streaming: true, background: offer });
    expect(one("[data-tool-cluster]")!.dataset.toolClusterCount).toBe("2");
    expect(line("t3").textContent).toBe("run t3실행 중백그라운드로 전환");
    expect(head(line("t3"))).toBeNull();

    show([...before, shell("t3", { status: "running", output: "testing…" })], { streaming: true, background: offer });
    expect(one('[data-shell-output="live"]', line("t3"))!.textContent).toBe("testing…");

    show([...before, shell("t3", { output: "ok" })], { streaming: true, background: offer });
    expect(line("t3").textContent).toBe("run t3실행ok");

    show([...before, shell("t3", { output: "ok" }), shell("t4", { status: "running" })], { streaming: true, background: offer });
    expect(one("[data-tool-cluster]")!.dataset.toolClusterCount).toBe("3");
    expect(line("t3")).toBeNull();
  });

  it("stays a line when it was over before anybody saw it print", () => {
    show([shell("t1", { status: "running" })], { streaming: true });
    show([shell("t1", { output: "ok" })], { streaming: true });
    expect(one("pre")).toBeNull();
    expect(head(line("t1"))!.getAttribute("aria-expanded")).toBe("false");
  });

  it("stays open for who scrolled back in it", () => {
    const running = shell("t1", { status: "running", output: "1\n2\n3" });
    show([running], { streaming: true });
    const box = one('[data-shell-output="live"]')!;
    Object.defineProperties(box, { scrollHeight: { value: 900 }, clientHeight: { value: 200 } });
    act(() => {
      box.scrollTop = 100;
      box.dispatchEvent(new Event("scroll", { bubbles: true }));
    });
    show([{ ...running, status: "completed" }, tool("t2", "read", { path: "/repo/a.ts" }), tool("t3", "read", { path: "/repo/b.ts" })], { streaming: true });
    expect(line("t1").textContent).toContain("1\n2\n3");
  });

  it("can be closed while it runs", () => {
    show([shell("t1", { status: "running", output: "1" })], { streaming: true });
    click(head(line("t1")));
    expect(one("pre")).toBeNull();
    show([shell("t1", { status: "running", output: "1\n2" })], { streaming: true });
    expect(one("pre")).toBeNull();
  });
});

describe("a step that failed or was held up", () => {
  it("says why in its line, and the rest when it is opened", () => {
    show([tool("t1", "read", { path: "/repo/a.ts", status: "error", error: "no such file\n  at line 3" }), shell("t2", { exit: 2, output: "FAIL" })]);
    expect(all("[data-tool-status]").map((l) => l.dataset.toolStatus)).toEqual(["error", "error"]);
    expect(line("t1").textContent).toBe("a.ts확인 실패· no such file파일 열기");
    expect(line("t2").textContent).toBe("run t2실행· 종료 코드 2");
    click(head(line("t1")));
    expect(line("t1").textContent).toBe("a.ts확인 실패파일 열기no such file\n  at line 3");
  });

  it("is the card that asks, until somebody answers", () => {
    const asks = [{ id: "p", call: "t2", kind: "permission", title: "shell", decisions: [], resources: [] } as unknown as AttentionItem];
    const parts = [tool("t1", "read", { path: "/repo/a.ts" }), shell("t2", { status: "running" })];
    show(parts, { asks, streaming: true });
    expect(one("[data-approval-card]")).not.toBeNull();
    expect(all("[data-tool-card]").map((l) => l.textContent)).toEqual(["a.ts확인파일 열기"]);
    show(parts, { streaming: true });
    expect(one("[data-approval-card]")).toBeNull();
    expect(line("t2").textContent).toBe("run t2실행 중");
  });

  it("tells all of a failed reply", () => {
    show([{ id: "e", kind: "error", name: "ProviderError", error: "429\nToo many requests" }]);
    expect(one('[data-tool-status="error"]')!.textContent).toBe("ProviderError429\nToo many requests");
  });
});

describe("a thought", () => {
  const thought = (detail: string, status = "running"): ConversationPart => ({ id: "r1", kind: "reasoning", detail, status });

  it("is read while it is written when it comes first, and is a line after that", () => {
    show([thought("")], { streaming: true });
    expect(one("[data-reasoning-card]")!.textContent).toBe("생각하는 중");
    show([thought("먼저 읽는다")], { streaming: true });
    expect(one("[data-reasoning-card]")!.textContent).toBe("생각하는 중먼저 읽는다");
    expect(head(one("[data-reasoning-card]")!)!.getAttribute("aria-expanded")).toBe("true");
    show([thought("먼저 읽는다", "completed"), shell("t1", { status: "running" })], { streaming: true });
    expect(head(one("[data-reasoning-card]")!)!.getAttribute("aria-expanded")).toBe("false");
  });

  it("between calls is a line from the start", () => {
    show([tool("t1", "read", { path: "/repo/a.ts" }), thought("이제 고친다")], { streaming: true });
    expect(head(one("[data-reasoning-card]")!)!.getAttribute("aria-expanded")).toBe("false");
    expect(one("[data-reasoning-card]")!.textContent).toBe("생각하는 중이제 고친다");
  });
});
