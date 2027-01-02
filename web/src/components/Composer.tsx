import { useBudget } from "../store/budget";
import { useUIGuide } from "../store/ui-guide";
import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { FileText, Volume2, X } from "lucide-react";
import { api, ApiError } from "../lib/api";
import { attachmentMime, attachmentOptions } from "../lib/prompt-files";
import type { SessionAudio } from "../lib/session-audio";
import { VoiceControls } from "./VoiceControls";
import { buildQueueMutation, parseQueueResponse } from "../lib/contracts";
import {
  addToQueue,
  queueViews as buildQueueViews,
  resolveQueueAdd,
  settleEditRemove,
  type QueueDeps,
} from "../lib/queue-state";
import { mergeDraft } from "../lib/draft-merge";
import { pasteDecision } from "../lib/paste-decision";
import { isImeEnter } from "../lib/shortcuts";
import { noteUserTyping } from "../lib/input-priority";
import { retryingRead, transient } from "../lib/retrying-read";
import {
  ATTACHMENT_BYTES, MAX_ATTACHMENTS, MAX_REFERENCES, attachmentBytes, bytes,
  fileBytes, fileLimit, outgoingMessage, referenceUsage,
} from "../lib/prompt-limits";
import { fetchSnippets, type PromptSnippet } from "../lib/snippets";
import { blockingTrust } from "../lib/project-trust";
import { BOUNDARY_TERMS, hasProjectScope, offersCrossReferences } from "../lib/project-boundary";
import type { Provider, QueueItem, Session } from "../lib/types";
import { WORKSPACE_PREPARING } from "../lib/flow";
import { agentsGoOn } from "../lib/progress";
import { cn, isRunningStatus } from "../lib/utils";
import { useT } from "../lib/use-t";
import { newRequestID as requestId } from "../request-id";
import { streamBus, useAppStore } from "../store/app-store";
import { useProgressStore } from "../store/progress";
import { retainInactiveAdd, unsettledAdds, useUnsettledAdds } from "../store/unsettled-queue";
import {
  beginPrompt,
  checkFailed,
  discardPending,
  forgetTransfer,
  getPendingPrompts,
  nextRequestId,
  onPendingChange,
  promptParts,
  retryPrompt,
  sendWaiting,
  submitPrompt,
  wasResolved,
  type PromptPayload,
} from "../store/pending-prompts";
import {
  readMemory,
  readingAttachments,
  startAttachmentRead,
  subscribeMemory,
  writeMemory,
  type ComposerMemory,
  type ComposerReference,
  type RestoredPrompt,
} from "../store/composer-memory";
import { sharedSync } from "../store/shared-state";
import { putBackUnfollowedQueueText, queuesAfterRefusal, sendTakenDraft, toastSendFailure } from "../store/composer-send";
import type { SendConsent, WaitingTransfer } from "../store/boundary-transfers";
import { rehydrateHeldRequest } from "../store/held-requests";
import { toast } from "../store/toast-store";
import { chooseForSession } from "../store/session-actions";
import { sessionScope } from "../store/session-storage";
import { cardWrote, typedCommand, userWrote } from "../store/typed-command";
import { restoreInactiveDraft } from "../store/ui/drafts";
import { useUI } from "../store/ui-store";
import { workspaceGit } from "../store/workspace-git";
import { Button, IconButton } from "../ui/primitives";
import { AddMenu, NO_FILES_IN_REVIEW } from "./composer/AddMenu";
import { BARE_BUTTON } from "./composer/bare-button";
import { ModelMenu } from "./composer/ModelMenu";
import { QueueList, type QueueAction } from "./composer/QueueList";
import { SEND_MODES, SendButton } from "./composer/SendButton";
import { useFieldHeight } from "./composer/use-field-height";
import { ModeMenu } from "./ModeMenu";
import { ProjectTrustNotice } from "./ProjectTrust";
import { ReferencePicker } from "./ProjectBoundary";
import { SessionTransfers } from "./TransferPrompt";
import { keepReferences } from "../lib/composer-references";
import { missingDraftParts, resolveDraftParts, useMissingDraftParts } from "../store/draft-references";
import { usePreparation } from "./flow/use-preparation";
import { PrepareStrip } from "./flow/PrepareStrip";

const sameReference = (a: ComposerReference, b: ComposerReference) =>
  a.kind === b.kind && a.value === b.value && (a.workspace ?? "") === (b.workspace ?? "");

interface WorkspaceCatalog {
  commands: { id: string; name: string; description?: string }[];
  skills: { id: string; name: string; description?: string }[];
  agents: { id: string; name: string; description?: string }[];
  files: string[];
}

function useRemembered<F extends "attachments" | "references">(key: string, field: F, scope: string) {
  const subscribe = useCallback((fn: () => void) => subscribeMemory(key, fn), [key]);
  const value = useSyncExternalStore(subscribe, () => readMemory(key, scope)[field]);
  const set = useCallback(
    (u: ComposerMemory[F] | ((prev: ComposerMemory[F]) => ComposerMemory[F])) => {
      const prev = readMemory(key, scope)[field];
      writeMemory(key, { [field]: typeof u === "function" ? u(prev) : u } as Partial<ComposerMemory>, scope);
    },
    [key, field, scope],
  );
  return [value, set] as const;
}

