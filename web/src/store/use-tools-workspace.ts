import { useMemo } from "react";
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
  return useMemo(
    () => ({
      ...resolveToolsWorkspace({ projects, focusedKey, session: focusedSession, toolsScope, picked, workspaceByProject }),
      focusedKey,
      focusedSession,
    }),
    [projects, focusedKey, focusedSession, toolsScope, picked, workspaceByProject],
  );
}
