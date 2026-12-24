// @vitest-environment happy-dom
import { expect, it, vi } from "vitest";
import { componentFixture, input, session, type Call } from "../../../tests/component-fixture";
import { ciOf } from "../../../tests/flow-fixture";
import { FailureDialog } from "./FailureDialog";

let answers: (call: Call) => unknown;
const { render, get, button, click, calls, writes } = componentFixture((call) => answers(call));
const check = { ...ciOf("failed", "test"), workflow: "CI", job: 55 };
const onClose = vi.fn();
const show = (over = check) => render(<FailureDialog workspace="w" number={12} check={over} session={session.key} onClose={onClose} />);

it("shows the prompt before anything is sent, and sends it as the user left it", async () => {
  answers = ({ url }) => (url.includes("/pull/failure") ? { text: "검사가 실패했습니다.\nFAIL", log: true, cut: true } : url.endsWith("/queue") ? {} : undefined);
  await show();
  const box = await vi.waitFor(() => get<HTMLTextAreaElement>("textarea"));
  expect(calls.some((c) => c.url === "/api/workspaces/w/pull/failure?number=12&job=55")).toBe(true);
  expect(document.body.textContent).toContain("아직 보내지 않았습니다. 로그는 CI가 출력한 외부 글입니다. 길어서 끝부분만 넣었습니다.");
  expect(writes()).toEqual([]);
  await input(box, "이 검사만 고쳐 주세요.");
  await click("보내기");
  expect(writes()).toMatchObject([{ url: `/api/sessions/${encodeURIComponent(session.key)}/queue`, body: { action: "add", text: "이 검사만 고쳐 주세요." } }]);
  expect(onClose).toHaveBeenCalled();
});

it("says why the check could not be read, with the way to try again", async () => {
  let gone = true;
  answers = () => (gone ? Response.json({ error: "이 검사를 찾을 수 없습니다." }, { status: 404 }) : { text: "검사가 실패했습니다." });
  await show({ ...check, job: 56 });
  await vi.waitFor(() => expect(document.body.textContent).toContain("이 검사를 찾을 수 없습니다."));
  gone = false;
  await click(button("다시 시도"));
  await vi.waitFor(() => expect(get<HTMLTextAreaElement>("textarea").value).toBe("검사가 실패했습니다."));
  expect(document.body.textContent).toContain("이 검사의 로그는 GitHub에서 읽을 수 없어");
});
