import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import {
  AlertTriangle,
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
  Trash2,
  Upload,
} from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { reportFailure } from "../../lib/refusal";
import { copyText } from "../../lib/clipboard";
import { absolutePath, quoteText } from "../../lib/menus/file-menus";
import { buildGitChangeMenu } from "../../lib/menus/git-menus";
import { cn } from "../../lib/utils";
import { streamBus, useAppStore } from "../../store/app-store";
import { workspaceFlow } from "../../store/flow";
import { toast } from "../../store/toast-store";
import { CHANGE_WORDS, useWorkspaceGit, workspaceGit, type GitChange } from "../../store/workspace-git";
import { useUI } from "../../store/ui-store";
import { ActionMenu, ContextMenuArea, type MenuSource } from "../../ui/action-menu";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { Badge, Button, Input, Select } from "../../ui/primitives";
import { FlowFold } from "../flow/FlowFold";
import { focusNext } from "../flow/next-focus";
import { pushCommits } from "../flow/push";
import { buildSplitDiffRows, parseUnifiedDiff, parseUnifiedDiffHunks, type GitDiffHunk } from "./git-diff";
import { GitConflictResolver } from "./GitConflictResolver";
import { commitDrafts, committedText, gitOperations } from "./git-panel-state";
import { latestRequests } from "../../lib/latest-request";

interface GitDiffResponse {
  path: string;
  diff: string;
  staged: boolean;
  truncated?: boolean;
  binary?: boolean;
}

interface GitPanelProps {
  workspaceId: string;
  mobile?: boolean;
  quoteSessionKey?: string;
}

type StashEntry = { ref: string; oid: string; message: string; date: string };

/**
 * One mount per workspace. Status, stash list, selection, diff and every open
 * confirmation belong to the workspace they were loaded for: switching the
 * workspace starts a new panel, so "삭제"/"복원"/"되돌리기" can only act on what
 * the list on screen shows, and a late answer for the previous workspace has
 * nowhere to land.
 */
export function GitPanel(props: GitPanelProps) {
  return <WorkspaceGitPanel key={props.workspaceId} {...props} />;
}

