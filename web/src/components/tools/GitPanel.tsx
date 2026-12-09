import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Archive,
  ArrowDown,
  ArrowLeft,
  ArrowUp,
  Check,
  Download,
  GitBranch,
  GitCommitHorizontal,
  Minus,
  Plus,
  MoreHorizontal,
  RefreshCw,
  RotateCcw,
  Sparkles,
  Upload,
} from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { copyText } from "../../lib/clipboard";
import { absolutePath, quoteText } from "../../lib/menus/file-menus";
import { buildGitChangeMenu } from "../../lib/menus/git-menus";
import { cn } from "../../lib/utils";
import { streamBus, useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { ActionMenu, ContextMenuArea, type MenuSource } from "../../ui/action-menu";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { Badge, Button, Input, Select } from "../../ui/primitives";

interface GitChange {
  path: string;
  status: string;
  staged: boolean;
}

interface GitStatusResponse {
  branch?: string;
  ahead?: number;
  behind?: number;
  branches?: string[];
  changes?: GitChange[];
  staged?: GitChange[];
  unstaged?: GitChange[];
  commits?: { hash: string; subject: string; author: string; date: string }[];
}

interface GitDiffResponse {
  path: string;
  diff: string;
  staged: boolean;
  truncated?: boolean;
  binary?: boolean;
}

export function GitPanel({ workspaceId, mobile, quoteSessionKey }: { workspaceId: string; mobile?: boolean; quoteSessionKey?: string }) {
  const fileTarget = useUI((s) => s.fileTarget);
  const clearFileTarget = useUI((s) => s.clearFileTarget);
  const jumpToFile = useUI((s) => s.jumpToFile);
  const insertQuote = useUI((s) => s.insertQuote);
  const workspaceDirectory = useAppStore(
    (s) => s.projects.flatMap((p) => p.workspaces).find((w) => w.id === workspaceId)?.directory ?? "",
  );

  const [status, setStatus] = useState<GitStatusResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [selected, setSelected] = useState<{ path: string; staged: boolean; commitHash?: string } | null>(null);
  const [diff, setDiff] = useState<GitDiffResponse | null>(null);
  const [commitMsg, setCommitMsg] = useState("");
  const [committing, setCommitting] = useState(false);
  const [remoteBusy, setRemoteBusy] = useState<"" | "fetch" | "pull" | "push">("");
  const [stashItems, setStashItems] = useState<{ ref: string; message: string; date: string }[]>([]);
  const [stashOpen, setStashOpen] = useState(false);
  const [discardTarget, setDiscardTarget] = useState<string | null>(null);
  // The target outlives the open flag so the text does not blank while closing.
  const [dropTarget, setDropTarget] = useState<{ ref: string; message: string } | null>(null);
  const [dropOpen, setDropOpen] = useState(false);
  const [diffStyle, setDiffStyle] = useState<"unified" | "split">("unified");

  const statusAbortRef = useRef<AbortController | null>(null);
  const diffAbortRef = useRef<AbortController | null>(null);

  const loadStatus = useCallback(async () => {
    if (!workspaceId) return;
    statusAbortRef.current?.abort();
    const ac = new AbortController();
    statusAbortRef.current = ac;
    setLoading(true);
    try {
      const res = await api<GitStatusResponse>(`/api/workspaces/${encodeURIComponent(workspaceId)}/git`, { signal: ac.signal });
      if (ac.signal.aborted) return;
      setStatus(res);
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return;
      setStatus(null);
    } finally {
      if (!ac.signal.aborted) setLoading(false);
    }
  }, [workspaceId]);

  useEffect(() => {
    setSelected(null);
    setDiff(null);
    void loadStatus();
    return () => {
      statusAbortRef.current?.abort();
      diffAbortRef.current?.abort();
    };
  }, [workspaceId, loadStatus]);

  // Real-time fsnotify / mutation auto-refresh via SSE workspace-changed
  useEffect(() => {
    if (!workspaceId) return;
    return streamBus.onWorkspaceChanged((ev) => {
      if (ev.workspace !== workspaceId) return;
      void loadStatus();
    });
  }, [workspaceId, loadStatus]);

  async function runRemote(action: "fetch" | "pull" | "push") {
    if (!workspaceId || remoteBusy) return;
    setRemoteBusy(action);
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/git/remote`, {
        method: "POST",
        body: { action },
      });
      toast(
        action === "fetch" ? "원격 정보를 가져왔습니다 (fetch)" : action === "pull" ? "최신 변경을 받았습니다 (pull)" : "원격에 푸시했습니다 (push)",
        "success",
      );
      await loadStatus();
    } catch (err) {
      toast(`Git ${action} 실패`, "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setRemoteBusy("");
    }
  }

  async function generateCommitMsg() {
    if (!workspaceId) return;
    try {
      const res = await api<{ message?: string }>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/git/commit-message`,
        { method: "POST", body: {} },
      );
      if (res.message) setCommitMsg(res.message);
    } catch { /* ignore */ }
  }

  const loadStash = useCallback(async () => {
    if (!workspaceId) return;
    try {
      const res = await api<{ items?: { ref: string; message: string; date: string }[] }>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/git/stash`,
        { method: "POST", body: { action: "list" } },
      );
      setStashItems(res.items ?? []);
    } catch { /* ignore */ }
  }, [workspaceId]);

  async function runStash(action: "push" | "pop" | "drop", ref = "") {
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/git/stash`, {
        method: "POST",
        body: { action, ref },
      });
      toast(action === "push" ? "변경 사항을 스태시에 저장했습니다" : action === "pop" ? "스태시를 복원했습니다" : "스태시를 삭제했습니다", "success");
      await loadStatus();
      await loadStash();
    } catch (err) {
      toast("스태시 작업 실패", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  const openDiff = useCallback(
    async (path: string, staged: boolean) => {
      if (!workspaceId) return;
      diffAbortRef.current?.abort();
      const ac = new AbortController();
      diffAbortRef.current = ac;
      setSelected({ path, staged });
      try {
        const res = await api<GitDiffResponse>(
          `/api/workspaces/${encodeURIComponent(workspaceId)}/diff?path=${encodeURIComponent(path)}&staged=${staged ? "1" : "0"}`,
          { signal: ac.signal },
        );
        if (ac.signal.aborted) return;
        setDiff(res);
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
        setDiff(null);
      }
    },
    [workspaceId],
  );

  const openCommitDiff = useCallback(
    async (hash: string, subject: string) => {
      if (!workspaceId) return;
      diffAbortRef.current?.abort();
      const ac = new AbortController();
      diffAbortRef.current = ac;
      setSelected({ path: `${hash.slice(0, 7)} · ${subject}`, staged: false, commitHash: hash });
      try {
        const res = await api<{ hash: string; diff: string; truncated?: boolean }>(
          `/api/workspaces/${encodeURIComponent(workspaceId)}/git/commit/${encodeURIComponent(hash)}`,
          { signal: ac.signal },
        );
        if (ac.signal.aborted) return;
        setDiff({ path: res.hash, diff: res.diff, staged: false, truncated: res.truncated });
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
        toast("커밋 Diff 조회 실패", "error", err instanceof ApiError ? err.message : undefined);
        setDiff(null);
      }
    },
    [workspaceId],
  );

  useEffect(() => {
    if (!fileTarget || !fileTarget.diff || fileTarget.workspaceId !== workspaceId) return;
    void openDiff(fileTarget.path, false);
    clearFileTarget();
  }, [fileTarget, workspaceId, openDiff, clearFileTarget]);

  const stagedList: GitChange[] = status?.staged ?? (status?.changes ?? []).filter((c) => c.staged);
  const unstagedList: GitChange[] = status?.unstaged ?? (status?.changes ?? []).filter((c) => !c.staged);

  async function toggleStage(path: string, stage: boolean) {
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/diff`, {
        method: "POST",
        body: { path, action: stage ? "stage" : "unstage" },
      });
      await loadStatus();
      if (selected?.path === path) {
        void openDiff(path, stage);
      }
    } catch (err) {
      toast("스테이징 변경 실패", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  async function stageAll(stage: boolean) {
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/git/stage-all`, {
        method: "POST",
        body: { action: stage ? "stage" : "unstage" },
      });
      await loadStatus();
    } catch (err) {
      toast("전체 스테이징 실패", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  async function commit(e: React.FormEvent) {
    e.preventDefault();
    if (!commitMsg.trim() || committing) return;
    setCommitting(true);
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/git/commit`, {
        method: "POST",
        body: { message: commitMsg.trim() },
      });
      setCommitMsg("");
      setSelected(null);
      setDiff(null);
      await loadStatus();
      toast("커밋을 완료했습니다", "success");
    } catch (err) {
      toast("커밋 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setCommitting(false);
    }
  }

  async function switchBranch(branch: string) {
    if (!branch || branch === status?.branch) return;
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/git/checkout`, {
        method: "POST",
        body: { branch },
      });
      await loadStatus();
      toast(`브랜치를 ${branch}(으)로 전환했습니다`, "success");
    } catch (err) {
      toast("브랜치 전환 실패", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  async function confirmDiscard() {
    if (!discardTarget) return;
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/git/discard`, {
        method: "POST",
        body: { path: discardTarget },
      });
      if (selected?.path === discardTarget) {
        setSelected(null);
        setDiff(null);
      }
      await loadStatus();
      toast(`${discardTarget} 변경을 되돌렸습니다`, "info");
    } catch (err) {
      toast("변경 되돌리기 실패", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  const changeMenu = (c: GitChange): MenuSource => () =>
    buildGitChangeMenu(
      { path: c.path, status: c.status, staged: c.staged, workspaceDirectory, canQuote: Boolean(quoteSessionKey) },
      {
        showDiff: () => void openDiff(c.path, c.staged),
        toggleStage: () => void toggleStage(c.path, !c.staged),
        discard: () => setDiscardTarget(c.path),
        openFile: () => jumpToFile(workspaceId, c.path),
        quote: () => {
          if (!quoteSessionKey) return;
          insertQuote(quoteSessionKey, quoteText(c.path, "file"));
          toast(`@${c.path} 인용을 삽입했습니다`, "info");
        },
        copyRelative: () => void copyText(c.path, "상대 경로를"),
        copyAbsolute: () => void copyText(absolutePath(workspaceDirectory, c.path), "절대 경로를"),
      },
    );

  // Strip raw git plumbing header lines and compute real old/new file line numbers (memoized!)
  const parsedLines = useMemo(() => parseUnifiedDiff(diff?.diff ?? ""), [diff?.diff]);
  const splitRows = useMemo(
    () => (diffStyle === "split" ? buildSplitDiffRows(parsedLines) : []),
    [diffStyle, parsedLines],
  );
  const showMobileDiff = mobile && Boolean(selected);

  return (
    <div className="flex flex-col h-full min-h-0">
      {/* Branch + Remote Ops Bar */}
      {!showMobileDiff && (
        <div className="px-2.5 py-2 border-b border-border flex items-center justify-between gap-1.5 shrink-0">
          <div className="flex items-center gap-1.5 min-w-0">
            <GitBranch size={13} className="text-accent shrink-0" />
            {status?.branches && status.branches.length > 1 ? (
              <Select
                value={status.branch ?? ""}
                onChange={(e) => void switchBranch(e.target.value)}
                className="h-7 text-[12px] font-mono max-w-[140px]"
              >
                {status.branches.map((b) => (
                  <option key={b} value={b}>{b}</option>
                ))}
              </Select>
            ) : (
              <span className="text-[12px] font-mono font-medium text-text truncate">
                {status?.branch || "Git 저장소 없음"}
              </span>
            )}
            {(status?.ahead || status?.behind) ? (
              <span className="inline-flex items-center gap-1 text-[10.5px] font-mono tabular-nums text-dim shrink-0">
                {status.ahead ? <span className="inline-flex items-center text-success"><ArrowUp size={10} />{status.ahead}</span> : null}
                {status.behind ? <span className="inline-flex items-center text-warning"><ArrowDown size={10} />{status.behind}</span> : null}
              </span>
            ) : null}
          </div>
          <div className="flex items-center gap-0.5 shrink-0">
            <Button size="xs" variant="ghost" title="Pull (--ff-only)" disabled={remoteBusy !== ""} onClick={() => void runRemote("pull")}>
              <Download size={12} />
            </Button>
            <Button size="xs" variant="ghost" title="Push" disabled={remoteBusy !== ""} onClick={() => void runRemote("push")}>
              <Upload size={12} />
            </Button>
            <Button
              size="xs"
              variant={stashOpen ? "secondary" : "ghost"}
              title="Stash 관리"
              onClick={() => {
                const next = !stashOpen;
                setStashOpen(next);
                if (next) void loadStash();
              }}
            >
              <Archive size={12} />
            </Button>
            <Button size="xs" variant="ghost" title="새로고침" onClick={() => void loadStatus()} disabled={loading}>
              <RefreshCw size={12} className={loading ? "animate-spin" : ""} />
            </Button>
          </div>
        </div>
      )}

      {!showMobileDiff && stashOpen && (
        <div className="px-2.5 py-2 border-b border-border bg-panel2/40 space-y-1.5 shrink-0">
          <div className="flex items-center justify-between text-[11px] font-semibold text-dim">
            <span>스태시 ({stashItems.length})</span>
            <Button size="xs" variant="secondary" disabled={stagedList.length === 0 && unstagedList.length === 0} onClick={() => void runStash("push")}>
              현재 변경 저장
            </Button>
          </div>
          {stashItems.length === 0 ? (
            <div className="text-[11px] text-faint">저장된 스태시가 없습니다.</div>
          ) : (
            <div className="space-y-1 max-h-28 overflow-y-auto">
              {stashItems.map((st) => (
                <div key={st.ref} className="flex items-center gap-1.5 text-[11px]">
                  <span className="font-mono text-accent shrink-0">{st.ref}</span>
                  <span className="truncate flex-1 text-text">{st.message}</span>
                  <button type="button" onClick={() => void runStash("pop", st.ref)} className="text-accent hover:underline cursor-pointer shrink-0">복원</button>
                  <button type="button" onClick={() => { setDropTarget(st); setDropOpen(true); }} className="text-faint hover:text-danger cursor-pointer shrink-0">삭제</button>
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {/* Commit Box + Change Lists */}
      {!showMobileDiff && (
        <div className={cn("overflow-y-auto p-2.5 space-y-3", selected && !mobile ? "h-[42%] border-b border-border" : "flex-1")}>
          {stagedList.length > 0 && (
            <form onSubmit={commit} className="flex gap-1">
              <Input
                value={commitMsg}
                onChange={(e) => setCommitMsg(e.target.value)}
                placeholder="커밋 메시지 입력…"
                className="h-7.5 text-[12px]"
              />
              <Button type="button" size="xs" variant="ghost" title="커밋 메시지 자동 생성" onClick={() => void generateCommitMsg()}>
                <Sparkles size={12} />
              </Button>
              <Button type="submit" size="xs" variant="primary" disabled={committing || !commitMsg.trim()}>
                <GitCommitHorizontal size={12} /> 커밋
              </Button>
            </form>
          )}

          {/* Staged */}
          <div className="space-y-1">
            <div className="flex items-center justify-between text-[11px] font-semibold uppercase tracking-wider text-faint">
              <span>스테이징됨 ({stagedList.length})</span>
              {stagedList.length > 0 && (
                <button type="button" onClick={() => void stageAll(false)} className="text-dim hover:text-text cursor-pointer">
                  모두 해제
                </button>
              )}
            </div>
            {stagedList.map((c) => (
              <ChangeRow
                key={`s:${c.path}`}
                change={c}
                menu={changeMenu(c)}
                active={selected?.path === c.path && selected.staged}
                onSelect={() => void openDiff(c.path, true)}
                onToggle={() => void toggleStage(c.path, false)}
              />
            ))}
          </div>

          {/* Unstaged */}
          <div className="space-y-1">
            <div className="flex items-center justify-between text-[11px] font-semibold uppercase tracking-wider text-faint">
              <span>변경됨 ({unstagedList.length})</span>
              {unstagedList.length > 0 && (
                <button type="button" onClick={() => void stageAll(true)} className="text-accent hover:underline cursor-pointer">
                  모두 스테이징
                </button>
              )}
            </div>
            {unstagedList.map((c) => (
              <ChangeRow
                key={`u:${c.path}`}
                change={c}
                menu={changeMenu(c)}
                active={selected?.path === c.path && !selected.staged}
                onSelect={() => void openDiff(c.path, false)}
                onToggle={() => void toggleStage(c.path, true)}
                onDiscard={() => setDiscardTarget(c.path)}
              />
            ))}
            {stagedList.length === 0 && unstagedList.length === 0 && (
              <div className="text-[12px] text-faint py-3 text-center">변경된 파일이 없습니다.</div>
            )}
          </div>

          {/* Recent Commits (clickable to view commit diff!) */}
          {status?.commits && status.commits.length > 0 && (
            <div className="space-y-1 pt-2 border-t border-border">
              <div className="text-[11px] font-semibold uppercase tracking-wider text-faint">최근 커밋</div>
              {status.commits.slice(0, 10).map((cm) => (
                <button
                  key={cm.hash}
                  type="button"
                  onClick={() => void openCommitDiff(cm.hash, cm.subject)}
                  className={cn(
                    "w-full flex items-baseline gap-2 text-[11.5px] px-1.5 py-1 rounded text-left cursor-pointer transition-colors",
                    selected?.commitHash === cm.hash ? "bg-accent/15 text-text" : "hover:bg-panel2",
                  )}
                >
                  <span className="font-mono text-accent shrink-0">{cm.hash.slice(0, 7)}</span>
                  <span className="text-text truncate flex-1">{cm.subject}</span>
                </button>
              ))}
            </div>
          )}
        </div>
      )}

      {/* Clean Diff Viewer */}
      {selected && (
        <div className="flex-1 min-h-0 flex flex-col">
          <div className="px-2.5 py-1.5 bg-panel border-b border-border flex items-center justify-between gap-2 shrink-0">
            <div className="flex items-center gap-1.5 min-w-0">
              {mobile && (
                <Button size="xs" variant="ghost" onClick={() => setSelected(null)}>
                  <ArrowLeft size={13} /> 목록
                </Button>
              )}
              <span className="text-[11.5px] font-mono text-text truncate">{selected.path}</span>
              <Badge className="text-[10px]">
                {selected.commitHash ? "커밋" : selected.staged ? "스테이징됨" : "작업 트리"}
              </Badge>
            </div>
            <div className="flex items-center gap-1 shrink-0">
              <button
                type="button"
                onClick={() => setDiffStyle((s) => (s === "unified" ? "split" : "unified"))}
                className="hidden sm:inline-flex px-2 h-6 items-center rounded border border-border bg-panel2 text-[11px] text-dim hover:text-text cursor-pointer"
              >
                {diffStyle === "unified" ? "Unified" : "Split"}
              </button>
              {!selected.commitHash && (
                <Button size="xs" variant="secondary" onClick={() => void toggleStage(selected.path, !selected.staged)}>
                  {selected.staged ? <Minus size={12} /> : <Check size={12} />}
                  {selected.staged ? "해제" : "스테이징"}
                </Button>
              )}
            </div>
          </div>

          <div className="flex-1 overflow-auto bg-code-bg font-mono text-[11.5px] leading-relaxed">
            {diff?.binary ? (
              <div className="p-4 text-dim">바이너리 변경 사항</div>
            ) : parsedLines.length === 0 ? (
              <div className="p-4 text-faint">표시할 diff가 없습니다.</div>
            ) : diffStyle === "split" ? (
              <table className="w-full min-w-[540px] border-collapse">
                <tbody>
                  {splitRows.map((row, idx) =>
                    row.hunk ? (
                      <tr key={idx} className="bg-accent/10 text-accent">
                        <td colSpan={4} className="px-2.5 py-0.5 whitespace-pre">
                          {row.hunk}
                        </td>
                      </tr>
                    ) : (
                      <tr key={idx}>
                        <td className="w-9 px-1.5 text-right select-none text-faint border-r border-border/40 bg-panel/40 align-top">
                          {row.left?.line ?? ""}
                        </td>
                        <td
                          className={cn(
                            "w-1/2 px-2 whitespace-pre border-r border-border align-top",
                            row.left?.type === "del" && "bg-danger/12 text-danger",
                          )}
                        >
                          {row.left?.text ?? ""}
                        </td>
                        <td className="w-9 px-1.5 text-right select-none text-faint border-r border-border/40 bg-panel/40 align-top">
                          {row.right?.line ?? ""}
                        </td>
                        <td
                          className={cn(
                            "w-1/2 px-2 whitespace-pre align-top",
                            row.right?.type === "add" && "bg-success/12 text-success",
                          )}
                        >
                          {row.right?.text ?? ""}
                        </td>
                      </tr>
                    ),
                  )}
                </tbody>
              </table>
            ) : (
              <table className="w-full border-collapse">
                <tbody>
                  {parsedLines.map((row, idx) => (
                    <tr
                      key={idx}
                      className={cn(
                        row.type === "add" && "bg-success/12",
                        row.type === "del" && "bg-danger/12",
                        row.type === "hunk" && "bg-accent/10 text-accent",
                      )}
                    >
                      <td className="w-9 px-1.5 text-right select-none text-faint border-r border-border/50">
                        {row.oldLine ?? ""}
                      </td>
                      <td className="w-9 px-1.5 text-right select-none text-faint border-r border-border/50">
                        {row.newLine ?? ""}
                      </td>
                      <td
                        className={cn(
                          "px-2.5 whitespace-pre",
                          row.type === "add" && "text-success",
                          row.type === "del" && "text-danger",
                        )}
                      >
                        {row.text}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
        </div>
      )}

      <ConfirmDialog
        open={Boolean(discardTarget)}
        onOpenChange={(o) => { if (!o) setDiscardTarget(null); }}
        title="변경 사항 되돌리기"
        description={`"${discardTarget ?? ""}" 파일의 스테이징되지 않은 변경을 모두 되돌립니다. 이 작업은 취소할 수 없습니다.`}
        confirmLabel="되돌리기"
        danger
        onConfirm={confirmDiscard}
      />

      <ConfirmDialog
        open={dropOpen}
        onOpenChange={setDropOpen}
        title="스태시 삭제"
        description={`${dropTarget?.ref ?? ""} "${dropTarget?.message ?? ""}" 스태시에 저장된 변경을 삭제합니다. 복원하지 않은 변경은 되찾을 수 없습니다.`}
        confirmLabel="스태시 삭제"
        danger
        onConfirm={async () => {
          if (dropTarget) await runStash("drop", dropTarget.ref);
        }}
      />
    </div>
  );
}

function ChangeRow({
  change,
  menu,
  active,
  onSelect,
  onToggle,
  onDiscard,
}: {
  change: GitChange;
  menu: MenuSource;
  active: boolean;
  onSelect: () => void;
  onToggle: () => void;
  onDiscard?: () => void;
}) {
  return (
    <ContextMenuArea items={menu} header={change.path}>
    <div
      title="오른쪽 클릭으로 메뉴"
      className={cn(
        "group flex items-center gap-1.5 px-2 py-1 rounded-md text-[12px] transition-colors data-[state=open]:ring-1 data-[state=open]:ring-accent/55 data-[state=open]:bg-panel2",
        active ? "bg-accent/15 text-text" : "text-dim hover:text-text hover:bg-panel2",
      )}
    >
      <button type="button" onClick={onSelect} className="flex-1 min-w-0 text-left font-mono truncate cursor-pointer">
        {change.path}
      </button>
      <span className="text-[10.5px] font-mono text-faint shrink-0">{change.status}</span>
      {onDiscard && (
        <button
          type="button"
          onClick={onDiscard}
          title="변경 되돌리기"
          className="h-6 w-6 inline-flex items-center justify-center rounded text-faint hover:text-danger hover:bg-danger/10 cursor-pointer"
        >
          <RotateCcw size={11} />
        </button>
      )}
      <button
        type="button"
        onClick={onToggle}
        title={change.staged ? "스테이징 해제" : "스테이징"}
        className="h-6 w-6 inline-flex items-center justify-center rounded text-dim hover:text-accent hover:bg-panel3 cursor-pointer"
      >
        {change.staged ? <Minus size={12} /> : <Plus size={12} />}
      </button>
      {/* Right-click and long-press open the same menu; touch screens get a visible button too. */}
      <span className="pointer-fine:hidden">
        <ActionMenu
          items={menu}
          header={change.path}
          trigger={
            <button type="button" aria-label={`${change.path} 메뉴`} className="h-8 w-8 inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 cursor-pointer">
              <MoreHorizontal size={13} />
            </button>
          }
        />
      </span>
    </div>
    </ContextMenuArea>
  );
}

function parseUnifiedDiff(raw: string): { type: "hunk" | "add" | "del" | "ctx"; oldLine?: number; newLine?: number; text: string }[] {
  if (!raw) return [];
  const out: { type: "hunk" | "add" | "del" | "ctx"; oldLine?: number; newLine?: number; text: string }[] = [];
  let oldN = 0;
  let newN = 0;
  for (const line of raw.split("\n")) {
    if (
      line.startsWith("diff --git ") ||
      line.startsWith("index ") ||
      line.startsWith("--- ") ||
      line.startsWith("+++ ") ||
      line.startsWith("new file mode") ||
      line.startsWith("deleted file mode")
    ) {
      continue;
    }
    const hunk = line.match(/^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@(.*)$/);
    if (hunk) {
      oldN = Number(hunk[1]);
      newN = Number(hunk[2]);
      out.push({ type: "hunk", text: line });
      continue;
    }
    if (line.startsWith("+")) {
      out.push({ type: "add", newLine: newN++, text: line });
    } else if (line.startsWith("-")) {
      out.push({ type: "del", oldLine: oldN++, text: line });
    } else if (oldN > 0 || newN > 0) {
      out.push({ type: "ctx", oldLine: oldN++, newLine: newN++, text: line });
    }
  }
  return out;
}

type DiffLine = ReturnType<typeof parseUnifiedDiff>[number];
interface SplitDiffRow {
  hunk?: string;
  left?: { line?: number; text: string; type: "del" | "ctx" };
  right?: { line?: number; text: string; type: "add" | "ctx" };
}

function buildSplitDiffRows(lines: DiffLine[]): SplitDiffRow[] {
  const rows: SplitDiffRow[] = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (line.type === "hunk") {
      rows.push({ hunk: line.text });
      i++;
      continue;
    }
    if (line.type === "ctx") {
      rows.push({
        left: { line: line.oldLine, text: line.text.slice(1), type: "ctx" },
        right: { line: line.newLine, text: line.text.slice(1), type: "ctx" },
      });
      i++;
      continue;
    }
    // Pair consecutive deletions and additions side by side
    const dels: DiffLine[] = [];
    const adds: DiffLine[] = [];
    while (i < lines.length && lines[i].type === "del") dels.push(lines[i++]);
    while (i < lines.length && lines[i].type === "add") adds.push(lines[i++]);
    const count = Math.max(dels.length, adds.length);
    for (let k = 0; k < count; k++) {
      rows.push({
        left: dels[k] ? { line: dels[k].oldLine, text: dels[k].text.slice(1), type: "del" } : undefined,
        right: adds[k] ? { line: adds[k].newLine, text: adds[k].text.slice(1), type: "add" } : undefined,
      });
    }
  }
  return rows;
}
