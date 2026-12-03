import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { Bell, X } from "lucide-react";
import { LastObserved } from "./ProviderSettings";
import {
  api,
  providerOnline,
  type Project,
  type Provider,
  type Session,
} from "./state";
import { Dialog, DialogContent } from "./ui/dialog";
import {
  FieldControl,
  defaultAnswers,
  fieldError,
  prepareAnswers,
  type Answers,
  type Field,
} from "./AttentionFields";

type Decision = "once" | "always" | "reject" | "answer";

type RequestItem = {
  message?: string; call?: string;
  id: string;
  kind: "permission" | "question" | "form";
  title: string;
  resources?: string[];
  saveResources?: string[];
  fields?: Field[];
  decisions?: Decision[];
  session: string;
  project: string;
  workspace: string;
  provider: string;
  epoch: string;
  version: string;
  status: "pending" | "sending" | "uncertain" | "offline";
};

type Snapshot = { items: RequestItem[]; revision: number };
type Attempt =
  "sending" | "done" | "invalid" | "stale" | "uncertain" | "unavailable";
type Delivery = { state: Attempt; version: string; snapshot?: Snapshot };

function requestKey(item: RequestItem) {
  return JSON.stringify([
    item.session,
    item.provider,
    item.epoch,
    item.kind,
    item.id,
  ]);
}

export function invalidateAttention(events: EventTarget) {
  events.dispatchEvent(new Event("attention"));
}

function useAttention(events: EventTarget, generation: string) {
  const [result, setResult] = useState<{
    generation: string;
    snapshot?: Snapshot;
    error?: boolean;
  }>();
  useEffect(() => {
    const controller = new AbortController();
    let latest = 0;
    let running = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const refresh = async () => {
      timer = undefined;
      running = true;
      const request = latest;
      const current = () => !controller.signal.aborted && request === latest;
      try {
        const snapshot = await api<Snapshot>(
          "/api/attention",
          undefined,
          controller.signal,
        );
        if (current()) {
          setResult((old) => ({
            generation,
            snapshot:
              old?.generation === generation &&
              old.snapshot &&
              old.snapshot.revision > snapshot.revision
                ? old.snapshot
                : snapshot,
          }));
        }
      } catch {
        if (current()) {
          setResult((old) => ({
            generation,
            snapshot: old?.generation === generation ? old.snapshot : undefined,
            error: true,
          }));
        }
      } finally {
        running = false;
        if (request !== latest && !controller.signal.aborted) schedule();
      }
    };
    const schedule = () => {
      if (!running && timer === undefined)
        timer = setTimeout(() => void refresh(), 75);
    };
    const invalidate = () => {
      latest++;
      schedule();
    };
    events.addEventListener("attention", invalidate);
    void refresh();
    return () => {
      controller.abort();
      clearTimeout(timer);
      events.removeEventListener("attention", invalidate);
    };
  }, [events, generation]);
  return result?.generation === generation ? result : undefined;
}

const kinds = { permission: "승인", question: "질문", form: "입력 양식" };
const decisions = {
  once: "한 번 허용",
  always: "항상 허용",
  reject: "거부",
  answer: "답변 보내기",
};
const attemptText: Partial<Record<Attempt, string>> = {
  invalid: "응답을 보낼 수 없습니다. 답변과 선택 항목을 확인하세요.",
  stale:
    "요청이 만료되었거나 다른 곳에서 처리 중입니다. 최신 상태를 확인하세요.",
  uncertain:
    "전달 결과를 확인할 수 없습니다. 상태가 확인될 때까지 응답할 수 없습니다.",
  unavailable:
    "Provider 상태를 확인하지 못했습니다. 최신 요청을 확인한 뒤 다시 응답하세요.",
};
const requestStatus: Partial<Record<RequestItem["status"], string>> = {
  sending: "응답을 보내는 중…",
  offline: "Provider에 연결할 수 없어 응답할 수 없습니다.",
  uncertain: "이전 응답의 전달 결과를 확인할 수 없습니다.",
};

