// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { componentFixture, pending, session, type Call } from "../../../tests/component-fixture";
import { useAppStore } from "../../store/app-store";
import { useToasts } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { TERMINAL_DORMANT_MS, TerminalPanel } from "./TerminalPanel";
import { TERMINAL_HISTORY_FEATURE } from "./terminal-history";
import { dismissedTerminals, STREAM_RETRY_LIMIT, type TerminalRecord } from "./terminal-state";

// The component owns the streams. Only the transports, rendering device and
// terminal service are doubles. History, reconnect and input use the real code.
class Socket {
  static OPEN = 1;
  readyState = 0;
  bufferedAmount = 0;
  readonly url: string;
  constructor(url: string) { this.url = url; sockets.push(this); }
  onopen: (() => void) | null = null;
  onclose: ((ev: { code: number; reason: string }) => void) | null = null;
  onmessage: ((ev: { data: string | ArrayBuffer }) => void) | null = null;
  onerror: (() => void) | null = null;
  close = vi.fn(() => { this.readyState = 3; });
  send = vi.fn<(value: string | Uint8Array) => void>();
  open() { this.readyState = 1; this.onopen?.(); }
  frame(data: object) { this.onmessage?.({ data: JSON.stringify(data) }); }
  output(value: string) { this.onmessage?.({ data: new TextEncoder().encode(value).buffer }); }
  input() {
    return this.send.mock.calls.map(([data]) => typeof data === "string" ? "" : new TextDecoder().decode(data)).join("");
  }
}
class Source extends EventTarget {
  onopen: (() => void) | null = null;
  onerror: (() => void) | null = null;
  close = vi.fn();
  readonly url: string;
  constructor(url: string) { super(); this.url = url; sources.push(this); }
  event(type: string, payload: unknown) {
    this.dispatchEvent(new MessageEvent(type, { data: JSON.stringify(payload) }));
  }
}
const disposed = () => ({ dispose: vi.fn() });
class Screen {
  options: { theme: { background: string }; cursorBlink: boolean; minimumContrastRatio: number };
  constructor(options: Screen["options"]) { this.options = options; screens.push(this); }
  rows = 30;
  cols = 80;
  focus = vi.fn();
  dispose = vi.fn();
  open = vi.fn();
  loadAddon = vi.fn();
  scrollToLine = vi.fn();
  scroll = vi.fn();
  output = "";
  buffer = {
    onBufferChange: disposed,
    active: {
      length: 0, type: "normal", viewportY: 0,
      getLine: (i: number) => ({ translateToString: () => this.output.split("\n")[i] }),
    },
  };
  onScroll(fn: () => void) { this.scroll = vi.fn(fn); return disposed(); }
  onWriteParsed = disposed;
  reset() { this.output = ""; }
  write(data: string | Uint8Array, done?: () => void) {
    this.output += typeof data === "string" ? data : new TextDecoder().decode(data);
    this.buffer.active.length = this.output.split("\n").length;
    this.scroll();
    done?.();
  }
  data?: (s: string) => void;
  resize?: (size: { rows: number; cols: number }) => void;
  onData(fn: Screen["data"]) { this.data = fn; return disposed(); }
  onResize(fn: Screen["resize"]) { this.resize = fn; return disposed(); }
}
vi.mock("@xterm/xterm", () => ({ Terminal: Screen }));
vi.mock("@xterm/addon-fit", () => ({ FitAddon: class { fit = vi.fn(); } }));
vi.mock("@xterm/xterm/css/xterm.css", () => ({}));

