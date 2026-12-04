import { expect, test, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdirSync,readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";

const fixture = process.env.EZ_CODE_TEST_SURFACE_SESSIONS;
type Scenes = Record<"form" | "review" | "panel" | "table", string>;

async function openSurface(page: Page, key: string, title: string) {
  await page.keyboard.press("Control+k");
  const palette = page.getByRole("dialog", { name: "명령 팔레트" });
  await palette.getByRole("combobox").fill(key);
  await palette.getByRole("option").filter({ hasText: title }).first().click();
  const pane = page.locator("[data-session-key]").filter({ has: page.getByRole("heading", { name: title, exact: true }) });
  await expect(pane).toHaveAttribute("data-session-key", key);
  return pane.locator(".history");
}

test("두 고정 Native의 생성 화면을 복원하고 원래 세션의 양식에 응답한다", async ({ page }) => {
  test.skip(!fixture, "Requires prepared live Native tool sessions");
  const sessions = JSON.parse(fixture!) as Record<string, Scenes>;
  const instance = process.env.EZ_CODE_INSTANCE_ROOT;
  if (!instance || realpathSync(instance) === join(homedir(), ".local/share/ez-code-dev")) {
    throw Error("A disposable instance is required");
  }
  const { Local, Public } = JSON.parse(readFileSync(join(realpathSync(instance), "access.json"), "utf8"));
  expect(Public).toBe(0);
  const base = "http://localhost:" + Local;
  const external: string[] = [];
  await page.route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (url.protocol.startsWith("http") && url.origin !== base) {
      external.push(url.origin);
      return route.abort();
    }
    return route.continue();
  });
  await page.goto(base);
  await page.getByLabel("페어링 코드").fill(execFileSync(resolve("../scripts/dev"), ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
  for (const protocol of Object.keys(sessions)) {
    const table = await openSurface(page, sessions[protocol].table, "UI " + protocol + " table");
    await expect(table.getByRole("heading", { name: "Fixture table" })).toBeVisible();
    await expect(table.getByRole("table")).toBeVisible();
    await expect(table.getByRole("cell", { name: "A local marker." })).toBeVisible();
    const review = await openSurface(page, sessions[protocol].review, "UI " + protocol + " review");
    await expect(review.getByRole("heading", { level: 2, name: "Fixture review" })).toBeVisible();
    await expect(review.getByRole("heading", { level: 3, name: "Evidence" })).toBeVisible();
    await expect(review.locator(".work-surface-review").first()).toBeVisible();
    await expect(review.locator("img, a, script")).toHaveCount(0);
    const panel=await openSurface(page,sessions[protocol].panel,"UI "+protocol+" panel");
    await expect(panel.getByRole("heading",{name:"Build metrics"})).toBeVisible();
    await expect(panel.getByText("Second build",{exact:true})).toBeVisible();
    await expect(panel.getByRole("columnheader",{name:"Compile"})).toBeVisible();
    await expect(panel.getByRole("table",{name:"ms"})).toBeVisible();
    const chart=panel.locator(".series-chart");
    await chart.scrollIntoViewIfNeeded();
    expect(await chart.locator("polyline").evaluateAll(lines=>lines.map(line=>getComputedStyle(line).stroke))).toEqual(expect.arrayContaining([expect.stringMatching(/^rgb/)]));
    if(process.env.EZ_EXPERIENCE_SHOTS){
      mkdirSync(process.env.EZ_EXPERIENCE_SHOTS,{recursive:true});
      await page.screenshot({path:join(process.env.EZ_EXPERIENCE_SHOTS,"m3-inline-chart-"+protocol+".png")});
      const size=page.viewportSize();
      if(size){await page.setViewportSize({width:390,height:844});await chart.scrollIntoViewIfNeeded();await page.screenshot({path:join(process.env.EZ_EXPERIENCE_SHOTS,"m3-mobile-"+protocol+".png")});await page.setViewportSize(size);}
    }
    await panel.getByRole("button",{name:"Evidence file · surface-evidence.txt"}).click();
    const dock=page.getByRole("region",{name:"작업 경로 도구"});
    await expect(dock.getByText("surface-evidence.txt",{exact:true}).last()).toBeVisible();
    await expect(dock.getByText("Scoped Native evidence.",{exact:false}).first()).toBeVisible();
    await dock.getByRole("button",{name:"인사이트",exact:true}).click();
    await dock.getByRole("button",{name:"Daemon 성능",exact:true}).click();
    await expect(dock.locator(".catalog-metric").filter({hasText:"전체 세션"})).toBeVisible();
    await dock.getByRole("button",{name:"닫기"}).click();
    const form = await openSurface(page, sessions[protocol].form, "UI " + protocol + " form");
    await expect(form.getByRole("heading", { name: "Pick a color" })).toBeVisible();
    await form.getByRole("textbox", { name: "Color" }).fill("sapphire");
    await form.getByLabel("Format").selectOption("full");
    await form.getByLabel("normal",{exact:true}).check();
    await form.getByLabel("normal",{exact:true}).press("ArrowRight");
    await expect(form.getByLabel("urgent",{exact:true})).toBeChecked();
    await form.getByLabel("Reviewed").check();
    if(protocol===Object.keys(sessions)[0]){
      const script="from instance import identities,kill_gateway; import subprocess; before=identities();kill_gateway();subprocess.run(['./scripts/dev','start'],check=True,stdout=subprocess.DEVNULL);assert identities()==before";
      execFileSync("python3",["-c",script],{cwd:resolve(".."),env:{...process.env,PYTHONPATH:resolve("../scripts")}});
    }
    await page.reload();
    await expect(form.getByLabel("Color")).toHaveValue("sapphire");
    await expect(form.getByLabel("Format")).toHaveValue("full");
    await expect(form.getByLabel("urgent",{exact:true})).toBeChecked();
    await expect(form.getByLabel("Reviewed")).toBeChecked();
    const response = page.waitForResponse((response) =>
      response.request().method() === "POST" &&
      new URL(response.url()).pathname.startsWith("/api/sessions/" + encodeURIComponent(sessions[protocol].form) + "/surfaces/") &&
      response.url().endsWith("/answer"),
    );
    await form.getByRole("button", { name: "보내기", exact: true }).click();
    expect((await response).status()).toBe(204);
    await expect(form.getByText("이 양식은 종료되었습니다.")).toBeVisible();
    await expect(form.getByRole("textbox")).toHaveCount(0);
  }
  expect(external).toEqual([]);
});
