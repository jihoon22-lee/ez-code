// The keys of the review. A Korean keyboard gives the letter it shows ("ㅓ"),
// so then the place of the key counts.

export type ReviewKey = "next-file" | "previous-file" | "next-comment" | "previous-comment" | "comment";

const KEYS: Readonly<Record<string, ReviewKey>> = { j: "next-file", k: "previous-file", n: "next-comment", p: "previous-comment", c: "comment" };

export interface PressedKey {
  key: string;
  code: string;
  ctrlKey: boolean;
  metaKey: boolean;
  altKey: boolean;
  target: EventTarget;
}

export function reviewKey(e: PressedKey): ReviewKey | undefined {
  if (e.ctrlKey || e.metaKey || e.altKey || (e.target as Element).closest("input, textarea, select, [role=dialog] [role=dialog]")) return undefined;
  const key = /^[a-z]$/i.test(e.key) ? e.key.toLowerCase() : /^Key[A-Z]$/.test(e.code) && /\p{Script=Hangul}/u.test(e.key) ? e.code[3].toLowerCase() : "";
  return KEYS[key];
}