function RequestCard({
  item,
  connected,
  attempt,
  project,
  workspace,
  session,
  provider,
  respond,
  openSession,
}: {
  item: RequestItem;
  connected: boolean;
  attempt?: Attempt;
  project?: Project;
  workspace?: string;
  session?: Session;
  provider?: Provider;
  respond: (action: Decision, answers?: Answers) => void;
  openSession: () => void;
}) {
  const fields = item.fields ?? [];
  const [values, setValues] = useState(() => defaultAnswers(fields));
  const [validation, setValidation] = useState("");
  const { active, answers } = prepareAnswers(fields, values);
  const actions = item.decisions ?? [];
  const message =
    requestStatus[item.status] ??
    (!actions.length
      ? "이 요청의 상세 정보를 확인할 수 없습니다."
      : !connected
        ? "연결 상태를 확인할 수 없어 응답할 수 없습니다."
        : fields.some((field) => field.type === "external")
          ? "이 양식의 입력 항목은 요청함에서 답변할 수 없습니다."
          : undefined);
  const blocked =
    !connected ||
    item.status !== "pending" ||
    attempt === "sending" ||
    attempt === "stale" ||
    attempt === "uncertain" ||
    attempt === "unavailable";
  return (
    <article
      className="attention-card"
      aria-label={item.title || kinds[item.kind]}
    >
      <div className="attention-card-title">
        <span>{kinds[item.kind]}</span>
        <h3>{item.title || kinds[item.kind]}</h3>
        {session && (
          <button
            type="button"
            className="attention-link"
            onClick={openSession}
          >
            원래 세션 열기
          </button>
        )}
      </div>
      <dl className="attention-context">
        {project && (
          <>
            <dt>프로젝트</dt>
            <dd>{project.name}</dd>
          </>
        )}
        {workspace && (
          <>
            <dt>작업 경로</dt>
            <dd>
              <code>{workspace}</code>
            </dd>
          </>
        )}
        {session && (
          <>
            <dt>세션</dt>
            <dd>{session.title}</dd>
          </>
        )}
        <dt>Provider</dt>
        <dd>{provider?.name ?? item.provider}</dd>
      </dl>
      {!!item.resources?.length && (
        <div className="attention-resources">
          <h4>요청한 범위</h4>
          <ul>
            {item.resources.map((resource, index) => (
              <li key={index}>
                <code>{resource}</code>
              </li>
            ))}
          </ul>
        </div>
      )}
      {actions.includes("always") && !!item.saveResources?.length && (
        <div className="attention-resources">
          <h4>항상 허용할 때 저장되는 범위</h4>
          <ul>
            {item.saveResources.map((resource, index) => (
              <li key={index}>
                <code>{resource}</code>
              </li>
            ))}
          </ul>
        </div>
      )}
      {message && <p role="status">{message}</p>}
      {item.status === "offline" && <LastObserved at={provider?.lastSeen} />}
      {attempt && attemptText[attempt] && (
        <p role="alert">{attemptText[attempt]}</p>
      )}
      <form
        onSubmit={(e) => {
          e.preventDefault();
          if (blocked || !actions.includes("answer")) return;
          const invalid = active.find((field) =>
            fieldError(field, answers[field.key]),
          );
          if (invalid) {
            setValidation(`${invalid.title || invalid.key} 응답을 확인하세요.`);
            return;
          }
          setValidation("");
          respond("answer", answers);
        }}
      >
        <fieldset
          className="attention-controls"
          disabled={blocked || !actions.includes("answer")}
        >
          {active.map((field) => (
            <FieldControl
              key={field.key}
              field={field}
              value={values[field.key]}
              update={(value) => {
                setValidation("");
                setValues((before) => {
                  const next = { ...before };
                  if (value === undefined) delete next[field.key];
                  else next[field.key] = value;
                  return next;
                });
              }}
            />
          ))}
        </fieldset>
        {validation && <p role="alert">{validation}</p>}
        {actions.length > 0 && (
          <div className="attention-actions">
            {actions
              .filter(
                (action) =>
                  action === "reject" ||
                  action === "once" ||
                  (action === "always" && item.saveResources?.length) ||
                  action === "answer",
              )
              .map((action) => (
                <button
                  key={action}
                  type={action === "answer" ? "submit" : "button"}
                  className={
                    action === "answer" || action === "once" ? "primary" : ""
                  }
                  disabled={blocked}
                  onClick={
                    action === "answer" ? undefined : () => respond(action)
                  }
                >
                  {decisions[action]}
                </button>
              ))}
          </div>
        )}
        {attempt === "sending" && <p role="status">응답을 보내는 중…</p>}
      </form>
    </article>
  );
}

type InlineRequests = { items: RequestItem[]; render: (item: RequestItem) => ReactNode };
export const SessionRequests = createContext<InlineRequests>({ items: [], render: () => null });
export function useSessionRequests(session: string) {
  const {items, render} = useContext(SessionRequests);
  return { items: items.filter((item) => item.session === session), render };
}

