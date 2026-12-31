import { expect, it } from "vitest";
import { GROUP_LABEL } from "./progress";

const SOURCES = Object.entries(import.meta.glob<string>("../**/*.{ts,tsx}", { query: "?raw", import: "default", eager: true })).filter(
  ([path]) => !/\.test\.tsx?$/.test(path),
);

// One thing has one name. These are the names it had before; a new text that
// uses one of them again makes the user ask whether it means something else.
const GONE: [word: RegExp, now: string][] = [
  [/(?<!진행 )작업 중(?!요)/, GROUP_LABEL.working],
  [/확인할 (완료|세션)/, GROUP_LABEL.done],
  [/전체 (프로젝트 )?개요/, "전체 프로젝트"],
  [/ez-code 작업 (완료|실패)/, "ez-code 실행 완료, ez-code 실행 실패"],
];

/** Texts that still have an old name, counted: the composer is rebuilt in a later step. */
const LEFT: Record<string, number> = { "components/Composer.tsx": 3 };

it("the screens use one name for one thing", () => {
  expect(SOURCES.length).toBeGreaterThan(200);
  const found: Record<string, string[]> = {};
  for (const [path, source] of SOURCES) {
    source.split("\n").forEach((line, index) => {
      for (const [word, now] of GONE) {
        if (word.test(line)) (found[path.replace("../", "")] ??= []).push(`${index + 1}: ${line.trim()} -> ${now}`);
      }
    });
  }
  const wrong = Object.entries(found).filter(([file, lines]) => lines.length !== LEFT[file]);
  expect(Object.fromEntries(wrong)).toEqual({});
  expect(Object.keys(found)).toEqual(Object.keys(LEFT));
});
