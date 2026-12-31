import { useT } from "../../lib/use-t";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { ApprovalCard, ApprovalLimits, ApprovalNote, onceLabel, type ApprovalProps } from "./ApprovalCard";
import { RequestText, requestParts } from "./RequestText";

/** A request of which nobody can tell beforehand whether it uses another Project. */
export function UnknownPathApproval(props: ApprovalProps) {
  const { item } = props;
  const { t } = useT();
  const source = useAppStore((s) => s.projects.find((p) => p.id === item.project)?.name ?? item.project);
  const openSettings = useUI((s) => s.setProjectSettingsId);
  const remembers = item.decisions.includes("unknown");
  return (
    <ApprovalCard
      {...props}
      title={t(remembers ? "approval.unknown.title" : "approval.unknown.request")}
      answers={[
        { decision: "unknown", label: t("approval.unknown.remember") },
        { decision: "once", label: t(onceLabel(item)) },
        { decision: "reject", label: t("approval.reject") },
      ]}
      onTaken={(decision) => {
        if (decision !== "unknown") return;
        toast(t("approval.unknown.done"), "success", undefined, {
          label: t("approval.settings"),
          run: () => openSettings(item.project, "access"),
        });
      }}
    >
      <RequestText parts={requestParts(item)} />
      <ApprovalNote>
        {item.boundaryExpression ? t("approval.unknown.why", { expression: item.boundaryExpression }) : t("approval.unknown.maybe")}
      </ApprovalNote>
      {remembers && <ApprovalNote>{t("approval.unknown.scope", { source })}</ApprovalNote>}
      <ApprovalLimits {...props} remembers={remembers} />
    </ApprovalCard>
  );
}
