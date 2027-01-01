import { lazy, Suspense, useMemo, useState, type ReactNode } from "react";
import type { ToolId } from "../lib/tools";
import type { Project, Session, Workspace } from "../lib/types";
import { cn, workspaceLabel } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { useDirtyEditors } from "../store/editor-buffers";
import { useUI } from "../store/ui-store";
import { useOfferedTools, useToolsWorkspace } from "../store/use-tools-workspace";
import { changedPaths, useWorkspaceGit } from "../store/workspace-git";
import { Button } from "../ui/primitives";
import { ErrorBoundary } from "./ErrorBoundary";
import { ToolTabs, type ToolMark } from "./ToolTabs";

const ExtensionsPanel = lazy(() => import("./tools/ExtensionsPanel").then((m) => ({ default: m.ExtensionsPanel })));
const MediaAssetsPanel = lazy(() => import("./tools/MediaAssetsPanel").then((m) => ({ default: m.MediaAssetsPanel })));
const FilesPanel = lazy(() => import("./tools/FilesPanel").then((m) => ({ default: m.FilesPanel })));
const GitHubPanel = lazy(() => import("./tools/GitHubPanel").then((m) => ({ default: m.GitHubPanel })));
const GitPanel = lazy(() => import("./tools/GitPanel").then((m) => ({ default: m.GitPanel })));
const TerminalPanel = lazy(() => import("./tools/TerminalPanel").then((m) => ({ default: m.TerminalPanel })));
const UsageLoadPanel = lazy(() => import("./tools/UsageLoadPanel").then((m) => ({ default: m.UsageLoadPanel })));
const SurfacesPanel = lazy(() => import("./tools/SurfacesPanel").then((m) => ({ default: m.SurfacesPanel })));

export function RightSidebar({ mobile, onClose }: { mobile?: boolean; onClose?: () => void }) {
  // The project and workspace follow the focused pane (see lib/tools-workspace.ts).
  const { project, workspace, focusedSession } = useToolsWorkspace();
  const rightTab = useUI((s) => s.rightTab);
  const before = useUI((s) => s.toolsBefore);
  const docked = useUI((s) => s.terminalDockedBottom) && !mobile;
  const offered = useOfferedTools().filter((t) => !(docked && t.id === "terminal"));
  // A tool that is not offered now (the media of another session) gives way to the one seen before it.
  const shown = [rightTab, ...[...before].reverse()].find((id) => offered.some((t) => t.id === id)) ?? "files";
  const named = offered.filter((t) => !t.more || t.id === shown || before.includes(t.id));
  const marks = { git: useChanges(workspace?.id ?? ""), files: useUnsaved() };

  // A tool once looked at stays mounted while its name is here, so that files, diffs and terminals survive a switch.
  const [visited, setVisited] = useState<ReadonlySet<ToolId>>(() => new Set([shown]));
  if (!visited.has(shown)) setVisited(new Set([...visited, shown]));

  return (
    <div className={cn("flex flex-col h-full bg-panel min-w-0", !mobile && "border-l border-border")}>
      <ToolTabs named={named} more={offered.filter((t) => !named.includes(t))} shown={shown} marks={marks} onClose={onClose} />
      {project && workspace && <ToolsPlace project={project} workspace={workspace} session={focusedSession} />}
      <div className="flex-1 min-h-0 relative">
        {!project || !workspace ? (
          <div className="p-4 text-13 text-faint">프로젝트를 등록하면 도구를 쓸 수 있습니다.</div>
        ) : (
          <Suspense fallback={<div className="p-4 text-12 text-faint">도구 불러오는 중…</div>}>
            {named.filter((t) => visited.has(t.id)).map((t) => (
              <div key={t.id} className={t.id === shown ? "h-full" : "hidden"}>
                {/* One panel's crash stays in that panel. It clears when the tools move to another workspace. */}
                <ErrorBoundary scope={`${t.label} 도구`} resetKey={(t.id === "media" && focusedSession?.key) || workspace.id} compact>
                  <ToolPanel tool={t.id} active={t.id === shown} project={project} workspace={workspace} session={focusedSession} mobile={mobile} />
                </ErrorBoundary>
              </div>
            ))}
          </Suspense>
        )}
      </div>
    </div>
  );
}

