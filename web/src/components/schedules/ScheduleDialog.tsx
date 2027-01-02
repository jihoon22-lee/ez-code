import { useEffect, useMemo, useState, type ReactNode } from "react";
import { ApiError } from "../../lib/api";
import { createSchedule, formBody, formProblem, updateSchedule, type ScheduleForm, type ZoneSpec } from "../../lib/schedules";
import { blockingTrust } from "../../lib/project-trust";
import type { ScheduleNotice } from "../../lib/schedule-notices";
import { choosesMode, choosesModel, modeName } from "../../lib/provider-protocols";
import type { Project, Provider, Session } from "../../lib/types";
import { workspaceLabel } from "../../lib/utils";
import { isOpen, STATUS_LABEL } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { useWork, type ListedTask } from "../../store/work";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { DialogActions, Modal } from "../../ui/dialog";
import { Choice, ChoiceRow, Field, FormError, TextArea, Tick } from "../../ui/form";
import { Button, Input, Select } from "../../ui/primitives";
import { PresetField } from "../presets/PresetMenu";
import { ScheduledApprovals } from "../ProjectAuto";
import { ProjectTrustNotice } from "../ProjectTrust";
import { RepeatFields } from "./RepeatFields";
import { ALL_AVAILABLE, GONE, schedulableSessions, settleEdit, unavailableNotes, unavailableProviderLabel, type Unavailable } from "./schedule-choices";

