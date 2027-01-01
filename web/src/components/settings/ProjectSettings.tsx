// A Project's settings. The Daemon keeps them, so they hold for every device
// that is connected.
import { useState } from "react";
import { FolderX } from "lucide-react";
import { GITHUB_HOSTS } from "../../lib/github-host";
import { pendingTrust } from "../../lib/project-trust";
import { PROJECT_PARTS, type ProjectPart } from "../../lib/settings-parts";
import type { Project } from "../../lib/types";
import { useT } from "../../lib/use-t";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { Button, EmptyState } from "../../ui/primitives";
import { ProjectBasics } from "./ProjectBasics";
import { ProjectCommands } from "./ProjectCommands";
import { ProjectGitHub } from "./ProjectGitHub";
import { ProjectPaths } from "./ProjectPaths";
import { ProjectPermissions } from "./ProjectPermissions";
import { ProjectRemoval } from "./ProjectRemoval";
import { ProjectSettingsSaver } from "./project-settings-save";
import { SettingsFrame } from "./SettingsFrame";

export function ProjectSettings() {
  const { t } = useT();
  const { id, part } = useUI((s) => s.projectShown);
  const project = useAppStore((s) => s.projects.find((p) => p.id === id));
  // What is being changed stays with the Project it was opened for.
  if (project) return <Settings key={id} project={project} shown={part} />;
  return (
    <EmptyState
      icon={<FolderX size={18} aria-hidden />}
      title={t("project.gone")}
      description={t("project.gone.detail")}
      action={<Button size="32" variant="primary" className="touch-hit" onClick={() => useUI.getState().openOverview()}>{t("nav.overview")}</Button>}
    />
  );
}

function Settings({ project, shown }: { project: Project; shown: ProjectPart | "" }) {
  const { t } = useT();
  const features = useAppStore((s) => s.features);
  const providers = useAppStore((s) => s.providers);
  const [saver] = useState(() => new ProjectSettingsSaver(project.id));
  const questions = pendingTrust(features, project, providers);
  const parts = PROJECT_PARTS.filter((id) => id !== "github" || features.includes(GITHUB_HOSTS)).map((id) => ({
    id,
    title: t(`project.part.${id}`),
    about: t(`project.part.${id}.about`),
    waits: id === "access" && questions.length > 0 ? t("project.trust.waits") : undefined,
  }));

  function content(part: ProjectPart) {
    switch (part) {
      case "basic": return <ProjectBasics project={project} saver={saver} />;
      case "paths": return <ProjectPaths project={project} />;
      case "access": return <ProjectPermissions project={project} questions={questions} />;
      case "commands": return <ProjectCommands project={project.id} />;
      case "github": return <ProjectGitHub project={project} />;
      case "remove": return <ProjectRemoval project={project} />;
    }
  }

  return (
    <SettingsFrame
      name={`project:${project.id}`}
      title={project.name}
      holds={t("project.holds")}
      parts={parts}
      shown={shown}
      onShow={(part) => useUI.getState().openProjectSettings(project.id, part)}
    >
      {content}
    </SettingsFrame>
  );
}
