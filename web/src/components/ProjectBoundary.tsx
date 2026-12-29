// The Project boundary's pieces (lib/project-boundary.ts): the approvals of
// content from another Project above the composer, the composer's picker of
// other Workspaces' files and session results, the session header's chip of
// grants, and the saved grants in the Project settings and the Provider
// manager. These use `project-scope-v1`. Project grants also require v2.

import { useEffect, useMemo, useState } from "react";
import { FileText, MessageSquare, ShieldAlert, ShieldCheck, X } from "lucide-react";
import { MAX_REFERENCES, referenceUsage } from "../lib/prompt-limits";
import { useRead } from "../lib/use-read";
import { api, ApiError } from "../lib/api";
import {
  activeGrants,
  BOUNDARY_TERMS,
  grantsPath,
  hasProjectScope,
  PROJECT_GRANTS_FEATURE,
  projectGrantsPath,
  projectScopeView,
  SAVED_GRANTS_PATH,
  savedGrantLine,
  savedGrantPath,
  transferMessage,
  transferParts,
  transferSummary,
  transfersPath,
  type BoundaryGrant,
  type BoundaryGrants,
  type SavedGrant,
  type SavedGrants,
  type TransferApproval,
} from "../lib/project-boundary";
import type { Project, ProjectGrant, Provider, Session } from "../lib/types";
import { cn, formatRelativeTime, workspaceLabel } from "../lib/utils";
import { streamBus, useAppStore } from "../store/app-store";
import { transferStatus, type WaitingTransfer } from "../store/boundary-transfers";
import { forgetTransfer, usePendingPrompts } from "../store/pending-prompts";
import type { ComposerReference } from "../store/composer-memory";
import { useUI } from "../store/ui-store";
import { getFocusedSessionKey } from "../store/ui/focused-session";
import { toast } from "../store/toast-store";
import { Modal } from "../ui/dialog";
import { Badge, Button, Input, Select } from "../ui/primitives";

const failure = (err: unknown) => (err instanceof ApiError ? err.message : undefined);

