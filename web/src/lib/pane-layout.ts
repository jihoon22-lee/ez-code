// Pure editor-group model for the session workspace.
//
// Each pane owns an ordered tab list and its active tab. A session key lives
// in at most one pane. The right pane exists only while split. Tab keys are
// root sessions; a pane can show one of the root's sub-agent sessions instead
// of the root itself (`views`). Every command returns a normalized layout, so
// menus and shortcuts can call them directly.

export type PaneId = "left" | "right";
export type OpenTarget = "focused" | "other" | PaneId;

export interface PaneState {
  tabs: string[];
  active: string;
}

export interface PaneLayout {
  left: PaneState;
  right: PaneState | null;
  focused: PaneId;
  /** Most recently activated tab keys, newest first (bounded). */
  mru: string[];
  /** Root tab key -> the sub-agent session shown inside that tab. */
  views: Record<string, string>;
}

export const MAX_TABS_PER_PANE = 24;
export const MRU_LIMIT = 32;

export const EMPTY_LAYOUT: PaneLayout = {
  left: { tabs: [], active: "" },
  right: null,
  focused: "left",
  mru: [],
  views: {},
};

export function otherPane(pane: PaneId): PaneId {
  return pane === "left" ? "right" : "left";
}

export function paneOf(l: PaneLayout, key: string): PaneId | null {
  if (!key) return null;
  if (l.left.tabs.includes(key)) return "left";
  if (l.right?.tabs.includes(key)) return "right";
  return null;
}

export function getPane(l: PaneLayout, pane: PaneId): PaneState | null {
  return pane === "left" ? l.left : l.right;
}

export function allTabs(l: PaneLayout): string[] {
  return [...l.left.tabs, ...(l.right?.tabs ?? [])];
}

/** The root tab active in the focused pane. */
export function focusedTab(l: PaneLayout): string {
  return getPane(l, l.focused)?.active || l.left.active;
}

/** The session shown in a pane: the selected sub-agent or the root itself. */
export function shownKey(l: PaneLayout, pane: PaneId): string {
  const p = getPane(l, pane);
  if (!p?.active) return "";
  return l.views[p.active] || p.active;
}

export function focusedView(l: PaneLayout): string {
  return shownKey(l, l.right ? l.focused : "left");
}

/** Sessions currently on screen (both panes when split). */
export function visibleKeys(l: PaneLayout): string[] {
  const out = [shownKey(l, "left")];
  if (l.right) out.push(shownKey(l, "right"));
  return out.filter(Boolean);
}

function touch(mru: string[], key: string): string[] {
  return [key, ...mru.filter((k) => k !== key)].slice(0, MRU_LIMIT);
}

function uniqueStrings(list: unknown, exclude?: Set<string>): string[] {
  if (!Array.isArray(list)) return [];
  const seen = new Set<string>();
  const out: string[] = [];
  for (const v of list) {
    if (typeof v !== "string" || !v || seen.has(v) || exclude?.has(v)) continue;
    seen.add(v);
    out.push(v);
  }
  return out;
}

function normalizePane(p: PaneState | null | undefined, exclude?: Set<string>): PaneState {
  const tabs = uniqueStrings(p?.tabs, exclude);
  const active = p && tabs.includes(p.active) ? p.active : tabs[0] ?? "";
  return { tabs, active };
}

/**
 * Enforces the invariants; every command and every load ends here. That
 * includes the per-pane tab bound, which always keeps the active tab.
 */
