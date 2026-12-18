// @vitest-environment happy-dom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Project, Provider } from "../../lib/types";
import { NativeAutomationsSection } from "./NativeAutomationsSection";

const provider263: Provider = {
  id: "oc-263",
  name: "OpenCode 2.6.3",
  protocol: "v2",
  version: "2.6.3",
  lifecycle: "running",
  epoch: "ep-1",
  health: { api: true },
  models: ["gpt-5"],
  agents: ["build"],
};

const projectOne: Project = {
  id: "proj-1",
  name: "ez-code",
  directory: "/tmp/ez-code",
  workspaces: [{ id: "ws-1", directory: "/tmp/ez-code", primary: true }],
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
                id: "auto_1",
                name: "야간 린트 점검",
                paused: false,
                timeout: 90000,
                trigger: { type: "cron", cron: "0 2 * * *" },
                action: { type: "command", command: "pnpm lint" },
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (method === "POST" && url.includes("/automations/auto_1/run?")) {
        return new Response(JSON.stringify({ ok: true }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (method === "POST" && url.includes("/automations/auto_1/pause?")) {
        return new Response(JSON.stringify({ ok: true }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response("not found", { status: 404 });
    });

    await act(async () => {
      root.render(<NativeAutomationsSection providers={[provider263]} projects={[projectOne]} />);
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
      expect.stringContaining("/api/providers/oc-263/automations/auto_1/run?project=proj-1&workspace=ws-1"),
      expect.objectContaining({ method: "POST" }),
    );

    const pauseBtn = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.includes("중지"));
    expect(pauseBtn).toBeTruthy();
    await act(async () => {
      pauseBtn!.click();
    });
    await flush();

    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringContaining("/api/providers/oc-263/automations/auto_1/pause?project=proj-1&workspace=ws-1"),
      expect.objectContaining({ method: "POST" }),
    );
  });
});
