import { FolderGit2, FolderPlus, Loader2, Server } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { mergeDraft } from "../lib/draft-merge";
import { newSessionDraftKey, writeDraft } from "../lib/new-session-draft";
import { blockingTrust } from "../lib/project-trust";
import { textUsage } from "../lib/prompt-limits";
import { onlineProviders, settleChoice, type SessionChoice } from "../lib/session-choice";
import { isImeEnter } from "../lib/shortcuts";
import { cn } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { startSession, useLaunch, type Start } from "../store/launches";
import { useUI } from "../store/ui-store";
import { afterMenu } from "../ui/action-menu";
import { EzMark } from "../ui/brand";
import { FormError } from "../ui/form";
import { Button } from "../ui/primitives";
import { BARE_BUTTON } from "./composer/bare-button";
import { useFieldHeight } from "./composer/use-field-height";
import { StartChoices } from "./draft/StartChoices";
import { StartPlace } from "./draft/StartPlace";
import { ProjectTrustNotice } from "./ProjectTrust";

const STARTER_PROMPTS = [
  "이 프로젝트의 핵심 구조와 진입점을 요약해 줘",
  "최근 Git 변경 사항을 검토하고 잠재적 버그가 있는지 확인해 줘",
  "테스트를 실행하고 실패하는 항목이 있다면 원인을 분석해 줘",
  "코드 품질과 성능 측면에서 가장 효과적인 개선점을 제안해 줘",
];
const PLACEHOLDER = "작업을 지시하세요… (Enter로 즉시 세션 시작, Shift+Enter 줄바꿈)";

/** Where a new session starts from. Opened for a Project or a folder, it begins anew. */
export function DraftSessionPane() {
  return <NewSession key={useUI((s) => s.draftRound)} />;
}

/** Whether a screen that is opened for a folder, or else for a Project, is the one of this start. */
const isFor = (start: Start | undefined, project: string, workspace: string) =>
  start && (workspace ? workspace === start.workspace : !project || project === start.project);

