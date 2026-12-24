// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it } from "vitest";
import { componentFixture, session } from "../../tests/component-fixture";
import type { ProgressSummary } from "../lib/types";
import type { SessionResume } from "../lib/wire.gen";
import { whenText } from "../lib/progress";
import { useAppStore } from "../store/app-store";
import { progressArrived, useProgress } from "../store/progress";
import { useToasts } from "../store/toast-store";
import { SessionBar } from "./SessionBar";

const path = `/api/sessions/${encodeURIComponent(session.key)}/resume`;
let limit: number;
let resume: SessionResume;
let refuse = false;

const { render, get, button, click, writes } = componentFixture(({ url, method, body }) => {
  if (url === "/api/work") return { projects: [] };
  if (refuse) return Response.json({ message: "예약은 50개까지 만들 수 있습니다." }, { status: 409 });
  if (url === path && method === "PUT") resume = { ...resume, auto: Boolean(body.auto) };
  if (url === path && method === "POST") plan();
  if (url === "/api/schedules/s1") {
    resume = { auto: resume.auto, limit };
    arrived({ state: "failed", outcome: "failed", limit });
    return new Response(null, { status: 204 });
  }
  if (url === path) return resume;
});

function arrived(summary: ProgressSummary) {
  progressArrived(session.key, summary);
}
function plan() {
  resume = { ...resume, schedule: "s1", at: limit + 60_000 };
  arrived({ state: "waiting", outcome: "failed", limit, wait: { kind: "limit", until: limit + 60_000 } });
}
const Bar = () => {
  useProgress(session.key);
  return <SessionBar session={session} open={false} onOpenChange={() => {}} onReview={() => {}} />;
};
const line = () => get("[data-session-limit]");

beforeEach(() => {
  refuse = false;
  limit = Date.now() + 3_600_000;
  resume = { auto: false, limit };
  useAppStore.setState({ authState: "authenticated" });
});

it("offers to go on when the limit is over, and to take that back", async () => {
  await render(<Bar />);
  await act(async () => arrived({ state: "failed", ended: Date.now(), outcome: "failed", limit }));
  expect(line().textContent).toContain(`사용 한도가 ${whenText(limit)}에 풀립니다.`);
  await click("풀리면 이어가기");
  expect(writes()).toMatchObject([{ method: "POST", url: path }]);
  expect(line().textContent).toContain(`${whenText(limit + 60_000)}에 이어서 하라는 메시지를 보냅니다.`);
  await click(button("취소", line()));
  expect(writes().at(-1)).toMatchObject({ method: "DELETE", url: "/api/schedules/s1" });
  expect(line().textContent).toContain("풀리면 이어가기");
});

it("stays for a session at rest whose failure was seen, and says when the limit is over", async () => {
  await render(<Bar />);
  await act(async () => arrived({ state: "idle", outcome: "failed", limit: Date.now() - 1000 }));
  expect(line().textContent).toContain("사용 한도가 풀렸습니다.");
  expect(button("이어가기", line()).disabled).toBe(false);
  await act(async () => arrived({ state: "idle" }));
  expect(document.querySelector("[data-session-limit]")).toBeNull();
});

it("keeps the choice for every time, and shows what was refused", async () => {
  await render(<Bar />);
  await act(async () => arrived({ state: "failed", ended: Date.now(), outcome: "failed", limit }));
  const box = () => get<HTMLInputElement>("[data-session-limit] input");
  expect(box().checked).toBe(false);
  await click(box());
  expect(writes()).toMatchObject([{ method: "PUT", url: path, body: { auto: true } }]);
  expect(box().checked).toBe(true);
  refuse = true;
  await click("풀리면 이어가기");
  expect(useToasts.getState().items[0]).toMatchObject({ title: "이어가기를 예약하지 못했습니다", detail: "예약은 50개까지 만들 수 있습니다." });
});