export function AttentionInbox({
  children,
  events,
  generation,
  connected,
  scope,
  setScope,
  projects,
  sessions,
  providers,
  openSession,
}: {
  children: (trigger: ReactNode) => ReactNode;
  events: EventTarget;
  generation: string;
  connected: boolean;
  scope: string | null;
  setScope: (scope: string | null) => void;
  projects: Project[];
  sessions: Session[];
  providers: Provider[];
  openSession: (session: Session) => void;
}) {
  const result = useAttention(events, generation);
  const trigger = useRef<HTMLButtonElement>(null);
  const attempts = useRef(new Map<string, Delivery>());
  const [updates, setUpdates] = useState(0);
  const [notice, setNotice] = useState("");
  const [notifications, setNotifications] = useState<string[]>([]);
  const previousRequests = useRef<Set<string> | null>(null);
  const seen = useRef<{ scope: string; versions: Map<string, string> } | null>(
    null,
  );
  const items = result?.snapshot?.items ?? [];
  const count = items.filter(
    (item) =>
      item.status === "pending" &&
      attempts.current.get(requestKey(item))?.state !== "done",
  ).length;
  const rows = items.filter(
    (item) =>
      (scope === "" || item.session === scope) &&
      attempts.current.get(requestKey(item))?.state !== "done",
  );
  useEffect(() => {
    const snapshot = result?.snapshot;
    if (!snapshot) return;
    const previous = previousRequests.current;
    previousRequests.current = new Set(snapshot.items.map(requestKey));
    if (!previous) return;
    const pending = new Set(
      snapshot.items
        .filter((item) => item.status === "pending")
        .map(requestKey),
    );
    const incoming = [...pending].filter((key) => !previous.has(key));
    setNotifications((old) => [
      ...old.filter((key) => pending.has(key)),
      ...incoming,
    ]);
  }, [result?.snapshot]);

  useEffect(() => {
    if (scope === null) {
      seen.current = null;
      setNotice("");
      return;
    }
    if (!result?.snapshot) return;
    const versions = new Map(
      rows.map((item) => [requestKey(item), item.version]),
    );
    const previous = seen.current;
    if (previous?.scope === scope) {
      for (const [key, version] of previous.versions) {
        const next = versions.get(key);
        if (next !== undefined && next !== version) {
          setNotice(
            "요청 내용이 바뀌었습니다. 새 내용을 확인하고 다시 입력하세요.",
          );
          break;
        }
        if (next === undefined && attempts.current.get(key)?.state !== "done") {
          setNotice("일부 요청이 만료되었거나 다른 곳에서 처리되었습니다.");
        }
      }
    }
    seen.current = { scope, versions };
  }, [result?.snapshot, scope, updates]);

  useEffect(() => {
    if (!result?.snapshot) return;
    const present = new Set(result.snapshot.items.map(requestKey));
    for (const [key, delivery] of attempts.current) {
      if (delivery.state !== "sending" && !present.has(key))
        attempts.current.delete(key);
    }
  }, [result?.snapshot, updates]);

  const currentAttempt = (item: RequestItem) => {
    const delivery = attempts.current.get(requestKey(item));
    if (!delivery) return;
    if (delivery.state === "sending" || delivery.state === "done")
      return delivery.state;
    if (delivery.version !== item.version || item.status === "uncertain")
      return;
    if (
      delivery.state === "unavailable" &&
      delivery.snapshot !== result?.snapshot
    )
      return;
    return delivery.state;
  };

  const respond = async (
    item: RequestItem,
    action: Decision,
    answers?: Answers,
  ) => {
    const key = requestKey(item);
    const current = currentAttempt(item);
    if (
      !connected ||
      item.status !== "pending" ||
      (current && current !== "invalid")
    )
      return;
    const setAttempt = (state: Attempt) => {
      attempts.current.set(key, {
        state,
        version: item.version,
        snapshot: result?.snapshot,
      });
      setUpdates((count) => count + 1);
    };
    setAttempt("sending");
    const path = [item.session, "attention", item.kind, item.id]
      .map(encodeURIComponent)
      .join("/");
    try {
      await api("/api/sessions/" + path, {
        epoch: item.epoch,
        version: item.version,
        action,
        answers,
      });
      setAttempt("done");
      setNotice("응답을 보냈습니다.");
    } catch (error) {
      const code = (error as { status?: number }).status;
      if (code === 400) setAttempt("invalid");
      else if (code === 502) {
        setAttempt("unavailable");
        setNotice(attemptText.unavailable ?? "");
      } else if (code === 409 || code === 404) {
        setAttempt("stale");
      } else {
        setAttempt("uncertain");
        setNotice(attemptText.uncertain ?? "");
      }
    } finally {
      invalidateAttention(events);
    }
  };
  const scopedSession = sessions.find((session) => session.key === scope);
  const notification = items.find(
    (item) => requestKey(item) === notifications.at(-1),
  );
  const notificationSession =
    notification &&
    sessions.find(
      (session) =>
        session.key === notification.session &&
        session.project === notification.project &&
        session.workspace === notification.workspace,
    );
  function renderCard(item: RequestItem) {

              const project = projects.find(
                (project) => project.id === item.project,
              );
              const session = sessions.find(
                (session) =>
                  session.key === item.session &&
                  session.project === item.project &&
                  session.workspace === item.workspace,
              );
              const provider = providers.find(
                (provider) => provider.id === item.provider,
              );
              return (
                <RequestCard
                  key={JSON.stringify([requestKey(item), item.version])}
                  item={item}
                  connected={
                    connected &&
                    !result?.error &&
                    !!project &&
                    !!session &&
                    providerOnline(provider) &&
                    provider.epoch === item.epoch
                  }
                  attempt={currentAttempt(item)}
                  project={project}
                  workspace={
                    project?.workspaces.find(
                      (workspace) => workspace.id === item.workspace,
                    )?.directory
                  }
                  session={session}
                  provider={provider}
                  respond={(action, answers) =>
                    void respond(item, action, answers)
                  }
                  openSession={() => {
                    if (!session) return;
                    setScope(null);
                    openSession(session);
                  }}
                />
              );
  }
  return (
    <SessionRequests.Provider value={{items:items.filter((item) => currentAttempt(item)!=="done"),render:renderCard}}>
      {children(<>
      <button
        ref={trigger}
        type="button"
        className="attention-trigger"
        aria-haspopup="dialog"
        onClick={() => {
          setNotice("");
          setNotifications([]);
          setScope("");
        }}
      >
        <Bell size={16} aria-hidden="true" />
        요청함
        {count > 0 && <span className="attention-count">{count}</span>}
      </button>
      <span role="status" className="sr-only">
        응답 대기 요청 {count}개
      </span>
      </>)}
      {scope === null && notification && (
        <div
          className="attention-notification"
          role="region"
          aria-label="새 요청 알림"
        >
          <div className="line">
            <p role="status">
              새 요청 {notifications.length}개 ·{" "}
              {notification.title || kinds[notification.kind]}
            </p>
            <button
              type="button"
              className="icon"
              aria-label="알림 닫기"
              onClick={() => setNotifications([])}
            >
              <X size={15} />
            </button>
          </div>
          <div className="attention-actions">
            <button
              type="button"
              className="attention-link"
              onClick={() => {
                setNotifications([]);
                setScope("");
              }}
            >
              요청 보기
            </button>
            {notificationSession && (
              <button
                type="button"
                className="attention-link"
                onClick={() => {
                  setNotifications([]);
                  openSession(notificationSession);
                }}
              >
                원래 세션 열기
              </button>
            )}
          </div>
        </div>
      )}
      <Dialog
        open={scope !== null}
        onOpenChange={(open) => {
          if (!open) setScope(null);
        }}
      >
        <DialogContent
          className="modal attention-modal"
          title="요청함"
          onCloseAutoFocus={(event) => {
            event.preventDefault();
            trigger.current?.focus();
          }}
        >
          <div className="attention-modal-bar">
            {scope && (
              <>
                <p>{scopedSession?.title ?? "선택한 세션"}</p>
                <button
                  type="button"
                  className="attention-link"
                  onClick={() => {
                    seen.current = null;
                    setNotice("");
                    setScope("");
                  }}
                >
                  전체 요청 보기
                </button>
              </>
            )}
            <button
              type="button"
              className="attention-link"
              onClick={() => invalidateAttention(events)}
            >
              새로 고침
            </button>
          </div>
          {notice && (
            <p role="status" className="attention-notice">
              {notice}
            </p>
          )}
          {result?.error ? (
            <p role="alert">요청 목록을 불러오지 못했습니다.</p>
          ) : !result?.snapshot ? (
            <p role="status">요청을 불러오는 중…</p>
          ) : (
            !rows.length && (
              <p className="attention-empty">확인할 요청이 없습니다.</p>
            )
          )}
          <div className="attention-list">
            {rows.map(renderCard)}
          </div>
        </DialogContent>
      </Dialog>
    </SessionRequests.Provider>
  );
}
