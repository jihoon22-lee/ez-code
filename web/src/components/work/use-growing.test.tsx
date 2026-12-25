// @vitest-environment happy-dom
import { act } from "react";
import { expect, it, vi } from "vitest";
import { componentFixture } from "../../../tests/component-fixture";
import { useGrowing } from "./use-growing";

const { get, render } = componentFixture();

function Rows({ total }: { total: number }) {
  const shown = useGrowing(total);
  return <div data-count>{Math.min(total, shown)}</div>;
}

const count = () => Number(get("[data-count]").textContent);

it("gives the first screen a frame and still draws the complete collection after changing projects", async () => {
  vi.useFakeTimers();
  await render(<Rows total={3} />);
  await act(async () => vi.advanceTimersByTime(50));
  expect(count()).toBe(3);
  // Growing from a finished, small Project must not mount every new row.
  await render(<Rows total={49} />);
  expect(count()).toBe(12);
  await act(async () => vi.advanceTimersByTime(1));
  expect(count()).toBe(12);
  for (const n of [24, 36, 48, 49]) {
    await act(async () => vi.advanceTimersByTime(32));
    expect(count()).toBe(n);
  }
});

it("drops work for a list that disappeared before it painted", async () => {
  vi.useFakeTimers();
  await render(<Rows total={2000} />);
  expect(count()).toBe(12);
  await render(<Rows total={4} />);
  await act(async () => vi.advanceTimersByTime(100));
  await render(<Rows total={2000} />);
  expect(count()).toBe(12);
  await render(null);
  await act(async () => vi.advanceTimersByTime(100));
  expect(document.querySelector("[data-count]")).toBeNull();
});
