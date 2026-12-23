// @vitest-environment happy-dom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Project, Provider, Session } from "../../lib/types";
import { NativeAutomationsSection, type NativeAutomation } from "./NativeAutomationsSection";
import { baseProvider } from "../../lib/wire-fixtures";

const provider263: Provider = {
  ...baseProvider,
  id: "oc-263",
  name: "OpenCode 2.6.3",
  protocol: "v2",
  version: "2.6.3",
  lifecycle: "running",
  epoch: "ep-1",
  health: { process: true, api: true, stream: false },
  models: ["gpt-5"],
  agents: ["build"],
};

const projectOne: Project = {
  id: "proj-1",
  name: "ez-code",
  directory: "/tmp/ez-code",
  order: 0,
  favorite: false,
  workspaces: [{ id: "ws-1", host: "h", directory: "/tmp/ez-code", primary: true }],
};

async function flush() {
  for (let i = 0; i < 6; i++) {
    await act(async () => {
      await Promise.resolve();
    });
  }
}

describe("NativeAutomationsSection", () => {
  const fetchMock = vi.fn();
  let host: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
    fetchMock.mockReset();
    vi.stubGlobal("fetch", fetchMock);
    host = document.createElement("div");
    document.body.appendChild(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    await act(async () => {
      root.unmount();
    });
    host.remove();
    vi.unstubAllGlobals();
  });

  it("lists OpenCode 2.6.3 automations and sends run + pause actions", async () => {
    fetchMock.mockImplementation(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (method === "GET" && url.includes("/api/providers/oc-263/automations?")) {
        return new Response(
          JSON.stringify({
            supported: true,
            automations: [
              {
                id: "aut_1",
                name: "야간 린트 점검",
                paused: false,
                timeout: "90 seconds",
                trigger: { type: "cron", cron: "0 2 * * *" },
                action: { type: "shell", command: "pnpm lint" },
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (method === "POST" && url.includes("/automations/aut_1/run?")) {
        return new Response(JSON.stringify({ ok: true }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (method === "POST" && url.includes("/automations/aut_1/pause?")) {
        return new Response(JSON.stringify({ ok: true }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response("not found", { status: 404 });
    });

    await act(async () => {
      root.render(<NativeAutomationsSection providers={[provider263]} projects={[projectOne]} sessions={[]} />);
    });
    await flush();

    expect(host.textContent).toContain("야간 린트 점검");
    expect(host.textContent).toContain("pnpm lint");

    const buttons = Array.from(host.querySelectorAll("button"));
    const runBtn = buttons.find((b) => b.textContent?.includes("실행"));
    expect(runBtn).toBeTruthy();
    await act(async () => {
      runBtn!.click();
    });
    await flush();

    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringContaining("/api/providers/oc-263/automations/aut_1/run?project=proj-1&workspace=ws-1"),
      expect.objectContaining({ method: "POST" }),
    );

    const pauseBtn = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.includes("중지"));
    expect(pauseBtn).toBeTruthy();
    await act(async () => {
      pauseBtn!.click();
    });
    await flush();

    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringContaining("/api/providers/oc-263/automations/aut_1/pause?project=proj-1&workspace=ws-1"),
      expect.objectContaining({ method: "POST" }),
    );
  });

  const owner: Session = {
    key: "oc-263~ses_owner", native: "ses_owner", provider: "oc-263",
    title: "로컬 세션", project: projectOne.id, workspace: "ws-1", status: "idle", agent: "",
    updated: 1, attention: { known: true, permissions: 0, questions: 0 },
  };

  async function renderEditor(items: NativeAutomation[], sessions: Session[] = [owner]) {
    const captured: { method: string; body: Record<string, unknown>; store: string | null }[] = [];
    fetchMock.mockImplementation(async (input: RequestInfo | URL, init: RequestInit) => {
      const url = new URL(String(input), "http://localhost");
      expect(url.searchParams.get("workspace")).toBe("ws-1");
      expect(url.searchParams.get("project")).toBe(projectOne.id);
      const method = init.method ?? "GET";
      if (method === "GET") return Response.json({ supported: true, automations: items });
      captured.push({ method, body: JSON.parse(String(init.body)), store: new Headers(init.headers).get("X-Ez-Session-Store") });
      return Response.json({ data: { id: "aut_1" } });
    });
    await act(async () => {
      root.render(<NativeAutomationsSection providers={[provider263]} projects={[projectOne]} sessions={sessions} />);
    });
    await flush();
    return captured;
  }

  async function clickButton(label: string) {
    const button = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.trim() === label);
    expect(button, label).toBeTruthy();
    await act(async () => { button!.click(); });
  }

  async function field(id: string, value: string) {
    const el = document.getElementById(id)!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), "value")!.set!.call(el, value);
      el.dispatchEvent(new Event(el.tagName === "SELECT" ? "change" : "input", { bubbles: true }));
    });
  }

  async function submit() {
    await act(async () => {
      document.querySelector('[role="dialog"] form')!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
    });
    await flush();
  }

  it.each(["shell", "code", "prompt"])("sends scoped create and update bodies for %s", async (kind) => {
    const content = kind === "shell" ? "git status" : kind === "code" ? "return {}" : "확인";
    const action = { type: kind, [kind === "shell" ? "command" : kind]: content };
    const extra = kind === "prompt" ? { to: { session: owner.native } } : kind === "code" ? { args: { n: 1 } } : {};
    const trigger = { type: "cron", cron: "30 8 * * 1-5" };
    const writes = await renderEditor([{
      id: "aut_1", name: "검토", sessionID: owner.native, status: "active",
      timeout: kind === "prompt" ? undefined : "1 hour", action: { ...action, ...extra }, trigger: { ...trigger, tz: "Asia/Seoul" },
    }]);
    await clickButton("자동화 만들기");
    await field("auto-name", "검토");
    await field("auto-kind", kind);
    await field("auto-body", content);
    await field("auto-cron", "  ");
    await submit();
    expect(writes).toHaveLength(0);
    await field("auto-cron", trigger.cron);
    await submit();
    expect(writes).toEqual([{ method: "POST", store: "v1:", body: {
      name: "검토", action, trigger, sessionID: "ses_owner", ...(kind !== "prompt" && { timeout: "2 minutes" }),
    } }]);

    await clickButton("편집");
    expect((document.getElementById("auto-session") as HTMLSelectElement).disabled).toBe(true);
    await field("auto-name", "수정");
    await submit();
    expect(writes[1]).toEqual({ method: "PATCH", store: "v1:", body: {
      name: "수정", action: { ...action, ...extra }, trigger: { ...trigger, tz: "Asia/Seoul" },
      ...(kind !== "prompt" && { timeout: "1 hour" }),
    } });
  });

  it("preserves non-cron triggers, clears timeout when switching to prompt and filters session owners", async () => {
    const writes = await renderEditor([{
      id: "aut_daily", name: "로컬", sessionID: owner.native, action: { type: "code", code: "check" },
      timeout: "30 seconds", trigger: { type: "every", every: "1 hour" },
    }], [owner, ...[{ project: "other" }, { provider: "other" }, { storageScope: "old" },
      { workspace: "next" }, { readOnlyReview: true }, { archived: true }].map((patch, n) => ({
      ...owner, ...patch, key: "other" + n, native: "ses_other" + n,
    }))]);
    await clickButton("편집");
    expect(document.querySelectorAll("#auto-session option")).toHaveLength(2);
    expect(document.getElementById("auto-cron")).toBeNull();
    await field("auto-kind", "prompt");
    await field("auto-body", "검토");
    expect(document.getElementById("auto-timeout")).toBeNull();
    await submit();
    expect(writes[0].body).toEqual({ name: "로컬", action: { type: "prompt", prompt: "검토" }, timeout: false });
  });

  it("reports an unavailable server, with no submit action", async () => {
    fetchMock.mockResolvedValueOnce(Response.json({ supported: false, reason: "현재 작업 경로에서 꺼짐", automations: [] }));
    await act(async () => {
      root.render(<NativeAutomationsSection providers={[provider263]} projects={[projectOne]} sessions={[owner]} />);
    });
    await flush();
    expect(host.textContent).toContain("현재 작업 경로에서 꺼짐");
    await clickButton("자동화 만들기");
    expect(document.getElementById("auto-body")).toBeNull();
  });
});