export function normalizeLayout(l: PaneLayout): PaneLayout {
  const mru = uniqueStrings(l.mru).slice(0, MRU_LIMIT);
  let left = boundPane(normalizePane(l.left), mru);
  let right: PaneState | null = l.right ? boundPane(normalizePane(l.right, new Set(left.tabs)), mru) : null;
  let focused: PaneId = l.focused === "right" ? "right" : "left";
  if (right && right.tabs.length === 0) {
    right = null;
    focused = "left";
  }
  if (left.tabs.length === 0 && right) {
    left = right;
    right = null;
    focused = "left";
  }
  if (!right) focused = "left";
  const open = new Set([...left.tabs, ...(right?.tabs ?? [])]);
  const views: Record<string, string> = {};
  for (const [root, child] of Object.entries(l.views ?? {})) {
    if (open.has(root) && typeof child === "string" && child && child !== root) views[root] = child;
  }
  return { left, right, focused, mru, views };
}

function withPane(l: PaneLayout, pane: PaneId, next: PaneState | null): PaneLayout {
  return pane === "left" ? { ...l, left: next ?? { tabs: [], active: "" } } : { ...l, right: next };
}

function insertAfterActive(p: PaneState, key: string): PaneState {
  const at = p.tabs.indexOf(p.active);
  const tabs = p.tabs.slice();
  tabs.splice(at < 0 ? tabs.length : at + 1, 0, key);
  return { tabs, active: key };
}

/** Drops the least recently used inactive tabs beyond the per-pane bound. */
function boundPane(p: PaneState, mru: string[]): PaneState {
  if (p.tabs.length <= MAX_TABS_PER_PANE) return p;
  const rank = (k: string) => {
    const i = mru.indexOf(k);
    return i < 0 ? Number.MAX_SAFE_INTEGER : i;
  };
  const victims = p.tabs
    .filter((k) => k !== p.active)
    .sort((a, b) => rank(b) - rank(a))
    .slice(0, p.tabs.length - MAX_TABS_PER_PANE);
  return { ...p, tabs: p.tabs.filter((k) => !victims.includes(k)) };
}

function setView(views: Record<string, string>, root: string, child: string | null | undefined): Record<string, string> {
  if (child === undefined) return views;
  const next = { ...views };
  if (child && child !== root) next[root] = child;
  else delete next[root];
  return next;
}

/**
 * Opens a root tab. A key already open in a pane is focused and activated
 * there (never duplicated). Otherwise it opens after the active tab of the
 * focused pane, or of the other pane (creating the split) for "other".
 * `child` selects a sub-agent view inside the tab (null = main).
 */
export function openTab(l: PaneLayout, key: string, opts: { target?: OpenTarget; child?: string | null } = {}): PaneLayout {
  if (!key) return l;
  const views = setView(l.views, key, opts.child);
  const mru = touch(l.mru, key);
  const existing = paneOf(l, key);
  if (existing) {
    const p = getPane(l, existing)!;
    return normalizeLayout({ ...withPane(l, existing, { ...p, active: key }), focused: existing, mru, views });
  }
  const target = opts.target ?? "focused";
  let pane: PaneId;
  if (target === "focused") pane = l.right ? l.focused : "left";
  else if (target === "other") pane = otherPane(l.right ? l.focused : "left");
  else pane = target;
  if (l.left.tabs.length === 0) pane = "left";
  const current = getPane(l, pane);
  const next = boundPane(current ? insertAfterActive(current, key) : { tabs: [key], active: key }, mru);
  return normalizeLayout({ ...withPane(l, pane, next), focused: pane, mru, views });
}

export function activateTab(l: PaneLayout, pane: PaneId, key: string): PaneLayout {
  const p = getPane(l, pane);
  if (!p || !p.tabs.includes(key)) return l;
  return normalizeLayout({ ...withPane(l, pane, { ...p, active: key }), focused: pane, mru: touch(l.mru, key) });
}

export function focusPane(l: PaneLayout, pane: PaneId): PaneLayout {
  if (pane === "right" && !l.right) return l;
  if (l.focused === pane) return l;
  return { ...l, focused: pane };
}

