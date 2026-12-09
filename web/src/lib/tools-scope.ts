// A sidebar menu can point the workspace tools (files, Git, terminal) at a
// project or workspace other than the focused session's. The pointer belongs
// to the session that was focused when it was set: focusing another session
// hands the tools back to that session's own context.

export interface ToolsScope {
  projectId: string;
  workspaceId: string;
  /** The focused session key when the scope was set ("" when none). */
  forKey: string;
}

/** The scope in force for the currently focused session, or null. */
export function activeToolsScope(scope: ToolsScope | null, focusedKey: string): ToolsScope | null {
  return scope && scope.forKey === focusedKey ? scope : null;
}
