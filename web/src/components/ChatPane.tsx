import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import {
  ArrowDown,
  ArrowLeft,
  CheckSquare,
  ChevronUp,
  GitCompareArrows,
  MessageSquare,
  PanelRight,
  Plus,
  Square,
  Trash2,
} from "lucide-react";
import { api, ApiError } from "../lib/api";
import type {
  AttentionItem,
  GeneratedSurfaceEntry,
  LiveToolUpdate,
  Message,
  Session,
} from "../lib/types";
import { cn, isRunningStatus, statusMeta, workspaceLabel } from "../lib/utils";
import { StreamText } from "../stream-text";
import { streamBus, useAppStore } from "../store/app-store";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { Badge, Button, Input } from "../ui/primitives";
import { AttentionCard } from "./AttentionCard";
import { Composer } from "./Composer";
import { MessageTurn } from "./MessageTurn";

interface PlanState {
  revision: number;
  items: { text: string; done: boolean }[];
}

const EMPTY_SURFACES: GeneratedSurfaceEntry[] = [];
const EMPTY_ATTENTION: AttentionItem[] = [];

export function ChatPane({
  session,
  focused,
  onFocus,
}: {
  session: Session;
  focused: boolean;
  onFocus: () => void;
}) {
  const projects = useAppStore((s) => s.projects);
  const providers = useAppStore((s) => s.providers);
  const attention = useAppStore((s) => s.attention);

  const openOverview = useUI((s) => s.openOverview);
  const toggleRightSidebar = useUI((s) => s.toggleRightSidebar);
  const setMobileToolsOpen = useUI((s) => s.setMobileToolsOpen);
  const setCollaborateSessionKey = useUI((s) => s.setCollaborateSessionKey);

  const project = useMemo(() => projects.find((p) => p.id === session.project), [projects, session.project]);
  const workspace = useMemo(
    () => project?.workspaces.find((w) => w.id === session.workspace),
    [project, session.workspace],
  );
  const provider = useMemo(() => providers.find((p) => p.id === session.provider), [providers, session.provider]);

  const [messages, setMessages] = useState<Message[]>([]);
  const [olderCursor, setOlderCursor] = useState<string>("");
  const [loading, setLoading] = useState(true);
  const [loadingOlder, setLoadingOlder] = useState(false);

  // Live streaming overlays (never mutate canonical messages directly)
  const [liveText, setLiveText] = useState<{ id: string; text: string; truncated?: boolean } | null>(null);
  const [liveReasoning, setLiveReasoning] = useState<{ id: string; text: string } | null>(null);
  const [liveTools, setLiveTools] = useState<Record<string, LiveToolUpdate>>({});
  const textBufRef = useRef(new StreamText());
  const reasoningBufRef = useRef(new StreamText());

  const [surfaces, setSurfaces] = useState<GeneratedSurfaceEntry[]>([]);
  const [planOpen, setPlanOpen] = useState(false);
  const [plan, setPlan] = useState<PlanState>({ revision: 0, items: [] });
  const [newPlanText, setNewPlanText] = useState("");

  const scrollRef = useRef<HTMLDivElement>(null);
  const stickToBottomRef = useRef(true);
  const [showScrollBtn, setShowScrollBtn] = useState(false);

  const running = isRunningStatus(session.status);
  const meta = statusMeta(session.status, session.offline);
  const sessionAttention = useMemo(
    () => attention.filter((a) => a.session === session.key),
    [attention, session.key],
  );

  const fetchMessages = useCallback(
    async (opts?: { silent?: boolean }) => {
      if (!opts?.silent) setLoading(true);
      try {
        const res = await api<{ messages?: Message[]; next?: string; older?: string }>(
          `/api/sessions/${encodeURIComponent(session.key)}/messages?timeline=1`,
        );
        setMessages(res.messages ?? []);
        setOlderCursor(res.older ?? res.next ?? "");
      } catch {
        // Provider might be offline; keep existing list
      } finally {
        if (!opts?.silent) setLoading(false);
      }
    },
    [session.key],
  );

  const fetchSurfaces = useCallback(async () => {
    try {
      const res = await api<{ surfaces?: GeneratedSurfaceEntry[] }>(
        `/api/sessions/${encodeURIComponent(session.key)}/surfaces`,
      );
      setSurfaces(res.surfaces ?? []);
    } catch { /* ignore */ }
  }, [session.key]);

  const fetchPlan = useCallback(async () => {
    try {
      const res = await api<{ plan?: PlanState }>(
        `/api/sessions/${encodeURIComponent(session.key)}/insights/plan`,
      );
      if (res.plan) setPlan(res.plan);
    } catch { /* ignore */ }
  }, [session.key]);

  useEffect(() => {
    textBufRef.current = new StreamText();
    reasoningBufRef.current = new StreamText();
    setLiveText(null);
    setLiveReasoning(null);
    setLiveTools({});
    stickToBottomRef.current = true;
    void fetchMessages();
    void fetchSurfaces();
    void fetchPlan();
  }, [session.key, fetchMessages, fetchSurfaces, fetchPlan]);

  // Clear live buffers when run completes and refresh canonical messages
  useEffect(() => {
    if (!running) {
      textBufRef.current = new StreamText();
      reasoningBufRef.current = new StreamText();
      setLiveText(null);
      setLiveReasoning(null);
      setLiveTools({});
      void fetchMessages({ silent: true });
      void fetchSurfaces();
    }
  }, [running, session.status, fetchMessages, fetchSurfaces]);

  // Subscribe to per-session SSE stream bus (zero app-wide re-renders, 50ms delta batching!)
  useEffect(() => {
    let pendingText: { id: string; text: string; truncated?: boolean } | null = null;
    let pendingReason: { id: string; text: string } | null = null;
    let flushTimer: number | null = null;

    const flushStreams = () => {
      flushTimer = null;
      if (pendingText) {
        const snap = pendingText;
        pendingText = null;
        setLiveText(snap);
      }
      if (pendingReason) {
        const snap = pendingReason;
        pendingReason = null;
        setLiveReasoning(snap);
      }
    };

    const scheduleFlush = () => {
      if (flushTimer !== null) return;
      flushTimer = window.setTimeout(flushStreams, 50);
    };

    const unsubSnap = streamBus.onTextSnapshot((ev) => {
      if (ev.key !== session.key) return;
      textBufRef.current.reset({
        id: ev.id,
        role: ev.role ?? "assistant",
        text: ev.text ?? "",
        truncated: ev.truncated,
        unverified: ev.unverified,
      });
      pendingText = null;
      setLiveText({ id: ev.id, text: ev.text ?? "", truncated: ev.truncated });
    });

    const unsubText = streamBus.onTextDelta((ev) => {
      if (ev.key !== session.key) return;
      const res = textBufRef.current.append({
        id: ev.id,
        offset: ev.offset,
        delta: ev.delta,
        truncated: ev.truncated,
        unverified: ev.unverified,
      });
      if (res === "gap") {
        void fetchMessages({ silent: true });
        return;
      }
      if (res) {
        pendingText = { id: res.id, text: res.text, truncated: res.truncated };
        scheduleFlush();
      }
    });

    const unsubReason = streamBus.onReasoningDelta((ev) => {
      if (ev.key !== session.key) return;
      const res = reasoningBufRef.current.append({
        id: ev.id,
        offset: ev.offset,
        delta: ev.delta,
        truncated: ev.truncated,
      });
      if (res && res !== "gap") {
        pendingReason = { id: res.id, text: res.text };
        scheduleFlush();
      }
    });

    const unsubTool = streamBus.onToolUpdate((ev) => {
      if (ev.key !== session.key) return;
      setLiveTools((prev) => ({ ...prev, [ev.call || ev.name]: ev }));
    });

    let detailTimer: number | null = null;
    const unsubDetail = streamBus.onDetail((ev) => {
      if (ev.key !== session.key) return;
      if (detailTimer !== null) return;
      detailTimer = window.setTimeout(() => {
        detailTimer = null;
        void fetchMessages({ silent: true });
      }, 350);
    });

    const unsubSurface = streamBus.onSurface((ev) => {
      if (ev.session !== session.key) return;
      void fetchSurfaces();
      void fetchPlan();
    });

    const unsubResync = streamBus.onResync(() => {
      void fetchMessages({ silent: true });
      void fetchSurfaces();
      void fetchPlan();
    });

    return () => {
      unsubSnap();
      unsubText();
      unsubReason();
      unsubTool();
      unsubDetail();
      unsubSurface();
      unsubResync();
      if (flushTimer !== null) window.clearTimeout(flushTimer);
      if (detailTimer !== null) window.clearTimeout(detailTimer);
    };
  }, [session.key, fetchMessages, fetchSurfaces, fetchPlan]);

  // Merge live streaming deltas cleanly into display list
  const displayMessages = useMemo(() => {
    const list = [...messages];
    if (liveText || liveReasoning || Object.keys(liveTools).length > 0) {
      const targetId = liveText?.id || liveReasoning?.id || "live-streaming";
      const idx = list.findIndex((m) => m.id === targetId);
      const liveParts = [
        ...(liveReasoning ? [{ id: "live-reason", kind: "reasoning", status: "streaming", detail: liveReasoning.text }] : []),
        ...Object.values(liveTools).map((t) => ({
          id: `live-tool-${t.call || t.name}`,
          kind: "tool",
          call: t.call,
          name: t.name,
          status: t.status,
          title: t.summary,
          output: t.output,
          error: t.error,
        })),
      ];
      if (idx >= 0) {
        const existing = list[idx];
        const mergedText = liveText && liveText.text.length >= existing.text.length ? liveText.text : existing.text;
        const baseParts = existing.parts ? [...existing.parts] : [];
        const mergedParts = [...baseParts];
        if (liveReasoning) {
          const rIdx = mergedParts.findIndex((p) => p.kind === "reasoning");
          const rPart = { id: "live-reason", kind: "reasoning", status: "streaming", detail: liveReasoning.text };
          if (rIdx >= 0) {
            if ((liveReasoning.text.length) >= (mergedParts[rIdx].detail?.length ?? 0)) {
              mergedParts[rIdx] = { ...mergedParts[rIdx], detail: liveReasoning.text };
            }
          } else {
            mergedParts.unshift(rPart);
          }
        }
        for (const t of Object.values(liveTools)) {
          const tKey = t.call || t.name;
          const tIdx = mergedParts.findIndex((p) => p.kind === "tool" && (p.call === tKey || (!p.call && p.name === t.name)));
          const nextTool = {
            id: `live-tool-${tKey}`,
            kind: "tool",
            call: t.call,
            name: t.name,
            status: t.status,
            title: t.summary,
            output: t.output,
            error: t.error,
          };
          if (tIdx >= 0) {
            mergedParts[tIdx] = { ...mergedParts[tIdx], ...nextTool };
          } else {
            mergedParts.push(nextTool);
          }
        }
        list[idx] = {
          ...existing,
          text: mergedText,
          truncated: existing.truncated || liveText?.truncated,
          parts: mergedParts,
        };
      } else {
        list.push({
          id: targetId,
          role: "assistant",
          text: liveText?.text ?? "",
          truncated: liveText?.truncated,
          parts: liveParts,
        });
      }
    }
    return list;
  }, [messages, liveText, liveReasoning, liveTools]);

  // Auto-follow bottom during streaming when user hasn't scrolled up
  useEffect(() => {
    if (!stickToBottomRef.current) return;
    const el = scrollRef.current;
    if (el) {
      el.scrollTop = el.scrollHeight;
    }
  }, [displayMessages.length, liveText?.text, liveReasoning?.text]);

  function onScroll() {
    const el = scrollRef.current;
    if (!el) return;
    const dist = el.scrollHeight - el.scrollTop - el.clientHeight;
    const nearBottom = dist < 100;
    stickToBottomRef.current = nearBottom;
    setShowScrollBtn(!nearBottom);
  }

  function scrollToBottom() {
    const el = scrollRef.current;
    if (!el) return;
    stickToBottomRef.current = true;
    el.scrollTop = el.scrollHeight;
    setShowScrollBtn(false);
  }

  async function loadOlder() {
    if (!olderCursor || loadingOlder) return;
    setLoadingOlder(true);
    try {
      const res = await api<{ messages?: Message[]; next?: string; older?: string }>(
        `/api/sessions/${encodeURIComponent(session.key)}/messages?timeline=1&cursor=${encodeURIComponent(olderCursor)}`,
      );
      const older = res.messages ?? [];
      setMessages((prev) => {
        const seen = new Set(prev.map((m) => m.id));
        return [...older.filter((m) => !seen.has(m.id)), ...prev];
      });
      setOlderCursor(res.older ?? res.next ?? "");
    } finally {
      setLoadingOlder(false);
    }
  }

  async function savePlan(nextItems: { text: string; done: boolean }[]) {
    try {
      const res = await api<PlanState>(`/api/sessions/${encodeURIComponent(session.key)}/plan`, {
        method: "PUT",
        body: { revision: plan.revision, items: nextItems },
      });
      setPlan(res);
    } catch (err) {
      toast("계획 저장 실패", "error", err instanceof ApiError ? err.message : undefined);
      void fetchPlan();
    }
  }

  const knownMsgIds = useMemo(() => new Set(displayMessages.map((m) => m.id)), [displayMessages]);
  const unattachedAttention = useMemo(
    () => sessionAttention.filter((a) => !a.message || !knownMsgIds.has(a.message)),
    [sessionAttention, knownMsgIds],
  );

  // Pre-index surfaces and attention by message ID so MessageTurn React.memo gets stable references!
  const surfacesByMsg = useMemo(() => {
    const map = new Map<string, GeneratedSurfaceEntry[]>();
    for (const s of surfaces) {
      if (!s.message) continue;
      const list = map.get(s.message);
      if (list) list.push(s);
      else map.set(s.message, [s]);
    }
    return map;
  }, [surfaces]);

  const attentionByMsg = useMemo(() => {
    const map = new Map<string, AttentionItem[]>();
    for (const a of sessionAttention) {
      if (!a.message) continue;
      const list = map.get(a.message);
      if (list) list.push(a);
      else map.set(a.message, [a]);
    }
    return map;
  }, [sessionAttention]);

  const liveTargetId = liveText?.id || liveReasoning?.id || (Object.keys(liveTools).length > 0 ? "live-streaming" : "");
  const shouldVirtualize = displayMessages.length > 30;
  const rowVirtualizer = useVirtualizer({
    count: shouldVirtualize ? displayMessages.length : 0,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => 140,
    overscan: 6,
  });
  const handleSurfaceUpdated = useCallback(() => {
    void fetchSurfaces();
  }, [fetchSurfaces]);

  const pendingPlanCount = plan.items.filter((i) => !i.done).length;

  return (
    <div
      data-session-key={session.key}
      onMouseDown={onFocus}
      className={cn(
        "flex flex-col h-full min-w-0 bg-bg relative",
        focused && "ring-1 ring-inset ring-accent/25",
      )}
    >
      {/* Compact Single-Row Session Header (44px) */}
      <div className="h-11 px-3 border-b border-border bg-panel/70 flex items-center justify-between gap-2 shrink-0">
        <div className="flex items-center gap-2 min-w-0">
          <button
            type="button"
            onClick={openOverview}
            title="전체 개요로"
            aria-label="전체 개요"
            className="h-7 w-7 inline-flex items-center justify-center rounded-md text-dim hover:text-text hover:bg-panel2 cursor-pointer shrink-0 md:hidden"
          >
            <ArrowLeft size={15} />
          </button>
          <span className={cn("h-2 w-2 rounded-full shrink-0", meta.dotClass)} title={meta.label} />
          <div className="min-w-0">
            <div className="flex items-center gap-1.5 min-w-0">
              <span className="text-[13px] font-semibold text-text truncate">{session.title || "제목 없는 세션"}</span>
              <Badge className={cn("hidden sm:inline-flex text-[10.5px]", meta.badgeClass)}>{meta.label}</Badge>
            </div>
            <div className="text-[10.5px] text-faint truncate hidden sm:block">
              {project?.name}
              {workspace ? ` · ${workspaceLabel(workspace, project?.name)}` : ""}
              {provider ? ` · ${provider.name}` : ""}
            </div>
          </div>
        </div>

        <div className="flex items-center gap-1 shrink-0">
          <Button
            size="xs"
            variant={planOpen ? "secondary" : "ghost"}
            onClick={() => setPlanOpen((o) => !o)}
            title="작업 계획"
          >
            <CheckSquare size={13} />
            <span className="hidden sm:inline">계획</span>
            {pendingPlanCount > 0 && <span className="font-mono text-accent">{pendingPlanCount}</span>}
          </Button>
          <Button
            size="xs"
            variant="ghost"
            onClick={() => setCollaborateSessionKey(session.key)}
            title="다른 OpenCode와 협업 (리뷰·비교·이어가기)"
          >
            <GitCompareArrows size={13} />
            <span className="hidden sm:inline">협업</span>
          </Button>
          <Button
            size="xs"
            variant="ghost"
            className="md:hidden"
            onClick={() => setMobileToolsOpen(true)}
            title="도구 열기"
          >
            <PanelRight size={14} /> 도구
          </Button>
          <Button
            size="xs"
            variant="ghost"
            className="hidden md:inline-flex"
            onClick={toggleRightSidebar}
            title="우측 컨텍스트 사이드바 (⌘J)"
          >
            <PanelRight size={14} />
          </Button>
        </div>
      </div>

      {/* Collapsible Plan Drawer */}
      {planOpen && (
        <div className="px-4 py-2.5 bg-panel border-b border-border space-y-2 shrink-0">
          <div className="flex items-center justify-between text-[12px] font-semibold text-text">
            <span>세션 작업 계획 ({plan.items.filter((i) => i.done).length}/{plan.items.length})</span>
            <button type="button" onClick={() => setPlanOpen(false)} className="text-faint hover:text-text cursor-pointer">
              <ChevronUp size={14} />
            </button>
          </div>
          {plan.items.length > 0 && (
            <div className="space-y-1 max-h-36 overflow-y-auto">
              {plan.items.map((item, idx) => (
                <div key={idx} className="flex items-center gap-2 text-[12px]">
                  <button
                    type="button"
                    onClick={() => {
                      const next = plan.items.map((it, i) => (i === idx ? { ...it, done: !it.done } : it));
                      void savePlan(next);
                    }}
                    className="text-dim hover:text-accent cursor-pointer shrink-0"
                  >
                    {item.done ? <CheckSquare size={14} className="text-success" /> : <Square size={14} />}
                  </button>
                  <span className={cn("flex-1", item.done ? "line-through text-faint" : "text-text")}>{item.text}</span>
                  <button
                    type="button"
                    onClick={() => void savePlan(plan.items.filter((_, i) => i !== idx))}
                    className="text-faint hover:text-danger cursor-pointer"
                  >
                    <Trash2 size={12} />
                  </button>
                </div>
              ))}
            </div>
          )}
          <form
            onSubmit={(e) => {
              e.preventDefault();
              if (!newPlanText.trim()) return;
              void savePlan([...plan.items, { text: newPlanText.trim(), done: false }]);
              setNewPlanText("");
            }}
            className="flex gap-1.5"
          >
            <Input
              value={newPlanText}
              onChange={(e) => setNewPlanText(e.target.value)}
              placeholder="할 일 항목 추가…"
              className="h-7 text-[12px]"
            />
            <Button type="submit" size="xs" variant="secondary" disabled={!newPlanText.trim()}>
              <Plus size={12} /> 추가
            </Button>
          </form>
        </div>
      )}

      {/* Transcript Scroll Region */}
      <div ref={scrollRef} onScroll={onScroll} className="flex-1 overflow-y-auto px-4 py-3">
        <div className="max-w-3xl mx-auto">
          {olderCursor && (
            <div className="flex justify-center pb-3">
              <Button size="xs" variant="secondary" disabled={loadingOlder} onClick={() => void loadOlder()}>
                {loadingOlder ? "불러오는 중…" : "이전 메시지 불러오기"}
              </Button>
            </div>
          )}

          {loading ? (
            <div className="py-12 text-center text-[12.5px] text-faint">대화를 불러오는 중…</div>
          ) : displayMessages.length === 0 ? (
            <div className="py-16 flex flex-col items-center text-center gap-3 text-dim">
              <div className="h-11 w-11 rounded-xl bg-panel border border-border flex items-center justify-center text-accent">
                <MessageSquare size={20} />
              </div>
              <div className="space-y-1">
                <div className="text-[15px] font-semibold text-text">대화를 시작하세요</div>
                <p className="text-[12.5px] text-dim max-w-sm">
                  {provider?.name ?? session.provider} · <span className="font-mono">{session.model || provider?.defaultModel}</span>
                </p>
              </div>
              <div className="flex flex-wrap justify-center gap-1.5 mt-2">
                {[
                  "이 프로젝트 구조를 요약해줘",
                  "최근 Git 변경 사항을 리뷰해줘",
                  "테스트를 실행하고 실패 원인을 분석해줘",
                ].map((prompt) => (
                  <button
                    key={prompt}
                    type="button"
                    onClick={() => useUI.getState().setDraft(session.key, prompt)}
                    className="px-2.5 py-1.5 rounded-lg bg-panel border border-border hover:border-border2 text-[12px] text-dim hover:text-text cursor-pointer transition-colors"
                  >
                    {prompt}
                  </button>
                ))}
              </div>
            </div>
          ) : shouldVirtualize ? (
            <div style={{ height: `${rowVirtualizer.getTotalSize()}px`, position: "relative", width: "100%" }}>
              {rowVirtualizer.getVirtualItems().map((vRow) => {
                const msg = displayMessages[vRow.index];
                return (
                  <div
                    key={msg.id}
                    data-index={vRow.index}
                    ref={rowVirtualizer.measureElement}
                    style={{
                      position: "absolute",
                      top: 0,
                      left: 0,
                      width: "100%",
                      transform: `translateY(${vRow.start}px)`,
                    }}
                  >
                    <MessageTurn
                      message={msg}
                      assistantLabel={provider?.name ?? session.provider}
                      workspaceId={session.workspace}
                      surfaces={surfacesByMsg.get(msg.id) ?? EMPTY_SURFACES}
                      attentionItems={attentionByMsg.get(msg.id) ?? EMPTY_ATTENTION}
                      streaming={running && msg.id === liveTargetId}
                      onSurfaceUpdated={handleSurfaceUpdated}
                    />
                  </div>
                );
              })}
            </div>
          ) : (
            displayMessages.map((msg) => (
              <MessageTurn
                key={msg.id}
                message={msg}
                assistantLabel={provider?.name ?? session.provider}
                workspaceId={session.workspace}
                surfaces={surfacesByMsg.get(msg.id) ?? EMPTY_SURFACES}
                attentionItems={attentionByMsg.get(msg.id) ?? EMPTY_ATTENTION}
                streaming={running && msg.id === liveTargetId}
                onSurfaceUpdated={handleSurfaceUpdated}
              />
            ))
          )}

          {/* Unattached session-level attention requests */}
          {unattachedAttention.length > 0 && (
            <div className="my-3 space-y-2">
              {unattachedAttention.map((item) => (
                <AttentionCard key={item.id} item={item} inline />
              ))}
            </div>
          )}

          {/* Running progress indicator */}
          {running && !liveText && (
            <div className="flex items-center gap-2 py-3 pl-7 text-[12px] text-status-running">
              <span className="h-2 w-2 rounded-full bg-status-running animate-pulse" />
              <span>에이전트가 작업하고 있습니다…</span>
            </div>
          )}
        </div>
      </div>

      {/* Floating Scroll-to-Bottom Button */}
      {showScrollBtn && (
        <button
          type="button"
          onClick={scrollToBottom}
          aria-label="맨 아래로 이동"
          className="absolute right-5 bottom-28 z-20 inline-flex items-center gap-1 px-2.5 py-1.5 rounded-full bg-panel border border-border2 shadow-lg text-[11.5px] text-text hover:border-accent cursor-pointer"
        >
          <ArrowDown size={13} /> 맨 아래로
        </button>
      )}

      {/* Composer */}
      <div className="max-w-3xl w-full mx-auto">
        <Composer session={session} provider={provider} onSent={() => { stickToBottomRef.current = true; }} />
      </div>
    </div>
  );
}
