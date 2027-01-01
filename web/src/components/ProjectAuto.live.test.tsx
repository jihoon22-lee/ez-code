// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, pending, project, provider, session, type Call } from "../../tests/component-fixture";
import type { AttentionItem, Project, ProjectAuto } from "../lib/types";
import { connectEventStream, disconnectEventStream, useAppStore } from "../store/app-store";
import { useToasts } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { ProjectAutoDialog, ProjectAutoSwitch, ScheduledApprovals } from "./ProjectAuto";

const off: ProjectAuto = { on: false, unknown: false, allowed: [], waiting: 0, waitingUnknown: 0, silent: [] };
let view: ProjectAuto;
let answer: (r: Call) => unknown;
const { get, button, click, render, writes, calls } = componentFixture((r) => answer(r));
beforeEach(() => {
  view = off;
  answer = ({ url }) => (url === "/api/projects/p/auto" ? view : {});
});
const dialog = () => get("[role=dialog]");
const box = () => document.querySelector<HTMLInputElement>("[role=dialog] input[type=checkbox]");
const reads = () => calls.filter((c) => c.method === "GET").length;
const said = () => useToasts.getState().items.at(-1);
async function ask() {
  useUI.getState().askAuto(project.id);
  await render(<ProjectAutoDialog />);
}

it("says what goes on without a question, and turns it on together with the box that is ticked", async () => {
  view = { ...off, allowed: [{ id: "docs", name: "문서 포털" }, { id: "auth", name: "사내 인증" }], waiting: 1, waitingUnknown: 2 };
  await ask();
  expect(dialog().textContent).toContain("팀 노트에서 묻지 않고 진행할까요?");
  expect(dialog().textContent).toContain("파일 삭제, git push, 배포 명령도 그대로 실행됩니다.");
  expect(dialog().textContent).toContain("허락해 둔 ‘문서 포털’, ‘사내 인증’에서도 묻지 않습니다.");
  expect(dialog().textContent).toContain("질문, 계획 확인, 다른 프로젝트에 처음 접근하는 일은 계속 묻습니다.");
  expect(dialog().textContent).not.toContain("필요하다고 볼 때만");
  expect(box()!.checked).toBe(true);
  expect(dialog().textContent).toContain("지금 기다리는 승인 3건도 함께 허용합니다.");
  await click("켜기");
  expect(writes()).toHaveLength(1);
  expect(writes()[0]).toMatchObject({ method: "PATCH", url: "/api/projects/p" });
  expect(writes()[0].body).toEqual({ auto: true, autoUnknown: true });
  expect(said()).toMatchObject({ kind: "success", title: "팀 노트에서 묻지 않고 진행합니다" });
  expect(useUI.getState().autoProjectId).toBeNull();
});

it("leaves out the commands with an unknown folder when the box is not ticked", async () => {
  view = { ...off, waitingUnknown: 2 };
  await ask();
  await click(box()!);
  expect(dialog().textContent).toContain("어느 폴더를 쓰는지 알 수 없는 명령은 처음 나올 때 한 번 묻습니다.");
  expect(dialog().textContent).not.toContain("지금 기다리는 승인");
  await click("켜기");
  expect(writes()[0].body).toEqual({ auto: true });
});

it("does not ask again about what is allowed already, and tells of the agents that ask when they see fit", async () => {
  view = { ...off, unknown: true, waiting: 1, silent: [{ name: "Codex", protocol: "codex-app-server" }, { name: "Pi", protocol: "pi-rpc" }] };
  await ask();
  expect(box()).toBeNull();
  expect(dialog().textContent).toContain("Codex, Pi에서는 에이전트가 필요하다고 볼 때만 묻습니다.");
  expect(dialog().textContent).toContain("지금 기다리는 승인 1건도");
  await click("켜기");
  expect(writes()[0].body).toEqual({ auto: true });
});

it("turns nothing on before it could say what that means, nor when it is closed", async () => {
  const first = pending<unknown>();
  answer = () => first.promise;
  await ask();
  expect(button("켜기").disabled).toBe(true);
  await act(async () => { first.resolve(new Response("조회 실패", { status: 503 })); });
  expect(dialog().querySelector("[role=alert]")!.textContent).toContain("이 프로젝트의 허락과 기다리는 승인을 확인하지 못했습니다.");
  expect(button("켜기").disabled).toBe(true);
  answer = () => view;
  await click("다시 시도");
  expect(dialog().querySelector("[role=alert]")).toBeNull();
  expect(button("켜기").disabled).toBe(false);
  await click("취소");
  expect(useUI.getState().autoProjectId).toBeNull();
  expect(writes()).toEqual([]);
});

