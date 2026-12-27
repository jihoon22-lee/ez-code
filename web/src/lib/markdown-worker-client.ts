import type { MarkdownRenderEnv } from "./markdown-shiki";
import type { MarkdownWorkerRequest, MarkdownWorkerResponse } from "./markdown-worker";

type PendingJob = {
  resolve: (html: string | null) => void;
};

let worker: Worker | null = null;
let workerUnavailable = false;
let nextId = 1;
const pending = new Map<number, PendingJob>();

// Bound queued jobs so fast scrolling through thousands of turns never builds
// an unbounded backlog inside the worker.
const MAX_PENDING_JOBS = 48;

export function hasMarkdownWorkerSupport(): boolean {
  return !workerUnavailable && typeof window !== "undefined" && typeof Worker === "function";
}

function dropPending() {
  for (const [, job] of pending) job.resolve(null);
  pending.clear();
}

function getWorker(): Worker | null {
  if (!hasMarkdownWorkerSupport()) return null;
  if (worker) return worker;
  try {
    const instance = new Worker(new URL("./markdown-worker.ts", import.meta.url), { type: "module" });
    instance.addEventListener("message", (ev: MessageEvent<MarkdownWorkerResponse>) => {
      const msg = ev.data;
      if (!msg || typeof msg.id !== "number") return;
      const job = pending.get(msg.id);
      if (!job) return;
      pending.delete(msg.id);
      job.resolve(typeof msg.html === "string" ? msg.html : null);
    });
    instance.addEventListener("error", () => {
      workerUnavailable = true;
      worker = null;
      dropPending();
    });
    worker = instance;
    return worker;
  } catch {
    workerUnavailable = true;
    return null;
  }
}

export function renderMarkdownInWorker(
  source: string,
  opts?: Pick<MarkdownRenderEnv, "folder" | "maxHighlightChars" | "skipHighlight">,
  signal?: AbortSignal,
): Promise<string | null> {
  if (signal?.aborted) return Promise.resolve(null);
  const w = getWorker();
  if (!w) return Promise.resolve(null);
  if (pending.size >= MAX_PENDING_JOBS) {
    const oldest = pending.entries().next().value;
    if (oldest) {
      pending.delete(oldest[0]);
      oldest[1].resolve(null);
    }
  }
  const id = nextId++;
  return new Promise<string | null>((resolve) => {
    const cleanup = () => {
      signal?.removeEventListener("abort", onAbort);
    };
    const onAbort = () => {
      if (pending.delete(id)) {
        cleanup();
        resolve(null);
      }
    };
    if (signal) signal.addEventListener("abort", onAbort, { once: true });
    pending.set(id, {
      resolve: (html) => {
        cleanup();
        resolve(html);
      },
    });
    const req: MarkdownWorkerRequest = {
      id,
      source,
      folder: opts?.folder,
      maxHighlightChars: opts?.maxHighlightChars,
      skipHighlight: opts?.skipHighlight,
    };
    try {
      w.postMessage(req);
    } catch {
      pending.delete(id);
      cleanup();
      resolve(null);
    }
  });
}

/** Test helper: resets worker state and closes any active worker. */
export function resetMarkdownWorkerForTest() {
  if (worker) {
    worker.terminate();
    worker = null;
  }
  workerUnavailable = false;
  dropPending();
}
