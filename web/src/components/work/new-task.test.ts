import { describe, expect, it } from "vitest";
import { breakLine, dropLine, pasteLines } from "./criteria-lines";
import { draftOf, keptForm, newTaskKey, openedForm } from "./new-task-form";

describe("criteria as lines", () => {
  it("breaks a line at the cursor and joins nothing when an empty one goes", () => {
    expect(breakLine(["하나둘", "셋"], 0, 2)).toEqual({ lines: ["하나", "둘", "셋"], line: 1, at: 0 });
    expect(dropLine(["하나", "", "셋"], 1)).toEqual({ lines: ["하나", "셋"], line: 0, at: 2 });
    expect(dropLine([""], 0)).toEqual({ lines: [], line: 0, at: 0 });
  });

  it("makes a criterion of each pasted line, without the marks of a list", () => {
    expect(pasteLines(["앞뒤", "끝"], 0, 1, 1, "- [ ] 하나\n\n* 둘\r\n3. 셋\n")).toEqual({ lines: ["앞하나", "둘", "셋뒤", "끝"], line: 2, at: 1 });
  });

  it("leaves a single line to the field, and keeps text that only looks like a mark", () => {
    expect(pasteLines(["a"], 0, 1, 1, "한 줄\n")).toBeNull();
    expect(pasteLines([""], 0, 0, 0, "-1을 돌려준다\n3.5초 안에 끝난다")?.lines).toEqual(["-1을 돌려준다", "3.5초 안에 끝난다"]);
  });
});

describe("the text of a new task", () => {
  const typed = { ...openedForm(), title: "토큰 정리", criteria: ["하나", ""], priority: 1 as const, due: "2026-12-30" };

  it("comes back as it was typed", () => {
    expect(openedForm({}, keptForm(typed)!)).toEqual(typed);
  });

  it("is kept only when there is text", () => {
    expect(keptForm({ ...typed, title: " ", criteria: [""] })).toBeNull();
  });

  it("gives way to the day the dialog is opened for, and to nothing else", () => {
    expect(openedForm({ due: "2027-01-04" }, keptForm(typed)!)).toEqual({ ...typed, due: "2027-01-04" });
    expect(newTaskKey({ due: "2027-01-04" })).toBe(newTaskKey());
  });

  it("is apart from a task that begins with a text of its own", () => {
    expect(newTaskKey({ title: "메시지에서" })).not.toBe(newTaskKey());
    expect(newTaskKey({ title: "메시지에서" })).not.toBe(newTaskKey({ title: "다른 메시지" }));
  });

  it("is sent without empty criteria and with the links it was opened with", () => {
    const links = [{ kind: "session" as const, target: "s" }];
    expect(draftOf(typed, { links, title: "처음" })).toEqual({ title: "토큰 정리", body: "", criteria: ["하나"], priority: 1, starts: "", due: "2026-12-30", links });
  });
});
