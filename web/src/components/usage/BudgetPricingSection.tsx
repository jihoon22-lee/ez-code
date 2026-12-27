import { useCallback, useEffect, useState } from "react";
import { AlertTriangle, Coins, Plus, ShieldAlert, Trash2 } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { formatCost } from "../../lib/usage-model";
import { cn } from "../../lib/utils";
import { toast } from "../../store/toast-store";
import { Badge, Button, Input, Switch } from "../../ui/primitives";

interface ModelPrice {
  model: string;
  inputPerM: number;
  outputPerM: number;
  cacheReadPerM: number;
  cacheWritePerM: number;
  updated: number;
  builtin?: boolean;
}

interface BudgetPeriodStatus {
  limitUsd: number;
  reportedUsd: number;
  estimatedUsd: number;
  totalUsd: number;
  ratio: number;
  state: "none" | "ok" | "warning" | "exceeded";
}

export interface BudgetStatus {
  scope: string;
  budget: {
    scope: string;
    dailyUsd: number;
    monthlyUsd: number;
    warnPct: number;
    pauseAutoOnCap: boolean;
  };
  daily: BudgetPeriodStatus;
  monthly: BudgetPeriodStatus;
  state: "none" | "ok" | "warning" | "exceeded";
  autoPaused: boolean;
}

function PeriodBar({ label, period }: { label: string; period: BudgetPeriodStatus }) {
  const pct = period.limitUsd > 0 ? Math.min(100, Math.round(period.ratio * 100)) : 0;
  const tone =
    period.state === "exceeded"
      ? "bg-danger"
      : period.state === "warning"
        ? "bg-warning"
        : "bg-accent";
  return (
    <div className="space-y-1">
      <div className="flex items-center justify-between text-[12px]">
        <span className="text-dim font-medium">{label}</span>
        <span className="font-mono tabular-nums text-text">
          {formatCost(period.totalUsd)}
          {period.limitUsd > 0 ? ` / ${formatCost(period.limitUsd)} (${Math.round(period.ratio * 100)}%)` : " (한도 없음)"}
        </span>
      </div>
      <div className="h-2 rounded-full bg-panel2 overflow-hidden">
        <div className={cn("h-full transition-all", tone)} style={{ width: `${pct}%` }} />
      </div>
      <div className="text-[12px] text-faint tabular-nums">
        Provider 보고 {formatCost(period.reportedUsd)} · 로컬 추정 {formatCost(period.estimatedUsd)}
      </div>
    </div>
  );
}

