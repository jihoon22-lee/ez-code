// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from "vitest";
import { showReloadOffer } from "./preload-error";

afterEach(() => document.getElementById("ez-code-reload-offer")?.remove());

const bar = () => document.getElementById("ez-code-reload-offer");
const button = (name: string) => [...(bar()?.querySelectorAll("button") ?? [])].find((b) => b.textContent === name);

describe("showReloadOffer", () => {
  it("offers 새로고침 once, however often a chunk fails", () => {
    const reload = vi.fn();
    showReloadOffer(document, reload);
    showReloadOffer(document, reload);
    expect(document.querySelectorAll("#ez-code-reload-offer")).toHaveLength(1);
    expect(bar()!.getAttribute("role")).toBe("alert");
    button("새로고침")!.click();
    expect(reload).toHaveBeenCalledOnce();
  });

  // The bar covers the header; closing it gives the header back.
  it("closes with 닫기 without reloading", () => {
    const reload = vi.fn();
    showReloadOffer(document, reload);
    button("닫기")!.click();
    expect(bar()).toBeNull();
    expect(reload).not.toHaveBeenCalled();
  });
});