const sockets: Socket[] = [];
const sources: Source[] = [];
const screens: Screen[] = [];
const first = { workspace: "w", id: "t1", status: "running" };
let items: TerminalRecord[];
let handle: (c: Call) => unknown;
const { calls, click, render, get, writes } = componentFixture((call) => {
  const answer = handle(call);
  if (answer !== undefined) return answer;
  if (call.url.endsWith("/terminals") && call.method === "GET") return { epoch: "one", items };
  return {};
});
beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("EventSource", Source);
  items = [first];
  handle = () => undefined;
  useAppStore.setState({ features: [TERMINAL_HISTORY_FEATURE] });
});
afterEach(() => {
  dismissedTerminals.clear();
  sockets.length = sources.length = screens.length = 0;
});
async function tick(ms = 30) {
  await act(async () => { await vi.advanceTimersByTimeAsync(ms); });
}
async function mount(workspaceId = "w") {
  await render(<TerminalPanel workspaceId={workspaceId} quoteSessionKey={session.key} />);
  await act(async () => { await vi.dynamicImportSettled(); });
  await tick();
}
const replay = { type: "replay", start: 3, end: 6, oldest: 0, resumed: false };
const tab = (id: string) => get(`[data-terminal-id="${id}"]`);

it("restores the previous page, resumes at the absolute byte and ignores frames from the closed socket", async () => {
  handle = ({ url }) => url.includes("/history?") ? { start: 0, end: 3, oldest: 0, data: btoa("log") } : undefined;
  await mount();
  const socket = sockets[0];
  expect(socket.url).toContain("/terminals/t1/ws?epoch=one&frames=1");
  const stale = socket.onmessage!;
  act(() => { socket.open(); socket.frame(replay); socket.output("글"); });
  await tick();
  expect(get("[data-terminal-end]").dataset.terminalEnd).toBe("6");
  await click("이전 출력 불러오기");
  await tick();
  expect(calls.at(-1)?.url).toContain("/history?epoch=one&before=3&");
  expect(screens[0].output).toBe("log글");
  act(() => socket.onerror?.());
  expect(document.body.textContent).toContain("다시 연결하는 중");
  await tick(1000);
  expect(sockets[1].url).toContain("frames=1&after=6");
  act(() => {
    sockets[1].open();
    sockets[1].frame({ ...replay, start: 6, end: 6, resumed: true });
    stale({ data: "late" });
    sockets[1].output("!");
  });
  await tick();
  expect(screens[0].output).toBe("log글!");
  await render(null);
  expect(sockets[1].close).toHaveBeenCalledTimes(1);
  expect(screens[0].dispose).toHaveBeenCalledTimes(1);
});

it("falls back to events, routes input and resize over HTTP and rechecks the list at exit", async () => {
  await mount();
  act(() => sockets[0].onerror?.());
  await tick(1);
  const source = sources[0];
  expect(source.url).toContain("/events?epoch=one&frames=1");
  act(() => {
    source.onopen?.();
    source.event("replay", { ...replay, start: 0 });
    source.event("output", { data: btoa("answer") });
    screens[0].resize?.({ rows: 24, cols: 90 });
  });
  await click("Ctrl+C");
  expect(screens[0].output).toBe("answer");
  expect(writes().map(c => [c.url.split("/").pop(), c.body])).toEqual([
    ["resize", { epoch: "one", rows: 24, cols: 90 }], ["input", { epoch: "one", data: btoa("\x03") }],
  ]);
  items = [];
  await act(async () => { source.event("status", { status: "exited" }); });
  expect(source.close).toHaveBeenCalledTimes(1);
  expect(screens[0].dispose).toHaveBeenCalled();
  expect(document.body.textContent).toContain("열려 있는 터미널이 없습니다");
});

