import * as DialogPrimitive from "@radix-ui/react-dialog";
import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Check,
  Columns2,
  FileDiff,
  GitCommitHorizontal,
  Loader2,
  MessageSquarePlus,
  Minus,
  Plus,
  RefreshCw,
  RotateCcw,
  Rows2,
  Sparkles,
  X,
} from "lucide-react";
import { api, ApiError } from "../lib/api";
import { buildSplitRows, parseUnifiedDiffHunks, type DiffHunk } from "../lib/turn-grouping";
import { cn } from "../lib/utils";
import { streamBus } from "../store/app-store";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { ConfirmDialog } from "../ui/confirm-dialog";
import { Badge, Button, Input } from "../ui/primitives";
import { answersDiffTarget, diffOfSelection, hunkActionRefusal, type DiffTarget, type HunkAction, type LoadedDiff } from "./diff-review-state";
import { latestRequests } from "./tools/terminal-state";

interface GitChange {
  path: string;
  status: string;
  staged?: boolean;
}

interface GitStatusResp {
  available: boolean;
  branch?: string;
  staged?: GitChange[];
  unstaged?: GitChange[];
}

interface GitDiffResp {
  path: string;
  diff: string;
  binary?: boolean;
  truncated?: boolean;
  staged?: boolean;
  side?: string;
}

