import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { progressArrived, progressOf, progressReplaced } from "./progress";
import { conversationsShown, seeEnds } from "./progress-seen";
import { sessionRemoved } from "./session-lifecycle";

const done = (ended: number) => ({ state: "done", ended }) as const;
let posts: [string, unknown][] = [];
let answer: () => Promise<Response>;
let focused = true;
let visible: DocumentVisibilityState = "visible";
let page: EventTarget & { visibilityState?: string; hasFocus?: () => boolean };
let win: EventTarget;

beforeEach(() => {
  posts = [];
  focused = true;
  visible = "visible";
  answer = async () => new Response(null, { status: 204 });
  win = new EventTarget();
  page = Object.defineProperties(new EventTarget(), {
    visibilityState: { get: () => visible },
    hasFocus: { value: () => focused },
  });
  vi.stubGlobal("window", win);
  vi.stubGlobal("document", page);
  vi.stubGlobal("fetch", vi.fn((url: string, init: RequestInit) => {
    posts.push([url, JSON.parse(String(init.body))]);
    return answer();
  }));
});

afterEach(() => {
  for (const key of ["p~a", "p~b"]) sessionRemoved(key);
  progressReplaced({});
  vi.unstubAllGlobals();
});

describe("the end of work the user looks at", () => {
  it("is no news, and the Daemon hears of it once", () => {
    const stop = conversationsShown(["p~a"]);
    progressArrived("p~a", done(50));
    progressArrived("p~a", done(50));
    progressArrived("p~b", done(60));
    expect(progressOf("p~a").state).toBe("idle");
    expect(progressOf("p~b").state).toBe("done");
    expect(posts).toEqual([["/api/sessions/p~a/seen", { ended: 50 }]]);
    progressArrived("p~a", done(70));
    expect(posts).toHaveLength(2);
    // The conversation left the screen.
    stop();
    progressArrived("p~a", done(80));
    expect(progressOf("p~a").state).toBe("done");
    expect(posts).toHaveLength(2);
  });

  it("stays news while nobody looks at the window, until they do", () => {
    focused = false;
    const stop = conversationsShown(["p~a"]);
    progressArrived("p~a", done(50));
    expect(progressOf("p~a").state).toBe("done");
    visible = "hidden";
    focused = true;
    win.dispatchEvent(new Event("focus"));
    expect(progressOf("p~a").state).toBe("done");
    visible = "visible";
    page.dispatchEvent(new Event("visibilitychange"));
    expect(progressOf("p~a").state).toBe("idle");
    expect(posts).toHaveLength(1);
    stop();
  });

  it("is seen when its conversation is opened, or marked as seen from a list", () => {
    progressArrived("p~a", { state: "failed", ended: 50 });
    progressArrived("p~b", done(60));
    conversationsShown(["p~a"])();
    expect(progressOf("p~a").state).toBe("idle");
    seeEnds(["p~a", "p~b", "p~unknown"]);
    expect(progressOf("p~b").state).toBe("idle");
    expect(posts.map(([url]) => url)).toEqual(["/api/sessions/p~a/seen", "/api/sessions/p~b/seen"]);
  });

  it("is told again when the Daemon did not hear it", async () => {
    answer = async () => new Response("no", { status: 502 });
    const stop = conversationsShown(["p~a"]);
    progressArrived("p~a", done(50));
    await vi.waitFor(() => expect(posts).toHaveLength(1));
    await new Promise((resolve) => setTimeout(resolve));
    // A new state still says that nobody looked.
    progressReplaced({ "p~a": done(50) });
    expect(progressOf("p~a").state).toBe("idle");
    expect(posts).toHaveLength(2);
    stop();
  });
});