it("keeps both screens mounted while switching tabs and quotes only the active output", async () => {
  items.push({ ...first, id: "t2", cwd: "client/src" });
  await mount();
  expect(screens.map((s) => s.options.minimumContrastRatio)).toEqual([4.5, 4.5]);
  await click("출력 인용");
  expect(useToasts.getState().items.at(-1)?.title).toContain("출력이 없습니다");
  act(() => {
    sockets.forEach((sock, i) => { sock.open(); sock.frame({ ...replay, start: 0 }); sock.output("line" + i + "\n"); });
    useUI.setState({ theme: "light", reducedMotion: true });
  });
  await click(tab("t2").querySelector("button")!);
  await click("출력 인용");
  expect(sockets).toHaveLength(2);
  expect(useUI.getState().pendingQuote).toMatchObject({ sessionKey: session.key, text: "```text\nline1\n```\n" });
  expect(screens[1].options.cursorBlink).toBe(false);
  expect(screens[1].options.theme.background).toBe("#f8f7f4");
  // What a program writes in a colour for the other ground is still read.
  expect(screens.map((s) => s.options.minimumContrastRatio)).toEqual([4.5, 4.5]);
  act(() => useUI.setState({ theme: "high-contrast" }));
  expect(screens.map((s) => s.options.minimumContrastRatio)).toEqual([7, 7]);
  act(() => {
    screens[1].data?.("print");
    screens[1].resize?.({ rows: 35, cols: 120 });
    useUI.setState({ pendingTerminalCommand: { workspaceId: "w", command: " cd\r\n", at: Date.now(), seq: 1 } });
  });
  await tick();
  expect(sockets[1].input()).toBe("print cd\n");
  expect(sockets[1].send.mock.calls.map(([data]) => data)).toContain(JSON.stringify({ type: "resize", cols: 120, rows: 35 }));
  expect(sockets[0].input()).toBe("");
  expect(useUI.getState().pendingTerminalCommand).toBeNull();
});

it("keeps a late creation and refresh in the workspace that requested them", async () => {
  const created = pending<TerminalRecord>();
  items = [];
  handle = ({ url, method }) => {
    if (url === "/api/workspaces/w/terminals" && method === "POST") return created.promise;
    if (url === "/api/workspaces/other/terminals") return { epoch: "next", terminals: [{ ...first, id: "t2", workspace: "other" }] };
  };
  await mount();
  await click("새 터미널 열기");
  await mount("other");
  expect(tab("t2").dataset.active).toBe("true");
  items = [first];
  await act(async () => { created.resolve(first); });
  await tick();
  expect(document.querySelector('[data-terminal-id="t1"]')).toBeNull();
  expect(tab("t2").dataset.active).toBe("true");
  expect(sockets.map(s => s.url)).toEqual([expect.stringContaining("/other/terminals/t2/ws?epoch=next")]);
});

it("never combines an old tab or its typed command with the next workspace", async () => {
  await mount();
  act(() => sockets[0].open());
  items = [{ ...first, workspace: "other", id: "t2" }];
  await mount("other");
  expect(sockets[0].close).toHaveBeenCalledTimes(1);
  expect(sockets).toHaveLength(2);
  expect(sockets[1].url).toContain("/other/terminals/t2/");
  expect(screens[0].dispose).toHaveBeenCalledTimes(1);
  act(() => useUI.setState({ pendingTerminalCommand: { command: "pwd", workspaceId: "w", seq: 4, at: Date.now() } }));
  expect(useUI.getState().pendingTerminalCommand?.workspaceId).toBe("w");
  expect(writes()).toEqual([]);
});

it("asks before closing a live shell and restores a tab if the server refuses", async () => {
  handle = ({ method }) => method === "DELETE" ? Response.json({ error: "사용 중" }, { status: 409 }) : undefined;
  await mount();
  await click("터미널 1 닫기");
  await tick();
  expect(get('[role="dialog"]').textContent).toContain("실행 중인 터미널 닫기");
  expect(writes()).toEqual([]);
  await click("터미널 닫기");
  expect(writes().map(({ url, method }) => [url, method])).toEqual([["/api/workspaces/w/terminals/t1?epoch=one", "DELETE"]]);
  expect(tab("t1").dataset.active).toBe("true");
  expect(useToasts.getState().items.at(-1)?.title).toContain("터미널 닫기 실패");
  expect(dismissedTerminals.size).toBe(0);
});

