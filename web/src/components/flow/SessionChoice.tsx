// The session of a Workspace that a message goes to. Whoever shows it holds
// the key: `value` "" or of a session that is not offered is answered with
// `onChange` of the first one, so what is shown is what is sent to. Without a
// session it stays "".
import { useEffect, useMemo } from "react";
import { atWork } from "../../lib/progress";
import { onlineProviders } from "../../lib/session-choice";
import type { Session } from "../../lib/types";
import { assignedSession, isOpen } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { useProgress } from "../../store/progress";
import { useWork, type ListedTask } from "../../store/work";
import { Field } from "../../ui/form";
import { Select } from "../../ui/primitives";
import { schedulableSessions } from "../schedules/schedule-choices";
import { SessionLine } from "../work/parts";

type SessionTasks = Readonly<Record<string, readonly ListedTask[]>>;

const openTaskOf = (tasks: SessionTasks, key: string) => tasks[key]?.find((t) => isOpen(t) && assignedSession(t)?.target === key);

/** The sessions of a Workspace that take a message: the one with the task first, then the last used. */
export function sessionsOf(workspace: string, sessions: readonly Session[], tasks: SessionTasks): Session[] {
  const hasTask = (s: Session) => Number(openTaskOf(tasks, s.key) !== undefined);
  return schedulableSessions(sessions)
    .filter((s) => s.workspace === workspace)
    .sort((a, b) => hasTask(b) - hasTask(a) || (b.updated ?? 0) - (a.updated ?? 0));
}

export function SessionChoice({ workspace, value, onChange }: { workspace: string; value: string; onChange: (session: string) => void }) {
  const all = useAppStore((s) => s.sessions);
  const providers = useAppStore((s) => s.providers);
  const tasks = useWork((s) => s.bySession);
  const sessions = useMemo(() => sessionsOf(workspace, all, tasks), [workspace, all, tasks]);
  const chosen = sessions.find((s) => s.key === value);
  const first = sessions[0]?.key ?? "";
  useEffect(() => {
    if (!chosen && value !== first) onChange(first);
  }, [chosen, value, first, onChange]);

  const busy = atWork(useProgress(chosen?.key ?? ""));
  const provider = (id: string) => providers.find((p) => p.id === id)?.name ?? id;
  const online = onlineProviders(providers).some((p) => p.id === chosen?.provider);
  if (!sessions.length) return <p className="text-[12.5px] text-dim">이 작업 경로에 세션이 없습니다. 세션을 연 뒤 다시 시도하세요.</p>;
  return (
    <div className="space-y-1.5">
      <Field label="보낼 세션">
        <Select className="w-full" value={chosen?.key ?? ""} onChange={(e) => onChange(e.target.value)}>
          {sessions.map((s) => {
            const task = openTaskOf(tasks, s.key);
            return (
              <option key={s.key} value={s.key}>
                {s.title || "제목 없는 세션"} ({provider(s.provider)}){task ? `, #${task.number} 작업을 맡은 세션` : ""}
              </option>
            );
          })}
        </Select>
      </Field>
      {chosen && <SessionLine sessionKey={chosen.key} className="px-0.5 text-[12px]" />}
      {chosen && !online ? (
        <p className="px-0.5 text-[12px] text-warning">{provider(chosen.provider)} Provider가 실행 중이 아니어서 지금은 보낼 수 없습니다.</p>
      ) : (
        busy && <p className="px-0.5 text-[12px] text-dim">지금 하는 일이 끝나면 이어서 전합니다.</p>
      )}
    </div>
  );
}
