import { useEffect, useMemo, useState } from "react";
import { AlertTriangle, ArrowLeft, Bot, Check, Columns3, RefreshCw } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { cn } from "../../lib/utils";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { Badge, Button } from "../../ui/primitives";
import {
  assembleConflictResolution,
  hasConflictMarkers,
  parseConflictBlocks,
  type ConflictBlock,
  type ConflictChoice,
} from "./git-diff";

interface ConflictFileData {
  path: string;
  base: string;
  hasBase: boolean;
  ours: string;
  hasOurs: boolean;
  theirs: string;
  hasTheirs: boolean;
  working: string;
  etag: string;
  binary: boolean;
  truncated: boolean;
  missing?: boolean;
}

interface Resolution {
  etag: string;
  blocks: ConflictBlock[];
  manual: boolean;
  // Keep direct edits separate from block choices: not every edit has a
  // block representation. Undefined means to show the current assembly.
  text?: string;
}

// Only edited drafts survive closing the panel. Never persist file contents
// to browser storage, or silently apply them against a different index.
const drafts = new Map<string, Resolution>();

export function GitConflictResolver({
  workspaceId,
  conflicts,
  quoteSessionKey,
  onResolved,
  onClose,
}: {
  workspaceId: string;
  conflicts: string[];
  quoteSessionKey?: string;
  onResolved: () => Promise<void> | void;
  onClose: () => void;
}) {
  const insertQuote = useUI((s) => s.insertQuote);
  const [selectedPath, setSelectedPath] = useState(conflicts[0] ?? "");
  const activePath = conflicts.includes(selectedPath) ? selectedPath : (conflicts[0] ?? "");
  const target = JSON.stringify([workspaceId, activePath]);
  const [revision, setRevision] = useState(0);
  const [loaded, setLoaded] = useState<{ target: string; file?: ConflictFileData; error?: string }>();
  const [draft, setDraft] = useState<Resolution>();
  const [saving, setSaving] = useState(false);
  const [showThreeWay, setShowThreeWay] = useState(false);
  const [confirm, setConfirm] = useState<"discard" | "blocks">();
  const loading = !!activePath && loaded?.target !== target;
  const fileData = loaded?.target === target ? loaded.file : undefined;
  const error = loaded?.target === target ? loaded.error : undefined;
  const stale = fileData && draft && draft.etag !== fileData.etag;
  const editable = fileData?.etag && !fileData.binary && !fileData.truncated && !fileData.missing && !stale;

  function reload() {
    setLoaded(undefined);
    setRevision((v) => v + 1);
  }

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    setLoaded(undefined);
    setConfirm(undefined);
    if (workspaceId && activePath) {
      void api<ConflictFileData>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/git/conflicts/file?path=${encodeURIComponent(activePath)}`,
        { signal },
      ).then((file) => {
        if (signal.aborted) return;
        if (file.path !== activePath) throw new Error("wrong conflict path");
        const blocks = parseConflictBlocks(file.working);
        setDraft(drafts.get(target) ?? {
          etag: file.etag, blocks, manual: !blocks.some((b) => b.kind === "conflict"),
        });
        setLoaded({ target, file });
      }).catch((err) => {
        if (!signal.aborted) setLoaded({ target, error: err instanceof ApiError ? err.message : "충돌 파일을 읽지 못했습니다." });
      });
    }
    return () => controller.abort();
  }, [workspaceId, activePath, target, revision]);

  const blocks = draft?.blocks;
  const manualMode = draft?.manual ?? false;
  const conflictRegions = useMemo(() => blocks?.filter((b) => b.kind === "conflict") ?? [], [blocks]);
  const unresolvedCount = conflictRegions.filter((b) => b.choice === "unresolved").length;
  const assembled = useMemo(() => assembleConflictResolution(blocks ?? []), [blocks]);
  const rawText = draft?.text ?? assembled;
  const resolvedContent = manualMode ? rawText : assembled;
  function edit(next: Partial<Resolution>) {
    if (!draft || !editable || saving) return;
    const updated = { ...draft, ...next };
    drafts.set(target, updated);
    setDraft(updated);
  }

  function setBlockChoice(id: string, choice: ConflictChoice) {
    edit({ blocks: blocks?.map((b) => b.kind === "conflict" && b.id === id ? { ...b, choice } : b) });
  }

  function setBlockCustomText(id: string, text: string) {
    edit({ blocks: blocks?.map((b) => b.kind === "conflict" && b.id === id ? { ...b, choice: "custom", customText: text } : b) });
  }

  function chooseAll(choice: "ours" | "theirs" | "both") {
    edit({ blocks: blocks?.map((b) => b.kind === "conflict" ? { ...b, choice } : b) });
  }

  function switchManualMode(next: boolean) {
    if (!draft) return;
    const updated = { ...draft, manual: next };
    if (drafts.has(target)) drafts.set(target, updated);
    setDraft(updated);
  }

  function delegateToAgent() {
    if (!quoteSessionKey || !activePath) return;
    const listText = conflicts.length > 1 ? ` (전체 충돌 파일 ${conflicts.length}개: ${conflicts.join(", ")})` : "";
    const prompt =
      `@${activePath} 파일의 Git 병합 충돌을 해결해 주세요.${listText}\n` +
      `현재(Ours)와 상대(Theirs) 변경 의도를 모두 확인하고 충돌 마커(<<<<<<<, =======, >>>>>>>)를 깔끔하게 정리한 뒤, 변경 이유를 간단히 요약해 주세요.`;
    insertQuote(quoteSessionKey, prompt);
    toast("충돌 해결 요청을 입력창에 삽입했습니다", "info");
  }

  async function saveResolution(confirmed = false) {
    if (!fileData || fileData.path !== activePath || !editable || loading || saving) return;
    if (!confirmed && !manualMode && rawText !== assembled) {
      setConfirm("blocks");
      return;
    }
    if (hasConflictMarkers(resolvedContent)) {
      toast("해결되지 않은 충돌 마커가 남아 있습니다", "error", "모든 충돌 블록을 선택하거나 마커를 제거한 뒤 저장하세요.");
      return;
    }
    setSaving(true);
    try {
      const res = await api<{ ok: boolean; remainingConflicts: number }>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/git/conflicts/resolve`,
        {
          method: "POST",
          body: { path: fileData.path, content: resolvedContent, etag: fileData.etag, stage: true },
        },
      );
      if (drafts.get(target) === draft) drafts.delete(target);
      toast(`${fileData.path} 충돌을 해결하고 스테이징했습니다`, "success");
      await onResolved();
      if (res.remainingConflicts === 0) {
        onClose();
      } else {
        const nextPath = conflicts.find((c) => c !== fileData.path) ?? "";
        if (nextPath) setSelectedPath(nextPath);
      }
    } catch (err) {
      toast("충돌 저장 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="flex flex-col h-full min-h-0" aria-label="Git 충돌 해결기">
      <ConfirmDialog
        open={!!confirm}
        onOpenChange={(next) => { if (!next) setConfirm(undefined); }}
        title={confirm === "blocks" ? "블록 선택 결과를 저장할까요?" : "충돌 편집본을 폐기할까요?"}
        description={confirm === "blocks" ? "직접 편집한 내용은 저장되지 않습니다. 취소하면 두 편집본을 모두 유지합니다." : `${activePath}의 직접 편집 내용과 블록 선택을 지우고 현재 파일을 불러옵니다.`}
        confirmLabel={confirm === "blocks" ? "블록 결과 저장" : "폐기"}
        danger
        onConfirm={() => {
          if (confirm === "blocks") return saveResolution(true);
          drafts.delete(target);
          reload();
        }}
      />
      {/* Header */}
      <div className="px-2.5 py-2 border-b border-border bg-panel flex items-center justify-between gap-2 shrink-0">
        <div className="flex items-center gap-1.5 min-w-0">
          <Button size="xs" variant="ghost" disabled={saving} onClick={onClose}>
            <ArrowLeft size={13} /> 목록
          </Button>
          <AlertTriangle size={13} className="text-warning shrink-0" />
          <span className="text-[12.5px] font-semibold text-text truncate">충돌 해결 ({conflicts.length})</span>
        </div>
        <div className="flex items-center gap-1 shrink-0">
          {quoteSessionKey && activePath && (
            <Button
              size="xs"
              variant="secondary"
              onClick={delegateToAgent}
            >
              <Bot size={12} /> 에이전트에게 맡기기
            </Button>
          )}
          <Button size="xs" variant="ghost" title="다시 불러오기" disabled={saving || loading || !activePath} onClick={reload}>
            <RefreshCw size={12} className={loading ? "animate-spin" : ""} />
          </Button>
        </div>
      </div>

      {/* Conflicted File Tabs */}
      {conflicts.length > 0 && (
        <div className="px-2 py-1.5 border-b border-border bg-panel2/40 flex items-center gap-1 overflow-x-auto shrink-0">
          {conflicts.map((path) => (
            <button
              key={path}
              type="button"
              disabled={saving} onClick={() => setSelectedPath(path)}
              className={cn(
                "px-2 py-1 rounded text-[12px] font-mono whitespace-nowrap cursor-pointer border transition-colors",
                path === activePath
                  ? "bg-warning/15 text-text border-warning/45 font-medium"
                  : "bg-panel text-dim border-border hover:text-text",
              )}
            >
              {path}
            </button>
          ))}
        </div>
      )}

      {/* Action Toolbar */}
      {fileData && drafts.has(target) && (
        <div className="flex items-center justify-between gap-2 px-3 py-1.5 text-[12px] text-dim border-b border-border">
          <span>{stale ? "파일이 변경되어 이전 편집본을 읽기 전용으로 표시합니다." : !manualMode && draft?.text !== undefined ? "직접 편집본도 보관 중입니다." : "이 탭에 편집본을 보관합니다."}</span>
          <Button size="xs" variant="ghost" disabled={saving} onClick={() => setConfirm("discard")}>편집본 폐기</Button>
        </div>
      )}
      {editable && (
        <div className="px-2.5 py-1.5 border-b border-border bg-panel flex flex-wrap items-center justify-between gap-1.5 shrink-0">
          <div className="flex flex-wrap items-center gap-1">
            {conflictRegions.length > 0 && !manualMode && (
              <>
                <Button size="xs" variant="ghost" onClick={() => chooseAll("ours")}>모두 현재(Ours)</Button>
                <Button size="xs" variant="ghost" onClick={() => chooseAll("theirs")}>모두 상대(Theirs)</Button>
                <Button size="xs" variant="ghost" onClick={() => chooseAll("both")}>모두 둘 다</Button>
              </>
            )}
            <Button
              size="xs"
              variant={showThreeWay ? "secondary" : "ghost"}
              onClick={() => setShowThreeWay((v) => !v)}
            >
              <Columns3 size={12} /> 3-Way 원본
            </Button>
            <Button
              size="xs"
              variant={manualMode ? "secondary" : "ghost"}
              disabled={saving || !conflictRegions.length} onClick={() => switchManualMode(!manualMode)}
            >
              {manualMode ? "블록 선택 보기" : "전체 직접 편집"}
            </Button>
          </div>
          <div className="flex items-center gap-1.5">
            {!manualMode && conflictRegions.length > 0 && (
              <Badge className={unresolvedCount > 0 ? "text-warning" : "text-success"}>
                {unresolvedCount > 0 ? `미해결 ${unresolvedCount}개` : "모두 선택됨"}
              </Badge>
            )}
            <Button
              size="xs"
              variant="primary"
              disabled={saving || (!manualMode && unresolvedCount > 0)}
              onClick={() => void saveResolution()}
            >
              <Check size={12} /> {saving ? "저장 중…" : "해결 저장 및 스테이징"}
            </Button>
          </div>
        </div>
      )}

      {/* Body */}
      <div className="flex-1 min-h-0 overflow-auto p-2.5 space-y-3 bg-code-bg font-mono text-[12px]">
        {loading ? (
          <div role="status" className="p-4 text-dim font-sans">충돌 파일 불러오는 중…</div>
        ) : error ? (
          <div role="alert" className="p-4 text-danger font-sans">{error} <Button size="xs" onClick={reload}>다시 시도</Button></div>
        ) : !fileData ? (
          <div className="p-4 text-faint font-sans">해결할 충돌 파일이 없습니다.</div>
        ) : stale ? (
          <pre className="whitespace-pre-wrap break-all">{resolvedContent}</pre>
        ) : fileData.missing ? (
          <p role="alert" className="p-3 font-sans">작업 파일이 삭제되었습니다. Git에서 삭제를 반영하거나 파일을 복구한 뒤 다시 불러오세요.</p>
        ) : fileData.truncated ? (
          <p role="alert" className="p-3 font-sans">1 MiB를 넘어 전체 내용을 읽지 못했습니다. 외부 편집기에서 해결한 뒤 Git에서 스테이징하세요.</p>
        ) : fileData.binary ? (
          <div className="p-4 text-dim font-sans space-y-2">
            <div>바이너리 파일 충돌은 텍스트 해결기에서 편집할 수 없습니다.</div>
            <div className="text-[12px] text-faint">터미널에서 `git checkout --ours` 또는 `--theirs`로 선택한 뒤 스테이징하세요.</div>
          </div>
        ) : !editable ? (
          <p role="alert" className="p-3 font-sans">전체 내용을 확인하지 못해 저장할 수 없습니다. 다시 불러오세요.</p>
        ) : (
          <>
            {showThreeWay && (
              <div className="grid grid-cols-1 md:grid-cols-3 gap-2 font-mono text-[12px]">
                <div className="rounded border border-border bg-panel overflow-hidden">
                  <div className="px-2 py-1 border-b border-border text-dim font-sans font-semibold">
                    공통 기준 (Base){!fileData.hasBase && " · 없음"}
                  </div>
                  <pre className="p-2 overflow-auto max-h-48 whitespace-pre-wrap text-dim">{fileData.base || "(비어 있음)"}</pre>
                </div>
                <div className="rounded border border-accent/40 bg-panel overflow-hidden">
                  <div className="px-2 py-1 border-b border-border text-accent font-sans font-semibold">
                    현재 브랜치 (Ours){!fileData.hasOurs && " · 삭제됨"}
                  </div>
                  <pre className="p-2 overflow-auto max-h-48 whitespace-pre-wrap text-text">{fileData.ours || "(비어 있음)"}</pre>
                </div>
                <div className="rounded border border-success/40 bg-panel overflow-hidden">
                  <div className="px-2 py-1 border-b border-border text-success font-sans font-semibold">
                    들어오는 변경 (Theirs){!fileData.hasTheirs && " · 삭제됨"}
                  </div>
                  <pre className="p-2 overflow-auto max-h-48 whitespace-pre-wrap text-text">{fileData.theirs || "(비어 있음)"}</pre>
                </div>
              </div>
            )}

            {manualMode ? (
              <textarea
                aria-label={`${fileData.path} 충돌 직접 편집`}
                value={rawText}
                disabled={saving} onChange={(e) => edit({ text: e.target.value })}
                rows={18}
                className="w-full min-h-[280px] p-2.5 rounded-md border border-border bg-bg text-text font-mono text-[12px] leading-relaxed outline-none focus:border-accent"
              />
            ) : (
              blocks?.map((block) =>
                block.kind === "common" ? (
                  <pre key={block.id} className="px-2 py-1 text-dim whitespace-pre-wrap leading-relaxed">
                    {block.text}
                  </pre>
                ) : (
                  <div key={block.id} className="rounded-md border border-warning/50 bg-panel overflow-hidden">
                    <div className="px-2.5 py-1.5 bg-warning/10 border-b border-border flex flex-wrap items-center justify-between gap-1.5 font-sans">
                      <span className="text-[12px] font-semibold text-warning">
                        충돌 블록 · {block.oursLabel} ↔ {block.theirsLabel}
                      </span>
                      <div className="flex flex-wrap items-center gap-1">
                        {([
                          ["ours", "현재(Ours)"],
                          ["theirs", "상대(Theirs)"],
                          ["both", "둘 다"],
                          ["custom", "직접 편집"],
                        ] as const).map(([choice, label]) => (
                          <button
                            key={choice}
                            type="button"
                            onClick={() => setBlockChoice(block.id, choice)}
                            className={cn(
                              "px-2 py-0.5 rounded text-[12px] border cursor-pointer transition-colors",
                              block.choice === choice
                                ? "bg-accent text-accent-fg border-accent font-medium"
                                : "bg-bg text-dim border-border hover:text-text",
                            )}
                          >
                            {label}
                          </button>
                        ))}
                      </div>
                    </div>

                    {block.choice === "custom" ? (
                      <div className="p-2">
                        <textarea
                          aria-label="충돌 블록 직접 편집"
                          value={block.customText}
                          onChange={(e) => setBlockCustomText(block.id, e.target.value)}
                          rows={6}
                          className="w-full p-2 rounded border border-border bg-bg text-text font-mono text-[12px] outline-none focus:border-accent"
                        />
                      </div>
                    ) : (
                      <div className="grid grid-cols-1 sm:grid-cols-2 divide-y sm:divide-y-0 sm:divide-x divide-border">
                        <div className={cn("p-2", (block.choice === "ours" || block.choice === "both") && "bg-accent/10")}>
                          <div className="text-[12px] font-sans text-accent font-medium mb-1">
                            현재 ({block.oursLabel})
                          </div>
                          <pre className="whitespace-pre-wrap text-text">{block.ours || "(빈 블록)"}</pre>
                        </div>
                        <div className={cn("p-2", (block.choice === "theirs" || block.choice === "both") && "bg-success/10")}>
                          <div className="text-[12px] font-sans text-success font-medium mb-1">
                            상대 ({block.theirsLabel})
                          </div>
                          <pre className="whitespace-pre-wrap text-text">{block.theirs || "(빈 블록)"}</pre>
                        </div>
                      </div>
                    )}
                  </div>
                ),
              )
            )}
          </>
        )}
      </div>
    </div>
  );
}
