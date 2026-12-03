import { expect, test, type Page } from "@playwright/test";
import { readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import type { Project, Provider, Snapshot } from "../src/state";

const instance = process.env.EZ_CODE_INSTANCE_ROOT;
if (
  !instance ||
  realpathSync(instance) === join(homedir(), ".local/share/ez-code-dev")
)
  throw new Error("Run make smoke to use an isolated instance");
const access = JSON.parse(readFileSync(join(instance, "access.json"), "utf8"));
if (access.Public)
  throw new Error("Project tests require a local-only instance");
const base = "http://localhost:" + access.Local;

function project(
  id: string,
  name: string,
  settings: Partial<Project> = {},
): Project {
  return {
    id,
    name,
    directory: "/fixture/" + id,
    workspaces: [
      { id: id + "-work", directory: "/fixture/" + id, host: "local" },
    ],
    ...settings,
  };
}

const providers: Provider[] = [
  {
    id: "provider-v1",
    name: "OpenCode V1",
    version: "1.19.6",
    agents: ["build", "plan"],
    models: ["demo/demo", "demo/large"],
    health: { api: true, stream: true, process: true },
    lifecycle: "running",
    epoch: "fixture-v1",
  },
  {
    id: "provider-v2",
    name: "OpenCode V2",
    version: "2.4.3",
    agents: null,
    models: null,
    health: { api: false, stream: false, process: false },
    lifecycle: "stopped",
    epoch: "fixture-v2",
  },
];

async function io(page: Page, projects: Project[]) {
  const original: Snapshot = {
    epoch: "fixture-daemon",
    revision: 1,
    projects,
    providers,
    cloneRoot: "/fixture/clones",
    sessions: [],
  };
  await page.addInitScript(() => {
    window.EventSource = class extends EventTarget {
      onopen?: () => void;
      constructor() {
        super();
        window.addEventListener("fixture:project", this.forward);
        queueMicrotask(() => this.onopen?.());
      }
      forward = (event: Event) => {
        this.dispatchEvent(
          new MessageEvent("projects", {
            data: JSON.stringify((event as CustomEvent).detail),
          }),
        );
      };
      close() {
        window.removeEventListener("fixture:project", this.forward);
      }
    } as unknown as typeof EventSource;
  });
  await page.route("**/api/**", (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/api/state") return route.fulfill({ json: original });
    if (["/api/attention", "/api/tasks"].includes(path))
      return route.fulfill({ json: { items: [], revision: 1 } });
    return route.fulfill({ status: 404 });
  });
}
const emitProjects = (page: Page, projects: Project[]) =>
  page.evaluate(
    (detail) =>
      window.dispatchEvent(new CustomEvent("fixture:project", { detail })),
    projects,
  );

test("등록된 프로젝트가 없으면 새 세션 버튼으로 등록 화면을 연다", async ({
  page,
}) => {
  await io(page, []);
  await page.goto(base);
  await expect(
    page.getByRole("heading", { name: "전체 프로젝트", exact: true }),
  ).toBeVisible();
  await page.getByRole("button", { name: "새 세션", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "프로젝트 등록" });
  await expect(dialog.getByRole("button", { name: "폴더 등록" })).toBeVisible();
  await expect(
    dialog.getByRole("button", { name: "새 폴더", exact: true }),
  ).toBeVisible();
});

test("기본값이 없는 프로젝트와 오프라인·만료된 기본값을 구분해 세션을 생성한다", async ({
  page,
}) => {
  await io(page, [
    project("demo", "기존 프로젝트"),
    project("offline", "오프라인 기본값", {
      defaultProvider: "provider-v2",
      defaultModel: "demo/offline",
    }),
    project("stale", "오래된 기본 모델", {
      defaultProvider: "provider-v1",
      defaultModel: "demo/unavailable",
      defaultAgent: "plan",
    }),
  ]);
  const created: unknown[] = [];
  await page.route("**/api/sessions", (route) => {
    created.push(route.request().postDataJSON());
    return route.fulfill({ json: { key: "provider-v1~created" }, status: 201 });
  });
  await page.goto(base);
  await page.getByRole("button", { name: "새 세션", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "새 세션" });
  const projectPicker = dialog.getByRole("combobox", {
    name: "프로젝트",
    exact: true,
  });
  const provider = dialog.getByRole("combobox", {
    name: "Provider",
    exact: true,
  });
  const create = dialog.getByRole("button", { name: "세션 만들기" });
  await expect(projectPicker).toHaveValue("demo");
  await expect(provider).toHaveValue("provider-v1");
  await expect(dialog.getByLabel("모델", { exact: false })).toHaveValue(
    "demo/demo",
  );
  await expect(create).toBeEnabled();

  await projectPicker.selectOption("offline");
  await expect(provider).toHaveValue("");
  await expect(create).toBeDisabled();
  await expect(
    dialog.getByRole("button", { name: "Provider 설정 열기" }),
  ).toBeVisible();
  await provider.selectOption("provider-v1");
  await expect(create).toBeEnabled();

  await projectPicker.selectOption("stale");
  const model = dialog.getByLabel("모델");
  await expect(model).toHaveValue("");
  await expect(dialog.getByLabel("Agent 모드")).toHaveValue("plan");
  await expect(create).toBeDisabled();
  await model.selectOption("demo/large");
  await create.click();
  await expect(dialog).toBeHidden();
  expect(created).toEqual([
    {
      project: "stale",
      workspace: "stale-work",
      provider: "provider-v1",
      model: "demo/large",
      agent: "plan",
      title: "",
    },
  ]);
});

test("새 폴더, 프로젝트 설정, 작업 경로 추가와 연결 해제, 목록 검색과 정렬을 지원한다", async ({
  page,
}) => {
  const beta = project("beta", "Beta");
  const alpha = project("alpha", "Alpha", { favorite: true, order: 1 });
  const added = project("fresh", "Fresh");
  let saved = added;
  const patched: unknown[] = [];
  await io(page, [beta, alpha]);
  await page.route("**/api/projects/new", (route) => {
    expect(route.request().postDataJSON()).toEqual({
      directory: "/fixture/fresh",
    });
    return route.fulfill({ json: added, status: 201 });
  });
  await page.route("**/api/projects/fresh", (route) => {
    expect(route.request().method()).toBe("PATCH");
    const changes = route.request().postDataJSON();
    patched.push(changes);
    saved = { ...saved, ...changes };
    return route.fulfill({ json: saved });
  });
  await page.route("**/api/projects/fresh/workspaces", (route) => {
    expect(route.request().postDataJSON()).toEqual({
      directory: "/fixture/linked",
    });
    saved = {
      ...saved,
      workspaces: [
        ...saved.workspaces,
        { id: "linked-work", directory: "/fixture/linked", host: "fixture" },
      ],
    };
    return route.fulfill({ json: saved });
  });
  await page.route(
    "**/api/projects/fresh/workspaces/linked-work",
    async (route) => {
      expect(route.request().method()).toBe("DELETE");
      saved = { ...saved, workspaces: added.workspaces };
      await route.fulfill({ status: 204 });
      await emitProjects(page, [beta, alpha, saved]);
    },
  );

  await page.goto(base);
  await page
    .getByRole("button", { name: "프로젝트 등록", exact: true })
    .click();
  const register = page.getByRole("dialog", { name: "프로젝트 등록" });
  await register.getByRole("button", { name: "새 폴더", exact: true }).click();
  await register.getByLabel("새 폴더 경로").fill("/fixture/fresh");
  await register.getByRole("button", { name: "폴더 생성 후 등록" }).click();
  await expect(
    page.getByRole("heading", { name: "Fresh", exact: true }),
  ).toBeVisible();
  await page.getByRole("button", { name: "프로젝트 설정" }).click();
  const settings = page.getByRole("dialog", { name: "프로젝트 설정" });
  await settings.getByLabel("프로젝트 이름").fill("Renamed");
  await settings.getByRole("checkbox", { name: "즐겨찾기" }).check();
  await settings.getByLabel("프로젝트 순서").fill("2");
  await settings.getByLabel("기본 Provider").selectOption("provider-v1");
  await settings.getByLabel("기본 모델").selectOption("demo/large");
  await settings.getByLabel("기본 Agent 모드").selectOption("plan");
  await settings.getByRole("button", { name: "설정 저장" }).click();
  await expect(settings.getByText("설정을 저장했습니다.")).toBeVisible();
  expect(patched).toEqual([
    {
      name: "Renamed",
      favorite: true,
      order: 2,
      defaultProvider: "provider-v1",
      defaultModel: "demo/large",
      defaultAgent: "plan",
    },
  ]);
  await settings.getByLabel("추가할 작업 경로").fill("/fixture/linked");
  await settings.getByRole("button", { name: "작업 경로 추가" }).click();
  await expect(
    settings.getByText("/fixture/linked", { exact: true }),
  ).toBeVisible();
  await settings
    .getByRole("button", { name: "/fixture/linked 연결 해제" })
    .click();
  await settings.getByRole("button", { name: "연결 해제 확인" }).click();
  await expect(
    settings.getByText("/fixture/linked", { exact: true }),
  ).toBeHidden();
  await settings.getByRole("button", { name: "닫기", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: "Renamed", exact: true }),
  ).toBeVisible();
  await page.getByRole("button", { name: "전체 프로젝트 개요" }).click();
  const cards = page.locator(".project-cards strong");
  await expect(cards).toHaveText(["Alpha", "Renamed", "Beta"]);
  await page.getByLabel("프로젝트 정렬", { exact: true }).selectOption("name");
  await expect(cards).toHaveText(["Alpha", "Beta", "Renamed"]);
  await page.getByText("검색 필터", { exact: true }).click();
  await page.getByLabel("사이드바 프로젝트 검색").fill("/fixture/fresh");
  await expect(cards).toHaveText(["Renamed"]);
  await expect(page.locator(".session-list .session-group")).toHaveCount(1);
  await page.getByLabel("프로젝트 검색", { exact: true }).fill("");
  await expect(cards).toHaveText(["Alpha", "Beta", "Renamed"]);
});