export function DiffReviewModal({
  open,
  onOpenChange,
  workspaceId,
  sessionKey,
  onChanged,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  workspaceId: string;
  sessionKey: string;
  onChanged?: () => void;
}) {
  const insertQuote = useUI((s) => s.insertQuote);

  const [status, setStatus] = useState<GitStatusResp | null>(null);
  const [loading, setLoading] = useState(false);
  const [selected, setSelected] = useState<DiffTarget | null>(null);
  const [diffRev, setDiffRev] = useState(0);
  // The diff is kept with the file and side it was asked for: only the selected
  // file's own diff is shown or acted on, whatever order the answers arrive in.
  const [loaded, setLoaded] = useState<LoadedDiff<GitDiffResp> | null>(null);
  const [statusRequests] = useState(latestRequests);
  const [diffRequests] = useState(latestRequests);
  const [diffLoading, setDiffLoading] = useState(false);
  const [viewMode, setViewMode] = useState<"split" | "unified">("split");
  const [busyKey, setBusyKey] = useState("");
  // The hunk outlives the open flag so the text does not blank while closing.
  // It is kept with the file and side it was taken from.
  const [discardTarget, setDiscardTarget] = useState<{ hunk: DiffHunk; owner: DiffTarget } | null>(null);
  const [discardOpen, setDiscardOpen] = useState(false);
  const [commitMsg, setCommitMsg] = useState("");
  const [generatingMsg, setGeneratingMsg] = useState(false);
  const [committing, setCommitting] = useState(false);

  const loadStatus = useCallback(async () => {
    const request = statusRequests.begin();
    if (!workspaceId) return;
    setLoading(true);
    try {
      const res = await api<GitStatusResp>(`/api/workspaces/${encodeURIComponent(workspaceId)}/git`);
      if (!statusRequests.isLatest(request)) return;
      setStatus(res);
      setSelected((prev) => {
        const all: { path: string; staged: boolean }[] = [
          ...(res.unstaged ?? []).map((f) => ({ path: f.path, staged: false })),
          ...(res.staged ?? []).map((f) => ({ path: f.path, staged: true })),
        ];
        if (all.length === 0) return null;
        if (prev && all.some((x) => x.path === prev.path && x.staged === prev.staged)) return prev;
        return all[0];
      });
    } catch { /* ignore */ }
    finally {
      if (statusRequests.isLatest(request)) setLoading(false);
    }
  }, [workspaceId, statusRequests]);

  const loadDiff = useCallback(async (target: DiffTarget | null) => {
    // Every call supersedes the ones before it, so an older answer is dropped.
    const request = diffRequests.begin();
    if (!workspaceId || !target) {
      setLoaded(null);
      setDiffLoading(false);
      return;
    }
    setDiffLoading(true);
    try {
      const side = target.staged ? "staged" : "unstaged";
      const res = await api<GitDiffResp>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/diff?path=${encodeURIComponent(target.path)}&side=${side}`,
      );
      if (!diffRequests.isLatest(request)) return;
      setLoaded(answersDiffTarget(res, target) ? { target, resp: res } : null);
    } catch {
      if (diffRequests.isLatest(request)) setLoaded(null);
    } finally {
      if (diffRequests.isLatest(request)) setDiffLoading(false);
    }
  }, [workspaceId, diffRequests]);

  useEffect(() => {
    if (!open) return;
    void loadStatus();
  }, [open, loadStatus]);

  useEffect(() => {
    if (!open) return;
    void loadDiff(selected);
    // Closing or re-pointing the dialog leaves no answer in flight to land later.
    return () => { diffRequests.begin(); };
  }, [open, selected, diffRev, loadDiff, diffRequests]);

  useEffect(() => {
    if (!open) return;
    return streamBus.onWorkspaceChanged((ev) => {
      if (ev.workspace !== workspaceId) return;
      void loadStatus();
    });
  }, [open, workspaceId, loadStatus]);

  const diffResp = diffOfSelection(loaded, selected);
  const parsed = useMemo(() => parseUnifiedDiffHunks(diffResp?.diff ?? ""), [diffResp?.diff]);
  const staged = status?.staged ?? [];
  const unstaged = status?.unstaged ?? [];

  async function stageFile(path: string, action: "stage" | "unstage") {
    setBusyKey(`file:${path}`);
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/diff`, {
        method: "POST",
        body: { path, action },
      });
      await loadStatus();
      onChanged?.();
    } catch (err) {
      toast("스테이징 변경 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusyKey("");
    }
  }

  async function stageAll(action: "stage" | "unstage") {
    setBusyKey(`all:${action}`);
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/git/stage-all`, {
        method: "POST",
        body: { action },
      });
      await loadStatus();
      onChanged?.();
    } catch (err) {
      toast("전체 스테이징 변경 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusyKey("");
    }
  }

  /** `owner` is the file and side the hunk was shown for when the user chose the action. */
  async function applyHunk(hunk: DiffHunk, action: HunkAction, owner: DiffTarget) {
    const refusal = hunkActionRefusal(action, hunk, owner, selected, loaded && diffResp ? { target: loaded.target, hunks: parsed.hunks } : null);
    if (refusal) {
      toast("Hunk를 적용하지 않았습니다", "error", refusal);
      return;
    }
    setBusyKey(`hunk:${hunk.index}:${action}`);
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/git/hunk`, {
        method: "POST",
        body: { action, patch: hunk.patch },
      });
      await loadStatus();
      setDiffRev((r) => r + 1);
      onChanged?.();
      toast(
        action === "stage" ? "Hunk를 스테이징했습니다" : action === "unstage" ? "Hunk 스테이징을 해제했습니다" : "Hunk 변경을 되돌렸습니다",
        "success",
      );
    } catch (err) {
      toast("Hunk 적용 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusyKey("");
    }
  }

  async function generateCommitMessage() {
    setGeneratingMsg(true);
    try {
      const res = await api<{ message?: string }>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/git/commit-message`,
        { method: "POST", body: {} },
      );
      if (res.message) setCommitMsg(res.message);
    } catch (err) {
      toast("커밋 메시지 생성 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setGeneratingMsg(false);
    }
  }

  async function submitCommit(e: React.FormEvent) {
    e.preventDefault();
    if (!commitMsg.trim() || committing) return;
    setCommitting(true);
    try {
      if (staged.length === 0 && unstaged.length > 0) {
        await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/git/stage-all`, {
          method: "POST",
          body: { action: "stage" },
        });
      }
      const res = await api<{ commit?: string }>(`/api/workspaces/${encodeURIComponent(workspaceId)}/git/commit`, {
        method: "POST",
        body: { message: commitMsg.trim() },
      });
      setCommitMsg("");
      toast(`커밋 완료${res.commit ? ` (${res.commit})` : ""}`, "success");
      await loadStatus();
      onChanged?.();
    } catch (err) {
      toast("커밋 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setCommitting(false);
    }
  }

  function requestAgentFix() {
    if (!selected) return;
    insertQuote(sessionKey, `@${selected.path} 이 파일의 변경 사항을 검토하고 개선할 부분이 있으면 수정해 줘.`);
    onOpenChange(false);
    toast("에이전트 입력창에 파일 리뷰 요청을 추가했습니다", "info");
  }

  return (
    <DialogPrimitive.Root open={open} onOpenChange={onOpenChange}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="ez-modal-overlay fixed inset-0 z-50 bg-scrim" />
        <DialogPrimitive.Content
          aria-describedby={undefined}
          className="ez-modal-content fixed left-1/2 top-1/2 z-50 -translate-x-1/2 -translate-y-1/2 w-[calc(100vw-24px)] max-w-[1160px] h-[86dvh] flex flex-col rounded-xl bg-panel border border-border2 shadow-2xl overflow-hidden outline-none"
        >
          {/* Header */}
          <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5 border-b border-border shrink-0">
            <div className="flex items-center gap-2 min-w-0">
              <FileDiff size={16} className="text-accent shrink-0" />
              <DialogPrimitive.Title className="text-[14.5px] font-semibold text-text truncate">
                변경 사항 리뷰
              </DialogPrimitive.Title>
              {status?.branch && (
                <Badge className="font-mono text-[11px]">{status.branch}</Badge>
              )}
              <span className="text-[11.5px] text-faint tabular-nums">
                스테이지 {staged.length} · 변경 {unstaged.length}
              </span>
            </div>

            <div className="flex items-center gap-1.5">
              <div className="inline-flex rounded-md bg-bg border border-border p-0.5">
                <button
                  type="button"
                  onClick={() => setViewMode("split")}
                  className={cn(
                    "inline-flex items-center gap-1 px-2 py-0.5 rounded text-[11px] font-medium cursor-pointer",
                    viewMode === "split" ? "bg-panel2 text-text" : "text-faint hover:text-text",
                  )}
                >
                  <Columns2 size={12} /> 분할
                </button>
                <button
                  type="button"
                  onClick={() => setViewMode("unified")}
                  className={cn(
                    "inline-flex items-center gap-1 px-2 py-0.5 rounded text-[11px] font-medium cursor-pointer",
                    viewMode === "unified" ? "bg-panel2 text-text" : "text-faint hover:text-text",
                  )}
                >
                  <Rows2 size={12} /> 통합
                </button>
              </div>

              {selected && (
                <Button size="xs" variant="secondary" onClick={requestAgentFix}>
                  <MessageSquarePlus size={12} /> 에이전트에게 수정 요청
                </Button>
              )}

              <Button size="xs" variant="ghost" onClick={() => void loadStatus()} disabled={loading} title="새로고침">
                <RefreshCw size={12} className={loading ? "animate-spin" : ""} />
              </Button>

              <DialogPrimitive.Close
                aria-label="닫기"
                className="inline-flex items-center justify-center h-7 w-7 rounded-md text-dim hover:text-text hover:bg-panel2 cursor-pointer"
              >
                <X size={15} />
              </DialogPrimitive.Close>
            </div>
          </div>

          {/* Body: Compact File List + Wide Diff Viewport */}
          <div className="flex-1 min-h-0 flex flex-col md:flex-row">
            {/* Left File List */}
            <aside className="w-full md:w-64 max-h-40 md:max-h-none border-b md:border-b-0 md:border-r border-border bg-bg/50 overflow-y-auto shrink-0 p-2 space-y-3">
              {staged.length > 0 && (
                <div className="space-y-1">
                  <div className="flex items-center justify-between px-1.5 text-[11px] font-semibold text-success">
                    <span>스테이지됨 ({staged.length})</span>
                    <button
                      type="button"
                      disabled={busyKey !== ""}
                      onClick={() => void stageAll("unstage")}
                      className="text-[10.5px] text-faint hover:text-text cursor-pointer"
                    >
                      모두 해제
                    </button>
                  </div>
                  {staged.map((f) => {
                    const active = selected?.path === f.path && selected.staged;
                    return (
                      <div
                        key={`st:${f.path}`}
                        className={cn(
                          "group flex items-center gap-1.5 px-2 py-1 rounded-md text-[12px]",
                          active ? "bg-accent/15 text-text" : "text-dim hover:bg-panel2",
                        )}
                      >
                        <button
                          type="button"
                          onClick={() => setSelected({ path: f.path, staged: true })}
                          className="flex-1 min-w-0 text-left truncate font-mono text-[11.5px] cursor-pointer"
                          title={f.path}
                        >
                          {f.path}
                        </button>
                        <button
                          type="button"
                          onClick={() => void stageFile(f.path, "unstage")}
                          title="스테이징 해제"
                          className="text-faint hover:text-text cursor-pointer shrink-0"
                        >
                          <Minus size={12} />
                        </button>
                      </div>
                    );
                  })}
                </div>
              )}

              {unstaged.length > 0 && (
                <div className="space-y-1">
                  <div className="flex items-center justify-between px-1.5 text-[11px] font-semibold text-dim">
                    <span>변경된 파일 ({unstaged.length})</span>
                    <button
                      type="button"
                      disabled={busyKey !== ""}
                      onClick={() => void stageAll("stage")}
                      className="text-[10.5px] text-faint hover:text-text cursor-pointer"
                    >
                      모두 스테이지
                    </button>
                  </div>
                  {unstaged.map((f) => {
                    const active = selected?.path === f.path && !selected.staged;
                    return (
                      <div
                        key={`un:${f.path}`}
                        className={cn(
                          "group flex items-center gap-1.5 px-2 py-1 rounded-md text-[12px]",
                          active ? "bg-accent/15 text-text" : "text-dim hover:bg-panel2",
                        )}
                      >
                        <button
                          type="button"
                          onClick={() => setSelected({ path: f.path, staged: false })}
                          className="flex-1 min-w-0 text-left truncate font-mono text-[11.5px] cursor-pointer"
                          title={f.path}
                        >
                          {f.path}
                        </button>
                        <span className="text-[10px] font-mono text-faint shrink-0">{f.status}</span>
                        <button
                          type="button"
                          onClick={() => void stageFile(f.path, "stage")}
                          title="파일 스테이지"
                          className="text-faint hover:text-success cursor-pointer shrink-0"
                        >
                          <Plus size={12} />
                        </button>
                      </div>
                    );
                  })}
                </div>
              )}

              {staged.length === 0 && unstaged.length === 0 && !loading && (
                <div className="py-8 text-center text-[12px] text-faint">변경된 파일이 없습니다.</div>
              )}
            </aside>

            {/* Right Wide Diff Pane */}
            <div className="flex-1 min-w-0 overflow-auto bg-code-bg p-3 space-y-3">
              {diffLoading ? (
                <div className="h-full flex items-center justify-center text-[12.5px] text-faint gap-2">
                  <Loader2 size={15} className="animate-spin" /> Diff 불러오는 중…
                </div>
              ) : !selected ? (
                <div className="h-full flex items-center justify-center text-[12.5px] text-faint">
                  왼쪽 목록에서 검토할 파일을 선택하세요.
                </div>
              ) : diffResp?.binary ? (
                <div className="py-12 text-center text-[12.5px] text-dim">바이너리 파일은 텍스트 Diff를 표시할 수 없습니다.</div>
              ) : parsed.hunks.length === 0 ? (
                <div className="py-12 text-center text-[12.5px] text-faint">표시할 텍스트 변경이 없습니다.</div>
              ) : (
                <>
                  <div className="flex items-center justify-between gap-2 pb-1 border-b border-border text-[12px]">
                    <span className="font-mono font-semibold text-text truncate">{selected.path}</span>
                    <div className="flex items-center gap-2 font-mono text-[11.5px] tabular-nums shrink-0">
                      <span className="text-success">+{parsed.added}</span>
                      <span className="text-danger">-{parsed.deleted}</span>
                    </div>
                  </div>

                  {parsed.hunks.map((hunk) => (
                    <div key={hunk.index} className="rounded-lg border border-border overflow-hidden bg-bg">
                      <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-1.5 bg-panel border-b border-border text-[11px] font-mono text-dim">
                        <span className="truncate">{hunk.header}</span>
                        <div className="flex items-center gap-1 shrink-0">
                          {selected.staged ? (
                            <Button
                              size="xs"
                              variant="ghost"
                              disabled={busyKey !== ""}
                              onClick={() => void applyHunk(hunk, "unstage", selected)}
                            >
                              <Minus size={11} /> Hunk 해제
                            </Button>
                          ) : (
                            <>
                              <Button
                                size="xs"
                                variant="secondary"
                                disabled={busyKey !== ""}
                                onClick={() => void applyHunk(hunk, "stage", selected)}
                              >
                                <Check size={11} /> Hunk 스테이지
                              </Button>
                              <Button
                                size="xs"
                                variant="ghost"
                                className="text-danger hover:text-danger"
                                disabled={busyKey !== ""}
                                onClick={() => { setDiscardTarget({ hunk, owner: selected }); setDiscardOpen(true); }}
                              >
                                <RotateCcw size={11} /> 되돌리기
                              </Button>
                            </>
                          )}
                        </div>
                      </div>

                      {viewMode === "split" ? (
                        <div className="overflow-x-auto text-[12px] font-mono leading-[1.5]">
                          <table className="w-full border-collapse table-fixed">
                            <tbody>
                              {buildSplitRows(hunk.lines).map((row, idx) => (
                                <tr key={idx} className="border-b border-border/30 last:border-b-0">
                                  <td className="w-10 px-1.5 text-right select-none text-[10.5px] text-faint tabular-nums bg-panel/40 border-r border-border/50">
                                    {row.left?.oldNum ?? ""}
                                  </td>
                                  <td
                                    className={cn(
                                      "w-1/2 px-2 py-0.5 whitespace-pre-wrap break-all align-top border-r border-border",
                                      row.left?.kind === "del" && "bg-danger/12 text-danger",
                                    )}
                                  >
                                    {row.left ? row.left.text : ""}
                                  </td>
                                  <td className="w-10 px-1.5 text-right select-none text-[10.5px] text-faint tabular-nums bg-panel/40 border-r border-border/50">
                                    {row.right?.newNum ?? ""}
                                  </td>
                                  <td
                                    className={cn(
                                      "w-1/2 px-2 py-0.5 whitespace-pre-wrap break-all align-top",
                                      row.right?.kind === "add" && "bg-success/12 text-success",
                                    )}
                                  >
                                    {row.right ? row.right.text : ""}
                                  </td>
                                </tr>
                              ))}
                            </tbody>
                          </table>
                        </div>
                      ) : (
                        <div className="overflow-x-auto text-[12px] font-mono leading-[1.5]">
                          {hunk.lines.map((line, idx) => (
                            <div
                              key={idx}
                              className={cn(
                                "flex px-2 py-0.5 whitespace-pre-wrap break-all",
                                line.kind === "add" && "bg-success/12 text-success",
                                line.kind === "del" && "bg-danger/12 text-danger",
                              )}
                            >
                              <span className="w-10 shrink-0 text-right pr-2 select-none text-[10.5px] text-faint tabular-nums">
                                {line.oldNum ?? ""}
                              </span>
                              <span className="w-10 shrink-0 text-right pr-2 select-none text-[10.5px] text-faint tabular-nums">
                                {line.newNum ?? ""}
                              </span>
                              <span className="w-4 shrink-0 select-none opacity-70">
                                {line.kind === "add" ? "+" : line.kind === "del" ? "-" : " "}
                              </span>
                              <span className="flex-1">{line.text}</span>
                            </div>
                          ))}
                        </div>
                      )}
                    </div>
                  ))}
                </>
              )}
            </div>
          </div>

          {/* Bottom Commit Bar */}
          <form onSubmit={submitCommit} className="px-4 py-2.5 border-t border-border bg-panel flex flex-wrap items-center gap-2 shrink-0">
            <Input
              value={commitMsg}
              onChange={(e) => setCommitMsg(e.target.value)}
              placeholder={
                staged.length > 0
                  ? `스테이지된 ${staged.length}개 파일 커밋 메시지 입력…`
                  : "커밋 메시지 입력 (스테이지된 파일이 없으면 전체 스테이지 후 커밋)"
              }
              className="flex-1 min-w-[200px]"
            />
            <Button
              type="button"
              size="sm"
              variant="secondary"
              disabled={generatingMsg || (staged.length === 0 && unstaged.length === 0)}
              onClick={() => void generateCommitMessage()}
              title="변경 사항 기반 커밋 메시지 자동 생성"
            >
              {generatingMsg ? <Loader2 size={13} className="animate-spin" /> : <Sparkles size={13} />}
              <span>메시지 생성</span>
            </Button>
            <Button
              type="submit"
              size="sm"
              variant="primary"
              disabled={committing || !commitMsg.trim() || (staged.length === 0 && unstaged.length === 0)}
            >
              <GitCommitHorizontal size={14} />
              <span>{committing ? "커밋 중…" : "커밋"}</span>
            </Button>
          </form>
          <ConfirmDialog
            open={discardOpen}
            onOpenChange={setDiscardOpen}
            title="Hunk 변경 되돌리기"
            description={discardTarget
              ? `${discardTarget.owner.path}의 ${discardTarget.hunk.header} 구간에서 스테이징되지 않은 변경(+${discardTarget.hunk.added} −${discardTarget.hunk.deleted})을 버립니다. 이 작업은 취소할 수 없습니다.`
              : ""}
            confirmLabel="되돌리기"
            danger
            onConfirm={async () => {
              if (discardTarget) await applyHunk(discardTarget.hunk, "discard", discardTarget.owner);
            }}
          />
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}
