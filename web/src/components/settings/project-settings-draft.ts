import type { Project } from "../../lib/types";

export function projectSettings(project: Project) {
  return {
    name: project.name,
    favorite: Boolean(project.favorite),
    defaultProvider: project.defaultProvider ?? "",
    defaultModel: project.defaultModel ?? "",
    defaultAgent: project.defaultAgent ?? "",
  };
}

export type Settings = ReturnType<typeof projectSettings>;
type Key = keyof Settings;
type Values = Partial<Settings>;
export type SettingsDraft = { changes: Values; expected: Values };
export const emptySettings: SettingsDraft = { changes: {}, expected: {} };
const defaults: Key[] = ["defaultProvider", "defaultModel", "defaultAgent"];

/** What their fields are called. */
export const settingLabels: Record<Key, string> = {
  name: "이름", favorite: "즐겨찾기", defaultProvider: "Provider", defaultModel: "모델", defaultAgent: "모드",
};

export function settingsDisplay(value: string | boolean) {
  return typeof value === "boolean" ? (value ? "사용" : "해제") : value || "지정 안 함";
}

export function settingsForm(draft: SettingsDraft, current: Settings) {
  const { changes, expected } = draft;
  // Hold a model or mode under the provider it was selected for, even if
  // another browser changes the provider before this edit is submitted. What
  // that browser set for its provider says nothing about this one.
  const provider = expected.defaultProvider ?? current.defaultProvider;
  const own = provider === current.defaultProvider ? current : { ...current, defaultProvider: provider, defaultModel: "", defaultAgent: "" };
  const values = { ...own, ...changes };
  const compared = { ...expected };
  const conflicts = (Object.keys(expected) as Key[]).filter((key) => {
    // Both windows may have chosen exactly the same setting.
    if (current[key] === changes[key]) Object.assign(compared, { [key]: current[key] });
    return current[key] !== compared[key];
  });
  const patch = { ...changes };
  if (patch.name !== undefined) patch.name = patch.name.trim();
  return { values, conflicts, body: { ...patch, expected: compared }, dirty: Object.keys(patch).length > 0 };
}

// Freeze the original value of a field at its first edit. A provider
// change resets model and mode on the Daemon, so guard all three together.
export function changeSettings(draft: SettingsDraft, current: Settings, change: Values): SettingsDraft {
  const changes = { ...draft.changes, ...change };
  const expected = { ...draft.expected };
  function remember<K extends Key>(key: K) {
    if (expected[key] === undefined) expected[key] = current[key];
  }
  for (const key of Object.keys(change) as Key[]) remember(key);
  const switching = changes.defaultProvider !== undefined && changes.defaultProvider !== expected.defaultProvider;
  for (const key of Object.keys(changes) as Key[]) {
    if (changes[key] === expected[key] && !(switching && defaults.includes(key))) {
      delete changes[key];
      delete expected[key];
    }
  }
  if (changes.defaultModel !== undefined || changes.defaultAgent !== undefined) remember("defaultProvider");
  else if (changes.defaultProvider === undefined) delete expected.defaultProvider;
  return { changes, expected };
}

/** What was not kept and what was changed since, as one draft over the settings as they are. */
export function joinSettings(before: SettingsDraft, since: SettingsDraft, current: Settings): SettingsDraft {
  return changeSettings({
    changes: { ...before.changes, ...since.changes },
    expected: { ...since.expected, ...before.expected },
  }, current, {});
}

/** The user saw both values, and keeps the own one or the other window's. */
export function reviewSettings(draft: SettingsDraft, current: Settings, keep: boolean): SettingsDraft {
  const { conflicts, values } = settingsForm(draft, current);
  const changes = { ...draft.changes };
  const expected = { ...draft.expected };
  const switching = conflicts.includes("defaultProvider") ||
    (changes.defaultProvider !== undefined && conflicts.some((key) => defaults.includes(key)));
  const affected = switching ? [...conflicts, ...defaults] : conflicts;
  if (keep && conflicts.includes("defaultProvider")) {
    for (const key of ["defaultProvider", "defaultModel", "defaultAgent"] as const) changes[key] = values[key];
  }
  for (const key of affected) {
    delete expected[key];
    if (!keep) delete changes[key];
  }
  return changeSettings({ changes: {}, expected }, current, changes);
}
