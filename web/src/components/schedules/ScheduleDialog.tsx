import { useEffect, useMemo, useState } from "react";
import { ApiError } from "../../lib/api";
import {
  createSchedule,
  daemonZoneLabel,
  dayName,
  formBody,
  formProblem,
  toggleDay,
  updateSchedule,
  WEEK_ORDER,
  type ScheduleForm,
  type ScheduleRepeat,
  type ZoneSpec,
} from "../../lib/schedules";
import type { ScheduleNotice } from "../../lib/schedule-notices";
import type { Project, Provider, Session } from "../../lib/types";
import { cn, workspaceLabel } from "../../lib/utils";
import { Modal } from "../../ui/dialog";
import { Button, Input, Select } from "../../ui/primitives";

const REPEATS: { id: ScheduleRepeat; label: string }[] = [
  { id: "once", label: "한 번" },
  { id: "daily", label: "매일" },
  { id: "weekdays", label: "평일" },
  { id: "weekly", label: "매주" },
];

/** Sessions a schedule can target: root sessions that are not archived or read-only reviews. */
export function schedulableSessions(sessions: readonly Session[]): Session[] {
  return sessions.filter((s) => !s.parentNative && !s.archived && !s.readOnlyReview);
}

/** Keeps the new-session choices to what the chosen Provider reports. */
export function settleChoices(form: ScheduleForm, providers: readonly Provider[], projects: readonly Project[]): ScheduleForm {
  const next = { ...form };
  const project = projects.find((p) => p.id === next.project) ?? projects[0];
  next.project = project?.id ?? "";
  if (!project?.workspaces.some((w) => w.id === next.workspace)) next.workspace = project?.workspaces[0]?.id ?? "";
  const provider =
    providers.find((p) => p.id === next.provider) ?? providers.find((p) => p.id === project?.defaultProvider) ?? providers[0];
  next.provider = provider?.id ?? "";
  if (!provider?.models.includes(next.model)) {
    next.model =
      (project?.defaultModel && provider?.models.includes(project.defaultModel) && project.defaultModel) ||
      (provider?.defaultModel && provider.models.includes(provider.defaultModel) && provider.defaultModel) ||
      provider?.models[0] ||
      "";
  }
  if (!provider?.agents.includes(next.agent)) {
    next.agent = (project?.defaultAgent && provider?.agents.includes(project.defaultAgent) && project.defaultAgent) || provider?.agents[0] || "";
  }
  return next;
}

export interface Unavailable {
  provider: boolean;
  model: boolean;
  agent: boolean;
}

/**
 * Like settleChoices, but when `stored` (the schedule being edited) names a
 * Provider, model or agent the user has not changed, that value is kept as it
 * is even if it is not online or not listed; `unavailable` says which ones.
 */
export function settleEdit(
  form: ScheduleForm,
  providers: readonly Provider[],
  projects: readonly Project[],
  stored?: ScheduleForm,
): { shown: ScheduleForm; unavailable: Unavailable } {
  const shown = settleChoices(form, providers, projects);
  const none = { provider: false, model: false, agent: false };
  if (!stored || stored.target !== "new" || !stored.provider || form.provider !== stored.provider) return { shown, unavailable: none };
  shown.provider = stored.provider;
  const online = providers.find((p) => p.id === stored.provider);
  if (form.model === stored.model) shown.model = stored.model;
  if (form.agent === stored.agent) shown.agent = stored.agent;
  return {
    shown,
    unavailable: {
      provider: !online,
      model: Boolean(shown.model) && form.model === stored.model && !online?.models.includes(shown.model),
      agent: Boolean(shown.agent) && form.agent === stored.agent && !online?.agents.includes(shown.agent),
    },
  };
}

const GONE = " (지금 사용할 수 없음)";

/**
 * How the stored Provider of a schedule reads when it cannot be chosen now:
 * by its name while the Daemon still lists it (stopped, failed), by its ID
 * only once it is no longer registered.
 */
export function unavailableProviderLabel(id: string, registered: readonly Pick<Provider, "id" | "name">[]): string {
  return (registered.find((p) => p.id === id)?.name || id) + GONE;
}

export function unavailableNotes(u: Unavailable): string[] {
  if (u.provider) return ["이 예약의 Provider가 지금 실행 중이 아닙니다. 그대로 저장하면 Provider·모델·에이전트 설정은 바뀌지 않습니다."];
  const notes: string[] = [];
  if (u.model) notes.push("이 예약의 모델이 Provider의 목록에 더 이상 없습니다. 그대로 저장하면 모델 설정은 바뀌지 않습니다.");
  if (u.agent) notes.push("이 예약의 에이전트 모드가 Provider의 목록에 더 이상 없습니다. 그대로 저장하면 에이전트 설정은 바뀌지 않습니다.");
  return notes;
}

