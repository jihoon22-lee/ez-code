import { lazy, Suspense, useEffect, useRef, useState } from "react";
import { Plus, Terminal as TerminalIcon } from "lucide-react";
import { api, useStore } from "./state";
import "./workspace-terminal.css";

const TerminalSurface = lazy(() => import("./TerminalSurface"));

export type WorkspaceTerminal = {
  id: string;
  epoch: string;
  project: string;
  workspace: string;
  session?: string;
  status: "running" | "closing" | "exited" | "failed";
  started: number;
  ended?: number;
  exitCode?: number;
};
type List = { epoch: string; items: WorkspaceTerminal[] };
const stateNames = {
  running: "실행 중",
  closing: "종료 중",
  exited: "종료됨",
  failed: "종료 상태 확인 필요",
};
const stateOrder = { running: 0, closing: 1, exited: 2, failed: 2 };

function message(error: unknown, fallback: string) {
  return error instanceof Error ? error.message : fallback;
}

export function TerminalTools({
  project,
  workspace,
  session, preference,
}: {
  preference?:string;
  project: string;
  workspace: string;
  session?: string;
}) {
  const generation = useStore((state) => state.generation);
  const path =
    "/api/workspaces/" + encodeURIComponent(workspace) + "/terminals";
  const [list, setList] = useState<List>();
  const [selected, setSelected] = useState(()=>preference?localStorage.getItem(preference)??"":"");
  function selectTerminal(id:string){setSelected(id);if(preference)localStorage.setItem(preference,id);}
  const [listError, setListError] = useState("");
  const [actionError, setActionError] = useState("");
  const [pending, setPending] = useState("");
  const [confirm, setConfirm] = useState(false);
  const listRequest = useRef<AbortController>(null);
  const actionRequest = useRef(false);
  const usable = list?.epoch === generation ? list : undefined;
  const view = usable?.items.find((item) => item.id === selected);

  async function load() {
    if (listRequest.current || actionRequest.current) return;
    const request = new AbortController();
    listRequest.current = request;
    setListError("");
    try {
      const fresh = await api<List>(path, undefined, request.signal);
      if (request.signal.aborted) return;
      const items = fresh.items.filter(
        (item) =>
          item.workspace === workspace &&
          item.project === project &&
          item.epoch === fresh.epoch,
      );
      setList((before) => ({
        epoch: fresh.epoch,
        items: items.map((item) => {
          const old =
            before?.epoch === item.epoch
              ? before.items.find((row) => row.id === item.id)
              : undefined;
          return old && stateOrder[old.status] > stateOrder[item.status]
            ? old
            : item;
        }),
      }));
      setSelected((before) =>
        before && items.some((item) => item.id === before)
          ? before
          : (items.find(
              (item) => item.session === session && item.status === "running",
            )?.id ??
            items.find((item) => item.status === "running")?.id ??
            items[0]?.id ??
            ""),
      );
    } catch (error) {
      if (!request.signal.aborted)
        setListError(message(error, "터미널 목록을 불러오지 못했습니다."));
    } finally {
      if (listRequest.current === request) listRequest.current = null;
    }
  }

  useEffect(() => {
    void load();
    return () => {
      listRequest.current?.abort();
      listRequest.current = null;
    };
  }, [path, project, generation]);

  function update(item: WorkspaceTerminal) {
    setList((before) => {
      if (before?.epoch !== item.epoch) return before;
      return {
        ...before,
        items: before.items.map((old) => (old.id === item.id ? item : old)),
      };
    });
  }

  function cancelList() {
    listRequest.current?.abort();
    listRequest.current = null;
  }

  async function create() {
    if (actionRequest.current) return;
    actionRequest.current = true;
    cancelList();
    setActionError("");
    setPending("create");
    setConfirm(false);
    try {
      const item = await api<WorkspaceTerminal>(path, {
        session,
        cols: 80,
        rows: 24,
      });
      if (item.workspace !== workspace || item.project !== project)
        throw new Error("터미널의 작업 경로가 변경되었습니다.");
      setList((before) => ({
        epoch: item.epoch,
        items: [
          item,
          ...(before?.epoch === item.epoch
            ? before.items.filter((row) => row.id !== item.id)
            : []),
        ],
      }));
      selectTerminal(item.id);
    } catch (error) {
      setActionError(message(error, "터미널을 열지 못했습니다."));
    } finally {
      actionRequest.current = false;
      setPending("");
      void load();
    }
  }

  async function terminate() {
    if (actionRequest.current || !view || view.status !== "running") return;
    actionRequest.current = true;
    cancelList();
    setPending("terminate");
    setActionError("");
    setConfirm(false);
    try {
      await api(
        path +
          "/" +
          encodeURIComponent(view.id) +
          "?" +
          new URLSearchParams({ epoch: view.epoch }),
        undefined,
        undefined,
        "DELETE",
      );
      setList((before) =>
        before?.epoch === view.epoch
          ? {
              ...before,
              items: before.items.map((item) =>
                item.id === view.id && item.status === "running"
                  ? { ...item, status: "closing" }
                  : item,
              ),
            }
          : before,
      );
    } catch (error) {
      setActionError(message(error, "터미널 종료를 확인하지 못했습니다."));
    } finally {
      actionRequest.current = false;
      setPending("");
      void load();
    }
  }

  return (
    <section className="workspace-terminal" aria-label="작업 경로 터미널">
      <div className="terminal-toolbar">
        <label>
          <span className="sr-only">터미널 선택</span>
          <select
            aria-label="터미널 선택"
            value={view?.id ?? ""}
            disabled={!usable?.items.length}
            onChange={(event) => {
              selectTerminal(event.target.value);
              setConfirm(false);
              setActionError("");
            }}
          >
            {!view && <option value="">실행 기록 없음</option>}
            {usable?.items.map((item) => (
              <option key={item.id} value={item.id}>
                {item.session === session && session ? "이 세션 · " : ""}
                {item.id.slice(-8)} · {stateNames[item.status]}
              </option>
            ))}
          </select>
        </label>
        <button
          className="primary"
          type="button"
          disabled={!!pending || !usable}
          onClick={() => void create()}
        >
          <Plus size={14} /> {pending === "create" ? "여는 중…" : "새 터미널"}
        </button>
        <button
          type="button"
          onClick={() => void load()}
          aria-label="터미널 목록 새로 고침"
        >
          새로 고침
        </button>
        {view?.status === "running" && (
          <button
            type="button"
            disabled={!!pending}
            onClick={() => setConfirm(true)}
          >
            터미널 종료
          </button>
        )}
      </div>
      {confirm && view?.status === "running" && (
        <div className="terminal-confirm">
          <p>이 터미널에서 실행 중인 명령이 중단됩니다.</p>
          <button type="button" onClick={() => setConfirm(false)}>
            취소
          </button>
          <button type="button" onClick={() => void terminate()}>
            종료 확인
          </button>
        </div>
      )}
      {(listError || actionError) && (
        <p className="terminal-error" role="alert">
          {actionError || listError}
        </p>
      )}
      {!usable && !listError && <p role="status">터미널 목록을 불러오는 중…</p>}
      {view ? (
        <>
          <p className="terminal-state" role="status">
            <TerminalIcon size={14} /> {stateNames[view.status]}
            {view.exitCode !== undefined && ` · 종료 코드 ${view.exitCode}`}
          </p>
          <Suspense fallback={<p role="status">터미널을 여는 중…</p>}>
            <TerminalSurface
              key={view.epoch + ":" + workspace + ":" + view.id}
              item={view}
              statusChanged={update}
              refresh={() => void load()}
            />
          </Suspense>
        </>
      ) : (
        usable &&
        !usable.items.length && (
          <p>등록된 작업 경로에서 새 터미널을 열 수 있습니다.</p>
        )
      )}
    </section>
  );
}
