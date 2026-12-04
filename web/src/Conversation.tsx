import { lazy, Suspense, useLayoutEffect, useRef, useState } from "react";
import {
  Activity,
  ArrowLeft,
  ArrowRight,
  ArrowUp,
  Bell,
  Cpu, ListTree,
  FolderGit2,
  MessageSquare,
  Square,
  X,
} from "lucide-react";
import {useWorkflows} from "./use-session-workflows";
import {useGeneratedEntries} from "./use-session-surfaces";
import { useConversationHistory } from "./ConversationHistory";
import { SessionExecution,useExecution } from "./Execution";
import type { ConversationEvents } from "./ConversationEvents";
import { LastObserved } from "./ProviderSettings";
import {
  running,
  sessionConnection,
  useStore,
  type Provider,
  type Session,
  type Workspace,
} from "./state";
import { ComposerTools } from "./ComposerTools";
import { usePromptComposer } from "./use-prompt-composer";
import "./conversation.css";

const ConversationHistory = lazy(()=>import("./ConversationTranscript").then(m=>({default:m.ConversationHistory})));
const Surface = lazy(() =>
  import("./Surface").then((m) => ({ default: m.Surface })),
);

const QuickWorkflowMenu=lazy(()=>import("./Workflows").then(m=>({default:m.QuickWorkflowMenu})));
const SessionWorkflows = lazy(() =>
  import("./Workflows").then(({ SessionWorkflows }) => ({ default: SessionWorkflows })),
);
const TurnPlan = lazy(()=>import("./WorkInsights").then(m=>({default:m.InsightPanel})));
const SessionInsights = lazy(() => import("./WorkInsights").then(({ SessionInsights }) => ({ default: SessionInsights })));

