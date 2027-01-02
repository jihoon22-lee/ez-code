// What the agents of a Project do without asking: whether they ask at all,
// which other Projects they may use, what was allowed for good, and what the
// repository itself brings along.
import { BASIC_CHECK_HINT, projectScopeView } from "../../lib/project-boundary";
import type { TrustQuestion } from "../../lib/project-trust";
import type { BoundaryCheck, Project, Provider } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { ProjectAutoSwitch } from "../ProjectAuto";
import { CheckedPaths } from "../ProjectBoundary";
import { ProjectHooksSwitch } from "../ProjectHooks";
import { ProjectTrustNotice } from "../ProjectTrust";
import { useProjectAccess } from "../use-project-access";
import { ProjectAccess } from "./ProjectAccess";
import { RepositoryTrust } from "./RepositoryTrust";
import { SavedCommands } from "./SavedCommands";
import { Group, Row } from "./SettingsFrame";

export function ProjectPermissions({ project, questions }: { project: Project; questions: TrustQuestion[] }) {
  const read = useProjectAccess(project.id);
  return (
    <>
      {questions.length > 0 && (
        <div className="space-y-3">
          {questions.map((question) => <ProjectTrustNotice key={question} project={project} question={question} />)}
        </div>
      )}
      <Group>
        <div className="px-3.5 py-3">
          <ProjectAutoSwitch project={project} unknown={read.data && read.data.unknown > 0} />
        </div>
        <div className="px-3.5 py-3">
          <ProjectHooksSwitch project={project} />
        </div>
      </Group>
      <ProjectAccess project={project} read={read} />
      <SavedCommands project={project} />
      <RepositoryTrust project={project} />
      <BoundaryChecks project={project} checks={read.data?.checks ?? []} />
    </>
  );
}

/** How the folders of a request are told in each folder of the Project, and what one can do where that goes by the text alone. */
function BoundaryChecks({ project, checks }: { project: Project; checks: BoundaryCheck[] }) {
  const providers = useAppStore((s) => s.providers);
  const known = providers.flatMap((provider) => {
    const check = checks.find((c) => c.provider === provider.id);
    const view = provider.lifecycle === "running" ? projectScopeView(provider) : null;
    const gap = view?.state === "applied" ? null : view;
    return check || gap ? [{ provider, check, gap }] : [];
  });
  if (known.length === 0) return null;
  return (
    <Group title="다른 프로젝트인지 알아내는 방법" data-boundary="checks">
      {known.map(({ provider, check, gap }) => (
        <Row key={provider.id} title={provider.name} detail={<Checked project={project} provider={provider} check={check} gap={gap} />} />
      ))}
    </Group>
  );
}

function Checked({ project, provider, check, gap }: {
  project: Project;
  provider: Provider;
  check?: BoundaryCheck;
  /** What of the boundary's rules does not hold at this Provider. */
  gap: ReturnType<typeof projectScopeView>;
}) {
  const counts = check && [
    check.active > 0 && `정밀 검사 ${check.active}곳`,
    check.basic > 0 && `기본 검사 ${check.basic}곳`,
    check.pending > 0 && `첫 실행 때 확인 ${check.pending}곳`,
  ].filter(Boolean).join(" · ");
  // Which folder is which is worth a line each only where they differ, or one is not told of.
  const states = new Set(project.workspaces.map((ws) => check?.locations?.[ws.id]));
  return (
    <>
      {counts && <span className="block">{counts}</span>}
      {check?.locations && (states.size > 1 || states.has(undefined)) && <CheckedPaths check={check} project={project} />}
      {check && check.basic > 0 && (
        <span className="block">
          {BASIC_CHECK_HINT}
          {provider.pluginPolicy === "disabled" && !provider.boundaryPlugin &&
            " Provider 편집에서 ‘프로젝트 경계 검사만 켜기’를 선택하고 재시작하면 실제로 쓰는 폴더로 구분합니다."}
        </span>
      )}
      {gap && (
        <span className="block text-warning" data-scope={gap.state}>
          {unpinned(provider, gap.state) ? "배포 파일 자동 검증 대상 외" : `프로젝트 경계 규칙 ${gap.label}`}
          {gap.reason && ` · ${gap.reason}`}
        </span>
      )}
    </>
  );
}

/** Whether only the file of this OpenCode was never checked, not the rules in it. */
function unpinned(provider: Provider, state: string) {
  return provider.protocol === "v2" && state === "unverified" &&
    !provider.capabilities.verifiedDistribution && !provider.compatibility?.securityTrusted;
}
