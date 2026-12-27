// Lightweight user typing activity hint so streaming updates yield a frame
// while the user is actively typing into the Composer.
const TYPING_WINDOW_MS = 140;

let typingAt = -1;
let typingWindow = TYPING_WINDOW_MS;

function nowMs(): number {
  return typeof performance !== "undefined" && typeof performance.now === "function"
    ? performance.now()
    : Date.now();
}

export function noteUserTyping(windowMs = TYPING_WINDOW_MS): void {
  typingAt = nowMs();
  typingWindow = windowMs;
}

export function isUserTyping(): boolean {
  if (typingAt < 0) return false;
  const elapsed = nowMs() - typingAt;
  if (elapsed < 0 || elapsed >= typingWindow) {
    typingAt = -1;
    return false;
  }
  return true;
}

export function resetUserTyping(): void {
  typingAt = -1;
}
