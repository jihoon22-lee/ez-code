// What the sessions of a Project may do with others without a question: what
// the user allowed on a card, and what they allowed before v0.15.0, which
// keeps its narrower scope. It is taken back here.
import { useEffect, useRef, useState } from "react";
import { api, ApiError } from "../lib/api";
import { formatLocaleDate } from "../lib/i18n";
import { grantsPath, projectAccessPath, projectGrantsPath } from "../lib/project-boundary";
import type { Project, ProjectAccess as Access } from "../lib/types";
import { useRead } from "../lib/use-read";
import { useT } from "../lib/use-t";
import { streamBus, useAppStore } from "../store/app-store";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { Button } from "../ui/primitives";

/** What a Project may use, read again whenever it changes, on another device too. An empty ID reads nothing. */
export function useProjectAccess(project: string) {
  const projects = useAppStore((s) => s.projects);
  const path = project && projectAccessPath(project);
  const read = useRead(path, projects, (signal) => api<Access>(path, { signal }));
  const { again } = read;
  useEffect(() => {
    if (!path) return;
    // A grant for one session tells the session only.
    const changed = streamBus.onBoundary((e) => {
      if (e.project === project || (e.session && useAppStore.getState().sessionsByKey[e.session]?.project === project)) again();
    });
    const resync = streamBus.onResync(again);
    return () => { changed(); resync(); };
  }, [path, project, again]);
  return read;
}

interface Row {
  /** Where it is taken back. */
  path: string;
  name: string;
  detail: string;
  /** The folder or pattern it is limited to. */
  place?: string;
  created: number;
}

function AccessRows({ rows, busy, onRevoke }: { rows: Row[]; busy: string; onRevoke: (row: Row) => void }) {
  const { t, locale } = useT();
  return (
    <ul className="divide-y divide-border rounded-lg border border-border">
      {rows.map((row) => (
        <li key={row.path} data-access={row.name} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3.5 py-2.5">
          <div className="min-w-0 flex-1 basis-48 space-y-0.5">
            <div className="text-13 font-medium text-text [overflow-wrap:anywhere]">{row.name}</div>
            <div className="text-12 text-dim break-keep [overflow-wrap:anywhere]">{row.detail}</div>
            {row.place && <div className="font-mono text-12 text-dim break-all">{row.place}</div>}
          </div>
          <div className="ml-auto flex shrink-0 items-center gap-3">
            <time dateTime={new Date(row.created).toISOString()} className="text-12 text-dim">{formatLocaleDate(row.created, locale)}</time>
            <Button size="24" className="touch-hit" aria-label={t("access.revoke.aria", { name: row.name })} disabled={busy !== ""} onClick={() => onRevoke(row)}>
              {t("access.revoke")}
            </Button>
          </div>
        </li>
      ))}
    </ul>
  );
}

export function ProjectAccess({ project, read }: { project: Pick<Project, "id">; read: ReturnType<typeof useProjectAccess> }) {
  const { t } = useT();
  const { data, error, again } = read;
  const providers = useAppStore((s) => s.providers);
  const sessions = useAppStore((s) => s.sessionsByKey);
  const [busy, setBusy] = useState("");
  const base = projectAccessPath(project.id);
  const section = useRef<HTMLElement>(null);
  const wanted = useUI((s) => s.projectSettingsPart === "access" && s.projectSettingsId === project.id);
  const ready = Boolean(data || error);
  useEffect(() => {
    // Opened from a card: the settings are long, and this part stands low in them.
    if (!wanted || !ready) return;
    section.current?.scrollIntoView({ block: "start" });
    section.current?.focus({ preventScroll: true });
  }, [wanted, ready]);

  const allowed: Row[] = (data?.access ?? []).map((a) => ({
    path: `${base}/${a.kind}/${encodeURIComponent(a.target)}`,
    name: a.name,
    detail: t(a.kind === "use" ? "access.use" : "access.send"),
    created: a.created,
  }));
  if (data?.unknown) {
    allowed.push({ path: `${base}/unknown/-`, name: t("access.unknown"), detail: t("access.unknown.detail"), created: data.unknown });
  }
  const earlier: Row[] = [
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

  async function revoke(row: Row) {
    if (busy) return;
    setBusy(row.path);
    try {
      await api(row.path, { method: "DELETE" });
      toast(t("access.revoked"), "success");
    } catch (err) {
      toast(t("access.revokeFailed"), "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusy("");
      again();
    }
  }

  return (
    <section ref={section} tabIndex={-1} aria-label={t("access.title")} data-project-access className="space-y-2 outline-none">
      <h4 className="text-13 font-semibold text-text">{t("access.title")}</h4>
      {!data && error ? (
        <div role="alert" className="flex flex-wrap items-center gap-2 text-12 text-danger">
          {t("access.failed")}
          <Button size="24" onClick={again}>{t("common.retry")}</Button>
        </div>
      ) : null}
      {data && allowed.length === 0 && <p className="text-12 text-dim break-keep">{t("access.empty")}</p>}
      {allowed.length > 0 && <AccessRows rows={allowed} busy={busy} onRevoke={(row) => void revoke(row)} />}
      {earlier.length > 0 && (
        <>
          <h5 className="pt-1 text-12 font-medium text-dim">{t("access.earlier")}</h5>
          <AccessRows rows={earlier} busy={busy} onRevoke={(row) => void revoke(row)} />
        </>
      )}
    </section>
  );
}
