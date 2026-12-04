import { openActivity } from "./shell-controls";
import { expect, test } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import type { Project } from "../src/state";

const instance = process.env.EZ_CODE_INSTANCE_ROOT;
if (!instance || realpathSync(instance) === join(homedir(), ".local/share/ez-code-dev")) {
  throw Error("A disposable instance is required");
}
const root = realpathSync(instance);
const access = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
if (access.Public !== 0) throw Error("An isolated loopback Gateway is required");
const base = "http://localhost:" + access.Local;
const catalogId = "urn:ez-code:a2ui:catalog:v1";
const bind = (path: string) => ({ "@path": path });
const doc = (surfaceId: string, components: object[], data?: object) => [
  { version: "1.0", createSurface: { catalogId, surfaceId } },
  { version: "1.0", updateComponents: { surfaceId, components } },
  ...(data ? [{ version: "1.0", updateDataModel: { surfaceId, ...data } }] : []),
];
const text = (id: string, variant: string, text: string) => ({ id, variant, text, component: "Text" });
const column = (...children: string[]) => ({ id: "root", component: "Column", children });
const grid = { id: "root", component: "EzTable", columns: bind("/table/columns"), rows: bind("/table/rows") };

test("세션 화면은 검증된 양식만 제출하고 요약과 계획을 해당 범위에서 갱신한다", async ({ page }) => {
  await page.goto(base);
  await page.getByLabel("페어링 코드").fill(execFileSync(resolve("../scripts/dev"), ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
  let epoch = "";
  await expect.poll(async () => {
    const status = await page.request.get(base + "/api/state");
    if (!status.ok()) return false;
    const snapshot = await status.json();
    const provider = snapshot.providers.find((provider: { id: string }) => provider.id === "provider-v2");
    epoch = provider?.epoch ?? "";
    return provider;
  }, { timeout: 25000 }).toMatchObject({ id: "provider-v2", lifecycle: "running", health: { api: true } });
  const headers = { Origin: base };
  const directory = mkdtempSync(join(root, "test-workspaces", "surface-app-"));
  const response = await page.request.post(base + "/api/projects", { headers, data: { directory } });
  expect(response.ok()).toBeTruthy();
  const project: Project = await response.json();
  const workspace = project.workspaces[0].id;
  const created = await page.request.post(base + "/api/sessions", {
    headers, data: { project: project.id, workspace, provider: "provider-v2",
      model: "demo/demo", agent: "build", title: "Surface protocol fixture" },
  });
  expect(created.ok(), await created.text()).toBeTruthy();
  const session = (await created.json()).key;
  const api = "/api/sessions/" + encodeURIComponent(session);
  await page.route("**" + api + "/messages?*", (route) => route.fulfill({ json: {
    epoch, revision: 0, messages: [{
      id: "assistant-markdown", role: "assistant",
      text: "인라인 `<img>`\n\n```html\n<script>x</script>\n```\n\n![원격](https://untrusted.invalid/pixel)",
    }],
  } }));
  const forms = { id: "fixture-form", session, message: "msg_fixture", kind: "form",
    title: "승인 색상", fallback: "색상을 입력하세요.", created: 50, state: "pending", version: "version-1" };
  const form = doc(forms.id, [
    column("title", "field_0", "submit"), text("title", "h2", forms.title),
    { id: "field_0", component: "TextField", label: "색상", value: bind("/values/color") },
    text("submit_label", "caption", "보내기"),
    { id: "submit", component: "Button", child: "submit_label", action: { event: { name: "submit", context: { color: bind("/values/color") } } } },
  ], { path: "/values", value: { color: "" } });
  const review = { ...forms, id: "fixture-review", title: "안전한 검토", fallback: "검토 결과", kind: "review", state: "ready" };
  const reviewDoc = doc(review.id, [
    column("title", "section_title_0", "section_text_0"),
    text("title", "h2", review.title), text("section_title_0", "h3", "증거"),
    text("section_text_0", "caption", "**로컬 근거** ![원격](https://untrusted.invalid/pixel) <img src='https://untrusted.invalid/raw'> `문자열`"),
  ]);
  let retired = false;
  let reads = 0;
  const answers: object[] = [];
  await page.route("**" + api + "/surfaces", (route) => {
    reads++;
    return route.fulfill({ json: { surfaces: [
      { ...forms, ...(retired ? { state: "retired", messages: doc(forms.id, [column("title", "fallback"), text("title", "h2", forms.title), text("fallback", "caption", forms.fallback)]) } : { messages: form }) },
      { ...review, messages: reviewDoc },
      { ...forms, id: "invalid", title: "범위가 다른 폼", fallback: "검증 실패 대체 텍스트", messages: form },
      { ...forms, id: "too-large", title: "크기 제한", fallback: "표시 한도를 넘긴 화면입니다.", messages: Array(150).fill(0) },
      { ...forms, id: "wrong-session", title: "다른 세션", session: "not-the-owner", messages: form },
    ] } });
  });
  await page.route("**" + api + "/surfaces/" + forms.id + "/answer", async (route) => {
    answers.push(route.request().postDataJSON());
    retired = true;
    await route.fulfill({ status: 204 });
  });
  const planRequests: string[] = [];
  let plan = { revision: 2, items: [{ text: "초기 계획 항목", done: false }] };
  await page.route("**" + api + "/insights/plan*", (route) => {
    const id = "insight-plan-" + session;
    const rows = plan.items.map((item) => [item.text, item.done ? "완료" : "대기"]);
    const delta = new URL(route.request().url()).searchParams.get("delta") === "1";
    planRequests.push(delta ? "delta" : "full");
    return route.fulfill({ json: { id, title: "세션 작업 계획", empty: !rows.length, fallback: "등록된 계획 항목이 없습니다.", plan,
      messages: delta ? [{ version: "1.0", updateDataModel: { surfaceId: id, path: "/table/rows", value: rows } }]
        : doc(id, [grid], { path: "/table", value: { columns: ["할 일", "상태"], rows } }),
    } });
  });
  await page.route("**" + api + "/plan", (route) => {
    const body = route.request().postDataJSON();
    expect(route.request().method()).toBe("PUT");
    expect(body.revision).toBe(plan.revision);
    plan = { revision: body.revision + 1, items: body.items };
    return route.fulfill({ json: plan });
  });
  await page.keyboard.press("Control+k");
  const palette = page.getByRole("dialog", { name: "명령 팔레트" });
  await palette.getByRole("combobox").fill(session);
  await palette.getByRole("option").filter({ hasText: "Surface protocol fixture" }).first().click();
  const panel = page.locator("[data-session-key]").filter({ hasText: "Surface protocol fixture" });
  const markdown = panel.locator(".conversation-markdown");
  await expect(markdown.locator("p code")).toHaveText("<img>");
  await expect(markdown.locator("pre code")).toHaveText("<script>x</script>");
  await expect(markdown.locator("img, script")).toHaveCount(0);
  await openActivity(panel);
  await panel.getByRole("button", { name: "세션 인사이트" }).click();
  await expect(panel.getByText("표시 한도를 넘긴 화면입니다.").last()).toBeVisible();
  await expect(panel.getByRole("heading", { name: "승인 색상" })).toBeVisible();
  await expect(panel.locator(".work-surface-review strong")).toHaveText("로컬 근거");
  await expect(panel.locator(".work-surface-review :is(img, code, a)")).toHaveCount(0);
  await expect(panel.getByText("검증 실패 대체 텍스트")).toBeVisible();
  await expect(panel.getByText("다른 세션", { exact: true })).toHaveCount(0);
  const color = panel.getByRole("textbox", { name: "색상" });
  await color.fill("sapphire");
  await panel.getByRole("button", { name: "보내기", exact: true }).click();
  await expect(panel.getByText("이 양식은 종료되었습니다.")).toBeVisible();
  expect(answers).toEqual([{ action: "submit", version: "version-1", values: { color: "sapphire" } }]);
  expect(reads).toBeGreaterThan(1);
  await panel.getByRole("button", { name: "작업 계획", exact: true }).click();
  await expect(panel.getByRole("cell", { name: "초기 계획 항목" })).toBeVisible();
  const originalTable = await panel.getByRole("table").elementHandle();
  await panel.getByRole("button", { name: "계획 편집" }).click();
  await panel.getByRole("button", { name: "항목 추가" }).click();
  await panel.getByRole("textbox", { name: "계획 항목 2" }).fill("검토 후 병합");
  await panel.getByRole("button", { name: "계획 저장" }).click();
  await expect(panel.getByRole("cell", { name: "검토 후 병합" })).toBeVisible();
  expect(await originalTable?.evaluate((table) => table.isConnected)).toBe(true);
  expect(planRequests).toEqual(["full", "delta"]);
});
