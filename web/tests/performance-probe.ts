import { type Page } from "@playwright/test";

export async function installPerformanceProbe(page: Page, synthetic: boolean) {
  await page.addInitScript(({ synthetic }) => {
    type Stream = { tracked: Set<string> };
    const limit = 4096;
    const streams = new Map<EventSource, Stream>();
    const textEvents = new Map<string, number>();
    const mutationsByPane = new Map<string, number>();
    const samples: number[] = [];
    const frameDeltas: number[] = [];
    let maxStreams = 0;
    let streamsOpened = 0;
    let streamErrors = 0;
    let mutations = 0;
    let mutationBatches = 0;
    let maxDOMNodes = 0;
    let longTasks = 0;
    let longTaskMs = 0;
    let measuring = false;
    let phaseStart = 0;
    let previousFrame: number | undefined;
    let nextFrame = 0;
    const record = (list: number[], value: number) => {
      if (list.length < limit) list.push(value);
    };
    const watch = (source: EventSource) => {
      const tracked = new Set(new URL(source.url, location.href).searchParams.getAll("session"));
      streams.set(source, { tracked });
      if (measuring) {
        maxStreams = Math.max(maxStreams, streams.size);
        streamsOpened++;
      }
      const observeText = (event: Event) => {
        if (!measuring) return;
        try {
          const { key } = JSON.parse((event as MessageEvent).data);
          if (tracked.has(key)) textEvents.set(key, (textEvents.get(key) ?? 0) + 1);
        } catch {
          // Live traffic may include a message for another visible owner.
        }
      };
      source.addEventListener("text", observeText);
      source.addEventListener("text-delta", observeText);
      source.addEventListener("error", () => { if (measuring) streamErrors++; });
      const close = source.close.bind(source);
      source.close = () => { streams.delete(source); close(); };
    };
    Object.assign(window, { __ezPerfTrackSource: watch });
    if (!synthetic) {
      const Native = window.EventSource;
      window.EventSource = class extends Native {
        constructor(...parameters: ConstructorParameters<typeof EventSource>) {
          super(...parameters);
          watch(this);
        }
      };
    }
    document.addEventListener("keydown", (event) => {
      if (!measuring || event.key !== "x" || !(event.target instanceof HTMLTextAreaElement) ||
        !event.target.closest("[data-session-key]")) return;
      const start = performance.now();
      window.requestAnimationFrame(() => window.requestAnimationFrame(() => {
        if (measuring) record(samples, performance.now() - start);
      }));
    }, { capture: true });
    const observer = new MutationObserver((entries) => {
      if (!measuring) return;
      mutations += entries.length;
      mutationBatches++;
      const owners = new Set<string>();
      for (const entry of entries) {
        const element = entry.target instanceof Element ? entry.target : entry.target.parentElement;
        if (!element?.closest("[data-conversation-history]")) continue;
        const pane = element.closest("[data-session-key]") as HTMLElement | null;
        if (pane?.dataset.sessionKey) owners.add(pane.dataset.sessionKey);
      }
      for (const owner of owners) mutationsByPane.set(owner, (mutationsByPane.get(owner) ?? 0) + 1);
    });
    observer.observe(document, { childList: true, subtree: true, characterData: true });
    try {
      new PerformanceObserver((list) => {
        if (!measuring) return;
        for (const entry of list.getEntries()) {
          if (entry.startTime >= phaseStart) {
            longTasks++;
            longTaskMs += entry.duration;
          }
        }
      }).observe({ type: "longtask", buffered: false });
    } catch {
      // Long Task API availability is reported separately.
    }
    const frame = (time: number) => {
      if (!measuring) return;
      if (previousFrame !== undefined) record(frameDeltas, time - previousFrame);
      previousFrame = time;
      nextFrame = window.requestAnimationFrame(frame);
    };
    let domTimer = 0;
    const trackDOM = () => { maxDOMNodes = Math.max(maxDOMNodes, document.querySelectorAll("*").length); };
    Object.assign(window, {
      __ezPerformance: {
        start(keepResources = false) {
          phaseStart = performance.now();
          measuring = true;
          samples.length = 0;
          frameDeltas.length = 0;
          maxStreams = streams.size;
          streamsOpened = 0;
          streamErrors = 0;
          mutations = 0;
          mutationBatches = 0;
          maxDOMNodes = 0;
          longTasks = 0;
          longTaskMs = 0;
          textEvents.clear();
          mutationsByPane.clear();
          previousFrame = undefined;
          trackDOM();
          if (!keepResources) performance.clearResourceTimings();
          domTimer = window.setInterval(trackDOM, 1000);
          nextFrame = window.requestAnimationFrame(frame);
        },
        stop(owners: string[]) {
          measuring = false;
          window.clearInterval(domTimer);
          window.cancelAnimationFrame(nextFrame);
          trackDOM();
          const resources = new Map<string, { requests: number; transferBytes: number; encodedBytes: number }>();
          for (const entry of performance.getEntriesByType("resource")) {
            if (!(entry instanceof PerformanceResourceTiming)) continue;
            const url = new URL(entry.name, location.href);
            if (url.origin !== location.origin) continue;
            const kind = url.pathname.endsWith(".js") ? "javascript" : url.pathname.endsWith(".css") ? "stylesheet" : undefined;
            if (!kind) continue;
            const row = resources.get(kind) ?? { requests: 0, transferBytes: 0, encodedBytes: 0 };
            row.requests++;
            row.transferBytes += entry.transferSize;
            row.encodedBytes += entry.encodedBodySize;
            resources.set(kind, row);
          }
          const declared = [...streams.values()];
          const panes = [...document.querySelectorAll<HTMLElement>("[data-session-key]")];
          const histories = owners.map((key) => panes.find((pane) => pane.dataset.sessionKey === key)
            ?.querySelector<HTMLElement>("[data-conversation-history]"));
          return {
            wallMs: performance.now() - phaseStart, typingMs: [...samples], frameIntervalsMs: [...frameDeltas],
            maxDOMElements: maxDOMNodes, mutationRecords: mutations, mutationBatches, longTasks, longTaskMs,
            supportsLongTask: PerformanceObserver.supportedEntryTypes.includes("longtask"),
            maxDocumentStreams: maxStreams, openDocumentStreams: streams.size, streamConnectionsOpened: streamsOpened, streamErrors,
            subscribedPanes: owners.map((key) => declared.filter(({ tracked }) => tracked.has(key)).length),
            textEvents: owners.map((key) => textEvents.get(key) ?? 0),
            historyMutationBatches: owners.map((key) => mutationsByPane.get(key) ?? 0),
            historyDOMElements: histories.map((history) => history?.querySelectorAll("*").length ?? 0),
            historyArticles: histories.map((history) => history?.querySelectorAll("[data-message-id]").length ?? 0),
            historyGeometry: histories.map((history) => history ? {
              clientHeight: history.clientHeight, scrollHeight: history.scrollHeight, scrollTop: Math.round(history.scrollTop),
            } : null),
            resources: Object.fromEntries(resources),
          };
        },
      },
    });
  }, { synthetic });
}

export type PageSample = {
  wallMs: number;
  typingMs: number[];
  frameIntervalsMs: number[];
  maxDOMElements: number;
  mutationRecords: number;
  mutationBatches: number;
  longTasks: number;
  longTaskMs: number;
  supportsLongTask: boolean;
  maxDocumentStreams: number;
  openDocumentStreams: number;
  streamConnectionsOpened: number;
  streamErrors: number;
  subscribedPanes: number[];
  textEvents: number[];
  historyMutationBatches: number[];
  historyDOMElements: number[];
  historyArticles: number[];
  historyGeometry: ({ clientHeight: number; scrollHeight: number; scrollTop: number } | null)[];
  resources: Record<string, { requests: number; transferBytes: number; encodedBytes: number }>;
};

export function percentiles(values: number[]) {
  const ordered = [...values].sort((a, b) => a - b);
  const pick = (percent: number) => ordered[Math.max(0, Math.ceil(ordered.length * percent) - 1)] ?? null;
  return { samples: ordered.length, p50: pick(0.5), p95: pick(0.95), max: ordered.at(-1) ?? null };
}
