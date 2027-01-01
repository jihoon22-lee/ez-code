import { requestKind } from "../../lib/permission-labels";
import { useT } from "../../lib/use-t";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { ApprovalCard, ApprovalLimits, ApprovalNote, type ApprovalProps } from "./ApprovalCard";
import { RequestDetails } from "./RequestText";

/**
 * A request of which nobody can tell beforehand whether it uses another Project:
 * its folder is not known, or another Project lies in that.
 */
export function UnknownPathApproval(props: ApprovalProps) {
  const { item } = props;
  const { t } = useT();
  const project = useAppStore((s) => s.projects.find((p) => p.id === item.project));
  const source = project?.name ?? item.project;
  const command = requestKind(item) === "shell";
  const openSettings = useUI((s) => s.setProjectSettingsId);
  const remembers = item.decisions.includes("unknown");
  return (
    <ApprovalCard
      {...props}
      title={t(item.boundaryInside?.length ? "approval.unknown.inside" : command ? "approval.unknown.title" : "approval.unknown.request")}
      onTaken={(decision) => {
        if (decision !== "unknown") return;
        toast(t("approval.unknown.done"), "success", undefined, {
          label: t("approval.settings"),
          run: () => openSettings(item.project, "access"),
        });
      }}
    >
      <RequestDetails item={item} />
      {!item.boundaryInside?.length && (
        <ApprovalNote>
          {item.boundaryExpression ? t("approval.unknown.why", { expression: item.boundaryExpression }) : t("approval.unknown.maybe")}
        </ApprovalNote>
      )}
      {remembers && <ApprovalNote>{t(project?.auto ? "approval.unknown.auto" : "approval.unknown.scope", { source })}</ApprovalNote>}
      <ApprovalLimits {...props} remembers={remembers} />
    </ApprovalCard>
  );
}
