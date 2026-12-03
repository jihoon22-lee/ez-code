import { lazy, Suspense, useState } from "react";
import { create } from "zustand";
import {
  Activity,
  ArrowLeft,
  ArrowRight,
  ArrowUp,
  Bell,
  Cpu,
  FolderGit2,
  MessageSquare,
  Square,
  X,
} from "lucide-react";
import {
  ConversationHistory,
  useConversationHistory,
} from "./ConversationHistory";
import { SessionExecution } from "./Execution";
import type { ConversationEvents } from "./ConversationEvents";
import { LastObserved } from "./ProviderSettings";
import {
  api,
  running,
  sessionConnection,
  sessionOptionsAvailable,
  useStore,
  type Provider,
  type Session,
  type Workspace,
} from "./state";
import "./conversation.css";

const Surface = lazy(() =>
  import("./Surface").then((m) => ({ default: m.Surface })),
);

type Entry = {
  text: string;
  edit: number;
  pending?: boolean;
  issue?: { scope: string; text: string };
};
const useComposers = create<{ entries: Record<string, Entry> }>(() => ({
  entries: {},
}));

function readDraft(key: string): Entry {
  try {
    return { text: localStorage.getItem("ez.draft:" + key) ?? "", edit: 0 };
  } catch {
    return { text: "", edit: 0 };
  }
}

function entryFor(key: string) {
  return useComposers.getState().entries[key] ?? readDraft(key);
}

function updateEntry(key: string, change: (before: Entry) => Entry) {
  useComposers.setState((state) => ({
    entries: {
      ...state.entries,
      [key]: change(state.entries[key] ?? readDraft(key)),
    },
  }));
}

function editDraft(key: string, text: string) {
  updateEntry(key, (before) => ({ ...before, text, edit: before.edit + 1 }));
  try {
    if (text) localStorage.setItem("ez.draft:" + key, text);
    else localStorage.removeItem("ez.draft:" + key);
  } catch {
    // The draft remains available in this browser tab.
  }
}

const SessionWorkflows = lazy(() =>
  import("./Workflows").then(({ SessionWorkflows }) => ({ default: SessionWorkflows })),
);
const SessionInsights = lazy(() => import("./WorkInsights").then(({ SessionInsights }) => ({ default: SessionInsights })));

export function Conversation({
  session,
  provider,
  workspace,
  projectName,
  events,
  connected,
  generation,
  showProject = false,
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
  showProject?: boolean;
  back: () => void;
  openAttention: () => void;
  openProviderSettings: () => void;
  openWorkspaceTools?: (trigger: HTMLButtonElement) => void;
  openWorkflowSession: (key: string) => void;
  newSession: (provider: string) => void;
}) {
  const key = session.key;
  const [insights, showInsights] = useState(false);
  const scope = sessionConnection(useStore.getState(), key);
  const history = useConversationHistory(
    key,
    scope,
    provider?.epoch ?? "",
    running(session.status),
    events,
  );
  const current = useComposers((state) => state.entries[key]) ?? readDraft(key);
  const canPrompt = !!provider && sessionOptionsAvailable(session, provider);
  const issue = current.issue?.scope === scope ? current.issue.text : "";
  const title = provider?.name ?? session.provider;

  async function mutate(action: "prompt" | "interrupt") {
    const latest = useStore.getState();
    const target = latest.sessions.find((row) => row.key === key);
    const serving = latest.providers.find((row) => row.id === target?.provider);
    const draft = entryFor(key);
    if (
      !scope ||
      !latest.connected ||
      !target ||
      !serving ||
      scope !== sessionConnection(latest, key) ||
      draft.pending
    )
      return;
    if (
      action === "prompt" &&
      (!sessionOptionsAvailable(target, serving) ||
        running(target.status) ||
        !draft.text.trim())
    )
      return;
    if (action === "interrupt" && !running(target.status)) return;
    updateEntry(key, (before) => ({
      ...before,
      pending: true,
      issue: undefined,
    }));
    try {
      await api("/api/sessions/" + encodeURIComponent(key) + "/" + action, {
        epoch: serving.epoch,
        generation: latest.generation,
        ...(action === "prompt" ? { text: draft.text } : {}),
      });
      // Clear exactly the draft sent, even if its panel has since been hidden.
      if (action === "prompt" && entryFor(key).edit === draft.edit)
        editDraft(key, "");
    } catch (error) {
      if (scope === sessionConnection(useStore.getState(), key)) {
        const message =
          error instanceof Error
            ? error.message
            : "Provider 요청에 실패했습니다.";
        updateEntry(key, (before) => ({
          ...before,
          issue: { scope, text: message },
        }));
      }
    } finally {
      updateEntry(key, (before) => ({ ...before, pending: false }));
    }
  }

  return (
    <section className="chat conversation" data-session-key={key}>
      <div className="chat-title">
        <button className="icon" onClick={back} aria-label="개요로 돌아가기">
          <ArrowLeft size={18} />
        </button>
        <div>
          <div className="eyebrow">
            <MessageSquare size={13} />
            {showProject && projectName ? projectName : "세션"}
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
      <div className="chat-meta">
        <Cpu size={14} />
        {title}
        {session.model && (
          <>
            <i />
            <span>{session.model}</span>
          </>
        )}
        <i />
        {session.agent || "기본"}
        {!scope && (
          <>
            <i />
            <LastObserved at={provider?.lastSeen} />
          </>
        )}
      </div>
      {workspace && (
        <div className="mt-2 flex items-start gap-2 text-xs text-[var(--muted)]">
          <FolderGit2 className="shrink-0" size={14} aria-hidden="true" />
          <span className="sr-only">작업 경로</span>
          <code className="min-w-0 break-all">{workspace.directory}</code>
        </div>
      )}
      {workspace && openWorkspaceTools && (
        <button
          type="button"
          className="attention-session-link"
          aria-haspopup="dialog"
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
      <button type="button" className="attention-session-link" aria-expanded={insights}
        onClick={() => showInsights(!insights)}>세션 인사이트</button>
      {insights && <Suspense fallback="불러오는 중">
        <SessionInsights key={generation + ":" + key} session={key} scope={scope} events={events} />
      </Suspense>}
      <Suspense fallback={null}>
        <SessionWorkflows session={session} events={events} openSession={openWorkflowSession} />
      </Suspense>
      <SessionExecution events={events} generation={generation} session={key} />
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
                  onClick={() =>
                    updateEntry(key, (before) => ({
                      ...before,
                      issue: undefined,
                    }))
                  }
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
            <ConversationHistory
              key={scope}
              messages={history.data.messages}
              assistant={title}
              session={key}
            />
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
      <form
        className="composer"
        onSubmit={(e) => {
          e.preventDefault();
          void mutate("prompt");
        }}
      >
        <textarea
          aria-label="메시지"
          placeholder="메시지를 입력하세요…"
          disabled={!scope || !canPrompt}
          value={current.text}
          onChange={(e) => editDraft(key, e.target.value)}
          onKeyDown={(e) => {
            if (
              e.key === "Enter" &&
              !e.shiftKey &&
              !e.nativeEvent.isComposing
            ) {
              e.preventDefault();
              void mutate("prompt");
            }
          }}
        />
        <div>
          <span>
            <i className={"dot " + (scope ? "on" : "")} />
            {scope ? "Provider 연결됨" : "Provider 오프라인"}
          </span>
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
