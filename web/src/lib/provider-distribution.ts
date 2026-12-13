import type { Provider } from "./types";

export interface DistributionNotice {
  tone: "ok" | "info" | "warn";
  /** One short line for the Provider's card. */
  label: string;
  /** What it means for the user, and what they can do. */
  detail: string;
}

const SHOWN = 3;

/** A version with the particle its last digit takes when read aloud: "2.4.3과", "2.2.5와". */
export function versionWith(version: string): string {
  return version + ("2459".includes(version.slice(-1)) ? "와" : "과");
}

function listed(missing: string[]): string {
  const names = missing.slice(0, SHOWN).map((name) => name.replace(/^event /, "이벤트 "));
  const rest = missing.length - names.length;
  return names.join(", ") + (rest > 0 ? ` 외 ${rest}개` : "");
}

/**
 * What a Provider's card says about its binary: whether it is the official
 * file of a version ez-code verified, and if not, what the comparison of its
 * API schema found. Null when the Daemon said nothing (before v0.9.0).
 */
export function distributionNotice(p: Pick<Provider, "version" | "lifecycle" | "distribution">): DistributionNotice | null {
  const d = p.distribution;
  if (!d) return null;
  if (d.verified) {
    return { tone: "ok", label: `공식 ${p.version}`, detail: "확인한 버전의 공식 배포 파일입니다." };
  }
  const pins = d.pins.join(", ");
  const running = p.lifecycle === "running";
  if (d.treatAs && running && d.applied === d.treatAs) {
    return {
      tone: "info",
      label: `${versionWith(d.applied)} 같게 취급`,
      detail: `공식 배포 파일이 아니지만 API가 ${d.applied}에서 쓰는 것을 모두 갖추고 있어 대화 압축과 백그라운드 전환을 켰습니다. 읽기 전용 리뷰는 공식 파일에서만 켜집니다.`,
    };
  }
  if (d.treatAs && (!running || d.compared !== d.treatAs)) {
    return {
      tone: "info",
      label: `${versionWith(d.treatAs)} 같게 취급 예정`,
      detail: "Provider를 다시 시작하면 API를 비교해 적용합니다.",
    };
  }
  if (d.problem) {
    return { tone: "warn", label: "API 비교 실패", detail: `${d.problem} 확인한 버전의 기능은 꺼 둡니다.` };
  }
  const missing = d.missing ?? [];
  if (d.treatAs) {
    return {
      tone: "warn",
      label: `${versionWith(d.treatAs)} 달라 취급하지 않음`,
      detail: `이 Provider의 API에 ${d.treatAs}에서 쓰는 것 ${missing.length}개가 없습니다: ${listed(missing)}.`,
    };
  }
  const what = d.pinned ? "공식 배포 파일이 아닙니다" : `확인하지 않은 버전입니다(확인한 버전: ${pins})`;
  if (!d.compared) {
    return { tone: "info", label: d.pinned ? "공식 파일 아님" : "확인하지 않은 버전", detail: `${what}. 대화 압축, 백그라운드 전환, 읽기 전용 리뷰는 꺼 둡니다.` };
  }
  if (missing.length > 0) {
    return {
      tone: "warn",
      label: d.pinned ? "공식 파일 아님" : "확인하지 않은 버전",
      detail: `${what}. ${d.compared}에서 쓰는 것 ${missing.length}개가 이 Provider의 API에 없습니다: ${listed(missing)}.`,
    };
  }
  return {
    tone: "info",
    label: d.pinned ? "공식 파일 아님" : "확인하지 않은 버전",
    detail: `${what}. API는 ${d.compared}에서 쓰는 것을 모두 갖추고 있습니다. 설정에서 '${versionWith(d.compared)} 같게 취급'을 고르면 대화 압축과 백그라운드 전환을 켤 수 있습니다.`,
  };
}

/** The versions offered in the Provider form, or none when the choice has no effect. */
export function treatAsChoices(target: Pick<Provider, "distribution"> | null, all: Pick<Provider, "distribution">[]): string[] {
  if (target?.distribution?.verified) return [];
  const known = target?.distribution ?? all.find((p) => p.distribution)?.distribution;
  return known?.pins ?? [];
}
