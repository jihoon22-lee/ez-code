import { describe, expect, it } from "vitest";
import { StreamText } from "./stream-text";

describe("offset-checked streamed text", () => {
  it("preserves UTF-8, ignores replay and resynchronizes gaps", () => {
    const s = new StreamText();
    s.reset({ id: "one", role: "assistant", text: "한🙂" });
    expect(s.append({ id: "one", offset: 0, delta: "한" })).toBeUndefined();
    expect(s.append({ id: "one", offset: 8, delta: "lost" })).toBe("gap");
    expect(s.append({ id: "two", offset: 7, delta: "other" })).toBe("gap");
    expect(s.append({ id: "one", offset: 7, delta: "!" })).toMatchObject({ text: "한🙂!" });
    expect(s.append({ id: "two", offset: 0, delta: "new" })).toMatchObject({ id: "two", text: "new" });
    expect(s.append({ id: "two", offset: 3, delta: "", truncated: true })).toMatchObject({ text: "new", truncated: true });
  });
});
