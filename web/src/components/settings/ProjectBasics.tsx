// What a Project is called, and what a new session in it starts with. Each is
// kept as soon as it is chosen, the name when its field is left.
import { useEffect, useId, useSyncExternalStore } from "react";
import { modeName } from "../../lib/provider-protocols";
import type { Project } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { Button, Input, Select } from "../../ui/primitives";
import { settingLabels, settingsDisplay, settingsForm, type Settings } from "./project-settings-draft";
import { settled, type ProjectSettingsSaver } from "./project-settings-save";
import { Group, LinkRow, Row, SwitchRow, UnreadRow } from "./SettingsFrame";

export function ProjectBasics({ project, saver }: { project: Project; saver: ProjectSettingsSaver }) {
  const nameId = useId();
  const providers = useAppStore((s) => s.providers);
  const budgets = useAppStore((s) => s.features.includes("budget-v1"));
  const state = useSyncExternalStore(saver.subscribe, saver.get);
  useEffect(() => {
    saver.enter();
    return () => void saver.leave();
  }, [saver]);

  const kept = settled(state, project);
  const { values, conflicts } = settingsForm(state.draft, kept);
  const provider = providers.find((p) => p.id === values.defaultProvider);
  const running = provider?.lifecycle === "running";

  function chooseProvider(id: string) {
    const next = providers.find((p) => p.id === id);
    void saver.choose({
      defaultProvider: id,
      defaultModel: next?.models?.includes(values.defaultModel) ? values.defaultModel : "",
      defaultAgent: next?.agents?.includes(values.defaultAgent) ? values.defaultAgent : "",
    });
  }

  return (
    <>
      <Group>
        <Row title={<label htmlFor={nameId}>이름</label>}>
          <div className={FIELD}>
            <Input
              id={nameId}
              size="32"
              value={values.name}
              autoComplete="off"
              onChange={(e) => saver.type({ name: e.target.value })}
              onBlur={() => void saver.save()}
              onKeyDown={(e) => {
                if (e.key === "Enter" && !e.nativeEvent.isComposing) void saver.save();
                if (e.key === "Escape") saver.type({ name: kept.name });
              }}
            />
          </div>
        </Row>
        <SwitchRow
          checked={values.favorite}
          onChange={(favorite) => void saver.choose({ favorite })}
          label="즐겨찾기"
          description="프로젝트 목록에서 위에 놓입니다."
        />
      </Group>

      <Group title="새 세션의 기본값" note="정하지 않은 것은 이 프로젝트에서 마지막에 쓴 것을 따릅니다.">
        <Default
          label="Provider"
          value={values.defaultProvider}
          options={providers.map((p) => ({ id: p.id, name: p.lifecycle === "running" ? p.name : `${p.name} (실행 중이 아님)` }))}
          kept={`${values.defaultProvider} (등록 해제됨)`}
          onChoose={chooseProvider}
        />
        {values.defaultProvider && (
          <>
            <Default
              label="모델"
              value={values.defaultModel}
              options={(provider?.models ?? []).map((id) => ({ id, name: id }))}
              kept={running ? `${values.defaultModel} (지금 목록에 없음)` : values.defaultModel}
              onChoose={(defaultModel) => void saver.choose({ defaultModel })}
            />
            <Default
              label="모드"
              value={values.defaultAgent}
              options={(provider?.agents ?? []).map((id) => ({ id, name: modeName(provider, id) }))}
              kept={running ? `${modeName(provider, values.defaultAgent)} (지금 목록에 없음)` : modeName(provider, values.defaultAgent)}
              onChoose={(defaultAgent) => void saver.choose({ defaultAgent })}
            />
          </>
        )}
      </Group>

      {budgets && (
        <Group>
          <LinkRow
            title="이 프로젝트의 예산"
            detail="사용량 화면에서 정하고 지금까지 쓴 것을 봅니다."
            onOpen={() => useUI.getState().openUsage({ projects: [project.id], budget: true })}
          />
        </Group>
      )}

      {conflicts.length > 0 ? (
        <Conflict conflicts={conflicts} kept={kept} mine={values} onAnswer={(mine) => void saver.review(mine)} />
      ) : state.error ? (
        <div className="rounded-lg border border-danger/35">
          <UnreadRow text={state.error} onRetry={() => void saver.save()} />
        </div>
      ) : null}
      {/* There from the start: a screen reader tells only what changes in it. */}
      <p role="status" className="min-h-[1lh] text-12 text-dim">{state.sent ? "저장하는 중…" : state.kept ? "저장했습니다." : ""}</p>
    </>
  );
}

/** Beside its name where there is room, else a line of its own. */
const FIELD = "w-full @lg/part:w-72";

/** One default. The kept one is always among the choices: without it, the field would say that none is set. */
function Default({ label, value, options, kept, onChoose }: {
  label: string;
  value: string;
  options: { id: string; name: string }[];
  /** What the kept one is called where it is not offered any more. */
  kept: string;
  onChoose: (value: string) => void;
}) {
  const id = useId();
  return (
    <Row title={<label htmlFor={id}>{label}</label>}>
      <Select id={id} size="32" value={value} onChange={(e) => onChoose(e.target.value)} className={FIELD}>
        <option value="">지정 안 함</option>
        {options.map((o) => <option key={o.id} value={o.id}>{o.name}</option>)}
        {value && !options.some((o) => o.id === value) && <option value={value}>{kept}</option>}
      </Select>
    </Row>
  );
}

function Conflict({ conflicts, kept, mine, onAnswer }: {
  conflicts: (keyof Settings)[];
  kept: Settings;
  mine: Settings;
  onAnswer: (mine: boolean) => void;
}) {
  return (
    <section role="alert" className="space-y-3 rounded-lg border border-warning/40 px-3.5 py-3 text-13">
      <p className="font-medium text-text">같은 설정이 다른 창에서 바뀌었습니다.</p>
      <dl className="space-y-2">
        {conflicts.map((key) => (
          <div key={key} className="space-y-0.5 [overflow-wrap:anywhere]">
            <dt className="font-medium text-text">{settingLabels[key]}</dt>
            <dd className="text-dim">현재 저장값 · {settingsDisplay(kept[key])}</dd>
            <dd className="text-dim">내 수정값 · {settingsDisplay(mine[key])}</dd>
          </div>
        ))}
      </dl>
      {conflicts.includes("defaultProvider") && <p className="text-dim">모델과 모드도 선택한 Provider를 따릅니다.</p>}
      <div className="flex flex-wrap gap-x-2 gap-y-3">
        <Button size="32" className="touch-hit" onClick={() => onAnswer(true)}>내 수정값으로 계속</Button>
        <Button size="32" className="touch-hit" onClick={() => onAnswer(false)}>저장된 값 사용</Button>
      </div>
    </section>
  );
}
