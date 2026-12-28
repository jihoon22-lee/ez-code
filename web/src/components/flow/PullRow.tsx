// The pull request of the Workspace's branch: none yet, open, merged or closed.
import type { ReactNode } from "react";
import { ExternalLink, GitPullRequest, RefreshCw, Upload } from "lucide-react";
import { api } from "../../lib/api";
import { githubHost, PUBLIC_GITHUB } from "../../lib/github-host";
import { readyPull, type PullRepository, type PullRequest, type PullView, type WorkspaceFlow } from "../../lib/flow";
import type { Project } from "../../lib/types";
import { pullsArrived } from "../../store/flow";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { Ago } from "../../ui/elapsed";
import { Badge, IconButton } from "../../ui/primitives";
import { gitOperations } from "../tools/git-panel-state";
import { goneOn, problemText } from "./flow-words";
import { FlowRow, StepButton } from "./FlowRow";
import type { AskedPull } from "./use-asked-pull";
import { useStep } from "./use-step";

interface Props {
  workspace: string;
  project: string;
  task?: string;
  flow: WorkspaceFlow;
  repository?: PullRepository;
  view?: PullView;
  asking: AskedPull;
}

export function PullRow({ workspace, project, task, flow, repository, view, asking }: Props) {
  const [busy, step] = useStep(workspace, true);
  const make = (primary: boolean) => (
    <StepButton primary={primary} onClick={() => useUI.getState().setFlowDialog({ kind: "pull", workspace, task })}>
      <GitPullRequest size={12} aria-hidden /> PR 만들기
    </StepButton>
  );
  const work = Boolean(flow.changed.files || flow.ahead);

  if (!flow.repository) return <Quiet>origin이 GitHub 저장소가 아니어서 PR을 만들 수 없습니다.</Quiet>;
  if (!flow.branch) return <Quiet>체크아웃한 브랜치가 없어 PR을 만들 수 없습니다.</Quiet>;
  if (!flow.login) {
    return (
      <FlowRow
        name="PR"
        mark="none"
        actions={
          <>
            {work && make(false)}
            <StepButton disabled={Boolean(busy)} onClick={() => void step("login", "GitHub 연결을 켜지 못했습니다", () => connect(project, githubHost(flow.repository)))}>
              연결 켜기
            </StepButton>
          </>
        }
      >
        <p>GitHub 연결이 꺼져 있습니다.</p>
        <p className="text-[12px]">켜거나 PR을 만들면 ez-code가 {githubHost(flow.repository)}의 gh 로그인으로 PR과 CI를 자동 조회합니다.</p>
      </FlowRow>
    );
  }

  const problem = asking.trouble || (repository ? problemText(repository) : "");
  const pull = view?.pull;
  const read = view?.read || repository?.read;
  const footer = (
    <p className="-my-1 flex flex-wrap items-center gap-x-1 text-[12px]">
      {read ? (
        <span>
          GitHub 확인 <Ago at={read} />
        </span>
      ) : null}
      <IconButton
        aria-label="GitHub에서 새로고침"
        title="GitHub에서 새로고침"
        className="h-6 w-6"
        disabled={asking.busy || Boolean(busy)}
        onClick={asking.refresh}
      >
        <RefreshCw size={12} aria-hidden className={asking.busy ? "animate-spin motion-reduce:animate-none" : undefined} />
      </IconButton>
    </p>
  );
  const said = problem && <p className="text-warning">{problem}</p>;

  if (!pull) {
    const known = Boolean(view?.read);
    return (
      <FlowRow name="PR" mark={problem ? "look" : "none"} actions={known && work && make(true)}>
        {known ? <p>아직 PR이 없습니다.</p> : !problem && <p role="status">GitHub에서 확인하는 중…</p>}
        {said}
        {(known || problem) && footer}
      </FlowRow>
    );
  }

  const open = pull.state === "open";
  const newer = !open && goneOn(flow, pull);
  const unpushed = open ? (flow.unpushed ?? 0) : 0;
  return (
    <FlowRow
      name="PR"
      mark={problem ? "look" : pull.state === "merged" ? "ok" : pull.state === "closed" || unpushed ? "look" : pull.draft ? "none" : "ok"}
      actions={
        <>
          {unpushed > 0 && (
            <StepButton disabled={Boolean(busy)} onClick={() => void step("push", "커밋을 올리지 못했습니다", () => push(workspace))}>
              <Upload size={12} aria-hidden /> {busy === "push" ? "올리는 중…" : "올리기"}
            </StepButton>
          )}
          {open && pull.draft && (
            <StepButton
              disabled={Boolean(busy)}
              onClick={() =>
                void step("ready", "검토 준비로 바꾸지 못했습니다", async () => {
                  pullsArrived(await readyPull(workspace, pull.number, pull.repository));
                })
              }
            >
              검토 준비 완료
            </StepButton>
          )}
          {(pull.state === "closed" || newer) && work && make(false)}
        </>
      }
    >
      <PullName pull={pull} />
      {unpushed > 0 && <p>올리지 않은 커밋 {unpushed}개</p>}
      {newer && pull.state === "merged" && <p>병합한 뒤 이 작업 경로에 바뀐 내용이 있습니다.</p>}
      {said}
      {footer}
    </FlowRow>
  );
}

function Quiet({ children }: { children: ReactNode }) {
  return (
    <FlowRow name="PR" mark="none">
      {children}
    </FlowRow>
  );
}

function PullName({ pull }: { pull: PullRequest }) {
  const state = pull.state === "merged" ? "병합됨" : pull.state === "closed" ? "닫힘" : pull.draft ? "초안" : "열림";
  return (
    <p className="flex flex-wrap items-center gap-x-2 gap-y-1">
      <a
        href={pull.url}
        target="_blank"
        rel="noopener noreferrer"
        title={`${pull.title} (GitHub에서 열기)`}
        data-native-menu=""
        className="touch-hit inline-flex min-w-0 max-w-full items-center gap-1.5 text-text hover:underline"
      >
        <span className="shrink-0 tabular-nums">#{pull.number}</span>
        <span className="min-w-0 truncate">{pull.title}</span>
        <ExternalLink size={11} className="shrink-0 text-faint" aria-hidden />
      </a>
      <Badge>{state}</Badge>
    </p>
  );
}

async function connect(project: string, host: string) {
  await api<Project>(`/api/projects/${encodeURIComponent(project)}`, { method: "PATCH", body: { githubLogin: true, ...(host !== PUBLIC_GITHUB && { githubHost: host }) } });
}

/** The same push as in the Git panel: one at a time, wherever it was begun. */
async function push(workspace: string) {
  await gitOperations.run(workspace, "push", async () => {
    await api(`/api/workspaces/${encodeURIComponent(workspace)}/git/remote`, { method: "POST", body: { action: "push" } });
    toast("커밋을 origin에 올렸습니다", "success");
  });
}
