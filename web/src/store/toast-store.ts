import { create } from "zustand";

export interface ToastItem {
  id: string;
  kind: "info" | "success" | "error";
  title: string;
  detail?: string;
  /** One follow-up the toast offers (it closes the toast). */
  action?: { label: string; run: () => void };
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

function expire(set: (fn: (s: ToastState) => Partial<ToastState>) => void, id: string, kind: ToastItem["kind"]) {
  window.setTimeout(() => {
    set((s) => ({ items: s.items.filter((t) => t.id !== id) }));
  }, kind === "error" ? 6000 : 3500);
}

export const useToasts = create<ToastState>((set, get) => ({
  items: [],
  push: (item, sticky = false) => {
    const id = `toast-${++seq}`;
    set((s) => ({ items: [...s.items.slice(-4), { ...item, id }] }));
    if (!sticky) expire(set, id, item.kind);
    return id;
  },
  update: (id, item) => {
    if (!get().items.some((t) => t.id === id)) {
      get().push(item);
      return;
    }
    set((s) => ({ items: s.items.map((t) => (t.id === id ? { ...item, id } : t)) }));
    expire(set, id, item.kind);
  },
  dismiss: (id) => set((s) => ({ items: s.items.filter((t) => t.id !== id) })),
}));

export function toast(title: string, kind: ToastItem["kind"] = "info", detail?: string, action?: ToastItem["action"]) {
  useToasts.getState().push({ title, kind, detail, action });
}
