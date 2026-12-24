// Gives a task to a session: to a new one, in a Worktree of its own if the
// user wants, or to one that is there. Which Provider and model a new one gets
// starts from what the Project was last used with.
import { useEffect, useMemo, useRef, useState } from "react";
import { CalendarPlus, ChevronRight, FolderGit2, Send } from "lucide-react";
import { pendingTrust } from "../../lib/project-trust";
import { choosesMode, choosesModel, modeName } from "../../lib/provider-protocols";
import { isRefusal } from "../../lib/refusal";
import { onlineProviders, rememberChoice, settleChoice, type SessionChoice } from "../../lib/session-choice";
import type { Project, Provider, Session } from "../../lib/types";
import { cn, workspaceLabel } from "../../lib/utils";
import { assignedSession, assignTask, fetchTaskPrompt, type TaskAssignment } from "../../lib/work";
import { newRequestID } from "../../request-id";
import { useAppStore } from "../../store/app-store";
import { useProgress, useProgressStore } from "../../store/progress";
import { sessionScope } from "../../store/session-storage";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { taskArrived, useWork, type ListedTask } from "../../store/work";
import { refusalText } from "../../store/work-actions";
import { atWork } from "../../lib/progress";
import { DialogActions, Modal } from "../../ui/dialog";
import { Choice, Field, FormError, TextArea } from "../../ui/form";
import { Button, Input, Select } from "../../ui/primitives";
import { ProjectTrustNotice } from "../ProjectTrust";
import { schedulableSessions } from "../schedules/schedule-choices";
import { SessionLine } from "./parts";

