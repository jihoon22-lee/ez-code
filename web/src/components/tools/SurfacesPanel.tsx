import { useState } from "react";
import { LayoutPanelTop, Play, RefreshCw, Trash2 } from "lucide-react";
import { hasScopedSurfaces, panelEntry, scopeLabel, splitPanels, type ScopedSurface, type SurfaceAction } from "../../lib/scoped-surfaces";
import { cn, formatRelativeTime } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { invalidateProjectPanels, pressSurfaceAction, removeScopedSurface, useProjectPanels } from "../../store/scoped-surfaces";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { Badge, Button, EmptyState } from "../../ui/primitives";
import { RichCard } from "../RichCard";

/** Who a panel's buttons send their prompt to: the session that wrote the revision shown. */
export function writerLabel(panel: Pick<ScopedSurface, "sessionGone" | "sessionTitle">): string {
  if (panel.sessionGone) return "세션 없음";
  return panel.sessionTitle?.trim() || "제목 없는 세션";
}

/**
 * The tools tab's Surface panel: what agents put in the panels of this
 * Project and of the Workspace the tools follow. Each slot shows its
 * revision and the session that wrote it; its buttons send that session a
 * prompt, and the user can remove a slot.
 */
export function SurfacesPanel({
  projectId,
  workspaceId,
  workspaceName,
}: {
  projectId: string;
  workspaceId: string;
  workspaceName: string;
}) {
  const enabled = useAppStore((s) => hasScopedSurfaces(s.features));
  const query = useProjectPanels(projectId, workspaceId, enabled);
  const [removing, setRemoving] = useState<ScopedSurface | null>(null);
  const panels = query.data ?? [];
  const { project, workspace } = splitPanels(panels, workspaceId);

  if (!enabled) {
    return <div className="p-4 text-[12.5px] text-faint">이 Daemon은 프로젝트·작업 경로 Surface를 지원하지 않습니다.</div>;
  }

  return (
    <div className="h-full overflow-y-auto p-3 space-y-4" data-surfaces-panel>
      {query.error !== undefined && (
        <div className="flex items-center justify-between gap-2 rounded-md border border-warning/35 bg-warning/10 px-3 py-2 text-[12px] text-warning">
          <span>{query.data ? "Surface를 새로 읽지 못했습니다. 표시된 내용이 오래되었을 수 있습니다." : "Surface를 불러오지 못했습니다."}</span>
          <Button size="xs" variant="secondary" onClick={() => invalidateProjectPanels(projectId)}>
            <RefreshCw size={12} /> 다시 읽기
          </Button>
        </div>
      )}
      {query.data === undefined && query.error === undefined ? (
        <div className="text-[12px] text-faint">Surface 불러오는 중…</div>
      ) : project.length === 0 && workspace.length === 0 ? (
        <EmptyState
          icon={<LayoutPanelTop size={18} />}
          title="표시된 Surface가 없습니다"
          description="에이전트가 이 프로젝트나 작업 경로의 패널에 쓴 화면이 여기에 나타납니다."
        />
      ) : (
        <>
          <PanelSection title="프로젝트" panels={project} workspaceId={workspaceId} onRemove={setRemoving} />
          <PanelSection title={`작업 경로 · ${workspaceName}`} panels={workspace} workspaceId={workspaceId} onRemove={setRemoving} />
        </>
      )}
      <ConfirmDialog
        open={Boolean(removing)}
        onOpenChange={(open) => !open && setRemoving(null)}
        title="Surface 지우기"
        description={
          removing
            ? `${scopeLabel(removing.scope)} 패널의 "${removing.slot}" 화면을 지웁니다.` +
              (removing.state === "pending" ? " 응답을 기다리던 양식은 답 없이 끝납니다." : "")
            : ""
        }
        confirmLabel="지우기"
        danger
        onConfirm={async () => {
          if (!removing) return;
          const result = await removeScopedSurface(removing);
          if (!result.ok) toast("화면을 지우지 못했습니다", "error", result.message);
        }}
      />
    </div>
  );
}

