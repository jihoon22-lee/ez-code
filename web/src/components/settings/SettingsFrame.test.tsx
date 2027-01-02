// @vitest-environment happy-dom
import { act, useState } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture } from "../../../tests/component-fixture";
import { SettingsFrame } from "./SettingsFrame";

const device = vi.hoisted(() => ({ desktop: true }));
vi.mock("../../ui/use-is-desktop", () => ({ useIsDesktop: () => device.desktop }));

const { render, get, button, click } = componentFixture();
const text = () => document.body.textContent;
beforeEach(() => { device.desktop = true; });

type Id = "first" | "second";
/** As a screen of the settings keeps what is shown in the store. */
function Screen({ at = "" }: { at?: Id | "" }) {
  const [shown, show] = useState<Id | "">(at);
  // New on every render, as the screens make them.
  const parts = [
    { id: "first" as const, title: "첫째", about: "첫째에 든 것" },
    { id: "second" as const, title: "둘째", about: "둘째에 든 것", waits: "답해야 합니다" },
  ];
  return (
    <SettingsFrame name="test" title="시험 설정" holds="모두에 적용됩니다." parts={parts} shown={shown} onShow={(part) => show(part ?? "")}>
      {(part) => <p>{part}의 내용</p>}
    </SettingsFrame>
  );
}

it("shows the first part beside the names, and says which one shows and what waits", async () => {
  await render(<Screen />);
  expect(get("h1").textContent).toBe("시험 설정");
  expect(text()).toContain("모두에 적용됩니다.");
  expect(text()).toContain("first의 내용");
  expect(get("[aria-current=page]").textContent).toBe("첫째");
  const name = get('[data-part="second"]');
  expect(name.textContent).toBe("둘째답해야 합니다");
  name.focus();
  await click(name);
  expect(text()).toContain("second의 내용");
  expect(text()).not.toContain("first의 내용");
  expect(get("[aria-current=page]")).toBe(name);
  expect(document.activeElement).toBe(name);
});

it("names the parts with what is in them on a phone, and takes the focus along into one and back", async () => {
  device.desktop = false;
  await render(<Screen />);
  expect(get("h1").textContent).toBe("시험 설정");
  expect(text()).toContain("둘째에 든 것");
  expect(text()).not.toContain("의 내용");
  // The screen was just opened: what was pressed for it is gone.
  expect(document.activeElement).toBe(get("h1"));

  const name = get('[data-part="second"]');
  name.focus();
  await click(name);
  expect(get("h1").textContent).toBe("둘째");
  expect(text()).toContain("second의 내용");
  expect(text()).not.toContain("첫째");
  expect(document.activeElement).toBe(get("h1"));

  const back = button("시험 설정 목록");
  back.focus();
  await click(back);
  expect(get("h1").textContent).toBe("시험 설정");
  expect(document.activeElement).toBe(get('[data-part="second"]'));
});

it("leaves the focus alone while the same part is drawn again", async () => {
  await render(<Screen at="second" />);
  act(() => get("h1").blur());
  expect(document.activeElement).toBe(document.body);
  await render(<Screen at="second" />);
  expect(document.activeElement).toBe(document.body);
});
