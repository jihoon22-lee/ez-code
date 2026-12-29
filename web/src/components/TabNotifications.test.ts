import { describe, expect, it } from "vitest";
import type { ProgressSummary } from "../lib/types";
import { newsOf } from "./TabNotifications";

const working: ProgressSummary = { state: "working", started: 1 };
const done = (ended: number): ProgressSummary => ({ state: "done", started: 1, ended, outcome: "succeeded" });
const unprepared = (since: number): ProgressSummary => ({ state: "failed", since, ended: 1, outcome: "cut", queued: 1, wait: { kind: "prepare", text: "준비" } });

describe("what a hidden tab notifies of", () => {
  it.each<[string, ProgressSummary | undefined, ProgressSummary, string]>([
    ["work that ends", working, done(5), "done"],
    ["an end without its outcome", working, { ...done(5), outcome: "unknown" }, ""],
    ["success confirms that end", { ...done(5), outcome: "unknown" }, done(5), "done"],
    ["failure confirms that end", { ...done(5), outcome: "unknown" }, { state: "failed", ended: 5, outcome: "failed" }, "failed"],
    ["work that fails", working, { state: "failed", ended: 5, outcome: "failed" }, "failed"],
    ["the end of the next work", done(5), done(9), "done"],
    // Nothing of the work failed: it could not begin.
    ["a preparation that failed", { state: "waiting", since: 5, wait: { kind: "prepare" } }, unprepared(9), "unprepared"],
    ["a preparation that failed again", unprepared(5), unprepared(9), "unprepared"],
    ["the same failed preparation told again", unprepared(9), { ...unprepared(9), queued: 2 }, ""],
    ["the same end told again", done(5), done(5), ""],
    ["an end that was there when the page met the session", undefined, done(5), ""],
    // All sessions of a Provider end at once when it goes down.
    ["work a Provider took down with it", working, { state: "failed", ended: 5, outcome: "cut" }, ""],
    ["work that begins or rests", done(5), working, ""],
    ["a form an agent drew", working, { state: "reply", ask: { kind: "form", text: "버전" } }, "form"],
    ["the same form told again", { state: "reply", ask: { kind: "form" } }, { state: "reply", ask: { kind: "form" } }, ""],
    // Requests are told one by one, from the list of requests.
    ["a permission request", working, { state: "reply", ask: { kind: "permission" } }, ""],
  ])("%s", (_, was, now, news) => {
    expect(newsOf(was, now)).toBe(news);
  });
});
