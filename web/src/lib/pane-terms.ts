// The one vocabulary for panes, splits and the terminal dock. Every menu entry,
// button, tooltip, aria-label, palette command and shortcut list imports its
// wording from here; pane-terms.test.ts fails when a component types one of
// these phrases (or a retired variant) by hand.

export const PANE_TERMS = {
  /** Put the tab or session into a new second pane. */
  splitBeside: "옆으로 분할",
  /** Open a session that is not open yet in the other pane. */
  openBeside: "옆 분할에서 열기",
  /** Move the tab to the other pane while split. */
  moveToOtherPane: "반대 패널로 이동",
  /** End the split; every tab stays. */
  closeSplit: "분할 해제 (탭 유지)",
  /** Switch the split view on or off. */
  toggleSplit: "분할 보기 전환",
  /** Close all tabs of this pane (while split). */
  closePaneTabs: "이 패널의 탭 모두 닫기",
  /** Close all tabs (single pane). */
  closeAllTabs: "모두 닫기",
  /** Move the terminal to the bottom dock. */
  dockBottom: "하단에 도킹",
  /** Move the terminal back to the right sidebar. */
  dockRight: "우측으로 이동",
  /** The sidebars (shown next to the pane and dock wording). */
  toggleLeftSidebar: "좌측 사이드바 접기/펼치기",
  toggleRightTools: "우측 도구 열기·닫기",
} as const;

export type PaneTerm = (typeof PANE_TERMS)[keyof typeof PANE_TERMS];

/** The dock action for the terminal's current place. */
export const dockTerm = (dockedBottom: boolean): string => (dockedBottom ? PANE_TERMS.dockRight : PANE_TERMS.dockBottom);

/** Phrases that used to name these actions; no source file may bring them back. */
export const RETIRED_PANE_TERMS = [
  "옆 분할로 이동",
  "다른 패널로 이동",
  "다른 패널에 열기",
  "현재 패널 닫기",
  "탭 합치기",
  "2분할",
  "도킹 전환",
  "하단 패널로 도킹",
  "하단 도킹",
  "우측 패널로 이동",
  "우측 사이드바로 이동",
  "우측으로\"",
] as const;