export function BudgetPricingSection({ scope = "global" }: { scope?: string }) {
  const [status, setStatus] = useState<BudgetStatus | null>(null);
  const [prices, setPrices] = useState<ModelPrice[]>([]);
  const [editOpen, setEditOpen] = useState(false);
  const [pricingOpen, setPricingOpen] = useState(false);
  const [savingBudget, setSavingBudget] = useState(false);
  const [savingPrice, setSavingPrice] = useState(false);

  const [dailyInput, setDailyInput] = useState("0");
  const [monthlyInput, setMonthlyInput] = useState("0");
  const [warnPctInput, setWarnPctInput] = useState("80");
  const [pauseAuto, setPauseAuto] = useState(true);

  const [newModel, setNewModel] = useState("");
  const [newIn, setNewIn] = useState("3");
  const [newOut, setNewOut] = useState("15");
  const [newCacheRead, setNewCacheRead] = useState("0.3");

  const load = useCallback(async () => {
    try {
      const [st, pr] = await Promise.all([
        api<BudgetStatus>(`/api/usage/budget/status?scope=${encodeURIComponent(scope)}`),
        api<{ items: ModelPrice[] }>("/api/usage/pricing"),
      ]);
      if (!st?.budget || !st.daily || !st.monthly) return;
      setStatus(st);
      setDailyInput(String(st.budget.dailyUsd || 0));
      setMonthlyInput(String(st.budget.monthlyUsd || 0));
      setWarnPctInput(String(st.budget.warnPct || 80));
      setPauseAuto(st.budget.pauseAutoOnCap);
      setPrices(pr?.items ?? []);
    } catch {
      /* older Daemon without budget-v1 */
    }
  }, [scope]);

  useEffect(() => {
    void load();
  }, [load]);

  async function saveBudget(e: React.FormEvent) {
    e.preventDefault();
    if (savingBudget) return;
    setSavingBudget(true);
    try {
      const res = await api<BudgetStatus>("/api/usage/budget", {
        method: "PUT",
        body: {
          scope,
          dailyUsd: Number(dailyInput) || 0,
          monthlyUsd: Number(monthlyInput) || 0,
          warnPct: Number(warnPctInput) || 80,
          pauseAutoOnCap: pauseAuto,
        },
      });
      setStatus(res);
      setEditOpen(false);
      toast("개인 지출 예산 설정을 저장했습니다", "success");
    } catch (err) {
      toast("예산 저장 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setSavingBudget(false);
    }
  }

  async function savePrice(e: React.FormEvent) {
    e.preventDefault();
    const model = newModel.trim();
    if (!model || savingPrice) return;
    setSavingPrice(true);
    try {
      const res = await api<{ items: ModelPrice[] }>("/api/usage/pricing", {
        method: "PUT",
        body: {
          model,
          inputPerM: Number(newIn) || 0,
          outputPerM: Number(newOut) || 0,
          cacheReadPerM: Number(newCacheRead) || 0,
          cacheWritePerM: 0,
        },
      });
      setPrices(res.items ?? []);
      setNewModel("");
      await load();
      toast(`${model} 단가를 저장했습니다`, "success");
    } catch (err) {
      toast("단가 저장 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setSavingPrice(false);
    }
  }

  async function removePrice(model: string) {
    try {
      await api(`/api/usage/pricing?model=${encodeURIComponent(model)}`, { method: "DELETE" });
      await load();
      toast(`${model} 사용자 단가를 삭제했습니다`, "info");
    } catch (err) {
      toast("단가 삭제 실패", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  if (!status) return null;

  return (
    <section aria-label="개인 지출 예산 및 추정 단가" className="rounded-xl border border-border bg-panel p-4 space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Coins size={15} className="text-accent" />
          <h2 className="text-[14px] font-semibold text-text">개인 지출 예산 · 로컬 비용 추정</h2>
          {status.state === "warning" && (
            <Badge className="text-warning">
              <AlertTriangle size={11} className="mr-1" /> 경고 ({status.budget.warnPct}%+)
            </Badge>
          )}
          {status.state === "exceeded" && (
            <Badge className="text-danger">
              <ShieldAlert size={11} className="mr-1" /> 한도 도달 (100%)
            </Badge>
          )}
          {status.autoPaused && (
            <Badge className="text-warning">자동 예약·재시도 일시 중지됨</Badge>
          )}
        </div>
        <div className="flex items-center gap-1.5">
          <Button size="xs" variant={editOpen ? "secondary" : "ghost"} onClick={() => setEditOpen((v) => !v)}>
            예산 설정
          </Button>
          <Button size="xs" variant={pricingOpen ? "secondary" : "ghost"} onClick={() => setPricingOpen((v) => !v)}>
            로컬 단가표 ({prices.length})
          </Button>
        </div>
      </div>

      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        <PeriodBar label="오늘 지출" period={status.daily} />
        <PeriodBar label="이번 달 지출" period={status.monthly} />
      </div>

      {status.autoPaused && (
        <div role="status" className="px-3 py-2 rounded-lg bg-warning/10 border border-warning/35 text-[12px] text-warning">
          설정한 개인 예산 100%에 도달해 예약 실행과 검사 자동 재시도가 일시 중지되었습니다. 수동 프롬프트는 계속 보낼 수 있습니다.
        </div>
      )}

      {editOpen && (
        <form onSubmit={saveBudget} className="p-3 rounded-lg bg-panel2/60 border border-border space-y-3">
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-2.5">
            <label className="space-y-1 text-[12px] text-dim">
              <span>일일 한도 (USD, 0=무제한)</span>
              <Input type="number" step="any" min="0" value={dailyInput} onChange={(e) => setDailyInput(e.target.value)} className="h-8 font-mono" />
            </label>
            <label className="space-y-1 text-[12px] text-dim">
              <span>월간 한도 (USD, 0=무제한)</span>
              <Input type="number" step="any" min="0" value={monthlyInput} onChange={(e) => setMonthlyInput(e.target.value)} className="h-8 font-mono" />
            </label>
            <label className="space-y-1 text-[12px] text-dim">
              <span>경고 임계치 (%)</span>
              <Input type="number" min="10" max="99" value={warnPctInput} onChange={(e) => setWarnPctInput(e.target.value)} className="h-8 font-mono" />
            </label>
          </div>
          <Switch
            checked={pauseAuto}
            onChange={setPauseAuto}
            label="100% 도달 시 자동 실행(예약·검사 자동 재시도)만 일시 중지"
            description="수동 채팅 전송은 경고 표시 후 계속 허용됩니다."
          />
          <div className="flex justify-end gap-1.5">
            <Button type="button" size="xs" variant="ghost" onClick={() => setEditOpen(false)}>취소</Button>
            <Button type="submit" size="xs" variant="primary" disabled={savingBudget}>
              {savingBudget ? "저장 중…" : "예산 저장"}
            </Button>
          </div>
        </form>
      )}

      {pricingOpen && (
        <div className="p-3 rounded-lg bg-panel2/60 border border-border space-y-3">
          <p className="text-[12px] text-dim">
            Provider가 직접 비용을 보고하지 않는 턴에 대해서만 아래 단가표(1M 토큰당 USD)로 추정 비용을 계산합니다.
          </p>
          <form onSubmit={savePrice} className="grid grid-cols-2 sm:grid-cols-5 gap-1.5 items-end">
            <label className="col-span-2 sm:col-span-2 space-y-1 text-[12px] text-dim">
              <span>모델명 또는 접두사</span>
              <Input value={newModel} onChange={(e) => setNewModel(e.target.value)} placeholder="예: claude-sonnet-4" className="h-7.5 font-mono text-[12px]" />
            </label>
            <label className="space-y-1 text-[12px] text-dim">
              <span>입력 $/1M</span>
              <Input type="number" step="any" min="0" value={newIn} onChange={(e) => setNewIn(e.target.value)} className="h-7.5 font-mono text-[12px]" />
            </label>
            <label className="space-y-1 text-[12px] text-dim">
              <span>출력 $/1M</span>
              <Input type="number" step="any" min="0" value={newOut} onChange={(e) => setNewOut(e.target.value)} className="h-7.5 font-mono text-[12px]" />
            </label>
            <div className="flex items-end gap-1">
              <label className="flex-1 space-y-1 text-[12px] text-dim">
                <span>캐시읽기</span>
                <Input type="number" step="any" min="0" value={newCacheRead} onChange={(e) => setNewCacheRead(e.target.value)} className="h-7.5 font-mono text-[12px]" />
              </label>
              <Button type="submit" size="xs" variant="primary" disabled={savingPrice || !newModel.trim()} aria-label="단가 추가">
                <Plus size={12} />
              </Button>
            </div>
          </form>
          <div className="max-h-48 overflow-y-auto divide-y divide-border text-[12px] font-mono">
            {prices.map((p) => (
              <div key={p.model} className="flex items-center justify-between gap-2 py-1.5">
                <div className="min-w-0 flex items-center gap-1.5">
                  <span className="text-text truncate">{p.model}</span>
                  {p.builtin ? <Badge>기본</Badge> : <Badge className="text-accent">사용자</Badge>}
                </div>
                <div className="flex items-center gap-2 text-dim tabular-nums shrink-0">
                  <span>입력 ${p.inputPerM}</span>
                  <span>출력 ${p.outputPerM}</span>
                  {!p.builtin && (
                    <button
                      type="button"
                      aria-label={`${p.model} 단가 삭제`}
                      onClick={() => void removePrice(p.model)}
                      className="text-faint hover:text-danger cursor-pointer"
                    >
                      <Trash2 size={12} />
                    </button>
                  )}
                </div>
              </div>
            ))}
          </div>
        </div>
      )}
    </section>
  );
}
