// The sidebar as the user of a real instance finds it, for the specs that
// have to reach a session or a view through it.
import type { Locator, Page } from "@playwright/test";

/** The views above the list: 전체 프로젝트, 작업과 메모, 예약. */
export const mainViews = (page: Page) => page.getByRole("navigation", { name: "핵심 보기" });

/** The views below the list: 사용량, 진단. */
export const lowerViews = (page: Page) => page.getByRole("navigation", { name: "사용량과 진단" });

/** The field that searches the list. It is there only while the user searches. */
export const listSearch = (within: Page | Locator) => within.getByRole("textbox", { name: "프로젝트와 세션 찾기" });

/** Opens the search when it is closed, and searches the list for `words`. */
export async function searchList(within: Page | Locator, words: string) {
  const field = listSearch(within);
  if ((await field.count()) === 0) await within.getByRole("button", { name: "찾기", exact: true }).click();
  await field.fill(words);
}

/** Ends the search: the list is whole again and the field is gone. */
export async function endSearch(within: Page | Locator) {
  await within.getByRole("button", { name: "찾기 끝내기" }).click();
}
