// @vitest-environment happy-dom
import { act } from "react";
import { expect, it } from "vitest";
import { componentFixture, provider, session } from "../../tests/component-fixture";
import { sessionState } from "../../tests/session-state";
import type { AttentionItem, ProgressSummary, Session } from "../lib/types";
import { useAppStore } from "./app-store";
import { progressArrived, progressReplaced } from "./progress";
import { useGroupCounts, useLacksTodoTool, useReplyCount, useRequests } from "./session-lists";

const { get, render } = componentFixture();
const row = (name: string, more: Partial<Session> = {}): Session => ({ ...session, key: `fixture~${name}`, native: name, ...more });
const form = (since: number): ProgressSummary => ({ state: "reply", since, ask: { kind: "form", text: "어느 쪽?", since } });

function Counts() {
  const groups = useGroupCounts();
  const { forms, count } = useRequests();
  return <output data-reply={useReplyCount()} data-requests={count} data-forms={forms.join(" ")}>{JSON.stringify(groups)}</output>;
}

it("counts each session once, by the session the user knows, and leaves archived ones out", async () => {
  useAppStore.setState({
    ...sessionState([
      row("asks"), row("draws"), row("works"), row("agent", { parentNative: "works" }), row("fell"), row("old", { archived: true }),
    ]),
    attention: [{ id: "per_1", kind: "permission", session: "fixture~asks" } as AttentionItem],
  });
  await render(<Counts />);
  await act(async () => progressReplaced({
    "fixture~asks": { state: "reply", since: 5, ask: { kind: "permission", text: "make install", since: 5 } },
    "fixture~draws": form(6),
    "fixture~works": { state: "working", started: 1, signal: 9, phase: "agents" },
    "fixture~agent": { state: "working", started: 2, signal: 9, phase: "tool" },
    "fixture~fell": { state: "failed", ended: 8 },
    "fixture~old": form(1),
  }));
  expect(JSON.parse(get("output").textContent!)).toEqual({ reply: 2, failed: 1, working: 1, done: 0, waiting: 0 });
  // A permission has its card, a form is answered in its conversation; each is one thing to answer.
  expect(get("output").dataset).toMatchObject({ reply: "2", requests: "2", forms: "fixture~draws" });
});

it("knows that no plan will show only once the Daemon has said why", async () => {
  const Lacks = () => <output>{String(useLacksTodoTool(session.key))}</output>;
  const set = (todoTool: boolean, reason = "", protocol = "v2") => act(async () => useAppStore.setState({ providers: [
    { ...provider, protocol, capabilities: { ...provider.capabilities, todoTool, reasons: reason ? { todoTool: reason } : {} } },
  ] }));
  await render(<Lacks />);
  await set(false);
  expect(get("output").textContent).toBe("false");
  await set(false, "꺼져 있어 세션의 진행 단계가 보이지 않습니다.");
  expect(get("output").textContent).toBe("true");
  await set(true, "다시 시작하면 꺼집니다.");
  expect(get("output").textContent).toBe("false");
  await set(false, "다른 이유", "omp-acp");
  expect(get("output").textContent).toBe("false");
});

it("follows the kind of request even if the session stays at the same place in the reply group", async () => {
  useAppStore.setState({ ...sessionState([row("asks")]), attention: [] });
  const question: ProgressSummary = { state: "reply", since: 5, ask: { kind: "question", since: 5 } };
  await act(async () => progressReplaced({ "fixture~asks": question }));
  await render(<Counts />);
  expect(get("output").dataset.forms).toBe("");
  await act(async () => progressArrived("fixture~asks", form(5)));
  expect(get("output").dataset).toMatchObject({ reply: "1", requests: "1", forms: "fixture~asks" });
  await act(async () => progressReplaced({ "fixture~asks": question }));
  expect(get("output").dataset).toMatchObject({ reply: "0", requests: "0" });
  expect(get("output").dataset.forms).toBe("");
});
