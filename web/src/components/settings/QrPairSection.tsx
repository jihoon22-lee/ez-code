import { useEffect, useMemo, useState } from "react";
import { Copy, QrCode, RefreshCw } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { copyText } from "../../lib/clipboard";
import { encodeQrMatrix, qrSvgPath } from "../../lib/qr-svg";
import { Button } from "../../ui/primitives";

interface IssuedPairCode {
  code: string;
  expiresAt: number;
  localUrl?: string;
  tailnetUrl?: string;
  externalUrl?: string;
}

// A setting called "external" can itself be localhost. Use the parsed
// address, including normalized short IPv4 and bracketed IPv6 literals.
function destinations(issued: IssuedPairCode) {
  const result = new Map<string, { origin: string; label: string; remote: boolean }>();
  for (const [candidate, label] of [
    [issued.tailnetUrl, "Tailscale"], [issued.externalUrl, "외부 주소"], [issued.localUrl, "이 PC"],
  ] as const) {
    if (!candidate) continue;
    try {
      const url = new URL(candidate);
      if (!["http:", "https:"].includes(url.protocol) || url.username || url.password || url.pathname !== "/" || url.hash || url.search) continue;
      const host = url.hostname.replace(/\.$/, "");
      const local = label === "이 PC" || host === "localhost" || host.endsWith(".localhost") ||
        /^127\.\d+\.\d+\.\d+$/.test(host) || host === "0.0.0.0" || host === "[::1]" || host === "[::]" ||
        /^\[::ffff:7f[0-9a-f]{2}:/.test(host);
      if (!result.has(url.origin)) result.set(url.origin, { origin: url.origin, label: local ? "이 PC" : label, remote: !local });
    } catch {
      // Do not construct a link with an unrecognized base.
    }
  }
  const all = [...result.values()];
  const local = all.filter((entry) => !entry.remote).at(-1);
  return [...all.filter((entry) => entry.remote), ...(local ? [local] : [])];
}

export function QrPairSection() {
  const [issued, setIssued] = useState<IssuedPairCode | null>(null);
  const [remaining, setRemaining] = useState(0);
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  const [selected, setSelected] = useState(0);

  useEffect(() => {
    if (!issued) return;
    let timer: number;
    const refresh = () => {
      window.clearTimeout(timer);
      const ms = issued.expiresAt - Date.now();
      if (ms <= 0) {
        setRemaining(0);
        setIssued(null);
        setProblem("연결 코드가 만료됐습니다. 연결하려면 새 코드를 발급하세요.");
        return;
      }
      setRemaining(Math.ceil(ms / 1000));
      timer = window.setTimeout(refresh, Math.min(ms, 1000));
    };
    refresh();
    document.addEventListener("visibilitychange", refresh);
    window.addEventListener("pageshow", refresh);
    window.addEventListener("focus", refresh);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", refresh);
      window.removeEventListener("pageshow", refresh);
      window.removeEventListener("focus", refresh);
    };
  }, [issued]);

  async function issue() {
    if (busy) return;
    setBusy(true);
    setProblem("");
    // Even a lost response can mean the old one-time code was replaced.
    setIssued(null);
    setSelected(0);
    try {
      const next = await api<IssuedPairCode>("/auth/pair-code", { method: "POST", body: {} });
      if (!next?.code || !Number.isFinite(next.expiresAt)) throw new Error();
      setRemaining(Math.max(0, Math.ceil((next.expiresAt - Date.now()) / 1000)));
      setIssued(next);
    } catch (err) {
      setProblem(err instanceof ApiError ? err.message : "코드 발급을 확인하지 못했습니다. 연결을 확인하고 다시 시도하세요.");
    } finally {
      setBusy(false);
    }
  }

  const choices = useMemo(() => issued ? destinations(issued) : [], [issued]);
  const base = choices[selected];
  const pairUrl = issued && base && remaining > 0 ? `${base.origin}/#pair=${encodeURIComponent(issued.code)}` : "";
  const qr = useMemo(() => {
    if (!base?.remote || !pairUrl) return null;
    try {
      const matrix = encodeQrMatrix(pairUrl);
      const margin = 4;
      return { viewBox: matrix.length + margin * 2, d: qrSvgPath(matrix, margin) };
    } catch {
      return null;
    }
  }, [base, pairUrl]);

  function copy(value: string, what: string) {
    if (issued && Date.now() < issued.expiresAt) void copyText(value, what);
    else {
      setIssued(null);
      setProblem("연결 코드가 만료됐습니다. 연결하려면 새 코드를 발급하세요.");
    }
  }

  return (
    <section aria-label="다른 브라우저 연결" className="space-y-2.5 rounded-lg border border-border bg-panel2/70 p-3 text-[12px]">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 font-semibold text-dim">
          <QrCode size={13} className="text-accent" /> 다른 브라우저 연결
        </div>
        <Button size="xs" variant="secondary" disabled={busy} onClick={() => void issue()}>
          <RefreshCw size={12} className={busy ? "animate-spin" : undefined} />
          {busy ? "발급 중…" : issued || problem ? "새 코드 발급" : "연결 코드 발급"}
        </Button>
      </div>
      {problem && <p role="alert" className="text-warning">{problem}</p>}
      {!issued ? (
        <p className="text-dim">10분 동안 한 번 사용할 수 있습니다. 새로 발급하면 이전 코드는 사용할 수 없습니다. 다른 기기용 주소가 있을 때만 QR 코드를 표시합니다.</p>
      ) : remaining > 0 && (
        <div className="space-y-2.5">
          {choices.length > 1 && (
            <div className="flex flex-wrap gap-1">
              {choices.map(({ origin, label }, index) => (
                <Button key={origin} size="xs" aria-pressed={selected === index} variant={selected === index ? "primary" : "ghost"} onClick={() => setSelected(index)}>{label}</Button>
              ))}
            </div>
          )}
          <p className="text-dim">{base?.remote
            ? qr ? "이 주소에 접속할 수 있는 다른 기기에서 QR 코드를 스캔하세요." : "다른 기기에서 링크를 열거나 코드를 입력하세요."
            : base ? "이 PC의 다른 브라우저 전용 주소입니다. 스마트폰에서는 연결할 수 없습니다."
            : "사용 가능한 주소가 없습니다. 연결할 브라우저에서 직접 코드를 입력하세요."}</p>
          {base && <p className="break-all font-mono">{base.origin}</p>}
          <div className="flex flex-col items-center gap-3 sm:flex-row">
            {qr && (
              <div className="shrink-0 rounded-lg border border-border bg-white p-2">
                <svg role="img" aria-label="브라우저 페어링 QR 코드" viewBox={`0 0 ${qr.viewBox} ${qr.viewBox}`} width={136} height={136} shapeRendering="crispEdges">
                  <rect width={qr.viewBox} height={qr.viewBox} fill="#ffffff" />
                  <path d={qr.d} fill="#111827" />
                </svg>
              </div>
            )}
            <div className="min-w-0 flex-1 space-y-1.5">
              <p className="tabular-nums text-dim">일회용 코드 · {Math.floor(remaining / 60)}분 {remaining % 60}초 남음</p>
              <p className="break-all rounded border border-border bg-bg px-2 py-1 font-mono">{issued.code}</p>
              <div className="flex flex-wrap gap-1.5">
                <Button size="xs" variant="ghost" onClick={() => copy(issued.code, "연결 코드를")}><Copy size={12} /> 코드 복사</Button>
                {pairUrl && <Button size="xs" variant="ghost" onClick={() => copy(pairUrl, "연결 주소를")}><Copy size={12} /> 링크 복사</Button>}
              </div>
            </div>
          </div>
        </div>
      )}
    </section>
  );
}
