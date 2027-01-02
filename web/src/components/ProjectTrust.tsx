// The pieces of the repository-config trust question that the registration
// dialog, the project settings and the new-session screen share.

import { useState } from "react";
import { ShieldCheck } from "lucide-react";
import {
  TRUST_ACCEPT_LABEL,
  TRUST_ASKED,
  TRUST_BOTH_BODY,
  TRUST_CARRIED_BODY,
  TRUST_CARRIED_TITLE,
  TRUST_CLAUDE_BODY,
  TRUST_CLAUDE_TITLE,
  TRUST_LATER,
  TRUST_LATER_IMPORT,
  TRUST_MEANS,
  TRUST_NOTICE_BODY,
  TRUST_NOTICE_TITLE,
  type TrustQuestion,
} from "../lib/project-trust";
import type { Project } from "../lib/types";
import { cn } from "../lib/utils";
import { trustProjectConfig } from "../store/project-actions";
import { Button } from "../ui/primitives";

/**
 * What a registration asks. The answer is one of the two buttons (RegisterButtons). `sessions`: sessions are to come
 * along that a Provider reads with the settings of their folder; without the trust those are refused.
 */
export function TrustAsked({ sessions }: { sessions?: boolean }) {
  return (
    <div data-project-trust="asked" className="space-y-1 border-t border-border pt-3 leading-relaxed">
      <p className="text-13 font-medium text-text">{TRUST_ASKED}</p>
      <p className="text-12 text-dim">{TRUST_MEANS}</p>
      <p className="text-12 text-dim">{sessions ? TRUST_LATER_IMPORT : TRUST_LATER}</p>
    </div>
  );
}

/**
 * The two answers to TrustAsked, either of which registers. Enter in a field of a form presses its first submit button:
 * that is the one without the trust, which is only given by pressing its own.
 */
export function RegisterButtons({
  onAnswer,
  busy,
  disabled,
  wide,
  importing,
  needsTrust,
}: {
  onAnswer: (trust: boolean) => void;
  busy: boolean;
  disabled?: boolean;
  /** The Daemon called the folder too wide. Either button says that it registers it all the same. */
  wide?: boolean;
  importing?: boolean;
  /** What was chosen cannot be had without the trust. */
  needsTrust?: boolean;
}) {
  const [pressed, setPressed] = useState(false);
  const answer = (trust: boolean) => (
    <Button
      type={trust ? "button" : "submit"}
      variant={trust ? "primary" : "secondary"}
      disabled={busy || disabled || (needsTrust && !trust)}
      onClick={() => {
        setPressed(trust);
        onAnswer(trust);
      }}
    >
      {busy && pressed === trust ? "처리 중…" : `${trust ? "신뢰하고" : "신뢰하지 않고"} ${wide ? "그대로 " : ""}${importing ? "가져오기" : "등록"}`}
    </Button>
  );
  return (
    <div role="group" aria-label={TRUST_ASKED} className="flex flex-wrap justify-end gap-2 touch:gap-y-[12px]">
      {answer(false)}
      {answer(true)}
    </div>
  );
}

/**
 * The notice for a Project that still waits for the answer, with the button
 * that gives it. The caller decides whether the Project needs it. A trust
 * that came over from before the question is asked about in its own words, and
 * so is one of a Project `above`, whose folder holds this one: it is given
 * here too, without leaving what is being written. The button stands beside
 * the text only where that leaves the text enough width: a dialog does not.
 */
export function ProjectTrustNotice({
  project,
  question,
  above,
  className,
}: {
  project: Pick<Project, "id" | "name" | "configTrusted" | "configTrustCarried">;
  question: TrustQuestion;
  above?: { path: string; provider: string; alternative: boolean };
  className?: string;
}) {
  const [busy, setBusy] = useState(false);
  const [title, body] =
    question === "claude"
      ? [TRUST_CLAUDE_TITLE, TRUST_CLAUDE_BODY]
      : question === "both"
        ? [TRUST_NOTICE_TITLE, TRUST_BOTH_BODY]
        : project.configTrusted === true && project.configTrustCarried === true
          ? [TRUST_CARRIED_TITLE, TRUST_CARRIED_BODY]
          : [TRUST_NOTICE_TITLE, TRUST_NOTICE_BODY];
  return (
    <div className={cn("@container/trust", className)}>
      <div
        data-project-trust={above ? "parent" : "notice"}
        data-trust-question={question}
        className="flex flex-col @2xl/trust:flex-row @2xl/trust:items-center gap-2.5 rounded-lg bg-panel2 border border-warning/35 px-3 py-2.5"
      >
        <ShieldCheck size={16} className="hidden @2xl/trust:block shrink-0 text-warning" />
        <div className="min-w-0 flex-1 space-y-0.5 text-left">
          <div className="text-13 font-medium text-text [overflow-wrap:anywhere]">
            {above ? `${above.provider}에서 상위 프로젝트 ‘${project.name}’의 설정 신뢰가 필요합니다` : title}
          </div>
          {above && <code className="block text-12 text-dim break-all">{above.path}</code>}
          <div className="text-12 text-dim leading-relaxed">
            {above && (question === "claude" ? "Claude Code는 상위 폴더의 설정도 읽습니다. " : "에이전트는 상위 폴더의 설정도 읽습니다. ")}
            {body}
            {above?.alternative && " 신뢰하지 않으려면 저장소 설정을 읽지 않도록 구성한 Provider를 선택하세요."}
          </div>
        </div>
        <Button
          variant="secondary"
          data-project-trust="accept"
          disabled={busy}
          onClick={async () => {
            setBusy(true);
            try {
              await trustProjectConfig(project, question);
            } finally {
              setBusy(false);
            }
          }}
          className="shrink-0 self-start @2xl/trust:self-center"
        >
          {busy ? "처리 중…" : TRUST_ACCEPT_LABEL}
        </Button>
      </div>
    </div>
  );
}

/** The Daemon's sentence about a wide path, shown until the user confirms or edits the path. */
export function WideNotice({ sentence }: { sentence: string }) {
  return (
    <div role="status" data-project-wide="notice" className="text-12 text-text bg-panel2 border border-warning/35 rounded-md px-2.5 py-2 leading-relaxed">
      {sentence}
    </div>
  );
}
