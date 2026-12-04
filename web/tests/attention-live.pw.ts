import {
  expect,
  test,
  type APIRequestContext,
  type Browser,
  type BrowserContext,
} from "@playwright/test";
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { isAbsolute, join, resolve } from "node:path";
import type { Project, Provider, Session, Snapshot } from "../src/state";

type Protocol = string;
type Scenario =
  | "permission-once"
  | "permission-always"
  | "permission-reject"
  | "question-answer"
  | "question-cancel";
type Kind = "permission" | "question" | "form";
type AttentionItem = {
  id: string;
  kind: Kind;
  session: string;
  native: string;
  provider: string;
  project: string;
  workspace: string;
  epoch: string;
  version: string;
};
type Observation = {
  protocol: Protocol;
  scenario: Scenario;
  observation: "tool-call" | "tool-result" | "missing-tool";
  read: boolean;
  blue: boolean;
  red: boolean;
};
type Setup = { project: Project; provider: Provider; protocol: Protocol };

const control = resolve("../scripts/dev");

async function pair(browser: Browser, origin: string): Promise<BrowserContext> {
  const context = await browser.newContext({ baseURL: origin });
  const code = execFileSync(control, ["pair"], { encoding: "utf8" }).trim();
  const response = await context.request.post("/auth/pair", {
    headers: { Origin: origin },
    data: { code },
  });
  expect(response.status()).toBe(204);
  return context;
}

async function json<T>(client: APIRequestContext, path: string): Promise<T> {
  const response = await client.get(path);
  expect(response.status()).toBe(200);
  return response.json();
}

async function attention(client: APIRequestContext) {
  return (await json<{ items: AttentionItem[] }>(client, "/api/attention"))
    .items;
}

function sessionPath(session: Session) {
  return "/api/sessions/" + encodeURIComponent(session.key);
}

function actionPath(item: AttentionItem, session = item.session) {
  return (
    "/api/sessions/" +
    encodeURIComponent(session) +
    "/attention/" +
    item.kind +
    "/" +
    encodeURIComponent(item.id)
  );
}

async function waitForItem(client: APIRequestContext, session: Session) {
  let found: AttentionItem | undefined;
  await expect
    .poll(
      async () => {
        found = (await attention(client)).find(
          (item) => item.session === session.key,
        );
        return found?.id;
      },
      { timeout: 20_000 },
    )
    .toBeTruthy();
  return found!;
}

async function waitForClear(client: APIRequestContext, session: Session) {
  await expect
    .poll(
      async () =>
        (await attention(client)).some((item) => item.session === session.key),
      { timeout: 20_000 },
    )
    .toBe(false);
  await expect
    .poll(
      async () => {
        const snapshot = await json<Snapshot>(client, "/api/state");
        return snapshot.sessions.find((row) => row.key === session.key)?.status;
      },
      { timeout: 20_000 },
    )
    .toMatch(/^(idle|succeeded|failed|interrupted)$/);
}