/** Matches scheduler.excused for automatic runs. Manual runs have a separate hint on the card. */
export function schedulePolicy({ kind, repeat, target }: Pick<ScheduleForm, "kind" | "repeat" | "target">): string {
  const existing = target === "session";
  const session = existing ? "대상 세션" : "직전 실행의 세션";
  if (kind === "task" && repeat !== "once") {
    return `작업이 보류 중이거나 ${session} 또는 작업을 맡은 세션이 작업·검사 중이면 그 회차를 건너뜁니다. 작업을 완료하면 예약도 끝납니다.`;
  }
  if (repeat === "interval") {
    return `${session}이 작업·검사 중이면 그 회차를 건너뜁니다. 다음 간격에 다시 확인합니다.`;
  }
  const action = kind === "task" ? "작업을 맡깁니다." : "메시지를 보냅니다.";
  return existing
    ? `정한 시각에 대기열에 넣습니다. 세션이 실행 중이면 끝난 뒤에 ${action}`
    : `정한 시각에 새 세션을 열어 ${action}`;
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
  note,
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
  /** What to know before one more is made. */
  note?: ReactNode;
  onSaved: () => void;
}) {
  const [form, setForm] = useState(initial);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [discard, setDiscard] = useState(false);

  function requestClose() {
    if (busy) return;
    // "since" is the original interval anchor and never edited in the form.
    if ((Object.keys(form) as (keyof ScheduleForm)[]).some((key) => form[key] !== initial[key])) setDiscard(true);
    else onOpenChange(false);
  }

  useEffect(() => {
    if (open) {
      setForm(initial);
      setDiscard(false);
      setError("");
    }
  }, [open, initial]);

  const tasks = useWork((s) => s.tasks);
  const forTask = form.kind === "task";
  // Editing keeps the stored Provider, model, agent and effort until the user changes them.
  const settled = form.target === "new" ? settleEdit(form, providers, projects, editing ? initial : undefined) : undefined;
  const shown = settled?.shown ?? form;
  const gone = settled?.unavailable ?? ALL_AVAILABLE;
  const choices = useMemo(
    () => schedulableSessions(sessions).filter((s) => !forTask || !form.task || s.project === form.project),
    [sessions, forTask, form.task, form.project],
  );
  const set = (patch: Partial<ScheduleForm>) => setForm((f) => ({ ...f, ...patch }));
  const problem = formProblem(shown, daemon, now);
  const target = form.target === "session" ? sessions.find((s) => s.key === form.session) : undefined;
  const approvals = {
    project: target?.project ?? (form.target === "new" ? shown.project : ""),
    provider: registered.find((p) => p.id === (target?.provider ?? shown.provider)),
    mode: target?.agent ?? shown.agent,
  };
  // Every run would fail. It can be saved all the same: the trust may come before the time does, and what was
  // scheduled before a trust was withdrawn can still be changed or switched off.
  const untrusted = blockingTrust(
    useAppStore((s) => s.features), projects, projects.find((p) => p.id === approvals.project),
    target?.workspace ?? shown.workspace, approvals.provider, registered,
  );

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

  return (
    <Modal
      open={open}
      onOpenChange={(next) => !next && requestClose()}
      title={editing ? "예약 편집" : "예약 만들기"}
      description={schedulePolicy(form)}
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
            className="rounded-md border border-warning/35 bg-warning/10 px-2.5 py-2 text-12 text-warning break-words"
          >
            {notice.message} 다른 대상을 고르거나 예약을 삭제하세요.
          </p>
        )}
        {note}
        <ChoiceRow label="예약할 일">
          <Choice checked={!forTask} onClick={() => set({ kind: "message" })} disabled={busy}>
            메시지 보내기
          </Choice>
          <Choice checked={forTask} onClick={() => set({ kind: "task" })} disabled={busy}>
            작업 맡기기
          </Choice>
        </ChoiceRow>
        {forTask ? (
          <>
            <TaskField tasks={tasks} projects={projects} value={form.task} disabled={busy} onChange={(task) => set(taskPatch(form, task))} />
            <Field label="덧붙일 말 (선택)">
              <TextArea value={form.text} onChange={(e) => set({ text: e.target.value })} rows={2} disabled={busy} placeholder="예: 어제 이후에 바뀐 것만 확인해 주세요" />
            </Field>
          </>
        ) : (
          <Field label="메시지">
            <TextArea
              value={form.text}
              onChange={(e) => set({ text: e.target.value })}
              rows={4}
              aria-label="예약할 메시지"
              disabled={busy}
              placeholder="예: 오늘 들어온 변경을 검토하고 테스트를 실행해 줘"
            />
          </Field>
        )}
        <Field label="이름 (선택)">
          <Input value={form.title} maxLength={240} placeholder={forTask ? "비워 두면 작업 제목" : "비워 두면 메시지 첫 줄"} onChange={(e) => set({ title: e.target.value })} disabled={busy} />
        </Field>

        <fieldset className="space-y-2">
          <legend className="mb-1 text-12 font-medium text-dim">대상</legend>
          <ChoiceRow label="대상">
            <Choice checked={form.target === "session"} onClick={() => set({ target: "session" })} disabled={busy}>
              기존 세션
            </Choice>
            <Choice checked={form.target === "new"} onClick={() => set({ target: "new" })} disabled={busy}>
              {form.repeat === "once" ? "새 세션" : "실행할 때마다 새 세션"}
            </Choice>
          </ChoiceRow>
          {untrusted && <ProjectTrustNotice {...untrusted} />}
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
          ) : (
            <NewSessionFields
              form={form}
              shown={shown}
              gone={gone}
              set={set}
              projects={projects}
              providers={providers}
              registered={registered}
              disabled={busy}
            />
          )}
          {approvals.project && <ScheduledApprovals {...approvals} />}
        </fieldset>

        <RepeatFields form={form} set={set} daemon={daemon} zoneDiffers={zoneDiffers} now={now} disabled={busy} />

        <Tick checked={form.enabled} disabled={busy} onChange={(enabled) => set({ enabled })}>켜기</Tick>

        <FormError>{error}</FormError>
        <DialogActions>
          <Button variant="ghost" disabled={busy} onClick={requestClose}>
            취소
          </Button>
          <Button type="submit" variant="primary" disabled={busy}>
            {busy ? "저장 중…" : editing ? "저장" : "예약 만들기"}
          </Button>
        </DialogActions>
      </form>
      <ConfirmDialog
        open={discard}
        onOpenChange={setDiscard}
        title="예약 변경사항을 버릴까요?"
        description="저장하지 않은 메시지와 예약 설정이 사라집니다."
        confirmLabel="변경사항 버리기"
        cancelLabel="계속 편집"
        danger
        onConfirm={() => onOpenChange(false)}
      />
    </Modal>
  );
}

/** A task stands in one Project, so what was chosen in another one no longer fits. */
export function taskPatch(form: ScheduleForm, task: ListedTask | undefined): Partial<ScheduleForm> {
  if (!task) return { task: "" };
  return { task: task.id, ...(task.project === form.project ? {} : { project: task.project, workspace: "", session: "" }) };
}

function TaskField({
  tasks,
  projects,
  value,
  disabled,
  onChange,
}: {
  tasks: readonly ListedTask[];
  projects: readonly Project[];
  value: string;
  disabled: boolean;
  onChange: (task: ListedTask | undefined) => void;
}) {
  const now = tasks.find((t) => t.id === value);
  const open = tasks.filter((t) => t.id === value || (isOpen(t) && t.status !== "proposed"));
  const groups = projects.flatMap((p) => {
    const of = open.filter((t) => t.project === p.id);
    return of.length ? [{ project: p, of }] : [];
  });
  return (
    <Field label="작업">
      <Select className="w-full" value={value} disabled={disabled} onChange={(e) => onChange(tasks.find((t) => t.id === e.target.value))}>
        <option value="">{groups.length ? "작업을 고르세요" : "맡길 수 있는 작업이 없습니다"}</option>
        {value && !now && <option value={value}>목록에 없는 작업</option>}
        {groups.map(({ project, of }) => (
          <optgroup key={project.id} label={project.name}>
            {of.map((t) => (
              <option key={t.id} value={t.id}>
                #{t.number} {t.title}
                {t.status === "todo" ? "" : ` (${STATUS_LABEL[t.status]})`}
              </option>
            ))}
          </optgroup>
        ))}
      </Select>
    </Field>
  );
}