/** The tab to show after `closing` leaves a pane: most recently used, else adjacent. */
function neighbour(p: PaneState, closing: string, mru: string[]): string {
  const rest = p.tabs.filter((k) => k !== closing);
  if (rest.length === 0) return "";
  const recent = mru.find((k) => k !== closing && rest.includes(k));
  if (recent) return recent;
  const i = p.tabs.indexOf(closing);
  return rest[Math.min(Math.max(i, 0), rest.length - 1)];
}

export function closeTab(l: PaneLayout, key: string): PaneLayout {
  const pane = paneOf(l, key);
  if (!pane) return l;
  const p = getPane(l, pane)!;
  const active = p.active === key ? neighbour(p, key, l.mru) : p.active;
  const tabs = p.tabs.filter((k) => k !== key);
  const views = { ...l.views };
  delete views[key];
  let next = withPane(l, pane, { tabs, active });
  if (tabs.length === 0 && pane === "right") next = { ...next, right: null, focused: "left" };
  return normalizeLayout({ ...next, views });
}

export function closeOtherTabs(l: PaneLayout, pane: PaneId, key: string): PaneLayout {
  const p = getPane(l, pane);
  if (!p || !p.tabs.includes(key)) return l;
  return normalizeLayout({ ...withPane(l, pane, { tabs: [key], active: key }), focused: pane, mru: touch(l.mru, key) });
}

/**
 * "오른쪽 탭 닫기": closes the tabs after `key` in its pane. The pane keeps
 * `key` (and its active tab when that one stays), so no pane ends up empty.
 */
export function closeTabsToRight(l: PaneLayout, key: string): PaneLayout {
  const pane = paneOf(l, key);
  if (!pane) return l;
  const p = getPane(l, pane)!;
  const at = p.tabs.indexOf(key);
  const dropped = p.tabs.slice(at + 1);
  if (dropped.length === 0) return l;
  const tabs = p.tabs.slice(0, at + 1);
  const views = { ...l.views };
  for (const k of dropped) delete views[k];
  return normalizeLayout({
    ...withPane(l, pane, { tabs, active: dropped.includes(p.active) ? key : p.active }),
    focused: pane,
    mru: dropped.includes(p.active) ? touch(l.mru, key) : l.mru,
    views,
  });
}

/**
 * "모두 닫기": closes every tab of a pane, or of both panes when no pane is
 * given. An emptied right pane disappears; an emptied left pane gives way to
 * the right one.
 */
export function closeAllTabs(l: PaneLayout, pane?: PaneId): PaneLayout {
  if (!pane || !l.right) return EMPTY_LAYOUT;
  const gone = new Set(getPane(l, pane)?.tabs ?? []);
  const views = Object.fromEntries(Object.entries(l.views).filter(([root]) => !gone.has(root)));
  return normalizeLayout({
    ...withPane(l, pane, pane === "right" ? null : { tabs: [], active: "" }),
    focused: otherPane(pane),
    mru: l.mru.filter((k) => !gone.has(k)),
    views,
  });
}

/** Moves a tab to the other pane, creating the split when needed. */
export function moveTabToOtherPane(l: PaneLayout, key: string): PaneLayout {
  const from = paneOf(l, key);
  if (!from) return l;
  const source = getPane(l, from)!;
  if (!l.right && source.tabs.length < 2) return l;
  const to = otherPane(from);
  const remaining = source.tabs.filter((k) => k !== key);
  const sourceNext: PaneState = {
    tabs: remaining,
    active: source.active === key ? neighbour(source, key, l.mru) : source.active,
  };
  const target = getPane(l, to);
  const targetNext = target ? insertAfterActive(target, key) : { tabs: [key], active: key };
  let next = withPane(withPane(l, from, sourceNext), to, targetNext);
  next = { ...next, focused: to, mru: touch(l.mru, key) };
  if (remaining.length === 0) {
    // The source pane closes; whatever is left becomes the single left pane.
    next = { ...next, left: targetNext, right: null, focused: "left" };
  }
  return normalizeLayout(next);
}

