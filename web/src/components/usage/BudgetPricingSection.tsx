import { useState } from "react";
import { AlertTriangle, Coins, ShieldAlert } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { formatCost } from "../../lib/usage-model";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { useBudget, type BudgetStatus, type BudgetPeriodStatus } from "../../store/budget";
import { toast } from "../../store/toast-store";
import { Badge, Button, Input, Switch } from "../../ui/primitives";
import { LocalPricing } from "./LocalPricing";

function PeriodBar({ label, period, warnPct }: { label: string; period: BudgetPeriodStatus; warnPct: number }) {
  const percent = period.limitUsd > 0 ? period.ratio * 100 : 0;
  const rounded = Math.round(percent);
  // Rounding must not claim a threshold the Daemon has not reached.
  const below = (rounded === 100 && period.state !== "exceeded") || (rounded === warnPct && period.state === "ok");
  const percentText = below ? `${rounded}% 미만` : `${rounded}%`;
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
          {period.limitUsd > 0 ? ` / ${formatCost(period.limitUsd)} (${percentText})` : " (한도 없음)"}
        </span>
      </div>
      <div className="h-2 rounded-full bg-panel2 overflow-hidden">
        <div className={cn("h-full transition-all", tone)} style={{ width: `${Math.min(100, percent)}%` }} />
      </div>
      <div className="text-[12px] text-faint tabular-nums">
        Provider 보고 {formatCost(period.reportedUsd)} · 로컬 추정 {formatCost(period.estimatedUsd)}
      </div>
      {period.estimate && (
        <details className="text-[12px] text-dim">
          <summary className="cursor-pointer">추정 내역{period.estimate.partial && " · 단가 미지정 항목 제외"}</summary>
          <p className="tabular-nums">입력 {formatCost(period.estimate.input)} · 출력과 추론 {formatCost(period.estimate.output)}</p>
          <p className="tabular-nums">캐시 읽기 {formatCost(period.estimate.cacheRead)} · 캐시 쓰기 {formatCost(period.estimate.cacheWrite)}</p>
        </details>
      )}
    </div>
  );
}

interface BudgetDraft {
  daily: string;
  monthly: string;
  warn: string;
  pause: boolean;
  expectedUpdated: number;
  error?: string;
}

function budgetDraft(budget: BudgetStatus["budget"]): BudgetDraft {
  return {
    daily: String(budget.dailyUsd), monthly: String(budget.monthlyUsd), warn: String(budget.warnPct),
    pause: budget.pauseAutoOnCap, expectedUpdated: budget.updated ?? 0,
  };
}

function BudgetProblem({ label, retry }: { label: string; retry: () => void }) {
  return (
    <div role="alert" className="flex flex-wrap items-center gap-2 text-[12px] text-warning">
      <span>{label} 예산을 확인하지 못했습니다.</span>
      <Button size="xs" onClick={retry}>{label} 예산 다시 확인</Button>
    </div>
  );
}

