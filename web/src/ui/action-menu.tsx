// One menu system for the whole app.
//
// A component describes its menu once, as a list of `MenuNode`s (see
// menu-model.ts; builders for the app's targets live in lib/menus). The same
// list feeds a visible "…" button (ActionMenu) and the right-click / long-press
// / Shift+F10 menu (ContextMenuArea). Both render through `MenuBody`, so the
// two look and behave identically.
//
// Wiring a component to both:
//
//   const items = useMemo(() => () => buildThingMenu(thing, actions), [thing, actions]);
//   return (
//     <ContextMenuArea items={items} header="Thing name">
//       <div tabIndex={0} className="group data-[state=open]:bg-panel2">
//         ...row content...
//         <ActionMenu
//           items={items}
//           header="Thing name"
//           trigger={<button type="button" aria-label="Thing name 메뉴"><MoreHorizontal size={13} /></button>}
//         />
//       </div>
//     </ContextMenuArea>
//   );
//
// `items` may be a function: it then runs only while the menu is open. The
// context area adds `data-state="open"` to its child while the menu is shown,
// so the row under the menu can stay highlighted. The browser's own menu is
// kept inside text fields, the code editor, the terminal, on selected text,
// inside elements marked `data-native-menu`, and for Shift + right-click.

import * as ContextMenu from "@radix-ui/react-context-menu";
import * as DropdownMenu from "@radix-ui/react-dropdown-menu";
import { Check, ChevronRight } from "lucide-react";
import type { ElementType, MouseEvent as ReactMouseEvent, ReactNode } from "react";
import { cn } from "../lib/utils";
import { isGroupLabel, isSubmenu, normalizeMenu, resolveMenu, type MenuEntry, type MenuNode, type MenuSource } from "./menu-model";

export type { MenuEntry, MenuNode, MenuSource, MenuSubmenu } from "./menu-model";

interface MenuParts {
  Item: ElementType;
  CheckboxItem: ElementType;
  Separator: ElementType;
  Label: ElementType;
  Sub: ElementType;
  SubTrigger: ElementType;
  SubContent: ElementType;
  Portal: ElementType;
}

const dropdownParts: MenuParts = {
  Item: DropdownMenu.Item,
  CheckboxItem: DropdownMenu.CheckboxItem,
  Separator: DropdownMenu.Separator,
  Label: DropdownMenu.Label,
  Sub: DropdownMenu.Sub,
  SubTrigger: DropdownMenu.SubTrigger,
  SubContent: DropdownMenu.SubContent,
  Portal: DropdownMenu.Portal,
};

const contextParts: MenuParts = {
  Item: ContextMenu.Item,
  CheckboxItem: ContextMenu.CheckboxItem,
  Separator: ContextMenu.Separator,
  Label: ContextMenu.Label,
  Sub: ContextMenu.Sub,
  SubTrigger: ContextMenu.SubTrigger,
  SubContent: ContextMenu.SubContent,
  Portal: ContextMenu.Portal,
};

const surface =
  "ez-menu z-50 min-w-[188px] max-w-[min(320px,calc(100vw-16px))] overflow-y-auto overscroll-contain rounded-lg bg-panel border border-border2 shadow-xl p-1 text-[12.5px] text-text outline-none";

const itemBase =
  "flex items-center gap-2 px-2.5 py-1.5 pointer-coarse:py-2.5 rounded-md cursor-pointer outline-none select-none data-[disabled]:cursor-default";

function MenuBody({ parts, nodes }: { parts: MenuParts; nodes: MenuNode[] }) {
  return (
    <>
      {nodes.map((node, idx) => {
        if (node === "separator") return <parts.Separator key={`sep-${idx}`} className="my-1 h-px bg-border" />;
        if (isGroupLabel(node)) {
          return (
            <parts.Label key={`grp-${idx}`} className="px-2.5 pt-1.5 pb-1 text-[11px] font-medium text-faint">
              {node.groupLabel}
            </parts.Label>
          );
        }
        if (isSubmenu(node)) {
          return (
            <parts.Sub key={`sub-${node.label}-${idx}`}>
              <parts.SubTrigger
                disabled={node.disabled}
                title={node.disabled ? node.reason : undefined}
                data-menu-id={node.id}
                className={cn(itemBase, "text-text data-[highlighted]:bg-panel2 data-[state=open]:bg-panel2 data-[disabled]:opacity-40")}
              >
                {node.icon && <span className="shrink-0 opacity-80">{node.icon}</span>}
                <span className="flex-1 min-w-0">
                  <span className="block truncate">{node.label}</span>
                  {node.disabled && node.reason && <span className="block text-[11px] text-faint whitespace-normal">{node.reason}</span>}
                </span>
                <ChevronRight size={12} className="shrink-0 text-faint" />
              </parts.SubTrigger>
              <parts.Portal>
                <parts.SubContent sideOffset={4} alignOffset={-5} collisionPadding={8} className={cn(surface, "max-h-[min(70vh,420px)]")}>
                  <MenuBody parts={parts} nodes={node.items} />
                </parts.SubContent>
              </parts.Portal>
            </parts.Sub>
          );
        }
        return <EntryRow key={`${node.id ?? node.label}-${idx}`} parts={parts} entry={node} />;
      })}
    </>
  );
}

