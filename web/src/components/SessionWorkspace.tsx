import { useMemo, useRef, type ReactNode } from "react";
import { useShallow } from "zustand/react/shallow";
import { Plus } from "lucide-react";
import { Group, Panel, Separator } from "react-resizable-panels";
import { copyText } from "../lib/clipboard";
import { buildChipMenu, buildTabMenu, pendingFormCount } from "../lib/menus/session-menus";
import { conversationExportActions, conversationExportState } from "../lib/conversation-actions";
import { askCompaction, compactionMenuState } from "../lib/session-controls";
import { getPane, type PaneId } from "../lib/pane-layout";
import { getSessionForest } from "../lib/session-forest";
import { cn, sessionPlace } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { canSplitFocused, splitCandidateKey, useUI } from "../store/ui-store";
import { Button } from "../ui/primitives";
import { useIsDesktop } from "../ui/use-is-desktop";
import { ChatPane } from "./ChatPane";
import { ErrorBoundary } from "./ErrorBoundary";
import { PaneTabStrip, SubAgentStrip, type TabEntry } from "./PaneTabs";
import { UNTITLED } from "./SessionRow";
import type { MenuSource } from "../ui/action-menu";
import { PANE_TERMS } from "../lib/pane-terms";

export function SessionWorkspace() {
  const isDesktop = useIsDesktop();
  const layout = useUI((s) => s.layout);
  const openDraftSession = useUI((s) => s.openDraftSession);
  const hasTabs = useAppStore((s) => [...layout.left.tabs, ...(layout.right?.tabs ?? [])].some((k) => s.sessionsByKey[k]));
  if (!hasTabs) {
    return (
      <div className="h-full flex flex-col items-center justify-center gap-3 text-dim p-6">
        <p className="text-[13.5px]">열려 있는 세션이 없습니다.</p>
        <Button variant="primary" onClick={() => openDraftSession()}>
          <Plus size={14} /> 새 세션
        </Button>
      </div>
    );
  }

  if (isDesktop && layout.right) {
    return (
      <Group orientation="horizontal" className="h-full">
        <Panel id="session-left" defaultSize="50%" minSize="28%" className="min-w-0 h-full">
          <SessionPane pane="left" mobile={false} />
        </Panel>
        <Separator className="w-1 bg-border hover:bg-accent/60 transition-colors cursor-col-resize" />
        <Panel id="session-right" defaultSize="50%" minSize="28%" className="min-w-0 h-full">
          <SessionPane pane="right" mobile={false} />
        </Panel>
      </Group>
    );
  }
  // Mobile has no split: it shows the focused pane, and its strip lists the
  // tabs of both panes.
  return <SessionPane pane={layout.right ? layout.focused : "left"} mobile={!isDesktop} />;
}

