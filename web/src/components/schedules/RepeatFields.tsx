// When a schedule runs, how often, and until when.
import { daemonZoneLabel, dayName, EVERY_UNITS, formBody, everyText, toggleDay, wallDay, WEEK_ORDER, type ScheduleForm, type ScheduleRepeat, type ZoneSpec } from "../../lib/schedules";
import { cn } from "../../lib/utils";
import { Choice, Field } from "../../ui/form";
import { Input, Select } from "../../ui/primitives";

const REPEATS: { id: ScheduleRepeat; label: string }[] = [
  { id: "once", label: "한 번" },
  { id: "daily", label: "매일" },
  { id: "weekdays", label: "평일" },
  { id: "weekly", label: "매주" },
  { id: "interval", label: "간격" },
];

export function RepeatFields({
  form,
  set,
  daemon,
  zoneDiffers,
  now,
  disabled,
}: {
  form: ScheduleForm;
  set: (patch: Partial<ScheduleForm>) => void;
  daemon: ZoneSpec;
  /** The Daemon's clock reads differently from this browser's. */
  zoneDiffers: boolean;
  now: number;
  disabled: boolean;
}) {
  return (
    <fieldset className="space-y-2">
      <legend className="mb-1 text-[12px] font-medium text-dim">반복</legend>
      <div className="flex flex-wrap gap-1.5" role="radiogroup" aria-label="반복">
        {REPEATS.map((r) => (
          <Choice key={r.id} checked={form.repeat === r.id} onClick={() => set({ repeat: r.id })} disabled={disabled}>
            {r.label}
          </Choice>
        ))}
      </div>
      {form.repeat === "weekly" && (
        <div className="flex flex-wrap gap-1" role="group" aria-label="요일">
          {WEEK_ORDER.map((d) => {
            const on = Boolean(form.days & (1 << d));
            return (
              <button
                key={d}
                type="button"
                aria-pressed={on}
                disabled={disabled}
                onClick={() => set({ days: toggleDay(form.days, d) })}
                className={cn(
                  "h-8 w-8 cursor-pointer rounded-md border text-[12.5px] font-medium transition-colors",
                  on ? "border-accent bg-accent text-accent-fg" : "border-border bg-panel2 text-dim hover:text-text",
                )}
              >
                {dayName(d)}
              </button>
            );
          })}
        </div>
      )}
      {form.repeat === "interval" ? (
        <Interval form={form} set={set} daemon={daemon} disabled={disabled} />
      ) : (
        <div className="flex flex-wrap items-center gap-2">
          {form.repeat === "once" && (
            <Input type="date" aria-label="실행 날짜" className="max-w-40" value={form.date} onChange={(e) => set({ date: e.target.value })} disabled={disabled} />
          )}
          <Input type="time" aria-label="실행 시각" className="max-w-36" value={form.time} onChange={(e) => set({ time: e.target.value })} disabled={disabled} />
          {zoneDiffers && <span className="text-[12px] text-faint">(Daemon 시간대 {daemonZoneLabel(daemon)})</span>}
        </div>
      )}
      {form.repeat !== "once" && (
        <div className="grid grid-cols-2 gap-2">
          <Field label="최대 횟수 (선택)">
            <Input inputMode="numeric" value={form.maxRuns} placeholder="제한 없음" onChange={(e) => set({ maxRuns: e.target.value })} disabled={disabled} />
          </Field>
          <Field label="종료일 (선택)">
            <Input type="date" className="w-full" min={wallDay(now, daemon)} value={form.until} onChange={(e) => set({ until: e.target.value })} disabled={disabled} />
          </Field>
        </div>
      )}
      {repeatNote(form) && <p className="text-[12px] text-faint">{repeatNote(form)}</p>}
    </fieldset>
  );
}

function Interval({ form, set, daemon, disabled }: { form: ScheduleForm; set: (patch: Partial<ScheduleForm>) => void; daemon: ZoneSpec; disabled: boolean }) {
  const { every, at } = formBody(form, daemon);
  return (
    <div className="flex flex-wrap items-center gap-2">
      <Input
        inputMode="numeric"
        aria-label="실행 간격"
        className="max-w-20"
        value={form.every}
        onChange={(e) => set({ every: e.target.value })}
        disabled={disabled}
      />
      <Select aria-label="간격 단위" value={form.unit} onChange={(e) => set({ unit: Number(e.target.value) })} disabled={disabled}>
        {EVERY_UNITS.map((u) => (
          <option key={u.minutes} value={u.minutes}>
            {u.label}
          </option>
        ))}
      </Select>
      <span className="text-[12.5px] text-dim">마다</span>
      {!at && every > 0 && <span className="text-[12px] text-faint">처음에는 저장하고 {everyText(every).replace("마다", "")} 뒤에 실행합니다.</span>}
    </div>
  );
}

/** Which runs are left out, and what ends the schedule besides its last day. */
function repeatNote(form: ScheduleForm): string {
  if (form.repeat === "once") return "";
  if (form.kind === "task") return "작업을 완료하면 예약도 끝납니다. 맡은 세션이 아직 작업 중이면 그 회차는 건너뜁니다.";
  return form.repeat === "interval" ? "앞의 실행이 아직 작업 중이면 그 회차는 건너뜁니다." : "";
}
