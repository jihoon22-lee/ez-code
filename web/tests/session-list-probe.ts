import type { Page } from "@playwright/test";

// The page's half of session-list.pw.ts: an EventSource that replays frames
// at set times, and what is watched meanwhile (when a mark reaches the page's
// text, long tasks, frames). It knows no component; see session-list-fixture.ts
// for what a mark is.

export interface PageFrame {
  at: number;
  kind: string;
  data: string;
  mark?: string;
}

export interface ReplayResult {
  /** Per frame, in ms after the replay's start: when it was sent, and when its mark (or a later one) was first in the page. */
  sent: number[];
  overview: (number | null)[];
  sidebar: (number | null)[];
  /** How often the fault blocked the page. */
  blocks: number;
}

export interface PhaseResult {
  wallMs: number;
  frameTimes: number[];
  longTasks: number[];
  /** Time spent in this probe's own mutation callback, which the script time includes. */
  observerMs: number;
}

export interface ListProbe {
  /** The app has opened its stream and was sent the state. */
  ready(): boolean;
  /**
   * `countFrames` keeps an animation frame requested all the time. That alone
   * makes the page draw 60 times a second, which costs a quarter of a CPU
   * slowed down four times while the running dots move: not for a phase whose
   * other numbers count.
   */
  start(countFrames: boolean): void;
  stop(): PhaseResult;
  /**
   * Sends the frames at their times. Returns when the replay starts, in ms
   * since the epoch. `block` is a fault: before every so many marked frames
   * the page does nothing for `ms`.
   */
  replay(frames: PageFrame[], block: { every: number; ms: number } | null): number;
  /** Every frame was sent, and every mark was seen or `patience` ms have passed since. */
  settled(patience: number): boolean;
  result(): ReplayResult;
  /** How long a fixed piece of work takes: how fast this page's CPU is right now. */
  speed(): number;
  /** Marks of `sessions` the overview lays out right now (what is in the DOM but not displayed does not count). */
  laidOut(sessions: string[]): string[];
}

