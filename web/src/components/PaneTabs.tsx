import { useEffect, useMemo, useRef, type KeyboardEvent, type MutableRefObject, type ReactNode } from "react";
import { CornerDownRight, List, MoreHorizontal, SquareSplitHorizontal, Workflow, X } from "lucide-react";
import type { PaneId } from "../lib/pane-layout";
import { asksOf, IDLE } from "../lib/progress";
import type { SessionForest } from "../lib/session-forest";
import type { ListedSession } from "../lib/session-list";
import type { Session } from "../lib/types";
import { cn } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { useProgressStore } from "../store/progress";
import { ActionMenu, ContextMenuArea, type MenuSource } from "../ui/action-menu";
import { AsksBadge, StateDot } from "./SessionProgress";
import { SessionFacts, UNTITLED } from "./SessionRow";
import { useScrollEdges } from "../lib/use-scroll-edges";
import { PANE_TERMS } from "../lib/pane-terms";
import { shortcutLabel } from "../lib/shortcuts";

export interface TabEntry {
  key: string;
  pane: PaneId;
  session: Session;
}

/** Tabs and chips are small, and so is their dot. */
const DOT_SIZE = "h-1.5 w-1.5";

function rovingKey(e: KeyboardEvent<HTMLElement>): boolean {
  const list = e.currentTarget.closest('[role="tablist"]');
  if (!list) return false;
  const tabs = Array.from(list.querySelectorAll<HTMLElement>('[role="tab"]'));
  const i = tabs.indexOf(e.currentTarget);
  const n = tabs.length;
  let next = -1;
  if (e.key === "ArrowRight") next = (i + 1) % n;
  else if (e.key === "ArrowLeft") next = (i - 1 + n) % n;
  else if (e.key === "Home") next = 0;
  else if (e.key === "End") next = n - 1;
  if (next < 0 || i < 0) return false;
  e.preventDefault();
  tabs[next].focus();
  tabs[next].click();
  return true;
}

const focusRing = "focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-accent";

