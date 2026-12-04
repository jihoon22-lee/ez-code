import { useLayoutEffect, useRef, useMemo } from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import { MessageSquare, Terminal } from "lucide-react";
import { useSessionRequests } from "./Attention";
import {WorkflowTimelineCard} from "./Workflows";
import type {Workflow} from "./workflow-contract";
import { ConversationParts } from "./ConversationParts";
import type { SessionSurfaces } from "./use-session-surfaces";
import { GeneratedCard } from "./WorkInsights";
import type { ExecutionItem } from "./Execution";
import type { Message } from "./state";
type Anchor = { id?: string; within?: number };
const savedAnchors = new Map<string, Anchor>();

function readAnchor(session: string): Anchor {
  const saved = savedAnchors.get(session);
  if (saved) return saved;
  try {
    const value = JSON.parse(
      localStorage.getItem("ez.scroll:" + session) ?? "null",
    );
    if (value && typeof value.id === "string" && Number.isFinite(value.within))
      return value;
  } catch {
    // The view can still follow the bottom when storage is unavailable.
  }
  return {};
}

function saveAnchor(session: string, anchor: Anchor) {
  savedAnchors.set(session, anchor);
  try {
    if (anchor.id)
      localStorage.setItem("ez.scroll:" + session, JSON.stringify(anchor));
    else localStorage.removeItem("ez.scroll:" + session);
  } catch {
    // The in-memory anchor is still available on tab switches.
  }
}

