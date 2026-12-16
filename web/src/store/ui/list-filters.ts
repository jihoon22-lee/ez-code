import type { UISlice } from "./state";

export type SidebarFilter = "all" | "archived";

/**
 * The filters the user set on the sidebar's list. They belong to this tab,
 * are never stored, and no change of the screen touches them (AGENTS.md:
 * the screen selection and the list filters are kept apart).
 */
export interface ListFiltersSlice {
  sidebarQuery: string;
  sidebarFilter: SidebarFilter;
  setSidebarQuery: (q: string) => void;
  setSidebarFilter: (f: SidebarFilter) => void;
}

export const createListFiltersSlice: UISlice<ListFiltersSlice> = (set) => ({
  sidebarQuery: "",
  sidebarFilter: "all",
  setSidebarQuery: (sidebarQuery) => set({ sidebarQuery }),
  setSidebarFilter: (sidebarFilter) => set({ sidebarFilter }),
});
