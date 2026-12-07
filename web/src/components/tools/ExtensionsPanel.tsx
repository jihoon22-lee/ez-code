import { useCallback, useEffect, useState } from "react";
import { Bot, Plug, Puzzle, RefreshCw, RotateCw, Sparkles, TerminalSquare } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import type { ExtensionItem, ExtensionsResponse } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { Badge, Button } from "../../ui/primitives";

export function ExtensionsPanel({
  sessionKey,
  workspaceId,
  providerId,
}: {
  sessionKey?: string;
  workspaceId?: string;
  providerId?: string;
}) {
  const providers = useAppStore((s) => s.providers);
  const [data, setData] = useState<ExtensionsResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [toggling, setToggling] = useState<string>("");
  const [restartNeeded, setRestartNeeded] = useState(false);

  const load = useCallback(async () => {
    const url = sessionKey
      ? `/api/sessions/${encodeURIComponent(sessionKey)}/extensions`
      : workspaceId
        ? `/api/workspaces/${encodeURIComponent(workspaceId)}/extensions${providerId ? `?provider=${encodeURIComponent(providerId)}` : ""}`
        : "";
    if (!url) return;
    setLoading(true);
    try {
      const res = await api<ExtensionsResponse>(url);
      setData(res);
    } catch {
      setData(null);
    } finally {
      setLoading(false);
    }
  }, [sessionKey, workspaceId, providerId]);

  useEffect(() => {
    void load();
  }, [load]);

  const activeProviderId = data?.provider || providerId || "";
  const activeProvider = providers.find((p) => p.id === activeProviderId);

  async function toggleMcp(name: string, nextEnabled: boolean) {
    if (!activeProviderId || toggling) return;
    setToggling(name);
    try {
      await api(`/api/providers/${encodeURIComponent(activeProviderId)}/mcp/${encodeURIComponent(name)}`, {
        method: "PATCH",
        body: { enabled: nextEnabled },
      });
      setData((prev) =>
        prev
          ? {
              ...prev,
              mcp: prev.mcp.map((item) =>
                item.name === name ? { ...item, status: nextEnabled ? "enabled" : "disabled" } : item,
              ),
            }
          : prev,
      );
      setRestartNeeded(true);
      toast(`MCP "${name}" ${nextEnabled ? "활성화" : "비활성화"} 저장됨 (재시작 필요)`, "info");
    } catch (err) {
      toast("MCP 설정 변경 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setToggling("");
    }
  }

  async function restartProvider() {
    if (!activeProvider) return;
    try {
      await api(`/api/providers/${encodeURIComponent(activeProvider.id)}/restart`, {
        method: "POST",
        body: { epoch: activeProvider.epoch, confirmation: "" },
      });
      setRestartNeeded(false);
      toast(`${activeProvider.name} 재시작 완료`, "success");
      void load();
    } catch (err) {
      toast("재시작 실패", "error", err instanceof ApiError ? err.message : "Provider 관리 화면에서 재시작하세요.");
    }
  }

  if (!sessionKey && !workspaceId) {
    return <div className="p-4 text-[12.5px] text-faint">세션이나 프로젝트를 선택하면 MCP·Skill·Plugin 정보를 볼 수 있습니다.</div>;
  }

  return (
    <div className="h-full overflow-y-auto p-3 space-y-4">
      <div className="flex items-center justify-between gap-2">
        <div className="min-w-0">
          <div className="text-[12px] font-semibold text-text">확장 · 런타임 기능</div>
          {data?.name && (
            <div className="text-[11px] font-mono text-faint truncate">
              {data.name} ({data.version})
            </div>
          )}
        </div>
        <Button size="xs" variant="ghost" onClick={() => void load()} disabled={loading}>
          <RefreshCw size={12} className={loading ? "animate-spin" : ""} /> 새로고침
        </Button>
      </div>

      {restartNeeded && activeProvider && (
        <div className="flex items-center justify-between gap-2 rounded-lg bg-accent/12 border border-accent/35 px-2.5 py-2 text-[11.5px] text-text">
          <span>MCP 변경 사항을 적용하려면 Provider를 재시작하세요.</span>
          <Button size="xs" variant="primary" onClick={() => void restartProvider()}>
            <RotateCw size={11} /> 재시작
          </Button>
        </div>
      )}

      {data && !data.online && (
        <div className="text-[12px] text-warning bg-warning/10 border border-warning/30 rounded-lg p-2.5">
          Provider가 오프라인 상태입니다.
        </div>
      )}

      {data && data.online && (
        <div className="space-y-4">
          <section className="space-y-1.5">
            <div className="flex items-center justify-between text-[11.5px] font-semibold text-dim">
              <span className="inline-flex items-center gap-1.5">
                <Plug size={13} className="text-accent" />
                <span>MCP 서버</span>
              </span>
              <span className="font-mono text-faint">{data.mcp.length}</span>
            </div>
            {data.mcp.length === 0 ? (
              <div className="text-[11.5px] text-faint px-2 py-1">연결된 MCP 서버 없음</div>
            ) : (
              <div className="space-y-1">
                {data.mcp.map((item) => {
                  const enabled = item.status !== "disabled";
                  return (
                    <div key={item.name} className="rounded-md bg-panel2/50 border border-border px-2.5 py-2 space-y-1">
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-[12px] font-mono font-medium text-text truncate">{item.name}</span>
                        <div className="flex items-center gap-2 shrink-0">
                          {item.status && (
                            <Badge
                              className={
                                item.status === "connected" || item.status === "loaded" || item.status === "enabled"
                                  ? "text-success border-success/30 bg-success/10 text-[10px]"
                                  : item.status === "error"
                                    ? "text-danger border-danger/30 bg-danger/10 text-[10px]"
                                    : "text-[10px]"
                              }
                            >
                              {item.status}
                            </Badge>
                          )}
                          {activeProviderId && (
                            <button
                              type="button"
                              role="switch"
                              aria-checked={enabled}
                              aria-label={`${item.name} MCP 토글`}
                              disabled={toggling === item.name}
                              onClick={() => void toggleMcp(item.name, !enabled)}
                              className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-colors cursor-pointer disabled:opacity-50 ${
                                enabled ? "bg-accent border-accent" : "bg-panel3 border-border2"
                              }`}
                            >
                              <span
                                className={`inline-block h-3.5 w-3.5 rounded-full bg-white transition-transform ${
                                  enabled ? "translate-x-4.5" : "translate-x-0.5"
                                }`}
                              />
                            </button>
                          )}
                        </div>
                      </div>
                      {item.description && <div className="text-[11px] text-dim line-clamp-2">{item.description}</div>}
                      {item.source && <div className="text-[10.5px] font-mono text-faint truncate">{item.source}</div>}
                    </div>
                  );
                })}
              </div>
            )}
          </section>

          <ExtSection icon={<Sparkles size={13} className="text-violet" />} title="Skills" items={data.skills} empty="등록된 Skill 없음" />
          <ExtSection icon={<Puzzle size={13} className="text-green" />} title="Plugins" items={data.plugins} empty="로드된 Plugin 없음" />
          <ExtSection icon={<Bot size={13} className="text-cyan" />} title="에이전트" items={data.agents} empty="에이전트 없음" />
          <ExtSection icon={<TerminalSquare size={13} className="text-yellow" />} title="명령어 (/command)" items={data.commands} empty="등록된 명령어 없음" />
        </div>
      )}
    </div>
  );
}

function ExtSection({
  icon,
  title,
  items,
  empty,
}: {
  icon: React.ReactNode;
  title: string;
  items: ExtensionItem[];
  empty: string;
}) {
  return (
    <section className="space-y-1.5">
      <div className="flex items-center justify-between text-[11.5px] font-semibold text-dim">
        <span className="inline-flex items-center gap-1.5">
          {icon}
          <span>{title}</span>
        </span>
        <span className="font-mono text-faint">{items.length}</span>
      </div>
      {items.length === 0 ? (
        <div className="text-[11.5px] text-faint px-2 py-1">{empty}</div>
      ) : (
        <div className="space-y-1">
          {items.map((item) => (
            <div key={item.name} className="rounded-md bg-panel2/50 border border-border px-2.5 py-2 space-y-0.5">
              <div className="flex items-center justify-between gap-2">
                <span className="text-[12px] font-mono font-medium text-text truncate">{item.name}</span>
                {item.status && (
                  <Badge
                    className={
                      item.status === "connected" || item.status === "loaded" || item.status === "enabled"
                        ? "text-success border-success/30 bg-success/10 text-[10px]"
                        : item.status === "error"
                          ? "text-danger border-danger/30 bg-danger/10 text-[10px]"
                          : "text-[10px]"
                    }
                  >
                    {item.status}
                  </Badge>
                )}
              </div>
              {item.description && <div className="text-[11px] text-dim line-clamp-2">{item.description}</div>}
              {item.source && <div className="text-[10.5px] font-mono text-faint truncate">{item.source}</div>}
            </div>
          ))}
        </div>
      )}
    </section>
  );
}
