import { CalendarX } from "lucide-react";
import { SCHEDULE_NOTICE_HINT, type ScheduleNoticeItem } from "../../lib/schedule-notices";
import type { Project } from "../../lib/types";
import { workspaceLabel } from "../../lib/utils";
import { Badge, Button } from "../../ui/primitives";

/** Where a schedule runs, as its notice names it: the project and the workspace. */
export function noticePlace(item: Pick<ScheduleNoticeItem, "project" | "workspace">, projects: readonly Project[]): string {
  const project = projects.find((p) => p.id === item.project);
  const workspace = project?.workspaces.find((w) => w.id === item.workspace);
  if (!project) return "";
  return workspace ? `${project.name} · ${workspaceLabel(workspace, project.name)}` : project.name;
}

/**
 * A schedule whose target is gone, among what waits for the user: what is
 * gone, what the user can do, and the way to the schedule's edit dialog.
 */
export function ScheduleNoticeCard({ item, projects, onEdit }: { item: ScheduleNoticeItem; projects: readonly Project[]; onEdit: () => void }) {
  const place = noticePlace(item, projects);
  return (
    <div
      role="group"
      aria-label={`예약 ${item.name}`}
      data-schedule-notice={item.id}
      className="min-w-0 rounded-lg border border-warning/35 bg-panel p-3"
    >
      <div className="flex items-start gap-2.5">
        <CalendarX size={15} className="mt-0.5 shrink-0 text-warning" aria-hidden />
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <Badge className="text-warning border-warning/35 bg-warning/10">예약</Badge>
            <span className="min-w-0 truncate text-[13px] font-semibold text-text" title={item.name}>
              {item.name}
            </span>
            {!item.enabled && <span className="text-[11.5px] text-faint">꺼짐</span>}
          </div>
          <p className="mt-1 text-[12.5px] text-text break-words">{item.notice.message}</p>
          {place && (
            <p className="mt-0.5 truncate text-[12px] text-dim" title={place}>
              {place}
            </p>
          )}
          <p className="mt-1 text-[12px] text-dim break-words">{SCHEDULE_NOTICE_HINT}</p>
        </div>
      </div>
      <div className="mt-2 flex justify-end">
        <Button size="xs" variant="secondary" onClick={onEdit}>
          예약 편집
        </Button>
      </div>
    </div>
  );
}
