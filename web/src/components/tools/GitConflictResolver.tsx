import { useCallback, useEffect, useMemo, useState } from "react";
import { AlertTriangle, ArrowLeft, Bot, Check, Columns3, RefreshCw } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { cn } from "../../lib/utils";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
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
}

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
  const [fileData, setFileData] = useState<ConflictFileData | null>(null);
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [blocks, setBlocks] = useState<ConflictBlock[]>([]);
  const [rawText, setRawText] = useState("");
  const [manualMode, setManualMode] = useState(false);
  const [showThreeWay, setShowThreeWay] = useState(false);

  const activePath = conflicts.includes(selectedPath) ? selectedPath : (conflicts[0] ?? "");

  const loadFile = useCallback(async (path: string) => {
    if (!workspaceId || !path) {
      setFileData(null);
      setBlocks([]);
      setRawText("");
      return;
    }
    setLoading(true);
    try {
      const res = await api<ConflictFileData>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/git/conflicts/file?path=${encodeURIComponent(path)}`,
      );
      setFileData(res);
      const parsed = parseConflictBlocks(res.working);
      setBlocks(parsed);
      setRawText(res.working);
      // If Git marked conflict (e.g. modify/delete) without inline markers, allow direct edit immediately.
      const hasRegions = parsed.some((b) => b.kind === "conflict");
      setManualMode(!hasRegions);
    } catch (err) {
      toast("충돌 파일을 읽지 못했습니다", "error", err instanceof ApiError ? err.message : undefined);
      setFileData(null);
    } finally {
      setLoading(false);
    }
  }, [workspaceId]);

  useEffect(() => {
    if (activePath) void loadFile(activePath);
  }, [activePath, loadFile]);

  const conflictRegions = useMemo(() => blocks.filter((b) => b.kind === "conflict"), [blocks]);
  const unresolvedCount = useMemo(
    () => conflictRegions.filter((b) => b.choice === "unresolved").length,
    [conflictRegions],
  );

  const resolvedContent = useMemo(
    () => (manualMode ? rawText : assembleConflictResolution(blocks)),
    [manualMode, rawText, blocks],
  );

  function setBlockChoice(id: string, choice: ConflictChoice) {
    setBlocks((prev) =>
      prev.map((b) => (b.kind === "conflict" && b.id === id ? { ...b, choice } : b)),
    );
  }

  function setBlockCustomText(id: string, text: string) {
    setBlocks((prev) =>
      prev.map((b) => (b.kind === "conflict" && b.id === id ? { ...b, choice: "custom", customText: text } : b)),
    );
  }

  function chooseAll(choice: "ours" | "theirs" | "both") {
    setManualMode(false);
    setBlocks((prev) =>
      prev.map((b) => (b.kind === "conflict" ? { ...b, choice } : b)),
    );
  }

  function switchManualMode(next: boolean) {
    if (next) {
      setRawText(assembleConflictResolution(blocks));
    }
    setManualMode(next);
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

  async function saveResolution() {
    if (!fileData || saving) return;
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
      {/* Header */}
      <div className="px-2.5 py-2 border-b border-border bg-panel flex items-center justify-between gap-2 shrink-0">
        <div className="flex items-center gap-1.5 min-w-0">
          <Button size="xs" variant="ghost" onClick={onClose}>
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
          <Button size="xs" variant="ghost" title="다시 불러오기" disabled={loading || !activePath} onClick={() => void loadFile(activePath)}>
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
              onClick={() => setSelectedPath(path)}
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
      {fileData && !fileData.binary && (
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
              onClick={() => switchManualMode(!manualMode)}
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
        ) : !fileData ? (
          <div className="p-4 text-faint font-sans">해결할 충돌 파일이 없습니다.</div>
        ) : fileData.binary ? (
          <div className="p-4 text-dim font-sans space-y-2">
            <div>바이너리 파일 충돌은 텍스트 해결기에서 편집할 수 없습니다.</div>
            <div className="text-[12px] text-faint">터미널에서 `git checkout --ours` 또는 `--theirs`로 선택한 뒤 스테이징하세요.</div>
          </div>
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
                onChange={(e) => setRawText(e.target.value)}
                rows={18}
                className="w-full min-h-[280px] p-2.5 rounded-md border border-border bg-bg text-text font-mono text-[12px] leading-relaxed outline-none focus:border-accent"
              />
            ) : (
              blocks.map((block) =>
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
