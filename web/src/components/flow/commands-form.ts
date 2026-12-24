// The registered commands of a Project as they are typed, and back.
import type { ProjectCommand } from "../../lib/flow";
import { newRequestID } from "../../request-id";

export const MAX_CHECKS = 8;
const MINUTES = "10";

export interface CommandRow {
  /** Of the row on the screen; a new command has no ID yet. */
  key: string;
  id: string;
  name: string;
  script: string;
  minutes: string;
}

export interface CommandsForm {
  prepare: CommandRow;
  checks: CommandRow[];
}

export const newRow = (): CommandRow => ({ key: newRequestID(), id: "", name: "", script: "", minutes: MINUTES });

const rowOf = (c: ProjectCommand): CommandRow => ({ key: c.id, id: c.id, name: c.name, script: c.script, minutes: String(c.minutes) });

export function formOf(list: readonly ProjectCommand[]): CommandsForm {
  const prepare = list.find((c) => c.kind === "prepare");
  return {
    prepare: prepare ? rowOf(prepare) : { key: "prepare", id: "", name: "", script: "", minutes: MINUTES },
    checks: list.filter((c) => c.kind === "check").map(rowOf),
  };
}

/** Cleaned as the Daemon does it, so that what is saved can be known again. */
const commandOf = (kind: ProjectCommand["kind"], row: CommandRow): ProjectCommand => ({
  id: row.id,
  kind,
  name: row.name.trim().replace(/\s+/g, " "),
  script: row.script.trimEnd(),
  // What is no whole number is for the Daemon to refuse, in its words.
  minutes: /^\d+$/.test(row.minutes.trim()) ? Number(row.minutes) : 0,
});

/** What the form asks for: without a script there is no preparation, and a check nothing was typed for is none. */
export function commandsOf(form: CommandsForm): ProjectCommand[] {
  const prepare = commandOf("prepare", form.prepare);
  const checks = form.checks.map((row) => commandOf("check", row)).filter((c) => c.name || c.script);
  return [...(prepare.script ? [prepare] : []), ...checks];
}

/** Whether two lists run the same. A new command gets its ID, and a preparation its name, from the Daemon. */
export function sameCommands(a: readonly ProjectCommand[], b: readonly ProjectCommand[]): boolean {
  const told = (list: readonly ProjectCommand[]) => JSON.stringify(list.map((c) => [c.kind, c.kind === "check" && c.name, c.script, c.minutes]));
  return told(a) === told(b);
}

/** The list as one text, to compare two of them line by line. */
export function commandsText(list: readonly ProjectCommand[]): string {
  return list.map((c) => `${c.kind === "prepare" ? "준비 명령" : `검사 ‘${c.name}’`} (제한 시간 ${c.minutes}분)\n${c.script}`).join("\n\n");
}
