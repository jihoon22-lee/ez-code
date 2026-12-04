import { newRequestID } from "./request-id";
import { useEffect, useState } from "react";
import { create } from "zustand";
import {
  api,
  running,
  sessionConnection,
  sessionOptionsAvailable,
  useStore,
  type Session,
  type Provider,
} from "./state";
import {
  forgetAttempt,
  loadAttempt,
  storeAttempt,
  type NativeReference,
  type PromptAttachment,
  type PromptAttempt,
  type PromptReceipt,
} from "./prompt-delivery";

type Entry = {
  refs?: NativeReference[];
  attachments?: PromptAttachment[];
  text: string;
  edit: number;
  pending?: boolean;
  readingFile?: boolean;
  attempt?: PromptAttempt;
  sentEdit?: number;
  unseen?: boolean;
  issue?: { scope: string; text: string };
};
const useComposers = create<{ entries: Record<string, Entry> }>(() => ({
  entries: {},
}));

function readDraft(key: string): Entry {
  try {
    return {
      refs: JSON.parse(localStorage.getItem("ez.nativeRefs:"+key) ?? "[]"),
      attachments: JSON.parse(localStorage.getItem("ez.files:"+key) ?? "[]"),
      text: localStorage.getItem("ez.draft:" + key) ?? "",
      edit: 0,
      attempt: loadAttempt(key),
    };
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

function setDraftFiles(key: string, attachments: PromptAttachment[]) {
  const slot = "ez.files:" + key;
  try {
    if (attachments.length) localStorage.setItem(slot, JSON.stringify(attachments));
    else localStorage.removeItem(slot);
  } catch {
    throw Error("첨부 파일을 저장할 브라우저 공간이 부족합니다.");
  }
  updateEntry(key, (before) => ({ ...before, attachments, edit: before.edit + 1 }));
}

function setDraftRefs(key:string,refs:NativeReference[]) {
  if (refs.length) localStorage.setItem("ez.nativeRefs:"+key,JSON.stringify(refs));
  else localStorage.removeItem("ez.nativeRefs:"+key);
  updateEntry(key,before=>({...before,refs,edit:before.edit+1}));
}

async function attachDraftFile(key: string, file: File) {
  const draft = entryFor(key);
  if (draft.readingFile || draft.pending || draft.attempt) return;
  if (file.size > 1024 * 1024) throw Error("첨부 파일은 1 MiB까지 지원합니다.");
  updateEntry(key, (before) => ({ ...before, readingFile: true }));
  try {
    if (!file.type.startsWith("image/")) {
      if (file.size > 40000) throw Error("텍스트 첨부는 40 KB까지 지원합니다.");
      const content = new TextDecoder("utf-8", { fatal: true }).decode(await file.arrayBuffer());
      const next = entryFor(key).text + "\n\n" + file.name + "\n" + content;
      if (content.includes("\0") || new TextEncoder().encode(next).length > 65536)
        throw Error("UTF-8 텍스트 파일과 메시지 길이를 확인하세요.");
      editDraft(key, next);
      return;
    }
    const files = entryFor(key).attachments ?? [];
    if (!["image/png", "image/jpeg", "image/gif", "image/webp"].includes(file.type) || files.length >= 4)
      throw Error("PNG, JPEG, GIF, WebP 이미지를 네 개까지 첨부할 수 있습니다.");
    const totalBytes = files.reduce((total, f) =>
      total + f.data.length * 3 / 4 - (f.data.endsWith("==") ? 2 : f.data.endsWith("=") ? 1 : 0), file.size);
    if (totalBytes > 1024 * 1024) throw Error("전체 이미지 크기는 1 MiB까지 지원합니다.");
    const data = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve(String(reader.result).split(",")[1]);
      reader.onerror = () => reject(Error("파일을 읽지 못했습니다."));
      reader.readAsDataURL(file);
    });
    setDraftFiles(key, [...files, { name: file.name, mime: file.type, data }]);
  } finally {
    updateEntry(key, (before) => ({ ...before, readingFile: false }));
  }
}

