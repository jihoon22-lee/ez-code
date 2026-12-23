// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, type Call } from "../../../tests/component-fixture";
import { answer, flowOf, forgetFlows, pullOf, repositoryOf } from "../../../tests/flow-fixture";
import type { PullUpdate } from "../../lib/flow";
import { pullsArrived, workspaceFlow } from "../../store/flow";
import { MergeDialog } from "./MergeDialog";

let merge: (call: Call) => unknown;
let there: PullUpdate;
let flow = flowOf();
const { render, get, button, click, writes } = componentFixture((call) => {
  if (call.method === "POST") return merge(call);
  if (call.url === "/api/pulls") return [];
  if (call.url.endsWith("/flow")) return flow;
  if (call.url.includes("/pull")) return there;
});
const onClose = vi.fn();
const show = async (now: PullUpdate) => {
  there = now;
  pullsArrived(now);
  await workspaceFlow.reload("w"); // or it would begin with what the test before has read
  await render(<MergeDialog workspace="w" onClose={onClose} />);
};
const title = () => get<HTMLInputElement>("form input:not([type=checkbox])");

beforeEach(() => {
  forgetFlows();
  onClose.mockClear();
  flow = flowOf({ ahead: 1 });
  merge = () => answer(pullOf({ state: "merged" }));
});

it("merges the commit that was looked at, and remembers how", async () => {
  await show(answer(pullOf()));
  expect(title().value).toBe("만료 처리 (#12)");
  await click("병합 커밋");
  await act(async () => get("input[type=checkbox]").click());
  await click("병합");
  expect(writes()).toMatchObject([{ url: "/api/workspaces/w/pull/merge", body: { number: 12, head: "a1", method: "merge", title: "만료 처리 (#12)", deleteBranch: true } }]);
  expect(onClose).toHaveBeenCalled();
  await render(null);
  await show(answer(pullOf({ number: 13 })));
  expect(get("[role=radio][aria-checked=true]").textContent).toBe("병합 커밋");
  expect(get<HTMLInputElement>("input[type=checkbox]").checked).toBe(true);
});

it("asks again when a commit arrives while the user looks", async () => {
  await show(answer(pullOf()));
  await act(async () => pullsArrived(answer(pullOf({ head: "b2" }))));
  expect(button("병합").hasAttribute("disabled")).toBe(true);
  await click("새 커밋도 병합");
  await click("병합");
  expect(writes()[0].body).toMatchObject({ head: "b2" });
});

it("says what a merge would leave here, and takes only the ways the repository allows", async () => {
  flow = flowOf({ ahead: 2, unpushed: 1, head: "b2" });
  await show(answer(pullOf(), repositoryOf({ methods: ["rebase"], deletes: true })));
  expect(document.body.textContent).toContain("올리지 않은 커밋 1개");
  expect(document.querySelectorAll("[role=radio]")).toHaveLength(1);
  await click("병합");
  expect(writes()[0].body).toEqual({ number: 12, head: "a1", method: "rebase" });
});

it("takes a merge whose answer got lost for done, and a refused one not", async () => {
  await show(answer(pullOf()));
  merge = () => Response.json({ error: "검토가 필요합니다." }, { status: 409 });
  await input(title(), "fix: 만료 (#12)");
  await click("병합");
  await vi.waitFor(() => expect(get("[role=alert]").textContent).toBe("검토가 필요합니다."));
  expect(title().value).toBe("fix: 만료 (#12)");
  merge = () => {
    there = answer(pullOf({ state: "merged" }));
    throw new TypeError("connection lost");
  };
  await click("병합");
  await vi.waitFor(() => expect(onClose).toHaveBeenCalled());
});