it("stays open with the reason when it could not be turned on, and sends it once", async () => {
  await ask();
  const sent = pending<unknown>();
  answer = ({ method }) => (method === "PATCH" ? sent.promise : view);
  await click("켜기");
  await click("켜기");
  await click("닫기");
  expect(writes()).toHaveLength(1);
  expect(useUI.getState().autoProjectId).toBe(project.id);
  await act(async () => { sent.resolve(new Response("앱 DB에 저장하지 못했습니다.", { status: 409 })); });
  expect(dialog().querySelector("[role=alert]")!.textContent).toBe("앱 DB에 저장하지 못했습니다.");
  expect(button("켜기").disabled).toBe(false);
  expect(said()).toBeUndefined();
});

it("counts anew when a request, a permission or a name changes while the question is open", async () => {
  let stream!: EventTarget;
  vi.stubGlobal("EventSource", class extends EventTarget {
    static OPEN = 1;
    readyState = 1;
    constructor() { super(); stream = this; }
    close() { this.readyState = 2; }
  });
  connectEventStream([session.key]);
  const tell = (type: string, data: object) => act(async () => { stream.dispatchEvent(new MessageEvent(type, { data: JSON.stringify(data) })); });
  const request = { kind: "permission", id: "per_1", version: "one", project: project.id, session: session.key, status: "pending" } as AttentionItem;
  try {
    await ask();
    expect(reads()).toBe(1);
    view = { ...off, waiting: 1 };
    await act(async () => useAppStore.setState({ attention: [request] }));
    expect(dialog().textContent).toContain("지금 기다리는 승인 1건도");
    await act(async () => useAppStore.setState({ attention: [request, { ...request, id: "per_2", project: "docs" }] }));
    expect(reads()).toBe(2);
    view = { ...off, allowed: [{ id: "docs", name: "문서 포털" }] };
    await tell("boundary", { project: "docs" });
    expect(reads()).toBe(2);
    await tell("boundary", { project: project.id });
    expect(dialog().textContent).toContain("허락해 둔 ‘문서 포털’에서도");
    await tell("projects", [{ ...project, name: "새 이름" }]);
    expect(dialog().textContent).toContain("새 이름에서 묻지 않고 진행할까요?");
    // The Project is gone: there is nothing left to ask about.
    await tell("projects", []);
    expect(document.querySelector("[role=dialog]")).toBeNull();
  } finally {
    disconnectEventStream();
  }
});

const live = (change: Partial<Project>) => act(async () => useAppStore.setState({ projects: [{ ...project, ...change }] }));

it("asks before the switch in the settings goes on, and turns off at once", async () => {
  await render(<ProjectAutoSwitch project={project} unknown={false} />);
  const toggle = () => get("[role=switch]");
  expect(toggle().getAttribute("aria-checked")).toBe("false");
  expect(document.body.textContent).toContain("켜기 전에 한 번 확인합니다.");
  await click(toggle());
  expect(useUI.getState().autoProjectId).toBe(project.id);
  expect(toggle().getAttribute("aria-checked")).toBe("false");
  expect(writes()).toEqual([]);
  await live({ auto: true });
  expect(toggle().getAttribute("aria-checked")).toBe("true");
  expect(document.body.textContent).toContain("어느 폴더를 쓰는지 알 수 없는 명령은 처음 나올 때 한 번 묻습니다.");
  await render(<ProjectAutoSwitch project={project} unknown />);
  expect(document.body.textContent).not.toContain("알 수 없는 명령");
  await click(toggle());
  expect(writes()).toHaveLength(1);
  expect(writes()[0]).toMatchObject({ method: "PATCH", url: "/api/projects/p" });
  expect(writes()[0].body).toEqual({ auto: false });
  expect(said()).toMatchObject({ kind: "success", title: "팀 노트에서 다시 묻습니다" });
  answer = () => new Response("Daemon에 연결하지 못했습니다.", { status: 502 });
  await click(toggle());
  expect(said()).toMatchObject({ kind: "error", title: "‘묻지 않고 진행’을 바꾸지 못했습니다", detail: "Daemon에 연결하지 못했습니다." });
});

it("says of a run at a set time whether it waits for approvals, and leads to the switch", async () => {
  const cli = { ...provider, askingAgents: ["plan"], agentTexts: { plan: { name: "계획" } } };
  const note = (mode: string) => render(<ScheduledApprovals project={project.id} provider={cli} mode={mode} />);
  await note("");
  expect(document.body.textContent).toContain("이 프로젝트는 승인을 묻습니다. 예약 실행도 승인이 필요하면 답할 때까지 기다립니다.");
  await click("묻지 않고 진행…");
  expect(useUI.getState().autoProjectId).toBe(project.id);
  await live({ auto: true });
  expect(document.body.textContent).toContain("이 프로젝트는 묻지 않고 진행합니다. 예약 실행도 승인을 기다리지 않습니다.");
  expect(document.querySelector("button")).toBeNull();
  await note("plan");
  expect(document.body.textContent).toContain("계획 모드는 ‘묻지 않고 진행’을 켜도 승인을 묻고 답할 때까지 기다립니다.");
  await render(<ScheduledApprovals project="gone" mode="" />);
  expect(document.querySelector("[data-scheduled-approvals]")).toBeNull();
});
