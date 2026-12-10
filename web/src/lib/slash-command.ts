/**
 * Splits "/name argument…" once, after the name. The argument is kept as
 * typed: only the separator goes, which is the spaces after the name or, when
 * the argument starts on the next line, those and that one line break (so an
 * indented first line keeps its indentation). Returns null without a leading "/".
 */
export function splitSlashCommand(text: string): { name: string; args: string } | null {
  if (!text.startsWith("/")) return null;
  const match = /^\/(\S*)(?:[^\S\r\n]*(?:\r?\n|\r)|\s+)?([\s\S]*)$/.exec(text);
  if (!match) return null;
  return { name: match[1], args: match[2] };
}