export function ConversationHistory({
  messages: history,
  execution,
  older,
  loadOlder,
  assistant,
  session,
  scope,
  surfaces,workflows,openSession,
}: {
  messages: Message[];
  older?: string;
  loadOlder: () => void;
  execution?: ExecutionItem[];
  assistant: string;
  session: string;
  scope: string;
  surfaces: SessionSurfaces;workflows?:Workflow[];openSession:(key:string)=>void;
}) {
  const workflowTurns=useMemo(()=>{
    const turns=new Map<string,{workflow:Workflow;result:boolean}>();
    for(const workflow of workflows??[]){
      turns.set("workflow:"+workflow.id,{workflow,result:false});
      if(["failed","interrupted","cancelled","blocked"].includes(workflow.status) || workflow.tasks.some(t=>t.result && (t.session===session || !t.returnRequired || t.returned)))
        turns.set("workflow-result:"+workflow.id,{workflow,result:true});
    }
    return turns;
  },[workflows,session]);
  const messages = useMemo(() => {
    if (!execution?.length && !workflowTurns.size) return history;
    const turns = new Map(history.map((m) => [m.id, m]));
    const added = new Map<string, NonNullable<Message["parts"]>>();
    const events: Message[] = [];
    for(const [id,turn] of workflowTurns)events.push({id,created:turn.result?turn.workflow.updated:turn.workflow.created,role:"workflow",text:""});
    for (const item of execution??[]) {
      const owner = item.message && turns.get(item.message);
      if (
        item.kind === "step" ||
        (item.kind === "tool" &&
          owner &&
          owner.parts?.some((p) => p.id === item.part || p.call === item.part))
      )
        continue;
      const id = JSON.stringify([item.epoch, item.id]);
      const part = {
        id,
        kind: item.kind,
        name: item.title,
        status: item.status,
        detail: item.phase,
      };
      if (owner) {
        const parts = added.get(owner.id) ?? [];
        parts.push(part);
        added.set(owner.id, parts);
      } else
        events.push({
          id: "execution:" + id,
          created: item.started || item.observed,
          role: "event",
          text: "",
          parts: [part],
        });
    }
    events.sort((a, b) => a.created! - b.created! || a.id.localeCompare(b.id));
    const ordered: Message[] = [];
    let i = 0;
    for (const message of history) {
      while (
        i < events.length &&
        message.created &&
        events[i].created! <= message.created
      )
        ordered.push(events[i++]);
      const extra = added.get(message.id);
      ordered.push(
        extra
          ? { ...message, parts: [...(message.parts ?? []), ...extra] }
          : message,
      );
    }
    return [...ordered, ...events.slice(i)];
  }, [history, execution,workflowTurns]);

  const requests = useSessionRequests(session);
  const known = new Set(messages.map((m) => m.id));
  const ref = useRef<HTMLDivElement>(null);
  const initial = useRef(readAnchor(session));
  const initialized = useRef(false);
  const restoring = useRef("");
  const v = useVirtualizer({
    count: messages.length,
    getScrollElement: () => ref.current,
    estimateSize: () => 110,
    overscan: 5,
    getItemKey: (i) => messages[i].id,
    anchorTo: "end",
    followOnAppend: true,
    scrollEndThreshold: 120,
  });
  useLayoutEffect(() => {
    if (initialized.current || !messages.length) return;
    const index = messages.findIndex(
      (message) => message.id === initial.current.id,
    );
    if (index < 0 && initial.current.id && older) {
      if (restoring.current !== older) {
        restoring.current = older;
        loadOlder();
      }
      return;
    }
    initialized.current = true;
    if (index >= 0) {
      v.scrollToIndex(index, { align: "start" });
      if (initial.current.within) v.scrollBy(initial.current.within);
    } else {
      v.scrollToIndex(messages.length - 1, { align: "end" });
    }
  }, [messages, v, older, loadOlder]);

  return (
    <div
      className="history"
      ref={ref}
      onScroll={() => {
        const scroll = ref.current;
        if (!scroll || !initialized.current) return;
        if (
          scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight <
          120
        ) {
          saveAnchor(session, {});
          return;
        }
        const item = v
          .getVirtualItems()
          .find((item) => item.end > scroll.scrollTop);
        if (item)
          saveAnchor(session, {
            id: String(item.key),
            within: scroll.scrollTop - item.start,
          });
      }}
    >
      {messages.length === 0 ? (
        <div className="empty">
          <MessageSquare />
          <h3>대화를 시작하세요</h3>
          <p>아래에서 메시지를 보낼 수 있어요.</p>
        </div>
      ) : (
        <div style={{ height: v.getTotalSize(), position: "relative" }}>
          {v.getVirtualItems().map((item) => {
            const message = messages[item.index];
            return (
              <article
                key={message.id}
                ref={v.measureElement}
                data-message-id={message.id}
                data-index={item.index}
                style={{
                  position: "absolute",
                  width: "100%",
                  transform: `translateY(${item.start}px)`,
                }}
              >
                <div className={"avatar " + message.role}>
                  {message.role === "user" ? "나" : <Terminal size={16} />}
                </div>
                <div>
                  <strong>
                    {message.role === "user"
                      ? "사용자"
                      : message.role === "workflow" ? (workflowTurns.get(message.id)?.result?"위임 결과":"Agent 협업") : message.role === "event"
                        ? "실행 기록"
                        : assistant}
                  </strong>
                  {message.truncated && (
                    <p role="status">
                      긴 답변의 앞부분을 표시합니다. 완료 후 전체 기록을
                      동기화합니다.
                    </p>
                  )}
                  {message.unverified && (
                    <p role="status">
                      실시간 연결이 끊긴 동안 일부 내용이 빠졌을 수 있습니다.
                      완료 후 기록을 확인합니다.
                    </p>
                  )}
                  {workflowTurns.has(message.id)? <WorkflowTimelineCard {...workflowTurns.get(message.id)!} session={session} open={openSession}/> : message.role === "user" ? (
                    <p>{message.text}</p>
                  ) : (
                    <ConversationParts
                      message={message}
                      attached={(call) => {
                        const matches = (owner?: string) =>
                          call
                            ? owner === call
                            : !owner ||
                              !message.parts?.some(
                                (part) => part.call === owner,
                              );
                        return (
                          <>
                            {surfaces.entries
                              ?.filter(
                                (entry) =>
                                  entry.message === message.id &&
                                  matches(entry.call),
                              )
                              .map((entry) => (
                                <GeneratedCard
                                  key={entry.id + ":" + entry.state}
                                  entry={entry}
                                  session={session}
                                  scope={scope}
                                  base={surfaces.base}
                                  refresh={surfaces.refresh}
                                />
                              ))}
                            {requests.items
                              .filter(
                                (item) =>
                                  item.message === message.id &&
                                  matches(item.call),
                              )
                              .map(requests.render)}
                          </>
                        );
                      }}
                    />
                  )}
                </div>
              </article>
            );
          })}
        </div>
      )}
      {requests.items
        .filter((item) => !item.message || !known.has(item.message))
        .map(requests.render)}
    </div>
  );
}