/**
 * The session to place in a new right pane when the pane being split holds a
 * single tab: the most recently used open-able key, else the first ordered
 * candidate. Returns "" when there is nothing sensible to show.
 */
export function pickSplitCandidate(l: PaneLayout, ordered: string[], exists: (key: string) => boolean): string {
  const open = new Set(allTabs(l));
  return (
    l.mru.find((k) => !open.has(k) && exists(k)) ??
    ordered.find((k) => !open.has(k) && exists(k)) ??
    ""
  );
}

export function canSplit(l: PaneLayout, candidate: string): boolean {
  if (l.right) return false;
  return l.left.tabs.length >= 2 || Boolean(candidate && !paneOf(l, candidate));
}

/**
 * "옆으로 분할": with two or more tabs, the active tab moves into a new right
 * pane. With a single tab, `candidate` opens there instead. Never creates an
 * empty pane.
 */
export function splitPane(l: PaneLayout, candidate: string): PaneLayout {
  if (l.right) return focusPane(l, otherPane(l.focused));
  if (l.left.tabs.length >= 2) return moveTabToOtherPane(l, l.left.active);
  if (candidate && !paneOf(l, candidate) && l.left.tabs.length === 1) {
    return normalizeLayout({
      ...l,
      right: { tabs: [candidate], active: candidate },
      focused: "right",
      mru: touch(l.mru, candidate),
    });
  }
  return l;
}

/** "패널 닫기": merges the pane's tabs into the other pane and ends the split. */
export function closePane(l: PaneLayout, pane: PaneId): PaneLayout {
  if (!l.right) return l;
  const keep = getPane(l, otherPane(pane))!;
  return normalizeLayout({
    ...l,
    left: { tabs: [...l.left.tabs, ...l.right.tabs], active: keep.active },
    right: null,
    focused: "left",
  });
}

/** ⌘\: splits, or ends the split keeping the focused pane's tab visible. */
export function toggleSplit(l: PaneLayout, candidate: string): PaneLayout {
  if (!l.right) return splitPane(l, candidate);
  const focused = getPane(l, l.focused)!;
  const merged = closePane(l, otherPane(l.focused));
  return normalizeLayout({ ...merged, left: { ...merged.left, active: focused.active } });
}

export function selectView(l: PaneLayout, root: string, child: string | null): PaneLayout {
  if (!paneOf(l, root)) return l;
  return { ...l, views: setView(l.views, root, child) };
}

/**
 * Re-keys tabs after the session tree changed: a tab whose key is now a
 * sub-agent folds into its root's tab (showing that child), keeping a key in
 * at most one pane.
 */
export function rehomeTabs(l: PaneLayout, rootOf: (key: string) => string): PaneLayout {
  let next = l;
  for (const key of allTabs(l)) {
    const root = rootOf(key);
    if (!root || root === key) continue;
    const pane = paneOf(next, key);
    if (!pane) continue;
    const p = getPane(next, pane)!;
    const wasActive = p.active === key;
    if (paneOf(next, root)) {
      next = closeTab(next, key);
      if (wasActive) next = { ...next, views: setView(next.views, root, key) };
      continue;
    }
    const tabs = p.tabs.map((k) => (k === key ? root : k));
    const views = { ...next.views };
    delete views[key];
    next = normalizeLayout({
      ...withPane(next, pane, { tabs, active: wasActive ? root : p.active }),
      views: wasActive ? setView(views, root, key) : views,
      mru: next.mru.map((k) => (k === key ? root : k)),
    });
  }
  return next;
}

/** Removes keys of sessions that no longer exist (tabs, views, MRU). */
export function pruneLayout(l: PaneLayout, exists: (key: string) => boolean): PaneLayout {
  const views: Record<string, string> = {};
  for (const [root, child] of Object.entries(l.views)) {
    if (exists(root) && exists(child)) views[root] = child;
  }
  const keep = (p: PaneState): PaneState => {
    const tabs = p.tabs.filter(exists);
    return { tabs, active: tabs.includes(p.active) ? p.active : neighbour(p, p.active, l.mru.filter(exists)) };
  };
  const left = keep(l.left);
  const right = l.right ? keep(l.right) : null;
  return normalizeLayout({ ...l, left, right, views, mru: l.mru.filter(exists) });
}

