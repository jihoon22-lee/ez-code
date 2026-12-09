import { useState } from "react";
import { ChevronDown, Globe, KeyRound, Loader2, Pencil, RefreshCw, TerminalSquare, Trash2, Wrench } from "lucide-react";
import { api, ApiError } from "../../../lib/api";
import { formatFetchedAt, mcpOriginLabel, mcpStatusMeta, toneClass, toneDot, type McpToolList as ToolListResult } from "../../../lib/extensions";
import { providerPath } from "../../../lib/extensions-api";
import type { ExtensionItem } from "../../../lib/types";
import { cn } from "../../../lib/utils";
import { Badge, Button } from "../../../ui/primitives";
import { McpToolList } from "./McpToolList";

export function McpServerCard({
  item,
  providerId,
  online,
  canEdit,
  toggling,
  onToggle,
  onEdit,
  onRemove,
}: {
  item: ExtensionItem;
  providerId: string;
  online: boolean;
  canEdit: boolean;
  toggling: boolean;
  onToggle: (enabled: boolean) => void;
  onEdit: () => void;
  onRemove: () => void;
}) {
  const [open, setOpen] = useState(false);
  const [tools, setTools] = useState<ToolListResult | null>(null);
  const [loading, setLoading] = useState(false);
  const [toolError, setToolError] = useState("");
  const status = mcpStatusMeta(item.status, online);
  const editable = canEdit && item.editable;
  const def = item.definition;
  const enabled = item.status ? item.status !== "disabled" : !def?.disabled;
  const remote = (def?.type ?? item.type) === "remote";
  const detailId = `mcp-${item.name}-detail`;

  async function loadTools(refresh: boolean) {
    setLoading(true);
    setToolError("");
    try {
      setTools(await api<ToolListResult>(providerPath(providerId, "mcp", item.name, "tools"), { method: "POST", body: { refresh } }));
    } catch (err) {
      setToolError(err instanceof ApiError ? err.message : "도구 목록을 불러오지 못했습니다.");
    } finally {
      setLoading(false);
    }
  }

  return (
    <article className={cn("rounded-lg border bg-panel2/40 transition-colors", open ? "border-border2" : "border-border")} data-testid={`mcp-${item.name}`}>
      <div className="flex items-start gap-2.5 px-3 py-2.5">
        <span className={cn("mt-[7px] h-2 w-2 shrink-0 rounded-full", toneDot[status.tone], item.status === "pending" && "animate-pulse")} aria-hidden />
        <button
          type="button"
          aria-expanded={open}
          aria-controls={open ? detailId : undefined}
          onClick={() => setOpen((v) => !v)}
          className="min-w-0 flex-1 text-left cursor-pointer"
        >
          <span className="flex items-center gap-1.5">
            <span className="truncate font-mono text-[12.5px] font-semibold text-text">{item.name}</span>
            <ChevronDown size={13} className={cn("shrink-0 text-faint transition-transform", open && "rotate-180")} aria-hidden />
          </span>
          <span className="mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[11px] text-faint">
            <span className="inline-flex items-center gap-1">
              {remote ? <Globe size={11} aria-hidden /> : <TerminalSquare size={11} aria-hidden />}
              {remote ? "원격" : item.type || def ? "로컬" : "종류 미확인"}
            </span>
            <span>{mcpOriginLabel(item.origin)}</span>
          </span>
        </button>
        <Badge className={cn("mt-0.5 text-[10.5px]", toneClass[status.tone])}>{status.label}</Badge>
        {editable && (
          <button
            type="button"
            role="switch"
            aria-checked={enabled}
            aria-label={`${item.name} ${enabled ? "끄기" : "켜기"}`}
            disabled={toggling}
            onClick={() => onToggle(!enabled)}
            className={cn(
              "relative mt-0.5 inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-colors cursor-pointer disabled:opacity-50",
              enabled ? "bg-accent border-accent" : "bg-panel3 border-border2",
            )}
          >
            <span className={cn("inline-block h-3.5 w-3.5 rounded-full shadow transition-transform", enabled ? "translate-x-4 bg-accent-fg" : "translate-x-0.5 bg-dim")} />
          </button>
        )}
      </div>
      {item.error && (
        <p className={cn("mx-3 mb-2.5 rounded-md border px-2.5 py-1.5 text-[11.5px] leading-snug break-words", item.status === "needs_auth" ? toneClass.warning : toneClass.danger, !open && "line-clamp-2")}>
          {item.error}
        </p>
      )}
      {open && (
        <div id={detailId} className="space-y-3 border-t border-border px-3 py-3">
          {def ? (
            <dl className="space-y-2 text-[11.5px]">
              {def.command && def.command.length > 0 && (
                <div>
                  <dt className="mb-1 text-faint">실행 명령</dt>
                  <dd className="flex flex-wrap gap-1">
                    {def.command.map((arg, i) => (
                      <code key={i} className={cn("rounded border px-1.5 py-0.5 font-mono text-[11px] break-all", i === 0 ? "border-border2 text-text" : "border-border text-dim")}>
                        {arg === "" ? "''" : arg}
                      </code>
                    ))}
                  </dd>
                </div>
              )}
              {def.url && (
                <div>
                  <dt className="mb-1 text-faint">URL</dt>
                  <dd className="font-mono text-[11px] text-dim break-all">{def.url}</dd>
                </div>
              )}
              {[...(def.environment ?? []), ...(def.headers ?? [])].length > 0 && (
                <div>
                  <dt className="mb-1 text-faint">{def.headers?.length ? "헤더" : "환경 변수"}</dt>
                  <dd className="flex flex-wrap gap-1">
                    {[...(def.environment ?? []), ...(def.headers ?? [])].map((key) => (
                      <span key={key} className="inline-flex items-center gap-1 rounded border border-border px-1.5 py-0.5 font-mono text-[11px] text-dim">
                        <KeyRound size={10} className="text-faint" aria-hidden />
                        {key}
                        <span className="text-faint">=•••</span>
                      </span>
                    ))}
                  </dd>
                </div>
              )}
              {def.oauth && <p className="text-faint">OAuth 인증을 사용하는 서버입니다.</p>}
            </dl>
          ) : (
            <p className="text-[11.5px] text-faint">
              {item.origin === "config" ? "다른 설정 파일에서 정의한 서버라 ez-code가 정의를 읽거나 바꾸지 않습니다." : "OpenCode 실행 중에 추가된 서버라 다시 시작하면 사라집니다."}
            </p>
          )}

          {def && (
            <section aria-label={`${item.name} 도구`} className="space-y-1.5">
              <div className="flex items-center justify-between gap-2">
                <span className="text-[12px] font-medium text-text">
                  {tools ? `도구 ${tools.tools.length}개` : "도구"}
                  {tools && <span className="ml-1.5 text-[11px] font-normal text-faint">{formatFetchedAt(tools.fetchedAt)} 불러옴</span>}
                </span>
                {tools ? (
                  <Button size="xs" variant="ghost" onClick={() => void loadTools(true)} disabled={loading} aria-label="도구 목록 새로고침">
                    <RefreshCw size={11} className={loading ? "animate-spin" : ""} /> 새로고침
                  </Button>
                ) : (
                  <Button size="xs" variant="secondary" onClick={() => void loadTools(false)} disabled={loading}>
                    {loading ? <Loader2 size={11} className="animate-spin" /> : <Wrench size={11} />}
                    {loading ? "불러오는 중…" : "도구 불러오기"}
                  </Button>
                )}
              </div>
              {!tools && !toolError && !loading && (
                <p className="text-[11px] text-faint">{remote ? "서버에 접속해" : "서버를 잠시 실행해"} 제공하는 도구를 확인합니다.</p>
              )}
              {toolError && <p role="alert" className="rounded-md border border-danger/30 bg-danger/10 px-2.5 py-1.5 text-[11.5px] text-danger break-words">{toolError}</p>}
              {tools && <McpToolList tools={tools.tools} />}
              {tools?.truncated && <p className="text-[11px] text-faint">도구가 많아 일부만 표시합니다.</p>}
            </section>
          )}

          {editable && (
            <div className="flex justify-end gap-1.5 pt-0.5">
              <Button size="xs" variant="ghost" onClick={onRemove} className="hover:text-danger">
                <Trash2 size={11} /> 삭제
              </Button>
              <Button size="xs" variant="secondary" onClick={onEdit}>
                <Pencil size={11} /> 편집
              </Button>
            </div>
          )}
        </div>
      )}
    </article>
  );
}