export function usePromptComposer(
  session: Session,
  provider: Provider | undefined,
  scope: string,
  connected: boolean,
) {
  const key = session.key;
  const current = useComposers((state) => state.entries[key]) ?? readDraft(key);
  const canPrompt = !!provider && sessionOptionsAvailable(session, provider);
  const issue = current.issue?.scope === scope ? current.issue.text : "";

  const attempt = current.attempt;
  const [receiptRefresh, refreshReceipt] = useState(0);
  const receiptURL =
    "/api/sessions/" + encodeURIComponent(key) + "/prompt-receipts/";

  function applyReceipt(saved: PromptAttempt, receipt: PromptReceipt) {
    if (
      receipt?.requestID !== saved.id ||
      entryFor(key).attempt?.id !== saved.id
    )
      return;
    if (receipt.status === "unseen" || receipt.status === "uncertain") {
      updateEntry(key, (before) => ({
        ...before,
        unseen: receipt.status === "unseen",
      }));
      return;
    }
    if (receipt.status !== "accepted" && receipt.status !== "rejected") return;
    // An edit made while this operation was pending belongs to the next turn.
    if (
      receipt.status === "accepted" &&
      entryFor(key).text === saved.text && JSON.stringify(entryFor(key).attachments ?? [])===JSON.stringify(saved.attachments ?? []) &&
      JSON.stringify(entryFor(key).refs ?? [])===JSON.stringify(saved.native?.references ?? []) && entryFor(key).edit === (entryFor(key).sentEdit ?? 0)
    ) {
      updateEntry(key, (before) => ({ ...before, text: "", attachments: [], refs: [], edit: before.edit + 1 }));
      // Other tabs keep their own composer in memory but persist drafts here
      // too. Only erase the shared draft if it still belongs to this send.
      const draftKey = "ez.draft:" + key;
      if (loadAttempt(key)?.id === saved.id && localStorage.getItem(draftKey) === saved.text) {
        localStorage.removeItem(draftKey);
        if(localStorage.getItem("ez.nativeRefs:"+key)===JSON.stringify(saved.native?.references??[]))localStorage.removeItem("ez.nativeRefs:"+key);
        if (localStorage.getItem("ez.files:"+key)===JSON.stringify(saved.attachments ?? [])) localStorage.removeItem("ez.files:"+key);
      }
    }
    forgetAttempt(key, saved.id);
    updateEntry(key, (before) => ({
      ...before,
      attempt: undefined,
      unseen: false,
      issue:
        receipt.status === "rejected"
          ? {
              scope,
              text: "Provider가 전송을 거절했습니다. 초안을 확인하세요.",
            }
          : undefined,
    }));
  }

  useEffect(() => {
    if (
      !attempt ||
      !scope ||
      !connected ||
      current.pending ||
      attempt.project !== session.project ||
      attempt.workspace !== session.workspace
    )
      return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    let delay = 2000;
    const observe = async () => {
      try {
        const receipt = await api<PromptReceipt>(
          receiptURL + attempt.id,
          undefined,
          controller.signal,
        );
        if (!controller.signal.aborted) applyReceipt(attempt, receipt);
      } catch {
        // A failed read cannot establish whether Native accepted the prompt.
      }
      if (
        !controller.signal.aborted &&
        entryFor(key).attempt?.id === attempt.id
      ) {
        timer = setTimeout(observe, delay);
        delay = Math.min(30000, delay * 2);
      }
    };
    void observe();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [
    attempt?.id,
    connected,
    current.pending,
    scope,
    receiptRefresh,
    session.project,
    session.workspace,
  ]);

  async function mutate(action: "prompt" | "interrupt" | "steer", retry = false) {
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
      action !== "interrupt" &&
      (draft.readingFile || !sessionOptionsAvailable(target, serving) ||
        (running(target.status) !== (action==="steer" || (retry && draft.attempt?.native?.delivery==="steer"))) ||
        (!retry && !!draft.attempt) ||
        (!retry && !draft.text.trim()))
    )
      return;
    if (action === "interrupt" && !running(target.status)) return;
    updateEntry(key, (before) => ({
      ...before,
      pending: true,
      issue: undefined,
    }));
    let saved: PromptAttempt | undefined;
    try {
      if (action !== "interrupt") {
        const existing = loadAttempt(key);
        if (existing && !retry) {
          updateEntry(key, (before) => ({ ...before, attempt: existing }));
          return;
        }
        if (
          retry &&
          (!existing ||
            existing.id !== draft.attempt?.id ||
            !draft.unseen ||
            existing.project !== target.project ||
            existing.workspace !== target.workspace ||
            existing.epoch !== serving.epoch ||
            existing.generation !== latest.generation)
        )
          return;
        saved = existing ?? {
          id: newRequestID(),
          native: action==="steer" || draft.refs?.length ? {delivery: action==="steer" ? "steer" : undefined, references: draft.refs} : undefined,
          text: draft.text,
          attachments: draft.attachments?.length ? draft.attachments : undefined,
          project: target.project,
          workspace: target.workspace,
          epoch: serving.epoch!,
          generation: latest.generation,
        };
        storeAttempt(key, saved);
        updateEntry(key, (before) => ({
          ...before,
          attempt: saved,
          sentEdit: retry ? before.sentEdit : draft.edit,
          unseen: false,
        }));
      }
      const receipt = await api<PromptReceipt>(
        "/api/sessions/" + encodeURIComponent(key) + "/" + (action==="steer"?"prompt":action),
        {
          epoch: serving.epoch,
          generation: latest.generation,
          ...(saved ? { text: saved.text, native: saved.native, attachments: saved.attachments, requestID: saved.id, project: saved.project, workspace: saved.workspace } : {}),
        },
      );
      if (saved) applyReceipt(saved, receipt);
    } catch (error) {
      // Even a proxy error cannot prove that the daemon never saw this ID.
      // Only a matching receipt can settle it automatically.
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

  return {
    current,
    canPrompt,
    issue,
    attempt,
    mutate,
    setRefs: (refs:NativeReference[])=>setDraftRefs(key,refs),
    setFiles: (attachments: PromptAttachment[]) => setDraftFiles(key, attachments),
    attachFile: (file: File) => attachDraftFile(key, file),
    editText: (text: string) => editDraft(key, text),
    dismissIssue: () =>
      updateEntry(key, (before) => ({ ...before, issue: undefined })),
    checkReceipt: () => refreshReceipt((n) => n + 1),
    stopChecking: () => {
      if (
        !attempt ||
        !window.confirm(
          "이전 메시지가 실행됐을 수 있습니다. 확인을 끝내고 새 전송을 작성할까요?",
        )
      )
        return;
      forgetAttempt(key, attempt.id);
      updateEntry(key, (before) => ({
        ...before,
        attempt: undefined,
        unseen: false,
        issue: undefined,
      }));
    },
  };
}
