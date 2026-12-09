import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { ActionMenu, ContextMenuArea, keepsMovedFocus } from "./action-menu";

describe("menu sources", () => {
  it("a function source is not built while the menu is closed, so it reflects the moment it opens", () => {
    const items = vi.fn(() => [{ id: "a", label: "A", onSelect: () => {} }]);
    renderToStaticMarkup(
      <>
        <ContextMenuArea items={items}>
          <div>row</div>
        </ContextMenuArea>
        <ActionMenu trigger={<button type="button">…</button>} items={items} />
      </>,
    );
    expect(items).not.toHaveBeenCalled();
  });
});

describe("focus when a menu closes", () => {
  // Minimal stand-ins: an element knows whether it sits in a menu, a node what it contains.
  const el = (inMenu = false) => ({ closest: (sel: string) => (inMenu && sel.includes("menu") ? {} : null) }) as unknown as Element;
  const body = el();
  const item = el(true);
  const checkbox = el();
  const content = { contains: (n: unknown) => n === item } as unknown as Node;

  it("an entry that moved focus elsewhere keeps it", () => {
    expect(keepsMovedFocus(checkbox, body, content)).toBe(true);
  });

  it("focus on the picked entry, in another menu or on the body goes back to the trigger", () => {
    expect(keepsMovedFocus(item, body, content)).toBe(false);
    expect(keepsMovedFocus(el(true), body, null)).toBe(false);
    expect(keepsMovedFocus(body, body, content)).toBe(false);
    expect(keepsMovedFocus(null, body, content)).toBe(false);
  });
});