function SessionPane({ pane, mobile }: { pane: PaneId; mobile: boolean }) {
  const layout = useUI((s) => s.layout);
  const listed = useAppStore((s) => s.listed);
  const projects = useAppStore((s) => s.projects);
  const providers = useAppStore((s) => s.providers);
  // Keyboard focus handed across the remount of the sub-agent chips.
  const chipFocusIntent = useRef<string | null>(null);
  const activateTab = useUI((s) => s.activateTab);
  const closeTab = useUI((s) => s.closeTab);
  const closeOtherTabs = useUI((s) => s.closeOtherTabs);
  const moveTabToOtherPane = useUI((s) => s.moveTabToOtherPane);
  const splitPane = useUI((s) => s.splitPane);
  const closePane = useUI((s) => s.closePane);
  const setFocusedPane = useUI((s) => s.setFocusedPane);
  const selectSubAgent = useUI((s) => s.selectSubAgent);
  const startRename = useUI((s) => s.startRename);
  const closeTabsToRight = useUI((s) => s.closeTabsToRight);
  const closeAllTabs = useUI((s) => s.closeAllTabs);
  const pinnedSessions = useUI((s) => s.pinnedSessions);
  const togglePinSession = useUI((s) => s.togglePinSession);
  const revealInSidebar = useUI((s) => s.revealInSidebar);

  const forest = useMemo(() => getSessionForest(listed), [listed]);
  const projectNames = useMemo(() => new Map(projects.map((p) => [p.id, p.name])), [projects]);
  // Mobile never shows two panes, so it has no focus frame either.
  const split = Boolean(layout.right) && !mobile;
  const focused = !split || layout.focused === pane;
  const state = getPane(layout, pane) ?? layout.left;

  const tabs = useMemo(() => {
    const panes: PaneId[] = mobile && layout.right ? ["left", "right"] : [pane];
    return panes.flatMap((p) => (getPane(layout, p)?.tabs ?? []).map((key) => ({ key, pane: p })));
  }, [layout, pane, mobile]);
  // Only the sessions this pane shows: others may work without drawing it again.
  const tabSessions = useAppStore(useShallow((s) => tabs.map((t) => s.sessionsByKey[t.key])));
  const entries = useMemo(
    () => tabs.flatMap((tab, i): TabEntry[] => (tabSessions[i] ? [{ ...tab, session: tabSessions[i] }] : [])),
    [tabs, tabSessions],
  );
  const viewKey = layout.views[state.active] ?? "";
  const childKey = viewKey && forest.rootOf(viewKey) === state.active && viewKey !== state.active ? viewKey : "";
  const [root, child, parent, candidate] = useAppStore(
    useShallow((s) => [
      s.sessionsByKey[state.active],
      childKey ? s.sessionsByKey[childKey] : undefined,
      childKey ? s.sessionsByKey[forest.parentOf.get(childKey) ?? ""] : undefined,
      s.sessionsByKey[splitCandidateKey(layout)],
    ]),
  );

  const providerOf = (provider: string) => providers.find((p) => p.id === provider);
  const canSplitHere = !split && canSplitFocused(layout);
  // On mobile the strip lists both panes: fold them into one pane first.
  // A tab menu may belong to a tab that is not active, and the merge keeps only
  // the active one of the pane that stays when it has to drop tabs: make the
  // tab the menu belongs to the active one first.
  const foldPanes = (from: PaneId, key: string) => {
    if (!mobile || !layout.right) return;
    activateTab(from, key);
    closePane(from === "left" ? "right" : "left");
  };
  const renameTab = (e: TabEntry) => {
    activateTab(e.pane, e.key);
    selectSubAgent(e.key, null);
    startRename(e.key);
  };
  const tabMenu = (entry: TabEntry): MenuSource => () =>
    buildTabMenu(
      {
        session: entry.session,
        provider: providerOf(entry.session.provider),
        pinned: Boolean(pinnedSessions[entry.key]),
        tabKeys: entries.map((e) => e.key),
        split,
        splitAvailable: !mobile,
        canSplitCandidate: canSplitHere,
        forms: pendingFormCount(useAppStore.getState().attention, entry.key),
        conversation: conversationExportState(entry.key),
        compaction: compactionMenuState(entry.key),
      },
      {
        close: () => closeTab(entry.key),
        closeOthers: () => {
          foldPanes(entry.pane, entry.key);
          closeOtherTabs(mobile && layout.right ? "left" : entry.pane, entry.key);
        },
        closeRight: () => {
          foldPanes(entry.pane, entry.key);
          closeTabsToRight(entry.key);
        },
        closeAll: () => closeAllTabs(mobile ? undefined : entry.pane),
        moveToOtherPane: () => moveTabToOtherPane(entry.key),
        splitBeside: splitPane,
        closePane: () => closePane(pane),
        togglePin: () => togglePinSession(entry.key),
        rename: () => renameTab(entry),
        reveal: () => revealInSidebar(entry.key),
        conversation: conversationExportActions(entry.key, entry.session.storageScope ?? ""),
        compact: () => askCompaction(entry.key),
      },
    );

  // The pane shows its active tab and nothing else: SSE, the focused key and
  // the tools all follow the active key, so a stand-in would show one
  // session while another is subscribed.
  if (!root) {
    if (!state.active) return null;
    return (
      <MissingSessionPane
        pane={pane}
        split={split}
        activeKey={state.active}
        strip={
          <PaneTabStrip
            entries={entries}
            activeKey={state.active}
            pane={pane}
            focused={focused}
            split={split}
            mobile={mobile}
            forest={forest}
            projectNames={projectNames}
            canSplit={false}
            tabMenu={tabMenu}
            onActivate={(e) => activateTab(e.pane, e.key)}
            onClose={closeTab}
            onRename={() => {}}
            onSplit={() => {}}
          />
        }
        onClose={() => closeTab(state.active)}
      />
    );
  }
  const shown = child ?? root;
  const canSplit = canSplitHere;
  const splitHint = canSplit && candidate ? `‘${candidate.title || UNTITLED}’ ${PANE_TERMS.openBeside}` : PANE_TERMS.splitBeside;
  const place = sessionPlace(root, projects, providers);
  const chipMenu = (childKey: string): MenuSource => () => {
    const target = childKey ? useAppStore.getState().sessionsByKey[childKey] : root;
    return buildChipMenu(
      { session: target ?? root, provider: providerOf((target ?? root).provider), isMain: !childKey, selected: (child?.key ?? "") === childKey, forms: pendingFormCount(useAppStore.getState().attention, (target ?? root).key), conversation: conversationExportState((target ?? root).key) },
      {
        open: () => selectSubAgent(root.key, childKey || null),
        rename: () => {
          selectSubAgent(root.key, childKey);
          startRename(childKey);
        },
        copyId: () => void copyText((target ?? root).native, "세션 ID를"),
        conversation: conversationExportActions((target ?? root).key, (target ?? root).storageScope ?? ""),
      },
    );
  };
  const chips = forest.descendants(root.key).length > 0 && (
    <SubAgentStrip
      root={root.key}
      forest={forest}
      selected={child?.key ?? ""}
      onSelect={(k) => selectSubAgent(root.key, k)}
      focusIntent={chipFocusIntent}
      place={place}
      chipMenu={chipMenu}
    />
  );

  const focusThis = () => {
    if (split && layout.focused !== pane) setFocusedPane(pane);
  };

  return (
    <div
      role="group"
      aria-label={split ? (pane === "left" ? "왼쪽 세션 패널" : "오른쪽 세션 패널") : "세션 패널"}
      data-pane={pane}
      data-focused={focused ? "true" : "false"}
      onMouseDownCapture={focusThis}
      onFocusCapture={focusThis}
      className={cn(
        "@container/pane relative flex flex-col h-full min-w-0 bg-bg",
        split && focused && "after:pointer-events-none after:absolute after:inset-0 after:ring-1 after:ring-inset after:ring-accent/70 after:z-10",
      )}
    >
      <PaneTabStrip
        entries={entries}
        activeKey={root.key}
        pane={pane}
        focused={focused}
        split={split}
        mobile={mobile}
        forest={forest}
        projectNames={projectNames}
        canSplit={canSplit}
        splitHint={splitHint}
        place={place}
        tabMenu={tabMenu}
        onActivate={(e) => activateTab(e.pane, e.key)}
        onClose={closeTab}
        onRename={renameTab}
        onSplit={splitPane}
      />
      <div className="flex-1 min-h-0">
        {/* Rebuild the transcript, its subscriptions and the composer even if
            another store reuses the same public session key. */}
        <ErrorBoundary key={JSON.stringify([shown.key, shown.storageScope])} scope={split ? (pane === "left" ? "좌측 세션" : "우측 세션") : "세션"} compact>
          <ChatPane
            session={shown}
            parent={parent}
            leading={chips || undefined}
            focused={focused}
          />
        </ErrorBoundary>
      </div>
    </div>
  );
}

/** The active tab's session is not loaded: still loading, or removed. */
function MissingSessionPane({
  pane,
  split,
  activeKey,
  strip,
  onClose,
}: {
  pane: PaneId;
  split: boolean;
  activeKey: string;
  strip: ReactNode;
  onClose: () => void;
}) {
  return (
    <div
      role="group"
      aria-label={split ? (pane === "left" ? "왼쪽 세션 패널" : "오른쪽 세션 패널") : "세션 패널"}
      data-pane={pane}
      data-missing-session={activeKey}
      className="@container/pane relative flex flex-col h-full min-w-0 bg-bg"
    >
      {strip}
      <div className="flex-1 min-h-0 flex flex-col items-center justify-center gap-3 p-6 text-center text-dim">
        <p className="text-[13px]">이 탭의 세션을 불러오는 중이거나 더 이상 없습니다.</p>
        <Button size="sm" variant="secondary" onClick={onClose}>
          탭 닫기
        </Button>
      </div>
    </div>
  );
}