// A decision may be made from any paired device. Only the writer holds
// the actual attachments, input and request ID for a separate send.
export function BoundaryTransfers({ session, tick = 0, onSend, onRestore }: {
  session: Pick<Session, "key">;
  tick?: number;
  onSend?: (id: string) => Promise<void>;
  onRestore?: (held: WaitingTransfer) => void;
}) {
  const [busy, setBusy] = useState("");
  const { waiting = [] } = usePendingPrompts(session.key);
  const path = transfersPath(session.key);
  const revision = path + ":" + waiting.map((t) => t.id).join(",");
  const { data, loading, error, again: load } = useRead(revision, tick, (signal) =>
    api<{ transfers?: TransferApproval[]; settled?: Record<string, string> }>(path, { signal }),
  );
  const items = Array.isArray(data?.transfers) ? data.transfers : [];
  useEffect(() => streamBus.onBoundary((e) => { if (e.session === session.key) load(); }), [load, session.key]);
  useEffect(() => streamBus.onResync(load), [load]);

  async function answer(t: TransferApproval, action: "once" | "reject") {
    if (busy) return;
    setBusy(t.id);
    try {
      const count = transferParts(t).length;
      await api(transfersPath(session.key, t.id), { method: "POST", body: { action, ...(count > 1 && { count }) } });
      if (action === "once") toast(BOUNDARY_TERMS.transferApproved, "info");
    } catch (err) {
      toast(BOUNDARY_TERMS.transferFailed, "error", failure(err));
    } finally {
      setBusy("");
      load();
    }
  }

  if (!items.length && !waiting.length && !error) return null;
  return (
    <div className="mb-2 max-h-[38dvh] overflow-y-auto space-y-2" aria-label={BOUNDARY_TERMS.transferTitle}>
      {error != null && <p role="alert" className="text-[12px] text-danger">전달 상태를 확인하지 못했습니다. <Button size="xs" onClick={load}>다시 시도</Button></p>}
      {items.map((t) => {
        const parts = transferParts(t);
        const original = waiting.find((item) => item.id === t.id)?.entry.text ?? t.preview;
        return (
          <div key={t.id} data-boundary="transfer" className="rounded-lg bg-panel border border-status-input/45 p-3 space-y-2 shadow-sm">
            <div className="flex flex-wrap items-center gap-1.5">
              <ShieldAlert size={16} className="text-status-input" />
              <span className="text-[13px] font-semibold text-text">{BOUNDARY_TERMS.transferTitle}</span>
              <Badge className="text-[12px] text-warning bg-warning/12 border-warning/35">{BOUNDARY_TERMS.badge}</Badge>
            </div>
            {original && <p className="max-h-20 overflow-auto whitespace-pre-wrap break-words text-[13px]">{original}</p>}
            {parts.length === 1 ? <div className="text-[12px] break-words">{transferMessage(t)}</div> :
              <div className="text-[12px] space-y-1">
                <p>다음 {parts.length}개 자료를 이 메시지와 함께 모델로 전달합니다.</p>
                <ul className="space-y-1">
                  {parts.map((part, i) => <li className="break-all" key={i}>{part.targetName} · {part.kind === "file" ? part.value : `세션 결과 · ${part.sourceName || part.value}`}</li>)}
                </ul>
              </div>}
            {parts.map((part, i) => {
              const summary = transferSummary(part);
              return summary && <p key={i} className={cn("text-[12px] break-all", part.partial ? "text-warning" : "text-dim")}>
                {parts.length > 1 && `${part.sourceName || part.value} · `}{summary}
              </p>;
            })}
            <div className="flex flex-wrap items-center gap-2">
              <Button size="sm" variant="primary" disabled={Boolean(busy)} onClick={() => void answer(t, "once")}>
                {parts.length > 1 && parts.length + "개 "}{BOUNDARY_TERMS.once}
              </Button>
              <Button size="sm" variant="danger" disabled={Boolean(busy)} onClick={() => void answer(t, "reject")}>
                <X size={13} /> {BOUNDARY_TERMS.reject}
              </Button>
            </div>
          </div>
        );
      })}
      {waiting.filter((held) => !items.some((t) => t.id === held.id)).map((held) => {
        const status = data?.settled?.[held.id];
        const checking = loading || !!error || !data;
        return (
          <div key={held.id} className="rounded-lg border border-border bg-panel px-3 py-2 space-y-2 text-[12px]" data-boundary="transfer-result">
            <p className="max-h-20 overflow-auto whitespace-pre-wrap break-words text-[13px]">{held.entry.text}</p>
            <p className="break-all text-dim">{held.entry.payload.references.map((r) => r.label ?? r.value).join(" · ")}</p>
            <p role="status">{checking ? "전달 상태 확인 중…" : transferStatus(status)}</p>
            {!checking && status === "approved" && <Button size="sm" variant="primary" disabled={!onSend} onClick={() => void onSend?.(held.id)}>승인한 메시지 전송</Button>}
            {!checking && onRestore && <Button size="sm" variant="ghost" onClick={() => onRestore(held)}>입력창에 복원</Button>}
            {!checking && status !== "approved" && <Button size="sm" variant="ghost" onClick={() => forgetTransfer(session.key, held.id)}>대기 원문 삭제</Button>}
          </div>
        );
      })}
    </div>
  );
}

interface ReferenceFile { path: string; size?: number }
interface ReferenceList { matches?: ReferenceFile[]; entries?: (ReferenceFile & { kind: string })[]; truncated?: boolean }

async function readReferences(url: string, search: boolean, signal: AbortSignal) {
  if (search) {
    await new Promise<void>((resolve) => {
      const timer = window.setTimeout(resolve, 150);
      signal.addEventListener("abort", () => { window.clearTimeout(timer); resolve(); }, { once: true });
    });
    signal.throwIfAborted();
  }
  const result = await api<ReferenceList>(url, { signal });
  const files = search ? result?.matches : result?.entries?.filter((entry) => entry.kind === "file");
  if (!Array.isArray(files) || !files.every((item) => item && typeof item.path === "string" && item.path)) {
    throw new Error("파일 목록 형식이 올바르지 않습니다.");
  }
  return { files, partial: Boolean(result.truncated) };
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
  existing = [],
  command = false,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  session: Pick<Session, "key" | "project" | "workspace">;
  onPick: (ref: ComposerReference) => void;
  existing?: ComposerReference[];
  command?: boolean;
}) {
  if (!open) return null;
  return <ReferencePickerModal open={open} onOpenChange={onOpenChange} session={session} onPick={onPick} existing={existing} command={command} />;
}

