import { beforeEach, describe, expect, it } from "vitest";
import type { AttentionField } from "../lib/types";
import {
  ATTENTION_DRAFT_LIMIT,
  attentionDraftKey,
  attentionDraftCount,
  clearAttentionDraft,
  initialValues,
  readAttentionDraft,
  reconcileValues,
  writeAttentionDraft,
} from "./attention-drafts";

const choice: AttentionField = {
  key: "pick",
  title: "고르기",
  type: "string",
  options: [{ label: "A", value: "a" }, { label: "B", value: "b" }],
};
const many: AttentionField = {
  key: "many",
  title: "여러 개",
  type: "multiselect",
  options: [{ label: "X", value: "x" }, { label: "Y", value: "y" }],
};
const note: AttentionField = { key: "note", title: "메모", type: "string" };

beforeEach(() => {
  for (let i = 0; i < ATTENTION_DRAFT_LIMIT * 2; i++) clearAttentionDraft(`k${i}`);
});

describe("attention drafts", () => {
  it("keys a draft by session, kind and request ID", () => {
    expect(attentionDraftKey({ session: "pv~s1", kind: "question", id: "q1" })).toBe("pv~s1|question|q1");
  });

  it("gives a card that mounts again the answers typed before it unmounted", () => {
    const key = "pv~s1|question|q1";
    expect(readAttentionDraft(key)).toBeNull();
    writeAttentionDraft(key, { values: { pick: "b", note: "hi" }, custom: { pick: "직접" } });
    expect(readAttentionDraft(key)).toEqual({ values: { pick: "b", note: "hi" }, custom: { pick: "직접" } });
  });

  it("forgets a draft once the reply went through", () => {
    const key = "pv~s1|question|q1";
    writeAttentionDraft(key, { values: { note: "x" }, custom: {} });
    clearAttentionDraft(key);
    expect(readAttentionDraft(key)).toBeNull();
  });

  it("bounds how many drafts it holds and drops the least recently written first", () => {
    for (let i = 0; i < ATTENTION_DRAFT_LIMIT + 3; i++) writeAttentionDraft(`k${i}`, { values: { note: "x" }, custom: {} });
    expect(attentionDraftCount()).toBe(ATTENTION_DRAFT_LIMIT);
    expect(readAttentionDraft("k0")).toBeNull();
    expect(readAttentionDraft(`k${ATTENTION_DRAFT_LIMIT + 2}`)).not.toBeNull();
  });
});

describe("reconcileValues", () => {
  it("starts from the defaults when nothing was saved", () => {
    expect(reconcileValues([choice, many, note], undefined)).toEqual(initialValues([choice, many, note]));
  });

  it("keeps saved free text and options that still exist", () => {
    const out = reconcileValues([choice, many, note], { pick: "b", many: ["y"], note: "계속 진행" });
    expect(out).toEqual({ pick: "b", many: ["y"], note: "계속 진행" });
  });

  it("drops a saved choice whose option is gone, but not the free text beside it", () => {
    const out = reconcileValues([choice, many, note], { pick: "gone", many: ["x", "gone"], note: "남김" });
    expect(out.pick).toBeUndefined();
    expect(out.many).toEqual(["x"]);
    expect(out.note).toBe("남김");
  });

  it("ignores saved values for fields that no longer exist", () => {
    expect(reconcileValues([note], { note: "a", old: "b" })).toEqual({ note: "a" });
  });
});
