import { useT } from "../../lib/use-t";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { ApprovalCard, ApprovalLimits, ApprovalNote, onceLabel, type ApprovalProps } from "./ApprovalCard";
import { RequestText, requestParts } from "./RequestText";

/**
 * A request that uses Projects the user has not allowed. What is remembered
 * is about the two Projects, not about this command (project_access.go).
 */
export function ProjectApproval(props: ApprovalProps) {
  const { item } = props;
  const { t } = useT();
  const source = useAppStore((s) => s.projects.find((p) => p.id === item.project)?.name ?? item.project);
  const openSettings = useUI((s) => s.setProjectSettingsId);
  const targets = (item.boundaryTargets ?? []).map((p) => p.name);
  const quoted = targets.map((name) => t("approval.quoted", { name })).join(", ");
  const remembers = item.decisions.includes("access");
  return (
    <ApprovalCard
      {...props}
      title={t("approval.project.title", { names: quoted })}
      answers={[
        { decision: "access", label: t("approval.project.remember") },
        { decision: "once", label: t(onceLabel(item)) },
        { decision: "reject", label: t("approval.reject") },
      ]}
      onTaken={(decision) => {
        if (decision !== "access") return;
        toast(t("approval.project.done", { names: quoted }), "success", undefined, {
          label: t("approval.settings"),
          run: () => openSettings(item.project, "access"),
        });
      }}
    >
      <RequestText parts={requestParts(item)} />
      {remembers && <ApprovalNote>{t("approval.project.scope", { source, names: targets.join(", ") })}</ApprovalNote>}
      {item.boundaryUnknown && item.boundaryExpression && (
        <ApprovalNote>{t("approval.project.unknown", { expression: item.boundaryExpression })}</ApprovalNote>
      )}
      <ApprovalLimits {...props} remembers={remembers} />
    </ApprovalCard>
  );
}
