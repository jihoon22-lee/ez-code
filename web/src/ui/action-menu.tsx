import * as Context from "@radix-ui/react-context-menu";
import * as Dropdown from "@radix-ui/react-dropdown-menu";
import { MoreHorizontal } from "lucide-react";
import type { ReactNode } from "react";

export type MenuAction = { label: string; run: () => void };
export function ActionMenu({ label, actions, children, trigger }: {
  label: string; actions: MenuAction[]; children?: ReactNode; trigger?: ReactNode;
}) {
  const button = <Dropdown.Root>
    <Dropdown.Trigger className="menu-trigger" aria-label={label} title={label}>
      {trigger ?? <MoreHorizontal size={16} />}
    </Dropdown.Trigger>
    <Dropdown.Portal><Dropdown.Content align="end" sideOffset={4} className="action-menu">
      {actions.map(({ label, run }) => <Dropdown.Item key={label} onSelect={run}>{label}</Dropdown.Item>)}
    </Dropdown.Content></Dropdown.Portal>
  </Dropdown.Root>;
  if (!children) return button;
  return <Context.Root>
    <Context.Trigger asChild><div className="tree-line">{children}{button}</div></Context.Trigger>
    <Context.Portal><Context.Content className="action-menu">
      {actions.map(({ label, run }) => <Context.Item key={label} onSelect={run}>{label}</Context.Item>)}
    </Context.Content></Context.Portal>
  </Context.Root>;
}
