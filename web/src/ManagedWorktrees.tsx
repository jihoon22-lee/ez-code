import { boundedJSON } from "./bounded-json";
import { useCallback, useEffect, useRef, useState } from "react";
import { z } from "zod";
import { api } from "./state";
import "./managed-worktrees.css";

const worktree = z.object({
  id: z.string().min(1), workspace: z.string().optional(), source: z.string(), project: z.string(),
  base: z.string(), branch: z.string(), status: z.string(), directory: z.string(), commit: z.string().optional(),
});
const reviewSchema = z.object({
  revision: z.string().regex(/^[0-9a-f]{64}$/),
  patch: z.string().max(2 * 1024 * 1024),
  applicable: z.boolean(),
  reason: z.string().optional(),
});
type Worktree = z.infer<typeof worktree>;
type Review = z.infer<typeof reviewSchema>;
const labels: Record<string, string> = {
  creating: "생성 중", ready: "준비됨", applying: "적용 중", applied: "적용됨",
  reclaiming: "보관 중", archived: "보관됨", removed: "등록 해제됨", failed: "확인 필요",
};

function newRequestID() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (value) => value.toString(16).padStart(2, "0")).join("");
}
function statusOf(error: unknown) {
  return typeof error === "object" && error ? (error as { status?: number }).status : undefined;
}

