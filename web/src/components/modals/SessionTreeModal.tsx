import { useEffect, useState } from "react";
import { GitBranch, Loader2 } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { cn, formatClockTime } from "../../lib/utils";
import { toast } from "../../store/toast-store";
import { sessionScope } from "../../store/session-storage";
import { useUI } from "../../store/ui-store";
import { Modal } from "../../ui/dialog";
import { Badge, Button } from "../../ui/primitives";

export interface SessionTreeNode {
  id: string;
  parentId?: string;
  type: string;
  role?: string;
  preview?: string;
  model?: string;
  timestamp?: number;
  onBranch: boolean;
}

export interface SessionTreeData {
  supported: boolean;
  protocol: string;
  activeLeafId?: string;
  nodes: SessionTreeNode[];
}

export function SessionTreeBody({
  loading,
  error,
  data,
  branchingId,
  onBranch,
}: {
  loading: boolean;
  error: string;
  data: SessionTreeData | null;
  branchingId: string;
  onBranch?: (node: SessionTreeNode) => void;
}) {
  return (
    <div className="space-y-3">
      {loading && (
        <div className="flex items-center gap-2 text-[12px] text-dim py-6 justify-center">
          <Loader2 size={14} className="animate-spin" />
          <span>JSONL 대화 트리를 읽는 중…</span>
        </div>
      )}
      {error && (
        <div role="alert" className="text-[12px] text-danger bg-danger/10 border border-danger/30 rounded-md px-3 py-2">
          {error}
        </div>
      )}
      {!loading && !error && data && (!data.supported || data.nodes.length === 0) && (
        <div className="text-[12px] text-dim py-6 text-center">
          {data.supported ? "표시할 대화 트리 노드가 아직 없습니다." : "이 Provider는 JSONL 트리 분기를 지원하지 않습니다."}
        </div>
      )}
      {!loading && !error && data && data.nodes.length > 0 && (
        <div className="max-h-[55dvh] overflow-y-auto divide-y divide-border rounded-lg border border-border bg-panel2/40">
          {data.nodes.map((node) => {
            const roleLabel =
              node.role === "user"
                ? "사용자"
                : node.role === "assistant"
                  ? "에이전트"
                  : node.type === "compaction"
                    ? "압축"
                    : node.type;
            const isLeaf = data.activeLeafId === node.id;
            return (
              <div
                key={node.id}
                className={cn(
                  "flex items-center justify-between gap-2.5 px-3 py-2 text-[12px]",
                  node.onBranch ? "bg-panel/60" : "opacity-75",
                )}
              >
                <div className="min-w-0 flex-1 space-y-0.5">
                  <div className="flex items-center gap-1.5 flex-wrap">
                    <Badge className={cn("font-mono", node.role === "user" ? "text-accent border-accent/35" : "text-dim border-border")}>
                      {roleLabel}
                    </Badge>
                    {isLeaf && <Badge className="text-success border-success/35 bg-success/10">현재 끝점</Badge>}
                    {!node.onBranch && <Badge className="text-faint border-border">이전 분기</Badge>}
                    {node.model && <span className="font-mono text-faint truncate max-w-[180px]">{node.model}</span>}
                    {node.timestamp ? <span className="text-faint tabular-nums">{formatClockTime(node.timestamp)}</span> : null}
                  </div>
                  <div className="text-text truncate">{node.preview || "(내용 없음)"}</div>
                </div>
                {onBranch && <Button
                  size="xs"
                  variant="secondary"
                  disabled={Boolean(branchingId)}
                  onClick={() => onBranch(node)}
                  title="이 지점까지의 대화로 새 분기 세션 만들기"
                >
                  <GitBranch size={12} />
                  <span>{branchingId === node.id ? "생성 중…" : "여기서 분기"}</span>
                </Button>}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

export function SessionTreeModal({
  open,
  onOpenChange,
  sessionKey,
  sessionTitle,
  storageScope,
  readOnlyReview,
  initialData,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  sessionKey: string;
  sessionTitle: string;
  storageScope: string;
  readOnlyReview?: boolean;
  initialData?: SessionTreeData;
}) {
  const [data, setData] = useState<SessionTreeData | null>(initialData ?? null);
  const [loading, setLoading] = useState(false);
  const [branchingId, setBranchingId] = useState("");
  const [error, setError] = useState("");
  const openSession = useUI((s) => s.openSession);

  useEffect(() => {
    if (!open || initialData) return;
    let active = true;
    setLoading(true);
    setError("");
    api<SessionTreeData>(`/api/sessions/${encodeURIComponent(sessionKey)}/tree`, { sessionStore: storageScope })
      .then((res) => {
        if (active) setData(res);
      })
      .catch((err) => {
        if (active) setError(err instanceof ApiError ? err.message : "세션 트리를 불러올 수 없습니다.");
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [open, sessionKey, storageScope, initialData]);

  async function branchAt(node: SessionTreeNode) {
    if (branchingId) return;
    setBranchingId(node.id);
    try {
      const res = await api<{ key: string; title: string }>(`/api/sessions/${encodeURIComponent(sessionKey)}/branch`, {
        method: "POST",
        sessionStore: storageScope,
        body: { entryId: node.id },
      });
      if (sessionScope(sessionKey) !== storageScope) return;
      toast("새 분기 세션을 만들었습니다", "success", res.title);
      onOpenChange(false);
      openSession(res.key);
    } catch (err) {
      toast("세션 분기 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBranchingId("");
    }
  }

  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title="세션 분기 트리"
      description={sessionTitle || sessionKey}
      className="max-w-xl"
    >
      {readOnlyReview && <p className="text-[12px] text-dim">읽기 전용 리뷰에서는 대화 트리만 볼 수 있습니다.</p>}
      <SessionTreeBody
        loading={loading}
        error={error}
        data={data}
        branchingId={branchingId}
        onBranch={readOnlyReview ? undefined : branchAt}
      />
    </Modal>
  );
}
