import { Folder, GitBranch } from "lucide-react";
import { useMemo } from "react";
import { sameNameHints } from "../../lib/project-names";
import type { Project, Workspace } from "../../lib/types";
import { workspaceLabel } from "../../lib/utils";
import { BARE_SELECT } from "../composer/bare-button";
import { OwnWorktree } from "../work/OwnWorktree";

/** Where a new session works: the line above its first message. */
export function StartPlace({ projects, project, workspace, worktree, branch, disabled, onProject, onWorkspace, onWorktree, onBranch }: {
  projects: Project[];
  project: Project;
  workspace?: Workspace;
  /** The session gets a Worktree of its own, on that branch. */
  worktree: boolean;
  branch: string;
  disabled: boolean;
  onProject: (id: string) => void;
  onWorkspace: (id: string) => void;
  onWorktree: (on: boolean) => void;
  onBranch: (name: string) => void;
}) {
  const hints = useMemo(() => sameNameHints(projects), [projects]);
  return (
    <div data-start-place className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 text-13 text-dim">
      <span className="inline-flex min-w-0 max-w-full items-center" title={project.directory}>
        <Folder size={14} aria-hidden className="shrink-0 text-folder" />
        <select aria-label="프로젝트 선택" value={project.id} disabled={disabled} onChange={(e) => onProject(e.target.value)} className={BARE_SELECT}>
          {projects.map((p) => (
            <option key={p.id} value={p.id}>{[p.name, hints.get(p.id)].filter(Boolean).join(" · ")}</option>
          ))}
        </select>
      </span>
      {workspace && (
        <span className="inline-flex min-w-0 max-w-full items-center" title={workspace.directory}>
          <GitBranch size={14} aria-hidden className="shrink-0 text-faint" />
          {project.workspaces.length > 1 ? (
            <select aria-label="작업 경로 선택" value={workspace.id} disabled={disabled} onChange={(e) => onWorkspace(e.target.value)} className={BARE_SELECT}>
              {project.workspaces.map((w) => (
                <option key={w.id} value={w.id}>{workspaceLabel(w)}</option>
              ))}
            </select>
          ) : (
            <span className="min-w-0 truncate px-2">{workspaceLabel(workspace)}</span>
          )}
        </span>
      )}
      {workspace?.branch && (
        <OwnWorktree
          label="새 Worktree에서 시작"
          advice="새 Worktree에서 시작하면 서로의 파일을 건드리지 않습니다."
          checked={worktree}
          branch={branch}
          usual="비우면 session-날짜-시각"
          workspace={workspace.id}
          disabled={disabled}
          onChange={onWorktree}
          onBranch={onBranch}
        />
      )}
    </div>
  );
}
