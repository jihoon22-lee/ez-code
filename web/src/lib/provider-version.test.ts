import { describe, expect, it } from "vitest";
import type { Provider } from "./types";
import { isOpenCode263Provider } from "./provider-version";
import { baseProvider } from "./wire-fixtures";

function makeProvider(overrides: Partial<Provider> = {}): Provider {
  return {
    ...baseProvider,
    id: "oc",
    name: "OpenCode",
    protocol: "v2",
    version: "2.6.3",
    lifecycle: "running",
    epoch: "ep-1",
    health: { process: true, api: true, stream: false },
    models: [],
    agents: [],
    ...overrides,
  };
}

describe("isOpenCode263Provider", () => {
  it("detects OpenCode v2 >= 2.6.3 directly and via distribution.applied", () => {
    expect(isOpenCode263Provider(makeProvider({ version: "2.6.3" }))).toBe(true);
    expect(isOpenCode263Provider(makeProvider({ version: "2.6.7" }))).toBe(true);
    expect(isOpenCode263Provider(makeProvider({ version: "2.7.0" }))).toBe(true);
    expect(isOpenCode263Provider(makeProvider({ version: "3.0.0" }))).toBe(true);
    expect(
      isOpenCode263Provider(
        makeProvider({
          version: "2.4.3",
          distribution: {
            verified: false,
            pinned: false,
            pins: ["2.2.5", "2.4.3", "2.5.1", "2.6.3", "2.6.7"],
            treatAs: "2.6.3",
            applied: "2.6.3",
          },
        }),
      ),
    ).toBe(true);
  });

  it("rejects older OpenCode pins and non-v2 protocols", () => {
    expect(isOpenCode263Provider(makeProvider({ version: "2.5.1" }))).toBe(false);
    expect(isOpenCode263Provider(makeProvider({ version: "2.4.3" }))).toBe(false);
    expect(isOpenCode263Provider(makeProvider({ protocol: "omp-acp", version: "19.8.0" }))).toBe(false);
    expect(isOpenCode263Provider(makeProvider({ protocol: "pi-rpc", version: "1.10.0" }))).toBe(false);
    expect(isOpenCode263Provider(undefined)).toBe(false);
  });
});