test("호스트 로그인을 선택한 GitHub 검색과 Native 선택 가져오기 재시도를 지원한다", async ({
  page,
}) => {
  const imported = project("native", "Native 연결");
  await io(page, [project("demo", "기존 프로젝트")]);
  const searches: unknown[] = [];
  await page.route("**/api/github/repositories", (route) => {
    searches.push(route.request().postDataJSON());
    return route.fulfill({
      json: { repositories: [{ name: "org/private-repo", private: true }] },
    });
  });
  const imports: unknown[] = [];
  await page.route("**/api/import**", (route) => {
    const url = new URL(route.request().url());
    if (route.request().method() === "POST") {
      imports.push(route.request().postDataJSON());
      return imports.length === 1
        ? route.fulfill({ status: 409, body: "이전 상태의 항목입니다." })
        : route.fulfill({
            json: { projects: [imported], sessions: ["provider-v1~two"] },
          });
    }
    expect(url.searchParams.get("provider")).toBe("provider-v1");
    return route.fulfill({
      json: url.searchParams.get("cursor")
        ? {
            epoch: "fixture-v1",
            projects: [],
            items: [
              {
                native: "two",
                directory: "/fixture/native",
                title: "두 번째 Native 세션",
                available: true,
                registered: false,
              },
            ],
          }
        : {
            epoch: "fixture-v1",
            projects: [
              {
                directory: "/fixture/native",
                title: "연결 가능한 Native 프로젝트",
                available: true,
                registered: false,
              },
              {
                directory: "/fixture/missing",
                title: "누락된 경로",
                available: false,
                registered: false,
              },
            ],
            items: [
              {
                native: "existing",
                directory: "/fixture/demo",
                title: "이미 있는 Native 세션",
                available: true,
                registered: true,
              },
            ],
            nextCursor: "next-page",
          },
    });
  });
  await page.goto(base);
  await page
    .getByRole("button", { name: "프로젝트 등록", exact: true })
    .click();
  const dialog = page.getByRole("dialog", { name: "프로젝트 등록" });
  await dialog.getByRole("button", { name: "GitHub 복제" }).click();
  await expect(dialog.getByLabel("GitHub 저장소 검색")).toBeHidden();
  expect(searches).toHaveLength(0);
  const login = dialog.getByRole("checkbox", {
    name: "이 복제에 호스트의 GitHub CLI 로그인 사용",
  });
  await login.check();
  await dialog.getByLabel("GitHub 저장소 검색").fill("private");
  await dialog
    .getByRole("button", { name: "저장소 검색", exact: true })
    .click();
  await dialog.getByRole("button", { name: /org\/private-repo/ }).click();
  await expect(dialog.getByLabel("GitHub 저장소", { exact: true })).toHaveValue(
    "org/private-repo",
  );
  expect(searches).toEqual([{ query: "private", useGitHubLogin: true }]);
  await login.uncheck();
  await expect(
    dialog.getByRole("button", { name: /org\/private-repo/ }),
  ).toBeHidden();

  await dialog.getByRole("button", { name: "Native 가져오기" }).click();
  await dialog.getByRole("button", { name: "가져오기 미리 보기" }).click();
  await expect(
    dialog.getByRole("checkbox", { name: /이미 있는 Native 세션/ }),
  ).toBeDisabled();
  await expect(
    dialog.getByRole("checkbox", { name: /누락된 경로/ }),
  ).toBeDisabled();
  await dialog
    .getByRole("checkbox", { name: /연결 가능한 Native 프로젝트/ })
    .check();
  await dialog.getByRole("button", { name: "세션 더 보기" }).click();
  await dialog.getByRole("checkbox", { name: /두 번째 Native 세션/ }).check();
  const submit = dialog.getByRole("button", { name: "선택한 항목 가져오기" });
  await submit.click();
  await expect(dialog.getByRole("alert")).toHaveText("이전 상태의 항목입니다.");
  await expect(submit).toBeDisabled();
  await dialog.getByRole("button", { name: "미리보기 새로고침" }).click();
  await expect(submit).toBeEnabled();
  await expect(dialog.getByText("선택한 항목 2개")).toBeVisible();
  await submit.click();
  await expect(
    dialog.getByText("프로젝트 1개 · 세션 1개를 연결했습니다."),
  ).toBeVisible();
  await dialog.getByRole("button", { name: "Native 연결 열기" }).click();
  await expect(
    page.getByRole("heading", { name: "Native 연결", exact: true }),
  ).toBeVisible();
  expect(imports).toEqual(
    Array(2).fill({
      provider: "provider-v1",
      epoch: "fixture-v1",
      items: [
        { directory: "/fixture/native" },
        { directory: "/fixture/native", native: "two" },
      ],
    }),
  );
});
