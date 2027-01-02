import { useEffect, useState } from "react";
import { ChevronRight, Trash2 } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { useRead } from "../../lib/use-read";
import { cn } from "../../lib/utils";
import { streamBus, useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { Badge, Button, Input } from "../../ui/primitives";

interface ModelPrice {
  model: string;
  inputPerM: number;
  outputPerM: number;
  cacheReadPerM: number;
  cacheWritePerM: number;
  updated: number;
  builtin?: boolean;
  unspecified?: string[];
}

const RATES = [
  ["inputPerM", "입력"], ["outputPerM", "출력"], ["cacheReadPerM", "캐시 읽기"], ["cacheWritePerM", "캐시 쓰기"],
] as const;
type Rate = (typeof RATES)[number][0];
type Draft = Record<Rate, string> & { model: string; expectedUpdated: number };
const empty: Draft = { model: "", inputPerM: "", outputPerM: "", cacheReadPerM: "", cacheWritePerM: "", expectedUpdated: 0 };

function rate(price: ModelPrice, key: Rate) {
  return price.unspecified?.includes(key) ? "" : String(price[key]);
}

function edit(price: ModelPrice): Draft {
  const draft = { ...empty, model: price.model, expectedUpdated: price.updated };
  for (const [field] of RATES) draft[field] = rate(price, field);
  return draft;
}

export function LocalPricing({ onChange }: { onChange: () => void }) {
  const owner = useAppStore((s) => s.generation);
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState(empty);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const prices = useRead(owner || "current", 0, async (signal) => {
    const result = await api<{ items: ModelPrice[] }>("/api/usage/pricing", { signal });
    if (!Array.isArray(result?.items)) throw new Error("단가표 응답을 확인할 수 없습니다.");
    return { items: result.items, at: Date.now() };
  });
  const { again } = prices;
  useEffect(() => {
    const off = streamBus.onBudgetChange((key) => { if (!key) again(); });
    const sync = streamBus.onResync(again);
    return () => { off(); sync(); };
  }, [again]);
  const items = prices.data?.items ?? [];
  const model = draft.model.trim();
  const selected = items.find((item) => item.model === model && !item.builtin);
  const conflict = !!prices.data && draft.expectedUpdated !== (selected?.updated ?? 0);
  const hasPrice = RATES.some(([field]) => draft[field].trim() !== "");
  const blocked = busy || !prices.data || Boolean(prices.error) || prices.loading;

  async function change(remove?: ModelPrice) {
    if (blocked || (!remove && (!model || conflict || !hasPrice))) return;
    setBusy(true);
    setFailure("");
    try {
      if (remove) {
        const query = new URLSearchParams({ model: remove.model, expectedUpdated: String(remove.updated) });
        await api("/api/usage/pricing?" + query, { method: "DELETE" });
        toast(`${remove.model} 사용자 단가를 삭제했습니다`, "info");
      } else {
        const rates: Partial<Record<Rate, number>> = {};
        for (const [field] of RATES) {
          if (draft[field].trim() !== "") rates[field] = Number(draft[field]);
        }
        await api("/api/usage/pricing", { method: "PUT", body: { model, ...rates, expectedUpdated: draft.expectedUpdated } });
        setDraft(empty);
        toast(`${model} 단가를 저장했습니다`, "success");
      }
      again();
      onChange();
    } catch (err) {
      setFailure(err instanceof ApiError ? err.message : "단가 변경을 확인하지 못했습니다. 최신 값을 다시 불러오세요.");
      again();
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="space-y-3 border-t border-border pt-3 text-12">
      <div className="flex flex-wrap items-center gap-2">
        <Button size="24" variant="ghost" className="-ml-2" aria-expanded={open} onClick={() => setOpen(!open)}>
          <ChevronRight size={13} aria-hidden className={cn("transition-transform motion-reduce:transition-none", open && "rotate-90")} />
          로컬 단가표 ({items.length})
        </Button>
        {prices.data && <span className="text-faint">전체 프로젝트 · {new Date(prices.data.at).toLocaleString()} 확인</span>}
      </div>
      {!!prices.error && (
        <div role="alert" className="flex flex-wrap items-center gap-2 text-warning">
          단가표를 불러오지 못했습니다. {prices.data && "마지막으로 확인한 단가입니다."}
          <Button size="24" onClick={again}>단가표 다시 확인</Button>
        </div>
      )}
      {open && (
        <div className="space-y-3">
          <p className="text-dim">100만 토큰당 USD입니다. 양수로 보고된 비용이 없는 경우 적용합니다. 빈칸은 계산에서 제외하며 무료 항목은 0을 입력하세요.</p>
          <form onSubmit={(e) => { e.preventDefault(); void change(); }} className="grid grid-cols-2 items-end gap-2 sm:grid-cols-4">
            <label className="col-span-2 space-y-1 text-dim sm:col-span-4">
              <span>모델명 또는 접두사</span>
              <Input required disabled={busy} value={draft.model} onChange={(e) => {
                setDraft({ ...draft, model: e.target.value, expectedUpdated: 0 });
                setFailure("");
              }} placeholder="예: claude-sonnet-4" className="font-mono" />
            </label>
            {RATES.map(([key, label]) => (
              <label key={key} className="min-w-0 space-y-1 text-dim">
                <span>{label} 단가</span>
                <Input type="number" step="any" min="0" max="10000" placeholder="미지정" disabled={busy} value={draft[key]}
                  onChange={(e) => setDraft({ ...draft, [key]: e.target.value })} className="font-mono" />
              </label>
            ))}
            {conflict && (
              <div role="alert" className="col-span-full space-y-1 text-warning">
                <p>{draft.expectedUpdated ? "다른 창에서 이 단가를 변경하거나 삭제했습니다." : "이미 등록한 사용자 단가입니다."}</p>
                {selected && <p>{RATES.map(([key, label]) => `${label} ${rate(selected, key) || "미지정"}`).join(" · ")}</p>}
                <div className="flex flex-wrap gap-2 touch:gap-y-[12px]">
                  {selected && <Button type="button" size="24" onClick={() => { setDraft(edit(selected)); setFailure(""); }}>저장된 단가 불러오기</Button>}
                  <Button type="button" size="24" onClick={() => { setDraft({ ...draft, expectedUpdated: selected?.updated ?? 0 }); setFailure(""); }}>
                    내 입력 유지
                  </Button>
                </div>
              </div>
            )}
            {failure && <p role="alert" className="col-span-full text-warning">{failure}</p>}
            <div className="col-span-full flex flex-wrap items-center justify-end gap-2 touch:gap-y-[12px]">
              {model && !hasPrice && <span className="text-dim">단가를 하나 이상 입력하세요.</span>}
              <Button type="button" size="24" disabled={busy} onClick={() => { setDraft(empty); setFailure(""); }}>입력 지우기</Button>
              <Button type="submit" size="24" variant="primary" disabled={blocked || !model || !hasPrice || conflict}>
                {draft.expectedUpdated ? "단가 수정" : "단가 추가"}
              </Button>
            </div>
          </form>
          <ul className="max-h-60 divide-y divide-border overflow-y-auto">
            {items.map((item) => (
              <li key={item.model} className="space-y-1 py-2">
                <div className="flex items-center gap-2">
                  <span className="min-w-0 flex-1 truncate font-mono" title={item.model}>{item.model}</span>
                  <Badge>{item.builtin ? "기본" : "사용자"}</Badge>
                  {!item.builtin && (
                    <Button size="24" aria-label={`${item.model} 단가 삭제`} disabled={blocked} onClick={() => void change(item)}>
                      <Trash2 size={12} /> 삭제
                    </Button>
                  )}
                </div>
                <div className="grid grid-cols-2 gap-1 tabular-nums text-dim sm:grid-cols-4">
                  {RATES.map(([key, label]) => <span key={key} className="break-words">{label} {rate(item, key) || "미지정"}</span>)}
                </div>
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}
