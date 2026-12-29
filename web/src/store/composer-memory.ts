// Per-session composer state outside the draft text: attachments, references
// and the prompt a failed bubble restored. The composer remounts whenever its
// pane changes (move, merge, split, sub-agent chip), so this lives outside it,
// like drafts and pending bubbles do. Only a presence flag survives a reload.

import { draftPartsChanged, draftPartsEvicted, dropDraftParts, markedDrafts } from "./draft-references";
import { onStoreSwitch, storedSession, visibleKey } from "./session-storage";
import { keepsSessionState } from "./session-lifecycle";

export interface AttachedFile {
  id: string;
  name: string;
  mime: string;
  data: string; // base64
  previewUrl?: string;
}

/**
 * `workspace` marks a file of another Workspace, or a session's result
 * (`kind: "session"`, the session's key as value); `label` names it on the
 * chip. Both come only from the picker of `project-scope-v1`.
 */
export type ComposerReference = { kind: "file" | "agent" | "skill" | "session"; value: string; workspace?: string; label?: string; inline?: boolean };

/** A failed prompt put back into the composer, kept to resend under its own ID. */
export type RestoredPrompt = { key: string; draft: string; attachments: AttachedFile[]; references: ComposerReference[] };

export interface ComposerMemory {
  attachments: AttachedFile[];
  references: ComposerReference[];
  restored: RestoredPrompt | null;
}

/** Per session: the composer itself allows 8 attachments (10 MB each). */
export const MAX_REMEMBERED_ATTACHMENTS = 8;
export const MAX_REMEMBERED_REFERENCES = 64;
/** Sessions with remembered state; open ones are never evicted. */
export const MAX_REMEMBERED_SESSIONS = 16;

// Insertion order is recency: a write moves the session to the end.
const composerMemory = new Map<string, ComposerMemory>();
let isOpen: (key: string) => boolean = () => false;

/** Tells the memory which sessions are open in a pane (never evicted). */
export function setOpenSessionCheck(check: (key: string) => boolean) {
  isOpen = check;
}
const listeners = new Map<string, Set<() => void>>();
const EMPTY_MEMORY: ComposerMemory = { attachments: [], references: [], restored: null };

export function readMemory(key: string, scope?: string): ComposerMemory {
  return composerMemory.get(storedSession(key, scope)) ?? EMPTY_MEMORY;
}

/** Merges a change for one session; an entry with nothing left is dropped. */
export function writeMemory(key: string, patch: Partial<ComposerMemory>, scope?: string) {
  const owner = storedSession(key, scope);
  const next = { ...readMemory(key, scope), ...patch };
  if (next.attachments.length > MAX_REMEMBERED_ATTACHMENTS) next.attachments = next.attachments.slice(-MAX_REMEMBERED_ATTACHMENTS);
  if (next.references.length > MAX_REMEMBERED_REFERENCES) next.references = next.references.slice(-MAX_REMEMBERED_REFERENCES);
  composerMemory.delete(owner);
  if (next.attachments.length > 0 || next.references.length > 0 || next.restored) composerMemory.set(owner, next);
  if (patch.attachments || patch.references) {
    draftPartsChanged(key, Boolean(next.attachments.length || next.references.length), scope);
  }
  // A send that finishes after its composer unmounted writes here; the
  // composer mounted for the same session must see it.
  if (storedSession(key) === owner) notify(key);
  evict();
}

/** Drops a session's entry (the session was deleted). */
export function forgetComposerMemory(key: string) {
  dropDraftParts(key);
  if (composerMemory.delete(storedSession(key))) notify(key);
}

function notify(key: string) {
  for (const fn of listeners.get(key) ?? []) fn();
}

function evict() {
  if (composerMemory.size <= MAX_REMEMBERED_SESSIONS) return;
  for (const owner of composerMemory.keys()) {
    if (composerMemory.size <= MAX_REMEMBERED_SESSIONS) break;
    const key = visibleKey(owner);
    if (key && isOpen(key)) continue;
    composerMemory.delete(owner);
    draftPartsEvicted(owner);
    if (key) notify(key);
  }
}

// Like drafts, an unsent attachment belongs to the Native store in which it
// was picked. A delayed file read or refused POST can finish in another store.
keepsSessionState({
  name: "composer memory", partitioned: true, drop: forgetComposerMemory,
  sessions: () => [...markedDrafts(), ...[...composerMemory.keys()].map(visibleKey).filter((key) => key !== undefined)],
});
onStoreSwitch(() => {
  for (const key of listeners.keys()) notify(key);
});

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