function PanelSection({
  title,
  panels,
  workspaceId,
  onRemove,
}: {
  title: string;
  panels: ScopedSurface[];
  workspaceId: string;
  onRemove: (panel: ScopedSurface) => void;
}) {
  return (
    <section className="space-y-2">
      <h3 className="text-[11.5px] font-semibold uppercase tracking-wider text-faint">{title}</h3>
      {panels.length === 0 ? (
        <p className="text-[12px] text-faint">표시된 화면이 없습니다.</p>
      ) : (
        panels.map((panel) => <PanelItem key={panel.id} panel={panel} workspaceId={workspaceId} onRemove={onRemove} />)
      )}
    </section>
  );
}

function PanelItem({
  panel,
  workspaceId,
  onRemove,
}: {
  panel: ScopedSurface;
  workspaceId: string;
  onRemove: (panel: ScopedSurface) => void;
}) {
  const openSession = useUI((s) => s.openSession);
  const [pressing, setPressing] = useState("");
  const writer = writerLabel(panel);

  async function press(action: SurfaceAction) {
    if (pressing) return;
    setPressing(action.id);
    try {
      const result = await pressSurfaceAction(panel, action);
      if (result.ok) toast(`"${action.label}"을(를) ${writer} 세션의 대기열에 넣었습니다`, "success");
      else toast("동작을 보내지 못했습니다", "error", result.message);
    } finally {
      setPressing("");
    }
  }

  return (
    <article
      data-surface-slot={panel.slot}
      data-surface-scope={panel.scope}
      data-surface-revision={panel.revision}
      className="rounded-lg border border-border bg-panel2/30 p-2"
    >
      <div className="flex flex-wrap items-center gap-1.5 px-1 text-[11px] text-dim">
        <Badge className="text-[10.5px]">{scopeLabel(panel.scope)}</Badge>
        <span className="font-mono text-text truncate max-w-[10rem]" title={panel.slot}>{panel.slot}</span>
        <span className="tabular-nums">r{panel.revision}</span>
        <span aria-hidden>·</span>
        {panel.sessionGone ? (
          <span data-surface-writer="gone" className="text-faint">{writer}</span>
        ) : (
          <button
            type="button"
            data-surface-writer
            onClick={() => openSession(panel.session)}
            className="truncate max-w-[12rem] hover:text-text underline-offset-2 hover:underline cursor-pointer"
            title={`${writer} 세션 열기`}
          >
            {writer}
          </button>
        )}
        <span className="text-faint tabular-nums">{formatRelativeTime(panel.updated)}</span>
        <button
          type="button"
          aria-label={`${panel.slot} 화면 지우기`}
          title="화면 지우기"
          onClick={() => onRemove(panel)}
          className="ml-auto touch-hit h-6 w-6 inline-flex items-center justify-center rounded-md text-faint hover:text-danger hover:bg-panel2 cursor-pointer"
        >
          <Trash2 size={13} />
        </button>
      </div>
      <RichCard
        entry={panelEntry(panel)}
        workspaceId={panel.workspace || workspaceId}
        answerRoute="panel"
        onSubmitted={() => invalidateProjectPanels(panel.project)}
      />
      {panel.actions.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5 px-1">
          {panel.actions.map((action) => (
            <Button
              key={action.id}
              size="xs"
              variant="secondary"
              data-surface-action={action.id}
              disabled={panel.sessionGone || pressing !== ""}
              title={
                panel.sessionGone
                  ? "이 화면을 쓴 세션이 없어 동작을 보낼 수 없습니다."
                  : `${writer} 세션의 대기열에 프롬프트를 넣습니다`
              }
              onClick={() => void press(action)}
              className="max-w-full"
            >
              <Play size={11} className={cn(pressing === action.id && "animate-pulse")} />
              <span className="truncate">{action.label}</span>
              <span className="text-faint truncate">→ {writer}</span>
            </Button>
          ))}
        </div>
      )}
    </article>
  );
}
