import { ApiError, type ApiErrorCode } from "../api";
import { interpolate, type ResolvedLocale } from "./index";

export type ErrorActionKind = "providers" | "settings" | "usage" | "refresh" | "retry";

export interface ActionableError {
  code?: string;
  title: string;
  detail: string;
  action?: { kind: ErrorActionKind; label: string };
}

interface ErrorCopy {
  title: string;
  detail: string;
  action?: { kind: ErrorActionKind; label: string };
}

const CATALOG: Record<ResolvedLocale, Partial<Record<ApiErrorCode, ErrorCopy>>> = {
  ko: {
    "provider-offline": {
      title: "Provider가 오프라인입니다",
      detail: "{provider} Provider가 정지되어 있습니다. Provider 관리에서 시작한 뒤 다시 시도하세요.",
      action: { kind: "providers", label: "Provider 관리" },
    },
    "update-draining": {
      title: "지금은 새 실행을 받지 않습니다",
      detail: "설정에서 ‘새 실행 받지 않기’를 끈 뒤 다시 시도하세요. 버전 교체를 시작한 경우에는 교체가 끝날 때까지 기다리세요.",
      action: { kind: "settings", label: "설정 열기" },
    },
    "update-held": {
      title: "업데이트를 적용하는 중입니다",
      detail: "Daemon 버전 전환이 끝날 때까지 잠시 기다린 뒤 새로고침하세요.",
      action: { kind: "refresh", label: "새로고침" },
    },
    "budget-auto-paused": {
      title: "개인 지출 예산 한도에 도달했습니다",
      detail: "자동 예약 및 검사 재시도가 일시 중지되었습니다. 사용량 화면에서 예산 설정을 조정할 수 있습니다.",
      action: { kind: "usage", label: "예산 보기" },
    },
    "session-running": {
      title: "세션이 이미 실행 중입니다",
      detail: "현재 응답이 끝난 뒤 전송하거나 대기열에 추가하세요.",
    },
    "prompt-in-flight": {
      title: "이전 요청을 전달하는 중입니다",
      detail: "잠시 기다린 뒤 다시 시도하세요.",
      action: { kind: "retry", label: "다시 시도" },
    },
    "terminal-directory-missing": {
      title: "터미널 폴더를 찾을 수 없습니다",
      detail: "선택한 폴더가 작업 경로에서 삭제되었거나 이동했습니다.",
    },
    "terminal-directory-invalid": {
      title: "허용되지 않은 터미널 경로입니다",
      detail: "등록한 작업 경로 안의 폴더만 열 수 있습니다.",
    },
    "project-untrusted": {
      title: "프로젝트 설정 확인이 필요합니다",
      detail: "프로젝트 내 설정 파일 사용 여부를 먼저 승인한 뒤 진행하세요.",
    },
    "project-boundary": {
      title: "다른 프로젝트 참조 승인이 필요합니다",
      detail: "입력창 위의 프로젝트 경계 승인 카드에서 허용 여부를 선택하세요.",
    },
    "git-conflict": {
      title: "충돌 파일이 외부에서 변경되었습니다",
      detail: "최신 충돌 내용을 다시 불러온 뒤 저장하세요.",
      action: { kind: "refresh", label: "다시 불러오기" },
    },
    "git-dirty": {
      title: "커밋되지 않은 변경 사항이 있습니다",
      detail: "변경 사항을 커밋하거나 정리한 뒤 다시 시도하세요.",
    },
    "push-hook": {
      title: "푸시하지 않았습니다",
      detail: "저장소에 푸시할 때 실행하는 Hook(pre-push)이 있습니다. 프로젝트 설정에서 ‘Git Hook 실행’을 켜거나 Hook을 건너뛰고 푸시하세요.",
    },
    "hook-failed": {
      title: "끝까지 실행하지 못했습니다",
      detail: "Git이나 Git Hook이 실패했습니다. 변경 도구에서 출력을 확인하세요.",
    },
    "hook-stopped": {
      title: "중지했습니다",
      detail: "커밋이나 푸시를 중지했습니다.",
    },
    "git-busy": {
      title: "커밋이나 푸시가 Git Hook을 실행하고 있습니다",
      detail: "끝난 뒤 다시 시도하거나 먼저 중지하세요.",
    },
    "project-delete-active": {
      title: "실행 중인 세션이 있어 등록을 해제할 수 없습니다",
      detail: "실행 중인 세션이나 응답 대기 요청을 먼저 마무리하세요.",
    },
    "removal-changed": {
      title: "등록을 해제하지 않았습니다",
      detail: "그사이 달라진 것이 있습니다. 다시 확인한 뒤 해제하세요.",
    },
    "invalid-open-token": {
      title: "일회용 접속 토큰이 만료되었습니다",
      detail: "터미널에서 ./scripts/dev open을 다시 실행해 새 링크를 여세요.",
    },
    "invalid-pair-code": {
      title: "페어링 코드가 유효하지 않습니다",
      detail: "새 페어링 코드를 발급받거나 ./scripts/dev pair를 다시 실행하세요.",
    },
    "session-store-changed": {
      title: "세션 저장소가 변경되었습니다",
      detail: "화면을 새로고침해 최신 세션 목록을 불러오세요.",
      action: { kind: "refresh", label: "새로고침" },
    },
    "store-unavailable": {
      title: "로컬 저장소에 일시적으로 쓸 수 없습니다",
      detail: "디스크 공간과 Daemon 상태를 확인한 뒤 다시 시도하세요.",
      action: { kind: "retry", label: "다시 시도" },
    },
  },
  en: {
    "provider-offline": {
      title: "Provider is offline",
      detail: "Provider {provider} is stopped. Start it from Manage Providers and try again.",
      action: { kind: "providers", label: "Manage Providers" },
    },
    "update-draining": {
      title: "New runs are not accepted now",
      detail: "Accept new runs again in Settings. If a release switch has started, wait for it to finish.",
      action: { kind: "settings", label: "Open Settings" },
    },
    "update-held": {
      title: "Upgrade in progress",
      detail: "Wait for the Daemon switch to finish, then refresh this page.",
      action: { kind: "refresh", label: "Refresh" },
    },
    "budget-auto-paused": {
      title: "Personal budget cap reached",
      detail: "Scheduled runs and auto check retries are paused. Adjust your cap on the Usage screen.",
      action: { kind: "usage", label: "Show Budget" },
    },
    "session-running": {
      title: "Session is already running",
      detail: "Wait for the current response to finish or add your message to the queue.",
    },
    "prompt-in-flight": {
      title: "Previous prompt is still being delivered",
      detail: "Wait a moment and try again.",
      action: { kind: "retry", label: "Retry" },
    },
    "terminal-directory-missing": {
      title: "Terminal folder not found",
      detail: "The selected folder no longer exists in this workspace.",
    },
    "terminal-directory-invalid": {
      title: "Invalid terminal directory",
      detail: "Terminals can only open directories inside the registered workspace.",
    },
    "project-untrusted": {
      title: "Project configuration approval required",
      detail: "Confirm whether to trust this project's config before continuing.",
    },
    "project-boundary": {
      title: "Cross-project reference needs approval",
      detail: "Approve or decline the cross-project transfer card above the composer.",
    },
    "git-conflict": {
      title: "Conflict file changed on disk",
      detail: "Reload the conflict file before saving your resolution.",
      action: { kind: "refresh", label: "Reload" },
    },
    "git-dirty": {
      title: "Uncommitted changes present",
      detail: "Commit or clean up working tree changes before retrying.",
    },
    "push-hook": {
      title: "Not pushed",
      detail: "The repository has a hook that runs at a push (pre-push). Turn on “Run Git hooks” in the project’s settings, or push without the hook.",
    },
    "hook-failed": {
      title: "Did not go through",
      detail: "Git or a Git hook failed. Its output is in the change tool.",
    },
    "hook-stopped": {
      title: "Stopped",
      detail: "The commit or the push was stopped.",
    },
    "git-busy": {
      title: "A commit or a push is running Git hooks",
      detail: "Try again when it is through, or stop it first.",
    },
    "project-delete-active": {
      title: "Cannot unregister while sessions are running",
      detail: "Finish running sessions or pending approval requests before unregistering this project.",
    },
    "removal-changed": {
      title: "Not unregistered",
      detail: "Something changed in the meantime. Look again before you unregister.",
    },
    "invalid-open-token": {
      title: "One-time open token expired",
      detail: "Run ./scripts/dev open in your terminal to open a fresh link.",
    },
    "invalid-pair-code": {
      title: "Invalid pairing code",
      detail: "Generate a fresh pairing code or run ./scripts/dev pair again.",
    },
    "session-store-changed": {
      title: "Session storage changed",
      detail: "Refresh the page to load the latest session list.",
      action: { kind: "refresh", label: "Refresh" },
    },
    "store-unavailable": {
      title: "Local store temporarily unavailable",
      detail: "Check disk space and Daemon health, then try again.",
      action: { kind: "retry", label: "Retry" },
    },
  },
};

export function describeApiError(err: unknown, locale: ResolvedLocale, fallbackTitle?: string): ActionableError {
  if (err instanceof ApiError && err.code) {
    const entry = CATALOG[locale][err.code as ApiErrorCode];
    if (entry) {
      const params: Record<string, string> = { provider: "", ...(err.params ?? {}) };
      const detail = interpolate(entry.detail, params).replace(/\s+/g, " ").trim();
      return {
        code: err.code,
        title: entry.title,
        detail,
        action: entry.action,
      };
    }
  }
  const message = err instanceof Error ? err.message : String(err ?? "");
  return {
    code: err instanceof ApiError ? err.code : undefined,
    title: fallbackTitle || (locale === "en" ? "Request failed" : "요청에 실패했습니다"),
    detail: message,
  };
}
