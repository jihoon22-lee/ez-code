import { useCallback, useEffect, useRef, useState } from "react";
import { Paperclip, ListPlus } from "lucide-react";
import {
  api,
  providerOnline,
  running,
  type Provider,
  type Session,
} from "./state";
import { newRequestID } from "./request-id";
import type { PromptAttachment } from "./prompt-delivery";

type Queued = {
  id: string;
  text: string;
  epoch: string;
  generation: string;
  state: string;
  revision: number;
};
type Entry = { name: string; path: string; kind: string };
type Props = {
  session: Session;
  provider?: Provider;
  generation: string;
  connected: boolean;
  text: string;
  edit: (text: string) => void;
  files: PromptAttachment[];
  setFiles: (files: PromptAttachment[]) => void;
  plan: (tab: "plan" | "todo") => void;
  tools: () => void;
  pending: boolean;
};
export function ComposerTools({
  session,
  provider,
  generation,
  connected,
  text,
  edit,
  files,
  setFiles,
  plan,
  tools,
  pending,
}: Props) {
  const [queue, setQueue] = useState<Queued[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [editing, setEditing] = useState<Queued>();
  const [entries, setEntries] = useState<Entry[]>([]);
  const [choices, setChoices] = useState(false);
  const picker = useRef<HTMLInputElement>(null);
  const mount = useRef(true);
  const url = "/api/sessions/" + encodeURIComponent(session.key);
  const scope = {
    project: session.project,
    workspace: session.workspace,
    epoch: provider?.epoch,
    generation,
  };
  const ready = connected && providerOnline(provider);
  const token = text.match(/(?:^|\s)@([^\s@]*)$/)?.[1];
  const dir = token?.slice(0, token.lastIndexOf("/") + 1) ?? "";
  const commands = ["/plan", "/todo", "/files"].filter(
    (c) =>
      text.startsWith("/") && c.startsWith(text.trim()) && !text.includes(" "),
  );
  useEffect(() => {
    mount.current = true;
    return () => {
      mount.current = false;
    };
  }, []);
  useEffect(() => {
    if (
      token === undefined ||
      dir.startsWith("/") ||
      dir.split("/").includes("..")
    ) {
      setEntries([]);
      return;
    }
    const controller = new AbortController();
    const id = setTimeout(() => {
      void api<{ entries: Entry[] }>(
        "/api/workspaces/" +
          encodeURIComponent(session.workspace) +
          "/tree?" +
          new URLSearchParams({ path: dir.replace(/\/$/, "") }),
        undefined,
        controller.signal,
      ).then(
        (v) => {
          if (!controller.signal.aborted) setEntries(v.entries ?? []);
        },
        () => {
          if (!controller.signal.aborted) setEntries([]);
        },
      );
    }, 100);
    return () => {
      controller.abort();
      clearTimeout(id);
    };
  }, [session.workspace, dir, token === undefined]);
  const refresh = useCallback(
    async (signal?: AbortSignal) => {
      const data = await api<Queued[]>(url + "/queue", undefined, signal);
      if (!signal?.aborted && mount.current && Array.isArray(data))
        setQueue(data);
    },
    [url],
  );
  useEffect(() => {
    if (!ready) return;
    const controller = new AbortController();
    const check = () => {
      if (!document.hidden) void refresh(controller.signal).catch(() => {});
    };
    check();
    const id = setInterval(check, 3000);
    document.addEventListener("visibilitychange", check);
    return () => {
      controller.abort();
      clearInterval(id);
      document.removeEventListener("visibilitychange", check);
    };
  }, [ready, refresh]);
  async function run(action: () => Promise<void>) {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await action();
    } catch (e) {
      if (mount.current)
        setError(e instanceof Error ? e.message : "작업에 실패했습니다.");
    } finally {
      if (mount.current) setBusy(false);
    }
  }
  function change(action: string, item?: Queued) {
    return run(async () => {
      const value = action === "add" ? text : editing?.text;
      const slot = "ez.queue-add:" + session.key;
      let id = item?.id;
      if (action === "add") {
        const previous = JSON.parse(sessionStorage.getItem(slot) ?? "null");
        id =
          previous?.text === value && previous?.workspace === scope.workspace
            ? previous.id
            : newRequestID();
        sessionStorage.setItem(
          slot,
          JSON.stringify({ id, text: value, workspace: scope.workspace }),
        );
      }
      await api(url + "/queue", {
        ...scope,
        id,
        action,
        text: value,
        revision: item?.revision ?? 0,
      });
      if (
        action === "add" &&
        localStorage.getItem("ez.draft:" + session.key) === value
      )
        edit("");
      if (action === "add") sessionStorage.removeItem(slot);
      setEditing(undefined);
      await refresh();
    });
  }
  async function attach(file: File) {
    if (file.size > 1024 * 1024)
      throw Error("첨부 파일은 1 MiB까지 지원합니다.");
    if (!file.type.startsWith("image/")) {
      if (file.size > 40000) throw Error("텍스트 첨부는 40 KB까지 지원합니다.");
      const content = new TextDecoder("utf-8", { fatal: true }).decode(
        await file.arrayBuffer(),
      );
      if (
        content.includes("\0") ||
        new TextEncoder().encode(text + content).length > 60000
      )
        throw Error("UTF-8 텍스트 파일과 메시지 길이를 확인하세요.");
      if (mount.current) edit(text + "\n\n" + file.name + "\n" + content);
      return;
    }
    if (
      !["image/png", "image/jpeg", "image/gif", "image/webp"].includes(
        file.type,
      ) ||
      files.length >= 4
    )
      throw Error(
        "PNG, JPEG, GIF, WebP 이미지를 네 개까지 첨부할 수 있습니다.",
      );
    const data = await new Promise<string>((resolve, reject) => {
      const r = new FileReader();
      r.onload = () => resolve(String(r.result).split(",")[1]);
      r.onerror = () => reject(Error("파일을 읽지 못했습니다."));
      r.readAsDataURL(file);
    });
    if (
      files.reduce((sum, f) => sum + f.data.length, data.length) >
      Math.ceil((1024 * 1024) / 3) * 4
    )
      throw Error("전체 이미지 크기는 1 MiB까지 지원합니다.");
    if (mount.current)
      setFiles([...files, { name: file.name, mime: file.type, data }]);
  }
  function option(field: "model" | "agent", value: string, variant = "") {
    void run(async () => {
      await api(
        url + "/composer",
        { ...scope, field, value, variant },
        undefined,
        "PATCH",
      );
    });
  }
  return (
    <section className="composer-options" aria-label="프롬프트 도구">
      {!!queue.length && (
        <ol className="prompt-queue" aria-label="프롬프트 대기열">
          {queue.map((q, i) => (
            <li key={q.id}>
              <span>
                {i + 1} ·{" "}
                {q.state === "sending" || q.state === "checking"
                  ? "접수 확인 중"
                  : q.state === "blocked"
                    ? "확인 필요"
                    : "대기"}
              </span>
              {editing?.id === q.id ? (
                <input
                  onKeyDown={(e) => {
                    if (e.key === "Enter" && !e.nativeEvent.isComposing) {
                      e.preventDefault();
                      void change("edit", q);
                    }
                  }}
                  aria-label="대기 메시지 편집"
                  value={editing.text}
                  onChange={(e) =>
                    setEditing({ ...editing, text: e.target.value })
                  }
                />
              ) : (
                <strong>{q.text}</strong>
              )}
              {q.state === "waiting" && (
                <>
                  <button
                    type="button"
                    onClick={() =>
                      editing?.id === q.id
                        ? void change("edit", q)
                        : setEditing(q)
                    }
                    disabled={busy}
                  >
                    {editing?.id === q.id ? "저장" : "편집"}
                  </button>
                  <button
                    type="button"
                    aria-label="앞으로 이동"
                    disabled={busy || i === 0}
                    onClick={() => void change("up", q)}
                  >
                    ↑
                  </button>
                  <button
                    type="button"
                    aria-label="뒤로 이동"
                    disabled={busy || i === queue.length - 1}
                    onClick={() => void change("down", q)}
                  >
                    ↓
                  </button>
                  {(generation !== q.generation ||
                    provider?.epoch !== q.epoch) && (
                    <button
                      type="button"
                      onClick={() => void change("resume", q)}
                    >
                      새 연결에서 대기
                    </button>
                  )}
                </>
              )}
              <button
                type="button"
                disabled={busy || q.state === "sending"}
                onClick={() => {
                  if (
                    q.state !== "checking" ||
                    window.confirm(
                      "이미 전송되었을 수 있습니다. 이 항목의 확인을 종료할까요?",
                    )
                  )
                    void change("remove", q);
                }}
              >
                삭제
              </button>
            </li>
          ))}
        </ol>
      )}
      {token !== undefined &&
        entries
          .filter(
            (e) =>
              ["file", "directory"].includes(e.kind) &&
              e.path.startsWith(token),
          )
          .slice(0, 12)
          .map((e) => (
            <button
              key={e.path}
              type="button"
              onClick={() =>
                edit(
                  text.slice(0, text.length - token.length) +
                    e.path +
                    (e.kind === "directory" ? "/" : " "),
                )
              }
            >
              {e.path}
            </button>
          ))}
      {commands.map((c) => (
        <button
          key={c}
          type="button"
          onClick={() => {
            edit("");
            if (c === "/files") tools();
            else plan(c === "/plan" ? "plan" : "todo");
          }}
        >
          {c}
        </button>
      ))}
      {files.map((file, i) => (
        <button
          type="button"
          key={i}
          disabled={busy || pending}
          onClick={() => setFiles(files.filter((_, index) => index !== i))}
        >
          {file.name} ×
        </button>
      ))}
      <input
        type="file"
        hidden
        ref={picker}
        onChange={(e) => {
          const f = e.target.files?.[0];
          e.target.value = "";
          if (f) void run(() => attach(f));
        }}
      />
      <div className="composer-tools-row">
        <button
          type="button"
          title="이미지 또는 텍스트 파일 첨부"
          aria-label="파일 첨부"
          disabled={!ready || busy || pending}
          onClick={() => picker.current?.click()}
        >
          <Paperclip size={15} />
        </button>
        <button
          type="button"
          aria-expanded={choices}
          onClick={() => setChoices(!choices)}
        >
          모델·모드
        </button>
        {running(session.status) && (
          <button
            type="button"
            disabled={
              !ready || busy || pending || !text.trim() || !!files.length
            }
            onClick={() => void change("add")}
          >
            <ListPlus size={14} />
            대기열에 추가
          </button>
        )}
      </div>
      {choices && (
        <div className="composer-tools-row">
          <label>
            모델
            <select
              aria-label="모델"
              value={session.model ?? ""}
              disabled={!ready || busy || running(session.status)}
              onChange={(e) => option("model", e.target.value)}
            >
              {provider?.models?.map((m) => <option key={m}>{m}</option>)}
            </select>
          </label>
          <label>
            Agent 모드
            <select
              aria-label="Agent 모드"
              value={session.agent}
              disabled={!ready || busy || running(session.status)}
              onChange={(e) => option("agent", e.target.value)}
            >
              {provider?.agents?.map((m) => <option key={m}>{m}</option>)}
            </select>
          </label>
          {!!provider?.variants?.[session.model ?? ""]?.length && (
            <label>
              Variant
              <select
                aria-label="Variant"
                value={session.variant ?? ""}
                disabled={!ready || busy || running(session.status)}
                onChange={(e) =>
                  option("model", session.model!, e.target.value)
                }
              >
                <option value="">기본</option>
                {provider.variants[session.model!].map((v) => (
                  <option key={v}>{v}</option>
                ))}
              </select>
            </label>
          )}
        </div>
      )}
      {error && <p role="alert">{error}</p>}
    </section>
  );
}
