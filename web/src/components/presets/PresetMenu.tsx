// Where a new session is set up: the role it is opened with.
import { ChevronDown, Plus, Settings2, UserCog } from "lucide-react";
import { presetChoice, presetLine, type PresetChoice } from "../../lib/presets";
import { onlineProviders } from "../../lib/session-choice";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { usePresets } from "../../store/presets";
import { useUI } from "../../store/ui-store";
import { ActionMenu, type MenuNode } from "../../ui/action-menu";

export function PresetMenu({
  value,
  choice,
  disabled,
  onPick,
  className,
}: {
  /** ID of the preset; "" for none. */
  value: string;
  /** What is chosen now: a new preset begins with it. */
  choice: PresetChoice;
  disabled?: boolean;
  /** With what the session is opened with then; without a choice only the role goes. */
  onPick: (preset: string, choice?: PresetChoice) => void;
  className?: string;
}) {
  const { data: presets = [] } = usePresets();
  const providers = useAppStore((s) => s.providers);
  const picked = presets.find((p) => p.id === value);
  const items = (): MenuNode[] => {
    const online = onlineProviders(providers);
    const open = useUI.getState().setPresetsDialog;
    return [
      { id: "preset-none", label: "역할 없음", checked: !picked, onSelect: () => onPick("") },
      ...presets.map((p): MenuNode => {
        const found = presetChoice(p, online);
        const reason = "reason" in found ? found.reason : undefined;
        return {
          id: `preset-${p.id}`,
          label: p.name,
          detail: presetLine(p, providers),
          checked: p.id === picked?.id,
          disabled: Boolean(reason),
          reason,
          onSelect: () => !("reason" in found) && onPick(p.id, found),
        };
      }),
      "separator",
      { id: "preset-new", label: "지금 설정으로 프리셋 만들기…", icon: <Plus size={13} />, onSelect: () => open({ draft: choice }) },
      ...(presets.length ? [{ id: "preset-manage", label: "프리셋 관리…", icon: <Settings2 size={13} />, onSelect: () => open({}) }] : []),
    ];
  };
  return (
    <ActionMenu
      align="start"
      header="역할 프리셋"
      items={items}
      trigger={
        <button
          type="button"
          disabled={disabled}
          aria-label={`역할: ${picked?.name ?? "없음"}, 바꾸기`}
          className={cn(
            "inline-flex h-7 max-w-[180px] items-center gap-1.5 rounded-md border border-border bg-panel2 px-2 text-[12px] hover:border-border2 cursor-pointer disabled:cursor-not-allowed disabled:opacity-45",
            picked ? "text-text" : "text-dim hover:text-text",
            className,
          )}
        >
          <UserCog size={12} aria-hidden className="shrink-0" />
          <span className="min-w-0 truncate">{picked?.name ?? "역할 없음"}</span>
          <ChevronDown size={12} aria-hidden className="ml-auto shrink-0 text-faint" />
        </button>
      }
    />
  );
}

/** The same in the form of a dialog. */
export function PresetField({ className, ...props }: Parameters<typeof PresetMenu>[0]) {
  return (
    <div className={cn("min-w-0 space-y-1", className)}>
      <span className="block text-[12px] font-medium text-dim">역할</span>
      <PresetMenu {...props} className="h-8 w-full max-w-none text-[12.5px]" />
    </div>
  );
}
