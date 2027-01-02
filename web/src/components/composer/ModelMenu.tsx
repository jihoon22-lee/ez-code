import { ChevronDown } from "lucide-react";
import { memo, useState } from "react";
import { api, ApiError } from "../../lib/api";
import { sessionBenchThinking } from "../../lib/bench";
import { choosesModel } from "../../lib/provider-protocols";
import type { Provider, Session } from "../../lib/types";
import { cn, modelLabel } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { chooseForSession } from "../../store/session-actions";
import { toast } from "../../store/toast-store";
import { ActionMenu, type MenuNode } from "../../ui/action-menu";
import { BenchDialog, useBench } from "../BenchSummary";
import { BARE_BUTTON } from "./bare-button";

/** How fast OMP asks its model to answer. */
const SPEEDS = { standard: "표준", fast: "Fast", ultrafast: "Ultrafast" } as const;
type Speed = keyof typeof SPEEDS;

/**
 * The model that answers, and what belongs to it: how hard it thinks, how
 * fast it is asked to answer, and its benchmarks. What is not the default
 * stands behind its name. It opens during a run as well, and says that the
 * choices have to wait. An agent without a choice of models can have one of
 * how hard it thinks.
 */
export const ModelMenu = memo(function ModelMenu({ session, provider, running, offline }: {
  session: Session;
  provider: Provider;
  /** The model stays as it is until the run ends. */
  running: boolean;
  offline: boolean;
}) {
  const features = useAppStore((s) => s.features);
  const chooses = choosesModel(provider);
  const model = session.model || provider.defaultModel || "";
  const efforts = (session.model && provider.variants?.[session.model]) || [];
  const effort = sessionBenchThinking(provider, model, session.variant);
  const bench = useBench(provider, model, effort, chooses && features.includes("provider-catalog-v1"));
  const [showsBench, setShowsBench] = useState(false);
  // OMP does not say which speed it has: until the user chooses one here, nobody knows.
  const [speed, setSpeed] = useState<Speed>();
  const [setting, setSetting] = useState(false);
  const takesSpeed = provider.protocol === "omp-acp" && features.includes("provider-multimodal-v101") && !session.readOnlyReview;
  const name = provider.name || provider.id;

  if (!chooses && efforts.length === 0) {
    return <span data-model className="min-w-0 truncate px-2 text-13 text-dim">{name}</span>;
  }
  const waits = running || offline;

  async function chooseSpeed(next: Speed) {
    setSetting(true);
    try {
      await api(`/api/sessions/${encodeURIComponent(session.key)}/speed`, { method: "POST", body: { tier: next } });
      setSpeed(next);
      toast(`속도를 ${SPEEDS[next]}(으)로 바꿨습니다`, "success");
    } catch (err) {
      toast("속도를 바꾸지 못했습니다", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setSetting(false);
    }
  }

  const what = chooses ? "모델과 설정" : "설정";
  const items = (): MenuNode[] => {
    const nodes: MenuNode[] = [];
    if (efforts.length > 0) {
      nodes.push({
        id: "effort",
        label: `추론: ${effort || "기본"}`,
        disabled: waits,
        items: ["", ...efforts].map((id) => ({
          label: id || "기본",
          current: id === effort,
          onSelect: () => void chooseForSession(session, "model", model, id),
        })),
      });
    }
    if (takesSpeed) {
      nodes.push({
        id: "speed",
        label: speed ? `속도: ${SPEEDS[speed]}` : "속도",
        disabled: waits || setting,
        items: (Object.keys(SPEEDS) as Speed[]).map((id) => ({ label: SPEEDS[id], current: id === speed, onSelect: () => void chooseSpeed(id) })),
      });
    }
    if (bench) {
      nodes.push({
        id: "bench",
        label: `벤치마크: ${bench.summary}`,
        onSelect: () => {
          bench.freshen();
          setShowsBench(true);
        },
      });
    }
    if (!chooses) return nodes;
    return [...nodes, "separator", ...provider.models.map((id) => ({
      label: id,
      detail: id === provider.defaultModel ? "기본 모델" : undefined,
      current: id === model,
      disabled: waits,
      // Chosen again it would lose how hard it thinks.
      onSelect: () => { if (id !== session.model) void chooseForSession(session, "model", id); },
    }))];
  };

  const extras = [efforts.length > 0 && effort, speed && speed !== "standard" && SPEEDS[speed]].filter((x): x is string => Boolean(x));
  const label = modelLabel(model) || "모델";
  return (
    <>
      <ActionMenu
        align="start"
        // In any case: a heading that came or went with a run would move the models under the pointer.
        header={offline ? `${what}은 Provider를 켜야 바꿀 수 있습니다` : running ? `${what}은 실행이 끝나면 바꿀 수 있습니다` : `${name}의 ${what}`}
        items={items}
        trigger={
          <button
            type="button"
            data-model={model}
            disabled={offline && !bench}
            title={[name, chooses && model, ...extras].filter(Boolean).join(" · ")}
            aria-label={`${chooses ? "모델" : "추론"}: ${[name, chooses && label, ...extras].filter(Boolean).join(" · ")}`}
            className={cn(BARE_BUTTON, "min-w-0 gap-1 px-2")}
          >
            {/* Where not all of it fits, the model is what the user looks for. */}
            {chooses && <span className="hidden min-w-0 shrink-9 truncate @lg/pane:inline">{name}</span>}
            {chooses && <span aria-hidden className="hidden shrink-0 text-faint @lg/pane:inline">·</span>}
            <span className="min-w-0 truncate">{chooses ? label : name}</span>
            {extras.map((extra) => <span key={extra} className="shrink-0">· {extra}</span>)}
            <ChevronDown size={13} className="shrink-0 text-faint" />
          </button>
        }
      />
      {bench && <BenchDialog bench={bench} provider={provider} model={model} thinking={effort} open={showsBench} onOpenChange={setShowsBench} />}
    </>
  );
});
