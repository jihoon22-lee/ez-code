// @vitest-environment happy-dom
import { act, useState } from "react";
import { expect, it } from "vitest";
import { componentFixture, provider, session } from "../../../tests/component-fixture";
import { sessionState } from "../../../tests/session-state";
import { useAppStore } from "../../store/app-store";
import type { ListedTask } from "../../store/work";
import { SessionChoice, sessionsOf } from "./SessionChoice";

const { render, get } = componentFixture(() => ({ projects: [] }));
const other = { ...session, key: "fixture~ses_2", native: "ses_2", title: "나중 대화", updated: 200 };
const elsewhere = { ...session, key: "fixture~ses_3", native: "ses_3", workspace: "w2", updated: 300 };
const task = { id: "t1", number: 7, title: "만료 처리", project: "p", status: "doing", links: [{ kind: "session", target: session.key, role: "assigned", created: 5 }] } as unknown as ListedTask;

function Held({ from }: { from: string }) {
  const [value, setValue] = useState(from);
  return (
    <>
      <output>{value}</output>
      <SessionChoice workspace="w" value={value} onChange={setValue} />
    </>
  );
}

it("lists the sessions of the Workspace, the one with the open task first", () => {
  const all = [session, other, elsewhere, { ...other, key: "gone", archived: true }];
  const order = (bySession: Record<string, ListedTask[]>) => sessionsOf("w", all, bySession).map((s) => s.key);
  expect(order({})).toEqual([other.key, session.key]);
  expect(order({ [session.key]: [task] })).toEqual([session.key, other.key]);
  expect(order({ [session.key]: [{ ...task, status: "done" }] })).toEqual([other.key, session.key]);
});

it("tells its parent the first one when none, or one that is not there, was chosen", async () => {
  useAppStore.setState(sessionState([session, other]));
  await render(<Held from="fixture~gone" />);
  expect(get("output").textContent).toBe(other.key);
  expect(get<HTMLSelectElement>("select").value).toBe(other.key);
  await act(async () => useAppStore.setState(sessionState([session])));
  expect(get("output").textContent).toBe(session.key);
});

it("keeps the one it was given", async () => {
  useAppStore.setState(sessionState([session, other]));
  await render(<Held from={session.key} />);
  expect(get("output").textContent).toBe(session.key);
});

it("says that there is no session, and that a Provider does not run", async () => {
  useAppStore.setState(sessionState([]));
  await render(<Held from="" />);
  expect(document.body.textContent).toContain("이 작업 경로에 세션이 없습니다.");
  await act(async () => useAppStore.setState({ ...sessionState([session]), providers: [{ ...provider, lifecycle: "stopped" }] }));
  expect(document.body.textContent).toContain("Local Provider가 실행 중이 아니어서 지금은 보낼 수 없습니다.");
});