it("restarts an exited terminal at root only if the previous folder disappeared", async () => {
  items = [{ ...first, status: "exited", exitCode: 2, cwd: "old" }];
  handle = ({ method, body }) => {
    if (method !== "POST") return;
    if (body.cwd) return Response.json({ error: "폴더를 찾을 수 없습니다", code: "terminal-directory-missing" }, { status: 404 });
    items = [{ ...first, id: "restarted" }];
    return items[0];
  };
  await mount();
  await click("다시 시작");
  expect(writes().map(({ method, body }) => [method, body.cwd])).toEqual([["POST", "old"], ["POST", undefined], ["DELETE", undefined]]);
  expect(tab("restarted").dataset.active).toBe("true");
  expect(useToasts.getState().items.at(-1)?.title).toContain("루트에서 다시 시작");
});

it("rejects an expired request and sends a fresh command only once to the newly created terminal", async () => {
  items = [];
  handle = ({ method }) => {
    if (method === "POST") { items = [first]; return first; }
  };
  await mount();
  const command = { workspaceId: "w", command: "pwd", seq: 1, at: Date.now() };
  act(() => useUI.setState({ pendingTerminalCommand: { ...command, at: command.at - 9000 } }));
  expect(useToasts.getState().items.at(-1)?.title).toContain("실행하지 않았습니다");
  expect(writes()).toEqual([]);
  await act(async () => { useUI.setState({ pendingTerminalCommand: command }); });
  await act(async () => { await vi.dynamicImportSettled(); });
  sockets[0].open();
  await tick(250);
  expect(writes()).toHaveLength(1);
  expect(sockets[0].input()).toBe("pwd\n");
});

it("rechecks the list during connection loss, stops retrying, and allows a manual connection", async () => {
  await mount();
  for (let i = 0; i <= STREAM_RETRY_LIMIT; i++) {
    act(() => {
      if (i % 2 === 0) sockets.at(-1)!.onerror?.();
      else sources.at(-1)!.onerror?.();
    });
    await tick(16000);
  }
  expect(get('[role="alert"]').textContent).toContain("연결 끊김");
  const count = sockets.length;
  expect(calls.filter(c => c.url.endsWith("/terminals"))).toHaveLength(3);
  await tick(20000);
  expect(sockets).toHaveLength(count);
  await click("다시 연결");
  act(() => sockets.at(-1)!.open());
  expect(sockets).toHaveLength(count + 1);
  expect(document.querySelector('[role="alert"]')).toBeNull();
});

it("waits for feature negotiation, retries a failed history page, and keeps the screen on a transient list error", async () => {
  let historyReads = 0;
  let offline = false;
  handle = ({ url }) => {
    if (offline || (url.includes("/history?") && ++historyReads === 1)) return new Response("잠시 후", { status: 503 });
    if (url.includes("/history?")) return { start: 0, end: 3, oldest: 0, data: btoa("old") };
  };
  useAppStore.setState({ features: [] });
  await mount();
  expect(sockets).toHaveLength(0);
  act(() => { useAppStore.setState({ features: [TERMINAL_HISTORY_FEATURE] }); });
  const socket = sockets[0];
  act(() => { socket.open(); socket.frame(replay); socket.output("new"); });
  await tick();
  await click("이전 출력 불러오기");
  await tick();
  expect(useToasts.getState().items.at(-1)?.title).toContain("이전 출력을 불러오지 못했습니다");
  expect(screens[0].output).toBe("new");
  await act(async () => {
    get("[data-terminal-end]").children[0].dispatchEvent(new WheelEvent("wheel", { deltaY: -10 }));
  });
  await tick();
  expect(screens[0].output).toBe("oldnew");
  offline = true;
  await act(async () => { socket.onclose?.({ code: 1000, reason: "terminal exited" }); });
  expect(tab("t1").dataset.active).toBe("true");
  await tick(2100);
  expect(sockets).toHaveLength(1);
});

it("redraws an older server's unframed replay once without counting a duplicate", async () => {
  await mount();
  act(() => {
    sockets[0].open();
    sockets[0].output("hello");
    sockets[0].onmessage?.({ data: "!" });
  });
  expect(screens[0].output).toBe("hello!");
  act(() => sockets[0].onclose?.({ code: 1006, reason: "" }));
  await tick(1000);
  expect(sockets[1].url).toMatch(/ws\?epoch=one$/);
  act(() => { sockets[1].open(); sockets[1].output("hello!"); });
  await tick();
  expect(screens[0].output).toBe("hello!");
  expect(get("[data-terminal-redraws]").dataset.terminalRedraws).toBe("1");
});

