// Static render tests of the trust notice on the new-session screen. The web
// suite has no DOM (see DiagnosticsView.test.tsx), so the button is not
// clicked: the action it calls is run directly over a stubbed fetch, and the
// screen is rendered again from the store it updated.
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// A static render reads a zustand store's initial state; read the current one instead.
vi.mock("../store/app-store", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../store/app-store")>();
  type State = ReturnType<typeof actual.useAppStore.getState>;
  const useAppStore = Object.assign(<T,>(selector: (s: State) => T) => selector(actual.useAppStore.getState()), actual.useAppStore);
  return { ...actual, useAppStore };
});

import { PROJECT_TRUST_FEATURE, TRUST_ACCEPT_LABEL } from "../lib/project-trust";
import type { Project, Provider } from "../lib/types";
import { useAppStore } from "../store/app-store";
import { trustProjectConfig } from "../store/project-actions";
import { DraftSessionPane } from "./DraftSessionPane";
import { baseProvider } from "../lib/wire-fixtures";

function project(patch: Partial<Project> = {}): Project {
  return { id: "p1", name: "app", directory: "/home/u/app", workspaces: [{ id: "w1", host: "h", directory: "/home/u/app" }], order: 0, favorite: false, ...patch };
}

function provider(patch: Partial<Provider> = {}): Provider {
  return {
    ...baseProvider,
    id: "oc",
    name: "OpenCode",
    version: "1.0.0",
    protocol: "opencode",
    lifecycle: "running",
    epoch: "e1",
    models: ["m1"],
    agents: ["build"],
    health: { process: true, api: true, stream: false },
    ...patch,
  };
}

function render(state: { features?: string[]; projects: Project[]; providers: Provider[] }) {
  useAppStore.setState({ features: state.features ?? [PROJECT_TRUST_FEATURE], projects: state.projects, providers: state.providers });
  return renderToStaticMarkup(<DraftSessionPane />);
}

const NOTICE = 'data-project-trust="notice"';
const ACCEPT = 'data-project-trust="accept"';

let initial: ReturnType<typeof useAppStore.getState>;
beforeEach(() => {
  initial = useAppStore.getState();
});
afterEach(() => {
  useAppStore.setState(initial, true);
  vi.unstubAllGlobals();
});

describe("new-session trust notice", () => {
  it("shows for an untrusted Project with a config-reading Provider and closes the composer", () => {
    const html = render({ projects: [project({ configTrusted: false })], providers: [provider()] });
    expect(html).toContain(NOTICE);
    expect(html).toContain(ACCEPT);
    expect(html).toContain(TRUST_ACCEPT_LABEL);
    expect(html).toMatch(/<textarea[^>]*disabled=""/);
  });

  it("stays away without the token, for a trusted Project, an older Daemon or a Provider that reads no project config", () => {
    const cases = [
      { features: [], projects: [project({ configTrusted: false })], providers: [provider()] },
      { projects: [project({ configTrusted: true })], providers: [provider()] },
      { projects: [project()], providers: [provider()] },
      { projects: [project({ configTrusted: false })], providers: [provider({ enableProjectConfig: false })] },
    ];
    for (const c of cases) {
      const html = render(c);
      expect(html).not.toContain(NOTICE);
      expect(html).not.toMatch(/<textarea[^>]*disabled=""/);
    }
  });

  it("disappears once the PATCH returns the trusted Project", async () => {
    const before = render({ projects: [project({ configTrusted: false })], providers: [provider()] });
    expect(before).toContain(NOTICE);

    const sent: { url: string; method?: string; body?: unknown }[] = [];
    vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
      sent.push({ url, method: init?.method, body: init?.body ? JSON.parse(String(init.body)) : undefined });
      return new Response(JSON.stringify(project({ configTrusted: true })), { status: 200, headers: { "content-type": "application/json" } });
    });
    expect(await trustProjectConfig(project())).toBe(true);
    expect(sent).toEqual([{ url: "/api/projects/p1", method: "PATCH", body: { configTrusted: true } }]);

    const after = renderToStaticMarkup(<DraftSessionPane />);
    expect(after).not.toContain(NOTICE);
    expect(after).not.toMatch(/<textarea[^>]*disabled=""/);
  });

  it("asks about Claude Code by the files it reads, and sends that answer", async () => {
    const claude = provider({ id: "cc", name: "Claude Code", protocol: "claude-code" });
    const html = render({ projects: [project({ configTrusted: true })], providers: [claude] });
    expect(html).toContain('data-trust-question="claude"');
    for (const name of [".claude/settings.json", ".claude/settings.local.json", ".mcp.json", "상위 폴더", "Hook", "MCP 서버"]) expect(html).toContain(name);
    expect(html).toMatch(/<textarea[^>]*disabled=""/);

    const sent: unknown[] = [];
    vi.stubGlobal("fetch", async (_url: string, init?: RequestInit) => {
      sent.push(JSON.parse(String(init?.body)));
      return new Response(JSON.stringify(project({ configTrusted: true, configTrustClaude: true })), { status: 200, headers: { "content-type": "application/json" } });
    });
    expect(await trustProjectConfig(project(), "claude")).toBe(true);
    expect(sent).toEqual([{ configTrustClaude: true }]);
    expect(renderToStaticMarkup(<DraftSessionPane />)).not.toContain(NOTICE);
  });

  it("asks once about both kinds of files where neither has an answer, and sends both", async () => {
    const providers = [provider({ protocol: "v2" }), provider({ id: "cc", name: "Claude Code", protocol: "claude-code" })];
    const html = render({ projects: [project({ configTrusted: false })], providers });
    expect(html).toContain('data-trust-question="both"');
    expect(html.match(/data-project-trust="notice"/g)).toHaveLength(1);
    for (const name of [".opencode", ".claude", ".mcp.json", "Hook", "MCP 서버", "플러그인"]) expect(html).toContain(name);

    const sent: unknown[] = [];
    vi.stubGlobal("fetch", async (_url: string, init?: RequestInit) => {
      sent.push(JSON.parse(String(init?.body)));
      return new Response(JSON.stringify(project({ configTrusted: true, configTrustClaude: true })), { status: 200, headers: { "content-type": "application/json" } });
    });
    expect(await trustProjectConfig(project(), "both")).toBe(true);
    expect(sent).toEqual([{ configTrusted: true, configTrustClaude: true }]);
    expect(renderToStaticMarkup(<DraftSessionPane />)).not.toContain(NOTICE);
  });

  it("names the modes as the CLI does", () => {
    const html = render({
      projects: [project({ configTrusted: true, configTrustClaude: true })],
      providers: [provider({ protocol: "claude-code", agents: ["default", "acceptEdits"], agentTexts: { acceptEdits: { name: "파일 수정 자동 승인", description: "묻지 않고 고칩니다." } } })],
    });
    expect(html).toContain(">default</option>");
    expect(html).toContain('<option value="acceptEdits">파일 수정 자동 승인</option>');
  });

  it("keeps the notice when the PATCH is refused", async () => {
    render({ projects: [project({ configTrusted: false })], providers: [provider()] });
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ message: "거부" }), { status: 409, headers: { "content-type": "application/json" } }));
    expect(await trustProjectConfig(project())).toBe(false);
    expect(renderToStaticMarkup(<DraftSessionPane />)).toContain(NOTICE);
  });
});
