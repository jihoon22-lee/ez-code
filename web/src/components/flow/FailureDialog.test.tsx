// @vitest-environment happy-dom
import { act } from "react";
import { expect, it, vi } from "vitest";
import { componentFixture, input, session, type Call } from "../../../tests/component-fixture";
import { ciOf, pullOf } from "../../../tests/flow-fixture";
import { sessionState } from "../../../tests/session-state";
import { useAppStore } from "../../store/app-store";
import { useToasts } from "../../store/toast-store";
import type { FailedCheck } from "../../store/ui/flow";
import { FailureDialog } from "./FailureDialog";

let answers: (call: Call) => unknown;
const { render, get, button, click, calls, writes } = componentFixture((call) => answers(call));
const ci = (job: number): FailedCheck => ({ pull: pullOf(), check: { ...ciOf("failed", "test"), workflow: "CI", job } });
const onClose = vi.fn();
const show = (failed: FailedCheck, to?: string) => render(<FailureDialog workspace="w" failed={failed} session={to} onClose={onClose} />);
const queueOf = (key: string) => `/api/sessions/${encodeURIComponent(key)}/queue`;

it("shows the prompt before anything is sent, and sends it as the user left it", async () => {
  answers = ({ url }) => (url.includes("/pull/failure") ? { text: "검사가 실패했습니다.\nFAIL", log: true, cut: true } : url.endsWith("/queue") ? {} : undefined);
  await show(ci(55), session.key);
  const box = await vi.waitFor(() => get<HTMLTextAreaElement>("textarea"));
  expect(calls.some((c) => c.url === "/api/workspaces/w/pull/failure?repository=o%2Fr&number=12&job=55")).toBe(true);
  expect(get("[role=dialog]").textContent).toContain("PR #12, CI / test");
  expect(document.body.textContent).toContain("아직 보내지 않았습니다. 로그는 CI가 출력한 외부 글입니다. 길어서 끝부분만 넣었습니다.");
  expect(writes()).toEqual([]);
  await input(box, "이 검사만 고쳐 주세요.");
  await click("보내기");
  expect(writes()).toMatchObject([{ url: queueOf(session.key), body: { action: "add", text: "이 검사만 고쳐 주세요." } }]);
  expect(onClose).toHaveBeenCalled();
});

it("says why the check could not be read, with the way to try again", async () => {
  let gone = true;
  answers = () => (gone ? Response.json({ error: "이 검사를 찾을 수 없습니다." }, { status: 404 }) : { text: "검사가 실패했습니다." });
  await show(ci(56), session.key);
  await vi.waitFor(() => expect(document.body.textContent).toContain("이 검사를 찾을 수 없습니다."));
  gone = false;
  await click(button("다시 시도"));
  await vi.waitFor(() => expect(get<HTMLTextAreaElement>("textarea").value).toBe("검사가 실패했습니다."));
  expect(document.body.textContent).toContain("이 검사의 로그는 GitHub에서 읽을 수 없어");
});

it("does the same for a commit that a hook refused", async () => {
  answers = ({ url }) => (url.endsWith("/git/hook-runs/h1/failure") ? { text: "작업 경로에서 커밋하지 못했습니다.\nlint", log: true } : url.endsWith("/queue") ? {} : undefined);
  await show({ hook: { id: "h1", step: "commit" } }, session.key);
  await vi.waitFor(() => expect(get<HTMLTextAreaElement>("textarea").value).toContain("lint"));
  expect(get("[role=dialog]").textContent).toContain("실패한 Hook 고치게 하기커밋 Hook");
  expect(document.body.textContent).toContain("아직 보내지 않았습니다. 출력은 Git과 Hook이 남긴 글입니다.");
  await click("보내기");
  expect(writes()).toMatchObject([{ url: queueOf(session.key), body: { action: "add", text: "작업 경로에서 커밋하지 못했습니다.\nlint" } }]);
  expect(useToasts.getState().items.at(-1)).toMatchObject({ kind: "success", title: "실패한 Hook의 출력을 세션에 보냈습니다" });
});

it("does the same for a check of the app, with the session that the user chooses, and loses nothing when it does not get there", async () => {
  const other = { ...session, key: "fixture~ses_2", native: "ses_2", title: "나중 대화", updated: 200 };
  let refused = true;
  onClose.mockClear();
  useAppStore.setState(sessionState([session, other]));
  answers = ({ url }) => {
    if (url.endsWith("/failure")) return { text: "작업 경로에서 돌린 검사가 실패했습니다.\nFAIL", log: true };
    if (url.endsWith("/queue")) return refused ? new Response("저장하지 못했습니다.", { status: 503 }) : {};
  };
  await show({ run: { id: "r1", name: "단위 시험" } });
  const box = await vi.waitFor(() => get<HTMLTextAreaElement>("textarea"));
  expect(calls.map(({ url }) => url)).toContain("/api/command-runs/r1/failure");
  expect(get("[role=dialog]").textContent).toContain("단위 시험");
  expect(document.body.textContent).toContain("아직 보내지 않았습니다. 출력은 검사가 남긴 글입니다.");
  const choice = get<HTMLSelectElement>("select");
  expect(choice.value).toBe(other.key);
  await act(async () => {
    choice.value = session.key;
    choice.dispatchEvent(new Event("change", { bubbles: true }));
  });
  await input(box, "이 검사만 고쳐 주세요.");
  await click("보내기");
  expect(get("[role=alert]").textContent).toBe("저장하지 못했습니다.");
  expect(onClose).not.toHaveBeenCalled();
  expect(get<HTMLTextAreaElement>("textarea").value).toBe("이 검사만 고쳐 주세요.");
  refused = false;
  await click("보내기");
  const sent = writes();
  expect(sent.map(({ url }) => url)).toEqual([queueOf(session.key), queueOf(session.key)]);
  // The Daemon takes it once, also if the first one did get there.
  expect(sent[1].body.id).toBe(sent[0].body.id);
  expect(onClose).toHaveBeenCalledOnce();
});
