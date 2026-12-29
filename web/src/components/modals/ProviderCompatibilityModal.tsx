import { AlertTriangle, CheckCircle2, Clock, RefreshCw, ShieldCheck, ShieldOff } from "lucide-react";
import { useEffect, useState } from "react";
import { api, ApiError } from "../../lib/api";
import {
  anchorRoleLabel,
  compareSemver,
  compatCategoryLabel,
  compatSourceLabel,
  compatStateLabel,
  distributionNotice,
  formatFeatureSummary,
  formatSupportRange,
  noticeToneClass,
  securityTrustSummary,
  type CompatibilityManifest,
  type CompatibilityProviderSpec,
} from "../../lib/provider-distribution";
import { protocolOf } from "../../lib/provider-protocols";
import type { Provider, ProviderCompatibility, ProviderFeatureStatus } from "../../lib/types";
import { cn } from "../../lib/utils";
import { Modal } from "../../ui/dialog";
import { ProviderPathChecks } from "../ProjectBoundary";
import { Badge, Button } from "../../ui/primitives";

export type CompatibilitySubject = Pick<Provider, "id" | "name" | "protocol" | "version" | "lifecycle"> & {
  distribution?: Provider["distribution"];
  compatibility?: ProviderCompatibility;
  trustSecurityBoundaries?: boolean;
};

export interface ProviderCompatibilityModalProps {
  open: boolean;
  provider: CompatibilitySubject | null;
  onClose: () => void;
  onEdit?: () => void;
}

type ModalTab = "features" | "timeline";

let cachedManifest: CompatibilityManifest | null = null;

/** Resets the module-level manifest cache (used by tests). */
export function resetCompatibilityManifestCache() {
  cachedManifest = null;
}

function featureStateClass(state: string): string {
  switch (state) {
    case "enabled":
      return "text-success bg-success/12 border-success/35";
    case "opt_in_required":
      return "text-warning bg-warning/12 border-warning/35";
    case "probe_failed":
      return "text-danger bg-danger/12 border-danger/35";
    default:
      return "text-dim bg-panel2 border-border";
  }
}

function versionRelation(currentVersion: string | undefined, changeVersion: string): "current" | "included" | "upgrade" | null {
  const cmp = compareSemver(currentVersion, changeVersion);
  if (cmp === null) return null;
  if (cmp === 0) return "current";
  return cmp > 0 ? "included" : "upgrade";
}

