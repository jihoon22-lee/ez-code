// Who works on an open task: the session that has it, and others that took part.
import { MessageSquare, NotebookPen } from "lucide-react";
import { assignedSession, type TaskLink } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { providerOfSessionKey, wasSessionRemoved } from "../../store/removed-sessions";
import { useUI } from "../../store/ui-store";
import type { ListedTask } from "../../store/work";
import { Button } from "../../ui/primitives";
import { StateDot } from "../SessionProgress";
import { useSessionTitle } from "../SessionRow";
import { Section } from "./detail-parts";
import { SessionLine } from "./parts";

export function TaskSessions({ task }: { task: ListedTask }) {
  const assigned = assignedSession(task);
  const others = task.links.filter((l) => l.kind === "session" && l.target !== assigned?.target).reverse();
  if (!assigned && others.length === 0) return null;
  return (
    <Section title={assigned ? "맡은 세션" : "관련 세션"}>
      {assigned && <Assigned link={assigned} />}
      {others.length > 0 && (
        <ul aria-label="다른 세션">
          {others.map((link) => (
            <li key={link.target}>
              <Other link={link} />
            </li>
          ))}
        </ul>
      )}
    </Section>
  );
}

function Assigned({ link }: { link: TaskLink }) {
  const known = useAppStore((s) => Boolean(s.sessionsByKey[link.target]));
  const title = useSessionTitle(link.target);
  const provider = useAppStore((s) => s.providers.find((p) => p.id === s.sessionsByKey[link.target]?.provider)?.name);
  const missing = useMissing(link.target);
  const name = known ? title : link.label || "제목 없는 세션";
  return (
    <div className="flex items-center gap-3 rounded-lg border border-border bg-bg px-3 py-2.5 text-[12.5px]">
      <div className="flex-1 min-w-0 space-y-1">
        <div className="flex items-baseline gap-2 min-w-0">
          <span className="truncate text-[13px] font-medium text-text" title={name}>
            {name}
          </span>
          {provider && <span className="shrink-0 text-dim">{provider}</span>}
        </div>
        {known ? <SessionLine sessionKey={link.target} /> : <p className="text-dim">{missing}</p>}
      </div>
      {known && (
        <div className="flex shrink-0 flex-col gap-1.5 @md/task:flex-row">
          <Button title="다른 세션이 이어서 할 수 있게 인계 노트를 만듭니다" onClick={() => useUI.getState().setWorkDialog({ kind: "handoff", session: link.target })}>
            <NotebookPen size={13} aria-hidden /> 인계
          </Button>
          <Button onClick={() => useUI.getState().openSession(link.target)}>
            <MessageSquare size={13} aria-hidden /> 열기
          </Button>
        </div>
      )}
    </div>
  );
}

function Other({ link }: { link: TaskLink }) {
  const known = useAppStore((s) => Boolean(s.sessionsByKey[link.target]));
  const title = useSessionTitle(link.target);
  const missing = useMissing(link.target);
  if (!known) {
    return (
      <p className="flex items-baseline gap-2 px-2 py-1.5 text-[12.5px] text-dim">
        <span className="truncate" title={link.label}>
          {link.label || "제목 없는 세션"}
        </span>
        <span className="shrink-0 text-faint" title={missing}>
          목록에 없음
        </span>
      </p>
    );
  }
  return (
    <button
      type="button"
      onClick={() => useUI.getState().openSession(link.target)}
      className="w-full flex items-center gap-2 rounded-md px-2 py-1.5 pointer-coarse:min-h-11 text-left text-[12.5px] text-text hover:bg-panel2 cursor-pointer"
    >
      <StateDot sessionKey={link.target} />
      <span className="truncate" title={title}>
        {title}
      </span>
    </button>
  );
}

/** Why the page may not know a session. */
function useMissing(key: string): string {
  const provider = useAppStore((s) => s.providers.find((p) => p.id === providerOfSessionKey(key)));
  if (wasSessionRemoved(key)) return "이 세션은 목록에서 빠졌습니다. 삭제했거나 작업 경로를 정리했습니다.";
  if (provider && provider.lifecycle !== "running") return `${provider.name} Provider가 실행 중이 아니어서 이 세션을 볼 수 없습니다.`;
  return "이 세션은 목록에 없습니다. 삭제했거나 Provider의 등록 또는 저장소가 바뀌었을 수 있습니다.";
}
