// The parts of the app's settings and of a Project's, in their order. Each has
// its name and what is in it in the dictionary: settings.part.<id>,
// project.part.<id>, and the same with ".about".
export const SETTINGS_PARTS = ["display", "notify", "agents", "github", "browsers", "app"] as const;
export type SettingsPart = (typeof SETTINGS_PARTS)[number];

export const PROJECT_PARTS = ["basic", "paths", "access", "commands", "github", "remove"] as const;
export type ProjectPart = (typeof PROJECT_PARTS)[number];
