/** Lower case that keeps every place in the text where it was. */
function fold(text: string): string {
  let out = "";
  for (const char of text) {
    const low = char.toUpperCase().toLowerCase();
    out += low.length === char.length ? low : char;
  }
  return out;
}

export interface TextPart {
  text: string;
  marked: boolean;
}

/** A text cut where the words of a search stand in it, in any case, as the Daemon finds them. */
export function markWords(text: string, query: string): TextPart[] {
  const folded = fold(text);
  const marked = new Array<boolean>(text.length).fill(false);
  for (const word of fold(query).split(/\s+/)) {
    if (!word) continue;
    for (let at = folded.indexOf(word); at >= 0; at = folded.indexOf(word, at + 1)) marked.fill(true, at, at + word.length);
  }
  const parts: TextPart[] = [];
  for (let from = 0, to = 1; from < text.length; from = to, to += 1) {
    while (to < text.length && marked[to] === marked[from]) to += 1;
    parts.push({ text: text.slice(from, to), marked: marked[from] });
  }
  return parts;
}
