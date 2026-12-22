// The Project boundary's pieces (lib/project-boundary.ts): the approvals of
// content from another Project above the composer, the composer's picker of
// other Workspaces' files and session results, the session header's chip of
// grants, and the saved grants in the Project settings and the Provider
// manager. Each shows only with a Daemon that announces `project-scope-v1`.

import { useCallback, useEffect, useMemo, useState } from "react";
import { FileText, MessageSquare, ShieldAlert, ShieldCheck, X } from "lucide-react";
import { api, ApiError } from "../lib/api";
import {
  activeGrants,
  BOUNDARY_TERMS,
  grantsPath,
  hasProjectScope,
  projectScopeView,
  SAVED_GRANTS_PATH,
  savedGrantLine,
  savedGrantPath,
  transferMessage,
  transfersPath,
  type BoundaryGrant,
  type BoundaryGrants,
  type SavedGrant,
  type SavedGrants,
  type TransferApproval,
} from "../lib/project-boundary";
import type { Project, Provider, Session } from "../lib/types";
import { cn, formatRelativeTime, workspaceLabel } from "../lib/utils";
import { streamBus, useAppStore } from "../store/app-store";
import { rememberApproval } from "../store/boundary-transfers";
import type { ComposerReference } from "../store/composer-memory";
import { toast } from "../store/toast-store";
import { Modal } from "../ui/dialog";
import { Badge, Button, Input, Select } from "../ui/primitives";

const failure = (err: unknown) => (err instanceof ApiError ? err.message : undefined);

/**
 * The approvals a session's prompt waits for, above its composer: content
 * from another Project goes to the session's model only after the user
 * allows it here once. `tick` reads them again (after a refused send).
 */
export function BoundaryTransfers({ session, tick }: { session: Pick<Session, "key">; tick: number }) {
  const [items, setItems] = useState<TransferApproval[]>([]);
  const [busy, setBusy] = useState("");
  const load = useCallback(async () => {
    try {
      const res = await api<{ transfers?: TransferApproval[] }>(transfersPath(session.key));
      setItems(Array.isArray(res?.transfers) ? res.transfers : []);
    } catch {
      // What is shown stays; the next event reads them again.
    }
  }, [session.key]);
  useEffect(() => {
    setItems([]);
  }, [session.key]);
  useEffect(() => {
    void load();
  }, [load, tick]);
  useEffect(() => streamBus.onBoundary((e) => { if (e.session === session.key) void load(); }), [load, session.key]);
  useEffect(() => streamBus.onResync(() => void load()), [load]);

  async function answer(t: TransferApproval, action: "once" | "reject") {
    if (busy) return;
    setBusy(t.id);
    try {
      const answered = await api<TransferApproval>(transfersPath(session.key, t.id), { method: "POST", body: { action } });
      if (action === "once") {
        rememberApproval({ ...t, ...(answered ?? {}), session: session.key });
        toast(BOUNDARY_TERMS.transferApproved, "info");
      }
    } catch (err) {
      toast(BOUNDARY_TERMS.transferFailed, "error", failure(err));
    } finally {
      setBusy("");
      void load();
    }
  }

  if (items.length === 0) return null;
  return (
    <div className="mb-2 space-y-2" aria-label={BOUNDARY_TERMS.transferTitle}>
      {items.map((t) => (
        <div key={t.id} data-boundary="transfer" className="rounded-lg bg-panel border border-status-input/45 p-3 space-y-2 shadow-sm">
          <div className="flex items-start gap-2">
            <ShieldAlert size={16} className="mt-0.5 shrink-0 text-status-input" />
            <div className="min-w-0 space-y-1">
              <div className="flex flex-wrap items-center gap-1.5">
                <span className="text-[13px] font-semibold text-text">{BOUNDARY_TERMS.transferTitle}</span>
                <Badge className="text-[12px] text-warning bg-warning/12 border-warning/35">{BOUNDARY_TERMS.badge}</Badge>
              </div>
              <div className="text-[12px] text-text leading-relaxed break-words">{transferMessage(t)}</div>
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" variant="primary" disabled={Boolean(busy)} onClick={() => void answer(t, "once")}>
              {BOUNDARY_TERMS.once}
            </Button>
            <Button size="sm" variant="danger" disabled={Boolean(busy)} onClick={() => void answer(t, "reject")}>
              <X size={13} /> {BOUNDARY_TERMS.reject}
            </Button>
          </div>
        </div>
      ))}
    </div>
  );
}

