import { create } from "zustand";

export interface ToastItem {
  id: string;
  kind: "info" | "success" | "error";
  title: string;
  detail?: string;
}

interface ToastState {
  items: ToastItem[];
  push: (item: Omit<ToastItem, "id">) => void;
  dismiss: (id: string) => void;
}

let seq = 0;

export const useToasts = create<ToastState>((set) => ({
  items: [],
  push: (item) => {
    const id = `toast-${++seq}`;
    set((s) => ({ items: [...s.items.slice(-4), { ...item, id }] }));
    window.setTimeout(() => {
      set((s) => ({ items: s.items.filter((t) => t.id !== id) }));
    }, item.kind === "error" ? 6000 : 3500);
  },
  dismiss: (id) => set((s) => ({ items: s.items.filter((t) => t.id !== id) })),
}));

export function toast(title: string, kind: ToastItem["kind"] = "info", detail?: string) {
  useToasts.getState().push({ title, kind, detail });
}