function FeatureRow({ feature }: { feature: ProviderFeatureStatus }) {
  return (
    <li className="rounded-lg border border-border bg-panel2/40 p-3 space-y-1.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-1.5 min-w-0">
          <span className="text-[13px] font-medium text-text break-words">{feature.label}</span>
          <Badge className="text-[12px]">{compatCategoryLabel(feature.category)}</Badge>
          {feature.sinceVersion && (
            <Badge className="text-[12px] font-mono">{feature.sinceVersion}+</Badge>
          )}
          {feature.required && (
            <Badge className="text-[12px] text-accent border-accent/30 bg-accent/8">필수</Badge>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-1.5 shrink-0">
          <Badge className="text-[12px]">{compatSourceLabel(feature.source)}</Badge>
          <Badge className={cn("text-[12px]", featureStateClass(feature.state))}>
            {compatStateLabel(feature.state)}
          </Badge>
        </div>
      </div>
      {feature.reason && (
        <p className="text-[12px] text-dim leading-relaxed break-words">{feature.reason}</p>
      )}
      {feature.missing && feature.missing.length > 0 && (
        <div className="pt-0.5 space-y-1">
          <div className="text-[12px] text-faint">누락된 계약 항목 ({feature.missing.length}개)</div>
          <div className="flex flex-wrap gap-1">
            {feature.missing.map((item) => (
              <code
                key={item}
                className="rounded border border-border bg-code-bg px-1.5 py-0.5 font-mono text-[12px] text-warning break-all"
              >
                {item}
              </code>
            ))}
          </div>
        </div>
      )}
    </li>
  );
}

function TimelinePanel({
  spec,
  currentVersion,
  loading,
  error,
  onRetry,
}: {
  spec: CompatibilityProviderSpec | null;
  currentVersion?: string;
  loading: boolean;
  error: string;
  onRetry: () => void;
}) {
  if (loading) {
    return (
      <div className="py-10 text-center text-[12.5px] text-faint" role="status">
        버전별 변경 이력을 불러오는 중…
      </div>
    );
  }
  if (error) {
    return (
      <div className="rounded-lg border border-warning/35 bg-warning/10 p-3 space-y-2" role="alert">
        <div className="flex items-start gap-2 text-[12.5px] text-warning">
          <AlertTriangle size={15} className="shrink-0 mt-0.5" />
          <span className="break-words">{error}</span>
        </div>
        <Button size="xs" variant="secondary" onClick={onRetry}>
          <RefreshCw size={12} /> 다시 시도
        </Button>
      </div>
    );
  }
  if (!spec) {
    return (
      <p className="py-8 text-center text-[12.5px] text-faint">
        이 Provider 프로토콜의 버전 타임라인 정보가 없습니다.
      </p>
    );
  }

  const rangeText = formatSupportRange(spec.range);
  const items = [...(spec.timeline ?? [])].reverse();
  const featureLabels = new Map((spec.features ?? []).map((f) => [f.id, f.label]));
  const formatAdded = (item: string) => featureLabels.get(item) ?? item;

  return (
    <div className="space-y-3.5">
      <div className="rounded-lg border border-border bg-panel2/40 p-3 space-y-2">
        <div className="flex flex-wrap items-center justify-between gap-2 text-[12px]">
          <span className="text-faint">연속 지원 범위</span>
          <span className="font-mono text-text">
            {rangeText || "동적 광고 기반"}
            {spec.range?.latestVerified ? ` (최신 검증 ${spec.range.latestVerified})` : ""}
          </span>
        </div>
        {spec.anchors.length > 0 && (
          <div className="space-y-1">
            <div className="text-[12px] text-faint">CI 검증 기준 버전</div>
            <div className="flex flex-wrap gap-1.5">
              {spec.anchors.map((a) => (
                <Badge
                  key={a.version}
                  className={cn(
                    "font-mono text-[12px]",
                    compareSemver(currentVersion, a.version) === 0
                      ? "text-success border-success/40 bg-success/12"
                      : undefined,
                  )}
                  title={a.note}
                >
                  {a.version} · {anchorRoleLabel(a.role)}
                </Badge>
              ))}
            </div>
          </div>
        )}
        {spec.securityBoundaryPolicy && (
          <p className="text-[12px] text-dim leading-relaxed break-words">
            {spec.securityBoundaryPolicy}
          </p>
        )}
      </div>

      {items.length === 0 ? (
        <p className="py-6 text-center text-[12.5px] text-faint">기록된 버전 분기가 없습니다.</p>
      ) : (
        <ol className="space-y-2.5">
          {items.map((entry) => {
            const rel = versionRelation(currentVersion, entry.version);
            return (
              <li
                key={entry.version}
                className={cn(
                  "rounded-lg border p-3 space-y-2",
                  rel === "current"
                    ? "border-success/45 bg-success/6"
                    : rel === "upgrade"
                      ? "border-accent/35 bg-accent/5"
                      : "border-border bg-panel2/30",
                )}
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-1.5 min-w-0">
                    <Badge className="font-mono text-[12px] font-semibold">{entry.version}</Badge>
                    <span className="text-[13px] font-medium text-text break-words">{entry.summary}</span>
                  </div>
                  {rel === "current" && (
                    <Badge className="text-[12px] text-success border-success/35 bg-success/12">현재 버전</Badge>
                  )}
                  {rel === "included" && (
                    <Badge className="text-[12px] text-dim">현재 버전에 포함</Badge>
                  )}
                  {rel === "upgrade" && (
                    <Badge className="text-[12px] text-accent border-accent/35 bg-accent/10">업그레이드 시 추가</Badge>
                  )}
                </div>

                {entry.added && entry.added.length > 0 && (
                  <div className="space-y-1">
                    <div className="text-[12px] font-medium text-success">추가됨</div>
                    <ul className="list-disc pl-4 space-y-0.5 text-[12px] text-text break-words">
                      {entry.added.map((line, i) => <li key={i}>{formatAdded(line)}</li>)}
                    </ul>
                  </div>
                )}
                {entry.changed && entry.changed.length > 0 && (
                  <div className="space-y-1">
                    <div className="text-[12px] font-medium text-accent">변경됨</div>
                    <ul className="list-disc pl-4 space-y-0.5 text-[12px] text-dim break-words">
                      {entry.changed.map((line, i) => <li key={i}>{line}</li>)}
                    </ul>
                  </div>
                )}
                {entry.limits && entry.limits.length > 0 && (
                  <div className="space-y-1">
                    <div className="text-[12px] font-medium text-warning">제한 · 유의</div>
                    <ul className="list-disc pl-4 space-y-0.5 text-[12px] text-dim break-words">
                      {entry.limits.map((line, i) => <li key={i}>{line}</li>)}
                    </ul>
                  </div>
                )}
              </li>
            );
          })}
        </ol>
      )}
    </div>
  );
}

export function ProviderCompatibilityModal({
  open,
  provider,
  onClose,
  onEdit,
}: ProviderCompatibilityModalProps) {
  const [tab, setTab] = useState<ModalTab>("features");
  const [manifest, setManifest] = useState<CompatibilityManifest | null>(() => cachedManifest);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [reloadTick, setReloadTick] = useState(0);

  useEffect(() => {
    if (!open || tab !== "timeline" || manifest) return;
    const ctrl = new AbortController();
    setLoading(true);
    setError("");
    api<CompatibilityManifest>("/api/compatibility", { signal: ctrl.signal })
      .then((res) => {
        if (ctrl.signal.aborted) return;
        cachedManifest = res;
        setManifest(res);
      })
      .catch((err) => {
        if (ctrl.signal.aborted) return;
        setError(err instanceof ApiError ? err.message : "호환성 기준표(/api/compatibility)를 불러오지 못했습니다.");
      })
      .finally(() => {
        if (!ctrl.signal.aborted) setLoading(false);
      });
    return () => ctrl.abort();
  }, [open, tab, manifest, reloadTick]);

  const compat = provider?.compatibility;
  const notice = provider ? distributionNotice(provider) : null;
  const proto = provider ? protocolOf(provider.protocol) : null;
  const rangeText = formatSupportRange(compat);
  const summaryText = formatFeatureSummary(compat);
  const trust = compat ? securityTrustSummary(compat) : null;
  const showSecurityTrust = Boolean(
    provider?.protocol === "v2" && compat && (compat.securityTrustMode || compat.trustRevoked || !compat.officialHash),
  );
  const spec = manifest?.providers.find((item) => item.protocol === provider?.protocol) ?? null;

  return (
    <Modal
      open={open && Boolean(provider)}
      onOpenChange={(next) => {
        if (!next) {
          setTab("features");
          onClose();
        }
      }}
      title={`${provider?.name ?? ""} 호환성 상세`}
      description={provider ? `${proto?.label ?? provider.protocol} · 버전 ${provider.version || "미확인"}` : undefined}
      className="max-w-2xl"
    >
      {provider && (
        <div className="space-y-4">
          <div className="rounded-lg border border-border bg-panel2/40 p-3 space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-2 min-w-0">
                {notice && (
                  <Badge className={noticeToneClass(notice.tone)}>{notice.label}</Badge>
                )}
                {summaryText && (
                  <span className="text-[12.5px] font-medium tabular-nums text-text">{summaryText}</span>
                )}
              </div>
              {rangeText && (
                <span className="text-[12px] font-mono text-dim">
                  지원 범위 {rangeText}
                </span>
              )}
            </div>
            {notice?.detail && (
              <p className="text-[12px] text-dim leading-relaxed break-words">{notice.detail}</p>
            )}
            {compat?.latestVerified && (
              <div className="text-[12px] text-faint">
                최신 검증 기준 버전: <span className="font-mono text-dim">{compat.latestVerified}</span>
              </div>
            )}
          </div>

          {compat?.trustRevoked && compat.trustRevokedReason && (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-lg border border-warning/40 bg-warning/10 px-3 py-2.5 text-[12px] text-warning"
            >
              <AlertTriangle size={15} className="shrink-0 mt-0.5" />
              <span className="break-words">{compat.trustRevokedReason}</span>
            </div>
          )}

          {compat?.schemaProblem && (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-lg border border-danger/35 bg-danger/10 px-3 py-2.5 text-[12px] text-danger"
            >
              <AlertTriangle size={15} className="shrink-0 mt-0.5" />
              <span className="break-words">{compat.schemaProblem}</span>
            </div>
          )}

          {showSecurityTrust && trust && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-panel2/30 px-3 py-2.5">
              <div className="flex items-start gap-2 min-w-0 flex-1">
                {compat?.securityTrusted ? (
                  <ShieldCheck size={15} className="text-success shrink-0 mt-0.5" />
                ) : (
                  <ShieldOff size={15} className="text-warning shrink-0 mt-0.5" />
                )}
                <div className="min-w-0">
                  <div className="text-[12px] font-medium text-text">배포 파일 검증과 보안 경계 신뢰</div>
                  <p className="text-[12px] text-dim leading-relaxed break-words">{trust.text}</p>
                  {provider?.lifecycle === "running" && <ProviderPathChecks provider={provider.id} />}
                </div>
              </div>
              {onEdit && compat?.securityTrustMode !== "official_hash" && (
                <Button
                  size="xs"
                  variant="secondary"
                  onClick={() => {
                    onClose();
                    onEdit();
                  }}
                >
                  설정에서 변경
                </Button>
              )}
            </div>
          )}

          <div
            role="tablist"
            aria-label="호환성 보기 전환"
            className="flex items-center gap-1 rounded-lg border border-border bg-panel2/50 p-1"
          >
            <button
              type="button"
              role="tab"
              aria-selected={tab === "features"}
              onClick={() => setTab("features")}
              className={cn(
                "flex-1 inline-flex items-center justify-center gap-1.5 rounded-md px-3 py-1.5 text-[12.5px] font-medium transition cursor-pointer",
                tab === "features"
                  ? "bg-panel text-text shadow-sm border border-border"
                  : "text-dim hover:text-text border border-transparent",
              )}
            >
              <CheckCircle2 size={13} /> 현재 기능 상태
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={tab === "timeline"}
              onClick={() => setTab("timeline")}
              className={cn(
                "flex-1 inline-flex items-center justify-center gap-1.5 rounded-md px-3 py-1.5 text-[12.5px] font-medium transition cursor-pointer",
                tab === "timeline"
                  ? "bg-panel text-text shadow-sm border border-border"
                  : "text-dim hover:text-text border border-transparent",
              )}
            >
              <Clock size={13} /> 버전별 변경 이력
            </button>
          </div>

          <div role="tabpanel">
            {tab === "features" ? (
              compat && compat.features.length > 0 ? (
                <ul className="space-y-2">
                  {compat.features.map((f) => (
                    <FeatureRow key={f.id} feature={f} />
                  ))}
                </ul>
              ) : (
                <p className="py-8 text-center text-[12.5px] text-faint">
                  이 Provider에서 보고된 기능별 호환성 정보가 없습니다.
                </p>
              )
            ) : (
              <TimelinePanel
                spec={spec}
                currentVersion={compat?.parsedVersion || provider.version}
                loading={loading}
                error={error}
                onRetry={() => setReloadTick((n) => n + 1)}
              />
            )}
          </div>
        </div>
      )}
    </Modal>
  );
}

export default ProviderCompatibilityModal;
