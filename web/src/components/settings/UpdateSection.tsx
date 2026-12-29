import { useState } from "react";
import { ArrowUpCircle, CheckCircle2, Copy, ExternalLink, PauseCircle, RefreshCw } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { copyText } from "../../lib/clipboard";
import { useRead } from "../../lib/use-read";
import { useAppStore } from "../../store/app-store";
import { UPDATE_MODE_TEXT, useUpdateMode, type UpdateMode } from "../../store/update-mode";
import { toast } from "../../store/toast-store";
import { Badge, Button, Switch } from "../../ui/primitives";

interface StagedRelease {
  version: string;
  current: boolean;
  hasBinary: boolean;
  hasWeb: boolean;
  modTime: number;
}

interface RemoteRelease {
  version: string;
  url?: string;
  publishedAt?: string;
  available: boolean;
  error?: string;
}

interface UpdateStatus {
  currentVersion: string;
  productVersion: string;
  mode?: UpdateMode;
  draining: boolean;
  readinessChecked?: boolean;
  ready: boolean;
  blockers: string[];
  detachedTerminals: number;
  detachedSupported: boolean;
  stagedReleases: StagedRelease[];
  remote?: RemoteRelease;
}

function notice(error: unknown) {
  if (error instanceof ApiError && (error.status === 404 || error.status === 405)) {
    return "이 Daemon은 업데이트 확인 기능을 지원하지 않습니다.";
  }
  return error instanceof Error && error.message ? error.message : "연결을 확인하고 다시 시도하세요.";
}

function releaseLink(url?: string) {
  try {
    const link = new URL(url ?? "");
    return link.protocol === "https:" && !link.username && !link.password ? link.href : undefined;
  } catch {
    return undefined;
  }
}

const path = "/api/system/updates";

async function readStatus(signal: AbortSignal, query: string) {
  const result = await api<UpdateStatus>(path + query, { signal });
  if (!result?.currentVersion || !Array.isArray(result.stagedReleases) || !Array.isArray(result.blockers)) {
    throw new Error("Daemon의 버전 정보를 확인할 수 없습니다.");
  }
  return result;
}

// Checking a remote release is opt-in, independent of changes to admission.
// Retain just the latest success time when a subsequent check fails.
function LatestVersion({ owner }: { owner: string }) {
  const [requested, setRequested] = useState(false);
  const { loading, data, error, again } = useRead(requested ? owner : "", 0, async (signal) => {
    const { remote } = await readStatus(signal, "?checkRemote=1&summary=1");
    if (remote?.error) throw new Error(remote.error);
    if (!remote?.version || typeof remote.available !== "boolean") throw new Error("릴리스 응답을 확인할 수 없습니다.");
    return { remote, at: Date.now() };
  });
  const href = releaseLink(data?.remote.url);
  return (
    <>
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 text-[12px] font-semibold text-dim">
          <ArrowUpCircle size={13} className="text-accent" /> 앱 버전 · 업데이트
        </div>
        <Button size="xs" variant="secondary" disabled={loading} onClick={() => requested ? again() : setRequested(true)}>
          <RefreshCw size={12} className={loading ? "animate-spin" : ""} />
          {loading ? "최신 버전 확인 중…" : error ? "최신 버전 다시 확인" : "최신 버전 확인"}
        </Button>
      </div>
      {!loading && (error ? (
        <p role="alert" className="text-warning">최신 버전 확인 실패 · {notice(error)}</p>
      ) : data?.remote.available ? (
        <div role="status" className="flex flex-wrap items-center justify-between gap-2 rounded border border-border bg-bg p-2">
          <span className="font-medium text-accent">새 릴리스 {data.remote.version} 사용 가능</span>
          {href && <a href={href} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 text-accent hover:underline">
            릴리스 노트 <ExternalLink size={12} />
          </a>}
        </div>
      ) : data && (
        <p role="status" className="inline-flex items-center gap-1 text-success">
          <CheckCircle2 size={13} /> 최신 버전입니다 ({data.remote.version})
        </p>
      ))}
      {data && <p className="text-dim">마지막 확인 성공 · {new Date(data.at).toLocaleString()}</p>}
    </>
  );
}

function LoadRelease({ release }: { release: StagedRelease }) {
  // Keep the copied argument within the staging command's label syntax.
  const version = release.version;
  const usable = release.hasBinary && release.hasWeb && /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(version);
  const command = `./scripts/dev release activate daemon ${version} --drain && ./scripts/dev release activate gateway ${version}`;
  return (
    <div className="flex items-center justify-between gap-2 rounded border border-border bg-bg px-2 py-1">
      <span className="min-w-0 break-all font-mono text-text">{version}</span>
      {release.current ? <span className="shrink-0 text-accent">현재 Daemon</span> : usable ? (
        <Button size="xs" variant="ghost" className="shrink-0" onClick={() => void copyText(command, "교체 명령을")}>
          <Copy size={12} /> 교체 명령 복사
        </Button>
      ) : <span className="shrink-0 text-warning">설치 파일 확인 필요</span>}
    </div>
  );
}

