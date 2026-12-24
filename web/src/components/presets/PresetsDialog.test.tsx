// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it } from "vitest";
import { componentFixture, input, key, provider, type Call } from "../../../tests/component-fixture";
import { presetChoice, type AgentPreset } from "../../lib/presets";
import { useAppStore } from "../../store/app-store";
import { reloadPresets } from "../../store/presets";
import { useUI } from "../../store/ui-store";
import { PresetsDialog } from "./PresetsDialog";

const reviewer: AgentPreset = { id: "r1", name: "검토자", provider: "fixture", model: "mock/two", agent: "plan", instructions: "고치지 말고 찾기", revision: 3, updated: 1 };
let list: AgentPreset[];
let answer: (call: Call) => unknown;
const { render, get, button, click, writes } = componentFixture((call) => (call.method === "GET" ? list : answer(call)));
const Shown = () => (useUI((s) => s.presetsDialog) ? <PresetsDialog /> : null);
const show = async (dialog: { draft?: Partial<AgentPreset> } = {}) => {
  await render(<Shown />);
  await act(async () => useUI.getState().setPresetsDialog(dialog));
  await act(reloadPresets);
};
const name = () => get<HTMLInputElement>("[role=dialog] input");
const text = () => document.body.textContent ?? "";

beforeEach(() => {
  list = [reviewer];
  answer = ({ body }) => {
    list = [{ ...reviewer, ...body, revision: 4 }];
    return list[0];
  };
});

it("changes a preset from the revision it was read at", async () => {
  await show();
  expect(get("ul[aria-label='역할 프리셋']").textContent).toBe("검토자Local, mock/two, plan고치지 말고 찾기");
  await click("검토자 편집");
  await input(name(), "꼼꼼한 검토자");
  await click("저장");
  expect(writes()).toMatchObject([{ method: "PUT", url: "/api/presets/r1", body: { name: "꼼꼼한 검토자", model: "mock/two", agent: "plan", revision: 3 } }]);
  expect(get("ul").textContent).toContain("꼼꼼한 검토자");
});

it("begins with what was chosen in another dialog, and goes back there when it is kept", async () => {
  await show({ draft: { provider: "fixture", model: "mock/one", agent: "build", variant: "high" } });
  await click("저장");
  expect(get("[role=alert]").textContent).toBe("이름을 입력하세요.");
  await input(name(), "구현");
  await click("저장");
  expect(writes()).toMatchObject([{ method: "POST", url: "/api/presets", body: { name: "구현", provider: "fixture", model: "mock/one", agent: "build", variant: "high", instructions: "" } }]);
  expect(useUI.getState().presetsDialog).toBeNull();
});

it("asks before it drops what was typed, and stays when the Daemon refuses", async () => {
  answer = () => Response.json({ message: "같은 이름의 프리셋이 있습니다." }, { status: 409 });
  await show({ draft: {} });
  await input(name(), "검토자");
  await click("저장");
  expect(get("[role=alert]").textContent).toBe("같은 이름의 프리셋이 있습니다.");
  await key(name(), "Escape");
  expect(text()).toContain("쓰던 내용 버리기");
  await click("돌아가기");
  expect(name().value).toBe("검토자");
  await click("취소");
  await click("버리기");
  expect(useUI.getState().presetsDialog).toBeNull();
});

it("keeps what a preset names also while its Provider does not offer it", async () => {
  list = [{ ...reviewer, model: "mock/gone" }];
  useAppStore.setState({ providers: [provider, { ...provider, id: "other", name: "다른 것", models: ["x/1"], agents: ["code"], variants: {} }] });
  await show();
  await click("검토자 편집");
  const selects = () => Array.from(document.querySelectorAll<HTMLSelectElement>("[role=dialog] select"));
  expect(selects().map((s) => s.value)).toEqual(["fixture", "mock/gone", "plan"]);
  await act(async () => {
    selects()[0].value = "other";
    selects()[0].dispatchEvent(new Event("change", { bubbles: true }));
  });
  expect(selects().map((s) => s.value)).toEqual(["other", "", ""]);
  expect(button("저장").disabled).toBe(false);
});

it("opens a session with the Provider's own model and mode where the preset names none", () => {
  const plain = { ...reviewer, model: "", agent: "" };
  expect(presetChoice(plain, [provider])).toEqual({ provider: "fixture", model: "mock/one", agent: "build", variant: "" });
  expect(presetChoice(plain, [{ ...provider, defaultModel: "mock/two" }])).toMatchObject({ model: "mock/two" });
  expect(presetChoice(plain, [])).toEqual({ reason: "Provider가 실행 중이 아닙니다" });
  expect(presetChoice({ ...reviewer, agent: "gone" }, [provider])).toEqual({ reason: "gone 모드가 목록에 없습니다" });
  expect(presetChoice({ ...reviewer, variant: "high" }, [provider])).toEqual({ reason: "high 강도가 목록에 없습니다" });
});