/**
 * Keeps only sub-agent views whose child still belongs to the root's tree, so
 * the stream, the focused key and the pane always show the same session.
 */
export function retainViews(l: PaneLayout, belongsTo: (child: string, root: string) => boolean): PaneLayout {
  let changed = false;
  const views: Record<string, string> = {};
  for (const [root, child] of Object.entries(l.views)) {
    if (belongsTo(child, root)) views[root] = child;
    else changed = true;
  }
  return changed ? { ...l, views } : l;
}

/** Parses an untrusted persisted layout. */
export function sanitizeLayout(raw: unknown): PaneLayout {
  if (!raw || typeof raw !== "object") return EMPTY_LAYOUT;
  const r = raw as Partial<Record<keyof PaneLayout, unknown>>;
  const pane = (v: unknown): PaneState | null => {
    if (!v || typeof v !== "object") return null;
    const p = v as { tabs?: unknown; active?: unknown };
    // normalizeLayout applies the bound and keeps the active tab; this only
    // caps what an untrusted value can make it sort (also keeping the active).
    const active = typeof p.active === "string" ? p.active : "";
    let tabs = uniqueStrings(p.tabs);
    const cap = MAX_TABS_PER_PANE * 8;
    if (tabs.length > cap) tabs = [...tabs.filter((k) => k !== active).slice(0, cap - 1), ...(tabs.includes(active) ? [active] : [])];
    return { tabs, active };
  };
  const views: Record<string, string> = {};
  if (r.views && typeof r.views === "object" && !Array.isArray(r.views)) {
    for (const [k, v] of Object.entries(r.views as Record<string, unknown>)) {
      if (typeof v === "string") views[k] = v;
    }
  }
  return normalizeLayout({
    left: pane(r.left) ?? { tabs: [], active: "" },
    right: pane(r.right),
    focused: r.focused === "right" ? "right" : "left",
    mru: uniqueStrings(r.mru),
    views,
  });
}

/** Converts the v4 shared-tab-bar state (`ez-code-ui-v4`) to a pane layout. */
export function layoutFromV4(state: Record<string, unknown>): PaneLayout {
  const str = (v: unknown) => (typeof v === "string" ? v : "");
  const tabs = uniqueStrings(state.openTabs);
  const leftActive = str(state.activeSessionLeft);
  const rightActive = str(state.activeSessionRight);
  if (leftActive && !tabs.includes(leftActive)) tabs.push(leftActive);
  const split = state.splitMode === true && Boolean(rightActive) && rightActive !== leftActive;
  if (split && !tabs.includes(rightActive)) tabs.push(rightActive);
  const leftTabs = split ? tabs.filter((k) => k !== rightActive) : tabs;
  const mru = uniqueStrings([state.focusedPane === "right" && split ? rightActive : leftActive, split ? (state.focusedPane === "right" ? leftActive : rightActive) : ""]);
  return normalizeLayout({
    // Bound without ever dropping the active tab.
    left: boundPane({ tabs: leftTabs, active: leftActive || leftTabs[leftTabs.length - 1] || "" }, uniqueStrings([leftActive])),
    right: split ? { tabs: [rightActive], active: rightActive } : null,
    focused: split && state.focusedPane === "right" ? "right" : "left",
    mru,
    views: {},
  });
}

/** ⌘/Ctrl-click or middle-click opens in the other pane. */
export function targetFromPointer(e: { ctrlKey?: boolean; metaKey?: boolean; button?: number }): OpenTarget | undefined {
  return e.ctrlKey || e.metaKey || e.button === 1 ? "other" : undefined;
}
