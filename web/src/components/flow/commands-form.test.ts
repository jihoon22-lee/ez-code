import { expect, it } from "vitest";
import type { ProjectCommand } from "../../lib/flow";
import { commandsOf, commandsText, formOf, newRow, sameCommands } from "./commands-form";

const prepare: ProjectCommand = { id: "a", kind: "prepare", name: "준비", script: "make deps", minutes: 5 };
const check: ProjectCommand = { id: "b", kind: "check", name: "단위 시험", script: "go vet ./...\ngo test ./...", minutes: 10 };

it("gives back what it was made from", () => {
  expect(commandsOf(formOf([prepare, check]))).toEqual([prepare, check]);
  expect(commandsOf(formOf([]))).toEqual([]);
});

it("leaves out what nothing was typed for, and nothing that was begun", () => {
  const form = formOf([prepare, check]);
  form.prepare.script = " \n";
  form.checks.push(newRow(), { ...newRow(), name: "린트" }, { ...newRow(), script: "make lint", minutes: "1.5" });
  expect(commandsOf(form)).toEqual([
    check,
    { id: "", kind: "check", name: "린트", script: "", minutes: 10 },
    { id: "", kind: "check", name: "", script: "make lint", minutes: 0 },
  ]);
});

it("knows what was saved by what it runs, not by the IDs and the name the Daemon gave", () => {
  const typed = formOf([]);
  typed.prepare.script = "make deps\n";
  typed.prepare.minutes = "5";
  typed.checks.push({ ...newRow(), name: " 단위  시험 ", script: `${check.script}  \n` });
  expect(sameCommands(commandsOf(typed), [prepare, check])).toBe(true);
  expect(sameCommands([prepare, check], [prepare, { ...check, minutes: 11 }])).toBe(false);
  expect(sameCommands([prepare, check], [prepare, { ...check, name: "시험" }])).toBe(false);
});

it("writes the list as text to compare", () => {
  expect(commandsText([prepare, check])).toBe("준비 명령 (제한 시간 5분)\nmake deps\n\n검사 ‘단위 시험’ (제한 시간 10분)\ngo vet ./...\ngo test ./...");
});
