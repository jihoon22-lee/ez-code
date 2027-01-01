import { Sparkles } from "lucide-react";
import { choosesMode, modeName, modeNote } from "../lib/provider-protocols";
import type { Provider, Session } from "../lib/types";
import { useT } from "../lib/use-t";
import { useAppStore } from "../store/app-store";
import { asksInMode, stopAuto } from "../store/project-auto";
import { useUI } from "../store/ui-store";
import { ActionMenu, type MenuNode } from "../ui/action-menu";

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
  return (
    <ActionMenu
      align="start"
      items={items}
      trigger={
        <button
          type="button"
          disabled={disabled}
          className="inline-flex items-center gap-1 px-2 h-7 rounded-md bg-panel2/70 hover:bg-panel3 border border-border text-12 text-dim hover:text-text cursor-pointer disabled:opacity-50"
        >
          <Sparkles size={11} className="text-violet shrink-0" />
          {modes.length > 0 && <span>{modeName(provider, mode)}</span>}
          {auto && !asks && <span data-auto className="text-text">{modes.length > 0 && "· "}{t("auto.short")}</span>}
        </button>
      }
    />
  );
}
