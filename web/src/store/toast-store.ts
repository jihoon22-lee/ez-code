import { create } from "zustand";

export interface ToastItem {
  id: string;
  kind: "info" | "success" | "error";
  title: string;
  detail?: string;
  /** One follow-up the toast offers (it closes the toast). */
  action?: { label: string; run: () => void };
  /**
   * Toasts about the same thing share a key: a new one replaces the previous
   * instead of stacking (a second export of the same session, say).
   */
  key?: string;
}

interface ToastState {
  items: ToastItem[];
  /** Shows a toast; a sticky one stays until updated or dismissed. Returns its ID. */
  push: (item: Omit<ToastItem, "id">, sticky?: boolean) => string;
  /** Replaces a toast's content and starts its normal timeout. */
  update: (id: string, item: Omit<ToastItem, "id">) => void;
  dismiss: (id: string) => void;
}

let seq = 0;

/** One with something to press stays as long as an error does. */
function expire(set: (fn: (s: ToastState) => Partial<ToastState>) => void, id: string, { kind, action }: Omit<ToastItem, "id">) {
  setTimeout(() => {
    set((s) => ({ items: s.items.filter((t) => t.id !== id) }));
  }, kind === "error" || action ? 6000 : 3500);
}

export const useToasts = create<ToastState>((set, get) => ({
  items: [],
  push: (item, sticky = false) => {
    // Collapse identical error toast bursts (e.g. concurrent polls failing during a brief mobile handoff).
    if (item.kind === "error" && !item.key) {
      const existing = get().items.find((t) => t.kind === "error" && t.title === item.title && t.detail === item.detail);
      if (existing) return existing.id;
    }
    const id = `toast-${++seq}`;
    set((s) => {
      const rest = item.key ? s.items.filter((t) => t.key !== item.key) : s.items;
      return { items: [...rest.slice(-4), { ...item, id }] };
    });
    if (!sticky) expire(set, id, item);
    return id;
  },
  update: (id, item) => {
    if (!get().items.some((t) => t.id === id)) {
      get().push(item);
      return;
    }
    set((s) => ({ items: s.items.map((t) => (t.id === id ? { key: t.key, ...item, id } : t)) }));
    expire(set, id, item);
  },
  dismiss: (id) => set((s) => ({ items: s.items.filter((t) => t.id !== id) })),
}));

export function toast(title: string, kind: ToastItem["kind"] = "info", detail?: string, action?: ToastItem["action"]) {
  useToasts.getState().push({ title, kind, detail, action });
}
