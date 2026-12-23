// What is registered to run in a Project, in its settings.
import type { ReactNode } from "react";
import { projectCommands, useProjectCommands } from "../../store/flow";
import { useUI } from "../../store/ui-store";
import { refusalText } from "../../store/work-actions";
import { Button } from "../../ui/primitives";

export function ProjectCommandsSection({ project }: { project: string }) {
  const { data, error } = useProjectCommands(project);
  const prepare = data?.commands.find((c) => c.kind === "prepare");
  const checks = data?.commands.filter((c) => c.kind === "check") ?? [];
  const none = !prepare && !checks.length;
  return (
    <section aria-label="명령" className="space-y-1.5 pt-3 border-t border-border">
      <div className="flex items-center justify-between gap-2">
        <h3 className="text-[12px] font-semibold text-dim">명령</h3>
        {data && (
          <Button size="xs" className="touch-hit" onClick={() => useUI.getState().setFlowDialog({ kind: "commands", project })}>
            {none ? "명령 등록" : "명령 고치기"}
          </Button>
        )}
      </div>
      {!data ? (
        <div className="flex flex-wrap items-center gap-2 text-[12.5px] text-dim">
          {error ? refusalText(error) : "읽는 중…"}
          {Boolean(error) && (
            <Button size="xs" className="touch-hit" onClick={() => void projectCommands.reload(project)}>
              다시 시도
            </Button>
          )}
        </div>
      ) : none ? (
        <p className="text-[12.5px] text-dim">새 Worktree에서 먼저 실행할 준비 명령과, 변경을 확인하는 검사를 등록할 수 있습니다.</p>
      ) : (
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-[12.5px]">
          <Row label="준비 명령">{prepare ? <span className="font-mono text-[12px]">{prepare.script.trim().split("\n")[0]}</span> : <span className="text-dim">없음</span>}</Row>
          <Row label="검사">{checks.length ? checks.map((c) => c.name).join(", ") : <span className="text-dim">없음</span>}</Row>
        </dl>
      )}
    </section>
  );
}

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <>
      <dt className="text-dim">{label}</dt>
      <dd className="truncate text-text">{children}</dd>
    </>
  );
}
