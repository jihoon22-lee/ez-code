// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, pending, project, type Call } from "../../tests/component-fixture";
import { useAppStore } from "../store/app-store";
import { useToasts } from "../store/toast-store";
import type { HooksQuestion } from "../store/ui/dialogs";
import { useUI } from "../store/ui-store";
import { ProjectHooksDialog, ProjectHooksSwitch } from "./ProjectHooks";

let answer: (call: Call) => unknown;
const { get, button, click, render, writes } = componentFixture((call) => answer(call));
beforeEach(() => {
  vi.useFakeTimers();
  answer = ({ body }) => ({ ...project, gitHooks: body.gitHooks });
});
const dialog = () => get("[role=dialog]");
const open = () => document.querySelector("[role=dialog]") !== null;
const said = () => useToasts.getState().items.at(-1);
const settle = () => act(async () => { await vi.advanceTimersByTimeAsync(400); });
async function ask(push?: HooksQuestion["push"]) {
  await render(
    <>
      <ProjectHooksSwitch project={project} />
      <ProjectHooksDialog />
    </>,
  );
  if (push) await act(async () => useUI.getState().askHooks({ project: project.id, push }));
  else await click(get("[role=switch]"));
}

it("says what runs from then on before the switch is on", async () => {
  await ask();
  expect(writes()).toEqual([]);
  expect(get("[role=switch]").getAttribute("aria-checked")).toBe("false");
  expect(dialog().textContent).toContain("팀 노트에서 Git Hook을 실행할까요?");
  expect(dialog().textContent).toContain("터미널에서처럼 내 계정으로 실행합니다. Hook이 실패하면 커밋이나 푸시를 하지 않습니다.");
  expect(dialog().textContent).toContain("Git 필터와 병합 프로그램(Git LFS 등)도 함께 실행합니다.");
  expect(dialog().textContent).toContain("Hook 파일은 에이전트도 바꿀 수 있습니다. 바뀐 Hook도 다시 묻지 않고 실행합니다.");
  // A second click for what was pressed before turns on nothing that lasts.
  await click("켜기");
  expect(writes()).toEqual([]);
  await settle();
  await click("켜기");
  expect(writes()).toMatchObject([{ method: "PATCH", url: "/api/projects/p", body: { gitHooks: true } }]);
  expect(said()).toMatchObject({ kind: "success", title: "팀 노트에서 Git Hook을 실행합니다" });
  expect(open()).toBe(false);
  expect(get("[role=switch]").getAttribute("aria-checked")).toBe("true");
});

it("is turned off without a question", async () => {
  useAppStore.setState({ projects: [{ ...project, gitHooks: true }] });
  await render(<ProjectHooksSwitch project={project} />);
  await click(get("[role=switch]"));
  expect(writes()).toMatchObject([{ method: "PATCH", body: { gitHooks: false } }]);
  expect(said()).toMatchObject({ kind: "success", title: "팀 노트에서 Git Hook을 실행하지 않습니다" });
  expect(get("[role=switch]").getAttribute("aria-checked")).toBe("false");
  answer = () => new Response("앱 DB에 저장하지 못했습니다.", { status: 503 });
  await act(async () => useAppStore.setState({ projects: [{ ...project, gitHooks: true }] }));
  await click(get("[role=switch]"));
  expect(said()).toMatchObject({ kind: "error", title: "‘Git Hook 실행’을 바꾸지 못했습니다", detail: "앱 DB에 저장하지 못했습니다." });
  expect(get("[role=switch]").getAttribute("aria-checked")).toBe("true");
});

it("stays open with the reason when it was not saved, sends it once, and changes nothing when it is closed", async () => {
  await ask();
  await settle();
  const sent = pending<unknown>();
  answer = () => sent.promise;
  await click("켜기");
  await click("켜기");
  await click("닫기");
  expect(writes()).toHaveLength(1);
  expect(open()).toBe(true);
  await act(async () => sent.resolve(new Response("앱 DB에 저장하지 못했습니다.", { status: 503 })));
  expect(get("[role=dialog] [role=alert]").textContent).toBe("앱 DB에 저장하지 못했습니다.");
  expect(said()).toBeUndefined();
  await click("취소");
  expect(open()).toBe(false);
  expect(writes()).toHaveLength(1);
  expect(useUI.getState().hooksQuestion).toBeNull();
});

it("lets a push go on without the hook this once, or turns hooks on for it and all that follow", async () => {
  const go = vi.fn();
  await ask({ workspace: "w", go });
  expect(dialog().textContent).toContain("푸시할 때 Hook을 실행할까요?");
  expect(dialog().textContent).toContain("이 저장소에는 푸시할 때 실행하는 Hook(pre-push)이 있습니다. 팀 노트에서는 지금 Git Hook을 실행하지 않습니다.");
  expect(dialog().textContent).toContain("팀 노트의 설정을 켭니다. 다음 커밋과 푸시에서도 실행합니다.");
  expect(dialog().textContent).toContain("Hook 파일은 에이전트도 바꿀 수 있습니다.");
  expect(dialog().textContent).toContain("이번에만 Hook 없이 푸시합니다. Git LFS를 쓰는 저장소라면 큰 파일의 내용은 올라가지 않습니다.");
  await click("건너뛰고 푸시");
  expect(go).not.toHaveBeenCalled();
  await settle();
  await click("건너뛰고 푸시");
  expect(go.mock.calls[0]).toEqual(["skip"]);
  expect(open()).toBe(false);
  expect(writes()).toEqual([]);

  go.mockClear();
  const sent = pending<unknown>();
  answer = () => sent.promise;
  await ask({ workspace: "w", go });
  await settle();
  await click("Hook을 켜고 푸시");
  // Not before it is saved: the push would be refused again.
  expect(go).not.toHaveBeenCalled();
  await act(async () => sent.resolve({ ...project, gitHooks: true }));
  expect(go.mock.calls[0]).toEqual(["on"]);
  expect(open()).toBe(false);
});

it("lets nothing wait for an answer that cannot come any more", async () => {
  const first = vi.fn();
  const second = vi.fn();
  await ask({ workspace: "w", go: first });
  await act(async () => useUI.getState().askHooks({ project: project.id, push: { workspace: "other", go: second } }));
  expect(first.mock.calls).toEqual([[""]]);
  expect(second).not.toHaveBeenCalled();
  // The Project was taken off the list on another device.
  await act(async () => useAppStore.setState({ projects: [] }));
  expect(second.mock.calls).toEqual([[""]]);
  expect(open()).toBe(false);
  expect(useUI.getState().hooksQuestion).toBeNull();
  const third = vi.fn();
  await act(async () => useAppStore.setState({ projects: [project] }));
  await ask({ workspace: "w", go: third });
  await click(button("닫기"));
  expect(third.mock.calls).toEqual([[""]]);
});