test("both Native protocols recover scoped requests and consume one browser reply", async ({
  browser,
}) => {
  test.skip(
    process.env.EZ_CODE_TEST_ATTENTION !== "1",
    "Run ./scripts/test-stack attention for the loopback model fixture",
  );
  test.setTimeout(160_000);
  const instance = process.env.EZ_CODE_INSTANCE_ROOT;
  if (!instance || !isAbsolute(instance))
    throw new Error("Missing isolated root");
  const root = realpathSync(instance);
  const live = join(homedir(), ".local/share/ez-code-dev");
  if (root === live || (existsSync(live) && root === realpathSync(live))) {
    throw new Error("Use a disposable Native test instance");
  }
  const access = JSON.parse(
    readFileSync(join(root, "access.json"), "utf8"),
  ) as {
    Local: number;
    Public: number;
  };
  expect(access.Public).toBe(0);
  const origin = "http://127.0.0.1:" + access.Local;
  const headers = { Origin: origin };
  const first = await pair(browser, origin);
  const second = await pair(browser, origin);

  const records = (protocol: Protocol, scenario: Scenario) =>
    readFileSync(join(root, "attention-model.ndjson"), "utf8")
      .split("\n")
      .filter(Boolean)
      .map((line) => JSON.parse(line) as Observation)
      .filter(
        (entry) => entry.protocol === protocol && entry.scenario === scenario,
      );

  async function answer(
    context: BrowserContext,
    item: AttentionItem,
    action: string,
    answers?: Record<string, string>,
    epoch = item.epoch,
    target = item.session,
  ) {
    return (
      await context.request.post(actionPath(item, target), {
        headers,
        data: {
          epoch,
          version: item.version,
          action,
          ...(answers ? { answers } : {}),
        },
      })
    ).status();
  }

  async function start(setup: Setup, scenario: Scenario) {
    const { protocol, provider, project } = setup;
    const created = await first.request.post("/api/sessions", {
      headers,
      data: {
        provider: provider.id,
        project: project.id,
        workspace: project.workspaces[0].id,
        model: "fixture/local",
        agent: "build",
        title: scenario,
      },
    });
    expect(created.ok()).toBe(true);
    const { key } = (await created.json()) as { key: string };
    const { session } = await json<{ session: Session }>(
      first.request,
      "/api/sessions/" + encodeURIComponent(key),
    );
    const response = await first.request.post(
      sessionPath(session) + "/prompt",
      {
        headers,
        data: { text: `ez attention fixture ${protocol} ${scenario}` },
      },
    );
    expect(response.ok()).toBe(true);
    const item = await waitForItem(first.request, session);
    const kind = scenario.startsWith("permission")
      ? "permission"
      : provider.protocol === "v1"
        ? "question"
        : "form";
    expect(item).toMatchObject({
      kind,
      session: session.key,
      native: session.native,
      provider: provider.id,
      project: project.id,
      workspace: project.workspaces[0].id,
      epoch: provider.epoch,
    });
    expect(item.version).toBeTruthy();
    return { session, item };
  }

  async function unregister(project: Project) {
    return (
      await first.request.delete(
        "/api/projects/" + encodeURIComponent(project.id),
        { headers },
      )
    ).status();
  }

  try {
    const unauthenticated = await browser.newContext({ baseURL: origin });
    try {
      expect(
        (await unauthenticated.request.get("/api/attention")).status(),
      ).toBe(401);
    } finally {
      await unauthenticated.close();
    }

    const initial = await json<Snapshot>(first.request, "/api/state");
    const setups: Setup[] = [];
    for (const provider of initial.providers) {
      const protocol = provider.id;
      const registered = await first.request.post("/api/projects", {
        headers,
        data: { directory: join(root, "attention-" + protocol) },
      });
      expect(registered.ok()).toBe(true);
      setups.push({
        project: await registered.json(),
        provider: provider!,
        protocol,
      });
    }

    const [v1, v2] = setups;
    const requestV1 = await start(v1, "question-answer");
    const requestV2 = await start(v2, "question-answer");
    const tree = await first.newPage();
    await tree.goto(origin);
    const toggle = tree.getByRole("button", {name:v1.project.name + " 펼침 전환", exact:true});
    await toggle.click();
    await tree.reload();
    await expect(toggle).toHaveAttribute("aria-expanded","false");
    const alert = tree.getByRole("button", {name:v1.project.name + " 응답 필요 1건 열기", exact:true});
    await alert.click();
    await expect(tree.locator("[data-session-key]").first()).toHaveAttribute("data-session-key",requestV1.session.key);
    await tree.close();
    expect(
      (await attention(second.request)).map((row) => row.session).sort(),
    ).toEqual([requestV1.session.key, requestV2.session.key].sort());
    const scoped = await json<{ items: AttentionItem[] }>(
      second.request,
      "/api/attention?session=" + encodeURIComponent(requestV1.session.key),
    );
    expect(scoped.items.map((item) => item.id)).toEqual([requestV1.item.id]);
    expect(await unregister(v1.project)).toBe(409);
    expect(await unregister(v2.project)).toBe(409);
    expect(
      await answer(
        first,
        requestV1.item,
        "answer",
        { q0: "Blue" },
        requestV1.item.epoch,
        requestV2.session.key,
      ),
    ).toBe(409);

    execFileSync(control, ["stop"], { timeout: 30_000 });
    try {
      await expect
        .poll(async () => {
          try {
            await fetch(origin, { signal: AbortSignal.timeout(1_000) });
            return false;
          } catch {
            return true;
          }
        })
        .toBe(true);
      for (const setup of setups) {
        expect(
          records(setup.protocol, "question-answer").map((r) => r.observation),
        ).toEqual(["tool-call"]);
      }
    } finally {
      execFileSync(control, ["restart"], { timeout: 60_000 });
    }
    const restoredV1 = await waitForItem(first.request, requestV1.session);
    const restoredV2 = await waitForItem(second.request, requestV2.session);
    expect(restoredV1).toMatchObject({
      id: requestV1.item.id,
      epoch: v1.provider.epoch,
    });
    expect(restoredV2).toMatchObject({
      id: requestV2.item.id,
      epoch: v2.provider.epoch,
    });

    for (const [setup, request] of [
      [v1, requestV1],
      [v2, requestV2],
    ] as const) {
      const { item, session } = request;
      expect(await answer(first, item, "answer", { q0: "Blue" }, "stale")).toBe(
        409,
      );
      expect(
        await answer(first, { ...item, version: "stale" }, "answer", {
          q0: "Blue",
        }),
      ).toBe(409);
      expect(await answer(first, item, "answer", { unexpected: "Blue" })).toBe(
        400,
      );
      expect((await waitForItem(second.request, session)).id).toBe(item.id);
      const concurrent = await Promise.all([
        answer(first, item, "answer", { q0: "Blue" }),
        answer(second, item, "answer", { q0: "Blue" }),
      ]);
      expect(concurrent.sort()).toEqual([204, 409]);
      await waitForClear(first.request, session);
      await expect
        .poll(() =>
          records(setup.protocol, "question-answer")
            .filter((row) => row.observation === "tool-result")
            .map(({ blue, red }) => ({ blue, red })),
        )
        .toEqual([{ blue: true, red: false }]);
      expect(await answer(second, item, "answer", { q0: "Red" })).toBe(409);
    }

    for (const setup of setups) {
      const once = await start(setup, "permission-once");
      expect(await unregister(setup.project)).toBe(409);
      expect(await answer(first, once.item, "once")).toBe(204);
      await waitForClear(first.request, once.session);
      await expect
        .poll(
          () =>
            records(setup.protocol, "permission-once").filter((row) => row.read)
              .length,
        )
        .toBe(1);

      const reject = await start(setup, "permission-reject");
      expect(await answer(second, reject.item, "reject")).toBe(204);
      await waitForClear(first.request, reject.session);
      expect(
        records(setup.protocol, "permission-reject").some((row) => row.read),
      ).toBe(false);

      const cancel = await start(setup, "question-cancel");
      expect(await answer(first, cancel.item, "reject")).toBe(204);
      await waitForClear(second.request, cancel.session);
      const always = await start(setup, "permission-always");
      expect(await answer(second, always.item, "always")).toBe(204);
      await waitForClear(second.request, always.session);
      await expect
        .poll(
          () =>
            records(setup.protocol, "permission-always").filter(
              (row) => row.read,
            ).length,
        )
        .toBe(1);
      await expect.poll(() => unregister(setup.project)).toBe(204);
      expect(
        existsSync(join(root, "attention-" + setup.protocol, "fixture.txt")),
      ).toBe(true);
    }
    expect(await attention(second.request)).toEqual([]);
  } finally {
    await first.close();
    await second.close();
  }
});