function ReferencePickerModal({
  open,
  onOpenChange,
  session,
  onPick,
  existing = [],
  command = false,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  session: Pick<Session, "key" | "project" | "workspace">;
  onPick: (ref: ComposerReference) => void;
  existing?: ComposerReference[];
  command?: boolean;
}) {
  const projects = useAppStore((s) => s.projects);
  const sessions = useAppStore((s) => s.sessions);
  const [tab, setTab] = useState<"files" | "sessions">("files");
  const places = useMemo(
    () =>
      projects.flatMap((p) =>
        (p.workspaces ?? [])
          .filter((w) => w.id !== session.workspace)
          .map((w) => ({ project: p, workspace: w, label: `${p.name} · ${workspaceLabel(w)}` })),
      ),
    [projects, session.workspace],
  );
  const [workspaceId, setWorkspaceId] = useState("");
  const place = places.find((x) => x.workspace.id === workspaceId) ?? places[0];
  const [term, setTerm] = useState("");
  const [filter, setFilter] = useState("");
  // Bind the visible paths to their source even during the debounce:
  // switching workspaces must not turn an old path into a new reference.
  const q = term.trim();
  const id = place && encodeURIComponent(place.workspace.id);
  const url = !open || tab !== "files" || !id ? ""
    : q ? `/api/workspaces/${id}/search?mode=name&q=${encodeURIComponent(q)}&limit=20`
      : `/api/workspaces/${id}/files?limit=25`;
  const { data: list, loading, error, again } = useRead(url, 0, (signal) => readReferences(url, !!q, signal));
  const files = list?.files ?? [];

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

  const [selected, setSelected] = useState<ComposerReference[]>([]);
  const same = (a: ComposerReference, b: ComposerReference) =>
    a.kind === b.kind && a.workspace === b.workspace && a.value === b.value;
  const count = existing.length + selected.length + Number(command);
  function choice(ref: ComposerReference) {
    const chosen = selected.some((r) => same(ref, r));
    const present = existing.some((r) => same(ref, r));
    return {
      "aria-pressed": chosen || present,
      disabled: present || (!chosen && count >= MAX_REFERENCES),
      onClick: () => setSelected((prev) => chosen ? prev.filter((r) => !same(ref, r)) : [...prev, ref]),
    };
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
              <p className="text-[12px] text-dim">UTF-8 텍스트 파일마다 최대 256 KiB입니다. 다른 프로젝트의 파일 내용은 승인 후 전송할 때 확인합니다.</p>
              <Input value={term} onChange={(e) => setTerm(e.target.value)} placeholder={BOUNDARY_TERMS.pickerSearch} aria-label={BOUNDARY_TERMS.pickerSearch} />
              <div className="max-h-64 overflow-y-auto space-y-0.5">
                {loading ? <p role="status" className="text-[12px] text-dim">파일 목록을 확인하고 있습니다.</p>
                  : error ? <div role="alert" className="space-y-1 text-[12px] text-danger">
                    <p>파일 목록을 불러오지 못했습니다. {failure(error)}</p>
                    <Button size="xs" onClick={again}>다시 시도</Button>
                  </div>
                  : files.length === 0 && !list?.partial ? (
                    <div className="text-[12px] text-faint px-1 py-2">{BOUNDARY_TERMS.pickerNoFiles}</div>
                  ) : (
                    files.map(({ path, size }) => {
                      const large = size !== undefined && size > 256 * 1024;
                      const props = choice({ kind: "file", value: path, workspace: place.workspace.id, label: `${place.label}: ${path}` });
                      return (
                        <button
                          key={path}
                          type="button"
                          {...props}
                          disabled={props.disabled || large}
                          title={path}
                          className="w-full flex items-center gap-2 text-left px-2 py-1.5 rounded-md text-[12px] aria-pressed:bg-accent/15 aria-pressed:text-accent disabled:opacity-60 disabled:cursor-not-allowed font-mono text-text hover:bg-panel2 cursor-pointer"
                        >
                          <span className="flex-1 truncate">{path}</span>
                          {large && <span className="shrink-0 font-sans text-warning">256 KiB 초과</span>}
                        </button>
                      );
                    })
                  )}
                {!loading && !error && list?.partial && <p className="text-[12px] text-warning">목록 일부만 확인했습니다. 파일 이름으로 더 좁혀 보세요.</p>}
              </div>
            </div>
          )
        ) : (
          <div className="space-y-2">
            <p className="text-[12px] text-dim">마지막 답변만 전달합니다. 256 KiB를 초과하면 앞부분과 생략 표시를 보냅니다.</p>
            <Input value={filter} onChange={(e) => setFilter(e.target.value)} placeholder={BOUNDARY_TERMS.pickerSessionSearch} aria-label={BOUNDARY_TERMS.pickerSessionSearch} />
            <div className="max-h-64 overflow-y-auto space-y-0.5">
              {results.length === 0 ? (
                <div className="text-[12px] text-faint px-1 py-2">{BOUNDARY_TERMS.pickerNoSessions}</div>
              ) : (
                results.map((s) => (
                  <button
                    key={s.key}
                    type="button"
                    {...choice({ kind: "session", value: s.key, workspace: s.workspace, label: `${BOUNDARY_TERMS.sessionResult} · ${s.title || "제목 없는 세션"}` })}
                    className="w-full flex items-center justify-between gap-2 text-left aria-pressed:bg-accent/15 disabled:opacity-50 px-2 py-1.5 rounded-md text-[12px] hover:bg-panel2 cursor-pointer"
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
        <div className="flex flex-wrap items-center gap-2">
          {selected.map((r, i) => <button type="button" key={i} className="max-w-full truncate rounded bg-panel2 p-1 text-[12px]" onClick={() => setSelected((prev) => prev.filter((x) => x !== r))}>{r.label ?? r.value} ×</button>)}
        </div>
        <div className="flex items-center justify-between gap-2">
          <span role="status" className="text-[12px] text-dim">{referenceUsage(count, command)}</span>
          <Button variant="primary" className="shrink-0" disabled={!selected.length || count > MAX_REFERENCES} onClick={() => {
            selected.forEach((ref) => onPick(ref));
            onOpenChange(false);
          }}>선택한 {selected.length}개 추가</Button>
        </div>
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
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState("");
  const path = scoped ? grantsPath(session.key) : "";
  const { data, again: load } = useRead(path, 0, (signal) => api<BoundaryGrants>(path, { signal }));
  const root = data?.session;
  useEffect(
    () => streamBus.onBoundary((e) => { if (e.session && (e.session === session.key || e.session === root)) load(); }),
    [load, session.key, root],
  );
  useEffect(() => streamBus.onResync(load), [load]);

  async function revoke(g: BoundaryGrant) {
    if (busy) return;
    setBusy(g.id);
    try {
      await api(`${grantsPath(session.key)}/${encodeURIComponent(g.id)}`, { method: "DELETE" });
    } catch (err) {
      toast(BOUNDARY_TERMS.revokeFailed, "error", failure(err));
    } finally {
      setBusy("");
      load();
    }
  }

  if (!scoped || !data || !Array.isArray(data.grants) || data.grants.length === 0) return null;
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
  const [busy, setBusy] = useState("");
  const { data, error: failed, again: load } = useRead(SAVED_GRANTS_PATH, 0, (signal) =>
    api<SavedGrants>(SAVED_GRANTS_PATH, { signal }),
  );
  useEffect(() => streamBus.onBoundary((e) => { if (e.provider) load(); }), [load]);

  async function revoke(g: SavedGrant) {
    if (busy) return;
    setBusy(g.id);
    try {
      await api(savedGrantPath(g), { method: "DELETE" });
    } catch (err) {
      toast(BOUNDARY_TERMS.savedRevokeFailed, "error", failure(err));
    } finally {
      setBusy("");
      load();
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

interface PathCheck {
  provider: string;
  active: number;
  basic: number;
  pending: number;
  locations?: Record<string, "active" | "basic" | "pending">;
}

function CheckedPaths({ check, project }: { check: PathCheck; project?: Project }) {
  const labels = { active: "정밀 검사", basic: "기본 검사", pending: "첫 실행 때 확인" };
  if (!check.locations) return null;
  return (
    <ul className="space-y-1 mt-1 text-[12px] text-dim">
      {project?.workspaces.map((ws) => {
        const state = check.locations?.[ws.id];
        return (
          <li key={ws.id} className="flex items-baseline flex-wrap gap-x-2">
            <span className={cn("shrink-0", state === "active" && "text-success")}>{state && labels[state] || "상태 확인 필요"}</span>
            <code className="break-all">{ws.directory}</code>
          </li>
        );
      })}
    </ul>
  );
}

// Consult the existing ledger only on demand. Never activate a Workspace
// or load its repository configuration just to display diagnostics.
export function ProviderPathChecks({ provider }: { provider: string }) {
  const [open, setOpen] = useState(false);
  const [selected, choose] = useState("");
  const projects = useAppStore((s) => s.projects);
  const enabled = useAppStore((s) => s.features.includes(PROJECT_GRANTS_FEATURE));
  const key = useUI(getFocusedSessionKey);
  const current = useAppStore((s) => s.sessionsByKey[key]?.project);
  const project = projects.find((p) => p.id === (selected || current)) ?? projects[0];
  const path = open && enabled && project ? projectGrantsPath(project.id) : "";
  const { data, loading, error, again } = useRead(path, projects, (signal) => api<{ checks?: PathCheck[] }>(path, { signal }));
  useEffect(() => {
    if (!path) return;
    const stop = streamBus.onBoundary((e) => { if (e.project === project?.id) again(); });
    const resume = streamBus.onResync(again);
    return () => { stop(); resume(); };
  }, [path, project?.id, again]);
  const check = data?.checks?.find((c) => c.provider === provider);
  if (!enabled || !project) return null;
  return (
    <div className="mt-1 text-[12px]">
      <Button size="xs" variant="ghost" aria-expanded={open} onClick={() => setOpen(!open)}>작업 경로별 경계 검사</Button>
      {open && (
        <div className="space-y-1 mt-1" data-boundary="path-checks">
          <Select className="w-full" value={project.id} aria-label="검사할 프로젝트" onChange={(e) => choose(e.target.value)}>
            {projects.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
          </Select>
          {loading ? <p>상태 확인 중…</p> : error || !check?.locations ?
            <p role="alert">검사 상태를 확인하지 못했습니다. <Button size="xs" onClick={again}>다시 시도</Button></p> :
            <CheckedPaths check={check} project={project} />}
        </div>
      )}
    </div>
  );
}

/** One line of a Provider's `projectScope`, with its reason when it is not applied. */
export function ProjectScopeLine({ provider, withName }: { provider: Provider; withName?: boolean }) {
  const view = projectScopeView(provider);
  if (!view) return null;
  const distribution = provider.protocol === "v2" && view.state === "unverified" &&
    !provider.capabilities.verifiedDistribution && !provider.compatibility?.securityTrusted;
  return (
    <div className="space-y-0.5" data-boundary="scope" data-scope={view.state}>
      <div className="flex items-center justify-between gap-2">
        <span className="text-faint shrink-0">{withName ? provider.name : distribution ? "배포 파일 자동 검증" : "Provider 권한 규칙"}</span>
        <span className={cn("truncate", view.state === "applied" ? "text-success" : "text-warning")}>{distribution ? (withName ? "배포 파일 자동 검증 대상 외" : "대상 외") : view.label}</span>
      </div>
      {view.state !== "applied" && view.reason && <div className="text-[12px] text-dim">{view.reason}</div>}
      {!withName && provider.protocol === "v2" && <ProviderPathChecks provider={provider.id} />}
    </div>
  );
}

function ProjectGrantRows({ project }: { project: string }) {
  const providers = useAppStore((s) => s.providers);
  const projects = useAppStore((s) => s.projects);
  const [revoking, setRevoking] = useState("");
  const path = projectGrantsPath(project);
  const { data, error, again } = useRead(path, projects, (signal) => api<{
    grants: ProjectGrant[];
    checks?: PathCheck[];
  }>(path, { signal }));
  useEffect(() => streamBus.onBoundary((event) => { if (event.project === project) again(); }), [project, again]);
  useEffect(() => streamBus.onResync(again), [again]);
  const source = projects.find((p) => p.id === project)?.name ?? project;
  async function revoke(grant: ProjectGrant) {
    if (revoking) return;
    setRevoking(grant.id);
    try {
      await api(path + "/" + encodeURIComponent(grant.id), { method: "DELETE" });
      toast("권한을 철회했습니다. 다음 접근부터 다시 묻습니다.", "success");
    } catch (err) {
      toast("접근 권한을 철회하지 못했습니다.", "error", failure(err));
    } finally {
      setRevoking("");
      again();
    }
  }
  return (
    <section data-boundary="project-grants" className="space-y-2 text-[12px]">
      <h4 className="flex items-center gap-1.5 font-semibold text-text"><ShieldCheck size={14} />{BOUNDARY_TERMS.projects}</h4>
      {Boolean(data?.checks?.length) && <div className="font-medium">작업 경로별 경계 검사</div>}
      {data?.checks?.map((check) => {
        const provider = providers.find((p) => p.id === check.provider);
        if (!provider) return null;
        const statuses = [
          check.active > 0 && `정밀 검사 ${check.active}곳`,
          check.basic > 0 && `기본 검사 ${check.basic}곳`,
          check.pending > 0 && `첫 실행 때 확인 ${check.pending}곳`,
        ].filter(Boolean);
        return (
          <div key={check.provider} className="text-dim">
            <span className="font-medium text-text">{provider.name}</span> · {statuses.join(" · ")}
            <CheckedPaths check={check} project={projects.find((p) => p.id === project)} />
            {check.basic > 0 && (
              <div className="mt-0.5 text-warning break-keep">
                {provider.pluginPolicy === "disabled" && !provider.boundaryPlugin
                  ? "허용을 기억하려면 Provider 편집에서 ‘프로젝트 경계 검사만 켜기’를 선택하고 재시작하세요."
                  : "정밀 검사를 확인하지 못한 작업 경로는 기존 경계 규칙으로 확인합니다."}
              </div>
            )}
          </div>
        );
      })}
      {error ? (
        <div role="alert" className="flex items-center gap-2 text-danger">
          허용 목록을 불러오지 못했습니다.<Button size="xs" onClick={again}>다시 시도</Button>
        </div>
      ) : data?.grants?.length === 0 && <p className="text-dim">이 프로젝트에서 계속 허용한 경로가 없습니다.</p>}
      {data?.grants?.map((grant) => (
        <div key={grant.id} className="space-y-1.5 rounded-lg border border-border bg-panel2/50 p-2.5">
          <div className="flex items-start justify-between gap-2">
            <div className="min-w-0 space-y-1">
              <div className="break-all font-medium text-text">{source} → {grant.targetName}</div>
              <div className="text-dim break-all">{providers.find((p) => p.id === grant.provider)?.name ?? grant.provider} · {new Date(grant.created).toLocaleString("ko-KR")}</div>
            </div>
            <Button size="xs" variant="ghost" data-boundary="project-revoke" disabled={!!revoking} onClick={() => void revoke(grant)}>
              {revoking === grant.id ? "철회 중…" : "철회"}
            </Button>
          </div>
          <div className="font-mono whitespace-pre-wrap break-all text-dim">{grant.directory}</div>
          <div className="flex flex-wrap gap-1">
            {grant.files && <Badge>{BOUNDARY_TERMS.files}</Badge>}
            {grant.shell && <Badge>{BOUNDARY_TERMS.shell}</Badge>}
          </div>
        </div>
      ))}
    </section>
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
          <div className="font-medium">Provider 권한 규칙</div>
          {running.map((p) => (
            <ProjectScopeLine key={p.id} provider={p} withName />
          ))}
        </div>
      )}
      <SavedGrantRows project={project.id} />
      {features.includes(PROJECT_GRANTS_FEATURE) && <ProjectGrantRows project={project.id} />}
    </div>
  );
}
