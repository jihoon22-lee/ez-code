// What the settings read and keep in the made-up world (screen-fixture.ts),
// with enough in it that every part shows its usual rows: three browsers, a
// phone that gets pushes, two GitHub servers, three releases, and a Project
// with consents, answers that stay and trust in what its repository brings.
import type { PushSettings } from "../src/lib/push";
import type { Project, ProjectAccess, ProjectAuto, SavedAnswers } from "../src/lib/types";
import type { ProjectCommands } from "../src/lib/wire.gen";
import type { ScreenWorld } from "./screen-fixture";

const HOUR = 3_600_000;
const DAY = 24 * HOUR;

/** As much of a browser's request as this looks at. */
interface Asked {
  method(): string;
  postDataJSON(): unknown;
}

export interface Write {
  method: string;
  path: string;
  body: unknown;
}

export function settingsServer(world: ScreenWorld) {
  const { now, projects } = world.snapshot;
  const writes: Write[] = [];
  const pay = projects.find((p) => p.id === "pay")!;
  Object.assign(pay, { configTrustClaude: true, defaultProvider: "oc", defaultModel: "anthropic/claude-sonnet-4-5" } satisfies Partial<Project>);

  const browsers = [["b1", "Chrome · Linux"], ["b2", "Safari · iPhone"], ["b3", "Edge · Windows"]].map(([id, name], i) => ({
    id, name, created: now - (i + 1) * 9 * DAY, expires: now + 90 * DAY, legacy: false,
  }));
  const push: PushSettings = {
    publicKey: "", contact: "",
    devices: [{
      id: "d1", label: "iPhone", events: ["attention", "failed"], origin: "https://web.push.apple.com",
      created: now - 20 * DAY, lastSuccess: now - 2 * HOUR, lastFailure: 0, failureStatus: 0, failure: "",
    }],
  };
  const access: ProjectAccess = {
    access: [
      { target: "docs", name: "문서 포털", kind: "use", created: now - 3 * DAY },
      { target: "auth", name: "사내 인증", kind: "send", created: now - 12 * DAY },
    ],
    unknown: 0,
    earlier: { sessions: [], projects: [] },
    checks: [
      { provider: "oc", active: 3, basic: 0, pending: 0, locations: { "pay-w0": "active", "pay-w1": "active", "pay-w2": "active" } },
      { provider: "ext", active: 0, basic: 2, pending: 1, locations: { "pay-w0": "basic", "pay-w1": "pending", "pay-w2": "basic" } },
    ],
  };
  const answers: SavedAnswers = {
    saved: [
      { id: "psv_1", provider: "oc", action: "bash", resource: "go test *", opens: [] },
      { id: "psv_2", provider: "oc", action: "edit", resource: "*", opens: [] },
      { id: "psv_3", provider: "ext", action: "bash", resource: "docker compose --file deploy/compose.payment.yaml up --build --detach *", opens: ["문서 포털"] },
    ],
    removed: [],
    unread: [],
  };
  const auto: ProjectAuto = { on: false, unknown: false, allowed: [{ id: "docs", name: "문서 포털" }], waiting: 1, waitingUnknown: 0, silent: [{ name: "Claude Code", protocol: "claude-code" }] };
  const commands: ProjectCommands = {
    version: "1",
    commands: [
      { id: "c0", kind: "prepare", name: "준비", script: "corepack enable\npnpm install --frozen-lockfile", minutes: 10 },
      { id: "c1", kind: "check", name: "시험", script: "make test", minutes: 10 },
      { id: "c2", kind: "check", name: "문법 검사", script: "make lint", minutes: 5 },
    ],
  };
  const releases = ["v0.15.0", "v0.14.2", "v0.14.1"].map((version, i) => ({ version, current: i === 0, hasBinary: true, hasWeb: true, modTime: now - i * 4 * DAY }));

  function read(path: string, url: URL): unknown {
    switch (path) {
      case "/auth/browsers": return { current: "b1", browsers };
      case "/api/push": return push;
      case "/api/github/hosts": return { hosts: ["github.com", "github.acme.example"] };
      case "/api/system/updates": return {
        currentVersion: "v0.15.0", productVersion: "0.15.0", mode: "open", draining: false, blockers: [], detachedTerminals: 1, detachedSupported: true,
        stagedReleases: releases, readinessChecked: url.searchParams.get("summary") !== "1", ready: url.searchParams.get("summary") !== "1",
      };
      case "/api/projects/pay/access": return access;
      case "/api/projects/pay/auto": return auto;
      case "/api/projects/pay/saved-answers": return answers;
      case "/api/projects/pay/commands": return commands;
    }
    // Another Project has nothing of its own yet.
    if (/^\/api\/projects\/[^/]+\/access$/.test(path)) return { access: [], unknown: 0, earlier: { sessions: [], projects: [] }, checks: [] } satisfies ProjectAccess;
    if (/^\/api\/projects\/[^/]+\/saved-answers$/.test(path)) return { saved: [], removed: [], unread: [] } satisfies SavedAnswers;
    if (path.endsWith("/github/connection")) return { remote: "origin", host: "github.com", repository: "acme/pay", status: "ready", registered: true };
    return undefined;
  }

  /** Answers what the settings ask for. What it does not know is for the world to answer. */
  function reply(request: Asked, url: URL): unknown {
    const path = decodeURIComponent(url.pathname);
    const method = request.method();
    if (method === "GET") return read(path, url);
    const body = request.postDataJSON();
    writes.push({ method, path, body });
    const project = projects.find((p) => path === `/api/projects/${p.id}`);
    if (method === "PATCH" && project) {
      const { expected: _, ...fields } = body as Partial<Project> & { expected?: unknown };
      return Object.assign(project, fields);
    }
    return undefined;
  }

  return { reply, writes, project: pay, access, answers };
}
