// @vitest-environment happy-dom
import { expect, it } from "vitest";
import { enMessages } from "../lib/i18n/en";
import { registerLocaleCatalog } from "../lib/i18n";
import { titleScreen, titleWaiting } from "./page-title";
import type { Route } from "./route";

const VIEWS: Record<Route["view"], string> = {
  overview: "전체 프로젝트",
  running: "실행 중",
  attention: "응답 필요",
  review: "확인할 결과",
  session: "세션",
  new: "새 세션",
  work: "작업과 메모",
  schedules: "예약",
  usage: "사용량",
  diagnostics: "진단",
  providers: "Provider 관리",
  settings: "설정",
  project: "프로젝트 설정",
};

it("names every screen, and how many requests wait before it", () => {
  titleWaiting(0, "ko");
  for (const [view, name] of Object.entries(VIEWS)) {
    titleScreen(view as Route["view"]);
    expect(document.title).toBe(`${name} · ez-code`);
  }
  titleWaiting(2, "ko");
  expect(document.title).toBe("(2) 프로젝트 설정 · ez-code");
  titleScreen("schedules");
  expect(document.title).toBe("(2) 예약 · ez-code");
  titleWaiting(0, "ko");
  expect(document.title).toBe("예약 · ez-code");
});

it("follows the language, as far as the screens do", () => {
  registerLocaleCatalog("en", enMessages);
  titleScreen("overview");
  titleWaiting(1, "en");
  expect(document.title).toBe("(1) All Projects · ez-code");
  titleWaiting(1, "ko");
  expect(document.title).toBe("(1) 전체 프로젝트 · ez-code");
});
