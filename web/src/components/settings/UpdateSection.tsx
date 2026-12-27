import { useCallback, useEffect, useState } from "react";
import { ArrowUpCircle, CheckCircle2, Copy, ExternalLink, PauseCircle, RefreshCw } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { copyText } from "../../lib/clipboard";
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
  draining: boolean;
  ready: boolean;
  blockers: string[];
  detachedTerminals: number;
  detachedSupported: boolean;
  stagedReleases: StagedRelease[];
  remote?: RemoteRelease;
}

export function UpdateSection() {
  const [status, setStatus] = useState<UpdateStatus | null>(null);
  const [loading, setLoading] = useState(false);
  const [checkingRemote, setCheckingRemote] = useState(false);
  const [drainBusy, setDrainBusy] = useState(false);

  const load = useCallback(async (checkRemote = false) => {
    if (checkRemote) setCheckingRemote(true);
    else setLoading(true);
    try {
      const res = await api<UpdateStatus>(
        `/api/system/updates${checkRemote ? "?checkRemote=1" : ""}`,
      );
      setStatus(res);
    } catch {
      /* older Daemon without updater-v1 or offline */
    } finally {
      setLoading(false);
      setCheckingRemote(false);
    }
  }, []);

  useEffect(() => {
    void load(false);
  }, [load]);

  async function toggleDrain(enabled: boolean) {
    if (drainBusy) return;
    setDrainBusy(true);
    try {
      const res = await api<UpdateStatus>("/api/system/updates/drain", {
        method: "POST",
        body: { enabled },
      });
      setStatus((prev) => ({ ...res, remote: prev?.remote }));
      toast(enabled ? "업데이트 Drain 모드를 켰습니다" : "Drain 모드를 해제했습니다", "info");
    } catch (err) {
      toast("Drain 상태 변경 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setDrainBusy(false);
    }
  }

  return (
    <div className="p-3 rounded-lg bg-panel2/70 border border-border space-y-2.5">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 text-[12px] font-semibold text-dim">
          <ArrowUpCircle size={13} className="text-accent" /> 앱 버전 · 업데이트
        </div>
        <Button size="xs" variant="secondary" disabled={checkingRemote} onClick={() => void load(true)}>
          <RefreshCw size={12} className={checkingRemote ? "animate-spin" : ""} /> 최신 버전 확인
        </Button>
      </div>

      {loading && !status ? (
        <div className="text-[12px] text-faint">버전 정보를 확인하는 중…</div>
      ) : status ? (
        <div className="space-y-2.5 text-[12px]">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="font-mono text-text font-medium">현재 실행 중: {status.currentVersion}</span>
            <Badge className={status.ready ? "text-success" : "text-warning"}>
              {status.ready ? "교체 가능" : `대기 중 (${status.blockers.length})`}
            </Badge>
          </div>

          {!status.ready && status.blockers.length > 0 && (
            <div className="text-[12px] text-warning">
              차단 사유: {status.blockers.join(", ")}
            </div>
          )}

          {status.detachedTerminals > 0 && (
            <div className="text-[12px] text-dim">
              Detached 터미널 {status.detachedTerminals}개는 Daemon 교체 중에도 유지됩니다.
            </div>
          )}

          {status.remote && (
            <div className="p-2 rounded bg-bg border border-border flex items-center justify-between gap-2">
              {status.remote.error ? (
                <span className="text-warning">{status.remote.error}</span>
              ) : status.remote.available ? (
                <>
                  <span className="text-accent font-medium">
                    새 릴리스 {status.remote.version} 사용 가능
                  </span>
                  {status.remote.url && (
                    <a
                      href={status.remote.url}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="inline-flex items-center gap-1 text-accent hover:underline shrink-0"
                    >
                      릴리스 노트 <ExternalLink size={12} />
                    </a>
                  )}
                </>
              ) : (
                <span className="inline-flex items-center gap-1 text-success">
                  <CheckCircle2 size={13} /> 최신 버전입니다 ({status.remote.version})
                </span>
              )}
            </div>
          )}

          <div className="pt-2 border-t border-border/70">
            <div className="flex items-center gap-1.5 text-[12px] font-semibold text-dim mb-1.5">
              <PauseCircle size={12} /> 무중단 교체 준비 (Drain 모드)
            </div>
            <Switch
              checked={status.draining}
              disabled={drainBusy}
              onChange={(next) => void toggleDrain(next)}
              label="신규 작업 수락 일시 중지 (Drain)"
              description="진행 중인 세션과 터미널을 유지한 채 새 작업만 잠시 막아 안전하게 버전을 교체합니다."
            />
          </div>

          {status.stagedReleases.length > 0 && (
            <div className="space-y-1 pt-2 border-t border-border/70">
              <div className="text-[12px] font-semibold text-dim">로컬 릴리스 ({status.stagedReleases.length})</div>
              <div className="space-y-1">
                {status.stagedReleases.slice(0, 5).map((rel) => {
                  const cmd = `./scripts/dev release switch ${rel.version} --drain`;
                  return (
                    <div key={rel.version} className="flex items-center justify-between gap-2 px-2 py-1 rounded bg-bg border border-border">
                      <span className="font-mono text-text">
                        {rel.version}
                        {rel.current && <span className="ml-1.5 text-accent">(현재)</span>}
                      </span>
                      {!rel.current && rel.hasBinary && rel.hasWeb && (
                        <Button size="xs" variant="ghost" onClick={() => void copyText(cmd, "교체 명령을")}>
                          <Copy size={12} /> 교체 명령 복사
                        </Button>
                      )}
                    </div>
                  );
                })}
              </div>
            </div>
          )}
        </div>
      ) : null}
    </div>
  );
}
