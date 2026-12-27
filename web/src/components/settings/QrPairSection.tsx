import { useMemo, useState } from "react";
import { Copy, QrCode, RefreshCw } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { copyText } from "../../lib/clipboard";
import { encodeQrMatrix, qrSvgPath } from "../../lib/qr-svg";
import { toast } from "../../store/toast-store";
import { Button } from "../../ui/primitives";

interface IssuedPairCode {
  code: string;
  expiresAt: number;
  localUrl?: string;
  tailnetUrl?: string;
  externalUrl?: string;
}

export function QrPairSection() {
  const [issued, setIssued] = useState<IssuedPairCode | null>(null);
  const [busy, setBusy] = useState(false);
  const [selectedBase, setSelectedBase] = useState<"tailnet" | "external" | "local">("tailnet");

  async function issue() {
    if (busy) return;
    setBusy(true);
    try {
      const res = await api<IssuedPairCode>("/auth/pair-code", { method: "POST", body: {} });
      setIssued(res);
      if (res.tailnetUrl) setSelectedBase("tailnet");
      else if (res.externalUrl) setSelectedBase("external");
      else setSelectedBase("local");
    } catch (err) {
      toast("QR 페어링 코드 발급 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusy(false);
    }
  }

  const baseUrl = useMemo(() => {
    if (!issued) return "";
    if (selectedBase === "tailnet" && issued.tailnetUrl) return issued.tailnetUrl;
    if (selectedBase === "external" && issued.externalUrl) return issued.externalUrl;
    return issued.localUrl || (typeof window !== "undefined" ? window.location.origin : "");
  }, [issued, selectedBase]);

  const pairUrl = issued && baseUrl ? `${baseUrl.replace(/\/+$/, "")}/#pair=${issued.code}` : "";

  const qr = useMemo(() => {
    if (!pairUrl) return null;
    try {
      const matrix = encodeQrMatrix(pairUrl);
      const margin = 4;
      return { viewBox: matrix.length + margin * 2, d: qrSvgPath(matrix, margin) };
    } catch {
      return null;
    }
  }, [pairUrl]);

  return (
    <div className="p-3 rounded-lg bg-panel2/70 border border-border space-y-2.5">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 text-[12px] font-semibold text-dim">
          <QrCode size={13} className="text-accent" /> 모바일 · 다른 브라우저 QR 연결
        </div>
        <Button size="xs" variant="secondary" disabled={busy} onClick={() => void issue()}>
          {busy ? <RefreshCw size={12} className="animate-spin" /> : <QrCode size={12} />}
          {issued ? "새 코드 발급" : "QR 코드 발급"}
        </Button>
      </div>
      {!issued ? (
        <p className="text-[12px] text-faint">
          10분 동안 유효한 일회용 페어링 코드를 발급해 스마트폰 카메라로 바로 연결합니다. 로컬 PC에서는{" "}
          <code className="font-mono text-text">./scripts/dev open</code>으로 즉시 열 수 있습니다.
        </p>
      ) : (
        <div className="space-y-2.5">
          {(issued.tailnetUrl || issued.externalUrl) && (
            <div className="flex flex-wrap items-center gap-1">
              {issued.tailnetUrl && (
                <Button size="xs" variant={selectedBase === "tailnet" ? "primary" : "ghost"} onClick={() => setSelectedBase("tailnet")}>
                  Tailscale
                </Button>
              )}
              {issued.externalUrl && (
                <Button size="xs" variant={selectedBase === "external" ? "primary" : "ghost"} onClick={() => setSelectedBase("external")}>
                  외부 주소
                </Button>
              )}
              {issued.localUrl && (
                <Button size="xs" variant={selectedBase === "local" ? "primary" : "ghost"} onClick={() => setSelectedBase("local")}>
                  로컬 주소
                </Button>
              )}
            </div>
          )}
          <div className="flex flex-col sm:flex-row items-center gap-3">
            {qr && (
              <div className="p-2 rounded-lg bg-white border border-border shrink-0">
                <svg
                  role="img"
                  aria-label="브라우저 페어링 QR 코드"
                  viewBox={`0 0 ${qr.viewBox} ${qr.viewBox}`}
                  width={136}
                  height={136}
                  shapeRendering="crispEdges"
                >
                  <rect width={qr.viewBox} height={qr.viewBox} fill="#ffffff" />
                  <path d={qr.d} fill="#111827" />
                </svg>
              </div>
            )}
            <div className="flex-1 min-w-0 space-y-1.5 text-[12px]">
              <div className="text-dim">일회용 코드 (10분 유효 · 1회 사용 후 폐기)</div>
              <div className="font-mono text-text break-all bg-bg px-2 py-1 rounded border border-border">
                {issued.code}
              </div>
              <div className="flex flex-wrap gap-1.5">
                <Button size="xs" variant="ghost" onClick={() => void copyText(issued.code, "페어링 코드를")}>
                  <Copy size={12} /> 코드 복사
                </Button>
                {pairUrl && (
                  <Button size="xs" variant="ghost" onClick={() => void copyText(pairUrl, "연결 주소를")}>
                    <Copy size={12} /> 링크 복사
                  </Button>
                )}
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