/** Reads a Workspace's file list or name search the way the composer's @ search does. */
function fileList(res: { matches?: { path: string }[]; entries?: { path: string; kind: string }[] } | null | undefined): string[] {
  if (!res) return [];
  if (res.matches) return res.matches.map((m) => m.path);
  return (res.entries ?? []).filter((e) => e.kind === "file").map((e) => e.path);
}

/**
 * Picks a file of another Workspace, or another session's result, as a
 * reference of the composer. Files of the session's own Workspace keep the @
 * search; another Project's content is approved before it is sent.
 */
export function ReferencePicker({
  open,
  onOpenChange,
  session,
  onPick,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  session: Pick<Session, "key" | "project" | "workspace">;
  onPick: (ref: ComposerReference) => void;
}) {
  if (!open) return null;
  return <ReferencePickerModal open={open} onOpenChange={onOpenChange} session={session} onPick={onPick} />;
}

function ReferencePickerModal({
  open,
  onOpenChange,
  session,
  onPick,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  session: Pick<Session, "key" | "project" | "workspace">;
  onPick: (ref: ComposerReference) => void;
}) {
  const projects = useAppStore((s) => s.projects);
  const sessions = useAppStore((s) => s.sessions);
  const [tab, setTab] = useState<"files" | "sessions">("files");
  const places = useMemo(
    () =>
      projects.flatMap((p) =>
        (p.workspaces ?? [])
          .filter((w) => w.id !== session.workspace)
          .map((w) => ({ project: p, workspace: w, label: `${p.name} · ${workspaceLabel(w, p.name)}` })),
      ),
    [projects, session.workspace],
  );
  const [workspaceId, setWorkspaceId] = useState("");
  const place = places.find((x) => x.workspace.id === workspaceId) ?? places[0];
  const [term, setTerm] = useState("");
  const [files, setFiles] = useState<string[]>([]);
  const [filter, setFilter] = useState("");

  useEffect(() => {
    if (!open || tab !== "files" || !place) return;
    const ac = new AbortController();
    const q = term.trim();
    const id = encodeURIComponent(place.workspace.id);
    const timer = window.setTimeout(() => {
      const url = q ? `/api/workspaces/${id}/search?mode=name&q=${encodeURIComponent(q)}&limit=20` : `/api/workspaces/${id}/files?limit=25`;
      void api<{ matches?: { path: string }[]; entries?: { path: string; kind: string }[] }>(url, { signal: ac.signal })
        .then((res) => { if (!ac.signal.aborted) setFiles(fileList(res)); })
        .catch(() => { if (!ac.signal.aborted) setFiles([]); });
    }, q ? 150 : 0);
    return () => {
      window.clearTimeout(timer);
      ac.abort();
    };
  }, [open, tab, place, term]);

  const results = useMemo(() => {
    const q = filter.trim().toLowerCase();
    return sessions
      .filter((s) => s.key !== session.key && !s.readOnlyReview)
      .filter((s) => !q || (s.title ?? "").toLowerCase().includes(q))
      .sort((a, b) => (b.updated ?? 0) - (a.updated ?? 0))
      .slice(0, 30);
  }, [sessions, session.key, filter]);

  const projectName = (id: string) => projects.find((p) => p.id === id)?.name ?? id;
  const crossing = (projectId: string) => projectId !== session.project;

  function pick(ref: ComposerReference) {
    onPick(ref);
    onOpenChange(false);
  }

  return (
    <Modal open={open} onOpenChange={onOpenChange} title={BOUNDARY_TERMS.pickerTitle} description={BOUNDARY_TERMS.pickerCrossing}>
      <div className="space-y-3" data-boundary="picker">
        <div className="flex gap-1" role="tablist">
          {(["files", "sessions"] as const).map((t) => (
            <button
              key={t}
              type="button"
              role="tab"
              aria-selected={tab === t}
              onClick={() => setTab(t)}
              className={cn(
                "inline-flex items-center gap-1 px-2.5 h-7 rounded-md border text-[12px] cursor-pointer",
                tab === t ? "bg-accent/15 border-accent/45 text-accent font-medium" : "bg-panel2 border-border text-dim hover:text-text",
              )}
            >
              {t === "files" ? <FileText size={12} /> : <MessageSquare size={12} />}
              {t === "files" ? BOUNDARY_TERMS.pickerFiles : BOUNDARY_TERMS.pickerSessions}
            </button>
          ))}
        </div>

        {tab === "files" ? (
          places.length === 0 || !place ? (
            <div className="text-[12px] text-dim">{BOUNDARY_TERMS.pickerNoWorkspaces}</div>
          ) : (
            <div className="space-y-2">
              <label className="block space-y-1">
                <span className="text-[12px] font-medium text-dim">{BOUNDARY_TERMS.pickerWorkspace}</span>
                <Select value={place.workspace.id} onChange={(e) => setWorkspaceId(e.target.value)} className="w-full">
                  {places.map((x) => (
                    <option key={x.workspace.id} value={x.workspace.id}>
                      {x.label}
                      {crossing(x.project.id) ? ` (${BOUNDARY_TERMS.badge})` : ""}
                    </option>
                  ))}
                </Select>
              </label>
              <Input value={term} onChange={(e) => setTerm(e.target.value)} placeholder={BOUNDARY_TERMS.pickerSearch} aria-label={BOUNDARY_TERMS.pickerSearch} />
              <div className="max-h-64 overflow-y-auto space-y-0.5">
                {files.length === 0 ? (
                  <div className="text-[12px] text-faint px-1 py-2">{BOUNDARY_TERMS.pickerNoFiles}</div>
                ) : (
                  files.map((path) => (
                    <button
                      key={path}
                      type="button"
                      onClick={() => pick({ kind: "file", value: path, workspace: place.workspace.id, label: `${place.label}: ${path}` })}
                      className="w-full text-left px-2 py-1.5 rounded-md text-[12px] font-mono text-text hover:bg-panel2 truncate cursor-pointer"
                    >
                      {path}
                    </button>
                  ))
                )}
              </div>
            </div>
          )
        ) : (
          <div className="space-y-2">
            <Input value={filter} onChange={(e) => setFilter(e.target.value)} placeholder={BOUNDARY_TERMS.pickerSessionSearch} aria-label={BOUNDARY_TERMS.pickerSessionSearch} />
            <div className="max-h-64 overflow-y-auto space-y-0.5">
              {results.length === 0 ? (
                <div className="text-[12px] text-faint px-1 py-2">{BOUNDARY_TERMS.pickerNoSessions}</div>
              ) : (
                results.map((s) => (
                  <button
                    key={s.key}
                    type="button"
                    onClick={() =>
                      pick({ kind: "session", value: s.key, workspace: s.workspace, label: `${BOUNDARY_TERMS.sessionResult} · ${s.title || "제목 없는 세션"}` })
                    }
                    className="w-full flex items-center justify-between gap-2 text-left px-2 py-1.5 rounded-md text-[12px] hover:bg-panel2 cursor-pointer"
                  >
                    <span className="truncate text-text">{s.title || "제목 없는 세션"}</span>
                    <span className={cn("shrink-0 text-[12px]", crossing(s.project) ? "text-warning" : "text-faint")}>
                      {projectName(s.project)}
                    </span>
                  </button>
                ))
              )}
            </div>
          </div>
        )}
      </div>
    </Modal>
  );
}