it("removes clean exits and surfaces failed ones, with no automatic retry of a failed user action", async () => {
  items = [{ ...first, status: "exited", exitCode: 0 }, { ...first, id: "broken", status: "failed" }];
  handle = ({ method }) => {
    if (method === "DELETE") return new Response("거절됨", { status: 500 });
  };
  await mount();
  expect(document.querySelector('[data-terminal-id="t1"]')).toBeNull();
  expect(get('[role="status"]').textContent).toContain("터미널 정리");
  await click("닫기");
  expect(tab("broken").dataset.active).toBe("true");
  expect(writes().filter(c => c.url.includes("/broken?"))).toHaveLength(1);
});

it("hibernates hidden terminal instances after the idle window and rehydrates losslessly when re-selected", async () => {
  items = [first, { workspace: "w", id: "t2", status: "running" }];
  await mount();
  expect(screens).toHaveLength(2);
  expect(sockets).toHaveLength(2);
  act(() => {
    sockets[0].open();
    sockets[0].frame({ type: "replay", start: 0, end: 4, oldest: 0, resumed: false });
    sockets[0].output("tab1");
    sockets[1].open();
    sockets[1].frame({ type: "replay", start: 0, end: 4, oldest: 0, resumed: false });
    sockets[1].output("tab2");
  });
  // Switch to terminal 2, making terminal 1 hidden.
  await click("터미널 2");
  expect(tab("t2").dataset.active).toBe("true");
  // Advance past TERMINAL_DORMANT_MS: terminal 1 disposes its xterm instance and socket.
  await tick(TERMINAL_DORMANT_MS + 50);
  expect(screens[0].dispose).toHaveBeenCalledTimes(1);
  expect(sockets[0].close).toHaveBeenCalledTimes(1);
  expect(document.querySelector('[data-terminal-dormant="t1"]')).not.toBeNull();
  // Switching back to terminal 1 wakes it and reconnects to replay output cleanly.
  await click("터미널 1");
  await act(async () => { await vi.dynamicImportSettled(); });
  await tick();
  expect(document.querySelector('[data-terminal-dormant="t1"]')).toBeNull();
  expect(screens).toHaveLength(3);
  expect(sockets).toHaveLength(3);
  act(() => {
    sockets[2].open();
    sockets[2].frame({ type: "replay", start: 0, end: 9, oldest: 0, resumed: false });
    sockets[2].output("tab1+more");
  });
  expect(screens[2].output).toBe("tab1+more");
});

async function menu(index: number, action: "close-others" | "quote-output") {
  await act(async () => {
    get(`[aria-label="터미널 ${index} 메뉴"]`).dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, button: 0 }));
  });
  await click(get(`[data-menu-id="${action}"]`));
  await tick();
}

it("closes other ended tabs directly but does not repeat a close in progress", async () => {
  items.push({ ...first, id: "broken", status: "failed" }, { ...first, id: "ending", status: "closing" });
  await mount();
  await menu(1, "close-others");
  expect(document.querySelector('[role="dialog"]')).toBeNull();
  expect(writes().map((c) => c.url)).toEqual(["/api/workspaces/w/terminals/broken?epoch=one"]);
});

it("closes only the confirmed mix of running and ended terminals, never a newly opened one", async () => {
  items.push({ ...first, id: "running" }, { ...first, id: "ended", status: "exited", exitCode: 1 });
  await mount();
  await menu(1, "close-others");
  expect(get('[role="dialog"]').textContent).toMatch(/터미널 2에서.+종료된 터미널 1개.+출력 기록/);
  expect(writes()).toHaveLength(0);
  items = [...items, { ...first, id: "late" }];
  await click("2개 닫기");
  expect(writes().map((c) => c.url)).toEqual(["/api/workspaces/w/terminals/running?epoch=one", "/api/workspaces/w/terminals/ended?epoch=one"]);
  expect(tab("late")).toBeTruthy();
  expect(tab("t1")).toBeTruthy();
});

