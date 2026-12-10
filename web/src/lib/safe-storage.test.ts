import { describe, expect, it } from "vitest";
import { safeStorage, trySetItem } from "./safe-storage";

function memory() {
  const data = new Map<string, string>();
  return { getItem: (k: string) => data.get(k) ?? null, setItem: (k: string, v: string) => void data.set(k, v), removeItem: (k: string) => void data.delete(k) };
}

describe("safeStorage", () => {
  it("returns the window's storage when it works", () => {
    const local = memory();
    expect(safeStorage({ localStorage: local } as never)).toBe(local);
  });

  it("returns null without a window", () => {
    expect(safeStorage(undefined)).toBeNull();
  });

  it("returns null when reading the property throws (cookies blocked)", () => {
    const win = {
      get localStorage(): never {
        throw new DOMException("The operation is insecure.", "SecurityError");
      },
    };
    expect(safeStorage(win as never)).toBeNull();
  });

  it("returns null when storage exists but cannot be read", () => {
    const broken = {
      getItem: () => {
        throw new DOMException("denied", "SecurityError");
      },
      setItem: () => {},
    };
    expect(safeStorage({ localStorage: broken } as never)).toBeNull();
  });

  it("still returns a storage that only refuses writes (full quota): its stored values stay readable", () => {
    const full = {
      getItem: () => "kept",
      setItem: () => {
        throw new DOMException("quota", "QuotaExceededError");
      },
    };
    expect(safeStorage({ localStorage: full } as never)).toBe(full);
  });

  it("selects sessionStorage on request", () => {
    const session = memory();
    expect(safeStorage({ sessionStorage: session, localStorage: null } as never, "sessionStorage")).toBe(session);
  });
});

describe("trySetItem", () => {
  it("reports whether the write took", () => {
    const local = memory();
    expect(trySetItem(local, "a", "1")).toBe(true);
    expect(local.getItem("a")).toBe("1");
    expect(trySetItem(null, "a", "1")).toBe(false);
    expect(trySetItem({ ...local, setItem: () => { throw new Error("quota"); } }, "a", "1")).toBe(false);
  });
});
