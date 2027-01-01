import { useState } from "react";
import { Copy, ExternalLink } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { copyText } from "../../lib/clipboard";
import { useRead } from "../../lib/use-read";
import { useT } from "../../lib/use-t";
import { useAppStore } from "../../store/app-store";
import { UPDATE_MODE_TEXT, useUpdateMode, type UpdateMode } from "../../store/update-mode";
import { toast } from "../../store/toast-store";
import { Button } from "../../ui/primitives";
import { Group, Row, SwitchRow, UnreadRow } from "./SettingsFrame";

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

export const ADMISSION_TITLE = "새 실행";
export const ADMISSION_SWITCH = "새 실행 받지 않기";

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
function LatestVersion({ owner, running }: { owner: string; running: string }) {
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
      <Row title={`현재 실행 중: ${running}`} detail={data && `마지막 확인 성공 · ${new Date(data.at).toLocaleString()}`}>
        <Button size="24" className="touch-hit" disabled={loading} onClick={() => requested ? again() : setRequested(true)}>
          {loading ? "최신 버전 확인 중…" : error ? "최신 버전 다시 확인" : "최신 버전 확인"}
        </Button>
      </Row>
      {!loading && (error ? (
        <p role="alert" className="px-3.5 py-2.5 text-12 text-warning [overflow-wrap:anywhere]">최신 버전 확인 실패 · {notice(error)}</p>
      ) : data?.remote.available ? (
        <div role="status" className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5 text-12">
          <span className="font-medium text-text">새 릴리스 {data.remote.version} 사용 가능</span>
          {href && <a href={href} target="_blank" rel="noopener noreferrer" className="touch-hit inline-flex items-center gap-1 text-accent hover:underline">
            릴리스 노트 <ExternalLink size={12} />
          </a>}
        </div>
      ) : data && (
        <p role="status" className="px-3.5 py-2.5 text-12 text-success">최신 버전입니다 ({data.remote.version})</p>
      ))}
    </>
  );
}

function LoadRelease({ release }: { release: StagedRelease }) {
  // Keep the copied argument within the staging command's label syntax.
  const version = release.version;
  const usable = release.hasBinary && release.hasWeb && /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(version);
  const command = `./scripts/dev release activate daemon ${version} --drain && ./scripts/dev release activate gateway ${version}`;
  return (
    <li className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 px-3.5 py-2.5 text-12">
      <span className="min-w-0 break-all font-mono text-13 text-text">{version}</span>
      {release.current ? <span className="shrink-0 text-dim">현재 Daemon</span> : usable ? (
        <Button size="24" className="touch-hit shrink-0" onClick={() => void copyText(command, "교체 명령을")}>
          <Copy size={12} /> 교체 명령 복사
        </Button>
      ) : <span className="shrink-0 text-warning">설치 파일 확인 필요</span>}
    </li>
  );
}

export function UpdateSection() {
  const all = useT().t("settings.holds.all");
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
      if (result.draining !== enabled) throw new Error("바뀌었는지 확인할 수 없습니다.");
      toast(enabled ? "새 실행을 받지 않습니다" : "새 실행을 다시 받습니다", "info");
    } catch (err) {
      setChangeError("바꾸지 못했습니다. " + notice(err));
    } finally {
      await admission.refresh();
      if (inspect) setInspect(false);
      else local.again();
      setChanging(false);
    }
  }

  return (
    <>
      <Group title="버전과 업데이트" holds={all}>
        {Boolean(local.error) && <UnreadRow text={`버전 정보 확인 실패 · ${notice(local.error)}`} onRetry={local.again} />}
        {status ? <LatestVersion key={owner} owner={owner} running={status.currentVersion} /> : !local.error && <Row detail="버전 정보를 확인하는 중…" />}
        {status && (
          <div className="space-y-2 px-3.5 py-3">
            <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
              <span className="min-w-0 flex-1 basis-56 text-12 text-dim break-keep">새 버전으로 바꾸기 전에, 실행 중인 세션처럼 기다려야 할 것이 있는지 확인합니다.</span>
              <Button size="24" className="touch-hit" disabled={local.loading || changing} onClick={() => inspect ? local.again() : setInspect(true)}>
                {local.loading ? "확인 중…" : "교체 준비 상태 확인"}
              </Button>
            </div>
            {checked && !local.loading && !local.error && (
              <div role="status" className="space-y-1 text-12">
                <p className={status.ready ? "text-success" : "text-warning"}>
                  {status.ready ? "확인 시점에 차단 항목 없음" : `기다려야 할 것 ${status.blockers.length}건`}
                </p>
                {status.blockers.length > 0 && (
                  <ul className="list-inside list-disc text-dim [overflow-wrap:anywhere]">
                    {status.blockers.map((reason, i) => <li key={i}>{reason}</li>)}
                  </ul>
                )}
                {status.detachedTerminals > 0 && (
                  <p className="text-dim">Detached 터미널 {status.detachedTerminals}개는 지원하는 버전 사이에서 유지됩니다.</p>
                )}
              </div>
            )}
          </div>
        )}
      </Group>

      {status && (
        <Group title={ADMISSION_TITLE} holds={all}>
          {locked ? (
            <Row detail={<span role="status">{mode ? UPDATE_MODE_TEXT[mode] : "상태를 확인하고 있습니다."}</span>}>
              {mode === "unavailable" && <Button size="24" className="touch-hit" onClick={() => void admission.refresh()}>상태 다시 확인</Button>}
            </Row>
          ) : (
            <SwitchRow
              checked={mode === "paused"}
              disabled={changing || admission.loading || Boolean(local.error)}
              onChange={(next) => void toggleDrain(next)}
              label={ADMISSION_SWITCH}
              description="새 세션과 메시지를 막습니다. 실행 중인 세션에는 답하거나 중단할 수 있습니다. 업데이트를 시작하지는 않습니다. Daemon을 다시 시작하면 다시 받습니다."
            />
          )}
          {changeError && <p role="alert" className="px-3.5 py-2.5 text-12 text-warning [overflow-wrap:anywhere]">{changeError}</p>}
        </Group>
      )}

      {status && status.stagedReleases.length > 0 && (
        <Group title="설치해 둔 릴리스" note="복사한 명령을 ez-code가 실행되는 PC에서 실행하면 파일과 활동을 다시 확인하고 Daemon, Gateway 순서로 교체합니다.">
          <ul className="divide-y divide-border">
            {status.stagedReleases.slice(0, 5).map((rel) => <LoadRelease key={rel.version} release={rel} />)}
          </ul>
        </Group>
      )}
    </>
  );
}
