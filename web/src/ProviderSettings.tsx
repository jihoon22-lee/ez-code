import { useRef, useState } from "react";
import { Cpu } from "lucide-react";
import { providerOnline, type Provider } from "./state";
import { Dialog, DialogContent } from "./ui/dialog";

type Action = "start" | "restart" | "stop";
type ProviderRequest = {
  id: string;
  name: string;
  epoch: string;
  action: Action;
};
type Impact = {
  confirmation: string;
  affected: { key: string; project: string; title: string; reason: string }[];
  message: string;
};

const actions = {
  start: { label: "시작", progress: "시작 중…" },
  restart: { label: "재시작", progress: "재시작 중…" },
  stop: { label: "종료", progress: "종료 중…" },
} as const;

const lifecycleLabels: Record<Provider["lifecycle"], string> = {
  starting: actions.start.progress,
  running: "실행 중",
  stopping: actions.stop.progress,
  stopped: "정지",
  failed: "실패",
  restarting: actions.restart.progress,
};

const allowed: Record<Provider["lifecycle"], readonly Action[]> = {
  starting: [],
  running: ["restart", "stop"],
  stopping: [],
  stopped: ["start"],
  failed: ["start", "stop"],
  restarting: [],
};

const observationFormat = new Intl.DateTimeFormat("ko-KR", {
  dateStyle: "medium",
  timeStyle: "medium",
});

export function LastObserved({ at }: { at?: number }) {
  const time = new Date(at ?? 0);
  return (
    <span className="provider-last-seen">
      마지막 관측{" "}
      {at && Number.isFinite(time.getTime()) ? (
        <time dateTime={time.toISOString()}>
          {observationFormat.format(time)}
        </time>
      ) : (
        "기록 없음"
      )}
    </span>
  );
}

async function changeProvider(
  { id, action, epoch }: ProviderRequest,
  confirmation?: string,
) {
  const response = await fetch(
    `/api/providers/${encodeURIComponent(id)}/${action}`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ epoch, confirmation }),
    },
  ).catch(() => {
    throw new Error("Daemon에 연결할 수 없습니다. 연결 상태를 확인하세요.");
  });
  if (response.ok) return;
  if (
    response.status === 409 &&
    response.headers.get("content-type")?.includes("application/json")
  ) {
    const impact = (await response.json().catch(() => null)) as Impact | null;
    if (impact?.confirmation && Array.isArray(impact.affected)) return impact;
  }
  const reason = response.headers.get("content-type")?.includes("text/plain")
    ? (await response.text()).trim()
    : "";
  throw new Error(reason || "Provider 요청에 실패했습니다.");
}

