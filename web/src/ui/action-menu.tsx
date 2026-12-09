import * as DropdownMenu from "@radix-ui/react-dropdown-menu";
import type { ReactNode } from "react";
import { cn } from "../lib/utils";

export interface MenuEntry {
  label: string;
  icon?: ReactNode;
  danger?: boolean;
  disabled?: boolean;
  shortcut?: string;
  /** The entry for what is on screen now (announced as current). */
  current?: boolean;
  onSelect: () => void;
}

export function ActionMenu({
  trigger,
  items,
  align = "end",
  header,
}: {
  trigger: ReactNode;
  items: (MenuEntry | "separator")[];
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
          className="z-50 min-w-[176px] max-h-[min(60vh,360px)] overflow-y-auto rounded-lg bg-panel border border-border2 shadow-xl p-1 text-[12.5px] text-text outline-none"
        >
          {header && (
            <>
              <DropdownMenu.Label className="px-2.5 pt-1 pb-1.5 text-[11px] text-dim max-w-[280px] break-words">{header}</DropdownMenu.Label>
              <DropdownMenu.Separator className="my-1 h-px bg-border" />
            </>
          )}
          {items.map((item, idx) =>
            item === "separator" ? (
              <DropdownMenu.Separator key={`sep-${idx}`} className="my-1 h-px bg-border" />
            ) : (
              <DropdownMenu.Item
                key={item.label + idx}
                disabled={item.disabled}
                aria-current={item.current ? "true" : undefined}
                onSelect={item.onSelect}
                className={cn(
                  "flex items-center gap-2 px-2.5 py-1.5 rounded-md cursor-pointer outline-none select-none data-[disabled]:opacity-40 data-[disabled]:cursor-default",
                  item.danger
                    ? "text-danger data-[highlighted]:bg-danger/15"
                    : "text-text data-[highlighted]:bg-panel2",
                )}
              >
                {item.icon && <span className="shrink-0 opacity-80">{item.icon}</span>}
                <span className="flex-1 truncate">{item.label}</span>
                {item.shortcut && <span className="text-[11px] font-mono text-faint">{item.shortcut}</span>}
              </DropdownMenu.Item>
            ),
          )}
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  );
}
