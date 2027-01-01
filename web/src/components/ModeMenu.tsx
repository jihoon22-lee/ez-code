import { ChevronDown } from "lucide-react";
import { choosesMode, modeName, modeNote } from "../lib/provider-protocols";
import type { Provider, Session } from "../lib/types";
import { useT } from "../lib/use-t";
import { cn } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { asksInMode, stopAuto } from "../store/project-auto";
import { useUI } from "../store/ui-store";
import { ActionMenu, type MenuNode } from "../ui/action-menu";
import { BARE_BUTTON } from "./composer/bare-button";

/**
 * The agent's mode in the composer, and whether the agents of the Project go on
 * without asking. The latter can change while one of them works. Where there are
 * no modes to choose from, it shows only while it is on.
 */
export function ModeMenu({ session, provider, running, disabled, onChoose }: {
  session: Pick<Session, "project" | "agent" | "readOnlyReview">;
  provider: Provider;
  /** The mode stays as it is until the run ends. */
  running: boolean;
  disabled: boolean;
  onChoose: (mode: string) => void;
}) {
  const { t } = useT();
  const project = useAppStore((s) => s.projects.find((p) => p.id === session.project));
  const modes = choosesMode(provider) ? provider.agents : [];
  const mode = session.agent || provider.agents[0] || "";
  const asks = session.readOnlyReview || asksInMode(provider, mode);
  const auto = project?.auto === true;
  if (modes.length === 0 && (!auto || asks)) return null;

  const items: MenuNode[] = modes.map((id) => ({
    label: modeName(provider, id),
    detail: modeNote(provider, id),
    current: id === mode,
    disabled: running,
    onSelect: () => onChoose(id),
  }));
  // A heading in any case: one that came or went with a run would move the modes under the pointer.
  if (modes.length > 0) items.unshift({ groupLabel: t(running ? "auto.mode.running" : "auto.mode.head") });
  if (project) {
    items.push("separator", {
      label: t("auto.title"),
      detail: t(asks ? "auto.mode.asks" : "auto.mode.all"),
      checked: auto,
      onSelect: () => (auto ? void stopAuto(project, t) : useUI.getState().askAuto(project.id)),
    });
  }
  const name = modes.length > 0 ? modeName(provider, mode) : "";
  const unasked = auto && !asks ? t("auto.short") : "";
  return (
    <ActionMenu
      align="start"
      items={items}
      trigger={
        <button
          type="button"
          disabled={disabled}
          aria-label={`모드: ${[name, unasked].filter(Boolean).join(" · ")}`}
          className={cn(BARE_BUTTON, "shrink-0 max-w-[112px] @lg/pane:max-w-[200px] max-md:min-w-[44px] pointer-coarse:min-w-[44px] gap-1 px-2")}
        >
          {/* Where there is room for one of them, that nothing is asked counts more than the name of the mode. */}
          {name && <span className={cn("min-w-0 truncate", unasked && "hidden @lg/pane:inline")}>{name}</span>}
          {name && unasked && <span aria-hidden className="hidden shrink-0 text-faint @lg/pane:inline">·</span>}
          {unasked && <span data-auto className="shrink-0 text-text">{unasked}</span>}
          <ChevronDown size={13} className="shrink-0 text-faint" />
        </button>
      }
    />
  );
}