/** "n개" list of every item of an overflowing strip. */
function OverflowList({
  label,
  count,
  items,
  className,
  icon = <List size={13} />,
  current,
  header,
}: {
  label: string;
  count: number;
  items: MenuSource;
  className?: string;
  icon?: ReactNode;
  /** Name of the entry on screen, announced with the button. */
  current?: string;
  header?: ReactNode;
}) {
  return (
    <ActionMenu
      header={header}
      trigger={
        <button
          type="button"
          aria-label={`${label} (${count})${current ? ` · 현재: ${current}` : ""}`}
          title={label}
          className={cn(
            "h-7 pointer-coarse:h-10 px-1.5 pointer-coarse:px-2.5 inline-flex items-center gap-1 rounded-md text-dim hover:text-text hover:bg-panel2 cursor-pointer text-[12px] font-mono tabular-nums shrink-0",
            className,
          )}
        >
          {icon}
          {count}
        </button>
      }
      items={items}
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
  splitHint,
  tabMenu,
  onActivate,
  onClose,
  onRename,
  onSplit,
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
  /** Tooltip of the split button: what opens in the new pane. */
  splitHint?: string;
  /** Items of a tab's menu: right-click, long-press, Shift+F10 and the "⋯" button. */
  tabMenu: (entry: TabEntry) => MenuSource;
  onActivate: (entry: TabEntry) => void;
  onClose: (key: string) => void;
  /** Rename of a tab, also on double-click. */
  onRename: (entry: TabEntry) => void;
  onSplit: () => void;
}) {
  const scrollerRef = useRef<HTMLDivElement>(null);
  const edges = useScrollEdges(scrollerRef, entries.length);
  const multiProject = useMemo(() => new Set(entries.map((e) => e.session.project)).size > 1, [entries]);
  const active = entries.find((e) => e.key === activeKey);

  // Keep the active tab in view.
  useEffect(() => {
    const frame = requestAnimationFrame(() => {
      const el = scrollerRef.current?.querySelector<HTMLElement>(`[data-tab-key="${CSS.escape(activeKey)}"]`);
      el?.scrollIntoView({ block: "nearest", inline: "nearest" });
    });
    return () => cancelAnimationFrame(frame);
  }, [activeKey, entries.length, edges.overflowing]);

  const closeFromKeyboard = (key: string) => {
    onClose(key);
    // The closed tab took focus with it; hand it to the tab that is now active.
    requestAnimationFrame(() => scrollerRef.current?.querySelector<HTMLElement>('[role="tab"][tabindex="0"]')?.focus());
  };

  const paneLabel = pane === "left" ? "왼쪽" : "오른쪽";
  return (
    <div
      className={cn(
        "flex items-stretch border-b border-border shrink-0 min-w-0 transition-colors",
        mobile ? "h-11" : "h-9",
        split && !focused ? "bg-bg" : "bg-panel",
      )}
    >
      <div
        ref={scrollerRef}
        data-fade-start={edges.start ? "true" : undefined}
        data-fade-end={edges.end ? "true" : undefined}
        className="ez-tab-scroller flex pointer-coarse:grid pointer-coarse:justify-start flex-1 min-w-0 overflow-x-auto overflow-y-hidden"
        style={{ gridTemplateColumns: `repeat(${Math.max(1, entries.length)}, max-content)` }}
      >
        <div
          role="tablist"
          aria-label={split ? `${paneLabel} 패널 세션 탭` : "세션 탭"}
          className="flex shrink-0 pointer-coarse:grid pointer-coarse:grid-cols-subgrid col-span-full row-start-1"
        >
          {entries.map((entry) => {
            const s = entry.session;
            const isActive = entry.key === activeKey;
            const below = forest.descendants(entry.key).length;
            const title = s.title || UNTITLED;
            const projectName = projectNames.get(s.project);
            return (
              <ContextMenuArea key={entry.key} items={tabMenu(entry)} header={title} detail={<SessionFacts sessionKey={entry.key} />}>
                <div
                  role="presentation"
                  data-tab-key={entry.key}
                  className={cn(
                    "group/tab relative data-[state=open]:bg-panel2 data-[state=open]:text-text data-[state=open]:ring-1 data-[state=open]:ring-inset data-[state=open]:ring-accent/55 flex items-center min-w-[96px] max-w-[220px] shrink-0 border-r border-border text-[12px] select-none transition-colors",
                    isActive
                      ? cn("-mb-px border-b border-b-bg", split && !focused ? "bg-panel2/40 text-faint" : "bg-bg text-text")
                      : cn("text-dim hover:text-text hover:bg-panel2/60 pointer-coarse:pr-7", split && !focused && "text-faint"),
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
                    data-open-session={entry.key}
                    aria-selected={isActive}
                    tabIndex={isActive ? 0 : -1}
                    title={`${title}${projectName ? ` · ${projectName}` : ""}${below ? ` · 서브에이전트 ${below}` : ""}\n두 번 클릭하여 이름 변경 · 가운데 클릭 또는 Delete로 닫기 · 오른쪽 클릭으로 메뉴`}
                    onClick={() => onActivate(entry)}
                    onDoubleClick={() => onRename(entry)}
                    onKeyDown={(e) => {
                      if (rovingKey(e)) return;
                      if (e.key === "Delete" || e.key === "Backspace") {
                        e.preventDefault();
                        closeFromKeyboard(entry.key);
                      }
                    }}
                    className={cn(
                      "flex items-center gap-1.5 min-w-0 flex-1 h-full pl-3 pr-1 cursor-pointer -outline-offset-2",
                      focusRing,
                    )}
                  >
                    <StateDot sessionKey={entry.key} className={DOT_SIZE} />
                    <span className={cn("truncate", isActive && "font-medium")}>{title}</span>
                    {/* The context bar under the active tab already names its project. */}
                    {multiProject && !mobile && !isActive && (
                      <span className="hidden @md/pane:inline text-[12px] text-faint truncate max-w-[84px] shrink-[2]">{projectName}</span>
                    )}
                    <AsksBadge sessionKey={entry.key} />
                  </button>
                  <button
                    type="button"
                    tabIndex={-1}
                    aria-hidden
                    title="탭 닫기"
                    onClick={() => onClose(entry.key)}
                    className={cn(
                      "mr-1 inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 cursor-pointer shrink-0",
                      mobile ? "h-9 w-9" : "h-5 w-5",
                      isActive || mobile ? "opacity-100" : "opacity-0 group-hover/tab:opacity-100",
                      // Touch: a tab that is not active has its "…" menu (탭 닫기 is in it); two buttons would squeeze its name.
                      !isActive && "pointer-coarse:hidden",
                    )}
                  >
                    <X size={mobile ? 14 : 11} />
                  </button>
                </div>
              </ContextMenuArea>
            );
          })}
        </div>
        {/* Keep non-tab controls outside the tablist. On touch devices
            the grid aligns each menu with the end of its own tab. */}
        {entries.map((entry, i) => entry.key !== activeKey && (
          <span
            key={entry.key}
            className="relative hidden pointer-coarse:inline-flex row-start-1 self-center justify-self-end"
            style={{ gridColumn: i + 1 }}
          >
            <ActionMenu
              items={tabMenu(entry)}
              header={entry.session.title || UNTITLED}
              detail={<SessionFacts sessionKey={entry.key} />}
              trigger={
                <button
                  type="button"
                  aria-label={`${entry.session.title || UNTITLED} 탭 작업`}
                  className="h-9 w-7 inline-flex items-center justify-center rounded text-faint hover:text-text cursor-pointer"
                >
                  <MoreHorizontal size={13} />
                </button>
              }
            />
          </span>
        ))}
      </div>

      <div className="flex items-center gap-0.5 px-1 border-l border-border shrink-0">
        {edges.overflowing && (
          <OverflowList
            label="열린 탭 목록"
            count={entries.length}
            items={entries.map((e) => ({
              label: e.session.title || UNTITLED,
              icon: <StateDot sessionKey={e.key} className={DOT_SIZE} />,
              shortcut: e.key === activeKey ? "보는 중" : undefined,
              current: e.key === activeKey,
              onSelect: () => onActivate(e),
            }))}
          />
        )}
        {!mobile && !split && (
          <button
            type="button"
            aria-label={PANE_TERMS.splitBeside}
            title={canSplit ? `${splitHint || PANE_TERMS.splitBeside} (${shortcutLabel("\\")})` : "옆에 열 다른 세션이 없습니다"}
            disabled={!canSplit}
            onClick={onSplit}
            className="h-7 px-1.5 inline-flex items-center gap-1 rounded-md text-dim hover:text-text hover:bg-panel2 cursor-pointer text-[12px] disabled:opacity-35 disabled:cursor-not-allowed"
          >
            <SquareSplitHorizontal size={14} />
            <span className="hidden @lg/pane:inline">{PANE_TERMS.splitBeside}</span>
          </button>
        )}
        {active && (
          <ActionMenu
            trigger={
              <button
                type="button"
                aria-label="탭 작업"
                className={cn(
                  "inline-flex items-center justify-center rounded-md text-dim hover:text-text hover:bg-panel2 cursor-pointer",
                  mobile ? "h-10 w-10" : "h-7 w-7",
                )}
              >
                <MoreHorizontal size={14} />
              </button>
            }
            items={tabMenu(active)}
            header={active.session.title || UNTITLED}
            detail={<SessionFacts sessionKey={active.key} />}
          />
        )}
      </div>
    </div>
  );
}

const chipTitle = (title: string | undefined) => title || "서브에이전트";

/** The sub-agents below a session, each followed by its own; among siblings those at work come first, then the newest. */
function useSubAgents(forest: SessionForest, root: string): { session: ListedSession; depth: number }[] {
  // One text of all that work: the chips are laid out again only when that changes.
  const working = useProgressStore((s) =>
    forest.descendants(root).filter((d) => s.places[d.session.key]?.group === "working").map((d) => d.session.key).join("\n"),
  );
  return useMemo(() => {
    const first = new Set(working.split("\n"));
    const out: { session: ListedSession; depth: number }[] = [];
    const walk = (key: string, depth: number) => {
      const children = forest.children.get(key) ?? [];
      for (const session of [...children].sort((a, b) => Number(first.has(b.key)) - Number(first.has(a.key)))) {
        out.push({ session, depth });
        walk(session.key, depth + 1);
      }
    };
    walk(root, 1);
    return out;
  }, [forest, root, working]);
}

const chipClass = (isSelected: boolean) =>
  cn(
    "data-[state=open]:border-accent/60 data-[state=open]:bg-panel2 inline-flex items-center gap-1.5 h-6 pointer-coarse:h-8 pl-2 pr-2.5 rounded-full border text-[12px] shrink-0 max-w-[200px] cursor-pointer transition-colors",
    focusRing,
    "focus-visible:outline-offset-1",
    isSelected
      ? "bg-accent/14 border-accent/45 text-text font-medium"
      : "border-border text-dim hover:text-text hover:border-border2 hover:bg-panel2/60",
  );

function SubAgentChip({
  sessionKey,
  depth,
  selected,
  menu,
  onSelect,
  onKeyDown,
}: {
  sessionKey: string;
  depth: number;
  selected: boolean;
  menu: MenuSource;
  onSelect: () => void;
  onKeyDown: (e: KeyboardEvent<HTMLElement>) => void;
}) {
  const title = chipTitle(useAppStore((s) => s.sessionsByKey[sessionKey]?.title));
  return (
    <ContextMenuArea items={menu} header={title}>
      <button
        type="button"
        role="tab"
        aria-selected={selected}
        tabIndex={selected ? 0 : -1}
        data-subagent-key={sessionKey}
        title={`${title}${depth > 1 ? ` · ${depth}단계` : ""}`}
        onClick={onSelect}
        onKeyDown={onKeyDown}
        className={chipClass(selected)}
      >
        {depth > 1 && <CornerDownRight size={11} className="text-faint shrink-0 -mr-0.5" style={{ marginLeft: (depth - 2) * 6 }} />}
        <StateDot sessionKey={sessionKey} className={DOT_SIZE} />
        <span className="truncate">{title}</span>
        <AsksBadge sessionKey={sessionKey} />
      </button>
    </ContextMenuArea>
  );
}

/**
 * Sub-agent chips: 메인 + one chip per descendant (deeper levels follow their
 * parent with a depth hint). Rendered inside the context bar, so a session
 * with sub-agents keeps a two-row header.
 */
export function SubAgentStrip({
  root,
  forest,
  selected,
  onSelect,
  focusIntent,
  place,
  chipMenu,
}: {
  root: string;
  forest: SessionForest;
  selected: string;
  onSelect: (childKey: string | null) => void;
  /**
   * Owned by the pane. Selecting a chip remounts the conversation and these
   * chips with it (they live in its context bar), so a keyboard selection
   * leaves the chosen key here for the next strip of the same pane to focus.
   * It is read once and cleared.
   */
  focusIntent?: MutableRefObject<string | null>;
  /** Where the session runs, shown above the sub-agent list. */
  place?: string;
  /** Items of a chip's menu; "" is the 메인 chip. */
  chipMenu: (childKey: string) => MenuSource;
}) {
  const items = useSubAgents(forest, root);
  const running = useProgressStore((s) => items.filter((i) => s.places[i.session.key]?.group === "working").length);
  const selectedName = useAppStore((s) => (selected ? chipTitle(s.sessionsByKey[selected]?.title) : "메인"));
  const scrollerRef = useRef<HTMLDivElement>(null);
  const edges = useScrollEdges(scrollerRef, items.length);
  useEffect(() => {
    const el = scrollerRef.current?.querySelector<HTMLElement>('[aria-selected="true"]');
    el?.scrollIntoView({ block: "nearest", inline: "nearest" });
    if (focusIntent) {
      const intent = focusIntent.current;
      focusIntent.current = null;
      if (intent !== null && intent === selected) el?.focus();
    }
  }, [selected, focusIntent]);
  const onChipKey = (e: KeyboardEvent<HTMLElement>) => {
    let target: string | undefined;
    if (rovingKey(e)) target = (document.activeElement as HTMLElement | null)?.dataset.subagentKey ?? "";
    else if (e.key === "Enter" || e.key === " ") target = e.currentTarget.dataset.subagentKey ?? "";
    // Only a selection that changes what is shown remounts the strip.
    if (focusIntent && target !== undefined && target !== selected) focusIntent.current = target;
  };
  if (items.length === 0) return null;
  const summary = `서브에이전트 ${items.length}개${running ? `, ${running}개 실행 중` : ""}`;
  const listItems: MenuSource = () => {
    const { sessionsByKey } = useAppStore.getState();
    const { summaries } = useProgressStore.getState();
    const shown = (key: string) => ({ shortcut: selected === key ? "보는 중" : undefined, current: selected === key });
    return [
      { label: "메인", icon: <StateDot sessionKey={root} className={DOT_SIZE} />, ...shown(""), onSelect: () => onSelect(null) },
      ...items.map(({ session: { key }, depth }) => {
        const asks = asksOf(summaries[key] ?? IDLE);
        return {
          label: `${depth > 1 ? "↳ " : ""}${chipTitle(sessionsByKey[key]?.title)}${asks ? ` · 응답 필요 ${asks}` : ""}`,
          icon: <StateDot sessionKey={key} className={DOT_SIZE} />,
          ...shown(key),
          onSelect: () => onSelect(key),
        };
      }),
    ];
  };
  return (
    <div className="flex items-center gap-1.5 flex-1 min-w-0">
      {/* In a narrow pane the list button carries the count. */}
      <span className="hidden @md/pane:inline-flex items-center gap-1 text-[12px] text-faint shrink-0" title={summary}>
        <Workflow size={12} aria-hidden />
        <span className="sr-only @3xl/pane:not-sr-only">서브에이전트</span>
        <span className="tabular-nums">{items.length}</span>
        {running > 0 && <span className="sr-only">, {running}개 실행 중</span>}
      </span>
      <div
        ref={scrollerRef}
        role="tablist"
        aria-label="서브에이전트 세션"
        data-fade-start={edges.start ? "true" : undefined}
        data-fade-end={edges.end ? "true" : undefined}
        className="ez-tab-scroller hidden @md/pane:flex items-center gap-1.5 flex-1 min-w-0 h-full px-1 overflow-x-auto overflow-y-hidden"
      >
        <ContextMenuArea items={chipMenu("")} header="메인 대화">
          <button
            type="button"
            role="tab"
            aria-selected={!selected}
            tabIndex={!selected ? 0 : -1}
            onClick={() => onSelect(null)}
            onKeyDown={onChipKey}
            className={chipClass(!selected)}
          >
            <StateDot sessionKey={root} className={DOT_SIZE} />
            메인
          </button>
        </ContextMenuArea>
        <span aria-hidden className="h-4 w-px bg-border shrink-0" />
        {items.map(({ session, depth }) => (
          <SubAgentChip
            key={session.key}
            sessionKey={session.key}
            depth={depth}
            selected={selected === session.key}
            menu={chipMenu(session.key)}
            onSelect={() => onSelect(session.key)}
            onKeyDown={onChipKey}
          />
        ))}
      </div>
      {/* Touch cannot right-click a chip: a visible button opens the menu of the chip being shown. */}
      <span className="hidden @md/pane:pointer-coarse:inline-flex shrink-0">
        <ActionMenu
          items={chipMenu(selected)}
          header={selectedName}
          trigger={
            <button type="button" aria-label={`${selectedName} 대화 메뉴`} className="h-8 w-8 inline-flex items-center justify-center rounded-full text-faint hover:text-text hover:bg-panel2 cursor-pointer">
              <MoreHorizontal size={13} />
            </button>
          }
        />
      </span>
      {/* A narrow pane names the shown conversation and lists the rest. */}
      <span className="@md/pane:hidden flex-1 min-w-0 truncate text-[12px] text-text" aria-hidden>
        {selectedName}
      </span>
      <OverflowList
        label="서브에이전트 목록"
        count={items.length}
        icon={<Workflow size={13} />}
        current={selectedName}
        header={place}
        className={edges.overflowing ? undefined : "@md/pane:hidden"}
        items={listItems}
      />
    </div>
  );
}
