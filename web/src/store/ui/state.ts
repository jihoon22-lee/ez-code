import type { StateCreator, StoreApi } from "zustand";
import type { SharedUI } from "../../lib/ui-persist";
import type { UIRest } from "../ui-store";
import type { DialogsSlice } from "./dialogs";
import type { DraftsSlice } from "./drafts";
import type { ListFiltersSlice } from "./list-filters";
import type { PanelsSlice } from "./panels";
import type { RequestsSlice } from "./requests";
import type { SharedPreferencesSlice } from "./shared-preferences";

/** The UI store's state: one slice per concern, composed in ui-store.ts. */
export type UIState = UIRest & SharedPreferencesSlice & PanelsSlice & RequestsSlice & DraftsSlice & ListFiltersSlice & DialogsSlice;

/** A slice of the UI store; its `set` is the persisting one. */
export type UISlice<T> = StateCreator<UIState, [["zustand/persist", unknown]], [], T>;

export type UIStore = StoreApi<UIState>;

/** The keys of a slice that hold state, not actions. */
export type StateKeys<T> = { [K in keyof T]-?: T[K] extends (...args: never[]) => unknown ? never : K }[keyof T];
type Same<A, B> = [A] extends [B] ? ([B] extends [A] ? true : false) : false;
type Assert<T extends true> = T;

/**
 * Compile-time seam: the shared-preferences slice holds exactly the state
 * every tab of the browser shares (SHARED_UI_KEYS), so a key moved in or out
 * of it without changing what is merged between tabs fails the build.
 */
export type SharedPreferencesAreTheSharedKeys = Assert<Same<StateKeys<SharedPreferencesSlice>, keyof SharedUI>>;
