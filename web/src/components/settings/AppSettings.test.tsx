// @vitest-environment happy-dom
import { beforeEach, describe, expect, it, vi } from "vitest";
import { componentFixture, input } from "../../../tests/component-fixture";
import type { SettingsPart } from "../../lib/settings-parts";
import { useAppStore } from "../../store/app-store";
import { useToasts } from "../../store/toast-store";
import { applyDocumentPreferences, useUI } from "../../store/ui-store";
import { ShortcutsModal } from "../modals/ShortcutsModal";
import { AppSettings } from "./AppSettings";

const { render, get, button, click, calls, writes } = componentFixture(({ url }) => {
  if (url === "/auth/browsers") return { current: "b1", browsers: [{ id: "b1", name: "Chrome" }] };
  if (url === "/api/github/hosts") return { hosts: ["github.com"] };
  if (url === "/api/push") return { publicKey: "", contact: "", devices: [] };
  if (url.startsWith("/api/system/updates")) {
    return { currentVersion: "v0.15.0", productVersion: "0.15.0", draining: false, ready: true, blockers: [], detachedTerminals: 0, detachedSupported: true, stagedReleases: [] };
  }
  return undefined;
});
const ui = useUI.getState;
const text = () => document.body.textContent ?? "";
const open = (part?: SettingsPart) => {
  ui().openSettings(part);
  return render(<AppSettings />);
};
/** A row that leads elsewhere, by how it begins. */
const row = (title: string) => Array.from(document.querySelectorAll("button")).find((b) => b.textContent?.startsWith(title))!;

beforeEach(() => useAppStore.setState({ features: ["github-hosts-v1"] }));

it("opens with the display, and goes from part to part by their names", async () => {
  await open();
  expect(get("h1").textContent).toBe("설정");
  expect(get("nav").textContent?.trim()).toBe("돌아가기화면알림에이전트GitHub연결된 브라우저앱");
  expect(get("[data-settings]").dataset.settings).toBe("display");
  // Nothing is asked for but what shows.
  expect(calls).toEqual([]);
  await click(get("[data-part=browsers]"));
  expect(ui().settingsPart).toBe("browsers");
  await render(<AppSettings />);
  expect(text()).toContain("코드로 연결한 브라우저연결한 모든 기기");
  expect(calls.map((c) => c.url)).toEqual(["/auth/browsers"]);
});

describe("the display", () => {
  it("keeps the theme, the language and the motion at once", async () => {
    ui().setTheme("dark");
    ui().setReducedMotion(false);
    await open("display");
    await click("고대비");
    expect(ui().theme).toBe("high-contrast");
    applyDocumentPreferences("high-contrast", false, "ko");
    expect(document.documentElement.dataset.theme).toBe("high-contrast");
    await click("CPU 절약 모드");
    expect(ui().reducedMotion).toBe(true);
    expect(writes()).toEqual([]);
  });

  it("asks for a template only where the editor is the user's own", async () => {
    await open("display");
    expect(document.querySelector("input")).toBeNull();
    await click("Zed");
    expect(ui().externalEditor).toBe("zed");
    const own = Array.from(get('[role=radiogroup][aria-label="외부 에디터"]').querySelectorAll("button")).at(-1)!;
    await click(own);
    expect(ui().externalEditor).toBe("custom");
    await input(get<HTMLInputElement>('input[aria-label="사용자 지정 외부 에디터 URI 템플릿"]'), "subl://{path}:{line}");
    expect(ui().externalEditorTemplate).toBe("subl://{path}:{line}");
  });

  it("opens all shortcuts over the settings", async () => {
    ui().openSettings();
    await render(<><AppSettings /><ShortcutsModal /></>);
    await click("전체 단축키 (?)");
    expect(ui()).toMatchObject({ mainView: "settings", shortcutsOpen: true });
    expect(text()).toContain("탐색 · 검색");
  });
});

describe("the notifications of this browser", () => {
  const label = "다른 탭을 보고 있을 때 알리기";
  const browser = (permission: string, answer = permission) =>
    vi.stubGlobal("Notification", Object.assign(() => undefined, { permission, requestPermission: vi.fn(async () => answer) }));

  it("turns them on only with the browser's leave", async () => {
    browser("default", "granted");
    await open("notify");
    await click(label);
    expect(ui().desktopNotifications).toBe(true);
    await click(label);
    expect(ui().desktopNotifications).toBe(false);
  });

  it.each([["denied", "denied", "브라우저에서 알림 권한이 차단되어 있습니다"], ["default", "default", "알림 권한이 허용되지 않았습니다"]])(
    "stays off when the browser says %s, and says so", async (permission, answer, title) => {
      browser(permission, answer);
      await open("notify");
      await click(label);
      expect(ui().desktopNotifications).toBe(false);
      expect(button(label).getAttribute("aria-checked")).toBe("false");
      expect(useToasts.getState().items.at(-1)?.title).toBe(title);
    });
});

it("leads from one place to all that belongs to the agents", async () => {
  await open("agents");
  // For whom it holds, of the presets and snippets as of the switch below them.
  expect(text()!.split("연결한 모든 기기")).toHaveLength(3);
  await click(row("역할 프리셋"));
  expect(ui()).toMatchObject({ mainView: "settings", presetsDialog: {} });
  await click(row("프롬프트 스니펫"));
  expect(ui()).toMatchObject({ mainView: "settings", snippetsOpen: true });
  // A Daemon that cannot be told leaves the switch as it is, and says why.
  expect(text()).toContain("지금 실행 중인 Daemon은 이 설정을 지원하지 않습니다.");
  await click(row("Provider 관리"));
  expect(ui().mainView).toBe("providers");
});

it("leads from the version of the app to the diagnostics", async () => {
  await open("app");
  expect(text()).toContain("현재 실행 중: v0.15.0");
  await click(row("진단"));
  expect(ui().mainView).toBe("diagnostics");
});

it("has no part for GitHub with a Daemon without a registry of servers, whatever the address says", async () => {
  useAppStore.setState({ features: [] });
  await open("github");
  expect(document.querySelector("[data-part=github]")).toBeNull();
  expect(get("[data-settings]").dataset.settings).toBe("display");
  expect(calls).toEqual([]);
});
