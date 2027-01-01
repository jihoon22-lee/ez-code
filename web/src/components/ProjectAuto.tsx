// "묻지 않고 진행": the agents of a Project go on without asking. The user turns
// it on in the dialog here, which says what that lets happen; every way to it
// opens this one (internal/ade/project_auto.go).
import { useEffect, useState } from "react";
import { api, ApiError } from "../lib/api";
import { modeName } from "../lib/provider-protocols";
import type { Project, ProjectAuto, Provider } from "../lib/types";
import { useRead } from "../lib/use-read";
import { useT } from "../lib/use-t";
import { streamBus, useAppStore } from "../store/app-store";
import { asksInMode, projectPath, stopAuto } from "../store/project-auto";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { DialogActions, Modal } from "../ui/dialog";
import { FormError } from "../ui/form";
import { Button, Switch } from "../ui/primitives";

/** What the switch would let happen now. It is read again when a permission, a request or a name changes, on another device too. */
function useProjectAuto(project: string) {
  const revision = useAppStore((s) => JSON.stringify([
    s.projects.map((p) => [p.id, p.name, p.auto]),
    s.attention.flatMap((a) => (a.project === project ? [a.id, a.version, a.status] : [])),
  ]));
  const path = `${projectPath(project)}/auto`;
  const read = useRead(path, revision, (signal) => api<ProjectAuto>(path, { signal }));
  const { again } = read;
  useEffect(() => {
    const changed = streamBus.onBoundary((e) => { if (e.project === project) again(); });
    const resync = streamBus.onResync(again);
    return () => { changed(); resync(); };
  }, [project, again]);
  return read;
}

export function ProjectAutoDialog() {
  const id = useUI((s) => s.autoProjectId);
  const project = useAppStore((s) => s.projects.find((p) => p.id === id));
  return project ? <Question key={project.id} project={project} /> : null;
}

function Question({ project }: { project: Project }) {
  const { t } = useT();
  const { data, error, again } = useProjectAuto(project.id);
  const [unknown, setUnknown] = useState(true);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState("");
  const waiting = data ? data.waiting + (unknown ? data.waitingUnknown : 0) : 0;
  const close = () => useUI.getState().askAuto(null);

  async function turnOn() {
    if (!data || busy) return;
    setBusy(true);
    setFailed("");
    try {
      const body = { auto: true, ...(!data.unknown && unknown && { autoUnknown: true }) };
      await api(projectPath(project.id), { method: "PATCH", body });
      toast(t("auto.started", { name: project.name }), "success");
      close();
    } catch (err) {
      setFailed(err instanceof ApiError && err.message || t("auto.failed"));
      setBusy(false);
    }
  }

  return (
    <Modal open onOpenChange={(open) => { if (!open && !busy) close(); }} title={t("auto.ask", { name: project.name })}>
      <div data-project-auto className="space-y-3 text-13 leading-relaxed text-text break-keep [overflow-wrap:anywhere]">
        <p>{t("auto.scope")}</p>
        {data && data.allowed.length > 0 && (
          <p>{t("auto.allowed", { names: data.allowed.map((p) => t("approval.quoted", { name: p.name })).join(", ") })}</p>
        )}
        <p>{t("auto.keeps")}</p>
        {data && data.silent.length > 0 && <p>{t("auto.silent", { names: data.silent.map((p) => p.name).join(", ") })}</p>}
        {data && !data.unknown && (
          <label className="flex cursor-pointer items-start gap-2">
            <input
              type="checkbox"
              checked={unknown}
              disabled={busy}
              onChange={(e) => setUnknown(e.target.checked)}
              className="mt-1 shrink-0 accent-accent"
            />
            <span>
              {t("auto.unknown")}
              <span className="block text-12 text-dim">{t(unknown ? "auto.unknown.detail" : "auto.unknown.asks")}</span>
            </span>
          </label>
        )}
        <p aria-live="polite" className="empty:hidden">{waiting > 0 && t("auto.waiting", { count: waiting })}</p>
        {!data && error ? (
          <div role="alert" className="flex flex-wrap items-center gap-2 text-danger">
            {t("auto.unread")}
            <Button size="24" className="touch-hit" onClick={again}>{t("common.retry")}</Button>
          </div>
        ) : null}
        <FormError>{failed}</FormError>
        <DialogActions>
          <Button size="32" variant="ghost" className="touch-hit" disabled={busy} onClick={close}>{t("common.cancel")}</Button>
          <Button size="32" variant="primary" className="touch-hit" disabled={busy || !data} onClick={() => void turnOn()}>{t("auto.on")}</Button>
        </DialogActions>
      </div>
    </Modal>
  );
}

/** The switch in the settings of the Project. unknown says that commands of which nobody can tell the folder are allowed too. */
export function ProjectAutoSwitch({ project, unknown }: { project: Pick<Project, "id">; unknown?: boolean }) {
  const { t } = useT();
  const live = useAppStore((s) => s.projects.find((p) => p.id === project.id));
  const [busy, setBusy] = useState(false);
  if (!live) return null;
  const on = live.auto === true;
  return (
    <Switch
      label={t("auto.title")}
      description={!on ? t("auto.off.detail") : unknown === false ? `${t("auto.on.detail")} ${t("auto.unknown.asks")}` : t("auto.on.detail")}
      checked={on}
      disabled={busy}
      onChange={(next) => {
        if (next) return useUI.getState().askAuto(live.id);
        setBusy(true);
        void stopAuto(live, t).finally(() => setBusy(false));
      }}
    />
  );
}

/** Whether a run at a set time waits for approvals. Nobody may be there to give them. */
export function ScheduledApprovals({ project, provider, mode }: { project: string; provider?: Provider; mode: string }) {
  const { t } = useT();
  const known = useAppStore((s) => s.projects.find((p) => p.id === project));
  const runs = mode || provider?.agents[0] || "";
  if (!known) return null;
  return (
    <div data-scheduled-approvals className="flex flex-wrap items-center gap-x-2 gap-y-1 text-12 text-dim break-keep">
      <span className="min-w-0 flex-1 basis-60">
        {t(!known.auto ? "auto.schedule.asks" : asksInMode(provider, runs) ? "auto.schedule.mode" : "auto.schedule.goes", { mode: modeName(provider, runs) })}
      </span>
      {!known.auto && (
        <Button size="24" variant="ghost" className="touch-hit" onClick={() => useUI.getState().askAuto(known.id)}>{t("auto.title")}…</Button>
      )}
    </div>
  );
}
