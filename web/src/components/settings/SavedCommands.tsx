// What the user answered "계속 허용" to in a Project. OpenCode keeps it: it is
// read from there whenever this is looked at, and taken back here.
import { useEffect, useState } from "react";
import { api, ApiError } from "../../lib/api";
import { requestKind } from "../../lib/permission-labels";
import { savedAnswersPath, savedGrantLine } from "../../lib/project-boundary";
import { onlineProviders } from "../../lib/session-choice";
import type { Project, SavedAnswer, SavedAnswers, SavedGrant } from "../../lib/types";
import { useRead } from "../../lib/use-read";
import { useT } from "../../lib/use-t";
import { formatRelativeTime } from "../../lib/utils";
import { streamBus, useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { Button } from "../../ui/primitives";
import { Group, Row, UnreadRow } from "./SettingsFrame";

export function SavedCommands({ project }: { project: Pick<Project, "id" | "configTrusted"> }) {
  const { t } = useT();
  const providers = useAppStore((s) => s.providers);
  const [busy, setBusy] = useState("");
  const own = providers.filter((p) => p.protocol === "v2");
  const path = own.length > 0 ? savedAnswersPath(project.id) : "";
  // One that was off, or not yet allowed to read the repository, can be asked now.
  const asked = [project.configTrusted, ...onlineProviders(own).map((p) => p.id)].join(" ");
  const { data, error, loading, again } = useRead(path, asked, (signal) => api<SavedAnswers>(path, { signal }));
  useEffect(() => {
    const changed = streamBus.onBoundary((e) => { if (e.provider) again(); });
    const resync = streamBus.onResync(again);
    return () => { changed(); resync(); };
  }, [again]);
  if (!path) return null;

  const providerName = (id: string) => providers.find((p) => p.id === id)?.name ?? id;
  const line = (a: Pick<SavedAnswer | SavedGrant, "action" | "provider" | "opens">) => {
    const kind = requestKind({ title: a.action });
    return [t("saved.at", { kind: kind ? t(`saved.kind.${kind}`) : a.action, provider: providerName(a.provider) }), savedGrantLine(a)]
      .filter(Boolean).join(" · ");
  };
  const what = (resource: string) => (resource === "*" ? t("saved.any") : <span className="font-mono">{resource}</span>);

  async function revoke(a: SavedAnswer) {
    if (busy) return;
    setBusy(a.provider + a.id);
    try {
      await api(savedAnswersPath(project.id, a), { method: "DELETE" });
      toast(t("access.revoked"), "success");
    } catch (err) {
      toast(t("access.revokeFailed"), "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusy("");
      again();
    }
  }

  const saved = data?.saved ?? [];
  const removed = data?.removed ?? [];
  const unread = data?.unread.length ? t("saved.unread", { names: data.unread.map(providerName).join(", ") }) : "";
  return (
    <>
      <Group title={t("saved.title")} note={saved.length > 0 && unread} data-boundary="saved">
        {saved.length > 0 ? saved.map((a) => (
          <Row key={a.provider + a.id} title={what(a.resource)} detail={line(a)} data-saved={a.resource}>
            <Button size="24" className="ml-auto" aria-label={t("access.revoke.aria", { name: a.resource })} disabled={busy !== ""} onClick={() => void revoke(a)}>
              {t("access.revoke")}
            </Button>
          </Row>
        ))
          : data ? <Row detail={unread || t("saved.empty")} />
          : error ? <UnreadRow text={t("saved.failed")} busy={loading} onRetry={again} />
          : <Row detail={t("settings.reading")} />}
      </Group>
      {removed.length > 0 && (
        <Group title={t("saved.removed")} note={t("saved.removed.note")} data-boundary="saved-removed">
          {removed.map((g) => (
            <Row key={g.provider + g.id} title={what(g.resource)} detail={line(g)}>
              <span className="ml-auto text-12 text-dim">{formatRelativeTime(g.removed)}</span>
            </Row>
          ))}
        </Group>
      )}
    </>
  );
}
