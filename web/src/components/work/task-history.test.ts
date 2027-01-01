import { expect, it } from "vitest";
import type { TaskEntry } from "../../lib/work";
import { entryWords, foldEdits } from "./task-history";

const says = (e: Partial<TaskEntry>) => {
  const { lead, rest } = entryWords({ id: 1, at: 1, actor: "user", kind: "created", ...e });
  return lead + rest;
};

it("says every entry in one plain sentence, with the particles of the words in it", () => {
  expect(says({})).toBe("내가 작업을 만들었습니다");
  expect(says({ actor: "agent", kind: "proposed" })).toBe("에이전트가 작업을 제안했습니다");
  expect(says({ kind: "accepted", from: "proposed", to: "todo" })).toBe("내가 제안을 받아들였습니다");
  expect(says({ kind: "accepted", from: "proposed", to: "held" })).toBe("내가 제안을 받아들여 보류로 바꿨습니다");
  expect(says({ actor: "agent", kind: "status", from: "doing", to: "review" })).toBe("에이전트가 상태를 진행 중에서 확인 필요로 바꿨습니다");
  expect(says({ actor: "app", kind: "status", from: "todo", to: "doing" })).toBe("ez-code가 상태를 할 일에서 진행 중으로 바꿨습니다");
  expect(says({ kind: "status", from: "held", to: "todo" })).toBe("내가 상태를 보류에서 할 일로 바꿨습니다");
  expect(says({ kind: "edited", text: "title,priority" })).toBe("내가 제목, 우선순위를 바꿨습니다");
  expect(says({ kind: "edited", text: "criteria" })).toBe("내가 완료 조건을 바꿨습니다");
  expect(says({ actor: "agent", kind: "criterion", from: "빌드된다", to: "met", text: "CI 통과" })).toBe("에이전트가 ‘빌드된다’ 조건을 충족으로 표시했습니다: CI 통과");
  expect(says({ kind: "criterion", from: "빌드된다", to: "open" })).toBe("내가 ‘빌드된다’ 조건을 미충족으로 표시했습니다");
  expect(says({ kind: "linked", to: "note", text: "코드 규칙" })).toBe("내가 ‘코드 규칙’ 메모를 연결했습니다");
  expect(says({ kind: "linked", to: "pr", text: "o/r#3" })).toBe("내가 ‘o/r#3’ PR을 연결했습니다");
  expect(says({ kind: "unlinked", to: "pr", text: "o/r#3" })).toBe("내가 ‘o/r#3’ PR 연결을 끊었습니다");
  expect(says({ kind: "assigned", text: "토큰" })).toBe("내가 ‘토큰’ 세션에 맡겼습니다");
  expect(says({ actor: "app", kind: "assigned", text: "토큰" })).toBe("예약이 ‘토큰’ 세션에 맡겼습니다");
  expect(says({ actor: "app", kind: "run", label: "토큰", to: "failed", text: "사용량 초과" })).toBe("‘토큰’ 세션의 실행이 실패했습니다: 사용량 초과");
  expect(says({ actor: "app", kind: "run", to: "succeeded" })).toBe("맡은 세션의 실행이 끝났습니다");
  expect(says({ actor: "app", kind: "retry", to: "sent", from: "2", text: "시험, 린트" })).toBe("ez-code가 실패한 검사 ‘시험, 린트’ 결과를 맡은 세션에 돌려보냈습니다 (3번 중 2번째)");
  expect(says({ actor: "app", kind: "retry", to: "spent", from: "3", text: "시험" })).toBe("ez-code가 검사를 더 돌려보내지 않았습니다. 3번 고친 뒤에도 실패했습니다: 시험");
  expect(says({ actor: "app", kind: "retry", to: "paused", from: "1", text: "시험" })).toBe("ez-code가 예산 한도에 도달해 실패한 검사 ‘시험’ 결과를 돌려보내지 않았습니다");
});

it("tells edits of the same thing in a row once, with the last time", () => {
  const entry = (id: number, e: Partial<TaskEntry>): TaskEntry => ({ id, at: id, actor: "user", kind: "edited", ...e });
  const shown = foldEdits([entry(1, { text: "body" }), entry(2, { text: "body" }), entry(3, { text: "title" }), entry(4, { kind: "comment", text: "body" }), entry(5, { kind: "comment", text: "body" }), entry(6, { text: "body" })]);
  expect(shown.map(({ entry, times }) => [entry.id, times])).toEqual([[2, 2], [3, 1], [4, 1], [5, 1], [6, 1]]);
});
