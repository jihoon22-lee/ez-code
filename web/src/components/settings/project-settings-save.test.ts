// @vitest-environment happy-dom
import { beforeEach, expect, it } from "vitest";
import { componentFixture, pending, project, type Call } from "../../../tests/component-fixture";
import type { Project } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { useToasts } from "../../store/toast-store";
import { settingsForm } from "./project-settings-draft";
import { ProjectSettingsSaver, settled } from "./project-settings-save";

let answer: (call: Call) => unknown;
const { writes } = componentFixture((call) => answer(call));
let saver: ProjectSettingsSaver;
const kept = () => useAppStore.getState().projects.find((p) => p.id === project.id)!;
/** What the settings show. */
const shown = () => settingsForm(saver.get().draft, settled(saver.get(), kept())).values;
const told = (change: Partial<Project>) => useAppStore.setState({ projects: [{ ...kept(), ...change }] });
const body = (at: number) => writes()[at]!.body;
/** The Daemon's refusal, with the Project as another window left it. */
const first = (change: Partial<Project>) => Response.json({ message: "다른 창에서 바뀌었습니다.", project: { ...project, ...change } }, { status: 409 });
const said = () => useToasts.getState().items;

beforeEach(() => {
  answer = () => ({});
  saver = new ProjectSettingsSaver(project.id);
});

it("sends one request at a time, and then all that was changed meanwhile", async () => {
  const slow = pending<unknown>();
  answer = () => slow.promise;
  const done = saver.choose({ favorite: true });
  void saver.choose({ defaultProvider: "fixture", defaultModel: "", defaultAgent: "" });
  void saver.choose({ defaultModel: "mock/one" });
  await Promise.resolve();
  expect(writes()).toHaveLength(1);
  expect(shown()).toMatchObject({ favorite: true, defaultProvider: "fixture", defaultModel: "mock/one" });
  expect(saver.get().kept).toBe(false);
  answer = () => ({});
  slow.resolve({});
  await done;
  expect(writes()).toHaveLength(2);
  expect(body(0)).toEqual({ favorite: true, expected: { favorite: false } });
  expect(body(1)).toMatchObject({ defaultProvider: "fixture", defaultModel: "mock/one" });
  expect(body(1)).not.toHaveProperty("favorite");
  expect(saver.get()).toMatchObject({ kept: true, error: "", draft: { changes: {} } });
  // The Project is not told anew yet, and the settings show what the Daemon took.
  expect(kept().favorite).toBe(false);
  expect(shown().favorite).toBe(true);
});

it("shows what the Daemon made of a text, until it tells of the Project anew", async () => {
  answer = () => ({ ...project, name: "다듬은 이름" });
  await saver.choose({ name: "다듬은  이름" });
  expect(shown().name).toBe("다듬은 이름");
  // Also beside what is kept after it.
  answer = () => ({ ...project, name: "다듬은 이름", favorite: true });
  await saver.choose({ favorite: true });
  expect(shown()).toMatchObject({ name: "다듬은 이름", favorite: true });
  told({ name: "그 뒤에 바뀐 이름" });
  expect(shown().name).toBe("그 뒤에 바뀐 이름");
});

it("leaves a text that is being typed out of the request that is on its way and of the next", async () => {
  const slow = pending<unknown>();
  answer = () => slow.promise;
  const done = saver.choose({ favorite: true });
  saver.type({ name: "쓰는 중" });
  slow.resolve({});
  await done;
  expect(writes()).toHaveLength(1);
  expect(saver.get().kept).toBe(false);
  answer = () => ({});
  await saver.save();
  expect(body(1)).toEqual({ name: "쓰는 중", expected: { name: "팀 노트" } });
});

it("keeps the name a Project has when its field is left empty or as it was", async () => {
  saver.type({ name: "  " });
  await saver.save();
  expect(shown().name).toBe("팀 노트");
  saver.type({ name: "팀 노트 2" });
  saver.type({ name: "팀 노트" });
  await saver.save();
  expect(writes()).toHaveLength(0);
});

it("keeps what was chosen last when the request before it fails, over the value it all began with", async () => {
  const slow = pending<unknown>();
  answer = () => slow.promise;
  const done = saver.choose({ name: "가" });
  void saver.choose({ name: "나" });
  slow.resolve(new Response("저장소가 바쁩니다.", { status: 500 }));
  await done;
  expect(saver.get()).toMatchObject({ error: "저장하지 못했습니다. 저장소가 바쁩니다.", kept: false });
  expect(shown().name).toBe("나");
  answer = () => ({});
  await saver.save();
  expect(body(1)).toEqual({ name: "나", expected: { name: "팀 노트" } });
});

