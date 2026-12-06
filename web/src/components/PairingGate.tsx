import { useState } from "react";
import { ArrowRight, Terminal } from "lucide-react";
import { api, ApiError } from "../lib/api";
import { useAppStore } from "../store/app-store";
import { Button, Input } from "../ui/primitives";

export function PairingGate() {
  const [code, setCode] = useState("");
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const bootstrap = useAppStore((s) => s.bootstrap);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (!code.trim() || busy) return;
    setBusy(true);
    setError("");
    try {
      await api("/auth/pair", {
        method: "POST",
        body: { code: code.trim(), name: name.trim() },
      });
      await bootstrap();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "브라우저 연결에 실패했습니다.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="min-h-dvh flex items-center justify-center bg-bg p-4">
      <div className="w-full max-w-sm rounded-xl bg-panel border border-border2 shadow-2xl p-6 space-y-5">
        <div className="flex items-center gap-2.5">
          <div className="h-8 w-8 rounded-lg bg-accent text-accent-fg flex items-center justify-center font-mono font-bold">
            <Terminal size={16} />
          </div>
          <div>
            <div className="font-mono font-bold text-[15px] text-text leading-tight">ez-code</div>
            <div className="text-[11.5px] text-dim">다중 프로젝트 AI 코딩 콕핏</div>
          </div>
        </div>

        <div className="space-y-1">
          <h1 className="text-[16px] font-semibold text-text">로컬 브라우저 연결</h1>
          <p className="text-[12.5px] text-dim leading-relaxed">
            터미널에서 <code className="px-1.5 py-0.5 rounded bg-panel2 border border-border text-text">./scripts/dev pair</code> 를 실행하고 발급된 일회용 코드를 10분 안에 입력하세요.
          </p>
        </div>

        <form onSubmit={submit} className="space-y-3">
          <div className="space-y-1">
            <label htmlFor="pair-code" className="block text-[12px] font-medium text-dim">
              페어링 코드
            </label>
            <Input
              id="pair-code"
              value={code}
              onChange={(e) => setCode(e.target.value)}
              placeholder="일회용 코드 붙여넣기"
              autoFocus
              autoComplete="off"
              className="h-9 font-mono"
            />
          </div>
          <div className="space-y-1">
            <label htmlFor="pair-name" className="block text-[12px] font-medium text-dim">
              브라우저 이름 (선택)
            </label>
            <Input
              id="pair-name"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="예: 작업용 PC"
              className="h-9"
            />
          </div>
          {error && (
            <div role="alert" className="text-[12px] text-danger bg-danger/10 border border-danger/30 rounded-md px-2.5 py-2">
              {error}
            </div>
          )}
          <Button type="submit" variant="primary" size="md" className="w-full" disabled={busy || !code.trim()}>
            <span>{busy ? "연결 중…" : "연결하기"}</span>
            <ArrowRight size={14} />
          </Button>
        </form>
      </div>
    </div>
  );
}