export async function installListProbe(page: Page, generation: string, snapshot: unknown) {
  await page.addInitScript(({ generation, snapshot }) => {
    const MARK = /\b([a-z])(\d+)#(\d+)\b/g;
    let stream: EventTarget | undefined;
    let serial = 1;
    const send = (kind: string, data: string) =>
      stream!.dispatchEvent(new MessageEvent(kind, { data, lastEventId: `${generation}:${++serial}` }));

    class ReplayEventSource extends EventTarget {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;
      readyState = 0;
      onopen: ((event: Event) => void) | null = null;
      onerror: ((event: Event) => void) | null = null;
      url: string;
      constructor(path: string | URL) {
        super();
        this.url = new URL(path, location.href).href;
        window.setTimeout(() => {
          if (this.readyState === ReplayEventSource.CLOSED) return;
          this.readyState = ReplayEventSource.OPEN;
          const event = new Event("open");
          this.onopen?.(event);
          this.dispatchEvent(event);
          stream = this;
          // A Daemon's stream begins with the whole state.
          send("snapshot", JSON.stringify(snapshot));
        }, 15);
      }
      close() {
        this.readyState = ReplayEventSource.CLOSED;
        if (stream === this) stream = undefined;
      }
    }
    window.EventSource = ReplayEventSource as unknown as typeof EventSource;

    // ---- marks -> the frames that wait for them, oldest first
    type Region = "overview" | "sidebar";
    const waiting = { overview: new Map<string, { revision: number; frame: number }[]>(), sidebar: new Map<string, { revision: number; frame: number }[]>() };
    let origin = 0;
    let sent: number[] = [];
    let seen: Record<Region, (number | null)[]> = { overview: [], sidebar: [] };
    let missing = 0;
    let blocks = 0;
    let sentAll = Infinity;
    let observerMs = 0;

    const regionOf = (node: Node): Region =>
      (node instanceof Element ? node : node.parentElement)?.closest("[data-sidebar-session]") ? "sidebar" : "overview";

    // Reads text only: anything that asks for layout here would be part of
    // what is measured.
    const read = (text: string, region: Region, now: number) => {
      for (const [, channel, revision, session] of text.matchAll(MARK)) {
        const queue = waiting[region].get(channel + session);
        while (queue?.length && queue[0].revision <= Number(revision)) {
          seen[region][queue.shift()!.frame] = now - origin;
          if (region === "overview") missing--;
        }
      }
    };
    new MutationObserver((records) => {
      const now = performance.now();
      for (const { type, target, addedNodes } of records) {
        if (type === "characterData") {
          read((target as CharacterData).data, regionOf(target), now);
          continue;
        }
        for (const added of addedNodes) {
          if (!added.textContent?.includes("#")) continue;
          // One node can bring several rows, and rows of both regions.
          const texts = document.createTreeWalker(added, NodeFilter.SHOW_TEXT);
          for (let node: Node | null = added.nodeType === Node.TEXT_NODE ? added : texts.nextNode(); node; node = texts.nextNode()) {
            read((node as Text).data, regionOf(node), now);
          }
        }
      }
      observerMs += performance.now() - now;
    }).observe(document, { subtree: true, childList: true, characterData: true });

    // ---- long tasks and frames
    const tasks: { start: number; ms: number }[] = [];
    const collect = (entries: PerformanceEntry[]) => {
      for (const entry of entries) tasks.push({ start: entry.startTime, ms: entry.duration });
    };
    const longTasks = new PerformanceObserver((list) => collect(list.getEntries()));
    longTasks.observe({ type: "longtask", buffered: false });
    let phaseStart = 0;
    let observerStart = 0;
    let frameTimes: number[] = [];
    let previous = 0;
    let request = 0;
    const tick = (now: number) => {
      if (previous) frameTimes.push(now - previous);
      previous = now;
      request = requestAnimationFrame(tick);
    };

    const probe: ListProbe = {
      ready: () => stream !== undefined,
      start(countFrames) {
        phaseStart = performance.now();
        observerStart = observerMs;
        frameTimes = [];
        previous = 0;
        if (countFrames) request = requestAnimationFrame(tick);
      },
      stop() {
        cancelAnimationFrame(request);
        collect(longTasks.takeRecords());
        const end = performance.now();
        return {
          wallMs: end - phaseStart,
          frameTimes,
          longTasks: tasks.filter((task) => task.start >= phaseStart && task.start < end).map((task) => task.ms),
          observerMs: observerMs - observerStart,
        };
      },
      replay(frames, block) {
        origin = performance.now() + 100;
        sent = [];
        seen = { overview: frames.map(() => null), sidebar: frames.map(() => null) };
        missing = 0;
        blocks = 0;
        sentAll = Infinity;
        for (const [frame, { mark }] of frames.entries()) {
          const parts = mark && [...mark.matchAll(MARK)][0];
          if (!parts) continue;
          missing++;
          for (const region of ["overview", "sidebar"] as const) {
            const key = parts[1] + parts[3];
            const queue = waiting[region].get(key) ?? [];
            queue.push({ revision: Number(parts[2]), frame });
            waiting[region].set(key, queue);
          }
        }
        // One frame per task, as the browser hands out the frames of a real
        // stream: an update is rendered before the next frame is looked at.
        // A frame that is late follows at once, without a timer's 4 ms floor.
        const late = new MessageChannel();
        let next = 0;
        let marked = 0;
        const step = () => {
          const now = performance.now();
          const due = origin + frames[next].at;
          if (now < due) {
            window.setTimeout(step, Math.ceil(due - now));
            return;
          }
          if (block && frames[next].mark && ++marked % block.every === 0) {
            blocks++;
            while (performance.now() < now + block.ms) { /* busy */ }
          }
          sent.push(performance.now() - origin);
          send(frames[next].kind, frames[next].data);
          if (++next < frames.length) late.port2.postMessage(null);
          else sentAll = performance.now();
        };
        late.port1.onmessage = step;
        step();
        return performance.timeOrigin + origin;
      },
      settled: (patience) => performance.now() - sentAll > (missing > 0 ? patience : 500),
      result: () => ({ sent, overview: seen.overview, sidebar: seen.sidebar, blocks }),
      speed() {
        // What the lists do with a snapshot: parse, copy, sort. A loop of
        // plain arithmetic does not notice when others use up the memory.
        const text = JSON.stringify(snapshot);
        const times: number[] = [];
        let rows = 0;
        for (let run = 0; run < 21; run++) {
          const start = performance.now();
          for (let i = 0; i < 5; i++) {
            const { sessions } = JSON.parse(text) as { sessions: { title: string }[] };
            rows += sessions.map((row) => ({ ...row })).sort((a, b) => a.title.localeCompare(b.title)).length;
          }
          times.push(performance.now() - start);
        }
        return rows ? times.sort((a, b) => a - b)[10] : 0;
      },
      laidOut(sessions) {
        const found = new Set<string>();
        const texts = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
        for (let node = texts.nextNode(); node; node = texts.nextNode()) {
          const element = node.parentElement!;
          if (regionOf(node) !== "overview" || !element.checkVisibility({ visibilityProperty: true, opacityProperty: true })) continue;
          const { width, height } = element.getBoundingClientRect();
          if (width > 0 && height > 0) for (const [, , , session] of (node as Text).data.matchAll(MARK)) found.add(session);
        }
        return sessions.filter((session) => found.has(session));
      },
    };
    (window as unknown as { __ezListProbe: ListProbe }).__ezListProbe = probe;
  }, { generation, snapshot });
}

/** Calls one of the probe's functions in the page. */
export function probe<K extends keyof ListProbe>(page: Page, name: K, ...args: Parameters<ListProbe[K]>): Promise<ReturnType<ListProbe[K]>> {
  return page.evaluate(
    ({ name, args }) => ((window as unknown as { __ezListProbe: Record<string, (...args: unknown[]) => unknown> }).__ezListProbe[name](...args)),
    { name: name as string, args: args as unknown[] },
  ) as Promise<ReturnType<ListProbe[K]>>;
}
