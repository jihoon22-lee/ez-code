import type { StateCreator, StoreApi } from "zustand";
import type { SharedUI } from "../../lib/ui-persist";
import type { DialogsSlice } from "./dialogs";
import type { DraftsSlice } from "./drafts";
import type { FlowSlice } from "./flow";
import type { ListFiltersSlice } from "./list-filters";
import type { PanelsSlice } from "./panels";
import type { RequestsSlice } from "./requests";
import type { ScreenSlice } from "./screen";
import type { SharedPreferencesSlice } from "./shared-preferences";
import type { WorkSlice } from "./work";

/** The slices of the UI store, one per concern; ui-store.ts composes them. */
type Slices = [SharedPreferencesSlice, PanelsSlice, RequestsSlice, DialogsSlice, ListFiltersSlice, DraftsSlice, ScreenSlice, WorkSlice, FlowSlice];

/** The UI store's state: the intersection of its slices. */
export type UIState = SharedPreferencesSlice & PanelsSlice & RequestsSlice & DialogsSlice & ListFiltersSlice & DraftsSlice & ScreenSlice & WorkSlice & FlowSlice;

/** A slice of the UI store; its `set` is the persisting one. */
export type UISlice<T> = StateCreator<UIState, [["zustand/persist", unknown]], [], T>;

export type UIStore = StoreApi<UIState>;

/** The keys of a slice that hold state, not actions. */
export type StateKeys<T> = { [K in keyof T]-?: T[K] extends (...args: never[]) => unknown ? never : K }[keyof T];
type Same<A, B> = [A] extends [B] ? ([B] extends [A] ? true : false) : false;
type Assert<T extends true> = T;
/** Keys that two slices of the list both declare. */
type SharedKeys<T extends unknown[]> = T extends [infer Head, ...infer Rest]
  ? (Rest[number] extends infer Other ? (Other extends unknown ? keyof Head & keyof Other : never) : never) | SharedKeys<Rest>
  : never;

/**
 * Compile-time seams. No two slices declare the same key (composed by
 * spreading, the later slice's would silently win), and the shared-preferences
 * slice holds exactly the state every tab of the browser shares
 * (SHARED_UI_KEYS), so a key moved in or out of it without changing what is
 * merged between tabs fails the build.
 */
export type SlicesAreDisjoint = Assert<Same<SharedKeys<Slices>, never>>;
export type SharedPreferencesAreTheSharedKeys = Assert<Same<StateKeys<SharedPreferencesSlice>, keyof SharedUI>>;
