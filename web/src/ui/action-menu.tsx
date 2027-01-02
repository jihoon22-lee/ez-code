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
// Long-press follows the same guard. On a coarse pointer (touch) there is no
// room for a submenu beside its parent: it unfolds below its own name.

import * as ContextMenu from "@radix-ui/react-context-menu";
import * as DropdownMenu from "@radix-ui/react-dropdown-menu";
import { Check, ChevronRight } from "lucide-react";
import { useEffect, useId, useRef, useState } from "react";
import type { ElementType, MouseEvent as ReactMouseEvent, PointerEvent as ReactPointerEvent, ReactNode } from "react";
import { cn } from "../lib/utils";
import { isGroupLabel, isSubmenu, normalizeMenu, resolveMenu, type MenuEntry, type MenuNode, type MenuSource, type MenuSubmenu } from "./menu-model";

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
  "ez-menu z-50 min-w-[188px] max-w-[min(320px,calc(100vw-16px))] overflow-y-auto overscroll-contain rounded-lg bg-panel border border-border2 shadow-xl p-1 text-13 text-text outline-none";

/** True on a touch-first device, where rows are larger and a submenu has no room beside its parent. */
function coarsePointer(): boolean {
  return typeof window !== "undefined" && Boolean(window.matchMedia?.("(pointer: coarse)").matches);
}

const itemBase =
  "flex items-center gap-2 px-2.5 py-1.5 pointer-coarse:min-h-[44px] rounded-md cursor-pointer outline-none select-none data-[disabled]:cursor-default";

const highlight = "data-[highlighted]:bg-panel3";

/**
 * Builds a function source here, in a component that mounts with the open
 * menu, so the entries reflect the moment it opens (a job that started since
 * the row last rendered, say) rather than the row's last render.
 */
function SourceBody({ parts, items }: { parts: MenuParts; items: MenuSource }) {
  return <MenuBody parts={parts} nodes={normalizeMenu(resolveMenu(items))} />;
}

/**
 * What stands below the name of an entry. It follows the state, in the room the
 * menu opened with: were a line to come or go, every entry below would move, and
 * a press would choose another one than the pointer was on. So what was there
 * still takes its room, unseen, behind what is there now. A reason that comes
 * later is in the entry's tooltip.
 */
function Lines({ lines }: { lines: (string | false | undefined)[] }) {
  const now = lines.filter((line): line is string => Boolean(line));
  const [opened] = useState(now);
  return opened.map((was, i) => (
    <span key={i} className="grid max-w-[320px] text-12 text-dim whitespace-normal">
      {now[i] !== was && <span aria-hidden data-held={was} className="[grid-area:1/1] invisible before:content-[attr(data-held)]" />}
      {now[i] && <span className="[grid-area:1/1]">{now[i]}</span>}
    </span>
  ));
}

function SubmenuName({ node }: { node: MenuSubmenu }) {
  return (
    <>
      {node.icon && <span className={cn("shrink-0", node.disabled ? "opacity-40" : "opacity-80")}>{node.icon}</span>}
      <span className="flex-1 min-w-0">
        <span className={cn("block truncate", node.disabled && "opacity-50")}>{node.label}</span>
        <Lines lines={[node.disabled && node.reason]} />
      </span>
    </>
  );
}

/** A submenu on a touch screen: a tap on its name shows its entries below it, and the menu stays. */
function FoldedSubmenu({ parts, node }: { parts: MenuParts; node: MenuSubmenu }) {
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (open) box.current?.scrollIntoView({ block: "nearest" });
  }, [open]);
  return (
    <div ref={box}>
      <parts.Item
        disabled={node.disabled}
        aria-expanded={open}
        data-menu-id={node.id}
        onSelect={(e: Event) => {
          e.preventDefault();
          setOpen(!open);
        }}
        className={cn(itemBase, "text-text", highlight)}
      >
        <SubmenuName node={node} />
        <ChevronRight size={12} className={cn("shrink-0 text-faint transition-transform", open && "rotate-90")} />
      </parts.Item>
      {open && (
        <div role="group" aria-label={node.label} className="pl-4">
          <MenuBody parts={parts} nodes={node.items} />
        </div>
      )}
    </div>
  );
}