function EntryRow({ parts, entry }: { parts: MenuParts; entry: MenuEntry }) {
  const toggle = entry.checked !== undefined;
  const Row = toggle ? parts.CheckboxItem : parts.Item;
  const props = toggle ? { checked: entry.checked, onCheckedChange: () => entry.onSelect() } : { onSelect: entry.onSelect };
  return (
    <Row
      {...props}
      disabled={entry.disabled}
      title={entry.disabled ? entry.reason : undefined}
      aria-current={entry.current ? "true" : undefined}
      data-menu-id={entry.id}
      className={cn(
        itemBase,
        entry.danger ? "text-danger data-[highlighted]:bg-danger/15" : "text-text data-[highlighted]:bg-panel2",
        entry.disabled && "opacity-50",
      )}
    >
      {entry.icon && <span className="shrink-0 opacity-80">{entry.icon}</span>}
      <span className="flex-1 min-w-0">
        <span className="block truncate">{entry.label}</span>
        {entry.disabled && entry.reason && <span className="block text-[11px] text-faint whitespace-normal">{entry.reason}</span>}
      </span>
      {entry.shortcut && <span className="text-[11px] font-mono text-faint shrink-0">{entry.shortcut}</span>}
      {entry.checked && <Check size={13} className="shrink-0 text-accent" aria-hidden />}
    </Row>
  );
}

function Header({ parts, header }: { parts: MenuParts; header: ReactNode }) {
  return (
    <>
      <parts.Label className="px-2.5 pt-1 pb-1.5 text-[11px] text-dim max-w-[280px] break-words">{header}</parts.Label>
      <parts.Separator className="my-1 h-px bg-border" />
    </>
  );
}

/** The "…" menu: the trigger is the button the caller supplies. */
export function ActionMenu({
  trigger,
  items,
  align = "end",
  header,
}: {
  trigger: ReactNode;
  items: MenuSource;
  align?: "start" | "center" | "end";
  /** Read-only context shown above the entries (reachable without hover). */
  header?: ReactNode;
}) {
  return (
    <DropdownMenu.Root>
      <DropdownMenu.Trigger asChild>{trigger}</DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content
          align={align}
          sideOffset={4}
          collisionPadding={8}
          className={cn(surface, "max-h-[min(var(--radix-dropdown-menu-content-available-height),420px)]")}
        >
          {header && <Header parts={dropdownParts} header={header} />}
          <MenuBody parts={dropdownParts} nodes={normalizeMenu(resolveMenu(items))} />
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  );
}

const NATIVE_SELECTOR =
  'input, textarea, select, [contenteditable=""], [contenteditable="true"], .cm-editor, .xterm, [data-native-menu]';

/** True when the browser's own menu must stay (copy/paste, spell check, ...). */
export function keepsNativeMenu(e: ReactMouseEvent): boolean {
  // Shift + right-click is the user's way to the native menu. A keyboard
  // invocation (Shift+F10) has no pointer button and is ours.
  if (e.shiftKey && e.button === 2) return true;
  const target = e.target instanceof Element ? e.target : null;
  if (target?.closest(NATIVE_SELECTOR)) return true;
  const sel = window.getSelection();
  if (sel && !sel.isCollapsed && target && sel.toString().trim() !== "" && sel.containsNode(target, true)) return true;
  return false;
}

/**
 * Makes its single child open `items` on right-click, long-press and the
 * keyboard menu key. The child must be a DOM element that takes a ref.
 */
export function ContextMenuArea({
  items,
  header,
  children,
  disabled,
}: {
  items: MenuSource;
  header?: ReactNode;
  children: ReactNode;
  disabled?: boolean;
}) {
  return (
    <ContextMenu.Root>
      <ContextMenu.Trigger
        asChild
        disabled={disabled}
        // Stopping it here, before Radix's own handler, leaves the browser menu alone.
        onContextMenuCapture={(e: ReactMouseEvent) => {
          if (keepsNativeMenu(e)) e.stopPropagation();
        }}
      >
        {children}
      </ContextMenu.Trigger>
      <ContextMenu.Portal>
        <ContextMenu.Content
          collisionPadding={8}
          className={cn(surface, "max-h-[min(var(--radix-context-menu-content-available-height),420px)]")}
        >
          {header && <Header parts={contextParts} header={header} />}
          <MenuBody parts={contextParts} nodes={normalizeMenu(resolveMenu(items))} />
        </ContextMenu.Content>
      </ContextMenu.Portal>
    </ContextMenu.Root>
  );
}
