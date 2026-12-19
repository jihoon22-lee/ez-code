import { useCallback, useEffect, useRef, useState } from "react";
import { ArrowLeft, CheckCircle2, CircleDot, ExternalLink, GitBranch, GitPullRequest, MessageSquarePlus, Plus, RefreshCw, XCircle } from "lucide-react";
import { api, ApiError, assertSessionStore } from "../../lib/api";
import { latestRequests } from "../../lib/latest-request";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { Badge, Button, Input } from "../../ui/primitives";

interface GHItem {
  number: number;
  title: string;
  state: string;
  author: string;
  url: string;
  body?: string;
  comments?: { author: string; body: string; createdAt?: string }[];
  checks?: { name: string; status: string; conclusion?: string }[];
}

export function GitHubPanel({
  workspaceId,
  projectId,
  mobile,
}: {
  workspaceId: string;
  projectId: string;
  mobile?: boolean;
}) {
  const providers = useAppStore((s) => s.providers);
  const openSession = useUI((s) => s.openSession);
  const setDraft = useUI((s) => s.setDraft);

  const [kind, setKind] = useState<"pulls" | "issues">("pulls");
  const [useLogin, setUseLogin] = useState(false);
  const [items, setItems] = useState<GHItem[]>([]);
  const [selected, setSelected] = useState<GHItem | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [creatingPR, setCreatingPR] = useState(false);
  const [prTitle, setPrTitle] = useState("");
  const [prBody, setPrBody] = useState("");
  const [prBusy, setPrBusy] = useState(false);

  // A slow answer for the previous tab, filter or workspace must not replace
  // the newer one (or clear its loading state).
  const listRequests = useRef(latestRequests()).current;
  const detailRequests = useRef(latestRequests()).current;

  const load = useCallback(async () => {
    if (!workspaceId) return;
    const request = listRequests.begin();
    setLoading(true);
    setError("");
    try {
      const res = await api<{ items?: GHItem[] }>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/github/${kind}`,
        { method: "POST", body: { useGitHubLogin: useLogin, state: "open" } },
      );
      if (!listRequests.isLatest(request)) return;
      setItems(res.items ?? []);
    } catch (err) {
      if (!listRequests.isLatest(request)) return;
      setError(err instanceof ApiError ? err.message : "GitHub 정보를 불러올 수 없습니다.");
      setItems([]);
    } finally {
      if (listRequests.isLatest(request)) setLoading(false);
    }
  }, [workspaceId, kind, useLogin, listRequests]);

  useEffect(() => {
    detailRequests.begin();
    setSelected(null);
    void load();
  }, [load, detailRequests]);

  async function openDetail(item: GHItem) {
    const request = detailRequests.begin();
    setSelected(item);
    setDetailLoading(true);
    try {
      const res = await api<{ item?: GHItem }>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/github/${kind}`,
        { method: "POST", body: { useGitHubLogin: useLogin, number: item.number } },
      );
      if (res.item && detailRequests.isLatest(request)) setSelected(res.item);
    } catch {
      // Keep summary view if detail fetch fails
    } finally {
      if (detailRequests.isLatest(request)) setDetailLoading(false);
    }
  }

  async function startSessionFromItem(item: GHItem) {
    const prov = providers.find((p) => p.lifecycle === "running" && p.health?.api);
    if (!prov) {
      toast("실행 중인 Provider가 없습니다", "error");
      return;
    }
    try {
      const scope = prov.storageScope ?? "";
      const res = await api<import("../../lib/types").Session>("/api/sessions", {
        sessionStore: scope,
        method: "POST",
        body: {
          project: projectId,
          workspace: workspaceId,
          provider: prov.id,
          model: prov.defaultModel || prov.models[0] || "",
          agent: prov.agents[0] || "build",
          title: `${kind === "pulls" ? "PR" : "Issue"} #${item.number}: ${item.title.slice(0, 40)}`,
        },
      });
      assertSessionStore(res.key, scope);
      useAppStore.getState().upsertSession({
        ...res,
        storageScope: scope,
        project: res.project || projectId,
        workspace: res.workspace || workspaceId,
        provider: res.provider || prov.id,
        status: res.status || "idle",
        updated: res.updated || Date.now(),
      });
      setDraft(
        res.key,
        `GitHub ${kind === "pulls" ? "PR" : "이슈"} #${item.number} (${item.title})를 검토하고 해결 방안을 제안해줘.\n\nURL: ${item.url}\n\n${(item.body ?? "").slice(0, 1500)}`,
      );
      openSession(res.key);
      toast(`#${item.number} 세션을 생성했습니다`, "success");
    } catch (err) {
      toast("세션 생성 실패", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  async function checkoutPR(num: number) {
    setPrBusy(true);
    try {
      const res = await api<{ branch?: string }>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/github/pulls/checkout`,
        { method: "POST", body: { number: num } },
      );
      toast(`PR #${num} 체크아웃 완료${res.branch ? ` (${res.branch})` : ""}`, "success");
    } catch (err) {
      toast("PR 체크아웃 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setPrBusy(false);
    }
  }

  async function submitCreatePR(e: React.FormEvent) {
    e.preventDefault();
    if (!prTitle.trim() || prBusy) return;
    setPrBusy(true);
    try {
      const res = await api<{ url?: string }>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/github/pulls/create`,
        { method: "POST", body: { title: prTitle.trim(), body: prBody.trim() } },
      );
      toast("PR을 생성했습니다", "success", res.url);
      setCreatingPR(false);
      setPrTitle("");
      setPrBody("");
      void load();
    } catch (err) {
      toast("PR 생성 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setPrBusy(false);
    }
  }

  const showDetail = Boolean(selected);

  return (
    <div className="flex flex-col h-full min-h-0">
      {!(mobile && showDetail) && (
        <div className="px-2.5 py-2 border-b border-border space-y-2 shrink-0">
          <div className="flex items-center justify-between gap-2">
            <div className="inline-flex rounded-md border border-border bg-bg p-0.5 text-[12px]">
              <button
                type="button"
                onClick={() => setKind("pulls")}
                className={cn("px-2.5 py-0.5 rounded inline-flex items-center gap-1 cursor-pointer", kind === "pulls" ? "bg-panel2 text-text font-medium" : "text-dim")}
              >
                <GitPullRequest size={12} /> PR
              </button>
              <button
                type="button"
                onClick={() => setKind("issues")}
                className={cn("px-2.5 py-0.5 rounded inline-flex items-center gap-1 cursor-pointer", kind === "issues" ? "bg-panel2 text-text font-medium" : "text-dim")}
              >
                <CircleDot size={12} /> 이슈
              </button>
            </div>
            <div className="flex items-center gap-1">
              {kind === "pulls" && (
                <Button size="xs" variant={creatingPR ? "secondary" : "ghost"} onClick={() => setCreatingPR((v) => !v)}>
                  <Plus size={12} /> PR 생성
                </Button>
              )}
              <Button size="xs" variant="ghost" onClick={() => void load()} disabled={loading}>
                <RefreshCw size={12} className={loading ? "animate-spin" : ""} />
              </Button>
            </div>
          </div>
          {creatingPR && kind === "pulls" && (
            <form onSubmit={submitCreatePR} className="space-y-1.5 pt-1 border-t border-border">
              <Input
                value={prTitle}
                onChange={(e) => setPrTitle(e.target.value)}
                placeholder="PR 제목 입력…"
                className="h-7 text-[12px]"
                autoFocus
              />
              <textarea
                rows={2}
                value={prBody}
                onChange={(e) => setPrBody(e.target.value)}
                placeholder="PR 설명 (선택)…"
                className="w-full rounded-md bg-bg border border-border px-2 py-1 text-[12px] text-text placeholder:text-faint outline-none focus:border-accent resize-none"
              />
              <div className="flex justify-end gap-1">
                <Button type="button" size="xs" variant="ghost" onClick={() => setCreatingPR(false)}>취소</Button>
                <Button type="submit" size="xs" variant="primary" disabled={prBusy || !prTitle.trim()}>
                  {prBusy ? "생성 중…" : "PR 만들기"}
                </Button>
              </div>
            </form>
          )}
          <label className="flex items-center gap-1.5 text-[12px] text-dim cursor-pointer">
            <input type="checkbox" checked={useLogin} onChange={(e) => setUseLogin(e.target.checked)} className="accent-accent" />
            <span>비공개 저장소 조회 시 호스트 GitHub CLI 로그인 사용</span>
          </label>
        </div>
      )}

      {error && (
        <div className="m-2.5 p-2.5 rounded-lg bg-panel2 border border-border text-[12px] text-dim">
          {error}
        </div>
      )}

      <div className="flex-1 min-h-0 overflow-y-auto">
        {selected ? (
          <div className="p-3 space-y-3">
            <div className="flex items-center justify-between gap-2">
              <Button size="xs" variant="ghost" onClick={() => setSelected(null)}>
                <ArrowLeft size={12} /> 목록
              </Button>
              <div className="flex items-center gap-1.5">
                {selected.url && (
                  <a
                    href={selected.url}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="inline-flex items-center gap-1 text-[12px] text-accent hover:underline"
                  >
                    GitHub <ExternalLink size={11} />
                  </a>
                )}
                {kind === "pulls" && (
                  <Button size="xs" variant="secondary" disabled={prBusy} onClick={() => void checkoutPR(selected.number)}>
                    <GitBranch size={12} /> 체크아웃
                  </Button>
                )}
                <Button size="xs" variant="primary" onClick={() => void startSessionFromItem(selected)}>
                  <MessageSquarePlus size={12} /> 세션 시작
                </Button>
              </div>
            </div>

            <div>
              <div className="text-[12px] font-mono text-faint">#{selected.number} · {selected.author}</div>
              <h3 className="text-[14px] font-semibold text-text mt-0.5">{selected.title}</h3>
            </div>

            {selected.checks && selected.checks.length > 0 && (
              <div className="space-y-1">
                <div className="text-[12px] font-semibold text-faint">CI 체크</div>
                <div className="flex flex-wrap gap-1">
                  {selected.checks.map((ck, i) => (
                    <Badge key={i} className={ck.conclusion === "success" ? "text-success border-success/35" : ck.conclusion === "failure" ? "text-danger border-danger/35" : ""}>
                      {ck.conclusion === "success" ? <CheckCircle2 size={10} /> : ck.conclusion === "failure" ? <XCircle size={10} /> : null}
                      {ck.name}
                    </Badge>
                  ))}
                </div>
              </div>
            )}

            <div className="rounded-lg bg-panel2/50 border border-border p-3 text-[12.5px] text-text whitespace-pre-wrap leading-relaxed">
              {detailLoading && !selected.body ? "본문과 코멘트를 불러오는 중…" : selected.body || "(본문 없음)"}
            </div>

            {selected.comments && selected.comments.length > 0 && (
              <div className="space-y-2 pt-2 border-t border-border">
                <div className="text-[12px] font-semibold text-faint">코멘트 ({selected.comments.length})</div>
                {selected.comments.map((cm, idx) => (
                  <div key={idx} className="rounded-md bg-panel2/40 border border-border p-2.5 text-[12px] space-y-1">
                    <div className="font-mono text-[12px] text-accent">{cm.author}</div>
                    <div className="text-dim whitespace-pre-wrap">{cm.body}</div>
                  </div>
                ))}
              </div>
            )}
          </div>
        ) : (
          <div className="p-2 space-y-1">
            {items.length === 0 && !loading && !error && (
              <div className="py-8 text-center text-[12px] text-faint">열린 {kind === "pulls" ? "PR" : "이슈"}가 없습니다.</div>
            )}
            {items.map((item) => (
              <button
                key={item.number}
                type="button"
                onClick={() => void openDetail(item)}
                className="w-full text-left px-2.5 py-2 rounded-lg hover:bg-panel2 border border-transparent hover:border-border transition-colors cursor-pointer space-y-0.5"
              >
                <div className="flex items-center gap-1.5 text-[12.5px] font-medium text-text">
                  <span className="font-mono text-accent text-[12px]">#{item.number}</span>
                  <span className="truncate flex-1">{item.title}</span>
                </div>
                <div className="text-[12px] text-faint">{item.author} · {item.state}</div>
              </button>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
