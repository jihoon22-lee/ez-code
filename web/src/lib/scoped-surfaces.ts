// The panels of a Project and of its Workspaces (scoped surfaces) and the
// app's status surface, as the Daemon serves them (scoped_surface.go and
// status_surface.go). An agent fills a slot of its session's Workspace or
// Project panel; a later write replaces it as the slot's next revision.
// Kept apart from the components so the tools tab, the overview and the
// conversation read them the same way.
import type { GeneratedSurfaceEntry, SurfaceBlock, SurfaceDocument } from "./types";

/** `GET /api/projects/{id}/surfaces`, `/api/surfaces/{id}/…` and `GET /api/surfaces/status`. */
export const SCOPED_SURFACES_FEATURE = "scoped-surfaces-v1";

export function hasScopedSurfaces(features: readonly string[]): boolean {
  return features.includes(SCOPED_SURFACES_FEATURE);
}

/** A button an agent put on its panel. Pressed, it queues a prompt for the session that wrote the panel. */
export interface SurfaceAction {
  id: string;
  label: string;
}

export interface ScopedSurface {
  id: string;
  scope: "workspace" | "project";
  slot: string;
  project: string;
  workspace?: string;
  /** The session that wrote the revision shown; its buttons send their prompt there. */
  session: string;
  sessionTitle?: string;
  /** The writer is no longer registered: its buttons are refused. */
  sessionGone?: boolean;
  message: string;
  call?: string;
  kind: string;
  title: string;
  fallback: string;
  state: "pending" | "ready" | "retired";
  revision: number;
  /** Changes with every revision: an answer, a press or a removal names the one it was made against. */
  version: string;
  created: number;
  updated: number;
  document?: SurfaceDocument;
  actions: SurfaceAction[];
}

export interface StatusSurface {
  document: SurfaceDocument;
  /** `block_<index>` of a row -> the session it points to. */
  targets: Record<string, string>;
  revision: number;
  /** Per Project: its panels, and its forms that wait for an answer. */
  projects: Record<string, { surfaces: number; pending: number }>;
}

export const STATUS_SURFACE_PATH = "/api/surfaces/status";

export function projectSurfacesPath(project: string, workspace?: string): string {
  const base = `/api/projects/${encodeURIComponent(project)}/surfaces`;
  return workspace ? `${base}?workspace=${encodeURIComponent(workspace)}` : base;
}

export function surfaceActionPath(id: string): string {
  return `/api/surfaces/${encodeURIComponent(id)}/action`;
}

export function surfaceRemovePath(id: string, version: string): string {
  return `/api/surfaces/${encodeURIComponent(id)}?version=${encodeURIComponent(version)}`;
}

/**
 * Where a form's answer goes. A panel answers through the surface's own
 * route; the writer's timeline through the session's, as a v0.9.0 web does.
 * Either settles the same waiting call, once.
 */
export function surfaceAnswerPath(entry: Pick<GeneratedSurfaceEntry, "session" | "id">, route: "session" | "panel"): string {
  return route === "panel"
    ? `/api/surfaces/${encodeURIComponent(entry.id)}/answer`
    : `/api/sessions/${encodeURIComponent(entry.session)}/surfaces/${encodeURIComponent(entry.id)}/answer`;
}

/**
 * A panel as the surface card draws it. The session is the writer, so what
 * was typed into a waiting form is the same draft in the panel and in the
 * writer's timeline.
 */
export function panelEntry(panel: ScopedSurface): GeneratedSurfaceEntry {
  return {
    id: panel.id,
    call: panel.call,
    session: panel.session,
    message: panel.message,
    kind: panel.kind,
    title: panel.title,
    fallback: panel.fallback,
    state: panel.state,
    created: panel.created,
    version: panel.state === "pending" ? panel.version : undefined,
    document: panel.document,
    scope: panel.scope,
    slot: panel.slot,
  };
}

export function scopeLabel(scope: "workspace" | "project"): string {
  return scope === "project" ? "프로젝트" : "작업 경로";
}

/** The Project's panels, and those of the Workspace named. */
export function splitPanels(panels: readonly ScopedSurface[], workspace: string) {
  return {
    project: panels.filter((p) => p.scope === "project"),
    workspace: panels.filter((p) => p.scope === "workspace" && p.workspace === workspace),
  };
}

/**
 * The panels a session wrote, by the message that wrote the revision shown,
 * for a chip on that message. A form that still waits is drawn whole by the
 * timeline (the session's own list has it), so it gets no chip.
 */
export function chipsByMessage(
  panels: readonly ScopedSurface[],
  session: string,
  timeline: readonly Pick<GeneratedSurfaceEntry, "id" | "state">[],
): Map<string, ScopedSurface[]> {
  const drawn = new Set(timeline.filter((s) => s.state === "pending").map((s) => s.id));
  const chips = new Map<string, ScopedSurface[]>();
  for (const panel of panels) {
    if (panel.session !== session || !panel.message || drawn.has(panel.id)) continue;
    const list = chips.get(panel.message);
    if (list) list.push(panel);
    else chips.set(panel.message, [panel]);
  }
  return chips;
}

export interface StatusRow {
  block: SurfaceBlock;
  /** The session the row opens; none for a row that only counts. */
  session?: string;
}

/** The status surface as the overview card draws it: the counts, then the rows. */
export function statusView(status: StatusSurface): { counts: SurfaceBlock[]; rows: StatusRow[] } {
  const blocks = status.document.blocks ?? [];
  const counts: SurfaceBlock[] = [];
  const rows: StatusRow[] = [];
  blocks.forEach((block, index) => {
    if (block.kind === "metric") counts.push(block);
    else rows.push({ block, session: status.targets[`block_${index}`] });
  });
  return { counts, rows };
}
