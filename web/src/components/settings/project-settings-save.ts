// Keeps what the user changes in a Project's settings as soon as it is chosen.
// One request goes at a time, and what is changed meanwhile goes after it.
// What the Daemon did not take stays as it was chosen, with the reason.
import { api, ApiError } from "../../lib/api";
import type { Project } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import {
  changeSettings, emptySettings, joinSettings, projectSettings, reviewSettings, settingsForm,
  type Settings, type SettingsDraft,
} from "./project-settings-draft";

/** How often another window may be first, with other settings, before the user is told. */
const TURNS = 3;

export interface SavingState {
  /** Changed here and not sent yet. */
  draft: SettingsDraft;
  /** On its way to the Daemon. */
  sent?: SettingsDraft;
  /** What the Daemon answered, until this Project is told anew. */
  told?: { over: Project; values: Partial<Settings> };
  /** What became of the last try, if it was not kept. */
  error: string;
  /** All that was changed here is kept. */
  kept: boolean;
}

/** The settings as the Daemon has them or is about to. */
export function settled(state: SavingState, project: Project): Settings {
  return { ...projectSettings(project), ...(state.told?.over === project && state.told.values), ...state.sent?.changes };
}

export class ProjectSettingsSaver {
  #state: SavingState = { draft: emptySettings, error: "", kept: false };
  #listeners = new Set<() => void>();
  /** A text is being typed: it goes when its field is left. */
  #typing = false;
  /** The settings are not on the screen: a toast tells what was not kept. */
  #left = false;
  readonly #id: string;

  constructor(id: string) {
    this.#id = id;
  }

  get = () => this.#state;
  subscribe = (listener: () => void) => {
    this.#listeners.add(listener);
    return () => void this.#listeners.delete(listener);
  };
  #set(next: Partial<SavingState>) {
    this.#state = { ...this.#state, ...next };
    for (const listener of this.#listeners) listener();
  }

  #project() {
    return useAppStore.getState().projects.find((p) => p.id === this.#id);
  }

  /** Changes what shows. Only save() sends it. */
  type(fields: Partial<Settings>) {
    const project = this.#project();
    if (!project) return;
    this.#typing = true;
    this.#set({ draft: changeSettings(this.#state.draft, settled(this.#state, project), fields), kept: false });
  }

  choose(fields: Partial<Settings>) {
    this.type(fields);
    return this.save();
  }

  /** Where the same setting was changed in another window: the user's value, or the one that is kept there. */
  review(mine: boolean) {
    const project = this.#project();
    if (project) this.#set({ draft: reviewSettings(this.#state.draft, settled(this.#state, project), mine) });
    return this.save();
  }

  enter() {
    this.#left = false;
  }

  leave() {
    this.#left = true;
    return this.save();
  }

  async save() {
    this.#typing = false;
    if (this.#state.sent) return; // the one on its way goes on with this
    this.#set({ error: "" });
    for (let turns = 0; !this.#typing; ) {
      const project = this.#project();
      if (!project) return;
      // A Project has a name: without one, the field shows the kept one again.
      const { name } = this.#state.draft.changes;
      if (name !== undefined && !name.trim()) this.#set({ draft: withoutName(this.#state.draft) });
      const { draft } = this.#state;
      const { conflicts, body, dirty } = settingsForm(draft, settled(this.#state, project));
      // Another window was first, and the user has taken back meanwhile what was to go again.
      if (!dirty) return void (turns && this.#set({ kept: true }));
      if (conflicts.length) return this.#tell(NOT_KEPT, "다른 창에서 같은 설정을 먼저 바꿨습니다.", project.name);
      this.#set({ draft: emptySettings, sent: draft });
      try {
        const answer = await api<Project>(`/api/projects/${encodeURIComponent(this.#id)}`, { method: "PATCH", body });
        const saved: Partial<Settings> = answer?.id === this.#id ? projectSettings(answer) : body;
        const values = Object.fromEntries(Object.keys(draft.changes).map((key) => [key, saved[key as keyof Settings]]));
        this.#set({ sent: undefined, told: this.#toldNow(values), kept: Object.keys(this.#state.draft.changes).length === 0 });
      } catch (err) {
        const now = this.#project();
        if (!now) return;
        const latest = err instanceof ApiError && err.status === 409 ? (err.payload as { project?: Project } | undefined)?.project : undefined;
        const first = latest?.id === this.#id ? latest : undefined;
        this.#set({ sent: undefined, ...(first && { told: this.#toldNow(projectSettings(first)) }) });
        this.#set({ draft: joinSettings(draft, this.#state.draft, settled(this.#state, now)) });
        // Another window was first. Where it changed something else, this goes again.
        if (first && ++turns < TURNS) continue;
        const unsure = err instanceof ApiError && err.status === 0;
        const what = unsure ? "저장했는지 확인하지 못했습니다" : NOT_KEPT;
        const why = err instanceof ApiError && err.message ? err.message : "연결을 확인하고 다시 시도하세요.";
        this.#set({ error: `${what}. ${why}` });
        return this.#tell(what, why, now.name);
      }
    }
  }

  /** With what the Daemon answered before, as long as it has not told of the Project anew. */
  #toldNow(values: Partial<Settings>): SavingState["told"] {
    const over = this.#project();
    const { told } = this.#state;
    return over && { over, values: { ...(told?.over === over && told.values), ...values } };
  }

  #tell(what: string, why: string, name: string) {
    if (this.#left) toast(`‘${name}’의 설정을 ${what}`, "error", why);
  }
}

const NOT_KEPT = "저장하지 못했습니다";

function withoutName({ changes, expected }: SettingsDraft): SettingsDraft {
  const { name: _typed, ...others } = changes;
  const { name: _before, ...before } = expected;
  return { changes: others, expected: before };
}
