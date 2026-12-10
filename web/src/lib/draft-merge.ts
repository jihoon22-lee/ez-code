// Putting a prompt back into the composer (retry, a starter suggestion, a
// prompt that could not be sent) must not cost what the user typed since.
// The prompt goes after the current text on its own line; a prompt that is
// already there, as whole lines, is not added a second time.

/** Whether `block` appears in `text` as whole lines, not inside a longer one. */
function containsBlock(text: string, block: string): boolean {
  for (let at = text.indexOf(block); at >= 0; at = text.indexOf(block, at + 1)) {
    const end = at + block.length;
    const startsLine = at === 0 || text[at - 1] === "\n";
    const endsLine = end === text.length || text[end] === "\n";
    if (startsLine && endsLine) return true;
  }
  return false;
}

/** The composer text after `restored` is put back into `current`. */
export function mergeDraft(current: string, restored: string): string {
  const prompt = restored.trim();
  if (!prompt) return current;
  if (!current.trim()) return restored;
  if (current.trim() === prompt || containsBlock(current, prompt)) return current;
  return current.endsWith("\n") ? current + restored : `${current}\n${restored}`;
}