export function AssignDialog({ task: given, onClose }: { task: ListedTask; onClose: () => void }) {
  const task = useWork((s) => s.tasks.find((t) => t.id === given.id)) ?? given;
  const project = useAppStore((s) => s.projects.find((p) => p.id === task.project));
  const all = useAppStore((s) => s.sessions);
  const providers = useAppStore((s) => s.providers);
  const online = useMemo(() => onlineProviders(providers), [providers]);
  const before = assignedSession(task)?.target ?? "";
  const sessions = useMemo(
    () =>
      schedulableSessions(all)
        .filter((s) => s.project === task.project)
        .sort((a, b) => Number(b.key === before) - Number(a.key === before) || (b.updated ?? 0) - (a.updated ?? 0)),
    [all, task.project, before],
  );

  const [target, setTarget] = useState<"new" | "session">(() => (sessions[0]?.key === before && before ? "session" : "new"));
  const [session, setSession] = useState("");
  const [picked, setPicked] = useState<Partial<SessionChoice>>({});
  const [worktree, setWorktree] = useState(false);
  const [branch, setBranch] = useState("");
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  // A new Worktree was refused: too many may be open (the refusal says so).
  const [noTree, setNoTree] = useState(false);
  // The same request again goes on with the first try (a lost answer); another one is a new one.
  const attempt = useRef({ body: "", id: "" });

  const chosen = sessions.find((s) => s.key === session) ?? sessions[0];
  const choice = project && settleChoice(project, online, picked);
  const provider = online.find((p) => p.id === (target === "session" ? chosen?.provider : choice?.provider));
  const workspace = project?.workspaces.find((w) => w.id === choice?.workspace);
  const ownTree = worktree && Boolean(workspace?.branch);
  const untrusted = pendingTrust(useAppStore((s) => s.features), project, provider ? [provider] : [])[0];
  const ready = Boolean(project && provider && !untrusted && (target === "session" ? chosen : choice?.model && choice.agent));

  async function give() {
    if (!ready || busy || !project || !choice) return;
    const body: Omit<TaskAssignment, "requestId"> =
      target === "session" && chosen
        ? { session: chosen.key, text }
        : { ...choice, worktree: ownTree ? { branch: branch.trim() } : undefined, text };
    const same = JSON.stringify([task.id, body]);
    if (attempt.current.body !== same) attempt.current = { body: same, id: newRequestID() };
    setBusy(true);
    setError("");
    setNoTree(false);
    try {
      const store = target === "session" && chosen ? sessionScope(chosen.key) : (provider?.storageScope ?? "");
      const given = await assignTask(project.id, task.id, { requestId: attempt.current.id, ...body }, store);
      if (target === "new") rememberChoice(project.id, choice);
      taskArrived(project.id, given.task);
      toast(`#${task.number} 작업을 맡겼습니다`, "success", undefined, { label: "세션 열기", run: () => useUI.getState().openSession(given.session) });
      onClose();
    } catch (err) {
      setError(refusalText(err, "응답을 받지 못했습니다. 다시 누르면 하던 일을 이어서 확인하고, 두 번 맡기지 않습니다."));
      setNoTree(isRefusal(err) && Boolean(body.worktree));
      setBusy(false);
    }
  }

  return (
    <Modal open onOpenChange={() => !busy && onClose()} title="작업 맡기기" description={`#${task.number} ${task.title}`} className="max-w-xl">
      <form
        className="space-y-3.5"
        onSubmit={(e) => {
          e.preventDefault();
          void give();
        }}
        onKeyDown={(e) => {
          if (e.key === "Enter" && (e.ctrlKey || e.metaKey) && !e.nativeEvent.isComposing) {
            e.preventDefault();
            void give();
          }
        }}
      >
        {sessions.length > 0 && (
          <div className="flex flex-wrap gap-1.5" role="radiogroup" aria-label="맡길 세션">
            <Choice checked={target === "new"} onClick={() => setTarget("new")} disabled={busy}>
              새 세션
            </Choice>
            <Choice checked={target === "session"} onClick={() => setTarget("session")} disabled={busy}>
              기존 세션
            </Choice>
          </div>
        )}

        {untrusted && project && <ProjectTrustNotice project={project} question={untrusted} />}
        {target === "session" ? (
          <ExistingSession sessions={sessions} providers={providers} chosen={chosen} assigned={before} disabled={busy} onChange={setSession} />
        ) : online.length === 0 || !project || !choice ? (
          <NoProvider />
        ) : (
          <>
            <NewSession project={project} providers={online} choice={choice} disabled={busy} onPick={(p) => setPicked((now) => ({ ...now, ...p }))} />
            {workspace?.branch && (
              <OwnWorktree
                checked={worktree}
                branch={branch}
                usual={`task-${task.number}`}
                workspace={workspace.id}
                disabled={busy}
                onChange={setWorktree}
                onBranch={setBranch}
              />
            )}
          </>
        )}

        <Field label="덧붙일 말 (선택)">
          <TextArea rows={3} value={text} onChange={(e) => setText(e.target.value)} disabled={busy} placeholder="예: 화면은 건드리지 말고 원인부터 알려 주세요" />
        </Field>
        <Preview task={task} to={target === "session" && chosen ? { session: chosen.key } : { provider: provider?.id ?? "" }} added={Boolean(text.trim())} />

        <FormError>
          {error && (
            <>
              {error}
              {noTree && (
                <Button size="xs" className="touch-hit mt-2 flex w-fit" onClick={() => useUI.getState().setFlowDialog({ kind: "worktrees", project: task.project })}>
                  <FolderGit2 size={12} aria-hidden /> Worktree 목록 보기
                </Button>
              )}
            </>
          )}
        </FormError>
        <DialogActions>
          <Button variant="ghost" className="mr-auto" disabled={busy} onClick={() => useUI.getState().setWorkDialog({ kind: "schedule", task })}>
            <CalendarPlus size={14} /> 예약하기
          </Button>
          <Button variant="ghost" disabled={busy} onClick={onClose}>
            취소
          </Button>
          <Button type="submit" variant="primary" disabled={!ready || busy} autoFocus>
            <Send size={13} /> {busy ? (ownTree && target === "new" ? "Worktree를 만들어 맡기는 중…" : "맡기는 중…") : "맡기기"}
          </Button>
        </DialogActions>
      </form>
    </Modal>
  );
}

