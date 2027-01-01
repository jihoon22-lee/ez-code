// @vitest-environment happy-dom
import { beforeEach, expect, it } from "vitest";
import { componentFixture, provider, session } from "../../../tests/component-fixture";
import diagnosticsSource from "../../lib/diagnostics-fixture/diagnostics.json?raw";
import { useUI } from "../../store/ui-store";
import { DiagnosticsView } from "./DiagnosticsView";

const sample = JSON.parse(diagnosticsSource);
const gone = { provider: "removed", session: "removed~ses_1" };
const { render, get, click } = componentFixture(({ url }) => {
  if (url !== "/api/diagnostics") return;
  return {
    ...sample,
    providers: [{ ...sample.providers[0], id: provider.id }],
    events: [
      { ...sample.events[1], provider: provider.id, session: session.key },
      { ...sample.events[1], ...gone },
    ],
  };
});
beforeEach(() => useUI.getState().openDiagnostics());
const section = (name: string) => get(`[aria-label="${name}"]`);
const ways = (name: string) => Array.from(section(name).querySelectorAll<HTMLElement>("li button, th button"));
const follow = (name: string, id: string) => click(ways(name).find((el) => el.textContent === id)!);

it("leads from a problem to its session and its Provider, as long as they are there", async () => {
  await render(<DiagnosticsView />);
  expect(ways("최근 문제").map((el) => el.textContent)).toEqual([provider.id, session.key]);
  for (const id of [gone.provider, gone.session]) expect(section("최근 문제").textContent).toContain(id);
  // The screen is made to be shared: no title.
  expect(document.body.textContent).not.toContain(session.title);
  await follow("최근 문제", session.key);
  expect(useUI.getState().mainView).toBe("session");
  expect(useUI.getState().layout.left.active).toBe(session.key);
});

it("leads to a Provider also from the list of them", async () => {
  await render(<DiagnosticsView />);
  await follow("Provider", provider.id);
  expect(useUI.getState()).toMatchObject({ mainView: "providers", providerShown: { id: provider.id } });
});
