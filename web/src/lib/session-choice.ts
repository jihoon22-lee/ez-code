// What a new session is opened with. The last choice in a Project is
// remembered in this browser, and every choice is kept to what the Project and
// its Providers offer now.
import { safeStorage, trySetItem } from "./safe-storage";
import type { Project, Provider } from "./types";

export interface SessionChoice {
  workspace: string;
  provider: string;
  model: string;
  agent: string;
  /** "" leaves the effort to the model. */
  variant: string;
}

const storageKey = (project: string) => `ez.create:${project}`;

/** What the last session of the Project was opened with. */
export function rememberedChoice(project: string): Partial<SessionChoice> {
  try {
    const kept = (JSON.parse(safeStorage()?.getItem(storageKey(project)) ?? "{}") ?? {}) as Record<string, unknown>;
    const text = (name: string) => (typeof kept[name] === "string" ? kept[name] : undefined);
    return { workspace: text("workspace"), provider: text("id"), model: text("model"), agent: text("agent"), variant: text("variant") };
  } catch {
    return {};
  }
}

export function rememberChoice(project: string, { provider, workspace, model, agent, variant }: SessionChoice) {
  trySetItem(safeStorage(), storageKey(project), JSON.stringify({ id: provider, workspace, model, agent, variant }));
}

/** Providers that can open a session now. */
export function onlineProviders(providers: readonly Provider[]): Provider[] {
  return providers.filter((p) => p.lifecycle === "running" && p.health?.api);
}

const pick = (offered: readonly string[], ...wanted: (string | undefined)[]) => wanted.find((w) => w && offered.includes(w)) ?? offered[0] ?? "";

/**
 * The choice to show: what the user picked, else the defaults of the Project,
 * else what was used last, else the first there is. `providers` are the ones
 * that are online.
 */
export function settleChoice(project: Project, providers: readonly Provider[], picked: Partial<SessionChoice>): SessionChoice {
  const last = rememberedChoice(project.id);
  const provider = pick(providers.map((p) => p.id), picked.provider, project.defaultProvider, last.provider);
  const offer = providers.find((p) => p.id === provider);
  const model = pick(offer?.models ?? [], picked.model, project.defaultModel, last.model, offer?.defaultModel);
  const variants = offer?.variants?.[model] ?? [];
  return {
    workspace: pick(project.workspaces.map((w) => w.id), picked.workspace, last.workspace),
    provider,
    model,
    agent: pick(offer?.agents ?? [], picked.agent, project.defaultAgent, last.agent),
    variant: [picked.variant, last.variant].find((v) => v !== undefined && (v === "" || variants.includes(v))) ?? "",
  };
}