function NoProvider() {
  return (
    <div className="flex flex-wrap items-center gap-2 rounded-md border border-warning/35 bg-warning/10 px-2.5 py-2 text-[12px] text-warning">
      <span className="min-w-0 flex-1">실행 중인 Provider가 없어 새 세션을 열 수 없습니다.</span>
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

function NewSession({
  project,
  providers,
  choice,
  disabled,
  onPick,
}: {
  project: Project;
  providers: Provider[];
  choice: SessionChoice;
  disabled: boolean;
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
  const same = (list: readonly string[] = []) => list.map((id) => ({ id, label: id }));
  return (
    <div className="grid gap-2 sm:grid-cols-2">
      {select("Provider", "provider", providers.map((p) => ({ id: p.id, label: p.name })))}
      {(!provider || choosesModel(provider)) && select("모델", "model", same(provider?.models))}
      {(!provider || choosesMode(provider)) && select("에이전트 모드", "agent", (provider?.agents ?? []).map((id) => ({ id, label: modeName(provider, id) })))}
      {variants.length > 0 && select("추론 강도", "variant", [{ id: "", label: "기본 강도" }, ...same(variants)])}
      {project.workspaces.length > 1 && select("작업 경로", "workspace", project.workspaces.map((w) => ({ id: w.id, label: workspaceLabel(w) })))}
    </div>
  );
}

/** A Worktree for this task alone. Where others already work in the folder, it says what that would spare. */
function OwnWorktree({
  checked,
  branch,
  usual,
  workspace,
  disabled,
  onChange,
  onBranch,
}: {
  checked: boolean;
  branch: string;
  usual: string;
  workspace: string;
  disabled: boolean;
  onChange: (checked: boolean) => void;
  onBranch: (branch: string) => void;
}) {
  const here = useAppStore((s) => s.sessions);
  const others = useProgressStore((s) => here.filter((row) => row.workspace === workspace && !row.parentNative && s.summaries[row.key] && atWork(s.summaries[row.key])).length);
  return (
    <div className="space-y-1.5">
      <label className="flex cursor-pointer items-center gap-2 text-[12.5px] text-text">
        <input type="checkbox" checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} className="accent-accent" />
        새 Worktree를 만들어 맡기기
      </label>
      {checked ? (
        <Field label="브랜치 이름" className="pl-5.5">
          <Input value={branch} placeholder={usual} disabled={disabled} onChange={(e) => onBranch(e.target.value)} spellCheck={false} className="font-mono" />
        </Field>
      ) : (
        others > 0 && (
          <p className="pl-5.5 text-[12px] text-warning">
            이 작업 경로에서 세션 {others}개가 작업 중입니다. 새 Worktree에 맡기면 서로의 파일을 건드리지 않습니다.
          </p>
        )
      )}
    </div>
  );
}

function ExistingSession({
  sessions,
  providers,
  chosen,
  assigned,
  disabled,
  onChange,
}: {
  sessions: Session[];
  providers: Provider[];
  chosen?: Session;
  assigned: string;
  disabled: boolean;
  onChange: (key: string) => void;
}) {
  const busy = atWork(useProgress(chosen?.key ?? ""));
  const name = (id: string) => providers.find((p) => p.id === id)?.name ?? id;
  const online = onlineProviders(providers).some((p) => p.id === chosen?.provider);
  return (
    <div className="space-y-1.5">
      <Select aria-label="세션" className="w-full" value={chosen?.key ?? ""} disabled={disabled} onChange={(e) => onChange(e.target.value)}>
        {sessions.map((s) => (
          <option key={s.key} value={s.key}>
            {s.title || s.key} ({name(s.provider)}){s.key === assigned ? ", 이 작업을 맡은 세션" : ""}
          </option>
        ))}
      </Select>
      {chosen && <SessionLine sessionKey={chosen.key} className="px-0.5 text-[12px]" />}
      {chosen && !online ? (
        <p className="px-0.5 text-[12px] text-warning">{name(chosen.provider)} Provider가 실행 중이 아니어서 지금은 맡길 수 없습니다.</p>
      ) : (
        busy && <p className="px-0.5 text-[12px] text-dim">지금 하는 일이 끝나면 이어서 전합니다.</p>
      )}
    </div>
  );
}

/** What the session will read. It is made by the Daemon, so it is asked for. */
function Preview({ task, to, added }: { task: ListedTask; to: { session: string } | { provider: string }; added: boolean }) {
  const [open, setOpen] = useState(false);
  const [shown, setShown] = useState({ text: "", error: "" });
  const [kind, id] = Object.entries(to)[0];
  useEffect(() => {
    if (!open) return;
    const ac = new AbortController();
    fetchTaskPrompt(task.project, task.id, kind === "session" ? { session: id } : { provider: id }, ac.signal).then(
      (text) => setShown({ text, error: "" }),
      (err) => !ac.signal.aborted && setShown({ text: "", error: refusalText(err, "보낼 내용을 불러오지 못했습니다.") }),
    );
    return () => ac.abort();
  }, [open, task.project, task.id, task.updated, kind, id]);
  return (
    <div>
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="inline-flex items-center gap-1 text-[12px] text-dim hover:text-text cursor-pointer">
        <ChevronRight size={13} className={cn("transition-transform", open && "rotate-90")} /> 보낼 내용 보기
      </button>
      {open && (
        <div className="mt-1.5 space-y-1.5">
          {shown.error ? (
            <FormError>{shown.error}</FormError>
          ) : (
            <pre className="max-h-64 overflow-auto rounded-md border border-border bg-bg px-2.5 py-2 text-[12px] leading-relaxed text-dim whitespace-pre-wrap break-words">
              {shown.text || "불러오는 중…"}
            </pre>
          )}
          {added && <p className="text-[12px] text-faint">덧붙인 말은 진행 방법 바로 앞에 들어갑니다.</p>}
        </div>
      )}
    </div>
  );
}