function NewSession() {
  const projects = useAppStore((s) => s.projects);
  const providers = useAppStore((s) => s.providers);
  const features = useAppStore((s) => s.features);
  const opened = useUI((s) => s.draftProjectId);
  // Kept with the drafts, not in this component: leaving the screen, another
  // tab or a reload must not lose what was typed.
  const draftKey = newSessionDraftKey(opened);
  const text = useUI((s) => s.drafts[draftKey] ?? "");
  const setText = (next: string) => writeDraft(useUI, draftKey, next);
  const launch = useLaunch(draftKey);
  const { busy } = launch;

  // What is being started from here is still chosen, and so is what could not
  // be, unless the screen was opened for another place since.
  const [first] = useState(launch);
  const [before] = useState(() => (first.busy || isFor(first.start, opened, useUI.getState().draftWorkspaceId) ? first.start : undefined));
  const problem = before || launch !== first ? launch.problem : undefined;
  const [projectId, setProjectId] = useState(before?.project ?? opened);
  const [picked, setPicked] = useState<Partial<SessionChoice>>(() =>
    before
      ? { workspace: before.workspace, provider: before.provider.id, model: before.model, agent: before.agent, variant: before.variant }
      : { workspace: useUI.getState().draftWorkspaceId },
  );
  const [preset, setPreset] = useState(before?.preset ?? "");
  const [worktree, setWorktree] = useState(Boolean(before?.worktree));
  const [branch, setBranch] = useState(before?.worktree?.branch ?? "");

  // A text was put into the field meanwhile. It is about the Project that the
  // screen was opened for, whichever was chosen since.
  const asked = useUI((s) => s.draftAsked);
  const [followed, setFollowed] = useState(asked);
  if (followed !== asked) {
    setFollowed(asked);
    if (asked.caret !== undefined && projectId !== opened && !busy) {
      setProjectId(opened);
      setPicked((now) => ({ ...now, workspace: useUI.getState().draftWorkspaceId }));
    }
  }

  const online = useMemo(() => onlineProviders(providers), [providers]);
  const project = projects.find((p) => p.id === projectId) ?? projects[0];
  const choice = useMemo(() => project && settleChoice(project, online, picked), [project, online, picked]);
  const provider = online.find((p) => p.id === choice?.provider);
  const workspace = project?.workspaces.find((w) => w.id === choice?.workspace);
  const own = worktree && Boolean(workspace?.branch);

  const field = useRef<HTMLTextAreaElement>(null);
  useFieldHeight(field, text, PLACEHOLDER);
  useEffect(
    // Asked for from a menu, the field gets the focus once that has closed.
    () => afterMenu(() => {
      const el = field.current;
      if (!el) return;
      if (asked.caret !== undefined) {
        el.setSelectionRange(asked.caret, asked.caret);
        // The browser shows the caret of a field that gets the focus, not of one that has it.
        el.blur();
      }
      el.focus();
    })(),
    [asked],
  );

  // Asked of the chosen Project and Provider: a Provider that reads no
  // project config starts sessions in an untrusted Project as before, and the
  // choices stay usable so the user can switch.
  const untrusted = blockingTrust(features, projects, project, choice?.workspace, provider, providers);
  const closed = busy || Boolean(untrusted);
  // The queue takes the message of a Worktree that is prepared first.
  const usage = textUsage(text.trim(), own);
  const ready = !closed && !usage.over && Boolean(text.trim());

  function start(prompt: string) {
    if (closed || !project || !choice || !provider || textUsage(prompt, own).over) return;
    void startSession(opened, {
      project: project.id,
      workspace: choice.workspace,
      worktree: own ? { branch: branch.trim() || undefined } : undefined,
      provider: { id: provider.id, epoch: provider.epoch, storageScope: provider.storageScope ?? "" },
      model: choice.model,
      agent: choice.agent,
      variant: choice.variant,
      preset,
      prompt,
    });
  }

  if (!project) {
    return (
      <Missing icon={<EzMark size={36} />} title="첫 프로젝트를 등록해 보세요" says="로컬 폴더나 Git 저장소를 등록하면 바로 프롬프트를 입력해 에이전트 세션을 시작할 수 있습니다.">
        <Button variant="primary" size="36" onClick={() => useUI.getState().setAddProjectOpen(true)}>
          <FolderPlus size={15} /> 프로젝트 등록
        </Button>
      </Missing>
    );
  }
  if (!choice || !provider) {
    return (
      <Missing icon={<Server size={28} className="text-warning" />} title="실행 중인 Provider가 없습니다" says="세션을 시작하려면 먼저 Provider 관리에서 Provider를 시작하거나 새로 등록하세요.">
        <Button variant="primary" size="36" onClick={() => useUI.getState().openProviders()}>
          Provider 관리 열기
        </Button>
      </Missing>
    );
  }

  return (
    <div className="h-full overflow-y-auto flex flex-col items-center px-4 sm:px-6 py-8">
      <div className="my-auto w-full max-w-[740px] space-y-5">
        <div className="text-center space-y-2">
          <div className="inline-flex items-center justify-center">
            <EzMark size={32} />
          </div>
          <h1 className="text-20 font-semibold tracking-tight text-text">무엇을 함께 작업할까요?</h1>
        </div>

        {untrusted && <ProjectTrustNotice {...untrusted} />}

        <div className="space-y-2">
          <StartPlace
            projects={projects}
            project={project}
            workspace={workspace}
            worktree={worktree}
            branch={branch}
            disabled={busy}
            onProject={setProjectId}
            onWorkspace={(id) => setPicked((now) => ({ ...now, workspace: id }))}
            onWorktree={setWorktree}
            onBranch={setBranch}
          />
          <div className="rounded-xl bg-panel border border-border2 focus-within:border-accent/70 transition-colors">
            <textarea
              ref={field}
              rows={3}
              autoFocus
              value={text}
              onChange={(e) => setText(e.target.value)}
              onKeyDown={(e) => {
                if (isImeEnter(e) || e.key !== "Enter" || e.shiftKey) return;
                e.preventDefault();
                if (text.trim()) start(text.trim());
              }}
              placeholder={PLACEHOLDER}
              aria-label="새 세션 첫 프롬프트"
              disabled={Boolean(untrusted)}
              // Not disabled meanwhile: the focus is still here if it does not come about.
              readOnly={busy}
              className="block w-full resize-none bg-transparent px-3 pt-3 pb-1 text-14 leading-relaxed text-text read-only:text-dim placeholder:text-faint outline-none"
            />
            {usage.hint && (
              <p role="status" className={cn("px-3 pb-1 text-12", usage.over ? "text-danger" : "text-dim")}>
                {usage.hint}
              </p>
            )}
            <div className="flex flex-wrap items-center gap-x-1 gap-y-2 touch:gap-y-[12px] p-1.5">
              <StartChoices
                providers={online}
                choice={choice}
                preset={preset}
                auto={Boolean(project.auto)}
                disabled={busy}
                onPick={(found) => setPicked((now) => ({ ...now, ...found }))}
                onPreset={setPreset}
              />
              <div className="ml-auto flex items-center gap-1.5">
                <button
                  type="button"
                  disabled={Boolean(untrusted)}
                  aria-disabled={busy || undefined}
                  onClick={() => start("")}
                  className={cn(BARE_BUTTON, "px-2 whitespace-nowrap aria-disabled:opacity-45 aria-disabled:cursor-not-allowed")}
                >
                  빈 세션 열기
                </button>
                <button
                  type="button"
                  disabled={!ready && !busy}
                  aria-disabled={busy || undefined}
                  onClick={() => start(text.trim())}
                  aria-label="세션 시작 및 전송"
                  title="시작 (Enter)"
                  className={cn(
                    "touch-hit h-32px min-w-[56px] inline-flex items-center justify-center rounded-md border px-3 text-13 font-medium cursor-pointer disabled:cursor-not-allowed aria-disabled:cursor-progress",
                    ready || busy ? "border-transparent bg-accent text-accent-fg hover:opacity-90" : "border-border text-dim",
                  )}
                >
                  {busy ? <Loader2 size={15} aria-hidden className="animate-spin" /> : "시작"}
                </button>
              </div>
            </div>
          </div>
          {busy && own && (
            <p role="status" className="px-3 text-12 text-dim">
              Worktree를 만들어 세션을 여는 중입니다. 다른 화면을 봐도 계속됩니다.
            </p>
          )}
          <FormError>
            {problem && (
              <>
                {problem.text}
                {problem.worktrees && (
                  <span className="mt-2 block">
                    <Button size="24" onClick={() => useUI.getState().setFlowDialog({ kind: "worktrees", project: project.id })}>
                      <FolderGit2 size={12} aria-hidden /> Worktree 목록 보기
                    </Button>
                  </span>
                )}
              </>
            )}
          </FormError>
        </div>

        <div>
          <h2 className="px-3 pb-1 text-12 font-medium text-faint">빠르게 시작하기</h2>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-x-2">
            {STARTER_PROMPTS.map((prompt) => (
              <button
                key={prompt}
                type="button"
                disabled={closed}
                onClick={() => {
                  // Added after what was typed, never in its place.
                  setText(mergeDraft(text, prompt));
                  field.current?.focus();
                }}
                className="min-h-32px touch:min-h-[44px] rounded-md px-3 py-1.5 text-left text-13 text-dim hover:bg-panel2 hover:text-text transition-colors cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed"
              >
                {prompt}
              </button>
            ))}
          </div>
        </div>
      </div>
    </div>
  );
}

/** What has to be there before a session can start. */
function Missing({ icon, title, says, children }: { icon: React.ReactNode; title: string; says: string; children: React.ReactNode }) {
  return (
    <div className="h-full flex items-center justify-center px-6 py-10">
      <div className="max-w-md w-full text-center space-y-4">
        <div className="inline-flex justify-center">{icon}</div>
        <div className="space-y-1.5">
          <h1 className="text-20 font-semibold tracking-tight text-text">{title}</h1>
          <p className="text-13 text-dim leading-relaxed">{says}</p>
        </div>
        {children}
      </div>
    </div>
  );
}