export function Composer({
  session,
  provider,
  audio,
  transcriptUserIds,
  onSending,
  onSent,
}: {
  session: Session;
  provider?: Provider;
  audio?: SessionAudio;
  /** Canonical user message IDs shown when a prompt is sent. */
  transcriptUserIds?: () => string[];
  /** Called synchronously when the instant bubble is added. */
  onSending?: () => void;
  onSent?: () => void;
}) {
  const scope = session.storageScope ?? "";
  const queueDeps = useMemo<QueueDeps>(() => ({
    request: (url, options) => api(url, { ...options, sessionStore: scope }),
    newId: requestId,
  }), [scope]);
  const generation = useAppStore((s) => s.generation);
  // A session can be older than the question (its Provider did not read
  // project config then, or an older release registered the Project): its
  // prompts are refused until the answer is given, so it is asked here too.
  const features = useAppStore((s) => s.features);
  const sessionProject = useAppStore((s) => s.projects.find((p) => p.id === session.project));
  const untrusted = blockingTrust(features, useAppStore((s) => s.projects), sessionProject, session.workspace, provider, useAppStore((s) => s.providers));
  // References to other Workspaces and to session results exist only with a
  // Daemon that keeps the Project boundary (lib/project-boundary.ts); it
  // takes them only from a Provider whose sessions it manages.
  const scoped = hasProjectScope(features);
  const crossReferences = offersCrossReferences(features, provider, session);
  const [pickerOpen, setPickerOpen] = useState(false);
  const draft = useUI((s) => s.drafts[session.key] ?? "");
  const setDraft = useUI((s) => s.setDraft);
  const clearDraft = useUI((s) => s.clearDraft);
  // Some CLIs take nothing more once they are at work: everything waits in the queue then, whatever was chosen.
  const preparation = usePreparation(session.project, session.workspace);
  const steers = !preparation && provider?.capabilities.steering !== false;
  const chosenSendMode = useUI((s) => s.runningSendMode);
  const runningSendMode = steers ? chosenSendMode : "queue";
  const setRunningSendMode = useUI((s) => s.setRunningSendMode);
  const pendingQuote = useUI((s) => s.pendingQuote);
  const clearQuote = useUI((s) => s.clearQuote);
  const pendingInlineAction = useUI((s) => s.pendingInlineAction);
  const clearInlineAction = useUI((s) => s.clearInlineAction);
  const guide = useUIGuide(session.key, !session.readOnlyReview);
  const [voiceSettings, setVoiceSettings] = useState(false);

  const [attachments, setAttachments] = useRemembered(session.key, "attachments", scope);
  const readingFiles = useSyncExternalStore(
    useCallback((listener) => subscribeMemory(session.key, listener), [session.key]),
    () => readingAttachments(session.key, scope),
  );
  const [rememberedRefs, setReferences] = useRemembered(session.key, "references", scope);
  const references = useMemo(() => keepReferences(rememberedRefs, draft), [rememberedRefs, draft]);
  const missingParts = useMissingDraftParts(session.key);
  useEffect(() => {
    if (references !== rememberedRefs) setReferences((current) => current === rememberedRefs ? references : current);
  }, [references, rememberedRefs, setReferences]);
  const [catalog, setCatalog] = useState<WorkspaceCatalog>({ commands: [], skills: [], agents: [], files: [] });
  const [searchedFiles, setSearchedFiles] = useState<string[]>([]);
  const [queue, setQueue] = useState<QueueItem[]>([]);
  const [submitting, setSubmitting] = useState(false);
  const [dragging, setDragging] = useState(false);

  // Floating @ / / autocomplete state with full keyboard nav
  const [acQuery, setAcQuery] = useState<{ trigger: "@" | "/"; term: string; start: number } | null>(null);
  const [acIndex, setAcIndex] = useState(0);
  // The draft before and after the "＋" menu put a "/" in it, which Escape takes out again.
  const offeredSlash = useRef<{ before: string; after: string; at: number } | null>(null);
  const [snippets, setSnippets] = useState<PromptSnippet[]>([]);
  const [dismissedBudget, setDismissedBudget] = useState("");
  const { t } = useT();
  const hasBudget = features.includes("budget-v1");
  const globalBudget = useBudget(hasBudget ? "global" : "");
  const projectBudget = useBudget(hasBudget ? session.project : "");
  const alerts = [globalBudget, projectBudget].flatMap(({ data, error }) =>
    data && (data.state === "warning" || data.state === "exceeded") ? [{ ...data, stale: Boolean(error) }] : []);
  const budgetNotice = alerts.some((item) => item.state === "exceeded") ? "exceeded" : "warning";
  const budgetKey = JSON.stringify([session.key, ...alerts.map((item) => [item.scope, item.state, item.autoPaused, item.stale, item.budget.updated])]);

  const snippetsLoadedRef = useRef(false);
  // Lazily fetch user prompt snippets only when "/" autocomplete opens, and
  // keep them synchronized when another tab or modal changes snippets.
  useEffect(() => {
    const refresh = (signal?: AbortSignal) => {
      void fetchSnippets(signal)
        .then((list) => {
          snippetsLoadedRef.current = true;
          setSnippets(Array.isArray(list) ? list : []);
        })
        .catch(() => undefined);
    };
    const unsub = streamBus.onSnippets(() => {
      if (snippetsLoadedRef.current) refresh();
    });
    if (acQuery?.trigger === "/" && !snippetsLoadedRef.current) {
      const controller = new AbortController();
      refresh(controller.signal);
      return () => {
        unsub();
        controller.abort();
      };
    }
    return unsub;
  }, [acQuery?.trigger]);

  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);

  // Its own run, and the work as a whole: a run can be over while the agents
  // it sent go on. Their result starts the next one, so what the user sends
  // then can wait for it, and there is something to stop.
  const running = isRunningStatus(session.status);
  const busy = useProgressStore((s) => agentsGoOn(s.summaries[session.key])) || running;
  const offline = !provider || (provider.storageScope ?? "") !== scope || provider.lifecycle !== "running" || !provider.health?.api;
  const fileOptions = attachmentOptions(provider, session.model, features);
  const queuing = busy && runningSendMode === "queue";
  const message = useMemo(
    () => outgoingMessage(draft.trim(), references, session.readOnlyReview || running ? [] : catalog.commands, queuing),
    [catalog.commands, draft, queuing, references, running, session.readOnlyReview],
  );
  const attached = attachmentBytes(attachments);
  const needsText = references.length > 0 && !draft.trim() && !attachments.length;
  const attachedTooMuch = attached > ATTACHMENT_BYTES || attachments.length > MAX_ATTACHMENTS;
  const limitsBlock = readingFiles || message.blocked || attachedTooMuch;
  const hasUsage = readingFiles || attachments.length > 0 || message.count > 0 || !!message.usage.hint;

  // Insert quoted code/file reference from FilesPanel
  useEffect(() => {
    if (!pendingQuote || pendingQuote.sessionKey !== session.key) return;
    const next = draft ? `${draft}\n${pendingQuote.text}` : pendingQuote.text;
    setDraft(session.key, next);
    clearQuote();
    textareaRef.current?.focus();
  }, [pendingQuote, session.key, draft, setDraft, clearQuote]);

  // Handle inline A2UI card action dispatch (send immediately or prefill draft).
  const sendDirectRef = useRef<(overrideText?: string) => Promise<void>>(async () => {});
  // What was entered while the message before was still on its way. The run
  // shows before that one is answered, so a quick second message is normal.
  const nextRef = useRef<{ key: string; draft: string; text?: string } | null>(null);
  useEffect(() => {
    const next = nextRef.current;
    if (submitting || !next) return;
    nextRef.current = null;
    // What the user changed since then is not finished: it stays with them.
    const unchanged = next.key === session.key && (next.text !== undefined || next.draft === (useUI.getState().drafts[next.key] ?? ""));
    if (unchanged) void sendDirectRef.current(next.text);
  }, [submitting, session.key]);
  useEffect(() => {
    if (!pendingInlineAction || pendingInlineAction.sessionKey !== session.key) return;
    const action = pendingInlineAction;
    clearInlineAction();
    if (action.mode === "prefill") {
      const current = useUI.getState().drafts[session.key] ?? "";
      if (!current.trim()) cardWrote(session.key, scope);
      setDraft(session.key, current ? `${current}\n${action.text}` : action.text);
      textareaRef.current?.focus();
      return;
    }
    if (offline || !provider) {
      cardWrote(session.key, scope);
      setDraft(session.key, action.text);
      textareaRef.current?.focus();
      toast("Provider가 오프라인이라 입력창에 내용을 담았습니다", "info");
      return;
    }
    void sendDirectRef.current(action.text);
  }, [pendingInlineAction, session.key, scope, clearInlineAction, setDraft, offline, provider]);

  const noAnswer = offline ? "Provider가 오프라인입니다. Provider 관리에서 시작하세요." : undefined;
  const placeholder = noAnswer ?? (busy ? SEND_MODES[runningSendMode].field : "메시지 입력… (@ 참조, / 명령)");
  useFieldHeight(textareaRef, draft, placeholder);

  // Attachments and references are remembered per session (useRemembered);
  // only the open autocomplete is reset when the session changes.
  useEffect(() => setAcQuery(null), [session.key]);

  // Load lightweight command/skill/agent catalog once per session (files are searched on-demand on @!)
  useEffect(() => {
    if (offline || session.readOnlyReview) return;
    const ac = new AbortController();
    api<{ agent?: { id: string; name: string }[]; command?: { id: string; name: string }[]; skill?: { id: string; name: string }[] }>(
      `/api/sessions/${encodeURIComponent(session.key)}/native-choices`,
      { signal: ac.signal },
    )
      .catch(() => null)
      .then(async (nativeChoices) => {
        if (ac.signal.aborted) return;
        type ExtResp = { commands?: { name: string; description?: string }[]; skills?: { name: string; description?: string }[]; agents?: { name: string; description?: string }[] };
        let ext: ExtResp | null = null;
        if (!nativeChoices) {
          ext = await api<ExtResp>(
            `/api/sessions/${encodeURIComponent(session.key)}/extensions`,
            { signal: ac.signal },
          ).catch(() => null);
          if (ac.signal.aborted) return;
        }
        const commands = nativeChoices?.command
          ? nativeChoices.command.map((c) => ({ id: c.id, name: c.name }))
          : (ext?.commands ?? []).map((c) => ({ id: c.name, name: c.name, description: c.description }));
        const skills = nativeChoices?.skill
          ? nativeChoices.skill.map((s) => ({ id: s.id, name: s.name }))
          : (ext?.skills ?? []).map((s) => ({ id: s.name, name: s.name, description: s.description }));
        const agents = nativeChoices?.agent
          ? nativeChoices.agent.map((a) => ({ id: a.id, name: a.name }))
          : (ext?.agents ?? []).map((a) => ({ id: a.name, name: a.name, description: a.description }));
        setCatalog({ commands, skills, agents, files: [] });
      });
    return () => { ac.abort(); };
  }, [session.key, offline, session.readOnlyReview]);

  // Smart @ fuzzy server file search (replaces upfront 200-file dump!)
  useEffect(() => {
    if (!acQuery || acQuery.trigger !== "@" || !session.workspace) {
      setSearchedFiles([]);
      return;
    }
    // Do not let Enter commit the previous query's path during debounce.
    setSearchedFiles([]);
    const term = acQuery.term.trim();
    const ac = new AbortController();
    const timer = window.setTimeout(() => {
      const url = term
        ? `/api/workspaces/${encodeURIComponent(session.workspace)}/search?mode=name&q=${encodeURIComponent(term)}&limit=12`
        : `/api/workspaces/${encodeURIComponent(session.workspace)}/files?limit=25`;
      void api<{ matches?: { path: string }[]; entries?: { path: string; kind: string }[] }>(url, { signal: ac.signal })
        .then((res) => {
          if (ac.signal.aborted) return;
          if (res.matches) {
            setSearchedFiles(res.matches.map((m) => m.path));
          } else {
            setSearchedFiles((res.entries ?? []).filter((e) => e.kind === "file").map((e) => e.path));
          }
        })
        .catch(() => { /* ignore */ });
    }, term ? 130 : 0);
    return () => {
      window.clearTimeout(timer);
      ac.abort();
    };
  }, [acQuery, session.workspace]);

  // The queue is read when the pane opens, after the page's own changes and
  // whenever the Daemon says that it changed. A read that fails is tried again
  // by itself, since nothing else would ask until the next change.
  const queueRead = useMemo(() => {
    let latest = 0;
    return retryingRead(async () => {
      const seq = ++latest;
      const rows = parseQueueResponse(await queueDeps.request(`/api/sessions/${encodeURIComponent(session.key)}/queue`));
      if (seq === latest) setQueue(rows);
    }, { again: transient });
  }, [session.key, queueDeps]);
  const refreshQueue = queueRead.run;
  useEffect(() => {
    const stops = [
      queueRead.start(),
      streamBus.onQueue((key) => {
        if (key === session.key) void queueRead.run();
      }),
      // Why the prompts wait is part of the answer, and changes with the
      // preparation of the Worktree while the queue itself stays the same.
      streamBus.onCommandRun((run) => {
        if (run.kind === "prepare" && run.workspace === session.workspace) void queueRead.run();
      }),
    ];
    void queueRead.run();
    return () => {
      for (const stop of stops) stop();
    };
  }, [queueRead, session.key, session.workspace]);

  const queueViews = useMemo(
    () => buildQueueViews(queue, { generation, providerEpoch: provider?.epoch, providerOnline: !offline }),
    [queue, generation, provider?.epoch, offline],
  );

  // Adds whose outcome is unknown (persisted, see unsettled-queue.ts).
  const unsettled = useUnsettledAdds(session.key);

  // Settles them: queued or delivered rows disappear from this list; a
  // provably unstored one goes back into the composer (once).
  const settleUnsettled = useCallback(async () => {
    const key = session.key;
    await unsettledAdds.settle(key, async (id) => {
      const outcome = await resolveQueueAdd(queueDeps, key, id);
      return sessionScope(key) === scope ? outcome : "unknown";
    }, (add, outcome) => {
      if (outcome === "absent") {
        useUI.getState().setDraft(key, mergeDraft(useUI.getState().drafts[key] ?? "", add.text));
        toast("대기열에 추가되지 않았습니다", "info", "보낸 내용을 입력창으로 되돌렸습니다.");
      } else if (outcome === "delivered") {
        toast("이미 전달된 메시지입니다", "info");
      }
    });
    await refreshQueue();
  }, [session.key, refreshQueue, queueDeps, scope]);
  useEffect(() => {
    if (unsettledAdds.list(session.key).length > 0) void settleUnsettled();
    return streamBus.onResync(() => {
      void refreshQueue();
      if (unsettledAdds.list(session.key).length > 0) void settleUnsettled();
    });
  }, [session.key, refreshQueue, settleUnsettled]);

  // A failed bubble restores the draft; once it is re-sent from the bubble,
  // clear what was restored if the user has not changed it.
  const restoredRef = useMemo(() => {
    const key = session.key;
    return {
      get current(): RestoredPrompt | null {
        return readMemory(key, scope).restored;
      },
      set current(restored: RestoredPrompt | null) {
        writeMemory(key, { restored }, scope);
      },
    };
  }, [session.key, scope]);
  // After a reload, or in another tab, the draft may be a first prompt whose
  // send was left open: its failed bubble and the link come back with it.
  useEffect(() => {
    rehydrateHeldRequest(session.key, useUI.getState().drafts[session.key] ?? "");
  }, [session.key]);
  useEffect(() => {
    return onPendingChange(session.key, () => {
      const restored = restoredRef.current;
      if (!restored) return;
      const entry = getPendingPrompts(session.key).pending.find((p) => p.key === restored.key);
      if (entry?.state === "failed") return;
      restoredRef.current = null;
      // Discarded by the user: keep the restored draft for editing. Resolved
      // (its message reached history) or re-sent: clear it if unchanged.
      if (!entry && !wasResolved(session.key, restored.key)) return;
      if (useUI.getState().drafts[session.key] === restored.draft) clearDraft(session.key);
      setAttachments((prev) => (prev === restored.attachments ? [] : prev));
      setReferences((prev) => (prev === restored.references ? [] : prev));
    });
  }, [session.key, clearDraft, restoredRef, setAttachments, setReferences]);

  // Compute autocomplete suggestions (with smart server file hits + @git-diff / @terminal context chips + "/" prompt snippets)
  const acItems = useMemo(() => {
    if (!acQuery) return [];
    const term = acQuery.term.toLowerCase();
    if (acQuery.trigger === "/") {
      const snippetItems = snippets.map((s) => ({
        kind: "snippet" as const,
        value: s.shortcut,
        label: s.title,
        desc: `스니펫 · ${s.title}`,
        body: s.body,
      }));
      const cmds = catalog.commands.map((c) => ({ kind: "command" as const, value: c.id, label: c.name, desc: c.description || "명령" }));
      const skills = catalog.skills.map((s) => ({ kind: "skill" as const, value: s.id, label: s.name, desc: s.description || "Skill" }));
      return [...snippetItems, ...cmds, ...skills]
        .filter((i) => i.value.toLowerCase().includes(term) || i.label.toLowerCase().includes(term))
        .slice(0, 12);
    }
    const quickCtx = [
      { kind: "context" as const, value: "git-diff", label: "git-diff", desc: "이 작업 경로의 Git 변경 요약 첨부" },
      { kind: "context" as const, value: "terminal", label: "terminal", desc: "최근 터미널 출력 컨텍스트 참조" },
    ].filter((i) => !term || i.value.includes(term));
    const agents = catalog.agents
      .map((a) => ({ kind: "agent" as const, value: a.id, label: a.name, desc: a.description || "에이전트" }))
      .filter((i) => !term || i.value.toLowerCase().includes(term) || i.label.toLowerCase().includes(term));
    const files = searchedFiles.map((f) => ({ kind: "file" as const, value: f, label: f, desc: "파일" }));
    return [...quickCtx, ...agents, ...files].slice(0, 12);
  }, [acQuery, catalog, searchedFiles, snippets]);

  function updateAutocomplete(value: string, cursor: number) {
    if (session.readOnlyReview) return;
    const before = value.slice(0, cursor);
    const match = before.match(/(?:^|\s)([@/])([^\s]*)$/);
    if (match) {
      const trigger = match[1] as "@" | "/";
      const term = match[2];
      const start = cursor - term.length - 1;
      setAcQuery({ trigger, term, start });
      setAcIndex(0);
    } else {
      setAcQuery(null);
    }
  }

  /** What a "/" offers, for those who do not know of it. */
  function offerCommands() {
    const field = textareaRef.current;
    if (!field) return;
    const at = field.selectionStart;
    const before = draft.slice(0, at);
    const text = `${before}${/\S$/.test(before) ? " " : ""}/`;
    offeredSlash.current = { before: draft, after: text + draft.slice(at), at };
    setDraft(session.key, offeredSlash.current.after);
    updateAutocomplete(text, text.length);
    field.focus();
    window.requestAnimationFrame(() => field.setSelectionRange(text.length, text.length));
  }

  /** Closes the list. A "/" that only opened it goes as well. */
  function closeOffer() {
    setAcQuery(null);
    const offered = offeredSlash.current;
    offeredSlash.current = null;
    if (offered?.after !== draft) return;
    setDraft(session.key, offered.before);
    window.requestAnimationFrame(() => textareaRef.current?.setSelectionRange(offered.at, offered.at));
  }

  /** What the user types or picks. */
  function write(next: string) {
    userWrote(session.key, draft, next, scope);
    setDraft(session.key, next);
  }

  async function applyAutocomplete(item: (typeof acItems)[number]) {
    if (!acQuery || !item) return;
    const before = draft.slice(0, acQuery.start);
    const after = draft.slice(acQuery.start + acQuery.term.length + 1);
    if (item.kind === "snippet") {
      const rest = after.trimStart();
      write(`${before}${item.body}${rest ? ` ${rest}` : ""}`);
      setAcQuery(null);
      textareaRef.current?.focus();
      return;
    }
    if (item.kind === "command") {
      write(`${before}/${item.value} ${after.trimStart()}`);
    } else if (item.kind === "context") {
      if (item.value === "git-diff") {
        setAcQuery(null);
        try {
          // Read now, through the shared status: what is typed must name the files as they are.
          await workspaceGit.reload(session.workspace);
          if (sessionScope(session.key) !== scope || useUI.getState().drafts[session.key] !== draft) return;
          const read = workspaceGit.get(session.workspace);
          if (read.error !== undefined || !read.data) throw read.error ?? new Error("no Git status");
          const st = read.data;
          const changed = [...(st.staged ?? []), ...(st.unstaged ?? [])].map((f) => f.path);
          const summary = changed.length > 0
            ? `[Git 변경 (${st.branch ?? "HEAD"}): ${changed.slice(0, 12).join(", ")}${changed.length > 12 ? ` 외 ${changed.length - 12}개` : ""}] `
            : "[Git 변경 없음] ";
          setDraft(session.key, `${before}${summary}${after.trimStart()}`);
        } catch {
          if (sessionScope(session.key) !== scope || useUI.getState().drafts[session.key] !== draft) return;
          setDraft(session.key, `${before}@git-diff ${after.trimStart()}`);
        }
        textareaRef.current?.focus();
        return;
      }
      setDraft(session.key, `${before}[터미널 출력 기준] ${after.trimStart()}`);
    } else {
      if (message.count >= MAX_REFERENCES && !references.some((r) => !r.workspace && r.kind === item.kind && r.value === item.value)) {
        toast("참조는 명령을 포함해 최대 8개입니다. 기존 참조를 빼고 다시 선택하세요.", "error");
        return;
      }
      // Keep inline @value readable inside the sentence instead of deleting it!
      setDraft(session.key, `${before}@${item.value} ${after.trimStart()}`);
      setReferences((prev) =>
        prev.some((r) => !r.workspace && r.kind === item.kind && r.value === item.value)
          ? prev
          : [...prev, { kind: item.kind, value: item.value, inline: true }],
      );
    }
    setAcQuery(null);
    textareaRef.current?.focus();
  }

  async function addFiles(fileList: FileList | File[]) {
    if (session.readOnlyReview) return;
    const batch = startAttachmentRead(session.key, scope);
    try {
      for (const file of Array.from(fileList)) {
        const mime = attachmentMime(file);
        if (!fileOptions.types.includes(mime)) {
          toast("이 모델에 첨부할 수 없는 파일입니다", "error", file.name + " · " + fileOptions.hint);
          continue;
        }
        if (file.size > ATTACHMENT_BYTES) {
          toast(file.name, "error", fileLimit([], file.size));
          continue;
        }
        const dataUrl = await new Promise<string>((resolve) => {
          const reader = new FileReader();
          reader.onload = () => resolve(String(reader.result));
          reader.onerror = reader.onabort = () => resolve("");
          reader.readAsDataURL(file);
        }).catch(() => "");
        if (!batch.active()) return;
        if (!dataUrl) {
          toast("파일을 읽지 못했습니다", "error", file.name);
          continue;
        }
        // A drop or paste may have finished, or the user may have removed a
        // chip, while this file was being read. Compare against the live list.
        const current = readMemory(session.key, scope).attachments;
        const data = dataUrl.slice(dataUrl.indexOf(",") + 1);
        if (current.some((a) => a.name === file.name && a.mime === mime && a.data === data)) {
          toast("이미 첨부한 파일입니다", "info", file.name);
          continue;
        }
        const problem = fileLimit(current, fileBytes({ data }));
        if (problem) {
          toast(file.name, "error", problem);
          continue;
        }
        setAttachments([...current, {
          id: requestId(), name: file.name, mime, data,
          previewUrl: mime.startsWith("image/") ? dataUrl : undefined,
        }]);
      }
    } finally {
      batch.finish();
    }
  }

  async function interrupt() {
    if (!provider) return;
    try {
      await api(`/api/sessions/${encodeURIComponent(session.key)}/interrupt`, {
        method: "POST",
        body: { epoch: provider.epoch, generation },
      });
      toast("실행을 중단했습니다", "info");
    } catch (err) {
      toast("중단 실패", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  async function send(overrideText?: string) {
    if (sessionScope(session.key) !== scope) return;
    const direct = typeof overrideText === "string";
    if (!direct && (missingDraftParts(session.key) || limitsBlock || readingAttachments(session.key, scope))) return;
    const text = (direct ? overrideText : draft).trim();
    const pendingAttachments = direct ? [] : attachments;
    const pendingRefs = direct ? [] : references;
    if ((!text && pendingAttachments.length === 0) || offline || untrusted || !provider) return;
    if (submitting) {
      nextRef.current = { key: session.key, draft, text: overrideText };
      return;
    }
    const unavailable = pendingAttachments.find((a) => !fileOptions.types.includes(a.mime));
    if (unavailable) {
      toast("선택한 모델의 첨부 형식을 확인하세요", "error", unavailable.name + " · " + fileOptions.hint);
      return;
    }
    setSubmitting(true);
    try {
      await deliver(running, busy && runningSendMode === "queue");
    } catch (err) {
      // The Daemon refused a plain prompt because the session runs, which
      // this page did not show yet, or because its Worktree is not prepared.
      // The text goes to the queue now, through the same steps as a failed
      // prompt sent again while a run is under way.
      if (sessionScope(session.key) !== scope) return;
      const held = readMemory(session.key);
      const same = <T,>(a: readonly T[], b: readonly T[]) => a === b || (a.length === 0 && b.length === 0);
      // The composer holds what was refused, put back, and nothing the user
      // typed or attached while the request was out.
      const untouched =
        useUI.getState().drafts[session.key] === draft && same(held.attachments, pendingAttachments) && same(held.references, pendingRefs);
      let failure: unknown = err;
      if (queuesAfterRefusal(err, running, runningSendMode, untouched)) {
        failure = null;
        try {
          await deliver(false, true, err);
        } catch (again) {
          failure = again;
        }
      }
      if (failure !== null) {
        // The user decides about the next one when they know of this.
        nextRef.current = null;
        toastSendFailure(failure);
      }
    } finally {
      setSubmitting(false);
    }

    /**
     * One try at sending what the composer holds: into the queue, or to the
     * session. Only a run that is known of can be steered (`isRunning`).
     * `refusal` is why the prompt goes to the queue instead.
     */
    async function deliver(isRunning: boolean, queues: boolean, refusal?: ApiError) {
      if (!provider) return;
      const outgoing = outgoingMessage(text, pendingRefs, session.readOnlyReview || isRunning ? [] : catalog.commands, queues);
      if (outgoing.blocked) {
        toast(outgoing.usage.over ? outgoing.usage.hint : referenceUsage(outgoing.count, !!outgoing.command), "error");
        return;
      }
      const preparing = preparation || refusal?.code === WORKSPACE_PREPARING || queue.some((row) => row.reason === "prepare" || row.reason === "prepare-failed");
      // The unchanged draft restored from a failed bubble is that bubble's
      // prompt: send it again through the bubble (same request ID), never twice.
      const restored = restoredRef.current;
      const restoredEntry = restored
        ? getPendingPrompts(session.key).pending.find((p) => p.key === restored.key)
        : undefined;
      const resend =
        restored && restoredEntry?.state === "failed" && draft === restored.draft &&
        pendingAttachments === restored.attachments && pendingRefs === restored.references;
      if (resend && !queues) {
        restoredRef.current = null;
        clearDraft(session.key);
        setAttachments([]);
        setReferences([]);
        onSending?.();
        try {
          await retryPrompt(restored.key, { session, epoch: provider.epoch, generation }, isRunning);
        } catch (err) {
          if (!restoreInactiveDraft(session.key, scope, restored.draft) && !useUI.getState().drafts[session.key]) {
            setDraft(session.key, restored.draft);
          }
          setAttachments((prev) => (prev.length === 0 ? restored.attachments : prev));
          setReferences((prev) => (prev.length === 0 ? restored.references : prev));
          restoredRef.current = restored;
          throw err;
        }
        onSent?.();
        return;
      }
      if (queues) {
        // Queueing the text of a prompt that may already have reached the
        // Daemon would run it twice: check the stored receipt first.
        if (resend) {
          const check = await checkFailed(session.key, restored.key);
          if (sessionScope(session.key) !== scope) return;
          if (check !== "absent") {
            if (check === "stored") {
              restoredRef.current = null;
              clearDraft(session.key);
              setAttachments([]);
              setReferences([]);
              toast("이미 전달된 메시지입니다", "info");
            } else {
              toast(
                "전송 상태를 확인할 수 없습니다",
                "error",
                "대기열에 넣지 않았습니다. 대화의 실패한 메시지에서 '다시 시도'를 사용하세요.",
              );
            }
            return;
          }
        }
        if (pendingAttachments.length > 0) {
          toast(
            preparing
              ? "Worktree를 준비하는 동안에는 텍스트만 대기열에 넣을 수 있습니다. 첨부 파일은 준비가 끝난 뒤 보내세요."
              : `실행 중 대기열은 텍스트만 지원합니다. ${steers ? "‘지금 전달’로 바꾸거나 실행이 끝난 뒤 보내세요." : "첨부 파일은 실행이 끝난 뒤 보내세요."}`,
            "error",
          );
          return;
        }
        // A queued prompt is text: an @path there names the session's own Workspace.
        if (pendingRefs.some((r) => r.workspace || r.kind === "session")) {
          const next = preparing ? "참조를 빼거나 Worktree 준비가 끝난 뒤 보내세요."
            : steers && busy ? "‘지금 전달’로 바꾸거나 실행이 끝난 뒤 보내세요."
            : "참조를 빼거나 실행이 끝난 뒤 보내세요.";
          toast(`${BOUNDARY_TERMS.queueRefused} ${next}`, "error");
          return;
        }
        const queuedText = outgoing.body;
        if (!queuedText) return;
        const sentDraft = direct ? text : draft;
        if (!direct) {
          clearDraft(session.key);
          setReferences([]);
        }
        // The text goes back into the composer only when it provably was not
        // stored; an add whose fate is unknown stays listed until settled.
        // The prompt of a failed bubble is queued under the ID its resend
        // would take: another tab that holds it and sends it again directly
        // reaches the same receipt, and it is delivered once.
        const result = await addToQueue(
          queueDeps,
          session.key,
          queuedText,
          (id) => buildQueueMutation({ id, session, epoch: provider.epoch, generation, action: "add", text: queuedText }),
          resend ? nextRequestId(session.key, restored.key) : undefined,
        );
        await refreshQueue();
        if (result.outcome === "rejected" || result.outcome === "absent") {
          if (!restoreInactiveDraft(session.key, scope, sentDraft) && !useUI.getState().drafts[session.key]) {
            setDraft(session.key, sentDraft);
          }
          setReferences(pendingRefs);
          throw result.error;
        }
        if (sessionScope(session.key) !== scope) {
          if (result.outcome === "unknown") {
            retainInactiveAdd(session.key, scope, { id: result.id, text: queuedText, at: Date.now() });
          }
          return;
        }
        // Queued instead of re-sent: the failed bubble would be a duplicate.
        if (resend) {
          restoredRef.current = null;
          discardPending(session.key, restored.key);
        }
        if (result.outcome === "unknown") {
          if (unsettledAdds.add(session.key, { id: result.id, text: queuedText, at: Date.now() })) {
            toast("대기열 추가 결과를 확인하지 못했습니다", "error", "연결이 돌아오면 자동으로 다시 확인합니다.");
          } else {
            // Too many unsettled adds are already kept: the text stays with
            // the user instead of evicting an older one, and with this device.
            putBackUnfollowedQueueText(session.key, sentDraft);
            setReferences(pendingRefs);
            toast(
              "대기열 추가 결과를 확인하지 못했습니다",
              "error",
              "확인 대기 항목이 너무 많아 보낸 내용을 입력창에 남겼습니다. 대기열에 이미 추가됐을 수 있으니 다시 보내기 전에 대기열을 확인하세요.",
            );
          }
        } else if (result.outcome === "delivered") {
          toast("이미 전달된 메시지입니다", "info");
        } else {
          const until = preparing ? "Worktree 준비가 끝난 뒤에 보냅니다." : "세션이 실행 중이어서 끝난 뒤에 보냅니다.";
          toast("대기열에 추가했습니다", "info", refusal && until);
        }
        return;
      }

      const refsToSend: PromptPayload["references"] = pendingRefs.map(({ inline: _inline, ...ref }) => ref);
      if (outgoing.command) refsToSend.push({ kind: "command", value: outgoing.command });

      const sentDraft = direct ? text : draft;
      // With shared-state-v2 the prompt asks the Daemon to clear the draft
      // it was sent from; other devices learn it from the Daemon's event.
      const ridesClear = !direct && sharedSync.rideClear(session.key);
      if (!direct) {
        clearDraft(session.key);
        setAttachments([]);
        setReferences([]);
      }

      // Standard prompt or Steer while running: the bubble shows before the POST.
      const payload: PromptPayload = {
        text: outgoing.body,
        attachments: pendingAttachments.map((a) => ({ name: a.name, mime: a.mime, data: a.data })),
        references: refsToSend,
        delivery: isRunning && runningSendMode === "steer" ? "steer" : undefined,
        typed: (!direct && !!outgoing.command && typedCommand(session.key, text, scope)) || undefined,
      };
      const key = beginPrompt(session.key, {
        text,
        payload,
        parts: promptParts(payload, (i) => pendingAttachments[i]?.previewUrl),
        steer: isRunning,
        command: refsToSend.some((r) => r.kind === "command"),
        baselineUserIds: transcriptUserIds?.() ?? [],
      });
      onSending?.();
      // Restore draft/attachments only if the user hasn't started typing a new message
      let draftRevision: number | undefined;
      try {
        await sendTakenDraft(
          session.key,
          sentDraft,
          async () => {
            draftRevision = await submitPrompt(key, { session, epoch: provider.epoch, generation }, { clearDraft: ridesClear });
          },
          () => {
            setAttachments((prev) => (prev.length === 0 ? pendingAttachments : prev));
            setReferences((prev) => (prev.length === 0 ? pendingRefs : prev));
            restoredRef.current = { key, draft: sentDraft, attachments: pendingAttachments, references: pendingRefs };
          },
        );
      } finally {
        if (ridesClear && sessionScope(session.key) === scope) sharedSync.promptSettled(session.key, draftRevision);
      }
      onSent?.();
    }
  }
  sendDirectRef.current = send;

  // Returns the failure (null on success) so callers can tell a definite
  // answer from a lost one.
  async function mutateQueueItem(item: QueueItem, action: QueueAction): Promise<unknown | null> {
    if (!provider) return new Error("Provider가 오프라인입니다.");
    try {
      await api(`/api/sessions/${encodeURIComponent(session.key)}/queue`, {
        method: "POST",
        sessionStore: scope,
        body: buildQueueMutation({
          id: item.id,
          session,
          epoch: provider.epoch,
          generation,
          action,
          revision: item.revision,
        }),
      });
      await refreshQueue();
      return null;
    } catch (err) {
      toast("대기열 변경 실패", "error", err instanceof ApiError ? err.message : undefined);
      await refreshQueue();
      return err;
    }
  }

  // Takes a queued prompt back into the composer: removed first, so the text
  // is never both queued and in the draft.
  // A remove that committed although its answer was lost still counts; a
  // row the Daemon claimed or delivered never comes back (settleEditRemove).
  async function editQueueItem(item: QueueItem) {
    const outcome = await settleEditRemove(queueDeps, session.key, item.id, await mutateQueueItem(item, "remove"));
    if (outcome === "delivered") toast("이미 전달된 메시지입니다", "info");
    if (outcome !== "restore" || restoreInactiveDraft(session.key, scope, item.text)) return;
    setDraft(session.key, mergeDraft(useUI.getState().drafts[session.key] ?? "", item.text));
    textareaRef.current?.focus();
  }

  // A message that takes along something of another Project waits for the user's word (TransferPrompt).
  async function sendHeld(id: string, consent?: SendConsent): Promise<boolean> {
    if (!provider || sessionScope(session.key) !== scope) return false;
    onSending?.();
    try {
      return await sendWaiting(id, { session, epoch: provider.epoch, generation }, consent);
    } catch (err) {
      toastSendFailure(err);
      return false;
    }
  }

  // Next to what was written since. What is too much then, the composer says itself.
  function takeBack({ entry, id }: WaitingTransfer) {
    if (sessionScope(session.key) !== scope) return;
    const files = entry.payload.attachments.map((file) => ({
      ...file, id: requestId(), previewUrl: file.mime.startsWith("image/") ? `data:${file.mime};base64,${file.data}` : undefined,
    }));
    const refs = entry.payload.references.filter((r): r is ComposerReference => r.kind !== "command");
    setDraft(session.key, mergeDraft(useUI.getState().drafts[session.key] ?? "", entry.text));
    setAttachments((now) => [...now, ...files]);
    setReferences((now) => [...now, ...refs.filter((ref) => !now.some((known) => sameReference(known, ref)))]);
    forgetTransfer(session.key, id);
    textareaRef.current?.focus();
  }

  return (
    <div className="shrink-0 px-3 pb-3 pt-1.5 bg-bg">
      {alerts.length > 0 && dismissedBudget !== budgetKey && (
        <div
          role="status"
          data-budget-notice={budgetNotice}
          className={cn("mb-1.5 touch:mt-[10px] flex items-start gap-2 px-1 text-13", budgetNotice === "exceeded" ? "text-danger" : "text-warning")}
        >
          <div className="min-w-0 flex-1 space-y-0.5">
            {alerts.map((item) => (
              <p key={item.scope} className="[overflow-wrap:anywhere]">
                {item.scope === "global" ? t("budget.global") : sessionProject?.name ?? item.scope} · {" "}
                {item.autoPaused ? t("budget.autoPaused") : item.state === "exceeded"
                  ? t("budget.composerExceeded") : t("budget.composerWarning")}
                {item.stale && ` · ${new Date(item.at).toLocaleString()} ${t("budget.previous")}`}
              </p>
            ))}
          </div>
          <div className="-my-0.5 flex shrink-0 items-center gap-3">
            <Button size="24" onClick={() => useUI.getState().openUsage({ projects: alerts.some((item) => item.scope !== "global") ? [session.project] : [], budget: true })}>
              {t("budget.show")}
            </Button>
            <IconButton size="24" onClick={() => setDismissedBudget(budgetKey)} aria-label="예산 안내 닫기">
              <X size={13} />
            </IconButton>
          </div>
        </div>
      )}
      {untrusted && <ProjectTrustNotice {...untrusted} className="mb-2" />}
      {scoped && (
        <SessionTransfers
          session={session}
          onSend={!submitting && !offline && !untrusted && provider ? sendHeld : undefined}
          onCancel={takeBack}
        />
      )}
      <PrepareStrip workspace={session.workspace} session={session.key} run={preparation} />
      <QueueList
        items={queue}
        views={queueViews}
        unsettled={unsettled}
        onAct={(item, action) => void mutateQueueItem(item, action)}
        onEdit={(item) => void editQueueItem(item)}
        onSettle={() => void settleUnsettled()}
        onForget={(id) => unsettledAdds.remove(session.key, id)}
      />

      <div
        onDragOver={(e) => {
          // Text that is dragged goes into the field, as in any other.
          if (!e.dataTransfer.types.includes("Files")) return;
          e.preventDefault();
          setDragging(true);
        }}
        onDragLeave={(e) => {
          if (!e.currentTarget.contains(e.relatedTarget as Node)) {
            setDragging(false);
          }
        }}
        onDrop={(e) => {
          setDragging(false);
          if (e.dataTransfer.files.length === 0) return;
          e.preventDefault();
          void addFiles(e.dataTransfer.files);
        }}
        className={cn(
          "relative rounded-xl bg-panel border transition-colors",
          dragging ? "border-accent" : "border-border2 focus-within:border-accent/70",
        )}
      >
        {dragging && (
          <div className="absolute inset-0 z-10 flex items-center justify-center rounded-xl bg-panel/90 text-13 text-text pointer-events-none">
            {session.readOnlyReview ? NO_FILES_IN_REVIEW : noAnswer ?? (fileOptions.accept ? "여기에 놓으면 첨부합니다" : fileOptions.hint)}
          </div>
        )}
        {/* Keyboard-navigable @ / Autocomplete Popover */}
        {acQuery && (acItems.length > 0 || acQuery.trigger === "/") && (
          <div
            role="listbox"
            className="absolute left-2 right-2 bottom-full mb-1.5 z-30 rounded-lg bg-panel border border-border2 shadow-2xl p-1 max-h-56 overflow-y-auto"
          >
            {acItems.map((item, idx) => (
              <button
                key={`${item.kind}:${item.value}`}
                type="button"
                role="option"
                aria-selected={idx === acIndex}
                onMouseDown={(e) => { e.preventDefault(); void applyAutocomplete(item); }}
                className={cn(
                  "w-full flex items-center justify-between gap-2 px-2.5 py-1.5 touch:min-h-[44px] rounded-md text-13 text-left cursor-pointer",
                  idx === acIndex ? "bg-accent/18 text-text" : "text-dim hover:bg-panel2",
                )}
              >
                <span className="font-mono text-text truncate">
                  {item.kind === "command" || item.kind === "snippet" ? `/${item.value}` : `@${item.value}`}
                </span>
                <span className="text-12 text-faint truncate max-w-[180px]">{item.desc}</span>
              </button>
            ))}
            {acQuery.trigger === "/" && (
              <button
                type="button"
                onMouseDown={(e) => {
                  e.preventDefault();
                  setAcQuery(null);
                  useUI.getState().setSnippetsOpen(true);
                }}
                className="w-full flex items-center justify-between gap-2 px-2.5 py-1.5 touch:min-h-[44px] mt-0.5 border-t border-border/70 text-13 text-text hover:bg-panel2 rounded-b-md text-left cursor-pointer"
              >
                <span>프롬프트 스니펫 관리…</span>
                <span className="text-12 text-faint">추가·편집</span>
              </button>
            )}
          </div>
        )}

        {missingParts && (
          <div role="alert" className="flex flex-wrap items-center gap-2 px-3.5 pt-2.5 text-13">
            <p className="min-w-0 flex-1 basis-[240px]">이전 초안의 첨부 파일이나 참조가 이 창에 없습니다. 필요한 항목을 다시 선택하거나 제외한 뒤 보내세요.</p>
            <Button onClick={() => resolveDraftParts(session.key, Boolean(attachments.length || references.length))}>
              {attachments.length || references.length ? "지금 선택한 항목으로 계속" : "누락된 항목 제외"}
            </Button>
          </div>
        )}
        {/* Attachment & Reference Chips */}
        {(attachments.length > 0 || references.length > 0) && (
          <div className="flex max-h-[20dvh] flex-wrap items-center gap-1.5 touch:gap-y-[8px] overflow-y-auto px-3 pt-2.5 touch:pb-[6px]">
            {references.map((r) => (
              <span
                key={`${r.kind}:${r.workspace ?? ""}:${r.value}`}
                className="inline-flex max-w-full items-center gap-1 rounded-md bg-panel2 pl-2 pr-0.5 text-12 font-mono text-text"
              >
                <span className="truncate">{r.label ?? `@${r.value}`}</span>
                <TakeOut label="참조 빼기" onClick={() => setReferences((p) => p.filter((x) => !sameReference(x, r)))} />
              </span>
            ))}
            {attachments.map((att) => (
              <div key={att.id} className="inline-flex max-w-full items-center gap-1.5 rounded-md bg-panel2 pl-2 pr-0.5 text-12 text-text">
                {att.previewUrl ? (
                  <img src={att.previewUrl} alt={att.name} className="h-5 w-5 rounded object-cover" />
                ) : att.mime.startsWith("audio/") ? (
                  <Volume2 size={13} className="text-dim" />
                ) : (
                  <FileText size={13} className="text-dim" />
                )}
                <span className="max-w-[140px] truncate" title={att.name}>{att.name}</span>
                <span className="shrink-0 text-dim">{bytes(fileBytes(att))}</span>
                <TakeOut label={`${att.name} 첨부 삭제`} onClick={() => setAttachments((p) => p.filter((x) => x.id !== att.id))} />
              </div>
            ))}
          </div>
        )}

        {hasUsage && (
          <div role="status" data-composer-limits className="space-y-0.5 px-3.5 pt-2 text-12 text-dim tabular-nums">
            {readingFiles && <p>첨부 파일을 확인하고 있습니다.</p>}
            {attachments.length > 0 && (
              <p className={cn(attachedTooMuch && "text-danger")}>
                첨부 {attachments.length}/{MAX_ATTACHMENTS}개 · {bytes(attached)} / 10 MiB · {bytes(ATTACHMENT_BYTES - attached)} 남음
              </p>
            )}
            {message.count > 0 && (
              <p className={cn(message.count > MAX_REFERENCES && "text-danger")}>{referenceUsage(message.count, !!message.command)}</p>
            )}
            {needsText && <p className="text-warning">참조만 보낼 수 없습니다. 읽거나 비교할 내용을 입력하세요.</p>}
            {message.usage.hint && <p className={cn(message.usage.over && "text-danger")}>{message.usage.hint}</p>}
          </div>
        )}

        <textarea
          ref={textareaRef}
          rows={1}
          disabled={offline}
          value={draft}
          onChange={(e) => {
            noteUserTyping();
            const nextText = e.target.value;
            const remaining = keepReferences(references, nextText);
            if (remaining !== references) setReferences(remaining);
            write(nextText);
            updateAutocomplete(e.target.value, e.target.selectionStart ?? e.target.value.length);
          }}
          onPaste={(e) => {
            const files = Array.from(e.clipboardData.items)
              .filter((i) => i.kind === "file")
              .map((i) => i.getAsFile())
              .filter((f): f is File => Boolean(f));
            const paste = pasteDecision({
              files: files.map((f) => f.name),
              text: e.clipboardData.getData("text/plain"),
              readOnly: Boolean(session.readOnlyReview),
            });
            if (paste.preventDefault) e.preventDefault();
            if (paste.attach) void addFiles(files);
          }}
          onKeyDown={(e) => {
            if (isImeEnter(e)) return;
            if (acQuery && e.key === "Escape") {
              e.preventDefault();
              closeOffer();
              return;
            }
            if (acQuery && acItems.length > 0) {
              if (e.key === "ArrowDown") {
                e.preventDefault();
                setAcIndex((i) => (i + 1) % acItems.length);
                return;
              }
              if (e.key === "ArrowUp") {
                e.preventDefault();
                setAcIndex((i) => (i - 1 + acItems.length) % acItems.length);
                return;
              }
              if (e.key === "Enter" || e.key === "Tab") {
                e.preventDefault();
                void applyAutocomplete(acItems[acIndex]);
                return;
              }
            }
            if (e.key === "Enter" && !e.shiftKey) {
              e.preventDefault();
              void send();
            }
          }}
          placeholder={placeholder}
          className="block w-full resize-none bg-transparent px-3.5 pt-2.5 pb-1 text-14 text-text placeholder:text-faint outline-none leading-relaxed max-h-[220px]"
        />

        {/* One line. Where the names would have no room left (a microphone on a phone, during a run), it breaks between the two groups. */}
        <div className="flex flex-wrap items-center gap-x-0.5 gap-y-1 touch:gap-y-[12px] p-1.5">
          <input
            ref={fileInputRef}
            type="file"
            multiple
            accept={fileOptions.accept}
            className="hidden"
            onChange={(e) => {
              if (e.target.files) void addFiles(e.target.files);
              e.target.value = "";
            }}
          />
          <div className="flex min-w-0 flex-[1_1_176px] items-center gap-0.5">
            <AddMenu
              offline={offline}
              readOnly={Boolean(session.readOnlyReview)}
              files={{
                hint: `${fileOptions.hint} · 최대 8개 · 파일당 및 합계 10 MiB`,
                usable: Boolean(fileOptions.accept),
                onChoose: () => fileInputRef.current?.click(),
              }}
              onReferences={crossReferences ? () => setPickerOpen(true) : undefined}
              onCommands={offerCommands}
              guide={guide}
              onVoice={audio && (() => setVoiceSettings(true))}
            />
            {provider && <ModelMenu key={session.key} session={session} provider={provider} running={running} offline={offline} />}
            {provider && (
              <ModeMenu
                session={session}
                provider={provider}
                running={running}
                disabled={offline || Boolean(session.readOnlyReview)}
                onChoose={(mode) => void chooseForSession(session, "agent", mode)}
              />
            )}
          </div>
          <div className="ml-auto flex shrink-0 items-center gap-0.5">
            {busy && (
              <button type="button" onClick={() => void interrupt()} className={cn(BARE_BUTTON, "shrink-0 justify-center px-2.5 touch:min-w-[44px]")}>
                중단
              </button>
            )}
            {audio && (
              <VoiceControls key={audio.scope} session={session} audio={audio} settings={voiceSettings} onSettings={setVoiceSettings} onText={(text) => {
                const current = useUI.getState().drafts[session.key] ?? "";
                setDraft(session.key, mergeDraft(current, text));
                textareaRef.current?.focus();
              }} />
            )}
            <SendButton
              key={`send:${session.key}`}
              busy={busy}
              mode={runningSendMode}
              noSteering={steers ? undefined : preparation ? "Worktree를 준비하는 동안에는 대기열에 넣습니다." : provider?.capabilities.reasons.steering ?? "이 CLI는 실행 중에 지시를 더 받지 않습니다."}
              disabled={offline || !!untrusted || submitting || missingParts || limitsBlock || (!draft.trim() && attachments.length === 0)}
              onMode={setRunningSendMode}
              onSend={() => void send()}
            />
          </div>
        </div>
        {crossReferences && (
          <ReferencePicker
            open={pickerOpen}
            onOpenChange={setPickerOpen}
            session={session}
            existing={references}
            command={!!message.command}
            onPick={(ref) => setReferences((p) => (p.some((x) => sameReference(x, ref)) ? p : [...p, ref]))}
          />
        )}
      </div>
    </div>
  );
}

/** Takes one thing out of the message. */
function TakeOut({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <button
      type="button"
      aria-label={label}
      onClick={onClick}
      className="touch-hit size-24px touch:size-36px inline-flex shrink-0 items-center justify-center rounded-md text-faint hover:text-text cursor-pointer"
    >
      <X size={12} />
    </button>
  );
}