it("has nothing to send again for a choice that was taken back while another window was first", async () => {
  const slow = pending<unknown>();
  answer = () => slow.promise;
  const done = saver.choose({ favorite: true });
  void saver.choose({ favorite: false });
  slow.resolve(first({ defaultModel: "mock/two" }));
  await done;
  expect(writes()).toHaveLength(1);
  expect(shown()).toMatchObject({ favorite: false, defaultModel: "mock/two" });
  expect(saver.get()).toMatchObject({ kept: true, error: "" });
});

it("goes again by itself where another window changed something else, but not without end", async () => {
  let turns = 0;
  answer = () => first({ defaultModel: `mock/${++turns}` });
  await saver.choose({ favorite: true });
  expect(writes()).toHaveLength(3);
  expect(saver.get().error).toBe("저장하지 못했습니다. 다른 창에서 바뀌었습니다.");
  expect(shown()).toMatchObject({ favorite: true, defaultModel: "mock/3" });
  answer = () => ({});
  await saver.save();
  expect(body(3)).toEqual({ favorite: true, expected: { favorite: false } });
  expect(saver.get()).toMatchObject({ error: "", kept: true });
});

it("is done where the other window chose the same", async () => {
  answer = () => (writes().length === 1 ? first({ favorite: true }) : { ...project, favorite: true });
  await saver.choose({ favorite: true });
  expect(writes()).toHaveLength(2);
  expect(body(1)).toEqual({ favorite: true, expected: { favorite: true } });
  expect(saver.get()).toMatchObject({ kept: true, error: "" });
});

it("waits for the user where the other window changed the same, and tells them if they left", async () => {
  answer = () => first({ name: "저쪽" });
  await saver.choose({ name: "이쪽" });
  expect(writes()).toHaveLength(1);
  expect(settingsForm(saver.get().draft, settled(saver.get(), kept())).conflicts).toEqual(["name"]);
  expect(saver.get().error).toBe("");
  expect(said()).toEqual([]);
  await saver.leave();
  expect(said()).toMatchObject([{ kind: "error", title: "‘팀 노트’의 설정을 저장하지 못했습니다", detail: "다른 창에서 같은 설정을 먼저 바꿨습니다." }]);
  saver.enter();
  answer = () => ({});
  await saver.review(true);
  expect(body(1)).toEqual({ name: "이쪽", expected: { name: "저쪽" } });
  expect(said()).toHaveLength(1);
});

it("does not say that nothing was kept when only the answer was lost", async () => {
  answer = () => Promise.reject(new TypeError("connection lost"));
  await saver.choose({ favorite: true });
  expect(saver.get().error).toMatch(/^저장했는지 확인하지 못했습니다\. 서버와 연결할 수 없습니다/);
  expect(shown().favorite).toBe(true);
  // It had arrived.
  told({ favorite: true });
  answer = () => ({});
  await saver.save();
  expect(body(1)).toEqual({ favorite: true, expected: { favorite: true } });
  expect(saver.get()).toMatchObject({ error: "", kept: true });
});

it("tells by a toast what fails after the settings were left", async () => {
  const slow = pending<unknown>();
  answer = () => slow.promise;
  const done = saver.choose({ favorite: true });
  void saver.leave();
  slow.resolve(new Response("Project를 저장하지 못했습니다.", { status: 500 }));
  await done;
  expect(said()).toMatchObject([{ title: "‘팀 노트’의 설정을 저장하지 못했습니다", detail: "Project를 저장하지 못했습니다." }]);
  // With the settings on the screen again, it stands there.
  saver.enter();
  answer = () => new Response("아직 저장하지 못했습니다.", { status: 500 });
  await saver.save();
  expect(saver.get().error).toBe("저장하지 못했습니다. 아직 저장하지 못했습니다.");
  expect(said()).toHaveLength(1);
});

it("stops without a word for a Project that is gone", async () => {
  const slow = pending<unknown>();
  answer = () => slow.promise;
  const done = saver.choose({ favorite: true });
  useAppStore.setState({ projects: [] });
  slow.resolve(new Response("", { status: 404 }));
  await done;
  await saver.leave();
  expect(writes()).toHaveLength(1);
  expect(said()).toEqual([]);
});
