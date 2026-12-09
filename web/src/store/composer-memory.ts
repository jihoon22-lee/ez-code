// Per-session composer state that is not a draft: attachments, references
// and the prompt a failed bubble restored. The composer remounts whenever its
// pane changes (move, merge, split, sub-agent chip), so this lives outside it,
// like drafts and pending bubbles do. It is not persisted across reloads.

export interface AttachedFile {
  id: string;
  name: string;
  mime: string;
  data: string; // base64
  previewUrl?: string;
}

export type ComposerReference = { kind: "file" | "agent" | "skill"; value: string };

/** A failed prompt put back into the composer, kept to resend under its own ID. */
export type RestoredPrompt = { key: string; draft: string; attachments: AttachedFile[]; references: ComposerReference[] };

export interface ComposerMemory {
  attachments: AttachedFile[];
  references: ComposerReference[];
  restored: RestoredPrompt | null;
}

const composerMemory = new Map<string, ComposerMemory>();
const listeners = new Map<string, Set<() => void>>();
const EMPTY_MEMORY: ComposerMemory = { attachments: [], references: [], restored: null };

export function readMemory(key: string): ComposerMemory {
  return composerMemory.get(key) ?? EMPTY_MEMORY;
}

/** Merges a change for one session; an entry with nothing left is dropped. */
export function writeMemory(key: string, patch: Partial<ComposerMemory>) {
  const next = { ...readMemory(key), ...patch };
  if (next.attachments.length === 0 && next.references.length === 0 && !next.restored) composerMemory.delete(key);
  else composerMemory.set(key, next);
  // A send that finishes after its composer unmounted writes here; the
  // composer mounted for the same session must see it.
  for (const fn of listeners.get(key) ?? []) fn();
}

export function subscribeMemory(key: string, fn: () => void): () => void {
  let set = listeners.get(key);
  if (!set) listeners.set(key, (set = new Set()));
  set.add(fn);
  return () => {
    set.delete(fn);
    if (set.size === 0) listeners.delete(key);
  };
}

export function rememberedSessionCount(): number {
  return composerMemory.size;
}
