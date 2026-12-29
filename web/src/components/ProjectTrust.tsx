// The pieces of the repository-config trust question that the registration
// dialog, the project settings and the new-session screen share.

import { useState } from "react";
import { ShieldCheck } from "lucide-react";
import {
  TRUST_ACCEPT_LABEL,
  TRUST_ANSWER_HELP,
  TRUST_ANSWER_LABEL,
  TRUST_ANSWER_LATER,
  TRUST_ANSWER_LATER_IMPORT,
  TRUST_CARRIED_BODY,
  TRUST_CARRIED_TITLE,
  TRUST_CLAUDE_BODY,
  TRUST_CLAUDE_TITLE,
  TRUST_NOTICE_BODY,
  TRUST_NOTICE_TITLE,
  type TrustQuestion,
} from "../lib/project-trust";
import type { Project } from "../lib/types";
import { cn } from "../lib/utils";
import { useUI } from "../store/ui-store";
import { trustProjectConfig } from "../store/project-actions";
import { Button } from "../ui/primitives";

/**
 * The registration checkbox, unchecked until the user ticks it. An import of
 * sessions without the answer is refused as a whole, so that tab says so.
 */
export function TrustAnswerField({
  checked,
  onChange,
  disabled,
  importing,
}: {
  checked: boolean;
  onChange: (next: boolean) => void;
  disabled?: boolean;
  importing?: boolean;
}) {
  return (
    <label className="flex items-start gap-2 rounded-md bg-panel2 border border-border px-2.5 py-2 cursor-pointer">
      <input
        type="checkbox"
        data-project-trust="answer"
        checked={checked}
        disabled={disabled}
        onChange={(e) => onChange(e.target.checked)}
        className="mt-0.5 accent-accent"
      />
      <span className="space-y-1">
        <span className="block text-[12.5px] font-medium text-text">{TRUST_ANSWER_LABEL}</span>
        <span className="block text-[12px] text-dim leading-relaxed">{TRUST_ANSWER_HELP}</span>
        <span className="block text-[12px] text-faint leading-relaxed">{importing ? TRUST_ANSWER_LATER_IMPORT : TRUST_ANSWER_LATER}</span>
      </span>
    </label>
  );
}

/**
 * The notice for a Project that still waits for the answer, with the button
 * that gives it. The caller decides whether the Project needs it. A trust
 * that came over from before the question is asked about in its own words.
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
  if (above) return (
    <div data-project-trust="parent" className={cn("rounded-lg bg-panel2 border border-warning/35 p-3 text-left text-[12px] space-y-1", className)}>
      <div className="font-medium break-all">{above.provider}에서 상위 프로젝트 ‘{project.name}’의 설정 신뢰가 필요합니다.</div>
      <code className="block text-dim break-all">{above.path}</code>
      <p>{question === "claude" ? "Claude Code는 상위 폴더의 Hook과 MCP 설정도 읽습니다." : "에이전트는 상위 폴더의 플러그인과 권한 규칙도 읽습니다."}</p>
      {above.alternative && <p>신뢰하지 않으려면 저장소 설정을 읽지 않도록 구성한 Provider를 선택하세요.</p>}
      <Button size="xs" onClick={() => useUI.getState().setProjectSettingsId(project.id)}>상위 프로젝트 설정 열기</Button>
    </div>
  );
  const [title, body] =
    question === "claude"
      ? [TRUST_CLAUDE_TITLE, TRUST_CLAUDE_BODY]
      : project.configTrusted === true && project.configTrustCarried === true
        ? [TRUST_CARRIED_TITLE, TRUST_CARRIED_BODY]
        : [TRUST_NOTICE_TITLE, TRUST_NOTICE_BODY];
  return (
    <div
      data-project-trust="notice"
      data-trust-question={question}
      className={cn("flex flex-col sm:flex-row sm:items-center gap-2.5 rounded-lg bg-panel2 border border-warning/35 px-3 py-2.5", className)}
    >
      <ShieldCheck size={16} className="hidden sm:block shrink-0 text-warning" />
      <div className="min-w-0 flex-1 space-y-0.5 text-left">
        <div className="text-[12.5px] font-medium text-text">{title}</div>
        <div className="text-[12px] text-dim leading-relaxed">{body}</div>
      </div>
      <Button
        size="sm"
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
        className="shrink-0 self-start sm:self-center"
      >
        {busy ? "처리 중…" : TRUST_ACCEPT_LABEL}
      </Button>
    </div>
  );
}

/** The Daemon's sentence about a wide path, shown until the user confirms or edits the path. */
export function WideNotice({ sentence }: { sentence: string }) {
  return (
    <div role="status" className="text-[12px] text-text bg-panel2 border border-warning/35 rounded-md px-2.5 py-2 leading-relaxed">
      {sentence}
    </div>
  );
}