function ToolPanel({ tool, active, project, workspace, session, mobile }: {
  tool: ToolId;
  active: boolean;
  project: Project;
  workspace: Workspace;
  session?: Session;
  mobile?: boolean;
}): ReactNode {
  const epoch = useAppStore((s) => s.providers.find((p) => p.id === session?.provider)?.epoch);
  const quoteSessionKey = session?.workspace === workspace.id ? session.key : undefined;
  switch (tool) {
    case "git":
      return <GitPanel key={workspace.id} workspaceId={workspace.id} mobile={mobile} quoteSessionKey={quoteSessionKey} />;
    case "files":
      return <FilesPanel key={workspace.id} workspaceId={workspace.id} mobile={mobile} active={active} quoteSessionKey={quoteSessionKey} />;
    case "terminal":
      return <TerminalPanel workspaceId={workspace.id} quoteSessionKey={quoteSessionKey} />;
    case "github":
      return <GitHubPanel key={workspace.id} workspaceId={workspace.id} projectId={project.id} mobile={mobile} />;
    case "usage":
      return <UsageLoadPanel projectId={project.id} active={active} />;
    case "extensions":
      return <ExtensionsPanel sessionKey={session?.key} workspaceId={workspace.id} providerId={session?.provider} />;
    case "surfaces":
      return <SurfacesPanel projectId={project.id} workspaceId={workspace.id} workspaceName={workspaceLabel(workspace)} />;
    case "media":
      return <MediaAssetsPanel key={JSON.stringify([session?.key, session?.storageScope, epoch])} sessionKey={session?.key} storageScope={session?.storageScope} />;
  }
}

/**
 * Where the tools work, in one line below their names. Nothing where it is
 * plain: the one workspace of the Project of the session beside them.
 */
function ToolsPlace({ project, workspace, session }: { project: Project; workspace: Workspace; session?: Session }) {
  const pick = useUI((s) => s.pickToolsWorkspace);
  const toSession = useUI((s) => s.toolsToSession);
  // The focused session's own workspace, while it is registered.
  const home = useAppStore((s) => s.projects.find((p) => p.id === session?.project)?.workspaces.find((w) => w.id === session?.workspace)?.id);
  const several = project.workspaces.length > 1;
  if (!several && home === workspace.id) return null;
  return (
    <div data-tools-place className="min-h-[34px] max-md:min-h-[44px] pointer-coarse:min-h-[44px] px-3 flex items-center gap-2 border-b border-border text-12 text-dim shrink-0">
      {project.id !== session?.project && (
        <span title={project.directory} className="truncate min-w-0 text-text font-medium">{project.name}</span>
      )}
      {several ? (
        // One line of text that can be changed, not a field beside the ones of the tool below.
        <select
          aria-label="도구 작업 경로"
          title={workspace.directory}
          value={workspace.id}
          onChange={(e) => pick(project.id, e.target.value)}
          className="h-24px max-md:h-32px pointer-coarse:h-32px max-w-full min-w-0 text-12 max-md:text-13 pointer-coarse:text-13 rounded-md bg-transparent text-dim hover:text-text cursor-pointer"
        >
          {project.workspaces.map((w) => (
            <option key={w.id} value={w.id}>{workspaceLabel(w)}</option>
          ))}
        </select>
      ) : (
        <span title={workspace.directory} className="truncate flex-1 min-w-0">{workspaceLabel(workspace)}</span>
      )}
      {home && home !== workspace.id && (
        <Button size="24" variant="ghost" className="touch-hit ml-auto shrink-0" title="지금 보는 세션의 작업 경로로 돌아갑니다" onClick={toSession}>
          세션 경로로
        </Button>
      )}
    </div>
  );
}

/** How many files have changed in the workspace. */
function useChanges(workspace: string): ToolMark | undefined {
  const { data } = useWorkspaceGit(workspace);
  return useMemo(() => {
    const files = new Set(changedPaths(data)).size;
    if (files === 0) return undefined;
    const count = `${files}${data?.truncated ? "+" : ""}`;
    return { mark: count, says: data?.truncated ? `바뀐 파일 ${files}개 이상` : `바뀐 파일 ${files}개` };
  }, [data]);
}

/** Files with edits that are not saved, in any workspace. */
function useUnsaved(): ToolMark | undefined {
  const projects = useAppStore((s) => s.projects);
  const unsaved = useDirtyEditors();
  return useMemo(() => {
    if (unsaved.length === 0) return undefined;
    const workspaces = projects.flatMap((p) => p.workspaces);
    const where = (id: string) => {
      const ws = workspaces.find((w) => w.id === id);
      return ws ? workspaceLabel(ws) : id;
    };
    return {
      mark: <span className="h-1.5 w-1.5 rounded-full bg-warning" />,
      says: `저장 안 됨 (${unsaved.length})`,
      title: `저장 안 됨: ${unsaved.map((u) => `${u.path} (${where(u.workspace)})`).join(", ")}`,
    };
  }, [unsaved, projects]);
}