/**
 * The session header's chip: how many grants of this session (and its
 * subagents) open another Project, listed with 취소. Nothing without grants.
 */
export function BoundaryGrantsChip({ session }: { session: Pick<Session, "key"> }) {
  const features = useAppStore((s) => s.features);
  const scoped = hasProjectScope(features);
  const [data, setData] = useState<BoundaryGrants | null>(null);
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState("");
  const load = useCallback(async () => {
    if (!scoped) return;
    try {
      const res = await api<BoundaryGrants>(grantsPath(session.key));
      setData(res && Array.isArray(res.grants) ? res : null);
    } catch {
      // What is shown stays; the next event reads it again.
    }
  }, [scoped, session.key]);
  useEffect(() => {
    setData(null);
    void load();
  }, [load]);
  const root = data?.session;
  useEffect(
    () => streamBus.onBoundary((e) => { if (e.session && (e.session === session.key || e.session === root)) void load(); }),
    [load, session.key, root],
  );
  useEffect(() => streamBus.onResync(() => void load()), [load]);

  async function revoke(g: BoundaryGrant) {
    if (busy) return;
    setBusy(g.id);
    try {
      await api(`${grantsPath(session.key)}/${encodeURIComponent(g.id)}`, { method: "DELETE" });
    } catch (err) {
      toast(BOUNDARY_TERMS.revokeFailed, "error", failure(err));
    } finally {
      setBusy("");
      void load();
    }
  }

  if (!scoped || !data || data.grants.length === 0) return null;
  const active = activeGrants(data.grants).length;
  return (
    <>
      <Button
        size="xs"
        variant="ghost"
        data-boundary="grants"
        onClick={() => setOpen(true)}
        title={BOUNDARY_TERMS.grantsTitle}
        className="text-warning"
      >
        <ShieldCheck size={12} />
        <span>
          {BOUNDARY_TERMS.chip} {active}
        </span>
      </Button>
      <Modal open={open} onOpenChange={setOpen} title={BOUNDARY_TERMS.grantsTitle} description={BOUNDARY_TERMS.grantsHelp}>
        <div className="space-y-2" data-boundary="grant-list">
          {data.grants.map((g) => (
            <div key={g.id} className="flex items-start justify-between gap-2 rounded-md bg-panel2 border border-border px-2.5 py-2">
              <div className="min-w-0 space-y-0.5 text-[12px]">
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="font-medium text-text">‘{g.targetName || g.target}’</span>
                  {g.invalid && <Badge className="text-[12px] text-danger bg-danger/12 border-danger/35">{BOUNDARY_TERMS.invalid}</Badge>}
                </div>
                <div className="font-mono text-[12px] text-dim break-all">{g.pattern}</div>
                <div className="text-[12px] text-faint">
                  {formatRelativeTime(g.created)}
                  {g.origin !== g.session ? ` · ${BOUNDARY_TERMS.subagent} · ${g.originTitle || g.origin}` : ""}
                </div>
                {g.invalid && <div className="text-[12px] text-danger">{g.invalid}</div>}
              </div>
              <Button size="xs" variant="ghost" disabled={Boolean(busy)} onClick={() => void revoke(g)}>
                {BOUNDARY_TERMS.revoke}
              </Button>
            </div>
          ))}
        </div>
      </Modal>
    </>
  );
}

