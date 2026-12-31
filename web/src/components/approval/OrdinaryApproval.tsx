import { alwaysScope } from "../../lib/permission-hotkeys";
import { buttonScope, requestKind, saveDuration } from "../../lib/permission-labels";
import { isProjectBoundary } from "../../lib/project-boundary";
import { useT } from "../../lib/use-t";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import type { MenuNode } from "../../ui/action-menu";
import { ApprovalCard, ApprovalLimits, ApprovalNote, type ApprovalProps } from "./ApprovalCard";
import { RequestDetails } from "./RequestText";

/**
 * A request for a command, a file, a folder or a tool. What "always" means for
 * it is up to its CLI: the card says how far it reaches and how long it holds.
 */
export function OrdinaryApproval(props: ApprovalProps) {
  const { item } = props;
  const { t } = useT();
  const provider = useAppStore((s) => s.providers.find((p) => p.id === item.provider));
  const openSettings = useUI((s) => s.setProjectSettingsId);
  const askAuto = useUI((s) => s.askAuto);
  // A review only reads, and what it asks is asked in any case.
  const review = useAppStore((s) => s.sessionsByKey[item.session]?.readOnlyReview);
  const auto = useAppStore((s) => s.projects.find((p) => p.id === item.project)?.auto);
  const editProvider = useUI((s) => s.editProvider);
  const boundary = isProjectBoundary(item);
  const names = item.boundaryTargets?.map((p) => t("approval.quoted", { name: p.name })).join(", ");
  const kind = requestKind(item);
  const duration = saveDuration(item, provider?.protocol);
  const named = buttonScope(item, provider?.protocol);
  const scope = alwaysScope(item);
  const always = duration !== "persistent" ? `approval.always.${duration}` as const
    : !scope.length ? "approval.always.any"
    : kind === "shell" && scope.some((pattern) => pattern.endsWith(" *")) ? "approval.always.commands"
    : "approval.always.persistent";

  const more: MenuNode[] = [];
  // The basic check goes by the text of a command, the precise one by the folders it uses.
  if (boundary && !names && provider?.management !== "external" && provider?.pluginPolicy === "disabled" && !provider.boundaryPlugin) {
    more.push({ label: t("approval.more.precise"), detail: t("approval.more.precise.detail"), onSelect: () => editProvider(provider.id) });
  }
  if (!auto && !review) more.push({ label: t("auto.start"), onSelect: () => askAuto(item.project) });
  more.push({ label: t("approval.more.settings"), onSelect: () => openSettings(item.project, "access") });

  return (
    <ApprovalCard
      {...props}
      title={names ? t("approval.project.title", { names }) : t(`approval.ask.${kind ?? "other"}`)}
      about={kind && !names ? "" : undefined}
      confirm={named ? undefined : {
        text: t(always),
        scope,
      }}
      reach={named && t("approval.always.reach", { scope: scope.join(", ") })}
      more={more}
      onTaken={(decision) => {
        if (decision === "session" || decision === "always" && duration === "session") toast(t("approval.done.session"), "success");
        else if (decision === "always" && named) toast(t("approval.done.always"), "success", scope.join("\n"));
        else if (decision === "once" && item.onceScope === "turn") toast(t("approval.done.turn"), "success");
      }}
    >
      <RequestDetails item={item} />
      {(boundary && item.boundaryReason || item.boundaryHeld) && (
        <div data-boundary="project" className="space-y-1">
          {boundary && item.boundaryReason && <ApprovalNote>{item.boundaryReason}</ApprovalNote>}
          {item.boundaryHeld && <ApprovalNote>{item.boundaryHeld}</ApprovalNote>}
        </div>
      )}
      <ApprovalLimits {...props} remembers={item.decisions.some((d) => d === "session" || d === "always")} />
    </ApprovalCard>
  );
}
