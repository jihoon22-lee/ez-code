// "Git Hook 실행": a commit or a push from ez-code runs the hooks of the
// repository. The user turns it on in the dialog here, which says what that lets
// happen. A push that would go past a hook asks in it too, and goes on with the
// answer (internal/ade/hook_runs.go).
import { useEffect, useState, type ReactNode } from "react";
import { ApiError } from "../lib/api";
import type { Project } from "../lib/types";
import { useT } from "../lib/use-t";
import { useAppStore } from "../store/app-store";
import { setGitHooks } from "../store/project-actions";
import { toast } from "../store/toast-store";
import type { HooksQuestion } from "../store/ui/dialogs";
import { useUI } from "../store/ui-store";
import { DialogActions, Modal } from "../ui/dialog";
import { FormError } from "../ui/form";
import { Button, Switch } from "../ui/primitives";
import { useSettled } from "./approval/use-approval-keys";

const close = () => useUI.getState().askHooks(null);

export function ProjectHooksDialog() {
  const question = useUI((s) => s.hooksQuestion);
  const project = useAppStore((s) => s.projects.find((p) => p.id === question?.project));
  // What waits for the answer is not to wait for ever.
  const gone = question !== null && !project;
  useEffect(() => {
    if (gone) close();
  }, [gone]);
  return question && project ? <Question key={`${project.id} ${question.push?.workspace ?? ""}`} project={project} push={question.push} /> : null;
}

function Question({ project, push }: { project: Project; push: HooksQuestion["push"] }) {
  const { t } = useT();
  const { name } = project;
  // It is opened by an answer, when a second click for the button before may be on its way.
  const settled = useSettled("shown");
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState("");

  async function turnOn() {
    if (busy || !settled) return;
    setBusy(true);
    setFailed("");
    try {
      await setGitHooks(project.id, true);
      toast(t("hooks.started", { name }), "success");
      push?.go("on");
      close();
    } catch (err) {
      setFailed((err instanceof ApiError && err.message) || t("hooks.failed"));
      setBusy(false);
    }
  }
  function skip() {
    if (!settled) return;
    push?.go("skip");
    close();
  }

  const means = (
    <>
      <p>{t("hooks.scope")}</p>
      <p>{t("hooks.filters")}</p>
      <p>{t("hooks.changes")}</p>
    </>
  );
  return (
    <Modal open onOpenChange={(open) => !open && !busy && close()} title={push ? t("hooks.push.ask") : t("hooks.ask", { name })}>
      <div data-project-hooks={push ? "push" : "switch"} className="space-y-3 text-13 leading-relaxed text-text [overflow-wrap:anywhere]">
        {push ? (
          <>
            <p>{t("hooks.push.found", { name })}</p>
            <Way name={t("hooks.push.on")}>
              <p>{t("hooks.push.on.detail", { name })}</p>
              {means}
            </Way>
            <Way name={t("hooks.push.skip")}>
              <p>{t("hooks.push.skip.detail")}</p>
            </Way>
          </>
        ) : (
          means
        )}
        <FormError>{failed}</FormError>
        <DialogActions>
          <Button variant="ghost" disabled={busy} onClick={close}>
            {t("common.cancel")}
          </Button>
          {push && (
            <Button disabled={busy} onClick={skip}>
              {t("hooks.push.skip")}
            </Button>
          )}
          <Button variant="primary" disabled={busy} onClick={() => void turnOn()}>
            {t(push ? "hooks.push.on" : "hooks.on")}
          </Button>
        </DialogActions>
      </div>
    </Modal>
  );
}

/** What one of the buttons below does. */
function Way({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div className="space-y-1">
      <p className="font-semibold">{name}</p>
      <div className="space-y-1 text-dim">{children}</div>
    </div>
  );
}

/** The switch in the settings of the Project. */
export function ProjectHooksSwitch({ project }: { project: Pick<Project, "id"> }) {
  const { t } = useT();
  const live = useAppStore((s) => s.projects.find((p) => p.id === project.id));
  const [busy, setBusy] = useState(false);
  if (!live) return null;
  const { id, name, gitHooks = false } = live;

  async function turnOff() {
    setBusy(true);
    try {
      await setGitHooks(id, false);
      toast(t("hooks.stopped", { name }), "success");
    } catch (err) {
      toast(t("hooks.failed"), "error", err instanceof ApiError ? err.message : undefined);
    }
    setBusy(false);
  }
  return (
    <Switch
      label={t("hooks.title")}
      description={t(gitHooks ? "hooks.on.detail" : "hooks.off.detail")}
      checked={gitHooks}
      disabled={busy}
      onChange={(next) => (next ? useUI.getState().askHooks({ project: id }) : void turnOff())}
    />
  );
}
