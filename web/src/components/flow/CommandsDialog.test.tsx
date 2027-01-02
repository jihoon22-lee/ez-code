// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it } from "vitest";
import { componentFixture, input, key, type Call } from "../../../tests/component-fixture";
import type { ProjectCommand, ProjectCommands } from "../../lib/flow";
import { projectCommands } from "../../store/flow";
import { useToasts } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { FlowDialogs } from "./FlowDialogs";
import { ProjectCommands as RegisteredCommands } from "../settings/ProjectCommands";

const prepare: ProjectCommand = { id: "a", kind: "prepare", name: "준비", script: "make deps", minutes: 5 };
const check: ProjectCommand = { id: "b", kind: "check", name: "단위 시험", script: "go test ./...", minutes: 10 };
let kept: ProjectCommands;
let save: (call: Call) => unknown;
const { render, get, click, button, writes } = componentFixture((call) => {
  if (call.url !== "/api/projects/p/commands") return undefined;
  return call.method === "PUT" ? save(call) : kept;
});
const stored = ({ body }: Call) => (kept = { version: `${kept.version}+`, commands: body.commands as ProjectCommand[] });
const changed = () => new Response("그사이 바뀌었습니다.", { status: 409, headers: { "Ez-Error": "commands-changed" } });
const dialog = () => document.querySelector("[role=dialog]");
const area = (label: string) => get<HTMLTextAreaElement>(`textarea[aria-label="${label}"]`);
const open = () => act(async () => useUI.getState().setFlowDialog({ kind: "commands", project: "p" }));

beforeEach(async () => {
  kept = { version: "v1", commands: [prepare, check] };
  save = stored;
  await projectCommands.reload("p");
  await render(<FlowDialogs />);
});

it("saves what was typed on the list it was typed on, and shows it in the settings", async () => {
  await open();
  expect(button("저장").disabled).toBe(true);
  await input(area("준비 명령"), "make deps\nmake env\n");
  await click("검사 추가");
  const name = document.activeElement as HTMLInputElement;
  await input(name, "린트");
  await input(document.querySelectorAll<HTMLTextAreaElement>('textarea[aria-label="명령"]')[1], "make lint");
  await key(name, "Enter", { ctrlKey: true, isComposing: true });
  expect(writes()).toHaveLength(0);
  await key(name, "Enter", { ctrlKey: true });
  expect(writes()[0].body).toEqual({
    version: "v1",
    commands: [{ ...prepare, script: "make deps\nmake env" }, check, { id: "", kind: "check", name: "린트", script: "make lint", minutes: 10 }],
  });
  expect(dialog()).toBeNull();
  await render(<RegisteredCommands project="p" />);
  expect(get("section").textContent).toContain("준비 명령make deps검사단위 시험, 린트");
});

it("does without a preparation when its script is removed, and stays with the text when it is refused", async () => {
  await open();
  await input(area("준비 명령"), "");
  await click("단위 시험 검사 빼기");
  await click("검사 추가");
  await input(document.activeElement as HTMLInputElement, "시험");
  save = () => new Response("시험의 명령을 적으세요.", { status: 400 });
  await click("저장");
  expect(writes()[0].body.commands).toMatchObject([{ kind: "check", name: "시험", script: "" }]);
  expect(get("[role=alert]").textContent).toBe("시험의 명령을 적으세요.");
  expect(button("시험 검사 빼기")).toBeTruthy();
});

it("asks before it closes over what was not saved", async () => {
  await open();
  await input(area("명령"), "go test -race ./...");
  await key(area("명령"), "Escape");
  expect(document.body.textContent).toContain("저장하지 않은 명령을 버리고 닫습니다.");
  await click("돌아가기");
  expect(area("명령").value).toBe("go test -race ./...");
  await key(area("명령"), "Escape");
  await click("버리기");
  expect(dialog()).toBeNull();
  // Nothing typed, nothing to ask.
  await open();
  await key(area("명령"), "Escape");
  expect(dialog()).toBeNull();
});

it("shows both lists when they were changed elsewhere, and saves over the one that was shown", async () => {
  await open();
  await input(area("명령"), "go test -race ./...");
  kept = { version: "v2", commands: [prepare, { ...check, minutes: 20 }] };
  save = changed;
  await click("저장");
  expect(get('[aria-label="내 명령"]').textContent).toContain("go test -race ./...");
  expect(get('[aria-label="바뀐 명령"]').textContent).toContain("제한 시간 20분");
  save = stored;
  await click("내 명령으로 저장");
  expect(writes().at(-1)!.body).toMatchObject({ version: "v2", commands: [prepare, { ...check, script: "go test -race ./..." }] });
  expect(dialog()).toBeNull();
});

it("goes back to what was typed when the picked list is refused", async () => {
  await open();
  await input(area("명령"), "go test -race ./...");
  kept = { version: "v2", commands: [prepare] };
  save = changed;
  await click("저장");
  save = () => new Response("이름이 같은 명령이 있습니다.", { status: 400 });
  await click("내 명령으로 저장");
  expect(get("[role=alert]").textContent).toBe("이름이 같은 명령이 있습니다.");
  expect(area("명령").value).toBe("go test -race ./...");
  save = stored;
  await click("저장");
  expect(writes().at(-1)!.body.version).toBe("v2");
  expect(dialog()).toBeNull();
});

it("takes the other list when the user picks that one", async () => {
  await open();
  await input(area("명령"), "go test -race ./...");
  kept = { version: "v2", commands: [{ ...check, script: "make test" }] };
  save = changed;
  await click("저장");
  await click("바뀐 명령 쓰기");
  expect(area("명령").value).toBe("make test");
  expect(area("준비 명령").value).toBe("");
  expect(button("저장").disabled).toBe(true);
});

it("knows a save whose answer was lost, and does not call one that did not arrive saved", async () => {
  await open();
  await input(area("명령"), "go vet ./...");
  save = () => Promise.reject(new Error("offline"));
  await click("저장");
  expect(get("[role=alert]").textContent).toContain("서버와 연결할 수 없습니다");
  save = (call) => (stored(call), Promise.reject(new Error("offline")));
  await click("저장");
  expect(dialog()).toBeNull();
  expect(useToasts.getState().items.at(-1)).toMatchObject({ kind: "success" });
});
