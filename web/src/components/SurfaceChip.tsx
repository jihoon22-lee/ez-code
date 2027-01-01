import { LayoutPanelTop } from "lucide-react";
import { scopeLabel, type ScopedSurface } from "../lib/scoped-surfaces";
import { useUI } from "../store/ui-store";

/**
 * Marks the message that wrote the revision a Project's or Workspace's panel
 * shows. The panel itself is in the tools' Surface tab, which this opens.
 */
export function SurfaceChip({ panel, workspaceId }: { panel: ScopedSurface; workspaceId: string }) {
  const openToolFor = useUI((s) => s.openToolFor);
  const where = `${scopeLabel(panel.scope)} 화면 · ${panel.slot}`;
  return (
    <button
      type="button"
      data-surface-chip={panel.id}
      onClick={() => openToolFor(panel.project, panel.workspace || workspaceId, "surfaces")}
      title={`${where} (r${panel.revision}) 열기`}
      className="touch-hit inline-flex min-h-[24px] max-w-full items-center gap-1.5 text-13 text-dim hover:text-text cursor-pointer"
    >
      <LayoutPanelTop size={12} className="text-accent shrink-0" />
      <span className="truncate">{where}</span>
      <span className="text-faint tabular-nums shrink-0">r{panel.revision}</span>
      <span className="truncate text-text">{panel.title}</span>
    </button>
  );
}