export function BudgetPricingSection({ scope = "global", selected = [] }: { scope?: string; selected?: string[] }) {
  const projects = useAppStore((s) => s.projects);
  const [choice, setChoice] = useState<{ filter: string; id: string }>();
  const [drafts, setDrafts] = useState<Record<string, BudgetDraft>>({});
  const [saving, setSaving] = useState("");
  const filter = JSON.stringify([scope, selected]);
  const target = choice?.filter === filter ? choice.id : scope;
  const project = projects.find((p) => p.id === target);
  const label = target === "global" ? "전체 프로젝트" : project?.name ?? target;
  const all = useBudget("global");
  const single = useBudget(target === "global" ? "" : target);
  const current = target === "global" ? all : single;
  const status = current.data;
  const draft = drafts[target];
  const conflict = !!draft && !!status && draft.expectedUpdated !== (status.budget.updated ?? 0);
  const pending = !!saving;
  const otherDrafts = Object.keys(drafts).filter((id) => id !== target);
  const updateDraft = (next?: BudgetDraft) => {
    setDrafts((prev) => {
      const changed = { ...prev };
      if (next) changed[target] = next;
      else delete changed[target];
      return changed;
    });
  };
  const select = (id: string) => setChoice({ filter, id });
  const refreshTotals = () => {
    all.again();
    if (target !== "global") single.again();
  };

  async function saveBudget(e: React.FormEvent) {
    e.preventDefault();
    if (!draft || pending || !status || conflict || current.loading || current.error) return;
    setSaving(target);
    try {
      const saved = await api<BudgetStatus>("/api/usage/budget", {
        method: "PUT",
        body: {
          scope: target, dailyUsd: Number(draft.daily), monthlyUsd: Number(draft.monthly),
          warnPct: Number(draft.warn), pauseAutoOnCap: draft.pause, expectedUpdated: draft.expectedUpdated,
        },
      });
      if (saved?.scope !== target || saved.budget?.scope !== target) throw new Error();
      updateDraft();
      toast(`${label} 예산을 저장했습니다`, "success");
    } catch (err) {
      updateDraft({ ...draft, error: err instanceof ApiError ? err.message : "예산 저장을 확인하지 못했습니다. 저장된 값을 확인하세요." });
    } finally {
      setSaving("");
      current.again();
    }
  }

  return (
    <section aria-label="개인 지출 예산 및 추정 단가" className="space-y-3 rounded-xl border border-border bg-panel p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="flex min-w-0 items-center gap-2 text-[14px] font-semibold">
          <Coins size={15} className="shrink-0 text-accent" />
          <span className="break-all">개인 지출 예산 · {label}</span>
        </h2>
        <select aria-label="예산 적용 범위" className="h-8 max-w-full rounded border border-border bg-panel2 px-2 text-[12px]"
          value={target} onChange={(e) => select(e.target.value)}>
          <option value="global">전체 프로젝트</option>
          {projects.map((p) => <option key={p.id} value={p.id}>{p.name} · {p.directory}</option>)}
        </select>
      </div>
      <p className="break-all text-[12px] text-dim">
        {target === "global"
          ? (selected.length > 1 ? `사용량 필터는 ${selected.length}개입니다. 이 예산은 모든 프로젝트의 지출을 합산합니다.` : "모든 프로젝트의 지출을 합산합니다.")
          : `${project?.directory ?? target} · 이 프로젝트에만 적용합니다. 전체 예산도 함께 적용됩니다.`}
      </p>
      {otherDrafts.length > 0 && (
        <div className="flex flex-wrap items-center gap-1 text-[12px] text-dim">수정 중인 다른 예산
          {otherDrafts.map((id) => {
            const name = id === "global" ? "전체 프로젝트" : projects.find((p) => p.id === id)?.name;
            return name && <Button key={id} size="xs" onClick={() => select(id)}>{name} 이어서 편집</Button>;
          })}
        </div>
      )}
      {target !== "global" && (
        <>
          {!!all.error && <BudgetProblem label="전체 프로젝트" retry={all.again} />}
          {all.data?.autoPaused && (
            <div role="status" className="flex flex-wrap items-center justify-between gap-2 rounded border border-warning/40 bg-warning/10 p-2 text-[12px] text-warning">
              <span>전체 프로젝트 예산 한도로 자동 예약·재시도 일시 중지됨 · {new Date(all.data.at).toLocaleString()} 확인</span>
              <Button size="xs" onClick={() => select("global")}>전체 예산 확인</Button>
            </div>
          )}
        </>
      )}
      {!!current.error && <BudgetProblem label={label} retry={current.again} />}
      {!status && current.loading && <p role="status" className="text-[12px]">예산 확인 중…</p>}
      {status && (
        <>
          <div className="flex flex-wrap items-center gap-2 text-[12px]">
            <span className="text-faint">{current.error ? "이전 조회 결과" : "최근 확인"} · {new Date(status.at).toLocaleString()}</span>
            {status.state === "warning" && <Badge className="text-warning"><AlertTriangle size={11} className="mr-1" />경고 ({status.budget.warnPct}% 이상)</Badge>}
            {status.state === "exceeded" && <Badge className="text-danger"><ShieldAlert size={11} className="mr-1" />한도 도달 (100%)</Badge>}
            <Button size="xs" onClick={refreshTotals} disabled={current.loading}>금액 새로고침</Button>
            {!draft && <Button size="xs" onClick={() => updateDraft(budgetDraft(status.budget))}>예산 설정</Button>}
          </div>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <PeriodBar label="오늘 지출" period={status.daily} warnPct={status.budget.warnPct} />
            <PeriodBar label="이번 달 지출" period={status.monthly} warnPct={status.budget.warnPct} />
          </div>
          {status.autoPaused && (
            <p role="status" className="rounded-lg border border-warning/35 bg-warning/10 px-3 py-2 text-[12px] text-warning">
              {label} 한도 도달 · 자동 예약·재시도 일시 중지됨. 수동 프롬프트는 계속 보낼 수 있습니다.
            </p>
          )}
        </>
      )}
      {draft && (
        <form onSubmit={saveBudget} className="space-y-3 rounded-lg border border-border bg-panel2/60 p-3 text-[12px]">
          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
            {([["daily", "일일 한도 (USD, 0=무제한)"], ["monthly", "월간 한도 (USD, 0=무제한)"], ["warn", "경고 임계치 (%)"]] as const)
              .map(([field, title]) => (
                <label key={field} className="space-y-1 text-dim">
                  <span>{title}</span>
                  <Input type="number" required min={field === "warn" ? 10 : 0} max={field === "warn" ? 99 : 1_000_000}
                    step={field === "warn" ? 1 : "any"} value={draft[field]} disabled={saving === target}
                    onChange={(e) => updateDraft({ ...draft, [field]: e.target.value })} className="h-8 font-mono" />
                </label>
              ))}
          </div>
          <Switch checked={draft.pause} onChange={(pause) => updateDraft({ ...draft, pause })} disabled={saving === target}
            label="100% 도달 시 예약·검사 자동 재시도 일시 중지"
            description="수동 프롬프트는 계속 보낼 수 있습니다." />
          {draft.error && <p role="alert" className="text-warning">{draft.error}</p>}
          {conflict && status && (
            <div role="alert" className="space-y-1 text-warning">
              <p>다른 창에서 예산을 변경했습니다. 저장된 값은 일일 {formatCost(status.budget.dailyUsd)}, 월간 {formatCost(status.budget.monthlyUsd)}, 경고 {status.budget.warnPct}%, 자동 중지 {status.budget.pauseAutoOnCap ? "사용" : "해제"}입니다.</p>
              <div className="flex flex-wrap gap-2">
                <Button type="button" size="xs" onClick={() => updateDraft(budgetDraft(status.budget))}>저장된 예산 불러오기</Button>
                <Button type="button" size="xs" onClick={() => updateDraft({ ...draft, expectedUpdated: status.budget.updated ?? 0, error: undefined })}>내 예산 입력 유지</Button>
              </div>
            </div>
          )}
          <div className="flex flex-wrap justify-end gap-1.5">
            <Button type="button" size="xs" variant="ghost" disabled={saving === target} onClick={() => updateDraft()}>취소</Button>
            <Button type="submit" size="xs" variant="primary" className="max-w-full" disabled={pending || !status || conflict || current.loading || !!current.error}>
              <span className="truncate">{saving === target ? "저장 중…" : `${label} 예산 저장`}</span>
            </Button>
          </div>
        </form>
      )}
      <LocalPricing onChange={refreshTotals} />
    </section>
  );
}
