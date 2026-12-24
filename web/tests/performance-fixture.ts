import { type Page } from "@playwright/test";

export type PerfDescriptor = {
  sessions: [{ key: string; title: string }, { key: string; title: string }];
  workspace?: string;
  knownSessionCount: number;
  knownMessageCounts: [number, number];
  rootEntries?: number;
  treeLastFile?: string;
  format?: 1;
  sampleMs?: number;
  historyPages?: number;
  treePages?: number;
  typingSamples?: number;
  synthetic?: boolean;
  minimumTextEvents?: number;
  cpuThrottleRate?: number;
};

const provider = "provider-fixture";
const epoch = "fixture-epoch";
const size = 60;
const workspace = "perf-workspace";
const project = "perf-project";
const rootEntries = 1024;

export const browserOnlyDescriptor: PerfDescriptor = {
  sessions: [{ key: "perf-session-0", title: "Perf session 0" }, { key: "perf-session-1", title: "Perf session 1" }],
  workspace, knownSessionCount: 100, knownMessageCounts: [5000, 5000], rootEntries, synthetic: true,
};

export async function installBrowserOnlyFixture(page: Page) {
  const descriptor = browserOnlyDescriptor;
  await page.addInitScript(({ providerEpoch, selectedKeys }) => {
    class FixtureEventSource extends EventTarget {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;
      readyState = 0;
      onopen: ((event: Event) => void) | null = null;
      onerror: ((event: Event) => void) | null = null;
      url: string;
      timer?: number;
      constructor(path: string | URL) {
        super();
        this.url = new URL(path, location.href).href;
        (window as unknown as { __ezPerfTrackSource?: (source: EventSource) => void }).__ezPerfTrackSource?.(this as unknown as EventSource);
        window.setTimeout(() => {
          if (this.readyState === FixtureEventSource.CLOSED) return;
          this.readyState = FixtureEventSource.OPEN;
          const event = new Event("open");
          this.onopen?.(event);
          this.dispatchEvent(event);
          const keys = new URL(this.url).searchParams.getAll("session").filter((key) => selectedKeys.includes(key));
          let tick = 0;
          this.timer = window.setInterval(() => {
            tick++;
            for (const key of keys) {
              const id = "perf-live-" + key;
              const text = "Local generated browser fixture **stream sample** ".repeat(1 + (tick % 80));
              this.dispatchEvent(new MessageEvent("text", {
                data: JSON.stringify({ key, providerEpoch, id, role: "assistant", text }), lastEventId: "perf:" + (tick + 100),
              }));
            }
          }, 75);
        }, 20);
      }
      close() {
        this.readyState = FixtureEventSource.CLOSED;
        window.clearInterval(this.timer);
      }
    }
    window.EventSource = FixtureEventSource as unknown as typeof EventSource;
  }, { providerEpoch: epoch, selectedKeys: descriptor.sessions.map(({ key }) => key) });

  const projects = [{
    id: project, name: "Performance fixture", directory: "/fixture/performance", order: 0, favorite: false,
    workspaces: [{ id: workspace, directory: "/fixture/performance", host: "local" }],
  }];
  const sessionRows = Array.from({ length: descriptor.knownSessionCount }, (_, index) => ({
    key: "perf-session-" + index, native: "native-fixture-" + index, project, workspace, provider,
    model: "demo/demo", agent: "build", title: "Perf session " + index, updated: 1000 - index,
    status: index < 2 ? "running" : "idle", attention: { known: true, permissions: 0, questions: 0 },
  }));
  const providers = [{ id: provider, name: "Performance fixture", version: "fixture", lifecycle: "running", epoch,
    models: ["demo/demo"], agents: ["build"], health: { api: true, stream: true, process: true }, capabilities: { reasons: {} } }];
  await page.route("**/api/**", async (route) => {
    const url = new URL(route.request().url());
    const path = url.pathname;
    if (path === "/api/state") {
      return route.fulfill({ json: { epoch: "fixture-generation", revision: 0, cloneRoot: "/fixture", projects, providers, sessions: sessionRows } });
    }
    if (path === "/api/search") {
      const query = (url.searchParams.get("q") ?? "").toLowerCase();
      return route.fulfill({ json: { items: sessionRows.filter((row) =>
        row.key.includes(query) || row.title.toLowerCase().includes(query),
      ).slice(0, 20).map((row) => ({
        kind: "session", id: row.key, session: row.key, title: row.title, project: row.project,
        provider: row.provider, workspace: row.workspace, status: row.status,
      })) } });
    }
    if (path.endsWith("/messages")) {
      const key = decodeURIComponent(path.split("/")[3]);
      const selected = descriptor.sessions.findIndex((row) => row.key === key);
      const upper = Number(url.searchParams.get("cursor") ?? descriptor.knownMessageCounts[selected] ?? 1);
      const lower = Math.max(0, upper - size);
      return route.fulfill({ json: { epoch, revision: 0, ...(lower === 0 ? {} : { older: String(lower) }),
        messages: Array.from({ length: upper - lower }, (_, index) => {
          const sequence = lower + index + 1;
          return {
            id: "fixture-message-" + sequence,
            role: sequence % 2 ? "assistant" : "user",
            text: "Fixture line " + sequence + " with a representative paragraph, including `inline code`. " +
              (sequence % 3 === 0 ? "\n\n```txt\nThis code remains plain text.\n```" : ""),
          };
        }),
      } });
    }
    if (path.endsWith("/tree")) {
      const index = Number(url.searchParams.get("cursor") ?? 0);
      const next = Math.min(index + 128, rootEntries);
      return route.fulfill({ json: {
        entries: Array.from({ length: next - index }, (_, offset) => {
          const name = "fixture-" + String(index + offset).padStart(4, "0") + ".txt";
          return { name, path: name, kind: "file", size: 128 };
        }),
        ...(next === rootEntries ? {} : { nextCursor: String(next) }),
      } });
    }
    if (path === "/api/workflows") return route.fulfill({ json: { workflows: [] } });
    if (path === "/api/attention" || path === "/api/tasks" || path.endsWith("/execution")) {
      return route.fulfill({ json: { items: [], revision: 0 } });
    }
    if (path.endsWith("/surface")) {
      const key = path.startsWith("/api/overview") ? "overview" : decodeURIComponent(path.split("/")[3]);
      const id = "status-" + (path.startsWith("/api/projects") ? "project-" : "") + key;
      const changes = [{ version: "1.0", updateDataModel: { surfaceId: id, path: "/status", value: "fixture" } }];
      return route.fulfill({ json: url.searchParams.has("delta") ? changes : [
        { version: "1.0", createSurface: { surfaceId: id, catalogId: "https://a2ui.org/specification/v1_0/catalogs/basic/catalog.json" } },
        { version: "1.0", updateComponents: { surfaceId: id, components: [{ id: "root", component: "Text", text: { "@path": "/status" } }] } },
        ...changes,
      ] });
    }
    return route.continue();
  });
}
