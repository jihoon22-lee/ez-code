import { useEffect } from "react";
import { api } from "../lib/api";
import { useRead } from "../lib/use-read";
import { streamBus, useAppStore } from "./app-store";

export interface BudgetPeriodStatus {
  estimate?: { input: number; output: number; cacheRead: number; cacheWrite: number; partial?: boolean };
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
    updated?: number;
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

// Pricing changes affect the amounts in every scope. A budget change
// affects only its own scope. Never replace one scope with another's data.
export function useBudget(scope: string) {
  const owner = useAppStore((s) => s.generation);
  const query = useRead(scope ? JSON.stringify([owner, scope]) : "", 0, async (signal) => {
    const status = await api<BudgetStatus>("/api/usage/budget/status?scope=" + encodeURIComponent(scope), { signal });
    if (status?.scope !== scope || status.budget?.scope !== scope || !status.daily || !status.monthly) {
      throw new Error("요청한 예산의 적용 범위를 확인하지 못했습니다.");
    }
    return { ...status, at: Date.now() };
  });
  const { again } = query;
  useEffect(() => {
    if (!scope) return;
    const off = streamBus.onBudgetChange((key) => {
      if (!key || key === scope) again();
    });
    const sync = streamBus.onResync(again);
    return () => { off(); sync(); };
  }, [again, scope]);
  return query;
}