export function ManagedWorktrees({ source, project }: { source: string; project: string }) {
  const base = "/api/workspaces/" + encodeURIComponent(source) + "/managed-worktrees";
  const storage = "ez.managedWorktree." + source;
  const [items, setItems] = useState<Worktree[]>();
  const [notice, setNotice] = useState("");
  const [current, setCurrent] = useState<{ id: string; review: Review }>();
  const [intent, setIntent] = useState<"apply" | "reclaim">();
  const [busy, setBusy] = useState(false);
  const [revision, requery] = useState(0);
  const request = useRef<string | undefined>(undefined);
  const lock = useRef(false);
  const reload = useCallback(() => requery((value) => value + 1), []);
  const matches = useCallback((item: Worktree) => item.source === source && item.project === project, [source, project]);

  useEffect(() => {
    const abort = new AbortController();
    void api(base, undefined, abort.signal).then((result) => {
      const response = result as { items?: unknown } | undefined;
      if (!Array.isArray(response?.items)) throw Error("관리 Worktree 목록이 올바르지 않습니다.");
      const items = response.items.map((item) => worktree.parse(boundedJSON(item, { values: 32, depth: 4 })));
      if (!abort.signal.aborted) setItems(items.filter(matches));
    }).catch(() => {
      if (!abort.signal.aborted) setNotice("관리 Worktree를 불러오지 못했습니다.");
    });
    return () => abort.abort();
  }, [base, matches, revision]);

  async function execute(operation: () => Promise<void>) {
    if (lock.current) return;
    lock.current = true;
    setBusy(true);
    setNotice("");
    try {
      await operation();
    } catch (error) {
      setCurrent(undefined);
      setIntent(undefined);
      setNotice(statusOf(error) === 409
        ? `작업 경로 상태가 바뀌었거나 변경을 적용할 수 없습니다. ${error instanceof Error ? error.message : ""} 다시 검토해 주세요.`
        : error instanceof Error && statusOf(error)
          ? error.message
          : "처리 결과를 확인할 수 없습니다. 목록을 새로고침해 주세요.");
      reload();
    } finally {
      lock.current = false;
      setBusy(false);
    }
  }
  function merge(item: Worktree) {
    if (!matches(item)) throw Error("다른 작업 경로의 응답입니다.");
    setItems((before) => [item, ...(before ?? []).filter((row) => row.id !== item.id)]);
  }
  function create() {
    void execute(async () => {
      try {
        const pending = sessionStorage.getItem(storage);
        if (!request.current && pending && /^[0-9a-f]{32}$/.test(pending)) request.current = pending;
      } catch { /* Keep the request ID in memory while this tab is open. */ }
      request.current ??= newRequestID();
      try { sessionStorage.setItem(storage, request.current); } catch { /* Storage may be disabled. */ }
      const item = worktree.parse(await api(base, { requestId: request.current }));
      merge(item);
      if (item.status === "creating") {
        reload();
        setNotice("Worktree 생성이 아직 완료되지 않았습니다.");
        return;
      }
      request.current = undefined;
      try { sessionStorage.removeItem(storage); } catch { /* Storage may be disabled. */ }
      reload();
      setNotice("Worktree가 등록되었습니다. 위임의 작업 경로에서 선택할 수 있습니다.");
    });
  }
  function resumeCreation(id: string) {
    void execute(async () => {
      const item = worktree.parse(await api(base, { requestId: id }));
      if (item.id !== id) throw Error("재시도한 Worktree와 응답이 다릅니다.");
      merge(item);
      reload();
      if (item.status === "creating") {
        setNotice("Worktree 생성이 아직 완료되지 않았습니다.");
        return;
      }
      if (request.current === id) request.current = undefined;
      try {
        if (sessionStorage.getItem(storage) === id) sessionStorage.removeItem(storage);
      } catch { /* Storage may be disabled. */ }
      setNotice("Worktree 생성 요청을 처리했습니다.");
    });
  }
  function review(id: string) {
    void execute(async () => {
      setCurrent(undefined);
      setIntent(undefined);
      const info = reviewSchema.parse(await api(base + "/" + encodeURIComponent(id) + "/review"));
      setCurrent({ id, review: info });
    });
  }
  function change(action: "apply" | "reclaim") {
    if (!current || intent !== action || action === "apply" && !current.review.applicable) return;
    void execute(async () => {
      const item = worktree.parse(await api(base + "/" + encodeURIComponent(current.id) + "/" + action, { revision: current.review.revision }));
      if (item.id !== current.id) throw Error("검토한 Worktree와 응답이 다릅니다.");
      merge(item);
      setCurrent(undefined);
      setIntent(undefined);
      setNotice(action === "apply" ? "검토한 변경을 적용했습니다." : "Worktree를 보관하고 실행 목록에서 해제했습니다.");
      reload();
    });
  }
  return <section className="managed-worktrees" aria-label="관리 Worktree">
    <div className="managed-actions">
      <button type="button" disabled={busy} onClick={create}>관리 Worktree 생성</button>
      <button type="button" disabled={busy} onClick={() => { setCurrent(undefined); setIntent(undefined); setNotice(""); reload(); }}>목록 새로고침</button>
    </div>
    {notice && <p role="status">{notice}</p>}
    {!items && !notice && <p>관리 Worktree를 불러오는 중</p>}
    {items?.length === 0 && <p>이 작업 경로에서 만든 관리 Worktree가 없습니다.</p>}
    {items?.map((item) => <article key={item.id} className="managed-worktree">
      <h3>{item.branch} · {labels[item.status] ?? item.status}</h3>
      <dl>
        <dt>작업 경로</dt><dd><code>{item.directory}</code></dd>
        <dt>기준 커밋</dt><dd><code>{item.base}</code></dd>
        {item.commit && <><dt>적용한 커밋</dt><dd><code>{item.commit}</code></dd></>}
      </dl>
      {item.status === "creating" && /^[0-9a-f]{32}$/.test(item.id) &&
        <button type="button" disabled={busy} onClick={() => resumeCreation(item.id)}>Worktree 생성 재시도</button>}
      {["ready", "applying", "applied"].includes(item.status) &&
        <button type="button" aria-expanded={current?.id === item.id} disabled={busy} onClick={() => review(item.id)}>변경 검토</button>}
      {current?.id === item.id && <div className="managed-review">
        <h4>검토한 변경</h4>
        {current.review.reason && <p role="status">{current.review.reason}</p>}
        {current.review.patch ? <pre aria-label="적용할 패치">{current.review.patch}</pre> : <p>표시할 변경이 없습니다.</p>}
        <div className="managed-actions">
          {item.status !== "applied" && <button type="button" disabled={busy || !current.review.applicable} onClick={() => setIntent("apply")}>변경 적용 준비</button>}
          <button type="button" disabled={busy} onClick={() => setIntent("reclaim")}>Worktree 보관 준비</button>
        </div>
        {intent && <div role="group" aria-label="작업 확인">
          <p>{intent === "apply" ? `위 패치를 원본 작업 경로에 적용합니다. 검토 중인 브랜치는 ${item.branch}입니다.`
            : "Worktree를 보관 경로로 옮깁니다. 추적하지 않거나 무시된 파일도 보존됩니다."}</p>
          <div className="managed-actions">
            <button type="button" disabled={busy} onClick={() => change(intent)}>{intent === "apply" ? "패치 적용 확인" : "보관 확인"}</button>
            <button type="button" disabled={busy} onClick={() => setIntent(undefined)}>작업 취소</button>
          </div>
        </div>}
      </div>}
    </article>)}
  </section>;
}
