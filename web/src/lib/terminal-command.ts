// Text that is about to be typed into a terminal ("실행" on a code block).
// A shell reads every byte it is sent, so anything that hides or reshapes a
// command on screen is refused: C0 controls other than newline (an ESC
// sequence, a lone carriage return, a Tab that the shell completes instead of
// typing), DEL, C1 controls (xterm.js reads them as control codes), the Unicode
// line and paragraph separators, zero-width characters (including the word joiner and the soft hyphen), and the bidi controls
// that reorder what the user sees. CRLF line ends are not an attack, only a
// Windows habit, and become plain LF.
//
// Paths are never typed into a terminal at all: a new terminal is started in a
// folder by the Daemon instead (see openTerminalIn in the UI store).

// Built from code points so the invisible characters are spelled out in the source.
const hex = (n: number) => `\\u${n.toString(16).padStart(4, "0")}`;
const range = (a: number, b: number) => `${hex(a)}-${hex(b)}`;
const REFUSED = new RegExp(
  `[${range(0x00, 0x09)}${range(0x0b, 0x1f)}${hex(0x7f)}${range(0x80, 0x9f)}${hex(0xad)}${hex(0x061c)}${range(0x200b, 0x200f)}${hex(0x2028)}${hex(0x2029)}${range(0x202a, 0x202e)}${hex(0x2060)}${range(0x2066, 0x2069)}${hex(0xfeff)}]`,
  "u",
);

/** The command as it will be typed: CRLF line ends become LF. */
export function normalizeCommand(command: string): string {
  return command.replace(/\r\n/g, "\n");
}

/** Why the command must not be sent, or undefined when it may be. Call it on the normalised text. */
export function commandRefusal(command: string): string | undefined {
  return REFUSED.test(command)
    ? "명령에 눈에 보이지 않는 문자(탭, 제어 문자, 너비 없는 문자 또는 방향 문자)가 있습니다. 아무것도 실행하지 않았습니다. 코드를 복사해 터미널에 직접 붙여 넣으세요."
    : undefined;
}
