import type { StateCreator, StoreApi } from "zustand";
import type { UIRest } from "../ui-store";
import type { DialogsSlice } from "./dialogs";
import type { DraftsSlice } from "./drafts";
import type { ListFiltersSlice } from "./list-filters";

/** The UI store's state: one slice per concern, composed in ui-store.ts. */
export type UIState = UIRest & DraftsSlice & ListFiltersSlice & DialogsSlice;

/** A slice of the UI store; its `set` is the persisting one. */
export type UISlice<T> = StateCreator<UIState, [["zustand/persist", unknown]], [], T>;

export type UIStore = StoreApi<UIState>;
