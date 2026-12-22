import { describe, expect, it } from "vitest";
import { createFormDrafts, formDraftKey, formValuesFor } from "./surface-form";

const fields = () => [
  { id: "name", label: "이름" },
  { id: "agree", label: "동의", type: "checkbox" },
  { id: "env", label: "환경", type: "select", options: ["dev", "prod"] },
  { id: "tone", label: "어조", type: "radio", options: ["짧게", "자세히"] },
];

describe("formValuesFor", () => {
  it("starts every field at its default", () => {
    expect(formValuesFor(fields(), {})).toEqual({ name: "", agree: "false", env: "dev", tone: "짧게" });
  });

  it("keeps what was typed when the surfaces are fetched again", () => {
    const entered = { name: "홍길동", agree: "true", env: "prod" };
    // A refetch hands over a new document object with the same fields.
    expect(formValuesFor(fields(), entered)).toEqual({ name: "홍길동", agree: "true", env: "prod", tone: "짧게" });
    expect(formValuesFor(fields(), entered)).toEqual(formValuesFor(fields(), entered));
  });

  it("gives a field that appears later its default without touching the others", () => {
    const next = [...fields(), { id: "note", label: "메모" }, { id: "size", label: "크기", type: "select", options: ["S", "M"] }];
    expect(formValuesFor(next, { name: "홍길동" })).toEqual({ name: "홍길동", agree: "false", env: "dev", tone: "짧게", note: "", size: "S" });
  });

  it("drops a removed field and a choice that is no longer offered", () => {
    const next = [{ id: "env", label: "환경", type: "select", options: ["staging", "prod"] }];
    expect(formValuesFor(next, { name: "홍길동", env: "dev" })).toEqual({ env: "staging" });
    expect(formValuesFor(next, { env: "prod" })).toEqual({ env: "prod" });
  });

  it("reads a checkbox as true or false only", () => {
    expect(formValuesFor([{ id: "agree", label: "동의", type: "checkbox" }], { agree: "yes" })).toEqual({ agree: "false" });
  });

  it("keeps comma-joined multiselect values when every chosen option exists", () => {
    const ms = [{ id: "channels", label: "채널", type: "multiselect", options: ["Email", "Push", "SMS"] }];
    expect(formValuesFor(ms, { channels: "Email, Push" })).toEqual({ channels: "Email, Push" });
    expect(formValuesFor(ms, { channels: "" })).toEqual({ channels: "" });
    expect(formValuesFor(ms, { channels: "Email, Removed" })).toEqual({ channels: "" });
  });
});

describe("form drafts", () => {
  it("keys a draft by session, surface and version", () => {
    expect(formDraftKey({ session: "s1", id: "f1", version: "v1" })).not.toBe(formDraftKey({ session: "s1", id: "f1", version: "v2" }));
    expect(formDraftKey({ session: "s1", id: "f1", version: "v1" })).not.toBe(formDraftKey({ session: "s2", id: "f1", version: "v1" }));
    expect(formDraftKey({ session: "s1", id: "f1" })).toBe(formDraftKey({ session: "s1", id: "f1", version: undefined }));
  });

  it("remembers what was typed across a remount and forgets it once sent", () => {
    const drafts = createFormDrafts(8);
    drafts.set("a", { name: "홍길동" });
    expect(drafts.get("a")).toEqual({ name: "홍길동" });
    drafts.delete("a");
    expect(drafts.get("a")).toBeUndefined();
  });

  it("is bounded: the draft untouched the longest goes first", () => {
    const drafts = createFormDrafts(2);
    drafts.set("a", { v: "1" });
    drafts.set("b", { v: "2" });
    drafts.set("a", { v: "3" });
    drafts.set("c", { v: "4" });
    expect(drafts.get("b")).toBeUndefined();
    expect(drafts.get("a")).toEqual({ v: "3" });
    expect(drafts.get("c")).toEqual({ v: "4" });
  });
});
