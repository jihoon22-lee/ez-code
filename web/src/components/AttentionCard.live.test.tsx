// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, pending, session, type Call } from "../../tests/component-fixture";
import type { AttentionItem } from "../lib/types";
import { useAppStore } from "../store/app-store";
import { attentionDraftKey, readAttentionDraft } from "../store/attention-drafts";
import { useToasts } from "../store/toast-store";
import { AttentionCard } from "./AttentionCard";

const request: AttentionItem = {
  kind: "permission", id: "q/1", version: "one", session: session.key, native: session.native,
  project: session.project, workspace: session.workspace, provider: session.provider, epoch: "ep",
  title: "요청", status: "pending", since: 0, resources: ["notes.txt"], saveResources: ["notes/*"],
  decisions: ["once", "always", "reject"], fields: [],
};
const form: AttentionItem = { ...request, kind: "form", decisions: ["answer", "reject"], fields: [
  { key: "where", title: "지역", type: "multiselect", options: [{ label: "서울", value: "seoul" }, { label: "제주" }],
    minItems: 1, maxItems: 3, required: true, custom: true, placeholder: "다른 지역" },
  { key: "mode", title: "방법", type: "string", options: [{ label: "빠르게", value: "fast" }, { label: "꼼꼼히" }] },
  { key: "guide", title: "안내", type: "boolean", description: "필요할 때만" },
  { key: "memo", type: "string", title: "메모", placeholder: "메모 입력", when: [{ key: "where", op: "eq", value: "seoul" }] },
  { key: "delay", title: "지연", type: "number", placeholder: "지연", when: [{ key: "mode", op: "neq", value: "fast" }] },
  { key: "limit", title: "최대", type: "integer", placeholder: "제한", default: 10 },
  { key: "skip", type: "string", title: "제외", hidden: true, required: true },
] };
const text = () => document.body.textContent;
let answer: (r: Call) => unknown;
const reload = vi.fn(async () => {});
const { get, button, click, writes, render } = componentFixture((r) => answer(r));
beforeEach(() => {
  answer = () => ({});
  reload.mockClear();
  useAppStore.setState({ refreshAttention: reload });
});
const show = (item = request) => render(<AttentionCard item={item} />);
const field = (placeholder: string) => get<HTMLInputElement>('input[placeholder="' + placeholder + '"]');
const draft = () => readAttentionDraft(attentionDraftKey(form));

it("sends only visible answers, deduplicates custom choices and converts typed numbers", async () => {
  await show(form);
  expect(text()).not.toContain("제외");
  expect(text()).not.toContain("지연");
  await click("서울");
  await input(field("메모 입력"), "숨길 값");
  await click("제주");
  await click("서울");
  await input(field("다른 지역"), " 제주 ");
  await click("꼼꼼히");
  await input(field("지연"), "0.5");
  await input(field("제한"), "12");
  await click(get("input[type=checkbox]"));
  await click("답변 보내기");
  expect(writes()).toHaveLength(1);
  expect(writes()[0]).toMatchObject({ url: "/api/sessions/" + session.key + "/attention/form/q%2F1",
    body: { action: "answer", epoch: "ep", version: "one",
      answers: { where: ["제주"], mode: "꼼꼼히", guide: true, delay: 0.5, limit: 12 } } });
  expect(Object.keys(writes()[0].body.answers as object)).not.toContain("memo");
  expect(reload).toHaveBeenCalledOnce();
  expect(draft()).toBeNull();
});

it("offers a retry across remounts after rejection and reconciles choices with the new version", async () => {
  answer = () => new Response("not accepted", { status: 409 });
  await show(form);
  await click("서울");
  await input(field("다른 지역"), "인천");
  await input(field("메모 입력"), "글");
  await click("답변 보내기");
  expect(useToasts.getState().items.at(-1)).toMatchObject({ title: "응답 전송 실패", detail: "not accepted" });
  expect(reload).toHaveBeenCalledOnce();
  await render(null);
  await show(form);
  expect(field("메모 입력").value).toBe("글");
  await show({ ...form, version: "two", fields: [{ ...form.fields[0], options: [{ label: "경기" }] }] });
  expect(field("다른 지역").value).toBe("인천");
  answer = () => ({});
  await click("답변 보내기");
  expect(writes()[1].body).toEqual({ epoch: "ep", version: "two", action: "answer", answers: { where: ["인천"] } });
  expect(draft()).toBeNull();
});

it("keeps a newer draft when an old reply finishes after the same request was reissued", async () => {
  const result = pending<unknown>();
  answer = () => result.promise;
  await show(form);
  await input(field("다른 지역"), "이전");
  await click("답변 보내기");
  await render(null);
  await show({ ...form, version: "two" });
  await input(field("다른 지역"), "다음");
  await act(async () => { result.resolve({}); });
  expect(draft()?.custom.where).toBe("다음");
});