/**
 * The saved grants that open another Project, for one Project or one
 * Provider, each with 취소; the Project's list also shows what the Daemon
 * removed on its own.
 */
export function SavedGrantRows({ project, provider }: { project?: string; provider?: string }) {
  const providers = useAppStore((s) => s.providers);
  const projects = useAppStore((s) => s.projects);
  const [data, setData] = useState<SavedGrants | null>(null);
  const [failed, setFailed] = useState(false);
  const [busy, setBusy] = useState("");
  const load = useCallback(async () => {
    try {
      const res = await api<SavedGrants>(SAVED_GRANTS_PATH);
      setData({ open: res?.open ?? [], removed: res?.removed ?? [] });
      setFailed(false);
    } catch {
      setFailed(true);
    }
  }, []);
  useEffect(() => {
    void load();
  }, [load]);
  useEffect(() => streamBus.onBoundary((e) => { if (e.provider) void load(); }), [load]);

  async function revoke(g: SavedGrant) {
    if (busy) return;
    setBusy(g.id);
    try {
      await api(savedGrantPath(g), { method: "DELETE" });
    } catch (err) {
      toast(BOUNDARY_TERMS.savedRevokeFailed, "error", failure(err));
    } finally {
      setBusy("");
      void load();
    }
  }

  const mine = (g: SavedGrant) => (!project || g.project === project) && (!provider || g.provider === provider);
  const open = (data?.open ?? []).filter(mine);
  const removed = project ? (data?.removed ?? []).filter(mine) : [];
  const providerName = (id: string) => providers.find((p) => p.id === id)?.name ?? id;
  const projectName = (id: string) => projects.find((p) => p.id === id)?.name ?? id;
  if (failed) return <div className="text-[12px] text-warning">{BOUNDARY_TERMS.savedReadFailed}</div>;
  if (open.length === 0 && removed.length === 0) return null;
  return (
    <div className="space-y-2" data-boundary="saved">
      {open.length > 0 && (
        <div className="space-y-1.5">
          <div className="text-[12px] font-medium text-warning">{BOUNDARY_TERMS.savedTitle}</div>
          <div className="text-[12px] text-faint">{BOUNDARY_TERMS.savedHelp}</div>
          {open.map((g) => (
            <div key={`${g.provider}:${g.id}`} className="flex items-start justify-between gap-2 rounded-md bg-panel2 border border-warning/35 px-2.5 py-2">
              <div className="min-w-0 space-y-0.5 text-[12px]">
                <div className="font-mono text-[12px] text-text break-all">{g.resource}</div>
                <div className="text-[12px] text-dim">{savedGrantLine(g)}</div>
                <div className="text-[12px] text-faint">{provider ? projectName(g.project) : providerName(g.provider)}</div>
              </div>
              <Button size="xs" variant="ghost" disabled={Boolean(busy)} onClick={() => void revoke(g)} data-boundary="saved-revoke">
                {BOUNDARY_TERMS.revoke}
              </Button>
            </div>
          ))}
        </div>
      )}
      {removed.length > 0 && (
        <div className="space-y-1.5">
          <div className="text-[12px] font-medium text-dim">{BOUNDARY_TERMS.savedRemovedTitle}</div>
          <div className="text-[12px] text-faint">{BOUNDARY_TERMS.savedRemovedHelp}</div>
          {removed.map((g) => (
            <div key={`${g.provider}:${g.id}`} className="rounded-md bg-panel2 border border-border px-2.5 py-2 text-[12px] space-y-0.5">
              <div className="font-mono text-[12px] text-dim break-all">{g.resource}</div>
              <div className="text-[12px] text-faint">
                {savedGrantLine(g)} {providerName(g.provider)} · {formatRelativeTime(g.removed)}
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

/** One line of a Provider's `projectScope`, with its reason when it is not applied. */
export function ProjectScopeLine({ provider, withName }: { provider: Provider; withName?: boolean }) {
  const view = projectScopeView(provider);
  if (!view) return null;
  return (
    <div className="space-y-0.5" data-boundary="scope" data-scope={view.state}>
      <div className="flex items-center justify-between gap-2">
        <span className="text-faint shrink-0">{withName ? provider.name : BOUNDARY_TERMS.scopeRow}</span>
        <span className={cn("truncate", view.state === "applied" ? "text-success" : "text-warning")}>{view.label}</span>
      </div>
      {view.state !== "applied" && view.reason && <div className="text-[12px] text-dim">{view.reason}</div>}
    </div>
  );
}

/** The Project settings' section: the boundary's state on each running Provider, and the saved grants found here. */
export function ProjectBoundarySection({ project }: { project: Pick<Project, "id"> }) {
  const features = useAppStore((s) => s.features);
  const providers = useAppStore((s) => s.providers);
  if (!hasProjectScope(features)) return null;
  const running = providers.filter((p) => p.lifecycle === "running" && projectScopeView(p));
  return (
    <div className="space-y-2 pt-3 border-t border-border" data-boundary="settings">
      <div className="text-[12px] font-semibold text-dim">{BOUNDARY_TERMS.scopeRow}</div>
      <div className="text-[12px] text-faint leading-relaxed">
        이 Project의 세션이 다른 Project의 작업 경로에 접근하거나 그 내용을 가져오기 전에 허락을 받습니다.
      </div>
      {running.length > 0 && (
        <div className="text-[12px] space-y-1 bg-panel2/50 rounded-lg p-2.5 border border-border">
          {running.map((p) => (
            <ProjectScopeLine key={p.id} provider={p} withName />
          ))}
        </div>
      )}
      <SavedGrantRows project={project.id} />
    </div>
  );
}
