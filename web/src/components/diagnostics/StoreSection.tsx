import { Download } from "lucide-react";
import { useState } from "react";
import { formatBytes } from "../../lib/conversation-actions";
import { makeStoreBackup, storeBackupURL, writeRefusedLabel, type StoreStatus } from "../../lib/diagnostics";
import { cn } from "../../lib/utils";
import { Badge, Button } from "../../ui/primitives";
import { Field, Section, When } from "./parts";

/** What the store section says when the registry file failed its check. */
export const STORE_DAMAGED_ADVICE =
  "복구는 손상 전에 만든 백업에서 시작합니다. 손상된 파일로는 새 백업을 만들 수 없으니 백업 목록의 파일을 내려받아 두세요.";

/** What still works while the store refuses writes. */
export const STORE_REFUSED_ADVICE =
  "중단, 승인 응답, Provider 정지, 터미널 종료 요청은 계속 처리됩니다. 그 밖의 변경은 저장소가 다시 기록을 받을 때까지 거부됩니다.";

function size(bytes: number | undefined): string {
  return bytes === undefined ? "—" : formatBytes(bytes);
}

function Integrity({ integrity, now }: { integrity: StoreStatus["integrity"]; now: number }) {
  const state = integrity?.state ?? "";
  switch (state) {
    case "ok":
      return (
        <span>
          <span className="text-success">이상 없음</span>
          {integrity?.checkedAt ? (
            <span className="text-faint">
              {" · "}
              <When at={integrity.checkedAt} now={now} /> 검사
            </span>
          ) : null}
        </span>
      );
    case "damaged":
    case "unreadable":
      return <span className="font-medium text-danger">{state === "damaged" ? "손상됨" : "읽지 못함"}</span>;
    case "checking":
      return <span className="text-dim">검사 중</span>;
    default:
      return <span className="text-dim">아직 검사하지 않음</span>;
  }
}

/**
 * The store part of the diagnostics screen, from the answer and the state of
 * the backup request. Rendered on its own by the tests (they cannot click).
 */
export function StoreSectionView({
  store,
  now,
  making,
  error,
  onMake,
}: {
  store: StoreStatus;
  now: number;
  making: boolean;
  /** The Daemon's sentence for the last refused backup. */
  error: string;
  onMake: () => void;
}) {
  const state = store.integrity?.state ?? "";
  const problem = state === "damaged" || state === "unreadable";
  const findings = store.integrity?.findings ?? 0;
  const backups = store.backups ?? [];
  const refused = store.writeRefused;
  return (
    <Section
      title="저장소"
      sub="프로젝트와 세션의 등록 정보를 기록하는 파일입니다."
      badge={problem ? <Badge className="text-danger bg-danger/12 border-danger/35">문제 있음</Badge> : undefined}
      actions={
        <Button variant="secondary" onClick={onMake} disabled={making}>
          {making ? "백업 만드는 중…" : "백업 만들기"}
        </Button>
      }
    >
      <div className="@container">
        <div className="grid gap-x-6 gap-y-3 @min-[720px]:grid-cols-2">
          <div className="min-w-0">
            <dl className="text-[12.5px]">
              <Field label="파일 크기">{size(store.size)}</Field>
              <Field label="WAL 크기" title="아직 본 파일에 합쳐지지 않은 기록">
                {size(store.walSize)}
              </Field>
              <Field label="디스크 여유 공간">{size(store.free)}</Field>
              <Field label="무결성">
                <Integrity integrity={store.integrity} now={now} />
              </Field>
              {findings > 0 && <Field label="검사에서 나온 문제">{findings.toLocaleString("ko-KR")}건</Field>}
            </dl>
            {problem && (
              <p role="alert" className="mt-2 rounded-md border border-danger/35 bg-danger/10 px-2.5 py-2 text-[12px] text-danger break-words">
                저장소 파일 검사에서 문제가 나왔습니다. {STORE_DAMAGED_ADVICE}
              </p>
            )}
            {refused && (
              <div className="mt-2 rounded-md border border-warning/35 bg-warning/10 px-2.5 py-2 text-[12px] text-warning">
                <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-0.5">
                  <span className="font-medium">마지막으로 거부된 기록: {writeRefusedLabel(refused.kind)}</span>
                  <When at={refused.at} now={now} className="text-[12px]" />
                </div>
                <p className="mt-1 break-words">{STORE_REFUSED_ADVICE}</p>
              </div>
            )}
          </div>
          <div className="min-w-0">
            <h3 className="text-[12px] font-medium text-dim">백업</h3>
            {error && (
              <p role="alert" className="mt-1.5 rounded-md border border-danger/30 bg-danger/10 px-2.5 py-2 text-[12px] text-danger break-words">
                {error}
              </p>
            )}
            {backups.length === 0 ? (
              <p className="py-3 text-[12.5px] text-faint">아직 만든 백업이 없습니다.</p>
            ) : (
              <ul aria-label="백업 목록" className="mt-1 divide-y divide-border">
                {backups.map((b) => (
                  <li key={b.name} className="flex items-center justify-between gap-3 py-1.5">
                    <div className="min-w-0 text-[12.5px]">
                      <div className="text-text">
                        <When at={b.at} now={now} /> <span className="text-faint">· {formatBytes(b.size)}</span>
                      </div>
                      <div className="font-mono text-[12px] text-faint break-all">{b.name}</div>
                    </div>
                    <a
                      href={storeBackupURL(b.name)}
                      download={b.name}
                      title={`${b.name} 내려받기`}
                      className={cn(
                        "inline-flex h-8 shrink-0 items-center gap-1.5 rounded-md border border-border bg-panel2 px-2.5",
                        "text-[12.5px] font-medium text-text transition-colors hover:bg-panel3",
                      )}
                    >
                      <Download size={13} aria-hidden /> 다운로드
                    </a>
                  </li>
                ))}
              </ul>
            )}
            <p className="mt-2 text-[12px] text-faint break-words">
              {store.autoBackupHours && store.autoBackupHours > 0
                ? `${store.autoBackupHours}시간마다 검증된 자동 백업을 만들고 `
                : ""}
              최근 {store.backupKeep ?? 7}개를 보관하고 더 오래된 백업은 지웁니다. 위치: <code className="whitespace-nowrap font-mono">&lt;인스턴스 루트&gt;/store-backups</code>
            </p>
          </div>
        </div>
      </div>
    </Section>
  );
}

/** The store section with its backup request; `onMade` reads the diagnostics again. */
export function StoreSection({ store, now, onMade }: { store: StoreStatus; now: number; onMade: () => void }) {
  const [making, setMaking] = useState(false);
  const [error, setError] = useState("");
  async function make() {
    setMaking(true);
    setError("");
    const result = await makeStoreBackup();
    setMaking(false);
    if (result.ok) onMade();
    else setError(result.error);
  }
  return <StoreSectionView store={store} now={now} making={making} error={error} onMake={() => void make()} />;
}