it("never tries an external action and can explicitly decline instead", async () => {
  await show({ ...form, fields: [{ key: "x", title: "확인", type: "external", description: "외부 작업" }] });
  expect(text()).toContain("여기서는 답할 수 없습니다");
  expect(text()).not.toContain("답변 보내기");
  await click("거절");
  expect(writes()).toHaveLength(1);
  expect(writes()[0].body).toEqual({ epoch: "ep", version: "one", action: "reject" });
});

it("is titled with its question when it asks a single short one", async () => {
  const ask = (key: string, title: string, description: string, more: object = {}) => ({ key, title, description, type: "string", options: [{ label: "예" }, { label: "아니요" }], ...more });
  const question = (...fields: AttentionItem["fields"]): AttentionItem => ({ ...form, question: true, title: "질문", fields });
  const named = () => document.getElementById(get("[data-question-card]").getAttribute("aria-labelledby")!)!.textContent;

  await show(question(ask("q0", "간격", "재시도 간격을 늘릴까요?")));
  expect(named()).toBe("재시도 간격을 늘릴까요?");
  expect(text()!.split("재시도 간격을 늘릴까요?")).toHaveLength(2);
  expect(text()).toContain("간격");
  await click("예");
  await click("답변 보내기");
  expect(writes()[0].body.answers).toEqual({ q0: "예" });

  // How many can be chosen is said all the same.
  await show(question(ask("q0", "대상", "어디에 적용할까요?", { type: "multiselect" })));
  expect(named()).toBe("어디에 적용할까요?");
  expect(text()).toContain("여러 개 선택 가능");

  // Several, or one that is a text of its own, stand in the card.
  for (const fields of [[ask("q0", "간격", "늘릴까요?"), ask("q1", "시험", "추가할까요?")], [ask("q0", "간격", "가".repeat(121))], [ask("q0", "간격", "첫 줄\n둘째 줄")]]) {
    await show(question(...fields));
    expect(named()).toBe("질문");
    for (const field of fields) expect(text()).toContain(field.description);
  }

  // The form of an MCP server names its field, and its description only helps to fill it in.
  await show({ ...form, title: "MCP 서버 ‘통계’의 입력 요청", fields: [ask("days", "기간", "일 단위")] });
  expect(named()).toBe("MCP 서버 ‘통계’의 입력 요청");
  expect(text()).toMatch(/기간일 단위/);
  // What is named like its card, as a Pi extension asks, is not named twice.
  for (const options of [[{ label: "운영" }, { label: "시험" }], undefined]) {
    await show({ ...form, title: "어디에 올릴까요?", fields: [{ key: "value", title: "어디에 올릴까요?", description: "", type: "string", required: true, options }] });
    expect(named()).toBe("어디에 올릴까요?");
    expect(text()!.split("어디에 올릴까요?")).toHaveLength(2);
  }
});

it("takes no answer while an earlier one is on its way, and says so", async () => {
  await show({ ...form, status: "uncertain" });
  expect(text()).toContain("답이 전달됐는지 확인하는 중");
  for (const name of ["답변 보내기", "거절"]) expect(button(name).disabled).toBe(true);
});

it("identifies each session opener when two cards have the same title", async () => {
  const first = vi.fn();
  const second = vi.fn();
  const other = { ...request, id: "q/2", session: "fixture~ses_2", native: "ses_2" };
  await render(<>
    <AttentionCard item={request} onOpenSession={first} />
    <AttentionCard item={other} onOpenSession={second} />
  </>);
  await click(get(`button[data-open-session="${other.session}"]`));
  expect(second).toHaveBeenCalledOnce();
  expect(first).not.toHaveBeenCalled();
  expect(writes()).toHaveLength(0);
});

it("does not send twice while waiting for the reply", async () => {
  const reply = pending<unknown>();
  answer = () => reply.promise;
  await show();
  await click("이번만 허용");
  await click("거절");
  expect(writes()).toHaveLength(1);
  await act(async () => { reply.resolve({}); });
  expect(reload).toHaveBeenCalledOnce();
});

it("drops a former custom answer when the new version restricts the question to a fixed list", async () => {
  await show(form);
  await input(field("다른 지역"), "이전 선택");
  await show({ ...form, version: "two", fields: [{ ...form.fields[0], custom: false }] });
  await click("서울");
  expect(get("[aria-pressed=true]").textContent).toBe("서울");
  await click("답변 보내기");
  expect(writes()[0].body.answers).toEqual({ where: ["seoul"] });
});

