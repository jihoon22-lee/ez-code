// Browser storage can be missing or refuse to work: blocked cookies make the
// property itself throw, private modes and a full quota make writes throw.
// None of that may take the app down, so every access goes through here.

export interface StorageLike {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem?(key: string): void;
}

type Area = "localStorage" | "sessionStorage";

/** The window's storage, or null when it is unavailable or does not accept a write. */
export function safeStorage(
  win: Partial<Pick<Window, Area>> | undefined = typeof window === "undefined" ? undefined : window,
  area: Area = "localStorage",
): StorageLike | null {
  try {
    const storage = win?.[area];
    if (!storage) return null;
    // A read is the probe: a full quota still reads fine, and writes are
    // guarded where they happen (trySetItem), so a full storage keeps its drafts.
    storage.getItem("ez-code-storage-probe");
    return storage;
  } catch {
    return null;
  }
}

/** Writes one value; false when it could not be stored. */
export function trySetItem(storage: StorageLike | null, key: string, value: string): boolean {
  if (!storage) return false;
  try {
    storage.setItem(key, value);
    return true;
  } catch {
    return false;
  }
}
