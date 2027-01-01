import { useMemo } from "react";
import { hasScopedSurfaces } from "../lib/scoped-surfaces";
import { TOOLS, type Tool, type ToolId } from "../lib/tools";
import { resolveToolsWorkspace, type ToolsWorkspace } from "../lib/tools-workspace";
import type { Session } from "../lib/types";
import { useAppStore } from "./app-store";
import { getFocusedSessionKey, useUI } from "./ui-store";

/**
 * The project and workspace the workspace tools work in, and the focused
 * session. Every place that needs "the current workspace" (right sidebar,
 * bottom-docked terminal, command palette) reads it here.
 */
export function useToolsWorkspace(): ToolsWorkspace & { focusedKey: string; focusedSession?: Session } {
  const projects = useAppStore((s) => s.projects);
  const focusedKey = useUI(getFocusedSessionKey);
  const focusedSession = useAppStore((s) => (focusedKey ? s.sessionsByKey[focusedKey] : undefined));
  const toolsScope = useUI((s) => s.toolsScope);
  const picked = useUI((s) => s.toolsPicked);
  const workspaceByProject = useUI((s) => s.workspaceByProject);
  const last = useUI((s) => s.toolsLast);
  return useMemo(
    () => ({
      ...resolveToolsWorkspace({ projects, focusedKey, session: focusedSession, toolsScope, picked, workspaceByProject, last }),
      focusedKey,
      focusedSession,
    }),
    [projects, focusedKey, focusedSession, toolsScope, picked, workspaceByProject, last],
  );
}

/**
 * The tools there are now, for their own row and the command palette: the
 * panels of agents only with a Daemon that has them, and the media of a
 * session only while one is focused whose Provider tells of them.
 */
export function useOfferedTools(): Tool[] {
  const surfaces = useAppStore((s) => hasScopedSurfaces(s.features));
  const focusedKey = useUI(getFocusedSessionKey);
  const media = useAppStore((s) => {
    const provider = s.sessionsByKey[focusedKey]?.provider;
    return s.features.includes("opencode-media-v2") && Boolean(s.providers.find((p) => p.id === provider)?.capabilities.sessionAssets);
  });
  return useMemo(() => {
    const there: Partial<Record<ToolId, boolean>> = { surfaces, media };
    return TOOLS.filter((t) => there[t.id] ?? true);
  }, [surfaces, media]);
}
