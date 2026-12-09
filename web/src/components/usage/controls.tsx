import * as DropdownMenu from "@radix-ui/react-dropdown-menu";
import { Check, ChevronDown, Folder } from "lucide-react";
import { useRef, type KeyboardEvent } from "react";
import type { Project } from "../../lib/types";
import { cn } from "../../lib/utils";

/** A radio group drawn as a segmented control; arrow keys move the choice. */
export function Segmented<T extends string>({
  label,
  options,
  value,
  onChange,
  className,
}: {
  label: string;
  options: { id: T; label: string }[];
  value: T;
  onChange: (value: T) => void;
  className?: string;
}) {
  const refs = useRef<(HTMLButtonElement | null)[]>([]);
  const onKey = (e: KeyboardEvent, index: number) => {
    const delta = e.key === "ArrowRight" || e.key === "ArrowDown" ? 1 : e.key === "ArrowLeft" || e.key === "ArrowUp" ? -1 : 0;
    if (!delta) return;
    e.preventDefault();
    const next = (index + delta + options.length) % options.length;
    onChange(options[next].id);
    refs.current[next]?.focus();
  };
  return (
    <div role="radiogroup" aria-label={label} className={cn("inline-flex shrink-0 items-center rounded-lg border border-border bg-bg p-0.5", className)}>
      {options.map((o, i) => {
        const selected = o.id === value;
        return (
          <button
            key={o.id}
            ref={(el) => {
              refs.current[i] = el;
            }}
            type="button"
            role="radio"
            aria-checked={selected}
            tabIndex={selected ? 0 : -1}
            onClick={() => onChange(o.id)}
            onKeyDown={(e) => onKey(e, i)}
            className={cn(
              "h-7 whitespace-nowrap rounded-md px-2.5 text-[12px] font-medium transition-colors cursor-pointer",
              selected ? "bg-panel2 text-text shadow-xs ring-1 ring-border2" : "text-dim hover:text-text",
            )}
          >
            {o.label}
          </button>
        );
      })}
    </div>
  );
}

/** Multi-select of registered projects; none selected means all. */
export function ProjectPicker({ projects, selected, onChange }: { projects: Project[]; selected: string[]; onChange: (ids: string[]) => void }) {
  const label =
    selected.length === 0
      ? "모든 프로젝트"
      : selected.length === 1
        ? (projects.find((p) => p.id === selected[0])?.name ?? "프로젝트 1개")
        : `프로젝트 ${selected.length}개`;
  const toggle = (id: string) => onChange(selected.includes(id) ? selected.filter((x) => x !== id) : [...selected, id]);
  return (
    <DropdownMenu.Root>
      <DropdownMenu.Trigger asChild>
        <button
          type="button"
          aria-label={`프로젝트 필터: ${label}`}
          className="inline-flex h-8 max-w-[220px] shrink-0 items-center gap-1.5 rounded-lg border border-border bg-bg px-2.5 text-[12px] font-medium text-text hover:border-border2 cursor-pointer"
        >
          <Folder size={13} className="shrink-0 text-faint" />
          <span className="truncate">{label}</span>
          <ChevronDown size={13} className="shrink-0 text-faint" />
        </button>
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content
          align="start"
          sideOffset={4}
          className="z-50 min-w-[220px] max-h-[min(60vh,360px)] overflow-y-auto rounded-lg border border-border2 bg-panel p-1 text-[12.5px] text-text shadow-xl outline-none"
        >
          <DropdownMenu.CheckboxItem
            checked={selected.length === 0}
            onSelect={(e) => {
              e.preventDefault();
              onChange([]);
            }}
            className="flex cursor-pointer select-none items-center gap-2 rounded-md px-2.5 py-1.5 outline-none data-[highlighted]:bg-panel2"
          >
            <span className="flex w-4 justify-center">{selected.length === 0 && <Check size={14} strokeWidth={2.6} className="text-accent" />}</span>
            모든 프로젝트
          </DropdownMenu.CheckboxItem>
          <DropdownMenu.Separator className="my-1 h-px bg-border" />
          {projects.map((p) => (
            <DropdownMenu.CheckboxItem
              key={p.id}
              checked={selected.includes(p.id)}
              onSelect={(e) => {
                e.preventDefault();
                toggle(p.id);
              }}
              className="flex cursor-pointer select-none items-center gap-2 rounded-md px-2.5 py-1.5 outline-none data-[highlighted]:bg-panel2"
            >
              <span className="flex w-4 justify-center">{selected.includes(p.id) && <Check size={14} strokeWidth={2.6} className="text-accent" />}</span>
              <span className="truncate">{p.name}</span>
            </DropdownMenu.CheckboxItem>
          ))}
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  );
}
