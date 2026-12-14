import { afterEach, describe, expect, it, vi } from "vitest";
import { newRequestID, resendRequestID, sha256Hex } from "./request-id";

afterEach(() => vi.unstubAllGlobals());

/** The platform's SHA-256, where the test runs it has one. */
async function reference(text: string): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(text));
  return Array.from(new Uint8Array(digest), (b) => b.toString(16).padStart(2, "0")).join("");
}

describe("sha256Hex", () => {
  it("matches the standard's test vectors and the platform's digest", async () => {
    expect(sha256Hex("")).toBe("e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855");
    expect(sha256Hex("abc")).toBe("ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad");
    expect(sha256Hex("abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq")).toBe(
      "248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1",
    );
    // Every length around the block and padding boundaries, and text that is not ASCII.
    for (let n = 0; n < 200; n++) {
      const text = "가a".repeat(n).slice(0, n);
      expect(sha256Hex(text), `length ${n}`).toBe(await reference(text));
    }
  });
});

describe("resendRequestID", () => {
  it("is the same for the same request, a request ID itself, and new", async () => {
    const previous = newRequestID();
    const next = resendRequestID(previous);
    expect(next).toMatch(/^[0-9a-f]{32}$/);
    expect(resendRequestID(previous)).toBe(next);
    expect(next).not.toBe(previous);
    expect(resendRequestID(next)).not.toBe(next);
    expect(resendRequestID(newRequestID())).not.toBe(next);
    expect(next).toBe((await reference(`ez-code/resend\u0000${previous}`)).slice(0, 32));
  });

  it("works where crypto.subtle is missing (a page served over plain HTTP)", () => {
    vi.stubGlobal("crypto", { getRandomValues: crypto.getRandomValues.bind(crypto) });
    expect(resendRequestID("00000000000000000000000000000001")).toMatch(/^[0-9a-f]{32}$/);
  });
});