export function ProviderSettings({
  providers,
  visible,
}: {
  providers: Provider[];
  visible: boolean;
}) {
  const inFlight = useRef(new Set<string>());
  const [pending, setPending] = useState<Partial<Record<string, Action>>>({});
  const [errors, setErrors] = useState<
    Partial<Record<string, { epoch: string; message: string }>>
  >({});
  const [confirmations, setConfirmations] = useState<
    { request: ProviderRequest; impact: Impact }[]
  >([]);
  const confirm = confirmations[0];
  const dismiss = (id: string) =>
    setConfirmations((waiting) =>
      waiting.filter((entry) => entry.request.id !== id),
    );

  async function run(request: ProviderRequest, confirmation?: string) {
    const { id, action, epoch } = request;
    if (inFlight.current.has(id)) return;
    inFlight.current.add(id);
    dismiss(id);
    setPending((ops) => ({ ...ops, [id]: action }));
    setErrors((previous) => ({ ...previous, [id]: undefined }));
    try {
      const impact = await changeProvider(request, confirmation);
      if (impact)
        setConfirmations((waiting) => [...waiting, { request, impact }]);
    } catch (error) {
      setErrors((previous) => ({
        ...previous,
        [id]: {
          epoch,
          message:
            error instanceof Error
              ? error.message
              : "Provider 요청에 실패했습니다.",
        },
      }));
    } finally {
      inFlight.current.delete(id);
      setPending((ops) => ({ ...ops, [id]: undefined }));
    }
  }

  const confirmLabel =
    confirm && actions[confirm.request.action].label + " 확인";
  return (
    <section className="overview provider-settings" hidden={!visible}>
      <div className="overview-title">
        <h1>Provider</h1>
      </div>
      {providers.length === 0 && (
        <p className="hint">등록된 Provider가 없습니다.</p>
      )}
      <div className="provider-settings-grid">
        {providers.map((p) => {
          const action = pending[p.id];
          const status = action
            ? actions[action].progress
            : lifecycleLabels[p.lifecycle];
          const error = errors[p.id];
          const message = error?.epoch === p.epoch ? error.message : p.error;
          return (
            <section
              className="provider-settings-card"
              key={p.id}
              data-provider={p.id}
              aria-labelledby={`provider-heading-${p.id}`}
            >
              <div className="line">
                <h2 id={`provider-heading-${p.id}`}>
                  <Cpu size={17} />
                  {p.name}
                </h2>
                <span
                  className="pill"
                  data-testid="provider-status"
                  role="status"
                >
                  {status}
                </span>
              </div>
              <code>{p.version || p.id}</code>
              <LastObserved at={p.lastSeen} />
              {!action && p.lifecycle === "running" && !p.health.api && (
                <p className="provider-degraded">API 연결 확인 중</p>
              )}
              {p.lifecycle === "running" && p.health.api && (
                <p>API 연결됨 · {p.health.stream ? "이벤트 연결됨" : "이벤트 재연결 중"}</p>
              )}
              <details className="provider-model-setup">
                <summary>모델 및 연결 설정</summary>
                {p.demoProfile === true && <p>로컬 데모 프로필 · 데모 모델은 정해진 응답을 반환합니다.</p>}
                {p.demoProfile === false && <p>사용자 지정 프로필{p.nativeConfigFile && <> · <code>{p.nativeConfigFile}</code></>}</p>}
                {providerOnline(p) ? (
                  p.models?.length
                    ? <p>사용 가능한 모델 · {p.models.join(", ")}</p>
                    : <p>사용 가능한 모델이 없습니다. 전용 프로필의 구성과 인증을 확인하세요.</p>
                ) : (
                  <>
                    <p>API 연결 후 사용 가능한 모델을 확인할 수 있습니다.</p>
                    {!!p.models?.length && <p>마지막으로 확인한 모델 · {p.models.join(", ")}</p>}
                  </>
                )}
                {p.configDirectory && <p>전용 설정 폴더 <code>{p.configDirectory}</code></p>}
                <p>전용 설정 폴더에 이 OpenCode 버전의 모델 설정 파일을 저장하세요.
                  {" "}<code>{p.configRegistry || "providers.json"}</code>에서 ID가 <code>{p.id}</code>인 항목의
                  {" "}<code>nativeConfig</code>에 파일명을 지정하고 이 Provider를 다시 시작하세요.</p>
              </details>
              {message && <p role="alert">{message}</p>}
              <div className="provider-actions">
                {(Object.keys(actions) as Action[]).map((operation) => (
                  <button
                    key={operation}
                    type="button"
                    disabled={
                      !!action ||
                      confirmations.some(
                        ({ request }) => request.id === p.id,
                      ) ||
                      !allowed[p.lifecycle]?.includes(operation)
                    }
                    onClick={() =>
                      void run({
                        id: p.id,
                        name: p.name,
                        epoch: p.epoch,
                        action: operation,
                      })
                    }
                  >
                    {actions[operation].label}
                  </button>
                ))}
              </div>
            </section>
          );
        })}
      </div>
      {visible && confirm && (
        <Dialog
          key={confirm.request.id}
          open
          onOpenChange={(open) => {
            if (!open) dismiss(confirm.request.id);
          }}
        >
          <DialogContent
            title={`${confirm.request.name} ${confirmLabel}`}
            className="modal provider-confirm"
          >
            <p>{confirm.impact.message || "영향을 받는 작업을 확인하세요."}</p>
            <ul aria-label="영향을 받는 프로젝트와 세션">
              {confirm.impact.affected.map((session) => (
                <li key={session.key}>
                  <strong>{session.title || session.key}</strong>
                  <span>
                    {session.project && `${session.project} · `}
                    {session.reason}
                  </span>
                </li>
              ))}
            </ul>
            <div className="dialog-actions">
              <button type="button" onClick={() => dismiss(confirm.request.id)}>
                취소
              </button>
              <button
                type="button"
                className="primary"
                onClick={() =>
                  void run(confirm.request, confirm.impact.confirmation)
                }
              >
                {confirmLabel}
              </button>
            </div>
          </DialogContent>
        </Dialog>
      )}
    </section>
  );
}
