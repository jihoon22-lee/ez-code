import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { daemonTimeIs } from "../lib/daemon-clock";
import { onTick, tickTime } from "./elapsed";

beforeEach(() => vi.useFakeTimers({ now: 10_000 }));
afterEach(() => {
  daemonTimeIs(0, 0);
  vi.useRealTimers();
});

it("serves every running time with one timer that stops with the last of them", () => {
  const first = vi.fn();
  const second = vi.fn();
  const stopFirst = onTick(first);
  const stopSecond = onTick(second);
  expect(vi.getTimerCount()).toBe(1);
  vi.advanceTimersByTime(1000);
  expect(first).toHaveBeenCalledTimes(1);
  expect(second).toHaveBeenCalledTimes(1);
  stopFirst();
  vi.advanceTimersByTime(1000);
  expect(first).toHaveBeenCalledTimes(1);
  expect(second).toHaveBeenCalledTimes(2);
  stopSecond();
  expect(vi.getTimerCount()).toBe(0);
});

it("stands still between ticks and follows the Daemon's clock", () => {
  daemonTimeIs(500_000, 10_000);
  expect(tickTime()).toBe(500_000);
  const stop = onTick(() => {});
  vi.advanceTimersByTime(700);
  expect(tickTime()).toBe(500_000);
  vi.advanceTimersByTime(300);
  expect(tickTime()).toBe(501_000);
  stop();
});
