import { create } from "zustand";

const useFolds = create<Record<string, boolean>>(() => ({}));

/** Whether a part of a view is folded. It stays so while the page is open, whatever else is looked at. */
export function useFold(name: string, folded = false): [boolean, (folded: boolean) => void] {
  return [useFolds((s) => s[name] ?? folded), (next) => useFolds.setState({ [name]: next })];
}
