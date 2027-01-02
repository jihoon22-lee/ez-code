// @vitest-environment happy-dom
import { act } from "react";
import { flushSync } from "react-dom";
import { beforeEach, expect, it } from "vitest";
import { create } from "zustand";
import { componentFixture, session } from "../../../tests/component-fixture";
import type { AttentionItem } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { AttentionCard } from "../AttentionCard";

const permission = (id: string): AttentionItem => ({
  kind: "permission", id, version: "one", session: session.key, native: session.native, project: session.project,
  workspace: session.workspace, provider: session.provider, epoch: "ep", title: "bash", status: "pending", since: 0,
  resources: [`make ${id}`], decisions: ["once", "reject"], fields: [],
});
const question = (id: string): AttentionItem => ({ ...permission(id), kind: "form", title: "이름", decisions: ["answer", "reject"], fields: [{ key: "name", title: "이름", type: "string" }] });

const waiting = create<AttentionItem[]>(() => []);
const rest = (id: string) => waiting.setState(waiting.getState().filter((item) => item.id !== id), true);
const Cards = () => waiting().map((item) => <AttentionCard key={item.id} item={item} inline />);

let refuses = false;
const { get, render } = componentFixture(({ url }) => {
  // The browser takes the focus from a button that is disabled.
  (document.activeElement as HTMLElement).blur();
  if (refuses) return new Response("not now", { status: 409 });
  answered = decodeURIComponent(url.split("/").at(-1)!);
  return {};
});
let answered = "";
beforeEach(() => {
  refuses = false;
  useAppStore.setState({ refreshAttention: async () => { if (!refuses) rest(answered); } });
});

const card = (id: string) => get(`[data-approval-card="${id}"], [data-question-card="${id}"]`);
const answer = (id: string, name: string) => [...card(id).querySelectorAll("button")].find((b) => b.textContent === name)!;
const frame = () => act(async () => { await new Promise((done) => requestAnimationFrame(() => setTimeout(done))); });
async function press(id: string, name = "이번만 허용") {
  await act(async () => { answer(id, name).focus(); answer(id, name).click(); });
  await frame();
}

it("goes on to the card below, else to the one above, else to the reply", async () => {
  waiting.setState([permission("a"), permission("b"), question("c"), permission("d")], true);
  await render(<div data-conversation-history=""><article><p>답</p><Cards /></article><article id="later" /></div>);
  await press("b");
  expect(document.activeElement).toBe(card("c"));
  await press("d");
  expect(document.activeElement).toBe(card("c"));
  await press("c", "답변 보내기");
  expect(document.activeElement).toBe(card("a"));
  await press("a");
  const reply = get("article");
  expect(document.activeElement).toBe(reply);
  // The Tab key does not stop there, neither now nor later.
  expect(reply.tabIndex).toBe(-1);
  await act(async () => reply.blur());
  expect(reply.hasAttribute("tabindex")).toBe(false);
});

it("goes to the last reply from a card below it, and to the screen where there is no reply", async () => {
  waiting.setState([permission("a")], true);
  await render(<div data-conversation-history=""><article /><article id="last" /><div><Cards /></div></div>);
  await press("a");
  expect(document.activeElement).toBe(get("#last"));

  waiting.setState([permission("a")], true);
  await render(<div role="main"><section><Cards /></section></div>);
  await press("a");
  expect(document.activeElement).toBe(get("[role=main]"));
});

it("gives the button back its focus when the answer was not taken", async () => {
  refuses = true;
  waiting.setState([permission("a"), permission("b")], true);
  await render(<div role="main"><Cards /></div>);
  await press("a");
  expect(document.activeElement).toBe(answer("a", "이번만 허용"));
});

it("goes on as well when the request is answered elsewhere", async () => {
  waiting.setState([question("a"), permission("b")], true);
  await render(<div role="main"><Cards /></div>);
  await act(async () => { card("a").querySelector("input")!.focus(); });
  await act(async () => rest("a"));
  await frame();
  expect(document.activeElement).toBe(card("b"));
});

it("passes by a card that went with it, and stays away once the user is elsewhere", async () => {
  waiting.setState([question("a"), permission("b"), question("c")], true);
  await render(<div role="main"><input id="draft" /><Cards /></div>);
  await act(async () => { card("a").querySelector("input")!.focus(); });
  await act(async () => waiting.setState(waiting.getState().slice(2), true));
  await frame();
  expect(document.activeElement).toBe(card("c"));
  await act(async () => {
    flushSync(() => rest("c"));
    get("#draft").focus();
  });
  await frame();
  expect(document.activeElement).toBe(get("#draft"));
});

it("leaves the focus alone that is not in the card", async () => {
  waiting.setState([permission("a"), permission("b"), permission("c")], true);
  await render(<div role="main"><input id="draft" /><Cards /></div>);
  await act(async () => rest("a"));
  await frame();
  expect(document.activeElement).toBe(document.body);
  await act(async () => { get("#draft").focus(); rest("b"); });
  await frame();
  expect(document.activeElement).toBe(get("#draft"));
});
