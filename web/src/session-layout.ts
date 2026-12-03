export type SessionPane = "primary" | "secondary";
export type SessionLayout = {
  tabs: string[];
  primary: string;
  secondary: string;
  focused: SessionPane;
  split: boolean;
  sizes: [number, number];
};

export const sessionLayoutStorageKey = "ez.sessionLayout";

const standardSizes: SessionLayout["sizes"] = [50, 50];

export function paneSizes(
  first: number,
  second: number,
): SessionLayout["sizes"] {
  if (
    !Number.isFinite(first) ||
    !Number.isFinite(second) ||
    first <= 0 ||
    second <= 0 ||
    !Number.isFinite(first + second)
  ) {
    return standardSizes;
  }
  const width =
    Math.round(
      Math.max(25, Math.min(75, 100 * (first / (first + second)))) * 10,
    ) / 10;
  return [width, 100 - width];
}

export function readSessionLayout(
  saved: string | null,
  legacy = "",
): SessionLayout {
  let decoded: Partial<SessionLayout> | null = null;
  if (saved) {
    try {
      decoded = JSON.parse(saved);
    } catch {
      // A damaged saved layout can be repaired from the previous selection.
    }
  }
  const tabs = Array.isArray(decoded?.tabs)
    ? [
        ...new Set(
          decoded.tabs.filter((key) => typeof key === "string" && key !== ""),
        ),
      ]
    : legacy
      ? [legacy]
      : [];
  const primary =
    decoded?.primary === "" && decoded.split
      ? ""
      : tabs.includes(decoded?.primary ?? "")
        ? decoded!.primary!
        : (tabs[0] ?? "");
  const secondary =
    tabs.includes(decoded?.secondary ?? "") && decoded?.secondary !== primary
      ? decoded!.secondary!
      : "";
  const split = decoded?.split === true;
  return {
    tabs,
    primary,
    secondary,
    focused:
      split && decoded?.focused === "secondary" ? "secondary" : "primary",
    split,
    sizes: Array.isArray(decoded?.sizes)
      ? paneSizes(...decoded.sizes)
      : standardSizes,
  };
}

export function activeSession(layout: SessionLayout) {
  return layout.split && layout.focused === "secondary"
    ? layout.secondary || layout.primary
    : layout.primary || layout.secondary;
}

export function placeSession(
  layout: SessionLayout,
  key: string,
  target?: SessionPane,
): SessionLayout {
  if (!key) return layout;
  if (!target) {
    if (layout.primary === key) return focusSessionPane(layout, "primary");
    if (layout.split && layout.secondary === key)
      return focusSessionPane(layout, "secondary");
  }
  const pane = target ?? (layout.split ? layout.focused : "primary");
  const other = pane === "primary" ? "secondary" : "primary";
  const tabs = layout.tabs.includes(key) ? layout.tabs : [...layout.tabs, key];
  return {
    ...layout,
    tabs,
    split: layout.split || pane === "secondary",
    [pane]: key,
    [other]: layout[other] === key ? layout[pane] : layout[other],
    focused: pane,
  };
}

export function focusSessionPane(
  layout: SessionLayout,
  pane: SessionPane,
): SessionLayout {
  if ((!layout.split && pane === "secondary") || layout.focused === pane)
    return layout;
  return { ...layout, focused: pane };
}

export function toggleSessionSplit(layout: SessionLayout): SessionLayout {
  if (layout.split) {
    const primary = activeSession(layout);
    return {
      ...layout,
      primary,
      secondary:
        primary === layout.secondary ? layout.primary : layout.secondary,
      focused: "primary",
      split: false,
    };
  }
  return {
    ...layout,
    secondary:
      layout.secondary ||
      layout.tabs.find((key) => key !== layout.primary) ||
      "",
    split: true,
  };
}

function nearestTab(
  tabs: string[],
  valid: Set<string>,
  removed: string,
  excluded: string,
) {
  const offset = Math.max(0, tabs.indexOf(removed));
  return (
    [...tabs.slice(offset), ...tabs.slice(0, offset).reverse()].find(
      (key) => key !== excluded && valid.has(key),
    ) ?? ""
  );
}

export function pruneSessionLayout(
  layout: SessionLayout,
  valid: Set<string>,
): SessionLayout {
  const tabs = layout.tabs.filter((key) => valid.has(key));
  if (tabs.length === layout.tabs.length) return layout;
  let primary = valid.has(layout.primary) ? layout.primary : "";
  let secondary = valid.has(layout.secondary) ? layout.secondary : "";
  if (layout.primary && !primary) {
    if (layout.split) {
      primary = nearestTab(layout.tabs, valid, layout.primary, secondary);
    } else {
      primary = nearestTab(layout.tabs, valid, layout.primary, "");
      if (primary === secondary) secondary = "";
    }
  }
  if (layout.split && layout.secondary && !secondary) {
    secondary = nearestTab(layout.tabs, valid, layout.secondary, primary);
  }
  let focused = layout.focused;
  if (layout.primary && !primary && secondary) focused = "secondary";
  if (layout.secondary && !secondary && primary) focused = "primary";
  return {
    ...layout,
    tabs,
    primary,
    secondary,
    focused: layout.split ? focused : "primary",
  };
}

export function closeSessionTab(
  layout: SessionLayout,
  key: string,
): SessionLayout {
  return pruneSessionLayout(
    layout,
    new Set(layout.tabs.filter((tab) => tab !== key)),
  );
}
