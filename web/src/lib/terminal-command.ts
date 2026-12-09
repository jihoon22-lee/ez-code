// Text that is about to be typed into a terminal ("실행" on a code block).
// A shell reads every byte it is sent, so anything that hides or reshapes a
// command on screen is refused: C0 controls other than newline and tab (an
// ESC sequence, a lone carriage return), DEL, C1 controls (xterm.js reads them
// as control codes), the Unicode line and paragraph separators, and the bidi
// controls that reorder what the user sees.
//
// Paths are never typed into a terminal at all: a new terminal is started in a
// folder by the Daemon instead (see openTerminalIn in the UI store).

// Built from code points so the invisible characters are spelled out in the source.
const hex = (n: number) => `\\u${n.toString(16).padStart(4, "0")}`;
const range = (a: number, b: number) => `${hex(a)}-${hex(b)}`;
const REFUSED = new RegExp(
  `[${range(0x00, 0x08)}${range(0x0b, 0x1f)}${hex(0x7f)}${range(0x80, 0x9f)}${hex(0x2028)}${hex(0x2029)}${range(0x202a, 0x202e)}${range(0x2066, 0x2069)}]`,
  "u",
);

/** Why the command must not be sent, or undefined when it may be. */
export function commandRefusal(command: string): string | undefined {
  return REFUSED.test(command)
    ? "명령에 제어 문자나 보이지 않는 방향 문자가 있어 터미널에 보내지 않았습니다"
    : undefined;
}
