// The parts of a dialog that opens a new session: what it is opened with, and
// what is said while no Provider runs.
import { choosesMode, choosesModel, modeName } from "../../lib/provider-protocols";
import type { SessionChoice } from "../../lib/session-choice";
import type { Project, Provider } from "../../lib/types";
import { workspaceLabel } from "../../lib/utils";
import { useUI } from "../../store/ui-store";
import { Field } from "../../ui/form";
import { Button, Select } from "../../ui/primitives";

export function NoProvider({ children = "실행 중인 Provider가 없어 새 세션을 열 수 없습니다." }: { children?: string }) {
  return (
    <div className="flex flex-wrap items-center gap-2 rounded-md border border-warning/35 bg-warning/10 px-2.5 py-2 text-[12px] text-warning">
      <span className="min-w-0 flex-1">{children}</span>
      <Button
        size="xs"
        onClick={() => {
          useUI.getState().setWorkDialog(null);
          useUI.getState().openProviders();
        }}
      >
        Provider 관리
      </Button>
    </div>
  );
}

/** What a new session is opened with. `only` for a kind of session that leaves some of it no choice. */
export function NewSessionFields({
  project,
  providers,
  choice,
  disabled,
  only,
  onPick,
}: {
  project: Project;
  providers: Provider[];
  choice: SessionChoice;
  disabled: boolean;
  only?: readonly (keyof SessionChoice)[];
  onPick: (picked: Partial<SessionChoice>) => void;
}) {
  const provider = providers.find((p) => p.id === choice.provider);
  const variants = provider?.variants?.[choice.model] ?? [];
  const select = (label: string, name: keyof SessionChoice, options: readonly { id: string; label: string }[]) => (
    <Field label={label}>
      <Select className="w-full" value={choice[name]} disabled={disabled} onChange={(e) => onPick({ [name]: e.target.value })}>
        {options.map((o) => (
          <option key={o.id} value={o.id}>
            {o.label}
          </option>
        ))}
      </Select>
    </Field>
  );
  const asked = (name: keyof SessionChoice) => !only || only.includes(name);
  const same = (list: readonly string[] = []) => list.map((id) => ({ id, label: id }));
  return (
    <div className="grid gap-2 sm:grid-cols-2">
      {select("Provider", "provider", providers.map((p) => ({ id: p.id, label: p.name })))}
      {(!provider || choosesModel(provider)) && select("모델", "model", same(provider?.models))}
      {asked("agent") && (!provider || choosesMode(provider)) && select("에이전트 모드", "agent", (provider?.agents ?? []).map((id) => ({ id, label: modeName(provider, id) })))}
      {variants.length > 0 && select("추론 강도", "variant", [{ id: "", label: "기본 강도" }, ...same(variants)])}
      {asked("workspace") && project.workspaces.length > 1 && select("작업 경로", "workspace", project.workspaces.map((w) => ({ id: w.id, label: workspaceLabel(w) })))}
    </div>
  );
}
