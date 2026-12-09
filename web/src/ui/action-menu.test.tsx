import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { ActionMenu, ContextMenuArea } from "./action-menu";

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
