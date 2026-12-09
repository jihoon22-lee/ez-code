import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { ArrowLeftRight, ChevronDown, Columns2, CornerDownRight, MoreHorizontal, Pencil, PanelRightClose, Workflow, X, XSquare } from "lucide-react";
import type { PaneId } from "../lib/pane-layout";
import type { SessionForest } from "../lib/session-forest";
import { isLiveRunning, pendingOf } from "../lib/session-forest";
import type { Session } from "../lib/types";
import { cn, statusMeta } from "../lib/utils";
import { ActionMenu, type MenuEntry } from "../ui/action-menu";
import { CountBadge } from "../ui/primitives";

export interface TabEntry {
  key: string;
  pane: PaneId;
  session: Session;
}

/** Status dot of a tab or chip; it pulses while the session (or a sub-agent under it) runs. */
function StatusDot({ session, subtreeRunning = 0 }: { session: Session; subtreeRunning?: number }) {
  const meta = statusMeta(session.status, session.offline);
  const running = isLiveRunning(session) || subtreeRunning > 0;
  return (
    <span
      title={subtreeRunning > 0 && !isLiveRunning(session) ? `서브에이전트 ${subtreeRunning}개 실행 중` : meta.label}
      className={cn(
        "h-1.5 w-1.5 rounded-full shrink-0",
        running ? "bg-status-running" : meta.dotClass,
        running && "ez-living-dot",
      )}
    />
  );
}

