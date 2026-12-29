// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it } from "vitest";
import { componentFixture, input, pending } from "../../../tests/component-fixture";
import { GitConflictResolver } from "./GitConflictResolver";

const markers = "<<<<<<< HEAD\nalpha\n=======\nbeta\n>>>>>>> other\n";
let a: ReturnType<typeof pending<string>>;
let b: ReturnType<typeof pending<string>>;
let override: Record<string, unknown>;
const { button, calls, click, get, writes, render } = componentFixture(async ({ url, method }) => {
  if (method === "POST") return { ok: true, remainingConflicts: 0 };
  const path = url.split("?path=")[1];
  const working = await (path === "A" ? a : b).promise;
  return { path, working, etag: "etag-" + path, binary: false, truncated: false, ...override };
});
beforeEach(() => {
  a = pending<string>();
  b = pending<string>();
  override = {};
});
const show = (workspaceId: string) => render(
  <GitConflictResolver workspaceId={workspaceId} conflicts={["A", "B"]} onClose={() => {}} onResolved={() => {}} />,
);
const area = () => get<HTMLTextAreaElement>("textarea");

it("never submits a previous path during a load and ignores responses arriving out of order", async () => {
  await show("slow");
  await click("B");
  expect(calls[0].signal?.aborted).toBe(true);
  await act(async () => b.resolve("B text"));
  await act(async () => a.resolve("A text"));
  expect(area().value).toBe("B text");
  await input(area(), "resolved");
  await click("해결 저장 및 스테이징");
  expect(writes()[0].body).toEqual({ path: "B", content: "resolved", etag: "etag-B", stage: true });
  b = pending<string>();
  await click("A");
  await click("B");
  expect(document.querySelector("textarea")).toBeNull();
  expect(document.body.textContent).not.toContain("해결 저장 및 스테이징");
});

it.each([{ truncated: true }, { etag: "" }, { missing: true }, { binary: true }, { path: "wrong" }])(
  "does not offer save when the working file was not fully read: %o", async (patch) => {
    override = patch;
    a.resolve("");
    await show("partial");
    expect(document.querySelector("textarea")).toBeNull();
    expect(document.body.textContent).not.toContain("해결 저장 및 스테이징");
    expect(writes()).toHaveLength(0);
  },
);

it("keeps both drafts across mode changes, reload and closing, and isolates each revision", async () => {
  a.resolve(markers);
  b.resolve("B");
  await show("edited");
  await click("상대(Theirs)");
  await click("전체 직접 편집");
  expect(area().value).toContain("beta");
  await input(area(), "직접 해결");
  await click("블록 선택 보기");
  expect(button("해결 저장 및 스테이징").disabled).toBe(false);
  await click("해결 저장 및 스테이징");
  await click("취소");
  expect(writes()).toHaveLength(0);
  await click("B");
  await click("A");
  await click("다시 불러오기");
  expect(button("해결 저장 및 스테이징").disabled).toBe(false);
  await click("전체 직접 편집");
  expect(area().value).toBe("직접 해결");
  await render(null);
  await show("edited");
  expect(area().value).toBe("직접 해결");
  override = { etag: "different" };
  await click("다시 불러오기");
  expect(document.body.textContent).toContain("직접 해결");
  expect(document.body.textContent).not.toContain("해결 저장 및 스테이징");
  await click("편집본 폐기");
  await click("폐기");
  expect(button("해결 저장 및 스테이징").disabled).toBe(true);
});