function MenuBody({ parts, nodes }: { parts: MenuParts; nodes: MenuNode[] }) {
  const folded = coarsePointer();
  return (
    <>
      {nodes.map((node, idx) => {
        if (node === "separator") return <parts.Separator key={`sep-${idx}`} className="my-1 h-px bg-border" />;
        if (isGroupLabel(node)) {
          return (
            <parts.Label key={`grp-${idx}`} className="px-2.5 pt-1.5 pb-1 text-12 font-medium text-faint [overflow-wrap:anywhere]">
              {node.groupLabel}
            </parts.Label>
          );
        }
        if (isSubmenu(node)) {
          if (folded) return <FoldedSubmenu key={`sub-${node.label}-${idx}`} parts={parts} node={node} />;
          return (
            <parts.Sub key={`sub-${node.label}-${idx}`}>
              <parts.SubTrigger
                disabled={node.disabled}
                title={node.disabled ? node.reason : undefined}
                data-menu-id={node.id}
                className={cn(itemBase, "text-text", highlight, "data-[state=open]:bg-panel3")}
              >
                <SubmenuName node={node} />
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
  // Key hints mean nothing on a touch screen; a status such as "보는 중" stays.
  const hint = entry.shortcut && (entry.current || !coarsePointer()) ? entry.shortcut : undefined;
  const toggle = entry.checked !== undefined;
  // One that says in words that it is the current one needs no mark.
  const marked = entry.checked || (entry.current && !entry.shortcut);
  const Row = toggle ? parts.CheckboxItem : parts.Item;
  const props = toggle ? { checked: entry.checked, onCheckedChange: () => entry.onSelect() } : { onSelect: entry.onSelect };
  return (
    <Row
      {...props}
      disabled={entry.disabled}
      title={entry.disabled ? entry.reason : undefined}
      aria-current={entry.current ? "true" : undefined}
      data-menu-id={entry.id}
      className={cn(itemBase, entry.danger ? "text-danger data-[highlighted]:bg-danger/15" : cn("text-text", highlight))}
    >
      {/* A disabled entry dims its icon and name only: the reason stays at full strength. */}
      {entry.icon && <span className={cn("shrink-0", entry.disabled ? "opacity-40" : "opacity-80")}>{entry.icon}</span>}
      <span className="flex-1 min-w-0">
        <span className={cn("block truncate", entry.disabled && "opacity-50")}>{entry.label}</span>
        <Lines lines={[entry.detail, entry.disabled && entry.reason]} />
      </span>
      {hint && <span className={cn("text-12 font-mono text-faint shrink-0", entry.disabled && "opacity-50")}>{hint}</span>}
      {marked && <Check size={13} className="shrink-0 text-accent" aria-hidden />}
    </Row>
  );
}

function Header({ parts, header, detail, id, about }: { parts: MenuParts; header: ReactNode; detail?: ReactNode; id: string; about: string }) {
  return (
    <>
      <parts.Label
        title={typeof header === "string" ? header : undefined}
        className="px-2.5 pt-1 pb-1.5 text-12 text-dim max-w-[280px] break-words"
      >
        {/* The clamp sits on an inner box: on a padded one the next line peeks out below the second. */}
        <span id={id} className="line-clamp-2">{header}</span>
        {detail && <span id={about} className="block pt-0.5 text-faint [overflow-wrap:anywhere]">{detail}</span>}
      </parts.Label>
      <parts.Separator className="my-1 h-px bg-border" />
    </>
  );
}

/**
 * Radix returns focus to the trigger when a menu closes. An entry that moved
 * focus on purpose can finish before the menu has closed; that focus is kept
 * rather than taken back. Focus still on the page body or inside a menu goes
 * back as usual.
 */
export function keepsMovedFocus(active: Element | null, body: Element | null, content: Node | null): boolean {
  if (!active || active === body) return false;
  if (active.closest("[role='menu']")) return false;
  return !(content && content.contains(active));
}

function keepMovedFocus(e: Event) {
  const content = e.currentTarget instanceof Node ? e.currentTarget : null;
  if (keepsMovedFocus(document.activeElement, document.body, content)) e.preventDefault();
}

/**
 * For an entry that shows a field where the user stands, without a dialog. An
 * open menu keeps the focus to itself, and what an entry does is drawn while
 * it is still open: the field comes once the menu has closed.
 */
export const afterMenu = (run: () => void) => () => {
  window.requestAnimationFrame(() => window.setTimeout(run, 0));
};

// A menu is called by its heading, or else a dropdown by its trigger, as Radix has it.
// A dynamic header can carry the menu name even when its text changes
// without rendering the surrounding menu again.
function useMenuLabel(header: ReactNode, detail: ReactNode) {
  const id = useId();
  const about = `${id}-about`;
  const name = typeof header === "string" ? { "aria-label": header, "aria-labelledby": undefined } : header ? { "aria-labelledby": id } : {};
  return { label: { ...name, "aria-describedby": header && detail ? about : undefined }, header: { header, detail, id, about } };
}

/** The "…" menu: the trigger is the button the caller supplies. */
export function ActionMenu({
  trigger,
  items,
  align = "end",
  header,
  detail,
  onOpenChange,
}: {
  trigger: ReactNode;
  items: MenuSource;
  align?: "start" | "center" | "end";
  /** Read-only context shown above the entries (reachable without hover). */
  header?: ReactNode;
  /** A line below the header, which is not part of the menu's name. */
  detail?: ReactNode;
  onOpenChange?: (open: boolean) => void;
}) {
  const menu = useMenuLabel(header, detail);
  return (
    <DropdownMenu.Root onOpenChange={onOpenChange}>
      <DropdownMenu.Trigger asChild>{trigger}</DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content
          align={align}
          sideOffset={4}
          collisionPadding={8}
          {...menu.label}
          onCloseAutoFocus={keepMovedFocus}
          className={cn(surface, "max-h-[min(var(--radix-dropdown-menu-content-available-height),420px)] pointer-coarse:max-h-[var(--radix-dropdown-menu-content-available-height)]")}
          // The menu is portalled, but React events still bubble to the row it
          // belongs to: keep a right-click or touch inside it from opening that row's own menu.
          // A mouse press is left to bubble: Radix's document-level listeners (submenu
          // and outside-press handling) must still see it.
          onContextMenu={(e) => {
            e.preventDefault();
            e.stopPropagation();
          }}
          onPointerDown={(e) => {
            if (e.pointerType !== "mouse") e.stopPropagation();
          }}
        >
          {header && <Header parts={dropdownParts} {...menu.header} />}
          <SourceBody parts={dropdownParts} items={items} />
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  );
}

const NATIVE_SELECTOR =
  'input, textarea, select, [contenteditable=""], [contenteditable="true"], .cm-editor, .xterm, [data-native-menu]';

// The keyboard menu key (and Shift+F10) arrives as a `contextmenu` event whose
// pointer fields differ between browsers (button 0 in Chromium, 2 with the
// shift flag in Firefox). The key press itself is the reliable signal, so it is
// recorded and a contextmenu right after it counts as keyboard-made.
const KEYBOARD_MENU_WINDOW_MS = 400;
let lastMenuKeyAt = -Infinity;
if (typeof document !== "undefined") {
  document.addEventListener(
    "keydown",
    (e) => {
      if (e.key === "ContextMenu" || (e.key === "F10" && e.shiftKey)) lastMenuKeyAt = performance.now();
    },
    true,
  );
}
const madeByKeyboard = () => performance.now() - lastMenuKeyAt < KEYBOARD_MENU_WINDOW_MS;

/** True when the browser's own menu must stay (copy/paste, spell check, ...). */
export function keepsNativeMenu(e: ReactMouseEvent): boolean {
  // Shift + right-click is the user's way to the native menu; the keyboard
  // menu key (even with Shift held, as in Shift+F10) is ours.
  if (e.shiftKey && !madeByKeyboard()) return true;
  return insideNativeMenuArea(e.target) || selectedTextAt(e.target);
}

function insideNativeMenuArea(target: EventTarget | null): boolean {
  return target instanceof Element && Boolean(target.closest(NATIVE_SELECTOR));
}

/** A button with a menu of its own opens that on the press, and so has to hear of it. */
function opensItsOwnMenu(target: EventTarget | null): boolean {
  return target instanceof Element && Boolean(target.closest('[aria-haspopup="menu"]'));
}

function selectedTextAt(target: EventTarget | null): boolean {
  const sel = window.getSelection();
  return Boolean(sel && !sel.isCollapsed && target instanceof Node && sel.toString().trim() !== "" && sel.containsNode(target, true));
}

/**
 * Makes its single child open `items` on right-click, long-press and the
 * keyboard menu key. The child must be a DOM element that takes a ref.
 */
export function ContextMenuArea({
  items,
  header,
  detail,
  children,
  disabled,
  onOpenChange,
}: {
  items: MenuSource;
  header?: ReactNode;
  detail?: ReactNode;
  children: ReactNode;
  disabled?: boolean;
  onOpenChange?: (open: boolean) => void;
}) {
  const menu = useMenuLabel(header, detail);
  return (
    <ContextMenu.Root onOpenChange={onOpenChange}>
      <ContextMenu.Trigger
        asChild
        disabled={disabled}
        // Stopping it here, before Radix's own handler, leaves the browser menu alone.
        onContextMenuCapture={(e: ReactMouseEvent) => {
          if (keepsNativeMenu(e)) e.stopPropagation();
        }}
        // Long-press opens the menu from a timer started on pointer down, which
        // never passes through the guard above: apply the same rule to touch and pen.
        onPointerDownCapture={(e: ReactPointerEvent) => {
          if (e.pointerType !== "mouse" && insideNativeMenuArea(e.target) && !opensItsOwnMenu(e.target)) e.stopPropagation();
        }}
      >
        {children}
      </ContextMenu.Trigger>
      <ContextMenu.Portal>
        <ContextMenu.Content
          collisionPadding={8}
          {...menu.label}
          onCloseAutoFocus={keepMovedFocus}
          className={cn(surface, "max-h-[min(var(--radix-context-menu-content-available-height),420px)] pointer-coarse:max-h-[var(--radix-context-menu-content-available-height)]")}
        >
          {header && <Header parts={contextParts} {...menu.header} />}
          <SourceBody parts={contextParts} items={items} />
        </ContextMenu.Content>
      </ContextMenu.Portal>
    </ContextMenu.Root>
  );
}
