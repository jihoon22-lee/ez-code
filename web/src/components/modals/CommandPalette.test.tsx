// A static render (the web suite has no DOM): the palette's dialog is
// rendered in place instead of through a portal, and the stores are read at
// their current state instead of the initial one a server render reads.
import type { ReactNode } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, describe, expect, it, vi } from "vitest";

const shim = vi.hoisted(() => ({
  /** A store hook that reads the store's current state, also in a static render. */
  current<S>(store: { getState: () => S }) {
    return Object.assign(<T,>(selector: (s: S) => T) => selector(store.getState()), store);
  },
}));

vi.mock("../../store/app-store", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../store/app-store")>();
  return { ...actual, useAppStore: shim.current(actual.useAppStore) };
});
vi.mock("../../store/ui-store", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../store/ui-store")>();
  return { ...actual, useUI: shim.current(actual.useUI) };
});
vi.mock("@radix-ui/react-dialog", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@radix-ui/react-dialog")>();
  return { ...actual, Portal: ({ children }: { children?: ReactNode }) => <>{children}</> };
});

import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { CommandPalette } from "./CommandPalette";

afterEach(() => {
  useAppStore.setState({ features: [] });
  useUI.setState({ commandPaletteOpen: false });
});

describe("the command palette's 진단 열기", () => {
  it("is offered only when the Daemon has diagnostics-v1", () => {
    useUI.setState({ commandPaletteOpen: true });
    useAppStore.setState({ features: ["usage-ledger"] });
    const without = renderToStaticMarkup(<CommandPalette />);
    // The palette did render its quick actions.
    expect(without).toContain("사용량 보기");
    expect(without).not.toContain("진단 열기");

    useAppStore.setState({ features: ["usage-ledger", "diagnostics-v1"] });
    const withIt = renderToStaticMarkup(<CommandPalette />);
    expect(withIt).toContain("진단 열기");
    expect(withIt.indexOf("사용량 보기")).toBeLessThan(withIt.indexOf("진단 열기"));
  });
});

describe("the command palette's 예약 열기", () => {
  it("is offered only when the Daemon has schedule-v1", () => {
    useUI.setState({ commandPaletteOpen: true });
    useAppStore.setState({ features: ["usage-ledger"] });
    const without = renderToStaticMarkup(<CommandPalette />);
    expect(without).toContain("사용량 보기");
    expect(without).not.toContain("예약 열기");
    useAppStore.setState({ features: ["usage-ledger", "schedule-v1"] });
    const withIt = renderToStaticMarkup(<CommandPalette />);
    expect(withIt).toContain("예약 열기");
    expect(withIt.indexOf("사용량 보기")).toBeLessThan(withIt.indexOf("예약 열기"));
  });
});