function WorkspaceGitPanel({ workspaceId, mobile, quoteSessionKey }: GitPanelProps) {
  const fileTarget = useUI((s) => s.fileTarget);
  const clearFileTarget = useUI((s) => s.clearFileTarget);
  const jumpToFile = useUI((s) => s.jumpToFile);
  const insertQuote = useUI((s) => s.insertQuote);
  const workspaceDirectory = useAppStore(
    (s) => s.projects.flatMap((p) => p.workspaces).find((w) => w.id === workspaceId)?.directory ?? "",
  );

  // Shared with everything else that shows this workspace's status, and
  // read again when the workspace changes or the event stream comes back.
  const git = useWorkspaceGit(workspaceId);
  const status = git.data ?? null;
  const loading = git.loading;
  const [selected, setSelected] = useState<{ path: string; staged: boolean; commitHash?: string } | null>(null);
  // Undefined while a selection is loading, null after a failed read.
  const [diff, setDiff] = useState<GitDiffResponse | null>();
  // An unfinished message, and a commit or remote action still running, stay
  // with their workspace while the panel shows another (see git-panel-state.ts).
  const commitMsg = useSyncExternalStore(commitDrafts.subscribe, () => commitDrafts.get(workspaceId));
  const setCommitMsg = useCallback((message: string) => commitDrafts.set(workspaceId, message), [workspaceId]);
  const running = useSyncExternalStore(gitOperations.subscribe, () => gitOperations.get(workspaceId));
  const committing = running.commit;
  const remoteBusy = running.remote;
  const [stashItems, setStashItems] = useState<StashEntry[]>([]);
  const [stashOpen, setStashOpen] = useState(false);
  const [stashState, setStashState] = useState<{ loading?: boolean; checked?: number; error?: string; truncated?: boolean }>({});
  const [stashBusy, setStashBusy] = useState(false);
  const stashDisabled = stashBusy || Boolean(stashState.error || stashState.loading || !stashState.checked);
  const [discardTarget, setDiscardTarget] = useState<string | null>(null);
  // The target outlives the open flag so the text does not blank while closing.
  const [dropTarget, setDropTarget] = useState<StashEntry | null>(null);
  const [dropOpen, setDropOpen] = useState(false);
  const [diffStyle, setDiffStyle] = useState<"unified" | "split">("unified");
  const [conflictsOpen, setConflictsOpen] = useState(false);
  const [branchPanelOpen, setBranchPanelOpen] = useState(false);
  const [newBranchName, setNewBranchName] = useState("");
  const [branchBusy, setBranchBusy] = useState(false);
  const [deleteBranchTarget, setDeleteBranchTarget] = useState<{ name: string; force: boolean } | null>(null);
  const [logCommits, setLogCommits] = useState<{ hash: string; subject: string; author: string; date: string }[]>([]);
  const [logHasMore, setLogHasMore] = useState(false);
  const [logLoading, setLogLoading] = useState(false);
  const [hunkBusy, setHunkBusy] = useState<number | null>(null);

  const diffAbortRef = useRef<AbortController | null>(null);
  const lists = useRef<HTMLDivElement>(null);
  const unstagedHead = useRef<HTMLDivElement>(null);
  // False once this workspace's panel is gone: an action that finishes later
  // reloads nothing and writes nothing.
  const aliveRef = useRef(true);
  const [stashRequests] = useState(latestRequests);
  const [messageRequests] = useState(latestRequests);

  const loadStatus = useCallback(async () => {
    if (!workspaceId || !aliveRef.current) return;
    await workspaceGit.reload(workspaceId);
  }, [workspaceId]);

  useEffect(() => {
    aliveRef.current = true;
    return () => {
      aliveRef.current = false;
      diffAbortRef.current?.abort();
      stashRequests.begin();
    };
  }, [workspaceId, stashRequests]);

  // What ends after the panel went (or came back) is done for the workspace,
  // not for this mount: its status is read again either way.
  async function pull() {
    const workspace = workspaceId;
    await gitOperations.run(workspace, "pull", async () => {
      try {
        await api(`/api/workspaces/${encodeURIComponent(workspace)}/git/remote`, {
          method: "POST",
          body: { action: "pull" },
        });
        toast("원격 변경을 받았습니다", "success");
        await workspaceGit.reload(workspace);
      } catch (err) {
        reportFailure("원격 변경을 받지 못했습니다", err);
      }
    });
  }

  async function generateCommitMsg() {
    if (!workspaceId) return;
    const request = messageRequests.begin();
    const draft = commitDrafts.get(workspaceId);
    try {
      const res = await api<{ message?: string }>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/git/commit-message`,
        { method: "POST", body: {} },
      );
      if (res.message && aliveRef.current && messageRequests.isLatest(request) && commitDrafts.get(workspaceId) === draft) {
        setCommitMsg(res.message);
      }
    } catch { /* ignore */ }
  }

  const loadStash = useCallback(async () => {
    if (!workspaceId || !aliveRef.current) return;
    // Stash refs are positions (stash@{0}): only the newest list may be shown.
    const request = stashRequests.begin();
    setStashState((s) => ({ ...s, loading: true }));
    try {
      const res = await api<{ items?: StashEntry[]; truncated?: boolean }>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/git/stash`,
        { method: "POST", body: { action: "list" } },
      );
      if (!stashRequests.isLatest(request)) return;
      if (!Array.isArray(res.items)) throw new Error("목록 형식 오류");
      setStashItems(res.items);
      setStashState({ checked: Date.now(), truncated: res.truncated });
    } catch (err) {
      if (!stashRequests.isLatest(request)) return;
      setStashState((old) => ({ checked: old.checked, error: err instanceof ApiError ? err.message : "저장소 상태를 확인하세요." }));
    }
  }, [workspaceId, stashRequests]);

  useEffect(() => {
    if (!stashOpen) return;
    const off = streamBus.onWorkspaceChanged((e) => {
      if (e.workspace === workspaceId && e.kinds.includes("git")) void loadStash();
    });
    const synced = streamBus.onResync(() => void loadStash());
    return () => { off(); synced(); };
  }, [stashOpen, workspaceId, loadStash]);

  const currentStash = (item: StashEntry) => stashItems.some((s) => s.ref === item.ref && s.oid === item.oid);

  async function runStash(action: "push" | "pop" | "drop", item?: StashEntry) {
    if (stashDisabled || (item && !currentStash(item))) return;
    setStashBusy(true);
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/git/stash`, {
        method: "POST",
        body: { action, ref: item?.ref ?? "", oid: item?.oid },
      });
      toast(action === "push" ? "변경 사항을 스태시에 저장했습니다" : action === "pop" ? "스태시를 복원했습니다" : "스태시를 삭제했습니다", "success");
      await loadStatus();
      await loadStash();
    } catch (err) {
      reportFailure("스태시 작업 실패", err);
      await Promise.all([loadStash(), loadStatus()]);
    } finally {
      setStashBusy(false);
    }
  }

  function closeDiff() {
    diffAbortRef.current?.abort();
    diffAbortRef.current = null;
    setSelected(null);
    setDiff(undefined);
  }

  const openDiff = useCallback(
    async (path: string, staged: boolean) => {
      if (!workspaceId) return;
      diffAbortRef.current?.abort();
      const ac = new AbortController();
      diffAbortRef.current = ac;
      setDiff(undefined);
      setSelected({ path, staged });
      try {
        const res = await api<GitDiffResponse>(
          `/api/workspaces/${encodeURIComponent(workspaceId)}/diff?path=${encodeURIComponent(path)}&staged=${staged ? "1" : "0"}`,
          { signal: ac.signal },
        );
        if (ac.signal.aborted) return;
        setDiff(res);
      } catch {
        if (ac.signal.aborted) return;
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
      setDiff(undefined);
      setSelected({ path: `${hash.slice(0, 7)} · ${subject}`, staged: false, commitHash: hash });
      try {
        const res = await api<{ hash: string; diff: string; truncated?: boolean }>(
          `/api/workspaces/${encodeURIComponent(workspaceId)}/git/commit/${encodeURIComponent(hash)}`,
          { signal: ac.signal },
        );
        if (ac.signal.aborted) return;
        setDiff({ path: res.hash, diff: res.diff, staged: false, truncated: res.truncated });
      } catch (err) {
        if (ac.signal.aborted) return;
        reportFailure("커밋 Diff 조회 실패", err);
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
    const view = diffAbortRef.current;
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/diff`, {
        method: "POST",
        body: { path, action: stage ? "stage" : "unstage" },
      });
      await loadStatus();
      if (aliveRef.current && view === diffAbortRef.current && selected?.path === path) {
        void openDiff(path, stage);
      }
    } catch (err) {
      reportFailure("스테이징 변경 실패", err);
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
      reportFailure("전체 스테이징 실패", err);
    }
  }

  async function commit(e: React.FormEvent) {
    e.preventDefault();
    const message = commitMsg.trim();
    const workspace = workspaceId;
    if (!message) return;
    const view = diffAbortRef.current;
    messageRequests.begin();
    let flow: Promise<void> | undefined;
    await gitOperations.run(workspace, "commit", async () => {
      try {
        const { commit: hash } = await api<{ commit?: string }>(`/api/workspaces/${encodeURIComponent(workspace)}/git/commit`, {
          method: "POST",
          body: { message },
        });
        // A message typed while the commit ran is the next one: it stays.
        if (commitDrafts.get(workspace).trim() === message) commitDrafts.set(workspace, "");
        flow = workspaceFlow.reload(workspace);
        await workspaceGit.reload(workspace);
        toast(committedText(hash), "success");
      } catch (err) {
        reportFailure("커밋 실패", err);
      }
    });
    if (!flow) return;
    if (aliveRef.current && view === diffAbortRef.current) closeDiff();
    // The field for the message went with the last staged file.
    await flow;
    focusNext(lists.current, unstagedHead.current);
  }

  async function switchBranch(branch: string) {
    if (!branch || branch === status?.branch) return;
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/git/checkout`, {
        method: "POST",
        body: { branch },
      });
      setLogCommits([]);
      setLogHasMore(false);
      await loadStatus();
      toast(`브랜치를 ${branch}(으)로 전환했습니다`, "success");
    } catch (err) {
      reportFailure("브랜치 전환 실패", err);
    }
  }

  async function createBranch(e: React.FormEvent) {
    e.preventDefault();
    const name = newBranchName.trim();
    if (!name || branchBusy) return;
    setBranchBusy(true);
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/git/branches`, {
        method: "POST",
        body: { name, checkout: true },
      });
      setNewBranchName("");
      setBranchPanelOpen(false);
      setLogCommits([]);
      setLogHasMore(false);
      await loadStatus();
      toast(`브랜치 ${name}을(를) 생성하고 전환했습니다`, "success");
    } catch (err) {
      reportFailure("브랜치 생성 실패", err);
    } finally {
      setBranchBusy(false);
    }
  }

  async function confirmDeleteBranch() {
    if (!deleteBranchTarget) return;
    const { name, force } = deleteBranchTarget;
    try {
      await api(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/git/branches?name=${encodeURIComponent(name)}${force ? "&force=1" : ""}`,
        { method: "DELETE" },
      );
      setDeleteBranchTarget(null);
      await loadStatus();
      toast(`브랜치 ${name}을(를) 삭제했습니다`, "info");
    } catch (err) {
      if (!force && err instanceof ApiError && err.status === 409) {
        setDeleteBranchTarget({ name, force: true });
        toast("병합되지 않은 브랜치입니다", "info", "강제 삭제를 진행하려면 한 번 더 확인하세요.");
        return;
      }
      reportFailure("브랜치 삭제 실패", err);
    }
  }

  async function loadMoreCommits() {
    if (!workspaceId || logLoading) return;
    setLogLoading(true);
    try {
      const skip = logCommits.length > 0 ? logCommits.length : 0;
      const res = await api<{
        commits?: { hash: string; subject: string; author: string; date: string }[];
        hasMore?: boolean;
      }>(`/api/workspaces/${encodeURIComponent(workspaceId)}/git/log?limit=60&skip=${skip}`);
      const next = res.commits ?? [];
      setLogCommits((prev) => {
        if (skip === 0) return next;
        const seen = new Set(prev.map((c) => c.hash));
        return [...prev, ...next.filter((c) => !seen.has(c.hash))];
      });
      setLogHasMore(Boolean(res.hasMore));
    } catch (err) {
      reportFailure("커밋 이력 조회 실패", err);
    } finally {
      setLogLoading(false);
    }
  }

  async function applyHunk(action: "stage" | "unstage" | "discard", hunk: GitDiffHunk) {
    if (!selected || selected.commitHash || hunkBusy !== null) return;
    const view = diffAbortRef.current;
    const targetPath = selected.path;
    const targetStaged = selected.staged;
    setHunkBusy(hunk.index);
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/git/hunk`, {
        method: "POST",
        body: { action, patch: hunk.patch },
      });
      await loadStatus();
      if (aliveRef.current && view === diffAbortRef.current && selected.path === targetPath) {
        await openDiff(targetPath, targetStaged);
      }
      toast(
        action === "stage"
          ? "선택한 블록을 스테이징했습니다"
          : action === "unstage"
            ? "선택한 블록의 스테이징을 해제했습니다"
            : "선택한 블록의 변경을 되돌렸습니다",
        action === "discard" ? "info" : "success",
      );
    } catch (err) {
      reportFailure("블록 작업 실패", err);
    } finally {
      if (aliveRef.current) setHunkBusy(null);
    }
  }

  async function confirmDiscard() {
    if (!discardTarget) return;
    const view = diffAbortRef.current;
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/git/discard`, {
        method: "POST",
        body: { path: discardTarget },
      });
      if (aliveRef.current && view === diffAbortRef.current && selected?.path === discardTarget) closeDiff();
      await loadStatus();
      toast(`${discardTarget} 변경을 되돌렸습니다`, "info");
    } catch (err) {
      reportFailure("변경 되돌리기 실패", err);
    }
  }

  const changeMenu = (c: GitChange): MenuSource => () =>
    buildGitChangeMenu(
      { path: c.path, status: c.status, staged: Boolean(c.staged), workspaceDirectory, canQuote: Boolean(quoteSessionKey) },
      {
        showDiff: () => void openDiff(c.path, Boolean(c.staged)),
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
  const diffHunks = useMemo(
    () => (selected && !selected.commitHash && diff?.diff ? parseUnifiedDiffHunks(diff.diff) : []),
    [selected, diff?.diff],
  );
  const hunkByRow = useMemo(() => new Map(diffHunks.map((h) => [h.rowIndex, h])), [diffHunks]);
  const splitRows = useMemo(
    () => (diffStyle === "split" ? buildSplitDiffRows(parsedLines) : []),
    [diffStyle, parsedLines],
  );
  const splitHunkByRow = useMemo(() => {
    const map = new Map<number, GitDiffHunk>();
    let hi = 0;
    splitRows.forEach((row, idx) => {
      if (row.hunk !== undefined) {
        if (diffHunks[hi]) map.set(idx, diffHunks[hi]);
        hi++;
      }
    });
    return map;
  }, [splitRows, diffHunks]);
  const conflicts = status?.conflicts ?? [];
  const commitsToShow = logCommits.length > 0 ? logCommits : (status?.commits ?? []).slice(0, 10);
  const showMobileDiff = mobile && Boolean(selected);

  if (conflictsOpen && conflicts.length > 0) {
    return (
      <GitConflictResolver
        workspaceId={workspaceId}
        conflicts={conflicts}
        quoteSessionKey={quoteSessionKey}
        onResolved={loadStatus}
        onClose={() => setConflictsOpen(false)}
      />
    );
  }

  return (
    <div className="flex flex-col h-full min-h-0">
      {/* Branch + Remote Ops Bar */}
      {!showMobileDiff && (
        <div className="px-2.5 py-2 border-b border-border flex items-center justify-between gap-1.5 shrink-0">
          <div className="flex items-center gap-1.5 min-w-0">
            <GitBranch size={13} className="text-accent shrink-0" />
            {status?.branches && status.branches.length > 1 ? (
              <Select
                aria-label="Git 브랜치"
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
              <span className="inline-flex items-center gap-1 text-[12px] font-mono tabular-nums text-dim shrink-0">
                {status.ahead ? <span className="inline-flex items-center text-success"><ArrowUp size={10} />{status.ahead}</span> : null}
                {status.behind ? <span className="inline-flex items-center text-warning"><ArrowDown size={10} />{status.behind}</span> : null}
              </span>
            ) : null}
          </div>
          <div className="flex items-center gap-0.5 shrink-0">
            {status?.available && (
              <Button
                size="xs"
                variant={branchPanelOpen ? "secondary" : "ghost"}
                title="브랜치 관리"
                aria-label="브랜치 관리"
                onClick={() => setBranchPanelOpen((v) => !v)}
              >
                <Plus size={12} />
              </Button>
            )}
            <Button size="xs" variant="ghost" title="원격 변경 받기 (pull --ff-only)" disabled={remoteBusy !== ""} onClick={() => void pull()}>
              <Download size={12} />
            </Button>
            <Button size="xs" variant="ghost" title="원격으로 푸시" disabled={remoteBusy !== ""} onClick={() => void pushCommits(workspaceId)}>
              <Upload size={12} />
            </Button>
            <Button
              size="xs"
              variant={stashOpen ? "secondary" : "ghost"}
              title="스태시 관리"
              onClick={() => {
                const next = !stashOpen;
                setStashOpen(next);
                if (next) void loadStash();
              }}
            >
              <Archive size={12} />
            </Button>
            <Button size="xs" variant="ghost" title="새로고침" onClick={() => { void loadStatus(); if (stashOpen) void loadStash(); }} disabled={loading}>
              <RefreshCw size={12} className={loading ? "animate-spin" : ""} />
            </Button>
          </div>
        </div>
      )}

      {!showMobileDiff && git.error !== undefined && (
        <div role="status" className="px-2.5 py-1.5 border-b border-border bg-warning/10 text-[12px] text-warning shrink-0">
          {status ? "Git 상태를 새로 읽지 못했습니다. 아래 내용은 이전 상태일 수 있습니다." : "Git 상태를 읽지 못했습니다."}
        </div>
      )}

      {!showMobileDiff && status?.truncated && (
        <div role="status" className="px-2.5 py-1.5 border-b border-border text-[12px] text-warning shrink-0">
          변경 목록의 일부만 표시됩니다.
        </div>
      )}

      {!showMobileDiff && branchPanelOpen && (
        <div className="px-2.5 py-2 border-b border-border bg-panel2/40 space-y-2 shrink-0">
          <form onSubmit={createBranch} className="flex items-center gap-1.5">
            <Input
              aria-label="새 브랜치 이름"
              value={newBranchName}
              onChange={(e) => setNewBranchName(e.target.value)}
              placeholder="새 브랜치 이름 (예: feat/login)…"
              className="h-7 text-[12px] font-mono flex-1"
            />
            <Button type="submit" size="xs" variant="primary" disabled={branchBusy || !newBranchName.trim()}>
              생성
            </Button>
          </form>
          {status?.branches && status.branches.length > 0 && (
            <div className="space-y-1 max-h-28 overflow-y-auto">
              {status.branches.map((b) => {
                const isCurrent = b === status.branch;
                return (
                  <div key={b} className="flex items-center justify-between gap-1.5 text-[12px]">
                    <button
                      type="button"
                      disabled={isCurrent}
                      onClick={() => void switchBranch(b)}
                      className={cn(
                        "flex-1 min-w-0 text-left font-mono truncate",
                        isCurrent ? "text-accent font-semibold" : "text-text hover:underline cursor-pointer",
                      )}
                    >
                      {b}{isCurrent ? " (현재)" : ""}
                    </button>
                    {!isCurrent && (
                      <button
                        type="button"
                        aria-label={`${b} 브랜치 삭제`}
                        title="브랜치 삭제"
                        onClick={() => setDeleteBranchTarget({ name: b, force: false })}
                        className="p-0.5 rounded text-faint hover:text-danger cursor-pointer shrink-0"
                      >
                        <Trash2 size={11} />
                      </button>
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </div>
      )}

      {!showMobileDiff && conflicts.length > 0 && (
        <div role="status" className="px-2.5 py-2 border-b border-border bg-warning/12 flex items-center justify-between gap-2 shrink-0">
          <div className="flex items-center gap-1.5 text-[12px] text-warning font-medium min-w-0">
            <AlertTriangle size={13} className="shrink-0" />
            <span className="truncate">병합 충돌 파일 {conflicts.length}개</span>
          </div>
          <Button size="xs" variant="primary" onClick={() => setConflictsOpen(true)}>
            충돌 해결기 열기
          </Button>
        </div>
      )}

      {!showMobileDiff && stashOpen && (
        <div className="px-2.5 py-2 border-b border-border bg-panel2/40 space-y-1.5 shrink-0">
          <div className="flex items-center justify-between text-[12px] font-semibold text-dim">
            <span>스태시{stashState.checked && ` (${stashItems.length}${stashState.truncated ? "+" : ""})`}</span>
            <Button size="xs" variant="secondary" disabled={stashDisabled || (stagedList.length === 0 && unstagedList.length === 0)} onClick={() => void runStash("push")}>
              현재 변경 저장
            </Button>
          </div>
          {stashState.error && (
            <div role="alert" className="text-[12px] text-danger space-y-1">
              <p>스태시 목록을 불러오지 못했습니다. {stashState.error}</p>
              {stashState.checked && <p className="text-dim">마지막 확인 {new Date(stashState.checked).toLocaleTimeString()}</p>}
              <Button size="xs" disabled={stashState.loading} onClick={() => void loadStash()}>다시 시도</Button>
            </div>
          )}
          {stashState.loading && <div className="text-[12px] text-dim">스태시 목록 확인 중…</div>}
          {stashState.truncated && <p className="text-[12px] text-dim">최근 항목만 표시합니다.</p>}
          {stashItems.length === 0 ? (
            !stashState.error && !stashState.loading && stashState.checked && <div className="text-[12px] text-faint">저장된 스태시가 없습니다.</div>
          ) : (
            <div className="space-y-1 max-h-28 overflow-y-auto">
              {stashItems.map((st) => (
                <div key={st.oid + st.ref} className="flex items-center gap-1.5 text-[12px]">
                  <span className="font-mono text-accent shrink-0">{st.ref}</span>
                  <span className="truncate flex-1 text-text">{st.message}</span>
                  <button type="button" disabled={stashDisabled} onClick={() => void runStash("pop", st)} className="text-accent hover:underline cursor-pointer shrink-0">복원</button>
                  <button type="button" disabled={stashDisabled} onClick={() => { setDropTarget(st); setDropOpen(true); }} className="text-faint hover:text-danger cursor-pointer shrink-0">삭제</button>
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {/* Commit Box + Change Lists */}
      {!showMobileDiff && (
        <div ref={lists} className={cn("overflow-y-auto p-2.5 space-y-3", selected && !mobile ? "h-[42%] border-b border-border" : "flex-1")}>
          <FlowFold workspace={workspaceId} session={quoteSessionKey} />
          {stagedList.length > 0 && (
            <form onSubmit={commit} className="flex gap-1">
              <Input
                aria-label="커밋 메시지"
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
            <div className="flex items-center justify-between text-[12px] font-semibold uppercase tracking-wider text-faint">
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
            <div ref={unstagedHead} tabIndex={-1} className="flex items-center justify-between text-[12px] font-semibold uppercase tracking-wider text-faint">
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
          {commitsToShow.length > 0 && (
            <div className="space-y-1 pt-2 border-t border-border">
              <div className="flex items-center justify-between">
                <span className="inline-flex items-center gap-1 text-[12px] font-semibold uppercase tracking-wider text-faint">
                  <span>최근 커밋</span>
                  <span className="tabular-nums">({commitsToShow.length}{logHasMore ? "+" : ""})</span>
                </span>
                {(logCommits.length === 0 || logHasMore) && (
                  <button
                    type="button"
                    disabled={logLoading}
                    onClick={() => void loadMoreCommits()}
                    className="text-[12px] text-accent hover:underline cursor-pointer disabled:opacity-50"
                  >
                    {logLoading ? "불러오는 중…" : logCommits.length === 0 ? "더 보기 (60)" : "이전 커밋 더 보기"}
                  </button>
                )}
              </div>
              {commitsToShow.map((cm) => (
                <button
                  key={cm.hash}
                  type="button"
                  onClick={() => void openCommitDiff(cm.hash, cm.subject)}
                  className={cn(
                    "w-full flex items-baseline gap-2 text-[12px] px-1.5 py-1 rounded text-left cursor-pointer transition-colors",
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
                <Button size="xs" variant="ghost" onClick={closeDiff}>
                  <ArrowLeft size={13} /> 목록
                </Button>
              )}
              <span className="text-[12px] font-mono text-text truncate">{selected.path}</span>
              <Badge className="text-[12px]">
                {selected.commitHash ? "커밋" : selected.staged ? "스테이징됨" : "작업 트리"}
              </Badge>
            </div>
            <div className="flex items-center gap-1 shrink-0">
              <button
                type="button"
                onClick={() => setDiffStyle((s) => (s === "unified" ? "split" : "unified"))}
                className="hidden sm:inline-flex px-2 h-6 items-center rounded border border-border bg-panel2 text-[12px] text-dim hover:text-text cursor-pointer"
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

          <div className="flex-1 overflow-auto bg-code-bg font-mono text-[12px] leading-relaxed">
            {diff?.truncated && <div role="status" className="p-2 text-warning">차이의 일부만 표시됩니다.</div>}
            {diff === undefined ? (
              <div role="status" className="p-4 text-dim">불러오는 중…</div>
            ) : diff === null ? (
              <div role="alert" className="p-4 text-danger">차이를 읽지 못했습니다. 목록에서 다시 선택하세요.</div>
            ) : diff.binary ? (
              <div className="p-4 text-dim">바이너리 변경 사항</div>
            ) : parsedLines.length === 0 ? (
              <div className="p-4 text-faint">표시할 diff가 없습니다.</div>
            ) : diffStyle === "split" ? (
              <table className="w-full min-w-[540px] border-collapse">
                <tbody>
                  {splitRows.map((row, idx) =>
                    row.hunk !== undefined || row.meta !== undefined ? (
                      <tr key={idx} className={row.hunk !== undefined ? "bg-accent/10 text-accent" : "text-faint italic"}>
                        <td colSpan={4} className="px-2.5 py-0.5 whitespace-pre">
                          {row.hunk !== undefined && splitHunkByRow.has(idx) && !selected.commitHash ? (
                            <div className="flex items-center justify-between gap-2">
                              <span className="truncate">{row.hunk}</span>
                              <span className="inline-flex items-center gap-1 font-sans shrink-0">
                                {selected.staged ? (
                                  <button
                                    type="button"
                                    disabled={hunkBusy !== null}
                                    onClick={() => void applyHunk("unstage", splitHunkByRow.get(idx)!)}
                                    className="px-1.5 py-0.5 rounded bg-panel border border-border text-[12px] text-text hover:border-accent cursor-pointer disabled:opacity-50"
                                  >
                                    이 블록 해제
                                  </button>
                                ) : (
                                  <>
                                    <button
                                      type="button"
                                      disabled={hunkBusy !== null}
                                      onClick={() => void applyHunk("stage", splitHunkByRow.get(idx)!)}
                                      className="px-1.5 py-0.5 rounded bg-panel border border-border text-[12px] text-accent hover:border-accent cursor-pointer disabled:opacity-50"
                                    >
                                      이 블록 스테이징
                                    </button>
                                    <button
                                      type="button"
                                      disabled={hunkBusy !== null}
                                      onClick={() => void applyHunk("discard", splitHunkByRow.get(idx)!)}
                                      className="px-1.5 py-0.5 rounded bg-panel border border-border text-[12px] text-danger hover:border-danger cursor-pointer disabled:opacity-50"
                                    >
                                      이 블록 되돌리기
                                    </button>
                                  </>
                                )}
                              </span>
                            </div>
                          ) : (
                            row.hunk ?? row.meta
                          )}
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
                          row.type === "meta" && "text-faint italic",
                        )}
                      >
                        {row.type === "hunk" && hunkByRow.has(idx) && !selected.commitHash ? (
                          <div className="flex items-center justify-between gap-2">
                            <span className="truncate">{row.text}</span>
                            <span className="inline-flex items-center gap-1 font-sans shrink-0">
                              {selected.staged ? (
                                <button
                                  type="button"
                                  disabled={hunkBusy !== null}
                                  onClick={() => void applyHunk("unstage", hunkByRow.get(idx)!)}
                                  className="px-1.5 py-0.5 rounded bg-panel border border-border text-[12px] text-text hover:border-accent cursor-pointer disabled:opacity-50"
                                >
                                  이 블록 해제
                                </button>
                              ) : (
                                <>
                                  <button
                                    type="button"
                                    disabled={hunkBusy !== null}
                                    onClick={() => void applyHunk("stage", hunkByRow.get(idx)!)}
                                    className="px-1.5 py-0.5 rounded bg-panel border border-border text-[12px] text-accent hover:border-accent cursor-pointer disabled:opacity-50"
                                  >
                                    이 블록 스테이징
                                  </button>
                                  <button
                                    type="button"
                                    disabled={hunkBusy !== null}
                                    onClick={() => void applyHunk("discard", hunkByRow.get(idx)!)}
                                    className="px-1.5 py-0.5 rounded bg-panel border border-border text-[12px] text-danger hover:border-danger cursor-pointer disabled:opacity-50"
                                  >
                                    이 블록 되돌리기
                                  </button>
                                </>
                              )}
                            </span>
                          </div>
                        ) : (
                          row.text
                        )}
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
        description={dropTarget && (stashState.error || !currentStash(dropTarget))
          ? "목록이 달라졌거나 현재 상태를 확인할 수 없습니다. 창을 닫고 목록을 다시 확인하세요."
          : `${dropTarget?.ref ?? ""} (${dropTarget?.oid.slice(0, 8) ?? ""}) "${dropTarget?.message ?? ""}" 스태시에 저장된 변경을 삭제합니다. 복원하지 않은 변경은 되찾을 수 없습니다.`}
        confirmLabel="스태시 삭제"
        disabled={stashDisabled || !dropTarget || !currentStash(dropTarget)}
        danger
        onConfirm={async () => {
          if (dropTarget) await runStash("drop", dropTarget);
        }}
      />

      <ConfirmDialog
        open={Boolean(deleteBranchTarget)}
        onOpenChange={(o) => { if (!o) setDeleteBranchTarget(null); }}
        title={deleteBranchTarget?.force ? "미병합 브랜치 강제 삭제" : "브랜치 삭제"}
        description={
          deleteBranchTarget?.force
            ? `"${deleteBranchTarget.name}" 브랜치에 아직 병합되지 않은 커밋이 있습니다. 강제로 삭제할까요?`
            : `"${deleteBranchTarget?.name ?? ""}" 로컬 브랜치를 삭제합니다.`
        }
        confirmLabel={deleteBranchTarget?.force ? "강제 삭제" : "브랜치 삭제"}
        danger
        onConfirm={confirmDeleteBranch}
      />
    </div>
  );
}

const CHANGE_ACTION =
  "h-24px w-24px inline-flex items-center justify-center rounded text-dim cursor-pointer opacity-0 group-hover/change:opacity-100 group-has-[[data-change-action]:focus-visible]/change:opacity-100";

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
        "group/change flex items-center h-8 pointer-coarse:h-[44px] px-2 rounded-md text-12 transition-colors data-[state=open]:ring-1 data-[state=open]:ring-accent/55 data-[state=open]:bg-panel2",
        active ? "bg-accent/15 text-text" : "text-dim hover:text-text hover:bg-panel2",
      )}
    >
      <button type="button" onClick={onSelect} className="flex-1 min-w-0 h-full text-left font-mono truncate cursor-pointer -outline-offset-2">
        {change.path}
      </button>
      <span className="relative shrink-0 pl-1.5 h-full flex items-center">
        <span className="text-faint pointer-fine:group-hover/change:invisible group-has-[[data-change-action]:focus-visible]/change:invisible">{CHANGE_WORDS[change.status] ?? change.status}</span>
        {/* In the place of that word while the row is pointed at or one of them has the focus. */}
        <span className="pointer-coarse:hidden absolute right-0 inset-y-0 flex items-center">
          {onDiscard && (
            <button type="button" data-change-action onClick={onDiscard} title="변경 되돌리기" className={cn(CHANGE_ACTION, "hover:text-danger hover:bg-danger/10")}>
              <RotateCcw size={12} />
            </button>
          )}
          <button type="button" data-change-action onClick={onToggle} title={change.staged ? "스테이징 해제" : "스테이징"} className={cn(CHANGE_ACTION, "hover:text-accent hover:bg-panel3")}>
            {change.staged ? <Minus size={13} /> : <Plus size={13} />}
          </button>
        </span>
      </span>
      {/* Right-click and long-press open the same menu; a touch screen, which cannot point at the row, has it behind a button. */}
      <span className="pointer-fine:hidden -mr-2">
        <ActionMenu
          items={menu}
          header={change.path}
          trigger={
            <button type="button" aria-label={`${change.path} 메뉴`} className="h-[44px] w-[44px] inline-flex items-center justify-center rounded text-dim hover:text-text data-[state=open]:text-text cursor-pointer -outline-offset-2">
              <MoreHorizontal size={15} />
            </button>
          }
        />
      </span>
    </div>
    </ContextMenuArea>
  );
}
