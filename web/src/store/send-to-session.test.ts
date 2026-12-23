// @vitest-environment happy-dom
import { expect, it } from "vitest";
import { componentFixture, session, type Call } from "../../tests/component-fixture";
import { createSender } from "./send-to-session";
import { useProgressStore } from "./progress";
import { useToasts } from "./toast-store";
import { getFocusedSessionKey, useUI } from "./ui-store";

let answer: (call: Call) => unknown = () => ({});
const { writes } = componentFixture((call) => answer(call));
const ids = () => writes().map((c) => c.body.id);

it("puts the message in the queue of the session and leads there", async () => {
  answer = () => new Response(null, { status: 204 });
  useProgressStore.setState({ summaries: { [session.key]: { state: "working", phase: "model" } } });
  await createSender()(session.key, "고쳐 주세요", "보냈습니다");
  expect(writes()).toMatchObject([{ url: "/api/sessions/fixture~ses_1/queue", body: { action: "add", text: "고쳐 주세요", project: "p", workspace: "w", epoch: "ep", generation: "gen" } }]);
  const [{ title, detail, action }] = useToasts.getState().items;
  expect([title, detail]).toEqual(["보냈습니다", "지금 하는 일이 끝나면 이어서 전합니다."]);
  action!.run();
  expect(getFocusedSessionKey(useUI.getState())).toBe(session.key);
});

it("sends the same message under the same ID until it was taken, and another one under its own", async () => {
  const send = createSender();
  answer = () => Promise.reject(new TypeError("Failed to fetch"));
  await expect(send(session.key, "하나", "")).rejects.toMatchObject({ status: 0 });
  await expect(send(session.key, "하나", "")).rejects.toThrow();
  await expect(send(session.key, "둘", "")).rejects.toThrow();
  answer = () => new Response(null, { status: 204 });
  await send(session.key, "둘", "");
  // Once more on purpose is another message.
  await send(session.key, "둘", "");
  const [a, b, c, d, e] = ids();
  expect(b).toBe(a);
  expect(c).not.toBe(a);
  expect(d).toBe(c);
  expect(e).not.toBe(c);
});

it("refuses a session the page does not know, and passes on the Daemon's refusal", async () => {
  await expect(createSender()("fixture~gone", "글", "")).rejects.toThrow("세션이 목록에 없습니다");
  answer = () => Response.json({ message: "대기열 한도에 도달했습니다." }, { status: 409 });
  await expect(createSender()(session.key, "글", "")).rejects.toThrow("대기열 한도에 도달했습니다.");
  expect(useToasts.getState().items).toHaveLength(0);
});