export function ScheduleDialog({
  open,
  onOpenChange,
  editing,
  initial,
  daemon,
  zoneDiffers,
  now,
  projects,
  providers,
  registered,
  sessions,
  notice,
  onSaved,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** The schedule being edited, or "" for a new one. */
  editing: string;
  initial: ScheduleForm;
  daemon: ZoneSpec;
  /** The Daemon's clock reads differently from this browser's. */
  zoneDiffers: boolean;
  now: number;
  projects: Project[];
  /** Online Providers: only what the Daemon reports can be chosen. */
  providers: Provider[];
  /** Every Provider the Daemon lists, running or not: the names of the ones that cannot be chosen now. */
  registered: Provider[];
  sessions: Session[];
  /** The edited schedule's notice: its target is gone. */
  notice?: ScheduleNotice;
  onSaved: () => void;
}) {
  const [form, setForm] = useState(initial);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (open) {
      setForm(initial);
      setError("");
    }
  }, [open, initial]);

  const choices = useMemo(() => schedulableSessions(sessions), [sessions]);
  // Editing keeps the stored Provider, model and agent until the user changes them.
  const settled = form.target === "new" ? settleEdit(form, providers, projects, editing ? initial : undefined) : undefined;
  const shown = settled?.shown ?? form;
  const gone = settled?.unavailable ?? { provider: false, model: false, agent: false };
  const notes = unavailableNotes(gone);
  const project = projects.find((p) => p.id === shown.project);
  const provider = providers.find((p) => p.id === shown.provider);
  const set = (patch: Partial<ScheduleForm>) => setForm((f) => ({ ...f, ...patch }));
  const problem = formProblem(shown, daemon, now);

  async function save() {
    if (problem || busy) {
      setError(problem ?? "");
      return;
    }
    let body = formBody(shown, daemon);
    if (shown.target === "session") {
      const session = sessions.find((s) => s.key === shown.session);
      if (session) body = { ...body, project: session.project, workspace: session.workspace };
    }
    setBusy(true);
    setError("");
    try {
      if (editing) await updateSchedule(editing, body);
      else await createSchedule(body);
      onSaved();
      onOpenChange(false);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "예약을 저장하지 못했습니다.");
    } finally {
      setBusy(false);
    }
  }

  const zoneNote = zoneDiffers ? ` (Daemon 시간대 ${daemonZoneLabel(daemon)})` : "";
  return (
    <Modal
      open={open}
      onOpenChange={(next) => !busy && onOpenChange(next)}
      title={editing ? "예약 편집" : "예약 만들기"}
      description="정한 시각에 프롬프트를 세션의 대기열에 넣습니다. 세션이 실행 중이면 끝난 뒤에 보냅니다."
      className="max-w-xl"
    >
      <form
        className="space-y-3.5"
        onSubmit={(e) => {
          e.preventDefault();
          void save();
        }}
      >
        {notice && (
          <p
            data-schedule-notice-dialog
            className="rounded-md border border-warning/35 bg-warning/10 px-2.5 py-2 text-[12px] text-warning break-words"
          >
            {notice.message} 다른 대상을 고르거나 예약을 삭제하세요.
          </p>
        )}
        <Field label="이름 (선택)">
          <Input value={form.title} maxLength={240} placeholder="비워 두면 메시지 첫 줄" onChange={(e) => set({ title: e.target.value })} disabled={busy} />
        </Field>
        <Field label="메시지">
          <textarea
            value={form.text}
            onChange={(e) => set({ text: e.target.value })}
            rows={4}
            aria-label="예약할 메시지"
            disabled={busy}
            className="w-full resize-y rounded-md border border-border bg-bg px-2.5 py-2 text-[13px] leading-relaxed text-text outline-none placeholder:text-faint focus:border-accent"
            placeholder="예: 오늘 들어온 변경을 검토하고 테스트를 실행해 줘"
          />
        </Field>

        <fieldset className="space-y-2">
          <legend className="mb-1 text-[12px] font-medium text-dim">대상</legend>
          <div className="flex flex-wrap gap-1.5" role="radiogroup" aria-label="대상">
            <Choice checked={form.target === "session"} onClick={() => set({ target: "session" })} disabled={busy}>
              기존 세션
            </Choice>
            <Choice checked={form.target === "new"} onClick={() => set({ target: "new" })} disabled={busy}>
              실행할 때마다 새 세션
            </Choice>
          </div>
          {form.target === "session" ? (
            <Select aria-label="세션 선택" className="w-full" value={form.session} onChange={(e) => set({ session: e.target.value })} disabled={busy}>
              <option value="">세션을 고르세요</option>
              {form.session && !choices.some((s) => s.key === form.session) && <option value={form.session}>목록에 없는 세션</option>}
              {choices.map((s) => (
                <option key={s.key} value={s.key}>
                  {s.title || s.key} · {projects.find((p) => p.id === s.project)?.name ?? s.project}
                </option>
              ))}
            </Select>
          ) : providers.length === 0 && !gone.provider ? (
            <p className="rounded-md border border-warning/35 bg-warning/10 px-2.5 py-2 text-[12px] text-warning">
              실행 중인 Provider가 없어 모델과 Agent 모드를 고를 수 없습니다. Provider를 시작한 뒤 다시 여세요.
            </p>
          ) : (
            <div className="grid gap-2 sm:grid-cols-2">
              <Field label="프로젝트">
                <Select className="w-full" value={shown.project} onChange={(e) => set({ project: e.target.value, workspace: "" })} disabled={busy}>
                  {projects.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
                </Select>
              </Field>
              <Field label="작업 경로">
                <Select className="w-full" value={shown.workspace} onChange={(e) => set({ workspace: e.target.value })} disabled={busy}>
                  {(project?.workspaces ?? []).map((w) => (
                    <option key={w.id} value={w.id}>
                      {workspaceLabel(w, project?.name)}
                    </option>
                  ))}
                </Select>
              </Field>
              <Field label="Provider">
                <Select className="w-full" value={shown.provider} onChange={(e) => set({ provider: e.target.value })} disabled={busy}>
                  {gone.provider && <option value={shown.provider}>{unavailableProviderLabel(shown.provider, registered)}</option>}
                  {providers.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
                </Select>
              </Field>
              <Field label="모델">
                <Select className="w-full" value={shown.model} onChange={(e) => set({ model: e.target.value })} disabled={busy}>
                  {gone.model && <option value={shown.model}>{shown.model + GONE}</option>}
                  {(provider?.models ?? []).map((m) => (
                    <option key={m} value={m}>
                      {m}
                    </option>
                  ))}
                </Select>
              </Field>
              <Field label="에이전트 모드">
                <Select className="w-full" value={shown.agent} onChange={(e) => set({ agent: e.target.value })} disabled={busy}>
                  {gone.agent && <option value={shown.agent}>{shown.agent + GONE}</option>}
                  {(provider?.agents ?? []).map((a) => (
                    <option key={a} value={a}>
                      {a}
                    </option>
                  ))}
                </Select>
              </Field>
              {notes.length > 0 && (
                <div role="note" className="space-y-1 rounded-md border border-warning/35 bg-warning/10 px-2.5 py-2 text-[12px] text-warning break-words sm:col-span-2">
                  {notes.map((n) => (
                    <p key={n}>{n}</p>
                  ))}
                </div>
              )}
            </div>
          )}
        </fieldset>

        <fieldset className="space-y-2">
          <legend className="mb-1 text-[12px] font-medium text-dim">반복</legend>
          <div className="flex flex-wrap gap-1.5" role="radiogroup" aria-label="반복">
            {REPEATS.map((r) => (
              <Choice key={r.id} checked={form.repeat === r.id} onClick={() => set({ repeat: r.id })} disabled={busy}>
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
                    disabled={busy}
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
          <div className="flex flex-wrap items-center gap-2">
            {form.repeat === "once" && (
              <Input type="date" aria-label="실행 날짜" className="w-auto" value={form.date} onChange={(e) => set({ date: e.target.value })} disabled={busy} />
            )}
            <Input type="time" aria-label="실행 시각" className="w-auto" value={form.time} onChange={(e) => set({ time: e.target.value })} disabled={busy} />
            {zoneNote && <span className="text-[11.5px] text-faint">{zoneNote.trim()}</span>}
          </div>
        </fieldset>

        <label className="flex cursor-pointer items-center gap-2 text-[12.5px] text-text">
          <input type="checkbox" checked={form.enabled} onChange={(e) => set({ enabled: e.target.checked })} disabled={busy} />
          켜기
        </label>

        {error && (
          <p role="alert" className="rounded-md border border-danger/35 bg-danger/10 px-2.5 py-2 text-[12px] text-danger break-words">
            {error}
          </p>
        )}
        <div className="flex justify-end gap-2 pt-1">
          <Button variant="ghost" disabled={busy} onClick={() => onOpenChange(false)}>
            취소
          </Button>
          <Button type="submit" variant="primary" disabled={busy}>
            {busy ? "저장 중…" : editing ? "저장" : "예약 만들기"}
          </Button>
        </div>
      </form>
    </Modal>
  );
}

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <label className="block space-y-1">
      <span className="text-[12px] font-medium text-dim">{label}</span>
      {children}
    </label>
  );
}

function Choice({ checked, onClick, disabled, children }: { checked: boolean; onClick: () => void; disabled?: boolean; children: React.ReactNode }) {
  return (
    <button
      type="button"
      role="radio"
      aria-checked={checked}
      disabled={disabled}
      onClick={onClick}
      className={cn(
        "h-7 cursor-pointer rounded-md border px-2.5 text-[12px] font-medium transition-colors",
        checked ? "border-accent/60 bg-accent/15 text-text" : "border-border bg-panel2 text-dim hover:text-text",
      )}
    >
      {children}
    </button>
  );
}