export function Conversation({
  session,
  provider,
  workspace,
  projectName,
  events,
  connected,
  generation,
  taskTarget,
  back,
  openAttention,
  openProviderSettings,
  openWorkspaceTools,
  openWorkflowSession,
  newSession,
}: {
  session: Session;
  provider?: Provider;
  workspace?: Workspace;
  projectName?: string;
  events: ConversationEvents;
  connected: boolean;
  generation: string;
  taskTarget?: { id: string; epoch: string };
  back: () => void;
  openAttention: () => void;
  openProviderSettings: () => void;
  openWorkspaceTools?: (trigger: HTMLButtonElement) => void;
  openWorkflowSession: (key: string) => void;
  newSession: (provider: string) => void;
}) {
  const key = session.key;
  const [plan, setPlan] = useState<"todo"|"plan">();
  const toolsButton=useRef<HTMLButtonElement>(null);
  const [choices, setChoices] = useState(false);
  const [insights, showInsights] = useState(false);
  const scope = sessionConnection(useStore.getState(), key);
  const workflows=useWorkflows(events,key);
  const surfaces=useGeneratedEntries({session:key,scope,events});
  const history = useConversationHistory(
    key,
    scope,
    provider?.epoch ?? "",
    running(session.status),
    events,
  );
  const {
    current,
    setRefs,
    canPrompt,
    issue,
    attempt,
    mutate,
    editText, setFiles, attachFile,
    dismissIssue,
    stopChecking,
    checkReceipt,
  } = usePromptComposer(session, provider, scope, connected);
  const execution=useExecution(events,generation,key);
  const title = provider?.name ?? session.provider;

  const input = useRef<HTMLTextAreaElement>(null);
  useLayoutEffect(() => {
    const node = input.current;
    if (!node) return;
    function resize() {
      if (!node) return;
      node.style.height = "auto";
      node.style.height = node.scrollHeight + "px";
    }
    resize();
    const observer = new ResizeObserver((entries) => {
      const width = entries[0].contentRect.width;
      if (width === previousWidth) return;
      previousWidth = width;
      resize();
    });
    let previousWidth = node.clientWidth;
    observer.observe(node);
    return () => observer.disconnect();
  }, [current.text]);
  return (
    <section className="chat conversation" data-session-key={key}>
      <div className="conversation-context" role="region" aria-label="세션 정보 및 도구">
        <div className="chat-title">
          <button className="icon" onClick={back} aria-label="개요로 돌아가기">
            <ArrowLeft size={18} />
          </button>
          <div>
            <div className="eyebrow">
              <MessageSquare size={13} />
              {projectName ?? "세션"}
            </div>
            <h1>{session.title}</h1>
          </div>
          <div className="spacer" />
          <div className="surface-wrap">
            <Activity size={14} />
            <Suspense fallback="연결 중">
              <Surface
                key={`${generation}:${provider?.epoch}:${key}:${!!scope}`}
                id={key}
                revision={session.status + !!scope + connected}
              />
            </Suspense>
          </div>
        </div>
        <div className="chat-actions">
        {workspace && openWorkspaceTools && (
          <button
            type="button"
            ref={toolsButton} className="tools-trigger"
            title={workspace.directory}
            onClick={(event) => openWorkspaceTools(event.currentTarget)}
          >
            <FolderGit2 size={14} /> 작업 경로 도구
          </button>
        )}
        {!!(session.attention?.permissions || session.attention?.questions) && (
          <button
            className="attention-session-link"
            type="button"
            aria-haspopup="dialog"
            onClick={openAttention}
          >
            <Bell size={14} /> 세션 요청 보기
            <span>
              {(session.attention?.permissions ?? 0) +
                (session.attention?.questions ?? 0)}
              개
            </span>
          </button>
        )}
        <Suspense fallback={null}><QuickWorkflowMenu session={session} messages={history.data.messages} refresh={workflows.refresh}/></Suspense>
        <button type="button" aria-expanded={!!plan} onClick={()=>setPlan(plan?undefined:"todo")}>할 일·계획</button>
        {plan && <section className="turn-plan"><nav aria-label="세션 계획"><button type="button" onClick={()=>setPlan("todo")}>Native 할 일</button><button type="button" onClick={()=>setPlan("plan")}>작업 계획</button></nav>
          <Suspense fallback="불러오는 중"><TurnPlan key={scope+plan} owner={key} area="sessions" kind={plan} scope={scope} events={events}/></Suspense></section>}
        <details className="session-details" key={taskTarget?.id ?? "details"} open={taskTarget ? true : undefined}>
          <summary><ListTree size={14} />작업 내역</summary>
          <div className="session-details-body">
          {workspace && <code>{workspace.directory}</code>}
        <button type="button" className="attention-session-link" aria-expanded={insights}
          onClick={() => showInsights(!insights)}>세션 인사이트</button>
        {insights && <Suspense fallback="불러오는 중">
          <SessionInsights native={!!provider?.capabilities?.nativeInputs} key={generation + ":" + key} session={key} scope={scope} events={events} surfaces={surfaces} />
        </Suspense>}
        <Suspense fallback={null}>
          <SessionWorkflows session={session} data={workflows} openSession={openWorkflowSession} />
        </Suspense>
        <SessionExecution data={execution} target={taskTarget} />
          </div></details></div>
      </div>
      {scope ? (
        <>
          {(issue || history.error) && (
            <div className="error conversation-error" role="alert">
              <span>{issue || history.error}</span>
              {history.error && (
                <button type="button" onClick={history.retry}>
                  기록 다시 불러오기
                </button>
              )}
              {issue && (
                <button
                  className="icon"
                  type="button"
                  aria-label="오류 닫기"
                  onClick={dismissIssue}
                >
                  <X size={14} />
                </button>
              )}
            </div>
          )}
          {history.data.older && (
            <button
              className="conversation-older"
              type="button"
              onClick={history.loadOlder}
              disabled={history.loadingOlder || !connected}
            >
              {history.loadingOlder
                ? "이전 메시지를 불러오는 중…"
                : "이전 메시지 불러오기"}
            </button>
          )}
          {history.data.loaded || history.data.messages.length ? (
            <Suspense fallback={<div className="history">대화를 여는 중…</div>}><ConversationHistory
              key={scope}
              older={history.data.older} loadOlder={history.loadOlder} execution={execution.result?.snapshot?.items} scope={scope} surfaces={surfaces} workflows={workflows.items} openSession={openWorkflowSession}
              messages={history.data.messages}
              assistant={title}
              session={key}
            /></Suspense>
          ) : (
            <div className="history empty" role="status">
              대화 기록을 불러오는 중…
            </div>
          )}
        </>
      ) : (
        <div className="history empty">
          <MessageSquare />
          <p>Provider를 시작하면 대화 기록을 볼 수 있습니다.</p>
          <button type="button" onClick={openProviderSettings}>
            Provider 설정 열기 <ArrowRight size={14} />
          </button>
        </div>
      )}
      {scope && !canPrompt && (
        <div
          className="provider-create-notice chat-option-notice"
          role="status"
        >
          <p>
            이 세션의 모델 또는 Agent 모드를 사용할 수 없습니다. 새 세션에서
            지원하는 모델과 모드를 선택하세요.
          </p>
          <button type="button" onClick={() => newSession(session.provider)}>
            새 세션 열기 <ArrowRight size={14} />
          </button>
        </div>
      )}
      {attempt && !current.pending && (
        <div className="provider-create-notice" role="status">
          <p>
            {current.unseen
              ? "아직 이 전송의 접수 기록이 없습니다."
              : "메시지 수신 여부를 확인 중입니다."}
          </p>
          <button
            type="button"
            disabled={!scope || !connected}
            onClick={checkReceipt}
          >
            전송 상태 확인
          </button>
          {current.unseen &&
            attempt.generation === generation &&
            attempt.epoch === provider?.epoch &&
            attempt.workspace === session.workspace &&
            attempt.project === session.project && (
              <button
                type="button"
                disabled={!scope || !connected || running(session.status)}
                onClick={() => void mutate("prompt", true)}
              >
                같은 전송 ID로 다시 접수
              </button>
            )}
          <button type="button" onClick={stopChecking}>
            확인 종료
          </button>
        </div>
      )}
      <form
        className="composer"
        onSubmit={(e) => {
          e.preventDefault();
          void mutate("prompt");
        }}
      >
        <ComposerTools refs={current.refs ?? []} setRefs={setRefs} steer={()=>void mutate("steer")} choices={choices} session={session} provider={provider} generation={generation} connected={connected} pending={!!(current.pending||current.attempt||current.readingFile)}
          text={current.text} edit={editText} files={current.attachments ?? []} setFiles={setFiles} attachFile={attachFile} plan={setPlan} tools={()=>toolsButton.current?.click()}/>
        {current.readingFile && <span role="status">첨부 파일을 읽는 중…</span>}
        <textarea ref={input} rows={1}
          aria-label="메시지"
          placeholder="메시지를 입력하세요…"
          disabled={!scope || !canPrompt}
          value={current.text}
          onChange={(e) => editText(e.target.value)}
          onKeyDown={(e) => {
            if (
              e.key === "Enter" &&
              !e.shiftKey &&
              !e.nativeEvent.isComposing && e.nativeEvent.keyCode !== 229
            ) {
              e.preventDefault();
              void mutate("prompt");
            }
          }}
        />
        <div>
          <button type="button" className="chat-meta" aria-label="모델·모드" title="모델·모드" aria-expanded={choices} onClick={()=>setChoices(v=>!v)}><Cpu size={13}/>{title}<i />{session.model}<i />{session.agent || "기본"}
            {!scope && <LastObserved at={provider?.lastSeen} />}</button>
          {scope && running(session.status) ? (
            <button
              type="button"
              disabled={!connected || current.pending}
              onClick={() => void mutate("interrupt")}
            >
              <Square size={14} /> 중단
            </button>
          ) : (
            <button
              className="primary"
              aria-label="메시지 보내기"
              disabled={
                !!current.attempt || current.readingFile ||
                !current.text.trim() ||
                !scope ||
                !canPrompt ||
                !connected ||
                current.pending
              }
            >
              <ArrowUp size={17} />
            </button>
          )}
        </div>
      </form>
    </section>
  );
}