function NewSessionFields({
  form,
  shown,
  gone,
  set,
  projects,
  providers,
  registered,
  disabled,
}: {
  form: ScheduleForm;
  shown: ScheduleForm;
  gone: Unavailable;
  set: (patch: Partial<ScheduleForm>) => void;
  projects: Project[];
  providers: Provider[];
  registered: Provider[];
  disabled: boolean;
}) {
  if (providers.length === 0 && !gone.provider) {
    return (
      <p className="rounded-md border border-warning/35 bg-warning/10 px-2.5 py-2 text-12 text-warning">
        실행 중인 Provider가 없어 모델과 Agent 모드를 고를 수 없습니다. Provider를 시작한 뒤 다시 여세요.
      </p>
    );
  }
  const project = projects.find((p) => p.id === shown.project);
  const provider = providers.find((p) => p.id === shown.provider);
  const variants = provider?.variants?.[shown.model] ?? [];
  const notes = unavailableNotes(gone);
  const select = (label: string, value: string, change: (value: string) => Partial<ScheduleForm>, options: readonly { id: string; label: string }[]) => (
    <Field label={label}>
      <Select className="w-full" value={value} onChange={(e) => set(change(e.target.value))} disabled={disabled}>
        {options.map((o) => (
          <option key={o.id} value={o.id}>
            {o.label}
          </option>
        ))}
      </Select>
    </Field>
  );
  const named = (ids: readonly string[] = []) => ids.map((id) => ({ id, label: id }));
  // What the schedule was saved with stays on the list, marked, until something else is chosen.
  const kept = (missing: boolean, id: string, label = id + GONE) => (missing ? [{ id, label }] : []);
  return (
    <div className="space-y-2">
      <div className="grid gap-2 sm:grid-cols-2">
        <PresetField
          className="sm:col-span-2"
          value={shown.preset}
          choice={{ provider: shown.provider, model: shown.model, agent: shown.agent, variant: shown.variant }}
          disabled={disabled}
          onPick={(preset, choice) => set({ preset, ...choice })}
        />
        {/* A task says which Project it is. */}
        {form.kind === "message" &&
          select("프로젝트", shown.project, (project) => ({ project, workspace: "" }), projects.map((p) => ({ id: p.id, label: p.name })))}
        {select("작업 경로", shown.workspace, (workspace) => ({ workspace }), (project?.workspaces ?? []).map((w) => ({ id: w.id, label: workspaceLabel(w) })))}
        {select("Provider", shown.provider, (provider) => ({ provider }), [
          ...kept(gone.provider, shown.provider, unavailableProviderLabel(shown.provider, registered)),
          ...providers.map((p) => ({ id: p.id, label: p.name })),
        ])}
        {(gone.model || !provider || choosesModel(provider)) &&
          select("모델", shown.model, (model) => ({ model }), [...kept(gone.model, shown.model), ...named(provider?.models)])}
        {(gone.agent || !provider || choosesMode(provider)) &&
          select("에이전트 모드", shown.agent, (agent) => ({ agent }), [...kept(gone.agent, shown.agent), ...(provider?.agents ?? []).map((id) => ({ id, label: modeName(provider, id) }))])}
        {(variants.length > 0 || gone.variant) &&
          select("추론 강도", shown.variant, (variant) => ({ variant }), [{ id: "", label: "기본 강도" }, ...kept(gone.variant, shown.variant), ...named(variants)])}
      </div>
      {project?.workspaces.find((w) => w.id === shown.workspace)?.branch && (
        <Tick checked={shown.worktree} disabled={disabled} onChange={(worktree) => set({ worktree })}>
          {form.repeat === "once" ? "새 Worktree를 만들어 실행" : "실행할 때마다 새 Worktree 만들기"}
        </Tick>
      )}
      {notes.length > 0 && (
        <div role="note" className="space-y-1 rounded-md border border-warning/35 bg-warning/10 px-2.5 py-2 text-12 text-warning break-words">
          {notes.map((n) => (
            <p key={n}>{n}</p>
          ))}
        </div>
      )}
    </div>
  );
}
