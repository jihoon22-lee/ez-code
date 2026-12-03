import { expect, test, type Page } from "@playwright/test";
import { readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import type { Snapshot } from "../src/state";

const instance = process.env.EZ_CODE_INSTANCE_ROOT;
if (
  !instance ||
  realpathSync(instance) === join(homedir(), ".local/share/ez-code-dev")
)
  throw new Error("Run make smoke to use an isolated instance");
const access = JSON.parse(readFileSync(join(instance, "access.json"), "utf8"));
if (access.Public)
  throw new Error("Attention tests require a local-only instance");
const base = "http://localhost:" + access.Local;

const projects = ["첫 번째", "두 번째"].map((name, index) => ({
  id: `project-${index}`,
  directory: `/fixtures/workspace-${index}`,
  name,
  workspaces: [
    {
      id: `work-${index}`,
      directory: `/fixtures/workspace-${index}`,
      host: "local",
    },
  ],
}));
const snapshot: Snapshot = {
  epoch: "daemon-1",
  revision: 1,
  cloneRoot: "/fixtures",
  projects,
  providers: [
    {
      id: "opencode",
      name: "OpenCode",
      version: "2.4.3",
      agents: ["build"],
      models: ["demo"],
      health: { process: true, api: true, stream: true },
      epoch: "provider-1",
      lifecycle: "running",
    },
  ],
  sessions: projects.map((project, index) => ({
    key: `opencode~native-${index}`,
    provider: "opencode",
    project: project.id,
    workspace: project.workspaces[0].id,
    title: index ? "양식 세션" : "질문 세션",
    native: `native-${index}`,
    agent: "build",
    model: "demo",
    status: "running",
    updated: 0,
    attention: { known: true, questions: 1, permissions: 0 },
  })),
};

type Item = {
  id: string;
  session: string;
  project: string;
  workspace: string;
  provider: string;
  native: string;
  epoch: string;
  version: string;
  title: string;
  kind: string;
  status: string;
  decisions: string[];
  fields?: object[];
  resources?: string[];
  saveResources?: string[];
};

const item = (index: number, shape: Partial<Item>): Item => {
  const session = snapshot.sessions[index];
  return {
    id: `request-${index}`,
    session: session.key,
    native: session.native,
    project: session.project,
    workspace: session.workspace,
    provider: session.provider,
    epoch: "provider-1",
    version: "request-version-1",
    title: "요청",
    kind: "form",
    status: "pending",
    decisions: ["answer", "reject"],
    ...shape,
  };
};

async function installEventFixture(page: Page) {
  // A temporary SSE disconnect leaves these synthetic browser sessions signed in.
  await page.route("**/auth/session", (route) =>
    route.fulfill({ json: { current: "fixture-browser" } }),
  );
  await page.addInitScript(() => {
    window.EventSource = class extends EventTarget {
      onopen?: (event: Event) => void;
      onerror?: (event: Event) => void;
      constructor() {
        super();
        window.addEventListener("fixture:attention", this.forward);
        queueMicrotask(() => this.onopen?.(new Event("open")));
      }
      forward = (event: Event) => {
        const { type, data } = (event as CustomEvent).detail;
        if (type === "open") this.onopen?.(new Event(type));
        else if (type === "error") this.onerror?.(new Event(type));
        else
          this.dispatchEvent(
            new MessageEvent(type, { data: JSON.stringify(data) }),
          );
      };
      close() {
        window.removeEventListener("fixture:attention", this.forward);
      }
    } as unknown as typeof EventSource;
  });
}

const emit = (page: Page, type: string, data?: unknown) =>
  page.evaluate(
    (detail) => {
      window.dispatchEvent(new CustomEvent("fixture:attention", { detail }));
    },
    { type, data },
  );

test("요청함은 원래 세션을 열고, 입력을 유지하고, 바뀐 요청과 두 브라우저의 중복 응답을 처리한다", async ({
  browser,
}) => {
  const first = await browser.newContext();
  const second = await browser.newContext({
    viewport: { width: 375, height: 760 },
  });
  try {
    const [a, b] = await Promise.all([first.newPage(), second.newPage()]);
    let revision = 1;
    let requests: Item[] = [
      item(0, {
        kind: "question",
        title: "색상 선택",
        fields: [
          {
            type: "string",
            key: "q0",
            title: "색상",
            required: true,
            custom: true,
            options: [
              { label: "파랑", value: "blue" },
              { label: "빨강", value: "red" },
            ],
          },
        ],
      }),
      item(1, {
        id: "permission-1",
        kind: "permission",
        title: "파일 읽기",
        decisions: ["once", "always", "reject"],
        resources: ["example.txt"],
        saveResources: ["example-*.txt"],
      }),
      item(1, {
        id: "form-offline",
        title: "연결 확인 폼",
        status: "offline",
      }),
    ];
    const sends: unknown[] = [];
    let allowFirstResponse!: () => void;
    const holdFirstResponse = new Promise<void>((resolve) => {
      allowFirstResponse = resolve;
    });
    for (const page of [a, b]) {
      await installEventFixture(page);
      await page.route("**/api/**", async (route) => {
        const path = decodeURIComponent(
          new URL(route.request().url()).pathname,
        );
        if (path === "/api/attention")
          return route.fulfill({ json: { items: requests, revision } });
        if (path === "/api/state") return route.fulfill({ json: snapshot });
        if (path.endsWith("/attention/question/request-0")) {
          sends.push(route.request().postDataJSON());
          if (page === a) {
            await holdFirstResponse;
            requests = requests.filter((row) => row.id !== "request-0");
            revision++;
            return route.fulfill({ status: 204 });
          }
          return route.fulfill({ status: 409, body: "이미 처리 중입니다." });
        }
        if (path.endsWith("/execution") || path === "/api/tasks")
          return route.fulfill({ json: { items: [], revision } });
        if (path === "/api/sessions/opencode~native-0/messages")
          return route.fulfill({ json: { messages: [], revision, epoch: snapshot.providers[0].epoch } });
        return route.fulfill({ status: 404 });
      });
    }
    await Promise.all([a.goto(base), b.goto(base)]);
    for (const page of [a, b]) {
      const trigger = page.getByRole("button", { name: /^요청함/ });
      await expect(trigger).toHaveText(/요청함\s*2/);
      await expect(trigger).toBeInViewport();
      await trigger.click();
    }

    const inbox = a.getByRole("dialog", { name: "요청함" });
    const permission = inbox.getByRole("article", { name: "파일 읽기" });
    await expect(permission.getByText("두 번째")).toBeVisible();
    await expect(permission.getByText("/fixtures/workspace-1")).toBeVisible();
    await expect(
      permission.getByText("example-*.txt", { exact: true }),
    ).toBeVisible();
    await expect(
      permission.getByRole("button", { name: "한 번 허용" }),
    ).toBeEnabled();
    await expect(
      permission.getByRole("button", { name: "항상 허용" }),
    ).toBeEnabled();
    await expect(
      inbox
        .getByRole("article", { name: "연결 확인 폼" })
        .getByRole("button", { name: "답변 보내기" }),
    ).toBeDisabled();

    await inbox
      .getByRole("article", { name: "색상 선택" })
      .getByRole("button", { name: "원래 세션 열기" })
      .click();
    await expect(a.getByRole("heading", { name: "질문 세션" })).toBeVisible();
    await expect(a.locator(".session-group[data-current=true]")).toHaveCount(1);
    await a.getByRole("button", { name: "세션 요청 보기" }).click();
    await expect(
      inbox.getByRole("article", { name: "파일 읽기" }),
    ).toBeHidden();
    let question = inbox.getByRole("article", { name: "색상 선택" });
    await question.getByLabel("직접 입력").fill("초록");
    await emit(a, "error");
    await expect(
      question.getByRole("button", { name: "답변 보내기" }),
    ).toBeDisabled();
    await emit(a, "open");
    await emit(a, "snapshot", snapshot);
    await expect(
      question.getByRole("button", { name: "답변 보내기" }),
    ).toBeEnabled();
    await expect(question.getByLabel("직접 입력")).toHaveValue("초록");

    requests = requests.map((row) =>
      row.id === "request-0"
        ? { ...row, version: "request-version-2", title: "다시 색상 선택" }
        : row,
    );
    revision++;
    await Promise.all([
      emit(a, "attention", { session: snapshot.sessions[0].key }),
      emit(b, "attention", { session: snapshot.sessions[0].key }),
    ]);
    question = inbox.getByRole("article", { name: "다시 색상 선택" });
    const secondQuestion = b.getByRole("article", { name: "다시 색상 선택" });
    await expect(question.getByLabel("직접 입력")).toHaveValue("");
    await expect(
      inbox.getByText("요청 내용이 바뀌었습니다.", { exact: false }),
    ).toBeVisible();
    await question.getByLabel("선택지").selectOption("blue");
    await secondQuestion.getByLabel("선택지").selectOption("red");

    const answer = question.getByRole("button", { name: "답변 보내기" });
    await answer.evaluate((element: HTMLButtonElement) => {
      element.click();
      element.click();
    });
    await expect.poll(() => sends.length).toBe(1);
    await expect(answer).toBeDisabled();
    await secondQuestion.getByRole("button", { name: "답변 보내기" }).click();
    await expect(secondQuestion.getByRole("alert")).toContainText(
      "요청이 만료되었거나",
    );
    allowFirstResponse();
    await expect(inbox.getByText("응답을 보냈습니다.")).toBeVisible();
    await expect(question).toBeHidden();
    await emit(b, "resync");
    await expect(secondQuestion).toBeHidden();
    expect(sends).toEqual([
      {
        epoch: "provider-1",
        version: "request-version-2",
        action: "answer",
        answers: { q0: "blue" },
      },
      {
        epoch: "provider-1",
        version: "request-version-2",
        action: "answer",
        answers: { q0: "red" },
      },
    ]);
    await b.getByRole("button", { name: "닫기", exact: true }).click();
    requests = [
      ...requests,
      item(0, { id: "incoming", title: "새 확인 요청" }),
    ];
    revision++;
    await emit(b, "attention", { session: snapshot.sessions[0].key });
    const notification = b.getByRole("region", { name: "새 요청 알림" });
    await expect(
      notification.getByText("새 요청 1개 · 새 확인 요청"),
    ).toBeVisible();
    await notification.getByRole("button", { name: "원래 세션 열기" }).click();
    await expect(b.getByRole("heading", { name: "질문 세션" })).toBeVisible();
  } finally {
    await first.close();
    await second.close();
  }
});

test("조건부 양식은 현재 입력만 보내고 전달 결과가 불명인 요청의 재전송을 막는다", async ({
  page,
}) => {
  let form = item(1, {
    title: "설정 양식",
    fields: [
      { type: "boolean", key: "confirm", title: "고급 옵션", required: true },
      {
        type: "integer",
        key: "level",
        title: "레벨",
        minimum: 1,
        maximum: 5,
        when: [{ key: "confirm", op: "eq", value: true }],
      },
      {
        type: "multiselect",
        key: "names",
        title: "이름",
        custom: true,
        options: [{ label: "기본", value: "default" }],
      },
    ],
  });
  const submits: unknown[] = [];
  await installEventFixture(page);
  await page.route("**/api/**", (route) => {
    const path = decodeURIComponent(new URL(route.request().url()).pathname);
    if (path === "/api/state") return route.fulfill({ json: snapshot });
    if (path === "/api/attention")
      return route.fulfill({
        json: { items: [form], revision: submits.length + 1 },
      });
    if (path.endsWith("/attention/form/request-1")) {
      submits.push(route.request().postDataJSON());
      form = { ...form, status: "uncertain" };
      return route.fulfill({
        status: 409,
        body: "Provider 응답의 전달 여부를 확인 중입니다.",
      });
    }
    return route.fulfill({ status: 404 });
  });
  await page.goto(base);
  await page.getByRole("button", { name: /^요청함/ }).click();
  const card = page.getByRole("article", { name: "설정 양식" });
  const submit = card.getByRole("button", { name: "답변 보내기" });
  await submit.click();
  await expect(card.getByRole("alert")).toContainText("고급 옵션");
  await card.getByLabel("고급 옵션 (필수)").selectOption("true");
  await card.getByRole("spinbutton", { name: "레벨" }).fill("3");
  await card.getByLabel("고급 옵션 (필수)").selectOption("false");
  await expect(card.getByRole("spinbutton", { name: "레벨" })).toBeHidden();
  await card.getByRole("checkbox", { name: "기본" }).check();
  await card.getByLabel("직접 입력").fill("사용자");
  await card.getByRole("button", { name: "추가" }).click();
  await submit.click();
  await expect(
    card.getByText("이전 응답의 전달 결과를 확인할 수 없습니다."),
  ).toBeVisible();
  await expect(submit).toBeDisabled();
  expect(submits).toEqual([
    {
      epoch: "provider-1",
      version: "request-version-1",
      action: "answer",
      answers: { confirm: false, names: ["default", "사용자"] },
    },
  ]);
});