export function PaneTabStrip({
  entries,
  activeKey,
  pane,
  focused,
  split,
  mobile,
  forest,
  projectNames,
  canSplit,
  onActivate,
  onClose,
  onCloseOthers,
  onRename,
  onSplit,
  onMove,
  onClosePane,
}: {
  entries: TabEntry[];
  activeKey: string;
  pane: PaneId;
  focused: boolean;
  split: boolean;
  mobile: boolean;
  forest: SessionForest;
  projectNames: Map<string, string>;
  canSplit: boolean;
  onActivate: (entry: TabEntry) => void;
  onClose: (key: string) => void;
  onCloseOthers: (entry: TabEntry) => void;
  onRename: (entry: TabEntry) => void;
  onSplit: () => void;
  onMove: (key: string) => void;
  onClosePane: () => void;
}) {
  const scrollerRef = useRef<HTMLDivElement>(null);
  const [overflowing, setOverflowing] = useState(false);
  const multiProject = useMemo(() => new Set(entries.map((e) => e.session.project)).size > 1, [entries]);
  const active = entries.find((e) => e.key === activeKey);

  useLayoutEffect(() => {
    const el = scrollerRef.current;
    if (!el) return;
    const measure = () => setOverflowing(el.scrollWidth > el.clientWidth + 1);
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, [entries.length]);

  // Keep the active tab in view.
  useEffect(() => {
    const frame = requestAnimationFrame(() => {
      const el = scrollerRef.current?.querySelector<HTMLElement>(`[data-tab-key="${CSS.escape(activeKey)}"]`);
      el?.scrollIntoView({ block: "nearest", inline: "nearest" });
    });
    return () => cancelAnimationFrame(frame);
  }, [activeKey, entries.length, overflowing]);

  const paneLabel = pane === "left" ? "왼쪽" : "오른쪽";
  const menu: (MenuEntry | "separator")[] = active
    ? [
        { label: "이름 변경", icon: <Pencil size={13} />, onSelect: () => onRename(active) },
        ...(!mobile
          ? [
              split
                ? { label: "다른 패널로 이동", icon: <ArrowLeftRight size={13} />, onSelect: () => onMove(active.key) }
                : { label: "옆으로 분할", icon: <Columns2 size={13} />, shortcut: "⌘\\", disabled: !canSplit, onSelect: onSplit },
            ]
          : []),
        "separator",
        { label: "다른 탭 닫기", icon: <XSquare size={13} />, disabled: entries.length < 2, onSelect: () => onCloseOthers(active) },
        { label: "탭 닫기", icon: <X size={13} />, onSelect: () => onClose(active.key) },
      ]
    : [];

  return (
    <div
      className={cn(
        "h-9 flex items-stretch border-b border-border shrink-0 min-w-0 transition-colors",
        split && !focused ? "bg-bg" : "bg-panel",
      )}
    >
      <div
        ref={scrollerRef}
        role="tablist"
        aria-label={split ? `${paneLabel} 패널 세션 탭` : "세션 탭"}
        data-overflowing={overflowing ? "true" : undefined}
        className="ez-tab-scroller flex items-stretch flex-1 min-w-0 overflow-x-auto overflow-y-hidden"
      >
        {entries.map((entry) => {
          const s = entry.session;
          const isActive = entry.key === activeKey;
          const sub = forest.stats(entry.key);
          const pending = pendingOf(s) + sub.pending;
          const otherPane = mobile && entry.pane !== pane;
          return (
            <div
              key={entry.key}
              data-tab-key={entry.key}
              className={cn(
                "group/tab relative flex items-center gap-1.5 pl-3 pr-1 min-w-[96px] max-w-[220px] shrink-0 border-r border-border text-[12px] select-none transition-colors",
                isActive
                  ? cn("-mb-px border-b border-b-bg", split && !focused ? "bg-panel2/50 text-dim" : "bg-bg text-text")
                  : cn("text-dim hover:text-text hover:bg-panel2/60", split && !focused && "text-faint"),
              )}
              onAuxClick={(e) => {
                if (e.button === 1) {
                  e.preventDefault();
                  onClose(entry.key);
                }
              }}
              onMouseDown={(e) => {
                if (e.button === 1) e.preventDefault();
              }}
            >
              {isActive && (focused || !split) && <span aria-hidden className="absolute inset-x-0 top-0 h-[2px] bg-accent" />}
              <button
                type="button"
                role="tab"
                aria-selected={isActive}
                title={`${s.title || "제목 없는 세션"}${projectNames.get(s.project) ? ` · ${projectNames.get(s.project)}` : ""}${sub.count ? ` · 서브에이전트 ${sub.count}` : ""}\n두 번 클릭하여 이름 변경 · 가운데 클릭으로 닫기`}
                onClick={() => onActivate(entry)}
                onDoubleClick={() => onRename(entry)}
                className={cn("flex items-center gap-1.5 min-w-0 flex-1 h-full cursor-pointer outline-none", otherPane && "opacity-70")}
              >
                <StatusDot session={s} subtreeRunning={sub.running} />
                <span className={cn("truncate", isActive && "font-medium")}>{s.title || "제목 없는 세션"}</span>
                {multiProject && !mobile && (
                  <span className="text-[10.5px] text-faint truncate max-w-[84px] shrink-[2]">{projectNames.get(s.project)}</span>
                )}
              </button>
              <CountBadge count={pending} tone="input" title={`응답 대기 ${pending}건`} />
              <button
                type="button"
                aria-label={`${s.title || "세션"} 탭 닫기`}
                onClick={() => onClose(entry.key)}
                className={cn(
                  "h-5 w-5 inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 cursor-pointer shrink-0 focus-visible:opacity-100",
                  isActive ? "opacity-100" : "opacity-0 group-hover/tab:opacity-100",
                  mobile && "opacity-100",
                )}
              >
                <X size={11} />
              </button>
            </div>
          );
        })}
      </div>

      <div className="flex items-center gap-0.5 px-1 border-l border-border shrink-0">
        {overflowing && (
          <ActionMenu
            trigger={
              <button
                type="button"
                aria-label={`열린 탭 목록 (${entries.length})`}
                title="열린 탭 목록"
                className="h-7 px-1.5 inline-flex items-center gap-0.5 rounded-md text-dim hover:text-text hover:bg-panel2 cursor-pointer text-[11px] font-mono tabular-nums"
              >
                {entries.length}
                <ChevronDown size={12} />
              </button>
            }
            items={entries.map((e) => ({
              label: e.session.title || "제목 없는 세션",
              icon: <StatusDot session={e.session} subtreeRunning={forest.stats(e.key).running} />,
              onSelect: () => onActivate(e),
            }))}
          />
        )}
        {!mobile &&
          (split ? (
            <button
              type="button"
              aria-label={`${paneLabel} 패널 닫기`}
              title="패널 닫기 — 탭을 다른 패널로 합칩니다"
              onClick={onClosePane}
              className="h-7 w-7 inline-flex items-center justify-center rounded-md text-dim hover:text-text hover:bg-panel2 cursor-pointer"
            >
              <PanelRightClose size={14} />
            </button>
          ) : (
            <button
              type="button"
              aria-label="옆으로 분할"
              title={canSplit ? "옆으로 분할 (⌘\\)" : "옆에 열 다른 세션이 없습니다"}
              disabled={!canSplit}
              onClick={onSplit}
              className="h-7 w-7 inline-flex items-center justify-center rounded-md text-dim hover:text-text hover:bg-panel2 cursor-pointer disabled:opacity-35 disabled:cursor-not-allowed"
            >
              <Columns2 size={14} />
            </button>
          ))}
        {active && (
          <ActionMenu
            trigger={
              <button
                type="button"
                aria-label="탭 작업"
                className="h-7 w-7 inline-flex items-center justify-center rounded-md text-dim hover:text-text hover:bg-panel2 cursor-pointer"
              >
                <MoreHorizontal size={14} />
              </button>
            }
            items={menu}
          />
        )}
      </div>
    </div>
  );
}

/**
 * Paseo-style sub-agent strip: 메인 + one chip per descendant (running first,
 * then newest; deeper levels follow their parent with a depth hint).
 */
export function SubAgentStrip({
  root,
  forest,
  selected,
  onSelect,
}: {
  root: Session;
  forest: SessionForest;
  selected: string;
  onSelect: (childKey: string | null) => void;
}) {
  const items = forest.descendants(root.key);
  const scrollerRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = scrollerRef.current?.querySelector<HTMLElement>('[aria-selected="true"]');
    el?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [selected]);
  if (items.length === 0) return null;
  const running = items.filter((i) => isLiveRunning(i.session)).length;
  const chip = (isSelected: boolean) =>
    cn(
      "inline-flex items-center gap-1.5 h-6 pl-2 pr-2.5 rounded-full border text-[11.5px] shrink-0 max-w-[220px] cursor-pointer transition-colors",
      isSelected
        ? "bg-accent/14 border-accent/45 text-text font-medium"
        : "border-border text-dim hover:text-text hover:border-border2 hover:bg-panel2/60",
    );
  return (
    <div className="h-9 flex items-center gap-2 px-2.5 border-b border-border bg-panel/50 shrink-0 min-w-0">
      <span
        className="hidden sm:inline-flex items-center gap-1 text-[11px] text-faint shrink-0"
        title={running ? `서브에이전트 ${items.length}개 · ${running}개 실행 중` : `서브에이전트 ${items.length}개`}
      >
        <Workflow size={12} />
        <span className="tabular-nums">{items.length}</span>
      </span>
      <div
        ref={scrollerRef}
        role="tablist"
        aria-label="서브에이전트 세션"
        className="ez-tab-scroller flex items-center gap-1.5 flex-1 min-w-0 overflow-x-auto"
      >
        <button type="button" role="tab" aria-selected={!selected} onClick={() => onSelect(null)} className={chip(!selected)}>
          <StatusDot session={root} />
          메인
        </button>
        <span aria-hidden className="h-4 w-px bg-border shrink-0" />
        {items.map(({ session, depth }) => {
          const pending = pendingOf(session);
          return (
            <button
              key={session.key}
              type="button"
              role="tab"
              aria-selected={selected === session.key}
              data-subagent-key={session.key}
              title={`${session.title || "서브에이전트"}${depth > 1 ? ` · ${depth}단계` : ""}`}
              onClick={() => onSelect(session.key)}
              className={chip(selected === session.key)}
            >
              {depth > 1 && <CornerDownRight size={11} className="text-faint shrink-0 -mr-0.5" style={{ marginLeft: (depth - 2) * 6 }} />}
              <StatusDot session={session} />
              <span className="truncate">{session.title || "서브에이전트"}</span>
              <CountBadge count={pending} tone="input" title={`응답 대기 ${pending}건`} />
            </button>
          );
        })}
      </div>
    </div>
  );
}
