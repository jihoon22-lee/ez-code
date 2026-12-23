import { afterEach, expect, it } from "vitest";
import { daemonNow, daemonTimeIs } from "./daemon-clock";

afterEach(() => daemonTimeIs(0, 0));

it("tells the Daemon's time while this browser's clock is off by some minutes", () => {
  daemonTimeIs(1_000_000, 400_000);
  expect(daemonNow(401_500)).toBe(1_001_500);
  // The computer slept, and the Daemon's clock with it.
  daemonTimeIs(1_002_000, 900_000);
  expect(daemonNow(900_000)).toBe(1_002_000);
});
