import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Download, Film, FileText, Image as ImageIcon, Music, RefreshCw, X } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import type { SessionAssetItem } from "../../lib/types";
import { cn } from "../../lib/utils";
import { streamBus } from "../../store/app-store";
import { useCover } from "../../ui/covers";
import { Badge, Button, EmptyState } from "../../ui/primitives";

type FilterKind = "all" | "image" | "video" | "audio" | "document";

const FILTERS: { id: FilterKind; label: string }[] = [
  { id: "all", label: "전체" },
  { id: "image", label: "이미지" },
  { id: "video", label: "비디오" },
  { id: "audio", label: "오디오" },
  { id: "document", label: "문서" },
];

function formatBytes(n?: number): string {
  if (!n || n <= 0) return "";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / (1024 * 1024)).toFixed(1)} MB`;
}

export function MediaAssetsPanel({ sessionKey, storageScope = "" }: { sessionKey?: string; storageScope?: string }) {
  const [assets, setAssets] = useState<SessionAssetItem[]>([]);
  const [supported, setSupported] = useState<boolean>(true);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [filter, setFilter] = useState<FilterKind>("all");
  const [preview, setPreview] = useState<SessionAssetItem | null>(null);
  useCover(Boolean(preview?.contentUrl), () => setPreview(null));

  const pending = useRef<AbortController | null>(null);
  const [next, setNext] = useState("");
  const [reason, setReason] = useState("");
  const load = useCallback(async (cursor = "") => {
    pending.current?.abort();
    if (!sessionKey) return;
    const controller = new AbortController();
    pending.current = controller;
    setLoading(true);
    try {
      const query = cursor ? `?cursor=${encodeURIComponent(cursor)}` : "";
      const res = await api<{ supported: boolean; assets: SessionAssetItem[]; reason?: string; next?: string }>(
        `/api/sessions/${encodeURIComponent(sessionKey)}/assets${query}`,
        { signal: controller.signal, sessionStore: storageScope },
      );
      if (controller.signal.aborted) return;
      setSupported(res.supported);
      setReason(res.reason ?? "");
      setNext(res.next === cursor ? "" : res.next ?? "");
      if (!cursor) setPreview(null);
      setAssets((prior) => cursor ? [...new Map([...prior, ...res.assets].map((a) => [a.id, a])).values()] : res.assets);
      setError("");
    } catch (err) {
      if (controller.signal.aborted) return;
      if (!cursor) {
        setPreview(null);
        setAssets([]);
        setNext("");
      }
      setError(err instanceof ApiError ? err.message : "미디어 에셋을 불러오지 못했습니다.");
    } finally {
      if (!controller.signal.aborted) setLoading(false);
    }
  }, [sessionKey, storageScope]);

  function unavailable(id: string) {
    setAssets((list) => list.map((asset) => asset.id === id ? {
      ...asset, contentUrl: undefined, unavailableReason: "원본 파일을 읽지 못했습니다. 새로고침해 다시 확인하세요.",
    } : asset));
    setPreview((current) => current?.id === id ? null : current);
  }

  useEffect(() => {
    void load();
    return () => pending.current?.abort();
  }, [load]);

  useEffect(() => {
    if (!sessionKey) return;
    return streamBus.onSessionAsset((ev) => {
      if (!ev.key || ev.key === sessionKey) {
        void load();
      }
    });
  }, [sessionKey, load]);

  useEffect(() => {
    if (!preview) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        setPreview(null);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [preview]);

  const filtered = useMemo(() => {
    if (filter === "all") return assets;
    return assets.filter((a) => a.type === filter);
  }, [assets, filter]);

  if (!sessionKey) {
    return (
      <div className="p-4">
        <EmptyState
          icon={<ImageIcon size={18} />}
          title="세션을 선택하세요"
          description="OpenCode 2.6.3+ 세션에서 생성·첨부된 이미지, 비디오, 오디오와 문서를 모아 봅니다."
        />
      </div>
    );
  }

  return (
    <div className="flex h-full flex-col">
      <div className="flex items-center justify-between gap-2 border-b border-border px-3 py-2">
        <div className="flex flex-wrap gap-1" role="tablist" aria-label="미디어 분류">
          {FILTERS.map((f) => (
            <button
              key={f.id}
              type="button"
              role="tab"
              aria-selected={filter === f.id}
              onClick={() => setFilter(f.id)}
              className={cn(
                "rounded-md px-2 py-1 text-[12px] font-medium transition-colors cursor-pointer",
                filter === f.id ? "bg-panel text-text border border-border2" : "text-dim hover:text-text hover:bg-panel2",
              )}
            >
              {f.label}
            </button>
          ))}
        </div>
        <Button size="xs" variant="ghost" onClick={() => void load()} disabled={loading} aria-label="미디어 새로고침">
          <RefreshCw size={12} className={cn(loading && "animate-spin")} />
        </Button>
      </div>

      <div className="min-h-0 flex-1 overflow-y-auto p-3">
        {error && (
          <div className="mb-2 rounded-md border border-danger/30 bg-danger/10 px-2.5 py-2 text-[12px] text-danger" role="alert">
            {error}
          </div>
        )}
        {!supported && !loading && !error && (
          <EmptyState
            icon={<ImageIcon size={18} />}
            title="미디어 자산을 사용할 수 없습니다"
            description={reason || "이 세션의 Provider가 미디어 자산 API를 지원하지 않습니다."}
          />
        )}
        {supported && !loading && !error && !next && filtered.length === 0 && (
          <EmptyState
            icon={<ImageIcon size={18} />}
            title="미디어 에셋이 없습니다"
            description="세션에서 이미지·비디오를 생성하거나 파일을 첨부하면 자동으로 여기에 표시됩니다."
          />
        )}
        {supported && filtered.length > 0 && (
          <div className="grid grid-cols-2 gap-2.5">
            {filtered.map((asset) => {
              const title = asset.name || asset.path?.split("/").pop() || asset.id;
              const isImg = asset.type === "image";
              const isVid = asset.type === "video";
              const isAud = asset.type === "audio";
              const dims = asset.width && asset.height ? `${asset.width}×${asset.height}` : "";
              const size = formatBytes(asset.bytes);
              return (
                <div key={asset.id} className="overflow-hidden rounded-lg border border-border bg-panel2/40 flex flex-col">
                  <button
                    type="button"
                    onClick={() => asset.contentUrl && setPreview(asset)}
                    aria-label={title + " 미리보기"}
                    disabled={!asset.contentUrl}
                    className="relative aspect-video w-full bg-bg/80 flex items-center justify-center overflow-hidden cursor-pointer disabled:cursor-default"
                  >
                    {isImg && asset.contentUrl ? (
                      <img src={asset.contentUrl} onError={() => unavailable(asset.id)} alt={title} className="h-full w-full object-cover" loading="lazy" />
                    ) : isVid && asset.contentUrl ? (
                      <video src={asset.contentUrl} onError={() => unavailable(asset.id)} className="h-full w-full object-cover" muted playsInline preload="metadata" />
                    ) : isAud ? (
                      <Music size={22} className="text-dim" />
                    ) : isVid ? (
                      <Film size={22} className="text-dim" />
                    ) : (
                      <FileText size={22} className="text-dim" />
                    )}
                    {typeof asset.progress === "number" && asset.progress >= 0 && asset.progress < 100 && (
                      <div className="absolute inset-x-0 bottom-0 bg-bg/80 px-2 py-1">
                        <div className="h-1.5 w-full overflow-hidden rounded-full bg-panel3">
                          <div className="h-full bg-accent transition-all" style={{ width: `${Math.min(100, Math.max(0, asset.progress))}%` }} />
                        </div>
                        <span className="mt-0.5 block text-[12px] text-dim">{Math.round(asset.progress)}%</span>
                      </div>
                    )}
                  </button>
                  <div className="p-2 flex flex-col gap-1">
                    <div className="flex items-center justify-between gap-1">
                      <span className="truncate text-[12px] font-medium text-text" title={title}>
                        {title}
                      </span>
                      {asset.contentUrl && (
                        <a
                          href={asset.contentUrl}
                          download={title}
                          className="text-dim hover:text-text shrink-0"
                          aria-label={`${title} 다운로드`}
                        >
                          <Download size={12} />
                        </a>
                      )}
                    </div>
                    {asset.unavailableReason && (
                      <p className="break-words text-[12px] text-dim">{asset.unavailableReason}</p>
                    )}
                    <div className="flex flex-wrap items-center gap-1 text-[12px] text-faint">
                      <Badge className="text-[12px]">{asset.type}</Badge>
                      {dims && <span>{dims}</span>}
                      {size && <span>{size}</span>}
                    </div>
                  </div>
                </div>
              );
            })}
          </div>
        )}
        {supported && next && (
          <Button className="mt-3 w-full" variant="secondary" disabled={loading} onClick={() => void load(next)}>
            {loading ? "불러오는 중…" : "미디어 더 보기"}
          </Button>
        )}
      </div>

      {preview && preview.contentUrl && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4"
          role="dialog"
          aria-modal="true"
          aria-label="미디어 미리보기"
          onClick={() => setPreview(null)}
        >
          <div className="relative max-h-[90vh] max-w-[90vw] rounded-xl border border-border bg-panel p-3 shadow-xl" onClick={(e) => e.stopPropagation()}>
            <div className="mb-2 flex items-center justify-between gap-3">
              <span className="truncate text-[13px] font-medium text-text">{preview.name || preview.id}</span>
              <div className="flex items-center gap-2">
                <a
                  href={preview.contentUrl}
                  download={preview.name || preview.id}
                  className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-[12px] text-dim hover:text-text"
                >
                  <Download size={12} /> 다운로드
                </a>
                <button type="button" onClick={() => setPreview(null)} className="text-dim hover:text-text cursor-pointer" aria-label="미리보기 닫기">
                  <X size={16} />
                </button>
              </div>
            </div>
            {preview.type === "image" ? (
              <img src={preview.contentUrl} onError={() => unavailable(preview.id)} alt={preview.name || preview.id} className="max-h-[75vh] max-w-[82vw] rounded object-contain" />
            ) : preview.type === "video" ? (
              <video src={preview.contentUrl} onError={() => unavailable(preview.id)} controls className="max-h-[75vh] max-w-[82vw] rounded" />
            ) : preview.type === "audio" ? (
              <audio src={preview.contentUrl} onError={() => unavailable(preview.id)} controls className="w-80 max-w-[80vw]" />
            ) : (
              <iframe
                src={preview.contentUrl}
                sandbox=""
                referrerPolicy="no-referrer"
                title={preview.name || preview.id}
                className="h-[70vh] w-[75vw] rounded border border-border bg-white"
              />
            )}
          </div>
        </div>
      )}
    </div>
  );
}