it.each(["status", "epoch", "started", "removed", "offline"])("rechecks the batch after a change in %s", async (change) => {
  items.push({ ...first, id: "second", started: 1 });
  await mount();
  await menu(1, "close-others");
  if (change === "status") items = [first, { ...items[1], status: "exited", exitCode: 1 }];
  if (change === "started") items = [first, { ...items[1], started: 2 }];
  if (change === "removed") items = [first];
  if (change === "epoch") handle = () => ({ epoch: "two", items });
  if (change === "offline") handle = () => new Response("조회 실패", { status: 503 });
  await click("1개 닫기");
  expect(writes()).toHaveLength(0);
  expect(useToasts.getState().items.at(-1)?.title).toContain("목록을 다시 확인");
});

async function hiddenTab() {
  items.push({ ...first, id: "second" });
  await mount();
  await tick(TERMINAL_DORMANT_MS + 1);
  expect(get('[data-terminal-dormant="second"]')).toBeTruthy();
}

it("offers a single-use retry after a sleeping terminal fails, then inserts its 35 latest lines once", async () => {
  const insert = vi.spyOn(useUI.getState(), "insertQuote");
  await hiddenTab();
  const data = Array.from({ length: 40 }, (_, i) => `line-${i}\r\n`).join("");
  let n = 0;
  handle = ({ url }) => {
    if (url.includes("/history?")) {
      expect(url).toContain("/second/history?epoch=one&limit=65536");
      return ++n === 1 ? new Response("일시적 오류", { status: 503 }) : { oldest: 5, start: 10, end: 10 + data.length, data: btoa(data) };
    }
  };
  await menu(2, "quote-output");
  const err = useToasts.getState().items.at(-1);
  expect(err?.title).toContain("불러오지 못했습니다");
  expect(err?.action?.label).toBe("다시 읽기");
  expect(insert).not.toHaveBeenCalled();
  await act(async () => { err!.action!.run(); err!.action!.run(); });
  expect(n).toBe(2);
  expect(insert).toHaveBeenCalledTimes(1);
  expect(useUI.getState().pendingQuote?.text).toMatch(/\nline-5\n[\s\S]+line-39\n/);
  expect(useToasts.getState().items.at(-1)).toMatchObject({ kind: "success", title: expect.stringContaining("35줄"), detail: expect.stringMatching(/64 KiB.+보관 범위/) });
});

it.each([
  [{ start: 0, end: 0, oldest: 0, data: "" }, "출력이 없습니다"],
  [{ start: 8, end: 8, oldest: 8, data: "" }, "보관 범위"],
  [{ start: 8, end: 9, oldest: 0, data: "" }, "불러오지 못했습니다"],
  [new Response("사라짐", { status: 404 }), "더 이상 읽을 수 없습니다"],
  [new Response("바뀜", { status: 409 }), "더 이상 읽을 수 없습니다"],
] as const)("distinguishes history responses %#", async (page, message) => {
  await hiddenTab();
  handle = ({ url }) => url.includes("/history?") ? page : undefined;
  await menu(2, "quote-output");
  expect(useToasts.getState().items.at(-1)?.title).toContain(message);
  expect(useUI.getState().pendingQuote).toBeFalsy();
});

it("discards a late history read when the quote destination changes", async () => {
  await hiddenTab();
  const later = pending<unknown>();
  handle = ({ url }) => url.includes("/history?") ? later.promise : undefined;
  await menu(2, "quote-output");
  await render(<TerminalPanel workspaceId="w" quoteSessionKey="p~other" />);
  await act(async () => { later.resolve({ start: 0, end: 3, oldest: 0, data: btoa("log") }); });
  expect(useUI.getState().pendingQuote).toBeFalsy();
});