export function UpdateSection() {
  const owner = useAppStore((s) => s.generation) || "current";
  const admission = useUpdateMode();
  const [changing, setChanging] = useState(false);
  const [changeError, setChangeError] = useState("");
  const [inspect, setInspect] = useState(false);
  const local = useRead(owner, inspect, (signal) => readStatus(signal, inspect ? "" : "?summary=1"));
  const status = local.data;
  const mode = admission.supported ? admission.mode : status?.mode ?? (status?.draining ? "paused" : "open");
  const locked = mode !== "open" && mode !== "paused";
  const checked = status && status.readinessChecked !== false && (!status.mode || status.mode === mode);

  async function toggleDrain(enabled: boolean) {
    if (changing || locked) return;
    setChanging(true);
    setChangeError("");
    try {
      const result = await api<UpdateStatus>(path + "/drain", { method: "POST", body: { enabled } });
      if (result.draining !== enabled) throw new Error("요청한 일시 중지 상태를 확인할 수 없습니다.");
      toast(enabled ? "새 작업을 일시 중지했습니다" : "새 작업을 다시 받습니다", "info");
    } catch (err) {
      setChangeError("일시 중지 변경을 확인하지 못했습니다. " + notice(err));
    } finally {
      await admission.refresh();
      if (inspect) setInspect(false);
      else local.again();
      setChanging(false);
    }
  }

  return (
    <section aria-label="앱 업데이트" className="space-y-2.5 rounded-lg border border-border bg-panel2/70 p-3 text-[12px]">
      <LatestVersion key={owner} owner={owner} />
      {local.error ? (
        <div role="alert" className="flex flex-wrap items-center justify-between gap-1 text-warning">
          <span>버전 정보 확인 실패 · {notice(local.error)}</span>
          <Button size="xs" onClick={local.again}>정보 다시 확인</Button>
        </div>
      ) : !status && <p className="text-dim">버전 정보를 확인하는 중…</p>}
      {status && (
        <>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="font-mono font-medium">현재 실행 중: {status.currentVersion}</span>
            <Button size="xs" disabled={local.loading || changing} onClick={() => inspect ? local.again() : setInspect(true)}>
              {local.loading ? "확인 중…" : "교체 준비 상태 확인"}
            </Button>
          </div>
          {checked && !local.loading && !local.error && (
            <div role="status" className="space-y-1">
              <Badge className={status.ready ? "text-success" : "text-warning"}>
                {status.ready ? "확인 시점에 차단 항목 없음" : `대기 중 (${status.blockers.length})`}
              </Badge>
              {status.blockers.length > 0 && (
                <ul className="max-h-32 list-inside list-disc overflow-y-auto break-words text-warning">
                  {status.blockers.map((reason, i) => <li key={i}>{reason}</li>)}
                </ul>
              )}
              {status.detachedTerminals > 0 && (
                <p className="text-dim">Detached 터미널 {status.detachedTerminals}개는 지원하는 버전 사이에서 유지됩니다.</p>
              )}
            </div>
          )}
          <div className="space-y-1.5 border-t border-border/70 pt-2">
            <p className="flex items-center gap-1.5 font-semibold text-dim"><PauseCircle size={12} /> 새 작업 관리</p>
            {changeError && <p role="alert" className="text-warning">{changeError}</p>}
            {locked ? (
              <p role="status">{mode ? UPDATE_MODE_TEXT[mode] : "상태를 확인하고 있습니다."}</p>
            ) : (
              <Switch
                checked={mode === "paused"}
                disabled={changing || admission.loading || Boolean(local.error)}
                onChange={(next) => void toggleDrain(next)}
                label="신규 작업 수락 일시 중지"
                description="새 세션과 메시지를 막습니다. 진행 중인 작업에 응답하거나 중단할 수 있습니다. 업데이트는 시작하지 않습니다. Daemon을 다시 시작하면 수동 일시 중지가 해제됩니다."
              />
            )}
            {mode === "unavailable" && <Button size="xs" onClick={() => void admission.refresh()}>상태 다시 확인</Button>}
          </div>
          {status.stagedReleases.length > 0 && (
            <div className="space-y-1 border-t border-border/70 pt-2">
              <div className="font-semibold text-dim">로컬 릴리스 ({status.stagedReleases.length})</div>
              <p className="text-dim">복사한 명령을 호스트에서 실행하면 파일과 활동을 다시 확인하고 Daemon, Gateway 순서로 교체합니다.</p>
              {status.stagedReleases.slice(0, 5).map((rel) => <LoadRelease key={rel.version} release={rel} />)}
            </div>
          )}
        </>
      )}
    </section>
  );
}
