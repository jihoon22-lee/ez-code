import { expect, it } from "vitest";
import { cardWrote, typedCommand, userWrote } from "./typed-command";

/** Types `text` after `before`, one key at a time, and returns the whole. */
function keys(session: string, before: string, text: string, scope?: string) {
  let now = before;
  for (const key of text) {
    userWrote(session, now, now + key, scope);
    now += key;
  }
  return now;
}

it("knows the command the user wrote, whatever they write after it", () => {
  const draft = keys("one", "", "/deploy to prod");
  expect(typedCommand("one", draft)).toBe(true);
  expect(typedCommand("one", "/deploy to staging")).toBe(true);
  expect(typedCommand("one", "/deployed")).toBe(false);
  expect(typedCommand("one", "deploy")).toBe(false);
  expect(typedCommand("two", draft)).toBe(false);
  // Its name was written over.
  userWrote("one", draft, "/check to prod");
  expect(typedCommand("one", draft)).toBe(false);
  expect(typedCommand("one", "/check to prod")).toBe(true);
  // Something stands before it now: this is a text.
  userWrote("one", "/check to prod", "Please /check to prod");
  expect(typedCommand("one", "/check to prod")).toBe(false);
});

it("does not take a command that a card put there for the user's own", () => {
  keys("one", "", "/deploy to staging"); // and sent
  cardWrote("one");
  expect(typedCommand("one", "/deploy to prod")).toBe(false);
  // Nor one they only wrote on, until they write its name themselves.
  expect(typedCommand("one", keys("one", "/deploy to prod", " now"))).toBe(false);
  userWrote("one", "/deploy to prod now", "");
  expect(typedCommand("one", keys("one", "", "/deploy to prod"))).toBe(true);
});

it("keeps the sessions of two stores apart", () => {
  const scope = "a".repeat(64);
  keys("one~s", "", "/deploy", scope);
  expect(typedCommand("one~s", "/deploy", scope)).toBe(true);
  expect(typedCommand("one~s", "/deploy", "b".repeat(64))).toBe(false);
});
