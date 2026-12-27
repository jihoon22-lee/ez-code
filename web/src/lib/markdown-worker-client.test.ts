// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from "vitest";
import { getWorkerCachedMarkdownHtml, putWorkerCachedMarkdownHtml, renderMarkdownHtml } from "./markdown";
import { hasMarkdownWorkerSupport, renderMarkdownInWorker, resetMarkdownWorkerForTest } from "./markdown-worker-client";
import type { MarkdownWorkerRequest, MarkdownWorkerResponse } from "./markdown-worker";

class MockWorker {
  static instances: MockWorker[] = [];
  private listeners = new Map<string, Array<(ev: unknown) => void>>();
  posted: MarkdownWorkerRequest[] = [];
  terminated = false;
  constructor() {
    MockWorker.instances.push(this);
  }
  addEventListener(type: string, fn: (ev: unknown) => void) {
    this.listeners.set(type, [...(this.listeners.get(type) ?? []), fn]);
  }
  postMessage(req: MarkdownWorkerRequest) {
    this.posted.push(req);
  }
  reply(res: MarkdownWorkerResponse) {
    for (const fn of this.listeners.get("message") ?? []) fn({ data: res });
  }
  fail() {
    for (const fn of this.listeners.get("error") ?? []) fn(new Event("error"));
  }
  terminate() {
    this.terminated = true;
  }
}

afterEach(() => {
  resetMarkdownWorkerForTest();
  MockWorker.instances = [];
  vi.unstubAllGlobals();
});

describe("markdown-worker-client", () => {
  it("resolves rendered HTML from the worker and shares it through worker cache", async () => {
    vi.stubGlobal("Worker", MockWorker);
    expect(hasMarkdownWorkerSupport()).toBe(true);

    const src = "```ts\nconst x = 1;\n```";
    const promise = renderMarkdownInWorker(src, { folder: "/repo" });
    expect(MockWorker.instances).toHaveLength(1);
    const req = MockWorker.instances[0].posted[0];
    expect(req.source).toBe(src);
    expect(req.folder).toBe("/repo");

    const rendered = `<div class="ez-code-block" data-lang="ts"><pre class="shiki">x</pre></div>`;
    MockWorker.instances[0].reply({ id: req.id, html: rendered });
    expect(await promise).toBe(rendered);

    putWorkerCachedMarkdownHtml(src, rendered, { folder: "/repo" });
    expect(getWorkerCachedMarkdownHtml(src, { folder: "/repo" })).toBe(rendered);
    expect(renderMarkdownHtml(src, { folder: "/repo" })).toBe(rendered);
  });

  it("cancels pending worker requests when aborted and falls back cleanly on worker error", async () => {
    vi.stubGlobal("Worker", MockWorker);
    const controller = new AbortController();
    const aborted = renderMarkdownInWorker("```go\npackage main\n```", undefined, controller.signal);
    controller.abort();
    expect(await aborted).toBeNull();

    const pending = renderMarkdownInWorker("```go\nfunc f() {}\n```");
    MockWorker.instances[0].fail();
    expect(await pending).toBeNull();
    expect(hasMarkdownWorkerSupport()).toBe(false);
  });
});
