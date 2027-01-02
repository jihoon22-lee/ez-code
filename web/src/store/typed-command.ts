// The command the user wrote at the start of a session's input, or picked there.
// The Daemon asks about a command of Claude Code unless the prompt says so
// (`native.typed`), because an agent can put one there as well: with a card whose
// button fills the input. Only what this page saw counts. After a reload, or for a
// draft from another device, the Daemon asks once more.
import { splitSlashCommand } from "../lib/slash-command";
import { storedSession } from "./session-storage";

const written = new Map<string, string>();

const commandOf = (text: string) => splitSlashCommand(text.trim())?.name ?? "";

/** The user changed the input from `before` to `after`. A command that already stood there stays whose it was. */
export function userWrote(session: string, before: string, after: string, scope?: string) {
  const name = commandOf(after);
  if (name === commandOf(before)) return;
  if (name) written.set(storedSession(session, scope), name);
  else written.delete(storedSession(session, scope));
}

/** A card that an agent drew put its text at the start of the input. */
export function cardWrote(session: string, scope?: string) {
  written.delete(storedSession(session, scope));
}

/** Whether the command at the start of `text`, which the input held, is the user's own. */
export function typedCommand(session: string, text: string, scope?: string) {
  const name = commandOf(text);
  return !!name && written.get(storedSession(session, scope)) === name;
}
