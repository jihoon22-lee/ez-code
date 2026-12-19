import { safeStorage, type StorageLike } from "../lib/safe-storage";
import type { Provider } from "../lib/types";

/** The provider part of a session key ("provider~native"); "" when there is none. */
export function providerOfSessionKey(key: string): string {
  const at = key.indexOf("~");
  return at < 0 ? "" : key.slice(0, at);
}

// A public key can be reused when a Provider switches its Native store.
// Translate only at the persistence boundary. Each tab keeps its own view
// until its state stream confirms a switch, so a late save from an older
// tab still writes to the store the user was editing there.
const scopes = new Map<string, string>();
type Change = (providers: ReadonlySet<string>) => void;
const before = new Set<Change>();
const after = new Set<Change>();

export function onStoreSwitch(change: Change, phase: "before" | "after" = "after") {
  const listeners = phase === "before" ? before : after;
  listeners.add(change);
  return () => listeners.delete(change);
}

export function selectSessionStores(providers: Pick<Provider, "id" | "storageScope">[]) {
  const changed = new Set(providers.filter((p) => (scopes.get(p.id) ?? "") !== (p.storageScope ?? "")).map((p) => p.id));
  if (!changed.size) return changed;
  for (const notify of before) notify(changed);
  for (const p of providers) {
    if (p.storageScope) scopes.set(p.id, p.storageScope);
    else scopes.delete(p.id);
  }
  for (const notify of after) notify(changed);
  return changed;
}

export function sessionScope(session: string) {
  return scopes.get(providerOfSessionKey(session)) ?? "";
}

export function storedSession(session: string, scope = sessionScope(session)) {
  return scope ? scope + "/" + session : session;
}

export function visibleKey(stored: string) {
  // '/' is not allowed in Provider IDs. A new-session draft can contain
  // paths and belongs to a Project, not to a Native conversation.
  const session = stored.replace(/^[a-f0-9]{64}\/(?=[^~]*~)/, "");
  return storedSession(session) === stored ? session : undefined;
}

export function visibleValues<T>(raw: Record<string, T>): Record<string, T> {
  const entries: [string, T][] = [];
  for (const [stored, value] of Object.entries(raw)) {
    const key = visibleKey(stored);
    if (key !== undefined) entries.push([key, value]);
  }
  return Object.fromEntries(entries);
}

export function mergeValues<T>(raw: Record<string, T>, next: Record<string, T>) {
  const kept = Object.entries(raw).filter(([key]) => visibleKey(key) === undefined);
  return Object.fromEntries([...kept, ...Object.entries(next).map(([key, v]) => [storedSession(key), v])]) as Record<string, T>;
}

/** A completion for a store which is no longer selected. Read the backing
 * object afresh and touch only the original entry, never the visible view. */
export function updateInactive<T>(name: string, owner: string, restore: (current?: T) => T): boolean {
  if (visibleKey(owner) !== undefined) return false;
  try {
    const storage = safeStorage();
    if (!storage) return false;
    const rows = JSON.parse(storage.getItem(name) ?? "{}");
    if (!rows || typeof rows !== "object" || Array.isArray(rows)) return false;
    rows[owner] = restore(rows[owner]);
    storage.setItem(name, JSON.stringify(rows));
    return true;
  } catch {
    return false;
  }
}

/** A JSON object keyed by session, including held prompts and queue writes. */
export function sessionStorageView(storage: StorageLike | null): StorageLike | null {
  if (!storage) return null;
  function read(name: string) {
    const raw = storage!.getItem(name);
    if (raw === null) return null;
    const parsed: unknown = JSON.parse(raw);
    return parsed && typeof parsed === "object" && !Array.isArray(parsed) ? parsed as Record<string, unknown> : null;
  }
  return {
    getItem(name) {
      const raw = read(name);
      return raw === null ? null : JSON.stringify(visibleValues(raw));
    },
    setItem(name, value) {
      storage.setItem(name, JSON.stringify(mergeValues(read(name) ?? {}, JSON.parse(value))));
    },
  };
}
