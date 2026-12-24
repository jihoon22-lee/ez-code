// Role presets: a choice of Provider, model and agent mode under a name, with
// what a session of that role is told. The web fills in the choice, where the
// user sees and changes it; the Daemon adds the instructions
// (internal/ade/presets.go).
import { api } from "./api";
import type { SessionChoice } from "./session-choice";
import type { Provider } from "./types";
import type { AgentPreset } from "./wire.gen";

export type { AgentPreset } from "./wire.gen";

/** What the Daemon takes; it refuses more. */
export const INSTRUCTIONS_BYTES = 8 << 10;

export type PresetDraft = Omit<AgentPreset, "id" | "revision" | "updated">;
export type PresetChoice = Omit<SessionChoice, "workspace">;

export const fetchPresets = (signal?: AbortSignal) => api<AgentPreset[]>("/api/presets", { signal });
export const createPreset = (draft: PresetDraft) => api<AgentPreset>("/api/presets", { method: "POST", body: draft });
export const updatePreset = (id: string, revision: number, draft: PresetDraft) =>
  api<AgentPreset>(`/api/presets/${encodeURIComponent(id)}`, { method: "PUT", body: { ...draft, revision } });
export const deletePreset = (id: string) => api<void>(`/api/presets/${encodeURIComponent(id)}`, { method: "DELETE" });

/** What a session opened with a preset gets, or why none can be opened with it now. `online` are the Providers that run. */
export function presetChoice(preset: AgentPreset, online: readonly Provider[]): PresetChoice | { reason: string } {
  const provider = online.find((p) => p.id === preset.provider);
  if (!provider) return { reason: "Provider가 실행 중이 아닙니다" };
  if (preset.model && !provider.models.includes(preset.model)) return { reason: `${preset.model} 모델이 목록에 없습니다` };
  if (preset.agent && !provider.agents.includes(preset.agent)) return { reason: `${preset.agent} 모드가 목록에 없습니다` };
  const usual = provider.models.includes(provider.defaultModel) ? provider.defaultModel : (provider.models[0] ?? "");
  const model = preset.model || usual;
  const variant = preset.variant ?? "";
  if (variant && !provider.variants?.[model]?.includes(variant)) return { reason: `${variant} 강도가 목록에 없습니다` };
  return { provider: provider.id, model, agent: preset.agent || (provider.agents[0] ?? ""), variant };
}

/** "Codex, gpt-5.5, 높은 강도" as one line under the name. */
export function presetLine(preset: Pick<AgentPreset, "provider" | "model" | "variant" | "agent">, providers: readonly Provider[]): string {
  const provider = providers.find((p) => p.id === preset.provider);
  const mode = preset.agent && (provider?.agentTexts?.[preset.agent]?.name ?? preset.agent);
  return [provider?.name ?? preset.provider, preset.model, preset.variant, mode].filter(Boolean).join(", ");
}
