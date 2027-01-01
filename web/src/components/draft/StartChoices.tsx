import { choosesMode, choosesModel, modeName, modeNote } from "../../lib/provider-protocols";
import type { SessionChoice } from "../../lib/session-choice";
import type { Provider } from "../../lib/types";
import { useT } from "../../lib/use-t";
import { useAppStore } from "../../store/app-store";
import { asksInMode } from "../../store/project-auto";
import { BenchSummary } from "../BenchSummary";
import { BARE_SELECT } from "../composer/bare-button";
import { PresetMenu } from "../presets/PresetMenu";

/** How a new session works: the role it gets, and which Provider, model and mode answer. */
export function StartChoices({ providers, choice, preset, auto, disabled, onPick, onPreset }: {
  /** The ones that can open a session now. */
  providers: Provider[];
  choice: SessionChoice;
  preset: string;
  /** The Project goes on without asking. */
  auto: boolean;
  disabled: boolean;
  onPick: (picked: Partial<SessionChoice>) => void;
  onPreset: (preset: string) => void;
}) {
  const { t } = useT();
  const features = useAppStore((s) => s.features);
  const provider = providers.find((p) => p.id === choice.provider);
  if (!provider) return null;
  const variants = provider.variants?.[choice.model] ?? [];
  return (
    <>
      <PresetMenu
        value={preset}
        choice={choice}
        disabled={disabled}
        onPick={(id, found) => {
          onPreset(id);
          if (found) onPick(found);
        }}
      />
      {providers.length > 1 && (
        <select aria-label="Provider 선택" value={provider.id} disabled={disabled} onChange={(e) => onPick({ provider: e.target.value })} className={BARE_SELECT}>
          {providers.map((p) => (
            <option key={p.id} value={p.id}>{p.name}</option>
          ))}
        </select>
      )}
      {choosesModel(provider) && (
        <select aria-label="모델 선택" value={choice.model} disabled={disabled} onChange={(e) => onPick({ model: e.target.value })} className={BARE_SELECT}>
          {provider.models.map((m) => (
            <option key={m} value={m}>{m === provider.defaultModel ? `★ ${m}` : m}</option>
          ))}
        </select>
      )}
      {variants.length > 0 && (
        <select aria-label="추론 강도 선택" value={choice.variant} disabled={disabled} onChange={(e) => onPick({ variant: e.target.value })} className={BARE_SELECT}>
          <option value="">기본 강도</option>
          {variants.map((v) => (
            <option key={v} value={v}>{v}</option>
          ))}
        </select>
      )}
      {features.includes("provider-catalog-v1") && <BenchSummary provider={provider} model={choice.model} thinking={choice.variant} />}
      {choosesMode(provider) && provider.agents.length > 0 && (
        <select aria-label="에이전트 모드 선택" title={modeNote(provider, choice.agent)} value={choice.agent} disabled={disabled} onChange={(e) => onPick({ agent: e.target.value })} className={BARE_SELECT}>
          {provider.agents.map((a) => (
            <option key={a} value={a}>{modeName(provider, a)}</option>
          ))}
        </select>
      )}
      {auto && !asksInMode(provider, choice.agent) && (
        <span title={t("auto.short.title")} className="px-2 text-12 text-text">{t("auto.short")}</span>
      )}
    </>
  );
}
