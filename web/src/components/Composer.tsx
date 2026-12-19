import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import {
  ArrowDown,
  ArrowUp,
  Cpu,
  FileText,
  Gauge,
  Image as ImageIcon,
  Link2,
  ListPlus,
  Mic,
  Paperclip,
  Pencil,
  RotateCw,
  SendHorizontal,
  Sparkles,
  Square,
  Volume2,
  X,
  Zap,
} from "lucide-react";
import { api, ApiError } from "../lib/api";
import { attachmentMime, attachmentOptions } from "../lib/prompt-files";
import { isOpenCode263Provider } from "../lib/provider-version";
import { buildQueueMutation, parseQueueResponse } from "../lib/contracts";
import {
  addToQueue,
  queueNeedsPolling,
  queueViews as buildQueueViews,
  resolveQueueAdd,
  settleEditRemove,
  type QueueDeps,
} from "../lib/queue-state";
import { mergeDraft } from "../lib/draft-merge";
import { pasteDecision } from "../lib/paste-decision";
import { isImeEnter } from "../lib/shortcuts";
import { splitSlashCommand } from "../lib/slash-command";
import { needsProjectTrust } from "../lib/project-trust";
import { BOUNDARY_TERMS, hasProjectScope, offersCrossReferences, transferApprovalOf } from "../lib/project-boundary";
import type { Provider, QueueItem, Session } from "../lib/types";
import { cn, isRunningStatus } from "../lib/utils";
import { newRequestID as requestId } from "../request-id";
import { streamBus, useAppStore } from "../store/app-store";
import { unsettledAdds, useUnsettledAdds } from "../store/unsettled-queue";
import {
  beginPrompt,
  checkFailed,
  discardPending,
  getPendingPrompts,
  nextRequestId,
  onPendingChange,
  promptParts,
  retryPrompt,
  submitPrompt,
  wasResolved,
  type PromptPayload,
} from "../store/pending-prompts";
import {
  readMemory,
  subscribeMemory,
  writeMemory,
  type ComposerMemory,
  type ComposerReference,
  type RestoredPrompt,
} from "../store/composer-memory";
import { sharedSync } from "../store/shared-state";
import { putBackUnfollowedQueueText, queuesAfterRefusal, sendTakenDraft, toastSendFailure } from "../store/composer-send";
import { rehydrateHeldRequest } from "../store/held-requests";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { workspaceGit } from "../store/workspace-git";
import { ActionMenu } from "../ui/action-menu";
import { Button } from "../ui/primitives";
import { ProjectTrustNotice } from "./ProjectTrust";
import { BoundaryTransfers, ReferencePicker } from "./ProjectBoundary";


const queueDeps: QueueDeps = { request: (url, options) => api(url, options), newId: requestId };

const sameReference = (a: ComposerReference, b: ComposerReference) =>
  a.kind === b.kind && a.value === b.value && (a.workspace ?? "") === (b.workspace ?? "");

interface WorkspaceCatalog {
  commands: { id: string; name: string; description?: string }[];
  skills: { id: string; name: string; description?: string }[];
  agents: { id: string; name: string; description?: string }[];
  files: string[];
}

function useRemembered<F extends "attachments" | "references">(key: string, field: F) {
  const subscribe = useCallback((fn: () => void) => subscribeMemory(key, fn), [key]);
  const value = useSyncExternalStore(subscribe, () => readMemory(key)[field]);
  const set = useCallback(
    (u: ComposerMemory[F] | ((prev: ComposerMemory[F]) => ComposerMemory[F])) => {
      const prev = readMemory(key)[field];
      writeMemory(key, { [field]: typeof u === "function" ? u(prev) : u } as Partial<ComposerMemory>);
    },
    [key, field],
  );
  return [value, set] as const;
}

