import type { ComposerReference } from "../store/composer-memory";

// Match literal paths (including spaces and regex metacharacters) without
// treating @api as a reference to @api-ui or @api/file.
export function containsReference(text: string, value: string) {
  const token = "@" + value;
  for (let at = text.indexOf(token); at >= 0; at = text.indexOf(token, at + 1)) {
    const end = at + token.length;
    if ((at === 0 || /\s/.test(text[at - 1])) && (end === text.length || /\s/.test(text[end]))) return true;
  }
  return false;
}

export function keepReferences(refs: ComposerReference[], text: string) {
  const next = refs.filter((ref) => !ref.inline || containsReference(text, ref.value));
  return refs.length === next.length ? refs : next;
}

export function queueWithReferences(refs: ComposerReference[], text: string) {
  const prefix = new Set<string>();
  for (const ref of refs) {
    if (!containsReference(text, ref.value)) prefix.add("@" + ref.value);
  }
  return [...prefix, text].join(" ").trim();
}
