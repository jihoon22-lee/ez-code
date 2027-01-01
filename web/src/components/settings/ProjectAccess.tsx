// What the sessions of a Project may do with others without a question: what
// the user allowed on a card, and what they allowed before v0.15.0, which
// keeps its narrower scope. It is taken back here.
import { useState } from "react";
import { api, ApiError } from "../../lib/api";
import { formatLocaleDate } from "../../lib/i18n";
import { grantsPath, projectAccessPath, projectGrantsPath } from "../../lib/project-boundary";
import type { Project } from "../../lib/types";
import { useT } from "../../lib/use-t";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { Button } from "../../ui/primitives";
import type { useProjectAccess } from "../use-project-access";
import { Group, Row, UnreadRow } from "./SettingsFrame";

interface Consent {
  /** Where it is taken back. */
  path: string;
  name: string;
  detail: string;
  /** The folder or pattern it is limited to. */
  place?: string;
  created: number;
}

export function ProjectAccess({ project, read }: { project: Pick<Project, "id">; read: ReturnType<typeof useProjectAccess> }) {
  const { t, locale } = useT();
  const { data, error, loading, again } = read;
  const providers = useAppStore((s) => s.providers);
  const sessions = useAppStore((s) => s.sessionsByKey);
  const [busy, setBusy] = useState("");
  const base = projectAccessPath(project.id);

  const allowed: Consent[] = (data?.access ?? []).map((a) => ({
    path: `${base}/${a.kind}/${encodeURIComponent(a.target)}`,
    name: a.name,
    detail: t(a.kind === "use" ? "access.use" : "access.send"),
    created: a.created,
  }));
  if (data?.unknown) {
    allowed.push({ path: `${base}/unknown/-`, name: t("access.unknown"), detail: t("access.unknown.detail"), created: data.unknown });
  }
  const earlier: Consent[] = [
    ...(data?.earlier.projects ?? []).map((g) => ({
      path: `${projectGrantsPath(project.id)}/${encodeURIComponent(g.id)}`,
      name: g.targetName,
      detail: [
        providers.find((p) => p.id === g.provider)?.name ?? g.provider,
        [g.files && t("access.earlier.files"), g.shell && t("access.earlier.shell")].filter(Boolean).join(", "),
      ].join(" · "),
      place: g.directory,
      created: g.created,
    })),
    ...(data?.earlier.sessions ?? []).map((g) => ({
      path: `${grantsPath(g.session)}/${encodeURIComponent(g.id)}`,
      name: g.targetName || g.target,
      detail: [t("access.earlier.session", { session: sessions[g.session]?.title || g.originTitle || g.session }), g.invalid]
        .filter(Boolean).join(" · "),
      place: g.pattern,
      created: g.created,
    })),
  ];

  async function revoke(consent: Consent) {
    if (busy) return;
    setBusy(consent.path);
    try {
      await api(consent.path, { method: "DELETE" });
      toast(t("access.revoked"), "success");
    } catch (err) {
      toast(t("access.revokeFailed"), "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusy("");
      again();
    }
  }

  const row = (consent: Consent) => (
    <Row
      key={consent.path}
      data-access={consent.name}
      title={consent.name}
      detail={<>
        {consent.detail}
        {consent.place && <span className="block font-mono break-all">{consent.place}</span>}
      </>}
    >
      <div className="ml-auto flex shrink-0 items-center gap-3">
        <time dateTime={new Date(consent.created).toISOString()} className="text-12 text-dim">{formatLocaleDate(consent.created, locale)}</time>
        <Button size="24" className="touch-hit" aria-label={t("access.revoke.aria", { name: consent.name })} disabled={busy !== ""} onClick={() => void revoke(consent)}>
          {t("access.revoke")}
        </Button>
      </div>
    </Row>
  );

  return (
    <>
      <Group title={t("access.title")} data-project-access="">
        {allowed.length > 0 ? allowed.map(row)
          : data ? <Row detail={t("access.empty")} />
          : error ? <UnreadRow text={t("access.failed")} busy={loading} onRetry={again} />
          : <Row detail={t("settings.reading")} />}
      </Group>
      {earlier.length > 0 && <Group title={t("access.earlier")} data-project-access="earlier">{earlier.map(row)}</Group>}
    </>
  );
}