export function Composer({
  session,
  provider,
  transcriptUserIds,
  onSending,
  onSent,
}: {
  session: Session;
  provider?: Provider;
  /** Canonical user message IDs shown when a prompt is sent. */
  transcriptUserIds?: () => string[];
  /** Called synchronously when the instant bubble is added. */
  onSending?: () => void;
  onSent?: () => void;
}) {
  const generation = useAppStore((s) => s.generation);
  // A session can be older than the question (its Provider did not read
  // project config then, or an older release registered the Project): its
  // prompts are refused until the answer is given, so it is asked here too.
  const features = useAppStore((s) => s.features);
  const sessionProject = useAppStore((s) => s.projects.find((p) => p.id === session.project));
  const untrusted = needsProjectTrust(features, sessionProject, provider ? [provider] : []);
  // References to other Workspaces and to session results exist only with a
  // Daemon that keeps the Project boundary (lib/project-boundary.ts); it
  // takes them only from a Provider whose sessions it manages.
  const scoped = hasProjectScope(features);
  const crossReferences = offersCrossReferences(features, provider, session);
  const [pickerOpen, setPickerOpen] = useState(false);
  // Read the approvals the prompt waits for again after a refused send.
  const [transferTick, setTransferTick] = useState(0);
  const draft = useUI((s) => s.drafts[session.key] ?? "");
  const setDraft = useUI((s) => s.setDraft);
  const clearDraft = useUI((s) => s.clearDraft);
  const runningSendMode = useUI((s) => s.runningSendMode);
  const setRunningSendMode = useUI((s) => s.setRunningSendMode);
  const pendingQuote = useUI((s) => s.pendingQuote);
  const clearQuote = useUI((s) => s.clearQuote);

  const [attachments, setAttachments] = useRemembered(session.key, "attachments");
  const [references, setReferences] = useRemembered(session.key, "references");
  const [catalog, setCatalog] = useState<WorkspaceCatalog>({ commands: [], skills: [], agents: [], files: [] });
  const [searchedFiles, setSearchedFiles] = useState<string[]>([]);
  const [queue, setQueue] = useState<QueueItem[]>([]);
  const [submitting, setSubmitting] = useState(false);
  const [dragging, setDragging] = useState(false);
  const [speedTier, setSpeedTier] = useState<"standard" | "fast" | "ultrafast">("standard");
  const [speedBusy, setSpeedBusy] = useState(false);
  const [recording, setRecording] = useState(false);
  const [transcribing, setTranscribing] = useState(false);

  // Floating @ / / autocomplete state with full keyboard nav
  const [acQuery, setAcQuery] = useState<{ trigger: "@" | "/"; term: string; start: number } | null>(null);
  const [acIndex, setAcIndex] = useState(0);

  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const mediaRecorderRef = useRef<MediaRecorder | null>(null);
  const mediaStreamRef = useRef<MediaStream | null>(null);
  const audioChunksRef = useRef<Blob[]>([]);

  const running = isRunningStatus(session.status);
  const offline = !provider || provider.lifecycle !== "running" || !provider.health?.api;
  const hasMultimodal = features.includes("provider-multimodal-v101");
  const isOmp = provider?.protocol === "omp-acp";
  const fileOptions = attachmentOptions(provider, session.model, features);
  const isOC263 = isOpenCode263Provider(provider);

  // Insert quoted code/file reference from FilesPanel
  useEffect(() => {
    if (!pendingQuote || pendingQuote.sessionKey !== session.key) return;
    const next = draft ? `${draft}\n${pendingQuote.text}` : pendingQuote.text;
    setDraft(session.key, next);
    clearQuote();
    textareaRef.current?.focus();
  }, [pendingQuote, session.key, draft, setDraft, clearQuote]);

  // Auto-resize textarea
  useEffect(() => {
    const el = textareaRef.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${Math.min(el.scrollHeight, 220)}px`;
  }, [draft]);

  // Attachments and references are remembered per session (useRemembered);
  // only the open autocomplete is reset when the session changes.
  useEffect(() => {
    setAcQuery(null);
    setSpeedTier("standard");
  }, [session.key]);

  useEffect(() => {
    return () => {
      if (mediaRecorderRef.current && mediaRecorderRef.current.state !== "inactive") {
        try {
          mediaRecorderRef.current.stop();
        } catch { /* ignore */ }
      }
      mediaStreamRef.current?.getTracks().forEach((t) => t.stop());
      mediaRecorderRef.current = null;
      mediaStreamRef.current = null;
      audioChunksRef.current = [];
    };
  }, [session.key]);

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

  // Fetch queue on session change / status change / mutation
  const queueSeqRef = useRef(0);
  // Returns the queue it read (null when the read failed).
  const refreshQueue = useCallback(async (): Promise<QueueItem[] | null> => {
    const seq = ++queueSeqRef.current;
    try {
      const rows = parseQueueResponse(await api<unknown>(`/api/sessions/${encodeURIComponent(session.key)}/queue`));
      if (seq === queueSeqRef.current) setQueue(rows);
      return rows;
    } catch {
      return null;
    }
  }, [session.key]);

  useEffect(() => {
    void refreshQueue();
  }, [refreshQueue, session.status, generation, provider?.epoch]);

  const queueViews = useMemo(
    () => buildQueueViews(queue, { generation, providerEpoch: provider?.epoch, providerOnline: !offline }),
    [queue, generation, provider?.epoch, offline],
  );
  // Nothing pushes queue changes: poll only while the Daemon can change them.
  const pollQueue = queueNeedsPolling(queueViews, { running, providerOnline: !offline });
  useEffect(() => {
    if (!pollQueue) return;
    const timer = window.setInterval(() => void refreshQueue(), 2500);
    return () => window.clearInterval(timer);
  }, [pollQueue, refreshQueue]);

  // Adds whose outcome is unknown (persisted, see unsettled-queue.ts).
  const unsettled = useUnsettledAdds(session.key);

  // Settles them: queued or delivered rows disappear from this list; a
  // provably unstored one goes back into the composer (once).
  const settleUnsettled = useCallback(async () => {
    const key = session.key;
    await unsettledAdds.settle(key, (id) => resolveQueueAdd(queueDeps, key, id), (add, outcome) => {
      if (outcome === "absent") {
        useUI.getState().setDraft(key, mergeDraft(useUI.getState().drafts[key] ?? "", add.text));
        toast("대기열에 추가되지 않았습니다", "info", "보낸 내용을 입력창으로 되돌렸습니다.");
      } else if (outcome === "delivered") {
        toast("이미 전달된 메시지입니다", "info");
      }
    });
    await refreshQueue();
  }, [session.key, refreshQueue]);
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
        return readMemory(key).restored;
      },
      set current(restored: RestoredPrompt | null) {
        writeMemory(key, { restored });
      },
    };
  }, [session.key]);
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

  // Compute autocomplete suggestions (with smart server file hits + @git-diff / @terminal context chips)
  const acItems = useMemo(() => {
    if (!acQuery) return [];
    const term = acQuery.term.toLowerCase();
    if (acQuery.trigger === "/") {
      const cmds = catalog.commands.map((c) => ({ kind: "command" as const, value: c.id, label: c.name, desc: c.description || "명령" }));
      const skills = catalog.skills.map((s) => ({ kind: "skill" as const, value: s.id, label: s.name, desc: s.description || "Skill" }));
      return [...cmds, ...skills].filter((i) => i.value.toLowerCase().includes(term) || i.label.toLowerCase().includes(term)).slice(0, 10);
    }
    const quickCtx = [
      { kind: "context" as const, value: "git-diff", label: "git-diff", desc: "현재 워크스페이스 Git 변경 요약 첨부" },
      { kind: "context" as const, value: "terminal", label: "terminal", desc: "최근 터미널 출력 컨텍스트 참조" },
    ].filter((i) => !term || i.value.includes(term));
    const agents = catalog.agents
      .map((a) => ({ kind: "agent" as const, value: a.id, label: a.name, desc: a.description || "에이전트" }))
      .filter((i) => !term || i.value.toLowerCase().includes(term) || i.label.toLowerCase().includes(term));
    const files = searchedFiles.map((f) => ({ kind: "file" as const, value: f, label: f, desc: "파일" }));
    return [...quickCtx, ...agents, ...files].slice(0, 12);
  }, [acQuery, catalog, searchedFiles]);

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

  async function applyAutocomplete(item: (typeof acItems)[number]) {
    if (!acQuery) return;
    const before = draft.slice(0, acQuery.start);
    const after = draft.slice(acQuery.start + acQuery.term.length + 1);
    if (item.kind === "command") {
      setDraft(session.key, `${before}/${item.value} ${after.trimStart()}`);
    } else if (item.kind === "context") {
      if (item.value === "git-diff") {
        setAcQuery(null);
        try {
          // Read now, through the shared status: what is typed must name the files as they are.
          await workspaceGit.reload(session.workspace);
          const read = workspaceGit.get(session.workspace);
          if (read.error !== undefined || !read.data) throw read.error ?? new Error("no Git status");
          const st = read.data;
          const changed = [...(st.staged ?? []), ...(st.unstaged ?? [])].map((f) => f.path);
          const summary = changed.length > 0
            ? `[Git 변경 (${st.branch ?? "HEAD"}): ${changed.slice(0, 12).join(", ")}${changed.length > 12 ? ` 외 ${changed.length - 12}개` : ""}] `
            : "[Git 변경 없음] ";
          setDraft(session.key, `${before}${summary}${after.trimStart()}`);
        } catch {
          setDraft(session.key, `${before}@git-diff ${after.trimStart()}`);
        }
        textareaRef.current?.focus();
        return;
      }
      setDraft(session.key, `${before}[터미널 출력 기준] ${after.trimStart()}`);
    } else {
      // Keep inline @value readable inside the sentence instead of deleting it!
      setDraft(session.key, `${before}@${item.value} ${after.trimStart()}`);
      setReferences((prev) =>
        prev.some((r) => !r.workspace && r.kind === item.kind && r.value === item.value)
          ? prev
          : [...prev, { kind: item.kind, value: item.value }],
      );
    }
    setAcQuery(null);
    textareaRef.current?.focus();
  }

  async function addFiles(fileList: FileList | File[]) {
    if (session.readOnlyReview) return;
    const files = Array.from(fileList);
    let currentCount = attachments.length;
    for (const file of files) {
      if (currentCount >= 8) {
        toast("첨부 파일은 최대 8개까지 가능합니다", "error");
        break;
      }
      if (file.size > 10 * 1024 * 1024) {
        toast(`${file.name}: 10MB 이하 파일만 첨부할 수 있습니다`, "error");
        continue;
      }
      const mime = attachmentMime(file);
      if (!fileOptions.types.includes(mime)) {
        toast("이 모델에 첨부할 수 없는 파일입니다", "error", file.name + " · " + fileOptions.hint);
        continue;
      }
      const dataUrl = await new Promise<string>((resolve, reject) => {
        const reader = new FileReader();
        reader.onload = () => resolve(String(reader.result));
        reader.onerror = () => reject(new Error("read failed"));
        reader.readAsDataURL(file);
      }).catch(() => "");
      if (!dataUrl) {
        toast("파일을 읽지 못했습니다", "error", file.name);
        continue;
      }
      currentCount++;
      const base64 = dataUrl.split(",")[1] ?? "";
      setAttachments((prev) =>
        prev.length >= 8
          ? prev
          : [
              ...prev,
              {
                id: requestId(),
                name: file.name,
                mime,
                data: base64,
                previewUrl: mime.startsWith("image/") ? dataUrl : undefined,
              },
            ],
      );
    }
  }

  async function switchSpeed(tier: "standard" | "fast" | "ultrafast") {
    if (!provider || speedBusy) return;
    setSpeedBusy(true);
    try {
      await api(`/api/sessions/${encodeURIComponent(session.key)}/speed`, {
        method: "POST",
        body: { tier },
      });
      setSpeedTier(tier);
      const label = tier === "ultrafast" ? "Ultrafast" : tier === "fast" ? "Fast" : "표준";
      toast(`속도 티어를 ${label}(으)로 전환했습니다`, "success");
    } catch (err) {
      toast("속도 티어 전환 불가", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setSpeedBusy(false);
    }
  }

  async function toggleVoiceInput() {
    if (!provider || offline || transcribing) return;
    if (recording) {
      try {
        mediaRecorderRef.current?.stop();
      } catch {
        setRecording(false);
      }
      return;
    }
    if (!navigator.mediaDevices?.getUserMedia || typeof MediaRecorder === "undefined") {
      toast("이 브라우저에서는 마이크 녹음을 지원하지 않습니다", "error");
      return;
    }
    try {
      const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
      const mimeType = MediaRecorder.isTypeSupported("audio/webm")
        ? "audio/webm"
        : MediaRecorder.isTypeSupported("audio/mp4")
          ? "audio/mp4"
          : "";
      const recorder = mimeType ? new MediaRecorder(stream, { mimeType }) : new MediaRecorder(stream);
      audioChunksRef.current = [];
      mediaStreamRef.current = stream;
      mediaRecorderRef.current = recorder;

      recorder.ondataavailable = (ev) => {
        if (ev.data && ev.data.size > 0) audioChunksRef.current.push(ev.data);
      };
      recorder.onstop = () => {
        const chunks = audioChunksRef.current;
        audioChunksRef.current = [];
        stream.getTracks().forEach((t) => t.stop());
        mediaStreamRef.current = null;
        mediaRecorderRef.current = null;
        setRecording(false);
        if (chunks.length === 0) return;
        const mime = recorder.mimeType || mimeType || "audio/webm";
        const blob = new Blob(chunks, { type: mime });
        setTranscribing(true);
        void new Promise<string>((resolve, reject) => {
          const reader = new FileReader();
          reader.onload = () => resolve(String(reader.result));
          reader.onerror = () => reject(new Error("read failed"));
          reader.readAsDataURL(blob);
        })
          .then(async (dataUrl) => {
            const base64 = dataUrl.split(",")[1] ?? "";
            if (!base64) return;
            const res = await api<{ text?: string }>(
              `/api/providers/${encodeURIComponent(provider.id)}/audio/transcription`,
              {
                method: "POST",
                body: {
                  audio: base64,
                  mime: mime.split(";")[0],
                  project: session.project,
                  workspace: session.workspace,
                },
              },
            );
            const text = (res.text ?? "").trim();
            if (!text) {
              toast("인식된 음성이 없습니다", "info");
              return;
            }
            const cur = useUI.getState().drafts[session.key] ?? "";
            setDraft(session.key, mergeDraft(cur, text));
            textareaRef.current?.focus();
          })
          .catch((err) => {
            toast("음성 인식 실패", "error", err instanceof ApiError ? err.message : undefined);
          })
          .finally(() => {
            setTranscribing(false);
          });
      };

      recorder.start();
      setRecording(true);
    } catch {
      toast("마이크 권한을 확인할 수 없습니다", "error");
    }
  }

  async function switchOption(field: "model" | "agent", value: string, variant = "") {
    if (!provider) return;
    try {
      await api(`/api/sessions/${encodeURIComponent(session.key)}/composer`, {
        method: "PATCH",
        body: {
          project: session.project,
          workspace: session.workspace,
          epoch: provider.epoch,
          generation,
          field,
          value,
          variant,
        },
      });
    } catch (err) {
      toast("설정 변경 실패", "error", err instanceof ApiError ? err.message : undefined);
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

  async function send() {
    const text = draft.trim();
    const pendingAttachments = attachments;
    const pendingRefs = references;
    if ((!text && pendingAttachments.length === 0) || submitting || offline || !provider) return;
    const unavailable = pendingAttachments.find((a) => !fileOptions.types.includes(a.mime));
    if (unavailable) {
      toast("선택한 모델의 첨부 형식을 확인하세요", "error", unavailable.name + " · " + fileOptions.hint);
      return;
    }
    setSubmitting(true);
    try {
      await deliver(running, false);
    } catch (err) {
      // The Daemon refused a plain prompt because the session runs, which
      // this page did not show yet. Had it shown it, the text would have
      // gone to the queue: it goes there now, through the same steps as a
      // failed prompt sent again while a run is under way.
      const held = readMemory(session.key);
      const same = <T,>(a: readonly T[], b: readonly T[]) => a === b || (a.length === 0 && b.length === 0);
      // The composer holds what was refused, put back, and nothing the user
      // typed or attached while the request was out.
      const untouched =
        useUI.getState().drafts[session.key] === draft && same(held.attachments, pendingAttachments) && same(held.references, pendingRefs);
      if (transferApprovalOf(err)) setTransferTick((t) => t + 1);
      if (!queuesAfterRefusal(err, running, runningSendMode, untouched)) {
        toastSendFailure(err);
      } else {
        try {
          await deliver(true, true);
        } catch (again) {
          toastSendFailure(again);
        }
      }
    } finally {
      setSubmitting(false);
    }

    /** One try at sending what the composer holds; `isRunning` is whether the session runs as far as is known. */
    async function deliver(isRunning: boolean, afterRefusal: boolean) {
      if (!provider) return;
      // The unchanged draft restored from a failed bubble is that bubble's
      // prompt: send it again through the bubble (same request ID), never twice.
      const restored = restoredRef.current;
      const restoredEntry = restored
        ? getPendingPrompts(session.key).pending.find((p) => p.key === restored.key)
        : undefined;
      const resend =
        restored && restoredEntry?.state === "failed" && draft === restored.draft &&
        pendingAttachments === restored.attachments && pendingRefs === restored.references;
      if (resend && !(isRunning && runningSendMode === "queue")) {
        restoredRef.current = null;
        clearDraft(session.key);
        setAttachments([]);
        setReferences([]);
        onSending?.();
        try {
          await retryPrompt(restored.key, { session, epoch: provider.epoch, generation }, isRunning);
        } catch (err) {
          if (!useUI.getState().drafts[session.key]) setDraft(session.key, restored.draft);
          setAttachments((prev) => (prev.length === 0 ? restored.attachments : prev));
          setReferences((prev) => (prev.length === 0 ? restored.references : prev));
          restoredRef.current = restored;
          throw err;
        }
        onSent?.();
        return;
      }
      // Queue mode while running
      if (isRunning && runningSendMode === "queue") {
        // Queueing the text of a prompt that may already have reached the
        // Daemon would run it twice: check the stored receipt first.
        if (resend) {
          const check = await checkFailed(session.key, restored.key);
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
          toast("실행 중 대기열은 텍스트만 지원합니다. 즉시 전달(Steer)로 전환하거나 완료 후 전송하세요.", "error");
          return;
        }
        // A queued prompt is text: an @path there names the session's own Workspace.
        if (pendingRefs.some((r) => r.workspace || r.kind === "session")) {
          toast(BOUNDARY_TERMS.queueRefused, "error");
          return;
        }
        const refPrefix = pendingRefs.length > 0 ? pendingRefs.map((r) => `@${r.value}`).join(" ") + " " : "";
        const queuedText = `${refPrefix}${text}`.trim();
        if (!queuedText) return;
        const sentDraft = draft;
        clearDraft(session.key);
        setReferences([]);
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
          if (!useUI.getState().drafts[session.key]) setDraft(session.key, sentDraft);
          setReferences(pendingRefs);
          throw result.error;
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
          toast("대기열에 추가했습니다", "info", afterRefusal ? "세션이 실행 중이어서 지금 실행이 끝난 뒤에 보냅니다." : undefined);
        }
        return;
      }

      // Check slash command (e.g. "/compact ...") -> dispatched via /prompt with native command reference
      const refsToSend: PromptPayload["references"] = [...pendingRefs];
      let promptText = text;
      const slash = !session.readOnlyReview && !isRunning ? splitSlashCommand(text) : null;
      if (slash) {
        const matchedCmd = catalog.commands.find((c) => c.id === slash.name || c.name === slash.name);
        if (matchedCmd) {
          refsToSend.push({ kind: "command", value: matchedCmd.id });
          // The argument goes out as typed: line breaks and indentation are part of it.
          promptText = slash.args.trim() ? slash.args : text;
        }
      }

      const sentDraft = draft;
      // With shared-state-v2 the prompt asks the Daemon to clear the draft
      // it was sent from; other devices learn it from the Daemon's event.
      const ridesClear = sharedSync.rideClear(session.key);
      clearDraft(session.key);
      setAttachments([]);
      setReferences([]);

      // Standard prompt or Steer while running: the bubble shows before the POST.
      const payload: PromptPayload = {
        text: promptText,
        attachments: pendingAttachments.map((a) => ({ name: a.name, mime: a.mime, data: a.data })),
        references: refsToSend,
        delivery: isRunning && runningSendMode === "steer" ? "steer" : undefined,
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
        if (ridesClear) sharedSync.promptSettled(session.key, draftRevision);
      }
      onSent?.();
    }
  }

  // Returns the failure (null on success) so callers can tell a definite
  // answer from a lost one.
  async function mutateQueueItem(item: QueueItem, action: "remove" | "up" | "down" | "resume"): Promise<unknown | null> {
    if (!provider) return new Error("Provider가 오프라인입니다.");
    try {
      await api(`/api/sessions/${encodeURIComponent(session.key)}/queue`, {
        method: "POST",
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
    if (outcome !== "restore") return;
    setDraft(session.key, mergeDraft(useUI.getState().drafts[session.key] ?? "", item.text));
    textareaRef.current?.focus();
  }

  const variants = session.model && provider?.variants ? provider.variants[session.model] ?? [] : [];

  return (
    <div className="shrink-0 px-3 pb-3 pt-1.5 bg-bg">
      {untrusted && sessionProject && <ProjectTrustNotice project={sessionProject} className="mb-2" />}
      {scoped && <BoundaryTransfers session={session} tick={transferTick} />}
      {/* Queued follow-up messages */}
      {(queue.length > 0 || unsettled.length > 0) && (
        <div className="mb-2 rounded-lg bg-panel border border-border p-2 space-y-1" aria-label="대기 중인 후속 요청">
          <div className="text-[12px] font-semibold text-dim flex items-center gap-1.5">
            <ListPlus size={12} className="text-accent" /> 대기 중인 후속 요청 ({queue.length + unsettled.length})
          </div>
          {unsettled.map((add) => (
            <div key={add.id} data-queue-phase="unsettled" className="rounded px-2 py-1 text-[12px] bg-warning/8 border border-warning/30">
              <div className="flex items-center gap-1.5">
                <span className="shrink-0 rounded px-1.5 py-px text-[12px] font-medium bg-warning/15 text-warning">확인 중</span>
                <span className="flex-1 truncate text-text" title={add.text}>{add.text}</span>
              </div>
              <div className="mt-0.5 pl-0.5 text-[12px] text-dim">
                대기열에 들어갔는지 아직 확인하지 못했습니다. 다시 보내지 말고 확인을 기다리세요.
              </div>
              <div className="mt-1 flex flex-wrap items-center gap-1.5">
                <Button size="xs" variant="ghost" className="h-6" onClick={() => void settleUnsettled()}>
                  <RotateCw size={11} /> 다시 확인
                </Button>
                <Button
                  size="xs"
                  variant="ghost"
                  className="h-6 hover:text-danger"
                  title="목록에서만 지웁니다. 이미 대기열에 들어갔다면 그대로 전송됩니다."
                  onClick={() => unsettledAdds.remove(session.key, add.id)}
                >
                  <X size={11} /> 지우기
                </Button>
              </div>
            </div>
          ))}
          {queue.map((q, idx) => {
            const view = queueViews[idx];
            const movable = (other: number) => queueViews[other]?.canMove;
            return (
              <div
                key={q.id}
                data-queue-phase={view.phase}
                data-queue-held={view.heldBack || undefined}
                className={cn(
                  "rounded px-2 py-1 text-[12px]",
                  view.phase === "stopped" ? "bg-warning/8 border border-warning/30" : "bg-panel2/60",
                )}
              >
                <div className="flex items-center gap-1.5">
                  <span
                    className={cn(
                      "shrink-0 rounded px-1.5 py-px text-[12px] font-medium",
                      view.phase === "stopped"
                        ? "bg-warning/15 text-warning"
                        : view.phase === "sending"
                          ? "bg-accent/15 text-accent"
                          : "bg-panel3 text-dim",
                    )}
                  >
                    {view.label}
                  </span>
                  <span className="flex-1 truncate text-text" title={q.text}>{q.text}</span>
                  {view.canMove && idx > 0 && movable(idx - 1) && (
                    <button
                      type="button"
                      aria-label="대기열 위로 이동"
                      onClick={() => void mutateQueueItem(q, "up")}
                      className="text-faint hover:text-text cursor-pointer"
                    >
                      <ArrowUp size={12} />
                    </button>
                  )}
                  {view.canMove && idx < queue.length - 1 && movable(idx + 1) && (
                    <button
                      type="button"
                      aria-label="대기열 아래로 이동"
                      onClick={() => void mutateQueueItem(q, "down")}
                      className="text-faint hover:text-text cursor-pointer"
                    >
                      <ArrowDown size={12} />
                    </button>
                  )}
                  {view.canEdit && view.phase !== "stopped" && (
                    <button
                      type="button"
                      aria-label="대기열 항목 편집"
                      title="입력창으로 가져오기"
                      onClick={() => void editQueueItem(q)}
                      className="text-faint hover:text-text cursor-pointer"
                    >
                      <Pencil size={12} />
                    </button>
                  )}
                  {view.canRemove && view.phase !== "stopped" && (
                    <button
                      type="button"
                      aria-label="대기열 항목 삭제"
                      onClick={() => void mutateQueueItem(q, "remove")}
                      className="text-faint hover:text-danger cursor-pointer"
                    >
                      <X size={12} />
                    </button>
                  )}
                </div>
                {view.reason && <div className="mt-0.5 pl-0.5 text-[12px] text-dim">{view.reason}</div>}
                {view.phase === "stopped" && (
                  <div className="mt-1 flex flex-wrap items-center gap-1.5">
                    {view.canResume && (
                      <Button size="xs" variant="secondary" className="h-6" onClick={() => void mutateQueueItem(q, "resume")}>
                        <RotateCw size={11} /> 다시 보내기
                      </Button>
                    )}
                    {view.canEdit && (
                      <Button size="xs" variant="ghost" className="h-6" onClick={() => void editQueueItem(q)}>
                        <Pencil size={11} /> 편집
                      </Button>
                    )}
                    {view.canRemove && (
                      <Button size="xs" variant="ghost" className="h-6 hover:text-danger" onClick={() => void mutateQueueItem(q, "remove")}>
                        <X size={11} /> 삭제
                      </Button>
                    )}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}

      {/* Composer Box */}
      <div
        onDragOver={(e) => { e.preventDefault(); setDragging(true); }}
        onDragLeave={(e) => {
          if (!e.currentTarget.contains(e.relatedTarget as Node)) {
            setDragging(false);
          }
        }}
        onDrop={(e) => {
          e.preventDefault();
          setDragging(false);
          if (e.dataTransfer.files.length > 0) void addFiles(e.dataTransfer.files);
        }}
        className={cn(
          "relative rounded-xl bg-panel border transition-colors",
          dragging ? "border-accent ring-2 ring-accent/25" : "border-border2 focus-within:border-accent/70",
        )}
      >
        {/* Keyboard-navigable @ / Autocomplete Popover */}
        {acQuery && acItems.length > 0 && (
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
                  "w-full flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-md text-[12px] text-left cursor-pointer",
                  idx === acIndex ? "bg-accent/18 text-text" : "text-dim hover:bg-panel2",
                )}
              >
                <span className="font-mono text-text truncate">
                  {item.kind === "command" ? `/${item.value}` : `@${item.value}`}
                </span>
                <span className="text-[12px] text-faint truncate max-w-[180px]">{item.desc}</span>
              </button>
            ))}
          </div>
        )}

        {/* Attachment & Reference Chips */}
        {(attachments.length > 0 || references.length > 0) && (
          <div className="flex flex-wrap items-center gap-1.5 px-3 pt-2.5">
            {references.map((r) => (
              <span
                key={`${r.kind}:${r.workspace ?? ""}:${r.value}`}
                className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md bg-accent/12 border border-accent/30 text-[12px] font-mono text-accent max-w-full"
              >
                <span className="truncate">{r.label ?? `@${r.value}`}</span>
                <button
                  type="button"
                  aria-label="참조 빼기"
                  onClick={() => setReferences((p) => p.filter((x) => !sameReference(x, r)))}
                  className="hover:text-text cursor-pointer"
                >
                  <X size={11} />
                </button>
              </span>
            ))}
            {attachments.map((att) => (
              <div
                key={att.id}
                className="inline-flex items-center gap-1.5 px-2 py-1 rounded-md bg-panel2 border border-border text-[12px] text-text"
              >
                {att.previewUrl ? (
                  <img src={att.previewUrl} alt={att.name} className="h-6 w-6 rounded object-cover" />
                ) : att.mime.startsWith("audio/") ? (
                  <Volume2 size={13} className="text-accent" />
                ) : (
                  <FileText size={13} className="text-dim" />
                )}
                <span className="max-w-[140px] truncate">{att.name}</span>
                <button
                  type="button"
                  onClick={() => setAttachments((p) => p.filter((x) => x.id !== att.id))}
                  className="text-faint hover:text-danger cursor-pointer"
                >
                  <X size={12} />
                </button>
              </div>
            ))}
          </div>
        )}

        {/* Running-State Mode Toggle (Queue vs Steer) */}
        {running && (
          <div className="flex items-center justify-between gap-2 px-3 pt-2 text-[12px]">
            <div className="flex items-center gap-1">
              <button
                type="button"
                onClick={() => setRunningSendMode("queue")}
                className={cn(
                  "inline-flex items-center gap-1 px-2 py-0.5 rounded border cursor-pointer",
                  runningSendMode === "queue"
                    ? "bg-accent/15 border-accent/45 text-accent font-medium"
                    : "bg-panel2 border-border text-dim hover:text-text",
                )}
              >
                <ListPlus size={11} /> 완료 후 대기열 전송
              </button>
              <button
                type="button"
                onClick={() => setRunningSendMode("steer")}
                className={cn(
                  "inline-flex items-center gap-1 px-2 py-0.5 rounded border cursor-pointer",
                  runningSendMode === "steer"
                    ? "bg-warning/15 border-warning/45 text-warning font-medium"
                    : "bg-panel2 border-border text-dim hover:text-text",
                )}
              >
                <Zap size={11} /> 실행 중 즉시 지시
              </button>
            </div>
            <span className="text-faint hidden sm:inline">Enter로 전송</span>
          </div>
        )}

        {/* Textarea */}
        <textarea
          ref={textareaRef}
          rows={1}
          disabled={offline}
          value={draft}
          onChange={(e) => {
            setDraft(session.key, e.target.value);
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
              if (e.key === "Escape") {
                e.preventDefault();
                setAcQuery(null);
                return;
              }
            }
            if (e.key === "Enter" && !e.shiftKey) {
              e.preventDefault();
              void send();
            }
          }}
          placeholder={
            offline
              ? "Provider가 오프라인입니다. 설정에서 Provider를 시작하세요."
              : running
                ? runningSendMode === "steer"
                  ? "실행 중인 에이전트에 즉시 지시…"
                  : "이어서 실행할 메시지…"
                : "메시지 입력… (@ 참조, / 명령)"
          }
          className="w-full resize-none bg-transparent px-3.5 pt-2.5 pb-2 text-[13.5px] text-text placeholder:text-faint outline-none leading-relaxed max-h-[220px]"
        />

        {/* Bottom Toolbar */}
        <div className="flex items-center justify-between gap-2 px-2.5 pb-2 pt-1 border-t border-border/60">
          <div className="flex flex-wrap items-center gap-1 min-w-0">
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
            <button
              type="button"
              disabled={offline || session.readOnlyReview || !fileOptions.accept}
              onClick={() => fileInputRef.current?.click()}
              title={fileOptions.hint}
              aria-label="파일 첨부"
              className="h-7 w-7 inline-flex items-center justify-center rounded-md text-dim hover:text-text hover:bg-panel2 cursor-pointer disabled:opacity-40"
            >
              <Paperclip size={14} />
            </button>
            {hasMultimodal && isOC263 && !session.readOnlyReview && (
              <button
                type="button"
                disabled={offline || transcribing}
                onClick={() => void toggleVoiceInput()}
                title={recording ? "녹음 종료 및 음성 인식" : transcribing ? "음성 인식 중…" : "음성 입력 (OpenCode STT)"}
                aria-label={recording ? "녹음 중지" : "음성 입력"}
                data-voice-input
                className={cn(
                  "h-7 w-7 inline-flex items-center justify-center rounded-md cursor-pointer disabled:opacity-40",
                  recording ? "bg-danger/20 text-danger" : "text-dim hover:text-text hover:bg-panel2",
                )}
              >
                {recording ? <Square size={12} className="fill-current" /> : <Mic size={14} />}
              </button>
            )}
            {crossReferences && (
              <button
                type="button"
                disabled={offline}
                onClick={() => setPickerOpen(true)}
                title={BOUNDARY_TERMS.pickerButton}
                aria-label={BOUNDARY_TERMS.pickerButton}
                data-boundary="picker-open"
                className="h-7 w-7 inline-flex items-center justify-center rounded-md text-dim hover:text-text hover:bg-panel2 cursor-pointer disabled:opacity-40"
              >
                <Link2 size={14} />
              </button>
            )}
            {crossReferences && (
              <ReferencePicker
                open={pickerOpen}
                onOpenChange={setPickerOpen}
                session={session}
                onPick={(ref) => setReferences((p) => (p.some((x) => sameReference(x, ref)) ? p : [...p, ref]))}
              />
            )}

            {/* Inline Model Popover */}
            {provider && (
              <ActionMenu
                align="start"
                trigger={
                  <button
                    type="button"
                    disabled={running || offline}
                    className="inline-flex items-center gap-1 px-2 h-7 rounded-md bg-panel2/70 hover:bg-panel3 border border-border text-[12px] font-mono text-text max-w-[200px] truncate cursor-pointer disabled:opacity-50"
                  >
                    <Cpu size={12} className="text-accent shrink-0" />
                    <span className="truncate">{session.model || provider.defaultModel || "모델"}</span>
                  </button>
                }
                items={provider.models.map((m) => ({
                  label: m === provider.defaultModel ? `★ ${m}` : m,
                  onSelect: () => void switchOption("model", m),
                }))}
              />
            )}

            {/* Inline Agent Mode Popover */}
            {provider && provider.agents.length > 0 && (
              <ActionMenu
                align="start"
                trigger={
                  <button
                    type="button"
                    disabled={running || offline || session.readOnlyReview}
                    className="inline-flex items-center gap-1 px-2 h-7 rounded-md bg-panel2/70 hover:bg-panel3 border border-border text-[12px] text-dim hover:text-text cursor-pointer disabled:opacity-50"
                  >
                    <Sparkles size={11} className="text-violet shrink-0" />
                    <span>{session.agent || provider.agents[0]}</span>
                  </button>
                }
                items={provider.agents.map((a) => ({
                  label: a,
                  onSelect: () => void switchOption("agent", a),
                }))}
              />
            )}

            {/* Inline Reasoning Effort Popover */}
            {variants.length > 0 && session.model && (
              <ActionMenu
                align="start"
                trigger={
                  <button
                    type="button"
                    disabled={running || offline}
                    className="inline-flex items-center gap-1 px-2 h-7 rounded-md bg-panel2/70 hover:bg-panel3 border border-border text-[12px] text-dim hover:text-text cursor-pointer disabled:opacity-50"
                  >
                    <span>추론: {session.variant || "기본"}</span>
                  </button>
                }
                items={[
                  { label: "기본", onSelect: () => void switchOption("model", session.model!, "") },
                  ...variants.map((v) => ({
                    label: v,
                    onSelect: () => void switchOption("model", session.model!, v),
                  })),
                ]}
              />
            )}

            {/* OMP ACP Speed Tier Popover */}
            {hasMultimodal && isOmp && !session.readOnlyReview && (
              <ActionMenu
                align="start"
                trigger={
                  <button
                    type="button"
                    disabled={running || offline || speedBusy}
                    data-speed-tier={speedTier}
                    className="inline-flex items-center gap-1 px-2 h-7 rounded-md bg-panel2/70 hover:bg-panel3 border border-border text-[12px] text-dim hover:text-text cursor-pointer disabled:opacity-50"
                  >
                    <Gauge size={11} className="text-accent shrink-0" />
                    <span>속도: {speedTier === "ultrafast" ? "Ultrafast" : speedTier === "fast" ? "Fast" : "표준"}</span>
                  </button>
                }
                items={[
                  { label: "표준 (standard)", onSelect: () => void switchSpeed("standard") },
                  { label: "Fast (/fast)", onSelect: () => void switchSpeed("fast") },
                  { label: "Ultrafast (/ultrafast)", onSelect: () => void switchSpeed("ultrafast") },
                ]}
              />
            )}

            {dragging && (
              <span className="inline-flex items-center gap-1 text-[12px] text-accent">
                <ImageIcon size={12} /> 여기에 놓아 첨부
              </span>
            )}
          </div>

          <div className="flex items-center gap-1.5 shrink-0">
            {running && (
              <Button size="xs" variant="danger" onClick={() => void interrupt()} className="h-7">
                <Square size={11} className="fill-current" /> 중단
              </Button>
            )}
            <Button
              type="button"
              size="xs"
              variant="primary"
              disabled={offline || submitting || (!draft.trim() && attachments.length === 0)}
              onClick={() => void send()}
              aria-label="메시지 전송"
              className="h-7 px-2.5"
            >
              {running ? (
                runningSendMode === "steer" ? (
                  <>
                    <SendHorizontal size={12} /> 지시
                  </>
                ) : (
                  <>
                    <ListPlus size={12} /> 대기
                  </>
                )
              ) : (
                <ArrowUp size={14} />
              )}
            </Button>
          </div>
        </div>
      </div>
    </div>
  );
}
